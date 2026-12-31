package sqliteindex

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// MetaTable identifies a validated SQLite key-value metadata table name.
type MetaTable string

const (
	MetaTableDocIndex  MetaTable = "index_meta"
	MetaTableCodeIndex MetaTable = "code_index_meta"
)

// RowQuerier is the minimal read interface for ReadMeta.
type RowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Execer is the minimal write interface for WriteMeta.
type Execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// FileURI builds an escaped SQLite file: URI for dbPath with rawQuery pragmas.
func FileURI(dbPath, rawQuery string) string {
	return (&url.URL{
		Scheme:   "file",
		OmitHost: true,
		Path:     filepath.ToSlash(dbPath),
		RawQuery: rawQuery,
	}).String()
}

// OpenWriterReader opens a single-writer / 4-reader WAL SQLite pool at dbPath
// with 0600 file permissions, URI-escaped path, and immediate write transactions.
func OpenWriterReader(ctx context.Context, dbPath, label string) (*sql.DB, *sql.DB, error) {
	if f, err := os.OpenFile(dbPath, os.O_RDWR|os.O_CREATE, 0o600); err == nil {
		_ = f.Close()
		_ = os.Chmod(dbPath, 0o600)
	}
	basePragmas := "_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=secure_delete(1)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-32000)&_pragma=busy_timeout(5000)"
	writerDSN := FileURI(dbPath, basePragmas+"&_txlock=immediate")
	readerDSN := FileURI(dbPath, basePragmas)
	writer, err := sql.Open("sqlite", writerDSN)
	if err != nil {
		return nil, nil, fmt.Errorf("open %s writer: %w", label, err)
	}
	writer.SetMaxOpenConns(1)
	if err := writer.PingContext(ctx); err != nil {
		_ = writer.Close()
		return nil, nil, fmt.Errorf("ping %s writer: %w", label, err)
	}
	reader, err := sql.Open("sqlite", readerDSN)
	if err != nil {
		_ = writer.Close()
		return nil, nil, fmt.Errorf("open %s reader: %w", label, err)
	}
	reader.SetMaxOpenConns(4)
	if err := reader.PingContext(ctx); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return nil, nil, fmt.Errorf("ping %s reader: %w", label, err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Chmod(dbPath+suffix, 0o600)
	}
	return writer, reader, nil
}

// RemoveFiles removes the SQLite database file and its WAL/SHM sidecars.
func RemoveFiles(dbPath string) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(dbPath + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// DiskBytes returns the combined byte size of the SQLite database and its WAL/SHM sidecars.
func DiskBytes(dbPath string) uint64 {
	var total uint64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if info, err := os.Stat(dbPath + suffix); err == nil {
			total += uint64(info.Size())
		}
	}
	return total
}

// QuickCheck runs SQLite PRAGMA quick_check and returns an error unless the database reports "ok".
func QuickCheck(ctx context.Context, db *sql.DB) error {
	var check string
	if err := db.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&check); err != nil {
		return err
	}
	if check != "ok" {
		return fmt.Errorf("sqlite quick_check failed: %s", check)
	}
	return nil
}

// ReadMeta reads a metadata value from a validated index metadata table.
func ReadMeta(ctx context.Context, q RowQuerier, table MetaTable, key string) string {
	var querySQL string
	switch table {
	case MetaTableDocIndex:
		querySQL = `SELECT value FROM index_meta WHERE key = ?`
	case MetaTableCodeIndex:
		querySQL = `SELECT value FROM code_index_meta WHERE key = ?`
	default:
		return ""
	}
	var v string
	if err := q.QueryRowContext(ctx, querySQL, key).Scan(&v); err != nil {
		return ""
	}
	return v
}

// WriteMeta upserts a metadata key/value pair into a validated index metadata table.
func WriteMeta(ctx context.Context, execer Execer, table MetaTable, key, value string) error {
	var querySQL string
	switch table {
	case MetaTableDocIndex:
		querySQL = `INSERT INTO index_meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`
	case MetaTableCodeIndex:
		querySQL = `INSERT INTO code_index_meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`
	default:
		return fmt.Errorf("unknown metadata table %q", table)
	}
	_, err := execer.ExecContext(ctx, querySQL, key, value)
	return err
}
