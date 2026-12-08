package sshworker

import (
	"bytes"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

type lockedBytesBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBytesBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBytesBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newMockSingleSession(t *testing.T) (*SingleSession, func() string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock single session test runs on Unix")
	}

	// Assign an io.Writer to cmd.Stdout instead of cmd.StdoutPipe so os/exec
	// drains all child output before Cmd.Wait returns during CloseGraceful.
	seenOut := &lockedBytesBuffer{}
	cmd := exec.Command("/bin/sh", "-c", "while IFS= read -r line; do printf '%s\n' \"$line\"; [ \"$line\" = \"QUIT\" ] && exit 0; done")
	cmd.Stdout = seenOut
	stdinPipe, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())

	bp := &BridgeProcess{Cmd: cmd, Stdin: stdinPipe}
	sess := &SingleSession{proc: bp}
	t.Cleanup(func() {
		_ = sess.Close()
	})
	return sess, seenOut.String
}

func TestParkedTestStoreLifecycleAndBindingValidation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock single session test runs on Unix")
	}

	ctx := testutil.DeadlineContext(t)
	clk := testutil.NewQuartzMock(t)
	clk.Set(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)).MustWait(ctx)

	var (
		evictMu sync.Mutex
		evicted [][]string
	)
	store := NewParkedTestStore(clk, DefaultParkedTestTTL, func(usedKeyIDs []string) {
		evictMu.Lock()
		evicted = append(evicted, append([]string(nil), usedKeyIDs...))
		evictMu.Unlock()
	})
	t.Cleanup(store.CloseAll)

	cfgA := &leapmuxv1.SshHostConfig{Target: "prod-a", User: "alice", Port: 22}
	cfgB := &leapmuxv1.SshHostConfig{Target: "prod-b", User: "alice", Port: 22}
	hashA := ParkedTestConfigHash(cfgA)
	hashB := ParkedTestConfigHash(cfgB)
	assert.NotEqual(t, hashA, hashB)
	// DisplayName and AutoConnect must not alter the config hash.
	cfgADisplay := &leapmuxv1.SshHostConfig{Target: "prod-a", User: "alice", Port: 22, DisplayName: "Renamed", AutoConnect: true}
	assert.Equal(t, hashA, ParkedTestConfigHash(cfgADisplay))

	// 1. Park + binding mismatch rejections + exact Adopt (once only).
	sess1, _ := newMockSingleSession(t)
	key1 := ParkedTestKey{
		OwnerUserID:             "usr-1",
		HubScope:                "https://hub.example.test",
		ConfigHash:              hashA,
		VerifiedHopFingerprints: "SHA256:hop1",
		LinkedTestGrantID:       "grant-test-1",
	}
	expiresAt, err := store.Park(&ParkedTestEntry{
		Key:        key1,
		Session:    sess1,
		Probe:      &RemoteProbe{OS: "linux", Arch: "amd64"},
		UsedKeyIDs: []string{"key-1"},
	})
	require.NoError(t, err)
	assert.Equal(t, clk.Now().Round(0).Add(DefaultParkedTestTTL), expiresAt)

	// Mismatched owner, rotated fingerprint, wrong or missing grant ID all miss.
	_, ok := store.Adopt(ParkedTestKey{OwnerUserID: "usr-other", HubScope: key1.HubScope, ConfigHash: key1.ConfigHash, VerifiedHopFingerprints: key1.VerifiedHopFingerprints, LinkedTestGrantID: key1.LinkedTestGrantID})
	assert.False(t, ok, "mismatched OwnerUserID must not adopt")
	_, ok = store.Adopt(ParkedTestKey{OwnerUserID: key1.OwnerUserID, HubScope: key1.HubScope, ConfigHash: key1.ConfigHash, VerifiedHopFingerprints: "SHA256:rotated", LinkedTestGrantID: key1.LinkedTestGrantID})
	assert.False(t, ok, "rotated VerifiedHopFingerprints must not adopt")
	_, ok = store.Adopt(ParkedTestKey{OwnerUserID: key1.OwnerUserID, HubScope: key1.HubScope, ConfigHash: key1.ConfigHash, VerifiedHopFingerprints: key1.VerifiedHopFingerprints, LinkedTestGrantID: "wrong-grant"})
	assert.False(t, ok, "wrong LinkedTestGrantID must not adopt")
	_, ok = store.Adopt(ParkedTestKey{OwnerUserID: key1.OwnerUserID, HubScope: key1.HubScope, ConfigHash: key1.ConfigHash, VerifiedHopFingerprints: key1.VerifiedHopFingerprints, LinkedTestGrantID: ""})
	assert.False(t, ok, "empty LinkedTestGrantID must not adopt")

	// Exact match adopts once and transfers UsedKeyIDs without invoking onEvict.
	adopted, ok := store.Adopt(key1)
	require.True(t, ok)
	assert.Same(t, sess1, adopted.Session)
	assert.Equal(t, []string{"key-1"}, adopted.UsedKeyIDs)
	_, okSecond := store.Adopt(key1)
	assert.False(t, okSecond, "second Adopt on same grant must miss")
	evictMu.Lock()
	assert.Empty(t, evicted, "adoption must transfer ownership without calling onEvict")
	evictMu.Unlock()
	require.NoError(t, sess1.CloseGraceful(5*time.Second))

	// 2. 61s wall-clock expiry evicts cleanly, sends QUIT, and fires onEvict.
	sess2, readOut2 := newMockSingleSession(t)
	key2 := ParkedTestKey{
		OwnerUserID:             "usr-1",
		HubScope:                "https://hub.example.test",
		ConfigHash:              hashA,
		VerifiedHopFingerprints: "SHA256:hop2",
		LinkedTestGrantID:       "grant-test-2",
	}
	_, err = store.Park(&ParkedTestEntry{
		Key:        key2,
		Session:    sess2,
		UsedKeyIDs: []string{"key-2"},
	})
	require.NoError(t, err)

	// Advance 59s: entry must still be parked; advancing the final 1s fires the
	// 60s expiry timer, sends QUIT, and invokes onEvict.
	clk.Advance(59 * time.Second).MustWait(ctx)
	assert.Equal(t, 1, store.Len())
	clk.Advance(1 * time.Second).MustWait(ctx)
	require.Eventually(t, func() bool {
		evictMu.Lock()
		defer evictMu.Unlock()
		return len(evicted) == 1
	}, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []string{"key-2"}, evicted[0])
	assert.Contains(t, readOut2(), "QUIT")
	_, ok = store.Adopt(key2)
	assert.False(t, ok)

	// 3. CancelByGrant sends QUIT and fires onEvict.
	sess3, readOut3 := newMockSingleSession(t)
	key3 := ParkedTestKey{
		OwnerUserID:             "usr-1",
		HubScope:                "https://hub.example.test",
		ConfigHash:              hashA,
		VerifiedHopFingerprints: "SHA256:hop3",
		LinkedTestGrantID:       "grant-test-3",
	}
	_, err = store.Park(&ParkedTestEntry{Key: key3, Session: sess3, UsedKeyIDs: []string{"key-3"}})
	require.NoError(t, err)

	assert.True(t, store.CancelByGrant("grant-test-3"))
	assert.False(t, store.CancelByGrant("grant-test-3"))
	assert.Contains(t, readOut3(), "QUIT")
	evictMu.Lock()
	assert.Len(t, evicted, 2)
	assert.Equal(t, []string{"key-3"}, evicted[1])
	evictMu.Unlock()

	// 4. CancelByConfigHash closes only matching (owner, hubScope, configHash),
	// leaving entries with different hashes or owners untouched.
	sessMatch, readOutMatch := newMockSingleSession(t)
	sessDiffHash, _ := newMockSingleSession(t)
	sessDiffOwner, _ := newMockSingleSession(t)

	kMatch := ParkedTestKey{OwnerUserID: "usr-1", HubScope: "hub-1", ConfigHash: hashA, VerifiedHopFingerprints: "fp", LinkedTestGrantID: "g-match"}
	kDiffHash := ParkedTestKey{OwnerUserID: "usr-1", HubScope: "hub-1", ConfigHash: hashB, VerifiedHopFingerprints: "fp", LinkedTestGrantID: "g-diff-hash"}
	kDiffOwner := ParkedTestKey{OwnerUserID: "usr-2", HubScope: "hub-1", ConfigHash: hashA, VerifiedHopFingerprints: "fp", LinkedTestGrantID: "g-diff-owner"}

	_, err = store.Park(&ParkedTestEntry{Key: kMatch, Session: sessMatch, UsedKeyIDs: []string{"key-m"}})
	require.NoError(t, err)
	_, err = store.Park(&ParkedTestEntry{Key: kDiffHash, Session: sessDiffHash, UsedKeyIDs: []string{"key-dh"}})
	require.NoError(t, err)
	_, err = store.Park(&ParkedTestEntry{Key: kDiffOwner, Session: sessDiffOwner, UsedKeyIDs: []string{"key-do"}})
	require.NoError(t, err)

	n := store.CancelByConfigHash("usr-1", "hub-1", hashA)
	assert.Equal(t, 1, n)
	assert.Contains(t, readOutMatch(), "QUIT")
	assert.Equal(t, 2, store.Len())

	// Unrelated hash and unrelated owner survive and remain adoptable.
	gotDH, ok := store.Adopt(kDiffHash)
	require.True(t, ok)
	require.NoError(t, gotDH.Session.CloseGraceful(5*time.Second))
	gotDO, ok := store.Adopt(kDiffOwner)
	require.True(t, ok)
	require.NoError(t, gotDO.Session.CloseGraceful(5*time.Second))
}

func TestParkedTestStoreParkOnClosedStoreLeavesCleanupToCaller(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock single session test runs on Unix")
	}

	clk := testutil.NewQuartzMock(t)
	var (
		evictMu sync.Mutex
		evicted [][]string
	)
	store := NewParkedTestStore(clk, DefaultParkedTestTTL, func(usedKeyIDs []string) {
		evictMu.Lock()
		evicted = append(evicted, append([]string(nil), usedKeyIDs...))
		evictMu.Unlock()
	})
	store.CloseAll()

	sess, readOut := newMockSingleSession(t)
	_, err := store.Park(&ParkedTestEntry{
		Key: ParkedTestKey{
			OwnerUserID:             "usr-1",
			HubScope:                "https://hub.example.test",
			ConfigHash:              ParkedTestConfigHash(&leapmuxv1.SshHostConfig{Target: "closed-box"}),
			VerifiedHopFingerprints: "SHA256:hop",
			LinkedTestGrantID:       "grant-closed",
		},
		Session:    sess,
		UsedKeyIDs: []string{"key-closed"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "closed")

	evictMu.Lock()
	assert.Empty(t, evicted, "Park must not invoke onEvict when returning an error")
	evictMu.Unlock()

	sess.mu.Lock()
	closedByPark := sess.closed
	sess.mu.Unlock()
	assert.False(t, closedByPark, "Park must leave session cleanup to the caller when returning an error")

	require.NoError(t, sess.CloseGraceful(5*time.Second))
	assert.Contains(t, readOut(), "QUIT")
}

type barrierWriteCloser struct {
	arrived *atomic.Int32
	target  int32
	allIn   chan struct{}
	once    *sync.Once
}

func (*barrierWriteCloser) Write(p []byte) (int, error) { return len(p), nil }

func (b *barrierWriteCloser) Close() error {
	if b.arrived.Add(1) >= b.target {
		b.once.Do(func() { close(b.allIn) })
	}
	<-b.allIn
	return nil
}

func TestParkedTestStoreClosesMultipleEvictionsConcurrently(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock single session test runs on Unix")
	}

	ctx := testutil.WallClockContext(t)
	clk := testutil.NewQuartzMock(t)
	store := NewParkedTestStore(clk, DefaultParkedTestTTL, nil)

	var arrived atomic.Int32
	allIn := make(chan struct{})
	var barrierOnce sync.Once

	makeBarrierSession := func() *SingleSession {
		cmd := exec.Command("/bin/sh", "-c", "exit 0")
		require.NoError(t, cmd.Start())
		t.Cleanup(func() { _ = cmd.Wait() })
		bwc := &barrierWriteCloser{
			arrived: &arrived,
			target:  2,
			allIn:   allIn,
			once:    &barrierOnce,
		}
		return &SingleSession{
			proc: &BridgeProcess{Cmd: cmd, Stdin: bwc},
		}
	}

	for i, grantID := range []string{"g-par-1", "g-par-2"} {
		_, err := store.Park(&ParkedTestEntry{
			Key: ParkedTestKey{
				OwnerUserID:       "usr-1",
				HubScope:          "hub-1",
				ConfigHash:        "same-hash",
				LinkedTestGrantID: grantID,
			},
			Session:    makeBarrierSession(),
			UsedKeyIDs: []string{grantID},
		})
		require.NoError(t, err, "park %d", i)
	}

	// Both sessions' Stdin.Close block on the 2-party barrier; serial eviction
	// would deadlock, while concurrent eviction opens the barrier immediately.
	done := make(chan struct{})
	go func() {
		defer close(done)
		store.CloseAllWithTimeout(50 * time.Millisecond)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		barrierOnce.Do(func() { close(allIn) })
		t.Fatal("CloseAllWithTimeout did not close multiple evicted sessions concurrently")
	}
	assert.Equal(t, int32(2), arrived.Load())
}
