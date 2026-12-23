package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/hubtransport"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/internal/workerkeys"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/huburl"
)

var (
	// ErrIncompleteSavedState reports that state.json exists on disk but does
	// not hold a complete registration (HubURL, WorkerID, and AuthToken).
	ErrIncompleteSavedState = errors.New("the saved registration is incomplete")

	// ErrPendingCleanupFailed reports that saved credentials exist durably on
	// disk, but removing pending-registration.json failed.
	ErrPendingCleanupFailed = errors.New("remove pending registration")
)

// DurableRegistrationStore abstracts persistence of Worker registration state
// and pending-registration recovery records. *workerconfig.Config satisfies
// this interface directly; callers and tests may wrap it to inject faults.
type DurableRegistrationStore interface {
	LoadState() (*workerconfig.State, error)
	SaveState(*workerconfig.State) error
	LoadPendingRegistration() (*workerconfig.PendingRegistration, error)
	SavePendingRegistration(*workerconfig.PendingRegistration) error
	RemovePendingRegistration() error
}

// ExistingStateMismatchAction directs EnsureDurableRegistration when a saved
// registration belongs to a different Hub URL than TargetHubURL.
type ExistingStateMismatchAction int

const (
	// ExistingStateMismatchError rejects the mismatch.
	ExistingStateMismatchError ExistingStateMismatchAction = iota
	// ExistingStateMismatchReuse keeps the saved state unchanged and continues
	// through the existing-state reuse and cleanup path.
	ExistingStateMismatchReuse
	// ExistingStateMismatchUpdateURL updates state.HubURL to TargetHubURL,
	// persists it, and reuses the saved state.
	ExistingStateMismatchUpdateURL
	// ExistingStateMismatchReplace ignores the mismatched state and continues
	// to pending recovery or fresh registration for TargetHubURL.
	ExistingStateMismatchReplace
)

// DurableRegistrationOutcome identifies which path EnsureDurableRegistration
// completed.
type DurableRegistrationOutcome int

const (
	// DurableOutcomeReusedState indicates an already-saved registration was
	// reused without contacting the Hub.
	DurableOutcomeReusedState DurableRegistrationOutcome = iota
	// DurableOutcomeFinishedCleanup indicates an already-saved registration
	// finished removing leftover pending material from an interrupted run
	// without contacting the Hub.
	DurableOutcomeFinishedCleanup
	// DurableOutcomeRecoveredPending indicates an interrupted
	// pending-registration.json attempt was recovered against the Hub.
	DurableOutcomeRecoveredPending
	// DurableOutcomeRegistered indicates a fresh registration attempt
	// succeeded against the Hub.
	DurableOutcomeRegistered
)

// DurableRegistrationResult holds the credentials and outcome produced by
// EnsureDurableRegistration.
type DurableRegistrationResult struct {
	State *workerconfig.State
	// CompositeKey is the restored or newly generated worker keypair. It is
	// always populated for DurableOutcomeRecoveredPending and
	// DurableOutcomeRegistered, and populated for existing-state outcomes when
	// DurableRegistrationOptions.RequireUsableKeypair is true.
	CompositeKey *noiseutil.CompositeKeypair
	Outcome      DurableRegistrationOutcome
	// UnusedSuppliedKey is true when registration completed without calling
	// AcquireKey (existing state reused, interrupted cleanup finished, or a
	// prior pending attempt recovered).
	UnusedSuppliedKey bool
}

// DurableRegistrationOptions configures the policy of EnsureDurableRegistration.
type DurableRegistrationOptions struct {
	// Config supplies DataDir and canonical file paths (StatePath, PendingPath).
	// Required.
	Config *workerconfig.Config
	// Store persists state and pending records. Defaults to Config when nil.
	Store DurableRegistrationStore
	// Endpoint is the Hub transport endpoint passed to Register. Required when
	// Register is nil and a network registration call is needed.
	Endpoint *hubtransport.Endpoint
	// TargetHubURL is the Hub URL for this registration. Defaults to
	// Endpoint.URL() when empty.
	TargetHubURL string
	// SameHubURL compares two Hub URLs for logical equality. Defaults to
	// huburl.Same when nil.
	SameHubURL func(existing, target string) bool
	// RejectIncompleteState refuses a non-nil state.json that is missing
	// required registration fields instead of treating it as unregistered.
	RejectIncompleteState bool
	// BeforePendingCleanup, when non-nil, runs after credentials are durably
	// saved and before pending-registration.json is removed on Registered,
	// RecoveredPending, and FinishedCleanup outcomes. Returning an error keeps
	// pending-registration.json intact so a retry resumes FinishedCleanup and
	// invokes this hook again idempotently.
	BeforePendingCleanup func(ctx context.Context, state *workerconfig.State, outcome DurableRegistrationOutcome) error
	// RequireUsableKeypair validates and restores the saved keypair via
	// state.UsableKeypair when reusing an existing saved registration.
	RequireUsableKeypair bool
	// OnExistingStateHubMismatch decides what to do when a saved complete state
	// has a HubURL that does not match TargetHubURL. When nil, defaults to
	// ExistingStateMismatchError.
	OnExistingStateHubMismatch func(existingState *workerconfig.State) (ExistingStateMismatchAction, error)
	// VerifyPendingAgreesWithState enables strict post-crash cleanup when a
	// complete state.json exists: any surviving pending record must parse and
	// match state's Hub URL and public keys, any surviving pending file or
	// atomicfile temporary copy triggers a durability re-flush of state.json
	// before removal, and a cleanup run reports DurableOutcomeFinishedCleanup.
	VerifyPendingAgreesWithState bool
	// StrictPendingCleanup returns an error wrapping ErrPendingCleanupFailed if
	// RemovePendingRegistration fails after state is durable. When false,
	// post-success pending cleanup failures are logged as warnings.
	StrictPendingCleanup bool
	// ValidatePending checks whether an existing pending-registration.json may
	// be recovered. When nil, defaults to requiring SameHubURL(pending.HubURL,
	// TargetHubURL).
	ValidatePending func(pending *workerconfig.PendingRegistration) error
	// SupersedesPending reports whether the caller holds another registration key
	// than an existing pending record. The run then only recovers the earlier
	// attempt (RegistrationOptions.RecoverOnly), and it registers with the key of
	// the caller once a refusal removed the record, whatever
	// ReplacePendingOnRefusal says. When nil, no record is superseded.
	SupersedesPending func(pending *workerconfig.PendingRegistration) bool
	// RemovePendingOnRefusal decides whether a permanent Hub refusal
	// (ErrRegistrationRefused) removes pending-registration.json. Defaults to
	// always returning true.
	RemovePendingOnRefusal func(err error) bool
	// ReplacePendingOnRefusal decides whether a refused pending recovery whose
	// pending record was removed falls through to AcquireKey and a fresh
	// registration attempt. Defaults to IsReplaceablePendingRefusal.
	ReplacePendingOnRefusal func(err error) bool
	// AcquireKey supplies a registration key when a fresh registration attempt
	// is needed. Called lazily so state reuse and pending recovery never mint a
	// key.
	AcquireKey func(ctx context.Context) (key string, err error)
	// OnRefusedKey runs best-effort cleanup when a registration key is
	// permanently refused by the Hub (ErrRegistrationRefused) or when local
	// pre-network setup fails after AcquireKey returned a fresh key.
	OnRefusedKey func(ctx context.Context, key string, err error)
	// RegistrationDeadline sets RegistrationOptions.Deadline on each Register
	// call. Zero uses DefaultRegistrationDeadline.
	RegistrationDeadline time.Duration
	// Register executes one durable registration protocol call. Defaults to
	// Register in this package when nil.
	Register func(ctx context.Context, endpoint *hubtransport.Endpoint, opts RegistrationOptions) (*RegistrationResult, error)
}

// IsReplaceablePendingRefusal reports whether err is a permanent Hub refusal
// caused by an expired or invalid registration key (CodeUnauthenticated) or an
// orphaned or deleted pending attempt (CodeFailedPrecondition) that should be
// replaced with a fresh registration attempt.
func IsReplaceablePendingRefusal(err error) bool {
	if !errors.Is(err, ErrRegistrationRefused) {
		return false
	}
	code := connect.CodeOf(err)
	return code == connect.CodeUnauthenticated || code == connect.CodeFailedPrecondition
}

// EnsureDurableRegistration runs the durable Worker registration flow:
//  1. Reuse a complete saved state (with Hub URL verification and leftover
//     pending cleanup according to policy).
//  2. Recover an interrupted pending-registration.json before acquiring a new
//     key.
//  3. Acquire a registration key, durably publish pending-registration.json
//     before the key is used, register with the Hub, durably save state.json,
//     and remove pending-registration.json.
func EnsureDurableRegistration(ctx context.Context, opts DurableRegistrationOptions) (*DurableRegistrationResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.Config == nil {
		return nil, errors.New("durable registration requires a worker config")
	}

	targetHubURL := strings.TrimSpace(opts.TargetHubURL)
	if targetHubURL == "" && opts.Endpoint != nil {
		targetHubURL = strings.TrimSpace(opts.Endpoint.URL())
	}
	if targetHubURL == "" {
		return nil, errors.New("durable registration requires a target Hub URL")
	}

	store := opts.Store
	if store == nil {
		store = opts.Config
	}
	sameHubURL := opts.SameHubURL
	if sameHubURL == nil {
		sameHubURL = huburl.Same
	}
	registerFn := opts.Register
	if registerFn == nil {
		registerFn = Register
	}

	// Step 1: Load existing state.json.
	state, err := store.LoadState()
	if err != nil {
		return nil, fmt.Errorf("load worker state: %w", err)
	}
	if state != nil && !state.Registered() && opts.RejectIncompleteState {
		return nil, fmt.Errorf("%w; preserve %s and recover its registration before registering again", ErrIncompleteSavedState, opts.Config.StatePath())
	}
	if state != nil && state.Registered() {
		reused, replace, reuseErr := reuseExistingState(ctx, opts, store, targetHubURL, sameHubURL, state)
		if reuseErr != nil {
			return nil, reuseErr
		}
		if !replace {
			return reused, nil
		}
	}

	if opts.Register == nil && opts.Endpoint == nil {
		return nil, errors.New("durable registration requires a Hub endpoint")
	}

	// Step 2: Recover an interrupted pending-registration.json before acquiring
	// a fresh registration key.
	pending, err := store.LoadPendingRegistration()
	if err != nil {
		return nil, fmt.Errorf("load pending registration: %w", err)
	}
	if pending != nil {
		recovered, replacePending, recErr := recoverPendingRegistration(ctx, opts, store, targetHubURL, sameHubURL, registerFn, pending)
		if recErr != nil {
			return nil, recErr
		}
		if !replacePending {
			return recovered, nil
		}
	}

	// Step 3: Acquire a key, publish pending-registration.json durably before
	// the key is used, register, save state.json, and remove pending.
	return registerFresh(ctx, opts, store, targetHubURL, registerFn)
}

func reuseExistingState(
	ctx context.Context,
	opts DurableRegistrationOptions,
	store DurableRegistrationStore,
	targetHubURL string,
	sameHubURL func(existing, target string) bool,
	state *workerconfig.State,
) (*DurableRegistrationResult, bool, error) {
	if !sameHubURL(state.HubURL, targetHubURL) {
		action := ExistingStateMismatchError
		if opts.OnExistingStateHubMismatch != nil {
			var err error
			action, err = opts.OnExistingStateHubMismatch(state)
			if err != nil {
				return nil, false, err
			}
		}
		switch action {
		case ExistingStateMismatchError:
			return nil, false, fmt.Errorf("worker state belongs to Hub %q, expected %q", state.HubURL, targetHubURL)
		case ExistingStateMismatchReuse:
			// Keep the saved state unchanged and continue reuse/cleanup.
		case ExistingStateMismatchUpdateURL:
			updated := *state
			updated.HubURL = targetHubURL
			if err := store.SaveState(&updated); err != nil {
				return nil, false, fmt.Errorf("update HubURL in credentials.json: %w", err)
			}
			state = &updated
		case ExistingStateMismatchReplace:
			return nil, true, nil
		default:
			return nil, false, fmt.Errorf("unsupported Hub URL mismatch action %d", action)
		}
	}

	var ck *noiseutil.CompositeKeypair
	if opts.RequireUsableKeypair {
		var keyErr error
		ck, keyErr = state.UsableKeypair()
		if keyErr != nil {
			return nil, false, keyErr
		}
	}

	if opts.VerifyPendingAgreesWithState {
		pending, pendingErr := store.LoadPendingRegistration()
		if pendingErr != nil {
			return nil, false, pendingErr
		}
		if pending != nil {
			if err := pendingAgreesWithState(opts.Config, pending, state, sameHubURL); err != nil {
				return nil, false, err
			}
		}
		copies, err := atomicfile.TempFiles(opts.Config.PendingPath())
		if err != nil {
			return nil, false, fmt.Errorf("inspect interrupted registration copies: %w", err)
		}
		interrupted := pending != nil || len(copies) != 0
		if interrupted {
			// A prior rename may have succeeded before its directory flush failed.
			// Reconfirm durable credentials before deleting recovery material.
			if err := store.SaveState(state); err != nil {
				return nil, false, fmt.Errorf("confirm durable saved credentials: %w", err)
			}
			if opts.BeforePendingCleanup != nil {
				if err := opts.BeforePendingCleanup(ctx, state, DurableOutcomeFinishedCleanup); err != nil {
					return nil, false, err
				}
			}
		}
		if err := removeCompletedPending(opts, store, "finish the interrupted registration's cleanup"); err != nil {
			return nil, false, err
		}
		outcome := DurableOutcomeReusedState
		if interrupted {
			outcome = DurableOutcomeFinishedCleanup
		}
		return &DurableRegistrationResult{
			State:             state,
			CompositeKey:      ck,
			Outcome:           outcome,
			UnusedSuppliedKey: true,
		}, false, nil
	}

	if err := removeCompletedPending(opts, store, "remove leftover pending registration"); err != nil {
		return nil, false, err
	}
	return &DurableRegistrationResult{
		State:             state,
		CompositeKey:      ck,
		Outcome:           DurableOutcomeReusedState,
		UnusedSuppliedKey: true,
	}, false, nil
}

func recoverPendingRegistration(
	ctx context.Context,
	opts DurableRegistrationOptions,
	store DurableRegistrationStore,
	targetHubURL string,
	sameHubURL func(existing, target string) bool,
	registerFn func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error),
	pending *workerconfig.PendingRegistration,
) (*DurableRegistrationResult, bool, error) {
	if opts.ValidatePending != nil {
		if err := opts.ValidatePending(pending); err != nil {
			return nil, false, err
		}
	} else if !sameHubURL(pending.HubURL, targetHubURL) {
		return nil, false, fmt.Errorf("pending registration belongs to Hub %q, expected %q", pending.HubURL, targetHubURL)
	}

	ck, err := pending.CompositeKeypair()
	if err != nil {
		return nil, false, fmt.Errorf("restore pending keypair: %w", err)
	}
	regOpts, err := RegistrationOptionsFromKeypair(pending.AttemptID, pending.RegKey, ck)
	if err != nil {
		return nil, false, err
	}
	regOpts.Deadline = opts.RegistrationDeadline
	superseded := opts.SupersedesPending != nil && opts.SupersedesPending(pending)
	regOpts.RecoverOnly = superseded

	res, regErr := registerFn(ctx, opts.Endpoint, regOpts)
	if regErr == nil {
		st := &workerconfig.State{
			HubURL:         targetHubURL,
			WorkerID:       res.WorkerID,
			AuthToken:      res.AuthToken,
			HubAuthorityID: res.HubAuthorityID,
			KeyMaterial:    pending.KeyMaterial,
		}
		if saveErr := store.SaveState(st); saveErr != nil {
			return nil, false, fmt.Errorf("save recovered worker state: %w", saveErr)
		}
		if opts.BeforePendingCleanup != nil {
			if hookErr := opts.BeforePendingCleanup(ctx, st, DurableOutcomeRecoveredPending); hookErr != nil {
				return nil, false, hookErr
			}
		}
		if rmErr := removeCompletedPending(opts, store, "remove recovered pending registration"); rmErr != nil {
			return nil, false, rmErr
		}
		return &DurableRegistrationResult{
			State:             st,
			CompositeKey:      ck,
			Outcome:           DurableOutcomeRecoveredPending,
			UnusedSuppliedKey: true,
		}, false, nil
	}

	if !errors.Is(regErr, ErrRegistrationRefused) {
		// Transient failure: retain pending-registration.json and its key so a
		// later retry can reclaim a committed Worker via RecoverRegistration.
		return nil, false, regErr
	}

	shouldRemove := opts.RemovePendingOnRefusal == nil || opts.RemovePendingOnRefusal(regErr)
	if !shouldRemove {
		if opts.OnRefusedKey != nil {
			opts.OnRefusedKey(ctx, pending.RegKey, regErr)
		}
		return nil, false, regErr
	}

	replaceFn := opts.ReplacePendingOnRefusal
	if replaceFn == nil {
		replaceFn = IsReplaceablePendingRefusal
	}
	shouldReplace := superseded || replaceFn(regErr)

	rmErr := store.RemovePendingRegistration()
	if opts.OnRefusedKey != nil {
		opts.OnRefusedKey(ctx, pending.RegKey, regErr)
	}
	if !shouldReplace {
		if rmErr != nil {
			slog.Warn("failed to remove refused pending registration", "dir", opts.Config.DataDir, "error", rmErr)
		}
		return nil, false, regErr
	}
	if rmErr != nil {
		return nil, false, fmt.Errorf("%w: remove obsolete pending registration: %w", ErrPendingCleanupFailed, rmErr)
	}
	return nil, true, nil
}

func registerFresh(
	ctx context.Context,
	opts DurableRegistrationOptions,
	store DurableRegistrationStore,
	targetHubURL string,
	registerFn func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error),
) (*DurableRegistrationResult, error) {
	if opts.AcquireKey == nil {
		return nil, errors.New("registration key provider is required to register this worker")
	}
	regKey, err := opts.AcquireKey(ctx)
	if err != nil {
		return nil, err
	}
	regKey = strings.TrimSpace(regKey)
	if regKey == "" {
		return nil, errors.New("registration key provider returned an empty key")
	}

	notifyKeyAbandoned := func(cause error) {
		if opts.OnRefusedKey != nil {
			opts.OnRefusedKey(ctx, regKey, cause)
		}
	}

	attemptID, err := lifecycle.NewAttemptID()
	if err != nil {
		notifyKeyAbandoned(err)
		return nil, fmt.Errorf("generate registration attempt id: %w", err)
	}
	newPending := &workerconfig.PendingRegistration{
		AttemptID: attemptID,
		HubURL:    targetHubURL,
		RegKey:    regKey,
	}
	ck, err := newPending.GenerateKeypair()
	if err != nil {
		notifyKeyAbandoned(err)
		return nil, fmt.Errorf("generate worker keypair: %w", err)
	}
	// Durable publication before the first request that uses the key. A failure
	// here leaves the key unused.
	if err := store.SavePendingRegistration(newPending); err != nil {
		notifyKeyAbandoned(err)
		return nil, fmt.Errorf("publish pending registration: %w", err)
	}
	regOpts, err := RegistrationOptionsFromKeypair(attemptID, regKey, ck)
	if err != nil {
		_ = store.RemovePendingRegistration()
		notifyKeyAbandoned(err)
		return nil, err
	}
	regOpts.Deadline = opts.RegistrationDeadline

	res, regErr := registerFn(ctx, opts.Endpoint, regOpts)
	if regErr != nil {
		if errors.Is(regErr, ErrRegistrationRefused) {
			if opts.RemovePendingOnRefusal == nil || opts.RemovePendingOnRefusal(regErr) {
				if rmErr := store.RemovePendingRegistration(); rmErr != nil {
					slog.Warn("failed to remove refused pending registration", "dir", opts.Config.DataDir, "error", rmErr)
				}
			}
			notifyKeyAbandoned(regErr)
		}
		return nil, regErr
	}

	st := &workerconfig.State{
		HubURL:         targetHubURL,
		WorkerID:       res.WorkerID,
		AuthToken:      res.AuthToken,
		HubAuthorityID: res.HubAuthorityID,
		KeyMaterial:    newPending.KeyMaterial,
	}
	if err := store.SaveState(st); err != nil {
		// The Hub committed registration, but durable local publication is
		// unconfirmed. Retain pending-registration.json for recovery.
		return nil, fmt.Errorf("save worker state: %w", err)
	}
	if opts.BeforePendingCleanup != nil {
		if hookErr := opts.BeforePendingCleanup(ctx, st, DurableOutcomeRegistered); hookErr != nil {
			return nil, hookErr
		}
	}
	if err := removeCompletedPending(opts, store, "remove completed pending registration"); err != nil {
		return nil, err
	}
	return &DurableRegistrationResult{
		State:             st,
		CompositeKey:      ck,
		Outcome:           DurableOutcomeRegistered,
		UnusedSuppliedKey: false,
	}, nil
}

func removeCompletedPending(opts DurableRegistrationOptions, store DurableRegistrationStore, label string) error {
	rmErr := store.RemovePendingRegistration()
	if rmErr == nil {
		return nil
	}
	if opts.StrictPendingCleanup {
		return fmt.Errorf("%w: %s: %w", ErrPendingCleanupFailed, label, rmErr)
	}
	slog.Warn("failed to "+label, "dir", opts.Config.DataDir, "error", rmErr)
	return nil
}

// pendingAgreesWithState checks that a surviving pending record and a complete
// registered state describe one registration: the same Hub and the same pinned
// public keys. A disagreement is never silently resolved.
func pendingAgreesWithState(
	cfg *workerconfig.Config,
	pending *workerconfig.PendingRegistration,
	state *workerconfig.State,
	sameHubURL func(existing, target string) bool,
) error {
	if !sameHubURL(pending.HubURL, state.HubURL) {
		return fmt.Errorf(
			"the pending registration identifies hub %s but the saved registration identifies %s; delete %s only if you know the saved one is yours",
			pending.HubURL, state.HubURL, cfg.PendingPath(),
		)
	}
	pendingKey, err := pending.CompositeKeypair()
	if err != nil {
		return err
	}
	pendingPub, err := workerkeys.Of(pendingKey)
	if err != nil {
		return err
	}
	stateKey, err := state.CompositeKeypair()
	if err != nil {
		return err
	}
	statePub, err := workerkeys.Of(stateKey)
	if err != nil {
		return err
	}
	if !workerkeys.Equal(pendingPub, statePub) {
		return fmt.Errorf(
			"the pending registration's keys differ from the saved registration's keys; delete %s only if you know the saved one is yours",
			cfg.PendingPath(),
		)
	}
	return nil
}
