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
	args    [][]any
	results []any // int64, nil (NULL), or error
	pos     int
	closed  int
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
func (c *stubLockConn) Close() error {
	c.script.closed++
	return nil
}
func (*stubLockConn) Begin() (driver.Tx, error) { return nil, errors.New("unused") }

func (c *stubLockConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.script.queries = append(c.script.queries, query)
	vals := make([]any, len(args))
	for i, arg := range args {
		vals[i] = arg.Value
	}
	c.script.args = append(c.script.args, vals)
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
		lockName := mysqlMigrationLockName("leapmux_test")
		locker := &mysqlSessionLocker{lockName: lockName, attemptTimeoutSec: 1, maxAttempts: 3}

		require.NoError(t, locker.SessionLock(t.Context(), conn))
		require.NoError(t, locker.SessionUnlock(t.Context(), conn))
		assert.Equal(t, []string{mysqlGetLockQuery, mysqlGetLockQuery, mysqlReleaseLockQuery}, script.queries)
		assert.Equal(t, [][]any{
			{lockName, int64(1)},
			{lockName, int64(1)},
			{lockName},
		}, script.args)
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
		locker := newMySQLSessionLocker(mysqlMigrationLockName("leapmux_test"))

		err := locker.SessionUnlock(t.Context(), conn)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not held")
	})

	t.Run("unlock retries transient SQL error and succeeds", func(t *testing.T) {
		t.Parallel()
		script := &stubLockScript{results: []any{errors.New("transient region unavailable"), int64(1)}}
		conn := openStubConn(t, script)
		locker := newMySQLSessionLocker(mysqlMigrationLockName("leapmux_test"))

		require.NoError(t, locker.SessionUnlock(t.Context(), conn))
		assert.Equal(t, []string{mysqlReleaseLockQuery, mysqlReleaseLockQuery}, script.queries)
		assert.Equal(t, 0, script.closed, "healthy recovered connection should stay reusable")
	})

	t.Run("unlock discards connection after persistent SQL error", func(t *testing.T) {
		t.Parallel()
		script := &stubLockScript{results: []any{
			errors.New("err1"), errors.New("err2"), errors.New("err3"), errors.New("err4"), errors.New("err5"),
		}}
		db := sql.OpenDB(stubLockConnector{script: script})
		t.Cleanup(func() { _ = db.Close() })
		conn, err := db.Conn(t.Context())
		require.NoError(t, err)
		locker := newMySQLSessionLocker(mysqlMigrationLockName("leapmux_test"))

		err = locker.SessionUnlock(t.Context(), conn)
		require.Error(t, err)
		closeErr := conn.Close()
		assert.True(t, closeErr == nil || errors.Is(closeErr, sql.ErrConnDone), "unexpected conn.Close error: %v", closeErr)
		assert.Equal(t, 1, script.closed, "connection holding leaked advisory lock must be closed instead of pooled")
	})

	t.Run("lock name fits MySQL limit and isolates schemas", func(t *testing.T) {
		t.Parallel()
		a := mysqlMigrationLockName("schema_a")
		b := mysqlMigrationLockName("schema_b")
		assert.Equal(t, a, mysqlMigrationLockName("schema_a"))
		assert.NotEqual(t, a, b)
		assert.LessOrEqual(t, len(a), 64)
		assert.LessOrEqual(t, len(mysqlMigrationLockName("")), 64)
	})
}
