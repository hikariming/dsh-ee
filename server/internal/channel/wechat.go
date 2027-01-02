package channel

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 个人微信走腾讯发布的 iLink 接口（@tencent-weixin/openclaw-weixin 的协议）：每位员工扫码得到一个令牌，
// 每个令牌一条 HTTP 长轮询，只有私聊。

const (
	wechatBase       = "https://ilinkai.weixin.qq.com"
	wechatCDN        = "https://novac2c.cdn.weixin.qq.com/c2c"
	wechatProtocol   = "2.4.10" // 对照的官方插件版本
	wechatStaleToken = -14
)

// WeChatAccount 是一位员工绑定的微信。
type WeChatAccount struct {
	ID    int64
	Token string
	Base  string
	// Owner 是扫码的那个微信号；只收他发的消息，也只发给他。
	Owner  string
	Cursor string
	// ContextToken 是员工最近一条消息带来的，回复时要带上。
	ContextToken string
}

// WeChatAccounts 由业务层实现，令牌加密保存。
type WeChatAccounts interface {
	WeChatAccounts(ctx context.Context) ([]WeChatAccount, error)
	WeChatAccount(ctx context.Context, id int64) (*WeChatAccount, error)
	SaveWeChatCursor(ctx context.Context, id int64, cursor, contextToken string) error
	// SetWeChatStatus 记录连接情况；expired 表示令牌失效，要重新扫码。
	SetWeChatStatus(ctx context.Context, id int64, problem string, expired bool)
}

type wechatAdapter struct {
	accounts WeChatAccounts
	env      Env
	api      api
	agent    string
}

// NewWeChat 的 agent 如实报告我们是谁（对应协议里的 bot_agent）。
func NewWeChat(accounts WeChatAccounts, agent string, env Env) Adapter {
	return &wechatAdapter{accounts: accounts, env: env, api: api{env.HTTP, "WeChat"}, agent: agent}
}

func (w *wechatAdapter) Capabilities() Capabilities {
	return Capabilities{Files: true, MaxText: 2000, MaxArgs: 1200}
}

func (w *wechatAdapter) Check(context.Context) (Identity, error) {
	return Identity{Name: "WeChat"}, nil // 没有企业级密钥，每位员工自己扫码
}

func wechatHeader(token string) http.Header {
	var n [4]byte
	_, _ = rand.Read(n[:])
	var version int
	for _, p := range strings.Split(wechatProtocol, ".") {
		v, _ := strconv.Atoi(p)
		version = version<<8 | v&0xff
	}
	h := http.Header{
		"Authorizationtype":       {"ilink_bot_token"},
		"X-Wechat-Uin":            {base64.StdEncoding.EncodeToString([]byte(strconv.FormatUint(uint64(binary.BigEndian.Uint32(n[:])), 10)))},
		"Ilink-App-Id":            {"bot"},
		"Ilink-App-Clientversion": {strconv.Itoa(version)},
	}
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	return h
}

func (w *wechatAdapter) base(a *WeChatAccount) (string, error) {
	if w.env.Base != "" {
		return w.env.Base, nil
	}
	if a == nil || a.Base == "" {
		return wechatBase, nil
	}
	if !w.env.allowed(a.Base, "https", "weixin.qq.com") {
		return "", &Permanent{errors.New("WeChat: unexpected service address")}
	}
	return strings.TrimRight(a.Base, "/"), nil
}

func (w *wechatAdapter) call(ctx context.Context, a *WeChatAccount, path string, in map[string]any, out any) error {
	base, err := w.base(a)
	if err != nil {
		return err
	}
	token := ""
	if a != nil {
		token = a.Token
	}
	in["base_info"] = map[string]string{"channel_version": wechatProtocol, "bot_agent": w.agent}
	return w.api.json(ctx, http.MethodPost, base+"/ilink/bot/"+path, wechatHeader(token), in, out)
}

type wechatMedia struct {
	Param string `json:"encrypt_query_param,omitempty"`
	Key   string `json:"aes_key,omitempty"`
	Type  int    `json:"encrypt_type,omitempty"`
	URL   string `json:"full_url,omitempty"`
}

type wechatItem struct {
	Type int `json:"type"`
	Text *struct {
		Text string `json:"text"`
	} `json:"text_item,omitempty"`
	Image *struct {
		Media wechatMedia `json:"media"`
		Key   string      `json:"aeskey,omitempty"`
	} `json:"image_item,omitempty"`
	Voice *struct {
		Text string `json:"text"`
	} `json:"voice_item,omitempty"`
	File *struct {
		Media wechatMedia `json:"media"`
		Name  string      `json:"file_name"`
		Len   string      `json:"len,omitempty"`
	} `json:"file_item,omitempty"`
}

type wechatMessage struct {
	ID      json.RawMessage `json:"message_id"`
	From    string          `json:"from_user_id"`
	Group   string          `json:"group_id"`
	Type    int             `json:"message_type"`
	Items   []wechatItem    `json:"item_list"`
	Context string          `json:"context_token"`
}

// Receive 给每个绑定开一条长轮询；新绑定和解绑几秒内生效。
func (w *wechatAdapter) Receive(ctx context.Context, ready func(), emit Emit) error {
	type poll struct {
		cancel context.CancelFunc
		token  string
	}
	running := map[int64]poll{}
	var wg sync.WaitGroup
	defer wg.Wait()
	defer func() {
		for _, p := range running {
			p.cancel()
		}
	}()
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	first := true
	for {
		list, err := w.accounts.WeChatAccounts(ctx)
		if err != nil {
			return err
		}
		if first {
			ready()
			first = false
		}
		seen := map[int64]bool{}
		for _, a := range list {
			seen[a.ID] = true
			if p, ok := running[a.ID]; ok {
				if p.token == a.Token {
					continue
				}
				p.cancel()
			}
			c, cancel := context.WithCancel(ctx)
			running[a.ID] = poll{cancel, a.Token}
			wg.Add(1)
			go func() {
				defer wg.Done()
				w.poll(c, a, emit)
			}()
		}
		for id, p := range running {
			if !seen[id] {
				p.cancel()
				delete(running, id)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func (w *wechatAdapter) poll(ctx context.Context, a WeChatAccount, emit Emit) {
	timeout, failures, healthy := 35*time.Second, 0, false
	for ctx.Err() == nil {
		c, cancel := context.WithTimeout(ctx, timeout+10*time.Second)
		var out struct {
			Ret      int             `json:"ret"`
			Code     int             `json:"errcode"`
			Messages []wechatMessage `json:"msgs"`
			Cursor   string          `json:"get_updates_buf"`
			Timeout  int             `json:"longpolling_timeout_ms"`
		}
		err := w.call(c, &a, "getupdates", map[string]any{"get_updates_buf": a.Cursor}, &out)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			continue // 这段时间没有新消息
		}
		if err == nil && (out.Code == wechatStaleToken || out.Ret == wechatStaleToken) {
			w.accounts.SetWeChatStatus(ctx, a.ID, "WeChat sign-in expired", true)
			return
		}
		if err == nil && (out.Ret != 0 || out.Code != 0) {
			err = fmt.Errorf("WeChat error %d/%d", out.Ret, out.Code)
		}
		if err == nil {
			// 先全部存下来再推进游标：中途失败会重新收到，由消息 ID 去重。
			latest := a.ContextToken
			for _, m := range out.Messages {
				e, ok := parseWeChat(a, m)
				if !ok {
					continue
				}
				if m.Context != "" {
					latest = m.Context
				}
				if err == nil {
					_, err = emit(ctx, e)
				}
			}
			if err == nil && (out.Cursor != "" && out.Cursor != a.Cursor || latest != a.ContextToken) {
				cursor := a.Cursor
				if out.Cursor != "" {
					cursor = out.Cursor
				}
				if err = w.accounts.SaveWeChatCursor(ctx, a.ID, cursor, latest); err == nil {
					a.Cursor, a.ContextToken = cursor, latest
				}
			}
		}
		if err != nil {
			failures++
			healthy = false
			if failures == 3 {
				w.accounts.SetWeChatStatus(ctx, a.ID, err.Error(), false)
			}
			wait := min(time.Duration(failures)*2*time.Second, 30*time.Second)
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
			continue
		}
		failures = 0
		if !healthy {
			healthy = true
			w.accounts.SetWeChatStatus(ctx, a.ID, "", false)
		}
		if t := time.Duration(out.Timeout) * time.Millisecond; t >= time.Second && t <= 2*time.Minute {
			timeout = t
		}
	}
}

func parseWeChat(a WeChatAccount, m wechatMessage) (e Event, ok bool) {
	id := strings.Trim(string(m.ID), `"`)
	if m.Type == 2 || m.Group != "" || m.From == "" || m.From != a.Owner || id == "" || id == "null" {
		return e, false
	}
	account := strconv.FormatInt(a.ID, 10)
	e = Event{ID: account + ":" + id, MessageID: id, ChatID: m.From, SenderID: m.From, Account: account}
	lines := []string{}
	for _, it := range m.Items {
		switch {
		case it.Text != nil:
			lines = append(lines, it.Text.Text)
		case it.Voice != nil && it.Voice.Text != "":
			lines = append(lines, it.Voice.Text)
		case it.Image != nil:
			key := it.Image.Media.Key
			if it.Image.Key != "" { // 图片的密钥可能单独给，是十六进制
				key = base64.StdEncoding.EncodeToString([]byte(it.Image.Key))
			}
			e.Files = append(e.Files, File{Key: wechatFileURL(it.Image.Media), Secret: key, Name: "image.png", Kind: "image"})
		case it.File != nil:
			e.Files = append(e.Files, File{Key: wechatFileURL(it.File.Media), Secret: it.File.Media.Key, Name: it.File.Name, Kind: "file"})
		default:
			e.Unsupported = true
		}
	}
	e.Text = strings.TrimSpace(strings.Join(lines, "\n"))
	e.Unsupported = e.Unsupported && e.Text == "" && len(e.Files) == 0
	return e, true
}

func wechatFileURL(m wechatMedia) string {
	if m.URL != "" {
		return m.URL
	}
	return wechatCDN + "/download?encrypted_query_param=" + url.QueryEscape(m.Param)
}

func (w *wechatAdapter) account(ctx context.Context, to string) (*WeChatAccount, error) {
	id, _ := strconv.ParseInt(to, 10, 64)
	a, err := w.accounts.WeChatAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, &Permanent{errors.New("WeChat account is no longer linked")}
	}
	return a, nil
}

func (w *wechatAdapter) Send(ctx context.Context, to Target, m Message) (string, error) {
	a, err := w.account(ctx, to.Account)
	if err != nil {
		return "", err
	}
	item := map[string]any{"type": 1, "text_item": map[string]string{"text": m.Text}}
	if m.File != nil {
		if item, err = w.upload(ctx, a, m.File); err != nil {
			return "", err
		}
	} else if m.Text == "" {
		return "", &Permanent{ErrUnsupported}
	}
	client := m.Key
	if client == "" {
		client = randomHex(16)
	}
	var out struct {
		Ret int             `json:"ret"`
		ID  json.RawMessage `json:"message_id"`
	}
	err = w.call(ctx, a, "sendmessage", map[string]any{"msg": map[string]any{
		"from_user_id": "", "to_user_id": a.Owner, "client_id": client, "message_type": 2, "message_state": 2,
		"item_list": []any{item}, "context_token": a.ContextToken,
	}}, &out)
	if err != nil {
		return "", err
	}
	if out.Ret == wechatStaleToken {
		w.accounts.SetWeChatStatus(ctx, a.ID, "WeChat sign-in expired", true)
		return "", &Permanent{errors.New("WeChat sign-in expired")}
	}
	id := strings.Trim(string(out.ID), `"`)
	if out.Ret != 0 || id == "" || id == "null" || id == "0" {
		// 已知问题：接口返回成功，员工却收不到。没有消息 ID 就不算送达。
		return "", ErrUndelivered
	}
	return id, nil
}

func (w *wechatAdapter) Update(context.Context, string, Message) error { return ErrUnsupported }
func (w *wechatAdapter) Chat(context.Context, string) (string, bool, error) {
	return "", false, ErrUnsupported
}

func (w *wechatAdapter) upload(ctx context.Context, a *WeChatAccount, u *Upload) (map[string]any, error) {
	key := make([]byte, 16)
	_, _ = rand.Read(key)
	sealed := ecbEncrypt(u.Data, key)
	sum := md5.Sum(u.Data)
	fileKey := randomHex(16)
	var grant struct {
		Param string `json:"upload_param"`
		URL   string `json:"upload_full_url"`
	}
	if err := w.call(ctx, a, "getuploadurl", map[string]any{"filekey": fileKey, "media_type": 3, "to_user_id": a.Owner, "rawsize": len(u.Data),
		"rawfilemd5": hex.EncodeToString(sum[:]), "filesize": len(sealed), "no_need_thumb": true, "aeskey": hex.EncodeToString(key)}, &grant); err != nil {
		return nil, err
	}
	target := grant.URL
	if target == "" && grant.Param != "" {
		target = wechatCDN + "/upload?encrypted_query_param=" + url.QueryEscape(grant.Param) + "&filekey=" + fileKey
	}
	if !w.env.allowed(target, "https", "weixin.qq.com") {
		return nil, &Permanent{errors.New("WeChat returned an unexpected upload address")}
	}
	_, h, err := w.api.do(ctx, http.MethodPost, target, http.Header{"Content-Type": {"application/octet-stream"}}, bytes.NewReader(sealed), maxJSON)
	if err != nil {
		return nil, err
	}
	param := h.Get("X-Encrypted-Param")
	if param == "" {
		return nil, errors.New("WeChat did not accept the file")
	}
	return map[string]any{"type": 4, "file_item": map[string]any{"file_name": u.Name, "len": strconv.Itoa(len(u.Data)), "media": wechatMedia{
		Param: param, Key: base64.StdEncoding.EncodeToString([]byte(hex.EncodeToString(key))), Type: 1}}}, nil
}

func (w *wechatAdapter) Download(ctx context.Context, _ Event, f File) (string, []byte, error) {
	if !w.env.allowed(f.Key, "https", "weixin.qq.com") {
		return "", nil, &Permanent{errors.New("WeChat returned an unexpected file address")}
	}
	raw, _, err := w.api.do(ctx, http.MethodGet, f.Key, nil, nil, MaxFile+16)
	if err != nil || f.Secret == "" {
		return f.Name, raw, err
	}
	plain, err := ecbDecrypt(raw, f.Secret)
	return f.Name, plain, err
}

// 微信文件用 AES-128-ECB；标准库故意不提供 ECB，逐块处理。
func ecbEncrypt(data, key []byte) []byte {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // 密钥长度固定为 16
	}
	pad := 16 - len(data)%16
	out := append(append(make([]byte, 0, len(data)+pad), data...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	for i := 0; i < len(out); i += 16 {
		block.Encrypt(out[i:i+16], out[i:i+16])
	}
	return out
}

func ecbDecrypt(raw []byte, secret string) ([]byte, error) {
	bad := &Permanent{errors.New("WeChat: file could not be decrypted")}
	key, err := base64.StdEncoding.DecodeString(secret)
	if err == nil && len(key) == 32 { // 里面是十六进制文本
		key, err = hex.DecodeString(string(key))
	}
	if err != nil || len(key) != 16 || len(raw) == 0 || len(raw)%16 != 0 {
		return nil, bad
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, bad
	}
	out := make([]byte, len(raw))
	for i := 0; i < len(raw); i += 16 {
		block.Decrypt(out[i:i+16], raw[i:i+16])
	}
	return unpad(out, 16, bad)
}

// WeChatLogin 是一次扫码。
type WeChatLogin struct {
	// QR 用来查询状态，Content 是二维码的内容。
	QR      string
	Content string
	Base    string
}

type WeChatLoginStatus struct {
	// State：wait、scanned、verify（要输入手机上的数字）、expired、linked（这个微信已连过别的机器人）、confirmed
	State string
	Token string
	Base  string
	Owner string
}

func StartWeChatLogin(ctx context.Context, agent string, env Env) (*WeChatLogin, error) {
	w := &wechatAdapter{env: env, api: api{env.HTTP, "WeChat"}, agent: agent}
	var out struct {
		QR      string `json:"qrcode"`
		Content string `json:"qrcode_img_content"`
	}
	if err := w.call(ctx, nil, "get_bot_qrcode?bot_type=3", map[string]any{"local_token_list": []string{}}, &out); err != nil {
		return nil, err
	}
	if out.QR == "" || out.Content == "" {
		return nil, errors.New("WeChat did not return a QR code")
	}
	return &WeChatLogin{QR: out.QR, Content: out.Content}, nil
}

// PollWeChatLogin 查询扫码状态；服务端会把请求挂起一会儿。Base 可能变，下次查询用返回的那个。
func PollWeChatLogin(ctx context.Context, l WeChatLogin, code, agent string, env Env) (*WeChatLoginStatus, error) {
	w := &wechatAdapter{env: env, api: api{env.HTTP, "WeChat"}, agent: agent}
	base, err := w.base(&WeChatAccount{Base: l.Base})
	if err != nil {
		return nil, err
	}
	q := url.Values{"qrcode": {l.QR}}
	if code != "" {
		q.Set("verify_code", code)
	}
	var out struct {
		Status   string `json:"status"`
		Token    string `json:"bot_token"`
		Base     string `json:"baseurl"`
		Owner    string `json:"ilink_user_id"`
		Redirect string `json:"redirect_host"`
	}
	if err := w.api.json(ctx, http.MethodGet, base+"/ilink/bot/get_qrcode_status?"+q.Encode(), wechatHeader(""), nil, &out); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return &WeChatLoginStatus{State: "wait", Base: l.Base}, nil
		}
		return nil, err
	}
	s := &WeChatLoginStatus{State: "wait", Base: l.Base}
	switch out.Status {
	case "scaned":
		s.State = "scanned"
	case "scaned_but_redirect":
		s.State = "scanned"
		if out.Redirect != "" {
			s.Base = "https://" + out.Redirect
			if _, err := w.base(&WeChatAccount{Base: s.Base}); err != nil {
				return nil, err
			}
		}
	case "need_verifycode":
		s.State = "verify"
	case "expired", "verify_code_blocked":
		s.State = "expired"
	case "binded_redirect":
		s.State = "linked"
	case "confirmed":
		if out.Token == "" || out.Owner == "" {
			return nil, errors.New("WeChat did not return an account")
		}
		s.State, s.Token, s.Owner = "confirmed", out.Token, out.Owner
		if out.Base != "" {
			s.Base = out.Base
		}
		if _, err := w.base(&WeChatAccount{Base: s.Base}); err != nil {
			return nil, err
		}
	}
	return s, nil
}
