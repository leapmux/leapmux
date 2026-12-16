package service

import (
	"context"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// switchingAgent is a running provider that follows the rule that every provider which manages its
// effort shares. Its effort is the selection: the requested tier while the model offers it, else
// none, and it never turns a level that runs into the selection (D7). While it holds no selection,
// it reports the model's default tier as the observed value, the level that the CLI's own
// configuration runs. Auto is a tier like any other: a model that lists it holds it live, after a
// model switch and at a launch, because the provider keeps a record of the choice. It reports every
// change through the real snapshot shape, and it records each request that it receives.
type switchingAgent struct {
	agenttest.IdleAgent

	mu         sync.Mutex
	models     []*agent.ModelInfo
	model      string
	effort     string
	permission string
	updates    []OptionMap
	stopOnce   sync.Once
	done       chan struct{}
	// relaunchOnModel makes a model change need a relaunch, as Command Code does for a model
	// that its native setter refuses, and as Claude Code does for the account default.
	relaunchOnModel bool
}

func (a *switchingAgent) Wait() error {
	<-a.done
	return nil
}

func (a *switchingAgent) Stop() { a.stopOnce.Do(func() { close(a.done) }) }

func (a *switchingAgent) IsStopped() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

// modelInfo returns the catalog entry of model, or an entry with no effort axis when the catalog
// lists none.
func modelInfo(models []*agent.ModelInfo, model string) *agent.ModelInfo {
	if found := agent.FindAvailableModel(models, model); found != nil {
		return found
	}
	return &agent.ModelInfo{Id: model}
}

func (a *switchingAgent) offersEffortLocked(effort string) bool {
	for _, tier := range modelInfo(a.models, a.model).SupportedEfforts {
		if tier.GetId() == effort {
			return true
		}
	}
	return false
}

// settleEffortLocked keeps the held tier when the model offers it, and otherwise holds none, so
// the configuration decides the level that runs.
func (a *switchingAgent) settleEffortLocked() {
	if !a.offersEffortLocked(a.effort) {
		a.effort = ""
	}
}

func (a *switchingAgent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.optionGroupsLocked()
}

func (a *switchingAgent) optionGroupsLocked() []*leapmuxv1.AvailableOptionGroup {
	groups := []*leapmuxv1.AvailableOptionGroup{agent.ModelOptionGroup(a.models, a.model, agent.EffortSubGroups)}
	if effort := agent.EffortGroupForModel(agent.FindAvailableModel(a.models, a.model), a.effort, agent.EffortGroupLabel); effort != nil {
		groups = append(groups, effort)
	}
	groups = agent.WithObservedValue(groups, agent.OptionIDEffort, modelInfo(a.models, a.model).DefaultEffort)
	if a.permission != "" {
		groups = append(groups, &leapmuxv1.AvailableOptionGroup{
			Id: agent.OptionIDPermissionMode, CurrentValue: a.permission, Mutable: true,
			Options: []*leapmuxv1.AvailableOption{{Id: a.permission}},
		})
	}
	return groups
}

func (a *switchingAgent) SettingsSnapshot() agent.SettingsApplyResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	return agent.ConfirmedSettings(agent.CurrentOptions(a.optionGroupsLocked()))
}

func (a *switchingAgent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.updates = append(a.updates, maps.Clone(options))
	if model := options[agent.OptionIDModel]; a.relaunchOnModel && model != "" && model != a.model {
		return agent.RestartRequiredSettings(options)
	}
	if model := options[agent.OptionIDModel]; model != "" {
		a.model = model
	}
	if effort := options[agent.OptionIDEffort]; effort != "" {
		a.effort = effort
	}
	a.settleEffortLocked()
	if mode := options[agent.OptionIDPermissionMode]; mode != "" {
		a.permission = mode
	}
	return agent.ConfirmedSettings(agent.CurrentOptions(a.optionGroupsLocked()))
}

// switchingStarter starts switchingAgent processes and records the options of each relaunch.
type switchingStarter struct {
	models          []*agent.ModelInfo
	relaunchOnModel bool

	mu       sync.Mutex
	launches []agent.Options
	current  *switchingAgent
}

func (s *switchingStarter) start(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
	a := &switchingAgent{
		models:     s.models,
		model:      opts.Model(),
		effort:     opts.Effort(),
		permission: opts.PermissionMode(),
		done:       make(chan struct{}),

		relaunchOnModel: s.relaunchOnModel,
	}
	a.settleEffortLocked()
	s.mu.Lock()
	s.launches = append(s.launches, opts)
	s.current = a
	s.mu.Unlock()
	return a, nil
}

func (s *switchingStarter) launched() []agent.Options {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.launches)
}

func (s *switchingStarter) process() *switchingAgent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// runningSwitchSetup configures runningSwitchFixture.
type runningSwitchSetup struct {
	// effort is the stored and running effort. The zero value is "low".
	effort string
	// models is the catalog of the provider. The zero value is fixtureModels.
	models []*agent.ModelInfo
	// relaunchOnModel makes every model change need a relaunch.
	relaunchOnModel bool
}

// fixtureModelsWithAuto returns fixtureModels with Auto listed first for each model that has an
// effort axis, as a provider lists it.
func fixtureModelsWithAuto() []*agent.ModelInfo {
	models := fixtureModels()
	for _, model := range models {
		if len(model.SupportedEfforts) > 0 {
			model.SupportedEfforts = append([]*agent.EffortInfo{{Id: agent.EffortAuto, Name: "Auto"}}, model.SupportedEfforts...)
		}
	}
	return models
}

// runningSwitchFixture starts a service with a running switchingAgent on fixtureModelA, for the
// provider under test. The agent row holds the same options. It returns the service, the response
// writer, a function that sends one model-only UpdateAgentSettings, and the starter that records
// each relaunch.
func runningSwitchFixture(t *testing.T, provider leapmuxv1.AgentProvider, setup runningSwitchSetup) (*Service, *testResponseWriter, func(model string), *switchingStarter) {
	t.Helper()
	ctx := context.Background()
	svc, d, w := setupTestService(t)
	models := setup.models
	if models == nil {
		models = fixtureModels()
	}
	effort := setup.effort
	if effort == "" {
		effort = "low"
	}
	starter := &switchingStarter{models: models, relaunchOnModel: setup.relaunchOnModel}
	options := map[string]string{agent.OptionIDModel: fixtureModelA, agent.OptionIDEffort: effort}
	if mode := testRegistry.PermissionModeOrDefault(provider, ""); mode != "" {
		options[agent.OptionIDPermissionMode] = mode
	}
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: provider,
		Options: marshalOptions(options),
	}))
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", AgentProvider: provider, WorkingDir: t.TempDir(), Options: options,
	}, newTestRootOutputSink(t, svc.Output, "agent-1", provider), starter.start)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent("agent-1") })
	svc.startAgentFn = startWith(svc.Agents, starter.start)
	// The first start is not a relaunch.
	starter.mu.Lock()
	starter.launches = nil
	starter.mu.Unlock()
	registerAgentWatch(svc, w.channelID, "agent-1", w)

	switchTo := func(model string) {
		dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
			AgentId:  "agent-1",
			Settings: &leapmuxv1.AgentSettings{Options: map[string]string{agent.OptionIDModel: model}},
		}, w)
		require.Empty(t, w.errors)
	}
	return svc, w, switchTo, starter
}

// lastSettlements decodes the settlements of the most recent UpdateAgentSettings response.
func lastSettlements(t *testing.T, w *testResponseWriter) map[string]*leapmuxv1.AgentOptionSettlement {
	t.Helper()
	require.NotEmpty(t, w.responses)
	var resp leapmuxv1.UpdateAgentSettingsResponse
	require.NoError(t, proto.Unmarshal(w.responses[len(w.responses)-1].GetPayload(), &resp))
	return resp.GetOptionSettlements()
}

func storedOptions(t *testing.T, svc *Service, provider leapmuxv1.AgentProvider) OptionMap {
	t.Helper()
	row, err := svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	return loadOptions(testRegistry, row.Options, provider)
}

// TestUpdateAgentSettings_RunningModelSwitchKeepsTheEffortWithoutARestart pins the live path for
// every provider that manages its effort. The client sends the model alone. The new model offers
// the stored tier, so the provider receives the model and the same tier in one update, applies
// both without a relaunch, and confirms both. The row, the response, and the notification agree
// with the provider: the response and the notification report the model alone.
func TestUpdateAgentSettings_RunningModelSwitchKeepsTheEffortWithoutARestart(t *testing.T) {
	t.Parallel()

	for _, provider := range effortManagingProviders(t) {
		t.Run(provider.String(), func(t *testing.T) {
			t.Parallel()

			svc, w, switchTo, starter := runningSwitchFixture(t, provider, runningSwitchSetup{})

			switchTo(fixtureModelB)

			updates := starter.process().updates
			require.Len(t, updates, 1, "one live update")
			assert.Equal(t, fixtureModelB, updates[0][agent.OptionIDModel])
			assert.Equal(t, "low", updates[0][agent.OptionIDEffort], "the update carries the kept tier")
			assert.Empty(t, starter.launched(), "the switch needs no relaunch")

			stored := storedOptions(t, svc, provider)
			assert.Equal(t, fixtureModelB, stored[agent.OptionIDModel])
			assert.Equal(t, "low", stored[agent.OptionIDEffort])
			assert.Equal(t, "low", starter.process().effort, "the provider holds the stored tier")

			settlements := lastSettlements(t, w)
			assert.Contains(t, settlements, agent.OptionIDModel)
			assert.NotContains(t, settlements, agent.OptionIDEffort, "the effort did not change, so the response reports none")
			changes := lastSettingsChangedChanges(t, w)
			assert.Contains(t, changes, agent.OptionIDModel)
			assert.NotContains(t, changes, agent.OptionIDEffort)
		})
	}
}

// TestUpdateAgentSettings_RunningModelSwitchRelaunchCarriesTheKeptEffort pins the restart path
// when the model change itself needs the relaunch, as for a model that a native setter refuses.
// The new model offers the stored tier, so the relaunch must carry that tier and not the launch
// default of the model. The relaunched provider holds it, and the row, the response, and the
// notification report the model alone.
func TestUpdateAgentSettings_RunningModelSwitchRelaunchCarriesTheKeptEffort(t *testing.T) {
	t.Parallel()

	for _, provider := range effortManagingProviders(t) {
		t.Run(provider.String(), func(t *testing.T) {
			t.Parallel()

			svc, w, switchTo, starter := runningSwitchFixture(t, provider, runningSwitchSetup{relaunchOnModel: true})

			switchTo(fixtureModelB)

			launches := starter.launched()
			require.Len(t, launches, 1, "the provider asked for one relaunch")
			assert.Equal(t, fixtureModelB, launches[0].Model())
			assert.Equal(t, "low", launches[0].Effort(), "the relaunch carries the kept tier, not the default tier of the model")

			stored := storedOptions(t, svc, provider)
			assert.Equal(t, fixtureModelB, stored[agent.OptionIDModel])
			assert.Equal(t, "low", stored[agent.OptionIDEffort])
			assert.Equal(t, "low", starter.process().effort, "the relaunched provider holds the kept tier")
			assert.NotContains(t, lastSettlements(t, w), agent.OptionIDEffort)
			assert.NotContains(t, lastSettingsChangedChanges(t, w), agent.OptionIDEffort)
		})
	}
}

// TestUpdateAgentSettings_RunningModelSwitchKeepsAuto pins that a chosen Auto stays over a model
// switch for every provider that manages its effort, live and through a relaunch. The client sends
// the model alone. The new model lists Auto, so the Worker keeps it: the provider receives Auto with
// the model, or the relaunch carries Auto, and the row still holds Auto.
func TestUpdateAgentSettings_RunningModelSwitchKeepsAuto(t *testing.T) {
	t.Parallel()

	for _, provider := range effortManagingProviders(t) {
		for _, relaunch := range []bool{false, true} {
			name := provider.String() + "/live"
			if relaunch {
				name = provider.String() + "/relaunch"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				svc, w, switchTo, starter := runningSwitchFixture(t, provider, runningSwitchSetup{
					effort:          agent.EffortAuto,
					models:          fixtureModelsWithAuto(),
					relaunchOnModel: relaunch,
				})

				switchTo(fixtureModelB)

				if relaunch {
					launches := starter.launched()
					require.Len(t, launches, 1, "the provider asked for one relaunch")
					assert.Equal(t, agent.EffortAuto, launches[0].Effort(), "the relaunch carries Auto")
				} else {
					assert.Empty(t, starter.launched(), "the switch needs no relaunch")
					updates := starter.process().updates
					require.Len(t, updates, 1, "one live update")
					assert.Equal(t, agent.EffortAuto, updates[0][agent.OptionIDEffort], "the update carries Auto")
				}

				stored := storedOptions(t, svc, provider)
				assert.Equal(t, fixtureModelB, stored[agent.OptionIDModel])
				assert.Equal(t, agent.EffortAuto, stored[agent.OptionIDEffort], "the row keeps Auto")
				assert.Equal(t, agent.EffortAuto, starter.process().effort, "the provider holds Auto")
				assert.NotContains(t, lastSettlements(t, w), agent.OptionIDEffort, "the effort did not change")
			})
		}
	}
}

// TestUpdateAgentSettings_RunningModelSwitchToAModelWithoutEffortDropsTheEffort pins the live
// path for every provider that manages its effort, when the new model offers no effort axis. The
// worker clears the held tier instead of storing an Auto that nobody chose, so the request carries
// no effort, and the provider drops its held tier without a relaunch. The provider reports no
// effort, so the row, the response, and the provider agree that the axis is gone.
func TestUpdateAgentSettings_RunningModelSwitchToAModelWithoutEffortDropsTheEffort(t *testing.T) {

	for _, provider := range effortManagingProviders(t) {
		t.Run(provider.String(), func(t *testing.T) {
			t.Parallel()

			svc, w, switchTo, starter := runningSwitchFixture(t, provider, runningSwitchSetup{})

			switchTo(fixtureModelPlain)

			assert.Empty(t, starter.launched(), "the switch needs no relaunch")
			updates := starter.process().updates
			require.NotEmpty(t, updates)
			assert.NotContains(t, updates[len(updates)-1], agent.OptionIDEffort, "the request states no effort")

			stored := storedOptions(t, svc, provider)
			assert.Equal(t, fixtureModelPlain, stored[agent.OptionIDModel])
			assert.Empty(t, stored[agent.OptionIDEffort], "the row holds no tier")
			assert.Empty(t, starter.process().effort)

			effort := lastSettlements(t, w)[agent.OptionIDEffort]
			require.NotNil(t, effort, "the response reports the dropped effort")
			assert.Equal(t, leapmuxv1.AgentOptionSettlementState_AGENT_OPTION_SETTLEMENT_STATE_CONFIRMED, effort.GetState())
			assert.Nil(t, effort.Value, "a confirmed settlement without a value removes the axis")
		})
	}
}

// TestUpdateAgentSettings_RunningModelSwitchKeepsAClearedEffortUnderAnOperatorDefault pins that the
// operator's default effort (LEAPMUX_*_DEFAULT_EFFORT) applies to a new agent only. A model switch
// clears the held tier that the new model lacks, and the operator default must not fill it back: the
// provider would receive a tier that the new model does not offer, and the row would hold a tier that
// nobody chose for that model. It cannot run in parallel, because it sets the environment.
func TestUpdateAgentSettings_RunningModelSwitchKeepsAClearedEffortUnderAnOperatorDefault(t *testing.T) {
	for _, provider := range effortManagingProviders(t) {
		registration, ok := testRegistry.Registration(provider)
		require.True(t, ok)
		if registration.EnvEffortKey == "" {
			continue
		}
		t.Run(provider.String(), func(t *testing.T) {
			t.Setenv(registration.EnvEffortKey, "low")

			svc, _, switchTo, starter := runningSwitchFixture(t, provider, runningSwitchSetup{})

			switchTo(fixtureModelPlain)

			updates := starter.process().updates
			require.NotEmpty(t, updates)
			assert.NotContains(t, updates[len(updates)-1], agent.OptionIDEffort, "the provider receives no effort")
			assert.Empty(t, storedOptions(t, svc, provider)[agent.OptionIDEffort], "the loaded row holds no effort")
			assert.Empty(t, starter.process().effort)
		})
	}
}

// TestUpdateAgentSettings_RunningModelSwitchesInARow pins two switches in a row. The first switch
// drops the effort, because the model offers none. The second switch returns to a model that offers
// tiers, and the client again sends the model alone. Nobody chose a tier any more, so the row and
// the provider hold none, and the provider reports the default tier of the model as the observed
// value only. The first tier does not come back, and no tier that nobody chose is stored (D7).
func TestUpdateAgentSettings_RunningModelSwitchesInARow(t *testing.T) {
	t.Parallel()

	for _, provider := range effortManagingProviders(t) {
		t.Run(provider.String(), func(t *testing.T) {
			t.Parallel()

			svc, _, switchTo, starter := runningSwitchFixture(t, provider, runningSwitchSetup{})

			switchTo(fixtureModelB)
			assert.Equal(t, "low", storedOptions(t, svc, provider)[agent.OptionIDEffort])
			switchTo(fixtureModelPlain)
			switchTo(fixtureModelA)

			stored := storedOptions(t, svc, provider)
			assert.Equal(t, fixtureModelA, stored[agent.OptionIDModel])
			assert.Empty(t, stored[agent.OptionIDEffort], "nobody chose a tier for the model")
			assert.Empty(t, starter.process().effort, "the row and the provider agree")
			assert.Equal(t, fixtureModelA, starter.process().model)
			effort := optionids.GroupByID(starter.process().OptionGroups(), agent.OptionIDEffort)
			require.NotNil(t, effort)
			assert.Equal(t, "high", effort.GetObservedValue(), "the default tier of the model runs, as an observed value")
		})
	}
}

// TestUpdateAgentSettings_RunningModelSwitchBroadcastsTheObservedEffort pins that a live update
// publishes the live catalog when only an observed value moved. The switch back to a model with
// tiers stores no effort and changes no stored option beside the model, but the level that runs
// moves, and the browser shows it only from a broadcast catalog. The row's catalog holds it too, so
// a stopped agent shows the level that ran last.
func TestUpdateAgentSettings_RunningModelSwitchBroadcastsTheObservedEffort(t *testing.T) {
	t.Parallel()

	for _, provider := range effortManagingProviders(t) {
		t.Run(provider.String(), func(t *testing.T) {
			t.Parallel()

			svc, w, switchTo, _ := runningSwitchFixture(t, provider, runningSwitchSetup{})

			switchTo(fixtureModelPlain)
			switchTo(fixtureModelA)

			observed := func(groups []*leapmuxv1.AvailableOptionGroup) string {
				return optionids.GroupByID(groups, agent.OptionIDEffort).GetObservedValue()
			}
			assert.EventuallyWithT(t, func(c *assert.CollectT) {
				var changes []*leapmuxv1.AgentOptionGroupsChanged
				for _, stream := range w.streamsSnapshot() {
					var resp leapmuxv1.WatchEventsResponse
					if proto.Unmarshal(stream.GetPayload(), &resp) != nil {
						continue
					}
					if ae := resp.GetAgentEvent(); ae != nil && ae.GetAgentId() == "agent-1" {
						if oc := ae.GetOptionGroupsChanged(); oc != nil {
							changes = append(changes, oc)
						}
					}
				}
				if !assert.NotEmpty(c, changes) {
					return
				}
				assert.Equal(c, "high", observed(changes[len(changes)-1].GetOptionGroups()), "the broadcast catalog carries the level that runs")
			}, 30*time.Second, 10*time.Millisecond)
			row, err := svc.Queries.GetAgentByID(context.Background(), "agent-1")
			require.NoError(t, err)
			assert.Equal(t, "high", observed(parseOptionGroups(row.OptionGroups)), "the row's catalog holds the level that runs")
			assert.Empty(t, parseOptions(row.Options)[agent.OptionIDEffort], "the row stores no effort that nobody chose")
		})
	}
}

// TestUpdateAgentSettings_ClaudeUnknownAndAccountDefaultModelClearEffort pins
// the Worker contract for Claude Code when a model switch targets a model whose
// effort tiers the catalog cannot confirm: an unknown model (live switch) and
// the account-default placeholder (relaunch). In both cases the Worker clears
// effort before invoking the provider, and neither the settled write nor a
// subsequent PersistSettingsRefresh restores it.
func TestUpdateAgentSettings_ClaudeUnknownAndAccountDefaultModelClearEffort(t *testing.T) {
	t.Parallel()

	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE

	t.Run("unknown model live switch", func(t *testing.T) {
		t.Parallel()
		svc, _, switchTo, starter := runningSwitchFixture(t, provider, runningSwitchSetup{effort: "low"})

		switchTo("claude-future-preview")

		updates := starter.process().updates
		require.NotEmpty(t, updates)
		assert.NotContains(t, updates[len(updates)-1], agent.OptionIDEffort, "Worker clears effort before calling UpdateSettings")
		stored := storedOptions(t, svc, provider)
		assert.Equal(t, "claude-future-preview", stored[agent.OptionIDModel])
		assert.Empty(t, stored[agent.OptionIDEffort], "stored row clears effort on unknown model switch")

		// A settings refresh without effort (what claude.refreshSettingsFromAgent emits
		// after ending chosenEffort) must leave effort absent in the stored row.
		sink := svc.Output.sinkForAgent("agent-1")
		require.NotNil(t, sink)
		sink.PersistSettingsRefresh(optionmap.Map{agent.OptionIDModel: "claude-future-preview"})
		stored = storedOptions(t, svc, provider)
		assert.Equal(t, "claude-future-preview", stored[agent.OptionIDModel])
		assert.Empty(t, stored[agent.OptionIDEffort], "stored row stays without effort after settings refresh")
	})

	t.Run("account default model relaunches without effort", func(t *testing.T) {
		t.Parallel()
		svc, _, switchTo, starter := runningSwitchFixture(t, provider, runningSwitchSetup{
			effort:          "low",
			relaunchOnModel: true,
		})

		switchTo(agent.DefaultModelSentinel)

		starter.mu.Lock()
		launches := slices.Clone(starter.launches)
		starter.mu.Unlock()
		require.Len(t, launches, 1, "switching to account-default triggers a relaunch")
		assert.Equal(t, agent.DefaultModelSentinel, launches[0].Model())
		assert.Empty(t, launches[0].Effort(), "relaunch carries no cleared effort")
		stored := storedOptions(t, svc, provider)
		assert.Equal(t, agent.DefaultModelSentinel, stored[agent.OptionIDModel])
		assert.Empty(t, stored[agent.OptionIDEffort], "stored row has no effort after account-default relaunch")
	})
}
