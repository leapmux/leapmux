package service

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/util/verifycode"
)

const (
	// RegistrationApprovalTTL is how long a machine waits for a person to approve its
	// code. A person must find the app and prove a factor in that time.
	RegistrationApprovalTTL = 10 * time.Minute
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

type registrationApprovalState int

const (
	registrationPending registrationApprovalState = iota
	// registrationApproving holds the entry while its key is written, so that two
	// people cannot approve one code.
	registrationApproving
	registrationApproved
	registrationDenied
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

// registrationApproval is one machine that asks to register as a Worker.
type registrationApproval struct {
	// keyHash is the digest of the registration key that the machine generated. The
	// Hub never stores the key.
	keyHash     string
	userCode    string
	origin      registrationOrigin
	requestedAt time.Time
	expiresAt   time.Time
	state       registrationApprovalState
	// approvedBy is the username of the account that approved the code.
	approvedBy string
}

// RegistrationApprovals holds the machines that wait for a person to approve them.
// It keeps them in memory only. A restart of the Hub ends each wait: the command on the
// machine then fails, and its user must run it again to get a new code.
type RegistrationApprovals struct {
	clock quartz.Clock
	// url returns the address of the app that opens the approval of a code.
	url func(ctx context.Context, userCode string) string

	mu     sync.Mutex
	byKey  map[string]*registrationApproval
	byCode map[string]*registrationApproval
}

// NewRegistrationApprovals creates the list. The connector service, where a machine
// asks, and the management service, where a user decides, share one instance.
func NewRegistrationApprovals(clock quartz.Clock, url func(ctx context.Context, userCode string) string) *RegistrationApprovals {
	if clock == nil || url == nil {
		panic("service: NewRegistrationApprovals requires a clock and an address")
	}
	return &RegistrationApprovals{
		clock: clock, url: url,
		byKey:  make(map[string]*registrationApproval),
		byCode: make(map[string]*registrationApproval),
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
func (a *RegistrationApprovals) request(keyHash []byte, origin registrationOrigin) (registrationApproval, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.clock.Now().UTC()
	a.sweepLocked(now)
	key := string(keyHash)
	if existing := a.byKey[key]; existing != nil {
		return *existing, nil
	}
	if len(a.byKey) >= maxRegistrationApprovals {
		return registrationApproval{}, errRegistrationApprovalsFull
	}
	// The cap keeps the live codes a tiny part of all codes, so this ends at once.
	code := verifycode.Generate()
	for a.byCode[code] != nil {
		code = verifycode.Generate()
	}
	entry := &registrationApproval{
		keyHash: key, userCode: code, origin: origin,
		requestedAt: now, expiresAt: now.Add(RegistrationApprovalTTL),
	}
	a.byKey[key], a.byCode[code] = entry, entry
	return *entry, nil
}

// poll returns the entry of the machine with the key.
func (a *RegistrationApprovals) poll(keyHash []byte) (registrationApproval, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.liveLocked(a.byKey[string(keyHash)])
}

// pending returns the machine that shows userCode and waits for a decision.
func (a *RegistrationApprovals) pending(userCode string) (registrationApproval, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	entry, ok := a.liveLocked(a.byCode[verifycode.Normalize(userCode)])
	return entry, ok && entry.state == registrationPending
}

// deny refuses the machine that shows userCode.
func (a *RegistrationApprovals) deny(userCode string) error {
	_, ok := a.decide(userCode, registrationDenied)
	if !ok {
		return auth.ErrNoSuchRegistrationCode
	}
	return nil
}

// approve runs write for the machine that shows userCode, and approves the machine
// for the account approvedBy when write succeeds. A failed write leaves the machine
// waiting.
func (a *RegistrationApprovals) approve(userCode, approvedBy string, write func(keyHash []byte) error) error {
	entry, ok := a.decide(userCode, registrationApproving)
	if !ok {
		return auth.ErrNoSuchRegistrationCode
	}
	next := registrationPending // A panic in write also leaves the machine waiting.
	defer func() { a.finish(userCode, next, approvedBy) }()
	if err := write([]byte(entry.keyHash)); err != nil {
		return err
	}
	next = registrationApproved
	return nil
}

// decide moves a waiting machine to the state to.
func (a *RegistrationApprovals) decide(userCode string, to registrationApprovalState) (registrationApproval, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	stored := a.byCode[verifycode.Normalize(userCode)]
	if _, live := a.liveLocked(stored); !live || stored.state != registrationPending {
		return registrationApproval{}, false
	}
	a.setLocked(stored, to)
	return *stored, true
}

// finish ends the approval that decide started. It counts although the code expired
// during the write.
func (a *RegistrationApprovals) finish(userCode string, to registrationApprovalState, approvedBy string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	stored := a.byCode[verifycode.Normalize(userCode)]
	a.setLocked(stored, to)
	if to == registrationApproved {
		stored.approvedBy = approvedBy
	}
}

func (a *RegistrationApprovals) setLocked(stored *registrationApproval, to registrationApprovalState) {
	stored.state = to
	if to != registrationApproved && to != registrationDenied {
		return
	}
	// The machine must be able to read the decision for as long as an approved key is
	// valid, also when the decision came in the last second.
	if end := a.clock.Now().UTC().Add(RegistrationKeyTTL); end.After(stored.expiresAt) {
		stored.expiresAt = end
	}
}

func (a *RegistrationApprovals) liveLocked(entry *registrationApproval) (registrationApproval, bool) {
	if entry == nil || !a.clock.Now().Before(entry.expiresAt) {
		return registrationApproval{}, false
	}
	return *entry, true
}

func (a *RegistrationApprovals) sweepLocked(now time.Time) {
	for key, entry := range a.byKey {
		if !now.Before(entry.expiresAt) && entry.state != registrationApproving {
			delete(a.byKey, key)
			delete(a.byCode, entry.userCode)
		}
	}
}
