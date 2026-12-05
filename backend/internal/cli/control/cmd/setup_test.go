package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2/connecthttp"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/useronly"
	"github.com/leapmux/leapmux/util/version"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type setupCLIFixture struct {
	t          *testing.T
	home       string
	commandDir string
	stateDir   string
	config     developertools.Config
}

func newSetupFixture(t *testing.T) setupCLIFixture {
	t.Helper()
	f := setupFixtureAtHome(t, setupTestDir(t))
	require.NoError(t, os.MkdirAll(f.commandDir, 0o700))
	testutil.WriteExecutable(t, f.config.CommandSource, "#!/bin/sh\nexit 1\n")
	return f
}

func setupFixtureAtHome(t *testing.T, home string) setupCLIFixture {
	account := developertools.Account{
		ID: "test", Name: "fixture", Home: home, InstallationID: "cli-fixture",
		LocalData: filepath.Join(home, "AppData", "Local"), RoamingData: filepath.Join(home, "AppData", "Roaming"),
		Documents: filepath.Join(home, "Documents"),
	}
	commandDir := filepath.Join(home, ".local", "bin")
	stateDir := filepath.Join(home, ".local", "state")
	source := filepath.Join(home, "leapmux")
	if runtime.GOOS == "windows" {
		commandDir = filepath.Join(account.LocalData, "LeapMux", "bin")
		stateDir = filepath.Join(account.LocalData, "LeapMux", "developer-tools")
		source += ".exe"
	}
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
	}
	return setupCLIFixture{t: t, home: home, commandDir: commandDir, stateDir: stateDir, config: config}
}

func (f *setupCLIFixture) useCompletionShell(name string) {
	f.t.Helper()
	f.config.Generator = f.config.CommandSource
	testutil.WriteCompletionGenerator(f.t, f.config.Generator, version.Format(), "completion for zsh\n")
	executable := "/bin/" + name
	f.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{executable}, Default: executable}
	}
}

func (f setupCLIFixture) run(args ...string) cliOutcome {
	f.t.Helper()
	var out, stderr bytes.Buffer
	ctx := cli.WithLocalSetupHost(f.t.Context(), developertools.New(f.config))
	root := NewCommand()
	completion := &cobra.Command{Use: "completion"}
	AddCompletionManagement(completion)
	root.AddCommand(completion)
	code := cli.Execute(ctx, root, args, strings.NewReader(""), &out, &stderr)
	return cliOutcome{Stdout: out.String(), Stderr: stderr.String(), Code: code}
}
func TestSetupCLIUsageBeforeWrites(t *testing.T) {
	f := newSetupFixture(t)
	for _, args := range [][]string{{"setup", "--yes"}, {"setup", "--auto-sync", "--yes"}, {"setup", "--path"}, {"setup", "--all", "--shell", "invalid", "--yes"}, {"setup", "--no-skills", "--target", "agents", "--dry-run"}, {"setup", "--completion", "--no-completion", "--yes"}, {"setup", "--startup-file", "bash", "--no-startup-file", "bash", "--dry-run"}, {"setup", "--all-shells", "--shell", "fish", "--dry-run"}, {"setup", "--all", "--force", "--yes"}, {"setup", "repair", "--resource", "resource", "--force", "--yes"}, {"setup", "repair", "--resource", "id", "--revision", "revision", "--keep", "--force", "--yes"}, {"setup", "repair", "--resource", "a", "--resource", "b", "--revision", "r", "--force", "--yes"}, {"setup", "result", "not-a-uuid"}, {"setup", "resolve-profile", "--shell", "bash", "--hub", "https://example.test"}, {"setup", "reconcile-local", "--worker", "self"}, {"setup", "--all", "--all-destinations", "--this-computer", "--dry-run"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) { out := f.run(append(args, "--json")...); out.requireFailure(t, cli.CodeUsage) })
	}
	assert.NoDirExists(t, f.stateDir)
}
func TestSetupCLIPreviewsTheNativeUserCommands(t *testing.T) {
	f := newSetupFixture(t)
	account, err := f.config.Account(t.Context())
	require.NoError(t, err)
	dir := filepath.Join(account.Home, ".local", "bin")
	suffix := ""
	if runtime.GOOS == "windows" {
		dir = filepath.Join(account.LocalData, "LeapMux", "bin")
		suffix = ".exe"
	}

	out := f.run("setup", "--path", "--dry-run", "--json")
	var response struct {
		Data struct {
			Destinations []struct{ Review json.RawMessage }
		}
	}
	require.NoError(t, json.Unmarshal(out.ok(t), &response))
	require.Len(t, response.Data.Destinations, 1)
	var review pb.PreviewSetupResponse
	require.NoError(t, protojson.Unmarshal(response.Data.Destinations[0].Review, &review))
	var paths []string
	for _, change := range review.Changes {
		if change.Actionable && change.Action == pb.SetupAction_SETUP_ACTION_INSTALL_COMMAND {
			paths = append(paths, change.Paths...)
		}
	}
	want := []string{filepath.Join(dir, "leapmux"+suffix), filepath.Join(dir, "lmx"+suffix)}
	assert.ElementsMatch(t, want, paths)
	for _, path := range want {
		assert.NoFileExists(t, path)
	}
	assert.NoDirExists(t, f.stateDir)
}

func TestSetupCLIReviewedLocalLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX executable links")
	}
	f := newSetupFixture(t)
	t.Setenv("LEAPMUX_HUB", "https://unreachable.invalid")
	preview := f.run("setup", "--path", "--dry-run", "--json")
	require.Equal(t, 0, preview.Code, preview.Stdout+preview.Stderr)
	assert.Empty(t, preview.Stderr)
	assert.Contains(t, preview.Stdout, "SETUP_ACTION_INSTALL_COMMAND")
	assert.NoDirExists(t, f.stateDir)
	bin := f.commandDir
	for _, name := range []string{"leapmux", "lmx"} {
		assert.NoFileExists(t, filepath.Join(bin, name))
	}
	applied := f.run("setup", "--path", "--yes", "--json")
	require.Equal(t, 0, applied.Code, applied.Stdout+applied.Stderr)
	var batch struct {
		Data struct {
			Destinations []struct {
				OperationID string `json:"operation_id"`
				Receipt     struct{ Items []json.RawMessage }
			}
		}
	}
	require.NoError(t, json.Unmarshal([]byte(applied.Stdout), &batch))
	require.Len(t, batch.Data.Destinations, 1)
	result := batch.Data.Destinations[0]
	require.True(t, validSetupOperation(result.OperationID))
	require.Len(t, result.Receipt.Items, 2)
	for _, name := range []string{"leapmux", "lmx"} {
		dst, err := os.Readlink(filepath.Join(bin, name))
		require.NoError(t, err)
		assert.Equal(t, f.config.CommandSource, dst)
	}
	textStatus := f.run("setup", "status")
	require.Equal(t, cli.ExitOK, textStatus.Code, textStatus.Stderr)
	for _, name := range []string{"lmx", "leapmux"} {
		assert.Contains(t, textStatus.Stdout, "First "+name+" on the inspected PATH: "+filepath.Join(bin, name))
	}
	for _, args := range [][]string{{"setup", "result", result.OperationID}, {"setup", "history"}, {"setup", "retire", result.OperationID, "--yes"}} {
		out := f.run(append(args, "--json")...)
		require.Equal(t, 0, out.Code, out.Stdout+out.Stderr)
		assert.Contains(t, out.Stdout, result.OperationID)
	}
	again := f.run("setup", "--path", "--yes", "--json")
	require.Equal(t, 0, again.Code, again.Stdout)
	assert.NotContains(t, again.Stdout, "\"batch_id\"")
}
func TestSetupCLIRetiresUnknownDispatchBeforeReview(t *testing.T) {
	f := newSetupFixture(t)
	h := developertools.New(f.config)
	info, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	op := uuid.NewString()
	require.NoError(t, h.SaveOutgoing(t.Context(), developertools.OutgoingBatch{
		BatchID: uuid.NewString(), AuthorityID: "local",
		Destinations: []developertools.OutgoingDestination{{
			DestinationID: info.DestinationId, RecoveryScopeID: info.RecoveryScopeId,
			OperationID: op, Route: "local", Admission: "unknown",
		}},
	}))
	refused := f.run("setup", "--path", "--dry-run", "--json")
	require.NotEqual(t, 0, refused.Code)
	assert.Contains(t, refused.Stdout, op)
	before := f.run("setup", "history", "--json")
	require.Equal(t, 0, before.Code, before.Stdout)
	assert.Contains(t, before.Stdout, "\"admission\":\"unknown\"")
	retired := f.run("setup", "retire", op, "--yes", "--json")
	require.Equal(t, 0, retired.Code, retired.Stdout)
	assert.Contains(t, retired.Stdout, "SETUP_RUN_STATE_RETIRED")
	after := f.run("setup", "history", "--json")
	assert.Contains(t, after.Stdout, "\"admission\":\"retired\"")
}

func TestLocalSetupCLIRefusesReviewUntilMixedDispatchIsRetired(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("installs POSIX command links")
	}
	isolateCLIEnv(t)
	f := newSetupFixture(t)
	host := developertools.New(f.config)
	status, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	identity := new(setupIdentityHub)
	const owner = "owner"
	identity.owner.Store(owner)
	mux := http.NewServeMux()
	service := connect.NewServer()
	rpc.RegisterWorkerManagementServiceHandler(service, identity)
	connecthttp.Mount(mux, service)
	hub := hubtransporttest.NewServer(t, mux)
	t.Cleanup(hub.Close)
	liveCredentialFor(t, hub.URL)
	local := developertools.OutgoingDestination{
		DestinationID: status.DestinationId, RecoveryScopeID: status.RecoveryScopeId,
		OperationID: uuid.NewString(), Route: "local", Admission: "unknown",
	}
	worker := developertools.OutgoingDestination{DestinationID: "worker-account", WorkerID: "worker", OperationID: uuid.NewString(), Route: hub.URL, Admission: "unknown"}
	batch := developertools.OutgoingBatch{BatchID: uuid.NewString(), AuthorityID: setupAuthority(hub.URL, owner), Destinations: []developertools.OutgoingDestination{local, worker}}
	require.NoError(t, host.SaveOutgoing(t.Context(), batch))

	for _, mode := range []string{"--dry-run", "--yes"} {
		out := f.run("setup", "--path", mode, "--json")
		assert.NotEqual(t, cli.ExitOK, out.Code, out.Stdout)
		assert.Contains(t, out.Stdout, local.OperationID)
		assert.NotContains(t, out.Stdout, worker.OperationID)
		assert.NotContains(t, out.Stdout, "SETUP_ACTION_INSTALL_COMMAND")
		assert.NoFileExists(t, filepath.Join(f.home, ".local", "bin", "leapmux"))
	}
	retired := f.run("setup", "retire", local.OperationID, "--hub", hub.URL, "--yes", "--json")
	require.Equal(t, cli.ExitOK, retired.Code, retired.Stdout+retired.Stderr)
	require.Contains(t, retired.Stdout, "SETUP_RUN_STATE_RETIRED")
	out := f.run("setup", "--path", "--yes", "--json")
	require.Equal(t, cli.ExitOK, out.Code, out.Stdout+out.Stderr)
	assert.FileExists(t, filepath.Join(f.home, ".local", "bin", "leapmux"))
}

func TestCompletionStatusScopesPendingItemsToSelectedFamily(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX Bash and zsh fixtures")
	}
	f := newSetupFixture(t)
	bash, zsh := filepath.Join(f.home, "bash"), filepath.Join(f.home, "zsh")
	for _, exe := range []string{bash, zsh} {
		testutil.WriteExecutable(t, exe, "#!/bin/sh\nexit 1\n")
	}
	generator := filepath.Join(f.home, "generator")
	testutil.WriteCompletionGenerator(t, generator, version.Format(), "fixture completion for leapmux\n")
	f.config.Generator = generator
	f.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{bash, zsh}, Default: zsh}
	}
	bashInstall := f.run("completion", "install", "bash", "--yes", "--json")
	require.Equal(t, cli.ExitOK, bashInstall.Code, bashInstall.Stdout+bashInstall.Stderr)
	protectedSkill := filepath.Join(f.home, ".agents", "skills", "leapmux-review", "SKILL.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(protectedSkill), 0o700))
	require.NoError(t, os.WriteFile(protectedSkill, []byte("keep this unrelated skill"), 0o600))
	mixedInstall := f.run("setup", "--completion", "--shell", "zsh", "--skills", "--yes", "--json")
	require.NotEqual(t, cli.ExitOK, mixedInstall.Code, "the protected skill should require review")
	status := func(args ...string) setupDestinationResult {
		out := f.run(append(args, "--json")...)
		require.Equal(t, cli.ExitOK, out.Code, out.Stdout+out.Stderr)
		var report struct {
			Data struct {
				Destinations []setupDestinationResult
			}
		}
		require.NoError(t, json.Unmarshal([]byte(out.Stdout), &report))
		require.Len(t, report.Data.Destinations, 1)
		return report.Data.Destinations[0]
	}
	all := status("setup", "status")
	require.Len(t, all.History, 2)
	require.True(t, slices.ContainsFunc(all.Outstanding, func(item setupOutstandingItem) bool {
		return slices.Contains(item.Paths, protectedSkill)
	}))
	bashOnly := status("completion", "status", "bash")
	zshOnly := status("completion", "status", "zsh")
	require.Len(t, bashOnly.History, 1)
	require.Len(t, zshOnly.History, 1)
	assert.NotEqual(t, bashOnly.History[0].OperationId, zshOnly.History[0].OperationId)
	require.True(t, slices.ContainsFunc(all.History, func(summary *pb.SetupResultSummary) bool {
		return summary.OperationId == zshOnly.History[0].OperationId && summary.OutstandingItems > zshOnly.History[0].OutstandingItems
	}))
	for _, selected := range []setupDestinationResult{bashOnly, zshOnly} {
		require.NotEmpty(t, selected.Outstanding)
		assert.EqualValues(t, len(selected.Outstanding), selected.History[0].OutstandingItems)
		for _, item := range selected.Outstanding {
			assert.Equal(t, selected.History[0].OperationId, item.OperationID)
		}
	}
	implicit := status("completion", "status")
	assert.Equal(t, zshOnly.History, implicit.History)
	assert.Equal(t, zshOnly.Outstanding, implicit.Outstanding)
}
func TestSetupCLIRepairRequiresCurrentRevisionAndOneResource(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX executable links")
	}
	f := newSetupFixture(t)
	file := filepath.Join(f.home, ".local", "bin", "leapmux")
	require.NoError(t, os.WriteFile(file, []byte("keep this file"), 0600))
	h := developertools.New(f.config)
	state, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	var found *pb.SetupResource
	for _, r := range state.Resources {
		if r.Path == file {
			found = r
			break
		}
	}
	require.NotNil(t, found)
	run := func(rev, flag string, args ...string) cliOutcome {
		return f.run(append([]string{"setup", "repair", "--resource", found.Id, "--revision", rev, flag, "--json"}, args...)...)
	}
	wrong := run("different", "--force", "--yes")
	require.NotEqual(t, 0, wrong.Code)
	preview := run(found.Revision, "--force", "--dry-run")
	require.Equal(t, 0, preview.Code, preview.Stdout)
	assert.Contains(t, preview.Stdout, "SETUP_ACTION_BACK_UP_AND_REPLACE")
	safe := run(found.Revision, "--keep", "--yes")
	require.Equal(t, 0, safe.Code, safe.Stdout)
	assert.Contains(t, safe.Stdout, "SETUP_OUTCOME_KEPT")
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "keep this file", string(raw))
	require.NoError(t, os.WriteFile(file, []byte("replace this revision"), 0600))
	current, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	for _, r := range current.Resources {
		if r.Id == found.Id {
			found = r
			break
		}
	}
	forced := run(found.Revision, "--force", "--yes")
	require.Equal(t, cli.ExitOK, forced.Code, forced.Stdout+forced.Stderr)
	var env struct {
		Data struct {
			Destinations []struct {
				Receipt struct {
					Items []struct {
						Backup string `json:"backup_path"`
					}
				}
			}
		}
	}
	require.NoError(t, json.Unmarshal([]byte(forced.Stdout), &env))
	require.Len(t, env.Data.Destinations, 1)
	require.Len(t, env.Data.Destinations[0].Receipt.Items, 1)
	data, err := os.ReadFile(env.Data.Destinations[0].Receipt.Items[0].Backup)
	require.NoError(t, err)
	assert.Equal(t, "replace this revision", string(data))
	target, err := os.Readlink(file)
	require.NoError(t, err)
	assert.Equal(t, f.config.CommandSource, target)

	assert.NoFileExists(t, filepath.Join(filepath.Dir(file), "lmx"))
}

func TestSetupCLIMultipleWorkersRetainDispatchAfterDisconnect(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX command links")
	}
	local := newSetupFixture(t)
	first, second := id.Generate(), id.Generate()
	offline, foreign := id.Generate(), id.Generate()
	fixtures := map[string]setupCLIFixture{first: newSetupFixture(t), second: newSetupFixture(t)}
	hosts := map[string]*developertools.Host{}
	for worker, fixture := range fixtures {
		config := fixture.config
		config.WorkerID = worker
		orig := config.Account
		config.Account = func(ctx context.Context) (developertools.Account, error) {
			a, e := orig(ctx)
			a.InstallationID = worker
			return a, e
		}
		hosts[worker] = developertools.New(config).ForPrincipal(developertools.Principal{Kind: "worker", UserID: "owner", AuthorityID: "test-hub", WorkerID: worker, PolicyOwnerID: "owner", CanReadFiles: true})
	}
	ipc := &scriptedIPC{callInner: func(req *pb.CallInnerRequest) (*pb.InnerRpcResponse, error) {
		if strings.TrimPrefix(req.Method, "hub.") == rpc.WorkerManagementServiceListWorkersProcedure {
			return marshalReply(t, &pb.ListWorkersResponse{Workers: []*pb.Worker{{Id: first, Online: true, RegisteredBy: "owner"}, {Id: second, Online: true, RegisteredBy: "owner"}, {Id: offline, RegisteredBy: "owner"}, {Id: foreign, Online: true, RegisteredBy: "another-user"}}}), nil
		}
		worker := req.TargetWorkerId
		h := hosts[worker]
		if h == nil {
			return nil, connect.NewError(connect.CodeNotFound, fmt.Sprintf("unexpected Worker %q for %s", worker, req.Method))
		}
		ctx := t.Context()
		var out proto.Message
		var err error
		switch strings.TrimPrefix(req.Method, "worker.") {
		case rpc.WorkerSystemServiceInspectSetupProcedure:
			out, err = h.Inspect(ctx, nil)
		case rpc.WorkerSystemServicePreviewSetupProcedure:
			var q pb.PreviewSetupRequest
			if err = proto.Unmarshal(req.Payload, &q); err == nil {
				out, err = h.Preview(ctx, &q)
			}
		case rpc.WorkerSystemServiceApplySetupProcedure:
			if worker == second {
				return nil, connect.NewError(connect.CodeUnavailable, "fixture Worker disconnected before admission")
			}
			var q pb.ApplySetupRequest
			if err = proto.Unmarshal(req.Payload, &q); err == nil {
				out, err = h.Apply(ctx, &q)
			}
		case rpc.WorkerSystemServiceRetireSetupProcedure:
			var q pb.RetireSetupRequest
			if err = proto.Unmarshal(req.Payload, &q); err == nil {
				out, err = h.Retire(ctx, &q)
			}
		case rpc.WorkerSystemServiceListSetupResultsProcedure:
			var q pb.ListSetupResultsRequest
			if err = proto.Unmarshal(req.Payload, &q); err == nil {
				out, err = h.ListResults(ctx, &q)
			}
		default:
			return nil, connect.NewError(connect.CodeUnimplemented, fmt.Sprintf("unexpected Worker method %s", req.Method))
		}
		if err != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, err.Error())
		}
		return marshalReply(t, out), nil
	}}
	peer := startScriptedIPCWithWhoami(t, ipc, &pb.WhoamiResponse{UserId: "owner", HubUrl: "https://fixture.example"})
	t.Setenv("LEAPMUX_CONTROL_SOCK", peer.SocketURL)
	t.Setenv("LEAPMUX_CONTROL_TOKEN", "ipc-token")
	all := local.run("setup", "status", "--all-destinations", "--json")
	require.Equal(t, cli.ExitOK, all.Code, all.Stdout+all.Stderr)
	var status struct {
		Data struct {
			Destinations []struct {
				Worker  string `json:"worker_id"`
				Skipped string
			}
		}
	}
	require.NoError(t, json.Unmarshal([]byte(all.Stdout), &status))
	require.Len(t, status.Data.Destinations, 4)
	assert.Equal(t, offline, status.Data.Destinations[3].Worker)
	assert.NotEmpty(t, status.Data.Destinations[3].Skipped)
	for _, req := range ipc.unaryRequests() {
		assert.NotEqual(t, offline, req.TargetWorkerId)
		assert.NotEqual(t, foreign, req.TargetWorkerId)
	}
	out := local.run("setup", "--worker", first, "--worker", second, "--path", "--yes", "--json")
	require.Equal(t, cli.ExitFailure, out.Code, out.Stdout+out.Stderr)
	assert.Empty(t, out.Stderr)
	assert.Len(t, strings.Split(strings.TrimSpace(out.Stdout), "\n"), 1)
	var report struct {
		Data struct {
			Destinations []struct {
				ID        string `json:"worker_id"`
				Operation string `json:"operation_id"`
				Error     string
				Receipt   json.RawMessage
			}
		}
	}
	require.NoError(t, json.Unmarshal([]byte(out.Stdout), &report))
	require.Len(t, report.Data.Destinations, 2, out.Stdout)
	a, b := report.Data.Destinations[0], report.Data.Destinations[1]
	assert.Equal(t, first, a.ID)
	require.Empty(t, a.Error, "requests: %v", ipc.unaryRequests())
	assert.NotEmpty(t, a.Receipt)
	assert.Equal(t, second, b.ID)
	require.Contains(t, b.Error, "disconnected")
	assert.FileExists(t, filepath.Join(fixtures[first].home, ".local", "bin", "lmx"))
	assert.NoFileExists(t, filepath.Join(fixtures[second].home, ".local", "bin", "lmx"))
	retired := local.run("setup", "retire", b.Operation, "--yes", "--json")
	require.Equal(t, cli.ExitOK, retired.Code, retired.Stdout+retired.Stderr)
	assert.Contains(t, retired.Stdout, "SETUP_RUN_STATE_RETIRED")
	assert.Contains(t, retired.Stdout, second)
	history := local.run("setup", "history", "--worker", first, "--worker", second, "--json")
	assert.Equal(t, 0, history.Code, history.Stdout)
	assert.Contains(t, history.Stdout, "\"admission\":\"retired\"")
	assert.Contains(t, history.Stdout, "\"admission\":\"admitted\"")
}

func TestSetupCLIConfirmsLiteralProfilePath(t *testing.T) {
	f := newSetupFixture(t)
	executable := filepath.Join(f.home, "pwsh")
	if runtime.GOOS == "windows" {
		executable += ".exe"
	}
	testutil.WriteExecutable(t, executable, "profile identity fixture")
	f.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{executable}, Default: executable}
	}
	path := filepath.Join(f.home, "profile with spaces; $HOME.ps1")
	require.NoError(t, os.WriteFile(path, []byte("preserve the existing profile"), 0600))
	refused := f.run("setup", "resolve-profile", "--shell", "powershell", "--profile-path", path, "--json")
	refused.requireFailure(t, cli.CodeUsage)
	confirmed := f.run("setup", "resolve-profile", "--shell", "powershell", "--profile-path", path, "--yes", "--json")
	require.Equal(t, cli.ExitOK, confirmed.Code, confirmed.Stdout+confirmed.Stderr)
	var response struct{ Data developertools.ProfileReview }
	require.NoError(t, json.Unmarshal([]byte(confirmed.Stdout), &response))
	assert.Equal(t, path, response.Data.Path)
	assert.Equal(t, executable, response.Data.Executable)
	assert.NotEmpty(t, response.Data.ProfileID)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "preserve the existing profile", string(raw))
}

func TestSetupCLIListsLocalRecoveryWithoutCreatingState(t *testing.T) {
	f := newSetupFixture(t)
	out := f.run("setup", "reconcile-local", "--json")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.Contains(t, out.Stdout, "\"units\"")
	missing := f.run("setup", "reconcile-local", "--unit", "absent", "--json")
	assert.NotEqual(t, cli.ExitOK, missing.Code)
	assert.NoDirExists(t, f.stateDir)
}

func TestSetupRefusesEphemeralSSHWritesBeforeConnecting(t *testing.T) {
	isolateCLIEnv(t)
	f := newSetupFixture(t)
	writes := [][]string{
		{"setup", "--path", "--yes"},
		{"skill", "install", "leapmux"},
		{"skill", "uninstall", "leapmux"},
	}
	for _, args := range writes {
		for _, route := range [][]string{{"--ssh=ssh://"}, {"--worker", "ssh:ssh://"}} {
			withRoute := append(slices.Clone(args), route...)
			out := f.run(append(withRoute, "--dry-run=false", "--json")...)
			assert.Contains(t, out.requireFailure(t, cli.CodeUsage).Message, "select a persistent Worker")
		}
	}
	for _, args := range [][]string{
		{"setup", "status"},
		{"setup", "--path", "--dry-run"},
		{"skill", "list"},
		{"skill", "diff", "leapmux"},
		{"skill", "install", "leapmux", "--dry-run"},
		{"skill", "uninstall", "leapmux", "--dry-run"},
	} {
		out := f.run(append(args, "--ssh=ssh://", "--json")...)
		assert.Contains(t, out.requireFailure(t, cli.CodeUsage).Message, "invalid SSH target")
	}
}

func TestSkillMutationDeclaresStandaloneSSHPreviewOnly(t *testing.T) {
	for _, verb := range []string{"install", "uninstall"} {
		root := NewCommand()
		command, _, err := root.Find([]string{"skill", verb})
		require.NoError(t, err)
		inv := &cli.Invocation{Context: t.Context(), Command: command}
		allowed, _ := commandAllowsTemporarySsh(inv)
		assert.False(t, allowed, verb)
		require.NoError(t, command.Flags().Set("dry-run", "true"))
		previewAllowed, _ := commandAllowsTemporarySsh(inv)
		assert.True(t, previewAllowed, verb)
	}
}

func TestSetupCLIReportsAnExplicitUnavailableCommandSource(t *testing.T) {
	f := newSetupFixture(t)
	f.config.CommandSource = ""
	out := f.run("setup", "--path", "--yes", "--json")
	assert.NotEqual(t, cli.ExitOK, out.Code)
	assert.Contains(t, out.Stdout, "\"blocked\"")
	assert.NoDirExists(t, f.stateDir)
}

func TestSetupCLIStartupOptInAloneDoesNotInstallSkills(t *testing.T) {
	f := newSetupFixture(t)
	policy := filepath.Join(f.home, "worker")
	require.NoError(t, os.Mkdir(policy, 0700))
	store, err := developertools.PolicyStoreIdentity(policy)
	require.NoError(t, err)
	cfg := f.config
	cfg.WorkerID = "worker"
	cfg.PolicyDirectory = policy
	h := developertools.New(cfg).ForPrincipal(developertools.Principal{Kind: "worker", AuthorityID: "hub", UserID: "owner", WorkerID: "worker", PolicyOwnerID: "owner", PolicyStoreID: store})
	status, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	cmd := newSetupCommand()
	require.NoError(t, cmd.ParseFlags([]string{"--auto-sync"}))
	sel, err := parseSelection(&cli.Invocation{Command: cmd}, false)
	require.NoError(t, err)
	review, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: sel.intent(status)})
	require.NoError(t, err)
	var actions []pb.SetupAction
	for _, c := range review.Changes {
		if c.Actionable {
			actions = append(actions, c.Action)
			assert.Empty(t, c.FilesJoiningUpdates)
		}
	}
	assert.Equal(t, []pb.SetupAction{pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION}, actions)
}

type setupIdentityHub struct {
	rpc.UnimplementedWorkerManagementServiceHandler
	owner atomic.Value
}

func (h *setupIdentityHub) GetWorkerInventory(context.Context, *pb.GetWorkerInventoryRequest) (*pb.GetWorkerInventoryResponse, error) {
	return &pb.GetWorkerInventoryResponse{OwnerUserId: h.owner.Load().(string)}, nil
}
func TestSetupRecoveryWithExplicitHubUsesTheAuthenticatedOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("installs POSIX command links")
	}
	isolateCLIEnv(t)
	f := newSetupFixture(t)
	out := f.run("setup", "--path", "--yes", "--json")
	require.Equal(t, cli.ExitOK, out.Code, out.Stdout+out.Stderr)
	var batch struct {
		Data struct {
			Destinations []struct {
				ID        string `json:"destination_id"`
				Operation string `json:"operation_id"`
			}
		}
	}
	require.NoError(t, json.Unmarshal([]byte(out.Stdout), &batch))
	require.Len(t, batch.Data.Destinations, 1)
	local := batch.Data.Destinations[0]
	require.True(t, validSetupOperation(local.Operation))
	owner := "owner-A"
	mux := http.NewServeMux()
	cs := connect.NewServer()
	identity := new(setupIdentityHub)
	identity.owner.Store(owner)
	rpc.RegisterWorkerManagementServiceHandler(cs, identity)
	connecthttp.Mount(mux, cs)
	srv := hubtransporttest.NewServer(t, mux)
	t.Cleanup(srv.Close)
	liveCredentialFor(t, srv.URL)
	h := developertools.New(f.config)
	require.NoError(t, h.SaveOutgoing(t.Context(), developertools.OutgoingBatch{BatchID: uuid.NewString(), AuthorityID: setupAuthority(srv.URL, owner), Destinations: []developertools.OutgoingDestination{{DestinationID: local.ID, OperationID: local.Operation, Route: "local", Admission: "unknown"}}}))
	lookup := func() cliOutcome { return f.run("setup", "result", local.Operation, "--hub", srv.URL, "--json") }
	resolved := lookup()
	require.Equal(t, cli.ExitOK, resolved.Code, resolved.Stdout+resolved.Stderr)
	assert.Contains(t, resolved.Stdout, local.Operation)
	identity.owner.Store("owner-B")
	denied := lookup()
	assert.NotEqual(t, cli.ExitOK, denied.Code)
	assert.NotContains(t, denied.Stdout, `"receipt"`)
}

func TestSetupCLIReportsAnUnavailableWindowsSystemDirectory(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires the Windows Program Files selection")
	}
	f := newSetupFixture(t)
	out := f.run("setup", "--cli-dir", "system", "--dry-run", "--json")
	assert.NotEqual(t, cli.ExitOK, out.Code)
	var response struct {
		Data struct {
			Destinations []struct{ Review json.RawMessage }
		}
	}
	require.NoError(t, json.Unmarshal([]byte(out.Stdout), &response), out.Stdout+out.Stderr)
	require.Len(t, response.Data.Destinations, 1)
	var review pb.PreviewSetupResponse
	require.NoError(t, protojson.Unmarshal(response.Data.Destinations[0].Review, &review))
	assert.Empty(t, review.ReviewDigest)
	require.Len(t, review.Changes, 2)
	for _, change := range review.Changes {
		assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, change.Outcome)
		assert.False(t, change.Actionable)
		assert.Empty(t, change.Paths)
	}
	assert.NoDirExists(t, f.stateDir)
}

func TestSetupCLIProjectsStartupOptOutToEveryBashProfile(t *testing.T) {
	command := newSetupCommand()
	require.NoError(t, command.ParseFlags([]string{"--shell", "bash", "--no-startup-file", "bash"}))
	selection, err := parseSelection(&cli.Invocation{Command: command}, false)
	require.NoError(t, err)
	profile := func(id string) *pb.SetupKey {
		return &pb.SetupKey{Option: &pb.SetupKey_StartupProfileId{StartupProfileId: id}}
	}
	intent := selection.intent(&pb.InspectSetupResponse{
		DestinationId: "fixture",
		InstalledShells: []*pb.SetupShellInstallation{
			{ProfileId: "interactive", Shell: pb.SetupShell_SETUP_SHELL_BASH, ProfileResolved: true},
			{ProfileId: "login", Shell: pb.SetupShell_SETUP_SHELL_BASH},
			{ProfileId: "zsh", Shell: pb.SetupShell_SETUP_SHELL_ZSH, ProfileResolved: true},
		},
		Options: []*pb.SetupOption{
			{Key: profile("interactive"), Applicable: true},
			{Key: profile("login")},
			{Key: profile("zsh"), Applicable: true},
		},
	})
	var ids []string
	for _, choice := range intent.Changes {
		if id := choice.Key.GetStartupProfileId(); id != "" {
			assert.False(t, choice.Selected)
			ids = append(ids, id)
		}
	}
	assert.ElementsMatch(t, []string{"interactive", "login"}, ids)
}

const (
	powerShellCompletionFixtureName = "powershell-completion-fixture"
	powerShellCompletionScript      = "Register-ArgumentCompleter -Native -CommandName 'leapmux', 'lmx' -ScriptBlock { 'status' }\n"
)

func TestMain(m *testing.M) {
	// The fixture copy handles generator requests before Go parses test flags.
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") != powerShellCompletionFixtureName {
		os.Exit(m.Run())
	}
	if !slices.Equal(os.Args[1:], []string{"completion", "powershell", "--json"}) {
		os.Exit(2)
	}
	response := map[string]map[string]string{
		"data": {"shell": "powershell", "build_identity": version.Format(), "script": powerShellCompletionScript},
	}
	if err := json.NewEncoder(os.Stdout).Encode(response); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func TestSetupCLIPreviewsAndInstallsPowerShellCompletionWithStartupUpdatesDeclined(t *testing.T) {
	testRoot := setupTestDir(t)
	executable, err := os.Executable()
	require.NoError(t, err)
	binary, err := os.ReadFile(executable)
	require.NoError(t, err)
	generator := filepath.Join(testRoot, powerShellCompletionFixtureName)
	completionDir := filepath.Join(".config", "powershell", "Completions")
	if runtime.GOOS == "windows" {
		generator += ".exe"
		completionDir = filepath.Join("Documents", "PowerShell", "Completions")
	}
	testutil.WriteExecutable(t, generator, string(binary))
	newFixture := func(t *testing.T, home string) setupCLIFixture {
		fixture := setupFixtureAtHome(t, home)
		fixture.config.Generator = generator
		pwsh := filepath.Join(home, "pwsh")
		fixture.config.Shells = func() shelldiscovery.Inventory {
			return shelldiscovery.Inventory{Paths: []string{pwsh}, Default: pwsh}
		}
		return fixture
	}

	args := []string{"completion", "install", "powershell", "--this-computer", "--no-startup-file", "powershell", "--json"}
	completion := filepath.Join(completionDir, "leapmux-completion.ps1")
	t.Run("preview", func(t *testing.T) {
		fixture := newFixture(t, testRoot)
		result := fixture.run(append(slices.Clone(args), "--dry-run")...)
		require.Zero(t, result.Code, result.Stdout+result.Stderr)
		assert.Contains(t, result.Stdout, "SETUP_ACTION_WRITE_COMPLETION")
		assert.NotContains(t, result.Stdout, "SETUP_RECOVERY_RESOLVE_PROFILE")
		assert.NoFileExists(t, filepath.Join(testRoot, completion))
	})
	t.Run("install", func(t *testing.T) {
		home, err := useronly.MkdirTemp(testRoot, "install-")
		require.NoError(t, err)
		fixture := newFixture(t, home)
		result := fixture.run(append(slices.Clone(args), "--yes")...)
		require.Zero(t, result.Code, result.Stdout+result.Stderr)
		assert.NotContains(t, result.Stdout, "SETUP_RECOVERY_RESOLVE_PROFILE")
		installed, err := os.ReadFile(filepath.Join(home, completion))
		require.NoError(t, err)
		assert.Equal(t, powerShellCompletionScript, string(installed))
	})
}
