package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/peer"
	"github.com/leapmux/leapmux/internal/hub/requestsource"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/settingsregistry"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
)

func mockRegistrationApprovals(t *testing.T) (*RegistrationApprovals, *quartz.Mock) {
	clock := quartz.NewMock(t)
	return NewRegistrationApprovals(clock, func(context.Context, string) string { return "" }), clock
}

func writeNothing([]byte) error { return nil }

func TestRegistrationApprovals_OneKeyKeepsOneCode(t *testing.T) {
	t.Parallel()
	approvals, clock := mockRegistrationApprovals(t)

	first, err := approvals.request([]byte("a"), registrationOrigin{ipAddress: "203.0.113.7"})
	require.NoError(t, err)
	clock.Advance(time.Minute)
	again, err := approvals.request([]byte("a"), registrationOrigin{ipAddress: "203.0.113.8"})
	require.NoError(t, err)
	assert.Equal(t, first, again, "a repeated request after a lost response must return the same code")
	other, err := approvals.request([]byte("b"), registrationOrigin{ipAddress: "203.0.113.7"})
	require.NoError(t, err)
	assert.NotEqual(t, first.userCode, other.userCode)
}

func TestRegistrationApprovals_ApproveAcceptsTheCodeAsAPersonTypesIt(t *testing.T) {
	t.Parallel()
	approvals, _ := mockRegistrationApprovals(t)
	entry, err := approvals.request([]byte("digest"), registrationOrigin{})
	require.NoError(t, err)

	var written []byte
	typed := " " + entry.userCode[:3] + "-" + entry.userCode[3:] + " "
	require.NoError(t, approvals.approve(typed, "alice", func(keyHash []byte) error {
		written = keyHash
		return nil
	}))
	assert.Equal(t, []byte("digest"), written, "the approval must admit the key of the machine that shows the code")
	polled, ok := approvals.poll([]byte("digest"))
	require.True(t, ok)
	assert.Equal(t, registrationApproved, polled.state)
	assert.Equal(t, "alice", polled.approvedBy)

	assert.ErrorIs(t, approvals.approve(entry.userCode, "alice", writeNothing), auth.ErrNoSuchRegistrationCode, "one code admits one machine")
	assert.ErrorIs(t, approvals.deny(entry.userCode), auth.ErrNoSuchRegistrationCode)
	_, pending := approvals.pending(entry.userCode)
	assert.False(t, pending)
}

// The usual failure is a refused step-up. The user then proves a factor and approves again.
func TestRegistrationApprovals_AFailedWriteLeavesTheMachineWaiting(t *testing.T) {
	t.Parallel()
	approvals, _ := mockRegistrationApprovals(t)
	entry, err := approvals.request([]byte("a"), registrationOrigin{})
	require.NoError(t, err)

	refused := errors.New("refused")
	require.ErrorIs(t, approvals.approve(entry.userCode, "alice", func([]byte) error { return refused }), refused)
	_, pending := approvals.pending(entry.userCode)
	require.True(t, pending)
	assert.Panics(t, func() { _ = approvals.approve(entry.userCode, "alice", func([]byte) error { panic("store") }) })
	assert.NoError(t, approvals.approve(entry.userCode, "alice", writeNothing))
}

func TestRegistrationApprovals_ConcurrentApprovalsWriteOneKey(t *testing.T) {
	t.Parallel()
	approvals, _ := mockRegistrationApprovals(t)
	entry, err := approvals.request([]byte("a"), registrationOrigin{})
	require.NoError(t, err)

	var writes, approved atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if approvals.approve(entry.userCode, "alice", func([]byte) error { writes.Add(1); return nil }) == nil {
				approved.Add(1)
			}
		})
	}
	wg.Wait()
	assert.EqualValues(t, 1, writes.Load())
	assert.EqualValues(t, 1, approved.Load())
}

func TestRegistrationApprovals_Expiry(t *testing.T) {
	t.Parallel()
	approvals, clock := mockRegistrationApprovals(t)
	entry, err := approvals.request([]byte("a"), registrationOrigin{})
	require.NoError(t, err)

	clock.Advance(RegistrationApprovalTTL - time.Nanosecond)
	_, pending := approvals.pending(entry.userCode)
	require.True(t, pending)
	clock.Advance(time.Nanosecond)
	_, pending = approvals.pending(entry.userCode)
	assert.False(t, pending)
	_, known := approvals.poll([]byte("a"))
	assert.False(t, known)
	assert.ErrorIs(t, approvals.approve(entry.userCode, "alice", writeNothing), auth.ErrNoSuchRegistrationCode)
	assert.ErrorIs(t, approvals.deny(entry.userCode), auth.ErrNoSuchRegistrationCode)

	_, err = approvals.request([]byte("b"), registrationOrigin{})
	require.NoError(t, err)
	assert.Len(t, approvals.byKey, 1, "a request must remove the expired machines")
	assert.Len(t, approvals.byCode, 1)
}

// The machine polls every few seconds, so it must still find a decision that a person
// made at the last moment.
func TestRegistrationApprovals_ALateDecisionStaysReadable(t *testing.T) {
	t.Parallel()
	for name, decide := range map[string]func(*RegistrationApprovals, string) error{
		"approve": func(a *RegistrationApprovals, code string) error { return a.approve(code, "alice", writeNothing) },
		"deny":    (*RegistrationApprovals).deny,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			approvals, clock := mockRegistrationApprovals(t)
			entry, err := approvals.request([]byte("a"), registrationOrigin{})
			require.NoError(t, err)
			clock.Advance(RegistrationApprovalTTL - time.Second)
			require.NoError(t, decide(approvals, entry.userCode))
			clock.Advance(RegistrationKeyTTL - time.Second)
			_, known := approvals.poll([]byte("a"))
			assert.True(t, known)
		})
	}
}

// The code can expire while the store writes the key.
func TestRegistrationApprovals_AnExpiryDuringTheWriteStillApproves(t *testing.T) {
	t.Parallel()
	approvals, clock := mockRegistrationApprovals(t)
	entry, err := approvals.request([]byte("a"), registrationOrigin{})
	require.NoError(t, err)
	require.NoError(t, approvals.approve(entry.userCode, "alice", func([]byte) error {
		clock.Advance(RegistrationApprovalTTL)
		_, err := approvals.request([]byte("b"), registrationOrigin{}) // The sweep must keep the entry.
		return err
	}))
	polled, known := approvals.poll([]byte("a"))
	require.True(t, known)
	assert.Equal(t, registrationApproved, polled.state)
}

func TestRegistrationApprovals_AFullListRefusesNewMachinesOnly(t *testing.T) {
	t.Parallel()
	approvals, clock := mockRegistrationApprovals(t)
	for i := range maxRegistrationApprovals {
		_, err := approvals.request(fmt.Append(nil, i), registrationOrigin{})
		require.NoError(t, err)
	}
	_, err := approvals.request([]byte("new"), registrationOrigin{})
	require.ErrorIs(t, err, errRegistrationApprovalsFull)
	_, err = approvals.request([]byte("0"), registrationOrigin{})
	require.NoError(t, err, "a machine in the list must keep its code")
	clock.Advance(RegistrationApprovalTTL)
	_, err = approvals.request([]byte("new"), registrationOrigin{})
	assert.NoError(t, err)
}

func TestNewRegistrationApprovals_RequiresAClockAndAnAddress(t *testing.T) {
	t.Parallel()
	assert.Panics(t, func() { NewRegistrationApprovals(nil, func(context.Context, string) string { return "" }) })
	assert.Panics(t, func() { NewRegistrationApprovals(quartz.NewReal(), nil) })
}

func TestNewRegistrationApprovalURL(t *testing.T) {
	t.Parallel()
	set := settingsregistry.NewManager(hubtestutil.OpenTestStore(t))
	require.NoError(t, set.Load(t.Context()))
	address := NewRegistrationApprovalURL(set, func() string { return ":4327" })

	// The machine reached this address, so its user can probably open it too.
	var fromTCP string
	server := httptest.NewServer(requestsource.Middleware(requestsource.TrustFromSettings(set), http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		fromTCP = address(r.Context(), "ABC-234")
	})))
	t.Cleanup(server.Close)
	resp, err := server.Client().Get(server.URL)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, server.URL+"/?registerWorker=ABC-234", fromTCP)

	assert.Equal(t, "http://localhost:4327/?registerWorker=ABC-234", address(t.Context(), "ABC-234"),
		"a request with no host, over the local socket, gets the listen address")

	noListener := NewRegistrationApprovalURL(set, func() string { return "" })
	assert.Empty(t, noListener(t.Context(), "ABC-234"), "a Hub without a network address has no link to offer")

	// A browser refuses the Secure cookie at an http:// address, so nobody could sign
	// in there. The proxy in front of this Hub is not a trusted one.
	require.NoError(t, settings.KeySecureCookies.Set(t.Context(), set, true))
	assert.Equal(t, "https://hub.example.com/?registerWorker=ABC-234",
		address(peer.WithRequestHost(t.Context(), "hub.example.com"), "ABC-234"))

	require.NoError(t, settings.KeyPublicURL.Set(t.Context(), set, "https://public.example.com"))
	assert.Equal(t, "https://public.example.com/?registerWorker=ABC-234",
		address(peer.WithRequestHost(t.Context(), "hub.example.com"), "ABC-234"))
}
