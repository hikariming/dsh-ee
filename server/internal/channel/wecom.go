package channel

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// WeComConfig 是企业微信的智能机器人（API 模式、长连接）。同一个机器人同时只能有一条连接。
type WeComConfig struct {
	BotID  string
	Secret string
}

type wecomAdapter struct {
	cfg WeComConfig
	env Env
	api api

	mu   sync.Mutex
	conn *wecomConn
}

func NewWeCom(cfg WeComConfig, env Env) Adapter {
	return &wecomAdapter{cfg: cfg, env: env, api: api{env.HTTP, "WeCom"}}
}

func (w *wecomAdapter) Capabilities() Capabilities {
	// markdown 上限 20480 字节。
	return Capabilities{Buttons: true, Groups: true, Files: true, MaxText: 6000, MaxArgs: 300}
}

type wecomFrame struct {
	Cmd     string `json:"cmd,omitempty"`
	Headers struct {
		ReqID string `json:"req_id"`
	} `json:"headers"`
	Body    json.RawMessage `json:"body,omitempty"`
	ErrCode int             `json:"errcode,omitempty"`
	ErrMsg  string          `json:"errmsg,omitempty"`
}

type wecomConn struct {
	ws      *websocket.Conn
	write   sync.Mutex
	mu      sync.Mutex
	pending map[string]chan wecomFrame
	closed  bool
}

func (c *wecomConn) send(cmd, reqID string, body any) error {
	f := wecomFrame{Cmd: cmd}
	f.Headers.ReqID = reqID
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		f.Body = raw
	}
	c.write.Lock()
	defer c.write.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := c.ws.WriteJSON(f); err != nil {
		_ = c.ws.Close()
		return ErrNotConnected
	}
	return nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// request 发一条命令并等回执。
func (c *wecomConn) request(ctx context.Context, cmd string, body, out any) error {
	id := cmd + "_" + randomHex(8)
	ack := make(chan wecomFrame, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrNotConnected
	}
	c.pending[id] = ack
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	if err := c.send(cmd, id, body); err != nil {
		return err
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return errors.New("WeCom did not acknowledge in time")
	case f, ok := <-ack:
		if !ok {
			return ErrNotConnected
		}
		switch f.ErrCode {
		case 0:
		case -1, 45009, 45033, 846607: // 系统繁忙、频率限制
			return fmt.Errorf("WeCom error %d: %s", f.ErrCode, Clip(f.ErrMsg, 200))
		default:
			return &Permanent{fmt.Errorf("WeCom error %d: %s", f.ErrCode, Clip(f.ErrMsg, 200))}
		}
		if out == nil || len(f.Body) == 0 {
			return nil
		}
		return json.Unmarshal(f.Body, out)
	}
}

// open 建立连接并认证。认证结果也走回执，所以先起读循环。
func (w *wecomAdapter) open(ctx context.Context, emit Emit, ready func()) error {
	endpoint := w.env.Base
	if endpoint == "" {
		endpoint = "wss://openws.work.weixin.qq.com"
	}
	ws, err := w.env.dial(ctx, "WeCom", endpoint, "work.weixin.qq.com")
	if err != nil {
		return err
	}
	c := &wecomConn{ws: ws, pending: map[string]chan wecomFrame{}}
	ctx, stop := keepAlive(ctx, ws, 30*time.Second, func() error { return c.send("ping", "ping_"+randomHex(8), nil) })
	defer stop()
	result := make(chan error, 1)
	var handlers sync.WaitGroup
	go func() {
		result <- w.read(ctx, c, emit, &handlers)
		c.mu.Lock()
		c.closed = true
		for id, ack := range c.pending {
			close(ack)
			delete(c.pending, id)
		}
		c.mu.Unlock()
	}()
	if err := c.request(ctx, "aibot_subscribe", map[string]string{"bot_id": w.cfg.BotID, "secret": w.cfg.Secret}, nil); err != nil {
		_ = ws.Close()
		<-result
		return err
	}
	if emit == nil { // 只测试连接
		_ = ws.Close()
		<-result
		return nil
	}
	w.mu.Lock()
	w.conn = c
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		if w.conn == c {
			w.conn = nil
		}
		w.mu.Unlock()
	}()
	ready()
	err = <-result
	handlers.Wait()
	return err
}

// Check 会短暂建立连接；正在使用的连接会因此被企业微信断开，随后自动重连。已连上时直接返回。
func (w *wecomAdapter) Check(ctx context.Context) (Identity, error) {
	w.mu.Lock()
	live := w.conn != nil
	w.mu.Unlock()
	if !live {
		if err := w.open(ctx, nil, nil); err != nil {
			return Identity{}, err
		}
	}
	return Identity{BotID: w.cfg.BotID, Name: w.cfg.BotID}, nil
}

func (w *wecomAdapter) Receive(ctx context.Context, ready func(), emit Emit) error {
	return w.open(ctx, emit, ready)
}

func (w *wecomAdapter) read(ctx context.Context, c *wecomConn, emit Emit, handlers *sync.WaitGroup) error {
	for {
		_ = c.ws.SetReadDeadline(time.Now().Add(90 * time.Second))
		var f wecomFrame
		if err := c.ws.ReadJSON(&f); err != nil {
			return errors.New("WeCom connection closed")
		}
		if f.Cmd == "" {
			c.mu.Lock()
			ack := c.pending[f.Headers.ReqID]
			delete(c.pending, f.Headers.ReqID)
			c.mu.Unlock()
			if ack != nil {
				ack <- f
			}
			continue
		}
		if emit == nil || (f.Cmd != "aibot_msg_callback" && f.Cmd != "aibot_event_callback") {
			continue
		}
		e, kind := parseWeCom(f.Body)
		if kind == "disconnected_event" {
			return ErrReplaced
		}
		if kind == "" {
			continue
		}
		handlers.Add(1)
		go func() {
			defer handlers.Done()
			// 企业微信长连接不要求应答消息，存不下来时自己重试几次。
			for try := 0; ; try++ {
				t, cancel := context.WithTimeout(ctx, 4*time.Second)
				reply, err := emit(t, e)
				cancel()
				if err == nil {
					if reply != nil && reply.Card != nil {
						_ = c.send("aibot_respond_update_msg", f.Headers.ReqID, map[string]any{
							"response_type": "update_template_card", "template_card": wecomCard(reply.Card, e.MessageID)})
					}
					return
				}
				if try == 5 || ctx.Err() != nil {
					return
				}
				select {
				case <-ctx.Done():
				case <-time.After(time.Duration(try+1) * time.Second):
				}
			}
		}()
	}
}

var wecomMention = regexp.MustCompile(`^(@\S+\s*)+`)

func parseWeCom(body json.RawMessage) (e Event, kind string) {
	type media struct {
		URL string `json:"url"`
		Key string `json:"aeskey"`
	}
	type text struct {
		Content string `json:"content"`
	}
	var in struct {
		ID       string `json:"msgid"`
		ChatID   string `json:"chatid"`
		ChatType string `json:"chattype"`
		From     struct {
			UserID string `json:"userid"`
		} `json:"from"`
		Type  string `json:"msgtype"`
		Text  text   `json:"text"`
		Voice text   `json:"voice"`
		Image media  `json:"image"`
		File  media  `json:"file"`
		Mixed struct {
			Items []struct {
				Type  string `json:"msgtype"`
				Text  text   `json:"text"`
				Image media  `json:"image"`
			} `json:"msg_item"`
		} `json:"mixed"`
		Event struct {
			Type string `json:"eventtype"`
			Card struct {
				Key    string `json:"event_key"`
				TaskID string `json:"task_id"`
			} `json:"template_card_event"`
			Key    string `json:"event_key"`
			TaskID string `json:"task_id"`
		} `json:"event"`
	}
	if json.Unmarshal(body, &in) != nil {
		return e, ""
	}
	if in.Type == "event" {
		if in.Event.Type == "disconnected_event" {
			return e, in.Event.Type
		}
		key, task := in.Event.Key, in.Event.TaskID
		if key == "" {
			key, task = in.Event.Card.Key, in.Event.Card.TaskID
		}
		decision, id, _ := strings.Cut(key, ":")
		confirm, err := strconv.ParseInt(id, 10, 64)
		if in.Event.Type != "template_card_event" || err != nil || (decision != "approve" && decision != "reject") || in.ID == "" || in.From.UserID == "" {
			return e, ""
		}
		return Event{ID: in.ID, MessageID: task, ChatID: in.ChatID, SenderID: in.From.UserID, Action: &Action{ConfirmID: confirm, Approve: decision == "approve"}}, "action"
	}
	if in.ID == "" || in.From.UserID == "" {
		return e, ""
	}
	e = Event{ID: in.ID, MessageID: in.ID, Group: in.ChatType == "group", ChatID: in.ChatID, SenderID: in.From.UserID}
	if !e.Group {
		e.ChatID = in.From.UserID // 单聊的会话就是员工本人
	}
	image := func(m media) {
		e.Files = append(e.Files, File{Key: m.URL, Secret: m.Key, Name: "image.png", Kind: "image"})
	}
	switch in.Type {
	case "text":
		e.Text = in.Text.Content
	case "voice":
		e.Text = in.Voice.Content // 企业微信已经转成文字
	case "image":
		image(in.Image)
	case "file":
		e.Files = append(e.Files, File{Key: in.File.URL, Secret: in.File.Key, Kind: "file"})
	case "mixed":
		lines := []string{}
		for _, it := range in.Mixed.Items {
			if it.Type == "image" {
				image(it.Image)
			} else {
				lines = append(lines, it.Text.Content)
			}
		}
		e.Text = strings.Join(lines, "\n")
	default:
		e.Unsupported = true
	}
	if e.Group {
		e.Text = wecomMention.ReplaceAllString(strings.TrimSpace(e.Text), "")
	}
	e.Text = strings.TrimSpace(e.Text)
	return e, "message"
}

func wecomCard(a *Approval, taskID string) map[string]any {
	card := map[string]any{"task_id": taskID, "main_title": map[string]string{"title": Clip(a.Title, 36)}, "sub_title_text": a.Plain}
	if a.Approve != "" && a.Reject != "" {
		id := strconv.FormatInt(a.ConfirmID, 10)
		card["card_type"] = "button_interaction"
		card["button_list"] = []any{
			map[string]any{"text": a.Approve, "style": 1, "key": "approve:" + id},
			map[string]any{"text": a.Reject, "style": 2, "key": "reject:" + id},
		}
		if a.URL != "" {
			card["card_action"] = map[string]any{"type": 1, "url": a.URL}
		}
		return card
	}
	// 文本通知卡片必须带跳转地址。
	link := a.URL
	if link == "" {
		link = "https://work.weixin.qq.com"
	}
	card["card_type"], card["card_action"] = "text_notice", map[string]any{"type": 1, "url": link}
	if a.URL != "" {
		card["jump_list"] = []any{map[string]any{"type": 1, "title": a.URLText, "url": a.URL}}
	}
	return card
}

func (w *wecomAdapter) live() (*wecomConn, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn == nil {
		return nil, ErrNotConnected
	}
	return w.conn, nil
}

func (w *wecomAdapter) Send(ctx context.Context, to Target, m Message) (string, error) {
	c, err := w.live()
	if err != nil {
		return "", err
	}
	chat := to.ChatID
	if chat == "" {
		chat = to.UserID
	}
	body := map[string]any{"chatid": chat}
	ref := ""
	switch {
	case m.File != nil:
		id, err := c.upload(ctx, m.File)
		if err != nil {
			return "", err
		}
		body["msgtype"], body["file"] = "file", map[string]string{"media_id": id}
	case m.Approval != nil:
		// task_id 每张卡唯一，只能用字母、数字和 _-@。
		ref = "dshee_" + strconv.FormatInt(m.Approval.ConfirmID, 10) + "_" + randomHex(4)
		body["msgtype"], body["template_card"] = "template_card", wecomCard(m.Approval, ref)
	default:
		body["msgtype"], body["markdown"] = "markdown", map[string]string{"content": m.Text}
	}
	return ref, c.request(ctx, "aibot_send_msg", body, nil)
}

func (c *wecomConn) upload(ctx context.Context, u *Upload) (string, error) {
	const chunk = 512 << 10
	sum := md5.Sum(u.Data)
	total := (len(u.Data) + chunk - 1) / chunk
	if total == 0 || total > 100 {
		return "", &Permanent{errors.New("WeCom: file is empty or too large")}
	}
	var start struct {
		ID string `json:"upload_id"`
	}
	if err := c.request(ctx, "aibot_upload_media_init", map[string]any{"type": "file", "filename": u.Name, "total_size": len(u.Data),
		"total_chunks": total, "md5": hex.EncodeToString(sum[:])}, &start); err != nil {
		return "", err
	}
	for i := 0; i < total; i++ {
		part := u.Data[i*chunk : min((i+1)*chunk, len(u.Data))]
		if err := c.request(ctx, "aibot_upload_media_chunk", map[string]any{"upload_id": start.ID, "chunk_index": i,
			"base64_data": base64.StdEncoding.EncodeToString(part)}, nil); err != nil {
			return "", err
		}
	}
	var done struct {
		ID string `json:"media_id"`
	}
	if err := c.request(ctx, "aibot_upload_media_finish", map[string]string{"upload_id": start.ID}, &done); err != nil {
		return "", err
	}
	return done.ID, nil
}

func (w *wecomAdapter) Update(context.Context, string, Message) error { return ErrUnsupported }

func (w *wecomAdapter) Chat(context.Context, string) (string, bool, error) {
	return "", false, ErrUnsupported // 智能机器人没有查询群资料的接口
}

// Download 下载并解密附件。地址 5 分钟内有效。
func (w *wecomAdapter) Download(ctx context.Context, _ Event, f File) (string, []byte, error) {
	// 附件放在腾讯云对象存储上。
	if !w.env.allowed(f.Key, "https", "qq.com", "myqcloud.com", "qpic.cn", "tencentcos.cn", "weixin.com") {
		return "", nil, &Permanent{errors.New("WeCom returned an unexpected file address")}
	}
	raw, h, err := w.api.do(ctx, http.MethodGet, f.Key, nil, nil, MaxFile+32)
	if err != nil {
		return "", nil, err
	}
	name := f.Name
	if _, p, err := mime.ParseMediaType(h.Get("Content-Disposition")); err == nil && p["filename"] != "" {
		name = path.Base(p["filename"])
	}
	if f.Secret == "" {
		return name, raw, nil
	}
	plain, err := wecomDecrypt(raw, f.Secret)
	return name, plain, err
}

// wecomDecrypt：AES-256-CBC，IV 是密钥的前 16 字节，按 32 字节做 PKCS#7 填充。
func wecomDecrypt(raw []byte, secret string) ([]byte, error) {
	bad := &Permanent{errors.New("WeCom: file could not be decrypted")}
	key, err := base64.StdEncoding.DecodeString(secret)
	if err != nil {
		key, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(secret, "="))
	}
	if err != nil || len(key) != 32 || len(raw) == 0 || len(raw)%aes.BlockSize != 0 {
		return nil, bad
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, bad
	}
	out := make([]byte, len(raw))
	cipher.NewCBCDecrypter(block, key[:16]).CryptBlocks(out, raw)
	return unpad(out, 32, bad)
}

func unpad(b []byte, limit int, bad error) ([]byte, error) {
	n := int(b[len(b)-1])
	if n < 1 || n > limit || n > len(b) {
		return nil, bad
	}
	for _, v := range b[len(b)-n:] {
		if int(v) != n {
			return nil, bad
		}
	}
	return b[:len(b)-n], nil
}
