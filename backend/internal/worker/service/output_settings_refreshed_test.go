package service

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

type refreshTestFixture struct {
	svc  *Service
	sink agent.ProviderServices
	mock *mockResponseWriter
}

// settingsSeed supplies the options of the agent that a refresh test stores.
// options merges its scalar values into the Options JSON map.
type settingsSeed struct {
	Model          string
	Effort         string
	PermissionMode string
	Options        string // JSON object, e.g. `{"output_style":"default"}`
}

func (s settingsSeed) options() string {
	opts := map[string]string{}
	if s.Options != "" {
		opts = parseOptions(s.Options)
	}
	if s.Model != "" {
		opts[agent.OptionIDModel] = s.Model
	}
	if s.Effort != "" {
		opts[agent.OptionIDEffort] = s.Effort
	}
	if s.PermissionMode != "" {
		opts[agent.OptionIDPermissionMode] = s.PermissionMode
	}
	return marshalOptions(opts)
}

func newRefreshTestFixture(t *testing.T, seed settingsSeed) refreshTestFixture {
	t.Helper()
	ctx := context.Background()
	svc, _, _ := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Options:       seed.options(),
	}))

	mock := newTestWatcher("ch-1")
	registerAgentWatch(svc, "ch-1", "agent-1", mock)

	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	return refreshTestFixture{svc: svc, sink: sink, mock: mock}
}

func agentOptionGroupChanges(w *testResponseWriter, agentID string) []*leapmuxv1.AgentOptionGroupsChanged {
	var out []*leapmuxv1.AgentOptionGroupsChanged
	for _, event := range decodeAgentEvents(w) {
		if event.GetAgentId() != agentID {
			continue
		}
		if og := event.GetOptionGroupsChanged(); og != nil {
			out = append(out, og)
		}
	}
	return out
}

func TestUpdatePermissionModeBroadcastsConcurrentConfirmation(t *testing.T) {
	t.Parallel()

	svc, _, writer := setupTestService(t)
	const id = "agent-1"
	sink := setupAgentWithWatcher(t, svc, writer, id, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	store := func(mode string) {
		t.Helper()
		require.NoError(t, svc.Queries.SetAgentOptions(t.Context(), db.SetAgentOptionsParams{
			ID: id, Options: settingsSeed{Model: "opus", PermissionMode: mode}.options(),
		}))
	}
	store("default")
	before := len(agentOptionGroupChanges(writer, id))
	// The RPC confirms the same mode between the stream's read and its first comparison.
	var comparisons int
	svc.Output.queries = db.New(rewritingDBTX{inner: svc.DB, rewrite: func(query string) string {
		if strings.HasPrefix(query, "-- name: SetAgentOptionsIfUnchanged :execrows") {
			comparisons++
			if comparisons == 1 {
				store("plan")
			}
		}
		return query
	}})
	sink.UpdatePermissionMode("plan")
	require.Equal(t, 1, comparisons)
	require.Equal(t, "plan", parseOptions(mustGetAgent(t, svc).Options)[agent.OptionIDPermissionMode])
	changes := agentOptionGroupChanges(writer, id)[before:]
	require.Len(t, changes, 1)
	assert.Equal(t, "plan", optionids.CurrentValue(changes[0].GetOptionGroups(), agent.OptionIDPermissionMode))
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, changes[0].GetAgentProvider())
}

// TestPersistSettingsRefresh_SkipsWhenUnchanged verifies that a refresh
// matching the persisted row does no DB write and fires no StatusChange
// event. Refresh runs at startup and after every UpdateSettings, and the
// common case is that the CLI confirms values we already stored — skipping
// the no-op path avoids redundant DB churn and avoids waking every
// connected frontend to re-render identical settings.
func TestPersistSettingsRefresh_SkipsWhenUnchanged(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{
		Model:          "opus",
		Effort:         "high",
		PermissionMode: "default",
		Options:        `{"output_style":"default"}`,
	})

	f.sink.PersistSettingsRefresh(map[string]string{
		agent.OptionIDModel:          "opus",
		agent.OptionIDEffort:         "high",
		agent.OptionIDPermissionMode: "default",
		"output_style":               "default",
	})

	assert.Equal(t, int64(0), f.mock.streamCount.Load(),
		"a refresh that matches the DB should not broadcast")

	dbAgent, err := f.svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	options := parseOptions(dbAgent.Options)
	assert.Equal(t, "opus", options[agent.OptionIDModel], "DB untouched on no-op refresh")
	assert.Equal(t, "high", options[agent.OptionIDEffort])
	assert.Equal(t, "default", options[agent.OptionIDPermissionMode])
}

// TestPersistSettingsRefresh_WritesAndBroadcastsOnChange verifies the
// positive path: when at least one field changes, the row is rewritten and
// a StatusChange event reaches watchers.
func TestPersistSettingsRefresh_WritesAndBroadcastsOnChange(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{
		Model:          "opus",
		Effort:         "low",
		PermissionMode: "default",
	})

	// The CLI reports another level, as after a change in its own UI.
	f.sink.PersistSettingsRefresh(map[string]string{
		agent.OptionIDModel:          "opus",
		agent.OptionIDEffort:         "high",
		agent.OptionIDPermissionMode: "default",
	})

	assert.Equal(t, int64(1), f.mock.streamCount.Load(),
		"a refresh that changes effort should broadcast exactly once")

	dbAgent, err := f.svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "high", parseOptions(dbAgent.Options)[agent.OptionIDEffort], "effort should be persisted")
}

// TestPersistSettingsRefresh_CASPreservesConcurrentWrite verifies the compare-and-swap:
// a refresh merged off a stale snapshot must not clobber a concurrent writer's key. The
// first CAS misses (the row moved on), and the retry re-merges onto the current row, so
// both changes survive instead of the last full-map write winning.
func TestPersistSettingsRefresh_CASPreservesConcurrentWrite(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{Model: "opus", Effort: "high"})
	ctx := context.Background()

	// Capture a snapshot, then simulate a concurrent writer landing a DIFFERENT key after it.
	stale, err := f.svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	require.NoError(t, f.svc.Queries.SetAgentOptions(ctx, db.SetAgentOptionsParams{
		Options: marshalOptions(map[string]string{
			agent.OptionIDModel:          "opus",
			agent.OptionIDEffort:         "high",
			agent.OptionIDPermissionMode: "plan",
		}),
		ID: "agent-1",
	}))

	sink := requireRootOutputSink(t, f.svc.Output, "agent-1")
	result, err := sink.casPersistOptions(stale.Options, map[string]string{agent.OptionIDEffort: "low"})
	settled, wrote := result.options, result.wrote
	require.NoError(t, err)
	require.True(t, wrote)

	got := parseOptions(settled)
	assert.Equal(t, "low", got[agent.OptionIDEffort], "our change is applied")
	assert.Equal(t, "plan", got[agent.OptionIDPermissionMode], "the concurrent writer's key is NOT lost")
	assert.Equal(t, "opus", got[agent.OptionIDModel])

	dbAgent, err := f.svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	persisted := parseOptions(dbAgent.Options)
	assert.Equal(t, "low", persisted[agent.OptionIDEffort], "the merged result is what was persisted")
	assert.Equal(t, "plan", persisted[agent.OptionIDPermissionMode])
}

// TestPersistSettingsRefresh_CASStaleClearDoesNotClobberConcurrentSet is the [S1] regression
// guard: a refresh delta that CLEARS a key the caller's snapshot never held is a no-op against
// that snapshot, hence stale. On the no-op re-read path the CAS re-decides against the LIVE row,
// but it must re-assert only SET (non-empty) keys -- never re-apply the stale clear, which would
// DELETE a value a concurrent writer set after the snapshot.
func TestPersistSettingsRefresh_CASStaleClearDoesNotClobberConcurrentSet(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{Model: "opus", Effort: "high"})
	ctx := context.Background()

	// Snapshot the row BEFORE it holds permissionMode -- the key the stale clear will target.
	stale, err := f.svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)

	// A concurrent writer sets permissionMode on the live row after the snapshot.
	require.NoError(t, f.svc.Queries.SetAgentOptions(ctx, db.SetAgentOptionsParams{
		Options: marshalOptions(map[string]string{
			agent.OptionIDModel:          "opus",
			agent.OptionIDEffort:         "high",
			agent.OptionIDPermissionMode: "plan",
		}),
		ID: "agent-1",
	}))

	// Our refresh CLEARS permissionMode -- but our snapshot never held it, so the clear is a no-op
	// against the snapshot and therefore stale relative to the concurrent set.
	sink := requireRootOutputSink(t, f.svc.Output, "agent-1")
	result, err := sink.casPersistOptions(stale.Options, map[string]string{agent.OptionIDPermissionMode: ""})
	settled, wrote := result.options, result.wrote
	require.NoError(t, err)
	assert.False(t, wrote, "a stale clear of a key absent from our snapshot is a no-op, not a write")

	got := parseOptions(settled)
	assert.Equal(t, "plan", got[agent.OptionIDPermissionMode],
		"the concurrent writer's value is NOT clobbered by the stale clear")

	dbAgent, err := f.svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "plan", parseOptions(dbAgent.Options)[agent.OptionIDPermissionMode],
		"the live row still holds the concurrent set")
}

// TestPersistSettingsRefresh_CASReassertStillAppliesOverConcurrentClear is the complement of the
// stale-clear guard above: dropping stale CLEAR keys on the no-op re-read path must NOT weaken the
// re-ASSERT case the path exists for. A non-empty refresh value the agent confirmed must still be
// written back over a key a concurrent writer cleared.
func TestPersistSettingsRefresh_CASReassertStillAppliesOverConcurrentClear(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{Model: "opus", Effort: "high"})
	ctx := context.Background()

	// Snapshot the row while it still holds effort=high, then a concurrent writer CLEARS effort.
	stale, err := f.svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	require.NoError(t, f.svc.Queries.SetAgentOptions(ctx, db.SetAgentOptionsParams{
		Options: marshalOptions(map[string]string{agent.OptionIDModel: "opus"}),
		ID:      "agent-1",
	}))

	// Our refresh re-asserts effort=high. Against our snapshot it is a no-op (effort already high),
	// but against the live row (effort cleared) it must re-apply.
	sink := requireRootOutputSink(t, f.svc.Output, "agent-1")
	result, err := sink.casPersistOptions(stale.Options, map[string]string{agent.OptionIDEffort: "high"})
	settled, wrote := result.options, result.wrote
	require.NoError(t, err)
	assert.True(t, wrote, "the re-assert is applied over the concurrent clear")
	assert.Equal(t, "high", parseOptions(settled)[agent.OptionIDEffort])

	dbAgent, err := f.svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "high", parseOptions(dbAgent.Options)[agent.OptionIDEffort],
		"the agent's confirmed value is re-asserted on the live row")
}

// TestPersistSettingsRefresh_CASMixedSetAndStaleClearDoesNotClobber guards the [S1] hole the
// pure-clear test above does NOT cover: a refresh that MIXES a genuine SET with a stale CLEAR.
// The genuine set makes the merge non-trivial (newOptions != base), so the delta takes the CAS
// RETRY path -- not the no-op branch. The stale clear (a key the snapshot never held) must still
// be dropped there, or the re-merge after a lost CAS would DELETE a value a concurrent writer set
// on the cleared key. Before the fix, the stale-clear narrowing fired only in the no-op branch,
// so this mixed delta clobbered the concurrent set.
func TestPersistSettingsRefresh_CASMixedSetAndStaleClearDoesNotClobber(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{Model: "opus", Effort: "high"})
	ctx := context.Background()

	// Snapshot the row BEFORE it holds permissionMode -- the key the stale clear targets.
	stale, err := f.svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)

	// A concurrent writer sets permissionMode on the live row after the snapshot.
	require.NoError(t, f.svc.Queries.SetAgentOptions(ctx, db.SetAgentOptionsParams{
		Options: marshalOptions(map[string]string{
			agent.OptionIDModel:          "opus",
			agent.OptionIDEffort:         "high",
			agent.OptionIDPermissionMode: "plan",
		}),
		ID: "agent-1",
	}))

	// Our refresh pairs a GENUINE set (effort high->low) with a STALE clear of permissionMode (a
	// key our snapshot never held). The set forces the CAS retry path; the clear must be ignored.
	sink := requireRootOutputSink(t, f.svc.Output, "agent-1")
	result, err := sink.casPersistOptions(stale.Options, map[string]string{
		agent.OptionIDEffort:         "low",
		agent.OptionIDPermissionMode: "",
	})
	settled, wrote := result.options, result.wrote
	require.NoError(t, err)
	require.True(t, wrote, "the genuine effort change is a real write")

	got := parseOptions(settled)
	assert.Equal(t, "low", got[agent.OptionIDEffort], "our genuine set is applied")
	assert.Equal(t, "plan", got[agent.OptionIDPermissionMode],
		"the concurrent writer's value is NOT clobbered by the stale clear riding alongside the set")
	assert.Equal(t, "opus", got[agent.OptionIDModel])

	dbAgent, err := f.svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	persisted := parseOptions(dbAgent.Options)
	assert.Equal(t, "low", persisted[agent.OptionIDEffort])
	assert.Equal(t, "plan", persisted[agent.OptionIDPermissionMode],
		"the live row still holds the concurrent set")
}

// TestPersistSettingsRefresh_CASGenuineClearAlongsideSetStillApplies is the complement: a clear of
// a key the snapshot DOES hold is genuine and must still delete that key even when paired with a
// set, so the stale-clear narrowing doesn't over-suppress real clears.
func TestPersistSettingsRefresh_CASGenuineClearAlongsideSetStillApplies(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{Model: "opus", Effort: "high", PermissionMode: "plan"})
	ctx := context.Background()

	stale, err := f.svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)

	// Our snapshot holds permissionMode=plan, so clearing it is genuine; pair it with an effort set.
	sink := requireRootOutputSink(t, f.svc.Output, "agent-1")
	result, err := sink.casPersistOptions(stale.Options, map[string]string{
		agent.OptionIDEffort:         "low",
		agent.OptionIDPermissionMode: "",
	})
	settled, wrote := result.options, result.wrote
	require.NoError(t, err)
	require.True(t, wrote)

	got := parseOptions(settled)
	assert.Equal(t, "low", got[agent.OptionIDEffort], "the set is applied")
	_, hasMode := got[agent.OptionIDPermissionMode]
	assert.False(t, hasMode, "the genuine clear of a key the snapshot held still removes it")

	dbAgent, err := f.svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	_, persistedMode := parseOptions(dbAgent.Options)[agent.OptionIDPermissionMode]
	assert.False(t, persistedMode, "the live row reflects the genuine clear")
}

// During the startup window the agent is still inside its provider handshake.
// A settings change made then (e.g. a model switch) is written to the DB by
// UpdateAgentSettings but can't be applied to the not-yet-ready agent, so
// persisting the agent's confirmed LAUNCH settings here would clobber it.
// PersistSettingsRefresh must skip the DB write while startup is in progress;
// runAgentStartup's final handoff persists the confirmed settings with the
// user's change preserved (and relaunches to apply it).
func TestPersistSettingsRefresh_SkipsWriteDuringStartup(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{
		Model:          "opus[1m]", // the model the user switched to mid-startup
		Effort:         "auto",
		PermissionMode: "default",
	})
	f.svc.Output.SetAgentStartingFunc(func(agentID string) bool { return agentID == "agent-1" })

	// The still-starting agent reports its stale launch model; without the gate
	// this write would overwrite the user's opus[1m] choice with sonnet.
	f.sink.PersistSettingsRefresh(map[string]string{
		agent.OptionIDModel:          "sonnet",
		agent.OptionIDEffort:         "low",
		agent.OptionIDPermissionMode: "default",
	})

	dbAgent, err := f.svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "opus[1m]", parseOptions(dbAgent.Options)[agent.OptionIDModel],
		"a model switched to during startup must survive the launch-settings refresh")
}

func TestPersistSettingsRefresh_PreservesPermissionModeWhenUnreported(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{
		Model:          "opus",
		Effort:         "auto",
		PermissionMode: "plan",
	})

	// Some provider refreshes report model/effort/extras but not permission
	// mode. Empty means "unreported"; it must not clear a user-selected mode.
	f.sink.PersistSettingsRefresh(map[string]string{
		agent.OptionIDModel:  "opus",
		agent.OptionIDEffort: "high",
	})

	dbAgent, err := f.svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	options := parseOptions(dbAgent.Options)
	assert.Equal(t, "high", options[agent.OptionIDEffort])
	assert.Equal(t, "plan", options[agent.OptionIDPermissionMode])
}

// A nil extraSettings means "unreported": it must leave the stored extras intact,
// even when another field (the model) changes and forces a write. The ACP
// permission-mode providers pass nil here; without this they would clear the row's
// extra_settings to "{}".
func TestPersistSettingsRefresh_PreservesExtrasWhenUnreported(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{
		Model:          "opus",
		PermissionMode: "default",
		Options:        `{"output_style":"verbose"}`,
	})

	f.sink.PersistSettingsRefresh(map[string]string{
		agent.OptionIDModel:          "sonnet",
		agent.OptionIDPermissionMode: "default",
	})

	dbAgent, err := f.svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	options := parseOptions(dbAgent.Options)
	assert.Equal(t, "sonnet", options[agent.OptionIDModel], "the changed model is persisted")
	assert.Equal(t, "verbose", options["output_style"],
		"nil extras preserves the stored value rather than clearing it")
}

// An absent effort means "unreported": it must leave the stored effort intact,
// even when another field (the model) changes and forces a write. A provider
// that holds no chosen effort omits the key (an explicit "" would delete the
// stored value); without this, a runtime model switch would clobber a stored
// effort (e.g. an Auto that the user chose).
func TestPersistSettingsRefresh_PreservesEffortWhenUnreported(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{
		Model:          "openai/gpt-4o",
		Effort:         "auto",
		PermissionMode: "default",
	})

	// An ACP runtime model switch: new model, no effort reported.
	f.sink.PersistSettingsRefresh(map[string]string{
		agent.OptionIDModel:          "openai/gpt-5",
		agent.OptionIDPermissionMode: "default",
	})

	dbAgent, err := f.svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	options := parseOptions(dbAgent.Options)
	assert.Equal(t, "openai/gpt-5", options[agent.OptionIDModel], "the changed model is persisted")
	assert.Equal(t, "auto", options[agent.OptionIDEffort],
		"empty effort preserves the stored value rather than clearing it")
}

// An empty model means "unreported": it must leave the stored model intact, even
// when another field (the extras) changes and forces a write. The ACP primary-agent
// providers (OpenCode) can leave their in-memory model "" when the server
// advertises no current model, so a primary-agent-only config_option_update passes
// an empty model here; without the keep-stored rule that would clobber the stored
// model to "".
func TestPersistSettingsRefresh_PreservesModelWhenUnreported(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{
		Model:          "openai/gpt-5",
		PermissionMode: "default",
		Options:        `{"primaryAgent":"build"}`,
	})

	// An ACP primary-agent switch: new extras, no model reported.
	f.sink.PersistSettingsRefresh(map[string]string{
		agent.OptionIDPermissionMode: "default",
		"primaryAgent":               "plan",
	})

	assert.Equal(t, int64(1), f.mock.streamCount.Load(),
		"a refresh that changes extras should broadcast exactly once")

	dbAgent, err := f.svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "openai/gpt-5", parseOptions(dbAgent.Options)[agent.OptionIDModel],
		"empty model preserves the stored value rather than clearing it")
}

// A concrete effort still overwrites the stored value: the keep-stored rule is
// gated on "" only, so providers that do report effort (Codex/Pi/Claude) are
// unaffected.
func TestPersistSettingsRefresh_ConcreteEffortOverwrites(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{
		Model:          "gpt-5-codex",
		Effort:         "auto",
		PermissionMode: "default",
	})

	f.sink.PersistSettingsRefresh(map[string]string{
		agent.OptionIDModel:          "gpt-5-codex",
		agent.OptionIDEffort:         "high",
		agent.OptionIDPermissionMode: "default",
	})

	dbAgent, err := f.svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "high", parseOptions(dbAgent.Options)[agent.OptionIDEffort], "a reported effort overwrites the stored value")
}

// Clearing a stored extra requires reporting it as an EXPLICIT empty value, not
// omitting it: the uniform merge deletes a present-empty key but preserves an
// absent one. This is how the ACP generic axes clear (mergeOptionValues
// emits a cleared surfaced option as ""), so a provider that manages an extra can
// still remove it.
func TestPersistSettingsRefresh_ClearsExtraWithEmptyValue(t *testing.T) {
	t.Parallel()

	f := newRefreshTestFixture(t, settingsSeed{
		Model:          "opus",
		PermissionMode: "default",
		Options:        `{"output_style":"verbose"}`,
	})

	f.sink.PersistSettingsRefresh(map[string]string{
		agent.OptionIDModel:          "opus",
		agent.OptionIDPermissionMode: "default",
		"output_style":               "", // explicit empty -> delete the stored value
	})

	dbAgent, err := f.svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	options := parseOptions(dbAgent.Options)
	assert.NotContains(t, options, "output_style", "an explicit empty value clears the stored extra")
	// The other keys survive.
	assert.Equal(t, "opus", options[agent.OptionIDModel])
	assert.Equal(t, "default", options[agent.OptionIDPermissionMode])
}

// TestPersistCatalogIfChanged covers the post-handshake catalog-discovery persistence
// (BroadcastStatusActive's hook): a running ACP provider that discovers options after the
// startup handoff persisted a narrower catalog must have the grown catalog written to the
// row, so the post-exit offline read surfaces it -- but a transiently EMPTY live catalog
// must never wipe the persisted one.
func TestPersistCatalogIfChanged(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)

	const copilot = leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: copilot,
		Options:       marshalOptions(map[string]string{agent.OptionIDModel: "gpt-5"}),
	}))
	// Seed the row with a NARROW catalog (just the model group) -- what the startup
	// handoff would persist before the model list / generics arrive.
	narrow := []*leapmuxv1.AvailableOptionGroup{
		{Id: agent.OptionIDModel, Label: "Model", CurrentValue: "gpt-5", Options: []*leapmuxv1.AvailableOption{{Id: "gpt-5"}}},
	}
	require.NoError(t, svc.Queries.SetAgentOptionGroups(ctx, db.SetAgentOptionGroupsParams{
		OptionGroups: mustMarshalOptionGroups(t, narrow),
		ID:           "agent-1",
	}))

	newTestRootOutputSink(t, svc.Output, "agent-1", copilot)
	sink := requireRootOutputSink(t, svc.Output, "agent-1")
	existing, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)

	// The running provider discovered a richer catalog (model + a server-driven config option).
	grown := append(slices.Clone(narrow),
		&leapmuxv1.AvailableOptionGroup{Id: "reasoning_effort", Mutable: true, Options: []*leapmuxv1.AvailableOption{{Id: "high"}, {Id: "low"}}})
	sink.persistCatalogIfChanged(existing, grown)

	got, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.NotNil(t, optionids.GroupByID(parseOptionGroups(got.OptionGroups), "reasoning_effort"),
		"a grown catalog is persisted so the post-exit offline read surfaces it")

	// A transiently empty live catalog must NOT wipe the persisted one.
	sink.persistCatalogIfChanged(got, nil)
	after, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.NotNil(t, optionids.GroupByID(parseOptionGroups(after.OptionGroups), "reasoning_effort"),
		"an empty live catalog must not wipe the persisted catalog")

	// [S3] A live catalog with an UNMARSHALABLE group (invalid-UTF-8 label) must NOT overwrite the
	// persisted catalog with a truncated one -- the marshal error skips the write entirely.
	unmarshalable := append(slices.Clone(grown),
		&leapmuxv1.AvailableOptionGroup{Id: "broken", Label: "\xff\xfe", Options: []*leapmuxv1.AvailableOption{{Id: "x"}}})
	sink.persistCatalogIfChanged(after, unmarshalable)
	stillThere, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, after.OptionGroups, stillThere.OptionGroups,
		"a catalog that fails to marshal leaves the prior catalog intact rather than truncating it")
}

// TestPersistSettingsRefresh_PersistsGrownCatalog is the catalog-persist regression guard. A
// settings refresh that changes an option VALUE while the RUNNING provider serves a catalog
// richer than the persisted option_groups column must write the grown catalog to the row, not
// just the changed value. A single server-initiated config_option_update that BOTH changes a
// value AND grows the model list routes through PersistSettingsRefresh -- the value change wins
// handleACPConfigOptionUpdate's mutually-exclusive switch, so the listChanged branch that
// persists the catalog via BroadcastStatusActive never runs. Without persisting here the grown
// catalog is lost from the column and the post-exit offline picker serves the stale, narrower one.
func TestPersistSettingsRefresh_PersistsGrownCatalog(t *testing.T) {
	t.Parallel()

	const ag = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	f := newRefreshTestFixture(t, settingsSeed{Model: "opus", Effort: "low", PermissionMode: "default"})
	ctx := context.Background()

	// Seed the row with a NARROW catalog (just a model group) -- what the startup handoff would
	// persist before the running provider's richer live catalog is discovered.
	narrow := []*leapmuxv1.AvailableOptionGroup{
		{Id: agent.OptionIDModel, Label: "Model", CurrentValue: "opus", Options: []*leapmuxv1.AvailableOption{{Id: "opus"}}},
	}
	require.NoError(t, f.svc.Queries.SetAgentOptionGroups(ctx, db.SetAgentOptionGroupsParams{
		OptionGroups: mustMarshalOptionGroups(t, narrow),
		ID:           "agent-1",
	}))

	// Register a running Claude agent so the live catalog (Fast Mode + thinking + model groups)
	// is richer than the narrow seed.
	_, err := f.svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID:    "agent-1",
		WorkingDir: t.TempDir(),
		Options:    map[string]string{agent.OptionIDModel: "opus"},
	}, f.sink, claudetest.StartEcho)
	require.NoError(t, err)
	defer f.svc.Agents.StopAgent("agent-1")

	// Precondition: the running Claude catalog surfaces Fast Mode, which the narrow seed lacks.
	require.NotNil(t, optionids.GroupByID(f.svc.Agents.OptionGroups("agent-1", ag, "opus"), claude.OptionFastMode),
		"precondition: the running catalog is richer than the persisted seed")

	// A refresh that changes a VALUE (effort low -> high) -- the case that routes here rather
	// than through BroadcastStatusActive.
	f.sink.PersistSettingsRefresh(map[string]string{
		agent.OptionIDModel:          "opus",
		agent.OptionIDEffort:         "high",
		agent.OptionIDPermissionMode: "default",
	})

	got, err := f.svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.NotNil(t, optionids.GroupByID(parseOptionGroups(got.OptionGroups), claude.OptionFastMode),
		"a value-change refresh on a running agent persists the grown live catalog, not just the value")
}

// TestPersistSettingsRefresh_SkipsCatalogPersistDuringStartup verifies the catalog persist is
// gated the same way the options DB write is: while the agent is still inside its startup
// handshake, a refresh must NOT write the grown catalog. runAgentStartup's final handoff persists
// the confirmed catalog atomically, and a mid-startup write here could clobber a user change.
func TestPersistSettingsRefresh_SkipsCatalogPersistDuringStartup(t *testing.T) {
	t.Parallel()

	const a = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	f := newRefreshTestFixture(t, settingsSeed{Model: "opus", Effort: "auto", PermissionMode: "default"})
	ctx := context.Background()

	narrow := []*leapmuxv1.AvailableOptionGroup{
		{Id: agent.OptionIDModel, Label: "Model", CurrentValue: "opus", Options: []*leapmuxv1.AvailableOption{{Id: "opus"}}},
	}
	require.NoError(t, f.svc.Queries.SetAgentOptionGroups(ctx, db.SetAgentOptionGroupsParams{
		OptionGroups: mustMarshalOptionGroups(t, narrow),
		ID:           "agent-1",
	}))

	_, err := f.svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID:    "agent-1",
		WorkingDir: t.TempDir(),
		Options:    map[string]string{agent.OptionIDModel: "opus"},
	}, f.sink, claudetest.StartEcho)
	require.NoError(t, err)
	defer f.svc.Agents.StopAgent("agent-1")
	require.NotNil(t, optionids.GroupByID(f.svc.Agents.OptionGroups("agent-1", a, "opus"), claude.OptionFastMode),
		"precondition: the running catalog is richer than the persisted seed")

	f.svc.Output.SetAgentStartingFunc(func(agentID string) bool { return agentID == "agent-1" })

	f.sink.PersistSettingsRefresh(map[string]string{
		agent.OptionIDModel:          "opus",
		agent.OptionIDEffort:         "high",
		agent.OptionIDPermissionMode: "default",
	})

	got, err := f.svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Nil(t, optionids.GroupByID(parseOptionGroups(got.OptionGroups), claude.OptionFastMode),
		"during startup the grown catalog must not be persisted; the narrow seed is left for the handoff")
	assert.NotNil(t, optionids.GroupByID(parseOptionGroups(got.OptionGroups), agent.OptionIDModel),
		"the narrow seed's model group is left intact")
}

// liveSwitchFixture starts fixtureModelB at Low, as after a live switch from fixtureModelA.
// The row holds the requested options that UpdateAgentSettings stores before the provider applies them.
// Its catalog still describes storedModel.
// The fixture returns the service and the agent's sink.
// It returns the agent's watch writer also.
func liveSwitchFixture(t *testing.T, storedModel string, wrap ...func(agent.Agent) agent.Agent) (*Service, *testResponseWriter, agent.ProviderServices) {
	t.Helper()
	ctx := context.Background()
	svc, _, w := setupTestService(t)
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	options := map[string]string{agent.OptionIDModel: fixtureModelB, agent.OptionIDEffort: "low"}
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: provider,
		Options: marshalOptions(options),
	}))
	stored := (&switchingAgent{models: fixtureModels(), model: storedModel, effort: "low"}).OptionGroups()
	require.NoError(t, svc.Queries.SetAgentOptionGroups(ctx, db.SetAgentOptionGroupsParams{
		OptionGroups: mustMarshalOptionGroups(t, stored),
		ID:           "agent-1",
	}))
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", provider)
	starter := &switchingStarter{models: fixtureModels()}
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", AgentProvider: provider, WorkingDir: t.TempDir(), Options: options,
	}, sink, func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
		process, err := starter.start(ctx, opts, sink)
		if err != nil {
			return nil, err
		}
		for _, apply := range wrap {
			process = apply(process)
		}
		return process, nil
	})
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent("agent-1") })
	registerAgentWatch(svc, w.channelID, "agent-1", w)
	return svc, w, sink
}

// effortLevels returns the option IDs of the effort group of a catalog, or nil when it has none.
func effortLevels(groups []*leapmuxv1.AvailableOptionGroup) []string {
	group := optionids.GroupByID(groups, agent.OptionIDEffort)
	if group == nil {
		return nil
	}
	levels := make([]string, 0, len(group.GetOptions()))
	for _, option := range group.GetOptions() {
		levels = append(levels, option.GetId())
	}
	return levels
}

// A model switch writes the requested values before the provider applies them.
// Its confirmation matches those values, but the new model's ladder adds Max.
// The refresh must persist and broadcast that catalog.
// Otherwise a provider with no model effort subgroups, leaves the browser on the previous ladder.
func TestPersistSettingsRefresh_BroadcastsTheCatalogOfALiveModelSwitch(t *testing.T) {
	t.Parallel()

	var process *heldCatalogAgent
	svc, w, sink := liveSwitchFixture(t, fixtureModelA, func(underlying agent.Agent) agent.Agent {
		process = &heldCatalogAgent{Agent: underlying}
		return process
	})
	require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{
		ID: "agent-1", AgentSessionID: "unchanged-session",
	}))
	require.NotContains(t, effortLevels(parseOptionGroups(mustGetAgent(t, svc).OptionGroups)), "max",
		"precondition: the stored catalog is the one of the previous model")
	before := len(agentOptionGroupChanges(w, "agent-1"))
	samples := process.samples.Load()

	sink.PersistSettingsRefresh(map[string]string{agent.OptionIDModel: fixtureModelB, agent.OptionIDEffort: "low"})

	changes := agentOptionGroupChanges(w, "agent-1")[before:]
	require.Len(t, changes, 1, "the refresh broadcasts the new catalog once")
	assert.Equal(t, int64(1), process.samples.Load()-samples, "one sample supplies the comparison and the published catalog")
	assert.Equal(t, fixtureModelB, optionids.CurrentValue(changes[0].GetOptionGroups(), agent.OptionIDModel))
	assert.Equal(t, []string{"max", "high", "low"}, effortLevels(changes[0].GetOptionGroups()), "the broadcast carries the ladder of the new model")
	assert.Equal(t, "low", optionids.CurrentValue(changes[0].GetOptionGroups(), agent.OptionIDEffort))

	row := mustGetAgent(t, svc)
	assert.Equal(t, "unchanged-session", row.AgentSessionID, "a catalog confirmation changes no session")
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, row.AgentProvider)
	assert.Equal(t, []string{"max", "high", "low"}, effortLevels(parseOptionGroups(row.OptionGroups)), "the row keeps the broadcast catalog")
	assert.Equal(t, OptionMap{agent.OptionIDModel: fixtureModelB, agent.OptionIDEffort: "low"}, parseOptions(row.Options),
		"the refresh changes no option value")
}

// heldCatalogAgent lets a process exit during one catalog sample.
type heldCatalogAgent struct {
	agent.Agent
	hold    atomic.Bool
	samples atomic.Int64
	entered chan struct{}
	release chan struct{}
}

func (a *heldCatalogAgent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.samples.Add(1)
	if a.hold.CompareAndSwap(true, false) {
		close(a.entered)
		<-a.release
	}
	return a.Agent.OptionGroups()
}

func TestPersistSettingsRefresh_RejectsACatalogSampleAfterTheProcessExits(t *testing.T) {
	t.Parallel()

	var process *heldCatalogAgent
	svc, w, sink := liveSwitchFixture(t, fixtureModelA, func(underlying agent.Agent) agent.Agent {
		process = &heldCatalogAgent{Agent: underlying, entered: make(chan struct{}), release: make(chan struct{})}
		return process
	})
	stored := mustGetAgent(t, svc).OptionGroups
	before := len(agentOptionGroupChanges(w, "agent-1"))
	var releaseOnce sync.Once
	resume := func() { releaseOnce.Do(func() { close(process.release) }) }
	defer resume()
	process.hold.Store(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		sink.PersistSettingsRefresh(map[string]string{agent.OptionIDModel: fixtureModelB, agent.OptionIDEffort: "low"})
	}()
	select {
	case <-process.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("The refresh did not sample the live catalog.")
	}
	require.True(t, svc.Agents.StopAndWaitAgent("agent-1"))
	require.False(t, svc.Agents.HasAgent("agent-1"), "the manager removed the process before the sample returns")
	resume()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("The refresh did not finish after the sample resumed.")
	}

	assert.Len(t, agentOptionGroupChanges(w, "agent-1"), before, "an ended process cannot publish a catalog confirmation")
	assert.Equal(t, stored, mustGetAgent(t, svc).OptionGroups, "an offline projection cannot replace the last persisted live catalog")
}

func TestPersistSettingsRefresh_StaysQuietWithoutAManager(t *testing.T) {
	t.Parallel()
	f := newRefreshTestFixture(t, settingsSeed{Model: "opus", Effort: "high"})
	f.svc.Output.agents = nil

	assert.NotPanics(t, func() {
		f.sink.PersistSettingsRefresh(map[string]string{agent.OptionIDModel: "opus", agent.OptionIDEffort: "high"})
	})
	assert.NotPanics(t, func() { requireRootOutputSink(t, f.svc.Output, "agent-1").broadcastChangedCatalog() })
	assert.Zero(t, f.mock.streamCount.Load())
}

func TestPersistSettingsRefresh_RejectsARemovedSource(t *testing.T) {
	t.Parallel()
	f := newRefreshTestFixture(t, settingsSeed{Model: "opus", Effort: "low"})
	stored := mustGetAgent(t, f.svc)
	f.svc.Output.CleanupAgent("agent-1")
	before := f.mock.streamCount.Load()

	f.sink.PersistSettingsRefresh(map[string]string{agent.OptionIDEffort: "high"})

	assert.Equal(t, before, f.mock.streamCount.Load())
	assert.Equal(t, stored.Options, mustGetAgent(t, f.svc).Options, "a removed source cannot write options without a replacement")
}

func replaceSettingsSource(t *testing.T, svc *Service) agent.ProviderServices {
	t.Helper()
	svc.Agents.StopAndWaitAgent("agent-1")
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	sink, err := svc.Output.NewRootSink("agent-1", provider)
	if !assert.NoError(t, err) {
		return nil
	}
	options := map[string]string{agent.OptionIDModel: fixtureModelB, agent.OptionIDEffort: "low"}
	assert.NoError(t, svc.Queries.SetAgentOptions(t.Context(), db.SetAgentOptionsParams{ID: "agent-1", Options: marshalOptions(options)}))
	starter := &switchingStarter{models: fixtureModels()}
	_, err = svc.Agents.StartAgentWith(t.Context(), agent.Options{
		AgentID: "agent-1", AgentProvider: provider, WorkingDir: t.TempDir(), Options: options,
	}, sink, starter.start)
	assert.NoError(t, err)
	return sink
}

func TestPersistSettingsRefresh_RejectsAReplacedSource(t *testing.T) {
	t.Parallel()
	for _, effort := range []string{"low", "high"} {
		t.Run(effort, func(t *testing.T) {
			t.Parallel()
			svc, w, old := liveSwitchFixture(t, fixtureModelA)
			current := replaceSettingsSource(t, svc)
			before := len(agentOptionGroupChanges(w, "agent-1"))
			stored := mustGetAgent(t, svc)

			old.PersistSettingsRefresh(map[string]string{agent.OptionIDModel: fixtureModelB, agent.OptionIDEffort: effort})

			assert.Len(t, agentOptionGroupChanges(w, "agent-1"), before, "an old source cannot publish a catalog or changed values")
			assert.Equal(t, stored.Options, mustGetAgent(t, svc).Options, "an old source cannot change the replacement's options")
			assert.Equal(t, stored.OptionGroups, mustGetAgent(t, svc).OptionGroups, "an old source cannot sample the replacement's catalog")
			beforeCurrent := len(agentOptionGroupChanges(w, "agent-1"))
			current.PersistSettingsRefresh(map[string]string{agent.OptionIDModel: fixtureModelB, agent.OptionIDEffort: "low"})
			assert.Len(t, agentOptionGroupChanges(w, "agent-1"), beforeCurrent+1, "the current source still publishes its changed catalog")
		})
	}
}

func TestPersistSettingsRefresh_SettlesBeforeASourceReplacement(t *testing.T) {
	t.Parallel()
	svc, _, old := liveSwitchFixture(t, fixtureModelA)
	entered := make(chan struct{})
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	svc.Output.SetAgentStartingFunc(func(string) bool {
		close(entered)
		<-release
		return false
	})
	refreshDone := make(chan struct{})
	go func() {
		defer close(refreshDone)
		old.PersistSettingsRefresh(map[string]string{agent.OptionIDModel: fixtureModelB, agent.OptionIDEffort: "high"})
	}()
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("The old source did not reach settings settlement.")
	}
	replacementDone := make(chan struct{})
	go func() {
		defer close(replacementDone)
		replaceSettingsSource(t, svc)
	}()
	require.Eventually(t, func() bool {
		select {
		case <-replacementDone:
			return true
		default:
			return svc.Output.rootSinkMutations.Load() > 0
		}
	}, 30*time.Second, time.Millisecond, "the replacement must finish or reach registry admission before the old settlement resumes")
	resume()
	for _, signal := range []chan struct{}{refreshDone, replacementDone} {
		select {
		case <-signal:
		case <-time.After(30 * time.Second):
			t.Fatal("The controlled source replacement did not finish.")
		}
	}
	assert.Equal(t, "low", parseOptions(mustGetAgent(t, svc).Options)[agent.OptionIDEffort],
		"the old settlement cannot overwrite the replacement's options")
}

func TestPersistSettingsRefresh_AcceptsTheCurrentStartupSource(t *testing.T) {
	t.Parallel()
	svc, w, sink := liveSwitchFixture(t, fixtureModelA)
	svc.Output.SetAgentStartingFunc(func(string) bool { return true })
	stored := mustGetAgent(t, svc).Options
	before := len(agentOptionGroupChanges(w, "agent-1"))

	sink.PersistSettingsRefresh(map[string]string{agent.OptionIDModel: fixtureModelB, agent.OptionIDEffort: "high"})

	assert.Equal(t, stored, mustGetAgent(t, svc).Options, "startup preserves the requested options in the row")
	changes := agentOptionGroupChanges(w, "agent-1")[before:]
	require.Len(t, changes, 1, "the current startup source still confirms its launch settings")
	assert.Equal(t, "high", optionids.CurrentValue(changes[0].GetOptionGroups(), agent.OptionIDEffort))
}

// A refresh that confirms both the stored values and the stored catalog must send no event to the browser.
func TestPersistSettingsRefresh_StaysQuietWhenTheLiveCatalogMatchesTheRow(t *testing.T) {
	t.Parallel()

	svc, w, sink := liveSwitchFixture(t, fixtureModelB)
	storedBefore := mustGetAgent(t, svc).OptionGroups
	before := len(agentOptionGroupChanges(w, "agent-1"))

	sink.PersistSettingsRefresh(map[string]string{agent.OptionIDModel: fixtureModelB, agent.OptionIDEffort: "low"})

	assert.Len(t, agentOptionGroupChanges(w, "agent-1"), before, "a refresh that confirms the row and its catalog broadcasts nothing")
	assert.Equal(t, storedBefore, mustGetAgent(t, svc).OptionGroups, "the stored catalog stays as it was")
}

func TestPersistSettingsRefresh_AnnouncesOneCatalogForConcurrentConfirmations(t *testing.T) {
	t.Parallel()

	svc, w, sink := liveSwitchFixture(t, fixtureModelA)
	before := len(agentOptionGroupChanges(w, "agent-1"))
	var callers sync.WaitGroup
	for range 2 {
		callers.Go(func() {
			sink.PersistSettingsRefresh(map[string]string{agent.OptionIDModel: fixtureModelB, agent.OptionIDEffort: "low"})
		})
	}
	callers.Wait()

	assert.Len(t, agentOptionGroupChanges(w, "agent-1")[before:], 1)
	assert.Contains(t, effortLevels(parseOptionGroups(mustGetAgent(t, svc).OptionGroups)), "max")
}

func TestPersistSettingsRefresh_KeepsTheCatalogOfAClosedOrStoppedAgent(t *testing.T) {
	t.Parallel()

	for _, state := range []string{"closed", "stopped"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			svc, w, sink := liveSwitchFixture(t, fixtureModelA)
			if state == "closed" {
				_, err := svc.Queries.CloseAgent(t.Context(), "agent-1")
				require.NoError(t, err)
			} else {
				svc.Agents.StopAndWaitAgent("agent-1")
			}
			stored := mustGetAgent(t, svc).OptionGroups
			before := len(agentOptionGroupChanges(w, "agent-1"))

			sink.PersistSettingsRefresh(map[string]string{agent.OptionIDModel: fixtureModelB, agent.OptionIDEffort: "low"})

			assert.Len(t, agentOptionGroupChanges(w, "agent-1"), before)
			assert.Equal(t, stored, mustGetAgent(t, svc).OptionGroups)
		})
	}
}

// mustGetAgent reads the row of agent-1.
func mustGetAgent(t *testing.T, svc *Service) db.Agent {
	t.Helper()
	row, err := svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	return row
}
