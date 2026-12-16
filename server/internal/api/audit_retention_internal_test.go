package api

import (
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

func TestPruneAudit(t *testing.T) {
	st := openAuthenticateTestStore(t)
	ctx := context.Background()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, _ := secret.NewBox(key)
	s := New(st, box, Options{DataDir: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	settings, err := st.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	setRetention := func(days int) {
		settings.Audit.RetentionDays = days
		if err := st.SaveSettings(ctx, settings, 0); err != nil {
			t.Fatal(err)
		}
		s.settings.mu.Lock()
		s.settings.v = nil
		s.settings.mu.Unlock()
	}
	setRetention(0)

	now := time.Now().UTC().Truncate(time.Millisecond)
	for i, row := range []struct {
		action string
		at     time.Time
	}{
		{"test.old", now.Add(-100 * 24 * time.Hour)},
		{"test.old", now.Add(-40 * 24 * time.Hour)},
		{"test.recent", now.Add(-10 * 24 * time.Hour)},
	} {
		if _, err := st.DB().ExecContext(ctx,
			`INSERT INTO audit_logs (actor_name, action, target, ip, via, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			"tester", row.action, "target", "127.0.0.1", "web", row.at); err != nil {
			t.Fatalf("insert row %d: %v", i, err)
		}
	}

	// 0 表示不自动清理：即使调用清理，也不应删除旧记录。
	s.pruneAudit(ctx)
	if n := countAuditAction(t, st, "test.old"); n != 2 {
		t.Fatalf("保留期关闭时删除了旧审计：剩下 %d 条，期望 2 条", n)
	}

	setRetention(30)
	s.pruneAudit(ctx)
	if n := countAuditAction(t, st, "test.old"); n != 0 {
		t.Fatalf("保留 30 天后仍剩 %d 条旧审计", n)
	}
	if n := countAuditAction(t, st, "test.recent"); n != 1 {
		t.Fatalf("保留 30 天后最近审计剩 %d 条，期望 1 条", n)
	}
}

func countAuditAction(t *testing.T, st *store.Store, action string) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM audit_logs WHERE action = ?`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
