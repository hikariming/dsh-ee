package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/protobuf/encoding/protowire"
)

// FeishuConfig 是一个飞书（或 Lark 国际版）自建应用。
type FeishuConfig struct {
	AppID  string
	Secret string
	Lark   bool
	// OnOther 收到不是本渠道的卡片点击时调用：同一个应用还可能承接 dsh-ee 的审批通知卡片。
	OnOther func(ctx context.Context, payload []byte) []byte
}

type feishuAdapter struct {
	cfg  FeishuConfig
	env  Env
	api  api
	base string

	mu      sync.Mutex
	token   string
	expires time.Time
	botID   string
}

func NewFeishu(cfg FeishuConfig, env Env) Adapter {
	base := env.Base
	if base == "" {
		base = "https://open.feishu.cn"
		if cfg.Lark {
			base = "https://open.larksuite.com"
		}
	}
	return &feishuAdapter{cfg: cfg, env: env, api: api{env.HTTP, "Feishu"}, base: strings.TrimRight(base, "/")}
}

func (f *feishuAdapter) Capabilities() Capabilities {
	// 卡片上限 30 KB，中文每字 3 字节。
	return Capabilities{Buttons: true, Update: true, Groups: true, Files: true, MaxText: 8000, MaxArgs: 3000}
}

func (f *feishuAdapter) tenantToken(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.token != "" && time.Now().Before(f.expires) {
		return f.token, nil
	}
	var out struct {
		Code   int    `json:"code"`
		Token  string `json:"tenant_access_token"`
		Expire int    `json:"expire"`
	}
	if err := f.api.json(ctx, http.MethodPost, f.base+"/open-apis/auth/v3/tenant_access_token/internal", nil,
		map[string]string{"app_id": f.cfg.AppID, "app_secret": f.cfg.Secret}, &out); err != nil {
		return "", err
	}
	if out.Code != 0 || out.Token == "" {
		return "", &Permanent{fmt.Errorf("Feishu rejected the App ID or App Secret (%d)", out.Code)}
	}
	f.token, f.expires = out.Token, time.Now().Add(time.Duration(max(out.Expire-300, 60))*time.Second)
	return f.token, nil
}

type feishuError struct {
	Code int
	Msg  string
}

func (e *feishuError) Error() string {
	return fmt.Sprintf("Feishu error %d: %s", e.Code, Clip(e.Msg, 200))
}

func (f *feishuAdapter) call(ctx context.Context, method, path string, in, out any) error {
	token, err := f.tenantToken(ctx)
	if err != nil {
		return err
	}
	var env struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
		Bot  json.RawMessage `json:"bot"`
	}
	if err := f.api.json(ctx, method, f.base+path, bearer(token), in, &env); err != nil {
		return err
	}
	return f.result(env.Code, env.Msg, env.Data, env.Bot, out)
}

func (f *feishuAdapter) result(code int, msg string, data, bot json.RawMessage, out any) error {
	switch code {
	case 0:
	case 99991661, 99991663, 99991668: // 令牌过期
		f.mu.Lock()
		f.token = ""
		f.mu.Unlock()
		return &feishuError{code, msg}
	case 99991400, 230020, 11232, 11233, 11247: // 限流
		return &feishuError{code, msg}
	default:
		return &Permanent{&feishuError{code, msg}}
	}
	if len(data) == 0 {
		data = bot
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

func (f *feishuAdapter) Check(ctx context.Context) (Identity, error) {
	var bot struct {
		OpenID string `json:"open_id"`
		Name   string `json:"app_name"`
	}
	if err := f.call(ctx, http.MethodGet, "/open-apis/bot/v3/info", nil, &bot); err != nil {
		return Identity{}, err
	}
	if bot.OpenID == "" {
		return Identity{}, &Permanent{errors.New("Feishu: this app has no bot capability")}
	}
	f.mu.Lock()
	f.botID = bot.OpenID
	f.mu.Unlock()
	return Identity{BotID: bot.OpenID, Name: bot.Name}, nil
}

func (f *feishuAdapter) Receive(ctx context.Context, ready func(), emit Emit) error {
	if _, err := f.Check(ctx); err != nil {
		return err
	}
	var grant struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			URL    string `json:"URL"`
			Config struct {
				PingInterval int `json:"PingInterval"`
			} `json:"ClientConfig"`
		} `json:"data"`
	}
	if err := f.api.json(ctx, http.MethodPost, f.base+"/callback/ws/endpoint", nil,
		map[string]string{"AppID": f.cfg.AppID, "AppSecret": f.cfg.Secret}, &grant); err != nil {
		return err
	}
	if grant.Code != 0 || grant.Data.URL == "" {
		return fmt.Errorf("Feishu did not open a long connection (%d): %s", grant.Code, Clip(grant.Msg, 200))
	}
	endpoint, err := url.Parse(grant.Data.URL)
	if err != nil {
		return errors.New("Feishu returned an invalid long connection address")
	}
	service, _ := strconv.ParseInt(endpoint.Query().Get("service_id"), 10, 32)
	conn, err := f.env.dial(ctx, "Feishu", grant.Data.URL, "feishu.cn", "larksuite.com", "larkoffice.com")
	if err != nil {
		return err
	}
	ping := time.Duration(grant.Data.Config.PingInterval) * time.Second
	if ping < 5*time.Second || ping > 5*time.Minute {
		ping = 2 * time.Minute
	}
	var write sync.Mutex
	send := func(fr feishuFrame) error {
		write.Lock()
		defer write.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return conn.WriteMessage(websocket.BinaryMessage, fr.marshal())
	}
	pingFrame := feishuFrame{Service: int32(service), Headers: [][2]string{{"type", "ping"}}}
	ctx, stop := keepAlive(ctx, conn, ping, func() error { return send(pingFrame) })
	defer stop()
	if err := send(pingFrame); err != nil {
		return errors.New("Feishu long connection failed")
	}
	ready()
	parts := map[string][][]byte{}
	var handlers sync.WaitGroup
	defer handlers.Wait()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(2*ping + 10*time.Second))
		kind, raw, err := conn.ReadMessage()
		if err != nil {
			return errors.New("Feishu long connection closed")
		}
		var fr feishuFrame
		if kind != websocket.BinaryMessage || fr.unmarshal(raw) != nil || fr.Method != 1 {
			continue
		}
		payload := fr.Payload
		if sum, _ := strconv.Atoi(fr.header("sum")); sum > 1 {
			// 大消息分包：凑齐再处理。乱来的包直接丢掉。
			id := fr.header("message_id")
			seq, _ := strconv.Atoi(fr.header("seq"))
			if sum > 64 || seq < 0 || seq >= sum || len(parts) > 256 {
				continue
			}
			if len(parts[id]) != sum {
				parts[id] = make([][]byte, sum)
			}
			parts[id][seq] = payload
			payload = nil
			complete := true
			for _, p := range parts[id] {
				complete = complete && p != nil
				payload = append(payload, p...)
			}
			if !complete {
				continue
			}
			delete(parts, id)
		}
		if t := fr.header("type"); t != "event" && t != "card" {
			continue
		}
		handlers.Add(1)
		go func() {
			defer handlers.Done()
			// 飞书要求 3 秒内应答，否则重发。
			c, cancel := context.WithTimeout(ctx, 2800*time.Millisecond)
			defer cancel()
			start := time.Now()
			code := 200
			data, err := f.handle(c, payload, emit)
			if err != nil {
				code = 500
			}
			fr.Payload, _ = json.Marshal(struct {
				Code int    `json:"code"`
				Data []byte `json:"data,omitempty"`
			}{code, data})
			fr.Headers = append(fr.Headers, [2]string{"biz_rt", strconv.FormatInt(time.Since(start).Milliseconds(), 10)})
			if send(fr) != nil {
				_ = conn.Close()
			}
		}()
	}
}

// ParseFeishuEvent 解析一条已经确认来自飞书的事件；handled 为假表示不是本渠道关心的。
func ParseFeishuEvent(payload []byte, botID string) (e Event, handled bool) {
	var in struct {
		Header struct {
			EventID   string `json:"event_id"`
			EventType string `json:"event_type"`
			TenantKey string `json:"tenant_key"`
		} `json:"header"`
		Event struct {
			Sender struct {
				ID struct {
					OpenID string `json:"open_id"`
				} `json:"sender_id"`
				Type      string `json:"sender_type"`
				TenantKey string `json:"tenant_key"`
			} `json:"sender"`
			Message struct {
				ID       string `json:"message_id"`
				RootID   string `json:"root_id"`
				ThreadID string `json:"thread_id"`
				ChatID   string `json:"chat_id"`
				ChatType string `json:"chat_type"`
				Type     string `json:"message_type"`
				Content  string `json:"content"`
				Mentions []struct {
					Key string `json:"key"`
					ID  struct {
						OpenID string `json:"open_id"`
					} `json:"id"`
					Name string `json:"name"`
				} `json:"mentions"`
			} `json:"message"`
			Operator struct {
				OpenID    string `json:"open_id"`
				TenantKey string `json:"tenant_key"`
			} `json:"operator"`
			Action struct {
				Value json.RawMessage `json:"value"`
			} `json:"action"`
			Context struct {
				MessageID string `json:"open_message_id"`
				ChatID    string `json:"open_chat_id"`
			} `json:"context"`
		} `json:"event"`
	}
	if json.Unmarshal(payload, &in) != nil {
		return e, false
	}
	switch in.Header.EventType {
	case "card.action.trigger":
		var v struct {
			Confirm string `json:"dshee_confirm"`
			Approve bool   `json:"approve"`
		}
		if json.Unmarshal(in.Event.Action.Value, &v) != nil || v.Confirm == "" {
			return e, false
		}
		id, err := strconv.ParseInt(v.Confirm, 10, 64)
		if err != nil || in.Header.EventID == "" {
			return e, false
		}
		return Event{ID: in.Header.EventID, ChatID: in.Event.Context.ChatID, MessageID: in.Event.Context.MessageID, SenderID: in.Event.Operator.OpenID,
			External: in.Event.Operator.TenantKey != "" && in.Event.Operator.TenantKey != in.Header.TenantKey,
			Action:   &Action{ConfirmID: id, Approve: v.Approve}}, true
	case "im.message.receive_v1":
	default:
		return e, false
	}
	m := in.Event.Message
	if in.Event.Sender.Type != "user" || in.Event.Sender.ID.OpenID == "" || m.ID == "" || m.ChatID == "" {
		return e, false
	}
	e = Event{ID: m.ID, MessageID: m.ID, ChatID: m.ChatID, Group: m.ChatType != "p2p", SenderID: in.Event.Sender.ID.OpenID,
		External: in.Event.Sender.TenantKey != "" && in.Header.TenantKey != "" && in.Event.Sender.TenantKey != in.Header.TenantKey}
	if e.Group {
		e.ThreadID = m.ThreadID
		mentioned := false
		for _, at := range m.Mentions {
			mentioned = mentioned || at.ID.OpenID == botID && botID != ""
		}
		if !mentioned {
			return e, false
		}
	}
	switch m.Type {
	case "text":
		var c struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(m.Content), &c)
		e.Text = c.Text
	case "post":
		var c struct {
			Title   string `json:"title"`
			Content [][]struct {
				Tag      string `json:"tag"`
				Text     string `json:"text"`
				Href     string `json:"href"`
				UserID   string `json:"user_id"`
				ImageKey string `json:"image_key"`
			} `json:"content"`
		}
		_ = json.Unmarshal([]byte(m.Content), &c)
		lines := []string{}
		if c.Title != "" {
			lines = append(lines, c.Title)
		}
		for _, row := range c.Content {
			line := ""
			for _, el := range row {
				switch el.Tag {
				case "a":
					line += el.Text + " (" + el.Href + ")"
				case "at":
					line += el.UserID
				case "img":
					e.Files = append(e.Files, File{Key: el.ImageKey, Name: "image.png", Kind: "image"})
				default:
					line += el.Text
				}
			}
			lines = append(lines, line)
		}
		e.Text = strings.Join(lines, "\n")
	case "image", "file":
		var c struct {
			ImageKey string `json:"image_key"`
			FileKey  string `json:"file_key"`
			Name     string `json:"file_name"`
		}
		_ = json.Unmarshal([]byte(m.Content), &c)
		if c.ImageKey != "" {
			e.Files = []File{{Key: c.ImageKey, Name: "image.png", Kind: "image"}}
		} else if c.FileKey != "" {
			e.Files = []File{{Key: c.FileKey, Name: c.Name, Kind: "file"}}
		}
	default:
		e.Unsupported = true
	}
	for _, at := range m.Mentions {
		name := "@" + at.Name
		if at.ID.OpenID == botID {
			name = ""
		}
		e.Text = strings.ReplaceAll(e.Text, at.Key, name)
	}
	e.Text = strings.TrimSpace(e.Text)
	return e, true
}

func (f *feishuAdapter) handle(ctx context.Context, payload []byte, emit Emit) ([]byte, error) {
	f.mu.Lock()
	botID := f.botID
	f.mu.Unlock()
	e, ok := ParseFeishuEvent(payload, botID)
	if !ok {
		if f.cfg.OnOther != nil {
			return f.cfg.OnOther(ctx, payload), nil
		}
		return nil, nil
	}
	reply, err := emit(ctx, e)
	if err != nil || reply == nil {
		return nil, err
	}
	return FeishuReply(reply), nil
}

// FeishuReply 是卡片点击的应答：弹一条提示，并把卡片换成处理后的样子。
func FeishuReply(reply *Reply) []byte {
	out := map[string]any{}
	if reply.Toast != "" {
		kind := "error"
		if reply.OK {
			kind = "success"
		}
		out["toast"] = map[string]string{"type": kind, "content": reply.Toast}
	}
	if reply.Card != nil {
		out["card"] = map[string]any{"type": "raw", "data": feishuCard(Message{Approval: reply.Card})}
	}
	raw, _ := json.Marshal(out)
	return raw
}

func feishuCard(m Message) map[string]any {
	card := map[string]any{"schema": "2.0", "config": map[string]any{"update_multi": true}}
	if m.Approval == nil {
		card["body"] = map[string]any{"elements": []any{map[string]any{"tag": "markdown", "content": m.Text}}}
		return card
	}
	a := m.Approval
	elements := []any{map[string]any{"tag": "markdown", "content": a.Body}}
	button := func(text, style string, behavior map[string]any) map[string]any {
		return map[string]any{"tag": "column", "width": "auto", "elements": []any{map[string]any{
			"tag": "button", "type": style, "text": map[string]string{"tag": "plain_text", "content": text}, "behaviors": []any{behavior},
		}}}
	}
	columns := []any{}
	if a.Approve != "" && a.Reject != "" {
		id := strconv.FormatInt(a.ConfirmID, 10)
		columns = append(columns,
			button(a.Approve, "primary", map[string]any{"type": "callback", "value": map[string]any{"dshee_confirm": id, "approve": true}}),
			button(a.Reject, "danger", map[string]any{"type": "callback", "value": map[string]any{"dshee_confirm": id, "approve": false}}))
	}
	if a.URL != "" {
		columns = append(columns, button(a.URLText, "default", map[string]any{"type": "open_url", "default_url": a.URL}))
	}
	if len(columns) > 0 {
		elements = append(elements, map[string]any{"tag": "column_set", "columns": columns})
	}
	card["header"] = map[string]any{"title": map[string]string{"tag": "plain_text", "content": a.Title}, "template": "orange"}
	card["body"] = map[string]any{"elements": elements}
	return card
}

func (f *feishuAdapter) Send(ctx context.Context, to Target, m Message) (string, error) {
	kind, content := "interactive", any(nil)
	if m.File != nil {
		key, err := f.upload(ctx, m.File)
		if err != nil {
			return "", err
		}
		kind, content = "file", map[string]string{"file_key": key}
	} else {
		content = feishuCard(m)
	}
	raw, err := json.Marshal(content)
	if err != nil {
		return "", err
	}
	body := map[string]any{"msg_type": kind, "content": string(raw)}
	if m.Key != "" {
		body["uuid"] = m.Key // 一小时内同一个 uuid 只发一条
	}
	path := "/open-apis/im/v1/messages/" + url.PathEscape(to.ReplyTo) + "/reply"
	if to.ReplyTo == "" {
		idType, id := "chat_id", to.ChatID
		if id == "" {
			idType, id = "open_id", to.UserID
		}
		path, body["receive_id"] = "/open-apis/im/v1/messages?receive_id_type="+idType, id
	} else if to.ThreadID != "" {
		body["reply_in_thread"] = true
	}
	var out struct {
		ID string `json:"message_id"`
	}
	if err := f.call(ctx, http.MethodPost, path, body, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

func (f *feishuAdapter) Update(ctx context.Context, ref string, m Message) error {
	raw, err := json.Marshal(feishuCard(m))
	if err != nil {
		return err
	}
	return f.call(ctx, http.MethodPatch, "/open-apis/im/v1/messages/"+url.PathEscape(ref), map[string]string{"content": string(raw)}, nil)
}

func (f *feishuAdapter) upload(ctx context.Context, u *Upload) (string, error) {
	token, err := f.tenantToken(ctx)
	if err != nil {
		return "", err
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("file_type", "stream")
	_ = w.WriteField("file_name", u.Name)
	part, err := w.CreateFormFile("file", u.Name)
	if err != nil {
		return "", err
	}
	_, _ = part.Write(u.Data)
	_ = w.Close()
	h := bearer(token)
	h.Set("Content-Type", w.FormDataContentType())
	raw, _, err := f.api.do(ctx, http.MethodPost, f.base+"/open-apis/im/v1/files", h, &body, maxJSON)
	var env struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &env) != nil {
		if err == nil {
			err = errors.New("Feishu: unexpected upload response")
		}
		return "", err
	}
	var out struct {
		Key string `json:"file_key"`
	}
	if err := f.result(env.Code, env.Msg, env.Data, nil, &out); err != nil {
		return "", err
	}
	return out.Key, nil
}

func (f *feishuAdapter) Download(ctx context.Context, e Event, file File) (string, []byte, error) {
	token, err := f.tenantToken(ctx)
	if err != nil {
		return "", nil, err
	}
	raw, _, err := f.api.do(ctx, http.MethodGet, f.base+"/open-apis/im/v1/messages/"+url.PathEscape(e.MessageID)+"/resources/"+
		url.PathEscape(file.Key)+"?type="+url.QueryEscape(file.Kind), bearer(token), nil, MaxFile)
	return file.Name, raw, err
}

func (f *feishuAdapter) Chat(ctx context.Context, chatID string) (string, bool, error) {
	var out struct {
		Name     string `json:"name"`
		External bool   `json:"external"`
	}
	err := f.call(ctx, http.MethodGet, "/open-apis/im/v1/chats/"+url.PathEscape(chatID), nil, &out)
	return out.Name, out.External, err
}

// keepAlive 定期发心跳；ctx 取消或心跳失败时关闭连接，让读循环退出。
func keepAlive(ctx context.Context, conn *websocket.Conn, every time.Duration, ping func() error) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer conn.Close()
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if ping() != nil {
					return
				}
			}
		}
	}()
	return ctx, func() { cancel(); <-done }
}

// feishuFrame 是飞书长连接的帧（官方 SDK 的 pbbp2.Frame），只有几个字段，手写编解码。
type feishuFrame struct {
	SeqID, LogID    uint64
	Service, Method int32
	Headers         [][2]string
	Encoding, Type  string
	Payload         []byte
	LogIDNew        string
}

func (f *feishuFrame) header(key string) string {
	for _, h := range f.Headers {
		if h[0] == key {
			return h[1]
		}
	}
	return ""
}

func (f feishuFrame) marshal() []byte {
	var b []byte
	varint := func(n protowire.Number, v uint64) {
		b = protowire.AppendVarint(protowire.AppendTag(b, n, protowire.VarintType), v)
	}
	varint(1, f.SeqID)
	varint(2, f.LogID)
	varint(3, uint64(int64(f.Service)))
	varint(4, uint64(int64(f.Method)))
	for _, h := range f.Headers {
		var kv []byte
		kv = protowire.AppendString(protowire.AppendTag(kv, 1, protowire.BytesType), h[0])
		kv = protowire.AppendString(protowire.AppendTag(kv, 2, protowire.BytesType), h[1])
		b = protowire.AppendBytes(protowire.AppendTag(b, 5, protowire.BytesType), kv)
	}
	b = protowire.AppendString(protowire.AppendTag(b, 6, protowire.BytesType), f.Encoding)
	b = protowire.AppendString(protowire.AppendTag(b, 7, protowire.BytesType), f.Type)
	b = protowire.AppendBytes(protowire.AppendTag(b, 8, protowire.BytesType), f.Payload)
	return protowire.AppendString(protowire.AppendTag(b, 9, protowire.BytesType), f.LogIDNew)
}

func (f *feishuFrame) unmarshal(b []byte) error {
	return protoFields(b, func(n protowire.Number, v uint64, raw []byte) error {
		switch n {
		case 1:
			f.SeqID = v
		case 2:
			f.LogID = v
		case 3:
			f.Service = int32(v)
		case 4:
			f.Method = int32(v)
		case 5:
			var kv [2]string
			if err := protoFields(raw, func(n protowire.Number, _ uint64, raw []byte) error {
				if n == 1 || n == 2 {
					kv[n-1] = string(raw)
				}
				return nil
			}); err != nil {
				return err
			}
			f.Headers = append(f.Headers, kv)
		case 6:
			f.Encoding = string(raw)
		case 7:
			f.Type = string(raw)
		case 8:
			f.Payload = append([]byte(nil), raw...)
		case 9:
			f.LogIDNew = string(raw)
		}
		return nil
	})
}

func protoFields(b []byte, field func(protowire.Number, uint64, []byte) error) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var v uint64
		var raw []byte
		switch typ {
		case protowire.VarintType:
			v, n = protowire.ConsumeVarint(b)
		case protowire.BytesType:
			raw, n = protowire.ConsumeBytes(b)
		default:
			n = protowire.ConsumeFieldValue(num, typ, b)
		}
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		if err := field(num, v, raw); err != nil {
			return err
		}
	}
	return nil
}
