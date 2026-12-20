package pi

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// applyLaunchSettings runs after the first get_state, which recorded the level that the new
// session runs and chose nothing: the selection starts empty. The peer's session runs
// `running`: a resumed session restores its last level, and a new one takes the level of the Pi
// settings. An agent that nobody chose an effort for shows that level as observed, and its
// snapshot confirms no effort, so nothing is stored.
func TestPi_ApplyLaunchSettings(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		running string
		stored  string
		refuse  bool
		// sent lists the levels that set_thinking_level carries.
		sent []string
		// selected is the selection after startup, observed the level that the effort group
		// reports beside an empty selection, and runs the level that Pi runs then.
		selected, observed, runs string
	}{
		{name: "a new agent states no level", running: ThinkingLow, sent: nil, selected: "", observed: ThinkingLow, runs: ThinkingLow},
		{name: "a stored Auto sends Pi's built-in default", running: ThinkingLow, stored: agent.EffortAuto, sent: []string{DefaultThinkingLevel}, selected: agent.EffortAuto, runs: DefaultThinkingLevel},
		{name: "a stored Auto is sent although Pi runs its level", running: DefaultThinkingLevel, stored: agent.EffortAuto, sent: []string{DefaultThinkingLevel}, selected: agent.EffortAuto, runs: DefaultThinkingLevel},
		{name: "a refused Auto leaves no selection", running: ThinkingLow, stored: agent.EffortAuto, refuse: true, sent: []string{DefaultThinkingLevel}, selected: "", observed: ThinkingLow, runs: ThinkingLow},
		{name: "a stored level is sent", running: ThinkingLow, stored: ThinkingHigh, sent: []string{ThinkingHigh}, selected: ThinkingHigh, runs: ThinkingHigh},
		{name: "a stored level that Pi runs needs no command", running: ThinkingHigh, stored: ThinkingHigh, sent: nil, selected: ThinkingHigh, runs: ThinkingHigh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig, sink, peer := newPiThinkingRigWithPeer(t, tc.running, "", noClamp)
			rig.agent.thinkingLevel = ""
			peer.refuseLevel = tc.refuse

			rig.agent.applyLaunchSettings("", tc.stored, rig.agent.APITimeout())

			assert.Equal(t, tc.sent, thinkingLevelCommands(rig.requests()))
			assert.Equal(t, tc.runs, peer.runningLevel())
			snapshot := rig.agent.SettingsSnapshot().ConfirmedOptions()
			assert.Equal(t, tc.selected, snapshot[agent.OptionIDEffort], "the snapshot confirms the selection only")
			effort := optionids.GroupByID(rig.agent.OptionGroups(), agent.OptionIDEffort)
			assert.Equal(t, tc.selected, effort.GetCurrentValue())
			assert.Equal(t, tc.observed, effort.GetObservedValue())
			assert.Zero(t, sink.SettingsRefreshCount(), "the startup handoff reads the snapshot; startup publishes nothing")
			rig.agent.Mu.Lock()
			defer rig.agent.Mu.Unlock()
			assert.Equal(t, tc.selected, rig.agent.thinkingLevel)
			assert.Equal(t, tc.runs, rig.agent.effectiveThinkingLevel)
		})
	}
}

// The stored model goes first: set_model takes the level of the Pi settings, so Auto follows it.
func TestPi_ApplyLaunchSettings_StatesAutoAfterTheModel(t *testing.T) {
	t.Parallel()

	rig, _, peer := newPiThinkingRigWithPeer(t, ThinkingHigh, ThinkingLow, noClamp)

	rig.agent.applyLaunchSettings("gpt-5.5", agent.EffortAuto, rig.agent.APITimeout())

	assert.Equal(t, []string{CommandSetModel, CommandGetState, CommandSetThinkingLevel, CommandGetState}, piRequestTypes(rig.requests()))
	assert.Equal(t, DefaultThinkingLevel, peer.runningLevel())
	snapshot := rig.agent.SettingsSnapshot().ConfirmedOptions()
	assert.Equal(t, "gpt-5.5", snapshot[agent.OptionIDModel])
	assert.Equal(t, agent.EffortAuto, snapshot[agent.OptionIDEffort])
}

func TestRestartFileIdentity(t *testing.T) {
	t.Parallel()
	provider := piProvider{}
	id, file, err := provider.ResumeFileIdentity("token")
	require.NoError(t, err)
	require.False(t, file)
	require.Empty(t, id)
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	for _, bad := range []string{path, dir} {
		id, file, err = provider.ResumeFileIdentity(bad)
		assert.Error(t, err)
		assert.True(t, file)
		assert.Empty(t, id)
	}
	for _, entry := range []struct{ contents, want string }{
		{"", ""}, {"{", ""}, {`{"type":"title"}`, ""}, {`{"type":"session","id":" "}`, ""},
		{`{"type":"session","version":2,"id":"a"}`, "a"},
		{`{"type":"session","version":2,"id":" a "}`, " a "},
		{`{"type":"session","version":3,"id":"b"}`, "b"},
		{`{"type":"title"}
{"type":"session","version":2,"id":"c"}`, ""},
	} {
		require.NoError(t, os.WriteFile(path, []byte(entry.contents), 0600))
		id, file, err = provider.ResumeFileIdentity(path)
		require.True(t, file)
		assert.Equal(t, entry.want, id)
		assert.Equal(t, entry.want == "", err != nil)
	}
	for _, id := range []string{"c", "other", ""} {
		require.NoError(t, os.WriteFile(path, []byte(`{"type":"session","id":"c"}`), 0600))
		var proof *agent.ResumeOutput
		proof = agent.NewResumeOutput("/old.jsonl", "c", func(agent.ResumeProof) error { return proof.CommitIfPending(func() error { return nil }) }, nil)
		a := &Agent{resumeOutput: proof, sessionID: id, sessionFile: path}
		err := a.verifyResumeFile()
		if id == "other" {
			require.Error(t, err)
			assert.False(t, proof.OutputAdmitted())
		} else {
			require.NoError(t, err)
			assert.Equal(t, "c", a.sessionID)
		}
	}

}

func TestRestartFileIdentityBlocksEarlyDialog(t *testing.T) {
	t.Parallel()
	proof := agent.NewResumeOutput("handle", "session", nil, nil)
	a := &Agent{resumeOutput: proof, resumeFrames: providerkit.NewResumeFrames(proof)}
	line := providerkit.ParseLine([]byte(`{"type":"extension_ui_request","id":"dialog","method":"confirm"}`))
	handlePiOutput(a, line)
	_, _, err := proof.Decision()
	require.ErrorIs(t, err, agent.ErrResumeUnverified)
}
