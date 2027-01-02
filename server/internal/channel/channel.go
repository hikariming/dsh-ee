// Package channel 把聊天软件接进 dsh-ee（docs/mobile-office.md）。
//
// 适配器只管平台协议：收消息、收按钮点击、发消息、传文件。去重、认人、权限、审批都在 internal/api，
// 业务代码只看 Capabilities，不按平台名写分支。
package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
)

const (
	Feishu   = "feishu"
	Slack    = "slack"
	WeCom    = "wecom"
	WeChat   = "wechat"
	DingTalk = "dingtalk"
)

// Platforms 是支持的平台，按界面上的顺序。
var Platforms = []string{Feishu, Slack, WeCom, DingTalk, WeChat}

// Event 是收到的一条消息或一次按钮点击。ID 在同一个渠道里唯一，平台重复投递时不变。
type Event struct {
	ID       string `json:"id"`
	Group    bool   `json:"group,omitempty"`
	ChatID   string `json:"chat_id"`
	ThreadID string `json:"thread_id,omitempty"`
	// MessageID 是平台的消息 ID，回复和下载附件时要用。
	MessageID string `json:"message_id,omitempty"`
	SenderID  string `json:"sender_id"`
	// External 表示发送人或所在的群属于别的企业。
	External bool   `json:"external,omitempty"`
	Text     string `json:"text,omitempty"`
	Files    []File `json:"files,omitempty"`
	// Unsupported 表示收到了处理不了的内容（视频、位置等）。
	Unsupported bool `json:"unsupported,omitempty"`
	// Account 是收到消息的子账号：个人微信是绑定记录，钉钉是机器人编号。
	Account string  `json:"account,omitempty"`
	Action  *Action `json:"action,omitempty"`
}

// File 是消息里的附件。Key 和 Secret 的含义由各平台自己决定。
type File struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Kind   string `json:"kind,omitempty"`
	Secret string `json:"secret,omitempty"`
}

// Action 是审批卡上的按钮点击。
type Action struct {
	ConfirmID int64 `json:"confirm_id"`
	Approve   bool  `json:"approve"`
}

// Target 是发到哪里。ChatID 为空时私聊发给 UserID。
type Target struct {
	ChatID   string `json:"chat_id,omitempty"`
	ThreadID string `json:"thread_id,omitempty"`
	UserID   string `json:"user_id,omitempty"`
	ReplyTo  string `json:"reply_to,omitempty"`
	Account  string `json:"account,omitempty"`
}

// Message 是要发的一条消息，三个内容字段只用一个。
type Message struct {
	Text     string    `json:"text,omitempty"`
	Approval *Approval `json:"approval,omitempty"`
	File     *Upload   `json:"-"`
	// Editable 表示之后会用 Update 修改。
	Editable bool `json:"editable,omitempty"`
	// Key 是这条消息的幂等键；平台支持时，重试不会发出两条。
	Key string `json:"-"`
}

// Approval 是一张写操作审批卡。文案由调用方按员工语言填好。
type Approval struct {
	ConfirmID int64  `json:"confirm_id"`
	Title     string `json:"title"`
	// Body 是 Markdown：系统、操作和参数。Plain 是同样内容的纯文字，给卡片不支持 Markdown 的平台。
	Body  string `json:"body"`
	Plain string `json:"plain"`
	// 两个按钮的文字；为空表示不显示按钮（已处理，或必须去网页上看完整参数）。
	Approve string `json:"approve,omitempty"`
	Reject  string `json:"reject,omitempty"`
	URL     string `json:"url,omitempty"`
	URLText string `json:"url_text,omitempty"`
}

// Upload 是要发出去的文件。
type Upload struct {
	Name string
	Data []byte
}

type Capabilities struct {
	Buttons bool // 卡片按钮
	Update  bool // 发出后能改
	Groups  bool // 群聊
	Files   bool // 能发文件
	MaxText int  // 一条消息的字数上限
	MaxArgs int  // 审批消息里最多放多长的参数，再长只给网页链接
}

// Identity 是机器人在平台上的身份，测试连接时显示给管理员。
type Identity struct {
	BotID  string `json:"bot_id"`
	Name   string `json:"name"`
	Tenant string `json:"tenant,omitempty"`
}

// Reply 是对按钮点击的即时回应：Toast 是提示，Card 替换原来的审批卡。
type Reply struct {
	Toast string
	OK    bool
	Card  *Approval
}

// Emit 把事件交给业务层。返回错误表示没存下来，适配器不应答，等平台重发。
type Emit func(ctx context.Context, e Event) (*Reply, error)

type Adapter interface {
	// Check 用现有密钥连一次平台，返回机器人身份。
	Check(ctx context.Context) (Identity, error)
	// Receive 保持连接直到断开或 ctx 取消；ready 在连接可用时调用。
	Receive(ctx context.Context, ready func(), emit Emit) error
	// Send 返回平台的消息标识，Update 时用。
	Send(ctx context.Context, to Target, m Message) (ref string, err error)
	Update(ctx context.Context, ref string, m Message) error
	Download(ctx context.Context, e Event, f File) (name string, data []byte, err error)
	// Chat 查群名，以及群里有没有外部人员。
	Chat(ctx context.Context, chatID string) (name string, external bool, err error)
	Capabilities() Capabilities
}

var (
	// ErrUndelivered 表示平台接受了请求但没有送达，要等员工下次发消息再补发。
	ErrUndelivered = errors.New("message was accepted but not delivered")
	// ErrUnsupported 表示平台没有这个能力。
	ErrUnsupported = errors.New("not supported by this platform")
	// ErrNotConnected 表示长连接还没建好，稍后重试。
	ErrNotConnected = errors.New("channel is not connected")
	// ErrReplaced 表示同一个机器人在别处建立了新连接。
	ErrReplaced = errors.New("another client connected with the same bot")
)

// Permanent 包住重试也不会成功的错误：密钥不对、群已解散等。
type Permanent struct{ Err error }

func (p *Permanent) Error() string { return p.Err.Error() }
func (p *Permanent) Unwrap() error { return p.Err }

func IsPermanent(err error) bool {
	var p *Permanent
	return errors.As(err, &p)
}

// MaxFile 是收发单个文件的上限。
const MaxFile = 20 << 20

const maxJSON = 4 << 20

// api 是各平台共用的 JSON 请求。错误里不带请求内容和令牌。
type api struct {
	http  *http.Client
	label string
}

func (a api) do(ctx context.Context, method, endpoint string, header http.Header, body io.Reader, limit int64) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: invalid request", a.label)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := a.http.Do(req)
	if err != nil {
		// url.Error 会带上完整地址，里面可能有令牌。
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, nil, fmt.Errorf("%s: %w", a.label, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, fmt.Errorf("%s: reading the response failed", a.label)
	}
	if int64(len(raw)) > limit {
		return nil, nil, &Permanent{fmt.Errorf("%s: response is too large", a.label)}
	}
	if resp.StatusCode/100 != 2 {
		// 飞书等平台用 4xx 带业务错误码，把响应体一并交给调用方判断。
		return raw, resp.Header, &statusError{label: a.label, code: resp.StatusCode}
	}
	return raw, resp.Header, nil
}

type statusError struct {
	label string
	code  int
}

func (e *statusError) Error() string { return fmt.Sprintf("%s: HTTP %d", e.label, e.code) }

func (a api) json(ctx context.Context, method, endpoint string, header http.Header, in, out any) error {
	var body io.Reader
	h := header.Clone()
	if h == nil {
		h = http.Header{}
	}
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
		h.Set("Content-Type", "application/json; charset=utf-8")
	}
	raw, _, err := a.do(ctx, method, endpoint, h, body, maxJSON)
	var se *statusError
	if err != nil && (!errors.As(err, &se) || se.code >= 500 || se.code == http.StatusTooManyRequests || json.Unmarshal(raw, out) != nil) {
		return err
	}
	if err == nil && json.Unmarshal(raw, out) != nil {
		return fmt.Errorf("%s: unexpected response", a.label)
	}
	return nil
}

func bearer(token string) http.Header { return http.Header{"Authorization": {"Bearer " + token}} }

// Dialer 建立 WebSocket 连接；测试里可替换。
type Dialer func(ctx context.Context, url string, header http.Header) (*websocket.Conn, *http.Response, error)

// Env 是适配器的外部依赖。Insecure 只给测试用：允许连本机的假服务端。
type Env struct {
	HTTP     *http.Client
	Dial     Dialer
	Base     string
	Insecure bool
}

func (e Env) dial(ctx context.Context, label, endpoint string, hosts ...string) (*websocket.Conn, error) {
	if !e.allowed(endpoint, "wss", hosts...) {
		return nil, &Permanent{fmt.Errorf("%s: unexpected connection address", label)}
	}
	dial := e.Dial
	if dial == nil {
		dial = (&websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: 20 * time.Second}).DialContext
	}
	conn, resp, err := dial(ctx, endpoint, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("%s: connection failed", label)
	}
	conn.SetReadLimit(maxJSON)
	return conn, nil
}

// allowed 检查平台给出的地址确实是平台自己的域名，避免被引到内网。
func (e Env) allowed(raw, scheme string, hosts ...string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	if e.Insecure {
		return true
	}
	if u.Scheme != scheme || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	for _, h := range hosts {
		if u.Hostname() == h || strings.HasSuffix(u.Hostname(), "."+h) {
			return true
		}
	}
	return false
}

// Clip 截断到 n 个字。
func Clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:max(0, n-1)]) + "…"
}

// Split 把长文本切成不超过 n 个字的几段，尽量在换行处断开。
func Split(s string, n int) []string {
	var out []string
	r := []rune(strings.TrimSpace(s))
	for len(r) > n {
		cut := n
		for i := n - 1; i > n/2; i-- {
			if r[i] == '\n' {
				cut = i + 1
				break
			}
		}
		out = append(out, strings.TrimSpace(string(r[:cut])))
		r = r[cut:]
	}
	if len(r) > 0 {
		out = append(out, strings.TrimSpace(string(r)))
	}
	return out
}
