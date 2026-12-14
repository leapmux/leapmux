package qwen

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var (
	_ agent.StartFunc        = Start
	_ agent.CatalogProbeFunc = ProbeCatalog
)

// ProbeCatalog runs a Qwen Code ACP initialize + session/new handshake to read
// its live model and option groups without applying startup mode mutations.
func ProbeCatalog(ctx context.Context, opts agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
	return acp.ProbeCatalog(ctx, opts, acp.StartSpec[Agent]{
		Registration: Registration(),
		ProviderName: "qwen",
		BaseArgs:     []string{"--acp", "--approval-mode", launchApprovalMode("")},
		PinnedEnv:    []string{qwenNoRelaunchEnv, qwenDisableCronEnv, qwenSkipUpdateCheckEnv},
		NewAgent:     func() *Agent { return &Agent{} },
		Base:         func(a *Agent) *acp.Base { return &a.Base },
		Configure: func(a *Agent, _ agent.ProviderServices) acp.Hooks {
			return acp.Hooks{
				ModeChannel:       acp.ModeChannelPermissionMode,
				EffortConfigID:    contracts.QwenConfigReasoningEffort,
				EffortAutoValue:   qwenEffortDefault,
				ModelDecorator:    decorateModel,
				LocalOptionGroups: a.outputStyleGroups,
			}
		},
	}, contracts.QwenModeDefault)
}

// qwenNoRelaunchEnv stops Qwen's CLI from relaunching itself with a larger
// heap. The relaunch adds a process between LeapMux and the agent, and a stop
// that reaches only the outer process would leave the inner one running.
const qwenNoRelaunchEnv = "QWEN_CODE_NO_RELAUNCH=1"

// qwenDisableCronEnv turns off Qwen's scheduled prompts: the `cron_*` tools,
// `loop_wakeup`, and the `/loop` skill that uses them. Qwen's own ACP bridge
// for chat channels sets it for the same reason.
//
// Qwen runs a scheduled prompt as a turn of its own, and states no start and no
// end for it: `#executeCronPromptInner` in Session.ts sends neither
// `_qwencode/start_turn` nor `_qwencode/end_turn`, and only an echo of the
// prompt marks it. So LeapMux would show the agent idle while the turn runs,
// and would send the next queued message as a session/prompt, which aborts the
// scheduled turn and empties Qwen's whole queue of them. Qwen's active-work
// report is no bracket either: it merges a scheduled turn with a goal round
// into one hold, reports on its own cadence, and is ordered with no update.
const qwenDisableCronEnv = "QWEN_CODE_DISABLE_CRON=1"

// qwenSkipUpdateCheckEnv turns off the check of Qwen for a newer release, and
// the install that follows the check. Qwen starts both from its interactive UI,
// three seconds after the first paint. Qwen never starts them from `--acp`. The
// variable reaches a `qwen` that the shell tool of the agent starts
// (QWEN_CODE_CLI). Qwen reads only the exact value `true`. The name ends in
// `_ONCE` because the relaunch step of Qwen gives the same variable that
// spelling. The variable stops no `/update` command that a user types.
const qwenSkipUpdateCheckEnv = "QWEN_CODE_SKIP_UPDATE_CHECK_ONCE=true"

// Start starts a Qwen Code ACP agent process and performs the handshake.
//
// The launch flag states the approval mode, because Qwen's own default is
// `auto`: a classifier model would approve tool calls before the handshake
// set the mode that LeapMux shows. The launch also states the output style:
// Qwen reads `--output-style` only at start, and no request of a running
// session can change it (a probe of 0.26.0 found `session/set_config_option`
// handling mode, model and reasoning_effort alone), so a change restarts the
// agent.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	args := append([]string{"--acp", "--approval-mode", launchApprovalMode(opts.PermissionMode())}, qwenOutputStyleArgs(opts.Get(OptionOutputStyle))...)
	// Qwen rejects tools.executionSandbox with ACP itself. Keep that failure visible.
	dirArgs, err := agent.IncludeDirectoryArgs("qwen", opts.AdditionalDirs)
	if err != nil {
		return nil, err
	}
	args = append(args, dirArgs...)
	return acp.Start(ctx, opts, sink, acp.StartSpec[Agent]{
		AdditionalDirsInArgs: true,
		Registration:         Registration(),
		ProviderName:         "qwen",
		BaseArgs:             args,
		PinnedEnv:            []string{qwenNoRelaunchEnv, qwenDisableCronEnv, qwenSkipUpdateCheckEnv},
		SessionConfig:        acp.SessionConfig{NewMethod: acp.MethodSessionNew, ResumeMethod: acp.MethodSessionResume},
		NewAgent:             func() *Agent { return &Agent{} },
		Base:                 func(a *Agent) *acp.Base { return &a.Base },
		Configure: func(a *Agent, _ agent.ProviderServices) acp.Hooks {
			return a.configure(quartz.NewReal())
		},
		AfterHandshake: func(a *Agent, handshake *acp.SessionResult, opts agent.Options) error {
			a.stateMu.Lock()
			a.outputStyle = opts.Get(OptionOutputStyle)
			a.stateMu.Unlock()
			return a.ApplyPermissionModeStartup(handshake, opts, contracts.QwenModeDefault, opts.Model())
		},
	})
}

// qwenOutputStyleArgs returns the `--output-style` pair of one launch. Auto
// and an absent value send no flag, so the style of Qwen's own settings
// applies.
func qwenOutputStyleArgs(style string) []string {
	if strings.TrimSpace(style) == "" || style == qwenOutputStyleAuto {
		return nil
	}
	return []string{"--output-style", style}
}

// configure returns the hooks of one agent, with the clock that paces its
// readers of background transcripts.
func (a *Agent) configure(clock quartz.Clock) acp.Hooks {
	a.stateMu.Lock()
	a.clock = clock
	a.stateMu.Unlock()
	return acp.Hooks{
		WithBypassPermission:   a.BypassPresetHook(Registration().PermissionPresets),
		PermissionAllowsBypass: permissionAllowsBypass,
		ModeChannel:            acp.ModeChannelPermissionMode,
		EffortConfigID:         contracts.QwenConfigReasoningEffort,
		EffortAutoValue:        qwenEffortDefault,
		ModelDecorator:         decorateModel,
		ExtraMethod:            a.handleExtraMethod,
		// Qwen streams a foreground subagent in the parent session, tagged with
		// the tool call that spawned it.
		ChildUpdateRoute: func(updateType string, metadata map[string]json.RawMessage) string {
			return qwenAgentRowKey(a.CurrentSessionID(), childUpdateRoute(updateType, metadata))
		},
		SessionMetadataHandler:     a.handleSessionMetadata,
		UpdateMessageID:            a.chunkMessageID,
		SubagentFromToolCall:       a.subagentFromToolCall,
		SubagentFromToolCallUpdate: a.subagentFromToolCallUpdate,
		ControlRequestObserver:     a.observeControlRequest,
		LocalOptionGroups:          a.outputStyleGroups,
		// Qwen pulls steered input between two tool batches; no handshake
		// advertises that.
		SteersByOwnRoute:   true,
		FollowUpPrompt:     a.followUpPrompt,
		PromptEnded:        a.handlePromptEnded,
		TurnEndCompletion:  qwenTurnEndCompletion,
		PromptPrepared:     a.preparePrompt,
		PreparePrompt:      a.prepareAudioPrompt,
		ClearProviderState: a.clearProviderState,
		// Qwen advertises no session/close, so the provider stops the background
		// work of a session that a context clear replaced itself.
		RetireSession: a.retireSession,
	}
}

// clearProviderState drops what the outgoing session keys, when a context
// clear replaces the session. The readers of its background transcripts stop,
// and input queued for its turn goes with the turn.
func (a *Agent) clearProviderState() {
	a.stopAllBackgroundTranscripts()
	a.resetRequestRetries()
	a.clearPromptSuggestion()
	providerkit.EndCompaction(a.Sink())
	a.stateMu.Lock()
	undrained := a.steer.takeTracked()
	a.children = childState{}
	a.tools = toolInputs{}
	a.steer = steerQueue{}
	a.compressPending = nil
	a.stateMu.Unlock()
	a.resolveQwenTrackedSteers(undrained, agent.SteerOutcomeUncertain)
}

// Stop stops file readers, stops the process, then joins workflow readers.
func (a *Agent) Stop() {
	a.signalWorkflowStop()
	a.stopAllBackgroundTails()
	a.Base.Stop()
	a.stopAllWorkflowPollers()
}

// Wait waits for the process, and stops the readers of background transcripts
// once it exited, because no later record can reach an agent that ended.
func (a *Agent) Wait() error {
	err := a.Base.Wait()
	a.stopAllBackgroundTranscripts()
	return err
}
