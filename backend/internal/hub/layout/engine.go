package layout

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/util/userid"
)

const (
	defaultReceiptTTL = 24 * time.Hour
	userLockStripes   = 64
)

// AuthChecker checks per-workspace and per-worker authorization against the
// Hub store. Implementations must map missing entities to (false, nil) and
// reserve non-nil errors for transient storage failures.
type AuthChecker interface {
	CanAccessWorkspace(ctx context.Context, tx store.Store, workspaceID, principalID string) (bool, error)
	CanUseWorker(ctx context.Context, tx store.Store, workerID, principalID string) (bool, error)
}

// ReconcileNudger wakes a connected Worker's orphan reconciler after an
// artifact viewer or tab close.
type ReconcileNudger interface {
	NudgeReconcile(workerID string)
}

// ArtifactViewerAdapter mediates artifact_viewer_lifetimes reads, moves, and
// revocations inside a layout transaction.
type ArtifactViewerAdapter interface {
	Get(ctx context.Context, tx store.Store, owner userid.UserID, tabID string) (store.ArtifactViewerLifetime, error)
	Move(ctx context.Context, tx store.Store, owner userid.UserID, tabID, workspaceID string) error
	CanCloseArtifactViewers() bool
	RevokeForClose(ctx context.Context, tx store.Store, owner userid.UserID, tabID, workerID string) error
}

// DirectArtifactViewerAdapter returns an ArtifactViewerAdapter operating
// directly against tx.ArtifactViewerLifetimes().
func DirectArtifactViewerAdapter(canClose bool) ArtifactViewerAdapter {
	return directArtifactViewerAdapter{canClose: canClose}
}

type directArtifactViewerAdapter struct {
	canClose bool
}

func (a directArtifactViewerAdapter) Get(ctx context.Context, tx store.Store, owner userid.UserID, tabID string) (store.ArtifactViewerLifetime, error) {
	return tx.ArtifactViewerLifetimes().Get(ctx, owner, tabID)
}

func (a directArtifactViewerAdapter) Move(ctx context.Context, tx store.Store, owner userid.UserID, tabID, workspaceID string) error {
	viewer, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, tabID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrArtifactViewerDenied
	}
	if err != nil {
		return err
	}
	if viewer.Revoked {
		return ErrArtifactViewerDenied
	}
	if viewer.WorkspaceID == workspaceID {
		return nil
	}
	return tx.ArtifactViewerLifetimes().Move(ctx, owner, tabID, workspaceID)
}

func (a directArtifactViewerAdapter) CanCloseArtifactViewers() bool {
	return a.canClose
}

func (a directArtifactViewerAdapter) RevokeForClose(ctx context.Context, tx store.Store, owner userid.UserID, tabID, workerID string) error {
	if !a.canClose {
		return ErrArtifactViewerDenied
	}
	viewer, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, tabID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrArtifactViewerDenied
	}
	if err != nil {
		return err
	}
	if viewer.WorkerID != workerID {
		return ErrArtifactViewerDenied
	}
	if viewer.Revoked {
		return nil
	}
	return tx.ArtifactViewerLifetimes().Revoke(ctx, owner, tabID)
}

// ExecuteInput carries the authenticated caller context and command batch for
// Engine.ExecuteCommands.
type ExecuteInput struct {
	Owner                userid.UserID
	PrincipalID          string
	ClientID             string
	Commands             []*leapmuxv1.LayoutCommandEnvelope
	WorkerScope          func(string) bool
	CanEditCheckoutPins  bool
	WorkerRetired        func(ctx context.Context, tx store.Store, workerID string) (bool, error)
	TabCloseScopeAllowed func(tabType leapmuxv1.TabType) bool
	ArtifactViewers      ArtifactViewerAdapter
}

// EngineOption configures an Engine.
type EngineOption func(*Engine)

// WithClock overrides the Engine's clock (defaults to time.Now).
func WithClock(fn func() time.Time) EngineOption {
	return func(e *Engine) {
		if fn != nil {
			e.clock = fn
		}
	}
}

// WithReconcileNudger attaches a Worker reconcile nudger invoked post-commit.
func WithReconcileNudger(n ReconcileNudger) EngineOption {
	return func(e *Engine) {
		e.reconcileNudger = n
	}
}

// WithPresenceTrackerOptions configures the Engine's PresenceTracker.
func WithPresenceTrackerOptions(opts ...PresenceOption) EngineOption {
	return func(e *Engine) {
		e.presenceOpts = append(e.presenceOpts, opts...)
	}
}

// WithReceiptTTL overrides the user_command_receipts retention TTL (default 24h).
func WithReceiptTTL(d time.Duration) EngineOption {
	return func(e *Engine) {
		if d > 0 {
			e.receiptTTL = d
		}
	}
}

// Engine executes transactional layout commands, Worker tab publications, and
// snapshot reads directly against normalized Hub SQL tables. It holds zero
// authoritative mutable layout state in RAM so multiple Hub instances can share
// one SQL database without cross-node drift.
type Engine struct {
	store           store.Store
	broadcaster     syncbus.SyncBroadcaster
	authChecker     AuthChecker
	clock           func() time.Time
	reconcileNudger ReconcileNudger
	presence        *PresenceTracker
	presenceOpts    []PresenceOption
	receiptTTL      time.Duration
	// Striped local contention-reducer mutex per user; never caches state.
	userLocks [userLockStripes]sync.Mutex
}

// NewEngine creates a stateless SQL-backed layout Engine.
func NewEngine(st store.Store, broadcaster syncbus.SyncBroadcaster, authChecker AuthChecker, opts ...EngineOption) *Engine {
	e := &Engine{
		store:       st,
		broadcaster: broadcaster,
		authChecker: authChecker,
		clock:       time.Now,
		receiptTTL:  defaultReceiptTTL,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	e.presence = NewPresenceTracker(broadcaster, e.clock, e.presenceOpts...)
	return e
}

// Presence returns the Engine's ephemeral workspace PresenceTracker.
func (e *Engine) Presence() *PresenceTracker {
	return e.presence
}

// Close releases ephemeral presence timers.
func (e *Engine) Close() {
	if e.presence != nil {
		e.presence.Close()
	}
}

func (e *Engine) lockUser(owner userid.UserID) func() {
	h := fnv.New32a()
	_, _ = h.Write([]byte(owner.String()))
	idx := h.Sum32() % userLockStripes
	e.userLocks[idx].Lock()
	return e.userLocks[idx].Unlock
}

// GetSnapshot returns a consistent SQL snapshot of the requested workspaces'
// layout trees, floating windows, tabs, and checkout pins.
func (e *Engine) GetSnapshot(ctx context.Context, owner userid.UserID, workspaceIDs []string) (*leapmuxv1.LayoutStateSnapshot, error) {
	if owner.IsZero() {
		return nil, fmt.Errorf("%w: owner user ID is required", ErrInvalidArgument)
	}
	var snap *leapmuxv1.LayoutStateSnapshot
	err := e.store.RunInTransaction(ctx, func(tx store.Store) error {
		var txErr error
		snap, txErr = BuildSnapshotFromTx(ctx, tx, owner, workspaceIDs)
		return txErr
	})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

// BuildSnapshotFromTx reads a consistent LayoutStateSnapshot inside an active
// transaction (or read store) for the caller's already-authorized workspaceIDs.
func BuildSnapshotFromTx(ctx context.Context, tx store.Store, owner userid.UserID, workspaceIDs []string) (*leapmuxv1.LayoutStateSnapshot, error) {
	rev, err := tx.UserSync().GetRev(ctx, owner)
	if err != nil {
		return nil, fmt.Errorf("read sync rev: %w", err)
	}
	snap := &leapmuxv1.LayoutStateSnapshot{
		UserId: owner.String(),
		Rev:    rev,
	}
	if len(workspaceIDs) == 0 {
		return snap, nil
	}
	workspaces, err := tx.Workspaces().ListByIDs(ctx, workspaceIDs)
	if err != nil {
		return nil, fmt.Errorf("list snapshot workspaces: %w", err)
	}
	ownedWS := make([]store.Workspace, 0, len(workspaces))
	allowedIDs := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		if ws.DeletedAt != nil || !owner.Matches(ws.OwnerUserID) {
			continue
		}
		ownedWS = append(ownedWS, ws)
		allowedIDs = append(allowedIDs, ws.ID)
	}
	if len(allowedIDs) == 0 {
		return snap, nil
	}
	slices.SortFunc(ownedWS, func(a, b store.Workspace) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	slices.Sort(allowedIDs)

	layoutStore := tx.Layout()
	nodes, err := layoutStore.ListNodesByWorkspaces(ctx, owner, allowedIDs)
	if err != nil {
		return nil, fmt.Errorf("list snapshot nodes: %w", err)
	}
	fws, err := layoutStore.ListFloatingWindowsByWorkspaces(ctx, owner, allowedIDs)
	if err != nil {
		return nil, fmt.Errorf("list snapshot floating windows: %w", err)
	}
	tabs, err := layoutStore.ListTabsByWorkspaces(ctx, owner, allowedIDs)
	if err != nil {
		return nil, fmt.Errorf("list snapshot tabs: %w", err)
	}
	pins, err := layoutStore.ListCheckoutPinsByWorkspaces(ctx, owner, allowedIDs)
	if err != nil {
		return nil, fmt.Errorf("list snapshot checkout pins: %w", err)
	}

	pinsByWS := make(map[string][]*leapmuxv1.CheckoutPinRecord)
	for _, p := range pins {
		pinsByWS[p.WorkspaceID] = append(pinsByWS[p.WorkspaceID], &leapmuxv1.CheckoutPinRecord{
			PinId:    p.PinID,
			WorkerId: p.WorkerID,
		})
	}

	snap.Workspaces = make([]*leapmuxv1.WorkspaceLayoutSummary, 0, len(ownedWS))
	for _, ws := range ownedWS {
		snap.Workspaces = append(snap.Workspaces, &leapmuxv1.WorkspaceLayoutSummary{
			WorkspaceId: ws.ID,
			RootNodeId:  ws.RootNodeID,
			Pins:        pinsByWS[ws.ID],
		})
	}
	snap.Nodes = make([]*leapmuxv1.LayoutNodeRecord, 0, len(nodes))
	for _, n := range nodes {
		snap.Nodes = append(snap.Nodes, NodeToProto(n))
	}
	snap.FloatingWindows = make([]*leapmuxv1.LayoutFloatingWindowRecord, 0, len(fws))
	for _, fw := range fws {
		snap.FloatingWindows = append(snap.FloatingWindows, FloatingWindowToProto(fw))
	}
	snap.Tabs = make([]*leapmuxv1.LayoutTabRecord, 0, len(tabs))
	for _, t := range tabs {
		snap.Tabs = append(snap.Tabs, TabToProto(t))
	}
	return snap, nil
}

// ExecuteCommands validates, deduplicates, executes, and persists a batch of
// LayoutCommands in one SQL transaction, publishing a post-commit SyncBroadcaster
// wakeup only when at least one command mutated layout rows.
func (e *Engine) ExecuteCommands(ctx context.Context, input ExecuteInput) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
	if input.Owner.IsZero() {
		return nil, fmt.Errorf("%w: owner user ID is required", ErrInvalidArgument)
	}
	if input.PrincipalID == "" {
		return nil, fmt.Errorf("%w: principal ID is required", ErrInvalidArgument)
	}
	if err := ValidateClientID(input.ClientID); err != nil {
		return nil, err
	}

	seenKeys := make(map[string]struct{}, len(input.Commands))
	reqHashes := make([][]byte, len(input.Commands))
	var maxClientSeq uint64
	for i, env := range input.Commands {
		if env == nil || env.GetCommand() == nil || env.GetCommand().GetKind() == nil {
			return nil, fmt.Errorf("%w: command %d is empty", ErrInvalidArgument, i)
		}
		key := env.GetIdempotencyKey()
		if err := ValidateIdempotencyKey(key); err != nil {
			return nil, err
		}
		if _, dup := seenKeys[key]; dup {
			return nil, fmt.Errorf("%w: duplicate idempotency_key %q in batch", ErrInvalidArgument, key)
		}
		seenKeys[key] = struct{}{}
		if env.GetClientSeq() > math.MaxInt64 {
			return nil, fmt.Errorf("%w: client_seq exceeds int64 range", ErrInvalidArgument)
		}
		if env.GetClientSeq() > maxClientSeq {
			maxClientSeq = env.GetClientSeq()
		}
		hash, err := HashLayoutCommand(env.GetCommand())
		if err != nil {
			return nil, err
		}
		reqHashes[i] = hash
	}

	if len(input.Commands) == 0 {
		var resp *leapmuxv1.ExecuteLayoutCommandsResponse
		err := e.store.RunInTransaction(ctx, func(tx store.Store) error {
			rev, err := tx.UserSync().GetRev(ctx, input.Owner)
			if err != nil {
				return err
			}
			var acked uint64
			if input.ClientID != "" {
				acked, err = tx.UserSync().GetClientAck(ctx, input.Owner, input.ClientID)
				if err != nil {
					return err
				}
			}
			resp = &leapmuxv1.ExecuteLayoutCommandsResponse{
				Rev:            rev,
				AckedClientSeq: acked,
			}
			return nil
		})
		return resp, err
	}

	unlock := e.lockUser(input.Owner)
	defer unlock()

	var (
		finalResults  []*leapmuxv1.LayoutCommandResult
		finalRev      uint64
		finalAckedSeq uint64
		anyMutated    bool
		hasJournal    bool
		nudgedWorkers []string
	)

	err := e.store.RunInTransaction(ctx, func(tx store.Store) error {
		now := e.clock()
		newRev, err := tx.UserSync().EnsureAndBumpRev(ctx, input.Owner)
		if err != nil {
			return fmt.Errorf("lock user sync head: %w", err)
		}

		// Reset per-attempt state so retryable SQL conflicts never accumulate.
		results := make([]*leapmuxv1.LayoutCommandResult, len(input.Commands))
		pending := make([]bool, len(input.Commands))
		canCloseViewers := input.ArtifactViewers != nil && input.ArtifactViewers.CanCloseArtifactViewers()

		// Step 4 (pre-check): resolve existing idempotency receipts first so
		// replayed/conflicting commands do not mutate state or acquire locks.
		for i, env := range input.Commands {
			receipt, err := tx.CommandReceipts().GetCommandReceipt(ctx, input.Owner, env.GetIdempotencyKey())
			if errors.Is(err, store.ErrNotFound) {
				pending[i] = true
				continue
			}
			if err != nil {
				return fmt.Errorf("read command receipt: %w", err)
			}
			if bytes.Equal(receipt.RequestHash, reqHashes[i]) && receipt.PrincipalID == input.PrincipalID {
				var stored leapmuxv1.LayoutCommandResult
				if err := proto.Unmarshal(receipt.ResponsePayload, &stored); err != nil {
					return fmt.Errorf("decode stored command receipt: %w", err)
				}
				stored.ClientSeq = env.GetClientSeq()
				stored.IdempotencyKey = env.GetIdempotencyKey()
				if !canCloseViewers {
					if c := stored.GetCommitted(); c != nil {
						c.ClosedArtifactPlacements = nil
					}
				}
				results[i] = &stored
				continue
			}
			results[i] = rejectedResult(env, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_IDEMPOTENCY_CONFLICT, "idempotency key already used for a different command or principal")
		}

		execCtx := newBatchExecContext(e, tx, input, newRev, now)

		// Steps 2 & 3: collect affected workspaces and artifact viewers for
		// non-replayed commands, then acquire locks in strict sorted order:
		// user_sync_heads (held) -> sorted workspaces -> sorted artifact_viewer_lifetimes.
		wsIDs, artifactTabIDs, err := execCtx.collectLockTargets(ctx, input.Commands, pending)
		if err != nil {
			return err
		}
		if err := execCtx.lockWorkspacesSorted(ctx, wsIDs); err != nil {
			return err
		}
		if err := execCtx.lockArtifactViewersSorted(ctx, artifactTabIDs); err != nil {
			return err
		}

		// Step 5: execute each newly evaluated command and store its receipt.
		var batchFacts []*leapmuxv1.LayoutEventFact
		mutatedAny := false
		workerNudgeSet := make(map[string]struct{})

		for i, env := range input.Commands {
			if !pending[i] {
				continue
			}
			outcome, err := execCtx.executeOne(ctx, env)
			if err != nil {
				return err
			}
			var res *leapmuxv1.LayoutCommandResult
			if outcome.rejectedReason != leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNSPECIFIED {
				res = rejectedResult(env, outcome.rejectedReason, outcome.rejectedMessage)
			} else {
				mutatedAny = true
				res = &leapmuxv1.LayoutCommandResult{
					ClientSeq:      env.GetClientSeq(),
					IdempotencyKey: env.GetIdempotencyKey(),
					Outcome: &leapmuxv1.LayoutCommandResult_Committed{
						Committed: &leapmuxv1.LayoutCommandCommitted{
							Rev:                      newRev,
							ClosedArtifactPlacements: outcome.closedArtifactPlacements,
						},
					},
				}
				batchFacts = append(batchFacts, outcome.facts...)
				for _, p := range outcome.closedArtifactPlacements {
					if p.GetWorkerId() != "" {
						workerNudgeSet[p.GetWorkerId()] = struct{}{}
					}
				}
			}

			encoded, err := proto.Marshal(res)
			if err != nil {
				return fmt.Errorf("encode command receipt: %w", err)
			}
			if err := tx.CommandReceipts().InsertCommandReceipt(ctx, store.InsertCommandReceiptParams{
				UserID:          input.Owner,
				IdempotencyKey:  env.GetIdempotencyKey(),
				PrincipalID:     input.PrincipalID,
				RequestHash:     reqHashes[i],
				ResponsePayload: encoded,
				ExpiresAt:       now.Add(e.receiptTTL),
			}); err != nil {
				return fmt.Errorf("store command receipt: %w", err)
			}
			results[i] = res
		}

		if len(batchFacts) > 0 {
			payloads, err := MarshalLayoutFacts(batchFacts)
			if err != nil {
				return err
			}
			if err := AppendLayoutEvents(ctx, tx.LayoutEvents(), input.Owner, now.UnixMilli(), payloads, ""); err != nil {
				return fmt.Errorf("append layout events: %w", err)
			}
		}

		// Step 6: advance lane-scoped client ack watermark even if every
		// command was rejected so the caller drops rejected entries cleanly.
		var ackedSeq uint64
		if input.ClientID != "" {
			if maxClientSeq > 0 {
				if err := tx.UserSync().UpsertClientAck(ctx, input.Owner, input.ClientID, maxClientSeq, now); err != nil {
					return fmt.Errorf("upsert client ack: %w", err)
				}
			}
			ackedSeq, err = tx.UserSync().GetClientAck(ctx, input.Owner, input.ClientID)
			if err != nil {
				return fmt.Errorf("read client ack: %w", err)
			}
		}

		finalResults = results
		finalRev = newRev
		finalAckedSeq = ackedSeq
		anyMutated = mutatedAny
		hasJournal = len(batchFacts) > 0
		nudgedWorkers = make([]string, 0, len(workerNudgeSet))
		for wid := range workerNudgeSet {
			nudgedWorkers = append(nudgedWorkers, wid)
		}
		slices.Sort(nudgedWorkers)
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Step 7: publish post-commit notification ONLY when at least one command
	// mutated layout rows.
	if anyMutated && e.broadcaster != nil {
		domains := syncbus.DomainLayout
		if hasJournal {
			domains |= syncbus.DomainLayoutJournal
		}
		e.broadcaster.Publish(input.Owner, syncbus.Notification{
			Rev:             finalRev,
			Domains:         domains,
			OriginClientID:  input.ClientID,
			OriginClientSeq: maxClientSeq,
		})
	}
	if e.reconcileNudger != nil {
		for _, wid := range nudgedWorkers {
			e.reconcileNudger.NudgeReconcile(wid)
		}
	}

	return &leapmuxv1.ExecuteLayoutCommandsResponse{
		Results:        finalResults,
		Rev:            finalRev,
		AckedClientSeq: finalAckedSeq,
	}, nil
}

func rejectedResult(env *leapmuxv1.LayoutCommandEnvelope, reason leapmuxv1.LayoutCommandRejectionReason, msg string) *leapmuxv1.LayoutCommandResult {
	return &leapmuxv1.LayoutCommandResult{
		ClientSeq:      env.GetClientSeq(),
		IdempotencyKey: env.GetIdempotencyKey(),
		Outcome: &leapmuxv1.LayoutCommandResult_Rejected{
			Rejected: &leapmuxv1.LayoutCommandRejected{
				Reason:  reason,
				Message: msg,
			},
		},
	}
}
