package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/channel"
	"github.com/hikariming/dsh-ee/server/internal/dingtalk"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 移动办公（docs/mobile-office.md）：员工在聊天软件里发消息，由云端 DSH 以他本人的身份处理。
//
// 每个渠道由一个实例持有连接（租约 channel:<id>），同一个实例负责发件箱；收到的消息先落库再应答。
// 分发（channel_dispatch.go）是另一个租约，把消息合并成轮次放进现有的任务队列，执行和网页对话完全一样。

const (
	leaseChannelDispatch = "channel.dispatch"
	leaseChannelPrefix   = "channel."

	channelHourlyDefault = 60
)

// channelConfig 是渠道里不保密的设置；channelSecret 加密保存，接口从不返回。
type channelConfig struct {
	AppID  string `json:"app_id,omitempty"`  // 飞书 App ID、企业微信 Bot ID、钉钉 AppKey
	CorpID string `json:"corp_id,omitempty"` // 钉钉企业 ID
	Region string `json:"region,omitempty"`  // 飞书：空是国内版，lark 是国际版
	Bot    string `json:"bot,omitempty"`     // 测试连接时查到的机器人名
}

type channelSecret struct {
	Secret   string `json:"secret,omitempty"`
	AppToken string `json:"app_token,omitempty"` // Slack 的 xapp- 令牌
}

func (s *Server) channelSettings(ch *store.Channel) (channelConfig, channelSecret, error) {
	var c channelConfig
	var k channelSecret
	if err := json.Unmarshal(ch.Config, &c); err != nil {
		return c, k, err
	}
	raw, err := s.box.Open(ch.Secret)
	if err != nil {
		return c, k, errors.New("channel secret cannot be decrypted")
	}
	return c, k, json.Unmarshal(raw, &k)
}

func (s *Server) channelEnv(platform string) channel.Env {
	if s.opts.ChannelEnv != nil {
		return s.opts.ChannelEnv(platform)
	}
	s.channelHTTPOnce.Do(func() {
		s.channelHTTP = &http.Client{
			// 个人微信的长轮询会挂 35 秒以上；每个请求另有自己的时限。
			Timeout:   3 * time.Minute,
			Transport: s.opts.DemoSite.guard(&http.Transport{Proxy: http.ProxyFromEnvironment, MaxIdleConnsPerHost: 32, IdleConnTimeout: 90 * time.Second}),
			CheckRedirect: func(r *http.Request, via []*http.Request) error {
				if len(via) > 3 || r.URL.Scheme != "https" {
					return errors.New("unexpected redirect")
				}
				return nil
			},
		}
	})
	return channel.Env{HTTP: s.channelHTTP}
}

func (s *Server) channelAgent() string { return "dsh-ee/" + s.opts.Version }

func (s *Server) newChannelAdapter(ch *store.Channel) (channel.Adapter, error) {
	if s.testChannelAdapter != nil {
		return s.testChannelAdapter, nil
	}
	c, k, err := s.channelSettings(ch)
	if err != nil {
		return nil, err
	}
	env := s.channelEnv(ch.Platform)
	switch ch.Platform {
	case channel.Feishu:
		return channel.NewFeishu(channel.FeishuConfig{AppID: c.AppID, Secret: k.Secret, Lark: c.Region == "lark", OnOther: s.channelFeishuCard(c.AppID)}, env), nil
	case channel.Slack:
		return channel.NewSlack(channel.SlackConfig{BotToken: k.Secret, AppToken: k.AppToken}, env), nil
	case channel.WeCom:
		return channel.NewWeCom(channel.WeComConfig{BotID: c.AppID, Secret: k.Secret}, env), nil
	case channel.DingTalk:
		return channel.NewDingTalk(&dingtalk.Client{HTTP: env.HTTP, ID: c.AppID, Secret: k.Secret}, c.CorpID, env), nil
	case channel.WeChat:
		return channel.NewWeChat(&wechatAccounts{s: s, channelID: ch.ID}, s.channelAgent(), env), nil
	}
	return nil, errors.New("unknown platform")
}

// channelOwnsApp：登录配置里的同一个应用有没有接入移动办公。
func (s *Server) channelOwnsApp(ctx context.Context, platform, appID string) bool {
	if appID == "" || s.opts.Runtime.Provider == nil {
		return false
	}
	list, err := s.store.EnabledChannels(ctx)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(list, func(ch *store.Channel) bool {
		var c channelConfig
		return ch.Platform == platform && json.Unmarshal(ch.Config, &c) == nil && c.AppID == appID
	})
}

// channelFeishuCard 处理长连接里收到的其他卡片：同一个飞书应用还负责 dsh-ee 的审批通知。
// 飞书应用改用长连接后，这些点击不再走网页回调，只会到这里。
func (s *Server) channelFeishuCard(appID string) func(context.Context, []byte) []byte {
	return func(ctx context.Context, payload []byte) []byte {
		cfg, err := s.loadOIDC(ctx)
		var cb feishuCallback
		if err != nil || !cfg.Enabled || cfg.Preset != "feishu" || cfg.ClientID != appID ||
			json.Unmarshal(payload, &cb) != nil || cb.Header.EventType != "card.action.trigger" {
			return nil
		}
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
		if err != nil {
			return nil
		}
		w := &bufferedResponse{header: http.Header{}}
		s.processFeishuCard(w, r, &cb)
		if w.status/100 != 2 && w.status != 0 {
			return nil
		}
		return w.body
	}
}

type bufferedResponse struct {
	header http.Header
	status int
	body   []byte
}

func (b *bufferedResponse) Header() http.Header { return b.header }
func (b *bufferedResponse) WriteHeader(code int) {
	if b.status == 0 {
		b.status = code
	}
}
func (b *bufferedResponse) Write(p []byte) (int, error) {
	b.body = append(b.body, p...)
	return len(p), nil
}

var _ io.Writer = (*bufferedResponse)(nil)

// channelUser 认出发消息的人：先看绑定，再看是否用同一个应用登录过。没认出来返回 nil。
func (s *Server) channelUser(ctx context.Context, ch *store.Channel, sender string) (*store.User, error) {
	a, err := s.store.ChannelAccountBySubject(ctx, ch.ID, sender)
	if err == nil {
		return s.store.GetUser(ctx, a.UserID)
	}
	if !notFound(err) {
		return nil, err
	}
	var c channelConfig
	if json.Unmarshal(ch.Config, &c) != nil || c.AppID == "" {
		return nil, nil
	}
	var u *store.User
	switch ch.Platform {
	case channel.Feishu:
		// open_id 只在同一个应用里有意义，必须是登录用的那个应用。
		cfg, _, err := s.loadOIDCByPreset(ctx, "feishu")
		if err != nil || cfg == nil || !cfg.Enabled || cfg.ClientID != c.AppID {
			return nil, err
		}
		u, err = s.chatUserBySubject(ctx, "feishu:"+sender)
		if err != nil && !notFound(err) {
			return nil, err
		}
	case channel.DingTalk:
		cfg, err := s.loadDingTalkBotConfig(ctx)
		if err != nil || cfg == nil || !cfg.Enabled || cfg.DingTalkCorpID != c.CorpID {
			return nil, err
		}
		u, err = s.chatUserBySubject(ctx, dingtalk.ExternalSubject(c.CorpID, sender))
		if err != nil && !notFound(err) {
			return nil, err
		}
	}
	if !chatEmployee(u) {
		return nil, nil
	}
	return u, nil
}

// wechatAccounts 把绑定记录交给个人微信适配器，令牌在这里解密。
type wechatAccounts struct {
	s         *Server
	channelID int64
}

func (w *wechatAccounts) open(a *store.ChannelAccount) (channel.WeChatAccount, error) {
	token, err := w.s.box.Open(a.Secret)
	if err != nil {
		return channel.WeChatAccount{}, err
	}
	out := channel.WeChatAccount{ID: a.ID, Token: string(token), Base: a.BaseURL, Owner: a.Subject, Cursor: a.Cursor}
	if len(a.ReplyToken) > 0 {
		if reply, err := w.s.box.Open(a.ReplyToken); err == nil {
			out.ContextToken = string(reply)
		}
	}
	return out, nil
}

func (w *wechatAccounts) WeChatAccounts(ctx context.Context) ([]channel.WeChatAccount, error) {
	list, err := w.s.store.LiveChannelAccounts(ctx, w.channelID)
	if err != nil {
		return nil, err
	}
	var out []channel.WeChatAccount
	for _, a := range list {
		if opened, err := w.open(a); err == nil {
			out = append(out, opened)
		}
	}
	return out, nil
}

func (w *wechatAccounts) WeChatAccount(ctx context.Context, id int64) (*channel.WeChatAccount, error) {
	a, err := w.s.store.ChannelAccount(ctx, id)
	if notFound(err) || err == nil && (a.ChannelID != w.channelID || a.Expired || len(a.Secret) == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out, err := w.open(a)
	return &out, err
}

func (w *wechatAccounts) SaveWeChatCursor(ctx context.Context, id int64, cursor, reply string) error {
	sealed, err := w.s.box.Seal([]byte(reply))
	if err != nil {
		return err
	}
	return w.s.store.SaveChannelCursor(ctx, id, cursor, sealed)
}

func (w *wechatAccounts) SetWeChatStatus(ctx context.Context, id int64, problem string, expired bool) {
	if err := w.s.store.SetChannelAccountStatus(ctx, id, problem, expired); err != nil && ctx.Err() == nil {
		w.s.log.Warn("记录微信连接状态失败", "account", id, "err", err)
	}
}

// runChannels 为每个启用的渠道保持一条连接；设置一改就重连。
func (s *Server) runChannels(ctx context.Context) {
	type running struct {
		cancel  context.CancelFunc
		done    chan struct{}
		version time.Time
	}
	active := map[int64]*running{}
	defer func() {
		for _, r := range active {
			r.cancel()
			<-r.done
		}
	}()
	for ctx.Err() == nil {
		list, err := s.store.EnabledChannels(ctx)
		if err == nil {
			seen := map[int64]bool{}
			for _, ch := range list {
				seen[ch.ID] = true
				if r := active[ch.ID]; r != nil {
					if r.version.Equal(ch.UpdatedAt) {
						continue
					}
					r.cancel()
					<-r.done
				}
				c, cancel := context.WithCancel(ctx)
				r := &running{cancel, make(chan struct{}), ch.UpdatedAt}
				active[ch.ID] = r
				go func() {
					defer close(r.done)
					for c.Err() == nil {
						s.runLeased(c, leaseChannelPrefix+itoa64(ch.ID), func(c context.Context) { s.serveChannel(c, ch) })
						sleepCtx(c, 5*time.Second)
					}
				}()
			}
			for id, r := range active {
				if !seen[id] {
					r.cancel()
					<-r.done
					delete(active, id)
				}
			}
		}
		sleepCtx(ctx, 3*time.Second)
	}
}

// serveChannel 收消息并发送发件箱，直到 ctx 取消。
func (s *Server) serveChannel(ctx context.Context, ch *store.Channel) {
	adapter, err := s.newChannelAdapter(ch)
	if err != nil {
		s.setChannelStatus(ctx, ch.ID, "error", err.Error())
		sleepCtx(ctx, time.Minute)
		return
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Add(1)
	go func() {
		defer wg.Done()
		sender := newChannelSender(s, ch, adapter)
		for ctx.Err() == nil {
			sender.pass(ctx)
			sleepCtx(ctx, channelPoll)
		}
	}()
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		s.setChannelStatus(ctx, ch.ID, "connecting", "")
		start := time.Now()
		err := adapter.Receive(ctx, func() { s.setChannelStatus(ctx, ch.ID, "connected", "") },
			func(ctx context.Context, e channel.Event) (*channel.Reply, error) {
				return s.receiveChannel(ctx, ch, adapter, e)
			})
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > 2*time.Minute {
			backoff = 2 * time.Second
		}
		wait := backoff
		switch {
		case err == nil:
			wait = 0 // 平台要求换一条连接
		case errors.Is(err, channel.ErrReplaced):
			// 立刻重连会和另一端来回抢。
			wait = 5 * time.Minute
		case channel.IsPermanent(err):
			wait = time.Minute
		}
		if err != nil {
			s.log.Warn("聊天渠道断开", "channel", ch.ID, "platform", ch.Platform, "err", err)
			s.setChannelStatus(ctx, ch.ID, "error", err.Error())
		}
		sleepCtx(ctx, wait)
		backoff = min(backoff*2, time.Minute)
	}
}

func (s *Server) setChannelStatus(ctx context.Context, id int64, status, note string) {
	if err := s.store.SetChannelStatus(ctx, id, status, note); err != nil && ctx.Err() == nil {
		s.log.Warn("记录渠道状态失败", "channel", id, "err", err)
	}
}

// channelTurn 返回聊天软件触发的轮次；不是时返回 nil。
func (s *Server) channelTurn(ctx context.Context, taskID int64) *store.ChannelTurn {
	t, err := s.store.ChannelTurn(ctx, taskID)
	if err != nil {
		if !notFound(err) {
			s.log.Warn("读取聊天轮次失败", "task_id", taskID, "err", err)
		}
		return nil
	}
	return t
}

// channelProgress 返回执行任务时记录进度的回调：只记正在用的工具名，最多 3 秒写一次。
func (s *Server) channelProgress(ctx context.Context, turn *store.ChannelTurn) func(string) {
	if turn == nil {
		return nil
	}
	var last time.Time
	return func(tool string) {
		if time.Since(last) < 3*time.Second {
			return
		}
		last = time.Now()
		if err := s.store.SetChannelProgress(ctx, turn.TaskID, channelToolLabel(tool)); err != nil && ctx.Err() == nil {
			s.log.Warn("记录任务进度失败", "task_id", turn.TaskID, "err", err)
		}
	}
}

// channelToolLabel 把工具全名收成员工看得懂的一小段：<系统> · <工具>。
func channelToolLabel(tool string) string {
	parts := strings.Split(tool, "__")
	if len(parts) >= 2 {
		return parts[len(parts)-2] + " · " + parts[len(parts)-1]
	}
	return tool
}
