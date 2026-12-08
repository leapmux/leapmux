package droid

import (
	"encoding/json"
	"maps"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// The built-in models of Droid 1.23.0 that the effort tests use. Fable 5.1 declares High as its
// default. The second model declares Medium, so a restated Auto shows on a model switch.
var autoEffortModels = []droidModel{
	{id: "claude-fable-5.1", efforts: []string{"off", "low", "medium", "high", "xhigh", "max"}, defaultEffort: "high"},
	{id: "gpt-5.5", efforts: []string{"low", "medium", "high"}, defaultEffort: "medium"},
	{id: "custom:Droid-0", efforts: []string{"none"}},
}

// droidSettingsPeer answers droid.update_session_settings as Droid does: it applies each field
// that the request states, reports the settings in a settings_updated notification that carries
// the ID of the request, and replies. A refusing peer replies with an error and reports nothing.
type droidSettingsPeer struct {
	t        *testing.T
	agent    *Agent
	stdin    *bufferStdin
	mu       sync.Mutex
	settings map[string]any
	requests []map[string]any
	refuse   bool
	// clamped gives, by model, the level that Droid takes on a switch to the
	// model that states no level, when the new model lacks the held level.
	clamped map[string]string
}

// newAutoEffortAgent builds a running agent with the given native settings and catalog, whose
// stdin a droidSettingsPeer answers.
func newAutoEffortAgent(t *testing.T, settings droidSettings) (*Agent, *agenttest.Sink, *droidSettingsPeer) {
	t.Helper()
	a, sink, stdin := newSteerAgent(t)
	if settings.permissionMode == "" {
		settings.permissionMode, settings.interactionMode, settings.autonomyLevel = "default", "auto", "off"
	}
	a.Mu.Lock()
	a.settings = settings
	a.catalog = droidCatalog{models: autoEffortModels}
	a.Mu.Unlock()
	peer := &droidSettingsPeer{t: t, agent: a, stdin: stdin, settings: map[string]any{
		"modelId": settings.model, "reasoningEffort": settings.reasoningEffort,
		"interactionMode": settings.interactionMode, "autonomyLevel": settings.autonomyLevel,
	}}
	stdin.respond = peer.respond
	return a, sink, peer
}

func (p *droidSettingsPeer) respond(request droidEnvelope) {
	if request.Method != droidMethodUpdateSessionSettings {
		return
	}
	var params map[string]any
	if !assert.NoError(p.t, json.Unmarshal(request.Params, &params)) {
		return
	}
	p.mu.Lock()
	p.requests = append(p.requests, params)
	refuse := p.refuse
	if !refuse {
		maps.Copy(p.settings, params)
		if model, ok := params["modelId"].(string); ok && params["reasoningEffort"] == nil && p.clamped[model] != "" {
			p.settings["reasoningEffort"] = p.clamped[model]
		}
	}
	settings := maps.Clone(p.settings)
	p.mu.Unlock()
	reply := newDroidEnvelope(droidTypeResponse)
	reply.ID = request.ID
	if refuse {
		reply.Error = &droidRPCError{Code: -32602, Message: "the settings are refused"}
	} else {
		p.notifySettings(request.ID, settings)
		reply.Result = json.RawMessage(`{}`)
	}
	line, err := reply.Marshal()
	if assert.NoError(p.t, err) {
		p.agent.HandleOutput(line)
	}
}

// notifySettings delivers a settings_updated notification. An empty requestID gives a change
// that Droid makes by itself, such as the exit of spec mode.
func (p *droidSettingsPeer) notifySettings(requestID string, settings map[string]any) {
	event := map[string]any{"type": "settings_updated", "settings": settings}
	if requestID != "" {
		event["requestId"] = requestID
	}
	raw, err := json.Marshal(event)
	if !assert.NoError(p.t, err) {
		return
	}
	notification := newDroidEnvelope(droidTypeNotification)
	notification.Method = droidMethodSessionNotif
	p.agent.Mu.Lock()
	sessionID := p.agent.sessionID
	p.agent.Mu.Unlock()
	notification.Params, err = json.Marshal(map[string]any{"sessionId": sessionID, "notification": json.RawMessage(raw)})
	if !assert.NoError(p.t, err) {
		return
	}
	line, err := notification.Marshal()
	if assert.NoError(p.t, err) {
		p.agent.HandleOutput(line)
	}
}

func (p *droidSettingsPeer) sent() []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]map[string]any(nil), p.requests...)
}

func reportedEffort(a *Agent) string {
	return a.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDEffort]
}

func observedEffort(t *testing.T, a *Agent) string {
	t.Helper()
	group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, group)
	return group.GetObservedValue()
}

// Droid has no automatic level, so Auto states the model's own default through
// update_session_settings, live. Droid then reports that default as a concrete level, and
// LeapMux keeps reporting Auto, also over a later settings_updated that Droid sends by itself.
func TestUpdateSettingsStatesTheModelDefaultForAutoAndKeepsAuto(t *testing.T) {
	t.Parallel()
	a, sink, peer := newAutoEffortAgent(t, droidSettings{model: "claude-fable-5.1", reasoningEffort: "low"})

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "claude-fable-5.1", agent.OptionIDEffort: agent.EffortAuto})

	assert.Equal(t, []map[string]any{{"reasoningEffort": "high"}}, peer.sent())
	require.True(t, result.AppliedLive)
	assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
	assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort, "the readback of the request keeps Auto")

	peer.notifySettings("", map[string]any{"modelId": "claude-fable-5.1", "reasoningEffort": "high", "interactionMode": "spec", "autonomyLevel": "off"})
	assert.Equal(t, "spec", sink.LastSettingsRefresh().PermissionMode)
	assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort, "a later readback keeps Auto")
	assert.Equal(t, agent.EffortAuto, reportedEffort(a))
}

// Auto chosen while Droid already runs the model's default needs no native write.
func TestUpdateSettingsRecordsAutoWithoutARequestWhenDroidRunsTheDefault(t *testing.T) {
	t.Parallel()
	a, _, peer := newAutoEffortAgent(t, droidSettings{model: "claude-fable-5.1", reasoningEffort: "high"})

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})

	assert.Empty(t, peer.sent())
	require.True(t, result.AppliedLive)
	assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
}

// Droid keeps the level of the old model over a model switch when the new model offers it, so a
// held Auto states the default of the new model in the same request as the model. The Worker
// sends the stored Auto with the model, and a request for the model alone (an edit that states
// no effort) keeps Auto too.
func TestUpdateSettingsRestatesAutoOnAModelSwitch(t *testing.T) {
	t.Parallel()
	for name, options := range map[string]optionmap.Map{
		"the request states Auto":      {agent.OptionIDModel: "gpt-5.5", agent.OptionIDEffort: agent.EffortAuto},
		"the request states no effort": {agent.OptionIDModel: "gpt-5.5"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, sink, peer := newAutoEffortAgent(t, droidSettings{model: "claude-fable-5.1", reasoningEffort: "high", effortChoice: droidEffortAuto})

			result := a.UpdateSettings(options)

			assert.Equal(t, []map[string]any{{"modelId": "gpt-5.5", "reasoningEffort": "medium"}}, peer.sent())
			require.True(t, result.AppliedLive)
			assert.Equal(t, "gpt-5.5", result.ConfirmedOptions()[agent.OptionIDModel])
			assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
			assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort)
		})
	}
}

// A level that the user chooses after Auto ends Auto. A level that Droid already runs needs no
// native write, but it still ends Auto.
func TestUpdateSettingsStatesALevelAfterAuto(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		level string
		sent  []map[string]any
	}{
		"another level":             {level: "low", sent: []map[string]any{{"reasoningEffort": "low"}}},
		"the level that Droid runs": {level: "high"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, _, peer := newAutoEffortAgent(t, droidSettings{model: "claude-fable-5.1", reasoningEffort: "high", effortChoice: droidEffortAuto})

			result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: tc.level})

			assert.Equal(t, tc.sent, peer.sent())
			require.True(t, result.AppliedLive)
			assert.Equal(t, tc.level, result.ConfirmedOptions()[agent.OptionIDEffort])
			assert.Equal(t, tc.level, reportedEffort(a))
		})
	}
}

// A refused Auto takes the existing failure path: the update asks for a restart and confirms
// nothing. The effort stays unchosen, and the level that Droid runs stays observed, never a false
// Auto.
func TestUpdateSettingsRefusedAutoRequestsARestartAndKeepsTheLevel(t *testing.T) {
	t.Parallel()
	a, _, peer := newAutoEffortAgent(t, droidSettings{model: "claude-fable-5.1", reasoningEffort: "low"})
	peer.refuse = true

	options := optionmap.Map{agent.OptionIDEffort: agent.EffortAuto}
	result := a.UpdateSettings(options)

	assert.Len(t, peer.sent(), 1)
	assert.Equal(t, agent.RestartRequiredSettings(options), result)
	assert.Empty(t, reportedEffort(a))
	assert.Equal(t, "low", observedEffort(t, a))
}

// A model without a stated default gives Auto no native meaning: LeapMux states nothing, the
// effort stays unchosen, and the level that Droid runs is observed, never a false Auto.
func TestUpdateSettingsObservesTheRunningLevelForAutoOnAModelWithoutADefault(t *testing.T) {
	t.Parallel()
	a, _, peer := newAutoEffortAgent(t, droidSettings{model: "custom:Droid-0", reasoningEffort: "none"})

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})

	assert.Empty(t, peer.sent())
	require.True(t, result.AppliedLive)
	assert.NotContains(t, result.ConfirmedOptions(), agent.OptionIDEffort)
	assert.Equal(t, "none", observedEffort(t, a))
}

// A launch with Auto stored states no level in the handshake, because Droid has no `auto` and
// the catalog that holds the model's default arrives in the reply. Start then states the default
// through update_session_settings, so the agent runs the model's default instead of the level of
// the Droid settings, and it reports Auto.
func TestStartupStatesAStoredAutoAfterTheHandshake(t *testing.T) {
	t.Parallel()
	a, sink, peer := newAutoEffortAgent(t, droidSettings{})
	a.Mu.Lock()
	a.sessionID = ""
	a.Mu.Unlock()
	opts := agent.Options{WorkingDir: "/work", Options: optionmap.Map{agent.OptionIDModel: "claude-fable-5.1", agent.OptionIDEffort: agent.EffortAuto}}
	stdin := peer.stdin
	handshake := make(chan error, 1)
	go func() { handshake <- a.handshake(opts) }()
	select {
	case <-stdin.written:
	case <-t.Context().Done():
		t.Fatal("the handshake wrote no request")
	}
	var request droidEnvelope
	require.NoError(t, json.Unmarshal([]byte(stdin.frames()[0]), &request))
	var params map[string]any
	require.NoError(t, json.Unmarshal(request.Params, &params))
	assert.Equal(t, "claude-fable-5.1", params["modelId"])
	assert.NotContains(t, params, "reasoningEffort", "Droid has no auto level")
	a.HandleOutput([]byte(`{"type":"response","id":"leapmux-init","result":{"sessionId":"fresh-session","settings":{"modelId":"claude-fable-5.1","reasoningEffort":"low","interactionMode":"auto","autonomyLevel":"off"},"availableModels":[{"id":"claude-fable-5.1","displayName":"Fable 5.1","supportedReasoningEfforts":["off","low","medium","high","xhigh","max"],"defaultReasoningEffort":"high"}]}}`))
	select {
	case err := <-handshake:
		require.NoError(t, err)
	case <-t.Context().Done():
		t.Fatal("the native initialize response did not settle the handshake")
	}
	require.Empty(t, reportedEffort(a), "nobody chose the level that Droid runs after the handshake")
	require.Equal(t, "low", observedEffort(t, a))

	a.stateLaunchAutoEffort()

	assert.Equal(t, []map[string]any{{"reasoningEffort": "high"}}, peer.sent())
	assert.Equal(t, agent.EffortAuto, reportedEffort(a))
	assert.Empty(t, observedEffort(t, a))
	assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort)
}

// A stored Auto whose default Droid already runs needs no native write at startup. A refused one,
// or one on a model without a default, leaves the effort unchosen with the level that Droid runs
// observed, and the startup still succeeds.
func TestStartupAutoWritesOnlyWhatDroidDoesNotRun(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		running  string
		refuse   bool
		sent     int
		want     string
		observed string
	}{
		"Droid runs the default":   {running: "high", want: agent.EffortAuto},
		"Droid refuses Auto":       {running: "low", refuse: true, sent: 1, observed: "low"},
		"the model has no default": {running: "none", observed: "none"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			model := "claude-fable-5.1"
			if tc.running == "none" {
				model = "custom:Droid-0"
			}
			a, _, peer := newAutoEffortAgent(t, droidSettings{model: model, reasoningEffort: tc.running})
			peer.refuse = tc.refuse

			a.stateLaunchAutoEffort()

			assert.Len(t, peer.sent(), tc.sent)
			assert.Equal(t, tc.want, reportedEffort(a))
			assert.Equal(t, tc.observed, observedEffort(t, a))
		})
	}
}
