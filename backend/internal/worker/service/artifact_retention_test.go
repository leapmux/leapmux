package service

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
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

func TestArtifactRetentionSerializesViewerPinsAndCollection(t *testing.T) {
	t.Parallel()
	for _, pinFirst := range []bool{true, false} {
		name := "collection first"
		if pinFirst {
			name = "viewer first"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, _ := setupTestService(t)
			owner := artifactTestCaller(t, svc)
			seedArtifactAgent(t, svc, "agent")
			revision := observeCSV(t, svc, owner, "agent", "measurement", "Timing\n05")
			cutoff := sqltime.NewSQLiteTime(svc.Clock.Now())
			_, err := svc.DB.ExecContext(t.Context(), "UPDATE artifact_revisions SET created_at = ? WHERE id = ?",
				sqltime.NewSQLiteTime(cutoff.Add(-time.Second)), revision.GetAddress().GetRef().GetRevisionId())
			require.NoError(t, err)
			var saved *leapmuxv1.ArtifactAddress
			if pinFirst {
				saved = pinArtifactForTest(t, svc, dispatcher, owner, "viewer", revision.GetAddress())
			}
			_, err = svc.DB.ExecContext(t.Context(), "DELETE FROM messages WHERE id = ?", revision.GetOriginMessageId())
			require.NoError(t, err)
			_, err = removeExpiredArtifacts(t.Context(), svc.DB, svc.Queries, cutoff)
			require.NoError(t, err)
			if pinFirst {
				assert.Equal(t, []byte("Timing\n05"), readArtifactTestSource(t, dispatcher, owner, saved).GetChunk())
				assertArtifactTableCounts(t, svc, map[string]int{"artifact_tab_refs": 1, "artifact_revisions": 1, "artifact_snapshots": 1})
				return
			}
			refused := callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
				artifactViewerTestRequest("viewer", revision.GetAddress()), nil)
			require.Len(t, refused.errors, 1)
			assert.EqualValues(t, codes.PermissionDenied, refused.errors[0].code)
			assertArtifactTableCounts(t, svc, map[string]int{"artifact_tab_refs": 0, "artifact_revisions": 0, "artifact_snapshots": 0})
		})
	}
}

func TestArtifactRetentionSerializesActualResumeAndCollection(t *testing.T) {
	t.Parallel()
	for _, resumeFirst := range []bool{true, false} {
		name := "collection first"
		if resumeFirst {
			name = "resume first"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher := transcriptResumeService(t)
			owner := artifactTestCaller(t, svc)
			workingDir := t.TempDir()
			const sessionID = "session-a1"
			provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DIRAC
			seedTranscriptSource(t, svc, "agent", workingDir, sessionID, provider, false)
			revision := observeCSV(t, svc, owner, "agent", "measurement", "Timing\n05")
			_, err := svc.Queries.CloseAgent(t.Context(), "agent")
			require.NoError(t, err)
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent")
			require.NoError(t, err)
			require.True(t, row.ClosedAt.Valid)
			_, err = svc.DB.ExecContext(t.Context(), "UPDATE artifact_revisions SET created_at = ? WHERE id = ?",
				sqltime.NewSQLiteTime(row.ClosedAt.Time.Add(-time.Second)), revision.GetAddress().GetRef().GetRevisionId())
			require.NoError(t, err)
			var resumedID string
			if resumeFirst {
				resumedID = openTranscriptResumeAgent(t, dispatcher, workingDir, sessionID, provider)
			}
			runCleanup(t.Context(), svc.DB, svc.InputQueue, row.ClosedAt.Time.Add(cleanupRetention+time.Second))
			if !resumeFirst {
				resumedID = openTranscriptResumeAgent(t, dispatcher, workingDir, sessionID, provider)
			}
			rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: resumedID})
			require.NoError(t, err)
			if resumeFirst {
				require.Len(t, rows, 1)
				address := &leapmuxv1.ArtifactAddress{Ref: revision.GetAddress().GetRef(), Source: artifactMessageSource(rows[0].ID)}
				got := readArtifactTestSource(t, dispatcher, owner, address)
				assert.Equal(t, []byte("Timing\n05"), got.GetChunk())
				assert.Equal(t, resumedID, got.GetOrigin().GetAgentId())
				assertArtifactTableCounts(t, svc, map[string]int{"artifact_message_refs": 1, "artifact_revisions": 1})
				return
			}
			assert.Empty(t, rows)
			assertArtifactTableCounts(t, svc, map[string]int{"artifact_message_refs": 0, "artifact_revisions": 0, "artifact_snapshots": 0})
		})
	}
}

func TestArtifactRetentionUsesNewestRevisionAgeInFamily(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	makeRevision := func(id string, base *leapmuxv1.ArtifactAddress) *leapmuxv1.ArtifactRevision {
		t.Helper()
		var result leapmuxv1.ArtifactPublication
		callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
			&leapmuxv1.PublishArtifactRequest{RequestId: id, Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
				Title: id, Source: []byte("<p>Result</p>"), Base: base}, &result)
		return result.GetRevision()
	}
	base := makeRevision("original", nil)
	current := makeRevision("update", base.GetAddress())
	require.Equal(t, base.GetAddress().GetRef().GetArtifactId(), current.GetAddress().GetRef().GetArtifactId())
	atCutoff := svc.Clock.Now().Truncate(time.Millisecond)
	old := sqltime.NewSQLiteTime(atCutoff.Add(-time.Second))
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE artifact_families SET created_at = ?", old)
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE artifact_revisions SET created_at = ? WHERE ordinal = 1", old)
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE artifact_revisions SET created_at = ? WHERE ordinal = 2", sqltime.NewSQLiteTime(atCutoff))
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), "DELETE FROM messages")
	require.NoError(t, err)
	_, err = removeExpiredArtifacts(t.Context(), svc.DB, svc.Queries, sqltime.NewSQLiteTime(atCutoff))
	require.NoError(t, err)
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_families": 1, "artifact_revisions": 2, "artifact_snapshots": 2})
	_, err = removeExpiredArtifacts(t.Context(), svc.DB, svc.Queries, sqltime.NewSQLiteTime(atCutoff.Add(time.Millisecond)))
	require.NoError(t, err)
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_families": 0, "artifact_revisions": 0, "artifact_snapshots": 0})
}
