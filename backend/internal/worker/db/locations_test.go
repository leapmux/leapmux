package db_test

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestLocationStorage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	database, q := openMigratedWorkerDB(t, "agent")
	key, err := q.SidebarLocationKey(ctx)
	require.NoError(t, err)
	require.Len(t, key, sha256.Size)
	_, err = database.ExecContext(ctx, "INSERT INTO sidebar_location_key VALUES (2, randomblob(32))")
	require.Error(t, err)
	_, err = database.ExecContext(ctx, "UPDATE sidebar_location_key SET key_bytes = randomblob(31)")
	require.Error(t, err)
	saved, err := db.New(database).SidebarLocationKey(ctx)
	require.NoError(t, err)
	require.Equal(t, key, saved)
	agent, err := q.GetAgentByID(ctx, "agent")
	require.NoError(t, err)
	assert.Equal(t, "[]", agent.AdditionalDirs)
	for _, dirs := range []string{`["/one"]`, `["/z","/a b","/한글"]`, "[]"} {
		n, err := q.SetAgentDirectories(ctx, db.SetAgentDirectoriesParams{ID: "agent", AdditionalDirs: dirs})
		require.NoError(t, err)
		require.Equal(t, int64(1), n)
		agent, err = q.GetAgentByID(ctx, "agent")
		require.NoError(t, err)
		assert.Equal(t, dirs, agent.AdditionalDirs)
	}
	for _, bad := range []db.SetAgentDirectoriesParams{
		{ID: "agent", AdditionalDirs: "invalid"},
		{ID: "agent", AdditionalDirs: "null"},
		{ID: "agent", AdditionalDirs: "{}"},
		{ID: "agent", ScratchID: "folder", AdditionalDirs: `["/one"]`},
	} {
		_, err := q.SetAgentDirectories(ctx, bad)
		require.Error(t, err)
	}
	n, err := q.SetAgentDirectories(ctx, db.SetAgentDirectoriesParams{ID: "missing", AdditionalDirs: "[]"})
	require.NoError(t, err)
	assert.Zero(t, n)
	const identity = `{"directory":{"Volume":1,"FileIndex":7,"CreatedAtUnixNanos":100}}`
	pin := db.InsertCheckoutPinParams{OwnerUserID: "user", PinID: "a", Path: "/a ", IdentityJson: identity}
	require.NoError(t, q.InsertCheckoutPin(ctx, pin))
	require.Error(t, q.InsertCheckoutPin(ctx, pin))
	pin.OwnerUserID = "other"
	pin.Path = "/b"
	require.NoError(t, q.InsertCheckoutPin(ctx, pin))
	require.NoError(t, q.DeleteCheckoutPin(ctx, db.DeleteCheckoutPinParams{OwnerUserID: "other", PinID: "a"}))
	pins, err := q.ListCheckoutPins(ctx, db.ListCheckoutPinsParams{OwnerUserID: "user", PinIds: []string{"a", "b"}})
	require.NoError(t, err)
	require.Len(t, pins, 1)
	assert.Equal(t, "/a ", pins[0].Path)
	assert.Equal(t, identity, pins[0].IdentityJson)
	candidates, err := q.ListPinCandidates(ctx, db.ListPinCandidatesParams{OwnerUserID: "user", PageSize: 2})
	require.NoError(t, err)
	require.Equal(t, []string{"a"}, candidates)
	require.NoError(t, q.InsertScratchFolder(ctx, db.InsertScratchFolderParams{OwnerUserID: "other", ScratchID: "000", IdentityJson: identity}))
	list := func(after string) []string {
		t.Helper()
		rows, err := q.ListScratchFolders(ctx, db.ListScratchFoldersParams{OwnerUserID: "user", AfterID: after, PageSize: 51})
		require.NoError(t, err)
		ids := make([]string, len(rows))
		for i, row := range rows {
			ids[i] = row.ScratchID
			assert.Equal(t, identity, row.IdentityJson)
			assert.False(t, row.CreatedAt.IsZero())
		}
		return ids
	}
	require.Empty(t, list(""))
	_, err = q.GetScratchFolder(ctx, db.GetScratchFolderParams{OwnerUserID: "user", ScratchID: "000"})
	require.ErrorIs(t, err, sql.ErrNoRows)
	var want []string
	for i := 1; i <= 51; i++ {
		id := fmt.Sprintf("%03d", i)
		require.NoError(t, q.InsertScratchFolder(ctx, db.InsertScratchFolderParams{OwnerUserID: "user", ScratchID: id, IdentityJson: identity}))
		want = append(want, id)
		if i == 1 || i >= 50 {
			require.Equal(t, want, list(""))
		}
	}
	require.Equal(t, []string{"051"}, list("050"))
	n, err = q.SetAgentDirectories(ctx, db.SetAgentDirectoriesParams{ID: "agent", ScratchID: "001", AdditionalDirs: "[]"})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	_, err = q.CloseAgent(ctx, "agent")
	require.NoError(t, err)
	future := time.Now().Add(time.Hour)
	result, err := q.DeleteClosedAgentsBefore(ctx, db.DeleteClosedAgentsBeforeParams{
		Cutoff: sqltime.NewSQLiteNullTime(&future), TabType: int64(leapmuxv1.TabType_TAB_TYPE_AGENT), CancelRequestedState: int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_CANCEL_REQUESTED),
	})
	require.NoError(t, err)
	n, err = result.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	require.Equal(t, want, list(""))
}
