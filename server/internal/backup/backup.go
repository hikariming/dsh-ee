// Package backup 提供 dsh-ee 的数据库 + 数据目录离线备份与恢复。
//
// 备份目录包含 manifest.json、database.jsonl.gz（全部业务表的行快照）和 data/（DSH_EE_DATA_DIR 的副本）。
// 恢复要求目标数据库为空、目标数据目录为空或不存在，并且使用与备份相同的 dsh-ee 版本/迁移版本；
// 恢复时先用当前二进制迁移出 schema，再清掉迁移种子行并灌入备份行。
package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/config"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

const (
	// FormatVersion 是备份目录格式版本；不兼容的改动要递增。
	FormatVersion = 1

	manifestFileName = "manifest.json"
	databaseFileName = "database.jsonl.gz"
	dataDirName      = "data"
)

type Manifest struct {
	Format          int            `json:"format"`
	CreatedAt       time.Time      `json:"created_at"`
	ToolVersion     string         `json:"tool_version,omitempty"`
	SchemaVersion   string         `json:"schema_version"`
	Tables          []TableSummary `json:"tables"`
	DataDir         DataDirSummary `json:"data_dir"`
	SecretKeyInData bool           `json:"secret_key_in_data"`
}

type TableSummary struct {
	Name string `json:"name"`
	Rows int64  `json:"rows"`
}

type DataDirSummary struct {
	Included bool  `json:"included"`
	Files    int64 `json:"files"`
	Bytes    int64 `json:"bytes"`
}

// Create 生成一个自包含的备份目录。outDir 必须不存在或为空；失败时会清掉本次创建的临时目录。
func Create(ctx context.Context, st *store.Store, dataDir, outDir, toolVersion string) (*Manifest, error) {
	if st == nil {
		return nil, errors.New("没有数据库连接")
	}
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(outDir) == "" {
		return nil, errors.New("数据目录和备份目录不能为空")
	}
	dataAbs, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("解析数据目录: %w", err)
	}
	outAbs, err := filepath.Abs(outDir)
	if err != nil {
		return nil, fmt.Errorf("解析备份目录: %w", err)
	}
	if pathsOverlap(dataAbs, outAbs) {
		return nil, errors.New("备份目录不能和数据目录互相包含")
	}
	state, err := st.MigrationStatus(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取数据库迁移状态: %w", err)
	}
	if len(state.Pending) > 0 || len(state.Ahead) > 0 {
		return nil, fmt.Errorf("数据库迁移状态不是当前二进制的最新版本（待应用 %d 个、超前 %d 个）：请先启动或升级到一致版本再备份", len(state.Pending), len(state.Ahead))
	}
	if info, err := os.Stat(dataAbs); err != nil {
		return nil, fmt.Errorf("数据目录不可用: %w", err)
	} else if !info.IsDir() {
		return nil, fmt.Errorf("数据目录不是目录: %s", dataAbs)
	}
	if err := ensureOutputAvailable(outAbs); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(outAbs), 0o755); err != nil {
		return nil, fmt.Errorf("创建备份父目录: %w", err)
	}
	tmp, err := os.MkdirTemp(filepath.Dir(outAbs), ".dsh-ee-backup-*")
	if err != nil {
		return nil, fmt.Errorf("创建临时备份目录: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(tmp)
	}()

	manifest := &Manifest{
		Format:        FormatVersion,
		CreatedAt:     time.Now().UTC(),
		ToolVersion:   toolVersion,
		SchemaVersion: state.Latest,
	}
	if err := writeDatabaseFile(ctx, st.DB(), filepath.Join(tmp, databaseFileName), &manifest.Tables); err != nil {
		return nil, fmt.Errorf("导出数据库: %w", err)
	}
	files, bytes, err := copyTree(dataAbs, filepath.Join(tmp, dataDirName))
	if err != nil {
		return nil, fmt.Errorf("复制数据目录: %w", err)
	}
	manifest.DataDir = DataDirSummary{Included: true, Files: files, Bytes: bytes}
	_, err = os.Stat(filepath.Join(dataAbs, config.SecretKeyFileName))
	manifest.SecretKeyInData = err == nil
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("编码 manifest: %w", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, manifestFileName), append(raw, '\n'), 0o600); err != nil {
		return nil, fmt.Errorf("写 manifest: %w", err)
	}
	if err := ensureOutputAvailable(outAbs); err != nil {
		return nil, err
	}
	if err := os.Remove(outAbs); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("准备备份目录: %w", err)
	}
	if err := os.Rename(tmp, outAbs); err != nil {
		return nil, fmt.Errorf("落盘备份目录: %w", err)
	}
	return manifest, nil
}

func ensureOutputAvailable(path string) error {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("检查备份目录: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("备份路径已存在且不是目录: %s", path)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return fmt.Errorf("读取备份目录: %w", err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("备份目录非空: %s", path)
	}
	return nil
}

func pathsOverlap(a, b string) bool {
	return a == b || isSubpath(a, b) || isSubpath(b, a)
}

func isSubpath(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// copyTree 递归复制目录并返回文件数和字节数。只接受普通文件和目录；符号链接或特殊文件直接拒绝。
func copyTree(src, dst string) (files, bytes int64, err error) {
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return 0, 0, err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return 0, 0, err
	}
	for _, e := range entries {
		sp := filepath.Join(src, e.Name())
		dp := filepath.Join(dst, e.Name())
		info, err := os.Lstat(sp)
		if err != nil {
			return files, bytes, err
		}
		switch {
		case info.IsDir():
			subFiles, subBytes, err := copyTree(sp, dp)
			files += subFiles
			bytes += subBytes
			if err != nil {
				return files, bytes, err
			}
		case info.Mode().IsRegular():
			n, err := copyFile(sp, dp, info.Mode().Perm())
			if err != nil {
				return files, bytes, err
			}
			files++
			bytes += n
		default:
			return files, bytes, fmt.Errorf("数据目录含不支持的文件类型：%s", sp)
		}
	}
	return files, bytes, nil
}

func copyFile(src, dst string, mode os.FileMode) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return n, copyErr
	}
	return n, closeErr
}
