package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/channel"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

const (
	channelProgressDone = "\x00done"
	channelSendTries    = 8
)

func randomInt(n int64) int64 {
	v, err := rand.Int(rand.Reader, big.NewInt(n))
	if err != nil {
		panic(err)
	}
	return v.Int64()
}

// channelSender 发送一个渠道的发件箱。同一个会话按顺序发，不同会话互不等待。
type channelSender struct {
	s        *Server
	ch       *store.Channel
	adapter  channel.Adapter
	progress time.Time
}

func newChannelSender(s *Server, ch *store.Channel, a channel.Adapter) *channelSender {
	return &channelSender{s: s, ch: ch, adapter: a}
}

func (c *channelSender) pass(ctx context.Context) {
	list, err := c.s.store.PendingChannelOut(ctx, c.ch.ID)
	if err != nil {
		if ctx.Err() == nil {
			c.s.log.Warn("读取发件箱失败", "channel", c.ch.ID, "err", err)
		}
		return
	}
	queues := map[string][]*store.ChannelOut{}
	order := []string{}
	for _, o := range list {
		if queues[o.Target] == nil {
			order = append(order, o.Target)
		}
		queues[o.Target] = append(queues[o.Target], o)
	}
	slots := make(chan struct{}, channelThreads)
	var wg sync.WaitGroup
	for _, target := range order {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			for _, o := range queues[target] {
				// 前一条还没到重试时间，后面的也等着，不打乱顺序。
				if time.Now().Before(o.NextAt) || !c.send(ctx, o) {
					return
				}
			}
		}()
	}
	wg.Wait()
	if c.adapter.Capabilities().Update && time.Since(c.progress) > 3*time.Second {
		c.progress = time.Now()
		c.updateProgress(ctx)
	}
}

// send 发一条，返回是否可以继续发这个会话的下一条。
func (c *channelSender) send(ctx context.Context, o *store.ChannelOut) bool {
	var to channel.Target
	var m channelOutMessage
	err := json.Unmarshal([]byte(o.Target), &to)
	if err == nil {
		err = json.Unmarshal([]byte(o.Message), &m)
	}
	if err != nil {
		err = &channel.Permanent{Err: err}
	}
	if err == nil && m.Artifact != 0 {
		m.File, err = c.artifact(ctx, o.TaskID, o.UserID, m.Artifact)
	}
	ref := ""
	if err == nil {
		m.Key = secret.Hash(itoa64(o.ChannelID) + ":" + o.Key)[:32]
		call, cancel := context.WithTimeout(ctx, 2*time.Minute)
		ref, err = c.adapter.Send(call, to, m.Message)
		cancel()
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err == nil {
		if err := c.s.store.SentChannelOut(save, o.ID, ref); err != nil {
			c.s.log.Warn("记录已发送失败", "id", o.ID, "err", err)
			return false
		}
		return true
	}
	if ctx.Err() != nil || errors.Is(err, channel.ErrNotConnected) {
		return false // 还没连上，不算一次失败
	}
	status, delay := "pending", []time.Duration{2, 5, 15, 30, 60, 120, 300, 300}[min(o.Attempts, 7)]*time.Second
	switch {
	case errors.Is(err, channel.ErrUndelivered):
		status = "held"
	case channel.IsPermanent(err), o.Attempts+1 >= channelSendTries:
		status = "failed"
	}
	c.s.log.Warn("发送聊天消息失败", "channel", c.ch.ID, "id", o.ID, "attempt", o.Attempts+1, "status", status, "err", err)
	if err := c.s.store.FailChannelOut(save, o.ID, status, err.Error(), delay); err != nil {
		c.s.log.Warn("记录发送失败失败", "id", o.ID, "err", err)
		return false
	}
	return status != "pending"
}

func (c *channelSender) artifact(ctx context.Context, taskID, userID, id int64) (*channel.Upload, error) {
	files, err := c.s.store.RuntimeArtifacts(ctx, taskID, userID)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if f.ID != id {
			continue
		}
		h, err := os.Open(filepath.Join(c.s.opts.DataDir, "runtime-artifacts", f.StorageKey))
		if err != nil {
			return nil, &channel.Permanent{Err: errors.New("the file is no longer available")}
		}
		defer h.Close()
		data, err := io.ReadAll(io.LimitReader(h, channelArtifactMax+1))
		if err != nil || len(data) > channelArtifactMax {
			return nil, &channel.Permanent{Err: errors.New("the file could not be read")}
		}
		return &channel.Upload{Name: filepath.Base(f.Name), Data: data}, nil
	}
	return nil, &channel.Permanent{Err: errors.New("the file is no longer available")}
}

// updateProgress 把「收到，正在处理」那条消息改成最新进度。失败不重试，不影响结果。
func (c *channelSender) updateProgress(ctx context.Context) {
	list, err := c.s.store.PendingChannelProgress(ctx, c.ch.ID)
	if err != nil {
		return
	}
	for _, p := range list {
		u, err := c.s.store.GetUser(ctx, p.UserID)
		if err != nil {
			continue
		}
		lang := c.s.userLanguage(ctx, u)
		text := msgTool.in(lang, "tool", p.Progress)
		if p.Progress == channelProgressDone {
			text = msgProcessed.in(lang)
		} else if c.ch.LinkOnly {
			text = msgWorking.in(lang)
		}
		call, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = c.adapter.Update(call, p.Ref, channel.Message{Text: text})
		cancel()
		if err != nil && !channel.IsPermanent(err) {
			continue
		}
		_ = c.s.store.ShownChannelProgress(ctx, p.TaskID, p.Progress)
	}
}
