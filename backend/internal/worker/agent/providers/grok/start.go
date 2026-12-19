package grok

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"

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

// ProbeCatalog runs a Grok Build ACP initialize + session/new handshake to read
// its live model and option groups without requesting interactive folder trust
// or applying startup mode mutations.
func ProbeCatalog(ctx context.Context, opts agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
	return acp.ProbeCatalog(ctx, opts, grokStartSpec(Registration(), func(a *Agent, _ agent.ProviderServices) acp.Hooks {
		a.stateMu.Lock()
		a.approval.current = initialApprovalMode("")
		a.stateMu.Unlock()
		return acp.Hooks{
			ModeChannel:         acp.ModeChannelPermissionMode,
			EffortConfigID:      contracts.GrokConfigReasoningEffort,
			DisableHostTerminal: true,
			InitializeMeta: map[string]any{
				"clientType":       grokClientIdentifier,
				"clientIdentifier": grokClientIdentifier,
			},
			SessionParams:     a.adjustSessionParams,
			ModelDecorator:    decorateModel,
			LocalOptionGroups: a.localOptionGroups,
		}
	}), contracts.GrokModeDefault)
}

// grokStartSpec is the launch that every Grok process shares: the stdio agent
// on its own, with the pinned features, under the hooks of configure.
//
// `--no-leader` keeps the process to itself. Without it, a user config.toml
// that sets `[cli] use_leader = true` attaches this process to a shared leader
// process that other clients also reach. The sessions then share the state of
// that process, and it ignores the flags that this process states.
func grokStartSpec(registration agent.Registration, configure func(*Agent, agent.ProviderServices) acp.Hooks) acp.StartSpec[Agent] {
	return acp.StartSpec[Agent]{
		Registration: registration,
		ProviderName: "grok",
		BaseArgs:     []string{"agent", "--no-leader", "stdio"},
		PinnedEnv:    []string{grokDisableAutoUpdaterEnv, grokActiveAgentMessagesEnv},
		NewAgent:     func() *Agent { return &Agent{} },
		Base:         func(a *Agent) *acp.Base { return &a.Base },
		Configure:    configure,
	}
}

// grokFolderTrustCapability is the client capability that makes Grok ASK
// whether a repository's own configuration may load. Without it Grok keeps
// every repository untrusted and never says so: the repository's instructions,
// MCP servers and hooks silently stay off.
const grokFolderTrustCapability = "x.ai/folderTrust"

// grokDisableAutoUpdaterEnv turns off Grok's background update. `grok agent
// stdio` starts `grok update --trigger=auto_background` when the running
// executable is the managed install ($GROK_HOME/bin/grok, which the install
// script creates), and the update rewrites that install and its symlinks in the
// middle of the session. Any value except an empty one, `0`, `false`, `off` or `no`
// turns it off. `--no-auto-update` cannot replace it: `agent` does not accept the
// flag.
const grokDisableAutoUpdaterEnv = "GROK_DISABLE_AUTOUPDATER=1"

// The child message route and its opaque addresses require this native feature.
// Pin it before initialization so each advertised child send has native support.
const grokActiveAgentMessagesEnv = "GROK_ACTIVE_AGENT_MESSAGES=1"

// Start starts a Grok Build ACP agent process (grokStartSpec) and performs the
// handshake.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	spec := grokStartSpec(Registration(), func(a *Agent, _ agent.ProviderServices) acp.Hooks {
		return a.configure(opts)
	})
	spec.SessionConfig = acp.SessionConfig{NewMethod: acp.MethodSessionNew, ResumeMethod: acp.MethodSessionResume}
	spec.AfterHandshake = func(a *Agent, handshake *acp.SessionResult, opts agent.Options) error {
		return a.ApplyPermissionModeStartup(handshake, opts, contracts.GrokModeDefault, opts.Model())
	}
	return acp.Start(ctx, opts, sink, spec)
}

// configure returns the hooks of one agent. The approval mode must be known
// before session/new, which states it, so configure also records the approval
// mode that the launch asks for.
func (a *Agent) configure(opts agent.Options) acp.Hooks {
	a.stateMu.Lock()
	a.approval.current = initialApprovalMode(opts.Get(contracts.GrokOptionApprovalMode))
	a.stateMu.Unlock()
	bypass := Registration().PermissionPresets[agent.PermissionPresetBypass]
	return acp.Hooks{
		// A dismissed question lets Grok resume its model loop.
		CancelBeforeControlWithdrawal: true,
		// Grok keeps its approval mode outside the ACP options, so the hook compares
		// it with the mode that the Bypass preset selects.
		WithBypassPermission: func(claim func()) {
			a.stateMu.Lock()
			defer a.stateMu.Unlock()
			if agent.PermissionPresetMatches(bypass, func(id string) string {
				if id == contracts.GrokOptionApprovalMode {
					return a.approval.current
				}
				return ""
			}) {
				claim()
			}
		},
		PermissionAllowsBypass: func(*providerkit.ParsedLine) bool { return true },
		ModeChannel:            acp.ModeChannelPermissionMode,
		EffortConfigID:         contracts.GrokConfigReasoningEffort,
		// Grok runs its shell commands itself. Through the host terminal it would
		// lose its own background commands and their completion events.
		DisableHostTerminal: true,
		InitializeMeta: map[string]any{
			"clientType":       grokClientIdentifier,
			"clientIdentifier": grokClientIdentifier,
		},
		ClientCapabilityMeta: map[string]any{
			grokFolderTrustCapability: map[string]any{"interactive": true},
		},
		InitializeResponse:     a.seedAvailableCommands,
		SessionParams:          a.adjustSessionParams,
		ForkSession:            a.forkSession,
		PromptParams:           a.adjustPromptParams,
		ModelDecorator:         decorateModel,
		LocalOptionGroups:      a.localOptionGroups,
		ApplyLocalOption:       a.applyLocalOption,
		ExtraMethod:            a.handleExtraMethod,
		ControlRequestObserver: a.observeControlRequest,
		ControlRequestSpanID: acp.ToolCallIDSpanForMethods(
			contracts.GrokMethodAskUserQuestion,
			contracts.GrokMethodExitPlanMode,
			contracts.GrokMethodMcpElicit,
		),
		ControlOwner: a.grokControlOwner,
		// Folder trust is Grok's one request with no cancel answer, and it asks
		// about the repository rather than the turn. See grokControlCancelAnswer.
		AnswerlessControlsOutliveTurns: true,
		// Grok steers through `_x.ai/interject`, which its initialize response
		// does not advertise.
		SteersByOwnRoute:           true,
		SubagentFromToolCall:       a.subagentFromToolCall,
		SubagentFromToolCallUpdate: a.subagentFromToolCallUpdate,
		// A final tool update ends the call its badge watched.
		ToolOutputComplete: a.completeToolOutput,
		// A stopped turn clears every permission-check badge for the current
		// session; normal and error turns keep badges for open spans alive
		// until those calls finish. Every prompt end forgets a pending retry row.
		PromptEnded: func(err error, stopped bool) acp.PromptEnding {
			if stopped {
				a.clearPermissionChecks(a.CurrentSessionID())
			} else if err != nil {
				a.reportUsageLimit(err)
			}
			a.retryResolution.Reset()
			// Every prompt end clears a live compaction: a native end frame
			// usually arrived first, and a stop or a failure never gets one.
			providerkit.EndCompaction(a.Sink())
			// A trusted repository that waited for the turn loads now.
			a.reopenTrustedSession()
			return acp.PromptEnding{}
		},
		PromptSucceeded:   a.clearUsageLimit,
		TurnEndCompletion: grokTurnEndCompletion,
		// The first genuine model output after a retry resolves its row. The
		// handler claims no update.
		SessionUpdateHandler: a.observeRetryContent,
		// The metadata states the context in use after each model request,
		// and the prompt that produced each update (see
		// readNotificationMetadata).
		SessionNotificationMetadata: a.readNotificationMetadata,
		ClearProviderState:          a.clearProviderState,
		// A trusted repository that waited for the background tasks loads now.
		BackgroundTasksEnded: a.reopenTrustedSession,
	}
}

// clearProviderState drops what the outgoing session's ids key, when a context
// clear replaces the session. The approval mode belongs to the process and
// stays.
func (a *Agent) clearProviderState() {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	a.children.reset()
	a.controls = controlIndex{}
	a.turns = turnState{}
	// The new session reads the trusted configuration as it opens.
	a.trust = trustState{}
}

// Grok implements its own fork request and does not advertise ACP session/fork.
func (*Agent) SupportsNativeFork() bool { return true }

func (a *Agent) forkSession(opts agent.Options) (string, error) {
	params, err := json.Marshal(map[string]string{
		"sourceSessionId": opts.Session.ForkID(),
		"sourceCwd":       cmp.Or(opts.Session.ForkSourceWorkingDir(), opts.WorkingDir),
		"newCwd":          opts.WorkingDir,
	})
	if err != nil {
		return "", err
	}
	raw, err := a.SendRequest("_x.ai/session/fork", params, opts.EffectiveStartupTimeout())
	if err != nil {
		return "", err
	}
	var reply struct {
		ID string `json:"newSessionId"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.ID == "" {
		return "", errors.New("the Grok fork returned no session ID")
	}
	return reply.ID, nil
}
