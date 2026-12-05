package service

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestArtifactRetentionUsesTheSamePassAsTranscriptRetention(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	seedArtifactAgent(t, svc, "agent")
	row := seedArtifactMessage(t, svc, "agent", "saved-reply")
	_, err := svc.Queries.CloseAgent(ctx, row.AgentID)
	require.NoError(t, err)
	closed, err := svc.Queries.GetAgentByID(ctx, row.AgentID)
	require.NoError(t, err)
	require.True(t, closed.ClosedAt.Valid)

	created := sqltime.NewSQLiteTime(closed.ClosedAt.Time.Add(-2 * cleanupRetention))
	require.NoError(t, svc.Queries.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
		ID: "artifact-old", OwnerUserID: svc.RegisteredBy().String(), AuthorAgentID: row.AgentID, CreatedAt: created,
	}))
	snapshot, err := artifact.EncodeSnapshot([]byte{0, 255})
	require.NoError(t, err)
	require.NoError(t, createArtifactSnapshot(ctx, svc.Queries, "snapshot-old", leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
		artifact.Document{MediaType: "application/octet-stream"}, snapshot))
	_, err = svc.Queries.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: "revision-old", ArtifactID: "artifact-old", SnapshotID: "snapshot-old", Title: "Old task data", CreatedAt: created,
	})
	require.NoError(t, err)
	require.NoError(t, svc.Queries.BindArtifactMessage(ctx, db.BindArtifactMessageParams{
		MessageID: row.ID, BlockLocator: "published", RevisionID: "revision-old",
	}))

	runCleanup(ctx, svc.DB, svc.InputQueue, closed.ClosedAt.Time.Add(cleanupRetention-time.Millisecond))
	request := db.GetArtifactRevisionParams{OwnerUserID: svc.RegisteredBy().String(), ID: "revision-old"}
	_, err = svc.Queries.GetArtifactRevision(ctx, request)
	require.NoError(t, err, "a resumable transcript still protects the old artifact")
	_, err = svc.Queries.GetMessageByAgentAndID(ctx, db.GetMessageByAgentAndIDParams{AgentID: row.AgentID, ID: row.ID})
	require.NoError(t, err)

	runCleanup(ctx, svc.DB, svc.InputQueue, closed.ClosedAt.Time.Add(cleanupRetention+time.Millisecond))
	_, err = svc.Queries.GetMessageByAgentAndID(ctx, db.GetMessageByAgentAndIDParams{AgentID: row.AgentID, ID: row.ID})
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = svc.Queries.GetArtifactRevision(ctx, request)
	require.ErrorIs(t, err, sql.ErrNoRows, "the artifact becomes eligible during the same pass")
}
