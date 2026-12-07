package main

import (
	"context"
	"io"
	"log/slog"
	"os"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/util/clockjump"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/worker"
)

// Cross-language contract with desktop/rust/src/main.rs:
//
//	envDevEndpoint — when set, the sidecar listens on this endpoint (unix
//	  socket path on Unix, named-pipe name on Windows) instead of using
//	  stdio. The Rust shell uses this path in debug builds to reconnect
//	  to an already-running sidecar across reloads.
//	envBinaryHash — hash the Rust shell computed from the sidecar binary;
//	  the sidecar reports it back so the shell can detect stale processes.
//	EnvDevFrontend — debug-only URL of the Vite/Bun frontend. When set,
//	  solo starts with --dev-frontend so TCP extra listen addresses proxy
//	  to that server (see desktopSoloConfig). Release builds leave it unset.
const (
	envDevEndpoint = contracts.EnvDevEndpoint
	envBinaryHash  = contracts.EnvBinaryHash
)

func main() {
	// The solo worker this sidecar runs can start this executable again as a
	// provider helper, with no argument (see worker.RunAgentHelper). The check
	// comes before run sets up logging: the helper's stderr reaches the
	// provider's CLI as a message, and a log line must not.
	if code, handled := worker.RunAgentHelper(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	os.Exit(run())
}

func run() (exitCode int) {
	// Before anything can log: a lost stderr must return EPIPE from that
	// first log write, not kill the process before the drain finishes. See
	// procutil.KeepRunningOnBrokenPipe.
	procutil.KeepRunningOnBrokenPipe()
	handler := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})
	slog.SetDefault(slog.New(handler))
	app := NewApp(os.Getenv(envBinaryHash))
	installSignalShutdown(app)
	// Refresh LeapMux-managed shell scripts and unmodified skills in the
	// background when developer tools are enabled, tracked by beginOperation so
	// App.Shutdown cancels and drains it cleanly.
	if app.setup != nil {
		if done, err := app.beginOperation(); err == nil {
			go func() {
				defer done()
				if err := app.setup.RefreshOnStartup(app.ctx); err != nil {
					slog.Warn("startup developer tools refresh failed", "error", err)
				}
			}()
		}
	}

	// Report the periods in which this process did not run. The sidecar is the one
	// component that outlives every mode switch, so starting the detector here
	// covers a REMOTE-mode session too -- a solo session gets it from the Hub and
	// Worker it starts, but a sidecar talking to a remote Hub starts neither, and
	// its relays and tunnels break across a sleep just the same. The call is
	// process-wide and idempotent, so the overlap costs nothing.
	detectorCtx, stopDetector := context.WithCancel(context.Background())
	defer stopDetector()
	clockjump.StartLoop(detectorCtx)
	defer func() {
		// Shutdown errors are post-commit cleanup warnings (relay/tunnel/solo
		// teardown, runtime-lease release), surfaced as non-fatal via
		// LifecycleResult.cleanup_errors on the RPC path. Log them here but do
		// not flip the exit code -- a successful session that hit a cleanup
		// warning is not a crash. exitCode is already set by the real-error
		// return paths below.
		if err := app.Shutdown(); err != nil {
			slog.Error("desktop sidecar shutdown cleanup failed", "error", err)
		}
	}()

	if endpoint := os.Getenv(envDevEndpoint); endpoint != "" {
		if err := RunSocketServer(endpoint, app); err != nil {
			slog.Error("desktop sidecar exited", "error", err)
			return 1
		}
		return 0
	}

	if err := runStdioSession(app, os.Stdin, os.Stdout); err != nil {
		slog.Error("desktop sidecar exited", "error", err)
		return 1
	}
	return 0
}

// runStdioSession runs a single stdio RPC session. A fatal transport read
// cancels the session and must also shut the App down (so a broken pipe does
// not leave the sidecar running), so Shutdown is invoked before returning.
// Only the session's own error is returned, though: post-commit cleanup
// warnings (relay/tunnel/lease teardown) are surfaced by run's defer and the
// RPC LifecycleResult.cleanup_errors path, not folded into the session error
// (which would flip an otherwise-clean close to a fatal exit).
func runStdioSession(app *App, reader io.Reader, writer io.Writer) error {
	session := NewRPCSession(app, reader, writer, func() {
		_ = app.Shutdown()
	})
	runErr := session.Run()
	_ = app.Shutdown()
	return runErr
}
