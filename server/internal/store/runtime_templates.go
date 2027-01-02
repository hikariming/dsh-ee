package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// 默认助手（docs/mobile-office.md §4.1）：管理员配一份，员工第一次从聊天软件发消息时照它建好自己的机器人。
// 机器人的所有者和运行身份都是员工本人；改模板时同一个事务里更新全部实例，立即生效。

type RuntimeBotTemplate struct {
	ID            int64    `json:"id"`
	Name          string   `json:"name"`
	Prompt        string   `json:"prompt"`
	Department    string   `json:"department"`
	ApprovalMode  string   `json:"approval_mode"`
	ApprovalRules []string `json:"approval_rules"`
	// Assets 是能用的连接和知识库；nil 表示不额外限制，只受员工本人权限约束。
	Assets    []string  `json:"assets"`
	Enabled   bool      `json:"enabled"`
	Users     int       `json:"users"`
	UpdatedAt time.Time `json:"updated_at"`
}

const runtimeTemplateColumns = `id, name, prompt, department, approval_mode, COALESCE(approval_rules,''), assets, enabled, updated_at,
	(SELECT COUNT(*) FROM runtime_bots b WHERE b.template_id=runtime_bot_templates.id)`

func scanRuntimeTemplate(row interface{ Scan(...any) error }) (*RuntimeBotTemplate, error) {
	var t RuntimeBotTemplate
	var rules string
	var assets sql.NullString
	err := row.Scan(&t.ID, &t.Name, &t.Prompt, &t.Department, &t.ApprovalMode, &rules, &assets, &t.Enabled, &t.UpdatedAt, &t.Users)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	t.ApprovalRules, t.Assets = decodeRuntimeApprovalRules(rules), decodeAssetIDs(assets)
	return &t, nil
}

func decodeAssetIDs(raw sql.NullString) []string {
	if !raw.Valid {
		return nil
	}
	ids := []string{}
	_ = json.Unmarshal([]byte(raw.String), &ids)
	return ids
}

func encodeAssetIDs(ids []string) any {
	if ids == nil {
		return nil
	}
	raw, _ := json.Marshal(ids)
	return string(raw)
}

func (s *Store) RuntimeBotTemplates(ctx context.Context) ([]RuntimeBotTemplate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+runtimeTemplateColumns+` FROM runtime_bot_templates ORDER BY department, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RuntimeBotTemplate{}
	for rows.Next() {
		t, err := scanRuntimeTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// SaveRuntimeBotTemplate 新建或修改模板。一个部门只能有一份，重复时返回 ErrDuplicate。
func (s *Store) SaveRuntimeBotTemplate(ctx context.Context, t *RuntimeBotTemplate) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at, rules, assets := now(), encodeRuntimeApprovalRules(t.ApprovalRules), encodeAssetIDs(t.Assets)
	if t.ID == 0 {
		res, err := tx.ExecContext(ctx, `INSERT INTO runtime_bot_templates (name, prompt, department, approval_mode, approval_rules, assets, enabled, created_at, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?)`, t.Name, t.Prompt, t.Department, t.ApprovalMode, rules, assets, t.Enabled, at, at)
		if isDuplicate(err) {
			return ErrDuplicate
		}
		if err != nil {
			return err
		}
		if t.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		return tx.Commit()
	}
	res, err := tx.ExecContext(ctx, `UPDATE runtime_bot_templates SET name=?, prompt=?, department=?, approval_mode=?, approval_rules=?, assets=?, enabled=?, updated_at=? WHERE id=?`,
		t.Name, t.Prompt, t.Department, t.ApprovalMode, rules, assets, t.Enabled, at, t.ID)
	if isDuplicate(err) {
		return ErrDuplicate
	}
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err == nil {
			err = ErrNotFound
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE runtime_bots SET name=?, prompt=?, approval_mode=?, approval_rules=?, read_only=?, web_chat_enabled=?,
		approval_employee_editable=0, updated_at=? WHERE template_id=?`,
		t.Name, t.Prompt, t.ApprovalMode, rules, t.ApprovalMode == RuntimeApprovalReadOnly, t.Enabled, at, t.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// RuntimeTemplateFor 选出适用的默认助手：部门自己的优先于全公司的。没有时返回 ErrNotFound。
func (s *Store) RuntimeTemplateFor(ctx context.Context, department string) (*RuntimeBotTemplate, error) {
	return scanRuntimeTemplate(s.db.QueryRowContext(ctx, `SELECT `+runtimeTemplateColumns+` FROM runtime_bot_templates
		WHERE enabled=1 AND (department='' OR department=?) ORDER BY department='' LIMIT 1`, department))
}

// EnsureTemplateBot 返回员工按这份模板的机器人，没有就建一个。
func (s *Store) EnsureTemplateBot(ctx context.Context, t *RuntimeBotTemplate, ownerID int64) (int64, error) {
	find := func() (id int64, err error) {
		err = s.db.QueryRowContext(ctx, `SELECT id FROM runtime_bots WHERE template_id=? AND owner_id=?`, t.ID, ownerID).Scan(&id)
		return id, err
	}
	if id, err := find(); !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	at := now()
	// 从模板表里现取，和并发的模板修改之间不会留下旧设置。
	_, err := s.db.ExecContext(ctx, `INSERT INTO runtime_bots (owner_id, run_as_id, name, prompt, schedule, enabled, read_only, delivery_target, web_chat_enabled,
		approval_mode, approval_rules, approval_employee_editable, template_id, created_at, updated_at)
		SELECT ?, ?, name, prompt, '0 9 * * *', 0, approval_mode=?, 'feishu_owner', 1, approval_mode, approval_rules, 0, id, ?, ?
		FROM runtime_bot_templates WHERE id=? AND enabled=1`, ownerID, ownerID, RuntimeApprovalReadOnly, at, at, t.ID)
	if err != nil && !isDuplicate(err) {
		return 0, err
	}
	id, err := find()
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

// ClearRuntimeChatContext 是「新对话」：之前的轮次不再进提示词，存档照旧。
func (s *Store) ClearRuntimeChatContext(ctx context.Context, conversationID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE runtime_chat_conversations SET context_summary='',
		context_task_id=GREATEST(context_task_id, (SELECT COALESCE(MAX(id),0) FROM runtime_tasks WHERE chat_conversation_id=?)) WHERE id=?`, conversationID, conversationID)
	return err
}
