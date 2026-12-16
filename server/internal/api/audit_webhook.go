package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

const (
	auditWebhookInterval   = 5 * time.Second
	auditWebhookMaxBackoff = 2 * time.Minute
	auditWebhookBatch      = 200
	auditWebhookState      = "webhook"
	auditWebhookTimeout    = 15 * time.Second
)

var auditWebhookClient = &http.Client{
	Timeout: auditWebhookTimeout,
	// webhook 目标只由部署环境配置；不跟随跳转，避免把审计内容和 HMAC 送到别的主机。
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type auditWebhookPayload struct {
	Type    string            `json:"type"`
	Version int               `json:"version"`
	SentAt  time.Time         `json:"sent_at"`
	Events  []*store.AuditLog `json:"events"`
}

// runAuditWebhook 是审计增量外发的后台循环。多实例部署时用 leaseAuditWebhook 选主；
// 投递失败不推进游标，下一轮按同一批重试（至少一次）。
func (s *Server) runAuditWebhook(ctx context.Context) {
	if s.opts.AuditWebhookURL == "" {
		return
	}
	s.log.Info("已启用审计日志 webhook 外发", "backfill", s.opts.AuditWebhookBackfill)
	if s.opts.AuditWebhookSecret == "" {
		s.log.Warn("审计日志 webhook 未设置 HMAC 密钥，请求不带签名")
	}
	wait := auditWebhookInterval
	for {
		var forwardErr error
		ran := s.runLeased(ctx, leaseAuditWebhook, func(ctx context.Context) {
			forwardErr = s.forwardAuditWebhook(ctx)
		})
		if ran && forwardErr != nil && ctx.Err() == nil {
			next := wait * 2
			if next > auditWebhookMaxBackoff {
				next = auditWebhookMaxBackoff
			}
			s.log.Warn("审计日志 webhook 投递失败", "err", forwardErr, "retry_in", next.String())
			wait = next
		} else {
			wait = auditWebhookInterval
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (s *Server) ensureAuditWebhookCursor(ctx context.Context) (int64, error) {
	cursor, exists, err := s.store.AuditForwardCursor(ctx, auditWebhookState)
	if err != nil {
		return 0, err
	}
	if exists {
		return cursor, nil
	}
	start := int64(0)
	if !s.opts.AuditWebhookBackfill {
		if start, err = s.store.MaxAuditID(ctx); err != nil {
			return 0, err
		}
	}
	if err := s.store.InitAuditForwardCursor(ctx, auditWebhookState, start); err != nil {
		return 0, err
	}
	cursor, exists, err = s.store.AuditForwardCursor(ctx, auditWebhookState)
	if err != nil {
		return 0, err
	}
	if !exists {
		return 0, errors.New("审计外发游标初始化失败")
	}
	return cursor, nil
}

// forwardAuditWebhook 把游标之后的审计日志逐批投递；直到没有更多或遇到失败。
func (s *Server) forwardAuditWebhook(ctx context.Context) error {
	cursor, err := s.ensureAuditWebhookCursor(ctx)
	if err != nil {
		return err
	}
	for {
		events, err := s.store.AuditEventsAfter(ctx, cursor, auditWebhookBatch)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}
		if err := s.sendAuditWebhook(ctx, events); err != nil {
			return err
		}
		cursor = events[len(events)-1].ID
		if err := s.store.AdvanceAuditForwardCursor(ctx, auditWebhookState, cursor); err != nil {
			return fmt.Errorf("更新审计外发游标: %w", err)
		}
		if len(events) < auditWebhookBatch {
			return nil
		}
	}
}

func (s *Server) sendAuditWebhook(ctx context.Context, events []*store.AuditLog) error {
	body, err := json.Marshal(auditWebhookPayload{
		Type:    "dsh-ee.audit.batch",
		Version: 1,
		SentAt:  time.Now().UTC(),
		Events:  events,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.opts.AuditWebhookURL, bytes.NewReader(body))
	if err != nil {
		return errors.New("webhook 请求地址无效")
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "dsh-ee-audit-webhook")
	if s.opts.AuditWebhookSecret != "" {
		mac := hmac.New(sha256.New, []byte(s.opts.AuditWebhookSecret))
		_, _ = mac.Write(body)
		req.Header.Set("X-DshEE-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := auditWebhookClient.Do(req)
	if err != nil {
		// url.Error 会带完整 URL（可能含 webhook 的查询参数令牌），只保留底层错误。
		var uerr *url.Error
		if errors.As(err, &uerr) && uerr.Err != nil {
			return fmt.Errorf("webhook 请求失败: %w", uerr.Err)
		}
		return errors.New("webhook 请求失败")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook 返回 HTTP %d", resp.StatusCode)
	}
	return nil
}
