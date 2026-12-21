package sshworker

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/sshworker/mux"
)

func TestReviewedLifecycle(t *testing.T) {
	t.Parallel()
	s, err := NewSupervisor(SupervisorConfig{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Shutdown(context.Background())) })
	spec := HostSpec{OwnerUserID: "owner", ID: "host", HubScope: "scope", WorkerID: "worker", DirectHubURL: "https://hub.example.test", Config: &v1.SshHostConfig{TransportMode: v1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT, Target: "fixture"}}
	h := s.getOrCreateHostWithoutMutatingLocked(spec)
	h.generation = 1
	h.status.State = v1.SshHostState_SSH_HOST_STATE_CONNECTED
	c := ReviewChannel{Owner: spec.OwnerUserID, Hub: spec.HubScope, Lifetime: t, Live: func() bool { return true }}
	target := &v1.SshWorkerLifecycleTarget{HostId: spec.ID, Config: spec.Config, Generation: h.generation, RuntimeId: h.runtimeID, WorkerId: spec.WorkerID, AttemptId: "00112233445566778899aabbccddeeff"}
	require.True(t, s.matchesReviewedLocked(h, spec, c, target))
	const id = "00000000000000011111222233334444"
	require.NoError(t, s.DiscardSshWorkerRefresh(t.Context(), c, spec.ID, id))
	_, err = s.StageSshWorkerRefresh(t.Context(), spec, c, target, id)
	require.ErrorIs(t, err, ErrHostChanged)
	for _, bad := range []string{"", "1", "00000000000000001111222233334444", "0000000000000001X111222233334444"} {
		require.Error(t, s.DiscardSshWorkerRefresh(t.Context(), c, spec.ID, bad))
	}
	require.Nil(t, h.stagedRefresh)
	require.Error(t, s.DiscardSshWorkerRefresh(t.Context(), c, "unknown", id))
	target.Generation++
	require.False(t, s.matchesReviewedLocked(h, spec, c, target))
}

func TestReviewedLifecycleCleanupRetention(t *testing.T) {
	t.Parallel()
	clk := testutil.NewQuartzMock(t)
	s, err := NewSupervisor(SupervisorConfig{Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Shutdown(context.Background())) })
	spec := HostSpec{OwnerUserID: "alice", HubScope: "scope", ID: "host", Config: &v1.SshHostConfig{Target: "fixture"}}
	c := ReviewChannel{Owner: spec.OwnerUserID, Hub: spec.HubScope, Lifetime: t, Live: func() bool { return true }}
	key := c.scope(spec.ID)
	h := s.getOrCreateHostWithoutMutatingLocked(spec)
	seq := s.sequenceLocked(key)
	const first = "00000000000000011111222233334444"
	const second = "00000000000000021111222233334444"
	const third = "00000000000000031111222233334444"
	newStage := func(id string) *stagedRefresh {
		n, err := stageSequence(id)
		require.NoError(t, err)
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		st := &stagedRefresh{ctx: ctx, cancel: cancel, id: id, scope: key, done: make(chan struct{})}
		s.mu.Lock()
		defer s.mu.Unlock()
		h.stagedRefresh = st
		seq.last = n
		s.wg.Add(1)
		return st
	}
	s.finishStage(h, newStage(first))
	other := c
	other.Owner = "other"
	require.ErrorIs(t, s.DiscardSshWorkerRefresh(t.Context(), other, spec.ID, first), errCleanupUnconfirmed)
	live := newStage(second)
	require.NoError(t, s.DiscardSshWorkerRefresh(t.Context(), c, spec.ID, first))
	require.NoError(t, live.ctx.Err())
	require.ErrorIs(t, s.DiscardSshWorkerRefresh(t.Context(), c, spec.ID, first), errCleanupUnconfirmed)
	joined := make(chan error, 1)
	go func() { joined <- s.DiscardSshWorkerRefresh(t.Context(), c, spec.ID, second) }()
	<-live.ctx.Done()
	select {
	case err := <-joined:
		t.Fatalf("Discard returned before cleanup finished: %v", err)
	default:
	}
	live.cleanupErr = errCleanupUnconfirmed
	s.finishStage(h, live)
	require.ErrorIs(t, <-joined, errCleanupUnconfirmed)
	s.finishStage(h, newStage(third))
	clk.Advance(15 * time.Minute).MustWait(t.Context())
	require.ErrorIs(t, s.DiscardSshWorkerRefresh(t.Context(), c, spec.ID, third), errCleanupUnconfirmed)
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Empty(t, seq.results)
}

func TestReviewedLifecycleClosedBridgeImpact(t *testing.T) {
	t.Parallel()
	s, err := NewSupervisor(SupervisorConfig{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Shutdown(context.Background())) })
	spec := HostSpec{OwnerUserID: "owner", HubScope: "scope", ID: "host"}
	input, output := io.Pipe()
	t.Cleanup(func() { _ = output.Close() })
	sess := mux.New(input, io.Discard, mux.Config{Closer: input})
	t.Cleanup(func() { _ = sess.Close() })
	s.mu.Lock()
	h := s.getOrCreateHostWithoutMutatingLocked(spec)
	h.generation = 1
	h.live = &liveBridge{sess: sess}
	s.mu.Unlock()
	t.Cleanup(func() {
		s.mu.Lock()
		h.live = nil
		s.mu.Unlock()
	})
	require.Equal(t, []ActiveBridge{{spec.ID, h.runtimeID, 1}}, s.ActiveBridges(spec.OwnerUserID, spec.HubScope))
	require.NoError(t, sess.Close())
	require.Empty(t, s.ActiveBridges(spec.OwnerUserID, spec.HubScope))
}

type lifecycleRequestWriter struct {
	writes int
	omitLF bool
}

func (w *lifecycleRequestWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.omitLF {
		return len(p) - 1, io.ErrClosedPipe
	}
	return len(p), nil
}

func (*lifecycleRequestWriter) Close() error { return nil }

func TestReviewedLifecycleReply(t *testing.T) {
	t.Parallel()
	const old = "00112233445566778899aabbccddeeff"
	const fresh = "11112233445566778899aabbccddeeff"
	for _, tc := range []struct {
		action, outcome, replacement string
		valid                        bool
	}{
		{"stop", "stopped", "", true},
		{"restart", "accepted", fresh, true},
		{"refresh_and_restart", "start_failed", "", true},
		{"stop", "accepted", "", false},
		{"stop", "accepted", fresh, false},
		{"stop", "start_failed", "", false},
		{"stop", "stopped", fresh, false},
		{"restart", "stopped", "", false},
		{"restart", "accepted", old, false},
		{"restart", "accepted", "", false},
		{"restart", "accepted", "bad", false},
		{"refresh_and_restart", "stale", fresh, false},
		{"restart", "ACCEPTED", fresh, false},
	} {
		t.Run(tc.action+"/"+tc.outcome+"/"+tc.replacement, func(t *testing.T) {
			t.Parallel()
			body, err := json.Marshal(ReviewedLifecycleReply{Outcome: tc.outcome, ReplacementAttemptID: tc.replacement})
			require.NoError(t, err)
			writer := new(lifecycleRequestWriter)
			reader := bufio.NewReader(strings.NewReader(string(body) + "\n"))
			reply, dispatched, err := sendReviewedLifecycle(&BridgeProcess{Stdin: writer}, func() (string, error) { return readSessionLineLimit(reader, 64<<10, true) }, ReviewedLifecycleRequest{Action: tc.action, AttemptID: old})
			require.True(t, dispatched)
			require.Equal(t, 1, writer.writes)
			if !tc.valid {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.outcome, reply.Outcome)
			require.Equal(t, tc.replacement, reply.ReplacementAttemptID)
		})
	}
}

func TestReviewedLifecycleDispatchRequiresCompleteLine(t *testing.T) {
	t.Parallel()
	for _, omitLF := range []bool{false, true} {
		writer := &lifecycleRequestWriter{omitLF: omitLF}
		// The same missing reply means uncertainty only after the request line is complete.
		reader := bufio.NewReader(strings.NewReader(""))
		_, dispatched, err := sendReviewedLifecycle(&BridgeProcess{Stdin: writer}, func() (string, error) { return readSessionLineLimit(reader, 64<<10, true) }, ReviewedLifecycleRequest{Action: "restart"})
		require.Error(t, err)
		require.Equal(t, !omitLF, dispatched)
		require.Equal(t, 1, writer.writes)
	}
}
