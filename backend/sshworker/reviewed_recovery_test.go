package sshworker

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/sshworker/mux"
)

func reviewedShellRunner(t *testing.T) (string, *Runner) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SSH fixture")
	}
	home := t.TempDir()
	ssh := filepath.Join(home, "ssh")
	testutil.WriteExecutable(t, ssh, `#!/bin/sh
export HOME=`+shellquote.POSIX.Arg(home)+`
cd "$HOME" || exit 1
export PATH="$HOME/path:$PATH"
for command do :; done
exec /bin/sh -c "$command"
`)
	return home, &Runner{SSHBinary: ssh}
}

func TestReviewedLifecycleUnsupportedHelperKeepsBridge(t *testing.T) {
	t.Parallel()
	checkReviewedBridge(t, false)
}

func TestReviewedLifecycleLostRestartReplyKeepsBridge(t *testing.T) {
	t.Parallel()
	checkReviewedBridge(t, true)
}

func checkReviewedBridge(t *testing.T, loseReply bool) {
	t.Helper()
	home, runner := reviewedShellRunner(t)
	dir := filepath.Join(home, "data")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "bin", "gateway"), 0o700))
	called := filepath.Join(home, "ran")
	preflight := ""
	if loseReply {
		preflight = `if [ "$1" = --worker-preflight ]; then
  echo '{"lifecycle":true,"build":{"version":"gateway","commitHash":"","commitTime":"","buildTime":"","branch":""}}'
  exit 0
fi
`
	}
	testutil.WriteExecutable(t, filepath.Join(dir, "bin", "gateway", "leapmux"), "#!/bin/sh\n"+preflight+`
if [ "$1" = _ssh-bridge ]; then
  echo invoked > "$HOME/ran"
  IFS= read -r request
fi
exit 1
`)
	s, err := NewSupervisor(SupervisorConfig{Runner: runner, Version: "gateway"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Shutdown(context.Background())) })
	spec := HostSpec{ID: "host", HubScope: "hub", OwnerUserID: "owner", WorkerID: "worker", Config: &v1.SshHostConfig{Target: "fixture", RemoteDataDir: dir, TransportMode: v1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE}}
	h := s.getOrCreateHostWithoutMutatingLocked(spec)
	h.generation = 1
	h.status.State = v1.SshHostState_SSH_HOST_STATE_CONNECTED
	r, w := io.Pipe()
	t.Cleanup(func() { _ = w.Close() })
	sess := mux.New(r, io.Discard, mux.Config{Closer: r})
	t.Cleanup(func() { _ = sess.Close() })
	h.live = &liveBridge{sess: sess}
	t.Cleanup(func() {
		s.mu.Lock()
		h.live = nil
		s.mu.Unlock()
	})
	caller := ReviewChannel{Owner: spec.OwnerUserID, Hub: spec.HubScope, Lifetime: t, Live: func() bool { return true }}
	target := &v1.SshWorkerLifecycleTarget{HostId: spec.ID, WorkerId: spec.WorkerID, Config: spec.Config, Generation: h.generation, RuntimeId: h.runtimeID, AttemptId: strings.Repeat("1", 32)}
	action := v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_STOP
	if loseReply {
		action = v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_RESTART
	}
	reply := s.ApplyReviewedLifecycle(t.Context(), spec, caller, &v1.ApplySshWorkerLifecycleRequest{
		Target: target, Action: action, ReviewId: strings.Repeat("2", 32),
	})
	if loseReply {
		require.Equal(t, v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_UNCONFIRMED, reply.Outcome)
		require.FileExists(t, called)
	} else {
		require.Equal(t, v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_UNAVAILABLE, reply.Outcome)
		require.NoFileExists(t, called)
	}
	require.NoError(t, sess.Err())
	require.Equal(t, v1.SshHostState_SSH_HOST_STATE_CONNECTED, s.Status(spec.ID).State)
	if loseReply {
		// A later transport failure must not repeat the uncertain launch.
		require.NoError(t, sess.Close())
		s.watchBridgeAndReconnect(testutil.WallClockContext(t), h, spec, h.generation, h.live, nil)
		status := s.Status(spec.ID)
		require.Equal(t, v1.SshHostState_SSH_HOST_STATE_DISCONNECTED, status.State)
		require.Zero(t, status.ReconnectAttempt)
		require.Zero(t, status.NextRetryAtMs)
	}
}

func TestReviewedRecoveryRelativeDirectory(t *testing.T) {
	t.Parallel()
	home, runner := reviewedShellRunner(t)
	const key = "0123456789abcdef"
	dir := filepath.Join(home, "work dir", "ssh")
	promotion := filepath.Join(dir, "bin", "reviewed-"+key)
	require.NoError(t, os.MkdirAll(promotion, 0700))
	testutil.WriteExecutable(t, filepath.Join(promotion, "leapmux"), "#!/bin/sh\necho selected\n")
	spec := HostSpec{Config: &v1.SshHostConfig{Target: "fixture", RemoteDataDir: "work dir/ssh"}}
	session, err := OpenSingleSession(t.Context(), runner, spec.Config, nil)
	require.NoError(t, err)
	defer func() { _ = session.Close() }()
	probe, err := session.Probe(t.Context(), "v1", "v1")
	require.NoError(t, err)
	require.Equal(t, dir, probe.ResolvedDataDir)
	path, _, err := session.ReviewedBinary(key)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(promotion, "leapmux"), path)
}

func TestReviewedRecoveryUsesObservedPromotion(t *testing.T) {
	t.Parallel()
	home, runner := reviewedShellRunner(t)
	dir := filepath.Join(home, "data")
	spec := HostSpec{ID: "host", OwnerUserID: "owner", WorkerID: "worker", DirectHubURL: "https://hub.example.test",
		Config: &v1.SshHostConfig{Target: "fixture", RemoteDataDir: dir, TransportMode: v1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT, BinarySource: v1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING}}
	path := filepath.Join(home, "path")
	cache := filepath.Join(dir, "bin", "gateway-version")
	promotion := filepath.Join(dir, "bin", "reviewed-"+HubKey(spec.OwnerUserID, spec.ID))
	for label, exeDir := range map[string]string{"PATH": path, "cache": cache, "promoted": promotion} {
		require.NoError(t, os.MkdirAll(exeDir, 0o700))
		testutil.WriteExecutable(t, filepath.Join(exeDir, "leapmux"), `#!/bin/sh
case "$1" in
version) echo `+label+`;;
--worker-preflight) printf '%s\n' '{"lifecycle":true,"build":{"version":"`+label+`","commitHash":"","commitTime":"","buildTime":"","branch":""}}';;
_ssh-bridge)
  IFS= read -r request || exit 1
  printf '%s %s\n' `+label+` "$request" >> "$HOME/selected"
  printf '%s\n' '{"ok":true,"worker_id":"worker"}'
  ;;
esac
`)
	}
	s, err := NewSupervisor(SupervisorConfig{Runner: runner, Version: "gateway-version"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Shutdown(context.Background())) })
	for _, automatic := range []bool{false, true} {
		result, err := s.Connect(t.Context(), spec, ConnectOptions{Automatic: automatic})
		require.NoError(t, err)
		require.Equal(t, "promoted", result.Status.GetRemoteWorkerVersion())
	}
	data, err := os.ReadFile(filepath.Join(home, "selected"))
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Len(t, lines, 2)
	for _, line := range lines {
		require.True(t, strings.HasPrefix(line, "promoted "), line)
	}
	require.Contains(t, lines[0], `"transport_mode":"direct"`)
	require.Contains(t, lines[1], `"transport_mode":"automatic_direct"`)
}

func TestReviewedLifecyclePreDispatchRefusalJoinsStageCleanup(t *testing.T) {
	t.Parallel()
	checkReviewedRefusal(t, false)
}

func TestReviewedLifecycleRemoteRefusalJoinsStageCleanup(t *testing.T) {
	t.Parallel()
	checkReviewedRefusal(t, true)
}

func checkReviewedRefusal(t *testing.T, dispatched bool) {
	t.Helper()
	home, runner := reviewedShellRunner(t)
	dir := filepath.Join(home, "data")
	candidate := filepath.Join(home, "candidate")
	testutil.WriteExecutable(t, candidate, `#!/bin/sh
case "$1" in
--worker-preflight) printf '%s\n' '{"lifecycle":true,"build":{"version":"candidate","commitHash":"","commitTime":"","buildTime":"","branch":""}}';;
_ssh-bridge)
  if IFS= read -r request; then
    echo mutation >> "$HOME/mutations"
    echo '{"outcome":"stale","replacement_attempt_id":""}'
  fi
  ;;
esac
`)
	s, err := NewSupervisor(SupervisorConfig{Runner: runner, Version: "1.2.3"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Shutdown(context.Background())) })
	spec := HostSpec{ID: "host", HubScope: "hub", OwnerUserID: "owner", WorkerID: "worker", DirectHubURL: "https://hub.example.test",
		Config: &v1.SshHostConfig{Target: "fixture", RemoteDataDir: dir, TransportMode: v1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT}}
	h := s.getOrCreateHostWithoutMutatingLocked(spec)
	h.generation = 1
	h.status.State = v1.SshHostState_SSH_HOST_STATE_CONNECTED
	target := &v1.SshWorkerLifecycleTarget{HostId: spec.ID, WorkerId: spec.WorkerID, Config: spec.Config, Generation: h.generation, RuntimeId: h.runtimeID, AttemptId: strings.Repeat("1", 32)}
	caller := ReviewChannel{Owner: spec.OwnerUserID, Hub: spec.HubScope, Lifetime: t, Live: func() bool { return true }}
	const stage = "00000000000000010011223344556677"
	session, err := OpenSingleSession(t.Context(), runner, spec.Config, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.proc.Close(); _ = session.proc.Wait() })
	probe, err := session.Probe(t.Context(), "1.2.3", "1.2.3")
	require.NoError(t, err)
	require.NoError(t, session.BeginRefresh(stage))
	sum, err := sha256File(candidate)
	require.NoError(t, err)
	path, err := session.UploadBinary(t.Context(), probe, candidate, sum, "1.2.3", nil)
	require.NoError(t, err)
	build, err := session.InspectRefresh(path)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pending := &stagedRefresh{ctx: ctx, ready: true, id: stage, scope: caller.scope(spec.ID), target: target, session: session, path: path, build: build, done: make(chan struct{}), cancel: cancel}
	s.mu.Lock()
	s.sequenceLocked(pending.scope).last = 1
	h.stagedRefresh = pending
	s.wg.Add(1)
	s.mu.Unlock()
	expiry := s.clock.AfterFunc(2*time.Minute, cancel, "ssh refresh review")
	go s.waitForStageCleanup(h, pending, expiry)

	require.Equal(t, "candidate", build.Version)
	staged, err := filepath.Glob(filepath.Join(dir, ".refresh-*"))
	require.NoError(t, err)
	require.Len(t, staged, 1)
	checks := 0
	invalidated := caller
	invalidated.Live = func() bool {
		checks++
		return dispatched || checks <= 2
	}
	reply := s.ApplyReviewedLifecycle(t.Context(), spec, invalidated, &v1.ApplySshWorkerLifecycleRequest{
		Target: target, StageId: stage, RefreshBuild: build, Action: v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_REFRESH_AND_RESTART, ReviewId: strings.Repeat("2", 32),
	})
	require.Equal(t, 3, checks)
	if dispatched {
		require.Equal(t, v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_STALE, reply.Outcome)
		require.FileExists(t, filepath.Join(home, "mutations"))
	} else {
		require.Equal(t, v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_UNAVAILABLE, reply.Outcome)
		require.NoFileExists(t, filepath.Join(home, "mutations"))
	}
	require.NoDirExists(t, staged[0])
	require.NoError(t, s.DiscardSshWorkerRefresh(t.Context(), caller, spec.ID, stage))
	require.Equal(t, v1.SshHostState_SSH_HOST_STATE_CONNECTED, s.Status(spec.ID).State)
}
