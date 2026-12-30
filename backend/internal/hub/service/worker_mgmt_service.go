package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/mail"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

const (
	// RegistrationKeyTTL is the lifetime granted to a freshly minted (or
	// extended) registration key.
	RegistrationKeyTTL = 5 * time.Minute
	// RegistrationKeyExtendBuffer is the window before expiry within
	// which a caller may extend a key. The hub refuses an extension while at
	// least this much time remains. This avoids renewing a key while enough
	// time remains. A caller can keep a live key valid by renewing it within
	// this window.
	RegistrationKeyExtendBuffer = 2 * time.Minute
	// maxEmailedCommandLength is the longest command, in characters, that the Hub sends
	// in an email.
	maxEmailedCommandLength = 4096
)

// WorkerManagementService implements the Hub-side service called by Frontend
// to manage worker registration keys and worker rows.
type WorkerManagementService struct {
	hasher    auth.SecretHasher
	store     store.Store
	workerMgr *workermgr.Manager
	mail      mail.Sender
	renderer  mail.Renderer
	set       *settings.Manager
	// deregisterEffects is the shared post-deregister effect set: the
	// delegation-scope eviction, the worker's stop notification, and the
	// owner's workers-changed broadcast. It OWNS all three collaborators, and
	// the admin surface holds the same instance, so both surfaces run exactly
	// the same effects, and this struct keeps no second handle on any of them.
	deregisterEffects *WorkerDeregisterEffects
	// approvals holds the machines that wait for ApproveRegistration. The
	// WorkerConnectorService holds the same instance, because the machines ask there.
	approvals *RegistrationApprovals
}

// NewWorkerManagementService creates a new WorkerManagementService.
//
// The four collaborators every handler ANSWERS from are required, and a nil
// one panics here rather than on a request. st backs every handler; mgr
// supplies the per-row online bit ListWorkers and GetWorker report; set
// restricts EmailRegistrationInstructions to a hub with SMTP configured
// (defense-in-depth -- the frontend already hides the button); sender
// delivers the mail that gate admits. None of the four has a meaningful
// absent form: a nil mgr would report every worker offline and a nil set
// would refuse every instruction email, so tolerating them would return a
// WRONG answer for a wiring bug instead of failing the startup that made it.
// That is why they differ from deregisterEffects, and the refusal is loud at
// construction so a new caller cannot forget one.
//
// deregisterEffects only carries post-deregister EFFECTS, so it is
// nil-tolerant: a test that exercises the store half alone passes nil, the
// same rule auth.CredentialLifecycleEffects holds. Production passes the
// instance it also gives AdminWorkerService, whose scope cache is the one
// LayoutService shares, so the eviction reaches the cache ExecuteLayoutCommands resolves
// through and the containment takes effect immediately rather than after the
// cache TTL. renderer is a value type; it carries the hub URL used in the
// registration email's footer.
func NewWorkerManagementService(st store.Store, hasher auth.SecretHasher, mgr *workermgr.Manager, deregisterEffects *WorkerDeregisterEffects, sender mail.Sender, renderer mail.Renderer, set *settings.Manager, approvals *RegistrationApprovals) *WorkerManagementService {
	if st == nil {
		panic("service: NewWorkerManagementService requires a store")
	}
	if mgr == nil {
		panic("service: NewWorkerManagementService requires a worker registry")
	}
	if set == nil {
		panic("service: NewWorkerManagementService requires a settings manager")
	}
	if sender == nil {
		panic("service: NewWorkerManagementService requires a mail sender (use mail.NewDisabledSender)")
	}
	if hasher.IsZero() {
		panic("service: NewWorkerManagementService requires a secret hasher")
	}
	if approvals == nil {
		panic("service: NewWorkerManagementService requires the registration approvals")
	}
	return &WorkerManagementService{
		hasher: hasher,
		store:  st, workerMgr: mgr, mail: sender, renderer: renderer, set: set,
		deregisterEffects: deregisterEffects, approvals: approvals,
	}
}

func (s *WorkerManagementService) CreateRegistrationKey(
	ctx context.Context,
	_ *leapmuxv1.CreateRegistrationKeyRequest,
) (*leapmuxv1.CreateRegistrationKeyResponse, error) {
	key := id.Generate()
	expiresAt, err := s.admitRegistrationKey(ctx, s.hasher.Hash(key))
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.CreateRegistrationKeyResponse{
		RegistrationKey: key,
		ExpiresAt:       timestamppb.New(expiresAt),
	}, nil
}

// admitRegistrationKey lets the holder of the key with the digest keyHash register one
// Worker of the caller, and returns when the key expires.
//
// It demands a recently proven factor. A Worker outlives the session that registered
// it: a password change does not remove it, and it reaches the other Workers of the
// account. So a copied session cookie alone must not be able to add one.
func (s *WorkerManagementService) admitRegistrationKey(ctx context.Context, keyHash []byte) (time.Time, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return time.Time{}, err
	}
	expiresAt := time.Now().UTC().Add(RegistrationKeyTTL)
	err = writeUnderElevation(ctx, s.store, time.Now, func(tx store.Store) error {
		if err := tx.RegistrationKeys().Create(ctx, store.CreateRegistrationKeyParams{
			ID: id.Generate(), KeyHash: keyHash, CreatedBy: user.ID, ExpiresAt: expiresAt,
		}); err != nil {
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("create registration key: %w", err))
		}
		return nil
	})
	return expiresAt, err
}

func (s *WorkerManagementService) GetRegistrationApproval(ctx context.Context, req *leapmuxv1.GetRegistrationApprovalRequest) (*leapmuxv1.GetRegistrationApprovalResponse, error) {
	if _, err := auth.MustGetUser(ctx); err != nil {
		return nil, err
	}
	machine, ok := s.approvals.withCode(req.GetUserCode())
	if !ok {
		return nil, noSuchRegistration()
	}
	if err := s.refuseApprovedRegistration(ctx, machine); err != nil {
		return nil, err
	}
	return &leapmuxv1.GetRegistrationApprovalResponse{
		IpAddress:       machine.origin.ipAddress,
		RequestedAt:     timestamppb.New(machine.requestedAt),
		FromHubComputer: machine.origin.hubComputer,
	}, nil
}

// ApproveRegistration writes the row of the key that the machine generated. That row is
// the approval, and its unique digest lets one account approve a code.
func (s *WorkerManagementService) ApproveRegistration(ctx context.Context, req *leapmuxv1.ApproveRegistrationRequest) (*leapmuxv1.ApproveRegistrationResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	err = s.approvals.decide(req.GetUserCode(), func(machine waitingMachine) error {
		_, err := s.admitRegistrationKey(ctx, machine.keyHash)
		if !errors.Is(err, store.ErrConflict) {
			return err
		}
		// The code is already approved. The same user approves it again when the answer
		// to the first approval was lost, so that repeat succeeds, also after the machine
		// used the key.
		_, err = s.store.RegistrationKeys().GetOwned(ctx, store.GetOwnedRegistrationKeyParams{KeyHash: machine.keyHash, CreatedBy: user.ID})
		if errors.Is(err, store.ErrNotFound) {
			return noSuchRegistration()
		}
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("read registration key: %w", err))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.ApproveRegistrationResponse{}, nil
}

// DenyRegistration needs no recently proven factor, because it only refuses access.
func (s *WorkerManagementService) DenyRegistration(ctx context.Context, req *leapmuxv1.DenyRegistrationRequest) (*leapmuxv1.DenyRegistrationResponse, error) {
	if _, err := auth.MustGetUser(ctx); err != nil {
		return nil, err
	}
	err := s.approvals.decide(req.GetUserCode(), func(machine waitingMachine) error {
		if err := s.refuseApprovedRegistration(ctx, machine); err != nil {
			return err
		}
		s.approvals.deny(machine.keyHash)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.DenyRegistrationResponse{}, nil
}

// refuseApprovedRegistration fails when a user already approved the machine.
func (s *WorkerManagementService) refuseApprovedRegistration(ctx context.Context, machine waitingMachine) error {
	_, err := s.store.RegistrationKeys().GetByKeyHash(ctx, machine.keyHash)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return wrappedConnectError(connect.CodeInternal, fmt.Errorf("read registration key: %w", err))
	default:
		return noSuchRegistration()
	}
}

// noSuchRegistration wraps the sentinel that ratelimit.OpWorkerApproval counts.
func noSuchRegistration() error {
	return wrappedConnectError(connect.CodeNotFound, auth.ErrNoSuchRegistrationCode)
}

func (s *WorkerManagementService) ExtendRegistrationKey(
	ctx context.Context,
	req *leapmuxv1.ExtendRegistrationKeyRequest,
) (*leapmuxv1.ExtendRegistrationKeyResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	key := req.GetRegistrationKey()
	if key == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "registration_key is required")
	}

	// The SELECT reads the row the anti-spam buffer check needs and
	// surfaces cross-user access as NotFound (matching the oracle
	// convention used elsewhere). The UPDATE enforces ownership and
	// liveness atomically.
	row, err := s.getOwnedKey(ctx, key, user.ID)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	// Anti-spam: refuse extensions while plenty of time still remains. An SSH
	// connection of the app or of the CLI extends its key only within the last two
	// minutes; this guard also stops a caller that repeats Extend in a tight loop.
	// A dead row trivially passes this check (negative remaining < buffer), and the
	// UPDATE's expires_at > now guard below rejects it.
	if row.ExpiresAt.Sub(now) >= RegistrationKeyExtendBuffer {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "extension not allowed yet")
	}

	newExpiresAt := now.Add(RegistrationKeyTTL)
	rows, err := s.store.RegistrationKeys().Extend(ctx, store.ExtendRegistrationKeyParams{
		ID:        row.ID,
		CreatedBy: user.ID,
		ExpiresAt: newExpiresAt,
	})
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("extend registration key: %w", err))
	}
	// 0 rows means the row was already dead (soft-deleted or expired)
	// when the UPDATE ran — either it was already past its TTL, or a
	// concurrent Consume consumed it between the SELECT and the UPDATE.
	// Either way, the caller must mint a fresh key.
	if rows == 0 {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "the registration key expired")
	}

	return &leapmuxv1.ExtendRegistrationKeyResponse{
		ExpiresAt: timestamppb.New(newExpiresAt),
	}, nil
}

func (s *WorkerManagementService) RevokeRegistrationKey(
	ctx context.Context,
	req *leapmuxv1.RevokeRegistrationKeyRequest,
) (*leapmuxv1.RevokeRegistrationKeyResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	key := req.GetRegistrationKey()
	if key == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "registration_key is required")
	}

	row, err := s.getOwnedKey(ctx, key, user.ID)
	if err != nil {
		return nil, err
	}
	// GetOwned refuses a missing key or another owner's key. The conditional
	// UPDATE retains ownership and liveness checks, so an expired, consumed or
	// revoked key affects zero rows and returns NotFound too. A caller that cleans
	// up revokes its key also after a registration consumed it, and ignores this
	// NotFound.
	rows, err := s.store.RegistrationKeys().SoftDelete(ctx, store.SoftDeleteRegistrationKeyParams{
		ID:        row.ID,
		CreatedBy: user.ID,
	})
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("soft delete registration key: %w", err))
	}
	if rows == 0 {
		return nil, connect.NewError(connect.CodeNotFound, "registration key not found")
	}

	return &leapmuxv1.RevokeRegistrationKeyResponse{}, nil
}

// EmailRegistrationInstructions sends a registration command to the verified address of
// the caller.
//
// The caller writes the text of an email that the Hub sends in its own name. One short
// line is enough for each command that the Frontend and the CLI build, and it leaves no
// room for a letter that looks like one of the Hub.
func (s *WorkerManagementService) EmailRegistrationInstructions(
	ctx context.Context,
	req *leapmuxv1.EmailRegistrationInstructionsRequest,
) (*leapmuxv1.EmailRegistrationInstructionsResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	command := req.GetCommand()
	if command == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "command is required")
	}
	if utf8.RuneCountInString(command) > maxEmailedCommandLength || strings.ContainsFunc(command, breaksLine) {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			fmt.Sprintf("command must be one line of at most %d characters", maxEmailedCommandLength))
	}

	// All recipient details come from the cached UserInfo, so this handler
	// makes no query. Worst-case staleness is sessionCacheTTL — see UserInfo's
	// doc comment.
	if !user.EmailVerified || user.Email == "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "verified email address required to email instructions")
	}

	// Defense in depth: reject if SMTP is not configured. The frontend
	// hides this button when GetSystemInfo reports email_enabled=false,
	// but a direct RPC client could still call this handler. An explicit
	// FailedPrecondition is clearer than the disabledSender's
	// ErrEmailDisabled, which surfaces as a generic Unavailable.
	if !settings.KeySMTP.Of(s.set.Snapshot(ctx)).Enabled() {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "hub is not configured to send email")
	}

	if err := s.mail.Send(ctx, s.renderer.RegistrationInstructions(user.Email, command)); err != nil {
		return nil, wrappedConnectError(connect.CodeUnavailable, fmt.Errorf("send mail: %w", err))
	}

	return &leapmuxv1.EmailRegistrationInstructionsResponse{}, nil
}

// breaksLine reports whether a character ends a line, or controls the device that shows
// the text. unicode.IsControl does not include the two separators of Unicode.
func breaksLine(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp)
}

// getOwnedKey thinly wraps RegistrationKeys().GetOwned with the
// service's standard error mapping. The SQL WHERE clause enforces
// ownership -- plus the store's zero-id refusal, since a blank
// created_by parameter would MATCH a blank column rather than fail to:
// "missing" and "not yours" both surface as NotFound, matching the
// convention used elsewhere (Workers().GetOwned) and avoiding an oracle
// that would let callers probe other users' keys.
func (s *WorkerManagementService) getOwnedKey(ctx context.Context, key string, userID userid.UserID) (*store.WorkerRegistrationKey, error) {
	row, err := s.store.RegistrationKeys().GetOwned(ctx, store.GetOwnedRegistrationKeyParams{KeyHash: s.hasher.Hash(key), CreatedBy: userID})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, connect.NewError(connect.CodeNotFound, "registration key not found")
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return row, nil
}

func (s *WorkerManagementService) ListWorkers(
	ctx context.Context,
	req *leapmuxv1.ListWorkersRequest,
) (*leapmuxv1.ListWorkersResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	// pageParams, not a hand-written default: it applies the same page
	// default AND the same ceiling every other paginated handler uses. The
	// hand-written form had no ceiling at all, so `page.limit = 100000`
	// returned the caller's whole worker row set in one response.
	page, err := s.store.Workers().ListByUserID(ctx, store.ListWorkersByUserIDParams{
		RegisteredBy: user.ID,
		IDPrefix:     req.GetIdPrefix(),
		PageParams:   pageParams(req.GetPage()),
	})
	if err != nil {
		return nil, storeConnectError(err, "list workers")
	}

	protoWorkers := make([]*leapmuxv1.Worker, len(page.Rows))
	for i := range page.Rows {
		protoWorkers[i] = s.workerToProto(&page.Rows[i])
	}

	return &leapmuxv1.ListWorkersResponse{
		Workers: protoWorkers,
		Page:    pageResponse(page.NextCursor),
	}, nil
}

func (s *WorkerManagementService) GetWorkerInventory(ctx context.Context, _ *leapmuxv1.GetWorkerInventoryRequest) (*leapmuxv1.GetWorkerInventoryResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	snap, err := s.store.Workers().InventorySnapshot(ctx, user.ID)
	if err != nil {
		return nil, storeConnectError(err, "read Worker inventory")
	}
	return &leapmuxv1.GetWorkerInventoryResponse{
		OwnerUserId: user.ID.String(),
		Revision:    snap.Revision,
		WorkerIds:   snap.WorkerIDs,
	}, nil
}

// GetWorker returns one of the caller's workers. It follows ListWorkers: a
// worker whose owner deregistered it is absent from the listing, so it reads as
// NotFound here too. The Worker message carries no deregistering state, so
// returning the row would present a worker on its way out as a normal one.
//
// The check lives here rather than in Workers().GetOwned, because
// DeregisterWorker reads GetOwned and must keep seeing the row.
func (s *WorkerManagementService) GetWorker(
	ctx context.Context,
	req *leapmuxv1.GetWorkerRequest,
) (*leapmuxv1.GetWorkerResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	worker, err := s.store.Workers().GetOwned(ctx, store.GetOwnedWorkerParams{
		UserID:   user.ID,
		WorkerID: req.GetWorkerId(),
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, connect.Errorf(connect.CodeNotFound, "worker not found")
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	return &leapmuxv1.GetWorkerResponse{
		Worker: s.workerToProto(worker),
	}, nil
}

func (s *WorkerManagementService) GetWorkerPublicKeys(ctx context.Context, req *leapmuxv1.GetWorkerPublicKeysRequest) (*leapmuxv1.GetWorkerPublicKeysResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	worker, err := s.store.Workers().GetOwned(ctx, store.GetOwnedWorkerParams{UserID: user.ID, WorkerID: req.GetWorkerId()})
	if errors.Is(err, store.ErrNotFound) || err == nil && worker.DeletedAt != nil {
		return nil, connect.Errorf(connect.CodeNotFound, "worker not found")
	}
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	keys := worker.PublicKeys.Proto()
	return &leapmuxv1.GetWorkerPublicKeysResponse{WorkerId: worker.ID, Keys: keys, Fingerprint: workerkeys.Fingerprint(keys)}, nil
}

func (s *WorkerManagementService) DeregisterWorker(
	ctx context.Context,
	req *leapmuxv1.DeregisterWorkerRequest,
) (*leapmuxv1.DeregisterWorkerResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	worker, err := s.store.Workers().GetOwned(ctx, store.GetOwnedWorkerParams{
		UserID:   user.ID,
		WorkerID: req.GetWorkerId(),
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, connect.Errorf(connect.CodeNotFound, "worker not found")
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	if err := refuseConnectedBundledWorker(worker, s.workerMgr.OnlineForTrustedPath(worker.ID)); err != nil {
		return nil, err
	}

	var rev uint64
	var notFound bool
	if err := s.store.RunInTransaction(ctx, func(tx store.Store) error {
		nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, user.ID)
		if err != nil {
			return err
		}
		if err := refuseLastAccountCopy(ctx, tx, user.ID, worker.ID, time.Now(), req.GetAcceptLastCopy()); err != nil {
			return err
		}
		rows, err := tx.Workers().Deregister(ctx, store.DeregisterWorkerParams{
			ID:           req.GetWorkerId(),
			RegisteredBy: user.ID,
		})
		if err != nil {
			return err
		}
		if rows == 0 {
			notFound = true
			return errWorkerDeregisterRollback
		}
		rev = nextRev
		return nil
	}); err != nil {
		if notFound {
			return nil, connect.Errorf(connect.CodeNotFound, "worker not found")
		}
		if errors.Is(err, store.ErrLastAccountCopy) {
			return nil, err
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	s.deregisterEffects.ApplyWithRev(ctx, req.GetWorkerId(), user.ID.String(), rev)

	return &leapmuxv1.DeregisterWorkerResponse{}, nil
}

var errWorkerDeregisterRollback = errors.New("worker deregister: roll back to surface NotFound")

// SnapshotWorkers returns every active worker owned by userID with live
// presence flags, reusing the exact same projection as ListWorkers.
func (s *WorkerManagementService) SnapshotWorkers(ctx context.Context, userID userid.UserID) ([]*leapmuxv1.Worker, error) {
	var out []*leapmuxv1.Worker
	var cursor string
	for {
		page, err := s.store.Workers().ListByUserID(ctx, store.ListWorkersByUserIDParams{
			RegisteredBy: userID,
			Limit:        contracts.MaxPageLimit, Cursor: cursor,
		})
		if err != nil {
			return nil, err
		}
		for i := range page.Rows {
			out = append(out, s.workerToProto(&page.Rows[i]))
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return out, nil
}

// workerToProto converts a store.Worker into the wire-side Worker
// message. A single user owns each worker, and every
// Workers().Get* / ListByUserID call upstream already filters on
// the caller's user_id, so the query implies the owner and
// needs no per-worker round-trip.
func (s *WorkerManagementService) workerToProto(b *store.Worker) *leapmuxv1.Worker {
	return &leapmuxv1.Worker{
		Id:             b.ID,
		Online:         s.workerMgr.OnlineForTrustedPath(b.ID),
		CreatedAt:      timestamppb.New(b.CreatedAt),
		LastSeenAt:     optTimestamp(b.LastSeenAt),
		RegisteredBy:   b.RegisteredBy,
		AutoRegistered: b.AutoRegistered,
	}
}
