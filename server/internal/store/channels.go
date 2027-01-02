package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// 聊天软件接入的存储（docs/mobile-office.md §9）。正文和密钥的加解密、业务判断都在 internal/api。

type Channel struct {
	ID          int64           `json:"id"`
	Platform    string          `json:"platform"`
	Name        string          `json:"name"`
	Config      json.RawMessage `json:"config"`
	Secret      []byte          `json:"-"`
	Enabled     bool            `json:"enabled"`
	LinkOnly    bool            `json:"link_only"`
	HourlyLimit int             `json:"hourly_limit"`
	Status      string          `json:"status"`
	StatusNote  string          `json:"status_note"`
	StatusAt    *time.Time      `json:"status_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	Accounts    int             `json:"accounts"`
}

const channelColumns = `id, platform, name, config, secret, enabled, link_only, hourly_limit, status, status_note, status_at, updated_at,
	(SELECT COUNT(*) FROM channel_accounts a WHERE a.channel_id=channels.id)`

func (s *Store) channels(ctx context.Context, where string, args ...any) ([]*Channel, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+channelColumns+` FROM channels WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Channel{}
	for rows.Next() {
		var c Channel
		var config string
		var at sql.NullTime
		if err := rows.Scan(&c.ID, &c.Platform, &c.Name, &config, &c.Secret, &c.Enabled, &c.LinkOnly, &c.HourlyLimit, &c.Status, &c.StatusNote, &at, &c.UpdatedAt, &c.Accounts); err != nil {
			return nil, err
		}
		c.Config = json.RawMessage(config)
		if at.Valid {
			c.StatusAt = &at.Time
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

func (s *Store) Channels(ctx context.Context) ([]*Channel, error) { return s.channels(ctx, "1=1") }

func (s *Store) EnabledChannels(ctx context.Context) ([]*Channel, error) {
	return s.channels(ctx, "enabled=1")
}

func (s *Store) Channel(ctx context.Context, id int64) (*Channel, error) {
	list, err := s.channels(ctx, "id=?", id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return list[0], nil
}

func (s *Store) SaveChannel(ctx context.Context, c *Channel) error {
	t := now()
	if c.ID == 0 {
		res, err := s.db.ExecContext(ctx, `INSERT INTO channels (platform, name, config, secret, enabled, link_only, hourly_limit, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
			c.Platform, c.Name, string(c.Config), c.Secret, c.Enabled, c.LinkOnly, c.HourlyLimit, t, t)
		if err != nil {
			return err
		}
		c.ID, err = res.LastInsertId()
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE channels SET name=?, config=?, secret=?, enabled=?, link_only=?, hourly_limit=?, updated_at=?,
		status=IF(?, status, 'off'), status_note=IF(?, status_note, '') WHERE id=?`,
		c.Name, string(c.Config), c.Secret, c.Enabled, c.LinkOnly, c.HourlyLimit, t, c.Enabled, c.Enabled, c.ID)
	return err
}

func (s *Store) DeleteChannel(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"channel_events", "channel_turns", "channel_groups", "channel_outbox", "channel_accounts"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE channel_id=?`, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM channels WHERE id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetChannelStatus(ctx context.Context, id int64, status, note string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE channels SET status=?, status_note=?, status_at=? WHERE id=?`, status, clipRunes(note, 500), now(), id)
	return err
}

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ---- 收到的消息 ----

type ChannelEvent struct {
	ID             int64
	ChannelID      int64
	EventID        string
	SenderID       string
	ThreadKey      string
	UserID         int64
	Payload        string
	Uploads        []int64
	ConversationID int64
	Attempts       int
	BatchID        int64
	CreatedAt      time.Time
}

// InsertChannelEvent 存下一条消息；重复的返回 false。payload 为空表示只用来去重，不用再处理。
func (s *Store) InsertChannelEvent(ctx context.Context, e *ChannelEvent) (bool, error) {
	status, payload := "new", any(e.Payload)
	if e.Payload == "" {
		status, payload = "done", nil
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO channel_events (channel_id, event_id, sender_id, thread_key, user_id, payload, status, created_at) VALUES (?,?,?,?,?,?,?,?)`,
		e.ChannelID, e.EventID, e.SenderID, e.ThreadKey, e.UserID, payload, status, now())
	if isDuplicate(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	e.ID, err = res.LastInsertId()
	return true, err
}

func (s *Store) channelEvents(ctx context.Context, where string, args ...any) ([]*ChannelEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.id, e.channel_id, e.event_id, e.sender_id, e.thread_key, e.user_id, COALESCE(e.payload,''), COALESCE(e.uploads,''), e.conversation_id, e.attempts, e.batch_id, e.created_at
		FROM channel_events e JOIN channels c ON c.id=e.channel_id AND c.enabled=1 WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ChannelEvent
	for rows.Next() {
		var e ChannelEvent
		var uploads string
		if err := rows.Scan(&e.ID, &e.ChannelID, &e.EventID, &e.SenderID, &e.ThreadKey, &e.UserID, &e.Payload, &uploads, &e.ConversationID, &e.Attempts, &e.BatchID, &e.CreatedAt); err != nil {
			return nil, err
		}
		if uploads != "" {
			_ = json.Unmarshal([]byte(uploads), &e.Uploads)
		}
		out = append(out, &e)
	}
	return out, rows.Err()
}

func (s *Store) NewChannelEvents(ctx context.Context) ([]*ChannelEvent, error) {
	return s.channelEvents(ctx, `e.status='new' ORDER BY e.id LIMIT 200`)
}

func (s *Store) ReadyChannelEvents(ctx context.Context) ([]*ChannelEvent, error) {
	return s.channelEvents(ctx, `e.status='ready' ORDER BY e.id LIMIT 500`)
}

func (s *Store) ReadyChannelEvent(ctx context.Context, id, conversationID int64, payload string, uploads []int64) error {
	raw, _ := json.Marshal(uploads)
	_, err := s.db.ExecContext(ctx, `UPDATE channel_events SET status='ready', conversation_id=?, payload=?, uploads=? WHERE id=? AND status='new'`, conversationID, payload, string(raw), id)
	return err
}

func (s *Store) RetryChannelEvent(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE channel_events SET attempts=attempts+1 WHERE id=?`, id)
	return err
}

func (s *Store) DoneChannelEvents(ctx context.Context, ids ...int64) error {
	return doneChannelEvents(ctx, s.db, ids)
}

func doneChannelEvents(ctx context.Context, exec sqlExecer, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := exec.ExecContext(ctx, `UPDATE channel_events SET status='done', payload=NULL, uploads=NULL WHERE id IN (`+placeholders(len(ids))+`)`, anyIDs(ids)...)
	return err
}

func anyIDs(ids []int64) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

// SetChannelBatch 把几条消息定成同一轮：之后重试用的是同一批，幂等键才对得上。
func (s *Store) SetChannelBatch(ctx context.Context, batch int64, ids []int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE channel_events SET batch_id=? WHERE id IN (`+placeholders(len(ids))+`)`, append([]any{batch}, anyIDs(ids)...)...)
	return err
}

func (s *Store) ChannelEventsSince(ctx context.Context, channelID, userID int64, since time.Time) (n int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM channel_events WHERE channel_id=? AND user_id=? AND created_at>?`, channelID, userID, since).Scan(&n)
	return n, err
}

// ---- 轮次 ----

type ChannelTurn struct {
	TaskID     int64
	ChannelID  int64
	GroupID    int64
	TemplateID int64
	UserID     int64
	ThreadKey  string
	Target     string
	Content    string
	Progress   string
	State      string
	// 以下来自任务
	Status         string
	Summary        string
	TaskError      string
	ConversationID int64
}

func insertChannelTurn(ctx context.Context, exec sqlExecer, t *ChannelTurn) error {
	_, err := exec.ExecContext(ctx, `INSERT IGNORE INTO channel_turns (task_id, channel_id, group_id, template_id, user_id, thread_key, target, content, created_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		t.TaskID, t.ChannelID, t.GroupID, t.TemplateID, t.UserID, t.ThreadKey, t.Target, t.Content, now())
	return err
}

// RecordChannelTurn 记下私聊触发的一轮，并清掉用过的消息正文。
func (s *Store) RecordChannelTurn(ctx context.Context, t *ChannelTurn, events []int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertChannelTurn(ctx, tx, t); err != nil {
		return err
	}
	if err := doneChannelEvents(ctx, tx, events); err != nil {
		return err
	}
	return tx.Commit()
}

// EnqueueChannelGroupTask 建群聊的一轮。群的范围记录和任务在同一个事务里：任务被领走时，限制一定已经生效。
// 消息也在这里标成已处理，所以中途崩溃要么整轮没建、要么不会重复建。
func (s *Store) EnqueueChannelGroupTask(ctx context.Context, task RuntimeTask, t *ChannelTurn, events []int64) (*RuntimeTask, error) {
	return s.enqueueRuntimeTask(ctx, task, false, func(tx *sql.Tx, id int64) error {
		t.TaskID = id
		if err := insertChannelTurn(ctx, tx, t); err != nil {
			return err
		}
		if err := doneChannelEvents(ctx, tx, events); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE runtime_tasks SET private_result=1 WHERE id=?`, id)
		return err
	})
}

const channelTurnQuery = `SELECT ct.task_id, ct.channel_id, ct.group_id, ct.template_id, ct.user_id, ct.thread_key, ct.target, ct.content, ct.progress, ct.state,
	t.status, t.summary, t.error, COALESCE(t.chat_conversation_id,0) FROM channel_turns ct JOIN runtime_tasks t ON t.id=ct.task_id WHERE `

func (s *Store) channelTurns(ctx context.Context, where string, args ...any) ([]*ChannelTurn, error) {
	rows, err := s.db.QueryContext(ctx, channelTurnQuery+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ChannelTurn
	for rows.Next() {
		var t ChannelTurn
		if err := rows.Scan(&t.TaskID, &t.ChannelID, &t.GroupID, &t.TemplateID, &t.UserID, &t.ThreadKey, &t.Target, &t.Content, &t.Progress, &t.State,
			&t.Status, &t.Summary, &t.TaskError, &t.ConversationID); err != nil {
			return nil, err
		}
		out = append(out, &t)
	}
	return out, rows.Err()
}

func (s *Store) ChannelTurn(ctx context.Context, taskID int64) (*ChannelTurn, error) {
	list, err := s.channelTurns(ctx, `ct.task_id=?`, taskID)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return list[0], nil
}

// FinishedChannelTurns 是任务已经结束、结果还没进发件箱的轮次。
func (s *Store) FinishedChannelTurns(ctx context.Context) ([]*ChannelTurn, error) {
	return s.channelTurns(ctx, `ct.state='running' AND t.status IN (?,?,?) ORDER BY ct.task_id LIMIT 100`, RuntimeSucceeded, RuntimeFailed, RuntimeCanceled)
}

func (s *Store) DoneChannelTurn(ctx context.Context, taskID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE channel_turns SET state='done' WHERE task_id=?`, taskID)
	return err
}

// ActiveChannelTask 返回这段会话里正在排队或运行的任务，没有时为 0。私聊看整条对话：网页上发起的也算。
func (s *Store) ActiveChannelTask(ctx context.Context, channelID int64, threadKey string, conversationID int64) (id int64, err error) {
	if conversationID != 0 {
		err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM runtime_tasks WHERE chat_conversation_id=? AND status IN (?,?)`, conversationID, RuntimeQueued, RuntimeRunning).Scan(&id)
	} else {
		err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(t.id),0) FROM channel_turns ct JOIN runtime_tasks t ON t.id=ct.task_id
			WHERE ct.channel_id=? AND ct.thread_key=? AND t.status IN (?,?)`, channelID, threadKey, RuntimeQueued, RuntimeRunning).Scan(&id)
	}
	return id, err
}

// ChannelThreadHistory 是群里同一话题最近成功的轮次，从旧到新。「新对话」之前的不算。
func (s *Store) ChannelThreadHistory(ctx context.Context, channelID int64, threadKey string, limit int) ([]RuntimeChatTurn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM (SELECT ct.task_id, ct.content, t.status, t.summary, ct.created_at, ct.user_id, COALESCE(NULLIF(u.display_name,''), u.username) AS name
		FROM channel_turns ct JOIN runtime_tasks t ON t.id=ct.task_id JOIN users u ON u.id=ct.user_id
		WHERE ct.channel_id=? AND ct.thread_key=? AND t.status=? ORDER BY ct.task_id DESC LIMIT ?) x ORDER BY task_id`, channelID, threadKey, RuntimeSucceeded, limit)
	if err != nil {
		return nil, err
	}
	return scanRuntimeChatTurns(rows, true)
}

// ForgetChannelThread 让群里这段话题之前的轮次不再进上下文。
func (s *Store) ForgetChannelThread(ctx context.Context, channelID int64, threadKey, renamed string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE channel_turns SET thread_key=? WHERE channel_id=? AND thread_key=?`, renamed, channelID, threadKey)
	return err
}

// AdoptChannelFollowups 把委派结果的追加轮次接到原来的聊天里，结果才会发回去。
func (s *Store) AdoptChannelFollowups(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `INSERT IGNORE INTO channel_turns (task_id, channel_id, group_id, template_id, user_id, thread_key, target, content, created_at)
		SELECT d.followup_task_id, ct.channel_id, 0, ct.template_id, ct.user_id, ct.thread_key, ct.target, '', ?
		FROM channel_turns ct JOIN runtime_bot_delegations d ON d.parent_task_id=ct.task_id
		LEFT JOIN channel_turns f ON f.task_id=d.followup_task_id
		WHERE ct.created_at>? AND ct.group_id=0 AND d.followup_task_id IS NOT NULL AND f.task_id IS NULL`, now(), now().Add(-24*time.Hour))
	return err
}

// SetChannelProgress 由执行任务的实例写，持有连接的实例读出来更新到聊天里。
func (s *Store) SetChannelProgress(ctx context.Context, taskID int64, progress string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE channel_turns SET progress=? WHERE task_id=?`, clipRunes(progress, 500), taskID)
	return err
}

type ChannelProgress struct {
	TaskID   int64
	UserID   int64
	Progress string
	Ref      string
}

// PendingChannelProgress 是进度变了、还没更新到聊天里的轮次；Ref 是「收到」那条消息。
func (s *Store) PendingChannelProgress(ctx context.Context, channelID int64) ([]ChannelProgress, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ct.task_id, ct.user_id, ct.progress, o.ref FROM channel_turns ct
		JOIN channel_outbox o ON o.channel_id=ct.channel_id AND o.dedupe_key=CONCAT('ack:', ct.task_id) AND o.status='sent' AND o.ref<>''
		WHERE ct.channel_id=? AND ct.progress<>ct.shown AND ct.created_at>? ORDER BY ct.task_id LIMIT 50`, channelID, now().Add(-2*time.Hour))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChannelProgress
	for rows.Next() {
		var p ChannelProgress
		if err := rows.Scan(&p.TaskID, &p.UserID, &p.Progress, &p.Ref); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) ShownChannelProgress(ctx context.Context, taskID int64, shown string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE channel_turns SET shown=? WHERE task_id=?`, shown, taskID)
	return err
}

// ---- 群 ----

type ChannelGroup struct {
	ID        int64     `json:"id"`
	ChannelID int64     `json:"channel_id"`
	ChatID    string    `json:"chat_id"`
	Name      string    `json:"name"`
	Enabled   bool      `json:"enabled"`
	Assets    []string  `json:"assets"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (s *Store) channelGroups(ctx context.Context, where string, args ...any) ([]*ChannelGroup, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, channel_id, chat_id, name, enabled, assets, updated_at FROM channel_groups WHERE `+where+` ORDER BY enabled DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ChannelGroup{}
	for rows.Next() {
		var g ChannelGroup
		var assets sql.NullString
		if err := rows.Scan(&g.ID, &g.ChannelID, &g.ChatID, &g.Name, &g.Enabled, &assets, &g.UpdatedAt); err != nil {
			return nil, err
		}
		g.Assets = decodeAssetIDs(assets)
		out = append(out, &g)
	}
	return out, rows.Err()
}

func (s *Store) ChannelGroups(ctx context.Context) ([]*ChannelGroup, error) {
	return s.channelGroups(ctx, "1=1")
}

func (s *Store) ChannelGroup(ctx context.Context, id int64) (*ChannelGroup, error) {
	list, err := s.channelGroups(ctx, "id=?", id)
	if err == nil && len(list) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return list[0], nil
}

// TouchChannelGroup 返回群的记录，第一次见到时建一条未开通的。
func (s *Store) TouchChannelGroup(ctx context.Context, channelID int64, chatID string) (*ChannelGroup, error) {
	for range 2 {
		list, err := s.channelGroups(ctx, "channel_id=? AND chat_id=?", channelID, chatID)
		if err != nil {
			return nil, err
		}
		if len(list) > 0 {
			return list[0], nil
		}
		t := now()
		if _, err := s.db.ExecContext(ctx, `INSERT IGNORE INTO channel_groups (channel_id, chat_id, created_at, updated_at) VALUES (?,?,?,?)`, channelID, chatID, t, t); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("channel group could not be recorded")
}

func (s *Store) NameChannelGroup(ctx context.Context, id int64, name string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE channel_groups SET name=? WHERE id=?`, clipRunes(name, 255), id)
	return err
}

func (s *Store) SaveChannelGroup(ctx context.Context, id int64, enabled bool, assets []string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE channel_groups SET enabled=?, assets=?, updated_at=? WHERE id=?`, enabled, encodeAssetIDs(assets), now(), id)
	return err
}

// ---- 发件箱 ----

type ChannelOut struct {
	ID        int64
	ChannelID int64
	UserID    int64
	TaskID    int64
	Key       string
	Target    string
	Message   string
	Attempts  int
	NextAt    time.Time
}

// EnqueueChannelOut 放进发件箱；同一个 Key 只会有一条。
func (s *Store) EnqueueChannelOut(ctx context.Context, o *ChannelOut) error {
	t := now()
	_, err := s.db.ExecContext(ctx, `INSERT IGNORE INTO channel_outbox (channel_id, user_id, task_id, dedupe_key, target, message, next_at, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		o.ChannelID, o.UserID, o.TaskID, o.Key, o.Target, o.Message, t, t, t)
	return err
}

func (s *Store) PendingChannelOut(ctx context.Context, channelID int64) ([]*ChannelOut, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, channel_id, user_id, task_id, dedupe_key, target, COALESCE(message,''), attempts, next_at FROM channel_outbox
		WHERE channel_id=? AND status='pending' ORDER BY id LIMIT 200`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ChannelOut
	for rows.Next() {
		var o ChannelOut
		if err := rows.Scan(&o.ID, &o.ChannelID, &o.UserID, &o.TaskID, &o.Key, &o.Target, &o.Message, &o.Attempts, &o.NextAt); err != nil {
			return nil, err
		}
		out = append(out, &o)
	}
	return out, rows.Err()
}

// SentChannelOut 标记已送达并清掉正文。
func (s *Store) SentChannelOut(ctx context.Context, id int64, ref string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE channel_outbox SET status='sent', ref=?, message=NULL, error='', updated_at=? WHERE id=?`, clipRunes(ref, 191), now(), id)
	return err
}

// FailChannelOut 记下一次失败：status 是 pending（delay 后重试）、held 或 failed。
func (s *Store) FailChannelOut(ctx context.Context, id int64, status, reason string, delay time.Duration) error {
	t := now()
	_, err := s.db.ExecContext(ctx, `UPDATE channel_outbox SET status=?, attempts=attempts+1, error=?, next_at=?, updated_at=? WHERE id=?`, status, clipRunes(reason, 500), t.Add(delay), t, id)
	return err
}

// ReleaseHeldChannelOut 员工又发来消息：把没送达的重新排上，最多补一天内的。
func (s *Store) ReleaseHeldChannelOut(ctx context.Context, channelID, userID int64) error {
	t := now()
	_, err := s.db.ExecContext(ctx, `UPDATE channel_outbox SET status='pending', attempts=0, next_at=?, updated_at=? WHERE channel_id=? AND user_id=? AND status='held' AND created_at>?`,
		t, t, channelID, userID, t.Add(-24*time.Hour))
	return err
}

// RetryChannelOut 由管理员对一条失败的再发一次。
func (s *Store) RetryChannelOut(ctx context.Context, id int64) error {
	t := now()
	return runtimeAffected(s.db.ExecContext(ctx, `UPDATE channel_outbox SET status='pending', attempts=0, next_at=?, updated_at=? WHERE id=? AND status IN ('failed','held') AND message IS NOT NULL`, t, t, id))
}

type ChannelFailure struct {
	ID        int64     `json:"id"`
	ChannelID int64     `json:"channel_id"`
	UserName  string    `json:"user_name"`
	TaskID    int64     `json:"task_id"`
	Status    string    `json:"status"`
	Error     string    `json:"error"`
	CreatedAt time.Time `json:"created_at"`
}

// ChannelFailures 列出没送达的，不带正文。
func (s *Store) ChannelFailures(ctx context.Context) ([]ChannelFailure, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT o.id, o.channel_id, COALESCE(NULLIF(u.display_name,''), u.username, ''), o.task_id, o.status, o.error, o.created_at
		FROM channel_outbox o LEFT JOIN users u ON u.id=o.user_id WHERE o.status IN ('failed','held') ORDER BY o.id DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChannelFailure{}
	for rows.Next() {
		var f ChannelFailure
		if err := rows.Scan(&f.ID, &f.ChannelID, &f.UserName, &f.TaskID, &f.Status, &f.Error, &f.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ---- 员工的聊天账号 ----

type ChannelAccount struct {
	ID         int64
	ChannelID  int64
	UserID     int64
	Subject    string
	Secret     []byte
	BaseURL    string
	Cursor     string
	ReplyToken []byte
	Expired    bool
	Problem    string
	CreatedAt  time.Time
}

func (s *Store) channelAccounts(ctx context.Context, where string, args ...any) ([]*ChannelAccount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, channel_id, user_id, subject, secret, base_url, COALESCE(recv_cursor,''), reply_token, expired, problem, created_at FROM channel_accounts WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ChannelAccount
	for rows.Next() {
		var a ChannelAccount
		if err := rows.Scan(&a.ID, &a.ChannelID, &a.UserID, &a.Subject, &a.Secret, &a.BaseURL, &a.Cursor, &a.ReplyToken, &a.Expired, &a.Problem, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}

func (s *Store) channelAccount(ctx context.Context, where string, args ...any) (*ChannelAccount, error) {
	list, err := s.channelAccounts(ctx, where, args...)
	if err == nil && len(list) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return list[0], nil
}

func (s *Store) ChannelAccountBySubject(ctx context.Context, channelID int64, subject string) (*ChannelAccount, error) {
	return s.channelAccount(ctx, "channel_id=? AND subject=?", channelID, subject)
}

func (s *Store) ChannelAccount(ctx context.Context, id int64) (*ChannelAccount, error) {
	return s.channelAccount(ctx, "id=?", id)
}

func (s *Store) ChannelAccountsByUser(ctx context.Context, userID int64) ([]*ChannelAccount, error) {
	return s.channelAccounts(ctx, "user_id=?", userID)
}

// LiveChannelAccounts 是渠道里要保持连接的账号（个人微信）：令牌有效、员工没停用。
func (s *Store) LiveChannelAccounts(ctx context.Context, channelID int64) ([]*ChannelAccount, error) {
	return s.channelAccounts(ctx, "channel_id=? AND expired=0 AND secret IS NOT NULL AND user_id IN (SELECT id FROM users WHERE disabled=0)", channelID)
}

// LinkChannelAccount 绑定聊天账号，换掉这位员工在这个渠道原来的那个。聊天账号已经属于别人时返回 ErrDuplicate。
func (s *Store) LinkChannelAccount(ctx context.Context, a *ChannelAccount) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM channel_accounts WHERE channel_id=? AND user_id=?`, a.ChannelID, a.UserID); err != nil {
		return err
	}
	t := now()
	res, err := tx.ExecContext(ctx, `INSERT INTO channel_accounts (channel_id, user_id, subject, secret, base_url, created_at, updated_at) VALUES (?,?,?,?,?,?,?)`,
		a.ChannelID, a.UserID, a.Subject, a.Secret, a.BaseURL, t, t)
	if isDuplicate(err) {
		return ErrDuplicate
	}
	if err != nil {
		return err
	}
	if a.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UnlinkChannelAccount(ctx context.Context, channelID, userID int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM channel_accounts WHERE channel_id=? AND user_id=?`, channelID, userID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) SaveChannelCursor(ctx context.Context, id int64, cursor string, replyToken []byte) error {
	_, err := s.db.ExecContext(ctx, `UPDATE channel_accounts SET recv_cursor=?, reply_token=?, updated_at=? WHERE id=?`, cursor, replyToken, now(), id)
	return err
}

func (s *Store) SetChannelAccountStatus(ctx context.Context, id int64, problem string, expired bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE channel_accounts SET problem=?, expired=?, secret=IF(?, NULL, secret), updated_at=? WHERE id=?`, clipRunes(problem, 500), expired, expired, now(), id)
	return err
}

// ---- 绑定码 ----

// CreateChannelBindCode 存下绑定码的摘要；同一个人之前没用的作废。
func (s *Store) CreateChannelBindCode(ctx context.Context, userID int64, hash string, ttl time.Duration) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM channel_bind_codes WHERE user_id=? OR expires_at<?`, userID, now()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO channel_bind_codes (code_hash, user_id, expires_at) VALUES (?,?,?)`, hash, userID, now().Add(ttl))
	return err
}

// UseChannelBindCode 用掉一个绑定码，返回它属于谁。只能用一次。
func (s *Store) UseChannelBindCode(ctx context.Context, hash string) (int64, error) {
	var user int64
	err := s.db.QueryRowContext(ctx, `SELECT user_id FROM channel_bind_codes WHERE code_hash=? AND expires_at>?`, hash, now()).Scan(&user)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM channel_bind_codes WHERE code_hash=? AND user_id=?`, hash, user)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return 0, ErrNotFound
	}
	return user, nil
}

// PurgeChannels 清理：没处理的正文最多留 24 小时，消息行和已发送记录留 7 天，失败记录和轮次留 90 天。
func (s *Store) PurgeChannels(ctx context.Context) error {
	t := now()
	for _, q := range []struct {
		sql string
		at  time.Time
	}{
		{`UPDATE channel_events SET status='done', payload=NULL, uploads=NULL WHERE status<>'done' AND created_at<?`, t.Add(-24 * time.Hour)},
		{`DELETE FROM channel_events WHERE created_at<?`, t.Add(-7 * 24 * time.Hour)},
		{`UPDATE channel_outbox SET status='failed', message=NULL WHERE status<>'sent' AND message IS NOT NULL AND created_at<?`, t.Add(-7 * 24 * time.Hour)},
		{`DELETE FROM channel_outbox WHERE status='sent' AND created_at<?`, t.Add(-7 * 24 * time.Hour)},
		{`DELETE FROM channel_outbox WHERE created_at<?`, t.Add(-90 * 24 * time.Hour)},
		{`DELETE FROM channel_turns WHERE state='done' AND created_at<?`, t.Add(-90 * 24 * time.Hour)},
	} {
		if _, err := s.db.ExecContext(ctx, q.sql, q.at); err != nil {
			return err
		}
	}
	return nil
}
