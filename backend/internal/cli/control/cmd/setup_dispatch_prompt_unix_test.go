//go:build !windows

package cmd

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/creack/pty"
	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const setupDispatchConfirmationPrompt = "Apply the reviewed changes? [y/N]"

func runSetupAfterReview(t *testing.T, host *developertools.Host, args []string, beforeConfirmation func()) (int, string) {
	t.Helper()
	cli.ClearNonInteractiveEnv(t)
	master, terminal, err := pty.Open()
	require.NoError(t, err)
	defer func() { _ = master.Close(); _ = terminal.Close() }()

	ctx := cli.WithLocalSetupHost(testutil.DeadlineContext(t), host)
	root := NewCommand()
	completion := &cobra.Command{Use: "completion"}
	AddCompletionManagement(completion)
	root.AddCommand(completion)
	done := make(chan int, 1)
	go func() {
		done <- cli.Execute(ctx, root, args, terminal, terminal, terminal)
		_ = terminal.Close()
	}()

	reader := bufio.NewReader(master)
	var output strings.Builder
	for {
		part, err := reader.ReadString(']')
		output.WriteString(part)
		require.NoError(t, err, "%s", output.String())
		if strings.HasSuffix(output.String(), setupDispatchConfirmationPrompt) {
			break
		}
	}
	beforeConfirmation()
	_, err = master.WriteString("yes\n")
	require.NoError(t, err)
	if _, err := io.Copy(&output, reader); err != nil {
		require.ErrorIs(t, err, syscall.EIO)
	}
	return <-done, output.String()
}

func TestSetupSeparatesLocalObservationAndSharedSaveFailures(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mixed     bool
		blockSave bool
	}{
		{name: "reports only the local destination"},
		{name: "dispatches the healthy Worker", mixed: true},
		{name: "dispatches nothing when the batch cannot be saved", mixed: true, blockSave: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCLIEnv(t)
			local := newBashCompletionSetupFixture(t)
			localHost := developertools.New(local.config)
			localAccount, err := local.config.Account(t.Context())
			require.NoError(t, err)
			args := []string{"completion", "install", "bash", "--this-computer"}
			authority := "local"
			var worker string
			var remote setupCLIFixture
			var remoteHost *developertools.Host
			var ipc *scriptedIPC
			if tc.mixed {
				worker = id.Generate()
				remote = newBashCompletionSetupFixture(t)
				remoteConfig := remote.config
				remoteConfig.WorkerID = worker
				remoteConfig.Account = func(ctx context.Context) (developertools.Account, error) {
					account, err := remote.config.Account(ctx)
					account.InstallationID = worker
					return account, err
				}
				const user, origin = "owner", "https://fixture.example"
				remoteHost = developertools.New(remoteConfig).ForPrincipal(developertools.Principal{
					Kind: "worker", UserID: user, AuthorityID: origin, WorkerID: worker, PolicyOwnerID: user,
				})
				ipc = connectSetupWorker(t, remoteHost, worker, user, origin)
				authority = setupAuthority(origin, user)
				args = append(args, "--worker", worker)
			}
			code, output := runSetupAfterReview(t, localHost, args, func() {
				require.NoDirExists(t, local.stateDir)
				state := filepath.Join(local.stateDir, "leapmux", "developer-tools", localAccount.InstallationID)
				require.NoError(t, os.MkdirAll(state, 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(state, "state.pb"), []byte{0xff}, 0o600))
				if tc.blockSave {
					lock := filepath.Join(state, "account.lock")
					require.NoError(t, os.WriteFile(lock, nil, 0o600))
					require.NoError(t, os.Chmod(lock, 0o644))
				}
			})
			require.Equal(t, cli.ExitFailure, code, output)
			assert.NoDirExists(t, filepath.Join(local.home, ".local", "share", "bash-completion"))
			if tc.mixed {
				applies := 0
				for _, req := range ipc.unaryRequests() {
					if strings.TrimPrefix(req.Method, "worker.") == rpc.WorkerSystemServiceApplySetupProcedure {
						applies++
					}
				}
				if tc.blockSave {
					assert.Zero(t, applies, output)
					assert.NoDirExists(t, filepath.Join(remote.home, ".local", "share", "bash-completion"))
				} else {
					require.Equal(t, 1, applies, output)
				}
			}
			saved, err := localHost.ListOutgoing(t.Context(), authority)
			require.NoError(t, err)
			if tc.blockSave {
				assert.Contains(t, output, "save outgoing setup batch")
				assert.Contains(t, output, "account.lock is wider than this account")
				assert.Empty(t, saved)
				return
			}
			require.Len(t, saved, 1, output)
			destinations := saved[0].Destinations
			require.NotEmpty(t, destinations)
			_, report, prompted := strings.Cut(output, setupDispatchConfirmationPrompt)
			require.True(t, prompted, output)
			assert.Contains(t, report, "  read developer tools settings")
			assert.Contains(t, report, "  Operation "+destinations[0].OperationID)
			assert.Equal(t, "rejected", destinations[0].Admission)
			_, err = localHost.Result(t.Context(), &pb.GetSetupResultRequest{
				DestinationId: destinations[0].DestinationID, OperationId: destinations[0].OperationID, RecoveryScopeId: destinations[0].RecoveryScopeID,
			})
			assert.ErrorIs(t, err, developertools.ErrResultUnavailable)
			if tc.mixed {
				require.Len(t, destinations, 2)
				assert.Equal(t, worker, destinations[1].WorkerID)
				assert.Equal(t, "admitted", destinations[1].Admission)
				for _, name := range []string{"leapmux", "lmx"} {
					content, err := os.ReadFile(filepath.Join(remote.home, ".local", "share", "bash-completion", "completions", name))
					require.NoError(t, err)
					assert.Equal(t, bashSetupFixtureScript, string(content), name)
				}
				result, err := remoteHost.Result(t.Context(), &pb.GetSetupResultRequest{
					DestinationId: destinations[1].DestinationID, OperationId: destinations[1].OperationID, RecoveryScopeId: destinations[1].RecoveryScopeID,
				})
				require.NoError(t, err)
				assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, result.Receipt.State)
			}
		})
	}
}
