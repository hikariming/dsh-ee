package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/dingtalk"
	"github.com/hikariming/dsh-ee/server/internal/feishu"
	"github.com/hikariming/dsh-ee/server/internal/oidc"
	"github.com/hikariming/dsh-ee/server/internal/rbac"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/tracing"
)

// OIDC 登录：和 LDAP 并列，员工在登录页点「用企业统一登录」跳到 IdP，回来时按声明建号、同步资料与角色。
// 配置单独存一行设置（里面有 client secret），声明 → 角色映射沿用 LDAP 组映射的做法。

const (
	oidcSettingsKey = "oidc"
	// 第二登录入口：主登录方式是飞书时可以再开钉钉，反过来也一样，同一名员工用哪边登录都进同一个账号。
	oidcSecondaryKey = "oidc_secondary"
	oidcStateCookie  = "dsh_ee_oidc"
	oidcCallback     = "/api/auth/oidc/callback"
	oidcStateTTL     = 10 * time.Minute
)

type oidcStored struct {
	oidc.Config
	ClientSecretEnc string `json:"clientSecretEnc,omitempty"`
	// 飞书回调的 Encrypt Key，同样加密保存
	FeishuEncryptKeyEnc string `json:"feishuEncryptKeyEnc,omitempty"`
	// 飞书卡片 / 事件回调的 Verification Token：唯一认证因子，只存 AES-GCM 密文。
	FeishuVerificationTokenEnc string `json:"feishuVerificationTokenEnc,omitempty"`
	// 旧版本的 Verification Token 以明文保存在配置里（字段名就是 feishuVerificationToken）。
	// 只在读路径兼容它：读到就照常生效，下次保存时由 saveOIDC 改写成上面的密文槽；
	// 写路径永远不填这个字段，所以设置表里不会再出现明文。
	FeishuVerificationTokenLegacy string `json:"feishuVerificationToken,omitempty"`
}

func (s *Server) loadOIDC(ctx context.Context) (*oidc.Config, error) {
	return s.loadOIDCSlot(ctx, oidcSettingsKey)
}

func (s *Server) loadOIDCSlot(ctx context.Context, key string) (*oidc.Config, error) {
	st := oidcStored{Config: *oidc.Defaults()}
	if key == oidcSecondaryKey {
		st.Preset, st.Name = "", ""
	}
	if _, err := s.store.GetSettingJSON(ctx, key, &st); err != nil {
		return nil, err
	}
	if st.RoleMappings == nil {
		st.RoleMappings = []oidc.RoleMapping{}
	}
	cfg := st.Config
	if st.ClientSecretEnc != "" {
		raw, err := base64.StdEncoding.DecodeString(st.ClientSecretEnc)
		if err != nil {
			return nil, err
		}
		pw, err := s.box.Open(raw)
		if err != nil {
			return nil, fmt.Errorf("解密 OIDC client secret（主密钥是否换过？）: %w", err)
		}
		cfg.ClientSecret = string(pw)
	}
	if st.FeishuEncryptKeyEnc != "" {
		raw, err := base64.StdEncoding.DecodeString(st.FeishuEncryptKeyEnc)
		if err != nil {
			return nil, err
		}
		key, err := s.box.Open(raw)
		if err != nil {
			return nil, fmt.Errorf("解密飞书 Encrypt Key（主密钥是否换过？）: %w", err)
		}
		cfg.FeishuEncryptKey = string(key)
	}
	if st.FeishuVerificationTokenEnc != "" {
		raw, err := base64.StdEncoding.DecodeString(st.FeishuVerificationTokenEnc)
		if err != nil {
			return nil, err
		}
		token, err := s.box.Open(raw)
		if err != nil {
			return nil, fmt.Errorf("解密飞书 Verification Token（主密钥是否换过？）: %w", err)
		}
		cfg.FeishuVerificationToken = string(token)
	} else {
		// 兼容旧版本的明文存法：照常生效，下一次保存时 saveOIDC 会把它迁移成密文。
		cfg.FeishuVerificationToken = st.FeishuVerificationTokenLegacy
	}
	return &cfg, nil
}

func (s *Server) saveOIDC(ctx context.Context, key string, cfg *oidc.Config, userID int64) error {
	st := oidcStored{Config: *cfg}
	if cfg.ClientSecret != "" {
		sealed, err := s.box.Seal([]byte(cfg.ClientSecret))
		if err != nil {
			return err
		}
		st.ClientSecretEnc = base64.StdEncoding.EncodeToString(sealed)
	}
	if cfg.FeishuEncryptKey != "" {
		sealed, err := s.box.Seal([]byte(cfg.FeishuEncryptKey))
		if err != nil {
			return err
		}
		st.FeishuEncryptKeyEnc = base64.StdEncoding.EncodeToString(sealed)
	}
	// Verification Token 只写密文槽：旧明文在 loadOIDCSlot 里读出来，再保存时就迁成密文。
	if cfg.FeishuVerificationToken != "" {
		sealed, err := s.box.Seal([]byte(cfg.FeishuVerificationToken))
		if err != nil {
			return err
		}
		st.FeishuVerificationTokenEnc = base64.StdEncoding.EncodeToString(sealed)
	}
	return s.store.PutSettingJSON(ctx, key, st, userID)
}

// chatPreset：能互相关联身份的两个来源。
func chatPreset(preset string) bool { return preset == "feishu" || preset == dingtalk.Preset }

// oidcSecondary 返回生效的第二登录入口。只有主登录方式开着、两边一个是飞书一个是钉钉时才生效；
// 主登录方式换成别的 IdP 或关掉，第二入口跟着失效，不需要另外清配置。
func (s *Server) oidcSecondary(ctx context.Context) (*oidc.Config, bool) {
	primary, err := s.loadOIDC(ctx)
	if err != nil {
		return nil, false
	}
	cfg, err := s.loadOIDCSecondary(ctx, primary)
	return cfg, err == nil && cfg != nil
}

func (s *Server) loadOIDCSecondary(ctx context.Context, primary *oidc.Config) (*oidc.Config, error) {
	if !oidcSlotEnabled(primary) || !chatPreset(primary.Preset) {
		return nil, nil
	}
	cfg, err := s.loadOIDCSlot(ctx, oidcSecondaryKey)
	if err != nil || !oidcSlotEnabled(cfg) || !chatPreset(cfg.Preset) || cfg.Preset == primary.Preset {
		return nil, err
	}
	return cfg, nil
}

// oidcByPreset 在主登录方式和第二登录入口里找开着的飞书（或钉钉）配置；第二个返回值是它所在的配置键。
func (s *Server) oidcByPreset(ctx context.Context, preset string) (*oidc.Config, string) {
	cfg, key, _ := s.loadOIDCByPreset(ctx, preset)
	return cfg, key
}

func (s *Server) loadOIDCByPreset(ctx context.Context, preset string) (*oidc.Config, string, error) {
	primary, err := s.loadOIDC(ctx)
	if err != nil {
		return nil, "", err
	}
	if oidcSlotEnabled(primary) && primary.Preset == preset {
		return primary, oidcSettingsKey, nil
	}
	if cfg, err := s.loadOIDCSecondary(ctx, primary); err != nil {
		return nil, "", err
	} else if cfg != nil && cfg.Preset == preset {
		return cfg, oidcSecondaryKey, nil
	}
	return nil, "", nil
}

func oidcSlotEnabled(cfg *oidc.Config) bool {
	return cfg != nil && cfg.Enabled && cfg.Issuer != "" && cfg.ClientID != ""
}

// oidcSlotKey：管理接口用 ?slot=secondary 指第二登录入口。
func oidcSlotKey(r *http.Request) string {
	if r.URL.Query().Get("slot") == "secondary" {
		return oidcSecondaryKey
	}
	return oidcSettingsKey
}

func (s *Server) oidcEnabled(ctx context.Context) (*oidc.Config, bool) {
	cfg, err := s.loadOIDC(ctx)
	if err != nil || !oidcSlotEnabled(cfg) {
		return nil, false
	}
	return cfg, true
}

func (s *Server) oidcHTTP() *oidc.Client {
	s.oidcOnce.Do(func() {
		hc := s.opts.OIDCClient
		if hc == nil {
			hc = &http.Client{Timeout: 15 * time.Second, Transport: s.opts.DemoSite.guard(&http.Transport{Proxy: http.ProxyFromEnvironment})}
		}
		hc = tracing.WrapClient(hc)
		s.oidcClient = oidc.NewClient(hc)
	})
	return s.oidcClient
}

func (s *Server) oidcRedirect(r *http.Request) string { return s.publicBase(r) + oidcCallback }

func (s *Server) dingTalkClient(cfg *oidc.Config) *dingtalk.Client {
	s.dingTalkClientMu.Lock()
	defer s.dingTalkClientMu.Unlock()
	c := s.dingTalkAPIClient
	if c == nil || c.ID != cfg.ClientID || c.Secret != cfg.ClientSecret {
		c = &dingtalk.Client{HTTP: s.oidcHTTP().HTTP, ID: cfg.ClientID, Secret: cfg.ClientSecret}
		s.dingTalkAPIClient = c
	}
	return c
}

func dingTalkLoginTarget(cfg *oidc.Config) string {
	if cfg.Preset != dingtalk.Preset {
		return ""
	}
	sum := sha256.Sum256([]byte(cfg.ClientID + "\x00" + cfg.DingTalkCorpID))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// ---- 管理接口 ----

type oidcView struct {
	oidc.Config
	ClientSecretSet bool `json:"clientSecretSet"`
	// 飞书 Encrypt Key 只告诉页面填没填，不回显
	FeishuEncryptKeySet bool `json:"feishuEncryptKeySet"`
	// 飞书 Verification Token 同样只写不读：这里只说填没填
	FeishuVerificationTokenSet bool   `json:"feishuVerificationTokenSet"`
	RedirectURI                string `json:"redirectUri"`
}

// GET /api/admin/auth/oidc（?slot=secondary 是第二登录入口）
func (s *Server) handleGetOIDC(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadOIDCSlot(r.Context(), oidcSlotKey(r))
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, oidcView{
		Config:                     *cfg,
		ClientSecretSet:            cfg.ClientSecret != "",
		FeishuEncryptKeySet:        cfg.FeishuEncryptKey != "",
		FeishuVerificationTokenSet: cfg.FeishuVerificationToken != "",
		RedirectURI:                s.oidcRedirect(r),
	})
}

// oidcInput：clientSecret 不传表示沿用已存的，传空串表示清除。
type oidcInput struct {
	oidc.Config
	ClientSecret *string `json:"clientSecret"`
	// 同 clientSecret：不传沿用已存的，传空串清除
	FeishuEncryptKey *string `json:"feishuEncryptKey"`
	// 飞书 Verification Token 也只写不读：不传沿用已存的，传空串清除
	FeishuVerificationToken    *string `json:"feishuVerificationToken"`
	FeishuEncryptKeySet        *bool   `json:"feishuEncryptKeySet"`
	FeishuVerificationTokenSet *bool   `json:"feishuVerificationTokenSet"`
	// 只读字段，页面会原样带回来
	ClientSecretSet *bool   `json:"clientSecretSet"`
	RedirectURI     *string `json:"redirectUri"`
}

func (s *Server) resolveOIDCInput(ctx context.Context, key string, in *oidcInput) (*oidc.Config, string, error) {
	cfg := in.Config
	var cur *oidc.Config
	if in.ClientSecret == nil || in.FeishuEncryptKey == nil || in.FeishuVerificationToken == nil {
		var err error
		if cur, err = s.loadOIDCSlot(ctx, key); err != nil {
			return nil, "", err
		}
	}
	if in.ClientSecret != nil {
		cfg.ClientSecret = strings.TrimSpace(*in.ClientSecret)
	} else {
		cfg.ClientSecret = cur.ClientSecret
	}
	if in.FeishuEncryptKey != nil {
		cfg.FeishuEncryptKey = strings.TrimSpace(*in.FeishuEncryptKey)
	} else {
		cfg.FeishuEncryptKey = cur.FeishuEncryptKey
	}
	if in.FeishuVerificationToken != nil {
		cfg.FeishuVerificationToken = strings.TrimSpace(*in.FeishuVerificationToken)
	} else {
		cfg.FeishuVerificationToken = cur.FeishuVerificationToken
	}
	if key == oidcSecondaryKey {
		cfg.FeishuNotify, cfg.FeishuNotifyActions = false, false
		if cfg.Enabled && !chatPreset(cfg.Preset) {
			return nil, "第二登录入口只能是飞书或钉钉", nil
		}
	} else {
		cfg.LinkByContact = false
	}
	if msg := cfg.Validate(); msg != "" {
		return nil, msg, nil
	}
	return &cfg, "", nil
}

// normalizeOIDCIssuer 把 issuer 归一化成可比较的完整 URL：去掉首尾空白与尾部斜杠
// （与 Config.Validate / oidc.Discover 的写法归一一致），scheme 与 host 忽略大小写，
// 省略的默认端口补齐；path 与 query 保留——OIDC discovery 与令牌端点都由完整 issuer
// 决定，path 变了就是换了 IdP。解析不出的值加 raw: 前缀，与任何正常 URL 都不相等。
func normalizeOIDCIssuer(raw string) string {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "raw:" + trimmed
	}
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	var b strings.Builder
	b.WriteString(scheme)
	b.WriteString("://")
	if u.User != nil {
		b.WriteString(u.User.String())
		b.WriteByte('@')
	}
	host := strings.ToLower(u.Hostname())
	if port != "" {
		b.WriteString(net.JoinHostPort(host, port))
	} else {
		b.WriteString(host)
	}
	b.WriteString(strings.TrimRight(u.EscapedPath(), "/"))
	if u.RawQuery != "" {
		b.WriteByte('?')
		b.WriteString(u.RawQuery)
	}
	return b.String()
}

// sameOIDCIssuer 报告两个 issuer 是否指向同一个 IdP：只有写法差异（尾部斜杠、大小写、
// 默认端口）算相同，origin / path / query 任何一处不同都算换了 IdP。
func sameOIDCIssuer(a, b string) bool { return normalizeOIDCIssuer(a) == normalizeOIDCIssuer(b) }

// checkOIDCSecretTarget 是登录设置保存路径的信任边界：请求没带 clientSecret 时
// resolveOIDCInput 会沿用已存的 secret，而它会被发往当前配置里的两个地址——OIDC 的
// Issuer（换令牌时 POST client_secret）与飞书通讯录 API 根地址（取 tenant token 时
// POST app_secret）。若同一次保存把其中任一个换成请求里的新值又不重填 secret，旧
// secret 就会被发往新地址（与 #213 改上游地址、#210 改目录地址同族的 secret 外带）。
// 返回给管理员看的文案；空串表示允许保存。
func (s *Server) checkOIDCSecretTarget(in *oidcInput, cfg, cur *oidc.Config) string {
	// 请求显式带了 clientSecret 就算管理员确认过接收方变化：非空是重填，空串是清除，
	// 两种情况都不会把已存 secret 留在配置里带到新地址。没有已存 secret 时也没有可
	// 外带的东西（首次保存、已清除 secret 的配置都走这条）。
	if in.ClientSecret != nil || cur.ClientSecret == "" {
		return ""
	}
	if !sameOIDCIssuer(cur.Issuer, cfg.Issuer) {
		// 只记地址，不记 secret；被拒绝的请求不产生配置变更审计。
		s.log.Warn("拒绝保存登录设置：Issuer 与已存配置不同且未重新填写 Client Secret",
			"requested_issuer", cfg.Issuer, "saved_issuer", cur.Issuer)
		return "修改 Issuer 后需要重新填写 Client Secret"
	}
	if !sameOrigin(cur.FeishuAPIBase, cfg.FeishuAPIBase) {
		s.log.Warn("拒绝保存登录设置：飞书 API 根地址与已存配置不同且未重新填写 App Secret",
			"requested_feishu_api_base", cfg.FeishuAPIBase, "saved_feishu_api_base", cur.FeishuAPIBase)
		return "修改飞书 API 地址后需要重新填写 App Secret"
	}
	return ""
}

// PUT /api/admin/auth/oidc
func (s *Server) handlePutOIDC(w http.ResponseWriter, r *http.Request) {
	var in oidcInput
	if !readJSON(w, r, &in) {
		return
	}
	key := oidcSlotKey(r)
	cfg, msg, err := s.resolveOIDCInput(r.Context(), key, &in)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	cur, err := s.loadOIDCSlot(r.Context(), key)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if key == oidcSecondaryKey && cfg.Enabled {
		// 两个入口必须一个是飞书一个是钉钉：同一个来源开两次，身份就分不清属于哪个应用了。
		if primary, err := s.loadOIDC(r.Context()); err != nil {
			s.internalErr(w, r, err)
			return
		} else if !primary.Enabled || !chatPreset(primary.Preset) || primary.Preset == cfg.Preset {
			writeErr(w, http.StatusBadRequest, "第二登录入口要求主登录方式已开启，并且两边一个是飞书、一个是钉钉")
			return
		}
	}
	if msg := s.checkOIDCSecretTarget(&in, cfg, cur); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	// 和 LDAP 一样：声明 → 角色映射等于给一批人授权，要有「管理角色」权限且只能映射自己能授予的角色
	if !slices.Equal(cur.RoleMappings, cfg.RoleMappings) {
		if !currentAccess(r).Has(rbac.RolesManage) {
			writeErr(w, http.StatusForbidden, "修改组与角色的映射需要「管理角色与权限」权限")
			return
		}
		if e, ok := s.checkGrantable(r, cfg.ManagedRoles()); !ok {
			writeErrCode(w, http.StatusForbidden, e.code, e.params, e.msg)
			return
		}
		// 管理约束：同组映射到互斥角色、开了双人批准时新加映射到管理角色（admin_policy.go roleMappingProblem）
		e, status, err := s.roleMappingProblem(r.Context(), oidcMappings(cur.RoleMappings), oidcMappings(cfg.RoleMappings))
		if err != nil {
			s.internalErr(w, r, err)
			return
		}
		if e != nil {
			writeErrCode(w, status, e.code, e.params, e.msg)
			return
		}
	}
	if err := s.saveOIDC(r.Context(), key, cfg, currentUser(r).ID); err != nil {
		s.internalErr(w, r, err)
		return
	}
	s.audit(r, auditOIDCUpdate, cfg.Issuer, map[string]any{"slot": key, "enabled": cfg.Enabled, "mappings": len(cfg.RoleMappings), "secret_changed": in.ClientSecret != nil, "require_email_verified": cfg.RequireEmailVerified})
	s.handleGetOIDC(w, r)
}

// POST /api/admin/auth/oidc/test：用页面上还没保存的配置读一次发现配置与公钥。
func (s *Server) handleTestOIDC(w http.ResponseWriter, r *http.Request) {
	var in oidcInput
	if !readJSON(w, r, &in) {
		return
	}
	cfg, msg, err := s.resolveOIDCInput(r.Context(), oidcSlotKey(r), &in)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	if cfg.Issuer == "" {
		writeErr(w, http.StatusBadRequest, "请先填 Issuer")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if cfg.Preset == dingtalk.Preset {
		if _, err := s.dingTalkClient(cfg).AppToken(ctx); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "redirectUri": s.oidcRedirect(r)})
		return
	}
	p, err := s.oidcHTTP().Discover(ctx, cfg.Issuer)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "provider": p, "redirectUri": s.oidcRedirect(r)})
}

// ---- 登录流程 ----

const oidcStateKind = "oidc_state"

type oidcPending struct {
	nonce, verifier, next, dingTalkTarget string
	// 这次登录走的是哪个配置（主登录方式或第二登录入口）
	slot string
	// 非 0 表示这不是登录，而是已登录的这个账号在绑定另一个身份
	bindUser int64
}

// oidcStatePlain 是 OIDC 登录请求里真正要带过回调的东西；PKCE verifier 与 nonce 是敏感值，
// 不能明文落库，所以整段密封后才放进 payload。
type oidcStatePlain struct {
	Nonce          string `json:"nonce"`
	Verifier       string `json:"verifier"`
	Next           string `json:"next"`
	DingTalkTarget string `json:"dingTalkTarget,omitempty"`
	Slot           string `json:"slot,omitempty"`
	BindUser       int64  `json:"bindUser,omitempty"`
}

// oidcStateSealed 是落库的 payload：enc 是 oidcStatePlain 用主密钥 AES-GCM 加密后的 base64。
type oidcStateSealed struct {
	Version int    `json:"v"`
	Enc     string `json:"enc"`
}

// putOIDCState 保存一次登录请求（state 只存 sha256，nonce/PKCE verifier 加密后存）。
// 多实例：回调可能落到任意实例，所以放在共享表 ephemeral_states 里。
func (s *Server) putOIDCState(ctx context.Context, state string, p oidcPending, ttl time.Duration) error {
	plain, err := json.Marshal(oidcStatePlain{Nonce: p.nonce, Verifier: p.verifier, Next: p.next, DingTalkTarget: p.dingTalkTarget, Slot: p.slot, BindUser: p.bindUser})
	if err != nil {
		return err
	}
	sealed, err := s.box.Seal(plain)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(oidcStateSealed{Version: 1, Enc: base64.StdEncoding.EncodeToString(sealed)})
	if err != nil {
		return err
	}
	return s.store.PutEphemeralState(ctx, store.EphemeralState{
		Kind:      oidcStateKind,
		StateHash: secret.Hash(state),
		Payload:   payload,
		ExpiresAt: time.Now().UTC().Add(ttl),
	})
}

// takeOIDCState 原子消费并解密一次登录请求。不存在/已被用掉/过期分别返回
// store.ErrNotFound / store.ErrEphemeralStateExpired；解密失败通常说明主密钥换了。
func (s *Server) takeOIDCState(ctx context.Context, state string) (*oidcPending, error) {
	st, err := s.store.ConsumeEphemeralState(ctx, oidcStateKind, secret.Hash(state))
	if err != nil {
		return nil, err
	}
	var sealed oidcStateSealed
	if err := json.Unmarshal(st.Payload, &sealed); err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(sealed.Enc)
	if err != nil {
		return nil, err
	}
	plain, err := s.box.Open(raw)
	if err != nil {
		return nil, fmt.Errorf("解密 OIDC state（主密钥是否换过？）: %w", err)
	}
	var p oidcStatePlain
	if err := json.Unmarshal(plain, &p); err != nil {
		return nil, err
	}
	return &oidcPending{nonce: p.Nonce, verifier: p.Verifier, next: p.Next, dingTalkTarget: p.DingTalkTarget, slot: p.Slot, bindUser: p.BindUser}, nil
}

func randString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// safeNext 只允许站内相对路径，防止被拿来做开放重定向。
// 判断复用 webNext，两个入口用同一套规则：必须以单个 / 开头，不允许反斜杠、控制字符、
// // 与 /api/ 路径（浏览器会吞掉制表符和换行，「/\t/evil」会被解析成「//evil」）。
// 不合法时回退到默认目标 /go。
func safeNext(raw string) string {
	if next := webNext(raw); next != "" {
		return next
	}
	return "/go"
}

// loginError 回到登录页并带上原因（登录页显示）。
func loginError(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/login?oidc_error="+url.QueryEscape(msg), http.StatusFound)
}

// oidcSlot 按配置键取开着的登录配置。
func (s *Server) oidcSlot(ctx context.Context, key string) (*oidc.Config, bool) {
	if key == oidcSecondaryKey {
		return s.oidcSecondary(ctx)
	}
	return s.oidcEnabled(ctx)
}

// GET /api/auth/oidc/start?next=…：跳到 IdP 登录。
// provider=feishu|dingtalk 指定从哪个入口登录（不带就是主登录方式）；bind=1 是已登录的员工绑定另一个身份。
func (s *Server) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	slot := oidcSettingsKey
	cfg, ok := s.oidcEnabled(r.Context())
	if provider := r.URL.Query().Get("provider"); provider != "" {
		cfg, slot = s.oidcByPreset(r.Context(), provider)
		ok = cfg != nil
	}
	bindUser := int64(0)
	if r.URL.Query().Get("bind") != "" {
		u := s.sessionUser(r)
		if u == nil {
			loginError(w, r, "请先登录，再绑定另一个身份")
			return
		}
		if !ok || !chatPreset(cfg.Preset) {
			bindError(w, codeIdentityEntranceDisabled, "这个登录入口没有开启，不能绑定")
			return
		}
		bindUser = u.ID
	}
	if !ok {
		loginError(w, r, "没有开启企业统一登录")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	state, nonce, verifier := randString(24), randString(24), randString(48)
	var authURL string
	if cfg.Preset == dingtalk.Preset {
		authURL = s.dingTalkClient(cfg).AuthCodeURL(s.oidcRedirect(r), state, cfg.DingTalkCorpID)
	} else {
		p, err := s.oidcHTTP().Discover(ctx, cfg.Issuer)
		if err != nil {
			s.log.Warn("OIDC 发现配置读取失败", "err", err)
			loginError(w, r, "企业统一登录暂时不可用，请稍后再试或联系管理员")
			return
		}
		authURL = oidc.AuthCodeURL(p, cfg, s.oidcRedirect(r), state, nonce, verifier)
	}
	if err := s.putOIDCState(r.Context(), state, oidcPending{nonce: nonce, verifier: verifier, next: safeNext(r.URL.Query().Get("next")), dingTalkTarget: dingTalkLoginTarget(cfg), slot: slot, bindUser: bindUser}, oidcStateTTL); err != nil {
		// 状态落不了库就无法完成登录：不回退到进程内存，按暂时不可用处理。
		s.log.Warn("保存 OIDC 登录状态失败", "err", err)
		loginError(w, r, "企业统一登录暂时不可用，请稍后再试或联系管理员")
		return
	}
	// state 同时放进 cookie：回调时比对，防止别人把自己的登录结果塞进你的浏览器
	http.SetCookie(w, &http.Cookie{Name: oidcStateCookie, Value: state, Path: "/api/auth/oidc", MaxAge: int(oidcStateTTL.Seconds()), HttpOnly: true, Secure: s.opts.CookieSecure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, authURL, http.StatusFound)
}

// GET /api/auth/oidc/callback?code=…&state=…
func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	http.SetCookie(w, &http.Cookie{Name: oidcStateCookie, Value: "", Path: "/api/auth/oidc", MaxAge: -1, HttpOnly: true, Secure: s.opts.CookieSecure, SameSite: http.SameSiteLaxMode})
	if e := q.Get("error"); e != "" {
		loginError(w, r, "企业统一登录没有完成："+truncate(strings.TrimSpace(e+" "+q.Get("error_description")), 200))
		return
	}
	state := q.Get("state")
	c, err := r.Cookie(oidcStateCookie)
	if state == "" || err != nil || c.Value != state {
		loginError(w, r, "登录请求已失效，请重新登录")
		return
	}
	pending, err := s.takeOIDCState(r.Context(), state)
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrEphemeralStateExpired):
		loginError(w, r, "登录请求已失效，请重新登录")
		return
	case err != nil:
		// 数据库不可用或主密钥不匹配：不能继续登录，也不能回退到进程内存。
		s.log.Warn("读取 OIDC 登录状态失败", "err", err)
		loginError(w, r, "企业统一登录暂时不可用，请稍后再试或联系管理员")
		return
	}
	cfg, ok := s.oidcSlot(r.Context(), pending.slot)
	if !ok {
		loginError(w, r, "没有开启企业统一登录")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if pending.dingTalkTarget != dingTalkLoginTarget(cfg) {
		loginError(w, r, "登录请求已失效，请重新登录")
		return
	}
	if cfg.Preset == dingtalk.Preset {
		code := q.Get("code")
		if code == "" {
			code = q.Get("authCode")
		}
		employee, err := s.dingTalkClient(cfg).Exchange(ctx, code, cfg.DingTalkCorpID)
		if err != nil {
			s.log.Warn("钉钉登录失败", "err", err)
			s.auditAs(r, nil, auditLoginFailed, "", map[string]any{"via": "dingtalk", "reason": err.Error()})
			loginError(w, r, "钉钉登录失败，请确认你选择了本企业并联系管理员")
			return
		}
		subject := dingtalk.ExternalSubject(cfg.DingTalkCorpID, employee.UserID)
		// 登录拿不到部门：角色映射留给组织同步按部门决定，登录时不动已有的角色。
		cfg.RoleMappings = nil
		s.finishOIDCLogin(w, r, cfg, oidc.Identity{Subject: subject, Username: dingTalkUsername(subject, employee.UserID), DisplayName: employee.Name}, pending)
		return
	}
	cl := s.oidcHTTP()
	p, err := cl.Discover(ctx, cfg.Issuer)
	if err == nil {
		var claims oidc.Claims
		claims, err = cl.Exchange(ctx, p, cfg, s.oidcRedirect(r), q.Get("code"), pending.verifier, pending.nonce)
		if err == nil {
			s.finishOIDCLogin(w, r, cfg, cfg.Identity(claims), pending)
			return
		}
	}
	s.log.Warn("OIDC 登录失败", "err", err)
	s.auditAs(r, nil, auditLoginFailed, "", map[string]any{"via": "oidc", "reason": truncate(err.Error(), 200)})
	loginError(w, r, "企业统一登录失败："+truncate(err.Error(), 200))
}

// dingTalkUsername 是钉钉成员在 dsh-ee 的用户名：userId 能当用户名就直接用，否则用身份的摘要。
// 登录和组织同步用同一个规则，谁先建号结果都一样。
func dingTalkUsername(subject, userID string) string {
	username := strings.ToLower(userID)
	if !usernameRe.MatchString(username) {
		sum := sha256.Sum256([]byte(subject))
		username = fmt.Sprintf("ding-%x", sum[:16])
	}
	return username
}

func (s *Server) finishOIDCLogin(w http.ResponseWriter, r *http.Request, cfg *oidc.Config, id oidc.Identity, pending *oidcPending) {
	next := pending.next
	// 飞书本体和其它 OIDC 身份源共用登录流程；给 open_id 加来源前缀，后续组织同步不会误伤其它 IdP 的 sub。
	if cfg.Preset == "feishu" && !strings.HasPrefix(id.Subject, "feishu:") {
		id.Subject = feishu.ExternalSubject(id.Subject)
	}
	// 严格身份绑定：只认 IdP 明确说已验证的邮箱。默认关闭，避免不返回 email_verified 的企业 IdP 登不进来。
	if cfg.RequireEmailVerified && !id.EmailVerified {
		s.auditAs(r, nil, auditLoginFailed, id.Username, map[string]any{"via": "oidc", "reason": errOIDCEmailUnverified.Error()})
		loginError(w, r, errOIDCEmailUnverified.Error())
		return
	}
	if pending.bindUser != 0 {
		s.finishIdentityBind(w, r, cfg, id, pending.bindUser)
		return
	}
	// 飞书 / 钉钉身份先看是不是某个账号的关联身份（或能不能按核实过的联系方式安全关联），
	// 是就登录那个账号，资料和角色仍由账号的主身份管；不是才走原来的建号流程。
	u, err := s.linkedLogin(r.Context(), cfg, id.Subject)
	bound := false
	if err == nil && u == nil {
		if u, bound, err = s.provisionOIDC(r.Context(), cfg, id); err == nil {
			s.recordLoginIdentity(r.Context(), cfg, u)
		}
	}
	switch {
	case errors.Is(err, errNotProvisioned), errors.Is(err, errBadCredentials), errors.Is(err, errOIDCConflict), errors.Is(err, errOIDCIdentity), errors.Is(err, errOIDCNoSubject), errors.Is(err, errOIDCEmailMismatch):
		s.auditAs(r, nil, auditLoginFailed, id.Username, map[string]any{"via": "oidc", "reason": err.Error()})
		loginError(w, r, err.Error())
		return
	case err != nil:
		s.log.Error("OIDC 建号失败", "err", err)
		loginError(w, r, "登录失败，请联系管理员")
		return
	}
	// 新账号自动建号、预建账号首次登录、管理员解除绑定后重新绑定：记一条身份绑定审计。
	if bound {
		s.auditAs(r, u, auditOIDCBind, u.Username, map[string]any{"via": "oidc", "source": u.AuthSource, "subject": u.ExternalDN})
	}
	if err := s.store.TouchLogin(r.Context(), u.ID); err != nil {
		s.log.Warn("记录登录时间失败", "err", err)
	}
	s.auditAs(r, u, auditLogin, u.Username, map[string]any{"via": "oidc", "source": u.AuthSource})
	token := secret.Token()
	if err := s.store.CreateSession(r.Context(), secret.Hash(token), u.ID, s.opts.SessionTTL); err != nil {
		s.internalErr(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", MaxAge: int(s.opts.SessionTTL.Seconds()), HttpOnly: true, Secure: s.opts.CookieSecure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, next, http.StatusFound)
}

var (
	errOIDCConflict  = errors.New("dsh-ee 里已有同名的本地或 LDAP 账号，不能用企业统一登录；请联系管理员")
	errOIDCIdentity  = errors.New("这个用户名在 dsh-ee 里已绑定另一个企业身份；如果是你的账号在统一登录里重建过，请联系管理员解除绑定")
	errOIDCNoSubject = errors.New("企业统一登录没有返回用户标识（sub），不能登录；请联系管理员")
	// 开启「要求邮箱已验证」时，IdP 没有声明 email_verified=true 的账号不能登录
	errOIDCEmailUnverified = errors.New("企业统一登录没有声明邮箱已验证（email_verified），当前配置不允许登录；请联系管理员")
	// 开启「要求邮箱已验证」时，预建账号填了邮箱的，只允许邮箱一致的 IdP 身份绑定
	errOIDCEmailMismatch = errors.New("这个预建账号的邮箱与企业统一登录的声明不一致，不能绑定；请联系管理员核对账号资料")
)

// oidcUsername 把声明里的用户名变成 dsh-ee 的用户名；邮箱形式的取 @ 前面一段。
func oidcUsername(raw string) string {
	name := strings.ToLower(strings.TrimSpace(raw))
	if !usernameRe.MatchString(name) {
		if i := strings.Index(name, "@"); i > 0 {
			name = name[:i]
		}
	}
	if !usernameRe.MatchString(name) {
		return ""
	}
	return name
}

// provisionOIDC 找到或建好账号，同步资料与映射的角色。规则与 LDAP 一致：
// 本地账号、LDAP 账号与机器人不能借 OIDC 登录；没开自动建号时只有预先建好的 OIDC 账号能登录。
// 第二个返回值表示这次是否新建立/写入了 sub 绑定（用于记身份绑定审计）。
func (s *Server) provisionOIDC(ctx context.Context, cfg *oidc.Config, id oidc.Identity) (*store.User, bool, error) {
	if id.Subject == "" {
		return nil, false, errOIDCNoSubject
	}
	name := oidcUsername(id.Username)
	if name == "" {
		s.log.Warn("OIDC 声明里没有可用的用户名", "claim", cfg.UsernameClaim, "value", id.Username)
		return nil, false, errNotProvisioned
	}
	// 先按 sub 认人：用户名声明会变（改名、域名迁移），sub 不变就不应该新建第二个账号。
	var u *store.User
	if bySub, err := s.store.GetUserByExternalDN(ctx, store.AuthOIDC, id.Subject); err != nil {
		if !notFound(err) {
			return nil, false, err
		}
	} else if bySub != nil {
		u = bySub
		if u.Username != name {
			s.log.Info("OIDC 用户名声明已变化，沿用已绑定 sub 的账号", "user", u.Username, "claim", name)
		}
	}
	if u == nil {
		var err error
		u, err = s.store.GetUserByUsername(ctx, name)
		if err != nil && !notFound(err) {
			return nil, false, err
		}
	}
	if u != nil && (u.AccountType != store.AccountHuman || u.AuthSource != store.AuthOIDC) {
		return nil, false, errOIDCConflict
	}
	if u == nil {
		if !cfg.AutoCreate {
			return nil, false, errNotProvisioned
		}
		zero := int64(0)
		u = &store.User{Username: name, DisplayName: id.DisplayName, Department: id.Department, Email: id.Email,
			AuthSource: store.AuthOIDC, ExternalDN: id.Subject, MonthlyTokenLimit: &zero}
		if err := s.store.CreateUser(ctx, u); err != nil {
			if !errors.Is(err, store.ErrDuplicate) {
				return nil, false, err
			}
			if u, err = s.store.GetUserByUsername(ctx, name); err != nil {
				return nil, false, err
			}
			// 并发建号时抢输了一次：刚被别的请求建出来的账号也必须还是 OIDC 员工账号，
			// 不能顺势把同名的本地 / LDAP 账号绑到这次的 sub 上。
			if u.AccountType != store.AccountHuman || u.AuthSource != store.AuthOIDC {
				return nil, false, errOIDCConflict
			}
		} else {
			roles := s.mappedRoles(ctx, cfg.ManagedRoles(), cfg.MatchRoles(id.Groups), nil)
			if member, err := s.store.GetRoleByCode(ctx, rbac.RoleMember); err == nil && !slices.Contains(cfg.ManagedRoles(), member.ID) {
				roles = dedupe(append(roles, member.ID))
			}
			roles, err := s.syncedRoles(ctx, "oidc", name, nil, roles)
			if err != nil {
				return nil, false, err
			}
			if err := s.store.SetUserRoles(ctx, u.ID, roles); err != nil {
				return nil, false, err
			}
			if err := s.store.ReplaceUserOIDCGroups(ctx, u.ID, id.Groups); err != nil {
				return nil, false, err
			}
			s.log.Info("OIDC 用户首次登录，已创建账号", "user", name, "roles", roles)
			created, err := s.store.GetUser(ctx, u.ID)
			return created, true, err
		}
	}
	// 账号按用户名找，认的却是 sub：用户名声明会变也会重名（邮箱前缀在另一个域重名、工号回收再分配），
	// 只按用户名认，后来的人会直接登进前一个人的账号。预先建好的账号还没有 sub，第一次登录时绑定。
	if u.ExternalDN != "" && u.ExternalDN != id.Subject {
		s.log.Warn("OIDC 用户名已绑定另一个 sub，拒绝登录", "user", name)
		return nil, false, errOIDCIdentity
	}
	if u.Disabled {
		return nil, false, errBadCredentials
	}
	// 严格身份绑定：预建账号第一次绑定时，若账号填了邮箱，要求 IdP 声明的邮箱与之一致。
	// 用户名常常是邮箱前缀，不同域的同名用户不能借用户名认领别人的预建账号。
	if cfg.RequireEmailVerified && u.ExternalDN == "" && u.Email != "" &&
		!strings.EqualFold(strings.TrimSpace(u.Email), strings.TrimSpace(id.Email)) {
		s.log.Warn("预建账号的邮箱与 OIDC 声明不一致，拒绝绑定", "user", u.Username)
		return nil, false, errOIDCEmailMismatch
	}
	bound := u.ExternalDN == ""
	var p store.UserPatch
	changed := false
	set := func(dst **string, cur, next string) {
		if next != "" && next != cur {
			*dst = &next
			changed = true
		}
	}
	set(&p.DisplayName, u.DisplayName, id.DisplayName)
	set(&p.Department, u.Department, id.Department)
	set(&p.Email, u.Email, id.Email)
	set(&p.ExternalDN, u.ExternalDN, id.Subject)
	if changed {
		if err := s.store.UpdateUser(ctx, u.ID, p); err != nil {
			return nil, false, err
		}
	}
	if err := s.store.ReplaceUserOIDCGroups(ctx, u.ID, id.Groups); err != nil {
		return nil, false, err
	}
	if len(cfg.RoleMappings) > 0 {
		a, err := s.store.UserAccess(ctx, u.ID)
		if err != nil {
			return nil, false, err
		}
		groups := append([]string{}, id.Groups...)
		scimGroups, err := s.store.ScimGroupNamesByUser(ctx, u.ID)
		if err != nil {
			return nil, false, err
		}
		groups = append(groups, scimGroups...)
		next, err := s.syncedRoles(ctx, "oidc", u.Username, a.RoleIDs, s.mappedRoles(ctx, cfg.ManagedRoles(), cfg.MatchRoles(groups), a.RoleIDs))
		if err != nil {
			return nil, false, err
		}
		cur := dedupe(append([]int64{}, a.RoleIDs...))
		slices.Sort(cur)
		slices.Sort(next)
		if !slices.Equal(cur, next) {
			if err := s.store.SetUserRoles(ctx, u.ID, next); err != nil {
				return nil, false, err
			}
		}
	}
	u, err := s.store.GetUser(ctx, u.ID)
	return u, bound, err
}

// mappedRoles：保留不由映射管理的角色，映射管理的按这次的组重新决定；已删除的角色跳过。
func (s *Server) mappedRoles(ctx context.Context, managed, matched, current []int64) []int64 {
	exists := map[int64]bool{}
	if roles, err := s.store.ListRoles(ctx); err == nil {
		for _, r := range roles {
			exists[r.ID] = true
		}
	}
	out := []int64{}
	for _, id := range current {
		if !slices.Contains(managed, id) {
			out = append(out, id)
		}
	}
	for _, id := range matched {
		if exists[id] {
			out = append(out, id)
		}
	}
	return dedupe(out)
}

func oidcMappings(ms []oidc.RoleMapping) []roleMapping {
	out := make([]roleMapping, len(ms))
	for i, m := range ms {
		out[i] = roleMapping{Group: m.Group, RoleID: m.RoleID}
	}
	return out
}
