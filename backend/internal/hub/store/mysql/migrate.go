package mysql

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

//go:embed db/migrations/*.sql
var migrations embed.FS

// mysqlSessionLocker serializes concurrent goose migrations across Hub replicas
// using MySQL/TiDB session-scoped GET_LOCK / RELEASE_LOCK on goose's pinned
// connection.
//
// Computing the lock name as a SQL expression inside GET_LOCK (such as calling
// CONCAT and SHA1 on DATABASE()) is impossible here: TiDB v8.1's planner
// evaluates the expression twice during prepared-statement execution,
// acquiring the reentrant advisory lock with count 2 while a single
// RELEASE_LOCK decrements it to 1 and leaks the lock on the pooled connection.
// Binding a precomputed string parameter avoids that re-evaluation on TiDB and
// works identically on MySQL. Each GET_LOCK call uses a 1-second timeout
// because TiDB requires a timeout in [1, 3600] seconds.
type mysqlSessionLocker struct {
	lockName          string
	attemptTimeoutSec int
	maxAttempts       int
}

var _ lock.SessionLocker = (*mysqlSessionLocker)(nil)

const (
	mysqlGetLockQuery     = `SELECT GET_LOCK(?, ?)`
	mysqlReleaseLockQuery = `SELECT RELEASE_LOCK(?)`
)

// mysqlMigrationLockName hashes dbName into a fixed 48-character advisory lock
// name (within MySQL and TiDB's 64-character limit) so parallel schemas on one
// server do not contend with each other.
func mysqlMigrationLockName(dbName string) string {
	sum := sha256.Sum256([]byte(dbName))
	return "lmx_mig:" + hex.EncodeToString(sum[:20])
}

func newMySQLSessionLocker(lockName string) *mysqlSessionLocker {
	return &mysqlSessionLocker{
		lockName:          lockName,
		attemptTimeoutSec: 1,
		maxAttempts:       300,
	}
}

func (l *mysqlSessionLocker) resolvedLockName() string {
	if l.lockName != "" {
		return l.lockName
	}
	return mysqlMigrationLockName("")
}

func (l *mysqlSessionLocker) SessionLock(ctx context.Context, conn *sql.Conn) error {
	timeoutSec := l.attemptTimeoutSec
	if timeoutSec < 1 {
		timeoutSec = 1
	}
	attempts := l.maxAttempts
	if attempts < 1 {
		attempts = 1
	}
	lockName := l.resolvedLockName()
	for range attempts {
		if err := ctx.Err(); err != nil {
			return err
		}
		var acquired sql.NullInt64
		if err := conn.QueryRowContext(ctx, mysqlGetLockQuery, lockName, timeoutSec).Scan(&acquired); err != nil {
			return fmt.Errorf("acquire mysql migration lock: %w", err)
		}
		if !acquired.Valid {
			return errors.New("acquire mysql migration lock: GET_LOCK returned NULL")
		}
		if acquired.Int64 == 1 {
			return nil
		}
	}
	return fmt.Errorf("acquire mysql migration lock: timed out after %d attempts", attempts)
}

const mysqlUnlockMaxAttempts = 5

func (l *mysqlSessionLocker) SessionUnlock(ctx context.Context, conn *sql.Conn) error {
	lockName := l.resolvedLockName()
	var lastErr error
	for range mysqlUnlockMaxAttempts {
		var released sql.NullInt64
		err := conn.QueryRowContext(ctx, mysqlReleaseLockQuery, lockName).Scan(&released)
		if err == nil {
			if !released.Valid || released.Int64 != 1 {
				return fmt.Errorf("release mysql migration lock: lock was not held by this session (result=%v, valid=%v)", released.Int64, released.Valid)
			}
			return nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	// Discard the underlying connection from *sql.DB instead of returning a
	// session that may still hold GET_LOCK to the pool; closing the TCP session
	// forces MySQL/TiDB to release the advisory lock immediately.
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	return fmt.Errorf("release mysql migration lock: %w", lastErr)
}

func newMigrator(sqlDB *sql.DB, dbName string) (store.Migrator, error) {
	sub, _ := fs.Sub(migrations, "db/migrations")
	return sqlutil.NewGooseMigrator(
		goose.DialectMySQL,
		sqlDB,
		sub,
		goose.WithSessionLocker(newMySQLSessionLocker(mysqlMigrationLockName(dbName))),
	)
}
