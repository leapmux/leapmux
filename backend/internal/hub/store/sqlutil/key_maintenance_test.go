package sqlutil

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/leapmux/leapmux/internal/hub/keystore"
)

func openTestSQLiteDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	raw, err := os.ReadFile(filepath.Join("..", "sqlite", "db", "migrations", "00001_initial.sql"))
	require.NoError(t, err)
	upSQL, _, _ := strings.Cut(string(raw), "-- +goose Down")
	_, err = db.ExecContext(context.Background(), upSQL)
	require.NoError(t, err)
	return db
}

func sqliteTxRunner(db *sql.DB) TxRunner {
	return NewSQLTxRunner(db, nil)
}

func makeKeyRing(t *testing.T) (*keystore.Keystore, *keystore.Keystore, *keystore.Keystore) {
	t.Helper()
	k1, err := keystore.GenerateKey()
	require.NoError(t, err)
	k2, err := keystore.GenerateKey()
	require.NoError(t, err)
	ksV1, err := keystore.New(map[uint32][32]byte{1: k1})
	require.NoError(t, err)
	ksV12, err := keystore.New(map[uint32][32]byte{1: k1, 2: k2})
	require.NoError(t, err)
	ksV2, err := keystore.New(map[uint32][32]byte{2: k2})
	require.NoError(t, err)
	return ksV1, ksV12, ksV2
}

func TestReencryptAllConcurrentUpdateAndSiblingColumn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestSQLiteDB(t)
	ksV1, ksV12, ksV2 := makeKeyRing(t)

	// Seed two users under v1:
	// - u1: will be fully updated to v2 before its per-row lock runs.
	// - u2: will have its sibling column (prefs) updated to v2 before lock while password_hash stays v1.
	seedUser := func(id, username, pw, prefs string) {
		pwCt, err := ksV1.Encrypt([]byte(pw), UserPasswordHashAAD(id))
		require.NoError(t, err)
		prefsCt, err := ksV1.Encrypt([]byte(prefs), UserPrefsAAD(id))
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO users (id, username, password_hash, prefs) VALUES (?, ?, ?, ?)`,
			id, username, pwCt, prefsCt)
		require.NoError(t, err)
	}
	seedUser("u1", "alice", "hash-alice-v1", `{"a":1}`)
	seedUser("u2", "bob", "hash-bob-v1", `{"b":1}`)

	// Intercept the first two transactions (for u1 and u2) to simulate concurrent
	// writes landing between page scan and row lock.
	callIdx := 0
	var interceptedRunner TxRunner = func(ctx context.Context, fn func(QueryExec) error) error {
		callIdx++
		switch callIdx {
		case 1:
			// Simulate concurrent writer updating BOTH columns of u1 to v2 before u1 is locked.
			pwV2, err := ksV12.Encrypt([]byte("hash-alice-v2-concurrent"), UserPasswordHashAAD("u1"))
			require.NoError(t, err)
			prefsV2, err := ksV12.Encrypt([]byte(`{"a":2}`), UserPrefsAAD("u1"))
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, `UPDATE users SET password_hash = ?, prefs = ? WHERE id = 'u1'`, pwV2, prefsV2)
			require.NoError(t, err)
		case 2:
			// Simulate concurrent writer updating ONLY prefs of u2 to v2 before u2 is locked.
			prefsV2, err := ksV12.Encrypt([]byte(`{"b":2}`), UserPrefsAAD("u2"))
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, `UPDATE users SET prefs = ? WHERE id = 'u2'`, prefsV2)
			require.NoError(t, err)
		}
		return sqliteTxRunner(db)(ctx, fn)
	}

	res, err := ReencryptAll(ctx, NewSQLQueryExec(db), interceptedRunner, DialectSQLite, ksV12, nil)
	require.NoError(t, err)
	assert.Equal(t, uint32(2), res.ActiveVersion)
	// u1 was already migrated by the concurrent writer, so only u2 counts as updated.
	assert.Equal(t, int64(1), res.RowsUpdated)

	// Verify zero v1 refs remain.
	refs, err := CountKeyVersionRefs(ctx, NewSQLQueryExec(db), DialectSQLite, 1, nil)
	require.NoError(t, err)
	assert.Empty(t, refs)

	// Verify u1 keeps its newer concurrent values and decrypts under v2-only.
	var pw1, prefs1 []byte
	require.NoError(t, db.QueryRowContext(ctx, `SELECT password_hash, prefs FROM users WHERE id = 'u1'`).Scan(&pw1, &prefs1))
	gotPW1, err := ksV2.Decrypt(pw1, UserPasswordHashAAD("u1"))
	require.NoError(t, err)
	assert.Equal(t, "hash-alice-v2-concurrent", string(gotPW1))
	gotPrefs1, err := ksV2.Decrypt(prefs1, UserPrefsAAD("u1"))
	require.NoError(t, err)
	assert.Equal(t, `{"a":2}`, string(gotPrefs1))

	// Verify u2 preserved its v2 sibling prefs AND migrated password_hash to v2.
	var pw2, prefs2 []byte
	require.NoError(t, db.QueryRowContext(ctx, `SELECT password_hash, prefs FROM users WHERE id = 'u2'`).Scan(&pw2, &prefs2))
	gotPW2, err := ksV2.Decrypt(pw2, UserPasswordHashAAD("u2"))
	require.NoError(t, err)
	assert.Equal(t, "hash-bob-v1", string(gotPW2))
	gotPrefs2, err := ksV2.Decrypt(prefs2, UserPrefsAAD("u2"))
	require.NoError(t, err)
	assert.Equal(t, `{"b":2}`, string(gotPrefs2))
}

func TestReencryptAllMultiPageKeysetPagination(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestSQLiteDB(t)
	ksV1, ksV12, ksV2 := makeKeyRing(t)

	// Seed one user under v2 (so only the 250-row tables below have v1 rows).
	pwV2, err := ksV12.Encrypt([]byte("pw"), UserPasswordHashAAD("owner-1"))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO users (id, username, password_hash) VALUES ('owner-1', 'owner', ?)`, pwV2)
	require.NoError(t, err)

	const rowCount = 250 // > reencryptPageSize (200) to exercise multi-page keyset pagination.

	// 1) Single string PK: workspaces
	for i := range rowCount {
		wsID := fmt.Sprintf("ws-%04d", i)
		rootID := fmt.Sprintf("root-%04d", i)
		titleCt, err := ksV1.Encrypt([]byte(fmt.Sprintf("title-%04d", i)), WorkspaceTitleAAD(wsID))
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO workspaces (id, owner_user_id, title, root_node_id) VALUES (?, 'owner-1', ?, ?)`, wsID, titleCt, rootID)
		require.NoError(t, err)
	}

	// 2) Composite string PK (string, string): user_command_receipts
	reqHash := make([]byte, 32)
	for i := range rowCount {
		key := fmt.Sprintf("idem-%04d", i)
		respCt, err := ksV1.Encrypt([]byte(fmt.Sprintf("receipt-%04d", i)), UserCommandReceiptResponseAAD("owner-1", key))
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO user_command_receipts (user_id, idempotency_key, principal_id, request_hash, response_payload, expires_at) VALUES ('owner-1', ?, 'owner-1', ?, ?, '2099-01-01T00:00:00.000Z')`,
			key, reqHash, respCt)
		require.NoError(t, err)
	}

	// 3) Composite PK (string, int64): layout_event_entries
	cursorKeyV2, err := ksV12.Encrypt(make([]byte, 32), LayoutEventHeadCursorKeyAAD("owner-1"))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO layout_event_heads (user_id, journal_id, cursor_key, high_sequence, floor_sequence) VALUES ('owner-1', 'j-1', ?, ?, 0)`,
		cursorKeyV2, rowCount)
	require.NoError(t, err)
	for i := range rowCount {
		seq := int64(i + 1)
		factCt, err := ksV1.Encrypt([]byte(fmt.Sprintf("fact-%04d", i)), LayoutEventEntryFactAAD("owner-1", seq))
		require.NoError(t, err)
		_, err = db.ExecContext(ctx,
			`INSERT INTO layout_event_entries (user_id, sequence, observed_unix_millis, fact) VALUES ('owner-1', ?, 1000, ?)`,
			seq, factCt)
		require.NoError(t, err)
	}

	refs, err := CountKeyVersionRefs(ctx, NewSQLQueryExec(db), DialectSQLite, 1, nil)
	require.NoError(t, err)
	assert.Len(t, refs, 3)

	res, err := ReencryptAll(ctx, NewSQLQueryExec(db), sqliteTxRunner(db), DialectSQLite, ksV12, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(3*rowCount), res.RowsUpdated)

	refsAfter, err := CountKeyVersionRefs(ctx, NewSQLQueryExec(db), DialectSQLite, 1, nil)
	require.NoError(t, err)
	assert.Empty(t, refsAfter)

	// Spot-check first, page-boundary, and last rows decrypt cleanly under v2-only.
	for _, idx := range []int{0, 199, 200, 249} {
		wsID := fmt.Sprintf("ws-%04d", idx)
		var ct []byte
		require.NoError(t, db.QueryRowContext(ctx, `SELECT title FROM workspaces WHERE id = ?`, wsID).Scan(&ct))
		plain, err := ksV2.Decrypt(ct, WorkspaceTitleAAD(wsID))
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprintf("title-%04d", idx), string(plain))

		key := fmt.Sprintf("idem-%04d", idx)
		var rCt []byte
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT response_payload FROM user_command_receipts WHERE user_id = 'owner-1' AND idempotency_key = ?`,
			key).Scan(&rCt))
		rPlain, err := ksV2.Decrypt(rCt, UserCommandReceiptResponseAAD("owner-1", key))
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprintf("receipt-%04d", idx), string(rPlain))

		seq := int64(idx + 1)
		var fCt []byte
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT fact FROM layout_event_entries WHERE user_id = 'owner-1' AND sequence = ?`,
			seq).Scan(&fCt))
		fPlain, err := ksV2.Decrypt(fCt, LayoutEventEntryFactAAD("owner-1", seq))
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprintf("fact-%04d", idx), string(fPlain))
	}

	var receiptCount int
	rows, err := db.QueryContext(ctx, `SELECT user_id, idempotency_key, response_payload FROM user_command_receipts`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var uid, key string
		var ct []byte
		require.NoError(t, rows.Scan(&uid, &key, &ct))
		_, err := ksV2.Decrypt(ct, UserCommandReceiptResponseAAD(uid, key))
		require.NoError(t, err)
		receiptCount++
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, rowCount, receiptCount)
}

func TestReencryptAllReturnsErrorOnUndecryptableRow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestSQLiteDB(t)
	_, _, ksV2 := makeKeyRing(t)

	// Seed a user encrypted under unknown key version 99.
	k99, err := keystore.GenerateKey()
	require.NoError(t, err)
	ksV99, err := keystore.New(map[uint32][32]byte{99: k99})
	require.NoError(t, err)

	pwCt, err := ksV99.Encrypt([]byte("pw"), UserPasswordHashAAD("u-bad"))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO users (id, username, password_hash) VALUES ('u-bad', 'bad', ?)`, pwCt)
	require.NoError(t, err)

	_, err = ReencryptAll(ctx, NewSQLQueryExec(db), sqliteTxRunner(db), DialectSQLite, ksV2, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown key version 99")
}

func TestReencryptAllReturnsErrorOnEmptyBlobInNullableColumn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestSQLiteDB(t)
	_, _, ksV2 := makeKeyRing(t)

	// Seed a user whose password_hash is v2 but whose nullable prefs column holds
	// a corrupt non-NULL zero-length BLOB (x''). ReencryptAll must fail instead of
	// treating the empty BLOB as SQL NULL.
	pwCt, err := ksV2.Encrypt([]byte("pw"), UserPasswordHashAAD("u-empty-blob"))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO users (id, username, password_hash, prefs) VALUES ('u-empty-blob', 'emptyblob', ?, x'')`,
		pwCt)
	require.NoError(t, err)

	_, err = ReencryptAll(ctx, NewSQLQueryExec(db), sqliteTxRunner(db), DialectSQLite, ksV2, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty ciphertext in users.prefs")
}

func TestVerifyKeyringRejectsEmptyBlobAndVersionMismatch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestSQLiteDB(t)
	ksV1, ksV12, ksV2 := makeKeyRing(t)

	// Empty database succeeds.
	require.NoError(t, VerifyKeyring(ctx, NewSQLQueryExec(db), DialectSQLite, ksV1, nil))

	// Insert a valid v1 user row.
	pwCt, err := ksV1.Encrypt([]byte("pw"), UserPasswordHashAAD("u-verify"))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO users (id, username, password_hash) VALUES ('u-verify', 'verify', ?)`, pwCt)
	require.NoError(t, err)

	require.NoError(t, VerifyKeyring(ctx, NewSQLQueryExec(db), DialectSQLite, ksV1, nil))
	require.NoError(t, VerifyKeyring(ctx, NewSQLQueryExec(db), DialectSQLite, ksV12, nil))

	// Unretained key version (v2-only ring against v1 row) fails.
	err = VerifyKeyring(ctx, NewSQLQueryExec(db), DialectSQLite, ksV2, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "key version 1")

	// Different key material at the same version (v1) fails cryptographic decrypt check.
	ksWrongV1, err := keystore.NewRandom()
	require.NoError(t, err)
	err = VerifyKeyring(ctx, NewSQLQueryExec(db), DialectSQLite, ksWrongV1, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot decrypt users.password_hash")

	// Corrupt non-NULL empty BLOB in nullable prefs column fails.
	_, err = db.ExecContext(ctx, `UPDATE users SET prefs = x'' WHERE id = 'u-verify'`)
	require.NoError(t, err)
	err = VerifyKeyring(ctx, NewSQLQueryExec(db), DialectSQLite, ksV1, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "malformed ciphertext")
}
