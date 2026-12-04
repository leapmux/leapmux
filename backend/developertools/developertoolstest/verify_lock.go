// Package developertoolstest provides setup fixtures for Worker lifecycle tests.
package developertoolstest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// HoldVerificationLock starts a real Verify, waits for its journal, then holds
// the account lock while its shell probe returns and Verify tries to finish.
func HoldVerificationLock(t *testing.T) (*developertools.SetupAssociation, func()) {
	t.Helper()
	association := new(developertools.SetupAssociation)
	return association, HoldVerificationLockOn(t, association)
}

// HoldVerificationLockOn runs the same fixture on a caller's association.
func HoldVerificationLockOn(t *testing.T, association *developertools.SetupAssociation) func() {
	t.Helper()
	check, _ := HoldVerificationLockPaused(t, association)
	return check
}

// HoldVerificationLockPaused allows a test to release the held lease before
// its own cleanup while preserving the fixture's account directories.
func HoldVerificationLockPaused(t *testing.T, association *developertools.SetupAssociation) (check func(), release func()) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the test pauses the verification shell on a POSIX FIFO")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	bin := filepath.Join(home, "bin")
	policyDir := filepath.Join(home, "worker")
	require.NoError(t, os.Mkdir(bin, 0o700))
	require.NoError(t, os.Mkdir(policyDir, 0o700))

	fifoPath := filepath.Join(home, "continue-verification")
	out, err := exec.CommandContext(t.Context(), "mkfifo", fifoPath).CombinedOutput()
	require.NoError(t, err, "%s", out)
	fifo, err := os.OpenFile(fifoPath, os.O_RDWR, 0)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, fifo.Close()) })
	shell := filepath.Join(bin, "bash")
	testutil.WriteExecutable(t, shell, "#!/bin/sh\nIFS= read -r next < \"$HOME/continue-verification\"\nprintf '%s\\n' \"$LEAPMUX_SETUP_CHECK_MARK\"\n")
	for _, name := range []string{"leapmux", "lmx"} {
		testutil.WriteExecutable(t, filepath.Join(bin, name), "#!/bin/sh\nexit 0\n")
	}

	config := developertools.Config{
		WorkerID:        "worker",
		PolicyDirectory: policyDir,
		Account: func(context.Context) (developertools.Account, error) {
			return developertools.Account{ID: "user", Name: "user", Home: home, InstallationID: "test"}, nil
		},
		Shells: func() shelldiscovery.Inventory {
			return shelldiscovery.Inventory{Paths: []string{shell}, Default: shell}
		},
		Getenv: func(key string) string {
			if key == "PATH" {
				return bin
			}
			return ""
		},
	}
	descriptor, _, err := association.Publish(t.Context(), developertools.New(config), "authority", "owner")
	require.NoError(t, err)
	host, err := association.Bind(descriptor, "worker", "owner", "", false)
	require.NoError(t, err)
	inventory, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	profile := slices.IndexFunc(inventory.InstalledShells, func(shell *pb.SetupShellInstallation) bool {
		return shell.InteractiveProfile == filepath.Join(home, ".bashrc")
	})
	require.NotEqual(t, -1, profile)
	profileID := inventory.InstalledShells[profile].ProfileId
	var revision string
	for _, resource := range inventory.Resources {
		if resource.Id == profileID {
			revision = resource.Revision
		}
	}
	require.NotEmpty(t, revision)
	op := uuid.NewString()
	verify := &pb.VerifySetupRequest{DestinationId: inventory.DestinationId, OperationId: op, ResourceId: profileID, ResourceRevision: revision}
	finished := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	lockPath := filepath.Join(home, ".local", "state", "leapmux", "developer-tools", "test", "account.lock")
	contended := make(chan struct{})
	var once sync.Once
	var finishing atomic.Bool
	ctx = filelock.WithContentionObserver(ctx, func(f *os.File) {
		if finishing.Load() && f.Name() == lockPath {
			once.Do(func() { close(contended) })
		}
	})
	go func() {
		_, err := host.Verify(ctx, verify)
		finished <- err
	}()
	result := &pb.GetSetupResultRequest{DestinationId: inventory.DestinationId, OperationId: op}
	var ended bool
	var earlyError error
	require.Eventually(t, func() bool {
		select {
		case earlyError = <-finished:
			ended = true
			return true
		default:
		}
		reply, err := host.Result(t.Context(), result)
		return err == nil && reply.GetReceipt().GetState() == pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS
	}, 30*time.Second, 10*time.Millisecond)
	require.Falsef(t, ended, "verification exited before its probe ran: %v", earlyError)
	lock, err := os.OpenFile(lockPath, os.O_RDWR, 0)
	require.NoError(t, err)
	var released sync.Once
	release = func() {
		released.Do(func() {
			cancel()
			require.NoError(t, lock.Close())
			select {
			case err := <-finished:
				require.NoError(t, err)
			case <-time.After(30 * time.Second):
				t.Error("verification did not finish after the test released the account lock")
			}
		})
	}
	t.Cleanup(release)
	before, err := host.Result(t.Context(), result)
	require.NoError(t, err)
	require.NoError(t, filelock.Lock(t.Context(), lock))
	finishing.Store(true)
	_, err = fifo.WriteString("continue\ncontinue\n")
	require.NoError(t, err)
	select {
	case <-contended:
	case err := <-finished:
		finished <- err
		t.Fatalf("Verify finished before it waited for its account lock: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("Verify did not reach its final account lock")
	}
	return func() {
		t.Helper()
		// A public Result takes the account lock this fixture is holding.
		// Check the durable receipt directly while the verifier is still waiting.
		paths, err := filepath.Glob(filepath.Join(filepath.Dir(lock.Name()), "operations", "*", op+".pb"))
		require.NoError(t, err)
		require.Len(t, paths, 1)
		data, err := os.ReadFile(paths[0])
		require.NoError(t, err)
		var journal pb.SetupJournal
		require.NoError(t, proto.Unmarshal(data, &journal))
		require.True(t, proto.Equal(before.Receipt, journal.Receipt))
		require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS, journal.Receipt.State)
		require.Len(t, journal.Receipt.Items, 1)
		require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED, journal.Receipt.Items[0].Outcome)
	}, release
}
