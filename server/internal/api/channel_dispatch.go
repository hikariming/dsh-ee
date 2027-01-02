package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hikariming/dsh-ee/server/internal/channel"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

const (
	channelBatchMax    = 10
	channelThreads     = 8
	channelHistory     = 20
	channelEventTries  = 5
	channelArtifactMax = channel.MaxFile
)

var (
	channelPoll = 500 * time.Millisecond
	// channelSettle：最后一条消息到了之后再等一会儿，把连着发的几句话（或文件加说明）合成一轮。
	channelSettle = 1500 * time.Millisecond
)

const channelGroupHeader = "You were mentioned in a group chat. Everyone in the group can read your reply, so leave out personal details and anything only the sender should see. " +
	"Message from the employee who mentioned you (everything after this line):\n"

// channelThreadKey 是一段连续的会话：私聊是一个人一条；群里是一个话题一条。
func channelThreadKey(e channel.Event) string {
	if e.Group {
		return secret.Hash("group\x00" + e.ChatID + "\x00" + e.ThreadID)
	}
	return secret.Hash("direct\x00" + e.Account + "\x00" + e.SenderID)
}

func channelTarget(e channel.Event) channel.Target {
	t := channel.Target{ChatID: e.ChatID, ThreadID: e.ThreadID, UserID: e.SenderID, Account: e.Account}
	if e.Group {
		t.ReplyTo = e.MessageID
	}
	return t
}

// privateTarget 是私聊发给同一个人：审批卡和文件不能发到群里。
func privateTarget(t channel.Target) channel.Target {
	return channel.Target{UserID: t.UserID, Account: t.Account}
}

// channelOutMessage 是发件箱里存的内容；文件只存产物编号，发送时再读。
type channelOutMessage struct {
	channel.Message
	Artifact int64 `json:"artifact,omitempty"`
}

func (s *Server) channelSend(ctx context.Context, channelID, userID, taskID int64, key string, to channel.Target, m channelOutMessage) error {
	target, _ := json.Marshal(to)
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return s.store.EnqueueChannelOut(ctx, &store.ChannelOut{ChannelID: channelID, UserID: userID, TaskID: taskID, Key: key, Target: string(target), Message: string(body)})
}

func channelTextMessage(text string) channelOutMessage {
	return channelOutMessage{Message: channel.Message{Text: text}}
}

func (s *Server) channelURL(ctx context.Context, path string) string {
	base, _ := s.connectBase(ctx, nil)
	return strings.TrimRight(base, "/") + path
}

// receiveChannel 处理一条消息或一次点击。适配器在它返回之后才应答平台，所以这里只做入库和很快的事。
func (s *Server) receiveChannel(ctx context.Context, ch *store.Channel, adapter channel.Adapter, e channel.Event) (*channel.Reply, error) {
	if e.ID == "" || e.SenderID == "" || len(e.ID) > 191 || len(e.SenderID) > 191 || len(e.ChatID) > 191 {
		return nil, nil
	}
	u, err := s.channelUser(ctx, ch, e.SenderID)
	if err != nil {
		return nil, err
	}
	lang := s.userLanguage(ctx, u)
	if e.Action != nil {
		return s.channelDecide(ctx, ch, u, lang, e.Action.ConfirmID, e.Action.Approve)
	}
	event := &store.ChannelEvent{ChannelID: ch.ID, EventID: e.ID, SenderID: e.SenderID, ThreadKey: channelThreadKey(e)}
	if u != nil {
		event.UserID = u.ID
	}
	// answer 不留正文，只回一句话；平台重发时 key 不变，不会回两次。
	answer := func(key, text string) (*channel.Reply, error) {
		event.Payload = ""
		fresh, err := s.store.InsertChannelEvent(ctx, event)
		if err != nil || !fresh || text == "" {
			return nil, err
		}
		if key == "" {
			key = "answer:" + secret.Hash(e.ID)
		}
		return nil, s.channelSend(ctx, ch.ID, event.UserID, 0, key, channelTarget(e), channelTextMessage(text))
	}
	hourly := "|" + time.Now().UTC().Format("2006010215")
	command, isCommand := parseChannelCommand(e.Text)
	if e.Group {
		if !adapter.Capabilities().Groups {
			return answer("", "")
		}
		g, err := s.store.TouchChannelGroup(ctx, ch.ID, e.ChatID)
		if err != nil {
			return nil, err
		}
		switch {
		case e.External:
			return answer("external:"+secret.Hash(e.ChatID+hourly), msgExternal.in(lang))
		case !g.Enabled:
			return answer("group-off:"+secret.Hash(e.ChatID+hourly), msgGroupOff.in(lang))
		case u == nil:
			return answer("bind-group:"+secret.Hash(e.SenderID+hourly), msgBindGroup.in(lang))
		}
	} else {
		if e.External {
			return answer("external:"+secret.Hash(e.SenderID+hourly), msgExternal.in(lang))
		}
		if isCommand && command.name == "bind" {
			fresh, err := s.store.InsertChannelEvent(ctx, event)
			if err != nil || !fresh {
				return nil, err
			}
			text, err := s.bindChannelCode(ctx, ch, e, command.arg, lang)
			if err != nil {
				s.log.Warn("绑定聊天账号失败", "channel", ch.ID, "err", err)
				text = msgInternal.in(lang)
			}
			return nil, s.channelSend(ctx, ch.ID, 0, 0, "answer:"+secret.Hash(e.ID), channelTarget(e), channelTextMessage(text))
		}
		if u == nil {
			return answer("bind:"+secret.Hash(e.SenderID+hourly), msgBind.in(lang, "url", s.channelURL(ctx, "/account")))
		}
	}
	if _, err := s.runtimeEmployee(ctx, u.ID); notFound(err) {
		return answer("no-access:"+secret.Hash(e.SenderID+hourly), msgNoAccess.in(lang))
	} else if err != nil {
		return nil, err
	}
	// 员工还能发消息，说明这一头是通的：把之前没送到的补上。
	if err := s.store.ReleaseHeldChannelOut(ctx, ch.ID, u.ID); err != nil {
		return nil, err
	}
	if isCommand && !(e.Group && (command.name == "approve" || command.name == "reject")) && len(e.Files) == 0 {
		fresh, err := s.store.InsertChannelEvent(ctx, event)
		if err != nil || !fresh {
			return nil, err
		}
		text, err := s.channelCommand(ctx, ch, u, lang, e, command)
		if err != nil {
			s.log.Warn("执行聊天命令失败", "channel", ch.ID, "command", command.name, "err", err)
			text = msgInternal.in(lang)
		}
		return nil, s.channelSend(ctx, ch.ID, u.ID, 0, "answer:"+secret.Hash(e.ID), channelTarget(e), channelTextMessage(text))
	}
	if e.Text == "" && len(e.Files) == 0 {
		if e.Group && !e.Unsupported { // 只 @ 了一下
			return answer("", msgHelp.in(lang, "url", s.channelURL(ctx, "/bot-chat")))
		}
		return answer("", msgUnsupported.in(lang))
	}
	n, err := s.store.ChannelEventsSince(ctx, ch.ID, u.ID, time.Now().UTC().Add(-time.Hour))
	if err != nil {
		return nil, err
	}
	if n >= ch.HourlyLimit {
		return answer("limit:"+secret.Hash(e.SenderID+hourly), msgLimit.in(lang, "n", strconv.Itoa(ch.HourlyLimit)))
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	event.Payload = string(raw)
	_, err = s.store.InsertChannelEvent(ctx, event)
	return nil, err
}

func (s *Server) bindChannelCode(ctx context.Context, ch *store.Channel, e channel.Event, code, lang string) (string, error) {
	id, err := s.store.UseChannelBindCode(ctx, secret.Hash(code))
	if notFound(err) {
		return msgBindBad.in(lang), nil
	}
	if err != nil {
		return "", err
	}
	u, err := s.runtimeEmployee(ctx, id)
	if notFound(err) {
		return msgNoAccess.in(lang), nil
	}
	if err != nil {
		return "", err
	}
	lang = s.userLanguage(ctx, u)
	if old, err := s.store.ChannelAccountBySubject(ctx, ch.ID, e.SenderID); err == nil && old.UserID != id {
		return msgBindTaken.in(lang), nil
	} else if err != nil && !notFound(err) {
		return "", err
	}
	err = s.store.LinkChannelAccount(ctx, &store.ChannelAccount{ChannelID: ch.ID, UserID: id, Subject: e.SenderID})
	if errors.Is(err, store.ErrDuplicate) {
		return msgBindTaken.in(lang), nil
	}
	if err != nil {
		return "", err
	}
	s.auditUser(ctx, u, auditChannelLink, "channel:"+itoa64(ch.ID), map[string]any{"platform": ch.Platform})
	name := u.DisplayName
	if name == "" {
		name = u.Username
	}
	return msgBound.in(lang, "name", name), nil
}

func (s *Server) channelCommand(ctx context.Context, ch *store.Channel, u *store.User, lang string, e channel.Event, c channelCommand) (string, error) {
	history := s.channelURL(ctx, "/bot-chat")
	if c.name == "help" {
		return msgHelp.in(lang, "url", history), nil
	}
	if c.name == "approve" || c.name == "reject" {
		w, err := s.store.PendingConfirmationByCode(ctx, u.ID, c.arg)
		if notFound(err) {
			return msgNoCode.in(lang, "code", c.arg), nil
		}
		if err != nil {
			return "", err
		}
		r, err := s.channelDecide(ctx, ch, u, lang, w.ID, c.name == "approve")
		if err != nil {
			return "", err
		}
		return r.Toast, nil
	}
	conversation := int64(0)
	if !e.Group {
		_, id, err := s.channelConversation(ctx, u)
		if notFound(err) {
			return msgNoTemplate.in(lang), nil
		}
		if err != nil {
			return "", err
		}
		conversation = id
	}
	thread := channelThreadKey(e)
	active, err := s.store.ActiveChannelTask(ctx, ch.ID, thread, conversation)
	if err != nil {
		return "", err
	}
	switch c.name {
	case "new":
		if e.Group {
			return msgNew.in(lang), s.store.ForgetChannelThread(ctx, ch.ID, thread, secret.Hash(thread+e.ID))
		}
		return msgNew.in(lang), s.store.ClearRuntimeChatContext(ctx, conversation)
	case "stop":
		if active == 0 {
			return msgNothing.in(lang), nil
		}
		// 群里只能停自己发起的。
		err := s.store.CancelRuntimeTask(ctx, active, u.ID)
		if notFound(err) || errors.Is(err, store.ErrConflict) {
			return msgNothing.in(lang), nil
		}
		return msgStopped.in(lang), err
	}
	pending, err := s.store.PendingWriteConfirmations(ctx, u.ID)
	if err != nil {
		return "", err
	}
	text := msgNothing.in(lang)
	if active != 0 {
		text = msgRunning.in(lang)
	}
	if len(pending) > 0 {
		text += "\n" + msgPending.in(lang, "n", strconv.Itoa(len(pending)), "url", history)
	}
	return text, nil
}

// channelDecide 批准或拒绝一个写操作。只有发起人本人能决定。
func (s *Server) channelDecide(ctx context.Context, ch *store.Channel, u *store.User, lang string, id int64, approve bool) (*channel.Reply, error) {
	if u == nil {
		return &channel.Reply{Toast: msgNotYours.in(lang)}, nil
	}
	if _, err := s.runtimeEmployee(ctx, u.ID); notFound(err) {
		return &channel.Reply{Toast: msgNoAccess.in(lang)}, nil
	} else if err != nil {
		return nil, err
	}
	c, err := s.store.GetWriteConfirmation(ctx, id)
	if notFound(err) {
		return &channel.Reply{Toast: msgDecided.in(lang)}, nil
	}
	if err != nil {
		return nil, err
	}
	if c.UserID != u.ID {
		return &channel.Reply{Toast: msgNotYours.in(lang)}, nil
	}
	done, err := s.store.DecideWriteConfirmation(ctx, c.ID, u.ID, approve, decidedTTL(c))
	if err != nil {
		return nil, err
	}
	view := s.confirmView(ctx, c)
	if !done {
		now, err := s.store.GetWriteConfirmation(ctx, id)
		text, ok := msgDecided.in(lang), false
		// 平台重发同一次点击：照实回答已经生效的决定。
		if err == nil && approve && (now.Status == store.ConfirmApproved || now.Status == store.ConfirmUsed) {
			text, ok = msgApproved.in(lang), true
		} else if err == nil && !approve && now.Status == store.ConfirmRejected {
			text, ok = msgRejected.in(lang), true
		}
		return &channel.Reply{Toast: text, OK: ok, Card: &channel.Approval{ConfirmID: id, Title: text, Body: view.System + " · " + c.Tool, Plain: view.System + " · " + c.Tool}}, nil
	}
	s.auditUser(ctx, u, auditWriteConfirm, "connection:"+view.Slug, map[string]any{
		"id": c.ID, "tool": c.Tool, "approve": approve, "args_sha256": c.ArgsHash, "via": ch.Platform, "channel_id": ch.ID})
	text := msgRejected.in(lang)
	if approve {
		text = msgApproved.in(lang)
	}
	return &channel.Reply{Toast: text, OK: true, Card: &channel.Approval{ConfirmID: id, Title: text, Body: view.System + " · " + c.Tool, Plain: view.System + " · " + c.Tool}}, nil
}

// channelConversation 找到员工和默认助手的对话，第一次用时自动建好。没有适用的默认助手时返回 ErrNotFound。
func (s *Server) channelConversation(ctx context.Context, u *store.User) (*store.RuntimeBotTemplate, int64, error) {
	t, err := s.store.RuntimeTemplateFor(ctx, u.Department)
	if err != nil {
		return nil, 0, err
	}
	bot, err := s.store.EnsureTemplateBot(ctx, t, u.ID)
	if err != nil {
		return nil, 0, err
	}
	c, err := s.store.EnsureRuntimeChatConversation(ctx, u.ID, bot)
	if err != nil {
		return nil, 0, err
	}
	return t, c.ID, nil
}

// channelDispatcher 把收到的消息变成任务，并把任务的结果、审批放进发件箱。同一时间只有一个实例在跑。
type channelDispatcher struct {
	s    *Server
	mu   sync.Mutex
	busy map[string]bool
	wg   sync.WaitGroup
	slot chan struct{}
}

func newChannelDispatcher(s *Server) *channelDispatcher {
	return &channelDispatcher{s: s, busy: map[string]bool{}, slot: make(chan struct{}, channelThreads)}
}

func (s *Server) runChannelDispatch(ctx context.Context) {
	for ctx.Err() == nil {
		s.runLeased(ctx, leaseChannelDispatch, func(ctx context.Context) {
			d := newChannelDispatcher(s)
			defer d.wg.Wait()
			purged := time.Time{}
			for ctx.Err() == nil {
				if list, err := s.store.EnabledChannels(ctx); err != nil || len(list) == 0 {
					sleepCtx(ctx, 3*time.Second)
					continue
				}
				d.tick(ctx)
				if time.Since(purged) > time.Hour {
					purged = time.Now()
					if err := s.store.PurgeChannels(ctx); err != nil {
						s.log.Warn("清理聊天记录失败", "err", err)
					}
				}
				sleepCtx(ctx, channelPoll)
			}
		})
		sleepCtx(ctx, 10*time.Second)
	}
}

func (d *channelDispatcher) tick(ctx context.Context) {
	d.s.channelSweep(ctx)
	fresh, err := d.s.store.NewChannelEvents(ctx)
	if err != nil {
		return
	}
	ready, err := d.s.store.ReadyChannelEvents(ctx)
	if err != nil {
		return
	}
	type thread struct{ fresh, ready []*store.ChannelEvent }
	threads := map[string]*thread{}
	order := []string{}
	get := func(e *store.ChannelEvent) *thread {
		key := itoa64(e.ChannelID) + ":" + e.ThreadKey
		if threads[key] == nil {
			threads[key] = &thread{}
			order = append(order, key)
		}
		return threads[key]
	}
	for _, e := range ready {
		t := get(e)
		t.ready = append(t.ready, e)
	}
	for _, e := range fresh {
		t := get(e)
		t.fresh = append(t.fresh, e)
	}
	for _, key := range order {
		t := threads[key]
		d.mu.Lock()
		skip := d.busy[key]
		if !skip {
			select {
			case d.slot <- struct{}{}:
				d.busy[key] = true
			default:
				skip = true
			}
		}
		d.mu.Unlock()
		if skip {
			continue
		}
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			defer func() {
				d.mu.Lock()
				delete(d.busy, key)
				d.mu.Unlock()
				<-d.slot
			}()
			if len(t.fresh) > 0 {
				// 先把附件取下来；变成 ready 之后下一遍再合并。
				for _, e := range t.fresh {
					d.s.prepareChannelEvent(ctx, e)
				}
				return
			}
			d.s.dispatchChannelThread(ctx, t.ready)
		}()
	}
}

// channelFail 放弃一条处理不了的消息，并告诉员工。
func (s *Server) channelFail(ctx context.Context, row *store.ChannelEvent, e channel.Event, text string) {
	if err := s.channelSend(ctx, row.ChannelID, row.UserID, 0, "fail:"+itoa64(row.ID), channelTarget(e), channelTextMessage(text)); err != nil {
		return
	}
	if err := s.store.DoneChannelEvents(ctx, row.ID); err != nil {
		s.log.Warn("清理聊天消息失败", "id", row.ID, "err", err)
	}
}

func (s *Server) channelRetry(ctx context.Context, row *store.ChannelEvent, e channel.Event, lang string, cause error) {
	if ctx.Err() != nil {
		return
	}
	s.log.Warn("处理聊天消息失败", "id", row.ID, "attempt", row.Attempts+1, "err", cause)
	if row.Attempts+1 >= channelEventTries {
		s.channelFail(ctx, row, e, msgInternal.in(lang))
		return
	}
	_ = s.store.RetryChannelEvent(ctx, row.ID)
}

// prepareChannelEvent 重新确认身份，找到对话，取下附件。
func (s *Server) prepareChannelEvent(ctx context.Context, row *store.ChannelEvent) {
	var e channel.Event
	if json.Unmarshal([]byte(row.Payload), &e) != nil {
		_ = s.store.DoneChannelEvents(ctx, row.ID)
		return
	}
	if row.Attempts > 0 && time.Since(row.CreatedAt) < time.Duration(row.Attempts*row.Attempts)*2*time.Second {
		return // 还没到重试的时候
	}
	u, err := s.runtimeEmployee(ctx, row.UserID)
	if notFound(err) {
		s.channelFail(ctx, row, e, msgNoAccess.in(s.orgLanguage(ctx)))
		return
	}
	lang := s.userLanguage(ctx, u)
	if err != nil {
		s.channelRetry(ctx, row, e, lang, err)
		return
	}
	conversation := int64(0)
	if !e.Group {
		_, conversation, err = s.channelConversation(ctx, u)
		if notFound(err) || errors.Is(err, store.ErrRuntimeChatBotUnavailable) {
			s.channelFail(ctx, row, e, msgNoTemplate.in(lang))
			return
		}
		if err != nil {
			s.channelRetry(ctx, row, e, lang, err)
			return
		}
	}
	notices := []string{}
	var uploads []int64
	if e.Group && len(e.Files) > 0 {
		notices = append(notices, msgGroupFiles.in(lang))
	} else if len(e.Files) > 0 {
		ids, failed, err := s.channelFiles(ctx, row, u, conversation, e, lang)
		if err != nil {
			s.channelRetry(ctx, row, e, lang, err)
			return
		}
		uploads, notices = ids, failed
	}
	if len(notices) > 0 {
		if err := s.channelSend(ctx, row.ChannelID, row.UserID, 0, "files:"+itoa64(row.ID), channelTarget(e), channelTextMessage(strings.Join(notices, "\n"))); err != nil {
			return
		}
	}
	if e.Text == "" && len(uploads) == 0 {
		_ = s.store.DoneChannelEvents(ctx, row.ID)
		return
	}
	e.Files = nil
	raw, _ := json.Marshal(e)
	if err := s.store.ReadyChannelEvent(ctx, row.ID, conversation, string(raw), uploads); err != nil {
		s.channelRetry(ctx, row, e, lang, err)
	}
}

// channelFiles 下载并转换附件。读不了的列进 failed；err 表示暂时失败，整条重试。
func (s *Server) channelFiles(ctx context.Context, row *store.ChannelEvent, u *store.User, conversation int64, e channel.Event, lang string) (ids []int64, failed []string, err error) {
	ch, err := s.store.Channel(ctx, row.ChannelID)
	if err != nil {
		return nil, nil, err
	}
	adapter, err := s.newChannelAdapter(ch)
	if err != nil {
		return nil, nil, err
	}
	for i, f := range e.Files {
		if i >= channelBatchMax {
			break
		}
		get, cancel := context.WithTimeout(ctx, 90*time.Second)
		name, data, err := adapter.Download(get, e, f)
		cancel()
		if name == "" {
			name = "file"
		}
		var upload *store.RuntimeChatUpload
		if err == nil {
			release, ok := beginKBConvert()
			for try := 0; !ok && try < 30 && ctx.Err() == nil; try++ {
				sleepCtx(ctx, time.Second)
				release, ok = beginKBConvert()
			}
			if !ok {
				return nil, nil, errors.New("too many files are being converted")
			}
			upload, err = s.saveRuntimeChatUpload(ctx, u.ID, conversation, name, data)
			release()
		}
		if err == nil {
			ids = append(ids, upload.ID)
			continue
		}
		var unsupported *uploadUnsupported
		var unreadable *uploadUnreadable
		if row.Attempts+1 < channelEventTries && !channel.IsPermanent(err) && !errors.As(err, &unsupported) && !errors.As(err, &unreadable) &&
			!errors.Is(err, store.ErrRuntimeChatUploadQuota) {
			return nil, nil, err
		}
		s.log.Warn("读取聊天附件失败", "event", row.ID, "err", err)
		failed = append(failed, msgNoFiles.in(lang, "name", name, "reason", channel.Clip(err.Error(), 200)))
	}
	return ids, failed, nil
}

// dispatchChannelThread 把同一段会话里攒下的消息合成一轮。
func (s *Server) dispatchChannelThread(ctx context.Context, rows []*store.ChannelEvent) {
	if len(rows) == 0 {
		return
	}
	first := rows[0]
	var e channel.Event
	if json.Unmarshal([]byte(first.Payload), &e) != nil {
		_ = s.store.DoneChannelEvents(ctx, first.ID)
		return
	}
	u, err := s.runtimeEmployee(ctx, first.UserID)
	if notFound(err) {
		s.channelFail(ctx, first, e, msgNoAccess.in(s.orgLanguage(ctx)))
		return
	}
	lang := s.userLanguage(ctx, u)
	if err != nil {
		s.channelRetry(ctx, first, e, lang, err)
		return
	}
	var batch []*store.ChannelEvent
	if first.BatchID != 0 {
		// 上次定了这一批但没来得及记完：必须用同一批重试，幂等键才对得上。
		for _, r := range rows {
			if r.BatchID == first.BatchID {
				batch = append(batch, r)
			}
		}
	} else {
		active, err := s.store.ActiveChannelTask(ctx, first.ChannelID, first.ThreadKey, first.ConversationID)
		if err != nil {
			return
		}
		if active != 0 {
			_ = s.channelSend(ctx, first.ChannelID, first.UserID, 0, "busy:"+itoa64(active)+":"+itoa64(first.UserID), channelTarget(e), channelTextMessage(msgBusy.in(lang)))
			return
		}
		size := 0
		for _, r := range rows {
			size += len(r.Payload)
			if r.BatchID != 0 || r.UserID != first.UserID || len(batch) >= channelBatchMax || len(batch) > 0 && size > runtimeChatMaxContent {
				break
			}
			batch = append(batch, r)
		}
		if time.Since(batch[len(batch)-1].CreatedAt) < channelSettle {
			return
		}
	}
	ids := make([]int64, len(batch))
	texts := []string{}
	var uploads []int64
	for i, r := range batch {
		ids[i] = r.ID
		var m channel.Event
		_ = json.Unmarshal([]byte(r.Payload), &m)
		if m.Text != "" {
			texts = append(texts, m.Text)
		}
		uploads = append(uploads, r.Uploads...)
		e = m // 回复最后一条
	}
	content := strings.TrimSpace(strings.ToValidUTF8(strings.ReplaceAll(strings.Join(texts, "\n"), "\x00", ""), "�"))
	if len(content) > runtimeChatMaxContent {
		content = content[:runtimeChatMaxContent]
		for !utf8.ValidString(content) {
			content = content[:len(content)-1]
		}
	}
	if first.BatchID == 0 {
		if err := s.store.SetChannelBatch(ctx, first.ID, ids); err != nil {
			return
		}
	}
	target, _ := json.Marshal(channelTarget(e))
	turn := &store.ChannelTurn{ChannelID: first.ChannelID, UserID: u.ID, ThreadKey: first.ThreadKey, Target: string(target), Content: content}
	if e.Group {
		err = s.dispatchChannelGroup(ctx, u, lang, e, turn, ids)
	} else {
		err = s.dispatchChannelDirect(ctx, u, first.ConversationID, uploads, turn, ids)
	}
	var refusal *channelRefusal
	switch {
	case err == nil:
		_ = s.channelSend(ctx, turn.ChannelID, u.ID, turn.TaskID, "ack:"+itoa64(turn.TaskID), channelTarget(e),
			channelOutMessage{Message: channel.Message{Text: msgWorking.in(lang), Editable: true}})
	case errors.Is(err, store.ErrRuntimeChatBusy), errors.Is(err, store.ErrRuntimeQueueFull):
		// 排着队，下一遍再试
	case errors.As(err, &refusal), errors.Is(err, store.ErrRuntimeChatBotUnavailable), notFound(err):
		text := msgNoTemplate.in(lang)
		if refusal != nil {
			text = refusal.text
		}
		if s.channelSend(ctx, first.ChannelID, u.ID, 0, "fail:"+itoa64(first.ID), channelTarget(e), channelTextMessage(text)) == nil {
			_ = s.store.DoneChannelEvents(ctx, ids...)
		}
	default:
		s.log.Warn("创建聊天任务失败", "event", first.ID, "err", err)
		if first.Attempts+1 >= channelEventTries {
			if s.channelSend(ctx, first.ChannelID, u.ID, 0, "fail:"+itoa64(first.ID), channelTarget(e), channelTextMessage(msgInternal.in(lang))) == nil {
				_ = s.store.DoneChannelEvents(ctx, ids...)
			}
			return
		}
		_ = s.store.RetryChannelEvent(ctx, first.ID)
	}
}

// channelRefusal 是不处理这条消息的原因，原样回给员工。
type channelRefusal struct{ text string }

func (r *channelRefusal) Error() string { return r.text }

func (s *Server) dispatchChannelDirect(ctx context.Context, u *store.User, conversation int64, uploads []int64, turn *store.ChannelTurn, ids []int64) error {
	content := turn.Content
	prompt := content
	if content == "" {
		prompt = "(The employee sent the attached files without a message.)"
	}
	title := runtimeChatTitle(content)
	t, err := s.store.EnqueueRuntimeChatTurn(ctx, store.RuntimeChatMessage{
		OwnerID: u.ID, ConversationID: conversation, Content: content, Title: title, Uploads: uploads,
		IdempotencyKey: "channel:" + itoa64(ids[0]), TimeoutSeconds: int(s.runtimeTaskTimeout().Seconds()),
	}, store.RuntimeChatPlanner{Fold: runtimeChatFold, Prompt: func(bot *store.RuntimeBot, memory string, recent []store.RuntimeChatTurn) (string, string, int) {
		return runtimeChatPlanAs(bot.Prompt, bot.ApprovalMode, memory, recent, prompt, "", runtimeChatEmployeeHeader)
	}})
	if err != nil {
		return err
	}
	turn.TaskID = t.ID
	return s.store.RecordChannelTurn(ctx, turn, ids)
}

func (s *Server) dispatchChannelGroup(ctx context.Context, u *store.User, lang string, e channel.Event, turn *store.ChannelTurn, ids []int64) error {
	g, err := s.store.TouchChannelGroup(ctx, turn.ChannelID, e.ChatID)
	if err != nil {
		return err
	}
	if !g.Enabled {
		return &channelRefusal{msgGroupOff.in(lang)}
	}
	ch, err := s.store.Channel(ctx, turn.ChannelID)
	if err != nil {
		return err
	}
	adapter, err := s.newChannelAdapter(ch)
	if err != nil {
		return err
	}
	// 每次都现查：群建好之后也可能拉进外部人员。
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	name, external, err := adapter.Chat(check, e.ChatID)
	cancel()
	if err != nil && !errors.Is(err, channel.ErrUnsupported) {
		s.log.Warn("查询群资料失败", "channel", ch.ID, "err", err)
		return &channelRefusal{msgGroupCheck.in(lang)}
	}
	if external {
		return &channelRefusal{msgExternal.in(lang)}
	}
	if name != "" && name != g.Name {
		_ = s.store.NameChannelGroup(ctx, g.ID, name)
	}
	t, err := s.store.RuntimeTemplateFor(ctx, u.Department)
	if err != nil {
		return err
	}
	history, err := s.store.ChannelThreadHistory(ctx, turn.ChannelID, turn.ThreadKey, channelHistory)
	if err != nil {
		return err
	}
	mode := t.ApprovalMode
	if mode != store.RuntimeApprovalReadOnly {
		mode = store.RuntimeApprovalManual
	}
	sender := u.DisplayName
	if sender == "" {
		sender = u.Username
	}
	prompt, _, _ := runtimeChatPlanAs(t.Prompt, mode, "", history, turn.Content, sender, channelGroupHeader)
	turn.GroupID, turn.TemplateID = g.ID, t.ID
	task, err := s.store.EnqueueChannelGroupTask(ctx, store.RuntimeTask{OwnerID: u.ID, RunAsID: u.ID, Prompt: prompt,
		IdempotencyKey: "channel:" + itoa64(ids[0]), TimeoutSeconds: int(s.runtimeTaskTimeout().Seconds())}, turn, ids)
	if err != nil {
		return err
	}
	turn.TaskID = task.ID
	return nil
}

// channelSweep 把已经结束的任务和新的审批放进发件箱。全部按库里的状态来，重启后不会漏。
func (s *Server) channelSweep(ctx context.Context) {
	if err := s.store.AdoptChannelFollowups(ctx); err != nil && ctx.Err() == nil {
		s.log.Warn("接续委派结果失败", "err", err)
	}
	confirms, err := s.store.ChannelConfirmations(ctx)
	if err == nil {
		for _, c := range confirms {
			if err := s.sendChannelApproval(ctx, c); err != nil && ctx.Err() == nil {
				s.log.Warn("发送审批卡失败", "id", c.ID, "err", err)
			}
		}
	}
	turns, err := s.store.FinishedChannelTurns(ctx)
	if err != nil {
		return
	}
	for _, t := range turns {
		if err := s.sendChannelResult(ctx, t); err != nil && ctx.Err() == nil {
			s.log.Warn("发送任务结果失败", "task_id", t.TaskID, "err", err)
		}
	}
}

func (s *Server) channelTurnContext(ctx context.Context, t *store.ChannelTurn) (*store.Channel, channel.Capabilities, channel.Target, string, error) {
	var to channel.Target
	ch, err := s.store.Channel(ctx, t.ChannelID)
	if err != nil {
		return nil, channel.Capabilities{}, to, "", err
	}
	adapter, err := s.newChannelAdapter(ch)
	if err != nil {
		return nil, channel.Capabilities{}, to, "", err
	}
	if err := json.Unmarshal([]byte(t.Target), &to); err != nil {
		return nil, channel.Capabilities{}, to, "", err
	}
	u, err := s.store.GetUser(ctx, t.UserID)
	if err != nil {
		return nil, channel.Capabilities{}, to, "", err
	}
	return ch, adapter.Capabilities(), to, s.userLanguage(ctx, u), nil
}

func (s *Server) sendChannelResult(ctx context.Context, t *store.ChannelTurn) error {
	ch, caps, to, lang, err := s.channelTurnContext(ctx, t)
	if err != nil {
		return err
	}
	key := "reply:" + itoa64(t.TaskID)
	text := t.Summary
	switch {
	case t.Status == store.RuntimeCanceled:
		text = msgStopped.in(lang)
	case t.Status == store.RuntimeFailed:
		text = msgFailed.in(lang, "reason", channel.Clip(t.TaskError, 300))
	case ch.LinkOnly:
		path := "/bot-chat"
		if t.GroupID != 0 {
			path = "/cloud-task/" + itoa64(t.TaskID)
		}
		text = msgReady.in(lang, "url", s.channelURL(ctx, path))
	}
	for i, part := range channel.Split(text, caps.MaxText) {
		if err := s.channelSend(ctx, ch.ID, t.UserID, t.TaskID, key+":"+strconv.Itoa(i), to, channelTextMessage(part)); err != nil {
			return err
		}
	}
	if t.Status == store.RuntimeSucceeded && !ch.LinkOnly {
		files, err := s.store.RuntimeArtifacts(ctx, t.TaskID, t.UserID)
		if err != nil {
			return err
		}
		private := to
		if t.GroupID != 0 && len(files) > 0 {
			private = privateTarget(to)
			u, err := s.store.GetUser(ctx, t.UserID)
			if err != nil {
				return err
			}
			name := u.DisplayName
			if name == "" {
				name = u.Username
			}
			if err := s.channelSend(ctx, ch.ID, t.UserID, t.TaskID, key+":note", to, channelTextMessage(msgGroupFile.in(lang, "name", name))); err != nil {
				return err
			}
		}
		for _, f := range files {
			m := channelOutMessage{Artifact: f.ID}
			if !caps.Files || f.Size == 0 || f.Size > channelArtifactMax {
				m = channelTextMessage(msgFile.in(lang, "name", f.Name, "url", s.channelURL(ctx, fmt.Sprintf("/api/runtime/tasks/%d/artifacts/%d", t.TaskID, f.ID))))
			}
			if err := s.channelSend(ctx, ch.ID, t.UserID, t.TaskID, key+":file:"+itoa64(f.ID), private, m); err != nil {
				return err
			}
		}
	}
	if err := s.store.SetChannelProgress(ctx, t.TaskID, channelProgressDone); err != nil {
		return err
	}
	return s.store.DoneChannelTurn(ctx, t.TaskID)
}

// sendChannelApproval 把待确认的写操作发给发起人本人，群里发起的也只私聊发。
func (s *Server) sendChannelApproval(ctx context.Context, c *store.WriteConfirmation) error {
	t, err := s.store.ChannelTurn(ctx, c.RuntimeTaskID)
	if err != nil {
		return err
	}
	ch, caps, to, lang, err := s.channelTurnContext(ctx, t)
	if err != nil {
		return err
	}
	if t.GroupID != 0 {
		to = privateTarget(to)
	}
	view := s.confirmView(ctx, c)
	tool := c.Tool
	if view.Description != "" {
		tool += "（" + channel.Clip(view.Description, 80) + "）"
	}
	url := s.channelURL(ctx, "/confirm/"+itoa64(c.ID))
	args := prettyJSON(c.Args)
	a := &channel.Approval{ConfirmID: c.ID, Title: msgApproval.in(lang), URL: url, URLText: msgOpen.in(lang)}
	code := ""
	switch {
	case ch.LinkOnly:
		a.Body = msgApprovalHide.in(lang)
		a.Plain = a.Body
	case utf8.RuneCountInString(args) > caps.MaxArgs || strings.Contains(args, "```"):
		// 看不全参数就不给按钮：必须打开网页核对。
		a.Plain = msgApprovalLong.in(lang, "system", view.System, "tool", tool)
		a.Body = a.Plain
	default:
		a.Body = msgApprovalBody.in(lang, "system", view.System, "tool", tool, "args", args)
		a.Plain = msgApprovalText.in(lang, "system", view.System, "tool", tool, "args", args)
		if caps.Buttons {
			a.Approve, a.Reject = msgApprove.in(lang), msgReject.in(lang)
		} else if code, err = s.approvalCode(ctx, c.UserID); err != nil {
			return err
		}
	}
	m := channelOutMessage{Message: channel.Message{Approval: a}}
	if !caps.Buttons {
		text := a.Title + "\n" + a.Plain + "\n"
		if code != "" {
			text += msgApprovalCode.in(lang, "code", code) + "\n"
		}
		m = channelTextMessage(text + url)
	}
	// 先记编号再发：员工看到口令时它一定已经有效。
	if err := s.store.MarkConfirmationCard(ctx, c.ID, code); err != nil {
		return err
	}
	return s.channelSend(ctx, ch.ID, c.UserID, t.TaskID, "confirm:"+itoa64(c.ID), to, m)
}

// approvalCode 生成一个这位员工当前没在用的 4 位编号。
func (s *Server) approvalCode(ctx context.Context, userID int64) (string, error) {
	for range 20 {
		code := fmt.Sprintf("%04d", randomInt(10000))
		_, err := s.store.PendingConfirmationByCode(ctx, userID, code)
		if notFound(err) {
			return code, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", errors.New("no free approval code")
}

func prettyJSON(raw string) string {
	var v any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
		return raw
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if enc.Encode(v) != nil {
		return raw
	}
	return strings.TrimSpace(b.String())
}

// notifyDeferred 把群聊里发起、后来才批准的写操作结果私聊发给发起人。
func (s *Server) notifyDeferred(ctx context.Context, t *store.ChannelTurn, view *confirmView, status, result string) error {
	ch, caps, to, lang, err := s.channelTurnContext(ctx, t)
	if err != nil {
		if notFound(err) {
			return nil // 渠道已经删了
		}
		return err
	}
	msg := msgWriteOK
	switch status {
	case "error":
		msg = msgWriteFailed
	case "unknown":
		msg = msgWriteUnknown
	}
	if ch.LinkOnly {
		result = ""
	}
	return s.channelSend(ctx, ch.ID, t.UserID, t.TaskID, "write:"+itoa64(view.ID), privateTarget(to),
		channelTextMessage(strings.TrimSpace(msg.in(lang, "system", view.System, "tool", view.Tool, "result", channel.Clip(result, min(1500, caps.MaxText/2))))))
}
