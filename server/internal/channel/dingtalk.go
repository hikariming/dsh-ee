package channel

import (
	"context"
	"errors"
	"net/http"

	"github.com/gorilla/websocket"

	"github.com/hikariming/dsh-ee/server/internal/dingtalk"
)

// dingtalkAdapter 复用现有的钉钉 Stream 客户端：只有私聊文字，没有按钮。
type dingtalkAdapter struct {
	client *dingtalk.Client
	corp   string
	dial   dingtalk.DialStream
}

func NewDingTalk(client *dingtalk.Client, corp string, env Env) Adapter {
	d := &dingtalkAdapter{client: client, corp: corp}
	if env.Dial != nil {
		d.dial = func(ctx context.Context, u string, h http.Header) (*websocket.Conn, *http.Response, error) {
			return env.Dial(ctx, u, h)
		}
	}
	return d
}

func (d *dingtalkAdapter) Capabilities() Capabilities {
	return Capabilities{MaxText: 1500, MaxArgs: 1000}
}

func (d *dingtalkAdapter) Check(ctx context.Context) (Identity, error) {
	if _, err := d.client.AppToken(ctx); err != nil {
		return Identity{}, &Permanent{errors.New("DingTalk rejected the AppKey or AppSecret")}
	}
	return Identity{BotID: d.client.ID, Name: d.client.ID, Tenant: d.corp}, nil
}

func (d *dingtalkAdapter) Receive(ctx context.Context, ready func(), emit Emit) error {
	if _, err := d.Check(ctx); err != nil {
		return err
	}
	ready()
	return d.client.Receive(ctx, d.dial, func(ctx context.Context, m dingtalk.BotMessage) error {
		if m.ConversationType != "1" || m.RobotCorpID != d.corp || (m.SenderCorpID != "" && m.SenderCorpID != d.corp) ||
			m.SenderUserID == "" || m.ID == "" || m.RobotCode == "" {
			return nil
		}
		_, err := emit(ctx, Event{ID: m.ID, MessageID: m.ID, ChatID: m.SenderUserID, SenderID: m.SenderUserID, Account: m.RobotCode,
			Text: m.Text.Content, Unsupported: m.MessageType != "text"})
		return err
	})
}

func (d *dingtalkAdapter) Send(ctx context.Context, to Target, m Message) (string, error) {
	if m.Text == "" {
		return "", &Permanent{ErrUnsupported}
	}
	user := to.UserID
	if user == "" {
		user = to.ChatID
	}
	return "", d.client.SendText(ctx, to.Account, user, m.Text)
}

func (d *dingtalkAdapter) Update(context.Context, string, Message) error { return ErrUnsupported }
func (d *dingtalkAdapter) Chat(context.Context, string) (string, bool, error) {
	return "", false, ErrUnsupported
}
func (d *dingtalkAdapter) Download(context.Context, Event, File) (string, []byte, error) {
	return "", nil, &Permanent{ErrUnsupported}
}
