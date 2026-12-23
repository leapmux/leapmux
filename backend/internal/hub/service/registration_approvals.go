package service

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/util/verifycode"
)

const (
	// RegistrationApprovalTTL is how long a machine waits for a person to approve its
	// code. A person must find the app and prove a factor in that time.
	RegistrationApprovalTTL = 10 * time.Minute
	// registrationDecisionGrace is how much longer than its code a machine can poll. A
	// user can decide in the last second, and the write of an approval takes time. The
	// Worker polls for one minute longer than the code (approvalGrace in
	// internal/worker/hub).
	registrationDecisionGrace = 30 * time.Second
	// RegistrationApprovalPollInterval is the pause between two polls of a machine.
	RegistrationApprovalPollInterval = 3 * time.Second
	// maxRegistrationApprovals limits the memory that anonymous callers can take. The
	// budget ratelimit.OpWorkerRegistration limits each IPv4 address and each IPv6 /64
	// network far below it. A caller with many networks can still fill the list.
	maxRegistrationApprovals = 4096
)

var (
	errRegistrationApprovalsFull = errors.New("too many machines wait for an approval")
)

// registrationOrigin is where a machine asked from.
type registrationOrigin struct {
	// ipAddress is the address that peer.ClientIP reports. It is empty for the local
	// socket, and also when a trusted proxy forwarded no readable address.
	ipAddress string
	// hubComputer reports a request over the local socket, which only the computer of
	// the Hub can open.
	hubComputer bool
}

// waitingMachine is one machine that asks to register as a Worker.
//
// It holds no approval. The row of the registration key in the store IS the approval, so
// a restart of the Hub, a revoked key, or a lost answer cannot make the two disagree.
type waitingMachine struct {
	// keyHash is the digest of the registration key that the machine generated. The
	// Hub never stores the key.
	keyHash     []byte
	userCode    string
	origin      registrationOrigin
	requestedAt time.Time
	// expiresAt is when a user can no longer decide about the machine.
	expiresAt time.Time
	denied    bool
}

// RegistrationApprovals holds the machines that wait for a person to approve them.
// It keeps them in memory only. A restart of the Hub ends each wait that has no approval:
// the command on the machine then fails, and its user must run it again to get a new code.
type RegistrationApprovals struct {
	clock quartz.Clock
	// url returns the address of the app that opens the approval of a code.
	url func(ctx context.Context, userCode string) string
	// decisions admits one decision about a code at a time. An approval writes to the
	// store, and without the lock a denial could succeed during that write.
	decisions keyedMutexes

	mu     sync.Mutex
	byKey  map[string]*waitingMachine
	byCode map[string]*waitingMachine
}

// NewRegistrationApprovals creates the list. The connector service, where a machine
// asks, and the management service, where a user decides, share one instance.
func NewRegistrationApprovals(clock quartz.Clock, url func(ctx context.Context, userCode string) string) *RegistrationApprovals {
	if clock == nil || url == nil {
		panic("service: NewRegistrationApprovals requires a clock and an address")
	}
	return &RegistrationApprovals{
		clock: clock, url: url,
		byKey:  make(map[string]*waitingMachine),
		byCode: make(map[string]*waitingMachine),
	}
}

// registerWorkerParam is the search parameter that opens the Register Worker dialog with
// a code. frontend/src/components/shell/AppShell.tsx reads it.
const registerWorkerParam = "registerWorker"

// NewRegistrationApprovalURL returns the address function of NewRegistrationApprovals.
// The user opens the address in a browser on any machine, so settings.BrowserURLFor
// selects its host. listenAddr returns the TCP address of the Hub, as
// listenReporter.PrimaryListenAddr does.
//
// The function returns an empty string for a Hub without a network listener, such as
// the one of LeapMux Desktop. The user then enters the code in the app.
func NewRegistrationApprovalURL(set *settings.Manager, listenAddr func() string) func(ctx context.Context, userCode string) string {
	return func(ctx context.Context, userCode string) string {
		base := settings.BrowserURLFor(ctx, set.Snapshot(ctx), listenAddr())
		if parsed, err := url.Parse(base); err != nil || parsed.Host == "" {
			return ""
		}
		return strings.TrimSuffix(base, "/") + "/?" + url.Values{registerWorkerParam: {userCode}}.Encode()
	}
}

// request adds a machine, or returns the entry that its key already has.
func (a *RegistrationApprovals) request(keyHash []byte, origin registrationOrigin) (waitingMachine, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.clock.Now().UTC()
	for key, machine := range a.byKey {
		if !now.Before(machine.forgottenAt()) {
			delete(a.byKey, key)
			delete(a.byCode, machine.userCode)
		}
	}
	if existing := a.byKey[string(keyHash)]; existing != nil {
		return *existing, nil
	}
	if len(a.byKey) >= maxRegistrationApprovals {
		return waitingMachine{}, errRegistrationApprovalsFull
	}
	// The cap keeps the live codes a tiny part of all codes, so this ends at once.
	code := verifycode.Generate()
	for a.byCode[code] != nil {
		code = verifycode.Generate()
	}
	machine := &waitingMachine{
		keyHash: keyHash, userCode: code, origin: origin,
		requestedAt: now, expiresAt: now.Add(RegistrationApprovalTTL),
	}
	a.byKey[string(keyHash)], a.byCode[code] = machine, machine
	return *machine, nil
}

// withKey returns the machine that generated the key with the digest keyHash.
func (a *RegistrationApprovals) withKey(keyHash []byte) (waitingMachine, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	machine := a.byKey[string(keyHash)]
	if machine == nil || !a.clock.Now().Before(machine.forgottenAt()) {
		return waitingMachine{}, false
	}
	return *machine, true
}

// withCode returns the machine that shows userCode, unless its code expired or a user
// denied it.
func (a *RegistrationApprovals) withCode(userCode string) (waitingMachine, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	machine := a.byCode[verifycode.Normalize(userCode)]
	if machine == nil || machine.denied || !a.clock.Now().Before(machine.expiresAt) {
		return waitingMachine{}, false
	}
	return *machine, true
}

// decide runs one decision of a user about the machine that shows userCode. A failed
// decision leaves the machine waiting.
func (a *RegistrationApprovals) decide(userCode string, decision func(machine waitingMachine) error) error {
	defer a.decisions.lock(verifycode.Normalize(userCode))()
	machine, ok := a.withCode(userCode)
	if !ok {
		return noSuchRegistration()
	}
	return decision(machine)
}

// deny refuses the machine that generated the key with the digest keyHash.
func (a *RegistrationApprovals) deny(keyHash []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if machine := a.byKey[string(keyHash)]; machine != nil {
		machine.denied = true
	}
}

// forgottenAt is when the Hub removes the machine from its list.
func (m *waitingMachine) forgottenAt() time.Time {
	return m.expiresAt.Add(registrationDecisionGrace)
}
