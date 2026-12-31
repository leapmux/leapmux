package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/coder/quartz"
	"github.com/google/uuid"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

var (
	_ agent.StartFunc        = Start
	_ agent.CatalogProbeFunc = ProbeCatalog
)

// ProbeCatalog opens an ephemeral native Copilot session, queries `model.list`
// and current settings, and closes without registering control events, reading
// native goals, or launching the background folder-trust check.
func ProbeCatalog(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.CatalogProbe, error) {
	a, cleanup, err := openCopilotCatalogSession(ctx, opts, services, nil)
	if err != nil {
		var signIn leapmuxv1.AgentSignInState
		if isCopilotAuthenticationError(err) {
			signIn = leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT
		}
		return agent.CatalogProbe{SignIn: signIn}, err
	}
	defer cleanup()
	return agent.CatalogProbe{
		OptionGroups: a.OptionGroups(),
		SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
	}, nil
}

func isCopilotAuthenticationError(err error) bool {
	var rpcErr *providerkit.JSONRPCResponseError
	if !errors.As(err, &rpcErr) || len(rpcErr.Data) == 0 {
		return false
	}
	var data struct {
		ErrorType string `json:"errorType"`
	}
	return json.Unmarshal(rpcErr.Data, &data) == nil && strings.EqualFold(data.ErrorType, "authentication")
}

// Start starts the Copilot CLI on its NATIVE protocol and opens a session.
//
// The CLI also speaks the Agent Client Protocol, and LeapMux used that adapter
// before. The native protocol carries what the adapter drops, and each of those is a
// feature the user reaches:
//
//   - A question and a plan decision keep their native request ID and tool-call ID,
//     so an answer reaches the exact request (CP-004).
//   - A permission decision carries its scope, so "approve for this project" means
//     what the runtime means by it (CP-007).
//   - A Model Context Protocol elicitation reaches the browser at all (CP-001).
//   - The autopilot objective supports Set, Pause, Resume and Clear (CP-002, CP-003,
//     CP-008).
//   - Every subagent states its own identity and its parent in the event stream, so
//     a child transcript needs no read of the CLI's session-store files.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	return startNativeCopilot(ctx, opts, sink)
}

func startNativeCopilot(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	return startNativeCopilotWithClock(ctx, opts, sink, nil)
}

func openCopilotCatalogSession(ctx context.Context, opts agent.Options, sink agent.ProviderServices, clock quartz.Clock) (*Agent, func(), error) {
	// Fleet is LeapMux's own setting, so its stored value is checked before the
	// process starts: a value nobody can choose must not start the agent.
	fleet, err := copilotFleetFromOptions(opts.Options)
	if err != nil {
		return nil, nil, fmt.Errorf("copilot fleet: %w", err)
	}
	a := &Agent{
		resumeOutput: opts.ResumeOutput, resumeFrames: providerkit.NewResumeFrames(opts.ResumeOutput),
		sink: agent.NewModelProgressResetSink(sink), opts: opts, memoryStartText: opts.MemoryStartText,
		options:        optionmap.Map{copilotOptionFleet: strconv.FormatBool(fleet)},
		workspaceTrust: providerkit.WorkspaceTrust{Run: opts.RunTrust},
	}
	// The open states a chosen level (newCopilotSessionConfig), so the level is the chosen
	// effort from the start, and the first readback follows what the runtime runs for it. A
	// stored Auto becomes the effort only once the runtime takes it (below). Without a choice
	// the readback only observes the level that runs.
	if effort := opts.Effort(); effort != "" && effort != agent.EffortAuto {
		a.options[agent.OptionIDEffort] = effort
	}
	connection, err := startCopilotConnectionWithClock(ctx, opts, clock)
	if err != nil {
		return nil, nil, err
	}
	// Adopt the connection BEFORE the reader starts. The reader reaches this agent
	// through the embedded pointer, so a frame that arrived first would read a nil one.
	a.copilotConnection = connection
	connection.startReading(a.handleNativeOutput, a.resumeFrames.ReaderExited)
	if err := connection.verifyNativeProtocol(opts); err != nil {
		return nil, nil, err
	}
	cleanup := func() {
		a.outputMu.Lock()
		a.closing = true
		a.outputMu.Unlock()
		a.releaseNativeControlEvents()
		connection.Stop()
		_ = connection.Wait()
		a.outputMu.Lock()
		a.clearNativeChildren(agent.MessageCompletionInterrupted, bgtask.StatusStopped)
		a.clearNativeControls()
		a.outputMu.Unlock()
	}
	id, err := connection.openingSessionID(opts)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	a.stateMu.Lock()
	a.sessionID = id
	a.stateMu.Unlock()
	opened, err := connection.openSession(opts, id, opts.Session.IsResume() || opts.Session.IsFork(), opts.EffectiveStartupTimeout())
	if err == nil && a.resumeOutput != nil {
		err = a.resumeOutput.Confirm(agent.ResumeProof{ExpectedID: id, ObservedID: opened.SessionID})
	}
	if err != nil {
		cleanup()
		return nil, nil, connection.FormatStartupError("native session initialization", err)
	}
	a.resumeFrames.Release()
	modelData, err := connection.requestSession(id, "model.list", nil, opts.EffectiveStartupTimeout())
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("read Copilot models: %w", err)
	}
	models, err := parseCopilotModels(modelData)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	a.stateMu.Lock()
	a.models = append([]*agent.ModelInfo{agent.AccountDefaultModelEntry("Use the model that Copilot selects for this account.")}, models...)
	a.stateMu.Unlock()
	if err := a.refreshNativeSettings(); err != nil {
		cleanup()
		return nil, nil, err
	}
	return a, cleanup, nil
}

func startNativeCopilotWithClock(ctx context.Context, opts agent.Options, sink agent.ProviderServices, clock quartz.Clock) (agent.Agent, error) {
	if opts.SideQuestion {
		if opts.Session.IsFork() || opts.Session.IsResume() || opts.ResumeOutput != nil || len(opts.AdditionalDirs) > 0 || opts.LoginShell {
			return nil, errors.New("GitHub Copilot side questions require an isolated launch without resume, fork, additional directories, or a login shell")
		}
	}
	a, cleanup, err := openCopilotCatalogSession(ctx, opts, sink, clock)
	if err != nil {
		return nil, err
	}
	a.stateMu.Lock()
	id := a.sessionID
	a.stateMu.Unlock()
	a.sink.UpdateSessionID(id)
	// Startup subscribes and then READS the runtime's own settings, because a new
	// process states what it starts with. A session that opens AGAIN takes the same
	// two steps through prepareNativeSession, which RESTORES the stored values
	// instead: the session it replaces already settled them.
	if !opts.SideQuestion {
		if err := a.registerNativeControlEvents(); err != nil {
			cleanup()
			return nil, err
		}
	}
	startupSettings := optionmap.Map{}
	for _, key := range []string{copilotOptionSessionMode, agent.OptionIDPermissionMode} {
		if value := opts.Get(key); value != "" {
			startupSettings[key] = value
		}
	}
	// The open states a level itself (newCopilotSessionConfig), but it cannot carry the
	// null that selects the model's default, so a stored Auto is stated here.
	if opts.Effort() == agent.EffortAuto {
		startupSettings[agent.OptionIDEffort] = agent.EffortAuto
	}
	if len(startupSettings) > 0 {
		// A permission mode that LeapMux chose for the user falls back to Manual when the
		// runtime refuses it. A mode that the user chose fails the startup instead.
		a.sessionMu.Lock()
		applied := a.applyOpeningSettings(startupSettings, opts.NewSessionDefaultOptionIDs)
		a.sessionMu.Unlock()
		for key := range startupSettings {
			if applied.Settlements[key].State == agent.OptionSettlementConfirmed {
				continue
			}
			if !copilotOpeningRefusalIsFatal(key) {
				slog.Warn("The Copilot runtime did not apply a setting at startup",
					"agent_id", opts.AgentID, "option", key, "requested", startupSettings[key], "surfaced", applied.SurfacedOptions[key])
				continue
			}
			cleanup()
			return nil, fmt.Errorf("the Copilot runtime did not confirm the requested %s setting", key)
		}
	}
	// A resumed session can already hold an objective. Read it before the first
	// broadcast so the goal card opens on the stored objective rather than empty.
	if !opts.SideQuestion {
		a.refreshNativeGoal(opts.Session.IsResume())
	}
	a.sink.BroadcastStatusActive(id)
	if !opts.SideQuestion {
		a.checkFolderTrustInBackground()
		a.refreshNativeCommandsInBackground()
	}
	return a, nil
}

// A fork creates a stored session before session.resume attaches to it.
func (c *copilotConnection) openingSessionID(opts agent.Options) (string, error) {
	if id := opts.Session.ResumeID(); id != "" {
		return id, nil
	}
	source := opts.Session.ForkID()
	if source == "" {
		id, err := uuid.NewRandom()
		if err != nil {
			return "", fmt.Errorf("create Copilot session ID: %w", err)
		}
		return id.String(), nil
	}
	params, err := json.Marshal(map[string]string{"sessionId": source})
	if err != nil {
		return "", err
	}
	raw, err := c.SendRequest("sessions.fork", params, opts.EffectiveStartupTimeout())
	if err != nil {
		return "", c.FormatStartupError("fork the Copilot session", err)
	}
	var fork struct {
		ID string `json:"sessionId"`
	}
	if json.Unmarshal(raw, &fork) != nil || !agent.ValidForkID(source, fork.ID) {
		return "", fmt.Errorf("the Copilot fork returned an invalid session ID")
	}
	return fork.ID, nil
}
