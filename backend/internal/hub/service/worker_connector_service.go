package service

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"
	"github.com/coder/websocket"
	"github.com/leapmux/leapmux/channelwire"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/channelmgr"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/notifier"
	"github.com/leapmux/leapmux/internal/hub/peer"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/util/verifycode"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

type WorkerConnectorService struct {
	hubAuthorityID string
	hasher         auth.SecretHasher
	store          store.Store
	workerMgr      *workermgr.Manager
	channelMgr     *channelmgr.Manager
	pending        *workermgr.PendingRequests
	notifier       *notifier.Notifier
	layoutEngine   *layout.Engine
	broadcaster    syncbus.SyncBroadcaster
	accountNudger  accountStoreNudger
	// workspaces creates and deletes the workspaces of the Automations.
	workspaces *WorkspaceService
	// clock drives each stream's hello deadline so a test can advance it.
	clock quartz.Clock
	// identityDeliveries serializes, per owner, every identity delivery as one
	// critical section: read the username, then publish the name. The stream handler publishes
	// by registering the connection, whose greeting carries the name (see
	// registerGreetedConn). RedeliverWorkerIdentity takes its snapshot of the owner's
	// connections inside the section, reads, and enqueues to each one.
	//
	// Frames then reach a worker in the order of their reads. A rename's re-delivery
	// starts after the rename commits, so its read sees the new name, and a delivery
	// whose read started earlier finishes before it. The last frame a worker
	// receives therefore never holds a name older than the newest rename:
	//   - A stream handler that read the old name holds the lock until the registry holds
	//     its connection, so the re-delivery's snapshot finds that connection.
	//   - A stream handler that starts after the re-delivery reads the new name.
	//
	// Without it, a read that returned the old name could enqueue after the
	// re-delivery of the new one, or a re-delivery could miss a connection that was
	// about to register. The worker would keep the old name until the next account
	// change.
	//
	// The locks are striped by a hash of the owner id, so memory stays fixed
	// however many accounts exist. Two owners on one stripe only wait for each
	// other. The zero value is ready to use.
	identityDeliveries keyedMutexes
	// credentialPublications orders token replacement against stream publication.
	credentialPublications keyedMutexes
	// queuePool is the WORKER outbound queue budget every worker stream's
	// writer draws from. Deliberately not shared with the frontend relays:
	// reclaiming can only ever cost a member of the same pool, and dropping a
	// worker discards every user's channels on that machine where dropping a
	// tab costs a reconnect. See sendq.Pool on membership as a blast radius.
	queuePool *sendq.Pool
	// challenges holds the outstanding registration-recovery
	// challenges. In memory only: a Hub restart invalidates them, and a
	// client obtains a fresh one through its durable attempt record.
	challenges *registrationChallengeStore
	// deregisterEffects runs the out-of-database half of the worker's
	// self-deregistration, exactly as every other removal surface runs
	// it. Store-only tests pass an explicit empty effects object.
	deregisterEffects *WorkerDeregisterEffects
	notices           *CredentialNotices
	approvals         *RegistrationApprovals
	// maxWorkersPerUser bounds how many ACTIVE worker rows one account may hold,
	// so a machine is turned away at registration -- where the operator can be
	// told which key to raise -- rather than at its first connection. Zero is
	// unlimited.
	//
	// It does NOT bound queuePool membership, and must not be read as if it did:
	// the pool member is created per worker stream, behind an auth-token lookup
	// that admits a DEREGISTERING worker (that stream is how the worker is told
	// to tear itself down) while ListByUserID no longer counts it. Registering,
	// deregistering and registering again would therefore add members without
	// ever exceeding this. The bound on live membership is its twin,
	// workermgr.Manager.SetMaxWorkersPerUser, which counts in the same critical
	// section that publishes the connection.
	maxWorkersPerUser atomic.Int64
}

// WorkerConnectorServiceDeps holds the connector's construction dependencies.
// LayoutEngine can be nil for store-only tests. DeregisterEffects is always explicit.
type WorkerConnectorServiceDeps struct {
	HubAuthorityID    string
	Hasher            auth.SecretHasher
	Store             store.Store
	WorkerManager     *workermgr.Manager
	ChannelManager    *channelmgr.Manager
	PendingRequests   *workermgr.PendingRequests
	Notifier          *notifier.Notifier
	LayoutEngine      *layout.Engine
	Broadcaster       syncbus.SyncBroadcaster
	QueuePool         *sendq.Pool
	Clock             quartz.Clock
	DeregisterEffects *WorkerDeregisterEffects
	// Notices emails the owner of a new Worker.
	Notices *CredentialNotices
	// Approvals holds the machines that wait for a person to approve them.
	Approvals *RegistrationApprovals
	// Nudger is nil in the product. The connector then uses the streams of WorkerManager.
	Nudger workspaceReconcileNudger
}

// NewWorkerConnectorService constructs the connector with its required effects.
func NewWorkerConnectorService(d WorkerConnectorServiceDeps) *WorkerConnectorService {
	if d.QueuePool == nil {
		panic("service: NewWorkerConnectorService requires a queue pool")
	}
	if d.Clock == nil {
		panic("service: NewWorkerConnectorService requires a clock")
	}
	if d.DeregisterEffects == nil {
		panic("service: NewWorkerConnectorService requires deregistration effects")
	}
	// Without the notices, a Hub would add Workers and tell nobody.
	if d.Notices == nil {
		panic("service: NewWorkerConnectorService requires the credential notices")
	}
	if d.Approvals == nil {
		panic("service: NewWorkerConnectorService requires the registration approvals")
	}
	if d.Store != nil && d.Hasher.IsZero() {
		panic("service: NewWorkerConnectorService requires a secret hasher when a store is configured")
	}
	if d.Nudger == nil {
		d.Nudger = NewReconcileNudger(d.WorkerManager, nil)
	}
	workspaces := NewWorkspaceService(d.Store, d.Nudger).WithBroadcaster(d.Broadcaster)
	workspaces.clock = func() time.Time { return d.Clock.Now() }
	return &WorkerConnectorService{
		accountNudger:  d.Nudger,
		workspaces:     workspaces,
		hubAuthorityID: d.HubAuthorityID,
		hasher:         d.Hasher,
		store:          d.Store, workerMgr: d.WorkerManager, channelMgr: d.ChannelManager,
		pending: d.PendingRequests, notifier: d.Notifier, layoutEngine: d.LayoutEngine, broadcaster: d.Broadcaster,
		queuePool: d.QueuePool, clock: d.Clock, challenges: newRegistrationChallengeStore(d.Clock),
		deregisterEffects: d.DeregisterEffects,
		notices:           d.Notices, approvals: d.Approvals,
	}
}

// workerHelloTimeout limits the wait for the first message.
const workerHelloTimeout = 10 * time.Second
const workerHelloTimerTag = "worker-hello"

// authenticateWorkerOwner authenticates the calling Worker via its bearer token
// and mints its registrant's owner UserID.
func (s *WorkerConnectorService) authenticateWorkerOwner(ctx context.Context) (*store.Worker, userid.UserID, error) {
	worker, err := auth.AuthenticateWorkerBearer(ctx, s.store, s.hasher, serverCallInfo(ctx).RequestHeader().Get("Authorization"))
	if err != nil {
		if auth.IsWorkerCredentialError(err) {
			return nil, userid.UserID{}, wrappedConnectError(connect.CodeUnauthenticated, err)
		}
		return nil, userid.UserID{}, wrappedConnectError(connect.CodeInternal, err)
	}
	owner, ok := userid.New(worker.RegisteredBy)
	if !ok {
		return nil, userid.UserID{}, connect.Errorf(connect.CodeInternal, "worker %s has a blank registrant", worker.ID)
	}
	return worker, owner, nil
}

// SetMaxWorkersPerUser limits how many Workers one user may have registered at
// once; 0 (the zero value) is unlimited. Updates may run concurrently with
// registration.
//
// A live setting separate from fixed construction dependencies, matching
// AuthContextRegistry.SetMaxConnectionsPerUser: the services this package builds
// directly in tests must come out unlimited, which the zero value gives for free.
//
// Wire workermgr.Manager.SetMaxWorkersPerUser from the same config value: this
// one caps the rows, that one caps the live connections, and only the second is
// a bound on what the worker send queue pool has to honour. See the
// maxWorkersPerUser field.
func (s *WorkerConnectorService) SetMaxWorkersPerUser(n int64) {
	s.maxWorkersPerUser.Store(n)
}

type workerRegistrationLimitError struct {
	limit int64
}

func (e *workerRegistrationLimitError) Error() string {
	return fmt.Sprintf(
		"this account already has %d workers registered, which is the configured maximum "+
			"(max_workers_per_user); deregister one first", e.limit)
}

// refuseIfAtWorkerCap fails the registration when the user already holds as many
// Workers as max_workers_per_user allows.
//
// The registration-time half of the cap, kept because a machine told at
// `leapmux worker register` time that the account is full is a far better
// diagnostic than one that registers and then cannot hold a stream. The half
// that actually bounds pool membership is in workermgr.Manager.Register.
//
// Counting by asking for exactly `cap` rows rather than adding a COUNT query to
// three SQL dialects: the question is only ever "are there at least this many",
// and a page bounded by the cap answers it exactly, reading at most one row past
// it (store.FetchLimit adds a probe row to detect a next page).
//
// That page is the cost of the cap being a number rather than a counter, and it
// scales with the CONFIGURED cap rather than with the fleet: an operator who
// raises max_workers_per_user into the thousands makes every registration read
// that many rows inside the transaction that consumed the key. Unlimited (0)
// skips the query entirely.
func (s *WorkerConnectorService) refuseIfAtWorkerCap(
	ctx context.Context, tx store.Store, owner userid.UserID,
) error {
	limit := s.maxWorkersPerUser.Load()
	if limit <= 0 {
		return nil
	}
	page, err := tx.Workers().ListByUserID(ctx, store.ListWorkersByUserIDParams{
		RegisteredBy: owner,
		Limit:        limit,
	})
	if err != nil {
		cause := fmt.Errorf("count workers: %w", err)
		return wrappedConnectError(connect.CodeInternal, cause)
	}
	if int64(len(page.Rows)) < limit {
		return nil
	}
	// The typed cause is what Register's errors.As matches to log the refusal;
	// sending its text alone would drop that.
	limitErr := &workerRegistrationLimitError{limit: limit}
	return connect.NewError(connect.CodeResourceExhausted, limitErr.Error()).
		WithCause(errors.Join(limitErr, errNothingToRecover))
}

// errNothingToRecover is the cause of each refusal that proves that the Hub
// holds nothing for a registration attempt. See
// channelwire.NothingToRecoverHeader.
var errNothingToRecover = errors.New("the hub holds nothing for this registration attempt")

// nothingToRecover builds such a refusal.
func nothingToRecover(code connect.Code, message string) *connect.Error {
	return connect.NewError(code, message).WithCause(errNothingToRecover)
}

// markNothingToRecover tells the Worker that err is such a refusal. The
// handler calls it with its final error: a transaction callback can run more
// than once, and only the last answer counts.
func markNothingToRecover(ctx context.Context, err error) {
	if !errors.Is(err, errNothingToRecover) {
		return
	}
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		info.ResponseHeader().Set(channelwire.NothingToRecoverHeader, "1")
	}
}

// minRegistrationKeyLength refuses a key that somebody could guess. The Worker sends
// 48 random characters.
const minRegistrationKeyLength = 40

// registrationKeyOf returns the registration key that the caller presents as its bearer
// credential.
func registrationKeyOf(ctx context.Context) (string, error) {
	key, ok := auth.BearerToken(serverCallInfo(ctx).RequestHeader().Get("Authorization"))
	if !ok {
		return "", connect.NewError(connect.CodeUnauthenticated, "registration key required")
	}
	return key, nil
}

// RequestRegistrationApproval gives the caller a code for the registration key that it
// generated. The key admits nothing until a user approves the code.
func (s *WorkerConnectorService) RequestRegistrationApproval(ctx context.Context, _ *leapmuxv1.RequestRegistrationApprovalRequest) (*leapmuxv1.RequestRegistrationApprovalResponse, error) {
	regKey, err := registrationKeyOf(ctx)
	if err != nil {
		return nil, err
	}
	if len(regKey) < minRegistrationKeyLength {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "the registration key must have at least %d characters", minRegistrationKeyLength)
	}
	entry, err := s.approvals.request(s.hasher.Hash(regKey), registrationOrigin{ipAddress: peer.ClientIP(ctx), hubComputer: peer.IsLocalIPC(ctx)})
	if err != nil {
		return nil, connect.NewError(connect.CodeResourceExhausted, err.Error()+"; try again in a few minutes")
	}
	code := verifycode.Format(entry.userCode)
	return &leapmuxv1.RequestRegistrationApprovalResponse{
		UserCode:            code,
		ApprovalUrl:         s.approvals.url(ctx, code),
		ExpiresInSeconds:    int32(max(entry.expiresAt.Sub(s.clock.Now()), 0) / time.Second),
		PollIntervalSeconds: int32(RegistrationApprovalPollInterval / time.Second),
	}, nil
}

// PollRegistrationApproval tells the holder of a registration key what a user decided.
func (s *WorkerConnectorService) PollRegistrationApproval(ctx context.Context, _ *leapmuxv1.PollRegistrationApprovalRequest) (*leapmuxv1.PollRegistrationApprovalResponse, error) {
	regKey, err := registrationKeyOf(ctx)
	if err != nil {
		return nil, err
	}
	keyHash := s.hasher.Hash(regKey)
	machine, listed := s.approvals.withKey(keyHash)
	if listed && machine.denied {
		return &leapmuxv1.PollRegistrationApprovalResponse{
			State: leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_DENIED,
		}, nil
	}
	// The row of the key is the approval, so the answer is right also after a restart of
	// the Hub, which forgets the list.
	key, err := s.store.RegistrationKeys().GetByKeyHash(ctx, keyHash)
	if errors.Is(err, store.ErrNotFound) && listed {
		return &leapmuxv1.PollRegistrationApprovalResponse{
			State: leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_PENDING,
		}, nil
	}
	// The store compares the expiry of a key with the system clock, also when s.clock is a
	// test clock.
	if err == nil && time.Now().Before(key.ExpiresAt) {
		var approver *store.User
		if approver, err = s.store.Users().GetByID(ctx, key.CreatedBy); err == nil {
			return &leapmuxv1.PollRegistrationApprovalResponse{
				State:      leapmuxv1.RegistrationApprovalState_REGISTRATION_APPROVAL_STATE_APPROVED,
				ApprovedBy: approver.Username,
			}, nil
		}
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("read the approval of a registration: %w", err))
	}
	return nil, connect.NewError(connect.CodeNotFound, "this registration waits for no approval; its code or its approval ended, or the hub restarted")
}

// Register handles the worker → hub registration RPC.
//
// The session-cookie auth interceptor lets this RPC through (it's in the
// public allowlist) because workers don't have a hub session — they
// authenticate by presenting a registration key as a bearer credential
// in the Authorization header. The hub atomically consumes the key and
// creates the worker row in one transaction.
func (s *WorkerConnectorService) Register(
	ctx context.Context,
	req *leapmuxv1.RegisterRequest,
) (resp *leapmuxv1.RegisterResponse, err error) {
	defer func() { markNothingToRecover(ctx, err) }()
	regKey, err := registrationKeyOf(ctx)
	if err != nil {
		return nil, err
	}

	// Before the registration key is read, let alone consumed: a malformed key
	// set must not burn it. The keys are the Worker's identity, and the Hub pins
	// them to the row this call creates.
	if err := workerkeys.Validate(req.GetKeys()); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	// The durable attempt identity: 32 lowercase hexadecimal characters
	// the worker minted and saved before its first network call. It is
	// what turns a lost response into a recoverable attempt instead of a
	// consumed key with no credentials.
	attemptID := req.GetAttemptId()
	if !validateAttemptIdentity(attemptID) {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			"attempt_id must hold 32 lowercase hexadecimal characters")
	}
	keyDigest := registrationKeyDigest(regKey)

	// A repeated Register with the same attempt is the committed attempt
	// it already served, not a new worker. The digest and the pinned
	// public keys must both agree; a disagreement on either is a
	// different key or a different worker trying this attempt, and
	// neither recovers anything.
	if err := registeredAttemptRefusal(ctx, s.store.Workers(), req, keyDigest); err != nil {
		return nil, err
	}

	workerID := id.Generate()
	authToken := id.Generate()

	// Resolve the owner before opening the transaction. In MySQL, an ordinary
	// read inside the transaction could establish its snapshot before the owner
	// lock, hiding a registration that commits while this request waits.
	key, err := s.store.RegistrationKeys().GetByKeyHash(ctx, s.hasher.Hash(regKey))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			if replayErr := registeredAttemptRefusal(ctx, s.store.Workers(), req, keyDigest); replayErr != nil {
				return nil, replayErr
			}
			return nil, nothingToRecover(connect.CodeUnauthenticated, "registration key invalid or already consumed")
		}
		return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("read registration key: %w", err))
	}
	registeredBy := key.CreatedBy
	registrantUID, mintOK := userid.New(registeredBy)
	if !mintOK {
		return nil, connect.NewError(connect.CodeInternal, "registration key has a blank creator")
	}
	var rev uint64
	var owner *store.User
	err = s.store.RunInTransaction(ctx, func(tx store.Store) error {
		// Acquire user_sync_heads before users (RunInUserAuthTransaction) to
		// preserve strict global lock ordering across Hub services.
		nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, registrantUID)
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("bump user sync rev: %w", err))
		}
		return tx.RunInUserAuthTransaction(ctx, registrantUID, func(tx store.Store) error {
			// The owner lock precedes this read. An overlapping request can have
			// committed after the initial lookup but before this transaction.
			if err := registeredAttemptRefusal(ctx, tx.Workers(), req, keyDigest); err != nil {
				return err
			}
			// Atomic consume: returns the row only if expires_at > now and
			// flips it into the soft-deleted state. Any concurrent caller
			// loses the race and sees ErrNotFound.
			row, err := tx.RegistrationKeys().Consume(ctx, key.ID)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return nothingToRecover(connect.CodeUnauthenticated, "registration key invalid or already consumed")
				}
				return wrappedConnectError(connect.CodeInternal, fmt.Errorf("consume registration key: %w", err))
			}

			if !registrantUID.Matches(row.CreatedBy) {
				return nothingToRecover(connect.CodeUnauthenticated, "registration key creator changed")
			}
			// The live owner's lock serializes this count and insert against other
			// registrations and account deletion. Different keys otherwise lock
			// different rows and can both observe a count below the maximum.
			if err := s.refuseIfAtWorkerCap(ctx, tx, registrantUID); err != nil {
				return err
			}
			if err := tx.Workers().Create(ctx, store.CreateWorkerParams{
				ID:                    workerID,
				AuthTokenHash:         s.hasher.Hash(authToken),
				RegisteredBy:          registrantUID,
				PublicKeys:            store.WorkerPublicKeysFromProto(req.GetKeys()),
				RegistrationAttemptID: attemptID,
				RegistrationKeyHash:   keyDigest,
			}); err != nil {
				return wrappedConnectError(connect.CodeInternal, fmt.Errorf("create worker: %w", err))
			}
			// Read the recipient of the notice before the commit. After it, the
			// client can end the request, and a failed read would suppress the
			// notice about a Worker that exists.
			owner, err = tx.Users().GetByID(ctx, registeredBy)
			if err != nil {
				return wrappedConnectError(connect.CodeInternal, fmt.Errorf("read the owner of the worker: %w", err))
			}
			rev = nextRev
			return nil
		})
	})
	if store.CommitOutcomeUnknown(err) && s.registrationCommitted(ctx, registrantUID, workerID) {
		err = nil
	}
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nothingToRecover(connect.CodeUnauthenticated, "registration key creator no longer exists")
		}
		// A transaction callback can run more than once. Publish only its final refusal.
		if limitError, ok := errors.AsType[*workerRegistrationLimitError](err); ok {
			slog.Warn("refusing worker registration: user is at its worker cap",
				"user_id", registeredBy, "limit", limitError.limit)
		}
		return nil, err
	}

	slog.Info("worker registered",
		"worker_id", workerID,
		"registered_by", registeredBy,
	)
	// After the commit, never inside the transaction: a subscriber that
	// reads the worker list at once must see the new worker.
	s.announceWorkersChanged(registeredBy, rev)
	s.NudgeAccountStores(ctx, registrantUID)
	// A Worker outlives the session that added it, so the owner must learn about one
	// that they did not add.
	s.notices.NotifyWorkerRegistered(ctx, owner, workerID, peer.ClientIP(ctx))

	// registered_by is deliberately NOT returned here. The worker learns its owner
	// from WorkerIdentity on every connection instead: handing it over once at
	// registration made the worker's local copy a second source of truth, and a state
	// file that predated the field, or was hand-edited or truncated, left the worker
	// running with no owner and every machine-scoped family dead for its own user.
	return &leapmuxv1.RegisterResponse{
		WorkerId: workerID, AuthToken: authToken, HubAuthorityId: s.hubAuthorityID,
	}, nil
}

// registrationCommitTimeout limits the read of registrationCommitted.
const registrationCommitTimeout = 10 * time.Second

// registrationCommitTimerTag identifies the timer of registrationCommitTimeout in a test.
const registrationCommitTimerTag = "worker-registration-commit"

// registrationCommitted reports whether the Worker exists although the store could not
// confirm the commit of its registration. A client that ends its request during the commit
// causes this on PostgreSQL. It must not suppress the notice about its Worker that way.
//
// The transaction takes the lock of the owner, which the registration also held. So the
// read waits until the database ended the registration, and its answer is final.
func (s *WorkerConnectorService) registrationCommitted(ctx context.Context, owner userid.UserID, workerID string) bool {
	ctx, release := s.workerStoreContext(context.WithoutCancel(ctx), registrationCommitTimeout, registrationCommitTimerTag)
	defer release()
	err := s.store.RunInUserAuthTransaction(ctx, owner, func(tx store.Store) error {
		_, err := tx.Workers().GetByID(ctx, workerID)
		return err
	})
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Warn("could not read whether a worker registration was committed", "worker_id", workerID, "error", err)
	}
	return err == nil
}

func registeredAttemptRefusal(ctx context.Context, workers store.WorkerStore, req *leapmuxv1.RegisterRequest, keyDigest []byte) error {
	existing, err := workers.GetByRegistrationAttemptID(ctx, req.GetAttemptId())
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return wrappedConnectError(connect.CodeInternal, fmt.Errorf("read the registration attempt: %w", err))
	}
	if subtle.ConstantTimeCompare(existing.RegistrationKeyHash, keyDigest) == 1 &&
		workerkeys.Equal(req.GetKeys(), existing.PublicKeys.Proto()) {
		return connect.NewError(connect.CodeAlreadyExists,
			"this registration attempt already created a worker; recover its credentials")
	}
	return connect.NewError(connect.CodeUnauthenticated, "registration attempt unknown or already consumed")
}

// workerIdentityReadTimeout caps each username read, because each one runs
// under the owner's delivery lock: the stream's greeting read, and the read of
// RedeliverWorkerIdentity, which runs inside a user-info observer and has no
// request context of its own. A stalled read would otherwise hold every delivery
// for the owners on that stripe, and the user-info observers and the revocation
// watcher that run them. With the cap it holds the stripe for at most this long.
const workerIdentityReadTimeout = 5 * time.Second

// workerIdentityReadTimerTag tags the timer of workerIdentityReadTimeout, so a
// test can move it.
const workerIdentityReadTimerTag = "worker-identity-read"

// identityReadContext returns the context of one username read under the
// owner's delivery lock. It ends when parent ends, or workerIdentityReadTimeout
// after this call on s.clock. Call the returned function when the read is
// done; it stops the timer and releases the context.
func (s *WorkerConnectorService) identityReadContext(parent context.Context) (context.Context, func()) {
	return s.workerStoreContext(parent, workerIdentityReadTimeout, workerIdentityReadTimerTag)
}

// workerStoreContext limits a store operation with the connector's clock.
// The returned function stops its timer and releases the context.
func (s *WorkerConnectorService) workerStoreContext(parent context.Context, timeout time.Duration, timerTag string) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	timer := s.clock.AfterFunc(timeout, func() {
		cancel(context.DeadlineExceeded)
	}, timerTag)
	return ctx, func() {
		timer.Stop(timerTag)
		cancel(context.Canceled)
	}
}

// keyedMutexes keeps synchronization memory fixed as identities grow.
// Different keys on one stripe wait for each other; the zero value is usable.
type keyedMutexes struct{ stripes [64]sync.Mutex }

func (l *keyedMutexes) lock(key string) (unlock func()) {
	mu := l.forKey(key)
	mu.Lock()
	return mu.Unlock
}
func (l *keyedMutexes) forKey(key string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return &l.stripes[h.Sum32()%uint32(len(l.stripes))]
}

// RotateWorkerAuthToken orders a conditional token replacement against stream
// publication and ends the replaced credential's established stream.
func (s *WorkerConnectorService) RotateWorkerAuthToken(ctx context.Context, p store.RotateWorkerAuthTokenParams) (int64, error) {
	unlock := s.credentialPublications.lock(p.ID)
	defer unlock()
	rows, err := s.store.Workers().RotateAuthToken(ctx, p)
	if err != nil || rows == 0 {
		return rows, err
	}
	// Store-only compositions have no connection registry to invalidate.
	if s.workerMgr != nil {
		if conn := s.workerMgr.ConnForTrustedPath(p.ID); conn != nil {
			conn.Fence()
		}
	}
	return rows, nil
}

// A stalled database read must not hold a credential stripe indefinitely.
const workerCredentialReadTimeout = 5 * time.Second
const workerCredentialReadTimerTag = "worker-credential-read"

var errWorkerCredentialReplaced = errors.New("the worker credential was replaced before stream publication")

// workerIdentityFrame is the WorkerIdentity message for a worker that owner
// registered. ownerUsername is empty when the username is unknown.
func (s *WorkerConnectorService) workerIdentityFrame(owner, ownerUsername string, workerConnID uint64) *leapmuxv1.ConnectResponse {
	return &leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_WorkerIdentity{
			WorkerIdentity: &leapmuxv1.WorkerIdentity{
				RegisteredBy:         owner,
				RegisteredByUsername: ownerUsername,
				HubAuthorityId:       s.hubAuthorityID,
				WorkerConnId:         workerConnID,
			},
		},
	}
}

// ownerUsername reads the username of the account that registered a worker,
// and reports whether the read succeeded.
//
// The username is display only, so a failed read never refuses or drops a
// connection: the caller sends no username, or keeps the one it sent. A
// missing account is not logged, because a DEREGISTERING worker can outlive
// its deleted owner; any other failure is.
func (s *WorkerConnectorService) ownerUsername(ctx context.Context, owner string) (string, bool) {
	user, err := s.store.Users().GetByID(ctx, owner)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			// The cause separates the read cap from a disconnect. ctx.Err() reads
			// context.Canceled for both, because identityReadContext cancels ctx.
			slog.Warn("read the worker owner's username", "owner", owner, "error", err, "cause", context.Cause(ctx))
		}
		return "", false
	}
	return user.Username, true
}

// RedeliverWorkerIdentity sends the WorkerIdentity frame again to every worker
// that owner registered and that is connected to this Hub, so each follows a
// rename of its owner. It is a user-info observer (auth.WithUserInfoObserver):
// UserInfoInvalidated runs for a change in this process and, through the
// revocation watcher, for one in another Hub process, so every Hub updates the
// workers it holds.
//
// A user-info event also fires for changes that keep the username, such as an
// administrator flag. The frame is then identical to the last one, and the
// worker stores the same value again.
//
// It can wait behind a stream's greeting read for the owner, or for another
// owner on the stripe, for at most workerIdentityReadTimeout per read.
func (s *WorkerConnectorService) RedeliverWorkerIdentity(owner string) {
	unlock := s.identityDeliveries.lock(owner)
	defer unlock()
	conns := s.workerMgr.OwnerConnsForTrustedPath(owner)
	if len(conns) == 0 {
		return
	}
	ctx, release := s.identityReadContext(context.Background())
	defer release()
	username, ok := s.ownerUsername(ctx, owner)
	if !ok {
		// Keep the username each worker holds: a failed read is no news.
		return
	}
	for _, conn := range conns {
		if err := conn.SendControl(s.workerIdentityFrame(owner, username, conn.ConnID())); err != nil {
			slog.Debug("re-deliver the worker identity", "owner", owner, "error", err)
		}
	}
}

// registerGreetedConn reads the username of the worker's owner, builds the
// connection that greets the worker with it, and registers the connection. It
// returns the connection and its pump, and what workermgr.Manager.Register
// answers.
//
// The credential lock orders the current-digest check and publication against
// token replacement. It is always acquired before the owner delivery lock.
// The owner lock keeps its name read and identity publication in the same order
// as RedeliverWorkerIdentity. The section ends when Register returns, on both
// outcomes, and the deferred unlock also covers a panic in the read or in
// Register. A failed owner-name read greets with no username; see ownerUsername.
// The worker
// then holds none until the next account change or reconnect.
//
// The greeting goes through Register rather than a send here, because Register
// enqueues it before it publishes the conn. With a single handler drain it is
// mechanically the first frame written, which the worker needs: the worker's
// owner gate guards every machine-scoped family on the owner, and a session can
// exist the moment the conn is reachable.
//
// worker.RegisteredBy is already in hand from the stream handler's
// AuthenticateWorkerBearer call, so neither the greeting's owner nor the owner
// handed to NewConn costs a query.
func (s *WorkerConnectorService) registerGreetedConn(
	connCtx context.Context,
	cancelConn context.CancelFunc,
	worker *store.Worker,
	hello *leapmuxv1.WorkerHello,
	send func(context.Context, *leapmuxv1.ConnectResponse) error,
) (conn *workermgr.Conn, pump *workermgr.SendPump, replaced *workermgr.Conn, err error) {
	credentialUnlock := s.credentialPublications.lock(worker.ID)
	defer credentialUnlock()
	credentialReadCtx, releaseCredentialRead := s.workerStoreContext(connCtx, workerCredentialReadTimeout, workerCredentialReadTimerTag)
	current, err := s.store.Workers().GetByIDIncludeDeleted(credentialReadCtx, worker.ID)
	releaseCredentialRead()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read worker before stream publication: %w", err)
	}
	if subtle.ConstantTimeCompare(current.AuthTokenHash, worker.AuthTokenHash) != 1 {
		return nil, nil, nil, errWorkerCredentialReplaced
	}
	owner := worker.RegisteredBy
	unlock := s.identityDeliveries.lock(owner)
	defer unlock()
	readCtx, release := s.identityReadContext(connCtx)
	defer release()
	username, _ := s.ownerUsername(readCtx, owner)
	// The shed handler reads conn, which this statement assigns. A shed can only
	// follow a Send to the conn, and a sender reaches the conn only after
	// Register publishes it, so the handler never reads it unassigned.
	conn, pump = workermgr.NewConn(connCtx, cancelConn, workermgr.ConnConfig{
		WorkerID:      worker.ID,
		Owner:         owner,
		Pool:          s.queuePool,
		Write:         send,
		OnChannelShed: func(channelID string) { s.closeShedChannel(conn, worker.ID, channelID) },
		Hello:         hello,
	})
	// Populate Greeting after NewConn assigns ConnID and before Register
	// publishes conn, so WorkerIdentity.worker_conn_id always matches this
	// exact active control connection.
	conn.Greeting = s.workerIdentityFrame(owner, username, conn.ConnID())
	replaced, err = s.workerMgr.Register(conn)
	return conn, pump, replaced, err
}

// announceWorkersChanged tells ownerID's live /ws/userevents subscribers whose
// credential holds worker:read that the owner's worker list or online state
// changed: a worker registered, came online, replaced its socket, or went
// offline.
func (s *WorkerConnectorService) announceWorkersChanged(ownerID string, rev uint64) {
	if s.broadcaster != nil {
		if ownerUID, ok := userid.New(ownerID); ok {
			s.broadcaster.Publish(ownerUID, syncbus.Notification{
				Rev:     rev,
				Domains: syncbus.DomainWorkers,
			})
		}
	}
}

func (s *WorkerConnectorService) serveWorkerStream(reqCtx context.Context, worker *store.Worker, stream workerStream) error {
	// A live row proceeds, whatever its state: a DEREGISTERING worker must still
	// be able to hold this stream, because that is how it receives the deregister
	// instruction and wipes its local state. Refusing it here would leave the
	// machine running with nobody able to tell it to stop.

	// The connection's context exists before its hello so cancellation ends
	// delivery from its receive pump. Replacement cancels this derived
	// context to terminate the superseded handler without affecting the request
	// context of the newly connected worker.
	connCtx, cancelConnCause := context.WithCancelCause(reqCtx)
	cancelConn := func() { cancelConnCause(nil) }
	defer cancelConn()
	ctx := connCtx
	received := startWorkerReceivePump(connCtx, stream)

	// The hello comes before registration. Until a connection's hello is read
	// and validated, the registry keeps the connection it already holds, so
	// GetWorkerHandshakeParams can never pair this connection's mode with the
	// previous one's keys. Nothing is persisted, so no write can fail or
	// interleave with a concurrent connection.
	hello, err := s.receiveHello(connCtx, received)
	if err != nil {
		// Logged, because the worker retries every refusal of this phase, and
		// nothing else on the Hub would record why it keeps reconnecting.
		slog.Warn("worker stream ended before a valid hello", "worker_id", worker.ID, "reason", err)
		return err
	}
	if hello == nil {
		slog.Info("worker closed the stream before its hello", "worker_id", worker.ID)
		return nil
	}

	// The pin. A stolen auth token must not attach other keys to this worker:
	// without this check it could replace the live connection and every client
	// without a pin would trust the attacker's keys. Refusing here, before
	// workermgr.NewConn, is what keeps the refused connection from replacing the
	// live one.
	pinned := worker.PublicKeys.Proto()
	if !workerkeys.Equal(hello.GetKeys(), pinned) {
		slog.Warn("refusing a worker whose hello keys differ from the keys it registered with",
			"worker_id", worker.ID,
			"registered_fingerprint", workerkeys.Fingerprint(pinned),
			"presented_fingerprint", workerkeys.Fingerprint(hello.GetKeys()))
		return refuseWorkerStream(websocket.StatusPolicyViolation, channelwire.WorkerCloseReasonKeysDiffer, errors.New("the worker's public keys differ from the keys it registered with"))
	}

	inventory, err := s.beginWorkerInventory(connCtx, worker.ID, worker.RegisteredBy)
	if err != nil {
		return refuseWorkerStream(websocket.StatusInternalError, channelwire.WorkerCloseReasonHubInternalError, fmt.Errorf("begin worker inventory: %w", err))
	}

	conn, pump, replaced, err := s.registerGreetedConn(connCtx, cancelConn, worker, hello, stream.Send)
	if err != nil {
		switch {
		case errors.Is(err, errWorkerCredentialReplaced):
			return refuseWorkerStream(websocket.StatusPolicyViolation, channelwire.WorkerCloseReasonCredentialReplaced, err)
		case errors.Is(err, workermgr.ErrRegistryFenced):
			// This request passed WebSocket admission before shutdown fenced
			// the registry. The Worker retries a service-restart close.
			return refuseWorkerStream(websocket.StatusServiceRestart, channelwire.WorkerCloseReasonHubShuttingDown, err)
		case errors.Is(err, workermgr.ErrTooManyWorkers):
			// The credential is valid, and a live connection that ends
			// releases the slot for another Worker.
			return refuseWorkerStream(websocket.StatusTryAgainLater, channelwire.WorkerCloseReasonTooManyWorkers, err)
		default:
			return refuseWorkerStream(websocket.StatusInternalError, channelwire.WorkerCloseReasonHubInternalError, fmt.Errorf("greet worker: %w", err))
		}
	}
	// Teardown order is deliberate and lives in ONE defer so it cannot drift
	// via LIFO comment mistakes:
	//  1. Unregister removes the conn from the registry (no new Hub sends).
	//  2. Drain writes every remaining frame while this handler still owns
	//     the stream (write-after-finish proof).
	//  3. Fence closes the queue and cancels Done.
	//  4. closeWorkerConnChannels closes channels bound to this conn (even when
	//     superseded); the offline announcement runs only if we were still the
	//     registered conn, so a superseded conn leaves the worker online under
	//     its replacement.
	// It is deferred right after Register succeeds, so a panic anywhere below
	// still removes the conn: a conn left registered reads the worker online
	// through a queue that nobody drains.
	defer func() {
		removed := s.workerMgr.Unregister(worker.ID, conn)
		_ = pump.Drain()
		conn.Fence()
		s.closeWorkerConnChannels(worker.ID, conn.ConnID())
		if removed {
			s.announceWorkersChanged(worker.RegisteredBy, 0)
		}
	}()
	if replaced != nil {
		// A new worker process replaced an older connection. Close only the
		// channels bound to the superseded connection so channels already
		// opening on this replacement connection are neither blocked nor torn down.
		s.closeWorkerConnChannels(worker.ID, replaced.ConnID())
	}
	// Always announce on both initial connect and socket replacement so
	// connected clients receive a fresh WorkersDelta wake when a replacement
	// socket supersedes a dead or stale connection.
	s.announceWorkersChanged(worker.RegisteredBy, 0)
	recordSeen, stopSeen := s.startWorkerSeenRecorder(connCtx, worker.ID)
	defer stopSeen()
	stream.startLiveness(connCtx, func() { cancelConnCause(errWorkerStoppedAnsweringPings) }, recordSeen)

	// Read the worker again, now that Register made the connection reachable,
	// and decide on the DEREGISTER delivery from this read, never from the
	// authentication read above. A deregistration, or a deletion with the
	// worker's user, can commit between that read and Register. Its
	// SendDeregister then finds no connection and tells nobody.
	//   - A change that commits before this read shows here, and the stream handler tells
	//     the worker.
	//   - A change that commits after this read runs its SendDeregister after
	//     Register, so SendDeregister finds the connection and tells the
	//     worker.
	// A change that commits before this read can also run its SendDeregister
	// after Register. The worker then receives DEREGISTER twice, which is
	// harmless: it shuts down once.
	current, err := s.store.Workers().GetByIDIncludeDeleted(ctx, worker.ID)
	if err != nil {
		return refuseWorkerStream(websocket.StatusInternalError, channelwire.WorkerCloseReasonHubInternalError, fmt.Errorf("read worker after register: %w", err))
	}

	recordSeen()

	slog.Info("worker connected", "worker_id", worker.ID, "status", current.Status)
	// exitReason names WHY the handler is returning, set on every exit path
	// below so "worker disconnected" says what ended the stream rather than
	// only that it ended. It exists because the quiet exits are the ones an
	// operator cannot otherwise diagnose: the worker's own close, a fenced or
	// replaced connection, and a transport-level failure all return nil from
	// here, and before this the log could not tell them apart.
	var exitReason string
	defer func() {
		if exitReason == "" {
			exitReason = "handler returned without classifying its exit"
		}
		slog.Info("worker disconnected", "worker_id", worker.ID, "reason", exitReason)
	}()

	// A worker deleted between bearer authentication and stream registration
	// is told to stop on connect. The delivery runs beside the main loop rather
	// than before it, because the DEREGISTER instruction reaches the wire
	// through the loop's drain and its acknowledgement through the loop's
	// receive (pending.Complete only runs from the loop). notifyDone ends the
	// connection once delivery returns, whatever its outcome. An ACTIVE worker
	// starts no delivery goroutine.
	var notifyDone chan struct{} // nil for a normal worker: a nil select case blocks forever
	if s.notifier != nil && current.Status != leapmuxv1.WorkerStatus_WORKER_STATUS_ACTIVE {
		notifyDone = make(chan struct{})
		defer func() {
			cancelConn()
			<-notifyDone
		}()
		go func() {
			defer close(notifyDone)
			s.notifier.DeliverOnConnect(ctx, current.ID, conn)
		}()
	}

	// recvErr holds the receive error that ended the stream, written by
	// handle (handler goroutine only) and read by the exit paths below.
	var recvErr error
	handle := func(result workerReceiveResult) error {
		if result.err != nil {
			recvErr = result.err
			if _, ok := errors.AsType[*workerStreamRefusal](result.err); ok {
				return result.err
			}
			return errWorkerStreamClosed
		}
		if err := s.processWorkerMessage(ctx, conn, worker.ID, result.msg, inventory); err != nil {
			if _, ok := errors.AsType[*workerStreamRefusal](err); ok {
				return err
			}
			return refuseWorkerStream(websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage, err)
		}
		return nil
	}

	// The receive path classifies every exit. A protocol refusal
	// reaches the worker as a close frame; a transport end is a quiet exit.
	onHandleErr := func(err error) error {
		if errors.Is(err, errWorkerStreamClosed) {
			exitReason = streamEndReason(recvErr)
			return nil
		}
		exitReason = fmt.Sprintf("invalid worker message: %v", err)
		return err
	}

	for {
		select {
		case result := <-received:
			if err := handle(result); err != nil {
				return onHandleErr(err)
			}

		case <-pump.Ready():
			// A limited drain turn yields to receives and context cancellation.
			// Remaining frames re-signal Ready. Teardown uses
			// the full Drain in the defer above.
			if err := pump.DrainTurn(); err != nil {
				if ctx.Err() != nil {
					exitReason = connectionEndReason(reqCtx, connCtx)
				} else {
					exitReason = "outbound queue gave up (see preceding writer warning)"
				}
				return nil // give-up already fenced + cancelled
			}

		case <-notifyDone:
			exitReason = "DEREGISTER delivery finished"
			return nil

		case <-ctx.Done():
			exitReason = connectionEndReason(reqCtx, connCtx)
			return nil
		}
	}
}

// workerReceiveResult is one outcome of a Receive on a worker stream.
type workerReceiveResult struct {
	msg *leapmuxv1.ConnectRequest
	err error
}

// workerMessageSource is the one method of a worker stream that the receive
// pump calls.
type workerMessageSource interface {
	Receive() (*leapmuxv1.ConnectRequest, error)
}

// startWorkerReceivePump starts the one goroutine that reads a worker stream,
// and returns the channel that carries each outcome in order. The hello wait and
// the main loop read the same channel, so a stream has one reader by
// construction. The pump stops after it delivers a receive error.
//
// Receive cannot be interrupted, so the handler waits on this channel instead,
// beside its deadlines. The pump reads one message ahead of the handler, and the
// channel holds one more, so a message that arrives during the pin check waits
// here. A refused connection drops it.
//
// Pass the connection's context so a fenced handler stops accepting outcomes.
// The socket reads use the request context: cancelling a WebSocket read closes
// the socket, which would prevent the handler from sending its refusal frame.
// The handler's close handshake releases a Receive that is still waiting.
func startWorkerReceivePump(ctx context.Context, stream workerMessageSource) <-chan workerReceiveResult {
	received := make(chan workerReceiveResult, 1)
	go func() {
		for {
			msg, err := stream.Receive()
			select {
			case received <- workerReceiveResult{msg, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return received
}

// receiveHello takes the first message of a worker stream from its receive pump
// and returns its validated WorkerHello. It returns (nil, nil) when the worker
// closed the stream before sending anything. It waits at most workerHelloTimeout.
func (s *WorkerConnectorService) receiveHello(
	ctx context.Context,
	received <-chan workerReceiveResult,
) (*leapmuxv1.WorkerHello, error) {
	timer := s.clock.NewTimer(workerHelloTimeout, workerHelloTimerTag)
	defer timer.Stop(workerHelloTimerTag)
	select {
	case result := <-received:
		if workerClosedStream(result.err) {
			return nil, nil
		}
		if result.err != nil {
			return nil, result.err
		}
		hello, err := validateWorkerHello(result.msg)
		if err != nil {
			return nil, refuseWorkerStream(websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage, err)
		}
		return hello, nil
	case <-timer.C:
		return nil, refuseWorkerStream(websocket.StatusProtocolError, channelwire.WorkerCloseReasonHelloTimeout, fmt.Errorf("the worker sent no hello within %s", workerHelloTimeout))
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// validateWorkerHello checks that a worker stream's first message is a
// WorkerHello a client can open a channel with.
//
// The key set must be COMPLETE whatever the mode. The three keys are the
// Worker's identity, not this session's cipher choice, so a partial set can
// never equal the set the Worker registered with and is refused here rather
// than at the pin comparison. UNSPECIFIED and any unknown mode are refused: the
// mode stays on the connection because it selects the handshake.
func validateWorkerHello(msg *leapmuxv1.ConnectRequest) (*leapmuxv1.WorkerHello, error) {
	hello := msg.GetHello()
	if hello == nil {
		return nil, errors.New("the first message on a worker stream must be a hello")
	}
	if err := workerkeys.Validate(hello.GetKeys()); err != nil {
		return nil, err
	}
	if _, err := noiseutil.ProtocolNameForMode(hello.GetEncryptionMode()); err != nil {
		return nil, fmt.Errorf("invalid Worker hello: %w", err)
	}
	return hello, nil
}

// streamEndReason states why the worker stopped producing messages.
// A nil error means the handler ended through another select case.
func streamEndReason(err error) string {
	if err == nil || workerClosedStream(err) {
		return "worker closed the stream"
	}
	return fmt.Sprintf("worker stream failed: %v", err)
}

// errWorkerStreamClosed is the sentinel `handle` returns on receive
// error — distinguishes a clean worker disconnect (return nil) from a
// process-level abort.
var errWorkerStreamClosed = errors.New("worker stream closed")

// processWorkerMessage handles a single message from the worker stream.
// Returns a non-nil error to terminate the connection (e.g. invalid config).
//
// inventory contains the owner-scoped admission snapshot for this connection.
func (s *WorkerConnectorService) processWorkerMessage(
	ctx context.Context,
	conn *workermgr.Conn,
	workerID string,
	msg *leapmuxv1.ConnectRequest,
	inventory *workerInventory,
) error {
	// A hello opens the stream and is read before the main loop starts, so one
	// here is a second hello -- a protocol error.
	if msg.GetHello() != nil {
		return errors.New("worker sent a second hello on one worker stream")
	}

	// Handle workspace tab sync from worker. The response is sent
	// back on the same bidi stream with the matching request_id so
	// the worker can correlate it with its outbound message.
	if tabSync := msg.GetWorkerTabInventory(); tabSync != nil {
		return s.handleWorkspaceTabsSync(ctx, conn, msg.GetRequestId(), tabSync, inventory)
	}

	// Try to complete pending request-response pairs (file operations).
	if s.pending != nil && msg.GetRequestId() != "" {
		if s.pending.Complete(msg.GetRequestId(), msg) {
			return nil
		}
	}

	// Route control channel messages from worker to frontend. Media channels
	// travel exclusively over /ws/worker-media.
	if chMsg := msg.GetChannelMessageResp(); chMsg != nil {
		if s.channelMgr != nil {
			if channelwire.IsCloseNotification(chMsg) {
				// The Worker already retired its control session. Channel
				// removal sends the sentinel to the bound frontend.
				s.channelMgr.CloseByIDIf(chMsg.GetChannelId(), func(info channelmgr.ChannelInfo) bool {
					return info.WorkerID == workerID && info.ChannelClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL
				})
				return nil
			}
			matched, connID, err := s.channelMgr.RelayWorkerMessage(chMsg, workerID)
			if !matched {
				logUnmatchedWorkerFrame(s.channelMgr, endpointWorker, workerID, chMsg.GetChannelId())
				return nil
			}
			if err != nil {
				slog.Warn("channel relay: terminal worker-to-frontend failure",
					"worker_id", workerID,
					"channel_id", chMsg.GetChannelId(),
					"error", err,
				)
				s.closeWorkerChannel(conn, workerID, connID, chMsg.GetChannelId())
				return nil
			}

			slog.Debug("relaying channel message from worker",
				"worker_id", workerID,
				"channel_id", chMsg.GetChannelId(),
			)
		}
		return nil
	}

	slog.Debug("unhandled worker message",
		"worker_id", workerID,
		"request_id", msg.GetRequestId(),
	)
	return nil
}

// closeShedChannel closes, end to end, a channel that the Worker connection's
// queue shed because it held the most queued bytes: the Hub forgets the
// channel, which sends its close sentinel to the frontend, and the Worker is
// told through the control path, whose reserve admits the close. Any binding
// of the channel matches, because the shed belongs to the Worker side.
//
// The connection runs this on a goroutine of its own, never inline; see
// workermgr.NewConn.
func (s *WorkerConnectorService) closeShedChannel(conn *workermgr.Conn, workerID, channelID string) {
	if s.channelMgr == nil {
		return
	}
	s.closeWorkerChannel(conn, workerID, "", channelID)
}

// closeWorkerChannel tears down a channel whose frontend delivery failed, or
// whose frames the Worker connection's queue shed (closeShedChannel).
//
// connID is the connection the failed relay was addressed to, and the
// predicate checks it as well as the worker. The frontend relay flips its
// writer closed a few instructions before UnbindUserAndCleanup runs, so a
// tab that reconnects inside that window can rebind this channel to a
// fresh connection before this close lands -- and matching on worker
// identity alone would tear down that new binding, which is exactly what
// UnbindUserAndCleanup's own ConnID predicate exists to avoid.
//
// An empty connID means the relay never resolved a binding, so there is
// nothing newer to protect and the worker check stands alone.
func (s *WorkerConnectorService) closeWorkerChannel(conn *workermgr.Conn, workerID, connID, channelID string) {
	closed := s.channelMgr.CloseByIDIf(channelID, func(info channelmgr.ChannelInfo) bool {
		if info.WorkerID != workerID || info.ChannelClass != leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL {
			return false
		}
		return connID == "" || info.ConnID == connID
	})
	if len(closed) == 0 {
		return
	}
	if err := conn.SendControl(newChannelCloseResponse(channelID)); err != nil {
		slog.Debug("failed to close terminal worker channel",
			"worker_id", workerID, "channel_id", channelID, "error", err)
	}
}

// workerInventory belongs to one admitted connection. An incomplete upload
// cannot delete tabs or receipts, or trigger the Worker's orphan reconciler.
type workerInventory struct {
	owner    userid.UserID
	snapshot *layout.WorkerTabInventorySnapshot
	complete bool
}

func (s *WorkerConnectorService) beginWorkerInventory(ctx context.Context, workerID, registeredBy string) (*workerInventory, error) {
	ownerUID, ok := userid.New(registeredBy)
	if !ok {
		return nil, errors.New("worker has a blank registrant")
	}
	inventory := &workerInventory{owner: ownerUID}
	if s.layoutEngine == nil {
		return inventory, nil
	}
	snapshot, err := s.layoutEngine.BeginWorkerTabInventory(ctx, ownerUID, workerID)
	if err != nil {
		return nil, err
	}
	inventory.snapshot = snapshot
	return inventory, nil
}

func (s *WorkerConnectorService) handleWorkspaceTabsSync(ctx context.Context, conn *workermgr.Conn, requestID string, report *leapmuxv1.WorkerTabInventory, inventory *workerInventory) error {
	if inventory == nil || inventory.complete {
		return errors.New("worker sent inventory outside its initial synchronization")
	}
	if len(report.GetTabs()) == 0 && len(report.GetClosingTabs()) == 0 && !report.GetComplete() {
		return errors.New("worker sent an empty incomplete inventory segment")
	}
	for _, tab := range slices.Concat(report.GetTabs(), report.GetClosingTabs()) {
		if _, known := leapmuxv1.TabType_name[int32(tab.GetTabType())]; tab == nil || tab.GetTabId() == "" || !known || tab.GetTabType() == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
			return errors.New("worker sent an invalid inventory entry")
		}
	}
	if inventory.snapshot != nil {
		inventory.snapshot.RecordHostedTabs(report.GetTabs())
		inventory.snapshot.RecordClosingTabs(report.GetClosingTabs())
	}
	if !report.GetComplete() {
		return nil
	}
	inventory.complete = true
	if inventory.snapshot != nil {
		if err := s.layoutEngine.FinishWorkerTabInventory(ctx, inventory.snapshot); err != nil {
			return refuseWorkerStream(websocket.StatusInternalError, channelwire.WorkerCloseReasonHubInternalError, fmt.Errorf("finish worker inventory: %w", err))
		}
	}
	if err := conn.SendControl(&leapmuxv1.ConnectResponse{RequestId: requestID, Payload: &leapmuxv1.ConnectResponse_WorkerTabInventoryResp{WorkerTabInventoryResp: &leapmuxv1.WorkerTabInventoryResponse{}}}); err != nil {
		return refuseWorkerStream(websocket.StatusInternalError, channelwire.WorkerCloseReasonHubInternalError, fmt.Errorf("acknowledge worker inventory: %w", err))
	}
	return nil
}

// closeWorkerConnChannels unregisters channels owned by a disconnected worker
// connection instance (or all channels for workerID when workerConnID == 0).
//
// Named for that one job rather than the general "cleanup" it used to promise:
// with the DB work gone there is nothing else here, and a hook whose name
// invites unrelated teardown is how the shutdown special case got in.
//
// There is deliberately no shutdown special case. One used to skip this
// entirely while the Hub was going down, justified by DB work that has since
// moved out of here -- what is left is in-memory channel bookkeeping and a
// best-effort close frame, the identical work every ordinary disconnect does.
// Keeping the skip meant a second teardown path that only ever ran at shutdown,
// and an INFO line announcing it, usually after the relay disconnect had
// already closed the very channels it claimed to be skipping.
func (s *WorkerConnectorService) closeWorkerConnChannels(workerID string, workerConnID uint64) {
	// Close channels associated with this worker connection instance.
	if s.channelMgr != nil {
		removed := s.channelMgr.UnregisterByWorkerConn(workerID, workerConnID)
		if len(removed) > 0 {
			slog.Info("closed channels for disconnected worker",
				"worker_id", workerID,
				"count", len(removed),
			)
		}
	}
}

type workerStream interface {
	Receive() (*leapmuxv1.ConnectRequest, error)
	Send(context.Context, *leapmuxv1.ConnectResponse) error
	startLiveness(context.Context, func(), func())
}

type workerStreamRefusal struct {
	status websocket.StatusCode
	reason string
	cause  error
}

func (e *workerStreamRefusal) Error() string {
	if e.cause == nil {
		return e.reason
	}
	return fmt.Sprintf("%s: %v", e.reason, e.cause)
}
func (e *workerStreamRefusal) Unwrap() error { return e.cause }
func refuseWorkerStream(status websocket.StatusCode, reason string, cause error) error {
	return &workerStreamRefusal{status: status, reason: reason, cause: cause}
}

var errWorkerStoppedAnsweringPings = errors.New("worker stopped answering pings")

func connectionEndReason(reqCtx, connCtx context.Context) string {
	if reqCtx.Err() != nil {
		return "request context ended (hub shutdown or transport closed)"
	}
	if errors.Is(context.Cause(connCtx), errWorkerStoppedAnsweringPings) {
		return "worker stopped answering pings"
	}
	return "connection cancelled (fenced or replaced)"
}

func workerClosedStream(err error) bool {
	if errors.Is(err, io.EOF) {
		return true
	}
	switch websocket.CloseStatus(err) {
	case websocket.StatusNormalClosure, websocket.StatusGoingAway, websocket.StatusNoStatusRcvd:
		return true
	default:
		return false
	}
}
