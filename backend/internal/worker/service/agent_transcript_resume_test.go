package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/util/pathutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"modernc.org/sqlite"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestOpenAgentCopiesThePriorWorkerTranscript(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, dispatcher, writer := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, nil
	}
	workingDir := t.TempDir()
	const sourceID = "source-agent"
	const sessionID = "session-a1"
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: sourceID, WorkingDir: workingDir, AgentProvider: provider,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		ID: sourceID, AgentSessionID: sessionID,
	}))
	for _, message := range []struct {
		id      string
		source  leapmuxv1.MessageSource
		content string
	}{
		{"source-user", leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, `{"type":"user","text":"Remember HALIBUT."}`},
		{"source-answer", leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, `{"type":"assistant","text":"The answer contains HALIBUT."}`},
	} {
		_, err := svc.Queries.CreateMessage(ctx, db.CreateMessageParams{
			ID: message.id, AgentID: sourceID, AgentSessionID: sessionID,
			Source: message.source, Content: []byte(message.content),
			ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			CreatedAt:                      sqltime.NewSQLiteTime(time.Now()),
		})
		require.NoError(t, err)
	}
	_, err := svc.Queries.CloseAgent(ctx, sourceID)
	require.NoError(t, err)

	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: workingDir, AgentProvider: provider,
		},
		SessionSource: &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: sessionID},
	}, writer)
	require.Empty(t, writer.errors)
	require.Len(t, writer.responses, 1)
	var response leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &response))
	targetID := response.GetAgent().GetId()
	require.NotEmpty(t, targetID)
	assert.NotEqual(t, sourceID, targetID)
	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: targetID, Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 2, "the reopened agent keeps its prior Worker transcript")
	assert.Equal(t, []byte(`{"type":"user","text":"Remember HALIBUT."}`), rows[0].Content)
	assert.Equal(t, []byte(`{"type":"assistant","text":"The answer contains HALIBUT."}`), rows[1].Content)
}

func transcriptResumeService(t *testing.T, options ...setupOption) (*Service, testRPCDispatcher) {
	t.Helper()
	svc, dispatcher, _ := setupTestService(t, options...)
	t.Cleanup(func() { drainAllInFlight(svc) })
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, nil
	}
	return svc, dispatcher
}

func seedTranscriptSource(t *testing.T, svc *Service, id, workingDir, sessionID string, provider leapmuxv1.AgentProvider, closed bool) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: id, WorkingDir: workingDir, AgentProvider: provider,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		ID: id, AgentSessionID: sessionID,
	}))
	if closed {
		_, err := svc.Queries.CloseAgent(ctx, id)
		require.NoError(t, err)
	}
}

func openTranscriptResumeAgent(t *testing.T, dispatcher testRPCDispatcher, workingDir, sessionID string, provider leapmuxv1.AgentProvider) string {
	t.Helper()
	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: workingDir, AgentProvider: provider,
		},
		SessionSource: &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: sessionID},
	}, writer)
	require.Empty(t, writer.errors)
	require.Len(t, writer.responses, 1)
	var response leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &response))
	id := response.GetAgent().GetId()
	require.NotEmpty(t, id)
	return id
}

func TestOpenAgentDoesNotCopyUnmatchedWorkerRows(t *testing.T) {
	t.Parallel()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	for _, tc := range []struct {
		name           string
		sourceProvider leapmuxv1.AgentProvider
		otherDir       bool
		seedSource     bool
		noMessage      bool
		otherSession   bool
	}{
		{name: "external native session"},
		{name: "different provider", seedSource: true, sourceProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX},
		{name: "different working directory", seedSource: true, otherDir: true},
		{name: "different native session", seedSource: true, otherSession: true},
		{name: "closed source with no messages", seedSource: true, noMessage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher := transcriptResumeService(t)
			workingDir := t.TempDir()
			if tc.seedSource {
				sourceDir := workingDir
				if tc.otherDir {
					sourceDir = t.TempDir()
				}
				sourceProvider := provider
				if tc.sourceProvider != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
					sourceProvider = tc.sourceProvider
				}
				sourceSessionID := "session-a1"
				if tc.otherSession {
					sourceSessionID = "session-other"
				}
				seedTranscriptSource(t, svc, "source-agent", sourceDir, sourceSessionID, sourceProvider, true)
				if !tc.noMessage {
					_, err := svc.Queries.CreateMessage(t.Context(), db.CreateMessageParams{
						ID: "source-message", AgentID: "source-agent", AgentSessionID: sourceSessionID,
						Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, Content: []byte(`{"text":"private source row"}`),
						ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
						SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
						CreatedAt:                      sqltime.NewSQLiteTime(time.Now()),
					})
					require.NoError(t, err)
				}
			}
			targetID := openTranscriptResumeAgent(t, dispatcher, workingDir, "session-a1", provider)
			rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: targetID, Seq: 0})
			require.NoError(t, err)
			assert.Empty(t, rows)
		})
	}
}

func TestOpenAgentRejectsAnOpenNativeSession(t *testing.T) {
	t.Parallel()
	for _, differentDir := range []bool{false, true} {
		label := "same directory"
		if differentDir {
			label = "different directory"
		}
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher := transcriptResumeService(t)
			provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
			workingDir := t.TempDir()
			seedTranscriptSource(t, svc, "open-agent", workingDir, "session-a1", provider, false)
			requestedDir := workingDir
			if differentDir {
				requestedDir = t.TempDir()
			}
			writer := newTestWriter()
			dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir: requestedDir, AgentProvider: provider,
				},
				SessionSource: &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: "session-a1"},
			}, writer)
			if len(writer.responses) != 0 {
				t.Fatalf("OpenAgent returned %d responses for an open native session", len(writer.responses))
			}
			require.Len(t, writer.errors, 1)
			assert.Equal(t, int32(codes.FailedPrecondition), writer.errors[0].code)
			assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_TAB_CREATION_REFUSED, writer.errors[0].reason)
			assert.Contains(t, writer.errors[0].message, "already open")
			assert.Equal(t, 1, countAgentRows(t, svc), "a refused handle creates no second agent")
		})
	}
}

func TestConcurrentManualResumesClaimOneNativeSession(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	releaseStartup := make(chan struct{})
	defer close(releaseStartup)
	started := make(chan []string, 2)
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		started <- opts.AdditionalDirs
		<-releaseStartup
		return nil, nil
	}
	workingDir := t.TempDir()
	request := &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: workingDir, AdditionalDirs: []string{t.TempDir()},
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
		}, InitialMessage: new("Read this folder"),
		SessionSource: &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: "session-a1"},
	}
	first := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, request, first)
	require.Empty(t, first.errors)
	require.Len(t, first.responses, 1)
	select {
	case dirs := <-started:
		require.Equal(t, []string{pathutil.Canonicalize(request.Launch.AdditionalDirs[0])}, dirs)
	case <-time.After(30 * time.Second):
		t.Fatal("the first native startup never reached the held start function")
	}

	request.Launch.AdditionalDirs = []string{t.TempDir()}
	second := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, request, second)
	if len(second.responses) != 0 {
		t.Fatalf("a second OpenAgent returned %d responses for the held native session", len(second.responses))
	}
	require.Len(t, second.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), second.errors[0].code)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_TAB_CREATION_REFUSED, second.errors[0].reason)
	assert.Equal(t, 1, countAgentRows(t, svc))
	select {
	case <-started:
		t.Fatal("the second provider process started for a claimed native session")
	default:
	}
}

func TestPendingResumeClaimClearsOnNativeConfirmation(t *testing.T) {
	t.Parallel()
	svc, dispatcher := transcriptResumeService(t)
	workingDir := t.TempDir()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	id := openTranscriptResumeAgent(t, dispatcher, workingDir, "session-a1", provider)
	row, err := svc.Queries.GetAgentByID(t.Context(), id)
	require.NoError(t, err)
	assert.Empty(t, row.AgentSessionID, "the requested ID is not confirmed history")
	assert.Equal(t, "session-a1", row.PendingResumeSessionID)

	require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{
		ID: id, AgentSessionID: "session-a1",
	}))
	row, err = svc.Queries.GetAgentByID(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, "session-a1", row.AgentSessionID)
	assert.Empty(t, row.PendingResumeSessionID)
}

func TestFailedNativeResumeReleasesPendingClaim(t *testing.T) {
	t.Parallel()
	svc, dispatcher := transcriptResumeService(t)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("native resume refused")
	}
	workingDir := t.TempDir()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	firstID := openTranscriptResumeAgent(t, dispatcher, workingDir, "session-a1", provider)
	drainAllInFlight(svc)
	first, err := svc.Queries.GetAgentByID(t.Context(), firstID)
	require.NoError(t, err)
	assert.Empty(t, first.AgentSessionID)
	assert.Empty(t, first.PendingResumeSessionID)
	assert.Contains(t, first.StartupError, "native resume refused")

	secondID := openTranscriptResumeAgent(t, dispatcher, workingDir, "session-a1", provider)
	assert.NotEqual(t, firstID, secondID)
	retry, d, starts := manualRestartFixture(t)
	start := retry.startAgentFn
	retry.startAgentFn = svc.startAgentFn
	retryID := openTranscriptResumeAgent(t, d, workingDir, "session-a1", provider)
	drainAllInFlight(retry)
	row, err := retry.Queries.GetAgentByID(t.Context(), retryID)
	require.NoError(t, err)
	assert.Empty(t, resumeStoredSession.sessionID(retry, row))
	retry.startAgentFn = start
	require.NotNil(t, restartRPC(t, d, retryID, nil).GetRestarted())
	assert.Equal(t, []string{"session-a1"}, starts.launches())
}

func TestRestartAgentFileSelection(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("refused")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "session.jsonl")
	write := func(id string) {
		require.NoError(t, os.WriteFile(file, []byte(fmt.Sprintf(`{"type":"session","version":2,"id":%q}`, id)), 0600))
	}
	write("session-a")
	id := openTranscriptResumeAgent(t, d, dir, file, leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI)
	drainAllInFlight(svc)
	write("session-b")
	row, err := svc.Queries.GetAgentByID(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, "session-a", row.SelectedFileSessionID)
	assert.Equal(t, file, row.FailedResumeHandle)
	assert.Empty(t, storedResumeHandle(row))
	recorder := &agentIPCRecorder{}
	svc.ControlIPC = recorder
	_, err = svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: id})
	require.Error(t, err)
	assert.Zero(t, recorder.mints)
	assert.Zero(t, starts.count())
	write("session-a")
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, services agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, opts, services, func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			if err := opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: "session-a", ObservedID: "session-a", VerifiedHandle: file}); err != nil {
				return nil, err
			}
			return starts.start(ctx, opts, sink)
		})
	}
	require.NotNil(t, restartRPC(t, d, id, nil).GetRestarted())
	assert.Equal(t, []string{file}, starts.launches())
	after := requireAgentRow(t, svc, id)
	assert.Equal(t, "session-a", after.AgentSessionID)
	assert.Equal(t, file, after.ResumeHandle)
	assert.Empty(t, after.SelectedFileSessionID)
	assert.Empty(t, after.FailedResumeHandle)
	require.Error(t, svc.claimFailedResume(t.Context(), row))
}

func TestRestartAgentForkReservation(t *testing.T) {
	t.Parallel()
	svc, _ := transcriptResumeService(t, retentionDatabase(t))
	ctx := t.Context()
	dir := t.TempDir()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_PI
	seedTranscriptSource(t, svc, "source", dir, "thread-a", provider, true)
	source, err := svc.Queries.GetAgentByID(ctx, "source")
	require.NoError(t, err)
	tx, err := svc.DB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, svc.createAgentRecordWithTranscriptUsing(ctx, svc.Queries.WithTx(tx), db.CreateAgentParams{ID: "other", WorkingDir: dir, AgentProvider: provider}, "thread-a"))
	// Force immediate lock refusal on the second connection while the resume is uncommitted.
	_, err = svc.DB.ExecContext(ctx, "PRAGMA busy_timeout=0")
	require.NoError(t, err)
	released := false
	release, err := svc.holdNativeFork(ctx, source, func() { released = true })
	if release != nil {
		defer release()
	}
	require.Error(t, err, "a reader must not enter during the pending resume")
	require.True(t, released)
	require.Empty(t, svc.nativeForkReaders)
}

func TestClosingAResumedTabReleasesPendingClaim(t *testing.T) {
	t.Parallel()
	svc, dispatcher := transcriptResumeService(t)
	workingDir := t.TempDir()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	firstID := openTranscriptResumeAgent(t, dispatcher, workingDir, "session-a1", provider)
	drainAllInFlight(svc)
	_, err := svc.Queries.CloseAgent(t.Context(), firstID)
	require.NoError(t, err)
	first, err := svc.Queries.GetAgentByID(t.Context(), firstID)
	require.NoError(t, err)
	assert.Empty(t, first.PendingResumeSessionID)
	secondID := openTranscriptResumeAgent(t, dispatcher, workingDir, "session-a1", provider)
	assert.NotEqual(t, firstID, secondID)
}

func TestConfirmedNativeSessionRejectsAnotherOpenClaim(t *testing.T) {
	t.Parallel()
	svc, _ := transcriptResumeService(t)
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	seedTranscriptSource(t, svc, "confirmed-owner", t.TempDir(), "session-a1", provider, false)
	err := svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "second-owner", WorkingDir: t.TempDir(),
		AgentProvider: provider, PendingResumeSessionID: "session-a1", Resumed: 1,
	})
	require.Error(t, err, "the unique index keeps a confirmed owner exclusive")
}

func TestCopiedWorkerRowsKeepOrderMetadataAndHighWater(t *testing.T) {
	t.Parallel()
	svc, dispatcher := transcriptResumeService(t)
	workingDir := t.TempDir()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	seedTranscriptSource(t, svc, "source-agent", workingDir, "session-a1", provider, false)
	createdAt := sqltime.NewSQLiteTime(time.Date(2026, 9, 27, 0, 0, 0, 0, time.UTC))
	for _, row := range []struct {
		id, text, span, key, sessionID string
		source                         leapmuxv1.MessageSource
		landmark                       leapmuxv1.LandmarkKind
	}{
		{"source-1", "first", "span-1", "native-key-1", "session-before-clear", leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE},
		{"source-2", "second", "span-2", "native-key-2", "session-a1", leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED},
	} {
		_, err := svc.Queries.CreateMessage(t.Context(), db.CreateMessageParams{
			ID: row.id, AgentID: "source-agent", AgentSessionID: row.sessionID,
			Source: row.source, Content: []byte(row.text),
			ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			SupplementalContent:            []byte("supplement-" + row.text),
			SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			IdempotencyKey:                 row.key,
			SpanID:                         row.span,
			ParentSpanID:                   "parent-" + row.span,
			SpanType:                       "Read",
			SpanLines:                      `["line"]`,
			SpanColor:                      23,
			Depth:                          2,
			LandmarkKind:                   workerdb.OptionalStorageEnum(row.landmark),
			CreatedAt:                      createdAt,
		})
		require.NoError(t, err)
	}
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE messages SET supplemental_revision = 7 WHERE id = ?", "source-1")
	require.NoError(t, err)
	_, err = svc.Queries.CloseAgent(t.Context(), "source-agent")
	require.NoError(t, err)

	targetID := openTranscriptResumeAgent(t, dispatcher, workingDir, "session-a1", provider)
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: targetID, Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for i, row := range rows {
		assert.Equal(t, int64(i+1), row.Seq)
		assert.Equal(t, targetID+":"+strconv.Itoa(i+1), row.ID)
		wantSessionID := "session-a1"
		if i == 0 {
			wantSessionID = "session-before-clear"
		}
		assert.Equal(t, wantSessionID, row.AgentSessionID)
		assert.Equal(t, createdAt, row.CreatedAt)
		assert.Equal(t, int64(2), row.Depth)
		assert.Equal(t, "parent-span-"+strconv.Itoa(i+1), row.ParentSpanID)
		assert.Equal(t, "Read", row.SpanType)
		assert.Equal(t, `["line"]`, row.SpanLines)
		assert.Equal(t, int64(23), row.SpanColor)
	}
	assert.Equal(t, []byte("first"), rows[0].Content)
	assert.Equal(t, []byte("supplement-first"), rows[0].SupplementalContent)
	assert.Equal(t, "native-key-1", rows[0].IdempotencyKey)
	assert.Equal(t, int64(7), rows[0].SupplementalRevision)
	assert.Equal(t, "span-1", rows[0].SpanID)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
	assert.Equal(t, []byte("second"), rows[1].Content)
	assert.Equal(t, "native-key-2", rows[1].IdempotencyKey)

	seq, err := svc.Queries.CreateMessage(t.Context(), db.CreateMessageParams{
		ID: "new-turn", AgentID: targetID, AgentSessionID: "session-a1",
		Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, Content: []byte("next"),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		CreatedAt:                      createdAt,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(3), seq, "the next message follows the copied tail")

	_, err = deleteClosedAgentsBefore(t.Context(), svc.Queries, sqltime.SQLiteNullTimeOf(time.Now().Add(time.Hour)))
	require.NoError(t, err)
	_, err = svc.Queries.GetAgentByID(t.Context(), "source-agent")
	assert.ErrorIs(t, err, sql.ErrNoRows)
	retained, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: targetID, Seq: 0})
	require.NoError(t, err)
	assert.Len(t, retained, 3, "deleting the old tab does not delete the new transcript")
}

func TestResumeAfterWorkerRetentionStillOpens(t *testing.T) {
	t.Parallel()
	svc, dispatcher := transcriptResumeService(t)
	workingDir := t.TempDir()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	seedTranscriptSource(t, svc, "source-agent", workingDir, "session-a1", provider, true)
	_, err := svc.Queries.CreateMessage(t.Context(), db.CreateMessageParams{
		ID: "source-message", AgentID: "source-agent", AgentSessionID: "session-a1",
		Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, Content: []byte("saved before retention"),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		CreatedAt:                      sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)
	_, err = deleteClosedAgentsBefore(t.Context(), svc.Queries, sqltime.SQLiteNullTimeOf(time.Now().Add(time.Hour)))
	require.NoError(t, err)
	_, err = svc.Queries.GetAgentByID(t.Context(), "source-agent")
	require.ErrorIs(t, err, sql.ErrNoRows)

	targetID := openTranscriptResumeAgent(t, dispatcher, workingDir, "session-a1", provider)
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: targetID, Seq: 0})
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestRepeatedResumeCopiesTheNewestClosedTranscript(t *testing.T) {
	t.Parallel()
	svc, dispatcher := transcriptResumeService(t)
	workingDir := t.TempDir()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	seedTranscriptSource(t, svc, "original", workingDir, "session-a1", provider, false)
	_, err := svc.Queries.CreateMessage(t.Context(), db.CreateMessageParams{
		ID: "original-message", AgentID: "original", AgentSessionID: "session-a1",
		Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, Content: []byte("first"),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		CreatedAt:                      sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)
	_, err = svc.Queries.CloseAgent(t.Context(), "original")
	require.NoError(t, err)

	firstReopen := openTranscriptResumeAgent(t, dispatcher, workingDir, "session-a1", provider)
	require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{
		ID: firstReopen, AgentSessionID: "session-a1",
	}))
	_, err = svc.Queries.CreateMessage(t.Context(), db.CreateMessageParams{
		ID: "second-message", AgentID: firstReopen, AgentSessionID: "session-a1",
		Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, Content: []byte("second"),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		CreatedAt:                      sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)
	_, err = svc.Queries.CloseAgent(t.Context(), firstReopen)
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET closed_at = ? WHERE id = ?", "2026-01-01T00:00:00.000Z", "original")
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET closed_at = ? WHERE id = ?", "2026-01-02T00:00:00.000Z", firstReopen)
	require.NoError(t, err)
	seedTranscriptSource(t, svc, "empty-newer", workingDir, "session-a1", provider, true)
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET closed_at = ? WHERE id = ?", "2026-01-03T00:00:00.000Z", "empty-newer")
	require.NoError(t, err)

	secondReopen := openTranscriptResumeAgent(t, dispatcher, workingDir, "session-a1", provider)
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: secondReopen, Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, secondReopen+":1", rows[0].ID)
	assert.Equal(t, secondReopen+":2", rows[1].ID)
	assert.Equal(t, []byte("first"), rows[0].Content)
	assert.Equal(t, []byte("second"), rows[1].Content)
}

func TestResumeCopyFailureRollsBackTheNewAgent(t *testing.T) {
	t.Parallel()
	svc, _ := transcriptResumeService(t)
	workingDir := t.TempDir()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	seedTranscriptSource(t, svc, "source-agent", workingDir, "session-a1", provider, false)
	_, err := svc.Queries.CreateMessage(t.Context(), db.CreateMessageParams{
		ID: "source-message", AgentID: "source-agent", AgentSessionID: "session-a1",
		Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, Content: []byte("first"),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		CreatedAt:                      sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)
	_, err = svc.Queries.CloseAgent(t.Context(), "source-agent")
	require.NoError(t, err)
	seedTranscriptSource(t, svc, "collision-owner", workingDir, "other-session", provider, false)
	_, err = svc.Queries.CreateMessage(t.Context(), db.CreateMessageParams{
		ID: "target:1", AgentID: "collision-owner", AgentSessionID: "other-session",
		Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, Content: []byte("collision"),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		CreatedAt:                      sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)

	err = svc.createAgentRecordWithTranscript(t.Context(), db.CreateAgentParams{
		ID: "target", WorkingDir: workingDir,
		AgentProvider: provider, Resumed: 1,
	}, "session-a1")
	require.Error(t, err)
	assert.ErrorContains(t, err, "copy the prior Worker transcript")
	_, err = svc.Queries.GetAgentByID(t.Context(), "target")
	assert.ErrorIs(t, err, sql.ErrNoRows, "a failed copy removes the uncommitted target")
	oldRows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: "source-agent", Seq: 0})
	require.NoError(t, err)
	assert.Len(t, oldRows, 1, "a failed copy leaves the source intact")
}

func TestEmbeddedNotificationJournalSurvivesRootNestedAndRepeatedResume(t *testing.T) {
	t.Parallel()
	svc, _ := transcriptResumeService(t)
	workingDir := t.TempDir()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	seedTranscriptSource(t, svc, "journal-old-root", workingDir, "native-root", provider, false)
	seedArchivedChildForResume(t, svc, "journal-old-root", "journal-old-root", "journal-old-child", "first", 1, bgtask.StatusSucceeded)
	seedArchivedChildForResume(t, svc, "journal-old-root", "journal-old-child", "journal-old-nested", "second", 2, bgtask.StatusSucceeded)
	root := newTestRootOutputSink(t, svc.Output, "journal-old-root", provider)
	child := root.ChildSink("journal-old-child")
	nested := child.ChildSink("journal-old-nested")
	content := agent.MessageContent{
		Original: []byte(" {\"type\":\"system\",\"text\":\"한😀\"}\n"), IdempotencyKey: "same-native-key",
		Supplemental: []byte(` {"provider_extra":0} `), Metadata: []byte(` {"duration_ms":0} `), Completion: agent.MessageCompletionInterrupted,
	}
	oldIDs := map[string]string{"root": "journal-old-root", "first-span": "journal-old-child", "second-span": "journal-old-nested"}
	for _, participant := range []struct {
		sink    agent.ProviderServices
		session string
	}{
		{root, "native-root"}, {child, "native-child"}, {nested, "native-nested"},
	} {
		participant.sink.UpdateSessionID(participant.session)
		participant.sink.SetTurnState(agent.TurnState{Active: true}, 1)
		captured := agent.CaptureTranscript(participant.sink, content, agent.SpanInfo{})
		participant.sink.SetTurnState(agent.TurnState{}, 2)
		_, err := captured.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
		require.NoError(t, err)
	}
	previous := make(map[string]db.Message)
	for key, id := range oldIDs {
		row, err := svc.Queries.GetLatestMessageByAgentID(t.Context(), id)
		require.NoError(t, err)
		previous[key] = row
		_, err = svc.Queries.CloseAgent(t.Context(), id)
		require.NoError(t, err)
	}
	for iteration, target := range []string{"journal-first-resume", "journal-second-resume"} {
		require.NoError(t, svc.createAgentRecordWithTranscript(t.Context(), db.CreateAgentParams{
			ID: target, WorkingDir: workingDir, AgentProvider: provider, Resumed: 1,
		}, "native-root"))
		require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: target, AgentSessionID: "native-root"}))
		descendants, err := svc.Queries.ListAgentDescendantsForResume(t.Context(), sql.NullString{String: target, Valid: true})
		require.NoError(t, err)
		require.Len(t, descendants, 2)
		currentIDs := map[string]string{"root": target}
		for _, descendant := range descendants {
			row, err := svc.Queries.GetAgentByID(t.Context(), descendant.ID)
			require.NoError(t, err)
			currentIDs[row.SpawnSpanID] = row.ID
		}
		resumedRoot := newTestRootOutputSink(t, svc.Output, target, provider)
		for key, currentID := range currentIDs {
			row, err := svc.Queries.GetLatestMessageByAgentID(t.Context(), currentID)
			require.NoError(t, err)
			prior := previous[key]
			assert.Equal(t, prior.SupplementalContent, row.SupplementalContent)
			assert.Equal(t, prior.SupplementalContentCompression, row.SupplementalContentCompression)
			assert.Equal(t, prior.SupplementalRevision, row.SupplementalRevision)
			assert.Equal(t, prior.AgentSessionID, row.AgentSessionID)
			assert.Equal(t, prior.TranscriptOnly, row.TranscriptOnly)
			assert.Equal(t, prior.Completion, row.Completion)
			entries := readStoredNotificationEntries(t, row)
			assert.Len(t, entries, 1)
			if len(entries) == 1 {
				assertNotificationEntryIdentity(t, provider, content, row, entries[0])
				assert.True(t, row.TranscriptOnly)
			}
			var replaySink = resumedRoot
			if key != "root" {
				replaySink = resumedRoot.ChildSink(currentID)
			}
			replay := agent.CaptureTranscript(replaySink, content, agent.SpanInfo{})
			broadcast, err := replay.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
			require.NoError(t, err)
			assert.False(t, broadcast)
			after, err := svc.Queries.GetLatestMessageByAgentID(t.Context(), currentID)
			require.NoError(t, err)
			assert.Equal(t, row, after)
			previous[key] = row
			_, err = svc.Queries.CloseAgent(t.Context(), currentID)
			require.NoError(t, err)
		}
		// Fixed dates make the second resume choose this source without a clock wait.
		_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET closed_at = ? WHERE id = ?",
			"2026-01-0"+strconv.Itoa(iteration+2)+"T00:00:00.000Z", target)
		require.NoError(t, err)
		if iteration == 0 {
			_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET closed_at = ? WHERE id = ?", "2026-01-01T00:00:00.000Z", "journal-old-root")
			require.NoError(t, err)
		}
	}
}

func TestResumeSelectsTheNewestReceiptOnlyTree(t *testing.T) {
	t.Parallel()
	for _, childOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("child_only=%t", childOnly), func(t *testing.T) {
			t.Parallel()
			svc, dispatcher := transcriptResumeService(t)
			ctx := t.Context()
			workingDir := t.TempDir()
			const nativeSessionID = "native-root"
			const childSessionID = "native-child"
			provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE

			seedTranscriptSource(t, svc, "old-with-message", workingDir, nativeSessionID, provider, false)
			_, err := svc.Queries.CreateMessage(ctx, db.CreateMessageParams{
				ID: "old-answer", AgentID: "old-with-message", AgentSessionID: nativeSessionID,
				Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, Content: []byte(`{"type":"assistant"}`),
				ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
				SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
				CreatedAt:                      sqltime.NewSQLiteTime(nowMillis()),
			})
			require.NoError(t, err)
			_, err = svc.Queries.CloseAgent(ctx, "old-with-message")
			require.NoError(t, err)

			const rootID = "receipt-root"
			const childID = "receipt-child"
			seedTranscriptSource(t, svc, rootID, workingDir, nativeSessionID, provider, false)
			require.NoError(t, svc.Queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
				ID: childID, ParentAgentID: sql.NullString{String: rootID, Valid: true},
				SpawnSpanID: "receipt-only-spawn", WorkingDir: workingDir, AgentProvider: provider,
			}))
			require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: childID, AgentSessionID: childSessionID}))
			_, err = svc.Queries.RecordMessageRetraction(ctx, db.RecordMessageRetractionParams{
				AgentID: childID, AgentSessionID: childSessionID, IdempotencyKey: "child-evicted",
			})
			require.NoError(t, err)
			if !childOnly {
				_, err = svc.Queries.RecordMessageRetraction(ctx, db.RecordMessageRetractionParams{
					AgentID: rootID, AgentSessionID: nativeSessionID, IdempotencyKey: "root-evicted",
				})
				require.NoError(t, err)
			}
			for _, id := range []string{childID, rootID} {
				_, err = svc.Queries.CloseAgent(ctx, id)
				require.NoError(t, err)
			}

			resumedID := openTranscriptResumeAgent(t, dispatcher, workingDir, nativeSessionID, provider)
			rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: resumedID})
			require.NoError(t, err)
			assert.Empty(t, rows, "the newest tree owns the eviction receipts")
			children, err := svc.Queries.ListAgentDescendantsForResume(ctx, sql.NullString{String: resumedID, Valid: true})
			require.NoError(t, err)
			require.Len(t, children, 1)
			clonedChild, err := svc.Queries.GetAgentByID(ctx, children[0].ID)
			require.NoError(t, err)
			assert.Equal(t, "receipt-only-spawn", clonedChild.SpawnSpanID)
			assert.Equal(t, childSessionID, clonedChild.AgentSessionID)
			rootReceipt, err := svc.Queries.HasMessageRetraction(ctx, db.HasMessageRetractionParams{
				AgentID: resumedID, AgentSessionID: nativeSessionID, IdempotencyKey: "root-evicted",
			})
			require.NoError(t, err)
			assert.Equal(t, !childOnly, rootReceipt)

			replays := []db.CreateMessageParams{
				{AgentID: clonedChild.ID, AgentSessionID: childSessionID, IdempotencyKey: "child-evicted"},
			}
			if !childOnly {
				replays = append(replays, db.CreateMessageParams{AgentID: resumedID, AgentSessionID: nativeSessionID, IdempotencyKey: "root-evicted"})
			}
			for _, replay := range replays {
				replay.ID = replay.AgentID + "-replay"
				replay.Source = leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT
				replay.Content = []byte(`{"type":"assistant"}`)
				replay.ContentCompression = leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE
				replay.CreatedAt = sqltime.NewSQLiteTime(nowMillis())
				_, err = createMessageRow(ctx, svc.Queries, replay)
				assert.ErrorIs(t, err, sql.ErrNoRows, "the copied receipt suppresses redelivery")
			}
		})
	}
}

func TestArtifactDiscoveryBeforeOrAfterCloneSurvivesSecondResume(t *testing.T) {
	t.Parallel()
	for _, beforeResume := range []bool{true, false} {
		name := "discovery on first resume"
		if beforeResume {
			name = "discovery before first resume"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher := transcriptResumeService(t)
			owner := artifactTestCaller(t, svc)
			workingDir := t.TempDir()
			const agentID, sessionID, source = "original", "session-a1", "Timing\n005"
			provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
			seedTranscriptSource(t, svc, agentID, workingDir, sessionID, provider, false)
			original := seedArtifactMessage(t, svc, agentID, "artifact-origin")
			_, err := svc.Queries.CloseAgent(t.Context(), agentID)
			require.NoError(t, err)
			discover := func(row db.Message) *leapmuxv1.ArtifactRevisionView {
				t.Helper()
				var result leapmuxv1.DiscoverArtifactsResponse
				callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure,
					discoverArtifactRequest(row, testDiscoveryCSV("md:v1:0:0:20", source)), &result)
				require.Len(t, result.GetBlocks(), 1)
				require.NotNil(t, result.GetBlocks()[0].GetView())
				return result.GetBlocks()[0].GetView()
			}
			var saved *leapmuxv1.ArtifactRevisionView
			if beforeResume {
				saved = discover(original)
			}
			first := openTranscriptResumeAgent(t, dispatcher, workingDir, sessionID, provider)
			require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: first, AgentSessionID: sessionID}))
			resumed, err := svc.Queries.GetMessageByAgentIDAndSeq(t.Context(), db.GetMessageByAgentIDAndSeqParams{AgentID: first, Seq: original.Seq})
			require.NoError(t, err)
			assert.Equal(t, original.ID, resumed.ArtifactOriginalMessageID)
			assert.Equal(t, storedArtifactFingerprint(original), storedArtifactFingerprint(resumed))
			if !beforeResume {
				saved = discover(resumed)
			}
			originalRef := &leapmuxv1.ArtifactAddress{Ref: saved.GetRevision().GetRef(), Source: artifactMessageSource(original.ID)}
			assert.Equal(t, source, string(readArtifactTestSource(t, dispatcher, owner, originalRef).GetChunk()))
			firstRef := &leapmuxv1.ArtifactAddress{Ref: saved.GetRevision().GetRef(), Source: artifactMessageSource(resumed.ID)}
			assert.Equal(t, source, string(readArtifactTestSource(t, dispatcher, owner, firstRef).GetChunk()))
			_, err = svc.Queries.CloseAgent(t.Context(), first)
			require.NoError(t, err)
			_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET closed_at = ? WHERE id = ?",
				"2026-01-01T00:00:00.000Z", agentID)
			require.NoError(t, err)
			_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET closed_at = ? WHERE id = ?",
				"2026-01-02T00:00:00.000Z", first)
			require.NoError(t, err)
			second := openTranscriptResumeAgent(t, dispatcher, workingDir, sessionID, provider)
			again, err := svc.Queries.GetMessageByAgentIDAndSeq(t.Context(), db.GetMessageByAgentIDAndSeqParams{AgentID: second, Seq: original.Seq})
			require.NoError(t, err)
			assert.Equal(t, original.ID, again.ArtifactOriginalMessageID)
			secondRef := &leapmuxv1.ArtifactAddress{Ref: saved.GetRevision().GetRef(), Source: artifactMessageSource(again.ID)}
			got := readArtifactTestSource(t, dispatcher, owner, secondRef)
			assert.Equal(t, source, string(got.GetChunk()))
			assert.Equal(t, second, got.GetView().GetOrigin().GetAgentId())
			assert.True(t, proto.Equal(saved.GetRevision().GetRef(), discover(again).GetRevision().GetRef()))
			assertArtifactTableCounts(t, svc, map[string]int{"artifact_revisions": 1, "artifact_message_refs": 3})
		})
	}
}

func TestRestartAgentForkReservationBothKeys(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"reader first", "ordinary commit", "ordinary rollback", "manual reclaim", "newer closed", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			svc, _ := transcriptResumeService(t, retentionDatabase(t))
			ctx := t.Context()
			dir := t.TempDir()
			const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI
			seedTranscriptSource(t, svc, "source", dir, "thread-a", provider, false)
			file := filepath.Join(dir, "prior.jsonl")
			require.NoError(t, svc.Queries.UpdateAgentSessionHandle(ctx, db.UpdateAgentSessionHandleParams{ID: "source", ResumeHandle: file}))
			_, err := svc.Queries.CloseAgent(ctx, "source")
			require.NoError(t, err)
			source := requireAgentRow(t, svc, "source")
			other := db.CreateAgentParams{ID: "other", WorkingDir: dir, AgentProvider: provider, SelectedFileSessionID: "thread-a"}
			alias := filepath.Join(dir, "other.jsonl")
			if mode == "ordinary commit" || mode == "ordinary rollback" {
				tx, err := svc.DB.BeginTx(ctx, nil)
				require.NoError(t, err)
				defer func() { _ = tx.Rollback() }()
				require.NoError(t, svc.createAgentRecordWithTranscriptUsing(ctx, svc.Queries.WithTx(tx), other, alias))
				if mode == "ordinary commit" {
					require.NoError(t, tx.Commit())
				} else {
					require.NoError(t, tx.Rollback())
				}
			} else {
				require.NoError(t, svc.createAgentRecordWithTranscript(ctx, other, alias))
				require.NoError(t, svc.Queries.SetAgentStartupError(ctx, db.SetAgentStartupErrorParams{ID: "other", StartupError: "refused"}))
			}
			if mode == "manual reclaim" {
				require.NoError(t, svc.claimFailedResume(ctx, requireAgentRow(t, svc, "other")))
			}
			if mode == "newer closed" {
				seedTranscriptSource(t, svc, "newer", dir, "thread-a", provider, true)
				require.ErrorIs(t, svc.claimFailedResume(ctx, requireAgentRow(t, svc, "other")), errResumeChanged)
				assert.Equal(t, alias, requireAgentRow(t, svc, "other").FailedResumeHandle)
			}
			if mode == "cancel" {
				stopped, cancel := context.WithCancel(ctx)
				cancel()
				ctx = stopped
			}
			releases := 0
			release, err := svc.holdNativeFork(ctx, source, func() { releases++ })
			if mode == "reader first" || mode == "ordinary rollback" {
				require.NoError(t, err)
				require.Len(t, svc.nativeForkReaders, 2)
				if mode == "reader first" {
					pending := requireAgentRow(t, svc, "other")
					require.Error(t, svc.claimFailedResume(ctx, pending))
					for i, key := range []string{file, "thread-a"} {
						params := db.CreateAgentParams{ID: fmt.Sprintf("conflict-%d", i), WorkingDir: dir, AgentProvider: provider}
						require.Error(t, svc.createAgentRecordWithTranscript(ctx, params, key))
					}
					release()
					require.NoError(t, svc.claimFailedResume(ctx, pending))
				}
				release()
			} else {
				require.Error(t, err)
				assert.Nil(t, release)
			}
			assert.Equal(t, 1, releases)
			assert.Empty(t, svc.nativeForkReaders)
		})
	}
}

func useRestartSQLiteConnections(t *testing.T, svc *Service, install func(any) error) {
	t.Helper()
	ctx := testutil.WallClockContext(t)
	count := svc.DB.Stats().MaxOpenConnections
	svc.DB.SetMaxIdleConns(count)
	var connections []*sql.Conn
	defer func() {
		for _, conn := range connections {
			require.NoError(t, conn.Close())
		}
	}()
	for range count {
		conn, err := svc.DB.Conn(ctx)
		require.NoError(t, err)
		connections = append(connections, conn)
		require.NoError(t, conn.Raw(install))
	}
}

func holdResumeClaimCommit(t *testing.T, svc *Service, id string, abort bool, entered chan<- struct{}, release <-chan struct{}) {
	t.Helper()
	ctx := testutil.WallClockContext(t)
	var rowID int64
	require.NoError(t, svc.DB.QueryRowContext(ctx, "SELECT rowid FROM agents WHERE id = ?", id).Scan(&rowID))
	var armed atomic.Bool
	armed.Store(true)
	// The restart can acquire any pooled connection, so observe the claim on all of them.
	useRestartSQLiteConnections(t, svc, func(raw any) error {
		hooks := raw.(sqlite.HookRegisterer)
		claimed := false
		hooks.RegisterPreUpdateHook(func(update sqlite.SQLitePreUpdateData) {
			if update.TableName == "agents" && update.OldRowID == rowID && update.NewRowID == rowID && armed.CompareAndSwap(true, false) {
				claimed = true
			}
		})
		hooks.RegisterCommitHook(func() int32 {
			if !claimed {
				return 0
			}
			claimed = false
			close(entered)
			<-release
			if abort {
				return 1
			}
			return 0
		})
		return nil
	})
}

func restartFileSelectionRequest(dir, handle string) *leapmuxv1.OpenAgentRequest {
	return &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: dir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI,
		},
		SessionSource: &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: handle},
	}
}

func writeRestartSessionFile(t *testing.T, dir, name, session string) string {
	t.Helper()
	file := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(file, []byte(fmt.Sprintf("{\"type\":\"session\",\"version\":2,\"id\":%q}\n", session)), 0600))
	return file
}

func TestRestartAgentForkReservationAgainstPublicResume(t *testing.T) {
	t.Parallel()
	for _, mode := range []struct {
		name                   string
		restart, abort, cancel bool
	}{
		{name: "ordinary commit"},
		{name: "ordinary rollback", abort: true},
		{name: "ordinary cancel fork", cancel: true},
		{name: "manual commit", restart: true},
		{name: "manual commit failure", restart: true, abort: true},
		{name: "manual cancel fork", restart: true, cancel: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			svc, d := transcriptResumeService(t, retentionDatabase(t))
			const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI
			const nativeID = "thread-a"
			dir := t.TempDir()
			file := writeRestartSessionFile(t, dir, "target.jsonl", nativeID)
			sourceFile := writeRestartSessionFile(t, dir, "source.jsonl", nativeID)
			seedTranscriptSource(t, svc, "source", dir, nativeID, provider, false)
			require.NoError(t, svc.Queries.UpdateAgentSessionHandle(ctx, db.UpdateAgentSessionHandleParams{ID: "source", ResumeHandle: sourceFile}))
			_, err := svc.Queries.CloseAgent(ctx, "source")
			require.NoError(t, err)
			source := requireAgentRow(t, svc, "source")
			var pendingID string
			if mode.restart {
				svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
					return nil, assert.AnError
				}
				pendingID = openTranscriptResumeAgent(t, d, dir, file, provider)
				drainAllInFlight(svc)
				require.Equal(t, file, requireAgentRow(t, svc, pendingID).FailedResumeHandle)
			}
			launched := make(chan string, 1)
			svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
				launched <- opts.Session.ResumeID()
				if !mode.restart {
					return nil, nil
				}
				return svc.Agents.StartAgentWith(ctx, opts, sink, func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
					if err := opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: nativeID, ObservedID: nativeID, VerifiedHandle: file}); err != nil {
						return nil, err
					}
					return &recoveryAgent{agentID: opts.AgentID, stopped: make(chan struct{}), turnSink: sink}, nil
				})
			}
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			if mode.restart {
				holdResumeClaimCommit(t, svc, pendingID, mode.abort, entered, release)
			} else {
				svc.commitCreationFn = func(tx *sql.Tx) error {
					close(entered)
					<-release
					if mode.abort {
						return assert.AnError
					}
					return tx.Commit()
				}
			}
			resumed := newTestWriter()
			resumeDone := make(chan struct{})
			go func() {
				defer close(resumeDone)
				if mode.restart {
					dispatchWithContext(d, ctx, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: pendingID}, resumed)
				} else {
					dispatchWithContext(d, ctx, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, restartFileSelectionRequest(dir, file), resumed)
				}
			}()
			defer func() { unblock(); testutil.Receive(t, resumeDone, "resume RPC completion") }()
			testutil.Receive(t, entered, "uncommitted resume claim")
			var releases atomic.Int32
			type forkResult struct {
				release func()
				err     error
			}
			forkDone := make(chan forkResult, 1)
			forkCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			go func() {
				releaseInput, err := svc.InputQueue.HoldForkSource(forkCtx, source.ID)
				if err != nil {
					forkDone <- forkResult{err: err}
					return
				}
				release, err := svc.holdNativeFork(forkCtx, source, func() {
					releaseInput()
					releases.Add(1)
				})
				forkDone <- forkResult{release, err}
			}()
			testutil.RequireEventually(t, func() bool {
				if len(forkDone) > 0 {
					return true
				}
				svc.nativeForkMu.Lock()
				defer svc.nativeForkMu.Unlock()
				return svc.nativeSessionHeldForForkLocked(provider, nativeID) &&
					svc.nativeSessionHeldForForkLocked(provider, sourceFile) &&
					svc.DB.Stats().InUse >= 2
			}, "fork registers both keys and waits on a second connection")
			select {
			case result := <-forkDone:
				if result.release != nil {
					result.release()
				}
				t.Fatalf("fork completed before the writer settled: %v", result.err)
			default:
			}
			require.Empty(t, launched, "no native launch while the claim is uncommitted")
			if mode.cancel {
				cancel()
			}
			unblock()
			result := testutil.Receive(t, forkDone, "fork ownership check")
			switch {
			case mode.cancel:
				require.ErrorIs(t, result.err, context.Canceled)
				require.Nil(t, result.release)
			case mode.abort:
				require.NoError(t, result.err)
				require.NotNil(t, result.release)
				require.Zero(t, releases.Load())
				result.release()
				result.release()
			default:
				require.ErrorContains(t, result.err, "newer tab")
				require.Nil(t, result.release)
			}
			assert.EqualValues(t, 1, releases.Load())
			svc.nativeForkMu.Lock()
			assert.Empty(t, svc.nativeForkReaders)
			svc.nativeForkMu.Unlock()
			testutil.Receive(t, resumeDone, "resume RPC result")
			drainAllInFlight(svc)
			if mode.abort {
				require.Len(t, resumed.errors, 1)
				assert.Empty(t, launched)
				if mode.restart {
					assert.Equal(t, file, requireAgentRow(t, svc, pendingID).FailedResumeHandle)
				}
			} else {
				require.Empty(t, resumed.errors)
				require.Len(t, resumed.responses, 1)
				assert.Equal(t, file, testutil.Receive(t, launched, "winning native launch"))
				assert.Empty(t, launched)
			}
		})
	}
}

func TestRestartAgentFileSelectionRequiresOriginalProof(t *testing.T) {
	t.Parallel()
	svc, d := transcriptResumeService(t, retentionDatabase(t))
	dir := t.TempDir()
	file := filepath.Join(dir, "missing-header.jsonl")
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI
	var calls atomic.Int32
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		calls.Add(1)
		return nil, assert.AnError
	}
	id := openTranscriptResumeAgent(t, d, dir, file, provider)
	drainAllInFlight(svc)
	row := requireAgentRow(t, svc, id)
	require.Equal(t, file, row.FailedResumeHandle)
	require.Empty(t, row.SelectedFileSessionID)
	require.Empty(t, storedResumeHandle(row))
	assert.EqualValues(t, 1, calls.Load(), "a missing file still reached the original provider launch")
	writeRestartSessionFile(t, dir, "missing-header.jsonl", "surprise")
	recorder := &agentIPCRecorder{}
	svc.ControlIPC = recorder
	retry := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: id}, retry)
	require.Len(t, retry.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), retry.errors[0].code)
	assert.Zero(t, recorder.mints)
	assert.EqualValues(t, 1, calls.Load())
	assert.Equal(t, row.FailedResumeHandle, requireAgentRow(t, svc, id).FailedResumeHandle)
	answer := listAgentSessions(t, d, newTestWriter(), provider, dir)
	assert.Empty(t, answer.GetSessions(), "the failed selection is private Worker evidence")
}

func TestRestartAgentFileSelectionRacesTokenOpen(t *testing.T) {
	t.Parallel()
	for _, fileFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("file first %v", fileFirst), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			svc, d := transcriptResumeService(t, retentionDatabase(t))
			dir := t.TempDir()
			const nativeID = "thread-a"
			const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI
			file := writeRestartSessionFile(t, dir, "selected.jsonl", nativeID)
			svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
				return nil, assert.AnError
			}
			id := openTranscriptResumeAgent(t, d, dir, file, provider)
			drainAllInFlight(svc)
			row := requireAgentRow(t, svc, id)
			require.Equal(t, nativeID, row.SelectedFileSessionID)
			require.Equal(t, file, row.FailedResumeHandle)
			require.Empty(t, storedResumeHandle(row))
			assert.Empty(t, listAgentSessions(t, d, newTestWriter(), provider, dir).GetSessions())
			for _, key := range []string{file, nativeID} {
				open, err := svc.Queries.HasOpenAgentForNativeSession(ctx, db.HasOpenAgentForNativeSessionParams{AgentProvider: provider, SessionID: key})
				require.NoError(t, err)
				assert.False(t, open)
			}
			launches := make(chan string, 2)
			svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
				launches <- opts.Session.ResumeID()
				if opts.AgentID != id {
					return nil, nil
				}
				return svc.Agents.StartAgentWith(ctx, opts, sink, func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
					if err := opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: nativeID, ObservedID: nativeID, VerifiedHandle: file}); err != nil {
						return nil, err
					}
					return &recoveryAgent{agentID: opts.AgentID, stopped: make(chan struct{}), turnSink: sink}, nil
				})
			}
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			if fileFirst {
				holdResumeClaimCommit(t, svc, id, false, entered, release)
			} else {
				svc.commitCreationFn = func(tx *sql.Tx) error {
					close(entered)
					<-release
					return tx.Commit()
				}
			}
			invoke := func(fileClaim bool) (*testResponseWriter, <-chan struct{}) {
				writer, done := newTestWriter(), make(chan struct{})
				go func() {
					defer close(done)
					if fileClaim {
						dispatchWithContext(d, ctx, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: id}, writer)
					} else {
						dispatchWithContext(d, ctx, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, restartFileSelectionRequest(dir, nativeID), writer)
					}
				}()
				return writer, done
			}
			winner, winnerDone := invoke(fileFirst)
			defer func() { unblock(); testutil.Receive(t, winnerDone, "winning claim completion") }()
			testutil.Receive(t, entered, "first claim waiting to commit")
			loser, loserDone := invoke(!fileFirst)
			defer func() { unblock(); testutil.Receive(t, loserDone, "competing claim completion") }()
			testutil.RequireEventually(t, func() bool { return svc.DB.Stats().InUse >= 2 }, "the competing claim reaches a separate connection")
			assert.Empty(t, launches)
			unblock()
			testutil.Receive(t, winnerDone, "winning claim RPC")
			testutil.Receive(t, loserDone, "refused claim RPC")
			drainAllInFlight(svc)
			require.Empty(t, winner.errors)
			require.Len(t, winner.responses, 1)
			require.Len(t, loser.errors, 1)
			assert.Equal(t, int32(codes.FailedPrecondition), loser.errors[0].code)
			assert.Empty(t, loser.responses)
			wantHandle := nativeID
			if fileFirst {
				wantHandle = file
			}
			assert.Equal(t, wantHandle, testutil.Receive(t, launches, "winning native launch"))
			assert.Empty(t, launches)
		})
	}
}

func TestRestartAgentForkReservationReaderFirstRefusesPublicResumes(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	svc, d := transcriptResumeService(t, retentionDatabase(t))
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI
	const nativeID = "thread"
	dir := t.TempDir()
	sourceFile := writeRestartSessionFile(t, dir, "source.jsonl", nativeID)
	selectedFile := writeRestartSessionFile(t, dir, "selected.jsonl", nativeID)
	seedTranscriptSource(t, svc, "source", dir, nativeID, provider, false)
	require.NoError(t, svc.Queries.UpdateAgentSessionHandle(ctx, db.UpdateAgentSessionHandleParams{ID: "source", ResumeHandle: sourceFile}))
	_, err := svc.Queries.CloseAgent(ctx, "source")
	require.NoError(t, err)
	source := requireAgentRow(t, svc, "source")
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, assert.AnError
	}
	failed := openTranscriptResumeAgent(t, d, dir, selectedFile, provider)
	drainAllInFlight(svc)
	claims := make(chan string, 4)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		claims <- "unexpected provider launch"
		return nil, nil
	}
	var released atomic.Int32
	releaseInput, err := svc.InputQueue.HoldForkSource(ctx, source.ID)
	require.NoError(t, err)
	release, err := svc.holdNativeFork(ctx, source, func() {
		releaseInput()
		released.Add(1)
	})
	require.NoError(t, err)
	defer release()
	for _, handle := range []string{sourceFile, selectedFile, nativeID} {
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, restartFileSelectionRequest(dir, handle), w)
		require.Len(t, w.errors, 1, handle)
		assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code, handle)
		assert.Empty(t, w.responses)
	}
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: failed}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
	assert.Empty(t, w.responses)
	assert.Equal(t, selectedFile, requireAgentRow(t, svc, failed).FailedResumeHandle)
	assert.Zero(t, released.Load())
	drainAllInFlight(svc)
	assert.Empty(t, claims)
	release()
	assert.EqualValues(t, 1, released.Load())
	assert.Empty(t, svc.nativeForkReaders)
	opened := openTranscriptResumeAgent(t, d, dir, nativeID, provider)
	assert.NotEqual(t, failed, opened)
	testutil.Receive(t, claims, "native launch after the fork releases")
}

// A new table with a session of an agent must decide whether a copy of the transcript takes it.
func TestCloneAgentTranscript_CopiesEverySessionTable(t *testing.T) {
	t.Parallel()
	// seeds has an INSERT for each table that a copy takes.
	seeds := map[string]string{
		"messages": `INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, supplemental_content_compression, created_at)
			VALUES ('m1', 'source', 1, 'session-a1', 1, 'x', 1, 1, '2026-01-01T00:00:00.000Z')`,
		"agent_message_retractions": `INSERT INTO agent_message_retractions (agent_id, agent_session_id, idempotency_key) VALUES ('source', 'session-a1', 'k')`,
		"agent_turn_ends":           `INSERT INTO agent_turn_ends (agent_id, agent_session_id, idempotency_key) VALUES ('source', 'session-a1', 'k')`,
		"agent_memory_sessions":     `INSERT INTO agent_memory_sessions (agent_id, agent_session_id, start_text) VALUES ('source', 'session-a1', 'text')`,
		"agent_memory_objects":      `INSERT INTO agent_memory_objects (agent_id, agent_session_id, object_id, start_change_id) VALUES ('source', 'session-a1', 'memory/e1', 'c1')`,
	}
	stays := map[string]string{
		"native_agent_inputs":      "it describes a live process",
		"native_agent_reply_turns": "it describes a live process",
		"native_agent_reply_items": "it describes a live process",
		"control_requests":         "a live process waits for the answer",
		"usage_events":             "the use counts once",
	}
	svc, _ := transcriptResumeService(t)
	rows, err := svc.DB.QueryContext(t.Context(), `SELECT m.name FROM sqlite_master AS m
		WHERE m.type = 'table' AND EXISTS (SELECT 1 FROM pragma_table_info(m.name) WHERE name = 'agent_id')
		  AND EXISTS (SELECT 1 FROM pragma_table_info(m.name) WHERE name = 'agent_session_id')`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var table string
		require.NoError(t, rows.Scan(&table))
		tables = append(tables, table)
	}
	require.NoError(t, rows.Err())
	require.ElementsMatch(t, tables, append(slices.Collect(maps.Keys(seeds)), slices.Collect(maps.Keys(stays))...),
		"decide whether a copy of the transcript takes the table, and remove a table that is gone")

	dir, provider := t.TempDir(), leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	seedTranscriptSource(t, svc, "source", dir, "session-a1", provider, false)
	for _, seed := range seeds {
		_, err := svc.DB.ExecContext(t.Context(), seed)
		require.NoError(t, err)
	}
	source := requireAgentRow(t, svc, "source")
	require.NoError(t, svc.createAgentRecordForForkUsing(t.Context(), svc.Queries, db.CreateAgentParams{ID: "fork", WorkingDir: dir, AgentProvider: provider}, source))
	_, err = svc.Queries.CloseAgent(t.Context(), "source")
	require.NoError(t, err)
	require.NoError(t, svc.createAgentRecordWithTranscript(t.Context(), db.CreateAgentParams{ID: "reopened", WorkingDir: dir, AgentProvider: provider, Resumed: 1}, "session-a1"))
	for table := range seeds {
		for _, target := range []string{"fork", "reopened"} {
			var count int
			require.NoError(t, svc.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table+" WHERE agent_id = ?", target).Scan(&count))
			assert.Equal(t, 1, count, "%s of %s", table, target)
		}
	}
}
