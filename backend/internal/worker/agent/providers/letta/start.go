package letta

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var _ agent.StartFunc = Start
var _ agent.CatalogProbeFunc = ProbeCatalog

// Start launches `letta server --listen`, waits for the WebSocket ready line,
// and opens the agent's conversation.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	registration := Registration()
	spec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		return nil, err
	}
	return startServer(ctx, opts, sink, spec, registration.ShutdownGrace)
}

// ProbeCatalog launches `letta server --listen`, queries `list_models` with
// `force: true`, and stops immediately without calling `runtime_start` so no
// persistent Letta agent or conversation is created.
func ProbeCatalog(ctx context.Context, opts agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
	registration := Registration()
	spec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		return nil, err
	}
	return probeServerCatalog(ctx, opts, spec, registration.ShutdownGrace)
}

// lettaDisableAutoUpdaterEnv turns off the update that Letta Code starts from its
// startup path: `npm install -g @letta-ai/letta-code`, which replaces the files of
// the running CLI and the operator's global install (letta.js
// isAutoUpdateEnabled; only the exact value `1` counts).
//
// `letta server` handles its subcommand before that path, so the App Server never
// updates. A subagent is a `letta` child that takes the path, and it inherits the
// App Server's environment (composeSubagentChildEnv), so the pin reaches it. The
// shell wrapper states the pin after the user's profile.
const lettaDisableAutoUpdaterEnv = "DISABLE_AUTOUPDATER=1"

// startServer runs the App Server and completes the protocol_v2 handshake.
func startServer(ctx context.Context, opts agent.Options, sink agent.ProviderServices, spec shellwrap.Spec, shutdownGrace time.Duration) (agent.Agent, error) {
	a, cleanup, err := connectServer(ctx, opts, sink, spec, shutdownGrace)
	if err != nil {
		return nil, err
	}
	if err := a.openConversation(opts); err != nil {
		cleanup()
		return nil, a.FormatStartupError("session setup", err)
	}
	return a, nil
}

func probeServerCatalog(ctx context.Context, opts agent.Options, spec shellwrap.Spec, shutdownGrace time.Duration) ([]*leapmuxv1.AvailableOptionGroup, error) {
	a, cleanup, err := connectServer(ctx, opts, agent.NewProbeProviderServices(), spec, shutdownGrace)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if err := a.loadModelCatalogForce(opts.EffectiveStartupTimeout(), true); err != nil {
		return nil, a.FormatStartupError("model catalog", err)
	}
	return a.OptionGroups(), nil
}

// connectServer launches `letta server --listen`, waits for its WebSocket URL,
// and dials the protocol_v2 socket without creating an agent or conversation.
func connectServer(ctx context.Context, opts agent.Options, sink agent.ProviderServices, spec shellwrap.Spec, shutdownGrace time.Duration) (*Agent, func(), error) {
	ctx, cancel := context.WithCancel(ctx)
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell:      opts.Shell,
		LoginShell: opts.LoginShell,
		Launch:     spec,
		BaseArgs:   lettaServerArgs,
		SetEnv:     []string{lettaDisableAutoUpdaterEnv},
		WorkingDir: opts.WorkingDir,
	})
	if err != nil {
		cancel()
		return nil, nil, err
	}
	cmd := prepared.Cmd

	cmd.Env = providerkit.FinalizeAgentEnv(cmd.Environ(), opts)
	taskLogRoot, taskLogDirect := lettaTaskLogRoot(cmd.Env)
	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	stdout, stderrPipe := pipes.Stdout(), pipes.Stderr()

	a := &Agent{
		Process:       providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "letta", ShutdownGrace: shutdownGrace}, pipes, ctx, cancel),
		sink:          agent.NewModelProgressResetSink(sink),
		workingDir:    opts.WorkingDir,
		taskLogRoot:   taskLogRoot,
		taskLogDirect: taskLogDirect,
		cancelRuntime: cancel,
	}
	if err := a.StartCmd(); err != nil {
		cancel()
		return nil, nil, err
	}
	a.DrainStderr(stderrPipe)

	ready := newLettaReadyReader()
	go a.ReadLines(a.NewOutputScanner(stdout), func(line []byte) {
		if ready.observe(line) {
			return
		}
		a.handleFrame(line)
	})

	cleanup := func() {
		a.Stop()
		_ = a.Wait()
	}
	timeout := opts.EffectiveStartupTimeout()
	url, err := ready.waiter.Wait(ctx, a.Clock(), a.ProcessDone(), timeout)
	if err != nil {
		cleanup()
		if err == providerkit.ErrServerExited {
			return nil, nil, a.FormatStartupError("server start", fmt.Errorf("%w; the program named `letta` must be Letta Code 0.33 or later", err))
		}
		return nil, nil, a.FormatStartupError("server start", err)
	}
	a.wsURL = url

	conn, err := dial(ctx, url)
	if err != nil {
		cleanup()
		return nil, nil, a.FormatStartupError("websocket connect", err)
	}
	a.ws = conn
	go a.readLoop(ctx, conn)
	return a, cleanup, nil
}

// lettaReadyReader observes the WebSocket ready line.
type lettaReadyReader struct {
	waiter *providerkit.ListenWaiter
}

// newLettaReadyReader builds the ready-line reader.
func newLettaReadyReader() *lettaReadyReader {
	return &lettaReadyReader{
		waiter: providerkit.NewListenWaiter(lettaWebSocketLine),
	}
}

// observe feeds one stdout line to the waiter.
func (r *lettaReadyReader) observe(line []byte) bool {
	return r.waiter.Observe(line)
}

// openConversation waits for the runtime identity and model catalog before
// the worker sends user input or reads settings.
//
// The wait is load-bearing. An `input` frame sent before the identity exists
// carries an empty runtime scope, and the App Server drops that input without
// an error: no `input_accepted`, no `loop_error`, nothing. Start must not
// return an agent before then, because the worker dispatches queued user input
// the moment it does -- 98ms in the E2E, 365ms before the response arrived.
func (a *Agent) openConversation(opts agent.Options) error {
	mode := lettaModeFor(opts.PermissionMode())
	// runtime_start puts its fields at the top level, not under a payload, and
	// the discriminator is `type`, not `kind`. A fresh agent is created through
	// `create_agent`; `agent_id` alone fails with 401 because the agent does not
	// exist yet. A resume identifies an existing pair instead. The response carries
	// the real agent and conversation ids either way.
	// Install the waiter BEFORE the command leaves: adoptRuntime runs on the
	// readLoop goroutine and can settle the moment the response arrives.
	waiter := newRuntimeWaiter()
	a.Mu.Lock()
	a.runtimeReady = waiter
	a.settings.permissionMode = mode
	a.settings.model = opts.Model()
	// The runtime's record supplies the level (adoptRuntime), and a stored effort is
	// stated after the catalog loads.
	a.Mu.Unlock()

	cmd := newLettaCommand("runtime_start", "rs-1")
	if resume := strings.TrimSpace(opts.Session.ResumeID()); resume != "" {
		// A resume identifies an existing conversation. runtime_start takes
		// `conversation_id` + `agent_id` in place of the create_* fields: each
		// pair is mutually exclusive on the wire. The agent id comes from the
		// conversation record, because the runtime scope needs both.
		agentID, err := lettaResumeAgentID(opts, resume)
		if err != nil {
			return err
		}
		cmd.AgentID = agentID
		cmd.ConversationID = resume
	} else {
		model := opts.Model()
		if model == "" {
			model = defaultModels[0].Id
		}
		// `create_agent` alone produces the conversation too: the live
		// runtime_start response reports both ids. An explicit
		// `create_conversation` is for an agent-free conversation or a custom
		// conversation body, neither of which LeapMux sends.
		cmd.CreateAgent = map[string]any{
			"body": map[string]any{
				"name":   "leapmux-agent",
				"model":  model,
				"system": "You are a helpful assistant.",
			},
		}
	}
	cmd.Mode = mode
	if err := a.sendCommand(cmd); err != nil {
		return err
	}
	if err := waiter.wait(a.Context(), a.Clock(), a.ProcessDone(), opts.EffectiveStartupTimeout()); err != nil {
		return err
	}
	a.Mu.Lock()
	agentID := a.agentID
	conversationID := a.conversationID
	a.Mu.Unlock()
	if agentID == "" || conversationID == "" {
		return errors.New("runtime_start named no agent and conversation")
	}
	if err := a.loadModelCatalog(opts.EffectiveStartupTimeout()); err != nil {
		return err
	}
	if err := a.restoreChosenEffort(opts.Effort()); err != nil {
		return err
	}
	a.requestQuotaRefresh()
	return nil
}

// restoreChosenEffort states the stored effort at startup. An effort that nobody
// chose keeps the record's own, including that of a resumed conversation, and its
// level stays observed: the selection stays empty.
//
// A stored Auto is a choice, and the record can hold another level, set while the
// agent was stopped. A record whose effort fields are null, empty or absent already
// runs the model's default, so Auto then needs no write: it only selects LeapMux's
// own Auto request again, which the record cannot tell from a server default.
func (a *Agent) restoreChosenEffort(effort string) error {
	if effort == "" {
		return nil
	}
	if effort == agent.EffortAuto {
		a.Mu.Lock()
		runsDefault := a.settings.reasoningLevel == ""
		if runsDefault {
			a.settings.selection = agent.EffortAuto
		}
		a.Mu.Unlock()
		if runsDefault {
			return nil
		}
	}
	return a.applyNativeEffort(effort)
}

// lettaModeFor maps LeapMux's permission mode onto runtime_start.mode.
func lettaModeFor(mode string) string {
	switch mode {
	case "acceptEdits":
		return "acceptEdits"
	case "unrestricted":
		return "unrestricted"
	case "strict":
		return "strict"
	default:
		return "standard"
	}
}
