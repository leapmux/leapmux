package copilot

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// copilotNativeProtocolVersion is the contract that the runtime and this provider must share.
// Protocol 4 groups the session options that protocol 3 kept flat (see copilotSessionConfig),
// and the runtime reads no flat alias.
const copilotNativeProtocolVersion = 4

// copilotConnection owns native RPC framing and the Copilot process.
type copilotConnection struct {
	providerkit.JSONRPCProcess
	// pendingScanner reads the process stdout. It waits here between the launch and
	// startReading, which is the window the caller uses to adopt the connection.
	pendingScanner *bufio.Scanner
}

// copilotAutoUpdateEnv turns off the updater of Copilot CLI. The updater starts one
// second after every start that is not a subcommand, `--server --stdio` included.
// It downloads the newest package into the cache, and then downloads the release
// executable and renames it over process.execPath: the install of the operator.
// A later start runs the newest cached package, so the version that a test run
// uses can change between two runs.
//
// Only the value `false` (in any case) counts: `0` and `off` do not. Both the
// loader in the executable and the app read it, and it wins over the `autoUpdate`
// key of the user's settings. `--no-auto-update` stops the same updater, but a child
// inherits no flag, and a `copilot` that a child starts runs the updater too.
const copilotAutoUpdateEnv = "COPILOT_AUTO_UPDATE=false"

// startCopilotConnection launches the CLI and returns BEFORE the reader goroutine
// starts.
//
// The reader reaches its agent through the connection the caller holds, so the caller
// adopts the connection first and calls startReading afterwards. A single function
// that did both would hand the reader a field the caller does not assign until later, and the
// first frame would then read a nil pointer.
//
// verifyNativeProtocol completes the startup. Keep the three calls in that order.
func startCopilotConnection(parent context.Context, opts agent.Options) (*copilotConnection, error) {
	return startCopilotConnectionWithClock(parent, opts, nil)
}

func startCopilotConnectionWithClock(parent context.Context, opts agent.Options, clock quartz.Clock) (*copilotConnection, error) {
	ctx, cancel := context.WithCancel(parent)
	registration := Registration()
	launchSpec, err := providerkit.ResolveLaunch(ctx, opts, registration)
	if err != nil {
		cancel()
		return nil, err
	}
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell: opts.Shell, LoginShell: opts.LoginShell, Launch: launchSpec, WorkingDir: opts.WorkingDir,
		BaseArgs: []string{"--server", "--stdio", "--sync-session=off"},
		SetEnv:   []string{copilotAutoUpdateEnv},
	})
	if err != nil {
		cancel()
		return nil, err
	}
	cmd := prepared.Cmd

	cmd.Env = providerkit.FinalizeAgentEnv(cmd.Environ(), opts)
	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	if err != nil {
		return nil, err
	}
	stdout, stderr := pipes.Stdout(), pipes.Stderr()
	connection := &copilotConnection{JSONRPCProcess: providerkit.JSONRPCProcess{
		Process:      providerkit.NewProcess(opts, providerkit.ProcessLaunch{ProviderName: "copilot", ShutdownGrace: registration.ShutdownGrace, Clock: clock}, pipes, ctx, cancel),
		FrameMessage: frameCopilotJSON,
	}}
	if err := connection.StartCmd(); err != nil {
		_ = pipes.Stdin().Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, err
	}
	connection.DrainStderr(stderr)
	connection.pendingScanner = newCopilotScanner(stdout, prepared.Delimiter, agent.ConfiguredMaxMessageSize())
	return connection, nil
}

// startReading starts the goroutine that reads the runtime's frames. The caller
// adopted the connection before this call, so the handler finds every field it reads.
func (c *copilotConnection) startReading(handle providerkit.LineHandler, beforeExit func()) {
	go c.ReadOutputLoopWithEOF(c.pendingScanner, handle, beforeExit)
}

// verifyNativeProtocol confirms that the runtime speaks the protocol this provider
// implements. It stops the process when it does not, because no later request of
// LeapMux's can succeed.
func (c *copilotConnection) verifyNativeProtocol(opts agent.Options) error {
	status, err := c.SendRequest("status.get", json.RawMessage(`{}`), opts.EffectiveStartupTimeout())
	if err == nil {
		var version struct {
			ProtocolVersion int `json:"protocolVersion"`
		}
		if parseErr := json.Unmarshal(status, &version); parseErr != nil {
			err = fmt.Errorf("decode Copilot protocol version: %w", parseErr)
		} else if version.ProtocolVersion != copilotNativeProtocolVersion {
			err = fmt.Errorf("copilot protocol %d is unsupported; expected protocol %d", version.ProtocolVersion, copilotNativeProtocolVersion)
		}
	}
	if err != nil {
		c.Stop()
		_ = c.Wait()
		return c.FormatStartupError("native protocol initialization", err)
	}
	return nil
}

// requestSession adds the target session without changing the caller's parameters.
func (c *copilotConnection) requestSession(sessionID, method string, values map[string]any, timeout time.Duration) (json.RawMessage, error) {
	return c.requestSessionContext(c.Context(), sessionID, method, values, timeout)
}

// requestSessionContext adds the session while preserving the caller's cancellation.
func (c *copilotConnection) requestSessionContext(ctx context.Context, sessionID, method string, values map[string]any, timeout time.Duration) (json.RawMessage, error) {
	if sessionID == "" {
		return nil, fmt.Errorf("the Copilot session ID is empty")
	}
	values = maps.Clone(values)
	if values == nil {
		values = make(map[string]any)
	}
	values["sessionId"] = sessionID
	params, err := json.Marshal(values)
	if err != nil {
		return nil, fmt.Errorf("encode Copilot request: %w", err)
	}
	return c.SendRequestContext(ctx, "session."+method, params, timeout)
}
