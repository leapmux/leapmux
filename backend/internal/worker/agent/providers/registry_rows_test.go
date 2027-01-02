package providers

import (
	"fmt"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/worker/agent"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/codex"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/devin"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/pi"
	"github.com/stretchr/testify/assert"
)

// TestKnownOptionIDs locks the per-provider option-id allowlist that
// UpdateAgentSettings validates an incoming options map against. Each provider
// must expose exactly its real axes: the universal model, its secondary
// permission-mode/primary-agent axis, the well-known effort axis ONLY where it
// has one, and every provider-private extra (Codex's permission_profile/...,
// Pi's pi_provider, the ACP server config options). A drift here either strips a
// legitimate setting (under-listing) or re-admits a phantom (over-listing).
func TestKnownOptionIDs(t *testing.T) {
	t.Parallel()

	registry := Registry()

	has := func(provider leapmuxv1.AgentProvider, id string) bool {
		return registry.KnownOptionIDs(provider)[id]
	}

	// model is universal, so the list comes from the GENERATED provider table rather
	// than being retyped here. A hand-written list drifts silently: it keeps passing
	// while a provider added after it goes unchecked.
	for _, p := range agentlabels.AllProviders() {
		assert.Truef(t, has(p, agent.OptionIDModel), "%s must allow model", p)
	}

	claude := leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	assert.True(t, has(claude, agent.OptionIDEffort))
	assert.True(t, has(claude, agent.OptionIDPermissionMode))
	assert.False(t, has(claude, agent.OptionIDPrimaryAgent), "claude has no primary-agent axis")
	assert.False(t, has(claude, "allow_all"), "claude has no foreign allow_all axis")

	codex := leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	for _, id := range []string{agent.OptionIDModel, agent.OptionIDEffort, agent.OptionIDPermissionMode,
		contracts.CodexOptionPermissionProfile, contracts.CodexOptionCollaborationMode, contracts.CodexOptionServiceTier} {
		assert.Truef(t, has(codex, id), "codex must allow %q", id)
	}
	for _, id := range []string{"sandbox_policy", "network_access"} {
		assert.Falsef(t, has(codex, id), "codex replaced the legacy %q axis with the permission profile", id)
	}
	assert.False(t, has(codex, agent.OptionIDPrimaryAgent), "codex has no primary-agent axis")

	// Copilot drives its reasoning axis through the well-known "effort" id
	// (`session.model.setReasoningEffort`), and carries its session mode on a second
	// axis beside the permission mode.
	copilot := leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT
	assert.True(t, has(copilot, agent.OptionIDPermissionMode))
	assert.True(t, has(copilot, agent.OptionIDEffort))
	assert.True(t, has(copilot, contracts.CopilotOptionSessionMode))

	p := leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE
	assert.True(t, has(p, agent.OptionIDEffort))
	assert.True(t, has(p, agent.OptionIDPrimaryAgent))
	assert.False(t, has(p, agent.OptionIDPermissionMode))

	piProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_PI
	assert.True(t, has(piProvider, agent.OptionIDEffort))
	assert.True(t, has(piProvider, pi.OptionProvider))
	assert.False(t, has(piProvider, agent.OptionIDPermissionMode), "pi has no permission-mode axis")

	// ZCode surfaces thought level under the well-known effort id, and its session
	// mode under LeapMux's permission-mode axis (plan | build | edit | yolo).
	zcode := leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE
	assert.True(t, has(zcode, agent.OptionIDEffort))
	assert.True(t, has(zcode, agent.OptionIDPermissionMode))
	assert.False(t, has(zcode, agent.OptionIDPrimaryAgent), "zcode has no primary-agent axis")

	grokProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	assert.True(t, has(grokProvider, agent.OptionIDPermissionMode))
	assert.True(t, has(grokProvider, contracts.GrokConfigReasoningEffort))
	assert.True(t, has(grokProvider, contracts.GrokOptionApprovalMode))
	assert.False(t, has(grokProvider, agent.OptionIDEffort), "grok uses reasoning_effort, not the well-known effort")

	// Oh My Pi surfaces its thinking level under the well-known effort id, and its
	// tool approval mode under LeapMux's permission-mode axis.
	ohMyPi := leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI
	assert.True(t, has(ohMyPi, agent.OptionIDEffort))
	assert.True(t, has(ohMyPi, agent.OptionIDPermissionMode))
	assert.False(t, has(ohMyPi, agent.OptionIDPrimaryAgent), "oh my pi has no primary-agent axis")

	// Devin carries its session modes on the permission-mode axis and reports its
	// effort and its speed as config options, for a model that has them. Its script
	// tool is a launch option of LeapMux's own.
	devinProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	assert.True(t, has(devinProvider, agent.OptionIDPermissionMode))
	assert.True(t, has(devinProvider, contracts.DevinConfigThoughtLevel))
	assert.True(t, has(devinProvider, "speed"))
	assert.True(t, has(devinProvider, devin.OptionScriptedTools))
	assert.False(t, has(devinProvider, agent.OptionIDEffort), "devin uses thought_level, not the well-known effort")
	// An unknown provider yields just {model}.
	unknown := registry.KnownOptionIDs(leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED)
	assert.Equal(t, map[string]bool{agent.OptionIDModel: true}, unknown)
}

// Both halves of every provider's PermissionDefaults, asserted side by side. They live in
// one struct so a reader sees them together; pinning them in one test is the same idea,
// and it is what shows that Claude ASKS for one mode and FALLS BACK to another.
func TestPermissionDefaults(t *testing.T) {
	t.Parallel()

	registry := Registry()

	cases := []struct {
		provider     leapmuxv1.AgentProvider
		wantNew      map[string]string
		wantFallback string
	}{
		{
			// Claude asks for Auto and falls back to Default: a CLI that cannot enter Auto
			// must still start.
			provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			wantNew:      map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModeAuto},
			wantFallback: contracts.ClaudeModeDefault,
		},
		{
			// A new Copilot session asks for Assisted, and a session with no stored mode
			// runs Manual -- the mode the runtime itself starts in.
			provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT,
			wantNew:      map[string]string{agent.OptionIDPermissionMode: contracts.CopilotPermissionModeAssisted},
			wantFallback: contracts.CopilotPermissionModeManual,
		},
		// A provider whose starting policy already asks before acting declares no safe
		// default, and only a fallback.
		{provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, wantFallback: codex.DefaultPermissionMode},
		{provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, wantFallback: contracts.ZCodeDefaultMode},
		// Oh My Pi falls back to Write, which asks before a command runs. omp's own
		// default is Yolo, the mode the bypass preset selects.
		{provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI, wantFallback: contracts.OhMyPiApprovalModeWrite},
		// Grok Build's session mode decides what the agent may do, not whether it
		// asks: its approval mode does that, and its safe default lives beside it.
		{
			provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
			wantNew:      map[string]string{agent.OptionIDPermissionMode: contracts.GrokModeDefault},
			wantFallback: contracts.GrokModeDefault,
		},
		// Devin asks before each command in its Code mode, in a new session and in one
		// that stored no mode. Bypass Permissions is what its bypass preset selects.
		{
			provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN,
			wantNew:      map[string]string{agent.OptionIDPermissionMode: contracts.DevinModeAcceptEdits},
			wantFallback: contracts.DevinModeAcceptEdits,
		},
		// A provider with no permission-mode axis at all declares neither half, and the
		// option is left unset rather than stamped with a value it cannot accept.
		{provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_PI},
		{provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE},
	}
	for _, tc := range cases {
		t.Run(tc.provider.String(), func(t *testing.T) {
			if tc.wantNew == nil {
				assert.Empty(t, registry.NewAgentOptionDefaults(tc.provider))
			} else {
				assert.Equal(t, tc.wantNew, registry.NewAgentOptionDefaults(tc.provider))
			}
			assert.Equal(t, tc.wantFallback, registry.FallbackPermissionMode(tc.provider))
		})
	}
}

func TestPermissionModeOrDefault(t *testing.T) {
	t.Parallel()

	registry := Registry()

	cases := []struct {
		name     string
		provider leapmuxv1.AgentProvider
		mode     string
		want     string
	}{
		{"claude empty", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "", contracts.ClaudeModeDefault},
		{"claude default", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, contracts.ClaudeModeDefault, contracts.ClaudeModeDefault},
		{"codex empty", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, "", codex.DefaultPermissionMode},
		{"codex legacy db default", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, contracts.ClaudeModeDefault, codex.DefaultPermissionMode},
		{"codex explicit", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, codex.ModeNever, codex.ModeNever},
		{"codex approve for me", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, codex.ModeApproveForMe, codex.ModeApproveForMe},
		{"copilot legacy db default", leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT, contracts.ClaudeModeDefault, contracts.CopilotPermissionModeManual},
		{"opencode no top-level default", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, "", ""},
		{"zcode empty", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, "", contracts.ZCodeDefaultMode},
		{"zcode explicit", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, contracts.ZCodeModePlan, contracts.ZCodeModePlan},
		{"grok empty", leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD, "", contracts.GrokModeDefault},
		{"grok explicit plan", leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD, contracts.GrokModePlan, contracts.GrokModePlan},
		{"oh my pi empty", leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI, "", contracts.OhMyPiApprovalModeWrite},
		{"oh my pi explicit", leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI, contracts.OhMyPiApprovalModeAlwaysAsk, contracts.OhMyPiApprovalModeAlwaysAsk},
		{"devin empty", leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN, "", contracts.DevinModeAcceptEdits},
		{"devin legacy db default", leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN, contracts.ClaudeModeDefault, contracts.DevinModeAcceptEdits},
		{"devin explicit plan", leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN, contracts.DevinModePlan, contracts.DevinModePlan},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, registry.PermissionModeOrDefault(tc.provider, tc.mode))
		})
	}
}

// The text at the switch of the shared memory lists the programs of one list, and the import shows
// the ones of another list. Both come from the contract, so the registrations must agree with it.
func TestOwnMemory_TheListsOfTheContract(t *testing.T) {
	t.Parallel()
	var startWithout, haveNotes []leapmuxv1.AgentProvider
	for _, registration := range Registrations() {
		if registration.OwnMemory.StartsWithout {
			startWithout = append(startWithout, registration.Provider)
		}
		if registration.OwnMemory.Notes != nil {
			haveNotes = append(haveNotes, registration.Provider)
		}
	}
	assert.ElementsMatch(t, contracts.MemoryOwnMemoryPrograms, startWithout)
	assert.ElementsMatch(t, contracts.MemoryImportPrograms, haveNotes)
}

func TestRegisteredSideQuestionOptions(t *testing.T) {
	t.Parallel()

	registry := Registry()
	source := map[string]string{
		agent.OptionIDModel:                       "model-id",
		agent.OptionIDEffort:                      "high",
		agent.OptionIDPermissionMode:              "bypass",
		agent.OptionIDPrimaryAgent:                "custom",
		contracts.CodexOptionPermissionProfile:    "danger-full-access",
		contracts.CodexOptionCollaborationMode:    "plan",
		contracts.CodexOptionServiceTier:          "fast",
		contracts.DevinConfigThoughtLevel:         "max",
		contracts.GrokOptionApprovalMode:          contracts.GrokApprovalModeAlwaysApprove,
		contracts.GrokConfigReasoningEffort:       "high",
		contracts.OhMyPiOptionMode:                contracts.OhMyPiModePlan,
		contracts.OpenCodeNativeOptionPermissions: contracts.OpenCodeNativePermissionModeAutoApprove,
		contracts.CopilotOptionSessionMode:        contracts.CopilotModeAutopilot,
		contracts.CopilotOptionFleet:              "true",
		contracts.MuseOptionIDWorkspaceTrust:      contracts.MuseWorkspaceTrustAgent,
		contracts.AntigravityOptionSwarmMode:      "true",
	}
	wantByProvider := map[leapmuxv1.AgentProvider]map[string]string{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE: {
			agent.OptionIDModel:  "model-id",
			agent.OptionIDEffort: "high",
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX: {
			agent.OptionIDModel:                    "model-id",
			agent.OptionIDEffort:                   "high",
			contracts.CodexOptionServiceTier:       "fast",
			agent.OptionIDPermissionMode:           "never",
			contracts.CodexOptionPermissionProfile: ":read-only",
			contracts.CodexOptionCollaborationMode: "default",
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI: {
			agent.OptionIDModel:          "model-id",
			agent.OptionIDEffort:         "high",
			agent.OptionIDPermissionMode: contracts.OhMyPiApprovalModeAlwaysAsk,
			contracts.OhMyPiOptionMode:   contracts.OhMyPiModeDefault,
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE: {
			agent.OptionIDModel:                       "model-id",
			agent.OptionIDEffort:                      "high",
			contracts.OpenCodeNativeOptionPermissions: contracts.OpenCodeNativePermissionModeAskBeforeChanges,
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_PI: {
			agent.OptionIDModel:  "model-id",
			agent.OptionIDEffort: "high",
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT: {
			agent.OptionIDModel:                "model-id",
			agent.OptionIDEffort:               "high",
			agent.OptionIDPermissionMode:       contracts.CopilotPermissionModeManual,
			contracts.CopilotOptionSessionMode: contracts.CopilotModeInteractive,
			contracts.CopilotOptionFleet:       "false",
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN: {
			agent.OptionIDModel:               "model-id",
			contracts.DevinConfigThoughtLevel: "max",
			agent.OptionIDPermissionMode:      "ask",
			"scriptedTools":                   "false",
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD: {
			agent.OptionIDModel:                 "model-id",
			contracts.GrokConfigReasoningEffort: "high",
			agent.OptionIDPermissionMode:        contracts.GrokModeAsk,
			contracts.GrokOptionApprovalMode:    contracts.GrokApprovalModeAsk,
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE: {
			agent.OptionIDModel:          "model-id",
			agent.OptionIDEffort:         "high",
			agent.OptionIDPermissionMode: contracts.CommandCodePermissionModePlan,
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS: {
			agent.OptionIDModel:                        "model-id",
			agent.OptionIDEffort:                       "high",
			agent.OptionIDPermissionMode:               contracts.DeepseekHarnessModeAct,
			contracts.DeepseekHarnessOptionPermissions: contracts.DeepseekHarnessPermissionPresetReadOnly,
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER: {
			agent.OptionIDModel:          "model-id",
			agent.OptionIDEffort:         "high",
			agent.OptionIDPermissionMode: contracts.QoderModeDontAsk,
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE: {
			agent.OptionIDModel:          "model-id",
			agent.OptionIDEffort:         "high",
			agent.OptionIDPermissionMode: contracts.ZCodeModePlan,
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE: {
			agent.OptionIDModel:                  "model-id",
			agent.OptionIDEffort:                 "high",
			agent.OptionIDPermissionMode:         contracts.MuseApprovalModeDenyUnmatched,
			contracts.MuseOptionIDWorkspaceTrust: contracts.MuseWorkspaceTrustNative,
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI: {
			agent.OptionIDModel:                  "model-id",
			agent.OptionIDEffort:                 "high",
			agent.OptionIDPermissionMode:         contracts.AntigravityModePlan,
			contracts.AntigravityOptionSwarmMode: "false",
		},
	}

	providers := registry.Providers()
	assert.Len(t, providers, 15)
	for _, provider := range providers {
		t.Run(provider.String(), func(t *testing.T) {
			options := registry.SideQuestionOptions(provider, source)
			want, supported := wantByProvider[provider]
			if !supported {
				assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, provider)
				assert.False(t, registry.SupportsSideQuestion(provider))
				assert.Nil(t, options)
				return
			}
			assert.True(t, registry.SupportsSideQuestion(provider))
			assert.Equal(t, want, options)
			// The effort of a side chat reaches the helper only under an option that the read-only launch keeps.
			effortID := registry.EffortOptionID(provider)
			assert.Equal(t, "low", registry.SideQuestionOptions(provider, map[string]string{effortID: "low"})[effortID], "effort option %q", effortID)
			options[agent.OptionIDModel] = "different-model"
			assert.Equal(t, "model-id", source[agent.OptionIDModel])
			assert.NotContains(t, registry.SideQuestionOptions(provider, nil), agent.OptionIDModel)
		})
	}
	assert.False(t, registry.SupportsSideQuestion(leapmuxv1.AgentProvider(99)))
	assert.Nil(t, registry.SideQuestionOptions(leapmuxv1.AgentProvider(99), source))
}

// A side chat shows the text of a failed turn end as the cause of the failure. The app reads the same field for the
// divider of the turn (extractors/resultDivider.ts of each provider).
func TestTurnEndTextReadsTheErrorOfAFailedTurn(t *testing.T) {
	t.Parallel()
	registry := Registry()
	const object, list, text = `{"message":"boom"}`, `["boom"]`, `"boom"`
	for _, tc := range []struct {
		name     string
		provider leapmuxv1.AgentProvider
		// frame holds cause in the place of %s.
		frame, cause string
	}{
		{"Claude Code", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":%s}`, list},
		{"Qoder", leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER, `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":%s}`, list},
		{"Codex", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, `{"threadId":"thread","turn":{"id":"turn","status":"failed","error":%s}}`, object},
		{"Command Code", leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE, `{"method":"turn/completed","params":{"turnId":"turn","stopReason":"run_error","error":%s}}`, object},
		{"DeepSeek Harness", leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS, `{"type":"turn/end","seq":2,"data":{"turn":1,"reason":{"kind":"error","error":%s}}}`, object},
		{"Muse", leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE, `{"method":"turn/completed","params":{"turnId":"turn","terminal":"failed","error":%s}}`, object},
		{"Oh My Pi", leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI, `{"type":"agent_end","messages":[{"role":"assistant","stopReason":"error","errorMessage":%s},{"role":"toolResult"}]}`, text},
		{"Pi", leapmuxv1.AgentProvider_AGENT_PROVIDER_PI, `{"type":"agent_end","messages":[{"role":"assistant","stopReason":"error","errorMessage":%s},{"role":"toolResult"}]}`, text},
		{"ZCode", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, `{"type":"turn.failed","turnId":"turn","payload":{"error":%s}}`, object},
		{"OpenCode", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, `{"type":"session.execution.failed","data":{"sessionID":"ses_1","error":%s}}`, object},
		// The recovery of the event stream stores the record of the turn in the place of the event.
		{"a recovered turn of OpenCode", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, `{"type":"idle","outcome":"failed","error":%s}`, object},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			read := func(raw string) string {
				return registry.Plugin(tc.provider).TurnEndText(agent.MessageContent{Original: []byte(raw)})
			}
			assert.Equal(t, "boom", read(fmt.Sprintf(tc.frame, tc.cause)))
			assert.Empty(t, read(fmt.Sprintf(tc.frame, "null")))
			for _, other := range []string{"", "null", "[]", `{"type":"other","method":"other","params":{"error":{"message":"boom"}}}`} {
				assert.Empty(t, read(other), other)
			}
		})
	}
	// Muse can give only a reason. A turn that did not fail has one too, and that reason is no answer.
	muse := registry.Plugin(leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE)
	for outcome, want := range map[string]string{"failed": "the model is overloaded", "completed": ""} {
		raw := `{"method":"turn/completed","params":{"terminal":"` + outcome + `","reason":"the model is overloaded"}}`
		assert.Equal(t, want, muse.TurnEndText(agent.MessageContent{Original: []byte(raw)}), outcome)
	}
}
