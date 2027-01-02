package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SlackConfig 是企业自建的 Slack 应用：BotToken（xoxb-）发消息，AppToken（xapp-）建立 Socket Mode 连接。
type SlackConfig struct {
	BotToken string
	AppToken string
}

type slackAdapter struct {
	cfg  SlackConfig
	env  Env
	api  api
	base string

	mu sync.Mutex
	id Identity
}

func NewSlack(cfg SlackConfig, env Env) Adapter {
	base := env.Base
	if base == "" {
		base = "https://slack.com/api"
	}
	return &slackAdapter{cfg: cfg, env: env, api: api{env.HTTP, "Slack"}, base: strings.TrimRight(base, "/")}
}

func (s *slackAdapter) Capabilities() Capabilities {
	// markdown 块一条消息合计 12,000 字符。
	return Capabilities{Buttons: true, Update: true, Groups: true, Files: true, MaxText: 11000, MaxArgs: 3000}
}

// 换个时间就可能成功的错误；其余都是配置或权限问题，重试没有用。
var slackTransient = map[string]bool{"ratelimited": true, "rate_limited": true, "internal_error": true, "fatal_error": true, "service_unavailable": true, "request_timeout": true}

func (s *slackAdapter) call(ctx context.Context, method, token string, in, out any) error {
	var raw json.RawMessage
	header := bearer(token)
	var err error
	if form, ok := in.(url.Values); ok {
		// 查询类接口只认表单，不认 JSON。
		header.Set("Content-Type", "application/x-www-form-urlencoded")
		raw, _, err = s.api.do(ctx, http.MethodPost, s.base+"/"+method, header, strings.NewReader(form.Encode()), maxJSON)
	} else {
		if in == nil {
			in = struct{}{}
		}
		err = s.api.json(ctx, http.MethodPost, s.base+"/"+method, header, in, &raw)
	}
	if err != nil {
		return err
	}
	var env struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return errors.New("Slack: unexpected response")
	}
	if !env.OK {
		err := fmt.Errorf("Slack %s: %s", method, Clip(env.Error, 100))
		if slackTransient[env.Error] {
			return err
		}
		return &Permanent{err}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func (s *slackAdapter) Check(ctx context.Context) (Identity, error) {
	var me struct {
		UserID string `json:"user_id"`
		User   string `json:"user"`
		Team   string `json:"team"`
	}
	if err := s.call(ctx, "auth.test", s.cfg.BotToken, nil, &me); err != nil {
		return Identity{}, err
	}
	id := Identity{BotID: me.UserID, Name: me.User, Tenant: me.Team}
	s.mu.Lock()
	s.id = id
	s.mu.Unlock()
	// 顺带确认 App Token 能用，免得保存成功却收不到消息。
	var open struct {
		URL string `json:"url"`
	}
	return id, s.call(ctx, "apps.connections.open", s.cfg.AppToken, nil, &open)
}

func (s *slackAdapter) Receive(ctx context.Context, ready func(), emit Emit) error {
	var me struct {
		UserID string `json:"user_id"`
		TeamID string `json:"team_id"`
	}
	if err := s.call(ctx, "auth.test", s.cfg.BotToken, nil, &me); err != nil {
		return err
	}
	var open struct {
		URL string `json:"url"`
	}
	if err := s.call(ctx, "apps.connections.open", s.cfg.AppToken, nil, &open); err != nil {
		return err
	}
	conn, err := s.env.dial(ctx, "Slack", open.URL, "slack.com")
	if err != nil {
		return err
	}
	var write sync.Mutex
	ctx, stop := keepAlive(ctx, conn, 30*time.Second, func() error {
		return conn.WriteControl(9, nil, time.Now().Add(5*time.Second))
	})
	defer stop()
	alive := func() error { return conn.SetReadDeadline(time.Now().Add(90 * time.Second)) }
	conn.SetPongHandler(func(string) error { return alive() })
	pong := conn.PingHandler()
	conn.SetPingHandler(func(data string) error { _ = alive(); return pong(data) })
	_ = alive()
	var handlers sync.WaitGroup
	defer handlers.Wait()
	for {
		var in struct {
			Type     string          `json:"type"`
			Envelope string          `json:"envelope_id"`
			Payload  json.RawMessage `json:"payload"`
		}
		if err := conn.ReadJSON(&in); err != nil {
			return errors.New("Slack connection closed")
		}
		_ = alive()
		switch in.Type {
		case "hello":
			ready()
			continue
		case "disconnect":
			return nil // Slack 定期要求换连接
		}
		if in.Envelope == "" {
			continue
		}
		handlers.Add(1)
		go func() {
			defer handlers.Done()
			c, cancel := context.WithTimeout(ctx, 2800*time.Millisecond)
			defer cancel()
			e, ok := parseSlack(in.Type, in.Payload, me.UserID, me.TeamID)
			var reply *Reply
			if ok {
				var err error
				if reply, err = emit(c, e); err != nil {
					return // 不应答，Slack 会重发
				}
			}
			write.Lock()
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			err := conn.WriteJSON(map[string]string{"envelope_id": in.Envelope})
			write.Unlock()
			if err != nil {
				_ = conn.Close()
				return
			}
			if reply == nil {
				return
			}
			u, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer done()
			if reply.Card != nil {
				_ = s.Update(u, e.ChatID+":"+e.MessageID, Message{Approval: reply.Card})
			} else if reply.Toast != "" {
				_ = s.call(u, "chat.postEphemeral", s.cfg.BotToken, map[string]string{"channel": e.ChatID, "user": e.SenderID, "text": reply.Toast}, nil)
			}
		}()
	}
}

var slackLink = regexp.MustCompile(`<((?:https?|mailto):[^|>]+)(?:\|([^>]*))?>`)

// slackText 把 Slack 的标记还原成普通文字。
func slackText(text, botID string) string {
	text = strings.ReplaceAll(text, "<@"+botID+">", "")
	text = slackLink.ReplaceAllStringFunc(text, func(m string) string {
		p := slackLink.FindStringSubmatch(m)
		if p[2] == "" || p[2] == p[1] {
			return p[1]
		}
		return p[2] + " (" + p[1] + ")"
	})
	return strings.TrimSpace(strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(text))
}

func parseSlack(kind string, payload json.RawMessage, botID, teamID string) (e Event, ok bool) {
	if kind == "interactive" {
		var in struct {
			Type string `json:"type"`
			Team struct {
				ID string `json:"id"`
			} `json:"team"`
			User struct {
				ID     string `json:"id"`
				TeamID string `json:"team_id"`
			} `json:"user"`
			Channel struct {
				ID string `json:"id"`
			} `json:"channel"`
			Message struct {
				TS string `json:"ts"`
			} `json:"message"`
			Actions []struct {
				ID    string `json:"action_id"`
				Value string `json:"value"`
				TS    string `json:"action_ts"`
			} `json:"actions"`
		}
		if json.Unmarshal(payload, &in) != nil || in.Type != "block_actions" || len(in.Actions) != 1 {
			return e, false
		}
		a := in.Actions[0]
		id, err := strconv.ParseInt(a.Value, 10, 64)
		if err != nil || (a.ID != "dshee_approve" && a.ID != "dshee_reject") {
			return e, false
		}
		return Event{ID: "action:" + in.User.ID + ":" + a.TS, ChatID: in.Channel.ID, MessageID: in.Message.TS, SenderID: in.User.ID,
			External: in.User.TeamID != "" && in.User.TeamID != teamID, Action: &Action{ConfirmID: id, Approve: a.ID == "dshee_approve"}}, true
	}
	if kind != "events_api" {
		return e, false
	}
	var in struct {
		TeamID   string `json:"team_id"`
		External bool   `json:"is_ext_shared_channel"`
		Event    struct {
			Type        string `json:"type"`
			Subtype     string `json:"subtype"`
			ChannelType string `json:"channel_type"`
			Channel     string `json:"channel"`
			User        string `json:"user"`
			UserTeam    string `json:"user_team"`
			BotID       string `json:"bot_id"`
			Text        string `json:"text"`
			TS          string `json:"ts"`
			ThreadTS    string `json:"thread_ts"`
			Files       []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
				URL  string `json:"url_private_download"`
			} `json:"files"`
		} `json:"event"`
	}
	if json.Unmarshal(payload, &in) != nil {
		return e, false
	}
	m := in.Event
	direct := m.Type == "message" && m.ChannelType == "im"
	if (!direct && m.Type != "app_mention") || m.BotID != "" || m.User == "" || m.User == botID || m.TS == "" ||
		(m.Subtype != "" && m.Subtype != "file_share") {
		return e, false
	}
	e = Event{ID: m.Channel + ":" + m.TS, MessageID: m.TS, ChatID: m.Channel, Group: !direct, SenderID: m.User, Text: slackText(m.Text, botID),
		External: in.External || (m.UserTeam != "" && m.UserTeam != teamID)}
	if e.Group {
		// 群里一律在话题里回复，这条消息就是话题的开头。
		e.ThreadID = m.ThreadTS
		if e.ThreadID == "" {
			e.ThreadID = m.TS
		}
	} else {
		e.ThreadID = m.ThreadTS
	}
	for _, f := range m.Files {
		if f.URL != "" {
			e.Files = append(e.Files, File{Key: f.URL, Name: f.Name})
		}
	}
	return e, true
}

func slackBlocks(m Message) (string, []any) {
	if m.Approval == nil {
		return Clip(m.Text, 300), []any{map[string]any{"type": "markdown", "text": m.Text}}
	}
	a := m.Approval
	blocks := []any{map[string]any{"type": "markdown", "text": "**" + a.Title + "**\n\n" + a.Body}}
	button := func(id, text, style string) map[string]any {
		b := map[string]any{"type": "button", "action_id": id, "text": map[string]string{"type": "plain_text", "text": Clip(text, 75)}}
		if style != "" {
			b["style"] = style
		}
		return b
	}
	actions := []any{}
	if a.Approve != "" && a.Reject != "" {
		id := strconv.FormatInt(a.ConfirmID, 10)
		yes, no := button("dshee_approve", a.Approve, "primary"), button("dshee_reject", a.Reject, "danger")
		yes["value"], no["value"] = id, id
		actions = append(actions, yes, no)
	}
	if a.URL != "" {
		open := button("dshee_open", a.URLText, "")
		open["url"] = a.URL
		actions = append(actions, open)
	}
	if len(actions) > 0 {
		blocks = append(blocks, map[string]any{"type": "actions", "elements": actions})
	}
	return a.Title, blocks
}

func (s *slackAdapter) Send(ctx context.Context, to Target, m Message) (string, error) {
	channel := to.ChatID
	if channel == "" {
		channel = to.UserID
	}
	if m.File != nil {
		return "", s.upload(ctx, channel, to.ThreadID, m.File)
	}
	text, blocks := slackBlocks(m)
	body := map[string]any{"channel": channel, "text": text, "blocks": blocks, "unfurl_links": false, "unfurl_media": false}
	if to.ThreadID != "" {
		body["thread_ts"] = to.ThreadID
	}
	var out struct {
		Channel string `json:"channel"`
		TS      string `json:"ts"`
	}
	if err := s.call(ctx, "chat.postMessage", s.cfg.BotToken, body, &out); err != nil {
		return "", err
	}
	return out.Channel + ":" + out.TS, nil
}

func (s *slackAdapter) Update(ctx context.Context, ref string, m Message) error {
	channel, ts, _ := strings.Cut(ref, ":")
	text, blocks := slackBlocks(m)
	return s.call(ctx, "chat.update", s.cfg.BotToken, map[string]any{"channel": channel, "ts": ts, "text": text, "blocks": blocks}, nil)
}

func (s *slackAdapter) upload(ctx context.Context, channel, thread string, u *Upload) error {
	var grant struct {
		URL string `json:"upload_url"`
		ID  string `json:"file_id"`
	}
	if err := s.call(ctx, "files.getUploadURLExternal", s.cfg.BotToken, url.Values{"filename": {u.Name}, "length": {strconv.Itoa(len(u.Data))}}, &grant); err != nil {
		return err
	}
	if !s.env.allowed(grant.URL, "https", "slack.com") {
		return &Permanent{errors.New("Slack returned an unexpected upload address")}
	}
	if _, _, err := s.api.do(ctx, http.MethodPost, grant.URL, http.Header{"Content-Type": {"application/octet-stream"}}, bytes.NewReader(u.Data), maxJSON); err != nil {
		return err
	}
	body := map[string]any{"files": []any{map[string]string{"id": grant.ID, "title": u.Name}}, "channel_id": channel}
	if thread != "" {
		body["thread_ts"] = thread
	}
	return s.call(ctx, "files.completeUploadExternal", s.cfg.BotToken, body, nil)
}

func (s *slackAdapter) Download(ctx context.Context, _ Event, f File) (string, []byte, error) {
	if !s.env.allowed(f.Key, "https", "slack.com") {
		return "", nil, &Permanent{errors.New("Slack returned an unexpected file address")}
	}
	raw, h, err := s.api.do(ctx, http.MethodGet, f.Key, bearer(s.cfg.BotToken), nil, MaxFile)
	if err == nil && strings.HasPrefix(h.Get("Content-Type"), "text/html") && !strings.HasSuffix(strings.ToLower(f.Name), ".html") {
		// 没有 files:read 权限时 Slack 返回登录页而不是报错。
		return "", nil, &Permanent{errors.New("Slack: the app needs the files:read permission")}
	}
	return f.Name, raw, err
}

func (s *slackAdapter) Chat(ctx context.Context, chatID string) (string, bool, error) {
	var out struct {
		Channel struct {
			Name    string `json:"name"`
			Shared  bool   `json:"is_ext_shared"`
			Pending bool   `json:"is_pending_ext_shared"`
		} `json:"channel"`
	}
	err := s.call(ctx, "conversations.info", s.cfg.BotToken, url.Values{"channel": {chatID}}, &out)
	return out.Channel.Name, out.Channel.Shared || out.Channel.Pending, err
}
