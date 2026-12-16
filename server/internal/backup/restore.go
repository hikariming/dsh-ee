package backup

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// Restore 把备份目录恢复到一个空数据库和一个空/不存在的数据目录。
// 目标库非空、目标数据目录非空、schema 版本不一致或备份格式不对时，在改动数据前拒绝。
func Restore(ctx context.Context, st *store.Store, dataDir, inDir string) (*Manifest, error) {
	if st == nil {
		return nil, errors.New("没有数据库连接")
	}
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(inDir) == "" {
		return nil, errors.New("数据目录和备份目录不能为空")
	}
	inAbs, err := filepath.Abs(inDir)
	if err != nil {
		return nil, fmt.Errorf("解析备份目录: %w", err)
	}
	dataAbs, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("解析数据目录: %w", err)
	}
	if pathsOverlap(inAbs, dataAbs) {
		return nil, errors.New("数据目录不能和备份目录互相包含")
	}
	manifest, err := readManifest(inAbs)
	if err != nil {
		return nil, err
	}
	if err := ensureTargetDataDirEmpty(dataAbs); err != nil {
		return nil, err
	}
	if manifest.DataDir.Included {
		srcData := filepath.Join(inAbs, dataDirName)
		info, err := os.Lstat(srcData)
		if err != nil {
			return nil, fmt.Errorf("备份数据目录不可用: %w", err)
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("备份数据目录不是普通目录: %s", srcData)
		}
		files, bytes, err := countTree(srcData)
		if err != nil {
			return nil, fmt.Errorf("扫描备份数据目录: %w", err)
		}
		if files != manifest.DataDir.Files || bytes != manifest.DataDir.Bytes {
			return nil, fmt.Errorf("备份数据目录与 manifest 不一致（文件 %d/%d，字节 %d/%d）", files, manifest.DataDir.Files, bytes, manifest.DataDir.Bytes)
		}
	}
	db := st.DB()
	if n, err := countTables(ctx, db); err != nil {
		return nil, fmt.Errorf("检查目标数据库: %w", err)
	} else if n != 0 {
		return nil, fmt.Errorf("目标数据库不是空库（已有 %d 张表）：请先换一个空库或手工清空后再恢复", n)
	}
	if err := st.Migrate(ctx); err != nil {
		return nil, fmt.Errorf("迁移目标数据库: %w", err)
	}
	state, err := st.MigrationStatus(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取目标数据库迁移状态: %w", err)
	}
	if state.Latest != manifest.SchemaVersion {
		return nil, fmt.Errorf("备份 schema 版本 %q 与当前二进制 %q 不一致：请使用与备份相同版本的 dsh-ee 恢复", manifest.SchemaVersion, state.Latest)
	}

	targetTables, err := listTables(ctx, db)
	if err != nil {
		return nil, err
	}
	targetTables = withoutSchemaMigrations(targetTables)
	if err := compareTableSets(targetTables, manifest.Tables); err != nil {
		return nil, err
	}
	targetColumns, err := loadTableColumns(ctx, db)
	if err != nil {
		return nil, err
	}
	if err := clearTables(ctx, db, targetTables); err != nil {
		return nil, err
	}
	if err := restoreDatabase(ctx, db, filepath.Join(inAbs, databaseFileName), manifest, targetTables, targetColumns); err != nil {
		return nil, fmt.Errorf("恢复数据库: %w", err)
	}
	if manifest.DataDir.Included {
		files, bytes, err := copyTree(filepath.Join(inAbs, dataDirName), dataAbs)
		if err != nil {
			return nil, fmt.Errorf("恢复数据目录: %w", err)
		}
		if files != manifest.DataDir.Files || bytes != manifest.DataDir.Bytes {
			return nil, fmt.Errorf("恢复数据目录后计数不一致（文件 %d/%d，字节 %d/%d）", files, manifest.DataDir.Files, bytes, manifest.DataDir.Bytes)
		}
	}
	return manifest, nil
}

func withoutSchemaMigrations(tables []string) []string {
	out := make([]string, 0, len(tables))
	for _, t := range tables {
		if t != "schema_migrations" {
			out = append(out, t)
		}
	}
	return out
}

func readManifest(inAbs string) (*Manifest, error) {
	raw, err := os.ReadFile(filepath.Join(inAbs, manifestFileName))
	if err != nil {
		return nil, fmt.Errorf("读取 manifest: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("解析 manifest: %w", err)
	}
	if m.Format != FormatVersion {
		return nil, fmt.Errorf("不支持的备份格式 %d（当前支持 %d）", m.Format, FormatVersion)
	}
	if strings.TrimSpace(m.SchemaVersion) == "" {
		return nil, errors.New("manifest 缺少 schema_version")
	}
	seen := map[string]bool{}
	for _, t := range m.Tables {
		if t.Name == "" || t.Name == "schema_migrations" {
			return nil, fmt.Errorf("manifest 里有非法表名 %q", t.Name)
		}
		if seen[t.Name] {
			return nil, fmt.Errorf("manifest 里表 %q 重复", t.Name)
		}
		seen[t.Name] = true
	}
	if m.DataDir.Included {
		if _, err := os.Stat(filepath.Join(inAbs, dataDirName)); err != nil {
			return nil, fmt.Errorf("备份缺少 data 目录: %w", err)
		}
	}
	return &m, nil
}

func ensureTargetDataDirEmpty(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("检查数据目录: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("数据目录不是普通目录，拒绝恢复: %s", path)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return fmt.Errorf("读取数据目录: %w", err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("目标数据目录非空，拒绝覆盖: %s", path)
	}
	return nil
}

func countTables(ctx context.Context, db *sql.DB) (int, error) {
	var n int
	err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE()").Scan(&n)
	return n, err
}

func compareTableSets(target []string, expected []TableSummary) error {
	got := append([]string(nil), target...)
	want := make([]string, 0, len(expected))
	for _, t := range expected {
		want = append(want, t.Name)
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		return fmt.Errorf("备份里的表与目标 schema 不一致（目标 %d 张、备份 %d 张）", len(got), len(want))
	}
	return nil
}

func loadTableColumns(ctx context.Context, db *sql.DB) (map[string][]string, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT table_name, column_name, extra FROM information_schema.columns WHERE table_schema = DATABASE() ORDER BY table_name, ordinal_position")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var table, column, extra string
		if err := rows.Scan(&table, &column, &extra); err != nil {
			return nil, err
		}
		if strings.Contains(strings.ToUpper(extra), "GENERATED") {
			continue
		}
		out[table] = append(out[table], column)
	}
	return out, rows.Err()
}

func clearTables(ctx context.Context, db *sql.DB, tables []string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, name := range tables {
		if name == "schema_migrations" {
			continue
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+quoteIdent(name)); err != nil {
			return fmt.Errorf("清空表 %s: %w", name, err)
		}
	}
	return tx.Commit()
}

func restoreDatabase(ctx context.Context, db *sql.DB, path string, manifest *Manifest, targetTables []string, targetColumns map[string][]string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	dec := json.NewDecoder(gz)

	expectedRows := map[string]int64{}
	for _, t := range manifest.Tables {
		expectedRows[t.Name] = t.Rows
	}
	targetSet := make(map[string]bool, len(targetTables))
	for _, name := range targetTables {
		targetSet[name] = true
	}
	var (
		tx         *sql.Tx
		stmt       *sql.Stmt
		current    string
		inserted   int64
		seenTables = map[string]bool{}
	)
	finish := func() error {
		if current == "" {
			return nil
		}
		if want, ok := expectedRows[current]; !ok || inserted != want {
			if tx != nil {
				_ = tx.Rollback()
				tx = nil
			}
			if stmt != nil {
				stmt.Close()
				stmt = nil
			}
			return fmt.Errorf("表 %s 的行数不一致（备份 %d，实际 %d）", current, want, inserted)
		}
		if stmt != nil {
			stmt.Close()
			stmt = nil
		}
		if tx != nil {
			if err := tx.Commit(); err != nil {
				tx = nil
				return err
			}
			tx = nil
		}
		current, inserted = "", 0
		return nil
	}
	fail := func() {
		if tx != nil {
			_ = tx.Rollback()
			tx = nil
		}
		if stmt != nil {
			stmt.Close()
			stmt = nil
		}
	}
	for {
		var rec dumpRecord
		err := dec.Decode(&rec)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			fail()
			return err
		}
		switch rec.Type {
		case "table":
			if err := finish(); err != nil {
				fail()
				return err
			}
			if rec.Table == "" || rec.Table == "schema_migrations" {
				fail()
				return fmt.Errorf("备份里有非法表名 %q", rec.Table)
			}
			if !targetSet[rec.Table] {
				fail()
				return fmt.Errorf("备份里的表 %s 不在目标 schema 中", rec.Table)
			}
			if seenTables[rec.Table] {
				fail()
				return fmt.Errorf("备份里的表 %s 重复出现", rec.Table)
			}
			if err := columnsMatch(targetColumns[rec.Table], rec.Columns); err != nil {
				fail()
				return fmt.Errorf("表 %s：%w", rec.Table, err)
			}
			seenTables[rec.Table] = true
			tx, err = db.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			query := "INSERT INTO " + quoteIdent(rec.Table) + " (" +
				strings.Join(quoteIdents(rec.Columns), ", ") + ") VALUES (" +
				strings.TrimSuffix(strings.Repeat("?, ", len(rec.Columns)), ", ") + ")"
			stmt, err = tx.PrepareContext(ctx, query)
			if err != nil {
				fail()
				return err
			}
			current, inserted = rec.Table, 0
		case "row":
			if current == "" || rec.Table != current {
				fail()
				return fmt.Errorf("备份行不属于当前表 %q", rec.Table)
			}
			args, err := rowArgs(rec.Values)
			if err != nil {
				fail()
				return fmt.Errorf("表 %s 的行值: %w", current, err)
			}
			if len(args) != len(targetColumns[current]) {
				fail()
				return fmt.Errorf("表 %s 的列数不一致", current)
			}
			if _, err := stmt.ExecContext(ctx, args...); err != nil {
				fail()
				return fmt.Errorf("表 %s 插入行: %w", current, err)
			}
			inserted++
		default:
			fail()
			return fmt.Errorf("备份里有未知记录类型 %q", rec.Type)
		}
	}
	if err := finish(); err != nil {
		fail()
		return err
	}
	for name := range expectedRows {
		if !seenTables[name] {
			return fmt.Errorf("备份缺少表 %s", name)
		}
	}
	return nil
}

func columnsMatch(actual, dumped []string) error {
	if len(actual) != len(dumped) {
		return fmt.Errorf("列数不一致（目标 %d，备份 %d）", len(actual), len(dumped))
	}
	got := append([]string(nil), actual...)
	want := append([]string(nil), dumped...)
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		return errors.New("列集合不一致")
	}
	return nil
}

func quoteIdents(names []string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = quoteIdent(name)
	}
	return out
}

func rowArgs(values []any) ([]any, error) {
	out := make([]any, len(values))
	for i, v := range values {
		switch x := v.(type) {
		case nil:
			out[i] = nil
		case string:
			out[i] = x
		case map[string]any:
			b64, ok := x["b64"].(string)
			if !ok || len(x) != 1 {
				return nil, fmt.Errorf("无法识别的二进制值")
			}
			raw, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				return nil, fmt.Errorf("二进制值编码错误: %w", err)
			}
			out[i] = raw
		default:
			return nil, fmt.Errorf("无法识别的值类型 %T", v)
		}
	}
	return out, nil
}

func countTree(root string) (files, bytes int64, err error) {
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case info.IsDir():
		case info.Mode().IsRegular():
			files++
			bytes += info.Size()
		default:
			return fmt.Errorf("备份数据目录含不支持的文件类型：%s", path)
		}
		return nil
	})
	return files, bytes, err
}
