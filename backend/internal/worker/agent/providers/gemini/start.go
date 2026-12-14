package gemini

import (
	"context"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

var (
	_ agent.StartFunc        = Start
	_ agent.CatalogProbeFunc = ProbeCatalog
)

// ProbeCatalog runs a Gemini CLI ACP initialize + session/new handshake to read
// live models and option groups without spawning tool-transcript observers.
func ProbeCatalog(ctx context.Context, opts agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
	return acp.ProbeCatalog(ctx, opts, acp.StartSpec[Agent]{
		Registration: Registration(),
		ProviderName: "gemini",
		BaseArgs:     []string{"--acp", "--approval-mode", "default"},
		PinnedEnv:    []string{"GEMINI_CLI_NO_RELAUNCH=1"},
		NewAgent:     func() *Agent { return &Agent{} },
		Base:         func(a *Agent) *acp.Base { return &a.Base },
		Configure: func(_ *Agent, _ agent.ProviderServices) acp.Hooks {
			return acp.Hooks{
				ModeChannel: acp.ModeChannelPermissionMode,
			}
		},
	}, contracts.GeminiModeDefault)
}

// Start opens Gemini CLI's native ACP session and recovers omitted tool records.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	args := []string{"--acp", "--approval-mode", "default"}
	if model := opts.Model(); model != "" {
		args = append(args, "--model", model)
	}
	dirArgs, err := agent.IncludeDirectoryArgs("gemini", opts.AdditionalDirs)
	if err != nil {
		return nil, err
	}
	args = append(args, dirArgs...)
	return acp.Start(ctx, opts, sink, acp.StartSpec[Agent]{
		AdditionalDirsInArgs: true,
		Registration:         Registration(),
		ProviderName:         "gemini",
		BaseArgs:             args,
		// Gemini's relauncher adds a process and swallows stop signals.
		// The Worker must own the process that serves ACP.
		PinnedEnv: []string{"GEMINI_CLI_NO_RELAUNCH=1"},
		NewAgent:  func() *Agent { return &Agent{} },
		Base:      func(a *Agent) *acp.Base { return &a.Base },
		Configure: func(a *Agent, services agent.ProviderServices) acp.Hooks {
			return a.configure(ctx, opts, services)
		},
		AfterHandshake: func(a *Agent, result *acp.SessionResult, opts agent.Options) error {
			return a.ApplyPermissionModeStartup(result, opts, contracts.GeminiModeDefault, opts.Model())
		},
	})
}

func (a *Agent) configure(ctx context.Context, opts agent.Options, services agent.ProviderServices) acp.Hooks {
	query := agent.StoredSessionQuery{HomeDir: opts.HomeDir, WorkingDir: opts.WorkingDir}
	var controls *geminiControlServices
	wrapped := agent.DecorateProviderServices(services, func(direct agent.ProviderServices) agent.ProviderServices {
		controls = &geminiControlServices{ProviderServices: direct, query: query, currentSession: a.CurrentSessionID}
		return &geminiOutputServices{
			ProviderServices: controls,
			query:            query,
			currentSession:   a.CurrentSessionID,
			onSession: func(sessionID string) {
				sink := a.Sink()
				if sink == nil {
					sink = services
				}
				a.startChildTranscript(sink, query, sessionID)
			},
		}
	})
	transcript := newGeminiToolTranscript(ctx, wrapped, query, a.observeNativeMode)
	if controls != nil {
		controls.transcript = transcript
	}
	return acp.Hooks{
		WithBypassPermission:   a.BypassPresetHook(Registration().PermissionPresets),
		PermissionAllowsBypass: permissionAllowsBypass,
		// Gemini resumes the model after a cancelled permission answer.
		// Stop the prompt before the answer releases its permission wait.
		CancelBeforeControlWithdrawal: true,
		Sink:                          transcript,
		InitialModel:                  opts.Model(),
		ModelSetter:                   a.setNativeModel,
		ModeChannel:                   acp.ModeChannelPermissionMode,
		ModeSetter:                    a.setNativePermissionMode,
		SessionUpdateHandler:          a.handleSessionUpdate,
		ClearProviderState: func() {
			a.stopChildTranscript(agent.MessageCompletionInterrupted)
			a.resetNativeModes()
			transcript.Reset()
		},
		PromptEnded: func(_ error, stopped bool) acp.PromptEnding {
			if stopped {
				a.finishNativeChildren(agent.MessageCompletionInterrupted)
			} else {
				a.pollNativeChildren()
			}
			return acp.PromptEnding{}
		},
		IdleInterrupt: func() {
			a.finishNativeChildren(agent.MessageCompletionInterrupted)
		},
		BeforeWaitCleanup: func() {
			completion := agent.MessageCompletionError
			if a.IntentionalStopRequested() {
				completion = agent.MessageCompletionInterrupted
			}
			a.stopChildTranscript(completion)
		},
		// Gemini CLI 0.62.0 cannot create a file through the host
		// filesystem. Its ACP filesystem service maps a failed
		// fs/read_text_file to ENOENT only when the rejection is an Error
		// whose message says so, but its ACP SDK rejects with the plain
		// JSON-RPC error object. write_file then takes every missing file
		// for one that exists and cannot be read. Without the capability,
		// Gemini reads and writes the working tree itself.
		DisableHostFileSystem: true,
	}
}
