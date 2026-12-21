package lifecycle

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/lifecycle/lifecycletest"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/atomicfile"
)

func TestObserveHeldLockWithUnreadableTokenIsUnresponsive(t *testing.T) {
	for _, fault := range []string{"missing", "directory"} {
		t.Run(fault, func(t *testing.T) {
			lifecycletest.IsolateRuntimeDir(t)
			r := startTestRuntime(t, RoleWorker, t.TempDir())
			require.NoError(t, os.Remove(r.Paths().ControlToken))
			if fault == "directory" {
				require.NoError(t, os.Mkdir(r.Paths().ControlToken, 0o700))
			}
			status, err := Observe(t.Context(), r.Paths().DataDir)
			require.ErrorIs(t, err, ErrUnresponsive)
			assert.Equal(t, ProcessUnresponsive, status.Process.State)
		})
	}
}

func TestObserveClosesItsControlConnection(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	root := mustCanonical(t, t.TempDir())
	lease, err := AcquireDirectory(NewDirectoryOwner(RoleWorker, root), RoleWorker, root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lease.Close() })
	paths := pathsFor(root)
	holdTestRuntimeLock(t, paths)
	attempt, err := NewAttemptID()
	require.NoError(t, err)
	instance := NewInstanceID(CurrentAccountID(), RoleWorker, root)
	record := RuntimeRecord{
		InstanceID: instance.String(), AttemptID: attempt, Mode: RoleWorker,
		Execution: ExecutionForeground, DataDir: root, PID: os.Getpid(),
		StartedAt: time.Now().UTC(), ControlURL: ControlURL(instance),
	}
	require.NoError(t, WriteRuntimeRecord(paths.RuntimeRecord, record))
	require.NoError(t, WriteControlToken(paths.ControlToken, "control-token"))
	listener, err := locallisten.Listen(record.ControlURL)
	require.NoError(t, err)
	closed := make(chan struct{}, 4)
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			status := Status{InstanceID: new(instance.String()), Attempt: AttemptStatus{ID: new(attempt)}}
			if encodeErr := json.NewEncoder(w).Encode(status); encodeErr != nil {
				t.Errorf("encode control status: %v", encodeErr)
			}
		}),
		ConnState: func(_ net.Conn, state http.ConnState) {
			if state == http.StateClosed {
				closed <- struct{}{}
			}
		},
		ReadHeaderTimeout: 30 * time.Second,
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		require.ErrorIs(t, <-served, http.ErrServerClosed)
	})
	for range 3 {
		_, err := Observe(context.Background(), root)
		require.NoError(t, err)
		select {
		case <-closed:
		case <-time.After(30 * time.Second):
			t.Fatal("status observation retained an idle control connection")
		}
	}
}

func TestHeldRuntimeWithoutRecordIsUnresponsive(t *testing.T) {
	root := mustCanonical(t, t.TempDir())
	directory, err := AcquireDirectory(NewDirectoryOwner(RoleHub, root), RoleHub, root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = directory.Close() })
	holdTestRuntimeLock(t, pathsFor(root))
	status, err := Observe(context.Background(), root)
	require.ErrorIs(t, err, ErrUnresponsive)
	assert.Equal(t, ProcessUnresponsive, status.Process.State)
}

func TestWaitForRuntimeReleaseRefusesAProbeFailure(t *testing.T) {
	root := mustCanonical(t, t.TempDir())
	paths := pathsFor(root)
	// A directory where the lock file belongs cannot be probed.
	require.NoError(t, os.MkdirAll(paths.RuntimeLock, 0o700))
	// The deadline only keeps a regression from hanging the test: a probe
	// failure must end the wait at once, not when the deadline passes.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := WaitForRuntimeRelease(ctx, paths)
	require.Error(t, err, "an unreadable or invalid lock is not proof of completed shutdown")
	assert.NotErrorIs(t, err, context.DeadlineExceeded)
}

func TestWaitForRuntimeReleaseEndsWithTheContextWhileTheLockIsHeld(t *testing.T) {
	root := mustCanonical(t, t.TempDir())
	paths := pathsFor(root)
	holdTestRuntimeLock(t, paths)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, WaitForRuntimeRelease(ctx, paths), context.Canceled)
}

func TestWaitForRuntimeReleaseReturnsOnceTheHolderReleasesTheLock(t *testing.T) {
	root := mustCanonical(t, t.TempDir())
	paths := pathsFor(root)
	lock := holdTestRuntimeLock(t, paths)
	clock := testutil.NewQuartzMock(t)
	retry := clock.Trap().NewTimer(runtimeReleaseRetryTag)
	t.Cleanup(retry.Close)
	ctx := testutil.DeadlineContext(t)
	released := make(chan error, 1)
	go func() { released <- waitForRuntimeRelease(ctx, paths, clock) }()
	// The wait arms its retry timer only after a probe finds the lock held.
	assert.Equal(t, 100*time.Millisecond, testutil.WaitForTimer(t, ctx, retry))
	select {
	case err := <-released:
		require.FailNow(t, "the wait returned while the lock was held", "%v", err)
	default:
	}
	// The holder releases the lock, and the next probe ends the wait.
	require.NoError(t, lock.Close())
	clock.Advance(100 * time.Millisecond).MustWait(ctx)
	select {
	case err := <-released:
		require.NoError(t, err)
	case <-ctx.Done():
		require.FailNow(t, "the wait did not return after the holder released the lock")
	}
}

// holdTestRuntimeLock takes the runtime lock of paths for the rest of the
// test, as a running instance holds it.
func holdTestRuntimeLock(t *testing.T, paths Paths) *os.File {
	t.Helper()
	require.NoError(t, atomicfile.MkdirAllPrivate(filepath.Dir(paths.RuntimeLock)))
	lock, err := filelock.Open(paths.RuntimeLock, false)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Close() })
	held, err := filelock.TryLock(lock)
	require.NoError(t, err)
	require.True(t, held)
	return lock
}

func TestWaitForRuntimeReleaseReturnsOnceTheLockIsFree(t *testing.T) {
	for _, test := range []struct {
		name     string
		lockFile bool
	}{
		{"no lock file", false},
		{"an unlocked lock file", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := mustCanonical(t, t.TempDir())
			paths := pathsFor(root)
			require.NoError(t, atomicfile.MkdirAllPrivate(filepath.Dir(paths.RuntimeLock)))
			if test.lockFile {
				lock, err := filelock.Open(paths.RuntimeLock, false)
				require.NoError(t, err)
				require.NoError(t, lock.Close())
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			require.NoError(t, WaitForRuntimeRelease(ctx, paths))
		})
	}
}

func TestObserveRejectsDifferentInstanceResponse(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	first := startTestRuntime(t, RoleWorker, t.TempDir())
	second := startTestRuntime(t, RoleWorker, t.TempDir())
	firstLease, secondLease := first.Lease(), second.Lease()
	t.Cleanup(func() {
		_ = firstLease.Close()
		_ = secondLease.Close()
	})
	record := first.Record()
	record.ControlURL = second.Record().ControlURL
	require.NoError(t, WriteRuntimeRecord(first.Paths().RuntimeRecord, record))
	otherToken, err := ReadControlToken(second.Paths().ControlToken)
	require.NoError(t, err)
	require.NoError(t, WriteControlToken(first.Paths().ControlToken, otherToken))
	status, err := Observe(context.Background(), firstLease.Path())
	require.Error(t, err, "an authenticated response from another instance is not this instance's status")
	assert.Equal(t, ProcessUnresponsive, status.Process.State)
	assert.Equal(t, new(first.Record().InstanceID), status.InstanceID)
	assert.False(t, first.StopRequested())
	assert.False(t, second.StopRequested())
}

// A held runtime lock whose endpoint does not answer is reported as
// unresponsive, never stopped: the evidence says the process still
// exists, and a missing endpoint alone cannot outweigh it.
func TestHeldRuntimeWithoutEndpointIsUnresponsive(t *testing.T) {
	runDir := lifecycletest.IsolateRuntimeDir(t)
	root := filepath.Join(t.TempDir(), "held")
	paths := pathsFor(mustCanonical(t, root))
	require.NoError(t, atomicfile.MkdirAllPrivate(paths.Dir))

	// A published record and token, and a runtime lock this test holds.
	holdTestRuntimeLock(t, paths)
	require.NoError(t, WriteControlToken(paths.ControlToken, "token-material"))
	record := RuntimeRecord{
		InstanceID: "held0000000000001",
		AttemptID:  "b9a0425886d148f68a8f94716ed47a78",
		Mode:       RoleWorker,
		Execution:  ExecutionService,
		DataDir:    mustCanonical(t, root),
		PID:        4127,
		ControlURL: "unix:" + runDir + "/nonexistent.sock",
	}
	require.NoError(t, WriteRuntimeRecord(paths.RuntimeRecord, record))

	status, err := Observe(context.Background(), root)
	require.ErrorIs(t, err, ErrUnresponsive)
	assert.Equal(t, ProcessUnresponsive, status.Process.State,
		"a held lock with a silent endpoint is unresponsive, never stopped")
	assert.Equal(t, new(record.AttemptID), status.Attempt.ID)
}

// A released lock without a saved outcome reports stopped.
func TestObserveReportsAReleasedLockAsStopped(t *testing.T) {
	root := filepath.Join(t.TempDir(), "gone")
	paths := pathsFor(mustCanonical(t, root))
	require.NoError(t, atomicfile.MkdirAllPrivate(paths.Dir))
	record := RuntimeRecord{
		InstanceID: "gone0000000000001",
		AttemptID:  "c9a0425886d148f68a8f94716ed47a78",
		Mode:       RoleWorker,
		Execution:  ExecutionService,
		DataDir:    mustCanonical(t, root),
		PID:        4127,
		ControlURL: "unix:/nonexistent.sock",
	}
	require.NoError(t, WriteRuntimeRecord(paths.RuntimeRecord, record))

	status, err := Observe(context.Background(), root)
	require.NoError(t, err)
	assert.Equal(t, ProcessStopped, status.Process.State)
}

// A directory nothing claims reads as stopped with no error.
func TestObserveAcceptsAnUnclaimedDirectory(t *testing.T) {
	status, err := Observe(context.Background(), filepath.Join(t.TempDir(), "nothing"))
	require.NoError(t, err)
	assert.Equal(t, ProcessStopped, status.Process.State)
	assert.Equal(t, RegistrationNotApplicable, status.Registration.State)
}

func TestProcessReportsRunningDoesNotProbeTheStartupLock(t *testing.T) {
	root := mustCanonical(t, t.TempDir())
	paths := pathsFor(root)
	// A directory at the lock path makes any attempt to open it as a lock fail.
	// The child has not published its record, so readiness can be checked now.
	require.NoError(t, os.MkdirAll(paths.RuntimeLock, 0o700))
	running, err := ProcessReportsRunning(t.Context(), root, os.Getpid())
	require.NoError(t, err)
	assert.False(t, running)
	for _, invalid := range []int{0, -1} {
		running, err := ProcessReportsRunning(t.Context(), root, invalid)
		require.Error(t, err)
		assert.False(t, running)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	running, err = ProcessReportsRunning(ctx, root, os.Getpid())
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, running)
}

func TestProcessReportsRunningRequiresTheLiveProcessAndAttempt(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	r := startTestRuntime(t, RoleWorker, t.TempDir())
	root := r.Paths().DataDir
	original := r.Record()
	running, err := ProcessReportsRunning(t.Context(), root, original.PID)
	require.NoError(t, err)
	require.True(t, running)

	running, err = ProcessReportsRunning(t.Context(), root, original.PID+1)
	require.NoError(t, err)
	assert.False(t, running)

	// The record alone cannot prove which process answered.
	record := original
	record.PID++
	require.NoError(t, WriteRuntimeRecord(r.Paths().RuntimeRecord, record))
	running, err = ProcessReportsRunning(t.Context(), root, record.PID)
	require.NoError(t, err)
	assert.False(t, running)

	record = original
	record.AttemptID, err = NewAttemptID()
	require.NoError(t, err)
	require.NoError(t, WriteRuntimeRecord(r.Paths().RuntimeRecord, record))
	running, err = ProcessReportsRunning(t.Context(), root, record.PID)
	require.Error(t, err)
	assert.False(t, running)

	require.NoError(t, WriteRuntimeRecord(r.Paths().RuntimeRecord, original))
	require.NoError(t, WriteControlToken(r.Paths().ControlToken, "different-token"))
	running, err = ProcessReportsRunning(t.Context(), root, original.PID)
	require.Error(t, err)
	assert.False(t, running)
}

// A daemon started without XDG_RUNTIME_DIR (such as a Linux systemd boot unit)
// must still be observable and stoppable from an interactive shell whose
// XDG_RUNTIME_DIR points elsewhere.
func TestObserveAndStopWorkAcrossDifferentRuntimeDirs(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	r := startTestRuntime(t, RoleSolo, t.TempDir())
	r.SetReadiness(ReadinessReady)
	root := r.Paths().DataDir

	// Switch the caller to an unrelated XDG_RUNTIME_DIR (and clear the
	// LEAPMUX_RUNTIME_DIR override) to mimic a login shell inspecting a boot
	// service.
	releaseOp, err := OperationLock(root)
	require.NoError(t, err)
	defer releaseOp()

	t.Setenv("LEAPMUX_RUNTIME_DIR", "")
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())

	_, opErr := OperationLock(root)
	require.ErrorIs(t, opErr, ErrOperationInUse, "OperationLock must contend across different XDG_RUNTIME_DIR values")

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	status, err := Observe(ctx, root)
	require.NoError(t, err)
	assert.Equal(t, ProcessRunning, status.Process.State)
	require.NotNil(t, status.Readiness)
	assert.Equal(t, ReadinessReady, *status.Readiness)

	record, err := ReadRuntimeRecord(PathsOf(root).RuntimeRecord)
	require.NoError(t, err)
	_, err = RequestStop(ctx, record)
	require.NoError(t, err)
	assert.True(t, r.StopRequested())
}

func TestWorkerLifecyclePinnedClient(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	r := startTestRuntime(t, RoleWorker, t.TempDir())
	record := r.Record()
	r.SetRegistration(RegistrationStatus{State: RegistrationRegistered, WorkerID: new("worker")})
	req := WorkerLifecycleRequest{InstanceID: record.InstanceID, AttemptID: record.AttemptID, WorkerID: "worker", ReviewID: "receipt", Action: "restart", Probe: true}
	var calls atomic.Int32
	r.SetWorkerLifecycle(func(ctx context.Context, request WorkerLifecycleRequest) (WorkerLifecycleResponse, error) {
		if request.Probe {
			return WorkerLifecycleResponse{Executable: "/bin/fixture"}, nil
		}
		calls.Add(1)
		return WorkerLifecycleResponse{Accepted: true, Executable: "/bin/fixture", AttemptID: request.AttemptID, OperationID: "operation"}, nil
	})
	reply, err := RequestWorkerLifecycle(t.Context(), record, req)
	require.NoError(t, err)
	require.Equal(t, "/bin/fixture", reply.Executable)
	require.False(t, r.StopRequested())
	bad := req
	bad.AttemptID = "changed"
	_, err = RequestWorkerLifecycle(t.Context(), record, bad)
	require.ErrorIs(t, err, ErrReviewRefused)
	bad = req
	bad.WorkerID = "changed"
	_, err = RequestWorkerLifecycle(t.Context(), record, bad)
	require.ErrorIs(t, err, ErrReviewRefused)
	require.Zero(t, calls.Load())
	req.Probe = false
	reply, err = RequestWorkerLifecycle(t.Context(), record, req)
	require.NoError(t, err)
	require.Equal(t, "operation", reply.OperationID)
	select {
	case <-r.StopSignal():
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("missing stop")
	}
	require.EqualValues(t, 1, calls.Load())
}
