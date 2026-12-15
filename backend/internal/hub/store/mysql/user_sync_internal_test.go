package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type recordedSQLOp struct {
	kind  string
	txID  int
	query string
}

type userSyncDriverState struct {
	mu           sync.Mutex
	nextTxID     int
	begins       int
	commits      int
	rollbacks    int
	committedRev int64
	ops          []recordedSQLOp
	queryErrs    []error
}

type userSyncConnector struct {
	state *userSyncDriverState
}

func (c *userSyncConnector) Connect(context.Context) (driver.Conn, error) {
	return &userSyncDriverConn{state: c.state}, nil
}

func (c *userSyncConnector) Driver() driver.Driver { return nil }

type userSyncDriverConn struct {
	state      *userSyncDriverState
	activeTxID int
	stagedRev  int64
	hasStaged  bool
}

func (c *userSyncDriverConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected Prepare call")
}

func (c *userSyncDriverConn) Close() error { return nil }

func (c *userSyncDriverConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *userSyncDriverConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	if c.activeTxID != 0 {
		return nil, errors.New("nested BeginTx on connection with active transaction")
	}
	c.state.nextTxID++
	c.state.begins++
	c.activeTxID = c.state.nextTxID
	c.hasStaged = false
	return &userSyncDriverTx{conn: c, txID: c.activeTxID}, nil
}

func (c *userSyncDriverConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	c.state.ops = append(c.state.ops, recordedSQLOp{kind: "exec", txID: c.activeTxID, query: query})
	if strings.Contains(query, "user_sync_heads") {
		if c.activeTxID != 0 {
			if c.hasStaged {
				c.stagedRev++
			} else {
				c.stagedRev = c.state.committedRev + 1
				c.hasStaged = true
			}
		} else {
			c.state.committedRev++
		}
	}
	return driver.RowsAffected(1), nil
}

func (c *userSyncDriverConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	c.state.ops = append(c.state.ops, recordedSQLOp{kind: "query", txID: c.activeTxID, query: query})
	if len(c.state.queryErrs) > 0 {
		err := c.state.queryErrs[0]
		c.state.queryErrs = c.state.queryErrs[1:]
		if err != nil {
			return nil, err
		}
	}
	rev := c.state.committedRev
	if c.activeTxID != 0 && c.hasStaged {
		rev = c.stagedRev
	}
	return &singleInt64Row{val: rev}, nil
}

type userSyncDriverTx struct {
	conn *userSyncDriverConn
	txID int
}

func (tx *userSyncDriverTx) Commit() error {
	s := tx.conn.state
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commits++
	if tx.conn.hasStaged {
		s.committedRev = tx.conn.stagedRev
		tx.conn.hasStaged = false
	}
	tx.conn.activeTxID = 0
	return nil
}

func (tx *userSyncDriverTx) Rollback() error {
	s := tx.conn.state
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rollbacks++
	tx.conn.hasStaged = false
	tx.conn.activeTxID = 0
	return nil
}

type singleInt64Row struct {
	val  int64
	done bool
}

func (r *singleInt64Row) Columns() []string { return []string{"rev"} }
func (r *singleInt64Row) Close() error      { return nil }
func (r *singleInt64Row) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.val
	return nil
}

func newUserSyncUnitStore(t *testing.T, state *userSyncDriverState) *mysqlStore {
	t.Helper()
	db := sql.OpenDB(&userSyncConnector{state: state})
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return &mysqlStore{conn: newPoolConn(&mysqlShared{db: db}, db, nil)}
}

func TestUserSyncEnsureAndBumpRevTransactionWrapping(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	uid := userid.MustNew("user-1")

	t.Run("opens a transaction when called outside RunInTransaction", func(t *testing.T) {
		t.Parallel()
		state := &userSyncDriverState{}
		st := newUserSyncUnitStore(t, state)

		rev, err := st.UserSync().EnsureAndBumpRev(ctx, uid)
		require.NoError(t, err)
		assert.Equal(t, uint64(1), rev)
		assert.Equal(t, 1, state.begins)
		assert.Equal(t, 1, state.commits)
		assert.Equal(t, 0, state.rollbacks)
		require.Len(t, state.ops, 2)
		assert.Equal(t, "exec", state.ops[0].kind)
		assert.Equal(t, 1, state.ops[0].txID, "EnsureAndBumpUserSyncRev must run inside the transaction")
		assert.Equal(t, "query", state.ops[1].kind)
		assert.Equal(t, 1, state.ops[1].txID, "GetUserSyncRevForUpdate must run inside the same transaction")
	})

	t.Run("rolls back bump when GetUserSyncRevForUpdate fails outside RunInTransaction", func(t *testing.T) {
		t.Parallel()
		readErr := errors.New("select rev failed")
		state := &userSyncDriverState{queryErrs: []error{readErr}}
		st := newUserSyncUnitStore(t, state)

		_, err := st.UserSync().EnsureAndBumpRev(ctx, uid)
		require.ErrorIs(t, err, readErr)
		assert.Equal(t, 1, state.begins)
		assert.Equal(t, 0, state.commits)
		assert.Equal(t, 1, state.rollbacks)
		assert.Equal(t, int64(0), state.committedRev, "failed read must not leave the bump committed")
	})

	t.Run("reuses active transaction when called inside RunInTransaction", func(t *testing.T) {
		t.Parallel()
		state := &userSyncDriverState{}
		st := newUserSyncUnitStore(t, state)

		var rev uint64
		err := st.RunInTransaction(ctx, func(tx store.Store) error {
			var txErr error
			rev, txErr = tx.UserSync().EnsureAndBumpRev(ctx, uid)
			return txErr
		})
		require.NoError(t, err)
		assert.Equal(t, uint64(1), rev)
		assert.Equal(t, 1, state.begins)
		assert.Equal(t, 1, state.commits)
		assert.Equal(t, 0, state.rollbacks)
		require.Len(t, state.ops, 2)
		assert.Equal(t, 1, state.ops[0].txID)
		assert.Equal(t, 1, state.ops[1].txID)
	})

	t.Run("retries the whole transaction on deadlock during rev read", func(t *testing.T) {
		t.Parallel()
		state := &userSyncDriverState{queryErrs: []error{abortErr(mysqlErrLockDeadlock)}}
		st := newUserSyncUnitStore(t, state)

		rev, err := st.UserSync().EnsureAndBumpRev(ctx, uid)
		require.NoError(t, err)
		assert.Equal(t, uint64(1), rev)
		assert.Equal(t, int64(1), state.committedRev, "rolled-back attempt must not double-increment rev")
		assert.Equal(t, 2, state.begins)
		assert.Equal(t, 1, state.rollbacks)
		assert.Equal(t, 1, state.commits)
		require.Len(t, state.ops, 4)
		assert.Equal(t, 1, state.ops[0].txID)
		assert.Equal(t, 1, state.ops[1].txID)
		assert.Equal(t, 2, state.ops[2].txID)
		assert.Equal(t, 2, state.ops[3].txID)
	})
}
