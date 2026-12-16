package backup_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/hikariming/dsh-ee/server/internal/api"
	"github.com/hikariming/dsh-ee/server/internal/backup"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

var testDBSeq atomic.Int64

func testDBName() string {
	return fmt.Sprintf("dsh_ee_backup_%d_%d", time.Now().UnixNano(), testDBSeq.Add(1))
}

func openBackupTestStore(t *testing.T, name string) *store.Store {
	t.Helper()
	base := os.Getenv("DSH_EE_TEST_DSN")
	if base == "" {
		t.Skip("未设置 DSH_EE_TEST_DSN")
	}
	d, err := mysql.ParseDSN(base)
	if err != nil {
		t.Fatalf("parse DSH_EE_TEST_DSN: %v", err)
	}
	d.DBName = name
	st, err := store.Open(context.Background(), d.FormatDSN())
	if err != nil {
		t.Fatalf("open store %s: %v", name, err)
	}
	t.Cleanup(func() {
		_ = st.Close()
		dropTestDB(base, name)
	})
	return st
}

func dropTestDB(base, name string) {
	d, err := mysql.ParseDSN(base)
	if err != nil {
		return
	}
	d.DBName = ""
	admin, err := sql.Open("mysql", d.FormatDSN())
	if err != nil {
		return
	}
	defer admin.Close()
	_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + strings.ReplaceAll(name, "`", "``") + "`")
}

func countRows(t *testing.T, st *store.Store, table string) int64 {
	t.Helper()
	var n int64
	q := "SELECT COUNT(*) FROM `" + strings.ReplaceAll(table, "`", "``") + "`"
	if err := st.DB().QueryRow(q).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// 数据库（含二进制、JSON、NULL、时间）与数据目录能完整进出备份目录；
// 恢复会清掉迁移种子行、重建备份行，并拒绝非空目标。
func TestCreateAndRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	source := openBackupTestStore(t, testDBName())
	if err := source.Migrate(ctx); err != nil {
		t.Fatalf("migrate source: %v", err)
	}
	if _, err := api.Bootstrap(ctx, source, "admin", "admin-password-123"); err != nil {
		t.Fatalf("bootstrap source: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	settingsValue := "第一行\n第二行 \"quoted\" \\ 反斜杠"
	if _, err := source.DB().ExecContext(ctx,
		"INSERT INTO settings (name, value, updated_by, updated_at) VALUES (?, ?, NULL, ?)",
		"backup.test", settingsValue, now); err != nil {
		t.Fatalf("insert settings: %v", err)
	}
	secret := []byte{0, 1, 2, 3, 254, 255, 0, 9}
	if _, err := source.DB().ExecContext(ctx,
		"INSERT INTO user_credentials (user_id, asset_id, secret_enc, hint, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)",
		1, 999, secret, "test", now, now); err != nil {
		t.Fatalf("insert user_credentials: %v", err)
	}
	jsonValue := `{"msg":"你好","n":1}`
	if _, err := source.DB().ExecContext(ctx,
		"INSERT INTO app_rows (asset_id, tbl, owner_id, data, created_at, updated_at, updated_by, deleted_at) VALUES (?, ?, ?, ?, ?, ?, ?, NULL)",
		999, "backup_test", 1, []byte(jsonValue), now, now, 1); err != nil {
		t.Fatalf("insert app_rows: %v", err)
	}

	dataDir := filepath.Join(t.TempDir(), "source-data")
	for _, dir := range []string{"", "blobs", "empty"} {
		if err := os.MkdirAll(filepath.Join(dataDir, dir), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dataDir, "blobs", "a.bin"), []byte{0, 1, 2, 253, 254, 255}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "brand.txt"), []byte("品牌\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "secret.key"), []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(t.TempDir(), "backup")
	manifest, err := backup.Create(ctx, source, dataDir, outDir, "test-version")
	if err != nil {
		t.Fatalf("backup create: %v", err)
	}
	if manifest.Format != backup.FormatVersion || manifest.SchemaVersion == "" || manifest.ToolVersion != "test-version" {
		t.Fatalf("manifest 元数据不对：%+v", manifest)
	}
	if !manifest.SecretKeyInData || !manifest.DataDir.Included || manifest.DataDir.Files != 3 {
		t.Fatalf("manifest 数据目录信息不对：%+v", manifest.DataDir)
	}
	if len(manifest.Tables) == 0 {
		t.Fatal("manifest 没有表")
	}
	for _, table := range manifest.Tables {
		if table.Name == "schema_migrations" {
			t.Fatal("schema_migrations 不应进入数据备份")
		}
	}
	if _, err := os.Stat(filepath.Join(outDir, "manifest.json")); err != nil {
		t.Fatalf("manifest.json 不存在: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "database.jsonl.gz")); err != nil {
		t.Fatalf("database.jsonl.gz 不存在: %v", err)
	}
	if _, err := backup.Create(ctx, source, dataDir, outDir, "test-version"); err == nil {
		t.Fatal("非空备份目录应被拒绝")
	}

	target := openBackupTestStore(t, testDBName())
	targetDataDir := filepath.Join(t.TempDir(), "restored-data")
	restored, err := backup.Restore(ctx, target, targetDataDir, outDir)
	if err != nil {
		t.Fatalf("backup restore: %v", err)
	}
	if restored.SchemaVersion != manifest.SchemaVersion || len(restored.Tables) != len(manifest.Tables) {
		t.Fatalf("恢复后的 manifest 不一致：%+v", restored)
	}

	var gotSettings string
	if err := target.DB().QueryRowContext(ctx, "SELECT value FROM settings WHERE name = ?", "backup.test").Scan(&gotSettings); err != nil {
		t.Fatalf("读取恢复后的 settings: %v", err)
	}
	if gotSettings != settingsValue {
		t.Fatalf("settings 值不一致：%q", gotSettings)
	}
	var gotSecret []byte
	if err := target.DB().QueryRowContext(ctx, "SELECT secret_enc FROM user_credentials WHERE user_id = 1 AND asset_id = 999").Scan(&gotSecret); err != nil {
		t.Fatalf("读取恢复后的 user_credentials: %v", err)
	}
	if string(gotSecret) != string(secret) {
		t.Fatalf("二进制值不一致：%v", gotSecret)
	}
	var gotJSON []byte
	if err := target.DB().QueryRowContext(ctx, "SELECT data FROM app_rows WHERE asset_id = 999 AND tbl = 'backup_test'").Scan(&gotJSON); err != nil {
		t.Fatalf("读取恢复后的 app_rows: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(gotJSON, &got); err != nil {
		t.Fatalf("解析恢复后的 JSON: %v (%s)", err, gotJSON)
	}
	if got["msg"] != "你好" || got["n"] != float64(1) {
		t.Fatalf("JSON 内容不一致：%v", got)
	}
	for _, table := range manifest.Tables {
		if got, want := countRows(t, target, table.Name), countRows(t, source, table.Name); got != want {
			t.Fatalf("表 %s 行数不一致：源 %d，恢复后 %d", table.Name, want, got)
		}
	}
	for _, rel := range []string{"blobs/a.bin", "brand.txt", "secret.key"} {
		got, err := os.ReadFile(filepath.Join(targetDataDir, rel))
		if err != nil {
			t.Fatalf("恢复后的文件 %s 不存在: %v", rel, err)
		}
		want, err := os.ReadFile(filepath.Join(dataDir, rel))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Fatalf("恢复后的文件 %s 内容不一致", rel)
		}
	}
	if info, err := os.Stat(filepath.Join(targetDataDir, "secret.key")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("secret.key 权限没有保留：%v %v", info, err)
	}

	if _, err := backup.Restore(ctx, target, targetDataDir, outDir); err == nil || !strings.Contains(err.Error(), "数据目录非空") {
		t.Fatalf("非空目标数据目录应被拒绝：%v", err)
	}
	if _, err := backup.Restore(ctx, target, filepath.Join(t.TempDir(), "other"), outDir); err == nil || !strings.Contains(err.Error(), "空库") {
		t.Fatalf("非空目标数据库应被拒绝：%v", err)
	}
}
