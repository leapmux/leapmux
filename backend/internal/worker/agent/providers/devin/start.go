package devin

import (
	"context"
	"sync"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

var (
	_ agent.StartFunc        = Start
	_ agent.CatalogProbeFunc = ProbeCatalog
)

// devinBaseArgs start the Agent Client Protocol server of Devin inside the process that LeapMux starts. The
// account can select the other process model, where `devin acp` only relays to a daemon that outlives it. The end of
// the agent would then leave the session and its commands running.
var devinBaseArgs = []string{"acp", "--process-model", "in-process"}

// ProbeCatalog opens a session to read the models and the options of the account.
func ProbeCatalog(ctx context.Context, opts agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
	return acp.ProbeCatalog(ctx, opts, acp.StartSpec[Agent]{
		Registration: Registration(),
		ProviderName: "devin",
		BaseArgs:     devinBaseArgs,
		NewAgent:     func() *Agent { return &Agent{} },
		Base:         func(a *Agent) *acp.Base { return &a.Base },
		Configure: func(a *Agent, _ agent.ProviderServices) acp.Hooks {
			return acp.Hooks{
				ModeChannel:          acp.ModeChannelPermissionMode,
				EffortConfigID:       contracts.DevinConfigThoughtLevel,
				DisableHostTerminal:  true,
				ClientCapabilityMeta: devinClientCapabilities(),
				LocalOptionGroups:    a.localOptionGroups,
			}
		},
	}, contracts.DevinDefaultMode)
}

var devinObservation = envprobe.Request{Variables: []string{"XDG_CACHE_HOME", "XDG_DATA_HOME", "APPDATA"}}

// Start starts one Devin process and opens its session.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	scriptedTools := scriptedToolsRequested(opts.Options)
	return acp.Start(ctx, opts, sink, acp.StartSpec[Agent]{
		Registration:       Registration(),
		ProviderName:       "devin",
		BaseArgs:           devinBaseArgs,
		PinnedEnv:          devinPinnedEnv(scriptedTools),
		ObserveEnvironment: &shellwrap.ObservationRequest{Variables: devinObservation.Variables},
		SessionConfig:      acp.SessionConfig{NewMethod: acp.MethodSessionNew, ResumeMethod: acp.MethodSessionLoad},
		NewAgent:           func() *Agent { return &Agent{} },
		Base:               func(a *Agent) *acp.Base { return &a.Base },
		Configure: func(a *Agent, sink agent.ProviderServices) acp.Hooks {
			a.homeDir = opts.HomeDir
			a.scriptedTools = scriptedTools
			return a.configure(ctx, sink)
		},
		AfterHandshake: (*Agent).finishStartup,
	})
}

// devinMemoryBlock gives the shared memory a block of its own. Devin takes the title of a session
// from the text of the first prompt, and a resource does not count as text.
func devinMemoryBlock(memory string) map[string]any {
	return map[string]any{"type": "resource", "resource": map[string]any{
		"uri": "leapmux:shared-memory", "mimeType": "text/markdown", "text": memory,
	}}
}

// configure returns the hooks of one agent.
func (a *Agent) configure(ctx context.Context, sink agent.ProviderServices) acp.Hooks {
	// The wrapper observes these directories after the login profile runs.
	// Read the observation lazily because Configure precedes process startup.
	a.storeQuery = sync.OnceValue(func() agent.StoredSessionQuery {
		q := agent.StoredSessionQuery{HomeDir: a.homeDir}
		if env, ok := devinObservation.DecodeObservation(a.PreambleMetaValue(envprobe.ObservationKey)); ok {
			q.Getenv = func(key string) string { return env.Values[key] }
		}
		return q
	})
	transcript := newDevinToolTranscript(ctx, sink, storeReader{
		path: func() string { return devinStorePath(a.storeQuery()) }, sessionID: a.CurrentSessionID, exits: &a.exits,
	})
	return acp.Hooks{
		Sink: transcript,
		// A cancel ends each open request itself. An answer that arrives before the cancel would let the model
		// go on and start one more call.
		CancelBeforeControlWithdrawal: true,
		WithBypassPermission:          a.BypassPresetHook(Registration().PermissionPresets),
		PermissionAllowsBypass:        devinPermissionAllowsBypass,
		ModeChannel:                   acp.ModeChannelPermissionMode,
		EffortConfigID:                contracts.DevinConfigThoughtLevel,
		// Devin runs its commands itself. A host terminal would only show them twice.
		DisableHostTerminal: true,
		// The host filesystem replaces the bytes of a file that is not UTF-8, and it creates no parent directory. Without the
		// host, Devin does both itself.
		DisableHostFileSystem:      true,
		ClientCapabilityMeta:       devinClientCapabilities(),
		InitializeResponse:         a.readInitializeResponse,
		CloseSessionMeta:           devinForcedClose(),
		ForkSession:                a.forkSession,
		LocalOptionGroups:          a.localOptionGroups,
		PDFPathPolicy:              devinProvider{}.ValidateAttachment,
		PreparePrompt:              prepareTextAttachments,
		MemoryBlock:                devinMemoryBlock,
		ExtraMethod:                a.handleExtraMethod,
		SessionUpdateHandler:       a.handleSessionUpdate,
		SessionMetadataHandler:     a.handleSessionMetadata,
		UpdateMessageID:            a.updateMessageID,
		ChildUpdateRoute:           a.childUpdateRoute,
		SubagentFromToolCall:       a.subagentFromToolCall,
		SubagentFromToolCallUpdate: a.subagentFromToolCallUpdate,
		ControlRequestObserver:     a.observeControlRequest,
		ControlRequestSpanID:       devinControlRequestSpanID,
		ControlOwner:               a.controlOwner,
		PromptPrepared:             a.handlePromptPrepared,
		PromptEnded:                a.handlePromptEnded,
		AfterWaitCleanup:           a.usageWork.CloseAndWait,
		TurnEndCompletion:          devinTurnEndCompletion,
		// Devin takes a second `session/prompt` as a steer.
		SteersByOwnRoute: true,
		ClearProviderState: func() {
			a.clearProviderState()
			transcript.Reset()
		},
	}
}

// finishStartup applies the settings of the launch and reads what the session does not report.
func (a *Agent) finishStartup(handshake *acp.SessionResult, opts agent.Options) error {
	if err := a.ApplyPermissionModeStartup(handshake, opts, contracts.DevinDefaultMode, opts.Model()); err != nil {
		return err
	}
	if opts.Session.IsResume() {
		a.restoreGoal()
		a.seedUsageWatermark(a.CurrentSessionID())
	}
	a.reportQuota()
	return nil
}
