//go:build setup_e2e

package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	desktop "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/solo"
	"github.com/leapmux/leapmux/solo/solotest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func newNativeSetupFixtureAccount(t *testing.T) (home, source string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	home = filepath.Join(root, "fixture-home")
	require.NoError(t, os.Mkdir(home, 0o700))
	for k, v := range map[string]string{
		"HOME": home, "USERPROFILE": home, "LEAPMUX_SETUP_TEST_ROOT": root,
		"LEAPMUX_SETUP_TEST_HOME": home, "LEAPMUX_SETUP_TEST_ACCOUNT": "native-lifecycle",
		"LEAPMUX_CONTROL_CLI": "", "LEAPMUX_CONTROL_CONFIG_DIR": filepath.Join(home, "config", "leapmux", "control"), "ZDOTDIR": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_DATA_HOME": filepath.Join(home, "data"), "XDG_STATE_HOME": filepath.Join(home, "state"),
		"BASH_COMPLETION_USER_DIR": "", "CLAUDE_CONFIG_DIR": "", "LOCALAPPDATA": "", "APPDATA": "",
	} {
		t.Setenv(k, v)
	}
	source = filepath.Join(root, "fixture-cli")
	require.NoError(t, os.WriteFile(source, []byte("bundled CLI fixture source"), 0o600))
	return home, source
}

func reviewedDesktopSetup(t *testing.T, app *App, binding string, intent *pb.SetupIntent) (*pb.ApplySetupRequest, *pb.PreviewSetupResponse) {
	t.Helper()
	review, err := nativeSetup(t.Context(), app, binding, &pb.PreviewSetupRequest{Intent: intent}, (*developertools.Host).Preview)
	require.NoError(t, err)
	req := &pb.ApplySetupRequest{Intent: intent, ReviewDigest: review.ReviewDigest, RecoveryScopeId: review.RecoveryScopeId, OperationId: uuid.NewString()}
	for _, change := range review.Changes {
		if change.Actionable {
			req.Approved = append(req.Approved, &pb.SetupApproval{ChangeId: change.Id, UnitId: change.UnitId, Precondition: change.Precondition})
		}
	}
	require.NotEmpty(t, req.Approved)
	return req, review
}

func TestLiveDesktopSetupStopsAfterWorkerChanges(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test checkpoints native command links on Unix")
	}
	for _, mode := range []string{"solo", "distributed"} {
		t.Run(mode, func(t *testing.T) {
			home, source := newNativeSetupFixtureAccount(t)
			setUniqueSoloLocalListen(t)
			app := NewApp("")
			t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
			app.setup = developertools.New(developertools.Config{CommandSource: source})
			var stopWorker func() error
			var restartWorker func() error
			var directHub string
			if mode == "solo" {
				app.startSolo = func(ctx context.Context) (*soloRuntime, error) {
					inst, err := solo.Start(ctx, desktopSoloConfig("", source))
					if err != nil {
						return nil, err
					}
					return &soloRuntime{instance: inst}, nil
				}
				require.NoError(t, app.ConnectSolo(t.Context()))
				stopWorker = app.connection.solo.instance.Stop
			} else {
				hub := solotest.Start(t)
				directHub = hub.LocalListenURL
				t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
				p := mustNewProxy(t, hub.HubURL)
				p.jar.SetCookies(p.base, hub.HTTPClient.Jar.Cookies(p.base))
				ctx, stop := context.WithCancel(app.ctx)
				app.connection = &desktopConnection{proxy: p, ctx: ctx, stop: stop}
				app.localWorker.controlCLI = source
				app.localWorker.workersDir = func() (string, error) { return filepath.Join(home, "workers"), nil }
				app.localWorker.SetDistributedProxy(p)
				req := &desktop.SetLocalWorkerEnabledRequest{ExpectedUserId: hub.UserID, ResetEpoch: app.localWorker.currentEpoch.id, Enabled: true}
				_, err := app.SetLocalWorkerEnabled(t.Context(), req)
				require.NoError(t, err)
				stopWorker = func() error {
					req.Enabled = false
					_, err := app.SetLocalWorkerEnabled(t.Context(), req)
					return err
				}
				restartWorker = func() error {
					req.Enabled = true
					_, err := app.SetLocalWorkerEnabled(t.Context(), req)
					return err
				}
			}
			currentSetup := func() (developertools.SetupDescriptor, bool) {
				association, running, starting := app.associationFor(app.connection)
				if !running || starting || association == nil {
					return developertools.SetupDescriptor{}, false
				}
				return association.Current()
			}
			var descriptor developertools.SetupDescriptor
			require.Eventually(t, func() bool {
				var online bool
				descriptor, online = currentSetup()
				return online
			}, 30*time.Second, 10*time.Millisecond)
			binding := nativeBinding(app.connection.proxy.jar)
			status, err := nativeSetup(t.Context(), app, binding, &pb.InspectSetupRequest{}, (*developertools.Host).Inspect)
			require.NoError(t, err)
			require.Equal(t, home, status.Home)
			require.Equal(t, descriptor.WorkerID, status.WorkerId)

			skillsOnly := &pb.SetupIntent{DestinationId: status.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_SKILLS}}
			request, _ := reviewedDesktopSetup(t, app, binding, skillsOnly)
			seeded, err := nativeSetup(t.Context(), app, binding, request, (*developertools.Host).Apply)
			require.NoError(t, err)
			require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, seeded.Receipt.State)
			policyPath := filepath.Join(descriptor.PolicyDirectory, "skills-state.json")
			oldPolicy, err := os.ReadFile(policyPath)
			require.NoError(t, err)

			intent := proto.CloneOf(skillsOnly)
			intent.Tools = append(intent.Tools, pb.SetupTool_SETUP_TOOL_COMMANDS)
			intent.Changes = []*pb.SetupChoice{{Key: &pb.SetupKey{Option: &pb.SetupKey_StartupUpdates{StartupUpdates: &pb.SetupUnit{}}}, Selected: true}}
			request, preview := reviewedDesktopSetup(t, app, binding, intent)
			var commands []string
			var policyReviewed bool
			for _, change := range preview.Changes {
				if !change.Actionable {
					continue
				}
				if change.Action == pb.SetupAction_SETUP_ACTION_INSTALL_COMMAND {
					commands = append(commands, change.Paths...)
				}
				policyReviewed = policyReviewed || change.Action == pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION && slices.Contains(change.Paths, policyPath)
			}
			require.Len(t, commands, 2)
			require.True(t, policyReviewed)
			stopped := false
			var storage *developertools.Host
			applied, err := nativeSetup(t.Context(), app, binding, request, func(host *developertools.Host, ctx context.Context, req *pb.ApplySetupRequest) (*pb.ApplySetupResponse, error) {
				storage = host
				paused := host.WithAdmission(func(context.Context) (func(), error) {
					if _, err := os.Lstat(commands[0]); err == nil && !stopped {
						stopped = true
						if err := stopWorker(); err != nil {
							return nil, err
						}
					}
					return func() {}, nil
				})
				return paused.Apply(ctx, req)
			})
			require.NoError(t, err)
			require.True(t, stopped)
			require.Equal(t, binding, nativeBinding(app.connection.proxy.jar))
			require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, applied.Receipt.State)
			assert.FileExists(t, commands[0])
			assert.NoFileExists(t, commands[1])
			newPolicy, err := os.ReadFile(policyPath)
			require.NoError(t, err)
			assert.Equal(t, oldPolicy, newPolicy)

			saved, err := storage.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: status.DestinationId, OperationId: request.OperationId})
			require.NoError(t, err)
			assert.True(t, proto.Equal(applied.Receipt, saved.Receipt))
			require.True(t, slices.ContainsFunc(saved.Receipt.Items, func(item *pb.SetupResultItem) bool {
				return slices.Equal(item.Paths, commands[:1]) && item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_APPLIED
			}))
			if mode == "distributed" {
				var output bytes.Buffer
				rpc := NewRPCSession(app, bytes.NewReader(nil), &output, nil)
				call := func(req *desktop.Request) *desktop.Response {
					t.Helper()
					req.ExpectedSessionBinding, req.RequestId = binding, uuid.NewString()
					rpc.dispatch(t.Context(), req, nil)
					frame, err := ReadFrame(&output)
					require.NoError(t, err)
					return frame.GetResponse()
				}
				statusNow, err := nativeSetup(t.Context(), app, binding, &pb.InspectSetupRequest{}, (*developertools.Host).Inspect)
				require.NoError(t, err)
				require.Equal(t, status.DestinationId, statusNow.DestinationId)
				require.NotEqual(t, request.RecoveryScopeId, statusNow.RecoveryScopeId)
				lookup := &pb.GetSetupResultRequest{DestinationId: status.DestinationId, OperationId: request.OperationId,
					RecoveryScopeId: request.RecoveryScopeId}
				reply := call(&desktop.Request{Method: &desktop.Request_GetSetupResult{GetSetupResult: lookup}})
				require.Empty(t, reply.GetError())
				receipt := reply.GetGetSetupResult().GetReceipt()
				require.NotNil(t, receipt)
				assert.Equal(t, saved.Receipt.GetJournalRevision(), receipt.JournalRevision)
				assert.Equal(t, request.OperationId, receipt.OperationId)
				assert.Equal(t, request.RecoveryScopeId, receipt.RecoveryScopeId)
				assert.Contains(t, call(&desktop.Request{Method: &desktop.Request_ResumeSetup{ResumeSetup: &pb.ResumeSetupRequest{
					DestinationId: status.DestinationId, OperationId: request.OperationId, RecoveryScopeId: request.RecoveryScopeId,
				}}}).GetError(), "original setup route")
				assert.Contains(t, call(&desktop.Request{Method: &desktop.Request_RetireSetup{RetireSetup: &pb.RetireSetupRequest{
					DestinationId: status.DestinationId, OperationId: request.OperationId, RecoveryScopeId: request.RecoveryScopeId,
				}}}).GetError(), "original setup route")
				lookup.RecoveryScopeId = statusNow.RecoveryScopeId
				assert.Contains(t, call(&desktop.Request{Method: &desktop.Request_GetSetupResult{GetSetupResult: lookup}}).GetError(),
					developertools.ErrResultUnavailable.Error())
				assert.NoFileExists(t, commands[1])
			}
			if mode == "distributed" {
				t.Run("direct resume through the worker channel", func(t *testing.T) {
					cli := os.Getenv("LEAPMUX_NATIVE_SETUP_FIXTURE_BINARY")
					if cli == "" {
						t.Skip("an explicit setup_e2e CLI binary is required")
					}
					require.NoError(t, restartWorker())
					require.Eventually(t, func() bool {
						current, online := currentSetup()
						return online && current.WorkerID == descriptor.WorkerID && current.OwnerID == descriptor.OwnerID
					}, 30*time.Second, 10*time.Millisecond)
					workerCLI := func(args ...string) ([]byte, error) {
						t.Helper()
						args = append(args, "--hub", directHub, "--worker", descriptor.WorkerID, "--json")
						cmd := exec.CommandContext(t.Context(), cli, args...)
						cmd.Dir = home
						return cmd.CombinedOutput()
					}
					// This request establishes that the same direct owner channel
					// can invoke a method that requires worker:setup.
					inspect, err := workerCLI("setup", "status")
					require.NoError(t, err, "%s", inspect)
					require.Contains(t, string(inspect), status.DestinationId)
					resume, err := workerCLI("setup", "resume", request.OperationId, "--yes")
					var refused *exec.ExitError
					require.ErrorAs(t, err, &refused, "%s", resume)
					// A Worker route can reject the original Desktop scope
					// before lookup or report that its current scope has no receipt.
					assert.True(t, strings.Contains(string(resume), developertools.ErrResultUnavailable.Error()) ||
						strings.Contains(string(resume), "the original setup route is unavailable"),
						"the Worker route must refuse a Desktop operation")
					current, err := storage.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: status.DestinationId, OperationId: request.OperationId})
					require.NoError(t, err)
					assert.True(t, proto.Equal(saved.Receipt, current.Receipt))
					assert.NoFileExists(t, commands[1])
					currentPolicy, err := os.ReadFile(policyPath)
					require.NoError(t, err)
					assert.Equal(t, oldPolicy, currentPolicy)
				})
			}
		})
	}
}
