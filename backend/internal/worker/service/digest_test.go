package service

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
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
	assert.EqualValues(t, 44, all.GetTotalInputTokens())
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
	require.Len(t, with.GetAutomationRuns(), 1)
	assert.Equal(t, "run-current", with.GetAutomationRuns()[0].GetRunId())
	assert.EqualValues(t, 1, with.GetFailedAutomationRuns())

	filtered, err := svc.workerDigest(ctx, caller, "workspace-foreign", since, now)
	require.NoError(t, err)
	assert.Empty(t, filtered.GetAutomationRuns())
}
