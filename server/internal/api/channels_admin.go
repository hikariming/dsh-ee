package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/boombuler/barcode"
	"github.com/boombuler/barcode/qr"

	"github.com/hikariming/dsh-ee/server/internal/channel"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

const (
	auditChannelSave     = "channel.save"
	auditChannelDelete   = "channel.delete"
	auditChannelGroup    = "channel.group"
	auditChannelTemplate = "channel.template"
	auditChannelLink     = "channel.link"
	auditChannelUnlink   = "channel.unlink"

	channelBindTTL = 10 * time.Minute
	// 去掉容易看错的 0 O 1 I
	channelBindAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	channelBindCodeLen  = 8

	channelAssetsMax = 200
)

type channelView struct {
	*store.Channel
	// 只告诉管理员有没有填，不返回内容
	SecretSet   bool   `json:"secret_set"`
	AppTokenSet bool   `json:"app_token_set"`
	Problem     string `json:"problem,omitempty"`
}

func (s *Server) channelView(ch *store.Channel) channelView {
	v := channelView{Channel: ch}
	_, k, err := s.channelSettings(ch)
	if err != nil {
		v.Problem = err.Error()
	}
	v.SecretSet, v.AppTokenSet = k.Secret != "", k.AppToken != ""
	return v
}

// scopeOption 是可以放进允许清单的一项。
type scopeOption struct {
	Ref   string `json:"ref"`
	Title string `json:"title"`
	Kind  string `json:"kind"`
}

func (s *Server) scopeOptions(ctx context.Context) ([]scopeOption, error) {
	out := []scopeOption{}
	assets, err := s.store.ListAssets(ctx, store.KindConnection)
	if err != nil {
		return nil, err
	}
	for _, a := range assets {
		out = append(out, scopeOption{store.ConnectionRef(a.ID), a.Title, "connection"})
	}
	bases, err := s.store.ListKBases(ctx)
	if err != nil {
		return nil, err
	}
	for _, b := range bases {
		out = append(out, scopeOption{store.KBaseRef(b.ID), b.Title, "knowledge"})
	}
	return out, nil
}

// GET /api/admin/channels：移动办公页需要的全部内容。
func (s *Server) handleChannels(w http.ResponseWriter, r *http.Request) {
	if !s.runtimeAvailable(w) {
		return
	}
	ctx := r.Context()
	list, err := s.store.Channels(ctx)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	views := make([]channelView, len(list))
	for i, ch := range list {
		views[i] = s.channelView(ch)
	}
	groups, err := s.store.ChannelGroups(ctx)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	failures, err := s.store.ChannelFailures(ctx)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	templates, err := s.store.RuntimeBotTemplates(ctx)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	options, err := s.scopeOptions(ctx)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	base, _ := s.connectBase(ctx, nil)
	writeJSON(w, http.StatusOK, map[string]any{"channels": views, "groups": groups, "failures": failures, "templates": templates, "options": options, "base_url": base})
}

// POST /api/admin/channels、PUT /api/admin/channels/{id}。密钥留空表示不改。
func (s *Server) handleSaveChannel(w http.ResponseWriter, r *http.Request) {
	if !s.runtimeAvailable(w) {
		return
	}
	var in struct {
		Platform    string `json:"platform"`
		Name        string `json:"name"`
		AppID       string `json:"app_id"`
		CorpID      string `json:"corp_id"`
		Region      string `json:"region"`
		Secret      string `json:"secret"`
		AppToken    string `json:"app_token"`
		Enabled     bool   `json:"enabled"`
		LinkOnly    bool   `json:"link_only"`
		HourlyLimit int    `json:"hourly_limit"`
	}
	var id int64
	if r.Method == http.MethodPut {
		var ok bool
		if id, ok = pathID(w, r); !ok {
			return
		}
	}
	if !readJSON(w, r, &in) {
		return
	}
	ch := &store.Channel{Platform: in.Platform}
	var cfg channelConfig
	var key channelSecret
	if id != 0 {
		old, err := s.store.Channel(r.Context(), id)
		if notFound(err) {
			writeErr(w, http.StatusNotFound, "渠道不存在")
			return
		}
		if err != nil {
			s.internalErr(w, r, err)
			return
		}
		if in.Platform != "" && in.Platform != old.Platform {
			writeErr(w, http.StatusBadRequest, "平台不能修改，请新建一个渠道")
			return
		}
		ch = old
		// 密钥解不开时当作没填，管理员可以重新填写。
		cfg, key, _ = s.channelSettings(old)
	}
	if !slices.Contains(channel.Platforms, ch.Platform) {
		writeErr(w, http.StatusBadRequest, "不支持这个平台")
		return
	}
	trim := strings.TrimSpace
	if app := trim(in.AppID); app != cfg.AppID {
		cfg.Bot = ""
		if id != 0 && trim(in.Secret) == "" && ch.Platform != channel.WeChat && ch.Platform != channel.Slack {
			writeErr(w, http.StatusBadRequest, "换应用时要重新填写密钥")
			return
		}
		cfg.AppID = app
	}
	cfg.CorpID, cfg.Region = trim(in.CorpID), in.Region
	if v := trim(in.Secret); v != "" {
		key.Secret = v
	}
	if v := trim(in.AppToken); v != "" {
		key.AppToken = v
	}
	ch.Name, ch.Enabled, ch.LinkOnly, ch.HourlyLimit = trim(in.Name), in.Enabled, in.LinkOnly, in.HourlyLimit
	if ch.HourlyLimit == 0 {
		ch.HourlyLimit = channelHourlyDefault
	}
	problem := ""
	switch {
	case ch.Name == "" || utf8.RuneCountInString(ch.Name) > 128:
		problem = "请填写名称（最多 128 个字）"
	case ch.HourlyLimit < 1 || ch.HourlyLimit > 10000:
		problem = "每小时上限要在 1 到 10000 之间"
	case len(cfg.AppID) > 255 || len(cfg.CorpID) > 255 || len(key.Secret) > 1024 || len(key.AppToken) > 1024:
		problem = "填写的内容太长"
	case ch.Platform == channel.Feishu && (cfg.AppID == "" || key.Secret == ""):
		problem = "请填写飞书应用的 App ID 和 App Secret"
	case ch.Platform == channel.Feishu && cfg.Region != "" && cfg.Region != "lark":
		problem = "区域只能是飞书或 Lark"
	case ch.Platform == channel.Slack && (!strings.HasPrefix(key.Secret, "xoxb-") || !strings.HasPrefix(key.AppToken, "xapp-")):
		problem = "请填写 Slack 的 Bot Token（xoxb- 开头）和 App Token（xapp- 开头）"
	case ch.Platform == channel.WeCom && (cfg.AppID == "" || key.Secret == ""):
		problem = "请填写企业微信智能机器人的 Bot ID 和 Secret"
	case ch.Platform == channel.DingTalk && (cfg.AppID == "" || cfg.CorpID == "" || key.Secret == ""):
		problem = "请填写钉钉应用的 AppKey、AppSecret 和企业 CorpId"
	}
	if problem != "" {
		writeErr(w, http.StatusBadRequest, problem)
		return
	}
	// 同一个机器人接两次会互相抢连接，个人微信全站也只需要一个。
	list, err := s.store.Channels(r.Context())
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	for _, other := range list {
		if other.ID == ch.ID || other.Platform != ch.Platform {
			continue
		}
		c, k, _ := s.channelSettings(other)
		if ch.Platform == channel.WeChat || cfg.AppID != "" && c.AppID == cfg.AppID || ch.Platform == channel.Slack && k.Secret == key.Secret {
			writeErr(w, http.StatusConflict, "这个机器人已经接入过了")
			return
		}
	}
	if ch.Config, err = json.Marshal(cfg); err != nil {
		s.internalErr(w, r, err)
		return
	}
	raw, _ := json.Marshal(key)
	if ch.Secret, err = s.box.Seal(raw); err != nil {
		s.internalErr(w, r, err)
		return
	}
	if err := s.store.SaveChannel(r.Context(), ch); err != nil {
		s.internalErr(w, r, err)
		return
	}
	s.audit(r, auditChannelSave, "channel:"+itoa64(ch.ID), map[string]any{"platform": ch.Platform, "name": ch.Name, "enabled": ch.Enabled,
		"link_only": ch.LinkOnly, "secret_changed": in.Secret != "" || in.AppToken != ""})
	saved, err := s.store.Channel(r.Context(), ch.ID)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.channelView(saved))
}

func (s *Server) loadChannel(w http.ResponseWriter, r *http.Request) (*store.Channel, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return nil, false
	}
	ch, err := s.store.Channel(r.Context(), id)
	if notFound(err) {
		writeErr(w, http.StatusNotFound, "渠道不存在")
		return nil, false
	}
	if err != nil {
		s.internalErr(w, r, err)
		return nil, false
	}
	return ch, true
}

func (s *Server) handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
	ch, ok := s.loadChannel(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteChannel(r.Context(), ch.ID); err != nil {
		s.internalErr(w, r, err)
		return
	}
	s.audit(r, auditChannelDelete, "channel:"+itoa64(ch.ID), map[string]any{"platform": ch.Platform, "name": ch.Name})
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/admin/channels/{id}/test：用存下的密钥连一次平台，返回机器人名。
func (s *Server) handleTestChannel(w http.ResponseWriter, r *http.Request) {
	ch, ok := s.loadChannel(w, r)
	if !ok {
		return
	}
	if ch.Platform == channel.WeCom && ch.Enabled && ch.Status == "connected" {
		// 企业微信一个机器人只能有一条连接，再连一次会把正在用的挤掉。
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	adapter, err := s.newChannelAdapter(ch)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	id, err := adapter.Check(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "连接失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "bot": id.Name, "tenant": id.Tenant})
}

// normalizeScopeRefs 去重并检查允许清单；nil 表示不限制，空数组表示什么都不能用。
func (s *Server) normalizeScopeRefs(ctx context.Context, refs []string) ([]string, error) {
	if refs == nil {
		return nil, nil
	}
	options, err := s.scopeOptions(ctx)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, o := range options {
		if slices.Contains(refs, o.Ref) {
			out = append(out, o.Ref)
		}
	}
	return out[:min(len(out), channelAssetsMax)], nil
}

// PUT /api/admin/channel-groups/{id} {enabled, assets}
func (s *Server) handleSaveChannelGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Enabled bool     `json:"enabled"`
		Assets  []string `json:"assets"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	g, err := s.store.ChannelGroup(r.Context(), id)
	if notFound(err) {
		writeErr(w, http.StatusNotFound, "群不存在")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	assets, err := s.normalizeScopeRefs(r.Context(), in.Assets)
	if err == nil {
		err = s.store.SaveChannelGroup(r.Context(), id, in.Enabled, assets)
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	s.audit(r, auditChannelGroup, "channel:"+itoa64(g.ChannelID), map[string]any{"group": g.Name, "chat_id": g.ChatID, "enabled": in.Enabled, "assets": assets})
	if g, err = s.store.ChannelGroup(r.Context(), id); err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func (s *Server) handleRetryChannelOut(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.store.RetryChannelOut(r.Context(), id); err != nil {
		writeErr(w, http.StatusConflict, "这条消息已经发送，或内容已经清理，不能重发")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/admin/bot-templates、PUT /api/admin/bot-templates/{id}：默认助手。
func (s *Server) handleSaveBotTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.runtimeAvailable(w) {
		return
	}
	var in struct {
		Name              string   `json:"name"`
		Prompt            string   `json:"prompt"`
		Department        string   `json:"department"`
		ApprovalMode      string   `json:"approval_mode"`
		ApprovalRules     []string `json:"approval_rules"`
		ConfirmFullAccess bool     `json:"confirm_full_access"`
		Assets            []string `json:"assets"`
		Enabled           bool     `json:"enabled"`
	}
	var id int64
	if r.Method == http.MethodPut {
		var ok bool
		if id, ok = pathID(w, r); !ok {
			return
		}
	}
	if !readJSON(w, r, &in) {
		return
	}
	previous := ""
	if id != 0 {
		list, err := s.store.RuntimeBotTemplates(r.Context())
		if err != nil {
			s.internalErr(w, r, err)
			return
		}
		for _, t := range list {
			if t.ID == id {
				previous = t.ApprovalMode
			}
		}
		if previous == "" {
			writeErr(w, http.StatusNotFound, "默认助手不存在")
			return
		}
	}
	rules, ok := normalizeRuntimeApprovalRules(in.ApprovalRules)
	if !ok {
		writeErrCode(w, http.StatusBadRequest, codeRuntimeApprovalInvalidRules, map[string]any{"max": runtimeApprovalMaxRules}, "自动审批规则不合法")
		return
	}
	if !checkRuntimeApprovalChange(w, runtimeApprovalInput{Mode: in.ApprovalMode, ConfirmFullAccess: in.ConfirmFullAccess}, previous) {
		return
	}
	assets, err := s.normalizeScopeRefs(r.Context(), in.Assets)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	t := &store.RuntimeBotTemplate{ID: id, Name: strings.TrimSpace(in.Name), Prompt: strings.TrimSpace(in.Prompt), Department: strings.TrimSpace(in.Department),
		ApprovalMode: in.ApprovalMode, ApprovalRules: rules, Assets: assets, Enabled: in.Enabled}
	if t.Name == "" || utf8.RuneCountInString(t.Name) > 128 || t.Prompt == "" || len(t.Prompt) > 8000 || strings.ContainsRune(t.Prompt, 0) ||
		utf8.RuneCountInString(t.Department) > 128 {
		writeErr(w, http.StatusBadRequest, "请填写名称（最多 128 个字）和说明（最多 8000 字节）")
		return
	}
	err = s.store.SaveRuntimeBotTemplate(r.Context(), t)
	if errors.Is(err, store.ErrDuplicate) {
		writeErr(w, http.StatusConflict, "这个部门已经有默认助手了")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	s.audit(r, auditChannelTemplate, "template:"+itoa64(t.ID), map[string]any{"name": t.Name, "department": t.Department, "enabled": t.Enabled,
		"approval_mode": t.ApprovalMode, "approval_rules": t.ApprovalRules, "assets": t.Assets, "from": previous})
	writeJSON(w, http.StatusOK, t)
}

// ---- 员工自己的绑定 ----

type myChannel struct {
	ID       int64  `json:"id"`
	Platform string `json:"platform"`
	Name     string `json:"name"`
	Bot      string `json:"bot"`
	Linked   bool   `json:"linked"`
	// Login 表示靠企业账号登录自动认出来的，不用绑定
	Login   bool   `json:"login"`
	Expired bool   `json:"expired"`
	Problem string `json:"problem,omitempty"`
}

// GET /api/me/channels
func (s *Server) handleMyChannels(w http.ResponseWriter, r *http.Request) {
	out := []myChannel{}
	ctx, u := r.Context(), currentUser(r)
	if s.opts.Runtime.Provider == nil || s.opts.DemoSite != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": out})
		return
	}
	// 管理员账号用不了云端机器人，不显示。
	if _, err := s.runtimeEmployee(ctx, u.ID); notFound(err) {
		writeJSON(w, http.StatusOK, map[string]any{"items": out})
		return
	} else if err != nil {
		s.internalErr(w, r, err)
		return
	}
	list, err := s.store.EnabledChannels(ctx)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	accounts, err := s.store.ChannelAccountsByUser(ctx, u.ID)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	for _, ch := range list {
		var cfg channelConfig
		_ = json.Unmarshal(ch.Config, &cfg)
		m := myChannel{ID: ch.ID, Platform: ch.Platform, Name: ch.Name, Bot: cfg.Bot}
		for _, a := range accounts {
			if a.ChannelID == ch.ID {
				m.Linked, m.Expired, m.Problem = true, a.Expired, a.Problem
			}
		}
		if !m.Linked {
			m.Login = s.channelLoginLinked(ctx, ch, cfg, u)
		}
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// channelLoginLinked：这位员工是不是已经用同一个应用登录过，机器人能直接认出来。
func (s *Server) channelLoginLinked(ctx context.Context, ch *store.Channel, c channelConfig, u *store.User) bool {
	sender := ""
	switch ch.Platform {
	case channel.Feishu:
		if cfg, _, err := s.loadOIDCByPreset(ctx, "feishu"); err == nil && cfg != nil && cfg.Enabled && cfg.ClientID == c.AppID {
			sender, _ = s.chatSender(ctx, u, "feishu", "feishu:")
		}
	case channel.DingTalk:
		if cfg, err := s.loadDingTalkBotConfig(ctx); err == nil && cfg != nil && cfg.Enabled && cfg.DingTalkCorpID == c.CorpID {
			if key, err := s.dingTalkIdentity(ctx, cfg, u); err == nil {
				sender = key.sender
			}
		}
	}
	return sender != ""
}

// POST /api/me/channels/code：生成绑定码，私聊发给机器人就完成绑定。
func (s *Server) handleChannelCode(w http.ResponseWriter, r *http.Request) {
	if !s.runtimeAvailable(w) {
		return
	}
	u := currentUser(r)
	if _, err := s.runtimeEmployee(r.Context(), u.ID); err != nil {
		if notFound(err) {
			writeErr(w, http.StatusForbidden, "你的账号不能使用云助手")
			return
		}
		s.internalErr(w, r, err)
		return
	}
	var b strings.Builder
	for range channelBindCodeLen {
		b.WriteByte(channelBindAlphabet[randomInt(int64(len(channelBindAlphabet)))])
	}
	if err := s.store.CreateChannelBindCode(r.Context(), u.ID, secret.Hash(b.String()), channelBindTTL); err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": b.String(), "expires_in": int(channelBindTTL.Seconds())})
}

// DELETE /api/me/channels/{id}：解除绑定；个人微信的令牌一起删掉，连接几秒内断开。
func (s *Server) handleChannelUnlink(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	removed, err := s.store.UnlinkChannelAccount(r.Context(), id, currentUser(r).ID)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if removed {
		s.audit(r, auditChannelUnlink, "channel:"+itoa64(id), nil)
	}
	w.WriteHeader(http.StatusNoContent)
}

// wechatSession 是扫码途中的状态，加密后放在浏览器里，不占服务端内存，多实例也能接着查。
type wechatSession struct {
	User    int64               `json:"u"`
	Channel int64               `json:"c"`
	Expires time.Time           `json:"e"`
	Login   channel.WeChatLogin `json:"l"`
}

func (s *Server) sealWeChat(v wechatSession) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sealed, err := s.box.Seal(raw)
	return base64.RawURLEncoding.EncodeToString(sealed), err
}

func (s *Server) wechatChannel(w http.ResponseWriter, r *http.Request) (*store.Channel, bool) {
	if !s.runtimeAvailable(w) {
		return nil, false
	}
	ch, ok := s.loadChannel(w, r)
	if !ok {
		return nil, false
	}
	if ch.Platform != channel.WeChat || !ch.Enabled {
		writeErr(w, http.StatusNotFound, "个人微信没有开启")
		return nil, false
	}
	if _, err := s.runtimeEmployee(r.Context(), currentUser(r).ID); notFound(err) {
		writeErr(w, http.StatusForbidden, "你的账号不能使用云助手")
		return nil, false
	} else if err != nil {
		s.internalErr(w, r, err)
		return nil, false
	}
	return ch, true
}

func qrPNG(content string) (string, error) {
	code, err := qr.Encode(content, qr.M, qr.Auto)
	if err != nil {
		return "", err
	}
	if code, err = barcode.Scale(code, 240, 240); err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := png.Encode(&b, code); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes()), nil
}

// POST /api/me/channels/{id}/wechat：取一个二维码。
func (s *Server) handleWeChatStart(w http.ResponseWriter, r *http.Request) {
	ch, ok := s.wechatChannel(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	login, err := channel.StartWeChatLogin(ctx, s.channelAgent(), s.channelEnv(channel.WeChat))
	if err != nil {
		writeErr(w, http.StatusBadGateway, "取不到微信二维码："+err.Error())
		return
	}
	image, err := qrPNG(login.Content)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	session, err := s.sealWeChat(wechatSession{User: currentUser(r).ID, Channel: ch.ID, Expires: time.Now().Add(10 * time.Minute), Login: *login})
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"session": session, "qr_png": image})
}

// POST /api/me/channels/{id}/wechat/poll {session, code}：查一次扫码状态，确认后完成绑定。
func (s *Server) handleWeChatPoll(w http.ResponseWriter, r *http.Request) {
	ch, ok := s.wechatChannel(w, r)
	if !ok {
		return
	}
	var in struct {
		Session string `json:"session"`
		Code    string `json:"code"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	u := currentUser(r)
	var v wechatSession
	sealed, err := base64.RawURLEncoding.DecodeString(in.Session)
	if err == nil {
		var raw []byte
		if raw, err = s.box.Open(sealed); err == nil {
			err = json.Unmarshal(raw, &v)
		}
	}
	if err != nil || v.User != u.ID || v.Channel != ch.ID || time.Now().After(v.Expires) || len(in.Code) > 16 {
		writeErr(w, http.StatusBadRequest, "二维码已失效，请重新获取")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	status, err := channel.PollWeChatLogin(ctx, v.Login, in.Code, s.channelAgent(), s.channelEnv(channel.WeChat))
	if err != nil {
		writeErr(w, http.StatusBadGateway, "查询微信扫码状态失败："+err.Error())
		return
	}
	if status.State == "confirmed" {
		token, err := s.box.Seal([]byte(status.Token))
		if err != nil {
			s.internalErr(w, r, err)
			return
		}
		err = s.store.LinkChannelAccount(r.Context(), &store.ChannelAccount{ChannelID: ch.ID, UserID: u.ID, Subject: status.Owner, Secret: token, BaseURL: status.Base})
		if errors.Is(err, store.ErrDuplicate) {
			writeErr(w, http.StatusConflict, "这个微信已经绑定了另一位员工")
			return
		}
		if err != nil {
			s.internalErr(w, r, err)
			return
		}
		s.audit(r, auditChannelLink, "channel:"+strconv.FormatInt(ch.ID, 10), map[string]any{"platform": ch.Platform})
		writeJSON(w, http.StatusOK, map[string]any{"state": "confirmed"})
		return
	}
	v.Login.Base = status.Base
	session, err := s.sealWeChat(v)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": status.State, "session": session})
}
