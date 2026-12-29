package service

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func privateActivitySnapshot(t *testing.T, svc *Service) map[string]*leapmuxv1.AgentStateLevel {
	t.Helper()
	snap, err := svc.buildPrivateEventsSnapshot(t.Context(), channel.LocalAgentCaller(userid.MustNew("user-1")), PrivateSubscribeOptions{Domains: map[leapmuxv1.WorkerStateDomain]bool{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS: true}})
	require.NoError(t, err)
	levels := make(map[string]*leapmuxv1.AgentStateLevel)
	for _, u := range snap.Updates {
		if a := u.GetAgentState(); a != nil {
			levels[a.AgentId] = a
		}
	}
	return levels
}

func TestPrivateActivityAvoidsColdRegistrySeeding(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedAgent(t, svc, "root")
	root, err := svc.Queries.GetAgentByID(context.Background(), "root")
	require.NoError(t, err)
	child := createControlResponseChild(t, svc, root, "child")
	createControlResponseChild(t, svc, child, "grandchild")
	samples := 0
	svc.Output.processRunning = func(string) bool { samples++; return false }
	levels := privateActivitySnapshot(t, svc)
	assert.Equal(t, "root", levels["grandchild"].GetRootAgentId())
	assert.Equal(t, 3, samples, "sample each level once")
	_, seeded := svc.Output.bgtasks.Load("root")
	assert.False(t, seeded, "reading private state must leave cold registries cold")
	_, err = svc.Queries.CloseAgent(t.Context(), child.ID)
	require.NoError(t, err)
	assert.Equal(t, "root", privateActivitySnapshot(t, svc)["grandchild"].GetRootAgentId())
}

type activityQueryRecorder struct {
	db.DBTX
	calls  []int
	cancel context.CancelFunc
}

func (r *activityQueryRecorder) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	r.calls = append(r.calls, len(args))
	if r.cancel != nil {
		r.cancel()
	}
	return r.DBTX.QueryContext(ctx, query, args...)
}

func TestPrivateActivityQueryBatches(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	var p privateActivityProjection
	recorder := &activityQueryRecorder{DBTX: svc.DB}
	q := db.New(recorder)
	require.NoError(t, p.readCold(t.Context(), q, nil, nil))
	assert.Empty(t, recorder.calls)
	var roots, children []string
	for i := range 501 {
		roots = append(roots, fmt.Sprintf("root-%d", i))
		children = append(children, fmt.Sprintf("child-%d", i))
	}
	require.NoError(t, p.readCold(t.Context(), q, roots, children))
	assert.Equal(t, []int{500, 1, 500, 1}, recorder.calls)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	recorder.calls = nil
	recorder.cancel = cancel
	require.ErrorIs(t, p.readCold(ctx, q, roots, children), context.Canceled)
	assert.Equal(t, []int{500}, recorder.calls)
}

func TestPrivateActivityDeepChainAndCycle(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	agents := make([]db.Agent, 10001)
	for i := range agents {
		agents[i].ID = fmt.Sprint(i)
		if i+1 < len(agents) {
			agents[i].ParentAgentID = sqlString(fmt.Sprint(i + 1))
		}
	}
	agents = append(agents, db.Agent{ID: "a", ParentAgentID: sqlString("b")}, db.Agent{ID: "b", ParentAgentID: sqlString("a")})
	_, roots := svc.privateAgentRoots(t.Context(), agents)
	assert.Equal(t, "10000", roots["0"])
	assert.Equal(t, "a", roots["a"])
	assert.Equal(t, "b", roots["b"])
}

func TestPrivateActivityWarmAndCold(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	svc.Output.processRunning = func(string) bool { return true }
	for _, root := range []string{"capped", "overflow", "canonical", "marker", "settling"} {
		seedAgent(t, svc, root)
	}
	add := func(root, child string, seq int, role bgtask.Role, status bgtask.Status) {
		stamp := sqltime.NewSQLiteTime(nowMillis())
		writeBackgroundTaskFixture(t, svc.Queries, db.UpsertAgentBackgroundTaskParams{
			OwnerAgentID: root, RowKey: fmt.Sprint(seq), Seq: int64(seq), Kind: leapmuxv1.BackgroundTaskKind(bgtask.KindSubagent),
			Role: leapmuxv1.BackgroundTaskRole(role), ChildAgentID: child, Status: leapmuxv1.BackgroundTaskStatus(status), CreatedAt: stamp, UpdatedAt: stamp,
		})
	}
	for _, root := range []string{"canonical", "marker"} {
		row, err := svc.Queries.GetAgentByID(t.Context(), root)
		require.NoError(t, err)
		createControlResponseChild(t, svc, row, root+"-child")
	}
	add("marker", "marker-child", 1, bgtask.RoleChildActivity, bgtask.StatusRunning)
	add("canonical", "canonical-child", 1, bgtask.RoleChildActivity, bgtask.StatusSucceeded)
	add("canonical", "canonical-child", 2, bgtask.RoleTaskOutcome, bgtask.StatusRunning)
	for i := 1; i <= 65; i++ {
		add("overflow", "", i, bgtask.RoleTaskOutcome, bgtask.StatusRunning)
		add("canonical", "", i+2, bgtask.RoleTaskOutcome, bgtask.StatusSucceeded)
		status := bgtask.StatusRunning
		if i == 64 {
			status = bgtask.StatusPaused
		} else if i > 64 {
			status = bgtask.StatusSucceeded
		}
		add("capped", "", i, bgtask.RoleTaskOutcome, status)
	}
	add("capped", "", 66, bgtask.RoleTaskOutcome, bgtask.StatusSucceeded)
	st := svc.Output.activityFor("settling", "settling")
	st.mu.Lock()
	st.settlePending = true
	st.hasPublished = true
	st.published = leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING
	st.settleSeq = 8
	st.lastSettleCause = leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_TURN_ENDED
	st.lastSettleToolUses = new(int32(3))
	st.mu.Unlock()
	for _, warm := range [][]string{nil, {"canonical", "capped"}, {"overflow", "marker", "settling"}} {
		for _, id := range warm {
			_, err := svc.Output.LoadBackgroundTasks(t.Context(), id)
			require.NoError(t, err)
		}
		levels := privateActivitySnapshot(t, svc)
		assert.Equal(t, int32(64), levels["capped"].GetBgTaskTotal())
		assert.Equal(t, int32(63), levels["capped"].GetBgTaskActive())
		assert.Equal(t, int32(65), levels["overflow"].GetBgTaskTotal())
		assert.Equal(t, int32(65), levels["overflow"].GetBgTaskActive())
		assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), levels["canonical-child"].GetBackgroundTaskStatus())
		assert.Zero(t, levels["canonical-child"].GetBgTaskActive())
		assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, levels["canonical-child"].GetPublishedActivityState())
		for _, id := range []string{"marker", "marker-child", "settling"} {
			assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, levels[id].GetPublishedActivityState())
			assert.Zero(t, levels[id].GetBgTaskActive())
		}
		assert.Equal(t, uint64(8), levels["settling"].GetSettleSeq())
		assert.Equal(t, int32(3), levels["settling"].GetLastSettleToolUses())
		assert.Equal(t, leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_TURN_ENDED, levels["settling"].GetLastSettleCause())
	}
}

func TestPrivateActivityFailedCountPreservesLevel(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	svc, dispatcher, _ := setupTestService(t)
	seedAgent(t, svc, "root")
	caller := channel.NewCaller(userid.MustNew("user-1"), mustScopes("worker:read agent:read"))
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	req := &leapmuxv1.WatchWorkerPrivateEventsRequest{BatchSnapshot: true, ClientId: "page"}
	initial := privateBootstrapFrames(t, dispatcher, caller, req)
	boot := initial[len(initial)-1].GetStateUpdate().GetBootstrapComplete()
	require.NotEmpty(t, boot.CheckpointId)
	req.WorkerBootId, req.CheckpointId = boot.WorkerBootId, boot.CheckpointId
	_, err := svc.DB.ExecContext(t.Context(), "DROP TABLE agent_background_tasks")
	require.NoError(t, err)
	assert.Contains(t, privateActivitySnapshot(t, svc), "root")
	assert.Contains(t, logs.String(), "could not load background tasks")
	events := privateBootstrapFrames(t, dispatcher, caller, req)
	assert.Empty(t, events[0].GetStateBatch().GetBaseCheckpointId())
	assert.Empty(t, events[len(events)-1].GetStateUpdate().GetBootstrapComplete().GetCheckpointId())
	var agents []string
	for _, e := range events {
		for _, u := range e.GetStateBatch().GetUpdates() {
			if a := u.GetAgentState(); a != nil {
				agents = append(agents, a.AgentId)
			}
		}
	}
	assert.Equal(t, []string{"root"}, agents)
}

func TestPrivateActivityChildPublicationDuringRead(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedAgent(t, svc, "root")
	root, err := svc.Queries.GetAgentByID(t.Context(), "root")
	require.NoError(t, err)
	createControlResponseChild(t, svc, root, "child")
	owner := userid.MustNew("user-1")
	opts := PrivateSubscribeOptions{Domains: map[leapmuxv1.WorkerStateDomain]bool{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS: true}}
	published := false
	svc.Output.processRunning = func(string) bool {
		if !published {
			published = true
			svc.PrivateEvents.PublishAgentState(owner, &leapmuxv1.AgentStateLevel{AgentId: "child", Title: "latest"}, "", 0)
		}
		return false
	}
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	var order []string
	err = svc.PrivateEvents.SnapshotAndSubscribe(ctx, owner, opts, func(ctx context.Context, owner userid.UserID) (PrivateSnapshotResult, error) {
		return svc.buildPrivateEventsSnapshot(ctx, channel.LocalAgentCaller(owner), opts)
	}, func(_ context.Context, event *leapmuxv1.WorkerPrivateEvent) error {
		u := event.GetStateUpdate()
		if u.GetBootstrapComplete() != nil {
			order = append(order, "complete")
		}
		if a := u.GetAgentState(); a.GetAgentId() == "child" {
			order = append(order, a.Title)
			if a.Title == "latest" {
				cancel()
			}
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"Child", "complete", "latest"}, order)
}
