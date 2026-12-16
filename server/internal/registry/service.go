package registry

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 能力形态与分类：与前端、dshfind 同一套 id。
var (
	Kinds      = []string{"skill", "connector", "knowledge", "plugin"}
	Categories = []string{"skin", "ui", "agent", "memory", "client", "channel", "tools", "fun", "resource"}
)

var (
	ErrNotFound  = errors.New("not found")
	ErrForbidden = errors.New("forbidden")
)

// Error 是带 HTTP 状态码的业务错误，消息直接给 npm 客户端或前端显示。
type Error struct {
	Status int
	Msg    string
	// RetryAfter 非零时，HTTP 层带上 Retry-After 头（秒）。
	RetryAfter time.Duration
}

func (e *Error) Error() string { return e.Msg }

func errf(status int, format string, args ...any) error {
	return &Error{Status: status, Msg: fmt.Sprintf(format, args...)}
}

// Service 实现 npm 源的业务规则。
type Service struct {
	store    *store.Store
	blobs    *Blobs
	up       *Upstream
	log      *slog.Logger
	settings func(context.Context) (*store.AppSettings, error)
	// owner 是本实例标识（cfg.Addr），写进新建同步任务的 sync_jobs.owner，
	// 供多实例启动时只清理本实例遗留的任务。
	owner string
	// 单个 tarball 的大小上限
	MaxTarball int64
	// 同时运行的同步/导入任务上限；0 表示用默认值（见 mirror.go）
	MaxSyncJobs        int
	MaxSyncJobsPerUser int
	// 请求触发的按需回源 tarball 并发上限；0 表示用默认值（defaultOnDemandMirrors）。
	// 同步/预载任务不受这个限制（它们有 syncGate），已缓存内容直接读盘也不占用名额。
	MaxOnDemandConcurrency int
	// 名额满时排队等待的最长时间；超时（或排队人数也满）回 503 + Retry-After。
	// 0 表示不排队、满员立即 503。NewService 默认 defaultOnDemandWait（60s）。
	OnDemandWait time.Duration
	// npm 缓存（blobs 目录）总字节上限；0 表示不限。超限时拒绝新的写盘
	// （上游回源、同步预载、发布、离线导入），已缓存 / 已上架的 tarball 照常可读
	// （不会为了腾空间删除现有内容）。
	MaxCacheBytes int64
	// dshfind 插件目录（DSH 索引 format 1）的地址，上游预载从这里挑插件
	FeedURL string
	feed    feedCache
	authors feedAuthors
	// 同步任务准入（数量上限与 (name,version) 去重）
	gate syncGate
	// 按需回源下载的并发闸门（见 mirror.go）
	onDemand onDemandGate
	// 缓存写满告警的限频时间（UnixNano），避免超限后每个请求都刷一条日志
	cacheWarnAt atomic.Int64
}

func NewService(st *store.Store, blobs *Blobs, up *Upstream, settings func(context.Context) (*store.AppSettings, error), log *slog.Logger, owner string) *Service {
	return &Service{
		store: st, blobs: blobs, up: up, log: log, settings: settings, owner: owner,
		MaxTarball:             100 << 20,
		MaxSyncJobs:            defaultMaxSyncJobs,
		MaxSyncJobsPerUser:     defaultMaxSyncJobsPerUser,
		MaxOnDemandConcurrency: defaultOnDemandMirrors,
		OnDemandWait:           defaultOnDemandWait,
		FeedURL:                "https://api.dshfind.com/market/dsh-index.json",
		gate:                   newSyncGate(),
	}
}

func (s *Service) Blobs() *Blobs { return s.blobs }

// UpstreamBase 返回上游 registry 地址；离线模式或没配好时返回空串。
func UpstreamBase(set *store.AppSettings) string {
	if set.Upstream.Mode == "offline" {
		return ""
	}
	if set.Upstream.Registry == "custom" {
		return strings.TrimRight(set.Upstream.CustomRegistry, "/")
	}
	return UpstreamRegistries[set.Upstream.Registry]
}

// proxying 判断企业作用域之外的包是否按需回源。
func proxying(set *store.AppSettings) bool {
	return set.Registry.ProxyMode == "cache" && UpstreamBase(set) != ""
}

// pluginNeedsReview：白名单模式下，上游插件的版本要先在本地审核上架才对外可见。
func pluginNeedsReview(set *store.AppSettings) bool { return set.AdmissionMode != "open" }

// PluginNeedsReview 和同步时的审核门是同一个判断：企业目录安装插件时用它告诉管理员
// 「同步后还要等审核」，不要在两处各写一遍策略。
func PluginNeedsReview(set *store.AppSettings) bool { return pluginNeedsReview(set) }

// localOnly 判断一个包是否只能用本地数据：企业作用域，或者曾经在这里托管过（防依赖混淆：
// 即使管理员后来删掉了作用域，已托管的包名也永远不会去上游找）。
func localOnly(set *store.AppSettings, name string, pkg *store.NpmPackage) bool {
	return InScopes(name, set.CompanyScopes()) || (pkg != nil && pkg.Origin == store.OriginHosted)
}

func localVersion(v *store.NpmVersion) (Version, error) {
	var m map[string]any
	if err := json.Unmarshal(v.Manifest, &m); err != nil {
		return Version{}, fmt.Errorf("%s@%s 的清单损坏：%w", v.Name, v.Version, err)
	}
	out := Version{Version: v.Version, Manifest: m, Integrity: v.Integrity, Shasum: v.Shasum, Time: v.CreatedAt}
	if v.PublishedAt != nil {
		out.Time = *v.PublishedAt
	}
	if v.Deprecated != nil {
		out.Deprecated = *v.Deprecated
	}
	return out, nil
}

// Packument 返回对外可见的包文档。
func (s *Service) Packument(ctx context.Context, name string) (*Packument, error) {
	set, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	pkg, err := s.store.GetPackage(ctx, name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	local, err := s.store.ListVersions(ctx, name, store.StatusPublished)
	if err != nil {
		return nil, err
	}
	var versions []Version
	for _, v := range local {
		lv, err := localVersion(v)
		if err != nil {
			s.log.Warn("跳过损坏的版本", "err", err)
			continue
		}
		versions = append(versions, lv)
	}
	tags := map[string]string{}
	if pkg != nil {
		tags = pkg.DistTags
	}

	if !localOnly(set, name, pkg) && proxying(set) && s.BlockedBy(set, name) == "" {
		doc, err := s.up.Packument(ctx, UpstreamBase(set), name, 0)
		switch {
		case errors.Is(err, ErrUpstreamNotFound):
		case err != nil:
			if len(versions) == 0 {
				return nil, errf(502, "Upstream unavailable: %v", err)
			}
			s.log.Warn("上游不可用，只返回本地已有版本", "pkg", name, "err", err)
		default:
			statuses, err := s.store.VersionStatuses(ctx, name)
			if err != nil {
				return nil, err
			}
			var upstream []Version
			for _, v := range doc.VersionNames() {
				if st, known := statuses[v]; known && st != store.StatusPublished {
					continue
				}
				uv := doc.Version(v)
				if uv == nil || (uv.Parsed.IsPlugin && pluginNeedsReview(set) && statuses[v] != store.StatusPublished) {
					continue
				}
				upstream = append(upstream, Version{Version: v, Manifest: uv.Manifest, Integrity: uv.Integrity, Shasum: uv.Shasum, Time: uv.Time, Deprecated: uv.Parsed.Deprecated})
			}
			versions = MergeVersions(upstream, versions)
			tags = doc.DistTags
		}
	}
	if len(versions) == 0 {
		return nil, ErrNotFound
	}
	return &Packument{Name: name, Versions: versions, DistTags: tags}, nil
}

// VersionFromFile 从 tarball 文件名里取版本号：<去掉作用域的包名>-<版本>.tgz。
func VersionFromFile(name, file string) (string, bool) {
	base := name
	if i := strings.LastIndex(name, "/"); i >= 0 {
		base = name[i+1:]
	}
	v, ok := strings.CutPrefix(file, base+"-")
	if !ok {
		return "", false
	}
	v, ok = strings.CutSuffix(v, ".tgz")
	return v, ok && v != ""
}

// Tarball 打开某个版本的 tarball。企业作用域之外、本地还没有的版本在回源模式下现拉现存。
func (s *Service) Tarball(ctx context.Context, name, version string) (BlobFile, *store.NpmVersion, error) {
	v, err := s.store.GetVersion(ctx, name, version)
	if err == nil {
		if v.Status != store.StatusPublished {
			return nil, nil, ErrNotFound
		}
		f, err := s.blobs.Open(v.BlobKey)
		if err != nil {
			return nil, nil, fmt.Errorf("%s@%s 的 tarball 丢失：%w", name, version, err)
		}
		return f, v, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, nil, err
	}

	set, err := s.settings(ctx)
	if err != nil {
		return nil, nil, err
	}
	pkg, err := s.store.GetPackage(ctx, name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, nil, err
	}
	if localOnly(set, name, pkg) || !proxying(set) || s.BlockedBy(set, name) != "" {
		return nil, nil, ErrNotFound
	}
	base := UpstreamBase(set)
	doc, err := s.up.Packument(ctx, base, name, 0)
	if errors.Is(err, ErrUpstreamNotFound) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, errf(502, "Upstream unavailable: %v", err)
	}
	uv := doc.Version(version)
	if uv == nil {
		// 可能是刚发布的新版本，缓存里还没有
		if doc, err = s.up.Packument(ctx, base, name, -1); err == nil {
			uv = doc.Version(version)
		}
	}
	if uv == nil || (uv.Parsed.IsPlugin && pluginNeedsReview(set)) {
		return nil, nil, ErrNotFound
	}
	// 按需回源的全局并发上限：满员时有界排队，等太久或队列也满才拒绝，避免一个员工令牌
	// 循环请求不同大包/版本就同时拉起任意多个上游下载。已缓存版本在上面已经直接返回，不会走到这里。
	if err := s.onDemand.acquire(ctx, s.MaxOnDemandConcurrency, s.OnDemandWait); err != nil {
		return nil, nil, &Error{
			Status:     503,
			Msg:        fmt.Sprintf("Too many tarballs are being fetched from upstream at the same time (at most %d); retry shortly — npm retries automatically", onDemandLimit(s.MaxOnDemandConcurrency)),
			RetryAfter: onDemandRetryAfter,
		}
	}
	nv, err := s.mirror(ctx, name, uv, store.StatusPublished, nil, false)
	s.onDemand.release()
	if err != nil {
		// 缓存上限等业务拒绝自带状态码（507/503），原样向上传；真正的上游故障按 502。
		var re *Error
		if errors.As(err, &re) {
			return nil, nil, err
		}
		return nil, nil, errf(502, "%v", err)
	}
	f, err := s.blobs.Open(nv.BlobKey)
	return f, nv, err
}

// mirror 下载并记录一个上游版本；已存在时直接返回本地记录。inspect 为 true 时解包做检查（插件与预载根）。
func (s *Service) mirror(ctx context.Context, name string, uv *UpstreamVersion, status string, publisher *int64, inspect bool) (*store.NpmVersion, error) {
	if v, err := s.store.GetVersion(ctx, name, uv.Version); err == nil {
		return v, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	set, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	if rule := s.BlockedBy(set, name); rule != "" {
		return nil, fmt.Errorf("%s is blocked by the dshfind blocklist rule %q", name, rule)
	}
	// 缓存总量上限：只在新增上游内容时检查，且按单个 tarball 的最大可能大小预留，
	// 保证拒绝发生在写盘之前；已缓存/已上架的内容不受影响（不删除已有 blob）。
	if err := s.checkCacheRoom(s.MaxTarball, name+"@"+uv.Version); err != nil {
		return nil, err
	}
	d, err := s.up.FetchTarball(ctx, s.blobs, uv.Tarball, uv.Integrity, uv.Shasum, s.MaxTarball)
	if err != nil {
		return nil, err
	}
	var scan json.RawMessage
	if inspect || uv.Parsed.IsPlugin {
		f, err := s.blobs.Open(d.Key)
		if err != nil {
			return nil, err
		}
		info, err := InspectTarball(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s@%s：%w", name, uv.Version, err)
		}
		inner, err := ParseManifest(info.PackageJSON)
		if err != nil {
			return nil, fmt.Errorf("package.json of %s@%s is not valid JSON", name, uv.Version)
		}
		// 元数据与 tarball 里的清单对不上（manifest confusion）：拒收
		if inner.Name != name || inner.Version != uv.Version {
			return nil, fmt.Errorf("Tarball of %s@%s contains %s@%s, which does not match the upstream metadata", name, uv.Version, inner.Name, inner.Version)
		}
		set, err := s.settings(ctx)
		if err != nil {
			return nil, err
		}
		items := Check(inner, info, d.Size, set.CompanyScopes())
		scan, _ = json.Marshal(items)
		// 自动检查有 LevelFail 的包不能因为上游预载传了 publish=true 就直接上架；
		// 与 Service.Publish 的 open 模式闸门保持一致，先进入待审核。
		if status == store.StatusPublished && slices.ContainsFunc(items, func(i ScanItem) bool { return i.Level == LevelFail }) {
			status = store.StatusPending
		}
	}

	manifest, err := json.Marshal(trimManifest(uv.Manifest))
	if err != nil {
		return nil, err
	}
	nv := &store.NpmVersion{
		Name: name, Version: uv.Version, Manifest: manifest,
		Integrity: d.Integrity, Shasum: d.Shasum, Size: d.Size, BlobKey: d.Key,
		IsPlugin: uv.Parsed.IsPlugin, HasInstallScript: len(uv.Parsed.InstallScripts()) > 0,
		Status: status, Scan: scan, PublisherID: publisher, CreatedAt: uv.Time,
	}
	if nv.CreatedAt.IsZero() {
		nv.CreatedAt = time.Now().UTC()
	}
	if status == store.StatusPublished {
		t := time.Now().UTC().Truncate(time.Millisecond)
		nv.PublishedAt = &t
	}
	if uv.Parsed.Deprecated != "" {
		nv.Deprecated = &uv.Parsed.Deprecated
	}
	pkg := &store.NpmPackage{Name: name, IsPlugin: uv.Parsed.IsPlugin, Title: uv.Parsed.Title(),
		Description: truncateRunes(plainText(uv.Parsed.Description), 1000), Author: truncateRunes(uv.Parsed.Author, 250),
		Homepage: httpURL(uv.Parsed.Homepage), Repository: httpURL(repoURL(uv.Parsed.RepoURL))}
	if err := s.store.EnsureUpstreamPackage(ctx, pkg); err != nil {
		return nil, err
	}
	if uv.Parsed.IsPlugin {
		yes := true
		_ = s.store.UpdatePackageCatalog(ctx, name, store.CatalogPatch{IsPlugin: &yes})
	}
	if err := s.store.InsertMirroredVersion(ctx, nv); err != nil {
		if errors.Is(err, store.ErrExists) {
			return s.store.GetVersion(ctx, name, uv.Version)
		}
		return nil, err
	}
	return nv, nil
}

// checkCacheRoom 判断再写入 incoming 字节是否越过缓存总量上限（MaxCacheBytes）。
// 所有写 blobs 的路径（按需回源、同步预载、发布、离线导入）都在写盘之前调用它：
// 因此拒绝不会留下半写状态，也不会为了腾空间删除已缓存/已上架/审核中的内容。
// incoming 由调用方给：上游回源不知道实际大小，按单个 tarball 上限预留；发布/导入
// 已知道确切字节数。用量会按 Blobs 的周期重扫刷新，多实例共享盘时的低估最多持续
// 一个扫描周期。
func (s *Service) checkCacheRoom(incoming int64, what string) error {
	limit := s.MaxCacheBytes
	if limit <= 0 {
		return nil
	}
	if incoming < 0 {
		incoming = 0
	}
	used := s.blobs.RefreshIfStale()
	if used < limit && used+incoming <= limit {
		return nil
	}
	// 超限后每个请求都拒绝，日志按分钟限频，避免被循环请求刷爆。
	now := time.Now().UnixNano()
	last := s.cacheWarnAt.Load()
	if last == 0 || now-last >= int64(time.Minute) {
		if s.cacheWarnAt.CompareAndSwap(last, now) {
			s.log.Warn("npm tarball 存储达到上限，拒绝新的写入", "used_bytes", used, "limit_bytes", limit, "incoming_bytes", incoming, "what", what)
		}
	}
	return errf(507, "npm tarball storage is full (%d of %d bytes used; %s needs %d more), so it was not written. Already stored versions keep working. Raise DSH_EE_NPM_CACHE_MAX_BYTES or free disk space, then retry", used, limit, what, incoming)
}

// trimManifest 去掉不该存的大字段：readme 在版本文档里没有用，上游个别包会塞进去几 MB。
func trimManifest(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		switch k {
		case "readme", "readmeFilename", "_attachments":
			continue
		}
		out[k] = v
	}
	return out
}

// ---- 发布 ----

// PublishDoc 是 npm publish 发来的请求体。
type PublishDoc struct {
	ID          string                     `json:"_id"`
	Name        string                     `json:"name"`
	DistTags    map[string]string          `json:"dist-tags"`
	Versions    map[string]json.RawMessage `json:"versions"`
	Attachments map[string]struct {
		ContentType string `json:"content_type"`
		Data        string `json:"data"`
		Length      int64  `json:"length"`
	} `json:"_attachments"`
	Readme string `json:"readme"`
}

// Publisher 是发布者的身份与权限。
// ConnectName 是 dsh-ee 生成的 DSH 接入插件在企业作用域下的包名。
const ConnectName = "dsh-connect"

type Publisher struct {
	UserID   int64
	Username string
	// 有能力管理权限（可以替别人发新版本、发布后直接上架以外的事交给审核）
	Manager bool
	// 跳过审核直接上架：只给 dsh-ee 自己生成的包（如 DSH 接入组合包）用。UserID 为 0 表示系统发布。
	AutoPublish bool
}

type PublishResult struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Status  string `json:"status"`
	Created bool   `json:"created"`
}

// decodePublishAttachment 解码 npm publish 里的 base64 tarball。
// 先按 base64 编码长度做上限检查：解码前就拒掉超限附件，避免为必然被拒的请求再分配
// 一份解压后的字节（JSON 解码已经把编码后的字符串留在内存里了）。
func decodePublishAttachment(att string, maxTarball int64) ([]byte, error) {
	if int64(len(att)) > int64(base64.StdEncoding.EncodedLen(int(maxTarball))) {
		return nil, errf(413, "Tarball exceeds %d MB", maxTarball>>20)
	}
	raw, err := base64.StdEncoding.DecodeString(att)
	if err != nil {
		return nil, errf(400, "Tarball is not valid base64")
	}
	return raw, nil
}

// Publish 发布 npm 客户端发来的文档；tarball 在 _attachments 里、base64 编码。
func (s *Service) Publish(ctx context.Context, p Publisher, doc *PublishDoc) (*PublishResult, error) {
	if len(doc.Versions) != 1 || len(doc.Attachments) != 1 {
		return nil, errf(400, "Only one version can be published at a time (exactly one entry in versions and one in _attachments)")
	}
	// 校验都通过之后才解码 base64：包名/版本/归属不合法的请求不带 100 MB 的附件做无用功。
	return s.publish(ctx, p, doc, nil, func() ([]byte, error) {
		var att string
		for _, a := range doc.Attachments {
			att = a.Data
		}
		return decodePublishAttachment(att, s.MaxTarball)
	})
}

// PublishTarball 发布网页上传的 tarball：请求体已经是解码后的 .tgz，直接用它发布，
// 省掉 base64 编码之后再解码产生的两份大内存（单包上限 100 MB）。
func (s *Service) PublishTarball(ctx context.Context, p Publisher, doc *PublishDoc, raw []byte) (*PublishResult, error) {
	if len(doc.Versions) != 1 || len(doc.Attachments) != 0 {
		return nil, errf(400, "Only one version can be published at a time (one entry in versions; the tarball is in the request body)")
	}
	if len(raw) == 0 {
		return nil, errf(400, "Tarball is empty")
	}
	return s.publish(ctx, p, doc, raw, nil)
}

// publish 发布企业作用域里的一个版本：校验 → 存 tarball → 解包检查 → 入库（待审核或直接上架）。
// raw 非空时直接用它；否则调用 decode 拿到 tarball 字节（npm 发布是 base64 附件）。
func (s *Service) publish(ctx context.Context, p Publisher, doc *PublishDoc, raw []byte, decode func() ([]byte, error)) (*PublishResult, error) {
	set, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	name := doc.Name
	scopes := set.CompanyScopes()
	if !ValidPublishName(name) {
		return nil, errf(400, "Invalid package name %q (lowercase letters, digits, and - . _ ~ only, no consecutive dots)", name)
	}
	if !InScopes(name, scopes) {
		return nil, errf(403, "Packages can only be published to the enterprise scope (%s); the package name must be %s/<name>", strings.Join(scopes, ", "), set.Scope)
	}
	// 接入插件由 dsh-ee 自己生成并直接上架，每台电脑都装。员工抢先发一个同名的包就成了它的维护人，
	// 之后还能改它的标签。
	if strings.HasSuffix(name, "/"+ConnectName) && !p.AutoPublish {
		return nil, errf(403, "The name %s is reserved for the DSH integration plugin generated by dsh-ee; choose another name", name)
	}
	var version string
	var meta json.RawMessage
	for v, m := range doc.Versions {
		version, meta = v, m
	}
	if !ValidVersion(version) {
		return nil, errf(400, "Version %q is not valid semver", version)
	}

	pkg, err := s.store.GetPackage(ctx, name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		pkg = nil
	case err != nil:
		return nil, err
	case pkg.Origin != store.OriginHosted:
		return nil, errf(409, "%s is already mirrored locally as an upstream package, so a package with the same name cannot be published in the enterprise scope", name)
	case !ownedBy(pkg, p) && !p.Manager && !p.AutoPublish:
		return nil, errf(403, "%s is maintained by someone else; you cannot publish new versions", name)
	}
	if _, err := s.store.GetVersion(ctx, name, version); err == nil {
		return nil, errf(409, "%s@%s already exists (rejected or unpublished version numbers cannot be reused either); bump the version and publish again", name, version)
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	if raw == nil {
		if raw, err = decode(); err != nil {
			return nil, err
		}
	}
	if int64(len(raw)) > s.MaxTarball {
		return nil, errf(413, "Tarball exceeds %d MB", s.MaxTarball>>20)
	}
	// 发布同样受磁盘总量上限约束：写盘前按确切大小判断，超限拒绝这次发布而不是写满磁盘。
	// 已上架/审核中版本不受影响（不删除、不降级）；发布者本地还有 tarball，清理或调大
	// 上限后可以重试同一条命令（版本号尚未入库）。
	// 这里不按 Has 去重：托管发布每个新版本号的 package.json 必然不同，内容不会与已有 blob 相同。
	if err := s.checkCacheRoom(int64(len(raw)), name+"@"+version); err != nil {
		return nil, err
	}
	d, err := s.blobs.Put(bytes.NewReader(raw), s.MaxTarball)
	if err != nil {
		return nil, err
	}
	var declared struct {
		Dist struct {
			Integrity string `json:"integrity"`
			Shasum    string `json:"shasum"`
		} `json:"dist"`
		GitHead     string `json:"gitHead"`
		NodeVersion string `json:"_nodeVersion"`
		NpmVersion  string `json:"_npmVersion"`
	}
	_ = json.Unmarshal(meta, &declared)
	if declared.Dist.Integrity != "" || declared.Dist.Shasum != "" {
		if err := CheckIntegrity(d, declared.Dist.Integrity, declared.Dist.Shasum); err != nil {
			return nil, errf(400, "Tarball digest does not match the declared digest: %v", err)
		}
	}
	info, err := InspectTarball(bytes.NewReader(raw))
	if err != nil {
		return nil, errf(400, "Cannot unpack tarball: %v", err)
	}
	var inner map[string]any
	if err := json.Unmarshal(info.PackageJSON, &inner); err != nil {
		return nil, errf(400, "package.json in the tarball is not valid JSON")
	}
	m := manifestFromMap(inner)
	if m.Name != name || m.Version != version {
		return nil, errf(400, "package.json in the tarball says %s@%s, which does not match the publish info %s@%s", m.Name, m.Version, name, version)
	}

	// 对外的清单以 tarball 里的 package.json 为准（防止发布元数据与实际内容不一致），
	// 只补上 npm 客户端附带的几个说明字段
	stored := trimManifest(inner)
	for k, v := range map[string]string{"gitHead": declared.GitHead, "_nodeVersion": declared.NodeVersion, "_npmVersion": declared.NpmVersion} {
		if v != "" {
			stored[k] = v
		}
	}
	stored["_npmUser"] = map[string]string{"name": p.Username}
	if r := doc.Readme; r != "" && len(r) <= 256<<10 {
		stored["readme"] = r
	}
	manifest, err := json.Marshal(stored)
	if err != nil {
		return nil, err
	}

	items := Check(m, info, d.Size, scopes)
	scan, _ := json.Marshal(items)
	status := store.StatusPending
	if p.AutoPublish || set.AdmissionMode == "open" && !slices.ContainsFunc(items, func(i ScanItem) bool { return i.Level == LevelFail }) {
		status = store.StatusPublished
	}
	var uid *int64
	if p.UserID > 0 {
		id := p.UserID
		uid = &id
	}
	nv := &store.NpmVersion{
		Name: name, Version: version, Manifest: manifest,
		Integrity: d.Integrity, Shasum: d.Shasum, Size: d.Size, BlobKey: d.Key,
		IsPlugin: m.IsPlugin, HasInstallScript: len(m.InstallScripts()) > 0,
		Status: status, Scan: scan, PublisherID: uid,
	}
	if status == store.StatusPublished {
		t := time.Now().UTC().Truncate(time.Millisecond)
		nv.PublishedAt = &t
	}
	tags := map[string]string{}
	for tag, v := range doc.DistTags {
		if v == version && validTag(tag) {
			tags[tag] = v
		}
	}
	if len(tags) == 0 {
		tags["latest"] = version
	}
	catalog := catalogFromManifest(m)
	if pkg != nil && pkg.IsPlugin {
		yes := true
		catalog.IsPlugin = &yes
	}
	created, err := s.store.PublishHosted(ctx, &store.NpmPackage{Name: name, Origin: store.OriginHosted, OwnerID: uid}, nv, tags, catalog)
	if errors.Is(err, store.ErrExists) {
		return nil, errf(409, "%s@%s is being published concurrently; try again later", name, version)
	}
	if err != nil {
		return nil, err
	}
	return &PublishResult{Name: name, Version: version, Status: status, Created: created}, nil
}

// catalogFromManifest 从清单派生能力市场的展示信息。
func catalogFromManifest(m *Manifest) store.CatalogPatch {
	title := truncateRunes(m.Title(), 250)
	desc := truncateRunes(plainText(m.Description), 1000)
	author := truncateRunes(m.Author, 250)
	home := httpURL(m.Homepage)
	repo := httpURL(repoURL(m.RepoURL))
	p := store.CatalogPatch{Title: &title, Description: &desc, Author: &author, Homepage: &home, Repository: &repo}
	if slices.Contains(Categories, m.EE.Category) {
		p.Category = &m.EE.Category
	}
	if slices.Contains(Kinds, m.EE.Kind) {
		p.Kind = &m.EE.Kind
	}
	if icon := iconURL(m.EE.Icon); icon != "" {
		p.Icon = &icon
	}
	if m.IsPlugin {
		yes := true
		p.IsPlugin = &yes
	}
	return p
}

// httpURL 只保留 http(s) 地址（与 DSH 索引读端的仓库地址同一口径：无凭据、无 query / fragment）。
func httpURL(raw string) string {
	u := webURL(raw)
	if u == nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	return u.String()
}

// iconURL 是图标地址：允许 query（GitHub 头像是 …?s=96），不允许凭据与 fragment。
func iconURL(raw string) string { return iconURLFor(raw, "") }

// iconURLFor 按 DSH 插件市场索引读端的规则保留图标：
// 只允许 https，或与索引同源的 http；否则整个索引会被 DSH 拒收。
func iconURLFor(raw, base string) string {
	u := webURL(raw)
	if u == nil || u.Fragment != "" {
		return ""
	}
	if u.Scheme == "https" {
		return u.String()
	}
	if u.Scheme == "http" {
		b, err := url.Parse(base)
		if err == nil && b.Scheme == "http" && b.Host == u.Host {
			return u.String()
		}
	}
	return ""
}

func webURL(raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || len(u.String()) > 500 {
		return nil
	}
	return u
}

// repoURL 把 git+https://…/x.git、github:owner/repo 之类的写法转成网页地址。
func repoURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if rest, ok := strings.CutPrefix(raw, "github:"); ok {
		raw = "https://github.com/" + rest
	} else if !strings.Contains(raw, ":") && strings.Count(raw, "/") == 1 {
		raw = "https://github.com/" + raw
	}
	raw = strings.TrimPrefix(raw, "git+")
	if rest, ok := strings.CutPrefix(raw, "git://"); ok {
		raw = "https://" + rest
	}
	if rest, ok := strings.CutPrefix(raw, "ssh://git@"); ok {
		raw = "https://" + rest
	}
	return strings.TrimSuffix(raw, ".git")
}

var tagChars = func(r rune) bool {
	return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.')
}

// validTag：dist-tag 不能是合法的版本范围（npm 的规则），这里再限制成简单字符。
func validTag(tag string) bool {
	if tag == "" || len(tag) > 64 || strings.IndexFunc(tag, tagChars) >= 0 {
		return false
	}
	return ResolveRange(tag, []string{"0.0.0"}, nil) == "" && !ValidVersion(tag)
}

// ---- 已托管包的维护：dist-tag 与弃用 ----

// hostedForWrite 取一个可以由 p 修改的托管包。
func (s *Service) hostedForWrite(ctx context.Context, p Publisher, name string) (*store.NpmPackage, error) {
	pkg, err := s.store.GetPackage(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if pkg.Origin != store.OriginHosted {
		return nil, errf(403, "%s is not an enterprise-hosted package", name)
	}
	if !ownedBy(pkg, p) && !p.Manager {
		return nil, errf(403, "%s is maintained by someone else", name)
	}
	return pkg, nil
}

// ownedBy 报告包是不是 p 维护的。没有维护人的包（后台任务发布的接入插件）不属于任何员工，
// 只有管理员能动：按「没人维护就谁都能发」处理的话，每台电脑都装的接入插件人人可改。
func ownedBy(pkg *store.NpmPackage, p Publisher) bool {
	return pkg.OwnerID != nil && *pkg.OwnerID == p.UserID
}

// SetDistTag 设置或删除（version 为空）一个 dist-tag。
// 读改写必须和 PublishHosted 抢同一把 npm_packages 行锁（store.UpdatePackageDistTags）：
// 先 GetPackage 读旧 map 再整表写回的话，会和并发的发布事务交错——发布刚把 latest 指向
// 新版本，这边又在锁外用旧 map 覆盖回去；反过来用户刚设的标签也会被发布丢掉。
func (s *Service) SetDistTag(ctx context.Context, p Publisher, name, tag, version string) (map[string]string, error) {
	if _, err := s.hostedForWrite(ctx, p, name); err != nil {
		return nil, err
	}
	if !validTag(tag) {
		return nil, errf(400, "Invalid tag %q", tag)
	}
	if version == "" && tag == "latest" {
		return nil, errf(400, "The latest tag cannot be removed")
	}
	if version != "" {
		if _, err := s.store.GetVersion(ctx, name, version); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, errf(404, "%s@%s does not exist", name, version)
			}
			return nil, err
		}
	}
	tags, err := s.store.UpdatePackageDistTags(ctx, name, func(tags map[string]string) (map[string]string, error) {
		if version == "" {
			delete(tags, tag)
		} else {
			tags[tag] = version
		}
		return tags, nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return tags, nil
}

// Deprecate 按 npm deprecate 发来的文档更新各版本的弃用说明。
func (s *Service) Deprecate(ctx context.Context, p Publisher, name string, versions map[string]json.RawMessage) (int, error) {
	if _, err := s.hostedForWrite(ctx, p, name); err != nil {
		return 0, err
	}
	existing, err := s.store.ListVersions(ctx, name)
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, v := range existing {
		raw, ok := versions[v.Version]
		if !ok {
			continue
		}
		var body struct {
			Deprecated *string `json:"deprecated"`
		}
		if json.Unmarshal(raw, &body) != nil {
			continue
		}
		var want *string
		if body.Deprecated != nil && *body.Deprecated != "" {
			msg := truncateRunes(*body.Deprecated, 1000)
			want = &msg
		}
		if (want == nil) == (v.Deprecated == nil) && (want == nil || *want == *v.Deprecated) {
			continue
		}
		if err := s.store.SetVersionDeprecated(ctx, name, v.Version, want); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

// ---- 审核 ----

// Review 处理审核动作。version 为空时作用于整个包（下架 / 恢复）。
func (s *Service) Review(ctx context.Context, reviewer int64, name, version, action, note string) (int64, error) {
	var from []string
	var to string
	switch action {
	case "approve":
		from, to = []string{store.StatusPending}, store.StatusPublished
	case "reject":
		from, to = []string{store.StatusPending}, store.StatusRejected
	case "unpublish":
		from, to = []string{store.StatusPublished, store.StatusPending}, store.StatusUnpublished
	case "restore":
		from, to = []string{store.StatusUnpublished, store.StatusRejected}, store.StatusPublished
	default:
		return 0, errf(400, "Unknown review action %q", action)
	}
	if (action == "reject" || action == "unpublish") && strings.TrimSpace(note) == "" {
		return 0, errf(400, "A reason is required for reject and unpublish")
	}
	if version == "" && (action == "approve" || action == "reject") {
		return 0, errf(400, "A version must be specified for review")
	}
	// 整包恢复只恢复上过架的版本。否则被驳回的、还没审就随整包下架的版本会跟着一起上架，
	// latest 也会指到没人审过的版本上；这些版本要逐个恢复，那是对这一个版本的决定。
	wasLive := action == "restore" && version == ""
	n, err := s.store.SetVersionStatus(ctx, name, version, from, to, reviewer, truncateRunes(note, 1000), wasLive)
	if err != nil {
		return 0, err
	}
	if n == 0 && wasLive {
		return 0, errf(409, "This package has no previously published version to restore; restore rejected or never-reviewed versions one by one")
	}
	if n == 0 {
		return 0, errf(409, "No version is in a state where it can be %s", map[string]string{"approve": "approved", "reject": "rejected", "unpublish": "unpublished", "restore": "restored"}[action])
	}
	return n, nil
}

// Open 打开任意状态版本的 tarball（审核时下载查看用，调用方负责权限）。
func (s *Service) Open(v *store.NpmVersion) (io.ReadCloser, error) { return s.blobs.Open(v.BlobKey) }
