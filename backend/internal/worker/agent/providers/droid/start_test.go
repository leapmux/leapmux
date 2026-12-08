package droid

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

func TestHandshakeLoadsAnExistingSession(t *testing.T) {
	t.Parallel()
	a, _, stdin := newSteerAgent(t)
	options := agent.Options{Session: agent.ResumeSession("saved-session"), WorkingDir: "/work"}
	returned := make(chan error, 1)
	go func() { returned <- a.handshake(options) }()
	select {
	case <-stdin.written:
	case <-time.After(30 * time.Second):
		t.Fatal("the handshake wrote no request")
	}

	frames := stdin.frames()
	require.Len(t, frames, 1)
	var request droidEnvelope
	require.NoError(t, json.Unmarshal([]byte(frames[0]), &request))
	assert.Equal(t, droidMethodLoadSession, request.Method)
	var params map[string]any
	require.NoError(t, json.Unmarshal(request.Params, &params))
	assert.Equal(t, map[string]any{"sessionId": "saved-session"}, params)
	a.HandleOutput([]byte(`{"type":"response","id":"leapmux-init","result":{"session":{"messages":[]},"settings":{"modelId":"custom:Droid-0"},"availableModels":[]}}`))
	select {
	case err := <-returned:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the native load response did not settle the handshake")
	}
	a.Mu.Lock()
	sessionID, model := a.sessionID, a.settings.model
	a.Mu.Unlock()
	assert.Equal(t, "saved-session", sessionID)
	assert.Equal(t, "custom:Droid-0", model)
}

func TestHandshakeReportsNativeLoadError(t *testing.T) {
	t.Parallel()
	a, _, stdin := newSteerAgent(t)
	returned := make(chan error, 1)
	go func() { returned <- a.handshake(agent.Options{Session: agent.ResumeSession("missing-session")}) }()
	select {
	case <-stdin.written:
	case <-time.After(30 * time.Second):
		t.Fatal("the handshake wrote no request")
	}
	a.HandleOutput([]byte(`{"type":"response","id":"leapmux-init","error":{"code":-32000,"message":"saved transcript is absent"}}`))
	select {
	case err := <-returned:
		require.ErrorContains(t, err, "saved transcript is absent")
	case <-time.After(30 * time.Second):
		t.Fatal("the native error did not settle the handshake")
	}
}

func TestHandshakeCreatesANewSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode string
		wire string
	}{
		{mode: "", wire: "normal"},
		{mode: "default", wire: "normal"},
		{mode: "spec", wire: "spec"},
		{mode: "auto-low", wire: "auto-low"},
		{mode: "auto-medium", wire: "auto-medium"},
		{mode: "auto-high", wire: "auto-high"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			a, _, stdin := newSteerAgent(t)
			a.Mu.Lock()
			a.sessionID = ""
			a.Mu.Unlock()
			returned := make(chan error, 1)
			go func() {
				returned <- a.handshake(agent.Options{WorkingDir: "/work", Options: map[string]string{agent.OptionIDPermissionMode: tc.mode}})
			}()
			select {
			case <-stdin.written:
			case <-time.After(30 * time.Second):
				t.Fatal("the handshake wrote no request")
			}
			frames := stdin.frames()
			require.Len(t, frames, 1)
			var request droidEnvelope
			require.NoError(t, json.Unmarshal([]byte(frames[0]), &request))
			assert.Equal(t, droidMethodInitializeSession, request.Method)
			var params map[string]any
			require.NoError(t, json.Unmarshal(request.Params, &params))
			assert.Equal(t, "/work", params["cwd"])
			assert.NotEmpty(t, params["machineId"])
			assert.NotContains(t, params, "sessionId")
			assert.Equal(t, tc.wire, params["autonomyMode"])

			a.HandleOutput([]byte(`{"type":"response","id":"leapmux-init","result":{"sessionId":"fresh-session","settings":{},"availableModels":[]}}`))
			select {
			case err := <-returned:
				require.NoError(t, err)
			case <-time.After(30 * time.Second):
				t.Fatal("the native initialize response did not settle the handshake")
			}
			a.Mu.Lock()
			sessionID := a.sessionID
			a.Mu.Unlock()
			assert.Equal(t, "fresh-session", sessionID)
		})
	}
}

// The launch states only a concrete level: Droid has no `auto`, and a new agent states none, so
// the Droid settings decide. Auto is stated after the handshake (stateLaunchAutoEffort).
func TestDroidLaunchStatesOnlyAConcreteEffort(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		effort string
		want   string
	}{
		"a new agent":   {},
		"a level":       {effort: "high", want: "high"},
		"a stored Auto": {effort: agent.EffortAuto},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			options := map[string]string{agent.OptionIDModel: "claude-fable-5.1"}
			if tc.effort != "" {
				options[agent.OptionIDEffort] = tc.effort
			}
			opts := agent.Options{WorkingDir: "/work", HomeDir: t.TempDir(), Options: options}

			// Only a stated level is a choice when the process starts; the level that Droid
			// reports for no level, and for Auto until it is stated, stays observed.
			wantChoice := droidEffortUnchosen
			if tc.want != "" {
				wantChoice = droidEffortLevel
			}
			assert.Equal(t, wantChoice, droidLaunchChoice(opts))

			args := droidLaunchArgs(opts, "/runtime/settings.json")
			if tc.want == "" {
				assert.NotContains(t, args, "--reasoning-effort")
			} else {
				assert.Subset(t, args, []string{"--reasoning-effort", tc.want})
			}
			assert.NotContains(t, args, agent.EffortAuto)

			path, cleanup, err := writeRuntimeSettings(opts)
			require.NoError(t, err)
			t.Cleanup(cleanup)
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			var runtimeSettings struct {
				SessionDefaultSettings map[string]any `json:"sessionDefaultSettings"`
			}
			require.NoError(t, json.Unmarshal(raw, &runtimeSettings))
			assert.Equal(t, "claude-fable-5.1", runtimeSettings.SessionDefaultSettings["model"])
			if tc.want == "" {
				assert.NotContains(t, runtimeSettings.SessionDefaultSettings, "reasoningEffort", "an absent level lets the user's Droid settings decide")
			} else {
				assert.Equal(t, tc.want, runtimeSettings.SessionDefaultSettings["reasoningEffort"])
			}

			a, _, stdin := newSteerAgent(t)
			a.Mu.Lock()
			a.sessionID = ""
			a.Mu.Unlock()
			handshake := make(chan error, 1)
			go func() { handshake <- a.handshake(opts) }()
			select {
			case <-stdin.written:
			case <-t.Context().Done():
				t.Fatal("the handshake wrote no request")
			}
			var request droidEnvelope
			require.NoError(t, json.Unmarshal([]byte(stdin.frames()[0]), &request))
			var params map[string]any
			require.NoError(t, json.Unmarshal(request.Params, &params))
			if tc.want == "" {
				assert.NotContains(t, params, "reasoningEffort")
			} else {
				assert.Equal(t, tc.want, params["reasoningEffort"])
			}
			a.HandleOutput([]byte(`{"type":"response","id":"leapmux-init","result":{"sessionId":"fresh-session","settings":{},"availableModels":[]}}`))
			select {
			case err := <-handshake:
				require.NoError(t, err)
			case <-t.Context().Done():
				t.Fatal("the native initialize response did not settle the handshake")
			}
		})
	}
}

func TestDroidOutputPathStartupDoesNotRequireAWorkerReaderRoot(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	work := filepath.Join(home, "work")
	require.NoError(t, os.Mkdir(work, 0o700))
	logPath := filepath.Join(home, "native-invocations.log")
	binary, err := os.Executable()
	require.NoError(t, err)
	spec := shellwrap.Spec{
		Program:    binary,
		PrefixArgs: []string{"-test.run=^TestDroidChildProcessHelper$", "--"},
		Env: []string{
			droidChildProcessTestEnv + "=1",
			"LEAPMUX_DROID_CHILD_PROCESS_LOG=" + logPath,
		},
	}
	options := agent.Options{
		AgentID: "native-path-startup", WorkingDir: work, HomeDir: home,
		Shell: terminal.ResolveDefaultShell(), StartupTimeout: 30 * time.Second,
	}
	recorded := &agenttest.Sink{}
	sink := agent.NewProviderServices(recorded)
	started, startErr := startProcess(t.Context(), options, sink, droidLaunch{spec: spec, shutdownGrace: Registration().ShutdownGrace})
	if started != nil {
		// Test.Context ends before Cleanup runs. Stop the peer before that boundary.
		defer func() {
			assert.NoError(t, t.Context().Err(), "the controlled peer stops while its test context remains live")
			started.Stop()
			assert.NoError(t, started.Wait(), "this controlled peer exits with code zero when Stop closes stdin")
		}()
	}
	require.NoError(t, startErr, "native startup must not require a directory for a removed text reader")
	require.NotNil(t, started)
	a := started
	a.Mu.Lock()
	sessionID := a.sessionID
	a.Mu.Unlock()
	assert.Equal(t, "main-session", sessionID)
	assert.Equal(t, work, a.Cmd().Dir)
	calls := readDroidProcessCalls(logPath)
	require.Len(t, calls, 1, "the controlled native peer must receive one startup request")
	assert.Equal(t, droidMethodInitializeSession, calls[0].method)
	assert.NotEmpty(t, calls[0].pid)
}

func TestDroidStartupReportsTheMissingCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses an isolated POSIX PATH")
	}
	t.Setenv("PATH", t.TempDir())
	home := t.TempDir()
	started, err := Start(t.Context(), agent.Options{
		AgentID: "missing-droid", HomeDir: home, WorkingDir: home, Shell: "/bin/sh",
		StartupTimeout: 30 * time.Second, APITimeout: 30 * time.Second,
	}, agent.NewProviderServices(&agenttest.Sink{}))
	require.Nil(t, started)
	require.ErrorIs(t, err, shellwrap.ErrNoCandidate)
	assert.ErrorContains(t, err, "(droid)")
}
