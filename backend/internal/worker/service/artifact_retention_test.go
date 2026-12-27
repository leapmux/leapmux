package service

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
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

	runCleanup(ctx, svc.DB, svc.InputQueue, closed.ClosedAt.Time.Add(cleanupRetention-time.Millisecond), nil)
	request := db.GetArtifactRevisionParams{OwnerUserID: svc.RegisteredBy().String(), ID: "revision-old"}
	_, err = svc.Queries.GetArtifactRevision(ctx, request)
	require.NoError(t, err, "a resumable transcript still protects the old artifact")
	_, err = svc.Queries.GetMessageByAgentAndID(ctx, db.GetMessageByAgentAndIDParams{AgentID: row.AgentID, ID: row.ID})
	require.NoError(t, err)

	runCleanup(ctx, svc.DB, svc.InputQueue, closed.ClosedAt.Time.Add(cleanupRetention+time.Millisecond), nil)
	_, err = svc.Queries.GetMessageByAgentAndID(ctx, db.GetMessageByAgentAndIDParams{AgentID: row.AgentID, ID: row.ID})
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = svc.Queries.GetArtifactRevision(ctx, request)
	require.ErrorIs(t, err, sql.ErrNoRows, "the artifact becomes eligible during the same pass")
}

func retentionDatabase(t *testing.T) setupOption {
	t.Helper()
	path := filepath.Join(t.TempDir(), "worker.db")
	return func(config *setupConfig) { config.databasePath = path }
}

func expireArtifactTranscript(t *testing.T, svc *Service, agentID, revisionID string) sqltime.SQLiteNullTime {
	t.Helper()
	_, err := svc.Queries.CloseAgent(t.Context(), agentID)
	require.NoError(t, err)
	row, err := svc.Queries.GetAgentByID(t.Context(), agentID)
	require.NoError(t, err)
	require.True(t, row.ClosedAt.Valid)
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE artifact_revisions SET created_at = ? WHERE id = ?",
		sqltime.NewSQLiteTime(row.ClosedAt.Time.Add(-time.Second)), revisionID)
	require.NoError(t, err)
	return sqltime.SQLiteNullTimeOf(row.ClosedAt.Time.Add(time.Second))
}

func collectDuringArtifactRequest(t *testing.T, svc *Service, cutoff sqltime.SQLiteNullTime, requestFirst bool, request func(*testResponseWriter)) *testResponseWriter {
	t.Helper()
	finished := make(chan *testResponseWriter, 1)
	startRequest := func() {
		go func() {
			writer := newTestWriter()
			request(writer)
			finished <- writer
		}()
	}
	ctx := testutil.DeadlineContext(t)
	now := cutoff.Time.Add(cleanupRetention)
	if requestFirst {
		atPublish, resume := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(resume) })
		defer release()
		published := sync.OnceFunc(func() { close(atPublish) })
		publish := svc.PublishTab
		svc.PublishTab = func(requestCtx context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
			published()
			select {
			case <-resume:
				return publish(requestCtx, publication)
			case <-requestCtx.Done():
				return nil, requestCtx.Err()
			}
		}
		startRequest()
		testutil.Receive(t, atPublish, "the local transaction to commit before Hub publication")
		runCleanup(ctx, svc.DB, svc.InputQueue, now, nil)
		release()
	} else {
		// Hold the transcript cleanup's write transaction before launching the
		// competing RPC. A second SQLite connection must wait for this writer.
		tx, err := svc.DB.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		startRequest()
		require.Eventually(t, func() bool {
			return svc.DB.Stats().InUse >= 2
		}, 30*time.Second, 5*time.Millisecond, "the competing request must have a SQLite connection")
		removed, err := deleteClosedAgentsBefore(ctx, svc.Queries.WithTx(tx), cutoff)
		require.NoError(t, err)
		count, err := removed.RowsAffected()
		require.NoError(t, err)
		require.Positive(t, count, "the collector removes the retained source inside its transaction")
		require.NoError(t, tx.Commit())
		runCleanup(ctx, svc.DB, svc.InputQueue, now, nil)
	}
	return testutil.Receive(t, finished, "the concurrent artifact request to finish")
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
			svc, dispatcher, _ := setupTestService(t, retentionDatabase(t))
			owner := artifactTestCaller(t, svc)
			seedArtifactAgent(t, svc, "agent")
			revision := observeCSV(t, svc, owner, "agent", "measurement", "Timing\n05")
			cutoff := expireArtifactTranscript(t, svc, "agent", revision.GetRevision().GetRef().GetRevisionId())
			assert.Equal(t, []byte("Timing\n05"), readArtifactTestSource(t, dispatcher, owner, testArtifactAddress(revision)).GetChunk())

			request := artifactViewerTestRequest("viewer", testArtifactAddress(revision))
			payload, err := proto.Marshal(request)
			require.NoError(t, err)
			reply := collectDuringArtifactRequest(t, svc, cutoff, pinFirst, func(writer *testResponseWriter) {
				dispatcher.DispatchWith(t.Context(), owner, &leapmuxv1.InnerRpcRequest{
					Method: leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, Payload: payload,
				}, writer)
			})
			if pinFirst {
				require.Empty(t, reply.errors)
				require.Len(t, reply.responses, 1)
				stored, err := svc.TabPayloads.Get(t.Context(), owner.UserID.String(), "viewer")
				require.NoError(t, err)
				assert.Equal(t, []byte("Timing\n05"), readArtifactTestSource(t, dispatcher, owner, stored.GetArtifact()).GetChunk())
				assertArtifactTableCounts(t, svc, map[string]int{"artifact_tab_refs": 1, "artifact_revisions": 1, "artifact_snapshots": 1})
				return
			}
			require.Len(t, reply.errors, 1)
			assert.EqualValues(t, codes.NotFound, reply.errors[0].code)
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
			svc, dispatcher := transcriptResumeService(t, retentionDatabase(t))
			owner := artifactTestCaller(t, svc)
			workingDir := t.TempDir()
			const sessionID = "session-a1"
			provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
			seedTranscriptSource(t, svc, "agent", workingDir, sessionID, provider, false)
			revision := observeCSV(t, svc, owner, "agent", "measurement", "Timing\n05")
			cutoff := expireArtifactTranscript(t, svc, "agent", revision.GetRevision().GetRef().GetRevisionId())
			assert.Equal(t, []byte("Timing\n05"), readArtifactTestSource(t, dispatcher, owner, testArtifactAddress(revision)).GetChunk())

			reply := collectDuringArtifactRequest(t, svc, cutoff, resumeFirst, func(writer *testResponseWriter) {
				dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
					WorkingDir: workingDir, AgentProvider: provider,
					SessionSource: &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: sessionID},
				}, writer)
			})
			require.Empty(t, reply.errors)
			require.Len(t, reply.responses, 1)
			var opened leapmuxv1.OpenAgentResponse
			require.NoError(t, proto.Unmarshal(reply.responses[0].GetPayload(), &opened))
			resumedID := opened.GetAgent().GetId()
			require.NotEmpty(t, resumedID)
			rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: resumedID})
			require.NoError(t, err)
			if resumeFirst {
				require.Len(t, rows, 1)
				address := &leapmuxv1.ArtifactAddress{Ref: revision.GetRevision().GetRef(), Source: artifactMessageSource(rows[0].ID)}
				got := readArtifactTestSource(t, dispatcher, owner, address)
				assert.Equal(t, []byte("Timing\n05"), got.GetChunk())
				assert.Equal(t, resumedID, got.GetView().GetOrigin().GetAgentId())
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
	makeRevision := func(id string, base *leapmuxv1.ArtifactAddress) *leapmuxv1.ArtifactRevisionView {
		t.Helper()
		var result leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
			&leapmuxv1.PublishArtifactRequest{RequestId: id, Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
				Title: id, Source: []byte("<p>Result</p>"), Base: base}, &result)
		return &result
	}
	base := makeRevision("original", nil)
	current := makeRevision("update", testArtifactAddress(base))
	require.Equal(t, base.GetRevision().GetRef().GetArtifactId(), current.GetRevision().GetRef().GetArtifactId())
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
	_, err = removeExpiredArtifacts(t.Context(), svc.DB, svc.Queries, sqltime.NewSQLiteTime(atCutoff), nil)
	require.NoError(t, err)
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_families": 1, "artifact_revisions": 2, "artifact_snapshots": 2})
	_, err = removeExpiredArtifacts(t.Context(), svc.DB, svc.Queries, sqltime.NewSQLiteTime(atCutoff.Add(time.Millisecond)), nil)
	require.NoError(t, err)
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_families": 0, "artifact_revisions": 0, "artifact_snapshots": 0})
}
