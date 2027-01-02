// dsh-ee 服务端入口。
package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"github.com/hikariming/dsh-ee/server/internal/datahub"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/api"
	"github.com/hikariming/dsh-ee/server/internal/config"
	"github.com/hikariming/dsh-ee/server/internal/extension"
	"github.com/hikariming/dsh-ee/server/internal/kb"
	"github.com/hikariming/dsh-ee/server/internal/lease"
	"github.com/hikariming/dsh-ee/server/internal/registry"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/tracing"
	"github.com/hikariming/dsh-ee/server/internal/webui"
)

// version 由构建时 -ldflags "-X main.version=…" 写入。
var version = "dev"

func main() {
	// version / help / 其他子命令都交给 runCLI；它同时负责解析全局 --lang（见 cli_i18n.go）。
	if handled, code := runCLI(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	// PDF 文字抽取放到隔离子进程里做：恶意 PDF 的压缩放大只能炸子进程，不会把服务进程 OOM 掉。
	kb.EnablePDFIsolation()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("启动失败", "err", err)
		os.Exit(1)
	}
}

// instanceID 返回本实例稳定的作业归属标识：主机名 + 监听地址。
// 同一实例重启后不变，能认出本实例上次崩溃遗留的 running 同步任务；
// 不同实例/不同容器（主机名不同）之间也不会撞车。不用 lease.OwnerID：
// 它带 PID 与随机串，重启后认不出自己。
func instanceID(addr string) string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "unknown"
	}
	if len(host) > 64 {
		host = host[:64]
	}
	if len(addr) > 80 {
		addr = addr[:80]
	}
	return host + "/" + addr
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.SecretKeyCreated {
		log.Warn("没有设置 DSH_EE_SECRET_KEY，已生成主密钥；请把它和数据库一起备份，丢了就解不开已保存的凭据", "file", cfg.SecretKeyFile)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdownTracing, err := tracing.Setup(ctx, tracing.Config{
		Endpoint:    cfg.OTLPEndpoint,
		ServiceName: cfg.OTELServiceName,
		Version:     version,
		SampleRatio: cfg.OTELSampleRatio,
	})
	if err != nil {
		return fmt.Errorf("初始化链路追踪: %w", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTracing(closeCtx); err != nil {
			log.Warn("关闭链路追踪失败", "err", err)
		}
	}()
	if cfg.OTLPEndpoint != "" {
		log.Info("链路追踪已启用", "service", cfg.OTELServiceName, "sample_ratio", cfg.OTELSampleRatio)
	}
	if cfg.SlowRequestThreshold > 0 {
		log.Info("慢请求日志已启用", "threshold_ms", cfg.SlowRequestThreshold.Milliseconds())
	}

	var s3Blobs *registry.Blobs
	if cfg.S3Bucket != "" {
		s3Blobs, err = registry.NewS3Blobs(ctx, registry.S3Config{
			Endpoint:  cfg.S3Endpoint,
			Bucket:    cfg.S3Bucket,
			Region:    cfg.S3Region,
			Prefix:    cfg.S3Prefix,
			AccessKey: cfg.S3AccessKey,
			SecretKey: cfg.S3SecretKey,
		})
		if err != nil {
			return fmt.Errorf("初始化对象存储: %w", err)
		}
		log.Info("npm blob 对象存储已启用", "bucket", cfg.S3Bucket, "region", cfg.S3Region, "prefix", cfg.S3Prefix)
	}

	st, err := openStore(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return err
	}
	// #213 的迁移把存量上游的 api_key_origin 写成空串：这些 key 在改址守卫上线前
	// 可能已被发往新地址，读取侧无法判定所以不阻断。启动时提示一次（管理端列表也会
	// 标出），管理员重填一次 key 即补上绑定 origin。只告警，不阻塞启动。
	warnProvidersMissingKeyOrigin(ctx, st, log)
	// 云 runtime 试点被关掉 / 配置被移除，但库里还有云电脑或待回收沙箱：没有 provider 时回收器不启动，
	// 这些 OpenSandbox 沙箱不会自动休眠或回收，会持续计费。启动时提示一次，只告警、不阻断启动。
	warnCloudRuntimeWithoutProvider(ctx, st, log, cfg.Runtime.Provider != nil)
	// 多实例后台任务租约：周期任务每轮先抢一条数据库租约，只有 leader 实例执行。
	// 默认开启，单实例也安全；优雅停机时释放，进程崩溃时靠 TTL 到期让其他实例接管。
	leases := lease.New(st, lease.OwnerID(cfg.Addr), cfg.BackgroundLease, cfg.BackgroundLeaseTTL, log)
	if leases.Enabled() {
		log.Info("后台任务租约已启用（多实例下同一周期任务只有一个实例执行）", "owner", leases.Owner(), "ttl", cfg.BackgroundLeaseTTL)
	} else {
		log.Info("后台任务租约已关闭：每个实例都会执行周期任务，请确认是单实例部署", "env", "DSH_EE_BACKGROUND_LEASE")
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := leases.Close(closeCtx); err != nil {
			log.Warn("释放后台任务租约失败", "err", err)
		}
	}()

	created, err := api.Bootstrap(ctx, st, cfg.BootstrapAdmin, cfg.BootstrapAdminPassword)
	if err != nil {
		return err
	}
	initCode := ""
	if created {
		log.Info("已创建初始管理员", "username", cfg.BootstrapAdmin)
	} else if n, _ := st.CountUsers(ctx); n == 0 {
		initCode = api.NewInitCode()
		log.Warn("还没有管理员：用浏览器打开 dsh-ee，凭初始化码创建第一个管理员", "init_code", initCode)
		fmt.Fprintf(os.Stderr, "\n  dsh-ee 首次初始化码：%s\n  用浏览器打开 dsh-ee，按提示创建管理员。\n\n", initCode)
	}
	// 库里的设置（例如手工改库写进的非法嵌入来源）在启动时就校验；不合法直接拒绝启动。
	if err := api.ValidateStoredSettings(ctx, st); err != nil {
		return err
	}

	box, err := secret.NewBox(cfg.SecretKey)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return fmt.Errorf("创建数据目录 %s: %w", cfg.DataDir, err)
	}
	if err := st.FailRunningJobs(ctx, instanceID(cfg.Addr)); err != nil {
		return err
	}
	// 数据中台：开不起来时只关掉这一块，其余照常
	var dataHub *datahub.Hub
	dataErr := ""
	if cfg.DataDSN != "" {
		if dataHub, err = api.OpenDataHub(ctx, st, box, cfg.DataDSN, cfg.DataReadDSN); err != nil {
			log.Warn("数据中台没有开起来", "err", err)
			dataErr = "数据中台没有开起来：" + err.Error()
		} else if dataHub.ReadErr != "" {
			log.Warn("数据中台的只读账号不可用，数据集暂时不能查", "reason", dataHub.ReadErr)
		}
	}
	// 扩展签名：环境变量里的公钥只在启动时读（库里的信任根改完立即生效）。
	// 配了强制签名却一把受信任公钥都没有时只警告、不拒绝启动：管理员可以先起服务，再用
	// /api/admin/signing-keys 加公钥。
	extKeys, err := extensionTrustedKeys(cfg)
	if err != nil {
		return err
	}
	dbKeys, err := st.ListTrustedSigningKeys(ctx)
	if err != nil {
		return fmt.Errorf("读扩展签名信任根：%w", err)
	}
	// 只数现在能用的：撤销的、valid_from 还没到的不算
	usable := 0
	now := time.Now().UTC()
	for _, k := range dbKeys {
		if k.RevokedAt == nil && !now.Before(k.ValidFrom) {
			usable++
		}
	}
	if cfg.ExtensionRequireSignature || len(extKeys) > 0 || len(dbKeys) > 0 {
		log.Info("扩展签名策略", "require_signature", cfg.ExtensionRequireSignature,
			"env_keys", len(extKeys), "trusted_keys", usable)
	}
	if msg := extensionSigningWarning(cfg.ExtensionRequireSignature, len(extKeys), usable); msg != "" {
		log.Warn(msg)
	}
	// CSP 的 script-src 要用 index.html 内联脚本的哈希（首屏主题脚本）；从嵌入的构建产物
	// 实际下发的那份 HTML 里算，构建变化时不会失效。
	inlineScriptHashes := webui.InlineScriptHashes()
	_, embeddedWeb := webui.IndexHTML()
	srv := api.New(st, box, api.Options{
		CookieSecure:      cfg.CookieSecure,
		SessionTTL:        cfg.SessionTTL,
		Version:           version,
		InitCode:          initCode,
		Web:               webui.Handler(),
		DataDir:           cfg.DataDir,
		Blobs:             s3Blobs,
		Runtime:           cfg.Runtime,
		Workflow:          cfg.Workflow,
		WorkflowHTTPHosts: cfg.WorkflowHTTPHosts,
		PublicURL:         cfg.PublicURL,
		TrustedProxies:    cfg.TrustedProxies,
		CORSOrigins:       cfg.CORSOrigins,
		Addr:              cfg.Addr,
		InstanceID:        instanceID(cfg.Addr),
		AdminModeUnit:     cfg.AdminModeUnit,
		// 旧令牌 scope 收敛（DSH_EE_RESTRICT_LEGACY_TOKEN_SCOPES）；默认关闭，不破坏现有客户端
		RestrictLegacyTokenScopes: cfg.RestrictLegacyTokenScopes,
		// 刷新令牌（DSH_EE_REFRESH_TOKENS，docs/token-lifecycle.md §3）；默认关闭
		RefreshTokens:    cfg.RefreshTokens,
		RefreshAccessTTL: cfg.RefreshAccessTTL,
		RefreshTokenTTL:  cfg.RefreshTokenTTL,
		RefreshFamilyTTL: cfg.RefreshFamilyTTL,
		RefreshGrace:     cfg.RefreshGrace,
		// DeepSeek Chatbot 选项（DSH_EE_SAFETY_CHECK / DSH_EE_CHAT_TITLE）；默认都不注入
		SafetyCheckLevel:          cfg.SafetyCheck,
		ChatTitle:                 cfg.ChatTitle,
		DataHub:                   dataHub,
		DataHubErr:                dataErr,
		DemoSite:                  demoSite(cfg),
		ExtensionTrustedKeys:      extKeys,
		ExtensionRequireSignature: cfg.ExtensionRequireSignature,
		EmbedOrigins:              cfg.EmbedOrigins,
		EmbedCrossSite:            cfg.EmbedCrossSite,
		EmbedSessionTTL:           cfg.EmbedSessionTTL,
		// 内容安全策略：默认 enforce（内置基线策略）；DSH_EE_CSP=off 可回滚到只加 frame-ancestors
		CSP:                   cfg.CSP,
		CSPReportURI:          cfg.CSPReportURI,
		CSPInlineScriptHashes: inlineScriptHashes,
		// DeepSeek 工具代理（DSH_EE_DEEPSEEK_PROVIDER）：Files / ASR / TTS 用哪个模型上游
		DeepSeekProvider: cfg.DeepSeekProvider,
		// 是否放开普通员工调用 DeepSeek 文件/工具接口（默认只允许管理员与机器人）
		DeepSeekToolsAllowEmployee: cfg.DeepSeekToolsAllowEmployee,
		// 每令牌的 /v1、/beta 与 /mcp 请求数；默认 60，可用 DSH_EE_RATE_LIMIT 调整或关闭
		RateLimitPerMinute: cfg.RateLimitPerMinute,
		// 每令牌的 /npm 请求数；默认 0 = 关闭，DSH_EE_NPM_RATE_LIMIT 按需开启（与上面分开计数）
		NpmRateLimitPerMinute: cfg.NpmRateLimitPerMinute,
		// npm 缓存（tarball blobs）总字节上限；默认 0 = 不限，DSH_EE_NPM_CACHE_MAX_BYTES 按需开启
		NpmCacheMaxBytes: cfg.NpmCacheMaxBytes,
		// 按需回源并发闸门：默认 16 个名额，满员排队最多 60s 后 503（DSH_EE_NPM_FETCH_*）
		NpmFetchConcurrency:  cfg.NpmFetchConcurrency,
		NpmFetchQueueTimeout: npmFetchQueueTimeout(cfg.NpmFetchQueueTimeout),
		// API 客户端 client_credentials 每 IP 每分钟签发次数；默认 120，可用 DSH_EE_CLIENT_TOKEN_PER_MINUTE 调整或关闭
		ClientTokenPerMinute: cfg.ClientTokenPerMinute,
		// 设了额度的账号同时在途的 LLM 请求数；默认 8，可用 DSH_EE_LLM_MAX_INFLIGHT_PER_USER 调整或关闭
		LLMMaxInflightPerUser: cfg.LLMMaxInflightPerUser,
		// FIM / Chat Prefix 只转发给这个 vendor=deepseek 的启用上游；留空自动挑唯一一个
		DeepSeekBetaProvider:   cfg.DeepSeekBetaProvider,
		LoginIPLimit:           cfg.LoginIPLimit,
		LoginIPWindow:          cfg.LoginIPWindow,
		Metrics:                cfg.Metrics,
		AuditWebhookURL:        cfg.AuditWebhookURL,
		AuditWebhookSecret:     cfg.AuditWebhookSecret,
		AuditWebhookBackfill:   cfg.AuditWebhookBackfill,
		SlowRequestThreshold:   cfg.SlowRequestThreshold,
		EmbedMintPerMinute:     cfg.EmbedMintPerMinute,
		EmbedExchangePerMinute: cfg.EmbedExchangePerMinute,

		// 企业目录（directory.go）：tarball 来源的主机白名单
		DirectoryTarballHosts: cfg.DirectoryTarballHosts,
		// 多实例后台任务租约；后台循环与清理任务共用同一个租约执行器
		BackgroundLeases: leases,
	}, log)
	if cfg.CSP == config.CSPOff {
		// 显式回滚到旧行为：完整策略关闭，只保留 frame-ancestors 嵌入收口。
		log.Info("内容安全策略已关闭（DSH_EE_CSP=off），只保留 frame-ancestors 嵌入收口")
		if cfg.CSPReportURI != "" {
			log.Warn("设置了 DSH_EE_CSP_REPORT_URI 但 DSH_EE_CSP=off：报告地址不会生效")
		}
	} else {
		log.Info("内容安全策略已启用", "mode", cfg.CSP, "inline_script_hashes", len(inlineScriptHashes), "report_uri", cfg.CSPReportURI)
		if cfg.CSP == config.CSPEnforce && len(inlineScriptHashes) == 0 && !embeddedWeb {
			log.Warn("CSP=enforce（未设置 DSH_EE_CSP 时的默认）但没有内联脚本哈希：本二进制没有嵌入前端，HTML 不由本进程提供；若前端另有部署，请只在该层开 CSP")
		}
	}
	if cfg.RateLimitPerMinute > 0 {
		log.Info("已启用公开协议面限流", "per_minute_per_token", cfg.RateLimitPerMinute, "count_store", "database")
	} else {
		log.Warn("公开协议面限流已关闭", "reason", "DSH_EE_RATE_LIMIT=0/off")
	}
	if cfg.NpmRateLimitPerMinute > 0 {
		log.Info("已启用 npm 源限流", "per_minute_per_token", cfg.NpmRateLimitPerMinute, "count_store", "database")
	} else {
		log.Info("npm 源限流未开启（默认）", "hint", "需要时设置 DSH_EE_NPM_RATE_LIMIT")
	}
	if cfg.NpmCacheMaxBytes > 0 {
		log.Info("npm 缓存总量上限已启用", "max_bytes", cfg.NpmCacheMaxBytes, "behavior", "超限拒绝新的写盘（回源/发布/导入），已缓存内容照常可读")
	} else {
		log.Info("npm 缓存总量上限未开启（默认）", "hint", "需要时按数据盘容量设置 DSH_EE_NPM_CACHE_MAX_BYTES")
	}
	log.Info("npm 按需回源并发闸门", "concurrency", cfg.NpmFetchConcurrency, "queue_timeout", cfg.NpmFetchQueueTimeout.String())

	go sweepSessions(ctx, st, log, leases)
	go sweepEmbed(ctx, st, log, leases)
	go srv.RunBackground(ctx)

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// 不设 WriteTimeout：流式回答可能持续数分钟
	}
	httpSrv.RegisterOnShutdown(srv.CloseStreams)
	errCh := make(chan error, 1)
	go func() {
		log.Info("dsh-ee 已启动", "addr", cfg.Addr, "version", version)
		errCh <- httpSrv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("正在关闭")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := httpSrv.Shutdown(shutdownCtx)
		srv.WaitWorkflows(shutdownCtx)
		return err
	}
	return nil
}

// providerOriginCounter 是启动告警需要的查询能力；生产实现是 *store.Store。
// 抽成接口是为了不起服务也能测告警逻辑（见 provider_origin_warn_test.go）。
type providerOriginCounter interface {
	CountProvidersMissingKeyOrigin(ctx context.Context) (int, []string, error)
}

// warnProvidersMissingKeyOrigin 在开始服务前提示缺少 api_key_origin 绑定的历史上游。
// 每次启动只打一条 Warn，不阻塞启动：这类记录是否真的被改过目的地无法从库里判定，
// 拒绝启动会把所有升级前的部署挡在门外；先让管理员看见，重填 key 后自然收敛。
func warnProvidersMissingKeyOrigin(ctx context.Context, st providerOriginCounter, log *slog.Logger) {
	n, names, err := st.CountProvidersMissingKeyOrigin(ctx)
	if err != nil {
		log.Warn("统计缺少 API Key 绑定 origin 的上游失败", "err", err)
		return
	}
	if n == 0 {
		return
	}
	log.Warn("发现缺少 API Key 绑定 origin 的历史上游：升级后请为这些上游重填一次 API Key（即使地址未变）以写入绑定 origin 并完成校验",
		"count", n, "providers", names)
}

// openStore 连接数据库；连不上时在 DBWait 内每 3 秒重试一次。
func openStore(ctx context.Context, cfg *config.Config, log *slog.Logger) (*store.Store, error) {
	deadline := time.Now().Add(cfg.DBWait)
	for {
		st, err := store.Open(ctx, cfg.DSN)
		if err == nil {
			return st, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil, fmt.Errorf("连接数据库: %w", err)
		}
		log.Warn("数据库还没就绪，3 秒后重试", "err", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// 清理任务的租约名；与 internal/api 里的周期任务共用 background_leases 表，不要改名。
const (
	leaseSweepSessions = "sessions.sweep"
	leaseSweepEmbed    = "embed.sweep"
)

// sweepSessions 每小时清理过期会话与设备码（多实例下只有 leader 执行）。
func sweepSessions(ctx context.Context, st *store.Store, log *slog.Logger, leases *lease.Runner) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			leases.Run(ctx, leaseSweepSessions, func(ctx context.Context) {
				if n, err := st.DeleteExpiredSessions(ctx); err != nil {
					log.Warn("清理过期会话失败", "err", err)
				} else if n > 0 {
					log.Info("已清理过期会话", "count", n)
				}
				if n, err := st.DeleteExpiredEmbedSessions(ctx); err != nil {
					log.Warn("清理过期嵌入会话失败", "err", err)
				} else if n > 0 {
					log.Info("已清理过期嵌入会话", "count", n)
				}
				if _, err := st.DeleteExpiredAgentConfirms(ctx); err != nil {
					log.Warn("清理过期确认码失败", "err", err)
				}
				if n, err := st.DeleteExpiredDeviceCodes(ctx); err != nil {
					log.Warn("清理过期设备码失败", "err", err)
				} else if n > 0 {
					log.Info("已清理过期设备码", "count", n)
				}
				// MCP 写确认记录（docs/plugins.md §7.5）：过期一天后回收，决定本身已经记在审计里。
				if err := st.PurgeWriteConfirmations(ctx); err != nil {
					log.Warn("清理过期写确认记录失败", "err", err)
				}
				// 刷新令牌（docs/token-lifecycle.md）：清掉宽限已过的重放密文（明文窗口尽量短）；
				// 过期且已轮换/吊销的 refresh 记录保留 30 天后删除，access token 的记录不受影响。
				if n, err := st.ClearRefreshSuccessors(ctx, time.Now().Add(-time.Hour)); err != nil {
					log.Warn("清理刷新令牌重放密文失败", "err", err)
				} else if n > 0 {
					log.Info("已清理刷新令牌重放密文", "count", n)
				}
				if n, err := st.DeleteExpiredRefreshTokens(ctx, time.Now().Add(-30*24*time.Hour)); err != nil {
					log.Warn("清理过期刷新令牌失败", "err", err)
				} else if n > 0 {
					log.Info("已清理过期刷新令牌", "count", n)
				}
			})
		}
	}
}

// sweepEmbed 启动时清理一次、之后每分钟清理过期的一次性状态（embed code、网页登录链接、
// 开始使用接入码、OIDC state）与限流窗口。
// 这些状态 TTL 最短只有 60 秒，靠每小时的总清理太慢；DELETE 条件相同，多实例重复执行也是幂等的
// （过期判断本身在读取/消费时做，清理只回收空间），这里仍走租约：只有 leader 执行，省掉多份无意义的写。
func sweepEmbed(ctx context.Context, st *store.Store, log *slog.Logger, leases *lease.Runner) {
	clean := func(ctx context.Context) {
		if n, err := st.DeleteExpiredEmbedCodes(ctx); err != nil {
			log.Warn("清理过期嵌入 code 失败", "err", err)
		} else if n > 0 {
			log.Info("已清理过期嵌入 code", "count", n)
		}
		// 多实例共享的一次性状态（web link / 接入码 / OIDC state），见 store/ephemeral.go。
		if n, err := st.PurgeExpiredEphemeralStates(ctx); err != nil {
			log.Warn("清理过期一次性状态失败", "err", err)
		} else if n > 0 {
			log.Info("已清理过期一次性状态", "count", n)
		}
		// 只保留当前及以后的窗口；上一分钟的限流行已经没用了。
		if n, err := st.DeleteOldEmbedRates(ctx, time.Now().UTC().Truncate(time.Minute)); err != nil {
			log.Warn("清理嵌入限流窗口失败", "err", err)
		} else if n > 0 {
			log.Info("已清理嵌入限流窗口", "count", n)
		}
		// 公开协议面（/v1 与 /mcp）的共享限流窗口同样是每分钟一行，只保留当前窗口。
		// 线上窗口固定 1 分钟；判定不依赖清理任务，清理只回收空间。
		if n, err := st.DeleteOldSharedRateLimits(ctx, time.Now().UTC().Truncate(time.Minute)); err != nil {
			log.Warn("清理共享限流窗口失败", "err", err)
		} else if n > 0 {
			log.Info("已清理共享限流窗口", "count", n)
		}
		// 设备码 / 客户端换令牌的按 IP 窗口同样是每分钟一个活动窗口；多留 10 分钟再回收，
		// 避免和正在使用的窗口边界抢清理。
		if n, err := st.DeleteOldIPRateLimits(ctx, time.Now().UTC().Add(-10*time.Minute).Truncate(time.Millisecond)); err != nil {
			log.Warn("清理按 IP 限流窗口失败", "err", err)
		} else if n > 0 {
			log.Info("已清理按 IP 限流窗口", "count", n)
		}
	}
	leases.Run(ctx, leaseSweepEmbed, clean)
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			leases.Run(ctx, leaseSweepEmbed, clean)
		}
	}
}

// demoSite 把配置里的演示站开关转成服务端选项；没开时返回 nil。
func demoSite(cfg *config.Config) *api.DemoSite {
	if !cfg.DemoMode {
		return nil
	}
	return &api.DemoSite{Username: cfg.BootstrapAdmin, Password: cfg.BootstrapAdminPassword, Reset: cfg.DemoReset, ResetEvery: cfg.DemoResetEvery, VideoDir: cfg.DemoVideoDir, StatsFile: cfg.DemoStatsFile}
}

// extensionTrustedKeys 读环境变量里受信任的签名公钥（只读兼容来源）。
// 主要来源是库里的信任根（/api/admin/signing-keys）；这里只负责启动时读一份 env 的。
func extensionTrustedKeys(cfg *config.Config) ([]ed25519.PublicKey, error) {
	if cfg.ExtensionTrustedKeys == "" {
		return nil, nil
	}
	keys, err := extension.LoadPublicKeys(cfg.ExtensionTrustedKeys)
	if err != nil {
		return nil, fmt.Errorf("DSH_EE_EXTENSION_TRUSTED_KEYS: %w", err)
	}
	return keys, nil
}

// extensionSigningWarning 返回启动时要提醒的签名配置问题：配了强制验证签名，但库和
// 环境变量里都还没有受信任公钥——这时任何扩展都装不了。不拒绝启动，先用管理 API 加公钥即可。
func extensionSigningWarning(require bool, envKeys, dbKeys int) string {
	if require && envKeys+dbKeys == 0 {
		return "配了 DSH_EE_EXTENSION_REQUIRE_SIGNATURE=1，但还没有受信任的签名公钥：现在所有扩展都会被拒绝安装；先用 /api/admin/signing-keys 加公钥，或设 DSH_EE_EXTENSION_TRUSTED_KEYS"
	}
	return ""
}

// npmFetchQueueTimeout 把配置的排队时长转成 api.Options 的口径：配置 0 表示不排队，
// 而 Options 里 0 表示用默认值，所以映射成负数。
func npmFetchQueueTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return -1
	}
	return d
}
