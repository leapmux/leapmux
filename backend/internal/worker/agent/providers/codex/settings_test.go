package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type codexRecordedRequest struct {
	Method string
	Params map[string]interface{}
}

func newCodexAgentForRPC(t *testing.T, respond func(method string) agenttest.RPCReply) (*Agent, *agenttest.Sink, func() []codexRecordedRequest) {
	t.Helper()
	return newCodexAgentForRPCRequests(t, func(request codexRecordedRequest) agenttest.RPCReply { return respond(request.Method) })
}

// newCodexAgentForRPCWithClock builds the agent of newCodexAgentForRPC on
// clock. A nil clock selects the real clock. A test that drives a mock clock
// reaches the agent's timers without a sleep.
func newCodexAgentForRPCWithClock(t *testing.T, clock quartz.Clock, respond func(method string) agenttest.RPCReply) (*Agent, *agenttest.Sink, func() []codexRecordedRequest) {
	t.Helper()
	return newCodexAgentForRPCRequests(t, func(request codexRecordedRequest) agenttest.RPCReply { return respond(request.Method) }, clock)
}

// newCodexAgentForRPCRequests is newCodexAgentForRPC for a fake whose reply depends on
// the parameters of the request.
func newCodexAgentForRPCRequests(t *testing.T, respond func(request codexRecordedRequest) agenttest.RPCReply, clocks ...quartz.Clock) (*Agent, *agenttest.Sink, func() []codexRecordedRequest) {
	t.Helper()
	return newCodexAgentForAsyncRPCRequests(t, func(request codexRecordedRequest, reply func(agenttest.RPCReply)) { reply(respond(request)) }, clocks...)
}

// newCodexAgentForAsyncRPCRequests lets a test delay one reply without blocking other requests.
//
// The end of each turn also asks for the cost of the thread, in the background.
// The fixture answers that request with no cost and does not list it, because
// it can arrive between any two requests of a test.
func newCodexAgentForAsyncRPCRequests(t *testing.T, respond func(codexRecordedRequest, func(agenttest.RPCReply)), clocks ...quartz.Clock) (*Agent, *agenttest.Sink, func() []codexRecordedRequest) {
	t.Helper()
	isThreadCost := func(request codexRecordedRequest) bool {
		return request.Method == codexMethodAccountUsageRead && request.Params["threadId"] != nil
	}
	a, sink, requests := newCodexAgentForEachRPCRequest(t, func(request codexRecordedRequest, reply func(agenttest.RPCReply)) {
		if isThreadCost(request) {
			reply(agenttest.RPCReply{Result: json.RawMessage(`{"summary":{},"threadUsage":null}`)})
			return
		}
		respond(request, reply)
	}, clocks...)
	return a, sink, func() []codexRecordedRequest { return slices.DeleteFunc(requests(), isThreadCost) }
}

// newCodexAgentForEachRPCRequest gives a test every request, also the one for the
// cost of the thread.
func newCodexAgentForEachRPCRequest(t *testing.T, respond func(codexRecordedRequest, func(agenttest.RPCReply)), clocks ...quartz.Clock) (*Agent, *agenttest.Sink, func() []codexRecordedRequest) {
	t.Helper()
	var clock quartz.Clock
	if len(clocks) > 0 {
		clock = clocks[0]
	}

	ctx, cancel := context.WithCancel(context.Background())
	readPipe, writePipe, err := os.Pipe()
	require.NoError(t, err)
	peerError := make(chan error, 1)

	sink := &agenttest.Sink{}
	agent := &Agent{
		workingDir: "/work",
		JSONRPCProcess: providerkit.JSONRPCProcess{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
			AgentID:     "test-codex",
			Stdin:       writePipe,
			Ctx:         ctx,
			Cancel:      cancel,
			ProcessDone: make(chan struct{}),
			StderrDone:  make(chan struct{}),
			Clock:       clock,
		})},
		model:             "gpt-5.4",
		effort:            "high",
		permissionMode:    DefaultPermissionMode,
		permissionProfile: contracts.CodexOptionDefaultPermissionProfile,
		collaborationMode: contracts.CodexOptionDefaultCollaborationMode,
		serviceTier:       contracts.CodexOptionDefaultServiceTier,
		sink:              agent.NewProviderServices(sink),
	}
	agent.SkipStderr()

	var (
		mu       sync.Mutex
		requests []codexRecordedRequest
	)

	go func() {
		scanner := bufio.NewScanner(readPipe)
		defer func() {
			peerError <- errors.Join(scanner.Err(), readPipe.Close())
		}()
		for scanner.Scan() {
			var req struct {
				ID     int64                  `json:"id"`
				Method string                 `json:"method"`
				Params map[string]interface{} `json:"params"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
				continue
			}
			request := codexRecordedRequest{Method: req.Method, Params: req.Params}
			mu.Lock()
			requests = append(requests, request)
			mu.Unlock()
			requestID := req.ID
			respond(request, func(reply agenttest.RPCReply) { agent.Deliver(requestID, agenttest.JSONRPCResponse(requestID, reply)) })
		}
	}()

	t.Cleanup(func() {
		cancel()
		// Some tests simulate exit before cleanup. Only this cleanup closes an active fake process.
		select {
		case <-agent.ProcessDone():
		default:
			agent.SimulateExitForTest()
		}
		// Stop closes the writer. The error channel then waits for the reader.
		// Closing a pipe reader during a synchronous Windows read can deadlock.
		agent.Process.Stop()
		// A test that marks the process stopped (SetStoppedForTest) makes Stop
		// return at once, with the writer still open. The fixture therefore
		// closes the writer itself. A second close only returns os.ErrClosed.
		_ = writePipe.Close()
		require.NoError(t, <-peerError)
	})

	return agent, sink, func() []codexRecordedRequest {
		mu.Lock()
		defer mu.Unlock()
		out := make([]codexRecordedRequest, len(requests))
		copy(out, requests)
		return out
	}
}

func TestCodexRPCFixtureStopsAfterCleanup(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name   string
		active bool
		exited bool
	}{
		{name: "idle"},
		{name: "active", active: true},
		{name: "exited", active: true, exited: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var peer *Agent
			t.Run("fixture", func(t *testing.T) {
				peer, _, _ = newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
					return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
				})
				if test.active {
					_, err := peer.SendRequest("test/cleanup", json.RawMessage(`{}`), 30*time.Second)
					require.NoError(t, err)
				}
				if test.exited {
					peer.SimulateExitForTest()
				}
			})
			require.NotNil(t, peer)
			assert.True(t, peer.IsStopped(), "cleanup must stop the asynchronous writer")
			assert.ErrorIs(t, peer.Context().Err(), context.Canceled)
			select {
			case <-peer.ProcessDone():
			default:
				t.Error("cleanup did not complete the fake process lifecycle")
			}
		})
	}
}

func TestCodexUpdateSettingsPublishesValuesWhilePermissionsWaitForTheThread(t *testing.T) {
	t.Parallel()

	a, sink, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})

	updated := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:                    "gpt-5.2",
		agent.OptionIDEffort:                   "low",
		agent.OptionIDPermissionMode:           ModeNever,
		contracts.CodexOptionPermissionProfile: ProfileReadOnly,
		contracts.CodexOptionServiceTier:       "fast",
	})
	require.True(t, updated.AppliedLive)

	// No thread exists yet, so the permission change waits for the thread start.
	assert.Empty(t, requests(), "active settings must not read thread-agnostic global config")
	assert.Equal(t, "gpt-5.2", a.model)
	assert.Equal(t, "low", a.effort)
	assert.Equal(t, ModeNever, a.permissionMode)
	assert.Equal(t, ProfileReadOnly, a.permissionProfile)
	assert.Equal(t, "fast", a.serviceTier)

	require.Equal(t, 1, sink.SettingsRefreshCount())
	refresh := sink.LastSettingsRefresh()
	assert.Equal(t, "gpt-5.2", refresh.Model)
	assert.Equal(t, "low", refresh.Effort)
	assert.Empty(t, refresh.PermissionMode)
	assert.NotContains(t, refresh.Options, contracts.CodexOptionPermissionProfile)
	assert.Equal(t, agent.OptionSettlementUnresolved, updated.Settlements[agent.OptionIDPermissionMode].State)
	assert.Equal(t, agent.OptionSettlementUnresolved, updated.Settlements[contracts.CodexOptionPermissionProfile].State)
}

func TestCodexUpdateSettingsPreservesRequestedThreadSettings(t *testing.T) {
	t.Parallel()

	a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})

	updated := a.UpdateSettings(map[string]string{
		agent.OptionIDEffort:                   "low",
		agent.OptionIDPermissionMode:           ModeNever,
		contracts.CodexOptionPermissionProfile: ProfileDangerFullAccess,
		contracts.CodexOptionServiceTier:       ServiceTierFast,
	})

	require.True(t, updated.AppliedLive)
	assert.Equal(t, "low", a.effort)
	assert.Equal(t, ModeNever, a.permissionMode)
	assert.Equal(t, ProfileDangerFullAccess, a.permissionProfile)
	assert.Equal(t, ServiceTierFast, a.serviceTier)
	assert.Empty(t, requests())
}

// Auto is the user's choice to run the model's default, and the next turn/start states
// it as a null effort. The refresh must keep reporting Auto, never the level that the
// default resolves to.
func TestCodexPublishSettings_KeepsAHeldAuto(t *testing.T) {
	t.Parallel()

	a, sink, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})

	a.effort = agent.EffortAuto
	a.model = "gpt-5.4"
	a.availableModels = []*agent.ModelInfo{
		{Id: "gpt-5.4", DefaultEffort: "high"},
		{Id: "gpt-5.2", DefaultEffort: "medium"},
	}

	a.publishSettings()

	assert.Equal(t, agent.EffortAuto, a.effort)
	require.Equal(t, 1, sink.SettingsRefreshCount())
	assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort)
}

// codexObservedEffort is the level that the effort group reports as running while
// nobody chose an effort. The browser shows it as "<Level> (configured)".
func codexObservedEffort(a *Agent) string {
	return optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort).GetObservedValue()
}

// An agent that holds no effort reports no current effort, and the refresh carries
// none, so nothing stores a level that nobody chose. The effort group reports the level
// that runs as observed:
//   - the level that the last thread/settings/updated echoed (Codex's clamp);
//   - else the configured level, which the next turn states;
//   - else the model's default from the live catalog, which a null effort runs;
//   - else none.
//
// It never reports Auto, which nobody chose.
func TestCodexPublishSettings_AnUnsetEffortReportsTheLevelThatRunsAsObserved(t *testing.T) {
	t.Parallel()

	levels := []*agent.EffortInfo{{Id: agent.EffortAuto}, {Id: "xhigh"}, {Id: "high"}, {Id: "low"}}
	for _, test := range []struct {
		name       string
		models     []*agent.ModelInfo
		configured string
		echoed     string
		want       string
	}{
		{name: "the echo states the level", models: []*agent.ModelInfo{{Id: "gpt-5.4", DefaultEffort: "high", SupportedEfforts: levels}}, configured: "max", echoed: "xhigh", want: "xhigh"},
		{name: "the configuration states the level", models: []*agent.ModelInfo{{Id: "gpt-5.4", DefaultEffort: "high", SupportedEfforts: levels}}, configured: "low", want: "low"},
		{name: "the catalog states the default", models: []*agent.ModelInfo{{Id: "gpt-5.4", DefaultEffort: "high", SupportedEfforts: levels}}, want: "high"},
		{name: "the model states no default", models: []*agent.ModelInfo{{Id: "gpt-5.4", SupportedEfforts: levels}}, want: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			})
			a.effort = ""
			a.model = "gpt-5.4"
			a.availableModels = test.models
			a.configuredEffort = test.configured
			a.echoedEffort = test.echoed

			a.publishSettings()

			assert.Empty(t, a.effort, "no reported level becomes the selection")
			assert.Empty(t, sink.LastSettingsRefresh().Effort)
			assert.NotContains(t, a.SettingsSnapshot().SurfacedOptions, agent.OptionIDEffort)
			assert.Equal(t, test.want, codexObservedEffort(a))
		})
	}
}

// A chosen level and a chosen Auto are the current value, and the group reports no
// observed value beside them.
func TestCodexOptionGroups_AChosenEffortHasNoObservedValue(t *testing.T) {
	t.Parallel()

	for _, selection := range []string{agent.EffortAuto, "low"} {
		a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		})
		a.effort = selection
		a.configuredEffort = "high"
		a.availableModels = codexDefaultModels
		group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
		require.NotNil(t, group)
		assert.Equal(t, selection, group.GetCurrentValue())
		assert.Empty(t, group.GetObservedValue(), "selection %q", selection)
	}
}

// codexRefreshRecorder keeps each settings refresh map as Codex sent it. The Worker
// merges a refresh as a delta: an empty value deletes the stored key, and an absent
// key keeps it. The test sink reads an absent key and an empty value alike.
type codexRefreshRecorder struct {
	*agenttest.Sink
	mu        sync.Mutex
	refreshes []optionmap.Map
}

func (r *codexRefreshRecorder) PersistSettingsRefresh(refresh optionmap.Map) {
	r.mu.Lock()
	r.refreshes = append(r.refreshes, refresh.Clone())
	r.mu.Unlock()
	r.Sink.PersistSettingsRefresh(refresh)
}

func (r *codexRefreshRecorder) last(t *testing.T) optionmap.Map {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	require.NotEmpty(t, r.refreshes)
	return r.refreshes[len(r.refreshes)-1]
}

// A refresh is a delta that the Worker merges, and an empty value DELETES the stored
// key. publishSettings and thread/settings/updated send their refresh
// asynchronously, so an empty effort could delete a choice that the Worker stored a
// moment earlier. While nobody chose an effort, the refresh omits it. A chosen
// effort is sent.
func TestCodexSettingsRefreshOmitsAnUnsetEffort(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name      string
		selection string
	}{
		{name: "an unset effort"},
		{name: "a chosen level", selection: "low"},
		{name: "a chosen auto", selection: agent.EffortAuto},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			})
			recorder := &codexRefreshRecorder{Sink: sink}
			a.sink = agent.NewProviderServices(recorder)
			a.threadID = "thread-1"
			a.effort = test.selection
			a.availableModels = codexDefaultModels

			a.publishSettings()
			published, present := recorder.last(t)[agent.OptionIDEffort]
			assert.Equal(t, test.selection != "", present, "publishSettings")
			assert.Equal(t, test.selection, published)

			a.handleThreadSettingsUpdated(json.RawMessage(`{"threadId":"thread-1","threadSettings":{"model":"gpt-5.4","effort":"high"}}`))
			echoed, present := recorder.last(t)[agent.OptionIDEffort]
			assert.Equal(t, test.selection != "", present, "thread/settings/updated")
			if test.selection == "" {
				assert.Empty(t, echoed)
			}
		})
	}
}

func TestCodexSettingsRefreshWaitsForPermissionAcknowledgment(t *testing.T) {
	t.Parallel()
	a, sink, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.Mu.Lock()
	a.threadID = "thread-1"
	a.permissionMode = ModeNever
	a.permissionProfile = ProfileDangerFullAccess
	a.permissionsAcknowledged = false
	a.Mu.Unlock()

	a.publishSettings()
	assert.Empty(t, sink.LastSettingsRefresh().PermissionMode)
	assert.NotContains(t, sink.LastSettingsRefresh().Options, contracts.CodexOptionPermissionProfile)
	a.handleThreadSettingsUpdated(json.RawMessage(`{"threadId":"thread-1","threadSettings":{"model":"gpt-5.4"}}`))
	assert.Equal(t, "gpt-5.4", sink.LastSettingsRefresh().Model)
	assert.Empty(t, sink.LastSettingsRefresh().PermissionMode)
	assert.NotContains(t, sink.LastSettingsRefresh().Options, contracts.CodexOptionPermissionProfile)
	unchanged := a.UpdateSettings(codexPermissionPresets()[agent.PermissionPresetBypass])
	assert.Equal(t, agent.OptionSettlementUnresolved, unchanged.Settlements[agent.OptionIDPermissionMode].State)
	assert.Equal(t, agent.OptionSettlementUnresolved, unchanged.Settlements[contracts.CodexOptionPermissionProfile].State)

	a.acknowledgePermissions(codexPermissionSettings{mode: ModeNever, profile: ProfileDangerFullAccess})
	a.publishSettings()
	assert.Equal(t, ModeNever, sink.LastSettingsRefresh().PermissionMode)
	assert.Equal(t, ProfileDangerFullAccess, sink.LastSettingsRefresh().Options[contracts.CodexOptionPermissionProfile])
}

func TestCodexTurnCannotAcknowledgeOlderPermissionRevisions(t *testing.T) {
	t.Parallel()
	a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.Mu.Lock()
	a.permissionMode, a.permissionProfile = ModeNever, ProfileDangerFullAccess
	a.permissionsAcknowledged = false
	stale := newCodexTurnStart("thread-1", nil, a.turnSettingsLocked())
	// The selection changed away from and back to the same values after send.
	a.settingRevisions = map[string]uint64{agent.OptionIDPermissionMode: 2, contracts.CodexOptionPermissionProfile: 2}
	publishedStale, _ := a.attachCodexTurnStartLocked(stale, "old-turn")
	acknowledgedStale := a.permissionsAcknowledged
	current := newCodexTurnStart("thread-1", nil, a.turnSettingsLocked())
	current.settingRevisions = a.settingRevisions
	publishedCurrent, _ := a.attachCodexTurnStartLocked(current, "current-turn")
	acknowledgedCurrent := a.permissionsAcknowledged
	a.Mu.Unlock()
	assert.False(t, publishedStale)
	assert.False(t, acknowledgedStale)
	assert.True(t, publishedCurrent)
	assert.True(t, acknowledgedCurrent)
}

func TestCodexPublishSettings_AutoNoModelCatalogStaysAuto(t *testing.T) {
	t.Parallel()

	agent, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})

	agent.effort = "auto"
	agent.model = "gpt-5.4"
	agent.availableModels = nil

	agent.publishSettings()

	assert.Equal(t, "auto", agent.effort, "with no catalog, auto stays auto")
}

// TestCodexOptionGroups_OrderAndCurrentsFromTemplates verifies the live catalog
// carries each group's display order (now sourced from the registered template,
// not a hand-maintained side map) and the agent's current values, with model and
// effort leading and every provider group sorting after the model group.
func TestCodexOptionGroups_OrderAndCurrentsFromTemplates(t *testing.T) {
	t.Parallel()

	a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply { return agenttest.RPCReply{Result: json.RawMessage(`{}`)} })
	a.availableModels = []*agent.ModelInfo{{Id: "gpt-5.4", DefaultEffort: "high", SupportedEfforts: []*agent.EffortInfo{{Id: "high"}, {Id: "low"}}}}
	a.serviceTier = ServiceTierFast

	groups := a.OptionGroups()
	orderByID := map[string]int32{}
	currentByID := map[string]string{}
	for _, g := range groups {
		orderByID[g.GetId()] = g.GetOrder()
		currentByID[g.GetId()] = g.GetCurrentValue()
	}

	assert.Equal(t, agent.OptionOrderModel, orderByID[agent.OptionIDModel])
	assert.Equal(t, agent.OptionOrderEffort, orderByID[agent.OptionIDEffort])
	assert.Equal(t, agent.OptionOrderProviderFirst, orderByID[contracts.CodexOptionServiceTier])
	assert.Equal(t, agent.OptionOrderProviderSecond, orderByID[contracts.CodexOptionCollaborationMode])
	assert.Equal(t, agent.OptionOrderProviderThird, orderByID[contracts.CodexOptionPermissionProfile])
	assert.Equal(t, agent.OptionOrderPermissionMode, orderByID[agent.OptionIDPermissionMode])

	// The agent's per-axis current values flow through.
	assert.Equal(t, "gpt-5.4", currentByID[agent.OptionIDModel])
	assert.Equal(t, "high", currentByID[agent.OptionIDEffort])
	assert.Equal(t, ServiceTierFast, currentByID[contracts.CodexOptionServiceTier])

	for id, ord := range orderByID {
		if id != agent.OptionIDModel {
			assert.Greater(t, ord, agent.OptionOrderModel, "group %q must sort after the model group", id)
		}
	}
}

// newCodexTurnAgent builds a Codex agent on a running thread whose fake app server
// starts each requested turn, so a test can read the turn/start that a turn sends.
func newCodexTurnAgent(t *testing.T) (*Agent, func() []codexRecordedRequest) {
	t.Helper()
	var a *Agent
	var requests func() []codexRecordedRequest
	a, _, requests = newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
		if method == "turn/start" {
			feedCodexLines(a, fmt.Sprintf(`{"method":"turn/started","params":{"threadId":"thread-1","turn":{"id":"turn-%d"}}}`, len(requests())))
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.threadID = "thread-1"
	// The static catalog describes the fixture's model, so the snapshot reports the effort.
	a.availableModels = codexDefaultModels
	return a, requests
}

// sendCodexTurn sends one input and returns the turn/start that carried it.
func sendCodexTurn(t *testing.T, a *Agent, requests func() []codexRecordedRequest) codexRecordedRequest {
	t.Helper()
	before := len(requests())
	require.NoError(t, agenttest.SendInput(a, "hi", nil))
	require.Eventually(t, func() bool { return len(requests()) == before+1 }, 30*time.Second, time.Millisecond)
	sent := requests()[before]
	require.Equal(t, "turn/start", sent.Method)
	return sent
}

// codexStatedEffort returns the effort that a turn/start or thread/settings/update
// states twice: the top-level field, and the reasoning_effort of the collaboration
// mode, which Codex applies over the top-level field.
func codexStatedEffort(t *testing.T, params map[string]interface{}) (topLevel interface{}, topLevelPresent bool, collaboration interface{}) {
	t.Helper()
	topLevel, topLevelPresent = params["effort"]
	mode, ok := params["collaborationMode"].(map[string]interface{})
	require.True(t, ok, "the request carries a collaboration mode")
	settings, ok := mode["settings"].(map[string]interface{})
	require.True(t, ok)
	collaboration, ok = settings["reasoning_effort"]
	require.True(t, ok, "the collaboration mode always states reasoning_effort")
	return topLevel, topLevelPresent, collaboration
}

// Codex 0.172.0 replaces the thread's selection with the collaboration mode of each
// turn/start, and a null reasoning_effort there runs the model's default level and
// ignores the config TOML. So Auto applies live: the edit sends nothing, and the next
// turn states the null.
func TestCodexUpdateSettings_AutoAppliesLive(t *testing.T) {
	t.Parallel()

	a, requests := newCodexTurnAgent(t)
	require.Equal(t, "high", a.effort, "precondition")

	updated := a.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortAuto})

	require.True(t, updated.AppliedLive, "Auto applies without a restart")
	assert.Empty(t, requests(), "the next turn/start states the effort")
	assert.Equal(t, agent.EffortAuto, a.effort)
	assert.Empty(t, codexObservedEffort(a), "a chosen Auto has no observed value")
	require.NotNil(t, updated.Settlements[agent.OptionIDEffort].Value)
	assert.Equal(t, agent.EffortAuto, *updated.Settlements[agent.OptionIDEffort].Value)

	topLevel, present, collaboration := codexStatedEffort(t, sendCodexTurn(t, a, requests).Params)
	assert.False(t, present, "the top-level effort cannot clear a level, so Auto omits it: %v", topLevel)
	assert.Nil(t, collaboration, "a null reasoning_effort runs the model's default")
	assert.Equal(t, agent.EffortAuto, a.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort], "the turn keeps Auto")
}

// A permission change goes to the running thread at once, and its
// thread/settings/update carries every turn setting. Auto in the same edit must reach
// the thread as the same null, or the echo would restate the old level.
func TestCodexUpdateSettings_AutoAndAPermissionChangeClearTheEffortOnTheThread(t *testing.T) {
	t.Parallel()

	a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.threadID = "thread-1"
	a.permissionsAcknowledged = true

	updated := a.UpdateSettings(map[string]string{
		agent.OptionIDEffort:         agent.EffortAuto,
		agent.OptionIDPermissionMode: ModeNever,
	})

	require.True(t, updated.AppliedLive)
	sent := requests()
	require.Len(t, sent, 1)
	assert.Equal(t, codexMethodThreadSettingsUpdate, sent[0].Method)
	_, present, collaboration := codexStatedEffort(t, sent[0].Params)
	assert.False(t, present)
	assert.Nil(t, collaboration)
	assert.Equal(t, agent.EffortAuto, a.effort)
}

// A level chosen after Auto replaces it, and the next turn states the level.
func TestCodexUpdateSettings_ALevelAfterAutoIsStatedAndReported(t *testing.T) {
	t.Parallel()

	a, requests := newCodexTurnAgent(t)
	a.effort = agent.EffortAuto

	updated := a.UpdateSettings(map[string]string{agent.OptionIDEffort: "low"})

	require.True(t, updated.AppliedLive)
	assert.Equal(t, "low", a.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort])
	topLevel, present, collaboration := codexStatedEffort(t, sendCodexTurn(t, a, requests).Params)
	assert.True(t, present)
	assert.Equal(t, "low", topLevel)
	assert.Equal(t, "low", collaboration)
}

// TestCodexUpdateSettings_AutoNoOpWhenAlreadyAuto verifies that when the
// agent is already in "auto", a redundant "auto" update does not trigger
// a restart.
func TestCodexUpdateSettings_AutoNoOpWhenAlreadyAuto(t *testing.T) {
	t.Parallel()

	ag, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})

	ag.effort = "auto"

	updated := ag.UpdateSettings(map[string]string{agent.OptionIDEffort: "auto"})
	require.True(t, updated.AppliedLive, "a no-op \"auto\"→\"auto\" should not request a restart")
	assert.Equal(t, "auto", ag.effort)
}

func TestDefaultModel_CodexUsesAccountDefaultSentinel(t *testing.T) {
	t.Setenv("LEAPMUX_CODEX_DEFAULT_MODEL", "")

	assert.Equal(t, agent.DefaultModelSentinel, Registration().DefaultModel())
}

func TestDefaultModel_CodexUsesEnvironmentOverride(t *testing.T) {
	t.Setenv("LEAPMUX_CODEX_DEFAULT_MODEL", "gpt-5.6-terra")

	assert.Equal(t, "gpt-5.6-terra", Registration().DefaultModel())
}

// TestCodexFallbackCatalogIsPinned restates codexDefaultModels so an unintended
// edit fails loudly. It cannot detect a catalog that has drifted from the app
// server, because both sides are hand-written here -- the name says "pinned", not
// "matches the CLI", so nobody reads it as the stronger guarantee. Re-copy the
// selectable rows from `codex app-server` model/list when Codex ships a release.
func TestCodexFallbackCatalogIsPinned(t *testing.T) {
	t.Parallel()

	type fallbackModel struct {
		id            string
		displayName   string
		description   string
		isDefault     bool
		hidden        bool
		defaultEffort string
		efforts       []string
		contextWindow int64
	}
	actual := make([]fallbackModel, 0, len(codexDefaultModels))
	for _, model := range codexDefaultModels {
		var efforts []string
		for _, effort := range model.SupportedEfforts {
			efforts = append(efforts, effort.Id)
		}
		actual = append(actual, fallbackModel{
			id:            model.Id,
			displayName:   model.DisplayName,
			description:   model.Description,
			isDefault:     model.IsDefault,
			hidden:        model.Hidden,
			defaultEffort: model.DefaultEffort,
			efforts:       efforts,
			contextWindow: model.ContextWindow,
		})
	}
	assert.Equal(t, []fallbackModel{
		{id: agent.DefaultModelSentinel, displayName: "Default (recommended)", description: "Use the account's default Codex model", isDefault: true},
		{id: "gpt-5.6-sol", displayName: "GPT-5.6-Sol", description: "Reliable agentic workhorse for everyday tasks", defaultEffort: "low", efforts: []string{agent.EffortAuto, "ultra", "max", agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, contextWindow: 1_050_000},
		{id: "gpt-5.6-terra", displayName: "GPT-5.6-Terra", description: "Balanced agentic coding model for everyday work", defaultEffort: "medium", efforts: []string{agent.EffortAuto, "ultra", "max", agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, contextWindow: 1_050_000},
		{id: "gpt-5.6-luna", displayName: "GPT-5.6-Luna", description: "Fast and affordable agentic coding model", defaultEffort: "medium", efforts: []string{agent.EffortAuto, "max", agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, contextWindow: 1_050_000},
		{id: "gpt-5.5", displayName: "GPT-5.5", description: "Proven previous-generation model for coding and general work", defaultEffort: "medium", efforts: []string{agent.EffortAuto, agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, contextWindow: 1_050_000},
		{id: "gpt-5.4", displayName: "GPT-5.4", description: "Strong model for everyday coding", defaultEffort: "medium", efforts: []string{agent.EffortAuto, agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, contextWindow: 1_050_000},
		{id: "gpt-5.4-mini", displayName: "GPT-5.4-Mini", description: "Small, fast, and cost-efficient model for simpler coding tasks", defaultEffort: "medium", efforts: []string{agent.EffortAuto, agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, contextWindow: 400_000},
		{id: "gpt-5.3-codex-spark", displayName: "GPT-5.3-Codex-Spark", description: "Ultra-fast coding model", defaultEffort: "high", efforts: []string{agent.EffortAuto, agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, contextWindow: 128_000},
		{id: "gpt-5.2", displayName: "GPT-5.2", description: "Optimized for professional work and long-running agents", isDefault: false, hidden: true, defaultEffort: "high", efforts: []string{agent.EffortAuto, agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, contextWindow: 256_000},
		{id: "gpt-5.3-codex", displayName: "GPT-5.3 Codex", description: "Frontier Codex-optimized agentic coding model", hidden: true, defaultEffort: "high", efforts: []string{agent.EffortAuto, agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, contextWindow: 400_000},
		{id: "gpt-5.2-codex", displayName: "GPT-5.2 Codex", description: "Frontier agentic coding model", hidden: true, defaultEffort: "high", efforts: []string{agent.EffortAuto, agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, contextWindow: 400_000},
		{id: "gpt-5.1-codex-max", displayName: "GPT-5.1 Codex Max", description: "Codex-optimized model for deep and fast reasoning", hidden: true, defaultEffort: "high", efforts: []string{agent.EffortAuto, agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, contextWindow: 400_000},
		{id: "gpt-5.1-codex-mini", displayName: "GPT-5.1 Codex Mini", description: "Optimized for Codex; cheaper, faster, but less capable", hidden: true, defaultEffort: "high", efforts: []string{agent.EffortAuto, agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, contextWindow: 400_000},
	}, actual)
}

func TestCodexQueryAvailableModelsDoesNotInjectAccountDefault(t *testing.T) {
	t.Parallel()

	a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{"data":[
			{"id":"gpt-5.6-sol","model":"gpt-5.6-sol","displayName":"gpt-5.6-sol","isDefault":true,"defaultReasoningEffort":"low","supportedReasoningEfforts":[
				{"reasoningEffort":"low","description":"Low"},
				{"reasoningEffort":"high","description":"High"}
			]},
			{"id":"hidden-model","model":"hidden-model","displayName":"Hidden","hidden":true,"supportedReasoningEfforts":[]}
		]}`)}
	})

	models := a.queryAvailableModels(time.Second)

	require.Len(t, models, 2)
	assert.True(t, models[1].Hidden)
	group := agent.ModelOptionGroup(models, models[0].Id, nil)
	require.NotNil(t, group)
	require.Len(t, group.Options, 1)
	assert.Equal(t, "gpt-5.6-sol", models[0].Id)
	assert.Equal(t, "GPT-5.6-Sol", models[0].DisplayName)
	assert.True(t, models[0].IsDefault)
	assert.Equal(t, "low", models[0].DefaultEffort)
	assert.Equal(t, int64(1_050_000), models[0].ContextWindow)
	assert.Equal(t, []string{agent.EffortAuto, agent.EffortHigh, "low"}, agenttest.OptionIDs(models[0].SupportedEfforts))
	// The RAW query reports exactly what model/list carries, and Codex never lists
	// the sentinel. reconcileModelCatalog is what puts the row back afterwards --
	// see TestCodexReconcileModelCatalog.
	assert.Nil(t, agent.FindAvailableModel(models, agent.DefaultModelSentinel))
	sent := requests()
	require.Len(t, sent, 1)
	assert.Equal(t, "model/list", sent[0].Method)
}

// TestCodexThreadParams covers the request params shared by thread/start and thread/resume that
// Start and ClearContext build identically via codexThreadParams. The cwd is stamped verbatim;
// the permission mode becomes the native approval policy and reviewer, and the permission
// profile replaces the legacy sandbox field; the model is included only for a concrete id, and
// an account-default model is omitted so Codex resolves it; serviceTier is included ONLY when
// codexServiceTierValue reports a non-default tier (so the default/unset tier leaves Codex's
// normal tier untouched).
func TestCodexThreadParams(t *testing.T) {
	t.Parallel()

	workspace := codexPermissionSettings{mode: DefaultPermissionMode, profile: contracts.CodexOptionDefaultPermissionProfile}

	// A non-default service tier is included.
	fast := codexThreadParams("gpt-5.4", "/work", workspace, ServiceTierFast)
	assert.Equal(t, map[string]interface{}{"model_reasoning_summary": "detailed"}, fast["config"])
	assert.NotContains(t, fast, "experimentalRawEvents", "only thread/start accepts the raw-events flag")
	assert.Equal(t, "gpt-5.4", fast["model"])
	assert.Equal(t, "/work", fast["cwd"])
	assert.Equal(t, ModeAskForApproval, fast["approvalPolicy"])
	assert.Equal(t, codexReviewerUser, fast["approvalsReviewer"])
	assert.Equal(t, ProfileWorkspace, fast["permissions"])
	assert.NotContains(t, fast, "sandbox", "Codex refuses the legacy sandbox field beside a profile")
	assert.Equal(t, ServiceTierFast, fast["serviceTier"], "a non-default tier is sent")

	// The default tier omits serviceTier so Codex keeps its normal tier.
	def := codexThreadParams("gpt-5.4", "/work", workspace, contracts.CodexOptionDefaultServiceTier)
	_, hasDefaultTier := def["serviceTier"]
	assert.False(t, hasDefaultTier, "the default tier omits serviceTier")

	// An empty (unset) tier likewise omits it.
	empty := codexThreadParams("gpt-5.4", "/work", workspace, "")
	_, hasEmptyTier := empty["serviceTier"]
	assert.False(t, hasEmptyTier, "an empty tier omits serviceTier")

	accountDefault := codexThreadParams(agent.DefaultModelSentinel, "/work", workspace, contracts.CodexOptionDefaultServiceTier)
	assert.NotContains(t, accountDefault, "model", "the account default lets Codex resolve the model")

	unsetModel := codexThreadParams("", "/work", workspace, contracts.CodexOptionDefaultServiceTier)
	assert.NotContains(t, unsetModel, "model", "an unset model lets Codex resolve the model")

	// Approve for Me is the on-request policy with the auto-review reviewer.
	smart := codexThreadParams("gpt-5.4", "/work", codexPermissionSettings{mode: ModeApproveForMe, profile: ProfileWorkspace}, "")
	assert.Equal(t, ModeAskForApproval, smart["approvalPolicy"])
	assert.Equal(t, codexReviewerAutoReview, smart["approvalsReviewer"])

	// Full access is the never policy on the danger-full-access profile, reviewed by the user.
	bypass := codexThreadParams("gpt-5.4", "/work", codexPermissionSettings{mode: ModeNever, profile: ProfileDangerFullAccess}, "")
	assert.Equal(t, ModeNever, bypass["approvalPolicy"])
	assert.Equal(t, codexReviewerUser, bypass["approvalsReviewer"])
	assert.Equal(t, ProfileDangerFullAccess, bypass["permissions"])

	// An unset permission setting states no field, so Codex keeps its own.
	unset := codexThreadParams("gpt-5.4", "/work", codexPermissionSettings{}, "")
	for _, field := range []string{"approvalPolicy", "approvalsReviewer", "permissions"} {
		assert.NotContains(t, unset, field)
	}
}

// The fallback effort list supplies labels and menu order. Each model selects
// a subset, which must keep that order.
func TestCodexDefaultEffortsRankOrder(t *testing.T) {
	require.NotEmpty(t, codexDefaultEfforts)
	require.Equal(t, agent.EffortAuto, codexDefaultEfforts[0].Id, "the LeapMux auto sentinel leads the menu")

	tiers := codexDefaultEfforts[1:]
	for i, e := range tiers {
		rank, ok := providerkit.EffortRankOf(e.Id)
		require.True(t, ok, "effort %q is absent from providerkit.EffortRank, so providerkit.SortEffortsDescending drops it into the unranked tail", e.Id)
		if i == 0 {
			continue
		}
		prevRank, _ := providerkit.EffortRankOf(tiers[i-1].Id)
		assert.Greater(t, prevRank, rank,
			"codexDefaultEfforts is the menu order: %q ranks above %q, so it must come first", tiers[i-1].Id, e.Id)
	}

	// Every tier uses the shared label.
	for _, e := range codexDefaultEfforts {
		assert.NotEmpty(t, e.Name, "effort %q needs a display name", e.Id)
		assert.Equal(t, providerkit.EffortLabel(e.Id), e.Name, "effort %q must take the shared label", e.Id)
		assert.NotEqual(t, e.Id, e.Name, "effort %q must carry a display label, not its raw id", e.Id)
	}

	known := make(map[string]bool, len(codexDefaultEfforts))
	for _, effort := range codexDefaultEfforts {
		known[effort.Id] = true
	}
	for _, m := range codexDefaultModels {
		if m.Id == agent.DefaultModelSentinel {
			assert.Empty(t, m.SupportedEfforts, "the unresolved model has no effort catalog")
			continue
		}
		require.NotEmpty(t, m.SupportedEfforts, "model %q advertises no efforts", m.Id)
		require.Equal(t, agent.EffortAuto, m.SupportedEfforts[0].Id, "model %q must offer auto first", m.Id)
		for i, effort := range m.SupportedEfforts[1:] {
			require.True(t, known[effort.Id], "model %q has unknown effort %q", m.Id, effort.Id)
			if i == 0 {
				continue
			}
			previousRank, _ := providerkit.EffortRankOf(m.SupportedEfforts[i].Id)
			rank, _ := providerkit.EffortRankOf(effort.Id)
			assert.Greater(t, previousRank, rank, "model %q must list efforts in rank order", m.Id)
		}
		// Each model now carries a WINDOW of the ladder, not the whole of it, so a
		// default effort can fall outside the model's own menu. agent.EffortGroupForModel
		// marks the default per option, so an unofferable default marks nothing and
		// codexEffortRefreshFallback then writes that id into the live effort.
		assert.Contains(t, agenttest.OptionIDs(m.SupportedEfforts), m.DefaultEffort,
			"model %q must offer its own default effort %q", m.Id, m.DefaultEffort)
	}
}

// The live CLI (codex-cli 0.152.1) reports an "ultra" effort above "max" on
// GPT-5.6 Sol and Terra, and not on Luna. A tier that codexDefaultEfforts omits
// leaves the static fallback offering a menu the running session does not, and
// providerkit.EffortRank sorts the omitted tier into the unranked tail.
func TestCodexOffersUltraEffort(t *testing.T) {
	var ultra *agent.EffortInfo
	for _, e := range codexDefaultEfforts {
		if e.Id == "ultra" {
			ultra = e
		}
	}
	require.NotNil(t, ultra, "the live CLI reports an \"ultra\" tier; the fallback catalog must offer it too")
	assert.Equal(t, "Ultra", ultra.Name, "the tier carries its shared label")
	sol := agent.FindAvailableModel(codexDefaultModels, "gpt-5.6-sol")
	luna := agent.FindAvailableModel(codexDefaultModels, "gpt-5.6-luna")
	require.NotNil(t, sol)
	require.NotNil(t, luna)
	assert.Contains(t, agenttest.OptionIDs(sol.SupportedEfforts), "ultra")
	assert.NotContains(t, agenttest.OptionIDs(luna.SupportedEfforts), "ultra")
	// A tier the CLI ships before this catalog catches up still renders
	// capitalized, not as a raw lowercase id beside its siblings.
	assert.Equal(t, "Turbo", providerkit.EffortLabel("turbo"), "an unlisted tier is capitalized, not raw")

	ultraRank, ok := providerkit.EffortRankOf("ultra")
	require.True(t, ok, "providerkit.EffortRank must rank \"ultra\" or it sorts after every ranked value")
	maxRank, ok := providerkit.EffortRankOf("max")
	require.True(t, ok)
	assert.Greater(t, ultraRank, maxRank, "\"ultra\" is stronger than \"max\"")
}

// TestCodexUpdateSettings_AccountDefaultRequiresRestart pins the one setting that
// needs a relaunch. turn/start sends the stored model string as it is, and Codex
// rejects the literal id "default" ("The 'default' model is not supported"), so a
// live switch to the account default must ask for a relaunch instead of writing
// the sentinel into a.model where the next turn would forward it.
func TestCodexUpdateSettings_AccountDefaultRequiresRestart(t *testing.T) {
	t.Parallel()

	ag, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	ag.model = "gpt-5.6-sol"

	result := ag.UpdateSettings(map[string]string{agent.OptionIDModel: agent.DefaultModelSentinel})

	assert.False(t, result.AppliedLive, "a switch to the account default needs a relaunch")
	assert.Equal(t, "gpt-5.6-sol", ag.model, "the sentinel must never reach a.model on a live agent")

	// An edit that leaves the model alone carries no model key, which reads as an
	// empty value. That is "not supplied", not "the account default", so it must
	// apply live -- the whole reason this guard tests the sentinel exactly.
	unrelated := ag.UpdateSettings(map[string]string{agent.OptionIDEffort: "high"})
	assert.True(t, unrelated.AppliedLive, "an edit on another axis must not demand a relaunch")
	assert.Equal(t, "gpt-5.6-sol", ag.model)
	assert.Equal(t, "high", ag.effort)

	// Re-selecting the model the agent already runs is a no-op, not a relaunch.
	same := ag.UpdateSettings(map[string]string{agent.OptionIDModel: "gpt-5.6-sol"})
	assert.True(t, same.AppliedLive, "re-selecting the current model applies live")
}

// A concrete model still applies live: the restart guard must not catch every
// model change, only the move to the account default.
func TestCodexUpdateSettings_ConcreteModelAppliesLive(t *testing.T) {
	t.Parallel()

	ag, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	ag.model = "gpt-5.6-sol"

	result := ag.UpdateSettings(map[string]string{agent.OptionIDModel: "gpt-5.6-luna"})

	assert.True(t, result.AppliedLive, "a concrete model applies without a relaunch")
	assert.Equal(t, "gpt-5.6-luna", ag.model)
}

// TestCodexModelSwitchCarriesTheHeldAxesIntoTheNextTurn checks a model switch that keeps the effort and service tier.
// The worker supplies the complete merged options. Codex applies overrides to the current and subsequent turns.
// The switch sends no request itself. The next turn/start specifies:
//   - The new model.
//   - The retained effort.
//   - The retained service tier.
//   - The same model and effort inside the collaboration mode.
func TestCodexModelSwitchCarriesTheHeldAxesIntoTheNextTurn(t *testing.T) {
	t.Parallel()

	var a *Agent
	var requests func() []codexRecordedRequest
	a, _, requests = newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
		if method == "turn/start" {
			feedCodexLines(a, fmt.Sprintf(`{"method":"turn/started","params":{"threadId":"thread-1","turn":{"id":"turn-%d"}}}`, len(requests())))
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.threadID = "thread-1"
	a.model = "gpt-5.6-sol"
	a.effort = "xhigh"
	a.serviceTier = ServiceTierFast

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:              "gpt-5.6-luna",
		agent.OptionIDEffort:             "xhigh",
		contracts.CodexOptionServiceTier: ServiceTierFast,
	})
	require.True(t, result.AppliedLive, "a concrete model with a kept effort applies without a relaunch")
	assert.Empty(t, requests(), "the switch itself sends no request: the next turn states the settings")
	assert.Equal(t, "xhigh", a.effort)
	assert.Equal(t, ServiceTierFast, a.serviceTier)

	require.NoError(t, agenttest.SendInput(a, "hi", nil))
	require.Eventually(t, func() bool { return len(requests()) == 1 }, time.Second, time.Millisecond)
	sent := requests()[0]
	assert.Equal(t, "turn/start", sent.Method)
	assert.Equal(t, "gpt-5.6-luna", sent.Params["model"])
	assert.Equal(t, "xhigh", sent.Params["effort"])
	assert.Equal(t, ServiceTierFast, sent.Params["serviceTier"])
	collaboration, ok := sent.Params["collaborationMode"].(map[string]interface{})
	require.True(t, ok, "the collaboration mode carries the model and effort")
	settings, ok := collaboration["settings"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "gpt-5.6-luna", settings["model"])
	assert.Equal(t, "xhigh", settings["reasoning_effort"])
}

// The Worker keeps a held Auto across a model switch, because every Codex model offers
// it. The next turn states the new model with a null effort, so Codex runs the new
// model's default, and the agent keeps reporting Auto.
func TestCodexModelSwitchKeepsAHeldAuto(t *testing.T) {
	t.Parallel()

	a, requests := newCodexTurnAgent(t)
	a.model = "gpt-5.6-sol"
	a.effort = agent.EffortAuto

	updated := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:  "gpt-5.6-luna",
		agent.OptionIDEffort: agent.EffortAuto,
	})

	require.True(t, updated.AppliedLive)
	assert.Equal(t, agent.EffortAuto, a.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort])
	sent := sendCodexTurn(t, a, requests)
	assert.Equal(t, "gpt-5.6-luna", sent.Params["model"])
	_, present, collaboration := codexStatedEffort(t, sent.Params)
	assert.False(t, present)
	assert.Nil(t, collaboration)
	assert.Equal(t, agent.EffortAuto, a.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort])
}

// On a model switch, the Worker clears a held tier that the new model does not offer,
// so the request carries the model and no effort. The agent drops the tier from its
// selection, so nothing stores a level, and the configuration of Codex decides again:
// the next turn states the configured level, which Codex clamps for the model as it
// does by itself, or a null effort, which runs the new model's default. The agent
// reports the level that runs as observed. A held tier that the new model offers stays.
func TestCodexModelSwitchStopsStatingATierTheNewModelLacks(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name         string
		held         string
		configured   string
		model        string
		wantCurrent  string
		wantObserved string
		wantStated   interface{}
	}{
		{name: "a lacked tier with no configured level runs the model default", held: "max", model: "gpt-5.5", wantObserved: "medium"},
		{name: "a lacked tier runs the configured level", held: "max", configured: "low", model: "gpt-5.5", wantObserved: "low", wantStated: "low"},
		{name: "a tier that the new model offers stays", held: agent.EffortXHigh, configured: "low", model: "gpt-5.5", wantCurrent: agent.EffortXHigh, wantStated: agent.EffortXHigh},
		{name: "a model that the catalog does not describe", held: "max", model: "gpt-unlisted"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			a, requests := newCodexTurnAgent(t)
			a.model = "gpt-5.6-sol"
			a.effort = test.held
			a.configuredEffort = test.configured

			updated := a.UpdateSettings(map[string]string{agent.OptionIDModel: test.model})

			require.True(t, updated.AppliedLive)
			assert.Equal(t, test.wantCurrent, updated.SurfacedOptions[agent.OptionIDEffort])
			assert.Equal(t, test.wantObserved, codexObservedEffort(a))
			sent := sendCodexTurn(t, a, requests)
			assert.Equal(t, test.model, sent.Params["model"])
			topLevel, present, collaboration := codexStatedEffort(t, sent.Params)
			assert.Equal(t, test.wantStated != nil, present)
			if test.wantStated != nil {
				assert.Equal(t, test.wantStated, topLevel)
			}
			assert.Equal(t, test.wantStated, collaboration)
		})
	}
}

// A turn states the selection when one exists: a level, or a null effort for Auto. With
// no selection, it states the configured level, so Codex runs what its configuration
// decides, or a null effort when no configuration sets a level.
func TestCodexTurnStatesTheConfiguredLevelForAnUnsetEffort(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name       string
		selection  string
		configured string
		want       interface{}
	}{
		{name: "the configured level", configured: "low", want: "low"},
		{name: "no configured level", want: nil},
		{name: "a chosen level wins", selection: "high", configured: "low", want: "high"},
		{name: "a chosen auto wins", selection: agent.EffortAuto, configured: "low", want: nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			a, requests := newCodexTurnAgent(t)
			a.effort = test.selection
			a.configuredEffort = test.configured

			topLevel, present, collaboration := codexStatedEffort(t, sendCodexTurn(t, a, requests).Params)

			assert.Equal(t, test.want != nil, present)
			if test.want != nil {
				assert.Equal(t, test.want, topLevel)
			}
			assert.Equal(t, test.want, collaboration)
			assert.Equal(t, test.selection, a.effort, "a turn never changes the selection")
		})
	}
}

// With no selection, a model switch keeps stating the configured level, also when the
// new model lacks it: Codex clamps it for the model, as it does by itself, and echoes
// the clamped level. The echo is the level that runs, so the agent observes it, and
// the selection stays empty.
func TestCodexModelSwitchWithAnUnsetEffortFollowsTheConfiguration(t *testing.T) {
	t.Parallel()

	var a *Agent
	var sink *agenttest.Sink
	var requests func() []codexRecordedRequest
	a, sink, requests = newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
		if method == "turn/start" {
			feedCodexLines(a,
				`{"method":"thread/settings/updated","params":{"threadId":"thread-1","threadSettings":{"model":"gpt-5.5","effort":"xhigh"}}}`,
				fmt.Sprintf(`{"method":"turn/started","params":{"threadId":"thread-1","turn":{"id":"turn-%d"}}}`, len(requests())))
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.threadID = "thread-1"
	a.availableModels = codexDefaultModels
	a.model = "gpt-5.6-sol"
	a.effort = ""
	a.configuredEffort = "max"

	updated := a.UpdateSettings(map[string]string{agent.OptionIDModel: "gpt-5.5"})
	require.True(t, updated.AppliedLive)
	assert.NotContains(t, updated.SurfacedOptions, agent.OptionIDEffort)

	topLevel, _, collaboration := codexStatedEffort(t, sendCodexTurn(t, a, requests).Params)
	assert.Equal(t, "max", topLevel, "the turn states the configured level, and Codex clamps it")
	assert.Equal(t, "max", collaboration)
	require.Eventually(t, func() bool { return codexObservedEffort(a) == "xhigh" }, 30*time.Second, time.Millisecond,
		"the echoed clamp is the level that runs")
	assert.Empty(t, a.effort, "the echo never becomes the selection")
	assert.Empty(t, sink.LastSettingsRefresh().Effort)
}

// A plan or another partial edit carries only its own axes. With no model switch, a
// missing effort is "not supplied", so the held tier stays.
func TestCodexUpdateSettings_AnEditWithoutTheEffortKeepsTheHeldTier(t *testing.T) {
	t.Parallel()

	a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.model = "gpt-5.5"
	a.effort = "max"
	a.availableModels = codexDefaultModels

	require.True(t, a.UpdateSettings(map[string]string{contracts.CodexOptionCollaborationMode: CollaborationPlan}).AppliedLive)
	assert.Equal(t, "max", a.effort)
}

// TestCodexSendTurnStartOmitsAccountDefaultModel covers the wire shape directly:
// turn/start must carry no model key for the account default, exactly as
// codexThreadParams omits it for thread/start.
func TestCodexSendTurnStartOmitsAccountDefaultModel(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name        string
		model       string
		wantOmitted bool
	}{
		{name: "account default sentinel", model: agent.DefaultModelSentinel, wantOmitted: true},
		{name: "unset model", model: "", wantOmitted: true},
		{name: "concrete model", model: "gpt-5.6-sol"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			// turn/start resolves only at turn end, so the ack comes from the
			// turn/started notification. Release it when the request ARRIVES,
			// which the harness records just before it calls this responder.
			//
			// Not on a sleep: sendTurnStart writes the request on a detached
			// goroutine and returns as soon as the ack closes, so a fixed sleep
			// can release it before that goroutine ran. The assertion below then
			// reads an empty slice, which is how this test failed under a loaded
			// suite while the wire shape it checks was correct.
			var a *Agent
			var requests func() []codexRecordedRequest
			a, _, requests = newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
				if method == "turn/start" {
					feedCodexLines(a, fmt.Sprintf(`{"method":"turn/started","params":{"threadId":"thread-1","turn":{"id":"turn-%d"}}}`, len(requests())))
				}
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			})
			a.threadID = "thread-1"

			err := a.sendTurnStart("thread-1", []map[string]interface{}{{"type": "text", "text": "hi"}}, turnSettings{
				model:       test.model,
				permissions: codexPermissionSettings{mode: DefaultPermissionMode},
			})
			require.NoError(t, err)

			require.Eventually(t, func() bool { return len(requests()) == 1 }, time.Second, time.Millisecond)
			sent := requests()
			require.Len(t, sent, 1)
			assert.Equal(t, "turn/start", sent[0].Method)
			if test.wantOmitted {
				assert.NotContains(t, sent[0].Params, "model", "the account default lets Codex keep its resolved model")
			} else {
				assert.Equal(t, test.model, sent[0].Params["model"])
			}
		})
	}
}

func TestCodexSendTurnStartClearsFastServiceTier(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		tier string
	}{
		{name: "default tier", tier: contracts.CodexOptionDefaultServiceTier},
		{name: "unset tier"},
		{name: "unknown tier", tier: "unsupported"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			type nativeTierState struct {
				present bool
				value   interface{}
				tier    string
			}
			observed := make(chan nativeTierState, 2)
			nativeTier := ""
			var a *Agent
			var requests func() []codexRecordedRequest
			a, _, requests = newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
				if method == "turn/start" {
					sent := requests()
					value, present := sent[len(sent)-1].Params["serviceTier"]
					// Codex keeps the thread's previous tier when this field is absent.
					if present {
						nativeTier, _ = value.(string)
					}
					observed <- nativeTierState{present: present, value: value, tier: nativeTier}
					feedCodexLines(a, fmt.Sprintf(`{"method":"turn/started","params":{"threadId":"thread-1","turn":{"id":"turn-%d"}}}`, len(requests())))
				}
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			})
			a.threadID = "thread-1"

			for _, tier := range []string{ServiceTierFast, test.tier} {
				err := a.sendTurnStart("thread-1", []map[string]interface{}{{"type": "text", "text": "hi"}}, turnSettings{
					model:       "gpt-5.6-luna",
					serviceTier: tier,
				})
				require.NoError(t, err)
			}

			first, second := <-observed, <-observed
			require.True(t, first.present, "Fast supplies a native tier override")
			require.Equal(t, ServiceTierFast, first.value)
			require.Equal(t, ServiceTierFast, first.tier)
			assert.True(t, second.present, "Default must replace the previous native tier")
			assert.Nil(t, second.value, "an explicit null clears the native tier override")
			assert.Empty(t, second.tier, "the native thread no longer uses Fast")
		})
	}
}

// TestCodexEffortsDownFrom pins the ladder cut: a window runs from its top tier to
// the weakest one Codex offers, always behind the auto sentinel, and an unknown
// tier fails at once rather than silently shortening a menu.
func TestCodexEffortsDownFrom(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{agent.EffortAuto, "ultra", "max", agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, agenttest.OptionIDs(codexEffortsDownFrom("ultra")))
	assert.Equal(t, []string{agent.EffortAuto, agent.EffortXHigh, agent.EffortHigh, "medium", "low"}, agenttest.OptionIDs(codexEffortsDownFrom(agent.EffortXHigh)))
	assert.Equal(t, []string{agent.EffortAuto, "low"}, agenttest.OptionIDs(codexEffortsDownFrom("low")))

	// "minimal" is on effortLadder but not in codexEffortIDs. A filter dropped such
	// an id and returned a short menu; the cut refuses it.
	assert.Panics(t, func() { codexEffortsDownFrom("minimal") }, "a tier Codex does not offer must fail loudly")
	assert.Panics(t, func() { codexEffortsDownFrom("nonsense") }, "a typo must fail loudly")

	// The returned slice must not alias codexDefaultEfforts, or one model's menu
	// could rewrite another's.
	window := codexEffortsDownFrom("ultra")
	window[1] = &agent.EffortInfo{Id: "scribbled"}
	assert.Equal(t, "ultra", codexDefaultEfforts[1].Id, "the shared catalog must be untouched")
}

// TestCodexRetiredModelsStayResolvable pins the retirement rule: a model the
// current app server no longer lists stays in the catalog Hidden, so a session
// still pinned to it keeps its effort tiers and its context window while the
// picker stops offering it.
func TestCodexRetiredModelsStayResolvable(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"gpt-5.2", "gpt-5.3-codex", "gpt-5.2-codex", "gpt-5.1-codex-max", "gpt-5.1-codex-mini"} {
		model := agent.FindAvailableModel(codexDefaultModels, id)
		require.NotNil(t, model, "a retired model must stay resolvable by id: %q", id)
		assert.True(t, model.Hidden, "retired model %q must not appear in the picker", id)
		assert.NotEmpty(t, model.SupportedEfforts, "retired model %q keeps its effort tiers", id)
		assert.NotZero(t, model.ContextWindow, "retired model %q keeps its context window", id)
		assert.NotEmpty(t, model.Description, "retired model %q keeps its description", id)
	}

	// A Hidden row must never take the default badge away from the sentinel.
	assert.Equal(t, agent.DefaultModelSentinel, Registration().DefaultModel())
}

// TestCodexQueryAvailableModelsKeepsTheReportedDescription covers a model the
// static catalog does not carry -- an account-specific one, which is exactly what
// model/list exists to supply. Its description must come from the report rather
// than render blank.
func TestCodexQueryAvailableModelsKeepsTheReportedDescription(t *testing.T) {
	t.Parallel()

	agent, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{"data":[
			{"id":"gpt-daybreak-blue-latest","model":"gpt-daybreak-blue-latest","displayName":"Daybreak Blue","description":"Latest frontier model for defensive cybersecurity work.","defaultReasoningEffort":"low","supportedReasoningEfforts":[{"reasoningEffort":"low","description":"Low"}]},
			{"id":"gpt-5.6-sol","model":"gpt-5.6-sol","displayName":"gpt-5.6-sol","description":"the CLI wording","supportedReasoningEfforts":[{"reasoningEffort":"low","description":"Low"}]}
		]}`)}
	})

	models := agent.queryAvailableModels(time.Second)

	require.Len(t, models, 2)
	assert.Equal(t, "Daybreak Blue", models[0].DisplayName)
	assert.Equal(t, "Latest frontier model for defensive cybersecurity work.", models[0].Description,
		"a model the static catalog lacks keeps the description the CLI reported")

	// The curated wording still wins for a model the catalog does carry.
	assert.Equal(t, "Reliable agentic workhorse for everyday tasks", models[1].Description)
	assert.Equal(t, "GPT-5.6-Sol", models[1].DisplayName)
}

// TestCodexReconcileModelCatalog covers the two gaps between what model/list
// reports and what the picker must offer: the account-default sentinel, which the
// Codex CLI never lists, and a settled model the live list omits.
func TestCodexReconcileModelCatalog(t *testing.T) {
	t.Parallel()

	live := func() []*agent.ModelInfo {
		return []*agent.ModelInfo{
			{Id: "gpt-5.6-sol", DisplayName: "GPT-5.6-Sol"},
			{Id: "gpt-5.4", DisplayName: "GPT-5.4"},
		}
	}

	t.Run("adds the account default so a tab can return to it", func(t *testing.T) {
		t.Parallel()

		a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply { return agenttest.RPCReply{Result: json.RawMessage(`{}`)} })
		a.availableModels = live()
		a.model = "gpt-5.6-sol"

		a.reconcileModelCatalog()

		require.NotNil(t, agent.FindAvailableModel(a.availableModels, agent.DefaultModelSentinel),
			"without the sentinel a user can never return to the account default")
		assert.Equal(t, agent.DefaultModelSentinel, a.availableModels[0].Id, "the sentinel leads the picker")
		assert.Empty(t, a.availableModels[0].SupportedEfforts, "the unresolved entry carries no effort menu")
	})

	t.Run("keeps a settled model the live list omits", func(t *testing.T) {
		t.Parallel()

		a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply { return agenttest.RPCReply{Result: json.RawMessage(`{}`)} })
		a.availableModels = live()
		a.model = "gpt-5.2" // retired: present in the static catalog, absent from model/list

		a.reconcileModelCatalog()

		settled := agent.FindAvailableModel(a.availableModels, "gpt-5.2")
		require.NotNil(t, settled, "an unlisted current model leaves the picker unselected")
		assert.NotZero(t, settled.ContextWindow, "the reinstated entry carries its capabilities")
		// gpt-5.2 is retired, so it sorts after every current model.
		assert.Equal(t, []string{agent.DefaultModelSentinel, "gpt-5.6-sol", "gpt-5.4", "gpt-5.2"}, modelIDsOf(a.availableModels))
	})

	t.Run("leaves a listed model and an already-present sentinel alone", func(t *testing.T) {
		t.Parallel()

		a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply { return agenttest.RPCReply{Result: json.RawMessage(`{}`)} })
		a.availableModels = append([]*agent.ModelInfo{{Id: agent.DefaultModelSentinel}}, live()...)
		a.model = "gpt-5.4"

		a.reconcileModelCatalog()

		assert.Equal(t, []string{agent.DefaultModelSentinel, "gpt-5.6-sol", "gpt-5.4"}, modelIDsOf(a.availableModels),
			"a complete catalog is left untouched")
	})

	t.Run("no-ops on an empty live list so the static fallback survives", func(t *testing.T) {
		t.Parallel()

		a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply { return agenttest.RPCReply{Result: json.RawMessage(`{}`)} })
		a.model = "gpt-5.6-sol"

		a.reconcileModelCatalog()

		assert.Empty(t, a.availableModels,
			"a singleton here would replace the full static fallback OptionGroups uses")
	})

	// An account-specific model is exactly what model/list exists to supply, and the
	// static catalog cannot know it. It must not push a catalog-known model out of
	// position when the settled model is inserted beside it.
	t.Run("ranks an account-specific model after every known one", func(t *testing.T) {
		t.Parallel()

		a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply { return agenttest.RPCReply{Result: json.RawMessage(`{}`)} })
		a.availableModels = []*agent.ModelInfo{
			{Id: "gpt-daybreak-blue-latest", DisplayName: "Daybreak Blue"},
			{Id: "gpt-5.4", DisplayName: "GPT-5.4"},
		}
		a.model = "gpt-5.6-sol" // known to the static catalog, absent from this live list

		a.reconcileModelCatalog()

		// The insert positions the SETTLED model only; it never reorders what
		// model/list reported, whose order is the CLI's own. Daybreak ranks last
		// because neither catalog knows it, so gpt-5.6-sol lands before it -- and
		// gpt-5.4 keeps the place the CLI gave it, behind Daybreak.
		assert.Equal(t, []string{agent.DefaultModelSentinel, "gpt-5.6-sol", "gpt-daybreak-blue-latest", "gpt-5.4"},
			modelIDsOf(a.availableModels))
	})

	t.Run("leaves an unknown settled model unlisted", func(t *testing.T) {
		t.Parallel()

		a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply { return agenttest.RPCReply{Result: json.RawMessage(`{}`)} })
		a.availableModels = live()
		a.model = "gpt-9-unreleased"

		a.reconcileModelCatalog()

		assert.Nil(t, agent.FindAvailableModel(a.availableModels, "gpt-9-unreleased"),
			"a model neither catalog knows carries no capabilities to surface")
	})
}

func modelIDsOf(models []*agent.ModelInfo) []string {
	ids := make([]string, 0, len(models))
	for _, m := range models {
		ids = append(ids, m.Id)
	}
	return ids
}

// newCodexThreadAgentForRPC is newCodexAgentForRPC on a running thread, with a sink
// that records control requests and worker notices.
func newCodexThreadAgentForRPC(t *testing.T, respond func(method string) agenttest.RPCReply) (*Agent, *agenttest.ControlSink, func() []codexRecordedRequest) {
	t.Helper()
	a, _, requests := newCodexAgentForRPC(t, respond)
	sink := &agenttest.ControlSink{}
	a.sink = agent.NewProviderServices(sink)
	a.threadID = "thread-1"
	a.permissionsAcknowledged = true
	return a, sink, requests
}

// methodRequests keeps the recorded requests of one method. The fake also records
// the agent's own answers, which carry no method.
func methodRequests(sent []codexRecordedRequest, method string) []codexRecordedRequest {
	var out []codexRecordedRequest
	for _, request := range sent {
		if request.Method == method {
			out = append(out, request)
		}
	}
	return out
}

func TestCodexUpdateSettingsSendsPermissionsToTheThread(t *testing.T) {
	t.Parallel()

	a, _, requests := newCodexThreadAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDPermissionMode:           ModeApproveForMe,
		contracts.CodexOptionPermissionProfile: ProfileWorkspace,
	})

	sent := requests()
	require.Len(t, sent, 1, "no turn is active, so only the thread changes")
	assert.Equal(t, codexMethodThreadSettingsUpdate, sent[0].Method)
	// The update carries every turn setting, so Codex's echo of the thread restates
	// LeapMux's values and no earlier ones.
	assert.Equal(t, map[string]interface{}{
		"threadId":          "thread-1",
		"model":             "gpt-5.4",
		"effort":            "high",
		"approvalPolicy":    ModeAskForApproval,
		"approvalsReviewer": codexReviewerAutoReview,
		"permissions":       ProfileWorkspace,
		"collaborationMode": map[string]interface{}{
			"mode": CollaborationDefault,
			"settings": map[string]interface{}{
				"model":                  "gpt-5.4",
				"reasoning_effort":       "high",
				"developer_instructions": nil,
			},
		},
		"serviceTier": nil,
	}, sent[0].Params)
	assert.Equal(t, ModeApproveForMe, a.permissionMode)
	assert.True(t, a.permissionsAcknowledged)
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDPermissionMode].State)
	assert.Equal(t, ModeApproveForMe, *result.Settlements[agent.OptionIDPermissionMode].Value)
}

func TestCodexUpdateSettingsSendsNothingWithoutAPermissionChange(t *testing.T) {
	t.Parallel()

	a, _, requests := newCodexThreadAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.permissionMode = ModeAskForApproval
	a.permissionProfile = ProfileWorkspace

	a.UpdateSettings(map[string]string{
		agent.OptionIDPermissionMode:     ModeAskForApproval,
		contracts.CodexOptionServiceTier: ServiceTierFast,
	})

	assert.Empty(t, requests(), "only a permission change goes to the thread at once")
	assert.True(t, a.permissionsAcknowledged, "an unchanged value stays acknowledged")
}

// TestCodexUpdateSettingsChangesTheActiveTurnReviewer covers a switch to Approve for
// Me in the middle of a turn: the turn keeps its start-time reviewer unless
// turn/settings/update changes it.
func TestCodexUpdateSettingsChangesTheActiveTurnReviewer(t *testing.T) {
	t.Parallel()

	a, _, requests := newCodexThreadAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{"status":"applied"}`)}
	})
	a.mainTurn.id = "turn-1"

	a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: ModeApproveForMe})

	sent := requests()
	require.Len(t, sent, 2)
	assert.Equal(t, codexMethodThreadSettingsUpdate, sent[0].Method)
	assert.Equal(t, codexMethodTurnSettingsUpdate, sent[1].Method)
	assert.Equal(t, map[string]interface{}{
		"threadId":          "thread-1",
		"turnId":            "turn-1",
		"approvalsReviewer": codexReviewerAutoReview,
	}, sent[1].Params)

	// A profile change keeps the reviewer, so the active turn needs nothing.
	a.UpdateSettings(map[string]string{contracts.CodexOptionPermissionProfile: ProfileReadOnly})
	assert.Len(t, methodRequests(requests(), codexMethodTurnSettingsUpdate), 1)
}

func TestCodexUpdateSettingsRestoresARefusedPermission(t *testing.T) {
	t.Parallel()

	a, _, requests := newCodexThreadAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32600,"message":"invalid thread settings override: approvals reviewer is not allowed"}`)}
	})
	a.permissionMode = ModeAskForApproval
	a.permissionProfile = ProfileWorkspace
	a.mainTurn.id = "turn-1"

	result := a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: ModeApproveForMe})

	assert.Equal(t, ModeAskForApproval, a.permissionMode, "the refused mode returns to the prior one")
	assert.True(t, a.permissionsAcknowledged, "Codex still holds the prior values")
	assert.Equal(t, ModeAskForApproval, *result.Settlements[agent.OptionIDPermissionMode].Value)
	assert.Empty(t, methodRequests(requests(), codexMethodTurnSettingsUpdate), "a refused change reaches no turn")
}

func TestCodexUpdateSettingsReportsAnUnconfirmedActiveReviewer(t *testing.T) {
	t.Parallel()
	for _, reply := range []agenttest.RPCReply{
		{Error: json.RawMessage(`{"code":-32603,"message":"reviewer update failed"}`)},
		{Result: json.RawMessage(`{"status":"unknown"}`)},
		{Result: json.RawMessage(`{}`)},
	} {
		a, _, _ := newCodexThreadAgentForRPC(t, func(method string) agenttest.RPCReply {
			if method == codexMethodTurnSettingsUpdate {
				return reply
			}
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		})
		a.mainTurn.id = "turn-1"
		result := a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: ModeApproveForMe})
		for _, id := range codexPermissionOptionIDs {
			assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[id].State)
		}
		assert.Equal(t, ModeApproveForMe, a.permissionMode, "the thread accepted the setting for later turns")
	}
}

func TestCodexActiveReviewerSettlementFollowsTheRequestedTurn(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, response, nextTurn, nextThread string
		refused                              bool
		unresolved                           bool
	}{
		{name: "applied", response: `{"status":"applied"}`, nextTurn: "turn-1"},
		{name: "target left", response: `{"status":"targetUnavailable"}`, nextTurn: "turn-1"},
		{name: "malformed", response: `[]`, nextTurn: "turn-1", unresolved: true},
		{name: "refused active turn", refused: true, nextTurn: "turn-1", unresolved: true},
		{name: "ended turn", refused: true},
		{name: "replacement turn", refused: true, nextTurn: "turn-2"},
		{name: "replacement thread", refused: true, nextTurn: "turn-1", nextThread: "thread-2"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var a *Agent
			a, _, _ = newCodexThreadAgentForRPC(t, func(method string) agenttest.RPCReply {
				if method != codexMethodTurnSettingsUpdate {
					return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
				}
				a.Mu.Lock()
				a.mainTurn.id = test.nextTurn
				if test.nextThread != "" {
					a.threadID = test.nextThread
				}
				a.Mu.Unlock()
				if test.refused {
					return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"turn update refused"}`)}
				}
				return agenttest.RPCReply{Result: json.RawMessage(test.response)}
			})
			a.mainTurn.id = "turn-1"
			result := a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: ModeApproveForMe})
			for _, id := range codexPermissionOptionIDs {
				assert.Equal(t, test.unresolved, result.Settlements[id].State == agent.OptionSettlementUnresolved)
			}
			assert.Equal(t, ModeApproveForMe, a.permissionMode)
		})
	}
}

func TestCodexUpdateSettingsRejectsAnAbsentCurrentMethod(t *testing.T) {
	t.Parallel()

	a, _, requests := newCodexThreadAgentForRPC(t, func(method string) agenttest.RPCReply {
		if method == codexMethodThreadSettingsUpdate {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"method not found"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.mainTurn.id = "turn-1"
	prior := a.permissionMode
	priorAcknowledged := a.permissionsAcknowledged

	result := a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: ModeApproveForMe})

	assert.Equal(t, prior, a.permissionMode, "a refused method must restore the previous settings")
	assert.Equal(t, priorAcknowledged, a.permissionsAcknowledged, "the refused update preserves the prior acknowledgement")
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDPermissionMode].State)
	assert.Empty(t, methodRequests(requests(), codexMethodTurnSettingsUpdate))
}

func TestClassifyCodexSettingsUpdate(t *testing.T) {
	t.Parallel()

	assert.Equal(t, codexSettingsUpdateAccepted, classifyCodexSettingsUpdate(nil))
	assert.Equal(t, codexSettingsUpdateRefused, classifyCodexSettingsUpdate(&providerkit.JSONRPCResponseError{Code: providerkit.JSONRPCErrMethodNotFound}))
	assert.Equal(t, codexSettingsUpdateRefused, classifyCodexSettingsUpdate(&providerkit.JSONRPCResponseError{Code: -32600, Message: "refused"}))
	assert.Equal(t, codexSettingsUpdateRefused, classifyCodexSettingsUpdate(fmt.Errorf("wrapped: %w", &providerkit.JSONRPCResponseError{Code: -32602})))
	assert.Equal(t, codexSettingsUpdateUncertain, classifyCodexSettingsUpdate(agent.ErrDeliveryUncertain))
	assert.Equal(t, codexSettingsUpdateUncertain, classifyCodexSettingsUpdate(errors.New("timed out waiting for thread/settings/update")))
}

func TestCodexUpdateSettingsKeepsAnUnofferedPermission(t *testing.T) {
	t.Parallel()

	a, _, requests := newCodexThreadAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.permissionMode = ModeAskForApproval
	a.permissionProfile = ProfileWorkspace
	a.refusedModes = map[string]struct{}{ModeApproveForMe: {}}
	a.permissionProfiles = codexPermissionProfileCatalog{available: true, options: []*leapmuxv1.AvailableOption{{Id: ProfileWorkspace}, {Id: ProfileReadOnly}}}

	a.UpdateSettings(map[string]string{
		agent.OptionIDPermissionMode:           ModeApproveForMe,
		contracts.CodexOptionPermissionProfile: ProfileDangerFullAccess,
	})

	assert.Equal(t, ModeAskForApproval, a.permissionMode, "the requirements refuse this mode")
	assert.Equal(t, ProfileWorkspace, a.permissionProfile, "the catalog does not offer this profile")
	assert.Empty(t, requests(), "nothing changed, so nothing goes to Codex")
}

// TestCodexUpdateSettingsToBypassApprovesPendingRequests covers the user's case end to
// end in the worker: a card from a turn that started before the switch leaves when
// Codex accepts the bypass settings.
func TestCodexUpdateSettingsToBypassApprovesPendingRequests(t *testing.T) {
	t.Parallel()

	a, sink, _ := newCodexThreadAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.permissionMode = ModeAskForApproval
	a.permissionProfile = ProfileWorkspace
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"jsonrpc":"2.0","id":41,"method":"item/fileChange/requestApproval","params":{"threadId":"thread-1","availableDecisions":["accept","cancel"]}}`)))
	require.Equal(t, 1, sink.PublishedControlCount())

	a.UpdateSettings(codexPermissionPresets()[agent.PermissionPresetBypass])

	require.Eventually(t, func() bool { return len(sink.Notifications()) == 1 }, time.Second, time.Millisecond)
	assert.Equal(t, []string{"jsonrpc:41"}, sink.CanceledControls())
	assert.Equal(t, 1, sink.Notifications()[0][contracts.NotificationFieldCount])
}

func TestCodexUpdateSettingsToBypassWaitsForCodex(t *testing.T) {
	t.Parallel()

	a, sink, _ := newCodexThreadAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32600,"message":"full access is not allowed"}`)}
	})
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"jsonrpc":"2.0","id":41,"method":"item/fileChange/requestApproval","params":{"threadId":"thread-1"}}`)))

	a.UpdateSettings(codexPermissionPresets()[agent.PermissionPresetBypass])

	assert.Empty(t, sink.CanceledControls(), "a refused bypass approves nothing")
	assert.Empty(t, sink.Notifications())
	assert.Equal(t, DefaultPermissionMode, a.permissionMode)
}

func TestCodexOptionGroupsFollowTheLiveCatalog(t *testing.T) {
	t.Parallel()

	a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply { return agenttest.RPCReply{Result: json.RawMessage(`{}`)} })
	optionIDs := func(group *leapmuxv1.AvailableOptionGroup) []string {
		var ids []string
		for _, option := range group.GetOptions() {
			ids = append(ids, option.GetId())
		}
		return ids
	}
	groupByID := func(id string) *leapmuxv1.AvailableOptionGroup {
		for _, group := range a.OptionGroups() {
			if group.GetId() == id {
				return group
			}
		}
		t.Fatalf("no group %q", id)
		return nil
	}

	// The static seed applies before discovery.
	assert.Equal(t, []string{ModeAskForApproval, ModeApproveForMe, ModeUnlessTrusted, ModeNever}, optionIDs(groupByID(agent.OptionIDPermissionMode)))
	assert.Equal(t, []string{ProfileWorkspace, ProfileReadOnly, ProfileDangerFullAccess}, optionIDs(groupByID(contracts.CodexOptionPermissionProfile)))

	// The requirements remove a mode, and discovery replaces the profiles.
	a.Mu.Lock()
	a.refusedModes = map[string]struct{}{ModeApproveForMe: {}, ModeNever: {}}
	a.permissionProfiles = codexPermissionProfileCatalog{available: true, options: []*leapmuxv1.AvailableOption{codexPermissionProfileOption(ProfileWorkspace, ""), codexPermissionProfileOption("team", "The team profile.")}}
	a.permissionMode = ModeAskForApproval
	a.permissionProfile = ProfileWorkspace
	a.Mu.Unlock()
	assert.Equal(t, []string{ModeAskForApproval, ModeUnlessTrusted}, optionIDs(groupByID(agent.OptionIDPermissionMode)))
	assert.Equal(t, []string{ProfileWorkspace, "team"}, optionIDs(groupByID(contracts.CodexOptionPermissionProfile)))

	// A current value that the live catalog omits stays listed.
	a.Mu.Lock()
	a.permissionMode = ModeNever
	a.permissionProfile = ProfileDangerFullAccess
	a.Mu.Unlock()
	assert.Equal(t, []string{ModeAskForApproval, ModeUnlessTrusted, ModeNever}, optionIDs(groupByID(agent.OptionIDPermissionMode)))
	profiles := groupByID(contracts.CodexOptionPermissionProfile)
	assert.Equal(t, []string{ProfileWorkspace, "team", ProfileDangerFullAccess}, optionIDs(profiles))
	assert.Equal(t, ProfileDangerFullAccess, profiles.GetCurrentValue())
	assert.Len(t, codexBuiltinProfiles, 3, "listing the current value never changes the shared seed")
}

// codexThreadSettingsEcho models how Codex answers thread/settings/update: it merges the
// fields of the request into the thread's settings and states ALL of them in a
// thread/settings/updated notification before it replies. A field that the request
// omits keeps the thread's earlier value, so the echo states that earlier value.
type codexThreadSettingsEcho struct {
	model, effort, collaborationMode string
}

func (thread *codexThreadSettingsEcho) apply(t *testing.T, a *Agent, params map[string]interface{}) {
	t.Helper()
	if model, ok := params["model"].(string); ok {
		thread.model = model
	}
	if effort, ok := params["effort"].(string); ok {
		thread.effort = effort
	}
	if mode, ok := params["collaborationMode"].(map[string]interface{}); ok {
		thread.collaborationMode, _ = mode["mode"].(string)
	}
	echo, err := json.Marshal(map[string]interface{}{
		"threadId": params["threadId"],
		"threadSettings": map[string]interface{}{
			"model":             thread.model,
			"effort":            thread.effort,
			"collaborationMode": map[string]interface{}{"mode": thread.collaborationMode},
		},
	})
	require.NoError(t, err)
	a.handleThreadSettingsUpdated(echo)
}

// TestCodexUpdateSettingsConfirmsASmartPlanApproval covers the plan approval that opens
// on Smart: the worker applies the complete preset and the collaboration mode in one
// change, and it requires an exact confirmation of each axis. Codex echoes the whole
// thread state after thread/settings/update, so an update that carried only the
// permission axes let the echo restore the thread's earlier collaboration mode.
func TestCodexUpdateSettingsConfirmsASmartPlanApproval(t *testing.T) {
	t.Parallel()

	thread := &codexThreadSettingsEcho{model: "gpt-5.4", effort: "high", collaborationMode: CollaborationPlan}
	var a *Agent
	a, _, _ = newCodexAgentForRPCRequests(t, func(request codexRecordedRequest) agenttest.RPCReply {
		if request.Method == codexMethodThreadSettingsUpdate {
			thread.apply(t, a, request.Params)
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.sink = agent.NewProviderServices(&agenttest.ControlSink{})
	a.threadID = "thread-1"
	a.permissionsAcknowledged = true
	a.permissionMode = ModeAskForApproval
	a.permissionProfile = ProfileWorkspace
	a.collaborationMode = CollaborationPlan

	wanted := codexProvider{}.PlanApprovalOptions(ModeApproveForMe)
	result := a.UpdateSettings(wanted)

	require.True(t, result.AppliedLive)
	for key, value := range wanted {
		settlement := result.Settlements[key]
		require.Equal(t, agent.OptionSettlementConfirmed, settlement.State, key)
		require.NotNil(t, settlement.Value, key)
		assert.Equal(t, value, *settlement.Value, key)
	}
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, CollaborationDefault, a.collaborationMode, "the echo of LeapMux's own update keeps the requested mode")
}
