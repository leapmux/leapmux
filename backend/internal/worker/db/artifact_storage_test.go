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
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestArtifactSnapshotsStoreNoCorruptionDigests(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(ctx, connection))

	var count int
	err = connection.QueryRowContext(ctx, `
		SELECT count(*) FROM pragma_table_info('artifact_snapshots')
		WHERE name IN ('sha256', 'markdown_preview_sha256')
	`).Scan(&count)
	require.NoError(t, err)
	assert.Zero(t, count)
}

func TestArtifactStorageCollectsOnlyExpiredUnreferencedFamilies(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(ctx, connection))
	q := db.New(connection)
	expired := sqltime.NewSQLiteTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	cutoff := sqltime.NewSQLiteTime(time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC))
	body := []byte{0, 255}
	require.NoError(t, q.CreateArtifactSnapshot(ctx, db.CreateArtifactSnapshotParams{
		ID:                         "shared",
		Kind:                       leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
		SchemaVersion:              1,
		MediaType:                  "application/octet-stream",
		Source:                     body,
		ContentCompression:         leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		UncompressedSize:           int64(len(body)),
		MarkdownPreviewCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
	}))
	for _, family := range []struct {
		id   string
		time sqltime.SQLiteTime
	}{
		{"message", expired},
		{"viewer", expired},
		{"unused", expired},
		{"at-cutoff", cutoff},
	} {
		require.NoError(t, q.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
			ID: family.id, OwnerUserID: "user", AuthorAgentID: "agent", CreatedAt: family.time,
		}))
		revision, err := q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
			ID: family.id + "-v1", ArtifactID: family.id, SnapshotID: "shared", Title: "Results", CreatedAt: family.time,
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, revision.Ordinal)
	}

	_, err = connection.ExecContext(ctx, "INSERT INTO agents (id) VALUES ('agent')")
	require.NoError(t, err)
	_, err = connection.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, source, content, content_compression)
		VALUES ('reply', 'agent', 1, ?, X'7B7D', ?)`,
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE)
	require.NoError(t, err)
	require.NoError(t, q.BindArtifactMessage(ctx, db.BindArtifactMessageParams{
		MessageID: "reply", BlockLocator: "published", RevisionID: "message-v1",
	}))
	const promoted = "message-v2"
	_, err = q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: promoted, ArtifactID: "message", SnapshotID: "shared", Title: "Promoted results", CreatedAt: expired,
	})
	require.NoError(t, err)
	require.NoError(t, q.BindArtifactMessage(ctx, db.BindArtifactMessageParams{
		MessageID: "reply", BlockLocator: "md:v1:0:0:20", RevisionID: "viewer-v1",
	}))
	require.NoError(t, q.BindArtifactMessage(ctx, db.BindArtifactMessageParams{
		MessageID: "reply", BlockLocator: "linked:message-v1", RevisionID: promoted,
	}))
	require.NoError(t, q.CreateArtifactRevisionLink(ctx, db.CreateArtifactRevisionLinkParams{
		BaseRevisionID: "message-v1", CandidateRevisionID: "viewer-v1",
		CandidateMessageID: "reply", PromotedRevisionID: promoted,
	}))

	for _, tab := range []struct {
		id   string
		kind leapmuxv1.TabType
	}{
		{"file", leapmuxv1.TabType_TAB_TYPE_FILE},
		{"image", leapmuxv1.TabType_TAB_TYPE_IMAGE},
		{"viewer", leapmuxv1.TabType_TAB_TYPE_ARTIFACT},
	} {
		_, err := connection.ExecContext(ctx, `
			INSERT INTO worker_tab_payloads (user_id, tab_id, tab_type, payload) VALUES ('user', ?, ?, X'00')`, tab.id, tab.kind)
		require.NoError(t, err)
		payload, err := q.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: "user", TabID: tab.id})
		require.NoError(t, err)
		assert.EqualValues(t, tab.kind, payload.TabType)
	}
	require.NoError(t, q.BindArtifactTab(ctx, db.BindArtifactTabParams{
		UserID: "user", TabID: "viewer", RevisionID: "viewer-v1",
	}))

	_, err = q.GetArtifactRevision(ctx, db.GetArtifactRevisionParams{OwnerUserID: "other-user", ID: "message-v1"})
	require.ErrorIs(t, err, sql.ErrNoRows)
	sweep := func(cutoff sqltime.SQLiteTime, expectedFamilies, expectedSnapshots int64) {
		t.Helper()
		tx, err := connection.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		queries := q.WithTx(tx)
		result, err := queries.DeleteExpiredArtifactFamilies(ctx, db.DeleteExpiredArtifactFamiliesParams{Cutoff: cutoff, BatchSize: 32})
		require.NoError(t, err)
		families, err := result.RowsAffected()
		require.NoError(t, err)
		assert.Equal(t, expectedFamilies, families)
		snapshots, err := queries.DeleteUnreferencedArtifactSnapshots(ctx)
		require.NoError(t, err)
		assert.Equal(t, expectedSnapshots, snapshots)
		require.NoError(t, tx.Commit())
	}
	sweep(cutoff, 1, 0)
	for _, revisionID := range []string{"message-v1", promoted, "viewer-v1", "at-cutoff-v1"} {
		_, err := q.GetArtifactRevision(ctx, db.GetArtifactRevisionParams{OwnerUserID: "user", ID: revisionID})
		require.NoError(t, err)
	}

	_, err = connection.ExecContext(ctx, "DELETE FROM agents WHERE id = 'agent'")
	require.NoError(t, err)
	_, err = q.DeleteWorkerTabPayload(ctx, db.DeleteWorkerTabPayloadParams{UserID: "user", TabID: "viewer"})
	require.NoError(t, err)
	_, err = q.GetArtifactHead(ctx, "viewer")
	require.NoError(t, err, "closing a viewer only releases its reference")
	staleLink, err := q.GetArtifactRevisionLink(ctx, "message-v1")
	require.NoError(t, err, "removing the source and viewer leaves the receipt until collection")
	assert.Equal(t, promoted, staleLink.PromotedRevisionID)
	sweep(cutoff, 2, 0)
	_, err = q.GetArtifactRevisionLink(ctx, "message-v1")
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = q.GetArtifactHead(ctx, "message")
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = q.GetArtifactHead(ctx, "viewer")
	require.ErrorIs(t, err, sql.ErrNoRows)
	retained, err := q.GetArtifactRevision(ctx, db.GetArtifactRevisionParams{OwnerUserID: "user", ID: "at-cutoff-v1"})
	require.NoError(t, err)
	assert.Equal(t, body, retained.ArtifactSnapshot.Source)
	sweep(sqltime.NewSQLiteTime(time.Date(2026, 1, 9, 0, 0, 0, 0, time.UTC)), 1, 1)
}
