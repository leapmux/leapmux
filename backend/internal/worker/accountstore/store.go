// Package accountstore keeps the account store of one user on this Worker: the titles of
// the workspaces and the shared memory (see account_store.proto). Each Worker of the user
// holds every object as readable text. The Hub gives the order of the changes, and it gets
// each change only in a sealed form.
//
// The package knows no kind of object. Its rules concern only which version of an object
// counts, and that no version gets lost.
package accountstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/backoffutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	// passInterval is the time between two passes without a signal. A signal of the Hub
	// can get lost with the connection.
	passInterval = 10 * time.Minute
	// answerTimeout is how long a caller waits. The Worker continues after it.
	answerTimeout = 10 * time.Second
	// callTimeout limits one call to the Hub. An answer has up to 8 MiB.
	callTimeout = time.Minute

	// maxAttempts is how often a change asks its rules again after a conflict.
	maxAttempts = 5
	// maxRounds ends a pass that makes no progress, such as with a Hub that never accepts
	// a change. The next pass comes after a delay.
	maxRounds = 1000

	passTimerTag   = "account-store-pass"
	answerTimerTag = "account-store-answer"
)

// The errors of Change. Each other error comes from build, or it is a failure of this
// machine.
var (
	// ErrOffline: the Hub is out of reach, and the change is not new. Nothing is stored.
	ErrOffline = errors.New("this change needs the connection to the Hub, and nothing is saved")
	// ErrWaitsForCopy: this machine has an old copy or none. Nothing is stored.
	ErrWaitsForCopy = errors.New("this machine waits for a copy from another machine, so it cannot change this now")
	// ErrUnknownResult: the Hub gave no answer in time. The change still waits.
	ErrUnknownResult = errors.New("LeapMux does not know yet whether this is saved. It tries again by itself")
	// ErrWorkspaceGone: the change has the title of a workspace that does not exist any more.
	ErrWorkspaceGone = errors.New("this workspace does not exist any more")
	// ErrConflict: other machines changed the same object at each attempt.
	ErrConflict = errors.New("another device changed the same thing at the same moment. Try again")
	// ErrTooLarge: one change holds at most 200 objects (contracts.MemoryLimitsObjectsPerChange) and 2 MiB.
	ErrTooLarge = errors.New("this change is too large")
	// ErrNoOwner: the Hub did not tell this Worker its owner yet.
	ErrNoOwner = errors.New("this machine does not know its owner yet")

	errOwnerChanged = errors.New("the owner of this machine changed during the work")
)

// Hub is the part of the Hub that the store uses. The five calls belong to
// WorkerConnectorService.
type Hub interface {
	SyncAccountStore(context.Context, *leapmuxv1.SyncAccountStoreRequest) (*leapmuxv1.SyncAccountStoreResponse, error)
	CommitAccountChange(context.Context, *leapmuxv1.CommitAccountChangeRequest) (*leapmuxv1.CommitAccountChangeResponse, error)
	PutAccountCopyPage(context.Context, *leapmuxv1.PutAccountCopyPageRequest) (*leapmuxv1.PutAccountCopyPageResponse, error)
	GetAccountCopyPage(context.Context, *leapmuxv1.GetAccountCopyPageRequest) (*leapmuxv1.GetAccountCopyPageResponse, error)
	RebuildAccountStore(context.Context, *leapmuxv1.RebuildAccountStoreRequest) (*leapmuxv1.RebuildAccountStoreResponse, error)
}

// Pins remembers the keys of the other Workers. *tofupins.Store implements it.
type Pins interface {
	// Resolve compares keys with the pin of a Worker. An error that matches
	// tofupins.ErrKeyMismatch says that they differ. commit stores the pin.
	Resolve(ctx context.Context, workerID string, keys *leapmuxv1.WorkerPublicKeys) (commit func(context.Context) error, err error)
}

// Kinds knows the kinds of the objects. It only answers, and the store does the work. The
// goroutine of the store calls it, so it must not wait for the store.
type Kinds interface {
	// UntitledWorkspaces returns the workspaces that an object needs, but that have no title.
	UntitledWorkspaces(ctx context.Context, view View) []string
	// DeletionsFor returns what must go because something else is deleted: each title of
	// workspaceIDs, each object of a workspace that is listed or whose title is a deleted
	// object, and each object that has no use without another one that is gone. The store asks
	// after each reading, so it also finds what a machine with an earlier version left. An
	// object of the answer has its ID and the actor, and a body when its last content changes.
	DeletionsFor(ctx context.Context, view View, workspaceIDs []string) []*leapmuxv1.StoredObject
	// ProjectLevel populates kind-specific summary fields on level from view so accountstore
	// remains agnostic to object bodies.
	ProjectLevel(view View, level *leapmuxv1.AccountStoreLevel)
}

// Options are the parts that the store works with. Each one without a comment is required.
type Options struct {
	DB       *sql.DB
	WorkerID string
	// Keys are the public keys of this Worker.
	Keys   *leapmuxv1.WorkerPublicKeys
	Hub    Hub
	Sealer Sealer
	// Pins is nil when the file of the pins is out of use. The store then sends nothing to
	// another machine, and what it has to say waits.
	Pins  Pins
	Kinds Kinds
	Clock quartz.Clock
	// Owner returns the user of this Worker, and the zero value while nobody knows it.
	Owner func() userid.UserID
	// Connected reports whether the Hub accepted the connection of this Worker.
	Connected func() bool

	// newID makes the IDs of the changes and of the copies. Nil: random ones.
	newID func() string
	// fault stops the work at a step. Only a test sets it.
	fault func(step string) error
	// copyPageBytes is the most that a page of a full copy holds. 0: MaxChangeMessageSize.
	copyPageBytes int
}

// Store is the account store of the owner of this Worker. One goroutine runs every pass and
// every change (see Run). Any goroutine can read.
type Store struct {
	opts Options

	// mu serializes the transactions and the loads, so a load never replaces a newer state.
	mu      sync.Mutex
	present atomic.Pointer[state]

	requests chan *request
	trigger  chan struct{}
	done     chan struct{}

	// Only the goroutine of the store uses these.
	workingOwner userid.UserID
	// upToDate: the last pass reached the head of the order, and nothing waits.
	upToDate bool
	// reading: a pass reads, so a change that comes in between cannot use the Hub.
	reading  bool
	verified map[string]*leapmuxv1.WorkerPublicKeys

	statusMu          sync.Mutex
	status            status
	subscribers       map[*func(*leapmuxv1.AccountStoreLevel)]struct{}
	prefixSubscribers map[*prefixSubscriber]struct{}
	level             *leapmuxv1.AccountStoreLevel // The last one that the subscribers got.
}

type prefixSubscriber struct {
	prefix    string
	fn        func()
	hasDigest bool
	digest    string
}

// status is what the store learned from the Hub since the start.
type status struct {
	owner userid.UserID
	// heard: the Hub gave an answer that the store acted on.
	heard bool
	// waits: the last answer said that another machine must send a copy first.
	waits    bool
	machines []machine
}

// machine is one registered Worker of the user, as the last answer of the Hub states it.
type machine struct {
	*leapmuxv1.AccountStoreWorker
	// keyChanged: its keys differ from the pin, so this Worker seals nothing for it.
	keyChanged bool
	// keyErr: nobody could compare its keys now.
	keyErr error
}

// New returns a store. It works after Run starts, and it can be read at once.
func New(opts Options) *Store {
	if opts.newID == nil {
		opts.newID = id.Generate
	}
	if opts.copyPageBytes == 0 {
		opts.copyPageBytes = seal.MaxChangeMessageSize
	}
	if opts.fault == nil {
		opts.fault = func(string) error { return nil }
	}
	return &Store{
		opts:              opts,
		requests:          make(chan *request),
		trigger:           make(chan struct{}, 1),
		done:              make(chan struct{}),
		verified:          map[string]*leapmuxv1.WorkerPublicKeys{},
		subscribers:       map[*func(*leapmuxv1.AccountStoreLevel)]struct{}{},
		prefixSubscribers: map[*prefixSubscriber]struct{}{},
	}
}

// Trigger asks for a pass. It never blocks: the connection to the Hub and its nudges call it.
func (s *Store) Trigger() {
	select {
	case s.trigger <- struct{}{}:
	default:
	}
}

// Start runs the goroutine of the store until ctx ends. The returned channel closes when it
// ended. Call it once.
func (s *Store) Start(ctx context.Context) <-chan struct{} {
	go s.Run(ctx)
	return s.done
}

// Run does every pass and every change until ctx ends.
func (s *Store) Run(ctx context.Context) {
	defer close(s.done)
	retry := backoffutil.NewBackoff(time.Second, 3*time.Minute, 0.2)
	timer := s.opts.Clock.NewTimer(passInterval, passTimerTag)
	defer timer.Stop(passTimerTag)
	// next states when the following pass runs without a signal.
	next := func(err error) {
		delay := passInterval
		switch {
		case err == nil, errors.Is(err, ErrWaitsForCopy), errors.Is(err, ErrOffline), errors.Is(err, ErrNoOwner):
			// The nudge of the Hub, the connection, or the owner starts the next one.
			retry.Reset()
		default:
			delay = retry.Next()
			slog.Warn("cannot bring the account store up to date; trying again", "after", delay, "error", err)
		}
		timer.Reset(delay, passTimerTag)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case r := <-s.requests:
			wasUpToDate := s.upToDate
			s.serve(ctx, r)
			if wasUpToDate && !s.upToDate {
				timer.Reset(retry.Next(), passTimerTag)
			}
		case <-s.trigger:
			retry.Reset()
			next(s.pass(ctx))
		case <-timer.C:
			next(s.pass(ctx))
		}
		if ctx.Err() != nil {
			return
		}
	}
}

// state returns the present state of the owner. It reads the database only for the first
// time, after a new owner, and after a transaction whose end nobody knows.
func (s *Store) state(ctx context.Context) (*state, error) {
	owner := s.opts.Owner()
	if owner.IsZero() {
		return nil, ErrNoOwner
	}
	if st := s.present.Load(); st != nil && sameOwner(st.owner, owner) {
		return st, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stateLocked(ctx, owner)
}

func (s *Store) stateLocked(ctx context.Context, owner userid.UserID) (*state, error) {
	if st := s.present.Load(); st != nil && sameOwner(st.owner, owner) {
		return st, nil
	}
	st, err := loadState(ctx, db.New(s.opts.DB), owner)
	if err != nil {
		return nil, err
	}
	s.present.Store(st)
	return st, nil
}

// sameOwner compares two owners. An unknown one is nobody, so it equals no other.
func sameOwner(a, b userid.UserID) bool { return a.MatchesUser(b) }

// begin fixes the owner for the work of the goroutine.
func (s *Store) begin(ctx context.Context) error {
	st, err := s.state(ctx)
	if err != nil {
		return err
	}
	if !sameOwner(s.workingOwner, st.owner) {
		s.workingOwner, s.upToDate = st.owner, false
	}
	return nil
}

// own returns the present state for the work of the goroutine. It fails when the owner
// changed since begin, so no text of one user reaches the calls for another one.
func (s *Store) own(ctx context.Context) (*state, error) {
	st, err := s.state(ctx)
	if err != nil {
		return nil, err
	}
	if !sameOwner(st.owner, s.workingOwner) {
		return nil, errOwnerChanged
	}
	return st, nil
}

// inTx runs fn in one transaction on a copy of the state, and publishes the copy after the
// commit.
func (s *Store) inTx(ctx context.Context, fn func(t *txn) error) error {
	if err := s.runTx(ctx, fn); err != nil {
		return err
	}
	s.notify()
	return nil
}

func (s *Store) runTx(ctx context.Context, fn func(t *txn) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.stateLocked(ctx, s.workingOwner)
	if err != nil {
		return err
	}
	tx, err := s.opts.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin a transaction of the account store: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	t := &txn{ctx: ctx, q: db.New(tx), newID: s.opts.newID, state: st.clone()}
	if err := fn(t); err != nil {
		return err
	}
	if err := t.putHead(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		// Nobody knows whether the rows changed, so the next use reads them.
		s.present.Store(nil)
		return fmt.Errorf("commit the account store: %w", err)
	}
	s.present.Store(t.state)
	return nil
}

// call runs one call to the Hub for the owner that begin fixed.
func call[Req, Resp any](ctx context.Context, s *Store, fn func(context.Context, Req) (Resp, error), req Req) (Resp, error) {
	var none Resp
	if !sameOwner(s.opts.Owner(), s.workingOwner) {
		return none, errOwnerChanged
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return fn(ctx, req)
}

// ---------------------------------------------------------------------------
// Reading
// ---------------------------------------------------------------------------

// View is the store at one moment. Its objects belong together, and Level describes exactly
// them. The zero value is an empty store.
type View struct {
	store  *Store
	state  *state
	status leapmuxv1.AccountStoreStatus
	// waitReason: see WaitReason.
	waitReason error
}

// WaitingChange is a change of this machine that the order does not have yet.
type WaitingChange struct {
	ChangeID string
	// Versions are what the change writes. The time of one that is not confirmed is zero.
	Versions []Version
	// Confirmed: the Hub has the change, and it comes back in the order soon.
	Confirmed bool
}

// View returns the present objects of the owner.
func (s *Store) View(ctx context.Context) (View, error) {
	st, err := s.state(ctx)
	if err != nil {
		return View{}, err
	}
	return View{store: s, state: st, status: s.statusOf(st)}, nil
}

// Object returns the present version of an object. ok is false for an absent object, and for
// a deleted one whose content is gone.
func (v View) Object(objectID string) (Version, bool) {
	if v.state == nil {
		return Version{}, false
	}
	version, ok := v.state.objects[objectID]
	if !ok || version.forgotten() {
		return Version{}, false
	}
	return version, true
}

// Objects returns each present object whose ID has the prefix, by its ID. It includes a
// deleted one while its content is there.
func (v View) Objects(prefix string) []Version {
	if v.state == nil {
		return nil
	}
	var versions []Version
	for objectID, version := range v.state.objects {
		if strings.HasPrefix(objectID, prefix) && !version.forgotten() {
			versions = append(versions, version)
		}
	}
	slices.SortFunc(versions, func(a, b Version) int { return strings.Compare(a.Object.GetObjectId(), b.Object.GetObjectId()) })
	return versions
}

// IsKnown reports whether this machine ever had the object, also when only the mark of its
// deletion is left.
func (v View) IsKnown(objectID string) bool {
	if v.state == nil {
		return false
	}
	_, ok := v.state.objects[objectID]
	return ok
}

// IsDeleted reports whether the object is deleted, also when only the mark is left. It is
// false for an object that this machine never had.
func (v View) IsDeleted(objectID string) bool {
	return v.state != nil && v.state.objects[objectID].Object.GetDeleted()
}

// Waiting returns the changes that wait, in the order of their sending.
func (v View) Waiting() []WaitingChange {
	if v.state == nil {
		return nil
	}
	waiting := make([]WaitingChange, len(v.state.outbox))
	for i, row := range v.state.outbox {
		waiting[i] = WaitingChange{ChangeID: row.changeID, Versions: rowVersions(row), Confirmed: !row.committedAt.IsZero()}
	}
	return waiting
}

// WaitReason returns why the change of a Build would wait for its sending: ErrOffline, or
// ErrWaitsForCopy. It is nil when the Hub decides about the change now. A Build that must see the
// present version of an object returns it as its error.
func (v View) WaitReason() error { return v.waitReason }

// HubTime is the time of the Hub at the last contact. Only this clock decides what is old.
func (v View) HubTime() time.Time {
	if v.state == nil {
		return time.Time{}
	}
	return v.state.hubTime
}

// NeverHadCopy reports whether this machine has nothing because it waits for its first copy, or
// because the Hub did not say yet whether there is anything.
func (v View) NeverHadCopy() bool {
	return v.status != leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY && (v.state == nil || (v.state.position == 0 && len(v.state.objects) == 0))
}

// Level describes the view without its content, letting Kinds project kind-specific summary fields.
func (v View) Level() *leapmuxv1.AccountStoreLevel {
	level := &leapmuxv1.AccountStoreLevel{Status: v.status}
	if v.state == nil {
		return level
	}
	level.Position, level.WorkspacePosition, level.MemoryPosition = v.state.position, v.state.workspacePosition, v.state.memoryPosition
	for _, row := range v.state.outbox {
		if row.committedAt.IsZero() {
			level.WaitingChanges++
		}
	}
	if v.store != nil && v.store.opts.Kinds != nil {
		v.store.opts.Kinds.ProjectLevel(v, level)
	}
	return level
}

// Versions returns the present version of an object and its earlier ones, the newest first.
func (s *Store) Versions(ctx context.Context, objectID string) ([]Version, error) {
	view, err := s.View(ctx)
	if err != nil {
		return nil, err
	}
	return view.Versions(ctx, objectID)
}

// AllVersions returns the present version and earlier versions of every object, keyed by object ID
// (newest first), using a single database query.
func (s *Store) AllVersions(ctx context.Context) (map[string][]Version, error) {
	view, err := s.View(ctx)
	if err != nil {
		return nil, err
	}
	return view.AllVersions(ctx)
}

// AllVersions returns the version in the view and earlier versions of every object, keyed by object ID
// (newest first), using a single database query.
func (v View) AllVersions(ctx context.Context) (map[string][]Version, error) {
	if v.store == nil {
		return nil, nil
	}
	s, st := v.store, v.state
	owner, ok := userid.OwnerFilter(st.owner)
	if !ok {
		return nil, ErrNoOwner
	}
	rows, err := db.New(s.opts.DB).ListAllAccountObjectVersions(ctx, owner)
	if err != nil {
		return nil, fmt.Errorf("read all object versions: %w", err)
	}
	out := make(map[string][]Version, len(st.objects))
	for id, present := range st.objects {
		if !present.forgotten() {
			out[id] = []Version{present}
		}
	}
	for _, row := range rows {
		version, err := versionFromRow(row)
		if err != nil {
			return nil, err
		}
		list := out[row.ObjectID]
		if len(list) == 0 || list[0].ChangeID != version.ChangeID {
			out[row.ObjectID] = append(list, version)
		}
	}
	return out, nil
}

// Versions returns the version of an object in the view and its earlier ones, the newest first. It reads the database.
func (v View) Versions(ctx context.Context, objectID string) ([]Version, error) {
	if v.store == nil {
		return nil, nil
	}
	s, st := v.store, v.state
	owner, ok := userid.OwnerFilter(st.owner)
	if !ok {
		return nil, ErrNoOwner
	}
	rows, err := db.New(s.opts.DB).ListAccountObjectVersions(ctx, db.ListAccountObjectVersionsParams{OwnerUserID: owner, ObjectID: objectID})
	if err != nil {
		return nil, fmt.Errorf("read the versions of an object: %w", err)
	}
	var versions []Version
	if present, ok := st.objects[objectID]; ok && !present.forgotten() {
		versions = append(versions, present)
	}
	for _, row := range rows {
		version, err := versionFromRow(row)
		if err != nil {
			return nil, err
		}
		// A change between the two reads can move the present version into the rows.
		if len(versions) == 0 || versions[0].ChangeID != version.ChangeID {
			versions = append(versions, version)
		}
	}
	return versions, nil
}

// Machines returns the machines of the user, as the last answer of the Hub states them.
func (s *Store) Machines() []*leapmuxv1.AccountStoreMachine {
	owner := s.opts.Owner()
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if !sameOwner(s.status.owner, owner) {
		return nil
	}
	machines := make([]*leapmuxv1.AccountStoreMachine, len(s.status.machines))
	for i, m := range s.status.machines {
		// The answer of the Hub came before this machine applied the changes in it.
		current := m.GetWorkerId() == s.opts.WorkerID && s.status.heard && !s.status.waits
		machines[i] = &leapmuxv1.AccountStoreMachine{
			WorkerId: m.GetWorkerId(), HasCopy: m.GetHasCopy() || current, UpToDate: m.GetUpToDate() || current, LastContactAt: m.GetLastContactAt(),
			KeyChanged: m.keyChanged, OnlyCopy: m.GetOnlyCopy(),
		}
	}
	return machines
}

// Level returns where the store stands. It never fails: without an owner, the store
// connects.
func (s *Store) Level(ctx context.Context) *leapmuxv1.AccountStoreLevel {
	view, err := s.View(ctx)
	if err != nil {
		return &leapmuxv1.AccountStoreLevel{Status: leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_CONNECTING}
	}
	return view.Level()
}

// Subscribe calls fn after each change of the level. fn must not block, and it must not
// call Change. The returned function ends the subscription.
func (s *Store) Subscribe(fn func(*leapmuxv1.AccountStoreLevel)) (unsubscribe func()) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.subscribers[&fn] = struct{}{}
	return func() {
		s.statusMu.Lock()
		defer s.statusMu.Unlock()
		delete(s.subscribers, &fn)
	}
}

// SubscribePrefix calls fn only when the set of stored objects whose ID starts
// with prefix changes (or the owner changes). fn must not block or call Change.
func (s *Store) SubscribePrefix(prefix string, fn func()) (unsubscribe func()) {
	sub := &prefixSubscriber{prefix: prefix, fn: fn}
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.prefixSubscribers[sub] = struct{}{}
	return func() {
		s.statusMu.Lock()
		defer s.statusMu.Unlock()
		delete(s.prefixSubscribers, sub)
	}
}

func prefixObjectsDigest(st *state, prefix string) string {
	ids := make([]string, 0)
	for id := range st.objects {
		if strings.HasPrefix(id, prefix) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	var b strings.Builder
	b.WriteString(st.owner.String())
	for _, id := range ids {
		v := st.objects[id]
		b.WriteByte('\x00')
		b.WriteString(id)
		b.WriteByte(':')
		b.WriteString(v.ChangeID)
		b.WriteByte(':')
		b.WriteString(strconv.FormatUint(v.Object.GetRevision(), 10))
		if v.Object.GetDeleted() {
			b.WriteString(":del")
		}
	}
	return b.String()
}

// statusOf returns what the user must know about a state.
func (s *Store) statusOf(st *state) leapmuxv1.AccountStoreStatus {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	switch {
	case !sameOwner(s.status.owner, st.owner) || !s.status.heard:
		return leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_CONNECTING
	case !s.status.waits:
		return leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY
	case st.position == 0 && len(st.objects) == 0:
		return leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_WAITS_FOR_FIRST_COPY
	default:
		return leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_WAITS_FOR_COPY
	}
}

func (s *Store) setStatus(change func(*status)) {
	s.statusMu.Lock()
	if !sameOwner(s.status.owner, s.workingOwner) {
		s.status = status{owner: s.workingOwner}
	}
	change(&s.status)
	s.statusMu.Unlock()
	s.notify()
}

// notify tells the subscribers when the level changed. Only the goroutine of the store
// calls it, so the levels arrive in their order.
func (s *Store) notify() {
	st := s.present.Load()
	if st == nil {
		return
	}
	level := View{store: s, state: st, status: s.statusOf(st)}.Level()
	s.statusMu.Lock()
	var prefixCallbacks []func()
	for sub := range s.prefixSubscribers {
		digest := prefixObjectsDigest(st, sub.prefix)
		if !sub.hasDigest || sub.digest != digest {
			sub.hasDigest = true
			sub.digest = digest
			prefixCallbacks = append(prefixCallbacks, sub.fn)
		}
	}
	var subscribers []func(*leapmuxv1.AccountStoreLevel)
	if !proto.Equal(level, s.level) {
		s.level = level
		subscribers = make([]func(*leapmuxv1.AccountStoreLevel), 0, len(s.subscribers))
		for fn := range s.subscribers {
			subscribers = append(subscribers, *fn)
		}
	}
	s.statusMu.Unlock()
	for _, fn := range subscribers {
		fn(proto.CloneOf(level))
	}
	for _, fn := range prefixCallbacks {
		fn()
	}
}

// ---------------------------------------------------------------------------
// Writing
// ---------------------------------------------------------------------------

// Build returns the objects that a change writes, from the present ones. It can run several
// times, because another machine can change an object in between. An object of the answer has
// its ID, the actor, the body, and deleted. The store sets everything else. A deleted object
// can leave out the body, and then it keeps the present one. An empty answer changes nothing.
//
// Build runs on the goroutine of the store, so it must not call Change or Refresh. Versions is
// safe. After an error of Change, no Build runs any more.
type Build func(View) ([]*leapmuxv1.StoredObject, error)

// Outcome is the result of a change.
type Outcome struct {
	ChangeID string
	// Versions are what this change wrote. A version can be an earlier one meanwhile. The
	// time of a change that waits is zero.
	Versions []Version
	// Waiting: the change stands only on this machine, and it goes out by itself.
	Waiting bool
}

// Change is the only way to write. A repeated changeID returns the first result and does not
// ask build. The objects of one change arrive on every machine together, or none of them.
//
// Without the Hub, and while this machine waits for a copy, only new objects can wait for
// the sending. Every other change then fails, and nothing is stored.
func (s *Store) Change(ctx context.Context, changeID string, build Build) (Outcome, error) {
	if err := seal.ValidateChangeID(changeID); err != nil {
		return Outcome{}, err
	}
	r := &request{changeID: changeID, build: build, reply: make(chan result, 1)}
	timer := s.opts.Clock.NewTimer(answerTimeout, answerTimerTag)
	defer timer.Stop(answerTimerTag)
	select {
	case s.requests <- r:
	case <-ctx.Done():
		return Outcome{}, ctx.Err()
	case <-s.done:
		return Outcome{}, s.notReached(ctx, changeID)
	case <-timer.C:
		return Outcome{}, s.notReached(ctx, changeID)
	}
	select {
	case got := <-r.reply:
		return got.outcome, got.err
	case <-ctx.Done():
		r.abandon()
		return Outcome{}, ctx.Err()
	case <-s.done:
	case <-timer.C:
	}
	mayBeSaved := r.abandon()
	select {
	case got := <-r.reply:
		// The answer came at the last moment.
		return got.outcome, got.err
	default:
	}
	if mayBeSaved {
		return Outcome{}, ErrUnknownResult
	}
	return Outcome{}, s.notReached(ctx, changeID)
}

// notReached returns the error of a call that nobody looked at in time. An earlier call with the
// same ID can have saved the change.
func (s *Store) notReached(ctx context.Context, changeID string) error {
	st, err := s.state(ctx)
	if err != nil || slices.ContainsFunc(st.outbox, func(r outboxRow) bool { return r.changeID == changeID }) {
		return ErrUnknownResult
	}
	for _, v := range st.objects {
		if v.ChangeID == changeID {
			return ErrUnknownResult
		}
	}
	return ErrOffline
}

// Refresh reads the changes of the other machines, and it sends the ones that wait here. It
// returns after that, or when ctx ends. The view is the best one that this machine has then,
// so a caller has no use for the reason of a failure.
func (s *Store) Refresh(ctx context.Context) {
	r := &request{refresh: true, reply: make(chan result, 1)}
	select {
	case s.requests <- r:
	case <-ctx.Done():
		return
	case <-s.done:
		return
	}
	select {
	case <-r.reply:
	case <-ctx.Done():
	case <-s.done:
	}
}

// BatchBuild is Build for a multi-batch ChangeAllBatches call. committed holds the outcomes of the
// preceding batches ("<changeID>.1" .. "<changeID>.<n-1>") that have already committed, including
// batches replayed idempotently on retry.
type BatchBuild func(view View, committed []Outcome) ([]*leapmuxv1.StoredObject, error)

// ChangeAll is Change for any number of objects. It makes changes of at most 200 objects
// (contracts.MemoryLimitsObjectsPerChange) and 2 MiB with the IDs "<changeID>.1", "<changeID>.2", and so on. Each one arrives completely
// or not at all. build must return what is left to do in the present view, in a fixed order,
// so a repeated call continues where the first one stopped. The outcomes are the ones of
// the changes that were made, also with an error.
func (s *Store) ChangeAll(ctx context.Context, changeID string, build Build) ([]Outcome, error) {
	return s.ChangeAllBatches(ctx, changeID, func(view View, _ []Outcome) ([]*leapmuxv1.StoredObject, error) {
		return build(view)
	})
}

// ChangeAllBatches is ChangeAll for callers whose follow-up batches depend on what Batch 1 committed.
func (s *Store) ChangeAllBatches(ctx context.Context, changeID string, build BatchBuild) ([]Outcome, error) {
	var outcomes []Outcome
	// The view does not show a change that waits, so build returns its objects again.
	written := map[string]struct{}{}
	for n := 1; ; n++ {
		prev := slices.Clone(outcomes)
		outcome, err := s.Change(ctx, fmt.Sprintf("%s.%d", changeID, n), func(view View) ([]*leapmuxv1.StoredObject, error) {
			objects, err := build(view, prev)
			if err != nil {
				return nil, err
			}
			objects = slices.DeleteFunc(slices.Clone(objects), func(o *leapmuxv1.StoredObject) bool {
				_, ok := written[o.GetObjectId()]
				return ok
			})
			return objects[:batchLength(view.state, objects)], nil
		})
		if err != nil {
			return outcomes, err
		}
		if len(outcome.Versions) == 0 {
			return outcomes, nil
		}
		for _, v := range outcome.Versions {
			written[v.Object.GetObjectId()] = struct{}{}
		}
		outcomes = append(outcomes, outcome)
	}
}

// resendOverhead is what an object can grow by when it goes out again: the ID and the time of
// the first commit.
const resendOverhead = 128

// maxChangeBytes leaves room for a change that goes out again.
const maxChangeBytes = seal.MaxChangeMessageSize - contracts.MemoryLimitsObjectsPerChange*resendOverhead

// objectBytes is the most that an object takes in the message of a change. A deleted object
// without a body gets the one of the present version.
func objectBytes(st *state, o *leapmuxv1.StoredObject) int {
	// The ID of the replaced change, the revision, and the length of the object itself.
	const added = 96
	size := proto.Size(o) + added
	if o.GetDeleted() && o.GetBody() == nil {
		size += proto.Size(st.objects[o.GetObjectId()].Object)
	}
	return size
}

// batchLength returns how many of the first objects fit into one change. An object that is
// too large alone counts as one, so that Change refuses it with its own error.
func batchLength(st *state, objects []*leapmuxv1.StoredObject) int {
	total := 0
	for i, o := range objects {
		total += objectBytes(st, o)
		if i == contracts.MemoryLimitsObjectsPerChange || (i > 0 && total > maxChangeBytes) {
			return i
		}
	}
	return len(objects)
}

// request is one call of Change on its way to the goroutine of the store.
type request struct {
	changeID string
	reply    chan result
	// refresh: the caller wants only the present state, and it changes nothing.
	refresh bool

	mu    sync.Mutex
	build Build
	// abandoned: the caller has its answer.
	abandoned bool
	// sent: the change stands in the outbox, so the Hub can have it.
	sent bool
}

type result struct {
	outcome Outcome
	err     error
}

// abandon says that the caller waits no longer, and returns whether the change can still be
// saved. After it, no build runs.
func (r *request) abandon() (mayBeSaved bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.abandoned = true
	return r.sent
}

// run builds the objects and stores them, while the caller still waits. ok is false when it
// does not.
func (r *request) run(store func(Build) error) (ok bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.abandoned {
		return false, nil
	}
	if err := store(r.build); err != nil {
		return true, err
	}
	r.sent = true
	return true, nil
}

// refused says that the Hub does not have the change.
func (r *request) refused() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = false
}

func (s *Store) serve(ctx context.Context, r *request) {
	if r.refresh {
		r.reply <- result{err: s.refresh(ctx)}
		return
	}
	outcome, err := s.write(ctx, r)
	r.reply <- result{outcome: outcome, err: err}
}

// serveWaiting serves every caller that waits now. A long step of a pass calls it, such as
// between two pages of a copy.
func (s *Store) serveWaiting(ctx context.Context) {
	for ctx.Err() == nil {
		select {
		case r := <-s.requests:
			s.serve(ctx, r)
		default:
			return
		}
	}
}

// refresh is a pass without the copies. During a pass that reads, the running one is enough.
func (s *Store) refresh(ctx context.Context) error {
	if err := s.begin(ctx); err != nil {
		return err
	}
	if !s.opts.Connected() || s.reading {
		return ErrOffline
	}
	return s.advance(ctx, false)
}

// errNothingToDo ends a write whose build returned no object.
var errNothingToDo = errors.New("the change has no object")

// write makes one change, and it returns after this machine applied it.
func (s *Store) write(ctx context.Context, r *request) (Outcome, error) {
	if err := s.begin(ctx); err != nil {
		return Outcome{}, err
	}
	var reason error
	switch {
	case !s.opts.Connected():
		reason = ErrOffline
	case s.reading:
		reason = s.reasonToWait()
	case !s.upToDate:
		// Also a repeated call comes here while its first change waits.
		if err := s.advance(ctx, false); err != nil {
			if ctx.Err() != nil {
				return Outcome{}, ErrOffline
			}
			if !errors.Is(err, ErrWaitsForCopy) {
				slog.Warn("cannot bring the account store up to date for a change", "error", err)
			}
			reason = s.reasonToWait()
		}
	}
	if outcome, ok, err := s.repeated(ctx, r.changeID); ok || err != nil {
		return outcome, err
	}
	if reason != nil {
		return s.writeLater(ctx, r, reason)
	}
	for range maxAttempts {
		row, err := s.enqueue(ctx, r, nil)
		if errors.Is(err, errNothingToDo) {
			return Outcome{ChangeID: r.changeID}, nil
		}
		if err != nil {
			return Outcome{}, err
		}
		answer, err := s.commit(ctx, row)
		if err != nil {
			s.upToDate = false
			slog.Warn("the hub gave no answer to a change; it goes out again", "change_id", row.changeID, "error", err)
			return Outcome{}, ErrUnknownResult
		}
		if answer.committed {
			outcome := Outcome{ChangeID: row.changeID, Versions: rowVersions(answer.row)}
			// The change is saved, also when this machine cannot read it back now.
			s.upToDate = false
			if err := s.advance(ctx, false); err != nil {
				slog.Warn("cannot read back a saved change; trying again", "change_id", row.changeID, "error", err)
			}
			return outcome, nil
		}
		if err := s.inTx(ctx, func(t *txn) error { return t.endOutbox(row.changeID) }); err != nil {
			s.upToDate = false
			return Outcome{}, err
		}
		r.refused()
		switch {
		case len(answer.missingWorkspaces) > 0:
			return Outcome{}, ErrWorkspaceGone
		case answer.invalid != nil:
			return Outcome{}, answer.invalid
		}
		s.upToDate = false
		if err := s.advance(ctx, false); err != nil {
			slog.Warn("cannot read the changes of the other machines; the change ends", "change_id", row.changeID, "error", err)
			return Outcome{}, s.reasonToWait()
		}
	}
	return Outcome{}, ErrConflict
}

// reasonToWait returns why this machine cannot change a present object now.
func (s *Store) reasonToWait() error {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if sameOwner(s.status.owner, s.workingOwner) && s.status.waits {
		return ErrWaitsForCopy
	}
	return ErrOffline
}

// writeLater stores a change that waits for the Hub or for a copy. Only new objects can
// wait, because nobody can compare a changed one with the present version now.
func (s *Store) writeLater(ctx context.Context, r *request, reason error) (Outcome, error) {
	row, err := s.enqueue(ctx, r, reason)
	if errors.Is(err, errNothingToDo) {
		return Outcome{ChangeID: r.changeID}, nil
	}
	if err != nil {
		return Outcome{}, err
	}
	s.upToDate = false
	return Outcome{ChangeID: row.changeID, Versions: rowVersions(row), Waiting: true}, nil
}

// enqueue asks build for the objects, and stores them in the outbox before the Hub hears of
// them. waitReason is not nil when the change waits, and then each object must be new.
func (s *Store) enqueue(ctx context.Context, r *request, waitReason error) (outboxRow, error) {
	st, err := s.own(ctx)
	if err != nil {
		return outboxRow{}, err
	}
	ok, err := r.run(func(build Build) error {
		objects, err := build(View{store: s, state: st, status: s.statusOf(st), waitReason: waitReason})
		if err != nil {
			return err
		}
		if objects, err = prepare(st, objects); err != nil {
			return err
		}
		if waitReason != nil {
			for _, o := range objects {
				if _, known := st.objects[o.GetObjectId()]; known || o.GetDeleted() || st.inOutbox(o.GetObjectId()) {
					return waitReason
				}
			}
		}
		return s.inTx(ctx, func(t *txn) error { return t.appendOutbox(r.changeID, objects) })
	})
	if err != nil {
		return outboxRow{}, err
	}
	if !ok {
		return outboxRow{}, ErrOffline
	}
	if st, err = s.own(ctx); err != nil {
		return outboxRow{}, err
	}
	return st.outbox[len(st.outbox)-1], nil
}

// prepare gives each object the next revision and the version that it replaces. It leaves out
// the deletion of an object that is not there.
func prepare(st *state, built []*leapmuxv1.StoredObject) ([]*leapmuxv1.StoredObject, error) {
	objects := make([]*leapmuxv1.StoredObject, 0, len(built))
	seen := make(map[string]struct{}, len(built))
	total := 0
	for _, b := range built {
		objectID := b.GetObjectId()
		if err := validateObject(b); err != nil {
			return nil, err
		}
		if _, ok := seen[objectID]; ok {
			return nil, fmt.Errorf("the change has the object %s twice", objectID)
		}
		seen[objectID] = struct{}{}
		present, known := st.objects[objectID]
		if b.GetDeleted() && (!known || present.Object.GetDeleted()) {
			continue
		}
		o := proto.CloneOf(b)
		if o.GetDeleted() && o.GetBody() == nil {
			o.Body = proto.CloneOf(present.Object).GetBody()
		}
		o.Revision, o.ReplacesChangeId = present.Object.GetRevision()+1, present.ChangeID
		o.FirstChangeId, o.FirstCommittedAt = "", nil
		total += objectBytes(st, b)
		objects = append(objects, o)
	}
	if len(objects) == 0 {
		return nil, errNothingToDo
	}
	if len(objects) > contracts.MemoryLimitsObjectsPerChange || total > maxChangeBytes {
		return nil, ErrTooLarge
	}
	return objects, nil
}

func validateObject(object *leapmuxv1.StoredObject) error {
	objectID := object.GetObjectId()
	if err := seal.ValidateObjectID(objectID); err != nil {
		return err
	}
	channelID, isChannel := strings.CutPrefix(objectID, seal.MessagingChannelObjectPrefix)
	channel := object.GetMessagingChannel()
	if isChannel && channel == nil && object.GetDeleted() && object.GetBody() == nil {
		return nil
	}
	if isChannel != (channel != nil) || isChannel && channel.GetId() != channelID {
		return errors.New("the messaging channel does not match its object ID")
	}
	return nil
}

func rowVersions(row outboxRow) []Version {
	versions := make([]Version, len(row.objects))
	for i, o := range row.objects {
		changeID, at := row.version(o)
		versions[i] = Version{Object: o, ChangeID: changeID, ChangedAt: at}
	}
	return versions
}

// repeated returns the first result of a change that this machine knows already.
func (s *Store) repeated(ctx context.Context, changeID string) (Outcome, bool, error) {
	st, err := s.own(ctx)
	if err != nil {
		return Outcome{}, false, err
	}
	outcome := Outcome{ChangeID: changeID}
	for _, row := range st.outbox {
		if row.changeID != changeID {
			continue
		}
		outcome.Versions = rowVersions(row)
		if !row.committedAt.IsZero() {
			return outcome, true, nil
		}
		if slices.ContainsFunc(row.objects, func(o *leapmuxv1.StoredObject) bool { return o.GetReplacesChangeId() != "" }) {
			return Outcome{}, false, ErrUnknownResult
		}
		outcome.Waiting = true
		return outcome, true, nil
	}
	for _, v := range st.objects {
		if v.ChangeID == changeID {
			outcome.Versions = append(outcome.Versions, v)
		}
	}
	owner, ok := userid.OwnerFilter(st.owner)
	if !ok {
		return Outcome{}, false, ErrNoOwner
	}
	rows, err := db.New(s.opts.DB).ListAccountObjectVersionsOfChange(ctx, db.ListAccountObjectVersionsOfChangeParams{OwnerUserID: owner, ChangeID: changeID})
	if err != nil {
		return Outcome{}, false, fmt.Errorf("look for the change: %w", err)
	}
	for _, row := range rows {
		version, err := versionFromRow(row)
		if err != nil {
			return Outcome{}, false, err
		}
		outcome.Versions = append(outcome.Versions, version)
	}
	slices.SortFunc(outcome.Versions, func(a, b Version) int { return strings.Compare(a.Object.GetObjectId(), b.Object.GetObjectId()) })
	return outcome, len(outcome.Versions) > 0, nil
}

func timestampOf(p *timestamppb.Timestamp) time.Time {
	return p.AsTime().Truncate(time.Millisecond)
}
