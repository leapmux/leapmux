package db_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	gendb "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// insertTabPayload stores a payload row of kind for userID.
func insertTabPayload(t *testing.T, queries *gendb.Queries, userID, tabID string, kind leapmuxv1.TabType, payload string) {
	t.Helper()
	require.NoError(t, queries.InsertWorkerTabPayload(t.Context(), gendb.InsertWorkerTabPayloadParams{
		UserID: userID, TabID: tabID, TabType: int64(kind), Payload: []byte(payload), WorkingDir: "/work/" + tabID,
	}))
}

func tabIDsOf(rows []gendb.WorkerTabPayload) []string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.TabID)
	}
	return ids
}

// ListWorkerTabPayloadsByUserAndType lists one owner's rows of one kind,
// newest first by created_at, and by rowid for two rows of one instant.
func TestListWorkerTabPayloadsByUserAndType(t *testing.T) {
	t.Parallel()
	sqlDB, queries := openMigratedWorkerDB(t)
	browser := leapmuxv1.TabType_TAB_TYPE_BROWSER
	insertTabPayload(t, queries, "user-1", "b-old", browser, "old")
	insertTabPayload(t, queries, "user-1", "b-tie-first", browser, "tie-first")
	insertTabPayload(t, queries, "user-1", "b-tie-second", browser, "tie-second")
	insertTabPayload(t, queries, "user-1", "b-new", browser, "new")
	// Another kind of the owner, and the same kind of another owner.
	insertTabPayload(t, queries, "user-1", "f-newest", leapmuxv1.TabType_TAB_TYPE_FILE, "file")
	insertTabPayload(t, queries, "user-2", "b-theirs", browser, "theirs")
	for tabID, at := range map[string]string{
		"b-old":        "2026-12-01T10:00:00.000Z",
		"b-tie-first":  "2026-12-02T10:00:00.000Z",
		"b-tie-second": "2026-12-02T10:00:00.000Z",
		"b-new":        "2026-12-03T10:00:00.000Z",
		"f-newest":     "2026-12-04T10:00:00.000Z",
		"b-theirs":     "2026-12-04T10:00:00.000Z",
	} {
		_, err := sqlDB.ExecContext(t.Context(), "UPDATE worker_tab_payloads SET created_at = ? WHERE tab_id = ?", at, tabID)
		require.NoError(t, err)
	}

	rows, err := queries.ListWorkerTabPayloadsByUserAndType(t.Context(), gendb.ListWorkerTabPayloadsByUserAndTypeParams{UserID: "user-1", TabType: int64(browser)})
	require.NoError(t, err)
	assert.Equal(t, []string{"b-new", "b-tie-second", "b-tie-first", "b-old"}, tabIDsOf(rows),
		"newest first; the later insert of one instant first")
	assert.Equal(t, []byte("new"), rows[0].Payload)
	assert.Equal(t, "/work/b-new", rows[0].WorkingDir)

	rows, err = queries.ListWorkerTabPayloadsByUserAndType(t.Context(), gendb.ListWorkerTabPayloadsByUserAndTypeParams{UserID: "user-3", TabType: int64(browser)})
	require.NoError(t, err)
	assert.Empty(t, rows, "an owner with no row lists nothing")
	assert.NotNil(t, rows, "an empty list is an empty slice, not nil")
}

// UpdateWorkerTabPayload rewrites the payload of one owner's row in place and
// reports one row; it never inserts, so a rewrite that races the close of the
// tab reports zero rows and leaves no row behind.
func TestUpdateWorkerTabPayload(t *testing.T) {
	t.Parallel()
	_, queries := openMigratedWorkerDB(t)
	insertTabPayload(t, queries, "user-1", "b-1", leapmuxv1.TabType_TAB_TYPE_FILE, "before")
	insertTabPayload(t, queries, "user-2", "b-1", leapmuxv1.TabType_TAB_TYPE_FILE, "theirs")
	before, err := queries.GetWorkerTabPayload(t.Context(), gendb.GetWorkerTabPayloadParams{UserID: "user-1", TabID: "b-1"})
	require.NoError(t, err)

	changed, err := queries.UpdateWorkerTabPayload(t.Context(), gendb.UpdateWorkerTabPayloadParams{Payload: []byte("after"), UserID: "user-1", TabID: "b-1"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, changed)
	after, err := queries.GetWorkerTabPayload(t.Context(), gendb.GetWorkerTabPayloadParams{UserID: "user-1", TabID: "b-1"})
	require.NoError(t, err)
	assert.Equal(t, []byte("after"), after.Payload)
	// Only the payload changes.
	before.Payload = after.Payload
	assert.Equal(t, before, after)
	theirs, err := queries.GetWorkerTabPayload(t.Context(), gendb.GetWorkerTabPayloadParams{UserID: "user-2", TabID: "b-1"})
	require.NoError(t, err)
	assert.Equal(t, []byte("theirs"), theirs.Payload, "another owner's row of the same tab id stays")

	changed, err = queries.UpdateWorkerTabPayload(t.Context(), gendb.UpdateWorkerTabPayloadParams{Payload: []byte("late"), UserID: "user-1", TabID: "b-closed"})
	require.NoError(t, err)
	assert.Zero(t, changed)
	rows, err := queries.ListAllWorkerTabPayloads(t.Context())
	require.NoError(t, err)
	assert.Len(t, rows, 2, "the update of an absent row inserts nothing")
}

func TestListWorkerTabPayloadsByUserAndTypeUsesIndexWithoutTempSort(t *testing.T) {
	t.Parallel()
	sqlDB, _ := openMigratedWorkerDB(t)
	planRows, err := sqlDB.QueryContext(
		t.Context(),
		"EXPLAIN QUERY PLAN SELECT * FROM worker_tab_payloads WHERE user_id = ? AND tab_type = ? ORDER BY created_at DESC, rowid DESC",
		"user-1", int64(leapmuxv1.TabType_TAB_TYPE_BROWSER),
	)
	require.NoError(t, err)
	defer func() { _ = planRows.Close() }()

	var details []string
	for planRows.Next() {
		var id, parent, notused int
		var detail string
		require.NoError(t, planRows.Scan(&id, &parent, &notused, &detail))
		details = append(details, detail)
	}
	require.NoError(t, planRows.Err())
	require.NotEmpty(t, details)
	joined := ""
	for _, d := range details {
		joined += d + "\n"
	}
	assert.Contains(t, joined, "idx_worker_tab_payloads_user_type_created_at")
	assert.NotContains(t, joined, "TEMP B-TREE")
}

func TestWorkerTabPayloadLightweightAndBatchQueries(t *testing.T) {
	t.Parallel()
	_, queries := openMigratedWorkerDB(t)
	insertTabPayload(t, queries, "user-1", "b-1", leapmuxv1.TabType_TAB_TYPE_BROWSER, "browser-1")
	insertTabPayload(t, queries, "user-1", "f-1", leapmuxv1.TabType_TAB_TYPE_FILE, "file-1")
	insertTabPayload(t, queries, "user-2", "b-2", leapmuxv1.TabType_TAB_TYPE_BROWSER, "browser-2")

	byUser, err := queries.ListWorkerTabPayloadIDsByUser(t.Context(), "user-1")
	require.NoError(t, err)
	assert.Equal(t, []gendb.ListWorkerTabPayloadIDsByUserRow{
		{TabID: "b-1", TabType: int64(leapmuxv1.TabType_TAB_TYPE_BROWSER)},
		{TabID: "f-1", TabType: int64(leapmuxv1.TabType_TAB_TYPE_FILE)},
	}, byUser)

	byType, err := queries.ListWorkerTabPayloadIDsByType(t.Context(), int64(leapmuxv1.TabType_TAB_TYPE_BROWSER))
	require.NoError(t, err)
	assert.Equal(t, []string{"b-1", "b-2"}, byType)

	batch, err := queries.ListWorkerTabPayloadsByUserAndTabIDs(t.Context(), gendb.ListWorkerTabPayloadsByUserAndTabIDsParams{
		UserID: "user-1",
		TabIds: []string{"b-1", "f-1", "b-2", "missing"},
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"b-1", "f-1"}, tabIDsOf(batch))
}
