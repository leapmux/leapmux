package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

func TestGetWorkerDigest_UsesWorkspaceIDsAndAnInclusiveCutoff(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	svc.batchGitStatusFn = func(_ context.Context, dirs []string) []*v1.GitRepoStatus {
		return make([]*v1.GitRepoStatus, len(dirs))
	}
	ctx := t.Context()
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	since := now.Add(-24 * time.Hour)
	caller := directOwnerCaller(t, "agent:read")
	owner := svc.RegisteredBy().String()
	for _, fixture := range []struct {
		id, workspace, userID string
		closed                bool
		tokens                int64
	}{
		{"first", "workspace-1", owner, false, 7},
		{"second", "workspace-1", owner, true, 13},
		{"other-workspace", "workspace-2", owner, false, 20},
		{"foreign", "workspace-1", "another-owner", false, 80},
	} {
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: fixture.id, Title: fixture.id, WorkspaceID: fixture.workspace, WorkingDir: filepath.Join(t.TempDir(), "same-repo"),
			AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
		require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
			UserID: fixture.userID, WorkerID: svc.WorkerID, TabID: fixture.id, TabType: int64(v1.TabType_TAB_TYPE_AGENT),
			State: creationCommitted, RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{},
			PublicationResult: []byte{}, RuntimePayload: []byte{},
		}))
		if fixture.closed {
			_, err := svc.Queries.CloseAgent(ctx, fixture.id)
			require.NoError(t, err)
		}
		for _, boundary := range []struct {
			suffix string
			at     time.Time
		}{
			{"included", since},
			{"excluded", since.Add(-time.Millisecond)},
		} {
			messageID := fixture.id + "-" + boundary.suffix
			seedLandmark(t, svc, fixture.id, messageID, v1.LandmarkKind_LANDMARK_KIND_TURN_END)
			_, err := svc.DB.ExecContext(ctx, "UPDATE messages SET created_at = ? WHERE id = ?", sqltime.NewSQLiteTime(boundary.at), messageID)
			require.NoError(t, err)
			_, err = svc.DB.ExecContext(ctx, `INSERT INTO usage_events
				(id, agent_provider, dedup_key, source_origin, agent_id, occurred_at, uncached_input_tokens, cost_source, workspace_hint)
				VALUES (?, ?, ?, 1, ?, ?, ?, 1, 'same-repo')
			`, messageID, v1.AgentProvider_AGENT_PROVIDER_CODEX, messageID, fixture.id, sqltime.NewSQLiteTime(boundary.at), fixture.tokens)
			require.NoError(t, err)
		}
	}
	_, err := svc.DB.ExecContext(ctx, `INSERT INTO usage_events
		(id, agent_provider, dedup_key, source_origin, agent_id, occurred_at, uncached_input_tokens, cost_source, workspace_hint)
		VALUES ('native-only', ?, 'native-only', 2, '', ?, 4, 1, 'same-repo')
	`, v1.AgentProvider_AGENT_PROVIDER_CODEX, sqltime.NewSQLiteTime(since))
	require.NoError(t, err)

	// Usage survives the agent-retention sweep. The durable creation still
	// records the foreign registration, even when the agent row is gone.
	_, err = svc.DB.ExecContext(ctx, "DELETE FROM agents WHERE id = 'foreign'")
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `INSERT INTO usage_events
		(id, agent_provider, dedup_key, source_origin, agent_id, occurred_at, uncached_input_tokens, cost_source)
		VALUES ('unknown-agent', ?, 'unknown-agent', 2, 'unknown-agent', ?, 6, 1)
	`, v1.AgentProvider_AGENT_PROVIDER_CODEX, sqltime.NewSQLiteTime(since))
	require.NoError(t, err)

	digest, err := svc.workerDigest(ctx, caller, "workspace-1", since, now)
	require.NoError(t, err)
	require.Len(t, digest.GetAgents(), 2)
	assert.Equal(t, "first", digest.GetAgents()[0].GetAgentId())
	assert.Equal(t, "second", digest.GetAgents()[1].GetAgentId())
	assert.EqualValues(t, 2, digest.GetTotalTurnsFinished())
	assert.EqualValues(t, 20, digest.GetTotalInputTokens())
	assert.Empty(t, digest.GetAutomationRuns())

	all, err := svc.workerDigest(ctx, caller, "", since, now)
	require.NoError(t, err)
	assert.EqualValues(t, 3, all.GetTotalTurnsFinished())
	assert.EqualValues(t, 50, all.GetTotalInputTokens())
}

func TestGetWorkerDigest_ValidatesSince(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	since, err := workerDigestSince(nil, now)
	require.NoError(t, err)
	assert.Equal(t, now.Add(-24*time.Hour), since)
	since, err = workerDigestSince(timestamppb.New(now.Add(-31*24*time.Hour)), now)
	require.NoError(t, err)
	assert.Equal(t, now.Add(-30*24*time.Hour), since)
	_, err = workerDigestSince(timestamppb.New(now.Add(time.Second)), now)
	require.Error(t, err)
	_, err = workerDigestSince(&timestamppb.Timestamp{Nanos: -1}, now)
	require.Error(t, err)
}

func TestGetWorkerDigest_RoundsEveryFractionalCutoffUp(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 30, 4, 0, 0, 1234567, time.UTC)
	for _, tc := range []struct {
		label    string
		since    *timestamppb.Timestamp
		interval time.Duration
	}{
		{"default", nil, 24 * time.Hour},
		{"clamped", timestamppb.New(now.Add(-31 * 24 * time.Hour)), 30 * 24 * time.Hour},
		{"explicit", timestamppb.New(now.Add(-time.Hour)), time.Hour},
	} {
		t.Run(tc.label, func(t *testing.T) {
			since, err := workerDigestSince(tc.since, now)
			require.NoError(t, err)
			expected := now.Add(-tc.interval).Truncate(time.Millisecond).Add(time.Millisecond)
			assert.Equal(t, expected, sqltime.NewSQLiteTime(since).Time)
		})
	}
}

func TestGetWorkerDigest_AutomationRequiresScopeAndRegistration(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	endpoint, err := hubtransport.New("http://127.0.0.1:1")
	require.NoError(t, err)
	svc.HubEndpoint = endpoint
	ctx := t.Context()
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	since := now.Add(-24 * time.Hour)
	owner, hub := svc.RegisteredBy().String(), svc.sshHubScopeURL()
	for _, fixture := range []struct{ id, userID, hubURL string }{
		{"current", owner, hub},
		{"also-current", owner, hub},
		{"foreign", "other-owner", hub},
		{"other-hub", owner, "https://other.invalid"},
	} {
		spec, err := proto.Marshal(&v1.AutomationSpec{Name: fixture.id})
		require.NoError(t, err)
		require.NoError(t, svc.Queries.InsertAutomation(ctx, db.InsertAutomationParams{
			ID: fixture.id, OwnerUserID: fixture.userID, HubUrl: fixture.hubURL,
			WorkspaceID: "workspace-" + fixture.id, WorkspaceState: workspaceReady,
			Spec: spec, CreatedAt: sqltime.NewSQLiteTime(since),
		}))
		if fixture.id == "also-current" {
			require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
				ID: "agent-also-current", WorkingDir: t.TempDir(), WorkspaceID: "workspace-run",
				AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
			}))
		}
		require.NoError(t, svc.Queries.InsertAutomationRun(ctx, db.InsertAutomationRunParams{
			ID: "run-" + fixture.id, AutomationID: fixture.id, Status: runWorking,
			Title: "Nightly review", AgentID: "agent-" + fixture.id, InputID: "input-" + fixture.id, StartedAt: sqltime.NewSQLiteTime(since),
		}))
		_, err = svc.DB.ExecContext(ctx, "UPDATE automation_runs SET status = ?, ended_at = ? WHERE id = ?",
			runFailed, sqltime.NewSQLiteTime(now), "run-"+fixture.id)
		require.NoError(t, err)
	}
	without, err := svc.workerDigest(ctx, directOwnerCaller(t, "agent:read"), "", since, now)
	require.NoError(t, err)
	assert.Zero(t, without.GetTotalAutomationRuns())
	assert.Empty(t, without.GetAutomationRuns())

	caller := directOwnerCaller(t, "agent:read automation:read")
	with, err := svc.workerDigest(ctx, caller, "", since, now)
	require.NoError(t, err)
	require.Len(t, with.GetAutomationRuns(), 2)
	assert.Equal(t, "run-also-current", with.GetAutomationRuns()[0].GetRunId())
	assert.Equal(t, "run-current", with.GetAutomationRuns()[1].GetRunId())
	assert.EqualValues(t, 2, with.GetFailedAutomationRuns())
	for workspace, run := range map[string]string{
		"workspace-current":      "run-current",
		"workspace-also-current": "run-also-current",
		"workspace-run":          "run-also-current",
	} {
		digest, err := svc.workerDigest(ctx, caller, workspace, since, now)
		require.NoError(t, err)
		require.Len(t, digest.GetAutomationRuns(), 1)
		assert.Equal(t, run, digest.GetAutomationRuns()[0].GetRunId())
		assert.EqualValues(t, 1, digest.GetFailedAutomationRuns())
	}

	filtered, err := svc.workerDigest(ctx, caller, "workspace-foreign", since, now)
	require.NoError(t, err)
	assert.Empty(t, filtered.GetAutomationRuns())
}

func TestGetWorkerDigest_EmptyDatabase(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	clock := testutil.NewQuartzMock(t)
	clock.Set(now)
	_, dispatcher, _ := setupTestService(t, withClock(clock))
	w := newTestWriter()
	dispatch(dispatcher, rpc.WorkerPrivateServiceGetWorkerDigestProcedure, &v1.GetWorkerDigestRequest{}, w)
	require.Empty(t, w.rejections())
	var reply v1.GetWorkerDigestResponse
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &reply))
	assert.True(t, proto.Equal(&v1.GetWorkerDigestResponse{
		Since: timestamppb.New(now.Add(-24 * time.Hour)), GeneratedAt: timestamppb.New(now),
	}, &reply))
}

func TestGetWorkerDigest_UsesWorkspaceForOpenAgentDataAndGit(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	svc.batchGitStatusFn = gitutil.BatchGetGitStatus
	ctx := t.Context()
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	since := now.Add(-time.Hour)
	for _, fixture := range []struct {
		id, workspace, branch, patch string
	}{
		{"first", "workspace-1", "first-branch", "a\nsecond\nthird\n"},
		{"second", "workspace-2", "second-branch", "a\n"},
	} {
		directory := filepath.Join(t.TempDir(), "same-repo")
		runGitCmd(t, testutil.NewGitRepo(t), "-c", "core.fsmonitor=false", "clone", "--quiet", ".", directory)
		testutil.PinGitTestConfig(t, directory)
		runGitCmd(t, directory, "switch", "-c", fixture.branch)
		changedFile := filepath.Join(directory, "patch.txt")
		require.NoError(t, os.WriteFile(changedFile, []byte("a\nb\n"), 0o600))
		runGitCmd(t, directory, "add", "patch.txt")
		runGitCmd(t, directory, "commit", "-m", "Add patch fixture")
		require.NoError(t, os.WriteFile(changedFile, []byte(fixture.patch), 0o600))
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: fixture.id, WorkingDir: directory, WorkspaceID: fixture.workspace, AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
			UserID: svc.RegisteredBy().String(), WorkerID: svc.WorkerID, TabID: fixture.id, TabType: int64(v1.TabType_TAB_TYPE_AGENT),
			State: creationCommitted, RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{},
			PublicationResult: []byte{}, RuntimePayload: []byte{},
		}))
		for i, status := range []v1.TodoStatus{v1.TodoStatus_TODO_STATUS_COMPLETED, v1.TodoStatus_TODO_STATUS_IN_PROGRESS, v1.TodoStatus_TODO_STATUS_DELETED} {
			require.NoError(t, svc.Queries.InsertAgentTodo(ctx, db.InsertAgentTodoParams{
				AgentID: fixture.id, Seq: int64(i + 1), TaskID: status.String(), Status: status, Content: fixture.branch,
			}))
		}
	}
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "first", AgentSessionID: "session", RequestID: "req-1", ClaimToken: "claim",
		Payload: []byte(claudeEditRequest), NonBlocking: true,
	})

	caller := directOwnerCaller(t, "agent:read")
	for _, fixture := range []struct {
		workspace, branch string
		waiting           bool
		added             uint32
	}{
		{"workspace-1", "first-branch", true, 2},
		{"workspace-2", "second-branch", false, 0},
	} {
		digest, err := svc.workerDigest(ctx, caller, fixture.workspace, since, now)
		require.NoError(t, err)
		require.Len(t, digest.GetAgents(), 1)
		entry := digest.GetAgents()[0]
		assert.Equal(t, fixture.waiting, entry.GetWaitingForUser())
		assert.Equal(t, fixture.waiting, entry.GetWaitingSummary() != "")
		assert.Equal(t, fixture.branch, entry.GetGitBranch())
		assert.Equal(t, fixture.added, entry.GetGitAdded())
		assert.EqualValues(t, 1, entry.GetGitDeleted())
		assert.EqualValues(t, 1, entry.GetGitChangedFiles())
		assert.Equal(t, fixture.branch, entry.GetTodoCurrent())
		assert.EqualValues(t, 2, digest.GetTotalTodos())
		assert.EqualValues(t, 1, digest.GetTotalTodosCompleted())
	}
}

func TestGetWorkerDigest_FailedTurnEndCountsAsErrorNotFinishedTurn(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	svc.batchGitStatusFn = func(_ context.Context, dirs []string) []*v1.GitRepoStatus {
		return make([]*v1.GitRepoStatus, len(dirs))
	}
	ctx := t.Context()
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	since := now.Add(-time.Hour)
	owner := svc.RegisteredBy().String()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", Title: "Agent", WorkspaceID: "ws-1", WorkingDir: t.TempDir(),
		AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
		UserID: owner, WorkerID: svc.WorkerID, TabID: "agent-1", TabType: int64(v1.TabType_TAB_TYPE_AGENT),
		State: creationCommitted, RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{},
		PublicationResult: []byte{}, RuntimePayload: []byte{},
	}))
	seedLandmark(t, svc, "agent-1", "ok-turn", v1.LandmarkKind_LANDMARK_KIND_TURN_END)
	seedLandmark(t, svc, "agent-1", "err-turn", v1.LandmarkKind_LANDMARK_KIND_TURN_END)
	_, err := svc.DB.ExecContext(ctx, "UPDATE messages SET created_at = ? WHERE id IN ('ok-turn', 'err-turn')", sqltime.NewSQLiteTime(since.Add(time.Minute)))
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, "UPDATE messages SET completion = ? WHERE id = 'err-turn'", v1.MessageCompletion_MESSAGE_COMPLETION_ERROR)
	require.NoError(t, err)

	digest, err := svc.workerDigest(ctx, directOwnerCaller(t, "agent:read"), "ws-1", since, now)
	require.NoError(t, err)
	require.Len(t, digest.GetAgents(), 1)
	assert.EqualValues(t, 1, digest.GetAgents()[0].GetTurnsFinished())
	assert.EqualValues(t, 1, digest.GetAgents()[0].GetErrorsCount())
	assert.EqualValues(t, 1, digest.GetTotalTurnsFinished())
	assert.EqualValues(t, 1, digest.GetTotalErrors())
}
