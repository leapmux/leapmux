package servicelaunch

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/solo/solotest"
	"github.com/leapmux/leapmux/tunnel"
)

// TestNativeWorkerLifecycle must never install a service outside the disposable account.
func TestNativeWorkerLifecycle(t *testing.T) {
	fixture := readServiceAccountFixture(t)
	binary := testBinaryPath(t)
	cli.ClearNonInteractiveEnv(t)
	assertNativeCLIPrerequisites(t)
	account, err := user.Current()
	require.NoError(t, err)
	environment := nativeServiceCLIEnvironment(account)
	hub := solotest.Start(t)
	client := rpc.NewWorkerManagementServiceClient(connect.NewClient(connecthttp.NewTransport(hub.HTTPClient, hub.HubURL, connecthttp.WithReadMaxBytes(0))))
	for _, startup := range []lifecycle.StartupKind{lifecycle.StartupLogin, lifecycle.StartupBoot} {
		t.Run(string(startup), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
			defer cancel()
			if startup == lifecycle.StartupLogin {
				sessions, err := NewSessionMonitor().Sessions(ctx, AccountRef{ID: fixture.AccountID, Name: account.Username})
				require.NoError(t, err)
				if !slices.ContainsFunc(sessions, func(s Session) bool { return s.Kind.Applicable() }) {
					t.Skip("login startup requires an applicable graphical session")
				}
			}
			root, err := lifecycle.CanonicalDir(t.TempDir())
			require.NoError(t, err)
			config := filepath.Join(root, "worker.yaml")
			args := func(verb string) []string {
				return []string{"daemon", "worker", verb, "--data-dir", root, "--config", config}
			}
			token, err := client.CreateRegistrationKey(ctx, &v1.CreateRegistrationKeyRequest{})
			require.NoError(t, err)
			register := exec.CommandContext(ctx, binary, append(args("register"), "--hub", hub.HubURL, "--registration-key-stdin")...)
			register.Dir, register.Env, register.Stdin = root, environment, strings.NewReader(token.RegistrationKey)
			require.NoError(t, register.Run())
			run := func(verb string, flags ...string) {
				t.Helper()
				result := runNativeCLICommand(ctx, nativeCLICommand{program: binary, args: append(args(verb), flags...), directory: root, environment: environment, account: account.Username, password: nativeCLIFixturePassword(fixture)})
				require.NoError(t, result.err, "%s: %s", verb, result.output)
			}
			manager := nativeIntegrationManager(t, fixture, binary)
			spec, err := LaunchSpecFromService(lifecycle.ServiceSpec{
				InstanceID: lifecycle.NewInstanceID(fixture.AccountID, lifecycle.RoleWorker, root).String(),
				Mode:       lifecycle.RoleWorker, Startup: startup, AccountID: fixture.AccountID, AccountName: account.Username,
				Executable: binary, WorkingDirectory: account.HomeDir, ConfigFile: config, DataDirectory: root,
			})
			require.NoError(t, err)
			t.Cleanup(func() {
				cleanup, finish := context.WithTimeout(context.Background(), time.Minute)
				defer finish()
				native, inspectErr := manager.Inspect(cleanup, spec)
				require.NoError(t, inspectErr)
				if native.Running {
					require.NoError(t, manager.Stop(cleanup, spec))
				}
				if native.Installed {
					require.NoError(t, manager.Remove(cleanup, spec))
				}
			})
			run("start", "--startup="+string(startup), "--yes")
			saved, err := lifecycle.ReadServiceSpecOf(lifecycle.PathsOf(root))
			require.NoError(t, err)
			require.Equal(t, spec.InstanceID, saved.InstanceID)
			spec, err = LaunchSpecFromService(saved)
			require.NoError(t, err)
			var workerID string
			ready := func(previous string) lifecycle.RuntimeRecord {
				t.Helper()
				var record lifecycle.RuntimeRecord
				require.Eventually(t, func() bool {
					status, err := lifecycle.Observe(ctx, root)
					if err != nil || status.Execution == nil || *status.Execution != lifecycle.ExecutionService || status.Connection.State != lifecycle.ConnectionConnected || status.Registration.WorkerID == nil || status.Readiness == nil || *status.Readiness != lifecycle.ReadinessReady {
						return false
					}
					record, err = lifecycle.ReadRuntimeRecord(lifecycle.PathsOf(root).RuntimeRecord)
					if err != nil || record.AttemptID == previous || status.Attempt.ID == nil || *status.Attempt.ID != record.AttemptID {
						return false
					}
					if workerID == "" {
						workerID = *status.Registration.WorkerID
					}
					return workerID == *status.Registration.WorkerID
				}, time.Minute, 100*time.Millisecond)
				require.NotEqual(t, hub.WorkerID, workerID)
				return record
			}
			inspect := func() NativeStatus {
				t.Helper()
				state, err := manager.Inspect(ctx, spec)
				require.NoError(t, err)
				require.True(t, state.Installed && state.DefinitionMatches)
				return state
			}
			stopped := func() {
				t.Helper()
				require.Eventually(t, func() bool {
					state, err := manager.Inspect(ctx, spec)
					held, lockErr := lifecycle.ProbeRuntimeLock(lifecycle.PathsOf(root))
					return err == nil && lockErr == nil && !held && !state.Running
				}, time.Minute, 100*time.Millisecond)
				require.False(t, inspect().Running)
			}
			open := func(id string) *tunnel.Channel {
				t.Helper()
				ch, err := tunnel.OpenChannel(ctx, hub.HubURL, id, &tunnel.OpenChannelOptions{HTTPClient: hub.HTTPClient, WebSocketHTTPClient: hub.HTTPClient, LifetimeContext: ctx, ExpectedUserID: hub.UserID})
				require.NoError(t, err)
				return ch
			}
			call := func(ch *tunnel.Channel, method string, in, out proto.Message) {
				t.Helper()
				payload, err := proto.Marshal(in)
				require.NoError(t, err)
				reply, err := ch.CallRPC(ctx, method, payload)
				require.NoError(t, err)
				require.NoError(t, channelwire.ErrorOf(reply.GetError()))
				require.NoError(t, proto.Unmarshal(reply.GetPayload(), out))
			}
			info := func(ch *tunnel.Channel) *v1.GetWorkerSystemInfoResponse {
				result := new(v1.GetWorkerSystemInfoResponse)
				call(ch, rpc.WorkerSystemServiceGetWorkerSystemInfoProcedure, &v1.GetWorkerSystemInfoRequest{}, result)
				return result
			}
			apply := func(action v1.WorkerLifecycleAction, attempt string, beforeApply func(string)) string {
				t.Helper()
				ch := open(workerID)
				defer ch.Close()
				require.Equal(t, attempt, info(ch).AttemptId)
				var receipt v1.ReviewWorkerLifecycleResponse
				call(ch, rpc.WorkerSystemServiceReviewWorkerLifecycleProcedure, &v1.ReviewWorkerLifecycleRequest{Action: action, AttemptId: attempt}, &receipt)
				if beforeApply != nil {
					beforeApply(receipt.OperationId)
				}
				var result v1.ApplyWorkerLifecycleResponse
				call(ch, rpc.WorkerSystemServiceApplyWorkerLifecycleProcedure, &v1.ApplyWorkerLifecycleRequest{ReviewId: receipt.ReviewId}, &result)
				require.Equal(t, v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_ACCEPTED, result.Outcome)
				return receipt.OperationId
			}
			first := ready("")
			assertForeignNativeControlDenied(t, first.ControlURL)
			parent := inspect().PID
			op := apply(v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_RESTART, first.AttemptID, nil)
			require.NotEmpty(t, op)
			next := ready(first.AttemptID)
			require.NotEqual(t, first.PID, next.PID)
			require.Equal(t, parent, inspect().PID)
			fresh := open(workerID)
			observed := info(fresh)
			fresh.Close()
			require.Equal(t, next.AttemptID, observed.AttemptId)
			require.Equal(t, op, observed.RestartOperationId)
			t.Logf("%s %s %s supervisor %d replaced %d with %d and reconnected", runtime.GOOS, startup, binary, parent, first.PID, next.PID)
			apply(v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_STOP, next.AttemptID, nil)
			stopped()
			statusCommand := exec.CommandContext(ctx, binary, append(args("status"), "--json")...)
			statusCommand.Dir, statusCommand.Env = root, environment
			output, err := statusCommand.Output()
			var statusExit *exec.ExitError
			require.ErrorAs(t, err, &statusExit)
			require.Equal(t, cli.ExitStopped, statusExit.ExitCode())
			var envelope struct {
				Data lifecycle.Status `json:"data"`
			}
			require.NoError(t, json.Unmarshal(output, &envelope))
			require.Equal(t, lifecycle.ProcessStopped, envelope.Data.Process.State)
			require.NotNil(t, envelope.Data.Mode)
			require.Equal(t, lifecycle.RoleWorker.String(), *envelope.Data.Mode)
			require.True(t, envelope.Data.Configured)
			live := open(hub.WorkerID)
			require.NotNil(t, info(live).Build)
			live.Close()
			run("start", "--yes")
			current := ready(next.AttemptID)
			run("status")
			run("restart", "--yes")
			current = ready(current.AttemptID)
			require.True(t, inspect().Running)

			// Windows requires a stopped service or task before changing its
			// definition. Install and start the altered definition through the
			// fixture's manager while leaving the saved service spec in place.
			require.NoError(t, manager.Stop(ctx, spec))
			stopped()
			drifted := spec
			drifted.WorkingDirectory = root
			require.NotEqual(t, spec.WorkingDirectory, drifted.WorkingDirectory)
			require.NoError(t, manager.Install(ctx, drifted))
			require.NoError(t, manager.Start(ctx, drifted))
			current = ready(current.AttemptID)
			drift, err := manager.Inspect(ctx, spec)
			require.NoError(t, err)
			require.True(t, drift.Installed)
			require.True(t, drift.Running)
			require.False(t, drift.DefinitionMatches)
			beforeRepair, err := lifecycle.ReadServiceSpecOf(lifecycle.PathsOf(root))
			require.NoError(t, err)
			require.Equal(t, saved, beforeRepair)
			run("restart", "--yes")
			current = ready(current.AttemptID)
			require.True(t, inspect().Running)
			afterRepair, err := lifecycle.ReadServiceSpecOf(lifecycle.PathsOf(root))
			require.NoError(t, err)
			require.Equal(t, beforeRepair, afterRepair)

			run("restart", "--yes", "--log-level", "debug")
			current = ready(current.AttemptID)
			saved, err = lifecycle.ReadServiceSpecOf(lifecycle.PathsOf(root))
			require.NoError(t, err)
			spec, err = LaunchSpecFromService(saved)
			require.NoError(t, err)
			ownerPID := inspect().PID
			gate := filepath.Join(root, "native-lifecycle-readiness")
			apply(v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_RESTART, current.AttemptID, func(operation string) {
				require.NoError(t, os.WriteFile(gate, []byte(operation), 0o600))
			})
			require.Eventually(t, func() bool {
				entered, readErr := os.ReadFile(gate + ".entered")
				status, observeErr := lifecycle.Observe(ctx, root)
				if readErr != nil || observeErr != nil || status.Attempt.ID == nil || *status.Attempt.ID == current.AttemptID ||
					status.Process.PID == nil || status.Process.State != lifecycle.ProcessRunning ||
					status.Readiness == nil || *status.Readiness != lifecycle.ReadinessStarting {
					return false
				}
				return string(entered) == strconv.Itoa(*status.Process.PID)
			}, time.Minute, 100*time.Millisecond, "the replacement must be waiting before local readiness")
			require.Equal(t, ownerPID, inspect().PID)
			require.NoError(t, manager.Stop(ctx, spec))
			stopped()
			paths := lifecycle.PathsOf(root)
			held, err := lifecycle.ProbeLockAt(paths.WorkerSupervisorLock())
			require.NoError(t, err)
			require.False(t, held)
		})
	}
}
