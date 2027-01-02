package channel

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// platform 是聊天平台的假服务端：HTTP 接口按路径应答，WebSocket 交给 ws。
type platform struct {
	t     *testing.T
	srv   *httptest.Server
	mu    sync.Mutex
	calls []call
	reply func(c call) (int, string)
	ws    func(*websocket.Conn)
}

type call struct {
	Path, Query, Auth string
	Header            http.Header
	Body              string
}

func newPlatform(t *testing.T) *platform {
	p := &platform{t: t}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if websocket.IsWebSocketUpgrade(r) {
			c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err == nil {
				defer c.Close()
				p.ws(c)
			}
			return
		}
		raw, _ := io.ReadAll(r.Body)
		c := call{r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), r.Header, string(raw)}
		p.mu.Lock()
		p.calls = append(p.calls, c)
		p.mu.Unlock()
		code, body := p.reply(c)
		if strings.HasPrefix(body, "HEADER ") {
			k, v, _ := strings.Cut(strings.TrimPrefix(body, "HEADER "), "=")
			w.Header().Set(k, v)
			body = ""
		}
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *platform) env() Env { return Env{HTTP: p.srv.Client(), Base: p.srv.URL, Insecure: true} }
func (p *platform) wsURL() string {
	return "ws" + strings.TrimPrefix(p.srv.URL, "http") + "/ws?service_id=7"
}

func (p *platform) last(path string) call {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := len(p.calls) - 1; i >= 0; i-- {
		if p.calls[i].Path == path {
			return p.calls[i]
		}
	}
	p.t.Fatalf("no call to %s", path)
	return call{}
}

func testContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestFeishuFrameRoundTrip(t *testing.T) {
	in := feishuFrame{SeqID: 1 << 40, LogID: 3, Service: 9, Method: 1, Headers: [][2]string{{"type", "event"}, {"sum", "1"}}, Payload: []byte("{}"), LogIDNew: "x"}
	var out feishuFrame
	must(t, out.unmarshal(in.marshal()))
	if out.SeqID != in.SeqID || out.Service != 9 || out.Method != 1 || out.header("type") != "event" || string(out.Payload) != "{}" || out.LogIDNew != "x" {
		t.Fatalf("%+v", out)
	}
	if out.unmarshal([]byte{0xff, 0xff}) == nil {
		t.Fatal("broken frame accepted")
	}
}

func TestFeishu(t *testing.T) {
	p := newPlatform(t)
	p.reply = func(c call) (int, string) {
		switch {
		case strings.HasSuffix(c.Path, "/tenant_access_token/internal"):
			return 200, `{"code":0,"tenant_access_token":"tok","expire":7200}`
		case c.Path == "/open-apis/bot/v3/info":
			return 200, `{"code":0,"bot":{"open_id":"ou_bot","app_name":"云助手"}}`
		case c.Path == "/callback/ws/endpoint":
			return 200, `{"code":0,"data":{"URL":"` + p.wsURL() + `","ClientConfig":{"PingInterval":120}}}`
		case strings.HasSuffix(c.Path, "/resources/file_1"):
			return 200, "file-bytes"
		case c.Path == "/open-apis/im/v1/files":
			return 200, `{"code":0,"data":{"file_key":"fk"}}`
		case c.Path == "/open-apis/im/v1/chats/oc_ext":
			return 200, `{"code":0,"data":{"name":"客户群","external":true}}`
		case strings.HasSuffix(c.Path, "/reply"):
			return 400, `{"code":230002,"msg":"bot not in chat"}`
		}
		return 200, `{"code":0,"data":{"message_id":"om_sent"}}`
	}
	acks := make(chan feishuFrame, 8)
	event := func(chatType, text, mention string) string {
		return `{"schema":"2.0","header":{"event_id":"e1","event_type":"im.message.receive_v1","tenant_key":"t1"},"event":{"sender":{"sender_id":{"open_id":"ou_li"},"sender_type":"user","tenant_key":"t1"},
		"message":{"message_id":"om_1","chat_id":"oc_1","chat_type":"` + chatType + `","message_type":"text","content":"{\"text\":\"` + text + `\"}","mentions":[` + mention + `]}}}`
	}
	p.ws = func(c *websocket.Conn) {
		_, first, err := c.ReadMessage()
		var ping feishuFrame
		if err != nil || ping.unmarshal(first) != nil || ping.header("type") != "ping" || ping.Service != 7 {
			t.Errorf("no ping: %v %+v", err, ping)
		}
		send := func(id, kind, payload string, sum, seq int) {
			f := feishuFrame{Method: 1, Service: 7, Headers: [][2]string{{"type", kind}, {"message_id", id}, {"sum", string(rune('0' + sum))}, {"seq", string(rune('0' + seq))}}, Payload: []byte(payload)}
			_ = c.WriteMessage(websocket.BinaryMessage, f.marshal())
		}
		whole := event("group", "@_user_1 查库存", `{"key":"@_user_1","id":{"open_id":"ou_bot"},"name":"云助手"}`)
		send("m1", "event", whole[:60], 2, 0) // 分包
		send("m1", "event", whole[60:], 2, 1)
		send("m2", "event", event("group", "不是对机器人说的", ""), 1, 0)
		send("m3", "card", `{"schema":"2.0","header":{"event_id":"e3","event_type":"card.action.trigger","tenant_key":"t1"},"event":{"operator":{"open_id":"ou_li","tenant_key":"t1"},
			"action":{"tag":"button","value":{"dshee_confirm":"42","approve":true}},"context":{"open_message_id":"om_card","open_chat_id":"oc_1"}}}`, 1, 0)
		for range 3 {
			_, raw, err := c.ReadMessage()
			if err != nil {
				return
			}
			var f feishuFrame
			_ = f.unmarshal(raw)
			acks <- f
		}
	}
	a := NewFeishu(FeishuConfig{AppID: "cli_1", Secret: "s"}, p.env())
	ctx := testContext(t)
	var mu sync.Mutex
	var got []Event
	ready := false
	_ = a.Receive(ctx, func() { ready = true }, func(_ context.Context, e Event) (*Reply, error) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, e)
		if e.Action != nil {
			return &Reply{Toast: "已批准", OK: true, Card: &Approval{Title: "已批准", Body: "x"}}, nil
		}
		return nil, nil
	})
	if !ready || len(got) != 2 {
		t.Fatalf("ready=%v events=%+v", ready, got)
	}
	for _, e := range got {
		if e.Action != nil {
			if e.Action.ConfirmID != 42 || !e.Action.Approve || e.MessageID != "om_card" || e.SenderID != "ou_li" {
				t.Fatalf("action %+v", e)
			}
		} else if e.Text != "查库存" || !e.Group || e.ID != "om_1" || e.External {
			t.Fatalf("message %+v", e)
		}
	}
	card := false
	for range 3 {
		var ack struct {
			Code int    `json:"code"`
			Data []byte `json:"data"`
		}
		f := <-acks
		must(t, json.Unmarshal(f.Payload, &ack))
		if ack.Code != 200 || f.header("biz_rt") == "" {
			t.Fatalf("ack %s", f.Payload)
		}
		card = card || strings.Contains(string(ack.Data), `"toast"`) && strings.Contains(string(ack.Data), `"raw"`)
	}
	if !card {
		t.Fatal("card click was not answered with the updated card")
	}

	ref, err := a.Send(ctx, Target{UserID: "ou_li"}, Message{Key: "k1", Approval: &Approval{ConfirmID: 42, Title: "需要确认", Body: "建单", Approve: "批准", Reject: "拒绝", URL: "https://x/confirm/42", URLText: "打开"}})
	must(t, err)
	sent := p.last("/open-apis/im/v1/messages")
	if ref != "om_sent" || sent.Query != "receive_id_type=open_id" || sent.Auth != "Bearer tok" || !strings.Contains(sent.Body, `"uuid":"k1"`) || !strings.Contains(sent.Body, `dshee_confirm`) {
		t.Fatalf("%q %+v", ref, sent)
	}
	must(t, a.Update(ctx, ref, Message{Text: "进度"}))
	_, err = a.Send(ctx, Target{ChatID: "oc_1", ReplyTo: "om_1"}, Message{Text: "hi"})
	if !IsPermanent(err) {
		t.Fatalf("business error must not be retried: %v", err)
	}
	_, data, err := a.Download(ctx, Event{MessageID: "om_1"}, File{Key: "file_1", Name: "a.docx", Kind: "file"})
	must(t, err)
	if string(data) != "file-bytes" {
		t.Fatal(string(data))
	}
	_, err = a.Send(ctx, Target{ChatID: "oc_1"}, Message{File: &Upload{Name: "周报.docx", Data: []byte("doc")}})
	must(t, err)
	if !strings.Contains(p.last("/open-apis/im/v1/messages").Body, `fk`) {
		t.Fatal("file key not sent")
	}
	if name, external, err := a.Chat(ctx, "oc_ext"); err != nil || name != "客户群" || !external {
		t.Fatal(name, external, err)
	}
}

func TestSlack(t *testing.T) {
	p := newPlatform(t)
	p.reply = func(c call) (int, string) {
		switch c.Path {
		case "/auth.test":
			return 200, `{"ok":true,"user_id":"UBOT","user":"assistant","team":"Acme","team_id":"T1"}`
		case "/apps.connections.open":
			return 200, `{"ok":true,"url":"` + p.wsURL() + `"}`
		case "/chat.postMessage":
			if strings.Contains(c.Body, "C_GONE") {
				return 200, `{"ok":false,"error":"channel_not_found"}`
			}
			return 200, `{"ok":true,"channel":"D1","ts":"9.9"}`
		case "/files.getUploadURLExternal":
			return 200, `{"ok":true,"upload_url":"` + p.srv.URL + `/up","file_id":"F1"}`
		case "/conversations.info":
			return 200, `{"ok":true,"channel":{"name":"ops","is_ext_shared":true}}`
		case "/login.docx":
			return 200, "HEADER Content-Type=text/html; charset=utf-8"
		case "/file.docx":
			return 200, "docx"
		}
		return 200, `{"ok":true}`
	}
	acked := make(chan string, 8)
	p.ws = func(c *websocket.Conn) {
		for _, m := range []string{
			`{"type":"hello"}`,
			`{"type":"events_api","envelope_id":"a","payload":{"team_id":"T1","event":{"type":"message","channel_type":"im","channel":"D1","user":"U1","text":"看 &lt;报表&gt; <https://a.b|链接>","ts":"1.1","files":[{"id":"F0","name":"a.docx","url_private_download":"https://files.slack.com/a"}]}}}`,
			`{"type":"events_api","envelope_id":"b","payload":{"team_id":"T1","event":{"type":"message","channel_type":"im","channel":"D1","bot_id":"B1","text":"自己的回声","ts":"1.2"}}}`,
			`{"type":"events_api","envelope_id":"c","payload":{"team_id":"T1","event":{"type":"app_mention","channel":"C1","user":"U2","user_team":"T9","text":"<@UBOT> hi","ts":"2.1"}}}`,
			`{"type":"interactive","envelope_id":"d","payload":{"type":"block_actions","team":{"id":"T1"},"user":{"id":"U1","team_id":"T1"},"channel":{"id":"D1"},"message":{"ts":"9.9"},"actions":[{"action_id":"dshee_reject","value":"7","action_ts":"3.3"}]}}`,
		} {
			_ = c.WriteMessage(websocket.TextMessage, []byte(m))
		}
		for range 4 {
			var ack map[string]string
			if c.ReadJSON(&ack) != nil {
				return
			}
			acked <- ack["envelope_id"]
		}
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"disconnect"}`))
		time.Sleep(200 * time.Millisecond)
	}
	a := NewSlack(SlackConfig{BotToken: "xoxb-1", AppToken: "xapp-1"}, p.env())
	ctx := testContext(t)
	var mu sync.Mutex
	got := map[string]Event{}
	must(t, a.Receive(ctx, func() {}, func(_ context.Context, e Event) (*Reply, error) {
		mu.Lock()
		defer mu.Unlock()
		got[e.ID] = e
		if e.Action != nil {
			return &Reply{Toast: "已拒绝", OK: true, Card: &Approval{Title: "已拒绝"}}, nil
		}
		return nil, nil
	}))
	if len(got) != 3 || len(acked) != 4 {
		t.Fatalf("events=%+v acked=%d", got, len(acked))
	}
	dm := got["D1:1.1"]
	if dm.Text != "看 <报表> 链接 (https://a.b)" || dm.Group || len(dm.Files) != 1 {
		t.Fatalf("%+v", dm)
	}
	if g := got["C1:2.1"]; !g.Group || !g.External || g.ThreadID != "2.1" || g.Text != "hi" {
		t.Fatalf("%+v", g)
	}
	if x := got["action:U1:3.3"]; x.Action == nil || x.Action.Approve || x.Action.ConfirmID != 7 {
		t.Fatalf("%+v", x)
	}
	if u := p.last("/chat.update"); !strings.Contains(u.Body, `"ts":"9.9"`) {
		t.Fatalf("card was not replaced: %+v", u)
	}
	ref, err := a.Send(ctx, Target{ChatID: "D1", ThreadID: "1.1"}, Message{Text: "**好**"})
	must(t, err)
	if b := p.last("/chat.postMessage"); ref != "D1:9.9" || !strings.Contains(b.Body, `"thread_ts":"1.1"`) || b.Auth != "Bearer xoxb-1" {
		t.Fatalf("%q %+v", ref, b)
	}
	if _, err := a.Send(ctx, Target{ChatID: "C_GONE"}, Message{Text: "x"}); !IsPermanent(err) {
		t.Fatal(err)
	}
	_, err = a.Send(ctx, Target{UserID: "U1"}, Message{File: &Upload{Name: "a.docx", Data: []byte("doc")}})
	must(t, err)
	if b := p.last("/files.completeUploadExternal"); !strings.Contains(b.Body, `"F1"`) || p.last("/up").Auth != "" {
		t.Fatalf("%+v", b)
	}
	if _, _, err := a.Download(ctx, Event{}, File{Key: p.srv.URL + "/login.docx", Name: "login.docx"}); err == nil {
		t.Fatal("a sign-in page was accepted as the file")
	}
	if _, external, err := a.Chat(ctx, "C1"); err != nil || !external {
		t.Fatal(external, err)
	}
}

func TestPlatformAddressesAreChecked(t *testing.T) {
	a := NewSlack(SlackConfig{}, Env{HTTP: http.DefaultClient})
	for _, u := range []string{"http://files.slack.com/a", "https://slack.com.evil.test/a", "https://169.254.169.254/", "https://user@files.slack.com/a", "https://files.slack.com:8443/a"} {
		if _, _, err := a.Download(context.Background(), Event{}, File{Key: u}); !IsPermanent(err) {
			t.Fatalf("%s: %v", u, err)
		}
	}
}

func TestWeCom(t *testing.T) {
	p := newPlatform(t)
	key := bytes.Repeat([]byte{7}, 32)
	secret := base64.StdEncoding.EncodeToString(key)
	plain := []byte("wecom file")
	pad := 32 - len(plain)%32
	sealed := append(append([]byte{}, plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, _ := aes.NewCipher(key)
	cipher.NewCBCEncrypter(block, key[:16]).CryptBlocks(sealed, sealed)
	p.reply = func(c call) (int, string) { return 200, string(sealed) }
	sent := make(chan wecomFrame, 16)
	p.ws = func(c *websocket.Conn) {
		for {
			var f wecomFrame
			if c.ReadJSON(&f) != nil {
				return
			}
			ack := map[string]any{"headers": f.Headers, "errcode": 0}
			switch f.Cmd {
			case "aibot_subscribe":
				if !strings.Contains(string(f.Body), `"good"`) {
					ack["errcode"], ack["errmsg"] = 853000, "invalid secret"
				}
				_ = c.WriteJSON(ack)
				if ack["errcode"] == 0 {
					_ = c.WriteMessage(1, []byte(`{"cmd":"aibot_msg_callback","headers":{"req_id":"r1"},"body":{"msgid":"m1","chatid":"g1","chattype":"group","from":{"userid":"lisi"},"msgtype":"text","text":{"content":"@云助手 查订单"}}}`))
					_ = c.WriteMessage(1, []byte(`{"cmd":"aibot_msg_callback","headers":{"req_id":"r2"},"body":{"msgid":"m2","chattype":"single","from":{"userid":"lisi"},"msgtype":"file","file":{"url":"https://x","aeskey":"k"}}}`))
					_ = c.WriteMessage(1, []byte(`{"cmd":"aibot_event_callback","headers":{"req_id":"r3"},"body":{"msgid":"m3","from":{"userid":"lisi"},"msgtype":"event","event":{"eventtype":"template_card_event","template_card_event":{"event_key":"approve:42","task_id":"dshee_42_x"}}}}`))
				}
				continue
			case "aibot_upload_media_init":
				ack["body"] = map[string]string{"upload_id": "u"}
			case "aibot_upload_media_finish":
				ack["body"] = map[string]string{"media_id": "media"}
			case "aibot_send_msg":
				if strings.Contains(string(f.Body), "gone") {
					ack["errcode"] = 40003
				}
			}
			sent <- f
			if f.Cmd != "aibot_respond_update_msg" {
				_ = c.WriteJSON(ack)
			}
		}
	}
	env := p.env()
	env.Base = p.wsURL()
	ctx, cancel := context.WithCancel(testContext(t))
	if err := NewWeCom(WeComConfig{BotID: "b", Secret: "bad"}, env).Receive(ctx, func() {}, nil); !IsPermanent(err) {
		t.Fatal(err)
	}
	a := NewWeCom(WeComConfig{BotID: "b", Secret: "good"}, env)
	if _, err := a.Send(ctx, Target{UserID: "lisi"}, Message{Text: "x"}); !errors.Is(err, ErrNotConnected) {
		t.Fatal(err)
	}
	events := make(chan Event, 4)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- a.Receive(ctx, func() { close(ready) }, func(_ context.Context, e Event) (*Reply, error) {
			events <- e
			if e.Action != nil {
				return &Reply{Card: &Approval{Title: "已批准", Plain: "x"}}, nil
			}
			return nil, nil
		})
	}()
	<-ready
	seen := map[string]Event{}
	for range 3 {
		e := <-events
		seen[e.ID] = e
	}
	if g := seen["m1"]; g.Text != "查订单" || !g.Group || g.ChatID != "g1" {
		t.Fatalf("%+v", g)
	}
	if d := seen["m2"]; d.ChatID != "lisi" || len(d.Files) != 1 || d.Files[0].Secret != "k" {
		t.Fatalf("%+v", d)
	}
	if x := seen["m3"]; x.Action == nil || x.Action.ConfirmID != 42 || !x.Action.Approve {
		t.Fatalf("%+v", x)
	}
	if f := <-sent; f.Cmd != "aibot_respond_update_msg" || f.Headers.ReqID != "r3" || !strings.Contains(string(f.Body), "dshee_42_x") {
		t.Fatalf("%+v", f)
	}
	_, err := a.Send(ctx, Target{UserID: "lisi"}, Message{Approval: &Approval{ConfirmID: 42, Title: "确认", Plain: "建单", Approve: "批准", Reject: "拒绝"}})
	must(t, err)
	if f := <-sent; !strings.Contains(string(f.Body), "button_interaction") || !strings.Contains(string(f.Body), `"chatid":"lisi"`) {
		t.Fatalf("%s", f.Body)
	}
	if _, err = a.Send(ctx, Target{ChatID: "gone"}, Message{Text: "x"}); !IsPermanent(err) {
		t.Fatal(err)
	}
	<-sent
	_, err = a.Send(ctx, Target{UserID: "lisi"}, Message{File: &Upload{Name: "a.pdf", Data: bytes.Repeat([]byte("x"), 600<<10)}})
	must(t, err)
	order := []string{}
	for range 5 {
		order = append(order, (<-sent).Cmd)
	}
	if strings.Join(order, ",") != "aibot_upload_media_init,aibot_upload_media_chunk,aibot_upload_media_chunk,aibot_upload_media_finish,aibot_send_msg" {
		t.Fatal(order)
	}
	_, data, err := a.Download(ctx, Event{}, File{Key: p.srv.URL + "/f", Secret: secret})
	must(t, err)
	if !bytes.Equal(data, plain) {
		t.Fatalf("%q", data)
	}
	cancel()
	<-done
}

type fakeAccounts struct {
	mu      sync.Mutex
	a       WeChatAccount
	expired bool
}

func (f *fakeAccounts) WeChatAccounts(context.Context) ([]WeChatAccount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.expired {
		return nil, nil
	}
	return []WeChatAccount{f.a}, nil
}
func (f *fakeAccounts) WeChatAccount(context.Context, int64) (*WeChatAccount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.a
	return &a, nil
}
func (f *fakeAccounts) SaveWeChatCursor(_ context.Context, _ int64, cursor, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.a.Cursor, f.a.ContextToken = cursor, token
	return nil
}
func (f *fakeAccounts) SetWeChatStatus(_ context.Context, _ int64, _ string, expired bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expired = expired
}

func TestWeChat(t *testing.T) {
	p := newPlatform(t)
	key := []byte("0123456789abcdef")
	var polls int
	deliver := true
	p.reply = func(c call) (int, string) {
		switch c.Path {
		case "/ilink/bot/getupdates":
			p.mu.Lock()
			polls++
			n := polls
			p.mu.Unlock()
			switch n {
			case 1:
				return 200, `{"ret":0,"get_updates_buf":"c1","msgs":[
					{"message_id":18446744073709551615,"from_user_id":"owner","message_type":1,"context_token":"ctx","item_list":[{"type":1,"text_item":{"text":"看下报表"}}]},
					{"message_id":2,"from_user_id":"stranger","message_type":1,"item_list":[{"type":1,"text_item":{"text":"冒充"}}]},
					{"message_id":3,"from_user_id":"owner","message_type":2,"item_list":[{"type":1,"text_item":{"text":"回声"}}]}]}`
			case 2:
				return 200, `{"ret":0,"get_updates_buf":"c1","msgs":[{"message_id":4,"from_user_id":"owner","message_type":1,"item_list":[{"type":4,"file_item":{"file_name":"a.pdf","media":{"full_url":"` + p.srv.URL + `/f","aes_key":"k"}}}]}]}`
			}
			return 200, `{"ret":0,"errcode":-14}`
		case "/ilink/bot/sendmessage":
			if deliver {
				return 200, `{"ret":0,"message_id":77}`
			}
			return 200, `{"ret":0}`
		case "/ilink/bot/getuploadurl":
			return 200, `{"upload_full_url":"` + p.srv.URL + `/up"}`
		case "/up":
			return 200, "HEADER X-Encrypted-Param=param"
		case "/f":
			return 200, string(ecbEncrypt([]byte("pdf"), key))
		case "/ilink/bot/get_bot_qrcode":
			return 200, `{"qrcode":"qr","qrcode_img_content":"https://weixin.qq.com/x"}`
		case "/ilink/bot/get_qrcode_status":
			if strings.Contains(c.Query, "verify_code=12") {
				return 200, `{"status":"confirmed","bot_token":"tok2","ilink_user_id":"owner"}`
			}
			return 200, `{"status":"need_verifycode"}`
		}
		return 404, "{}"
	}
	acc := &fakeAccounts{a: WeChatAccount{ID: 5, Token: "tok", Owner: "owner"}}
	a := NewWeChat(acc, "dsh-ee/test", p.env())
	ctx, cancel := context.WithCancel(testContext(t))
	events := make(chan Event, 4)
	done := make(chan error, 1)
	failOnce := true
	go func() {
		done <- a.Receive(ctx, func() {}, func(_ context.Context, e Event) (*Reply, error) {
			if failOnce {
				failOnce = false
				return nil, errors.New("database down") // 没存下来：游标不能往前走
			}
			events <- e
			return nil, nil
		})
	}()
	e := <-events
	// 第一次没存下来，于是这一条来自第二次轮询。
	if len(e.Files) != 1 || e.Files[0].Name != "a.pdf" || e.Account != "5" {
		t.Fatalf("%+v", e)
	}
	for range 100 {
		acc.mu.Lock()
		ok := acc.expired
		acc.mu.Unlock()
		if ok {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !acc.expired || acc.a.Cursor != "c1" {
		t.Fatalf("%+v", acc)
	}
	first := p.last("/ilink/bot/getupdates")
	if first.Auth != "Bearer tok" || first.Header.Get("AuthorizationType") != "ilink_bot_token" || first.Header.Get("iLink-App-ClientVersion") == "" || !strings.Contains(first.Body, `"bot_agent":"dsh-ee/test"`) {
		t.Fatalf("%+v", first)
	}
	cancel()
	<-done

	ctx = testContext(t)
	ref, err := a.Send(ctx, Target{Account: "5"}, Message{Text: "好", Key: "k"})
	must(t, err)
	if b := p.last("/ilink/bot/sendmessage").Body; ref != "77" || !strings.Contains(b, `"client_id":"k"`) || !strings.Contains(b, `"to_user_id":"owner"`) {
		t.Fatal(ref, b)
	}
	_, err = a.Send(ctx, Target{Account: "5"}, Message{File: &Upload{Name: "a.pdf", Data: []byte("pdf")}})
	must(t, err)
	if b := p.last("/ilink/bot/sendmessage").Body; !strings.Contains(b, `"encrypt_query_param":"param"`) {
		t.Fatal(b)
	}
	deliver = false
	if _, err := a.Send(ctx, Target{Account: "5"}, Message{Text: "好"}); !errors.Is(err, ErrUndelivered) {
		t.Fatal(err)
	}
	for _, k := range []string{base64.StdEncoding.EncodeToString(key), base64.StdEncoding.EncodeToString([]byte(hex.EncodeToString(key)))} {
		_, data, err := a.Download(ctx, Event{}, File{Key: p.srv.URL + "/f", Secret: k})
		must(t, err)
		if string(data) != "pdf" {
			t.Fatalf("%q", data)
		}
	}
	login, err := StartWeChatLogin(ctx, "dsh-ee/test", p.env())
	must(t, err)
	s, err := PollWeChatLogin(ctx, *login, "", "dsh-ee/test", p.env())
	must(t, err)
	if s.State != "verify" {
		t.Fatalf("%+v", s)
	}
	s, err = PollWeChatLogin(ctx, *login, "12", "dsh-ee/test", p.env())
	must(t, err)
	if s.State != "confirmed" || s.Token != "tok2" || s.Owner != "owner" {
		t.Fatalf("%+v", s)
	}
}

func TestWeChatMessageIDKeepsAllDigits(t *testing.T) {
	var m wechatMessage
	must(t, json.Unmarshal([]byte(`{"message_id":18446744073709551615,"from_user_id":"o","message_type":1,"item_list":[{"type":1,"text_item":{"text":"x"}}]}`), &m))
	e, ok := parseWeChat(WeChatAccount{ID: 1, Owner: "o"}, m)
	if !ok || e.ID != "1:18446744073709551615" {
		t.Fatalf("%+v", e)
	}
}

func TestSplit(t *testing.T) {
	parts := Split(strings.Repeat("一二三四\n", 10), 12)
	for _, p := range parts {
		if n := len([]rune(p)); n == 0 || n > 12 || !strings.HasSuffix(p, "四") {
			t.Fatalf("%q", p)
		}
	}
	if len(Split("  ", 10)) != 0 || Clip("一二三", 2) != "一…" {
		t.Fatal("split/clip")
	}
}
