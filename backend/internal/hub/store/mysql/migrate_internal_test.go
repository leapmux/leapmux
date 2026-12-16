package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubLockScript struct {
	queries []string
	results []any // int64, nil (NULL), or error
	pos     int
}

type stubLockConnector struct{ script *stubLockScript }

func (c stubLockConnector) Connect(context.Context) (driver.Conn, error) {
	return &stubLockConn{script: c.script}, nil
}
func (c stubLockConnector) Driver() driver.Driver { return stubLockDriver(c) }

type stubLockDriver struct{ script *stubLockScript }

func (d stubLockDriver) Open(string) (driver.Conn, error) {
	return &stubLockConn{script: d.script}, nil
}

type stubLockConn struct{ script *stubLockScript }

func (*stubLockConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (*stubLockConn) Close() error                        { return nil }
func (*stubLockConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }

func (c *stubLockConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.script.queries = append(c.script.queries, query)
	if c.script.pos >= len(c.script.results) {
		return nil, errors.New("unexpected query")
	}
	res := c.script.results[c.script.pos]
	c.script.pos++
	if err, ok := res.(error); ok {
		return nil, err
	}
	return &stubLockRows{val: res}, nil
}

type stubLockRows struct {
	val  any
	done bool
}

func (*stubLockRows) Columns() []string { return []string{"result"} }
func (*stubLockRows) Close() error      { return nil }
func (r *stubLockRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.val
	return nil
}

func openStubConn(t *testing.T, script *stubLockScript) *sql.Conn {
	t.Helper()
	db := sql.OpenDB(stubLockConnector{script: script})
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestMySQLSessionLocker(t *testing.T) {
	t.Parallel()

	t.Run("acquires after retry and unlocks", func(t *testing.T) {
		t.Parallel()
		script := &stubLockScript{results: []any{int64(0), int64(1), int64(1)}}
		conn := openStubConn(t, script)
		locker := &mysqlSessionLocker{attemptTimeoutSec: 1, maxAttempts: 3}

		require.NoError(t, locker.SessionLock(t.Context(), conn))
		require.NoError(t, locker.SessionUnlock(t.Context(), conn))
		assert.Equal(t, []string{mysqlGetLockQuery, mysqlGetLockQuery, mysqlReleaseLockQuery}, script.queries)
	})

	t.Run("fails after exhausting retry attempts", func(t *testing.T) {
		t.Parallel()
		script := &stubLockScript{results: []any{int64(0), int64(0)}}
		conn := openStubConn(t, script)
		locker := &mysqlSessionLocker{attemptTimeoutSec: 1, maxAttempts: 2}

		err := locker.SessionLock(t.Context(), conn)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "timed out")
	})

	t.Run("fails when GET_LOCK returns NULL", func(t *testing.T) {
		t.Parallel()
		script := &stubLockScript{results: []any{nil}}
		conn := openStubConn(t, script)
		locker := &mysqlSessionLocker{attemptTimeoutSec: 1, maxAttempts: 2}

		err := locker.SessionLock(t.Context(), conn)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "NULL")
	})

	t.Run("fails when context is already canceled", func(t *testing.T) {
		t.Parallel()
		script := &stubLockScript{results: []any{int64(1)}}
		conn := openStubConn(t, script)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		locker := &mysqlSessionLocker{attemptTimeoutSec: 1, maxAttempts: 2}

		err := locker.SessionLock(ctx, conn)
		require.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, script.queries)
	})

	t.Run("unlock fails when lock is not held by session", func(t *testing.T) {
		t.Parallel()
		script := &stubLockScript{results: []any{int64(0)}}
		conn := openStubConn(t, script)
		locker := newMySQLSessionLocker()

		err := locker.SessionUnlock(t.Context(), conn)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not held")
	})
}
