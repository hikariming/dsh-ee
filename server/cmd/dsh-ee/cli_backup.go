package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/hikariming/dsh-ee/server/internal/backup"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

var backupUsage = cliText{
	zh: `用法：
  dsh-ee backup create --out <备份目录>
  dsh-ee backup restore --in <备份目录> --yes

需要设置 DSH_EE_DSN 和 DSH_EE_DATA_DIR（绝对路径）。备份目录必须不存在或为空；
恢复要求目标数据库为空、目标数据目录为空或不存在，并且使用与备份相同版本的 dsh-ee。
恢复会先跑当前版本的迁移，再清掉迁移种子行并灌入备份行。

create：备份全部业务表（不含 schema_migrations）和 DSH_EE_DATA_DIR。
restore：把备份目录恢复回 DSH_EE_DSN / DSH_EE_DATA_DIR；--yes 用于确认目标会被清空重建。
主密钥：未设置 DSH_EE_SECRET_KEY 时 secret.key 会随数据目录一起备份；设置了环境变量时需单独保管。
备份/恢复期间请停止所有写入进程或留出维护窗口；数据库与数据目录不是同一个原子快照。
退出码：0 成功；1 运行失败；2 用法/配置错误。
`,
	en: `Usage:
  dsh-ee backup create --out <backup-dir>
  dsh-ee backup restore --in <backup-dir> --yes

Set DSH_EE_DSN and DSH_EE_DATA_DIR (an absolute path). The backup directory must not exist or be empty;
restore requires an empty target database, an empty or missing target data directory, and the same dsh-ee
version that created the backup. Restore runs the current migrations first, then clears migration seed rows
and loads the backup rows.

create: backs up all business tables (except schema_migrations) and DSH_EE_DATA_DIR.
restore: restores the backup into DSH_EE_DSN / DSH_EE_DATA_DIR; --yes confirms the targets will be rebuilt.
Master key: unless DSH_EE_SECRET_KEY is set, secret.key is backed up with the data directory; when the env var
is used, keep it separately. Stop writers or use a maintenance window; the database and data directory are not
one atomic snapshot.
Exit codes: 0 success; 1 runtime failure; 2 usage/config error.
`,
}

func cliBackup(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, backupUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, backupUsage)
		return 0
	case "create":
		return cliBackupCreate(args[1:], stdout, stderr)
	case "restore":
		return cliBackupRestore(args[1:], stdout, stderr)
	}
	fmt.Fprintf(stderr, tr("不认识的命令 dsh-ee backup %s\n\n%s", "unknown command dsh-ee backup %s\n\n%s"), args[0], backupUsage)
	return 2
}

func backupEnv(stderr io.Writer) (dsn, dataDir string, ok bool) {
	dsn = os.Getenv("DSH_EE_DSN")
	dataDir = os.Getenv("DSH_EE_DATA_DIR")
	if dsn == "" {
		fmt.Fprintln(stderr, tr("缺少 DSH_EE_DSN", "DSH_EE_DSN is not set"))
		return "", "", false
	}
	if dataDir == "" {
		fmt.Fprintln(stderr, tr("缺少 DSH_EE_DATA_DIR", "DSH_EE_DATA_DIR is not set"))
		return "", "", false
	}
	if !filepath.IsAbs(dataDir) {
		fmt.Fprintf(stderr, tr(
			"DSH_EE_DATA_DIR 必须是绝对路径（当前 %q）；请写全路径后再执行\n",
			"DSH_EE_DATA_DIR must be an absolute path (got %q); use the full path and retry\n"), dataDir)
		return "", "", false
	}
	return dsn, dataDir, true
}

func cliBackupCreate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup create", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	out := fs.String("out", "", "backup directory")
	if err := fs.Parse(args); err == flag.ErrHelp {
		fmt.Fprint(stdout, backupUsage)
		return 0
	} else if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *out == "" || fs.NArg() != 0 {
		fmt.Fprintln(stderr, backupUsage)
		return 2
	}
	dsn, dataDir, ok := backupEnv(stderr)
	if !ok {
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	st, err := store.OpenExisting(ctx, dsn)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	manifest, err := backup.Create(ctx, st, dataDir, *out, version)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var rows int64
	for _, t := range manifest.Tables {
		rows += t.Rows
	}
	abs, _ := filepath.Abs(*out)
	fmt.Fprintf(stdout, tr("备份完成：%d 张表、%d 行；数据目录 %d 个文件、%d 字节。\n",
		"Backup finished: %d tables, %d rows; data dir: %d files, %d bytes.\n"),
		len(manifest.Tables), rows, manifest.DataDir.Files, manifest.DataDir.Bytes)
	fmt.Fprintf(stdout, tr("写入：%s\n", "Written to: %s\n"), abs)
	if manifest.SecretKeyInData {
		if os.Getenv("DSH_EE_SECRET_KEY") != "" {
			fmt.Fprintln(stdout, tr(
				"注意：备份包含数据目录里的 secret.key，但当前设置了 DSH_EE_SECRET_KEY；请确认恢复时使用同一把主密钥。",
				"Note: the backup contains data/secret.key, but DSH_EE_SECRET_KEY is set; make sure restore uses the same master key."))
		} else {
			fmt.Fprintln(stdout, tr(
				"备份包含主密钥文件 secret.key，请与数据库备份分开妥善保管。",
				"The backup contains the master key file secret.key; store it securely and separately from the database backup."))
		}
	} else if os.Getenv("DSH_EE_SECRET_KEY") != "" {
		fmt.Fprintln(stdout, tr(
			"主密钥来自 DSH_EE_SECRET_KEY 环境变量，不在备份目录中；请单独备份这个环境变量。",
			"The master key comes from the DSH_EE_SECRET_KEY env var and is not in the backup; back up that env var separately."))
	}
	return 0
}

func cliBackupRestore(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup restore", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	in := fs.String("in", "", "backup directory")
	yes := fs.Bool("yes", false, "confirm restore")
	if err := fs.Parse(args); err == flag.ErrHelp {
		fmt.Fprint(stdout, backupUsage)
		return 0
	} else if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *in == "" || fs.NArg() != 0 {
		fmt.Fprintln(stderr, backupUsage)
		return 2
	}
	if !*yes {
		fmt.Fprintln(stderr, tr(
			"恢复会清空并重建目标数据库和目标数据目录；确认加 --yes 再执行。",
			"restore will rebuild the target database and data directory; rerun with --yes to confirm."))
		return 2
	}
	dsn, dataDir, ok := backupEnv(stderr)
	if !ok {
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	manifest, err := backup.Restore(ctx, st, dataDir, *in)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var rows int64
	for _, t := range manifest.Tables {
		rows += t.Rows
	}
	fmt.Fprintf(stdout, tr("恢复完成：%d 张表、%d 行；数据目录 %d 个文件、%d 字节。\n",
		"Restore finished: %d tables, %d rows; data dir: %d files, %d bytes.\n"),
		len(manifest.Tables), rows, manifest.DataDir.Files, manifest.DataDir.Bytes)
	if manifest.SecretKeyInData && os.Getenv("DSH_EE_SECRET_KEY") != "" {
		fmt.Fprintln(stdout, tr(
			"注意：备份包含 secret.key，同时环境变量 DSH_EE_SECRET_KEY 已设置；请确认两者是同一把主密钥。",
			"Note: the backup contains secret.key and DSH_EE_SECRET_KEY is also set; make sure they are the same master key."))
	}
	return 0
}
