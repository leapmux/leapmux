package layout

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"maps"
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

// ReconcileNudger wakes a connected Worker's orphan reconciler after a layout
// command closed one of its tabs.
type ReconcileNudger interface {
	NudgeReconcile(workerID string)
}

// ExecuteInput carries the authenticated caller context and command batch for
// Engine.ExecuteCommands.
type ExecuteInput struct {
	Owner                   userid.UserID
	PrincipalID             string
	ClientID                string
	Commands                []*leapmuxv1.LayoutCommandEnvelope
	WorkerScope             func(string) bool
	CanEditCheckoutPins     bool
	CanArrangeSidebar       bool
	WorkerRetired           func(ctx context.Context, tx store.Store, workerID string) (bool, error)
	TabCloseScopeAllowed    func(tabType leapmuxv1.TabType) bool
	CanCloseArtifactViewers bool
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

// WithLogger overrides the Engine's audit logger (defaults to slog.Default()).
func WithLogger(logger *slog.Logger) EngineOption {
	return func(e *Engine) {
		if logger != nil {
			e.logger = logger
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
	logger          *slog.Logger
	reconcileNudger ReconcileNudger
	presence        *PresenceTracker
	presenceOpts    []PresenceOption
	receiptTTL      time.Duration
	// Striped local contention-reducer mutex per user; never caches state.
	userLocks [userLockStripes]sync.Mutex
	// onUserLockContention lets tests observe an attempted lock while a commit is held.
	onUserLockContention func()
}

// NewEngine creates a stateless SQL-backed layout Engine.
func NewEngine(st store.Store, broadcaster syncbus.SyncBroadcaster, authChecker AuthChecker, opts ...EngineOption) *Engine {
	e := &Engine{
		store:       st,
		broadcaster: broadcaster,
		authChecker: authChecker,
		clock:       time.Now,
		logger:      slog.Default(),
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
	mu := &e.userLocks[idx]
	if e.onUserLockContention != nil {
		if mu.TryLock() {
			return mu.Unlock
		}
		e.onUserLockContention()
	}
	mu.Lock()
	return mu.Unlock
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

// layoutTxResult describes post-commit side effects requested by a user-layout
// transaction callback passed to runUserLayoutTx.
type layoutTxResult struct {
	domains       syncbus.DomainMask
	nudgedWorkers []string
}

// runUserLayoutTx serializes per-user layout mutations in strict lock order
// (user_sync_heads -> workspaces -> artifact_viewer_lifetimes), advancing
// user_sync_heads.rev and publishing to SyncBroadcaster only when fn reports
// non-zero mutated domains.
func (e *Engine) runUserLayoutTx(
	ctx context.Context,
	owner userid.UserID,
	fn func(tx store.Store, now time.Time, curRev, nextRev uint64) (layoutTxResult, error),
) (uint64, error) {
	unlock := e.lockUser(owner)
	defer unlock()

	var (
		finalRev  uint64
		committed layoutTxResult
	)
	err := e.store.RunInTransaction(ctx, func(tx store.Store) error {
		now := e.clock()
		curRev, err := tx.UserSync().EnsureAndLockRev(ctx, owner)
		if err != nil {
			return fmt.Errorf("lock user sync head: %w", err)
		}
		finalRev = curRev
		committed = layoutTxResult{}

		res, err := fn(tx, now, curRev, curRev+1)
		if err != nil {
			return err
		}
		if res.domains != 0 {
			bumped, err := tx.UserSync().EnsureAndBumpRev(ctx, owner)
			if err != nil {
				return fmt.Errorf("bump user sync head: %w", err)
			}
			if res.domains&syncbus.DomainLayout != 0 {
				if err := tx.UserSync().MarkLayoutRev(ctx, owner); err != nil {
					return fmt.Errorf("mark layout revision: %w", err)
				}
			}
			finalRev = bumped
			committed = res
		} else if len(res.nudgedWorkers) > 0 {
			committed.nudgedWorkers = res.nudgedWorkers
		}
		return nil
	})
	if err != nil {
		return 0, err
	}

	if committed.domains != 0 && e.broadcaster != nil {
		e.broadcaster.Publish(owner, syncbus.Notification{
			Rev:     finalRev,
			Domains: committed.domains,
		})
	}
	if e.reconcileNudger != nil {
		for _, wid := range committed.nudgedWorkers {
			e.reconcileNudger.NudgeReconcile(wid)
		}
	}
	return finalRev, nil
}

// BuildSnapshotFromTx reads a consistent LayoutStateSnapshot inside an active
// transaction for the caller's already-authorized workspaceIDs.
func BuildSnapshotFromTx(ctx context.Context, tx store.Store, owner userid.UserID, workspaceIDs []string) (*leapmuxv1.LayoutStateSnapshot, error) {
	rev, err := tx.UserSync().EnsureAndLockRev(ctx, owner)
	if err != nil {
		return nil, fmt.Errorf("read sync rev: %w", err)
	}
	if len(workspaceIDs) == 0 {
		return &leapmuxv1.LayoutStateSnapshot{
			UserId: owner.String(),
			Rev:    rev,
		}, nil
	}
	workspaces, err := tx.Workspaces().ListByIDs(ctx, workspaceIDs)
	if err != nil {
		return nil, fmt.Errorf("list snapshot workspaces: %w", err)
	}
	return BuildSnapshotWithPreloaded(ctx, tx, owner, rev, workspaces)
}

// BuildSnapshotWithPreloaded builds a LayoutStateSnapshot inside an active
// transaction using already-fetched sync rev and workspace rows so callers
// that already read those rows do not issue duplicate queries.
func BuildSnapshotWithPreloaded(ctx context.Context, tx store.Store, owner userid.UserID, rev uint64, workspaces []store.Workspace) (*leapmuxv1.LayoutStateSnapshot, error) {
	snap := &leapmuxv1.LayoutStateSnapshot{
		UserId: owner.String(),
		Rev:    rev,
	}
	if len(workspaces) == 0 {
		return snap, nil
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

	ranks, err := layoutStore.ListLocationRanksByWorkspaces(ctx, owner, allowedIDs)
	if err != nil {
		return nil, fmt.Errorf("list sidebar locations: %w", err)
	}
	ranksByWS := make(map[string][]*leapmuxv1.SidebarLocationRank)
	for _, rank := range ranks {
		ranksByWS[rank.WorkspaceID] = append(ranksByWS[rank.WorkspaceID], &leapmuxv1.SidebarLocationRank{WorkerId: rank.WorkerID, LocationId: rank.LocationID})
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
			WorkspaceId:       ws.ID,
			RootNodeId:        ws.RootNodeID,
			Pins:              pinsByWS[ws.ID],
			LocationsArranged: ws.LocationsArranged,
			LocationRanks:     ranksByWS[ws.ID],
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

	var (
		finalResults  []*leapmuxv1.LayoutCommandResult
		finalAckedSeq uint64
		auditOrphans  []orphanTabCloseAudit
	)

	keys := make([]string, len(input.Commands))
	for i, env := range input.Commands {
		keys[i] = env.GetIdempotencyKey()
	}

	finalRev, err := e.runUserLayoutTx(ctx, input.Owner, func(tx store.Store, now time.Time, curRev uint64, nextRev uint64) (layoutTxResult, error) {
		// Reset per-attempt state so retryable SQL conflicts never accumulate.
		results := make([]*leapmuxv1.LayoutCommandResult, len(input.Commands))
		pending := make([]bool, len(input.Commands))
		pendingCount := 0
		canCloseViewers := input.CanCloseArtifactViewers

		// Step 4 (pre-check): batch-read existing idempotency receipts so
		// replayed/conflicting commands do not mutate state or acquire locks.
		existingReceipts, err := tx.CommandReceipts().ListCommandReceiptsByKeys(ctx, input.Owner, keys)
		if err != nil {
			return layoutTxResult{}, fmt.Errorf("read command receipts: %w", err)
		}
		receiptByKey := make(map[string]store.CommandReceipt, len(existingReceipts))
		for _, r := range existingReceipts {
			receiptByKey[r.IdempotencyKey] = r
		}

		for i, env := range input.Commands {
			receipt, found := receiptByKey[env.GetIdempotencyKey()]
			if !found {
				pending[i] = true
				pendingCount++
				continue
			}
			if bytes.Equal(receipt.RequestHash, reqHashes[i]) && receipt.PrincipalID == input.PrincipalID {
				var stored leapmuxv1.LayoutCommandResult
				if err := proto.Unmarshal(receipt.ResponsePayload, &stored); err != nil {
					return layoutTxResult{}, fmt.Errorf("decode stored command receipt: %w", err)
				}
				stored.ClientSeq = env.GetClientSeq()
				stored.IdempotencyKey = env.GetIdempotencyKey()
				if !canCloseViewers {
					if c := stored.GetCommitted(); c != nil {
						c.ClosedArtifactPlacements = nil
					}
				}
				if effects := stored.GetCommitted().GetEffects(); effects.GetLocationOrder() != nil {
					if !input.CanArrangeSidebar || slices.ContainsFunc(effects.LocationOrder.Locations, func(rank *leapmuxv1.SidebarLocationRank) bool {
						return input.WorkerScope != nil && !input.WorkerScope(rank.WorkerId)
					}) {
						effects.LocationOrder = nil
					}
				}
				results[i] = &stored
				continue
			}
			results[i] = rejectedResult(env, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_IDEMPOTENCY_CONFLICT, "idempotency key already used for a different command or principal")
		}

		var (
			batchFacts     []*leapmuxv1.LayoutEventFact
			mutatedAny     bool
			workerNudgeSet = make(map[string]struct{})
			attemptAudits  []orphanTabCloseAudit
		)

		if pendingCount > 0 {
			execCtx := newBatchExecContext(e, tx, input, nextRev, now)

			// Steps 2 & 3: collect affected workspaces and artifact viewers for
			// non-replayed commands, then acquire locks in strict sorted order:
			// user_sync_heads (held) -> sorted workspaces -> sorted artifact_viewer_lifetimes.
			wsIDs, artifactTabIDs, invalidReferences, err := execCtx.collectLockTargets(ctx, input.Commands, pending)
			if err != nil {
				return layoutTxResult{}, err
			}
			if err := execCtx.lockWorkspacesSorted(ctx, wsIDs); err != nil {
				return layoutTxResult{}, err
			}
			if err := execCtx.lockArtifactViewersSorted(ctx, artifactTabIDs); err != nil {
				return layoutTxResult{}, err
			}

			previous, err := tx.UserSync().GetLastLayoutRev(ctx, input.Owner)
			if err != nil {
				return layoutTxResult{}, fmt.Errorf("read previous layout revision: %w", err)
			}
			var orderSeq uint64
			if input.ClientID != "" {
				for i, env := range input.Commands {
					if pending[i] && relativeOrder(env) {
						orderSeq, err = tx.UserSync().GetClientAck(ctx, input.Owner, input.ClientID)
						if err != nil {
							return layoutTxResult{}, err
						}
						break
					}
				}
			}
			stamps := make(map[string]uint64)
			changedArchives := make(map[string]struct{})
			// Defer receipt storage until every result shares the actual commit revision.
			for i, env := range input.Commands {
				if !pending[i] {
					continue
				}
				var outcome cmdOutcome
				if input.ClientID != "" && relativeOrder(env) && env.ClientSeq <= orderSeq {
					outcome = orderChanged()
				} else {
					if relativeOrder(env) {
						orderSeq = env.ClientSeq
					}
					if rejected, invalid := invalidReferences[i]; invalid {
						outcome = rejected
					} else {
						outcome, err = execCtx.executeOne(ctx, env)
					}
				}
				if err != nil {
					return layoutTxResult{}, err
				}
				var res *leapmuxv1.LayoutCommandResult
				if outcome.rejectedReason != leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNSPECIFIED {
					res = rejectedResult(env, outcome.rejectedReason, outcome.rejectedMessage)
				} else {
					mutatedAny = mutatedAny || !outcome.unchanged
					var previousArchive *uint64
					if ws := outcome.orderWorkspaceID; ws != "" && execCtx.archivedWS[ws] {
						stamp, ok := stamps[ws]
						if !ok {
							item, err := tx.WorkspaceSectionItems().Get(ctx, store.GetWorkspaceSectionItemParams{UserID: input.Owner, WorkspaceID: ws})
							if err != nil {
								return layoutTxResult{}, err
							}
							stamp = item.ArchivedLayoutRev
							stamps[ws] = stamp
						}
						previousArchive = &stamp
						if !outcome.unchanged {
							changedArchives[ws] = struct{}{}
						}
					}
					res = &leapmuxv1.LayoutCommandResult{
						ClientSeq:      env.GetClientSeq(),
						IdempotencyKey: env.GetIdempotencyKey(),
						Outcome: &leapmuxv1.LayoutCommandResult_Committed{
							Committed: &leapmuxv1.LayoutCommandCommitted{
								Rev:                       curRev,
								PreviousLayoutRev:         previous,
								PreviousArchivedLayoutRev: previousArchive,
								Effects:                   outcome.effects,
								MovedTabPosition:          outcome.movedTabPosition,
								DetachedLinkCount:         outcome.detachedLinkCount,
								ClosedArtifactPlacements:  outcome.closedArtifactPlacements,
								Unchanged:                 outcome.unchanged,
							},
						},
					}
					batchFacts = append(batchFacts, outcome.facts...)
					// The call that closes a tab on its Worker can fail. The Worker then
					// learns about the close from its reconciler only. A move to another
					// workspace has no call to the Worker at all.
					for _, t := range outcome.nudgedTabs {
						if t.WorkerID != "" {
							workerNudgeSet[t.WorkerID] = struct{}{}
						}
					}
					for _, t := range outcome.lostWorkerClosedTabs {
						attemptAudits = append(attemptAudits, orphanTabCloseAudit{
							tab:            t,
							idempotencyKey: env.GetIdempotencyKey(),
						})
					}
				}

				results[i] = res
			}
			if err := markArchivedLayouts(ctx, tx, input.Owner, changedArchives, nextRev); err != nil {
				return layoutTxResult{}, err
			}
			for i, env := range input.Commands {
				if !pending[i] {
					continue
				}
				res := results[i]
				if committed := res.GetCommitted(); mutatedAny && committed != nil {
					committed.Rev = nextRev
				}
				encoded, err := proto.Marshal(res)
				if err != nil {
					return layoutTxResult{}, fmt.Errorf("encode command receipt: %w", err)
				}
				if err := tx.CommandReceipts().InsertCommandReceipt(ctx, store.InsertCommandReceiptParams{
					UserID:          input.Owner,
					IdempotencyKey:  env.GetIdempotencyKey(),
					PrincipalID:     input.PrincipalID,
					RequestHash:     reqHashes[i],
					ResponsePayload: encoded,
					ExpiresAt:       now.Add(e.receiptTTL),
				}); err != nil {
					return layoutTxResult{}, fmt.Errorf("store command receipt: %w", err)
				}
			}

			if len(batchFacts) > 0 {
				payloads, err := MarshalLayoutFacts(batchFacts)
				if err != nil {
					return layoutTxResult{}, err
				}
				if err := AppendLayoutEvents(ctx, tx.LayoutEvents(), input.Owner, now.UnixMilli(), payloads, ""); err != nil {
					return layoutTxResult{}, fmt.Errorf("append layout events: %w", err)
				}
			}
		}

		// Step 6: advance lane-scoped client ack watermark even if every
		// command was rejected so the caller drops rejected entries cleanly.
		var ackedSeq uint64
		if input.ClientID != "" {
			if maxClientSeq > 0 {
				if err := tx.UserSync().UpsertClientAck(ctx, input.Owner, input.ClientID, maxClientSeq, now); err != nil {
					return layoutTxResult{}, fmt.Errorf("upsert client ack: %w", err)
				}
			}
			ackedSeq, err = tx.UserSync().GetClientAck(ctx, input.Owner, input.ClientID)
			if err != nil {
				return layoutTxResult{}, fmt.Errorf("read client ack: %w", err)
			}
		}

		finalResults = results
		finalAckedSeq = ackedSeq
		auditOrphans = attemptAudits

		var txRes layoutTxResult
		if mutatedAny {
			txRes.domains = syncbus.DomainLayout
			if len(batchFacts) > 0 {
				txRes.domains |= syncbus.DomainLayoutJournal
			}
		}
		if len(workerNudgeSet) > 0 {
			txRes.nudgedWorkers = make([]string, 0, len(workerNudgeSet))
			for wid := range workerNudgeSet {
				txRes.nudgedWorkers = append(txRes.nudgedWorkers, wid)
			}
			slices.Sort(txRes.nudgedWorkers)
		}
		return txRes, nil
	})
	if err != nil {
		return nil, err
	}

	if e.logger != nil {
		for _, a := range auditOrphans {
			e.logger.Warn("layout: orphan tab closed (worker inaccessible to principal)",
				"user_id", input.Owner.String(),
				"workspace_id", a.tab.WorkspaceID,
				"tab_id", a.tab.TabID,
				"tab_type", a.tab.TabType.String(),
				"worker_id", a.tab.WorkerID,
				"principal_id", input.PrincipalID,
				"idempotency_key", a.idempotencyKey,
			)
		}
	}

	return &leapmuxv1.ExecuteLayoutCommandsResponse{
		Results:        finalResults,
		Rev:            finalRev,
		AckedClientSeq: finalAckedSeq,
	}, nil
}

type orphanTabCloseAudit struct {
	tab            store.LayoutTab
	idempotencyKey string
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

// markArchivedLayouts invalidates only the loaded archives whose layout changed.
// The user revision lock keeps membership stable until commit.
func markArchivedLayouts(ctx context.Context, tx store.Store, owner userid.UserID, workspaces map[string]struct{}, rev uint64) error {
	for _, ws := range slices.Sorted(maps.Keys(workspaces)) {
		archived, err := workspaceArchived(ctx, tx, owner, ws)
		if err != nil {
			return err
		}
		if !archived {
			continue
		}
		n, err := tx.WorkspaceSectionItems().SetArchivedLayoutRev(ctx, owner, ws, rev)
		if err != nil {
			return fmt.Errorf("mark archived layout: %w", err)
		}
		if n != 1 {
			return errors.New("missing archived workspace placement")
		}
	}
	return nil
}
