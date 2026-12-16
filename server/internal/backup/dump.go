package backup

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type dumpRecord struct {
	Type    string   `json:"type"`
	Table   string   `json:"table"`
	Columns []string `json:"columns,omitempty"`
	Values  []any    `json:"values,omitempty"`
}

type binaryValue struct {
	B64 string `json:"b64"`
}

type dumpCell struct {
	null bool
	raw  []byte
}

func (c *dumpCell) Scan(src any) error {
	c.raw = c.raw[:0]
	c.null = src == nil
	switch v := src.(type) {
	case nil:
		return nil
	case []byte:
		c.raw = append(c.raw, v...)
	case string:
		c.raw = append(c.raw, v...)
	case time.Time:
		c.raw = append(c.raw, v.UTC().Format("2006-01-02 15:04:05.000")...)
	case int64:
		c.raw = strconv.AppendInt(c.raw, v, 10)
	case float64:
		c.raw = strconv.AppendFloat(c.raw, v, 'g', -1, 64)
	case bool:
		if v {
			c.raw = append(c.raw, '1')
		} else {
			c.raw = append(c.raw, '0')
		}
	default:
		return fmt.Errorf("不支持的数据库值类型 %T", src)
	}
	return nil
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func listTables(ctx context.Context, q querier) ([]string, error) {
	rows, err := q.QueryContext(ctx,
		"SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE' ORDER BY table_name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

func writableColumns(ctx context.Context, q querier, table string) ([]string, error) {
	rows, err := q.QueryContext(ctx,
		"SELECT column_name, extra FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? ORDER BY ordinal_position",
		table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name, extra string
		if err := rows.Scan(&name, &extra); err != nil {
			return nil, err
		}
		if strings.Contains(strings.ToUpper(extra), "GENERATED") {
			continue
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

func writeDatabaseFile(ctx context.Context, db *sql.DB, path string, tables *[]TableSummary) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	enc := json.NewEncoder(gz)
	enc.SetEscapeHTML(false)
	err = dumpDatabase(ctx, db, enc, tables)
	if closeErr := gz.Close(); err == nil {
		err = closeErr
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func beginSnapshot(ctx context.Context, db *sql.DB) (*sql.Tx, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err == nil {
		return tx, nil
	}
	return db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
}

func dumpDatabase(ctx context.Context, db *sql.DB, enc *json.Encoder, tables *[]TableSummary) error {
	tx, err := beginSnapshot(ctx, db)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	names, err := listTables(ctx, tx)
	if err != nil {
		return err
	}
	for _, name := range names {
		if name == "schema_migrations" {
			continue
		}
		cols, err := writableColumns(ctx, tx, name)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT "+strings.Join(quoteIdents(cols), ", ")+" FROM "+quoteIdent(name))
		if err != nil {
			return err
		}
		types, err := rows.ColumnTypes()
		if err != nil {
			rows.Close()
			return err
		}
		binary := make([]bool, len(cols))
		for i := range binary {
			if i < len(types) {
				binary[i] = isBinaryType(types[i].DatabaseTypeName())
			}
		}
		if err := enc.Encode(dumpRecord{Type: "table", Table: name, Columns: cols}); err != nil {
			rows.Close()
			return err
		}
		cells := make([]dumpCell, len(cols))
		dest := make([]any, len(cols))
		for i := range cells {
			dest[i] = &cells[i]
		}
		var count int64
		for rows.Next() {
			if err := rows.Scan(dest...); err != nil {
				rows.Close()
				return err
			}
			values := make([]any, len(cols))
			for i := range cells {
				switch {
				case cells[i].null:
					values[i] = nil
				case binary[i]:
					values[i] = binaryValue{B64: base64.StdEncoding.EncodeToString(cells[i].raw)}
				default:
					values[i] = string(cells[i].raw)
				}
			}
			if err := enc.Encode(dumpRecord{Type: "row", Table: name, Values: values}); err != nil {
				rows.Close()
				return err
			}
			count++
		}
		rowErr := rows.Err()
		rows.Close()
		if rowErr != nil {
			return rowErr
		}
		*tables = append(*tables, TableSummary{Name: name, Rows: count})
	}
	// 只读事务没有写入；提交/回滚都一样，回滚由 defer 处理。
	return nil
}

func isBinaryType(name string) bool {
	u := strings.ToUpper(name)
	return strings.Contains(u, "BLOB") || strings.Contains(u, "BINARY") || u == "BIT"
}

func quoteIdent(s string) string {
	return "`" + strings.ReplaceAll(s, "`", "``") + "`"
}
