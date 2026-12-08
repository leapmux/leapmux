package pi

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
)

// applyLaunchSettings runs after the first get_state, which filled both levels with the level
// that the new session runs. The peer's session runs `running`: a resumed session restores its
// last level, and a new one takes the level of the Pi settings.
func TestPi_ApplyLaunchSettings(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		running string
		stored  string
		refuse  bool
		// sent lists the levels that set_thinking_level carries.
		sent []string
		// selected is the selection after startup, and runs the level that Pi runs then.
		selected, runs string
	}{
		{name: "a new agent states no level", running: ThinkingLow, sent: nil, selected: ThinkingLow, runs: ThinkingLow},
		{name: "a stored Auto sends Pi's built-in default", running: ThinkingLow, stored: agent.EffortAuto, sent: []string{DefaultThinkingLevel}, selected: agent.EffortAuto, runs: DefaultThinkingLevel},
		{name: "a stored Auto is sent although Pi runs its level", running: DefaultThinkingLevel, stored: agent.EffortAuto, sent: []string{DefaultThinkingLevel}, selected: agent.EffortAuto, runs: DefaultThinkingLevel},
		{name: "a refused Auto leaves the level that Pi runs", running: ThinkingLow, stored: agent.EffortAuto, refuse: true, sent: []string{DefaultThinkingLevel}, selected: ThinkingLow, runs: ThinkingLow},
		{name: "a stored level is sent", running: ThinkingLow, stored: ThinkingHigh, sent: []string{ThinkingHigh}, selected: ThinkingHigh, runs: ThinkingHigh},
		{name: "a stored level that Pi runs needs no command", running: ThinkingHigh, stored: ThinkingHigh, sent: nil, selected: ThinkingHigh, runs: ThinkingHigh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig, _, peer := newPiThinkingRigWithPeer(t, tc.running, "", noClamp)
			peer.refuseLevel = tc.refuse

			rig.agent.applyLaunchSettings("", tc.stored, rig.agent.APITimeout())

			assert.Equal(t, tc.sent, thinkingLevelCommands(rig.requests()))
			assert.Equal(t, tc.runs, peer.runningLevel())
			assert.Equal(t, tc.selected, rig.agent.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDEffort])
			rig.agent.Mu.Lock()
			defer rig.agent.Mu.Unlock()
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
