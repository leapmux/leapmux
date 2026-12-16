package mysql

import (
	"context"
	"database/sql"
	"embed"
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
// The lock key hashes DATABASE() with SHA1 prefixed by "lmx_mig:" (48 chars,
// within MySQL's 64-character lock-name limit) so parallel schemas on one
// MySQL server never contend with each other. Each GET_LOCK call uses a
// 1-second timeout because TiDB requires a timeout in [1, 3600] seconds.
type mysqlSessionLocker struct {
	attemptTimeoutSec int
	maxAttempts       int
}

var _ lock.SessionLocker = (*mysqlSessionLocker)(nil)

const (
	mysqlGetLockQuery     = `SELECT GET_LOCK(CONCAT('lmx_mig:', SHA1(COALESCE(DATABASE(), ''))), ?)`
	mysqlReleaseLockQuery = `SELECT RELEASE_LOCK(CONCAT('lmx_mig:', SHA1(COALESCE(DATABASE(), ''))))`
)

func newMySQLSessionLocker() *mysqlSessionLocker {
	return &mysqlSessionLocker{
		attemptTimeoutSec: 1,
		maxAttempts:       300,
	}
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
	for range attempts {
		if err := ctx.Err(); err != nil {
			return err
		}
		var acquired sql.NullInt64
		if err := conn.QueryRowContext(ctx, mysqlGetLockQuery, timeoutSec).Scan(&acquired); err != nil {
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

func (l *mysqlSessionLocker) SessionUnlock(ctx context.Context, conn *sql.Conn) error {
	var released sql.NullInt64
	if err := conn.QueryRowContext(ctx, mysqlReleaseLockQuery).Scan(&released); err != nil {
		return fmt.Errorf("release mysql migration lock: %w", err)
	}
	if !released.Valid || released.Int64 != 1 {
		return fmt.Errorf("release mysql migration lock: lock was not held by this session (result=%v, valid=%v)", released.Int64, released.Valid)
	}
	return nil
}

func newMigrator(sqlDB *sql.DB) (store.Migrator, error) {
	sub, _ := fs.Sub(migrations, "db/migrations")
	return sqlutil.NewGooseMigrator(
		goose.DialectMySQL,
		sqlDB,
		sub,
		goose.WithSessionLocker(newMySQLSessionLocker()),
	)
}
