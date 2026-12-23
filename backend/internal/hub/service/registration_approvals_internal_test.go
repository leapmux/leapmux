package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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

// A user can decide until the code expires. The machine polls every few seconds, and the
// write of an approval takes time, so the machine stays known for longer.
func TestRegistrationApprovals_Expiry(t *testing.T) {
	t.Parallel()
	approvals, clock := mockRegistrationApprovals(t)
	machine, err := approvals.request([]byte("a"), registrationOrigin{})
	require.NoError(t, err)
	known := func() (byCode, byKey bool) {
		_, byCode = approvals.withCode(machine.userCode)
		_, byKey = approvals.withKey([]byte("a"))
		return byCode, byKey
	}

	clock.Advance(RegistrationApprovalTTL - time.Nanosecond)
	byCode, byKey := known()
	assert.True(t, byCode)
	assert.True(t, byKey)
	clock.Advance(time.Nanosecond)
	byCode, byKey = known()
	assert.False(t, byCode)
	assert.True(t, byKey)
	require.ErrorIs(t, approvals.decide(machine.userCode, func(waitingMachine) error {
		t.Error("an expired code must reach no decision")
		return nil
	}), auth.ErrNoSuchRegistrationCode)
	clock.Advance(registrationDecisionGrace)
	_, byKey = known()
	assert.False(t, byKey)

	_, err = approvals.request([]byte("b"), registrationOrigin{})
	require.NoError(t, err)
	assert.Len(t, approvals.byKey, 1, "a request must remove the forgotten machines")
	assert.Len(t, approvals.byCode, 1)
}

func TestRegistrationApprovals_ADenialAtTheLastMomentStaysReadable(t *testing.T) {
	t.Parallel()
	approvals, clock := mockRegistrationApprovals(t)
	machine, err := approvals.request([]byte("a"), registrationOrigin{})
	require.NoError(t, err)
	clock.Advance(RegistrationApprovalTTL - time.Nanosecond)
	approvals.deny(machine.keyHash)
	_, waits := approvals.withCode(machine.userCode)
	assert.False(t, waits, "nobody can decide about a denied machine")
	clock.Advance(2 * RegistrationApprovalPollInterval)
	polled, known := approvals.withKey([]byte("a"))
	require.True(t, known)
	assert.True(t, polled.denied)
}

// The usual failure is a refused step-up. The user then proves a factor and decides again.
func TestRegistrationApprovals_AFailedDecisionLeavesTheMachineWaiting(t *testing.T) {
	t.Parallel()
	approvals, _ := mockRegistrationApprovals(t)
	machine, err := approvals.request([]byte("a"), registrationOrigin{})
	require.NoError(t, err)

	refused := errors.New("refused")
	require.ErrorIs(t, approvals.decide(machine.userCode, func(waitingMachine) error { return refused }), refused)
	assert.Panics(t, func() { _ = approvals.decide(machine.userCode, func(waitingMachine) error { panic("store") }) })
	assert.NoError(t, approvals.decide(machine.userCode, func(decided waitingMachine) error {
		assert.Equal(t, machine, decided)
		return nil
	}))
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
	clock.Advance(RegistrationApprovalTTL + registrationDecisionGrace)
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
