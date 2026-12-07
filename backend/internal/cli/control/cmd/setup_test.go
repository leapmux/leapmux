package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/util/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

type setupCLIFixture struct {
	t          *testing.T
	home       string
	commandDir string
	config     developertools.Config
}

func newSetupFixture(t *testing.T) setupCLIFixture {
	t.Helper()
	f := setupFixtureAtHome(t, setupTestDir(t))
	require.NoError(t, os.MkdirAll(f.commandDir, 0o700))
	testutil.WriteExecutable(t, f.config.CommandSource, "#!/bin/sh\nexit 0\n")
	return f
}

func setupFixtureAtHome(t *testing.T, home string) setupCLIFixture {
	t.Helper()
	account := developertools.Account{
		ID: "test", Name: "fixture", Home: home, InstallationID: "cli-fixture",
		LocalData: filepath.Join(home, "AppData", "Local"), RoamingData: filepath.Join(home, "AppData", "Roaming"),
		Documents: filepath.Join(home, "Documents"),
	}
	commandDir := filepath.Join(home, ".local", "bin")
	source := filepath.Join(home, "leapmux-src")
	if runtime.GOOS == "windows" {
		commandDir = filepath.Join(account.LocalData, "LeapMux", "bin")
		source += ".exe"
	}
	gen := filepath.Join(home, "completion-gen")
	testutil.WriteCompletionGenerator(t, gen, version.Format(), "# completion\n")
	config := developertools.Config{
		Account: func(context.Context) (developertools.Account, error) { return account, nil },
		Getenv: func(k string) string {
			if k == "PATH" {
				return commandDir
			}
			return ""
		},
		Shells:        func() shelldiscovery.Inventory { return shelldiscovery.Inventory{} },
		CommandSource: source,
		Generator:     gen,
	}
	return setupCLIFixture{t: t, home: home, commandDir: commandDir, config: config}
}

type setupRunOutput struct {
	code   int
	stdout string
	stderr string
}

func (o setupRunOutput) ok(t *testing.T) []byte {
	t.Helper()
	require.Equal(t, cli.ExitOK, o.code, "stdout=%s stderr=%s", o.stdout, o.stderr)
	return []byte(o.stdout)
}

func (f setupCLIFixture) host() *developertools.Host {
	return developertools.New(f.config)
}

func (f setupCLIFixture) run(args ...string) setupRunOutput {
	f.t.Helper()
	return f.runWithHost(f.host(), args...)
}

func (f setupCLIFixture) runWithHost(h *developertools.Host, args ...string) setupRunOutput {
	f.t.Helper()
	var stdout, stderr bytes.Buffer
	ctx := cli.WithLocalSetupHost(f.t.Context(), h)
	code := cli.Execute(ctx, leapmuxRoot(NewCommand()), args, strings.NewReader(""), &stdout, &stderr)
	return setupRunOutput{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

type setupWorkerDispatcher struct {
	hosts map[string]*developertools.Host
}

func (d *setupWorkerDispatcher) callHost(ctx context.Context, host *developertools.Host, req *pb.InnerRpcRequest) ([]byte, int32, string) {
	if host == nil {
		return nil, int32(codes.NotFound), "unknown worker"
	}
	switch req.GetMethod() {
	case rpc.WorkerSystemServiceGetDeveloperToolsProcedure:
		var q pb.GetDeveloperToolsRequest
		if err := proto.Unmarshal(req.GetPayload(), &q); err != nil {
			return nil, int32(codes.InvalidArgument), err.Error()
		}
		resp, err := host.Get(ctx, &q)
		if err != nil {
			return nil, int32(codes.Internal), err.Error()
		}
		raw, err := proto.Marshal(resp)
		if err != nil {
			return nil, int32(codes.Internal), err.Error()
		}
		return raw, 0, ""
	case rpc.WorkerSystemServiceSetDeveloperToolsProcedure:
		var q pb.SetDeveloperToolsRequest
		if err := proto.Unmarshal(req.GetPayload(), &q); err != nil {
			return nil, int32(codes.InvalidArgument), err.Error()
		}
		resp, err := host.Set(ctx, &q)
		if err != nil {
			return nil, int32(codes.InvalidArgument), err.Error()
		}
		raw, err := proto.Marshal(resp)
		if err != nil {
			return nil, int32(codes.Internal), err.Error()
		}
		return raw, 0, ""
	default:
		return nil, int32(codes.Unimplemented), "unknown method " + req.GetMethod()
	}
}

func (d *setupWorkerDispatcher) DispatchWith(ctx context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
	host := d.hosts["worker-A"]
	if host == nil {
		for _, h := range d.hosts {
			host = h
			break
		}
	}
	raw, code, msg := d.callHost(ctx, host, req)
	if code != 0 {
		_ = w.SendError(code, msg)
		return
	}
	_ = w.SendResponse(channelwire.NewPayloadResponse(raw))
}

func (d *setupWorkerDispatcher) CallInner(ctx context.Context, targetWorkerID string, _ userid.UserID, req *pb.InnerRpcRequest) ([]byte, error) {
	raw, code, msg := d.callHost(ctx, d.hosts[targetWorkerID], req)
	if code != 0 {
		return nil, &channelwire.RPCError{Code: code, Message: msg}
	}
	return raw, nil
}

func (d *setupWorkerDispatcher) StreamInner(context.Context, string, userid.UserID, *pb.InnerRpcRequest, func(*pb.InnerStreamMessage) error, func(channel.StreamController)) error {
	return &channelwire.RPCError{Code: int32(codes.Unimplemented), Message: "streaming not supported"}
}

func TestSetupCLI_LocalLifecycleStatusDryRunAndFlags(t *testing.T) {
	f := newSetupFixture(t)

	// Non-interactive without --yes fails cleanly.
	out := f.run("setup")
	assert.Equal(t, cli.ExitUsage, out.code)
	assert.Contains(t, out.stderr, "--yes")

	// Disallowed inherited flags --ssh and --via-worker are rejected.
	out = f.run("setup", "--ssh", "gpu-box", "--yes")
	assert.Equal(t, cli.ExitUsage, out.code)
	out = f.run("setup", "status", "--via-worker", "gw-1")
	assert.Equal(t, cli.ExitUsage, out.code)

	// Unknown capability is rejected.
	out = f.run("setup", "bogus", "--yes")
	assert.Equal(t, cli.ExitUsage, out.code)
	assert.Contains(t, out.stderr, "unknown capability")

	// --all-workers and --worker exclude each other.
	out = f.run("setup", "--all-workers", "--worker", "w1", "--yes")
	assert.Equal(t, cli.ExitUsage, out.code)
	assert.Contains(t, out.stderr, "exclude each other")

	// --hub without --worker or --all-workers fails.
	out = f.run("setup", "status", "--hub", "https://hub.example")
	assert.Equal(t, cli.ExitUsage, out.code)
	assert.Contains(t, out.stderr, "--hub requires")

	// Dry run leaves disk untouched.
	rawDry := f.run("setup", "--dry-run", "--json").ok(t)
	assert.Contains(t, string(rawDry), `"dry_run":true`)
	assert.NoDirExists(t, filepath.Join(f.home, ".agents", "skills", "leapmux"))

	// Turn both on with --yes.
	f.run("setup", "--yes").ok(t)
	assert.FileExists(t, filepath.Join(f.home, ".agents", "skills", "leapmux", "SKILL.md"))

	// Status reports both ON in text table and JSON.
	statusText := string(f.run("setup", "status").ok(t))
	assert.Contains(t, statusText, "DESTINATION")
	assert.Contains(t, statusText, "TERMINAL")
	assert.Contains(t, statusText, "CODING AGENTS")
	assert.Contains(t, statusText, "fixture@")
	assert.Contains(t, statusText, "on")

	statusJSON := f.run("setup", "status", "--json").ok(t)
	var env struct {
		Data struct {
			Destinations []struct {
				Status struct {
					Status struct {
						Account  string `json:"account"`
						Hostname string `json:"hostname"`
						Terminal struct {
							State string `json:"state"`
						} `json:"terminal"`
						Agents struct {
							State string `json:"state"`
						} `json:"agents"`
					} `json:"status"`
				} `json:"status"`
			} `json:"destinations"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(statusJSON, &env))
	require.Len(t, env.Data.Destinations, 1)
	assert.Equal(t, "SETUP_CAPABILITY_STATE_ON", env.Data.Destinations[0].Status.Status.Terminal.State)
	assert.Equal(t, "SETUP_CAPABILITY_STATE_ON", env.Data.Destinations[0].Status.Status.Agents.State)

	// Locally edit a skill, then repair with --force.
	skillMD := filepath.Join(f.home, ".agents", "skills", "leapmux", "SKILL.md")
	require.NoError(t, os.WriteFile(skillMD, []byte("# edited\n"), 0o600))
	statusEdited := string(f.run("setup", "status").ok(t))
	assert.Contains(t, statusEdited, "1 note")

	f.run("setup", "agents", "--force", "--yes").ok(t)
	restored, err := os.ReadFile(skillMD)
	require.NoError(t, err)
	assert.Contains(t, string(restored), "name: leapmux")

	// Turn agents off only; terminal stays ON.
	f.run("setup", "agents", "--off", "--yes").ok(t)
	assert.NoFileExists(t, skillMD)
	statusAfterOff := f.run("setup", "status", "--json").ok(t)
	require.NoError(t, json.Unmarshal(statusAfterOff, &env))
	assert.Equal(t, "SETUP_CAPABILITY_STATE_ON", env.Data.Destinations[0].Status.Status.Terminal.State)
	assert.Equal(t, "SETUP_CAPABILITY_STATE_OFF", env.Data.Destinations[0].Status.Status.Agents.State)

	// Turn terminal off as well.
	f.run("setup", "terminal", "--off", "--yes").ok(t)
	statusAllOff := f.run("setup", "status", "--json").ok(t)
	require.NoError(t, json.Unmarshal(statusAllOff, &env))
	assert.Equal(t, "SETUP_CAPABILITY_STATE_OFF", env.Data.Destinations[0].Status.Status.Terminal.State)
}

func TestSetupCLI_InteractivePromptDefaults(t *testing.T) {
	var out bytes.Buffer
	ok, err := confirmSetupPrompt(strings.NewReader("\n"), &out, true, true, false)
	require.NoError(t, err)
	assert.True(t, ok, "empty input on turn-ON must default to yes")
	assert.Contains(t, out.String(), "Turn both on? [Y/n]")

	out.Reset()
	ok, err = confirmSetupPrompt(strings.NewReader("n\n"), &out, true, false, false)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Contains(t, out.String(), "Turn Terminal on? [Y/n]")

	out.Reset()
	ok, err = confirmSetupPrompt(strings.NewReader("\n"), &out, false, true, true)
	require.NoError(t, err)
	assert.False(t, ok, "empty input on turn-OFF must default to no")
	assert.Contains(t, out.String(), "Turn Coding agents off? [y/N]")

	out.Reset()
	ok, err = confirmSetupPrompt(strings.NewReader("y\n"), &out, true, true, true)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Contains(t, out.String(), "Turn both off? [y/N]")
}

func TestSetupCLI_AllWorkersFanOutReportsOfflineWithoutAborting(t *testing.T) {
	onlineID := "worker-A"
	ephemeralID := "worker-ephemeral"
	offlineID := id.Generate()
	remote := newSetupFixture(t)
	remote.config.WorkerID = onlineID
	remoteHost := remote.host()

	ephemeralFixture := newSetupFixture(t)
	ephemeralFixture.config.WorkerID = ephemeralID
	ephemeralFixture.config.Ephemeral = true
	ephemeralHost := ephemeralFixture.host()

	workers := []*pb.Worker{
		{Id: onlineID, Online: true, RegisteredBy: "u-spawn"},
		{Id: ephemeralID, Online: true, RegisteredBy: "u-spawn"},
		{Id: offlineID, Online: false, RegisteredBy: "u-spawn"},
		{Id: id.Generate(), Online: true, RegisteredBy: "other-user"},
	}
	hub := &recordingHub{workers: workers}
	disp := &setupWorkerDispatcher{hosts: map[string]*developertools.Host{
		onlineID:    remoteHost,
		ephemeralID: ephemeralHost,
	}}
	startSpawnIPC(t, hub, disp, func(r *controlipc.Router) {
		r.CrossWorker = disp
	})

	// --all-workers fans out across online, ephemeral (fails without aborting), and offline Workers.
	o := runControl(t, "setup", "agents", "--all-workers", "--yes")
	require.Equal(t, cli.ExitFailure, o.Code, "ephemeral worker error must make fan-out exit nonzero: %s", o.Stdout+o.Stderr)
	assert.FileExists(t, filepath.Join(remote.home, ".agents", "skills", "leapmux", "SKILL.md"))
	assert.NoFileExists(t, filepath.Join(ephemeralFixture.home, ".agents", "skills", "leapmux", "SKILL.md"))

	var env struct {
		Data struct {
			Destinations []struct {
				WorkerID string `json:"worker_id"`
				Offline  bool   `json:"offline"`
				Error    string `json:"error"`
			} `json:"destinations"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(o.Stdout), &env), o.Stdout)
	require.Len(t, env.Data.Destinations, 3, "must include only owned workers")
	assert.Equal(t, onlineID, env.Data.Destinations[0].WorkerID)
	assert.False(t, env.Data.Destinations[0].Offline)
	assert.Empty(t, env.Data.Destinations[0].Error)
	assert.Equal(t, ephemeralID, env.Data.Destinations[1].WorkerID)
	assert.False(t, env.Data.Destinations[1].Offline)
	assert.Contains(t, env.Data.Destinations[1].Error, "ephemeral")
	assert.Equal(t, offlineID, env.Data.Destinations[2].WorkerID)
	assert.True(t, env.Data.Destinations[2].Offline)

	// Explicit --worker RPC failure (ephemeral worker) exits with cli.ExitFailure.
	failOut := runControl(t, "setup", "agents", "--worker", ephemeralID, "--yes")
	assert.Equal(t, cli.ExitFailure, failOut.Code, failOut.Stdout+failOut.Stderr)
	assert.Contains(t, failOut.Stdout+failOut.Stderr, "ephemeral")

	// Status --all-workers shows all three owned workers.
	stOut := runControlText(t, "setup", "status", "--all-workers")
	require.Equal(t, cli.ExitOK, stOut.Code, stOut.Stdout+stOut.Stderr)
	assert.Contains(t, stOut.Stdout, onlineID)
	assert.Contains(t, stOut.Stdout, ephemeralID)
	assert.Contains(t, stOut.Stdout, offlineID)
	assert.Contains(t, stOut.Stdout, "offline")
}

func TestSetupCLI_DeepReviewRegressions(t *testing.T) {
	t.Run("confirmSetupPrompt treats bare EOF as cancel", func(t *testing.T) {
		var out bytes.Buffer
		ok, err := confirmSetupPrompt(strings.NewReader(""), &out, true, true, false)
		require.NoError(t, err)
		assert.False(t, ok, "bare EOF (Ctrl-D) must cancel instead of accepting default yes")
	})

	t.Run("RenderText prints SetupNote ManualLine in status and apply views", func(t *testing.T) {
		note := &pb.SetupNote{
			Id:         "manual:shell:zsh:1",
			Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
			Kind:       pb.SetupNoteKind_SETUP_NOTE_KIND_PROFILE_MANUAL,
			Title:      "zsh startup file is read-only",
			Message:    "LeapMux cannot write /home/dev/.zshrc. Add this line yourself:",
			Path:       "/home/dev/.zshrc",
			ManualLine: "if [ -f '/home/dev/.local/share/leapmux/shell/init.zsh' ]; then . '/home/dev/.local/share/leapmux/shell/init.zsh'; fi",
		}
		st := &pb.DeveloperToolsStatus{
			Account:  "dev",
			Hostname: "box",
			Terminal: &pb.SetupCapabilityStatus{
				State: pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON,
				Notes: []*pb.SetupNote{note},
			},
			Agents: &pb.SetupCapabilityStatus{
				State: pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF,
			},
		}
		var statusBuf bytes.Buffer
		require.NoError(t, setupReport{
			showStatus: true,
			Destinations: []*setupDestinationResult{{
				Status: &pb.GetDeveloperToolsResponse{Status: st},
			}},
		}.RenderText(&statusBuf))
		assert.Contains(t, statusBuf.String(), note.GetManualLine(), "status view must print ManualLine")

		var applyBuf bytes.Buffer
		require.NoError(t, setupReport{
			Destinations: []*setupDestinationResult{{
				Result: &pb.SetDeveloperToolsResponse{Status: st},
			}},
		}.RenderText(&applyBuf))
		assert.Contains(t, applyBuf.String(), note.GetManualLine(), "apply view must print ManualLine")
	})

	t.Run("printInteractiveSetupSummary sanitizes shell labels and omits empty parens", func(t *testing.T) {
		var buf bytes.Buffer
		previews := []*setupDestinationResult{{
			Status: &pb.GetDeveloperToolsResponse{
				Status: &pb.DeveloperToolsStatus{
					Account:  "dev",
					Hostname: "box",
					Terminal: &pb.SetupCapabilityStatus{
						Shells: []*pb.SetupShellStatus{{Label: "\x1b[31mzsh"}},
					},
				},
			},
		}}
		require.NoError(t, printInteractiveSetupSummary(&buf, previews, true, false, true))
		assert.NotContains(t, buf.String(), "\x1b[", "remote shell labels must be sanitized")

		buf.Reset()
		noShells := []*setupDestinationResult{{
			Status: &pb.GetDeveloperToolsResponse{
				Status: &pb.DeveloperToolsStatus{
					Account:  "dev",
					Hostname: "box",
					Terminal: &pb.SetupCapabilityStatus{},
				},
			},
		}}
		require.NoError(t, printInteractiveSetupSummary(&buf, noShells, true, false, true))
		assert.NotContains(t, buf.String(), "()", "must not print empty parentheses when no shells detected")
	})

	t.Run("remote setupGet rejects empty or mismatched worker_id", func(t *testing.T) {
		targetID := "worker-expected"
		badRemote := newSetupFixture(t)
		badRemote.config.WorkerID = "" // missing worker_id
		hub := &recordingHub{workers: []*pb.Worker{{Id: targetID, Online: true, RegisteredBy: "u-spawn"}}}
		disp := &setupWorkerDispatcher{hosts: map[string]*developertools.Host{targetID: badRemote.host()}}
		startSpawnIPC(t, hub, disp, func(r *controlipc.Router) { r.CrossWorker = disp })

		out := runControl(t, "setup", "status", "--worker", targetID)
		assert.Equal(t, cli.ExitFailure, out.Code, "missing remote status.worker_id must fail: %s", out.Stdout+out.Stderr)
	})
}
