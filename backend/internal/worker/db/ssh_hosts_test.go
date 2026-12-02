package db_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	queries "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestSshHostsCRUDAndConstraints(t *testing.T) {
	t.Parallel()

	sqlDB, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), sqlDB))

	q := queries.New(sqlDB)
	ctx := t.Context()

	// 1. Create two hosts under (user-a, hub-1), both with empty worker_id (allowed by partial unique index).
	h1, err := q.CreateSshHost(ctx, queries.CreateSshHostParams{
		ID:            "ssh-1",
		OwnerUserID:   "user-a",
		HubUrl:        "https://hub1.example",
		TargetHash:    "hash-gpu-1",
		ConfigPayload: `{"target":"gpu-1"}`,
		BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
		AutoConnect:   true,
	})
	require.NoError(t, err)
	assert.Equal(t, "ssh-1", h1.ID)
	assert.Empty(t, h1.WorkerID)
	assert.True(t, h1.AutoConnect)
	assert.False(t, h1.CreatedAt.IsZero())
	assert.False(t, h1.LastConnectedAt.Valid)

	h2, err := q.CreateSshHost(ctx, queries.CreateSshHostParams{
		ID:            "ssh-2",
		OwnerUserID:   "user-a",
		HubUrl:        "https://hub1.example",
		TargetHash:    "hash-gpu-2",
		ConfigPayload: `{"target":"gpu-2"}`,
		BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD,
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT,
		AutoConnect:   false,
	})
	require.NoError(t, err)
	assert.Equal(t, "ssh-2", h2.ID)
	assert.Empty(t, h2.WorkerID)

	// 2. Duplicate (owner_user_id, hub_url, target_hash) is rejected.
	_, err = q.CreateSshHost(ctx, queries.CreateSshHostParams{
		ID:            "ssh-dup",
		OwnerUserID:   "user-a",
		HubUrl:        "https://hub1.example",
		TargetHash:    "hash-gpu-1",
		ConfigPayload: `{"target":"gpu-1"}`,
		BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		AutoConnect:   false,
	})
	require.Error(t, err)
	assert.ErrorContains(t, err, "UNIQUE constraint failed")

	// 3. Same target_hash under a DIFFERENT owner OR a DIFFERENT hub_url is allowed and isolated.
	_, err = q.CreateSshHost(ctx, queries.CreateSshHostParams{
		ID:            "ssh-other-owner",
		OwnerUserID:   "user-b",
		HubUrl:        "https://hub1.example",
		TargetHash:    "hash-gpu-1",
		ConfigPayload: `{"target":"gpu-1"}`,
		BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		AutoConnect:   true,
	})
	require.NoError(t, err)

	_, err = q.CreateSshHost(ctx, queries.CreateSshHostParams{
		ID:            "ssh-other-hub",
		OwnerUserID:   "user-a",
		HubUrl:        "https://hub2.example",
		TargetHash:    "hash-gpu-1",
		ConfigPayload: `{"target":"gpu-1"}`,
		BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		AutoConnect:   true,
	})
	require.NoError(t, err)

	// Cross-owner and cross-hub isolation on reads.
	listA1, err := q.ListSshHostsByOwnerHub(ctx, queries.ListSshHostsByOwnerHubParams{
		OwnerUserID: "user-a",
		HubUrl:      "https://hub1.example",
	})
	require.NoError(t, err)
	require.Len(t, listA1, 2)
	assert.Equal(t, "ssh-1", listA1[0].ID)
	assert.Equal(t, "ssh-2", listA1[1].ID)

	autoA1, err := q.ListAutoConnectSshHostsByOwnerHub(ctx, queries.ListAutoConnectSshHostsByOwnerHubParams{
		OwnerUserID: "user-a",
		HubUrl:      "https://hub1.example",
	})
	require.NoError(t, err)
	require.Len(t, autoA1, 1)
	assert.Equal(t, "ssh-1", autoA1[0].ID)

	_, err = q.GetSshHostByID(ctx, queries.GetSshHostByIDParams{
		ID:          "ssh-1",
		OwnerUserID: "user-b",
		HubUrl:      "https://hub1.example",
	})
	assert.ErrorIs(t, err, sql.ErrNoRows)

	_, err = q.GetSshHostByID(ctx, queries.GetSshHostByIDParams{
		ID:          "ssh-1",
		OwnerUserID: "user-a",
		HubUrl:      "https://hub2.example",
	})
	assert.ErrorIs(t, err, sql.ErrNoRows)

	gotByHash, err := q.GetSshHostByTargetHash(ctx, queries.GetSshHostByTargetHashParams{
		OwnerUserID: "user-a",
		HubUrl:      "https://hub1.example",
		TargetHash:  "hash-gpu-2",
	})
	require.NoError(t, err)
	assert.Equal(t, "ssh-2", gotByHash.ID)

	// 4. Update config.
	updated, err := q.UpdateSshHostConfig(ctx, queries.UpdateSshHostConfigParams{
		ID:            "ssh-2",
		OwnerUserID:   "user-a",
		HubUrl:        "https://hub1.example",
		TargetHash:    "hash-gpu-2-new",
		ConfigPayload: `{"target":"gpu-2-new"}`,
		BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD,
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
		AutoConnect:   true,
	})
	require.NoError(t, err)
	assert.Equal(t, "hash-gpu-2-new", updated.TargetHash)
	assert.Equal(t, leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD, updated.BinarySource)
	assert.True(t, updated.AutoConnect)

	// 5. Worker link + partial unique index on non-empty worker_id.
	now := time.Now().UTC().Truncate(time.Millisecond)
	rows, err := q.UpdateSshHostWorkerLink(ctx, queries.UpdateSshHostWorkerLinkParams{
		ID:              "ssh-1",
		OwnerUserID:     "user-a",
		HubUrl:          "https://hub1.example",
		WorkerID:        "wrk-100",
		LastConnectedAt: sqltime.SQLiteNullTime{Time: now, Valid: true},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), rows)

	gotByWorker, err := q.GetSshHostByWorkerID(ctx, queries.GetSshHostByWorkerIDParams{
		OwnerUserID: "user-a",
		HubUrl:      "https://hub1.example",
		WorkerID:    "wrk-100",
	})
	require.NoError(t, err)
	assert.Equal(t, "ssh-1", gotByWorker.ID)
	assert.True(t, gotByWorker.LastConnectedAt.Valid)
	assert.Equal(t, now, gotByWorker.LastConnectedAt.Time)

	// Assigning the same non-empty worker_id to ssh-2 in the same (owner, hub) fails UNIQUE.
	_, err = q.UpdateSshHostWorkerLink(ctx, queries.UpdateSshHostWorkerLinkParams{
		ID:          "ssh-2",
		OwnerUserID: "user-a",
		HubUrl:      "https://hub1.example",
		WorkerID:    "wrk-100",
	})
	require.Error(t, err)
	assert.ErrorContains(t, err, "UNIQUE constraint failed")

	// ClearSshHostWorkerLink clears worker_id back to '' and allows reuse.
	cleared, err := q.ClearSshHostWorkerLink(ctx, queries.ClearSshHostWorkerLinkParams{
		ID:          "ssh-1",
		OwnerUserID: "user-a",
		HubUrl:      "https://hub1.example",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), cleared)

	_, err = q.GetSshHostByWorkerID(ctx, queries.GetSshHostByWorkerIDParams{
		OwnerUserID: "user-a",
		HubUrl:      "https://hub1.example",
		WorkerID:    "wrk-100",
	})
	assert.ErrorIs(t, err, sql.ErrNoRows)

	rows, err = q.UpdateSshHostWorkerLink(ctx, queries.UpdateSshHostWorkerLinkParams{
		ID:          "ssh-2",
		OwnerUserID: "user-a",
		HubUrl:      "https://hub1.example",
		WorkerID:    "wrk-100",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), rows)

	// 6. DeleteSshHost honors (owner_user_id, hub_url) scoping.
	delWrongOwner, err := q.DeleteSshHost(ctx, queries.DeleteSshHostParams{
		ID:          "ssh-1",
		OwnerUserID: "user-b",
		HubUrl:      "https://hub1.example",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), delWrongOwner)

	delRight, err := q.DeleteSshHost(ctx, queries.DeleteSshHostParams{
		ID:          "ssh-1",
		OwnerUserID: "user-a",
		HubUrl:      "https://hub1.example",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), delRight)
}
