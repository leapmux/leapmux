package sqlitedb

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"
)

func TestIsUniqueConstraint(t *testing.T) {
	t.Parallel()

	assert.False(t, IsUniqueConstraint(nil))
	assert.False(t, IsUniqueConstraint((*sqlite.Error)(nil)))
	assert.False(t, IsUniqueConstraint(errors.New("plain error")))
	// fmt.Errorf calls Error on the nil pointer. Windows can exhaust the
	// goroutine stack while handling the exception, before fmt recovers.
	assert.False(t, IsUniqueConstraint(errors.Join((*sqlite.Error)(nil))))

	db, err := Open(":memory:", Config{})
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()

	_, err = db.Exec(`
		CREATE TABLE parents (
			id TEXT PRIMARY KEY
		);
		CREATE TABLE items (
			id TEXT PRIMARY KEY,
			code TEXT NOT NULL UNIQUE,
			parent_id TEXT REFERENCES parents(id),
			count INTEGER NOT NULL CHECK (count >= 0)
		);
		INSERT INTO parents (id) VALUES ('p1');
		INSERT INTO items (id, code, parent_id, count) VALUES ('i1', 'c1', 'p1', 1);
	`)
	require.NoError(t, err)

	t.Run("primary key violation", func(t *testing.T) {
		_, execErr := db.Exec(`INSERT INTO items (id, code, parent_id, count) VALUES ('i1', 'c2', 'p1', 1)`)
		require.Error(t, execErr)
		assert.True(t, IsUniqueConstraint(execErr))
		assert.True(t, IsUniqueConstraint(fmt.Errorf("insert item: %w", execErr)))
	})

	t.Run("unique constraint violation", func(t *testing.T) {
		_, execErr := db.Exec(`INSERT INTO items (id, code, parent_id, count) VALUES ('i2', 'c1', 'p1', 1)`)
		require.Error(t, execErr)
		assert.True(t, IsUniqueConstraint(execErr))
		assert.True(t, IsUniqueConstraint(fmt.Errorf("insert item: %w", execErr)))
		assert.True(t, IsUniqueConstraint(errors.Join(errors.New("another failure"), execErr)))
	})

	t.Run("other sqlite constraint violations are false", func(t *testing.T) {
		_, notNullErr := db.Exec(`INSERT INTO items (id, code, parent_id, count) VALUES ('i3', NULL, 'p1', 1)`)
		require.Error(t, notNullErr)
		assert.False(t, IsUniqueConstraint(notNullErr))

		_, checkErr := db.Exec(`INSERT INTO items (id, code, parent_id, count) VALUES ('i4', 'c4', 'p1', -1)`)
		require.Error(t, checkErr)
		assert.False(t, IsUniqueConstraint(checkErr))

		_, fkErr := db.Exec(`INSERT INTO items (id, code, parent_id, count) VALUES ('i5', 'c5', 'missing', 1)`)
		require.Error(t, fkErr)
		assert.False(t, IsUniqueConstraint(fkErr))

		_, syntaxErr := db.Exec(`SELECT missing_column FROM missing_table`)
		require.Error(t, syntaxErr)
		assert.False(t, IsUniqueConstraint(syntaxErr))
	})
}
