package developertools

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/util/drain"
)

// SetupDescriptor identifies the verified Worker running in this process.
// Only native code receives the policy directory and the trusted CLI paths.
type SetupDescriptor struct {
	AuthorityID, WorkerID, OwnerID string
	HubURL                         string
	PolicyDirectory, PolicyStoreID string
	AccountID, InstallationID      string
	Generator, CommandSource       string
	Generation                     uint64
}

type SetupAssociation struct {
	mu                sync.Mutex
	transition        sync.Mutex
	current           SetupDescriptor
	host              *Host
	online            bool
	closed            bool
	admitted          drain.Counter
	epoch             uint64
	registrationEpoch string
}

func (a *SetupAssociation) Publish(ctx context.Context, h *Host, hub, owner string) (SetupDescriptor, bool, error) {
	return a.PublishVerified(ctx, h, hub, owner, nil)
}

// PublishVerified records the verified transition before making the replacement
// available for admission.
func (a *SetupAssociation) PublishVerified(ctx context.Context, h *Host, hub, owner string, verify func(SetupDescriptor) error) (SetupDescriptor, bool, error) {
	publication, err := a.BeginVerified(h, hub, owner)
	if err != nil {
		return SetupDescriptor{}, false, err
	}
	return publication.Publish(ctx, verify)
}

// SetupPublication is the authority to finish one authenticated transition.
type SetupPublication struct {
	association *SetupAssociation
	host        *Host
	hub         string
	owner       string
	epoch       uint64
}

// BeginVerified closes admission on an identity change without waiting for an
// older lease. A newer greeting, disconnect, or retirement expires the ticket.
func (a *SetupAssociation) BeginVerified(h *Host, hub, owner string) (SetupPublication, error) {
	if hub == "" || owner == "" || h.config.WorkerID == "" {
		return SetupPublication{}, errors.New("the Worker registration is incomplete")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return SetupPublication{}, ErrReviewChanged
	}
	a.epoch++
	if a.current.WorkerID != h.config.WorkerID || a.current.OwnerID != owner || a.current.AuthorityID != hub {
		a.online = false
	}
	return SetupPublication{association: a, host: h, hub: hub, owner: owner, epoch: a.epoch}, nil
}

// Publish joins previously admitted work and verifies this exact transition.
func (p SetupPublication) Publish(ctx context.Context, verify func(SetupDescriptor) error) (SetupDescriptor, bool, error) {
	a, h, hub, owner, epoch := p.association, p.host, p.hub, p.owner, p.epoch
	a.transition.Lock()
	defer a.transition.Unlock()
	if err := ctx.Err(); err != nil {
		return SetupDescriptor{}, false, err
	}
	account, err := h.config.Account(ctx)
	if err != nil {
		return SetupDescriptor{}, false, err
	}
	if !checkAccount(account) {
		return SetupDescriptor{}, false, errors.New("cannot identify the Worker OS account")
	}
	dir, err := filepath.EvalSymlinks(h.config.PolicyDirectory)
	if err != nil {
		return SetupDescriptor{}, false, err
	}
	store, err := PolicyStoreIdentity(dir)
	if err != nil {
		return SetupDescriptor{}, false, err
	}
	route := h.config.HubURL
	if route == "" {
		route = hub
	}
	next := SetupDescriptor{AuthorityID: hub, HubURL: route, WorkerID: h.config.WorkerID, OwnerID: owner, PolicyDirectory: dir, PolicyStoreID: store, AccountID: account.ID, InstallationID: account.InstallationID, Generator: h.config.Generator, CommandSource: h.config.CommandSource}
	a.mu.Lock()
	if a.closed || epoch != a.epoch {
		a.mu.Unlock()
		return SetupDescriptor{}, false, ErrReviewChanged
	}
	next.Generation = a.current.Generation
	if a.online && a.current == next {
		a.mu.Unlock()
		return next, false, nil
	}
	a.online = false
	admitted := a.admitted.DoneChan()
	a.mu.Unlock()
	if verify != nil {
		select {
		case <-admitted:
		case <-ctx.Done():
			return SetupDescriptor{}, false, ctx.Err()
		}
		if err := verify(next); err != nil {
			return SetupDescriptor{}, false, err
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || epoch != a.epoch {
		return SetupDescriptor{}, false, ErrReviewChanged
	}
	next.Generation++
	host := *h
	host.config.PolicyDirectory = dir
	a.current = next
	a.registrationEpoch = uuid.NewString()
	a.host = &host
	a.online = true
	return next, true, nil
}

func (a *SetupAssociation) Current() (SetupDescriptor, bool) {
	if a == nil {
		return SetupDescriptor{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.current, a.online && !a.closed
}

// Disconnect closes admission before a stop or identity change. Already
// admitted units retain their lease until they publish their durable result.
func (a *SetupAssociation) Disconnect() { a.mu.Lock(); a.online = false; a.epoch++; a.mu.Unlock() }
func (a *SetupAssociation) Stop() <-chan struct{} {
	_, _, done := a.Retire()
	return done
}

// Retire closes admission and returns the last verified descriptor and the
// epoch of its admitted work. No new lease can enter while deletion is recorded.
func (a *SetupAssociation) Retire() (SetupDescriptor, string, <-chan struct{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	a.online = false
	a.epoch++
	return a.current, a.registrationEpoch, a.admitted.DoneChan()
}
func (a *SetupAssociation) Close() { <-a.Stop() }

func (a *SetupAssociation) admit(want SetupDescriptor) (func(), error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.online || a.closed || a.current != want {
		return nil, ErrReviewChanged
	}
	a.admitted.Add()
	return a.admitted.Done, nil
}

func (a *SetupAssociation) Bind(want SetupDescriptor, kind, principal, session string, readFiles bool) (*Host, error) {
	if a == nil {
		return nil, ErrReviewChanged
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.online || a.closed || a.current != want || principal != want.OwnerID {
		return nil, ErrReviewChanged
	}
	p := Principal{Kind: kind, AuthorityID: want.AuthorityID, UserID: principal, WorkerID: want.WorkerID, PolicyOwnerID: want.OwnerID, PolicyStoreID: want.PolicyStoreID, DesktopSession: session, CanReadFiles: readFiles, registrationEpoch: a.registrationEpoch}
	h := a.host.ForPrincipal(p)
	h.config.AdmitUnit = func(_ context.Context, _ Principal) (func(), error) {
		id, err := PolicyStoreIdentity(want.PolicyDirectory)
		if err != nil || id != want.PolicyStoreID {
			return nil, ErrReviewChanged
		}
		return a.admit(want)
	}
	return h, nil
}

// WithAdmission also requires a native session lease before a Worker-associated
// Desktop unit can enter the filesystem coordinator.
func (h *Host) WithAdmission(acquire func(context.Context) (func(), error)) *Host {
	result := *h
	previous := h.config.AdmitUnit
	result.config.AdmitUnit = func(ctx context.Context, p Principal) (func(), error) {
		done, err := acquire(ctx)
		if err != nil {
			return nil, err
		}
		if previous == nil {
			return done, nil
		}
		release, err := previous(ctx, p)
		if err != nil {
			done()
			return nil, err
		}
		return func() { release(); done() }, nil
	}
	return &result
}

func (h *Host) MatchesAccount(ctx context.Context, d SetupDescriptor) bool {
	a, err := h.config.Account(ctx)
	return err == nil && a.ID == d.AccountID && a.InstallationID == d.InstallationID
}

func (h *Host) withAdmission(ctx context.Context, p Principal, run func() error) error {
	if h.config.EphemeralRegistration {
		return errPersistentWorker
	}
	if h.config.AdmitUnit == nil {
		return run()
	}
	release, err := h.config.AdmitUnit(ctx, p)
	if err != nil {
		return err
	}
	defer release()
	return run()
}

var errPersistentWorker = errors.New("select a persistent Worker to apply setup and recover its results")
