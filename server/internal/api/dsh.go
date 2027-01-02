package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/mcp"
	"github.com/hikariming/dsh-ee/server/internal/rbac"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 给员工本机 DSH 用的接口：技能目录（/api/dsh/…）与企业连接的 MCP 网关（/mcp）。
// 用接入令牌（ee_npm_…，接入指南里生成）或 API key（sk-ee-…）认证。

// dshPrincipal 识别 DSH 带来的令牌，并按入口检查 hub / connections scope。
func (s *Server) dshPrincipal(w http.ResponseWriter, r *http.Request) (*Principal, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "企业账号登录已失效，在对话框输入 /ee-login 重新登录", "code": tokenInvalid})
		return nil, false
	}
	p, err := s.resolveBearer(r.Context(), token, s.clientIP(r), r.Header.Get("X-DshEE-Client"), r.Header.Get("X-DshEE-Host"))
	if err != nil {
		var be bearerError
		if errors.As(err, &be) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="dsh-ee"`)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "企业账号登录已失效，在对话框输入 /ee-login 重新登录", "code": string(be)})
		} else {
			s.internalErr(w, r, err)
		}
		return nil, false
	}
	required := rbac.ScopeHub
	if r.URL.Path == "/mcp" {
		required = rbac.ScopeConnections
	}
	if !p.Scopes.Has(required) || !p.Access.Has(rbac.PortalView) {
		writeErr(w, http.StatusForbidden, "你的账号没有使用工作台的权限")
		return nil, false
	}
	return p, true
}

func (s *Server) dshAuth(w http.ResponseWriter, r *http.Request) (viewer, bool) {
	v, _, ok := s.dshViewer(w, r)
	return v, ok
}

// dshViewer 同 dshAuth，并返回主体（Agent 工具要用）。
func (s *Server) dshViewer(w http.ResponseWriter, r *http.Request) (viewer, *Principal, bool) {
	p, ok := s.dshPrincipal(w, r)
	if !ok {
		return viewer{}, nil, false
	}
	return viewer{user: p.User, access: p.Access, agent: s.agentOn(r.Context(), p), canAdmin: p.CanAdmin, adminLive: p.AdminLive, account: p.Account, tokenID: p.TokenID, clientKind: p.ClientKind}, p, true
}

var serverNameRe = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// mcpServerName 是 DSH 里企业连接工具的命名空间（mcp__<名字>__…），取自企业主作用域，如 @acme → acme。
func (s *Server) mcpServerName(r *http.Request) string { return s.mcpServerNameCtx(r.Context()) }

func (s *Server) mcpServerNameCtx(ctx context.Context) string {
	set, err := s.appSettings(ctx)
	if err != nil {
		return "ee"
	}
	name := serverNameRe.ReplaceAllString(strings.TrimPrefix(set.Scope, "@"), "-")
	name = strings.Trim(name, "-_")
	if name == "" || name == "company" {
		return "ee"
	}
	if len(name) > 24 {
		name = name[:24]
	}
	return name
}

// ---- 每个员工的能力目录 ----

type dshSkill struct {
	Name           string `json:"name"`
	Title          string `json:"title"`
	Kind           string `json:"kind"`
	Description    string `json:"description"`
	WhenToUse      string `json:"when_to_use,omitempty"`
	ModelInvocable bool   `json:"model_invocable"`
	UserInvocable  bool   `json:"user_invocable"`
	Version        int    `json:"version"`
	// 下面几项给接入插件的「专家 · 技能 · 连接器」面板用；系统技能没有
	AssetID    int64  `json:"asset_id,omitempty"`
	Delivery   string `json:"delivery,omitempty"`
	CategoryID int64  `json:"category_id,omitempty"`
	Featured   bool   `json:"featured,omitempty"`
}

type dshApp struct {
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Icon        string   `json:"icon,omitempty"`
	Starters    []string `json:"starters"`
	Launch      string   `json:"launch"`
	// auto（默认生效，不能停用）或 optional（员工自己启用的）
	Delivery string `json:"delivery"`
	Version  int    `json:"version"`
	AssetID  int64  `json:"asset_id"`
	// 依赖的技能、连接里，当前员工没有权限的，前端提示「部分能力不可用」
	Missing []string `json:"missing,omitempty"`
	// 右侧栏业务工作台；没有配置就不带。员工没权限的数据源由插件显示「无权限」，这里不删
	Workbench *appWorkbench `json:"workbench,omitempty"`
	// 开放了网页版（/a/<标识>）
	Web bool `json:"web,omitempty"`
	// 「它能帮你做什么」的三个要点
	Highlights []string `json:"highlights,omitempty"`
	// 最近 14 天上线（启动台显示「新」）
	New bool `json:"new,omitempty"`
	// 勾选上首页的组件数（启动台的「需要你处理」）
	Todo int `json:"todo,omitempty"`
	// 形态：expert 是专家（docs/expert-center.md），空是普通微应用
	Form      string   `json:"form,omitempty"`
	Expertise []string `json:"expertise,omitempty"`
	// 专家团队的成员（专家标识）
	Members    []string `json:"members,omitempty"`
	CategoryID int64    `json:"category_id,omitempty"`
	Featured   bool     `json:"featured,omitempty"`
}

// dshConnCard 是面板里的一张连接器卡片。
type dshConnCard struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	AssetID     int64  `json:"asset_id"`
	Delivery    string `json:"delivery"`
	// 在我的 DSH 里生效（自动生效，或我启用了）
	Enabled bool `json:"enabled"`
	// 我能用的工具数；其中有没有写操作
	Tools  int  `json:"tools"`
	Writes bool `json:"writes"`
	// ready：可以直接用 / needs_auth：要我先在网页上填凭据或授权
	Auth string `json:"auth"`
	// 需要我自己存的凭据类型：user_secret / oauth；不需要时为空
	AuthMode   string `json:"auth_mode,omitempty"`
	CategoryID int64  `json:"category_id,omitempty"`
	Featured   bool   `json:"featured,omitempty"`
}

// dshCategory 是我能看到的一个分类。
type dshCategory struct {
	ID    int64  `json:"id"`
	Group string `json:"group"`
	Name  string `json:"name"`
	Sort  int    `json:"sort"`
}

type dshPlugin struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// 为什么要装：插件本身设了自动安装，或某个微应用依赖它
	Reason string `json:"reason"`
}

type dshConn struct {
	asset   *store.Asset
	version int
	spec    *assetSpec
	tools   []*store.ConnectionTool
}

type dshCatalog struct {
	mirrorSettings store.DependencyMirrors

	Skills []dshSkill `json:"skills"`
	// 员工可用的微应用，给接入插件画「企业应用」入口；旧插件忽略这个字段
	Apps []dshApp `json:"apps"`
	// 在可用范围内、需要员工自己启用、但还没启用的微应用；只有展示信息，/名字 加载不到
	AvailableApps []dshApp `json:"available_apps"`
	// 在可用范围内、需要员工自己启用、但还没启用的技能与提示词；/名字 加载不到
	AvailableSkills []dshSkill `json:"available_skills"`
	// 我能用的连接器（已生效的和可以自己启用的），带授权状态
	Connections []dshConnCard `json:"connections"`
	// 我能看到的受管分类
	Categories []dshCategory `json:"categories"`
	Required   []dshPlugin   `json:"required_plugins"`
	Revision   string        `json:"revision"`
	// 企业连接在 DSH 里的工具前缀（mcp__<server_name>__）
	ServerName    string            `json:"server_name"`
	Brand         dshBrand          `json:"brand"`
	DesktopUpdate *dshDesktopUpdate `json:"desktop_update,omitempty"`

	assets map[string]*store.Asset
	specs  map[string]*assetSpec
	conns  []*dshConn
	// 系统技能的正文，按名字
	system map[string]string
	// 员工能查的知识库（kb__ 工具与「知识问答」）
	kbases []*store.KBase
	// dsh-ee 网页地址，用来给知识库引用拼原文链接；不知道时为空，不出链接
	base string
}

// userCatalog 算出某个员工的 DSH 此刻应有的技能、连接与必装插件：
// 已上架、没下架、在可用范围内，并且是「自动生效」或他自己启用了的。
func (s *Server) userCatalog(ctx context.Context, v viewer) (*dshCatalog, error) {
	assets, err := s.store.ListAssets(ctx)
	if err != nil {
		return nil, err
	}
	subs, err := s.store.Subscriptions(ctx, v.user.ID)
	if err != nil {
		return nil, err
	}
	var on, offered []*store.Asset
	var ids []int64
	for _, a := range assets {
		switch {
		case !available(v, a):
		case a.Delivery == store.DeliveryAuto || subs[a.ID]:
			on = append(on, a)
			ids = append(ids, a.ID)
		case a.Delivery == store.DeliveryOptional:
			offered = append(offered, a)
			ids = append(ids, a.ID)
		}
	}
	live, err := s.store.LiveAssetVersions(ctx, ids)
	if err != nil {
		return nil, err
	}
	c := &dshCatalog{Skills: []dshSkill{}, Apps: []dshApp{}, AvailableApps: []dshApp{}, AvailableSkills: []dshSkill{}, Connections: []dshConnCard{}, Categories: []dshCategory{},
		Required: []dshPlugin{}, ServerName: s.mcpServerNameCtx(ctx),
		assets: map[string]*store.Asset{}, specs: map[string]*assetSpec{}}
	if c.kbases, err = s.readableKBases(ctx, v); err != nil {
		return nil, err
	}
	c.base, _ = s.connectBase(ctx, nil)
	var connIDs []int64
	for _, a := range on {
		lv := live[a.ID]
		if lv == nil {
			continue
		}
		sp := parseSpec(lv.Spec)
		c.assets[a.Slug], c.specs[a.Slug] = a, sp
		switch a.Kind {
		case store.KindSkill, store.KindPrompt:
			c.Skills = append(c.Skills, skillEntry(a, sp, lv.Version))
		case store.KindApp:
			c.Skills = append(c.Skills, dshSkill{Name: a.Slug, Title: sp.Title, Kind: a.Kind, Description: sp.Description, ModelInvocable: false, UserInvocable: true, Version: lv.Version})
			c.Apps = append(c.Apps, appEntry(a, sp, lv.Version, v.user))
		case store.KindConnection:
			c.conns = append(c.conns, &dshConn{asset: a, version: lv.Version, spec: sp})
			connIDs = append(connIDs, a.ID)
		}
	}
	for i := range c.Apps {
		c.Apps[i].Missing = missingAppCapabilities(c.specs[c.Apps[i].Name], c)
	}
	// 可启用的能力不进 assets / specs：没启用前 /名字 加载不到，工具也不进 /mcp，不算进必装插件
	var offeredConns []*dshConn
	for _, a := range offered {
		lv := live[a.ID]
		if lv == nil {
			continue
		}
		sp := parseSpec(lv.Spec)
		switch a.Kind {
		case store.KindApp:
			app := appEntry(a, sp, lv.Version, v.user)
			app.Missing = missingAppCapabilities(sp, c)
			c.AvailableApps = append(c.AvailableApps, app)
		case store.KindSkill, store.KindPrompt:
			c.AvailableSkills = append(c.AvailableSkills, skillEntry(a, sp, lv.Version))
		case store.KindConnection:
			offeredConns = append(offeredConns, &dshConn{asset: a, version: lv.Version, spec: sp})
			connIDs = append(connIDs, a.ID)
		}
	}
	if len(connIDs) > 0 {
		tools, err := s.store.ConnectionTools(ctx, connIDs...)
		if err != nil {
			return nil, err
		}
		byID := map[int64]*dshConn{}
		for _, cn := range append(append([]*dshConn{}, c.conns...), offeredConns...) {
			byID[cn.asset.ID] = cn
		}
		for _, t := range tools {
			if cn := byID[t.AssetID]; cn != nil && toolAllowed(v, t) {
				cn.tools = append(cn.tools, t)
			}
		}
	}
	if err := s.catalogCards(ctx, v, c, offeredConns); err != nil {
		return nil, err
	}

	// 必装插件：插件策略设了自动安装且在范围内的，加上启用中的微应用依赖的
	policies, err := s.store.PluginPolicies(ctx)
	if err != nil {
		return nil, err
	}
	want := map[string]string{}
	for name, p := range policies {
		if p.Delivery == store.DeliveryAuto && v.inScope(p.Scope) {
			want[name] = "policy"
		}
	}
	for slug, a := range c.assets {
		if a.Kind == store.KindApp {
			for _, p := range c.specs[slug].Plugins {
				if _, ok := want[p]; !ok {
					want[p] = "app:" + slug
				}
			}
		}
	}
	if len(want) > 0 {
		names := make([]string, 0, len(want))
		for n := range want {
			names = append(names, n)
		}
		pkgs, err := s.store.ListPackages(ctx, store.PackageFilter{Names: names})
		if err != nil {
			return nil, err
		}
		versions, err := s.store.VersionsOf(ctx, names)
		if err != nil {
			return nil, err
		}
		for _, p := range pkgs {
			if lv := visibleLatest(p, versions[p.Name], store.StatusPublished); lv != nil && p.IsPlugin {
				c.Required = append(c.Required, dshPlugin{Name: p.Name, Version: lv.Version, Reason: want[p.Name]})
			}
		}
	}
	// 系统技能：名字归系统，同名的员工能力让位
	c.system = map[string]string{}
	if v.agent {
		set, err := s.appSettings(ctx)
		if err != nil {
			return nil, err
		}
		for _, ss := range systemSkills(set, c.ServerName, v) {
			c.Skills = slices.DeleteFunc(c.Skills, func(k dshSkill) bool { return k.Name == ss.skill.Name })
			c.Skills = append(c.Skills, ss.skill)
			c.system[ss.skill.Name] = ss.body
		}
	}
	// 预置的「知识问答」：名字归系统，同名的员工能力让位
	set, err := s.appSettings(ctx)
	if err != nil {
		return nil, err
	}
	if app, skill, body := workbenchHomeApp(c, c.base); app != nil {
		c.Apps = slices.DeleteFunc(c.Apps, func(a dshApp) bool { return a.Name == workbenchHomeName })
		c.Skills = slices.DeleteFunc(c.Skills, func(k dshSkill) bool { return k.Name == workbenchHomeName })
		c.Apps = append([]dshApp{*app}, c.Apps...)
		c.Skills = append(c.Skills, *skill)
		c.system[workbenchHomeName] = body
	}
	if app, skill, body := kbQAApp(set, c.ServerName, c.base, c.kbases); app != nil {
		c.Skills = slices.DeleteFunc(c.Skills, func(k dshSkill) bool { return k.Name == kbQAName })
		c.Apps = slices.DeleteFunc(c.Apps, func(a dshApp) bool { return a.Name == kbQAName })
		c.AvailableApps = slices.DeleteFunc(c.AvailableApps, func(a dshApp) bool { return a.Name == kbQAName })
		delete(c.assets, kbQAName)
		c.Skills = append(c.Skills, *skill)
		c.Apps = append(c.Apps, *app)
		c.system[kbQAName] = body
	}
	sort.Slice(c.Skills, func(i, j int) bool { return c.Skills[i].Name < c.Skills[j].Name })
	sort.Slice(c.Apps, func(i, j int) bool {
		if c.Apps[i].Title == c.Apps[j].Title {
			return c.Apps[i].Name < c.Apps[j].Name
		}
		return c.Apps[i].Title < c.Apps[j].Title
	})
	sort.Slice(c.AvailableApps, func(i, j int) bool {
		if c.AvailableApps[i].Title == c.AvailableApps[j].Title {
			return c.AvailableApps[i].Name < c.AvailableApps[j].Name
		}
		return c.AvailableApps[i].Title < c.AvailableApps[j].Title
	})
	sort.Slice(c.Required, func(i, j int) bool { return c.Required[i].Name < c.Required[j].Name })
	sort.Slice(c.AvailableSkills, func(i, j int) bool { return c.AvailableSkills[i].Name < c.AvailableSkills[j].Name })
	sort.Slice(c.Connections, func(i, j int) bool { return c.Connections[i].Name < c.Connections[j].Name })
	sort.Slice(c.conns, func(i, j int) bool { return c.conns[i].asset.Slug < c.conns[j].asset.Slug })

	brand, err := s.brandInfo(ctx, "")
	if err != nil {
		return nil, err
	}
	c.Brand = brand
	desktopUpdate, err := s.desktopUpdateCatalog(ctx, set, "")
	if err != nil {
		return nil, err
	}
	c.DesktopUpdate = desktopUpdate
	// 修订号：目录里任何会影响 DSH 的东西变了，它就变
	h := sha256.New()
	c.mirrorSettings = set.Mirrors
	_ = json.NewEncoder(h).Encode(set.Mirrors)
	_ = json.NewEncoder(h).Encode([]string{set.Mirrors.PyPI.SecretEnc, set.Mirrors.Maven.SecretEnc})
	_ = json.NewEncoder(h).Encode(c.Skills)
	_ = json.NewEncoder(h).Encode(c.Apps)
	_ = json.NewEncoder(h).Encode(c.AvailableApps)
	_ = json.NewEncoder(h).Encode(c.Required)
	_ = json.NewEncoder(h).Encode(c.AvailableSkills)
	_ = json.NewEncoder(h).Encode(c.Connections)
	_ = json.NewEncoder(h).Encode(c.Categories)
	_ = json.NewEncoder(h).Encode(c.Brand)
	_ = json.NewEncoder(h).Encode(c.DesktopUpdate)
	for _, name := range slices.Sorted(maps.Keys(c.system)) {
		fmt.Fprintf(h, "sys:%s:%s;", name, c.system[name])
	}
	// 能查的知识库变了，kb__ 工具会出现或消失
	fmt.Fprintf(h, "kb:%d;", len(c.kbases))
	for _, cn := range c.conns {
		fmt.Fprintf(h, "%s@%d:", cn.asset.Slug, cn.version)
		for _, t := range cn.tools {
			fmt.Fprintf(h, "%s,", t.Name)
		}
	}
	c.Revision = hex.EncodeToString(h.Sum(nil))[:16]
	return c, nil
}

// GET /api/dsh/whoami：/ee-status 显示当前账号、令牌范围与设备信息。
func (s *Server) handleDshWhoami(w http.ResponseWriter, r *http.Request) {
	p, ok := s.dshPrincipal(w, r)
	if !ok {
		return
	}
	scopes := make([]string, 0, len(p.Scopes))
	for scope := range p.Scopes {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	writeJSON(w, http.StatusOK, map[string]any{
		"username": p.User.Username, "department": p.User.Department, "scopes": scopes,
		"token_prefix": p.Prefix, "expires_at": p.ExpiresAt, "client_name": p.Client, "client_kind": p.ClientKind, "legacy": p.Legacy,
		"legacy_scopes_restricted": s.opts.RestrictLegacyTokenScopes,
		"agent":                    s.agentOn(r.Context(), p), "admin_live": p.AdminLive, "admin_until": p.AdminUntil,
	})
}

// GET /api/dsh/catalog：DSH 接入插件轮询这个接口；带 If-None-Match 时目录没变返回 304。
func (s *Server) handleDshCatalog(w http.ResponseWriter, r *http.Request) {
	v, ok := s.dshAuth(w, r)
	if !ok {
		return
	}
	c, err := s.userCatalog(r.Context(), v)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	c.Brand, err = s.brandInfo(r.Context(), s.publicBase(r))
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if set, err := s.appSettings(r.Context()); err == nil {
		if du, err := s.desktopUpdateCatalog(r.Context(), set, s.publicBase(r)); err == nil {
			c.DesktopUpdate = du
		}
	}
	mirrors, err := s.dependencyMirrors(c.mirrorSettings)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	etag := `"` + c.Revision + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		*dshCatalog
		Mirrors map[string]deliveredDependencyMirror `json:"mirrors"`
	}{c, mirrors})
}

// GET /api/dsh/skills/{name}：技能、提示词或微应用的正文。
func (s *Server) handleDshSkill(w http.ResponseWriter, r *http.Request) {
	v, ok := s.dshAuth(w, r)
	if !ok {
		return
	}
	c, err := s.userCatalog(r.Context(), v)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	name := r.PathValue("name")
	if body, ok := c.system[name]; ok {
		for _, sk := range c.Skills {
			if sk.Name == name {
				writeJSON(w, http.StatusOK, map[string]any{"skill": sk, "content": body})
				return
			}
		}
	}
	a, sp := c.assets[name], c.specs[name]
	if a == nil || a.Kind == store.KindConnection {
		writeErr(w, http.StatusNotFound, "没有这项技能，或它不在你的可用范围内")
		return
	}
	content := sp.Body
	if a.Kind == store.KindApp {
		content = appContent(sp, c) + appTablesContent(a.Slug, sp.Tables) + currentUserContent(v.user)
	}
	if err := s.store.RecordAssetUsage(context.WithoutCancel(r.Context()), a.ID, v.user.ID); err != nil {
		s.log.Warn("记录能力使用失败", "err", err)
	}
	var skill dshSkill
	for _, sk := range c.Skills {
		if sk.Name == name {
			skill = sk
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"skill": skill, "content": content})
}

// appEntry 是目录里一个微应用的展示信息。
// u 是当前员工：工作台数据源参数里的 {{me.name}} 等按他填。
func appEntry(a *store.Asset, sp *assetSpec, version int, u *store.User) dshApp {
	launch := sp.Launch
	if launch == "" {
		launch = "new"
	}
	starters := sp.Starters
	if starters == nil {
		starters = []string{}
	}
	wb := appWorkbenchForDSH(a.Slug, sp.Workbench, u)
	todo := 0
	if wb != nil {
		for _, p := range wb.Panes {
			for _, w := range p.Widgets {
				if w.Home {
					todo++
				}
			}
		}
	}
	return dshApp{Name: a.Slug, Title: sp.Title, Description: sp.Description, Icon: sp.Icon, Starters: starters, Launch: launch, Delivery: a.Delivery, Version: version, AssetID: a.ID, Workbench: wb, Web: webEnabled(sp), Highlights: sp.Highlights, New: a.CreatedAt.After(time.Now().AddDate(0, 0, -homeNewDays)), Todo: todo,
		Form: sp.Form, Expertise: sp.Expertise, Members: sp.Members, CategoryID: derefID(a.CategoryID), Featured: a.Featured}
}

// skillEntry 是目录里一个技能或提示词。提示词只给人用 /名字 调用。
func skillEntry(a *store.Asset, sp *assetSpec, version int) dshSkill {
	k := dshSkill{Name: a.Slug, Title: sp.Title, Kind: a.Kind, Description: sp.Description, UserInvocable: true, Version: version,
		AssetID: a.ID, Delivery: a.Delivery, CategoryID: derefID(a.CategoryID), Featured: a.Featured}
	if a.Kind == store.KindSkill {
		k.WhenToUse = sp.WhenToUse
		k.ModelInvocable = sp.ModelInvocable == nil || *sp.ModelInvocable
	}
	return k
}

// catalogCards 填面板用的连接器卡片与分类。offered 是可以自己启用、还没启用的连接（已带上工具）。
func (s *Server) catalogCards(ctx context.Context, v viewer, c *dshCatalog, offered []*dshConn) error {
	creds, err := s.store.UserCredentialInfos(ctx, v.user.ID)
	if err != nil {
		return err
	}
	card := func(cn *dshConn, enabled bool) dshConnCard {
		a := cn.asset
		k := dshConnCard{Name: a.Slug, Title: cn.spec.Title, Description: cn.spec.Description, AssetID: a.ID, Delivery: a.Delivery, Enabled: enabled,
			Tools: len(cn.tools), Auth: "ready", CategoryID: derefID(a.CategoryID), Featured: a.Featured}
		for _, t := range cn.tools {
			k.Writes = k.Writes || !t.ReadOnly
		}
		if cv := credentialView(cn.spec.UserAuth, creds, a.ID); cv != nil && cn.spec.UserAuth.personal() != "" {
			k.AuthMode = cv.Mode
			if !cv.Filled {
				k.Auth = "needs_auth"
			}
		}
		return k
	}
	for _, cn := range c.conns {
		c.Connections = append(c.Connections, card(cn, true))
	}
	for _, cn := range offered {
		c.Connections = append(c.Connections, card(cn, false))
	}
	cats, err := s.store.ListCategories(ctx)
	if err != nil {
		return err
	}
	for _, cat := range cats {
		if v.inScope(cat.Scope) {
			c.Categories = append(c.Categories, dshCategory{ID: cat.ID, Group: cat.Group, Name: cat.Name, Sort: cat.Sort})
		}
	}
	return nil
}

// POST / DELETE /api/dsh/apps/{name}/subscription：员工在 DSH 里启用或停用「自选」微应用（含专家）。
// 与网页上的启用是同一件事（同一张订阅表、同样的范围检查）；只给接入插件的界面用，不做成 AI 工具，
// 免得模型被提示注入诱导去改员工的配置。令牌需要 hub 范围（dshPrincipal 统一检查）。
func (s *Server) handleDshAppSubscription(w http.ResponseWriter, r *http.Request) {
	s.dshSubscription(w, r, "微应用", store.KindApp)
}

// POST / DELETE /api/dsh/skills/{name}/subscription：同上，技能与提示词。
func (s *Server) handleDshSkillSubscription(w http.ResponseWriter, r *http.Request) {
	s.dshSubscription(w, r, "技能", store.KindSkill, store.KindPrompt)
}

// POST / DELETE /api/dsh/connections/{name}/subscription：同上，企业连接。启用后它的工具出现在 /mcp 里。
func (s *Server) handleDshConnectionSubscription(w http.ResponseWriter, r *http.Request) {
	s.dshSubscription(w, r, "连接", store.KindConnection)
}

func (s *Server) dshSubscription(w http.ResponseWriter, r *http.Request, label string, kinds ...string) {
	v, ok := s.dshAuth(w, r)
	if !ok {
		return
	}
	a, err := s.store.GetAssetBySlug(r.Context(), r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		a, err = nil, nil
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if a == nil || !slices.Contains(kinds, a.Kind) || !available(v, a) {
		writeErr(w, http.StatusNotFound, "没有这个"+label+"，或它不在你的可用范围内")
		return
	}
	if a.Delivery == store.DeliveryAuto {
		writeErr(w, http.StatusBadRequest, "这个"+label+"对你默认生效，不需要启用，也不能停用")
		return
	}
	if r.Method == http.MethodPost {
		err = s.store.Subscribe(r.Context(), v.user.ID, a.ID)
	} else {
		err = s.store.Unsubscribe(r.Context(), v.user.ID, a.ID)
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	s.hub.notify()
	c, err := s.userCatalog(r.Context(), v)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revision": c.Revision, "enabled": r.Method == http.MethodPost})
}

type teamMember struct {
	slug string
	spec *assetSpec
}

// teamMembers 是专家团队里这位员工能用的成员专家（已在他的目录里、本身也是专家）。
func teamMembers(sp *assetSpec, c *dshCatalog) []teamMember {
	if !isExpert(sp) {
		return nil
	}
	var out []teamMember
	for _, slug := range sp.Members {
		if a, msp := c.assets[slug], c.specs[slug]; a != nil && a.Kind == store.KindApp && isExpert(msp) && msp != sp {
			out = append(out, teamMember{slug, msp})
		}
	}
	return out
}

func missingAppCapabilities(sp *assetSpec, c *dshCatalog) []string {
	var missing []string
	members := []string{}
	if isExpert(sp) {
		members = sp.Members
	}
	for _, slug := range append(append(append([]string{}, sp.Skills...), sp.Connections...), members...) {
		if c.assets[slug] == nil {
			missing = append(missing, slug)
		}
	}
	for _, slug := range sp.Knowledge {
		if !slices.ContainsFunc(c.kbases, func(b *store.KBase) bool { return b.Slug == slug }) {
			missing = append(missing, slug)
		}
	}
	return missing
}

// appKBases 是微应用绑定的、这个员工能查的知识库。
func appKBases(sp *assetSpec, c *dshCatalog) []*store.KBase {
	var out []*store.KBase
	for _, b := range c.kbases {
		if slices.Contains(sp.Knowledge, b.Slug) {
			out = append(out, b)
		}
	}
	return out
}

// appContent 把微应用写成一段 /命令 指令：人设与工作方式，加上它能用的企业能力。
func appContent(sp *assetSpec, c *dshCatalog) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n", sp.Title, sp.Persona)
	if isExpert(sp) && sp.Method != "" {
		fmt.Fprintf(&b, "\n## 工作方法\n\n%s\n", sp.Method)
	}
	team := teamMembers(sp, c)
	var lines []string
	// 团队成员用到的技能和系统也列给组长
	skills, conns := sp.Skills, sp.Connections
	for _, m := range team {
		skills, conns = append(skills, m.spec.Skills...), append(conns, m.spec.Connections...)
	}
	skills, conns = dedupeStrings(skills), dedupeStrings(conns)
	for _, slug := range skills {
		if a := c.assets[slug]; a != nil && a.Kind == store.KindSkill {
			lines = append(lines, fmt.Sprintf("- 技能 `%s`（%s）：需要时用 skill 工具加载", slug, c.specs[slug].Title))
		}
	}
	for _, slug := range conns {
		if a := c.assets[slug]; a != nil && a.Kind == store.KindConnection {
			lines = append(lines, fmt.Sprintf("- 企业系统「%s」：工具名以 `mcp__%s__%s__` 开头", c.specs[slug].Title, c.ServerName, slug))
		}
	}
	for _, p := range sp.Plugins {
		lines = append(lines, fmt.Sprintf("- 插件 `%s`", p))
	}
	if len(lines) > 0 {
		b.WriteString("\n## 可用的企业能力\n\n")
		b.WriteString(strings.Join(lines, "\n"))
		b.WriteString("\n")
	}
	if bases := appKBases(sp, c); len(bases) > 0 {
		board := false
		if sp.Workbench != nil {
			for _, p := range sp.Workbench.Panes {
				for _, w := range p.Widgets {
					board = board || w.Type == "board"
				}
			}
		}
		b.WriteString(kbRules(c.ServerName, c.base, bases, board))
	}
	if len(team) > 0 {
		b.WriteString("\n## 团队协作\n\n你是这个团队的组长。先把任务拆成几步，判断每一步该由哪位成员负责；互不依赖的步骤可以一起做，有依赖的按顺序做。轮到某位成员时，按下面他的角色说明和工作方法完成那一部分，并在回答里标明是哪位成员的结论；最后由你汇总成一份交付。\n")
		for _, m := range team {
			fmt.Fprintf(&b, "\n### 成员：%s\n\n%s\n", m.spec.Title, truncateStr(m.spec.Persona, 2000))
			if m.spec.Method != "" {
				fmt.Fprintf(&b, "\n工作方法：\n\n%s\n", truncateStr(m.spec.Method, 2000))
			}
		}
	}
	if missing := missingAppCapabilities(sp, c); len(missing) > 0 {
		fmt.Fprintf(&b, "\n注意：这些能力不在当前用户的可用范围内，不要尝试调用：%s\n", strings.Join(missing, "、"))
	}
	if len(sp.Starters) > 0 {
		b.WriteString("\n## 用户可以这样问\n\n")
		for _, q := range sp.Starters {
			fmt.Fprintf(&b, "- %s\n", q)
		}
	}
	b.WriteString(workbenchContent(sp.Workbench))
	return b.String()
}

// ---- MCP 网关 ----

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func writeRPC(w http.ResponseWriter, id json.RawMessage, result any, rpcErr *mcp.Error) {
	resp := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		resp["error"] = rpcErr
	} else {
		resp["result"] = result
	}
	writeJSON(w, http.StatusOK, resp)
}

// mcpToolName 是连接工具在网关上的名字：<连接>__<工具>。
func mcpToolName(conn, tool string) string { return conn + "__" + tool }

// /mcp：POST 收 JSON-RPC；GET 打开事件流，目录变化时推 tools/list_changed；DELETE 结束会话。
func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
	case http.MethodGet:
		s.handleMCPStream(w, r)
		return
	case http.MethodDelete:
		w.WriteHeader(http.StatusOK)
		return
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		writeErr(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	v, pr, ok := s.dshViewer(w, r)
	if !ok {
		return
	}
	var msg rpcMsg
	if err := json.NewDecoder(io.LimitReader(r.Body, maxMCPRequestBody)).Decode(&msg); err != nil || msg.Method == "" {
		writeRPC(w, json.RawMessage("null"), nil, &mcp.Error{Code: -32700, Message: "不是合法的 JSON-RPC 请求"})
		return
	}
	// 通知与响应不需要回复
	if len(msg.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch msg.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		version := mcp.Versions[0]
		if slices.Contains(mcp.Versions, p.ProtocolVersion) {
			version = p.ProtocolVersion
		}
		c, err := s.userCatalog(r.Context(), v)
		if err != nil {
			s.internalErr(w, r, err)
			return
		}
		w.Header().Set("Mcp-Session-Id", secret.Token())
		writeRPC(w, msg.ID, map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
			"serverInfo":      map[string]any{"name": "dsh-ee", "version": s.opts.Version},
			"instructions":    mcpInstructions(s.runtimeCatalog(r.Context(), pr, c), v.agent),
		}, nil)
	case "ping":
		writeRPC(w, msg.ID, map[string]any{}, nil)
	case "tools/list":
		c, err := s.userCatalog(r.Context(), v)
		if err != nil {
			s.internalErr(w, r, err)
			return
		}
		c = s.runtimeCatalog(r.Context(), pr, c)
		tools := []map[string]any{}
		// 云任务：审批模式不是只读时才下发写工具，执行前再按模式审批（runtime_approval.go）
		runtimeWrites := pr.Runtime && s.runtimeWritesListed(r.Context(), pr)
		// 写工具要不要由接入插件弹审批卡：只有默认方式下的 DSH 令牌要；关掉确认或一律走网页确认时不弹
		ask := !pr.Runtime && v.isDSHToken() && s.writeConfirmMode(r.Context()) == confirmNonDSH
		for _, cn := range c.conns {
			for _, t := range cn.tools {
				name := mcpToolName(cn.asset.Slug, t.Name)
				if pr.Runtime && (runtimeBotToolName(name) || !t.ReadOnly && !runtimeWrites) {
					continue
				}
				meta := map[string]any{"asset": cn.asset.ID, "system": cn.spec.Title}
				if !t.ReadOnly {
					meta["ask"] = ask
				}
				tools = append(tools, map[string]any{
					"name":        name,
					"description": "【" + cn.spec.Title + "】" + t.Description,
					"inputSchema": t.InputSchema,
					"annotations": map[string]any{"readOnlyHint": t.ReadOnly},
					// 接入插件在写操作那一轮末尾放「已留痕」提示，链接到这个连接的网页详情
					"_meta": map[string]any{"dshee": meta},
				})
			}
		}
		if len(c.kbases) > 0 {
			tools = append(tools, kbToolDefs()...)
		}
		// 云端机器人的协作工具：只在属于个人机器人的一轮里（按这一轮的短期令牌认）出现。
		if pr.Runtime {
			if _, err := s.runtimeBotCaller(r.Context(), pr); err == nil {
				tools = append(tools, botsToolDefs(runtimeWrites)...)
			}
		}
		if !pr.Runtime {
			if targets := s.appToolTargets(r.Context(), v, c); len(targets) > 0 {
				tools = append(tools, appToolDefs(targets)...)
			}
			if sets, err := s.visibleDataSets(r.Context(), v); err != nil {
				s.internalErr(w, r, err)
				return
			} else if len(sets) > 0 {
				tools = append(tools, dataToolDefs(sets)...)
			}
			tools = append(tools, homeToolDefs()...)
			flows, err := s.flowToolDefs(r.Context(), v)
			if err != nil {
				s.internalErr(w, r, err)
				return
			}
			tools = append(tools, flows...)
			for _, def := range s.agentToolList(r.Context(), pr) {
				tools = append(tools, def)
			}
		}
		// 第三方 Harness 跟 cursor 翻页；DSH 接入插件一次要全量（mcp_tools_page.go）。
		page, next, err := mcpToolsListPage(tools, msg.Params, dshConnect(r))
		if err != nil {
			writeRPC(w, msg.ID, nil, &mcp.Error{Code: -32602, Message: err.Error()})
			return
		}
		result := map[string]any{"tools": page}
		if next != "" {
			result["nextCursor"] = next
		}
		writeRPC(w, msg.ID, result, nil)
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			Meta      struct {
				// Approved：接入插件已经弹过审批卡、员工点了同意（write_confirm.go）
				Approved bool `json:"dsh-ee/approved"`
			} `json:"_meta"`
		}
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			writeRPC(w, msg.ID, nil, &mcp.Error{Code: -32602, Message: "参数格式不对"})
			return
		}
		if pr.Runtime && (strings.HasPrefix(p.Name, "ee_") || strings.HasPrefix(p.Name, dataConn+"__") ||
			strings.HasPrefix(p.Name, appConn+"__") || strings.HasPrefix(p.Name, homeConn+"__") || s.isFlowTool(p.Name)) {
			writeRPC(w, msg.ID, mcp.TextResult(runtimeReadOnlyRejection, true), nil)
			return
		}
		if strings.HasPrefix(p.Name, "ee_") {
			writeRPC(w, msg.ID, s.agentCall(r, pr, p.Name, p.Arguments), nil)
			return
		}
		if pr.Runtime && runtimeBotToolName(p.Name) {
			writeRPC(w, msg.ID, s.botsCall(r, pr, p.Name, p.Arguments), nil)
			return
		}
		if strings.HasPrefix(p.Name, dataConn+"__") {
			writeRPC(w, msg.ID, s.dataCall(r.Context(), v, p.Name, p.Arguments), nil)
			return
		}
		if strings.HasPrefix(p.Name, appConn+"__") {
			writeRPC(w, msg.ID, s.appCall(r, v, pr, p.Name, p.Arguments), nil)
			return
		}
		if s.isFlowTool(p.Name) {
			writeRPC(w, msg.ID, s.flowCall(r, v, p.Name, p.Arguments), nil)
			return
		}
		if strings.HasPrefix(p.Name, homeConn+"__") {
			c, err := s.userCatalog(r.Context(), v)
			if err != nil {
				s.internalErr(w, r, err)
				return
			}
			writeRPC(w, msg.ID, s.homeCall(r.Context(), v, c, p.Name), nil)
			return
		}
		if strings.HasPrefix(p.Name, kbConn+"__") {
			bases, err := s.readableKBases(r.Context(), v)
			if err != nil {
				s.internalErr(w, r, err)
				return
			}
			bases = s.runtimeCatalog(r.Context(), pr, &dshCatalog{kbases: bases}).kbases
			writeRPC(w, msg.ID, s.kbCall(withCaller(r.Context(), v, s.callerBase(r)), v, bases, p.Name, p.Arguments), nil)
			return
		}
		c, err := s.userCatalog(r.Context(), v)
		if err != nil {
			s.internalErr(w, r, err)
			return
		}
		c = s.runtimeCatalog(r.Context(), pr, c)
		conn, tool, _ := strings.Cut(p.Name, "__")
		for _, cn := range c.conns {
			if cn.asset.Slug != conn {
				continue
			}
			for _, t := range cn.tools {
				if t.Name == tool {
					// 云任务的写操作：按机器人的审批模式放行、出卡等员工批准或拦下，都留审计
					if pr.Runtime && !t.ReadOnly {
						writeRPC(w, msg.ID, s.runtimeWrite(r, v, pr, cn.asset, t, p.Arguments), nil)
						return
					}
					ctx := r.Context()
					// 写操作：没在 DSH 里点过审批卡的，先由员工在网页上确认（write_confirm.go）
					if ask := s.confirmWrite(r, v, cn.asset, t, p.Arguments, p.Meta.Approved); ask != nil {
						writeRPC(w, msg.ID, ask, nil)
						return
					}
					writeRPC(w, msg.ID, s.callConnectionTool(ctx, cn.asset, t, v, s.callerBase(r), p.Arguments), nil)
					return
				}
			}
		}
		writeRPC(w, msg.ID, nil, &mcp.Error{Code: -32602, Message: "没有这个工具，或你没有使用它的权限：" + p.Name})
	case "resources/list":
		writeRPC(w, msg.ID, map[string]any{"resources": []any{}}, nil)
	case "resources/templates/list":
		writeRPC(w, msg.ID, map[string]any{"resourceTemplates": []any{}}, nil)
	case "prompts/list":
		writeRPC(w, msg.ID, map[string]any{"prompts": []any{}}, nil)
	default:
		writeRPC(w, msg.ID, nil, &mcp.Error{Code: -32601, Message: "不支持的方法：" + msg.Method})
	}
}

func mcpInstructions(c *dshCatalog, agent bool) string {
	var b strings.Builder
	if agent {
		b.WriteString("ee_* 工具用来操作企业工作台 dsh-ee 本身（额度、能力中心、插件、使用记录），用法见技能 dsh-ee-guide。\n")
	}
	if len(c.kbases) > 0 {
		b.WriteString(kbMCPInstructions())
	}
	if len(c.conns) == 0 {
		b.WriteString("当前账号没有可用的企业连接。")
		return b.String()
	}
	b.WriteString("这些工具连着企业内部系统，经 dsh-ee 按当前员工的权限转发，每次调用都会记录。工具名的第一段是系统名：\n")
	for _, cn := range c.conns {
		fmt.Fprintf(&b, "- %s：%s", cn.asset.Slug, cn.spec.Title)
		if cn.spec.Description != "" {
			fmt.Fprintf(&b, "。%s", cn.spec.Description)
		}
		if cn.spec.Instructions != "" {
			fmt.Fprintf(&b, "\n  %s", strings.ReplaceAll(cn.spec.Instructions, "\n", "\n  "))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// handleMCPStream 打开服务端到 DSH 的事件流：能力目录变化时推 notifications/tools/list_changed，
// DSH 收到后重新 tools/list。每 25 秒发一行注释保活。
//
// 每用户同时打开的流数有上限（默认 8，见 mcpStreamLimiter）：超出的连接在写响应头之前
// 返回 429，已建立的连接不受影响。名额在连接建立时占用，handler 返回时（客户端断开、
// 写失败、服务关停）由 defer 归还。
func (s *Server) handleMCPStream(w http.ResponseWriter, r *http.Request) {
	if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		w.Header().Set("Allow", "POST, DELETE")
		writeErr(w, http.StatusMethodNotAllowed, "GET 只用于事件流")
		return
	}
	// 认证结果里的 Principal 要用来按用户计数，所以不用只返回 viewer 的 dshAuth。
	_, p, ok := s.dshViewer(w, r)
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "不支持流式响应")
		return
	}
	// 先占名额再写 200/SSE 响应头：超限时还能写成普通的 429 JSON，而不是开一个流再断。
	limit := s.mcpMaxStreams()
	if !s.mcpStreams.acquire(p.User.ID, limit) {
		w.Header().Set("Retry-After", mcpStreamRetryAfter)
		writeErr(w, http.StatusTooManyRequests, fmt.Sprintf("同时打开的 MCP 事件流太多（每个账号最多 %d 条），请关掉不用的 DSH 或稍后再试", limit))
		return
	}
	defer s.mcpStreams.release(p.User.ID)
	ch, cancel := s.hub.subscribe()
	defer cancel()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, ": dsh-ee\n\n")
	flusher.Flush()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.streamsDone:
			return
		case <-ping.C:
			_, _ = io.WriteString(w, ": ping\n\n")
		case <-ch:
			_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n")
		}
		flusher.Flush()
	}
}

const (
	// defaultMCPMaxStreamsPerUser 是每个员工同时可持有的 /mcp 事件流数。正常一台设备
	// 一条流，8 条足够覆盖多设备/多 DSH 实例；再往上只会是异常或被批量占用的连接。
	defaultMCPMaxStreamsPerUser = 8
	// 超限时给客户端的建议重试时间（秒）：名额要等已有连接断开才释放，不是固定窗口。
	mcpStreamRetryAfter = "60"
)

func (s *Server) mcpMaxStreams() int {
	if s.opts.MCPMaxStreamsPerUser > 0 {
		return s.opts.MCPMaxStreamsPerUser
	}
	return defaultMCPMaxStreamsPerUser
}

// mcpStreamLimiter 记每个用户当前打开的 /mcp 事件流数。
//
// 按用户而不是按令牌计数：令牌由员工自己在接入指南里生成，按令牌计数等于把上限
// 乘上令牌数。只存内存、每个实例一份：多实例部署时每实例各自限 8 条，进程重启清零，
// 这是防资源耗尽的粗粒度闸门，不要求跨实例精确。
type mcpStreamLimiter struct {
	mu    sync.Mutex
	users map[int64]int
}

// acquire 占一个名额；已到上限返回 false，计数不变。
func (l *mcpStreamLimiter) acquire(userID int64, limit int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.users[userID] >= limit {
		return false
	}
	if l.users == nil {
		l.users = map[int64]int{}
	}
	l.users[userID]++
	return true
}

// release 归还一个名额；归零即删条目，表不会跟着历史登录用户数增长。
func (l *mcpStreamLimiter) release(userID int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch n := l.users[userID]; {
	case n > 1:
		l.users[userID] = n - 1
	case n == 1:
		delete(l.users, userID)
	}
}

// currentUserContent 是应用指令末尾的「当前员工」：人设里说「按当前员工的姓名查」「申请人填当前员工」时用得上。
func currentUserContent(u *store.User) string {
	if u == nil {
		return ""
	}
	dept := u.Department
	if dept == "" {
		dept = "未填"
	}
	return fmt.Sprintf("\n\n## 当前员工\n\n姓名：%s（用户名 %s），部门：%s。查「我的 …」、填申请人 / 报修人 / 拜访人时用这个名字，不要再问用户是谁。\n", displayOf(u), u.Username, dept)
}
