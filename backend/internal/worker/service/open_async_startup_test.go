package service

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/codex"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

// A blocked provider startup must not prevent the initial STARTING response.
func TestOpenAgent_ReturnsBeforeStartupCompletes(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	workingDir := t.TempDir()
	startup := holdAgentStartup(t, svc)
	request := &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}}
	rpcDone := make(chan struct{})
	go func() {
		defer close(rpcDone)
		dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, request, w)
	}()
	defer func() { startup.release(); <-rpcDone }()
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	select {
	case <-startup.entered:
	case <-ctx.Done():
		t.Fatal("provider startup never reached its hold")
	}
	select {
	case <-rpcDone:
	case <-ctx.Done():
		t.Fatal("the initial response waited for blocked provider startup")
	}
	select {
	case <-startup.returned:
		t.Fatal("the starter returned before the response assertion")
	default:
	}
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	require.NotNil(t, resp.GetAgent())
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, resp.GetAgent().GetStatus())
}

type heldAgentStartup struct {
	entered  <-chan struct{}
	returned <-chan struct{}
	release  func()
}

func holdAgentStartup(t *testing.T, svc *Service) heldAgentStartup {
	t.Helper()
	entered, returned, released := make(chan struct{}), make(chan struct{}), make(chan struct{})
	announceEntry := sync.OnceFunc(func() { close(entered) })
	announceReturn := sync.OnceFunc(func() { close(returned) })
	release := sync.OnceFunc(func() { close(released) })
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		announceEntry()
		defer announceReturn()
		select {
		case <-released:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if _, err := svc.Agents.StartAgentWith(ctx, opts, sink, func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			return agenttest.NewRunningAgent(opts.AgentID), nil
		}); err != nil {
			return nil, err
		}
		return opts.Options, nil
	}
	t.Cleanup(func() { release(); drainAllInFlight(svc); svc.Agents.StopAll(time.Second); drainAllInFlight(svc) })
	return heldAgentStartup{entered: entered, returned: returned, release: release}
}

func waitForFullStartupAgentWatch(t *testing.T, writer *testResponseWriter, agentID string) {
	t.Helper()
	require.Eventually(t, func() bool {
		ack := lastWatchUpdateAck(t, writer)
		if ack == nil {
			return false
		}
		for _, state := range ack.GetAgentStates() {
			if state.GetAgentId() == agentID && state.GetReplayId() == 1 {
				return true
			}
		}
		return false
	}, 30*time.Second, 10*time.Millisecond, "the full agent watch was not acknowledged before startup release")
}

// TestOpenAgent_DelayedStartupBroadcastsActive asserts the goroutine
// publishes ACTIVE once startAgent eventually returns.
func TestOpenAgent_DelayedStartupBroadcastsActive(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	workingDir := t.TempDir()
	startup := holdAgentStartup(t, svc)

	// Keep startup held until the watcher acknowledges its registration.
	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    workingDir,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, w)
	require.Len(t, w.responses, 1)
	var openResp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	agentID := openResp.GetAgent().GetId()
	require.NotEmpty(t, agentID)

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)

	// Watch the agent to confirm FULL watch acknowledgment during startup.
	wWatch := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: agentID, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_LATEST, ReplayId: 1}},
	}, wWatch)
	waitForFullStartupAgentWatch(t, wWatch, agentID)
	startup.release()

	require.Eventually(t, func() bool {
		for _, evt := range rec.snapshot() {
			st := evt.GetStateUpdate().GetAgentState()
			if st != nil && st.GetAgentId() == agentID && st.GetStatus() == leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE {
				return true
			}
		}
		return false
	}, 5*time.Second, 20*time.Millisecond, "expected ACTIVE state update after delayed startup")
}

func TestOpenAgent_ReplacesTheStartupCatalogForAnExistingWatcher(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	release := make(chan struct{})
	start := sync.OnceFunc(func() { close(release) })
	defer func() {
		start()
		drainAllInFlight(svc)
	}()
	svc.startAgentFn = startWith(svc.Agents, func(ctx context.Context, _ agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		// Codex announces the thread and its settings before the manager
		// registers the provider. Neither announcement can read its live catalog.
		sink.BroadcastStatusActive("thread")
		live := newLiveCatalogAgent("alpha", "high")
		sink.PersistSettingsRefresh(agent.CurrentOptions(live.OptionGroups()))
		return live, nil
	})
	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var opened leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &opened))
	require.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, opened.GetAgent().GetStatus())
	id := opened.GetAgent().GetId()

	watch := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: id, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_LATEST, ReplayId: 1}},
	}, watch)
	// Finish replay before registration so a late snapshot cannot mask a missing live event.
	require.Eventually(t, func() bool { return countCatchUpCompletes(watch) == 1 }, inputQueueWait, time.Millisecond)
	initial := agentOptionGroupChanges(watch, id)
	require.Len(t, initial, 1)
	require.NotEmpty(t, initial[0].GetOptionGroups())

	start()
	svc.AgentStartup.WaitForInFlight()
	info := listAgentByID(t, d, id)
	require.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, info.GetStatus())
	require.Equal(t, "alpha", optionids.CurrentValue(info.GetOptionGroups(), agent.OptionIDModel))
	require.Equal(t, "high", optionids.CurrentValue(info.GetOptionGroups(), agent.OptionIDEffort))
	require.False(t, optionGroupsEqual(initial[0].GetOptionGroups(), info.GetOptionGroups()))
	changes := agentOptionGroupChanges(watch, id)[len(initial):]
	require.NotEmpty(t, changes)
	last := changes[len(changes)-1]
	assert.True(t, optionGroupsEqual(info.GetOptionGroups(), last.GetOptionGroups()),
		"the subscribed tab must receive the same choices and selections as ListAgents")
	assert.NotEmpty(t, last.GetPermissionPresets())
}

func TestAgentRestartPublishesTheCurrentCatalogWithoutAProviderEvent(t *testing.T) {
	t.Parallel()
	const id = "agent-restart"
	for _, tc := range []struct {
		name    string
		restart func(*testing.T, *Service)
	}{
		{"cold start", func(t *testing.T, svc *Service) {
			require.NoError(t, svc.ensureAgentRunning(id, resumeStoredSession, interactiveStart))
		}},
		{"recovery after a failed launch", func(t *testing.T, svc *Service) {
			svc.persistAgentStartupError(id, "resume failed")
			finish, err := svc.prepareClearContext(id)
			require.NoError(t, err)
			// A setting can change after the launch lock is released and
			// before the queue publishes the context change.
			require.NoError(t, svc.Queries.SetAgentOptions(t.Context(), db.SetAgentOptionsParams{
				ID: id, Options: settingsSeed{Model: "beta", Effort: "low"}.options(),
			}))
			finish()
		}},
		{"plan execution", func(t *testing.T, svc *Service) {
			require.NoError(t, svc.initiatePlanExecutionRestart(id, "acceptEdits"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, d, watch := setupTestService(t)
			defer drainAllInFlight(svc)
			provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
			opts := resolveLaunchOptions(svc.Agents.Registry(), nil, provider, false)
			require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
				ID: id, WorkingDir: t.TempDir(), AgentProvider: provider, Options: marshalOptions(opts.Options),
			}))
			registerAgentWatch(svc, watch.channelID, id, watch)
			svc.startAgentFn = startWith(svc.Agents, func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
				return newLiveCatalogAgent("alpha", "high"), nil
			})

			tc.restart(t, svc)

			info := listAgentByID(t, d, id)
			require.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, info.GetStatus())
			changes := agentOptionGroupChanges(watch, id)
			require.Len(t, changes, 1)
			assert.True(t, optionGroupsEqual(info.GetOptionGroups(), changes[0].GetOptionGroups()),
				"the only catalog the Worker sends must reflect the latest selections")
		})
	}
}

func TestOpenAgent_SettingsChangedDuringStartupSurviveActiveBroadcast(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)

	startCalled := make(chan agent.Options, 1)
	releaseStart := make(chan struct{})
	released := false
	release := func() {
		if !released {
			close(releaseStart)
			released = true
		}
	}
	defer func() {
		release()
		drainAllInFlight(svc)
		svc.Agents.StopAll(time.Second)
		drainAllInFlight(svc)
	}()

	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		select {
		case startCalled <- opts:
		default:
		}
		select {
		case <-releaseStart:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if _, err := svc.Agents.StartAgentWith(ctx, opts, sink, func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			return agenttest.NewRunningAgent(opts.AgentID), nil
		}); err != nil {
			return nil, err
		}
		return opts.Options, nil
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	var openResp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	agentID := openResp.GetAgent().GetId()
	require.NotEmpty(t, agentID)

	var startedOpts agent.Options
	select {
	case startedOpts = <-startCalled:
	case <-time.After(5 * time.Second):
		t.Fatal("startAgentFn not invoked within 5s")
	}
	require.Equal(t, contracts.CodexOptionDefaultCollaborationMode, startedOpts.Options[contracts.CodexOptionCollaborationMode])

	wUpdate := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
		AgentId: agentID,
		Settings: &leapmuxv1.AgentSettings{
			Options: map[string]string{
				contracts.CodexOptionCollaborationMode: codex.CollaborationPlan,
			},
		},
	}, wUpdate)
	require.Empty(t, wUpdate.errors)

	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	require.Equal(t, codex.CollaborationPlan, loadOptions(testRegistry, row.Options, row.AgentProvider)[contracts.CodexOptionCollaborationMode])

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)

	wWatch := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: agentID, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_LATEST, ReplayId: 1}},
	}, wWatch)
	waitAgentWatchCount(t, svc, agentID, 1)

	release()

	require.Eventually(t, func() bool {
		for _, evt := range rec.snapshot() {
			st := evt.GetStateUpdate().GetAgentState()
			if st != nil && st.GetAgentId() == agentID && st.GetStatus() == leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE {
				return true
			}
		}
		return false
	}, 5*time.Second, 20*time.Millisecond, "expected ACTIVE state update after releasing startup")

	var lastOptGroups []*leapmuxv1.AvailableOptionGroup
	require.Eventually(t, func() bool {
		for _, s := range wWatch.streamsSnapshot() {
			var resp leapmuxv1.WatchEventsResponse
			if err := proto.Unmarshal(s.GetPayload(), &resp); err != nil {
				continue
			}
			if og := resp.GetAgentEvent().GetOptionGroupsChanged(); og != nil {
				lastOptGroups = og.GetOptionGroups()
			}
		}
		return len(lastOptGroups) > 0
	}, 5*time.Second, 20*time.Millisecond, "expected OptionGroupsChanged on FULL watch")
	assert.Equal(t, codex.CollaborationPlan, optionids.CurrentValue(lastOptGroups, contracts.CodexOptionCollaborationMode))

	row, err = svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.Equal(t, codex.CollaborationPlan, loadOptions(testRegistry, row.Options, row.AgentProvider)[contracts.CodexOptionCollaborationMode])
	assert.Equal(t, codex.CollaborationPlan, optionids.CurrentValue(svc.optionGroupsForAgent(&row), contracts.CodexOptionCollaborationMode))
}

func TestRelaunchForStartupSettingsChangeUsesInjectedStarter(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	const agentID = "agent-startup-relaunch"
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	workingDir := t.TempDir()
	initialOptions := map[string]string{
		agent.OptionIDModel:          "opus[1m]",
		agent.OptionIDEffort:         "high",
		agent.OptionIDPermissionMode: contracts.ClaudeModeDefault,
	}
	relaunchOptions := map[string]string{
		agent.OptionIDModel:          "sonnet",
		agent.OptionIDEffort:         agent.EffortAuto,
		agent.OptionIDPermissionMode: contracts.ClaudeModePlan,
	}
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            agentID,
		WorkingDir:    workingDir,
		AgentProvider: provider,
		// In production the startup handoff has already persisted the latest settings before
		// relaunchForStartupSettingsChange bounces the process to apply them.
		Options: marshalOptions(relaunchOptions),
	}))
	fallback, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)

	sink := newTestRootOutputSink(t, svc.Output, agentID, provider)
	_, err = svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID:       agentID,
		AgentProvider: provider,
		WorkingDir:    workingDir,
		Options:       initialOptions,
	}, sink, claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent(agentID)
	_, err = svc.InputQueue.TurnStarted(ctx, agentID, false)
	require.NoError(t, err)
	_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: "startup-relaunch-queued", AgentID: agentID, Text: "after startup relaunch",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)

	restartCalls := 0
	var restarted agent.Options
	svc.startAgentFn = mockAgentStarter(t, svc, func(opts agent.Options) {
		restartCalls++
		restarted = opts
	})

	relaunchOpts := svc.baseAgentOptions(agentID, workingDir, provider)
	relaunchOpts.Options = relaunchOptions
	active, running := svc.relaunchForStartupSettingsChange(agentID, provider, relaunchOpts, fallback)
	require.True(t, running, "a relaunch that succeeded must report a live process")

	require.Equal(t, 1, restartCalls, "startup-time relaunch must use the injectable starter so tests do not require a real agent binary")
	assert.Equal(t, relaunchOpts.Options, restarted.Options)

	stored, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.Equal(t, active.Options, stored.Options)
	got := loadOptions(testRegistry, stored.Options, provider)
	assert.Equal(t, "sonnet", got[agent.OptionIDModel])
	assert.Equal(t, agent.EffortAuto, got[agent.OptionIDEffort])
	assert.Equal(t, contracts.ClaudeModePlan, got[agent.OptionIDPermissionMode])
	require.Eventually(t, func() bool {
		snapshot, snapshotErr := svc.InputQueue.Snapshot(ctx, agentID)
		return snapshotErr == nil && len(snapshot.Items) == 0
	}, time.Second, 10*time.Millisecond)
}

func TestOpenAgent_RawPermissionModeChangedDuringStartupSurvivesActiveBroadcast(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)

	startCalled := make(chan agent.Options, 1)
	releaseStart := make(chan struct{})
	released := false
	release := func() {
		if !released {
			close(releaseStart)
			released = true
		}
	}
	defer func() {
		release()
		drainAllInFlight(svc)
		svc.Agents.StopAll(time.Second)
		drainAllInFlight(svc)
	}()

	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		select {
		case startCalled <- opts:
		default:
		}
		select {
		case <-releaseStart:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if _, err := svc.Agents.StartAgentWith(ctx, opts, sink, func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			return agenttest.NewRunningAgent(opts.AgentID), nil
		}); err != nil {
			return nil, err
		}
		confirmed := maps.Clone(opts.Options)
		confirmed[agent.OptionIDPermissionMode] = contracts.ClaudeModeDefault
		return confirmed, nil
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	var openResp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	agentID := openResp.GetAgent().GetId()
	require.NotEmpty(t, agentID)

	select {
	case <-startCalled:
	case <-time.After(5 * time.Second):
		t.Fatal("startAgentFn not invoked within 5s")
	}

	wRaw := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{
		AgentId: agentID,
		Content: `{"type":"control_request","request_id":"test-set-mode","request":{"subtype":"set_permission_mode","mode":"plan"}}`,
	}, wRaw)
	require.Empty(t, wRaw.errors)

	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	require.Equal(t, contracts.ClaudeModePlan, loadOptions(testRegistry, row.Options, row.AgentProvider)[agent.OptionIDPermissionMode])

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)

	wWatch := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: agentID, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_LATEST, ReplayId: 1}},
	}, wWatch)
	waitAgentWatchCount(t, svc, agentID, 1)

	release()

	require.Eventually(t, func() bool {
		for _, evt := range rec.snapshot() {
			st := evt.GetStateUpdate().GetAgentState()
			if st != nil && st.GetAgentId() == agentID && st.GetStatus() == leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE {
				return true
			}
		}
		return false
	}, 5*time.Second, 20*time.Millisecond, "expected ACTIVE state update after releasing startup")

	var lastOptGroups []*leapmuxv1.AvailableOptionGroup
	require.Eventually(t, func() bool {
		for _, s := range wWatch.streamsSnapshot() {
			var resp leapmuxv1.WatchEventsResponse
			if err := proto.Unmarshal(s.GetPayload(), &resp); err != nil {
				continue
			}
			if og := resp.GetAgentEvent().GetOptionGroupsChanged(); og != nil {
				lastOptGroups = og.GetOptionGroups()
			}
		}
		return len(lastOptGroups) > 0
	}, 5*time.Second, 20*time.Millisecond, "expected OptionGroupsChanged on FULL watch")
	assert.Equal(t, contracts.ClaudeModePlan, optionids.CurrentValue(lastOptGroups, agent.OptionIDPermissionMode))

	row, err = svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ClaudeModePlan, loadOptions(testRegistry, row.Options, row.AgentProvider)[agent.OptionIDPermissionMode])
	assert.Equal(t, contracts.ClaudeModePlan, optionids.CurrentValue(svc.optionGroupsForAgent(&row), agent.OptionIDPermissionMode))
}

func TestPersistConfirmedAgentSettingsPreservesLatePermissionModeChange(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	agentID := "agent-late-mode"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:         agentID,
		WorkingDir: t.TempDir(),
		Title:      "late mode",
		Options: marshalOptions(map[string]string{
			agent.OptionIDModel:          "opus",
			agent.OptionIDEffort:         "high",
			agent.OptionIDPermissionMode: contracts.ClaudeModeDefault,
		}),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Resumed:       0,
	}))

	startedOpts := agent.Options{
		AgentID: agentID,
		Options: map[string]string{
			agent.OptionIDModel:          "opus",
			agent.OptionIDEffort:         "high",
			agent.OptionIDPermissionMode: contracts.ClaudeModeDefault,
		},
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}
	latestOpts := startedOpts

	// The snapshot the handoff captured (matching latestOpts), read BEFORE the late change. The real
	// path passes dbAgent.Options from the same re-read that produced latestOpts, so the CAS guard is
	// this pre-change column form -- not the post-change one.
	snapRow, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)

	// A late permission-mode change (plan) lands AFTER the handoff captured its snapshot -- the
	// active-persist window the CAS guards. The live column moves past the snapshot.
	require.NoError(t, svc.Queries.SetAgentOptions(ctx, db.SetAgentOptionsParams{
		Options: marshalOptions(map[string]string{
			agent.OptionIDModel:          "opus",
			agent.OptionIDEffort:         "high",
			agent.OptionIDPermissionMode: contracts.ClaudeModePlan,
		}),
		ID: agentID,
	}))

	activeRow, err := svc.persistConfirmedAgentSettingsPreservingStartedSettings(
		agentID,
		snapRow.Options,
		latestOpts,
		map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModeDefault},
		snapRow.OptionGroups,
	)
	require.NoError(t, err)
	assert.Equal(t, contracts.ClaudeModePlan, loadOptions(testRegistry, activeRow.Options, activeRow.AgentProvider)[agent.OptionIDPermissionMode])

	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ClaudeModePlan, loadOptions(testRegistry, row.Options, row.AgentProvider)[agent.OptionIDPermissionMode])
}

func TestPersistConfirmedAgentSettingsPreservesPreStartPermissionModeChange(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	agentID := "agent-pre-start-mode"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:         agentID,
		WorkingDir: t.TempDir(),
		Title:      "pre-start mode",
		Options: marshalOptions(map[string]string{
			agent.OptionIDModel:          "opus",
			agent.OptionIDEffort:         "high",
			agent.OptionIDPermissionMode: contracts.ClaudeModePlan,
		}),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Resumed:       0,
	}))

	initialOpts := agent.Options{
		AgentID: agentID,
		Options: map[string]string{
			agent.OptionIDModel:          "opus",
			agent.OptionIDEffort:         "high",
			agent.OptionIDPermissionMode: contracts.ClaudeModeDefault,
		},
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}
	startedOpts := initialOpts
	// Give startedOpts its own option map so flipping permission mode here does
	// not mutate initialOpts (the two share the same map after the struct copy).
	startedOpts.Options = map[string]string{
		agent.OptionIDModel:          "opus",
		agent.OptionIDEffort:         "high",
		agent.OptionIDPermissionMode: contracts.ClaudeModePlan,
	}
	latestOpts := startedOpts

	confirmed := confirmedSettingsPreservingStartupChanges(
		map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModeDefault},
		initialOpts,
		latestOpts,
	)
	preRow, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	activeRow, err := svc.persistConfirmedAgentSettingsPreservingStartedSettings(
		agentID,
		preRow.Options,
		latestOpts,
		confirmed,
		preRow.OptionGroups,
	)
	require.NoError(t, err)
	assert.Equal(t, contracts.ClaudeModePlan, loadOptions(testRegistry, activeRow.Options, activeRow.AgentProvider)[agent.OptionIDPermissionMode])

	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.Equal(t, contracts.ClaudeModePlan, loadOptions(testRegistry, row.Options, row.AgentProvider)[agent.OptionIDPermissionMode])
}

// TestPersistConfirmedAgentSettingsAppliesConfirmedModelDespiteOtherAxisChange
// verifies that a concurrent effort change does not discard a resolved model.
// A whole-blob compare against the launch options would discard the entire
// confirmed blob here, and leave the row on the unresolved "default" sentinel.
func TestPersistConfirmedAgentSettingsAppliesConfirmedModelDespiteOtherAxisChange(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name            string
		provider        leapmuxv1.AgentProvider
		permissionMode  string
		resolvedModel   string
		initialEffort   string
		changedEffort   string
		confirmedEffort string
	}{
		{name: "claude", provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, permissionMode: contracts.ClaudeModeDefault, resolvedModel: "claude-opus", initialEffort: "high", changedEffort: "low", confirmedEffort: "high"},
		{name: "codex", provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, permissionMode: codex.DefaultPermissionMode, resolvedModel: "gpt-5.6-sol", initialEffort: agent.EffortAuto, changedEffort: "high", confirmedEffort: "low"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			svc, _, _ := setupTestService(t)
			defer drainAllInFlight(svc)

			agentID := "agent-model-resolution-" + test.name
			initialOptions := OptionMap{
				agent.OptionIDModel:          agent.DefaultModelSentinel,
				agent.OptionIDEffort:         test.initialEffort,
				agent.OptionIDPermissionMode: test.permissionMode,
			}
			require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
				ID:            agentID,
				WorkingDir:    t.TempDir(),
				Title:         "model resolution",
				Options:       marshalOptions(initialOptions),
				AgentProvider: test.provider,
			}))

			initialOpts := agent.Options{AgentID: agentID, Options: initialOptions, AgentProvider: test.provider}
			latestOptions := initialOptions.Clone()
			latestOptions[agent.OptionIDEffort] = test.changedEffort
			require.NoError(t, svc.Queries.SetAgentOptions(ctx, db.SetAgentOptionsParams{
				Options: marshalOptions(latestOptions),
				ID:      agentID,
			}))
			latestRow, err := svc.Queries.GetAgentByID(ctx, agentID)
			require.NoError(t, err)
			latestOpts := applyDBSettingsToAgentOptions(testRegistry, initialOpts, &latestRow)

			confirmed := confirmedSettingsPreservingStartupChanges(
				map[string]string{
					agent.OptionIDModel:  test.resolvedModel,
					agent.OptionIDEffort: test.confirmedEffort,
				},
				initialOpts,
				latestOpts,
			)
			// The changed effort axis leaves the confirmed blob. The unchanged model
			// axis stays.
			assert.Equal(t, test.resolvedModel, confirmed[agent.OptionIDModel])
			assert.NotContains(t, confirmed, agent.OptionIDEffort)

			activeRow, err := svc.persistConfirmedAgentSettingsPreservingStartedSettings(
				agentID,
				latestRow.Options,
				latestOpts,
				confirmed,
				latestRow.OptionGroups,
			)
			require.NoError(t, err)
			persisted := loadOptions(testRegistry, activeRow.Options, activeRow.AgentProvider)
			assert.Equal(t, test.resolvedModel, persisted[agent.OptionIDModel], "the confirmed model resolution must survive")
			assert.Equal(t, test.changedEffort, persisted[agent.OptionIDEffort], "the user's mid-startup effort change must be preserved")

			row, err := svc.Queries.GetAgentByID(ctx, agentID)
			require.NoError(t, err)
			stored := loadOptions(testRegistry, row.Options, row.AgentProvider)
			assert.Equal(t, test.resolvedModel, stored[agent.OptionIDModel])
			assert.Equal(t, test.changedEffort, stored[agent.OptionIDEffort])
		})
	}
}

// TestPersistConfirmedAgentSettings_AppliesConfirmedModelWhenColumnLacksDefaultAxis guards the
// CAS-guard regression: the options CAS expectation must be the row's OWN serialized form, not a
// recomputed resolveProviderDefaults(testRegistry, latest). When a mid-startup refresh CLEARS a default-valued
// axis (here a seeded Codex axis is absent from the column), resolveProviderDefaults re-fills it,
// so a recomputed expectation would never match the column -- the options CASE would silently take
// ELSE and the entire confirmed blob (including the sentinel->concrete model resolution) would be
// discarded. Guarding on the column's canonical form makes the model resolution land.
//
// The agent is a Codex agent because its registration seeds provider option defaults
// (ProviderOptionDefaults), so its column without such an axis is not a fixed point.
func TestPersistConfirmedAgentSettings_AppliesConfirmedModelWhenColumnLacksDefaultAxis(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	codex := leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	seeded := testRegistry.ProviderOptionDefaults(codex)
	seededAxes := slices.Sorted(maps.Keys(seeded))
	require.NotEmpty(t, seededAxes, "precondition: Codex seeds provider option defaults")
	clearedAxis := seededAxes[0]

	agentID := "agent-cleared-default-axis"
	// The stored column is MISSING a seeded axis (a refresh cleared it). It is NOT a fixed point
	// of resolveProviderDefaults, which re-fills the axis for a Codex agent.
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(),
		Title: "cleared default axis",
		Options: marshalOptions(map[string]string{
			agent.OptionIDModel: agent.DefaultModelSentinel,
		}),
		AgentProvider: codex,
	}))

	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	require.NotContains(t, parseOptions(row.Options), clearedAxis,
		"precondition: the stored column lacks the seeded axis")
	// latest is the column re-loaded with provider defaults (so the seeded axis reappears here),
	// exactly as the startup handoff builds it -- but the column itself still lacks it.
	latest := applyDBSettingsToAgentOptions(testRegistry, agent.Options{AgentID: agentID}, &row)
	require.Equal(t, seeded[clearedAxis], latest.Options[clearedAxis],
		"precondition: resolveProviderDefaults re-fills the axis on load, so it diverges from the column")

	// The provider confirms the sentinel resolved to a concrete model.
	activeRow, err := svc.persistConfirmedAgentSettingsPreservingStartedSettings(
		agentID,
		row.Options,
		latest,
		map[string]string{agent.OptionIDModel: "gpt-5.5"},
		row.OptionGroups,
	)
	require.NoError(t, err)
	assert.Equal(t, "gpt-5.5", loadOptions(testRegistry, activeRow.Options, activeRow.AgentProvider)[agent.OptionIDModel],
		"the confirmed model resolution must persist despite the column lacking a default-valued axis")

	stored, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.Equal(t, "gpt-5.5", loadOptions(testRegistry, stored.Options, stored.AgentProvider)[agent.OptionIDModel])
}

// TestPersistConfirmedAgentSettings_DoesNotClobberConcurrentCatalog is the regression guard for
// the option_groups CAS: a richer catalog a running provider discovers AFTER the startup handoff
// read the row (persisted via SetAgentOptionGroups on a separate, unsynchronized path) must NOT
// be overwritten by the handoff's narrower startup catalog. The handoff CAS-guards the
// option_groups write against the snapshot it read, so when the column has since moved on the
// catalog write is skipped and the discovered catalog survives.
func TestPersistConfirmedAgentSettings_DoesNotClobberConcurrentCatalog(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	agentID := "agent-catalog-cas"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(),
		Title: "catalog cas",
		Options: marshalOptions(map[string]string{
			agent.OptionIDModel:  "opus",
			agent.OptionIDEffort: "high",
		}),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))

	// The snapshot the handoff captured when it read the row, BEFORE any concurrent discovery.
	preRow, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	staleExpected := preRow.OptionGroups

	// A running provider discovers a richer catalog AFTER that read and persists it on the
	// separate SetAgentOptionGroups path (no shared lock with the handoff).
	richCatalog := mustMarshalOptionGroups(t, []*leapmuxv1.AvailableOptionGroup{
		{Id: agent.OptionIDModel, Label: "Model", Options: []*leapmuxv1.AvailableOption{{Id: "opus"}, {Id: "discovered-model"}}},
	})
	require.NotEqual(t, staleExpected, richCatalog, "precondition: the discovered catalog differs from the handoff's snapshot")
	require.NoError(t, svc.Queries.SetAgentOptionGroups(ctx, db.SetAgentOptionGroupsParams{
		OptionGroups: richCatalog, ID: agentID,
	}))

	latest := agent.Options{
		AgentID:       agentID,
		Options:       map[string]string{agent.OptionIDModel: "opus", agent.OptionIDEffort: "high"},
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}
	// The handoff lands LATE, carrying its stale snapshot as the CAS expectation.
	_, err = svc.persistConfirmedAgentSettingsPreservingStartedSettings(agentID, preRow.Options, latest, map[string]string{}, staleExpected)
	require.NoError(t, err)

	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.Equal(t, richCatalog, row.OptionGroups,
		"the concurrently-discovered catalog must survive: the handoff CAS skips its write when the column moved on")
}

func TestOpenAgent_CodexUsesProviderDefaultPermissionMode(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	startCalled := make(chan agent.Options, 1)
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		startCalled <- opts
		return opts.Options, nil
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:         t.TempDir(),
			AgentProvider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			DefaultPermissions: true,
		},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	var openResp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	agentID := openResp.GetAgent().GetId()
	require.NotEmpty(t, agentID)

	var startedOpts agent.Options
	select {
	case startedOpts = <-startCalled:
	case <-time.After(5 * time.Second):
		t.Fatal("startAgentFn not invoked within 5s")
	}
	assert.Equal(t, codex.DefaultPermissionMode, startedOpts.PermissionMode())

	require.Eventually(t, func() bool {
		row, err := svc.Queries.GetAgentByID(ctx, agentID)
		return err == nil && loadOptions(testRegistry, row.Options, row.AgentProvider)[agent.OptionIDPermissionMode] == codex.DefaultPermissionMode
	}, 5*time.Second, 20*time.Millisecond, "expected Codex permission mode to be stored as provider default")
}

// TestOpenAgent_ResponseHasNilGitStatus asserts that the immediate
// OpenAgent response carries no gitStatus — it's deliberately moved
// off the sync path and emitted via a subsequent STARTING broadcast so
// the RPC returns without forking `git status`.
func TestOpenAgent_ResponseHasNilGitStatus(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	blocked := make(chan struct{})
	svc.startAgentFn = func(ctx context.Context, _ agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		select {
		case <-blocked:
		case <-ctx.Done():
		}
		return map[string]string{}, nil
	}
	defer close(blocked)

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    initRepo(t),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	var resp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.Nil(t, resp.GetAgent().GetGitStatus(),
		"OpenAgent response must not carry gitStatus — it's deferred to the async startup broadcast")
}

// TestOpenTerminal_CatchUpReplaySurfacesStartupMessage regression-tests
// the bug where a newly-opened terminal tab showed an option "Starting
// terminal…" label instead of the backend-provided "Starting <shell>…".
//
// The client subscribes to WatchEvents only AFTER receiving the
// OpenTerminal response, so the sync-path STARTING broadcast lands with
// no watchers registered. The fix stores the phase label in the
// TerminalStartup registry so deriveTerminalStatus → the WatchEvents
// catch-up replay can surface it to the just-arriving subscriber.
func TestOpenTerminal_CatchUpReplaySurfacesStartupMessage(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	// Block the PTY spawn indefinitely so the terminal stays in STARTING
	// long enough for the WatchEvents catch-up replay to read the
	// registry.
	blocked := make(chan struct{})
	svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
		<-blocked
		return nil
	}
	defer close(blocked)

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		WorkingDir: t.TempDir(),
		Shell:      "/bin/zsh",
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var openResp leapmuxv1.OpenTerminalResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	terminalID := openResp.GetTerminalId()
	require.NotEmpty(t, terminalID)

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS)

	require.Eventually(t, func() bool {
		for _, evt := range rec.snapshot() {
			ts := evt.GetStateUpdate().GetTerminalState()
			if ts == nil || ts.GetTerminalId() != terminalID {
				continue
			}
			if ts.GetStatus() == leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTING {
				assert.Equal(t, "Starting zsh…", ts.GetStartupMessage(),
					"PrivateEvents bootstrap must surface the phase label the OpenTerminal sync prologue registered")
				return true
			}
		}
		return false
	}, 2*time.Second, 10*time.Millisecond,
		"expected a STARTING TerminalStateLevel in the PrivateEvents bootstrap")
}

// TestOpenTerminal_ResolvesDefaultShellForStartupMessage covers the
// frontend path: handleOpenTerminal sends shell="" and expects the
// backend to pick the default. The startup-panel label must therefore
// name the *resolved* binary ("Starting zsh…"), not fall back to a
// generic "Starting terminal…". Regression test for the bug where the
// label was computed from r.GetShell() before resolution.
func TestOpenTerminal_ResolvesDefaultShellForStartupMessage(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	blocked := make(chan struct{})
	svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
		<-blocked
		return nil
	}
	defer close(blocked)

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		WorkingDir: t.TempDir(),
		Shell:      "", // frontend default: let the backend resolve.
	}, w)
	require.Len(t, w.responses, 1)
	var openResp leapmuxv1.OpenTerminalResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	terminalID := openResp.GetTerminalId()

	_, _, msg, ok := svc.TerminalStartup.status(terminalID)
	require.True(t, ok, "terminal should still be in the STARTING registry (PTY spawn is blocked)")
	assert.True(t, strings.HasPrefix(msg, "Starting "),
		"startup message should start with 'Starting ' — got %q", msg)
	assert.NotEqual(t, "Starting terminal…", msg,
		"startup message must name the resolved shell, not the option fallback (got %q)", msg)
}

// TestListTerminals_SurfacesRegistryStartupMessage verifies that the
// ListTerminals handler includes startup_message on the TerminalInfo
// for terminals that are currently STARTING in the registry. Without
// this, a client refreshing mid-startup (e.g. hard reload during PTY
// spawn) falls back to the option "Starting terminal…" label.
func TestListTerminals_SurfacesRegistryStartupMessage(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	blocked := make(chan struct{})
	svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
		<-blocked
		return nil
	}
	defer close(blocked)

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		WorkingDir: t.TempDir(),
		Shell:      "/usr/bin/fish",
	}, w)
	require.Len(t, w.responses, 1)
	var openResp leapmuxv1.OpenTerminalResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	terminalID := openResp.GetTerminalId()

	wList := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure, &leapmuxv1.ListTerminalsRequest{
		TabIds: []string{terminalID},
	}, wList)
	require.Empty(t, wList.errors)
	require.Len(t, wList.responses, 1)

	var listResp leapmuxv1.ListTerminalsResponse
	require.NoError(t, proto.Unmarshal(wList.responses[0].GetPayload(), &listResp))
	require.Len(t, listResp.GetTerminals(), 1)
	ti := listResp.GetTerminals()[0]
	assert.Equal(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTING, ti.GetStatus())
	assert.Equal(t, "Starting fish…", ti.GetStartupMessage())
}

func TestOpenTerminal_TitlePersistedBeforePTYRegistrationHydratesManagerMeta(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	releaseStart := make(chan struct{})
	defer func() {
		select {
		case <-releaseStart:
		default:
			close(releaseStart)
		}
	}()
	svc.startTerminalFn = func(ctx context.Context, opts terminal.Options, outFn terminal.OutputHandler, exitFn terminal.ExitHandler) error {
		<-releaseStart
		return svc.Terminals.StartTerminal(ctx, opts, outFn, exitFn)
	}

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		WorkingDir: t.TempDir(),
		Shell:      testutil.TestShell(),
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var openResp leapmuxv1.OpenTerminalResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	terminalID := openResp.GetTerminalId()
	require.NotEmpty(t, terminalID)
	testutil.RegisterTerminalCleanup(t, svc.Terminals, terminalID)

	const title = "Terminal Ada"
	wTitle := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerTerminalServiceRenameTerminalProcedure, &leapmuxv1.RenameTerminalRequest{
		TerminalId: terminalID,
		Title:      title,
	}, wTitle)
	require.Empty(t, wTitle.errors)
	rowBeforeStart, err := svc.Queries.GetTerminal(ctx, terminalID)
	require.NoError(t, err)
	require.Equal(t, title, rowBeforeStart.Title)

	wResize := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerTerminalServiceResizeTerminalProcedure, &leapmuxv1.ResizeTerminalRequest{
		TerminalId: terminalID,
		Cols:       100,
		Rows:       40,
	}, wResize)
	require.Empty(t, wResize.errors)

	close(releaseStart)

	require.Eventually(t, func() bool {
		meta, ok := svc.Terminals.GetMeta(terminalID)
		return ok && meta.Title == title
	}, 5*time.Second, 20*time.Millisecond,
		"terminal manager metadata should pick up the DB title written before PTY registration")

	svc.Shutdown()

	row, err := svc.Queries.GetTerminal(ctx, terminalID)
	require.NoError(t, err)
	assert.Equal(t, title, row.Title,
		"shutdown snapshot must not overwrite the pre-start title with empty manager metadata")

}

// TestOpenAgent_CatchUpReplaySurfacesStartupMessage mirrors the
// terminal regression test for agents: a WatchEvents subscriber that
// attaches after the initial STARTING broadcast should see the current
// phase label via catch-up replay, not an empty string.
func TestOpenAgent_CatchUpReplaySurfacesStartupMessage(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	// Block startAgent so the goroutine settles after setting phase 2
	// ("Starting Claude Code…") and waits there — the registry entry
	// then holds that phase label for replay.
	blocked := make(chan struct{})
	svc.startAgentFn = func(ctx context.Context, _ agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		select {
		case <-blocked:
		case <-ctx.Done():
		}
		return map[string]string{}, nil
	}
	defer close(blocked)

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    initRepo(t),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, w)
	require.Len(t, w.responses, 1)
	var openResp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	agentID := openResp.GetAgent().GetId()

	// Wait until the goroutine has entered phase 2 so the
	// registry holds "Starting Claude Code…" (the last registered
	// message before startAgent blocks).
	require.Eventually(t, func() bool {
		_, _, msg, ok := svc.AgentStartup.status(agentID)
		return ok && msg == "Starting Claude Code…"
	}, 5*time.Second, 20*time.Millisecond,
		"expected runAgentStartup to reach phase 2 before startAgent blocks")

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)

	var foundStarting bool
	for _, evt := range rec.snapshot() {
		st := evt.GetStateUpdate().GetAgentState()
		if st == nil || st.GetAgentId() != agentID || st.GetStatus() != leapmuxv1.AgentStatus_AGENT_STATUS_STARTING {
			continue
		}
		assert.Equal(t, "Starting Claude Code…", st.GetStartupMessage(),
			"PrivateEvents bootstrap snapshot must surface the phase label stored in the registry")
		foundStarting = true
		break
	}
	require.True(t, foundStarting, "expected a STARTING AgentStateLevel in the PrivateEvents bootstrap snapshot")
}

// TestOpenAgent_ActiveBroadcastCarriesGitStatus asserts that once
// runAgentStartup finishes, PrivateEvents delivers ACTIVE for the agent
// and a GitRepoStateLevel for its git repository.
func TestOpenAgent_ActiveBroadcastCarriesGitStatus(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	repoDir := initRepo(t)
	startup := holdAgentStartup(t, svc)

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    repoDir,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, w)
	require.Len(t, w.responses, 1)
	var openResp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	agentID := openResp.GetAgent().GetId()
	require.NotEmpty(t, agentID)

	rec := startPrivateEventRecorder(t, svc,
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS,
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_GIT_REPOS,
	)

	wWatch := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: agentID, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_LATEST, ReplayId: 1}},
	}, wWatch)
	waitForFullStartupAgentWatch(t, wWatch, agentID)
	startup.release()

	require.Eventually(t, func() bool {
		var sawActive, sawGit bool
		for _, evt := range rec.snapshot() {
			if st := evt.GetStateUpdate().GetAgentState(); st != nil && st.GetAgentId() == agentID && st.GetStatus() == leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE {
				sawActive = true
			}
			if gr := evt.GetStateUpdate().GetGitRepo(); gr != nil && gr.GetStatus() != nil {
				sawGit = true
			}
		}
		return sawActive && sawGit
	}, 5*time.Second, 20*time.Millisecond, "expected ACTIVE AgentStateLevel and GitRepoStateLevel")
}

// TestBuildAgentStatusChange covers the per-status AgentStatusChange
// constructors. Race-free companion to TestOpenAgent_ActiveBroadcastCarriesGitStatus:
// locks in the field mapping without routing through the broadcast fan-out.
func TestBuildAgentStatusChange(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	dbAgent := &db.Agent{
		ID:            "agent-bac",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Options: marshalOptions(map[string]string{
			agent.OptionIDModel:  "opus[1m]",
			agent.OptionIDEffort: "xhigh",
		}),
		WorkingDir: t.TempDir(),
	}

	t.Run("STARTING carries startupMessage and gitStatus, no option groups", func(t *testing.T) {
		gs := &leapmuxv1.GitRepoStatus{Branch: "main", OriginUrl: "https://example.com/repo.git"}
		sc := buildAgentStartingStatus(dbAgent, "Checking Git status…", gs, nil)
		assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, sc.GetStatus())
		assert.Equal(t, "Checking Git status…", sc.GetStartupMessage())
		assert.Empty(t, sc.GetStartupError())
		assert.Same(t, gs, sc.GetGitStatus(), "gitStatus must flow through without a copy")
		// OptionGroups are deliberately skipped for non-ACTIVE so a STARTING
		// broadcast doesn't overwrite the frontend's last-known catalog with an
		// empty slice.
		assert.Empty(t, sc.GetOptionGroups())
	})

	t.Run("STARTUP_FAILED carries startupError and gitStatus", func(t *testing.T) {
		gs := &leapmuxv1.GitRepoStatus{Branch: "main"}
		sc := buildAgentFailedStatus(dbAgent, "exec: claude: not found", gs)
		assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED, sc.GetStatus())
		assert.Equal(t, "exec: claude: not found", sc.GetStartupError())
		assert.Empty(t, sc.GetStartupMessage())
		assert.Same(t, gs, sc.GetGitStatus())
	})

	t.Run("STARTING with empty message and nil gitStatus", func(t *testing.T) {
		sc := buildAgentStartingStatus(dbAgent, "", nil, nil)
		assert.Nil(t, sc.GetGitStatus(), "nil gitStatus must flow through unchanged (no auto-fetch)")
		assert.Empty(t, sc.GetStartupMessage())
		assert.Empty(t, sc.GetStartupError())
	})

	t.Run("ACTIVE states no startup detail", func(t *testing.T) {
		sc := svc.buildAgentActiveStatus(dbAgent, nil)
		assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, sc.GetStatus())
		assert.Empty(t, sc.GetStartupError())
		assert.Empty(t, sc.GetStartupMessage())
	})

	// Every status these builders make is a FULL status change, and a full
	// change states one of the three queue-head dispatch values. UNSPECIFIED
	// is reserved for a partial change, where it means "no update" (see
	// BroadcastGitStatus).
	t.Run("every full status states the queue-head dispatch", func(t *testing.T) {
		for name, sc := range map[string]*leapmuxv1.AgentStatusChange{
			"STARTING":       buildAgentStartingStatus(dbAgent, "", nil, nil),
			"STARTUP_FAILED": buildAgentFailedStatus(dbAgent, "boom", nil),
			"INACTIVE":       buildAgentInactiveStatus(dbAgent, nil),
			// The Manager holds no process for this agent.
			"ACTIVE without a process": svc.buildAgentActiveStatus(dbAgent, nil),
		} {
			assert.Equal(t, leapmuxv1.QueuedInputDispatch_QUEUED_INPUT_DISPATCH_NONE, sc.GetQueuedInputDispatch(), name)
		}
	})
}

// TestBuildTerminalStatusChange covers the per-status TerminalStatusChange
// constructors, mirroring TestBuildAgentStatusChange.
func TestBuildTerminalStatusChange(t *testing.T) {
	t.Parallel()

	t.Run("STARTING carries startupMessage, empty error", func(t *testing.T) {
		sc := buildTerminalStartingStatus("Starting zsh…", nil)
		assert.Equal(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTING, sc.GetStatus())
		assert.Equal(t, "Starting zsh…", sc.GetStartupMessage())
		assert.Empty(t, sc.GetStartupError())
	})

	t.Run("STARTUP_FAILED carries startupError, empty message", func(t *testing.T) {
		sc := buildTerminalFailedStatus("fork: permission denied")
		assert.Equal(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED, sc.GetStatus())
		assert.Equal(t, "fork: permission denied", sc.GetStartupError())
		assert.Empty(t, sc.GetStartupMessage())
	})

}

// TestOpenAgent_StartupFailurePhaseCarriesGitStatus asserts that when
// startAgent fails, the STARTUP_FAILED broadcast still carries the
// gitStatus computed during the pre-startAgent phase, so the frontend
// can render branch info alongside the error.
func TestOpenAgent_StartupFailurePhaseCarriesGitStatus(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(_ context.Context, _ agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("forced startup failure")
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    initRepo(t),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, w)
	require.Len(t, w.responses, 1)
	var openResp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	agentID := openResp.GetAgent().GetId()

	rec := startPrivateEventRecorder(t, svc,
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS,
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_GIT_REPOS,
	)

	require.Eventually(t, func() bool {
		var sawFailed, sawGit bool
		for _, evt := range rec.snapshot() {
			if st := evt.GetStateUpdate().GetAgentState(); st != nil && st.GetAgentId() == agentID && st.GetStatus() == leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED {
				assert.NotEmpty(t, st.GetStartupError(), "STARTUP_FAILED must carry the error")
				sawFailed = true
			}
			if gr := evt.GetStateUpdate().GetGitRepo(); gr != nil && gr.GetStatus() != nil {
				sawGit = true
			}
		}
		return sawFailed && sawGit
	}, 5*time.Second, 20*time.Millisecond, "expected STARTUP_FAILED AgentStateLevel and GitRepoStateLevel")
}

// A failed startup retains its open row and persisted error for the startup panel.
func TestOpenAgent_StartupFailureRetainsOpenRowAndError(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	const failure = "forced startup failure: boom"
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New(failure)
	}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	agentID := resp.GetAgent().GetId()
	require.NotEmpty(t, agentID)
	svc.AgentStartup.WaitForInFlight()
	row, err := svc.Queries.GetAgentByID(t.Context(), agentID)
	require.NoError(t, err)
	assert.False(t, row.ClosedAt.Valid, "the failed agent remains reachable until the user closes its tab")
	assert.Contains(t, row.StartupError, failure)
	status, errorText, _, found := svc.AgentStartup.status(agentID)
	require.True(t, found)
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED, status)
	assert.Equal(t, row.StartupError, errorText)
}

// TestExecuteCreateWorktree_FailureIsRecoverable is a unit test of the
// executeGitMode mutation path: when `git worktree add` fails (here
// because the repo root is invalid), the helper reports the error without
// leaving any persistent state. validateGitMode would have caught the bad
// input in a real RPC, but this bypass proves the execute-side error path
// is clean — the caller gets err, no rollback metadata, and no DB row.
func TestExecuteCreateWorktree_FailureIsRecoverable(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	plan, err := svc.validateGitMode(t.Context(), repo, createWorktreeSetup("feature/x", ""))
	require.NoError(t, err)
	run(t, repo, "git", "branch", plan.BranchName)
	result, err := svc.executeCreateWorktree(t.Context(), plan)
	require.ErrorContains(t, err, "failed to create worktree")
	require.ErrorContains(t, err, "already exists")
	require.NoDirExists(t, plan.WorktreePath)
	require.True(t, localBranchExists(t, repo, plan.BranchName))
	_, err = svc.Queries.GetWorktreeByPath(t.Context(), plan.WorktreePath)
	require.ErrorIs(t, err, sql.ErrNoRows)
	assert.False(t, result.Rollback.HasPartialMutation(),
		"a worktree add that never created the dir should not signal partial mutation")
}

// TestOpenAgent_BroadcastsRollbackLabelOnStartFailure asserts the
// STARTING-phase broadcast sequence when phase 0 succeeds but phase 2
// (subprocess startup) fails: the tab sees "Creating worktree …" then
// "Rolling back worktree …" then STARTUP_FAILED with the injected error.
func TestOpenAgent_BroadcastsRollbackLabelOnStartFailure(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	startEntered, failStart := make(chan struct{}), make(chan struct{})
	releaseStart := sync.OnceFunc(func() { close(failStart) })
	defer func() { releaseStart(); drainAllInFlight(svc) }()
	svc.startAgentFn = func(ctx context.Context, _ agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		close(startEntered)
		select {
		case <-failStart:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return nil, errors.New("forced start failure")
	}

	// Subscribe on PrivateEvents before OpenAgent runs so every published
	// AgentStateLevel phase transition is observed in publication order (even
	// if rapid state transitions coalesce on the async delivery loop).
	var statesMu sync.Mutex
	var publishedStates []*leapmuxv1.AgentStateLevel
	subCtx, subCancel := context.WithCancel(context.Background())
	subDone := make(chan error, 1)
	bootstrapped := make(chan struct{})
	var bootOnce sync.Once
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	subOpts := PrivateSubscribeOptions{
		Domains: map[leapmuxv1.WorkerStateDomain]bool{
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS: true,
		},
		Visible: func(evt *leapmuxv1.WorkerPrivateEvent) bool {
			if !privateEventVisible(caller, evt) {
				return false
			}
			if st := evt.GetStateUpdate().GetAgentState(); st != nil {
				statesMu.Lock()
				publishedStates = append(publishedStates, proto.CloneOf(st))
				statesMu.Unlock()
			}
			return true
		},
	}
	go func() {
		subDone <- svc.PrivateEvents.SnapshotAndSubscribe(
			subCtx,
			svc.RegisteredBy(),
			subOpts,
			func(ctx context.Context, _ userid.UserID) (PrivateSnapshotResult, error) {
				return svc.buildPrivateEventsSnapshot(ctx, caller, subOpts)
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				if evt.GetStateUpdate().GetBootstrapComplete() != nil {
					bootOnce.Do(func() { close(bootstrapped) })
				}
				return nil
			},
		)
	}()
	t.Cleanup(func() {
		subCancel()
		err := <-subDone
		_ = err
	})
	<-bootstrapped

	repoDir := initRepo(t)
	branchName := "feature/rollback-label"
	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    repoDir,
			GitSetup:      createWorktreeSetup(branchName, ""),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var openResp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	agentID := openResp.GetAgent().GetId()

	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	select {
	case <-startEntered:
	case <-ctx.Done():
		t.Fatal("provider startup never reached the injected failure")
	}

	status, _, _, found := svc.AgentStartup.status(agentID)
	require.True(t, found)
	require.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, status)
	require.DirExists(t, expectedWorktreePath(t, repoDir, branchName))

	// Wait for startup to return, including rollback and status broadcasts.
	// A polling deadline makes this assertion depend on Git and filesystem
	// speed on a loaded runner.
	releaseStart()
	svc.AgentStartup.WaitForInFlight()
	status, _, _, found = svc.AgentStartup.status(agentID)
	require.True(t, found)
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED, status)

	// Walk the full sequence of published AgentStateLevel updates for agentID.
	phase0Index, rollbackIndex, failedIndex := -1, -1, -1
	var failedError string
	statesMu.Lock()
	snapshot := append([]*leapmuxv1.AgentStateLevel(nil), publishedStates...)
	statesMu.Unlock()
	for index, st := range snapshot {
		if st.GetAgentId() != agentID {
			continue
		}
		switch st.GetStatus() {
		case leapmuxv1.AgentStatus_AGENT_STATUS_STARTING:
			if strings.Contains(st.GetStartupMessage(), "Creating worktree") && strings.Contains(st.GetStartupMessage(), branchName) {
				if phase0Index < 0 {
					phase0Index = index
				}
			}
			if strings.Contains(st.GetStartupMessage(), "Rolling back worktree") && strings.Contains(st.GetStartupMessage(), branchName) {
				if rollbackIndex < 0 {
					rollbackIndex = index
				}
			}
		case leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED:
			if failedIndex < 0 {
				failedIndex = index
			}
			failedError = st.GetStartupError()
		default:
			// Only the STARTING progress messages and the terminal
			// STARTUP_FAILED matter to this assertion.
		}
	}
	require.NotEqual(t, -1, phase0Index, `expected STARTING "Creating worktree %q…" broadcast`, branchName)
	require.NotEqual(t, -1, rollbackIndex, `expected STARTING "Rolling back worktree %q…" broadcast`, branchName)
	require.NotEqual(t, -1, failedIndex, "expected final STARTUP_FAILED broadcast")
	assert.Less(t, phase0Index, rollbackIndex)
	assert.Less(t, rollbackIndex, failedIndex)
	assert.Contains(t, failedError, "forced start failure")

	// After rollback completes, the worktree dir and branch should be gone.
	assert.NoDirExists(t, expectedWorktreePath(t, repoDir, branchName))
	assert.False(t, localBranchExists(t, repoDir, branchName))
}

// TestExecuteGitMode_HonorsCtxCancellation verifies executeGitMode exits
// early when the context is cancelled between shell-outs. This is the
// unit-level guarantee that a CloseTab mid-phase-0 does not run expensive
// git commands against a doomed tab.
func TestExecuteGitMode_HonorsCtxCancellation(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled before call

	result, err := svc.executeGitMode(ctx, gitModePlan{Mode: gitModeUseCurrent, WorkingDir: t.TempDir()})
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, result.Rollback.HasPartialMutation())
}

// TestBuildTerminalStatusChange_CarriesGitInfo locks in the wire contract
// that replaced the dropped OpenTerminalResponse.git_branch /
// git_origin_url / git_toplevel fields: runTerminalStartup's phase-1
// STARTING broadcast populates these on the TerminalStatusChange, and the
// frontend reads them into the tab. A regression here (e.g. someone
// re-pointing the proto fields) would be caught without depending on
// goroutine timing.
func TestBuildTerminalStatusChange_CarriesGitInfo(t *testing.T) {
	t.Parallel()

	sc := buildTerminalStartingStatus("Starting zsh…", &leapmuxv1.GitRepoStatus{
		Branch:    "feature/x",
		OriginUrl: "git@example.com:org/repo.git",
		Toplevel:  "/home/u/repo",
	})
	assert.Equal(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTING, sc.GetStatus())
	assert.Equal(t, "Starting zsh…", sc.GetStartupMessage())
	assert.Equal(t, "feature/x", sc.GetGitStatus().GetBranch())
	assert.Equal(t, "git@example.com:org/repo.git", sc.GetGitStatus().GetOriginUrl())
	assert.Equal(t, "/home/u/repo", sc.GetGitStatus().GetToplevel())
}

// TestRelaunchForStartupSettingsChange_AFailedLaunchReportsNoProcess pins the
// distinction runAgentStartup needs to avoid announcing a healthy agent that is
// gone.
//
// restartAgentLocked stops the old process before it starts the new one, so a
// start that fails leaves the tab with none. Broadcasting ACTIVE then tells every
// connected watcher the agent is fine, while a fresh subscriber reads INACTIVE
// from the manager and the two disagree until something else moves the status.
func TestRelaunchForStartupSettingsChange_AFailedLaunchReportsNoProcess(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, assert.AnError
	}
	seedOpenAgent(t, svc, "agent-1", true)
	row := requireAgentRow(t, svc, "agent-1")
	opts := svc.baseAgentOptions("agent-1", row.WorkingDir, row.AgentProvider)
	_, err := svc.InputQueue.TurnStarted(t.Context(), "agent-1", false)
	require.NoError(t, err)

	_, running := svc.relaunchForStartupSettingsChange("agent-1", row.AgentProvider, opts, row)
	assert.False(t, running,
		"the relaunch stopped the old process and started none; reporting a live process announces ACTIVE for a dead agent")
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.False(t, snapshot.ActiveTurn)
	assert.True(t, snapshot.Paused)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED, snapshot.PauseReason)
}

// TestRelaunchForStartupSettingsChange_AFailedMintKeepsTheOldProcess is the
// other side. The mint runs BEFORE the stop, so a mint that fails leaves the old
// process serving the tab -- ACTIVE is then the truth, and tearing the tab down
// would be the wrong report.
func TestRelaunchForStartupSettingsChange_AFailedMintKeepsTheOldProcess(t *testing.T) {
	t.Parallel()

	ipc := &agentIPCRecorder{failWith: ErrMissingIdentity}
	svc, _, _ := setupTestService(t, withRemoteIPC(ipc))
	rec := newStartRecorder()
	rec.install(svc)
	seedOpenAgent(t, svc, "agent-1", true)
	row := requireAgentRow(t, svc, "agent-1")
	opts := svc.baseAgentOptions("agent-1", row.WorkingDir, row.AgentProvider)
	_, err := svc.InputQueue.TurnStarted(t.Context(), "agent-1", false)
	require.NoError(t, err)

	_, running := svc.relaunchForStartupSettingsChange("agent-1", row.AgentProvider, opts, row)
	assert.True(t, running,
		"a failed mint returns before the stop, so the old process still serves the tab")
	assert.Empty(t, rec.ids(), "no process may start when its control socket cannot be scoped to a user")
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.True(t, snapshot.ActiveTurn)
	assert.False(t, snapshot.Paused)
}
