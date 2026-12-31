package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const tabAttentionIDBatchSize = 500

func tabAttentionEntityKey(tabType leapmuxv1.TabType, tabID string) string {
	return fmt.Sprintf("%d:%s", tabType, tabID)
}

// lockTabAttention orders the changes of the attention of one tab with their publications. The
// caller runs the returned function after the publication.
func (svc *Service) lockTabAttention(tabType leapmuxv1.TabType, tabID string) (unlock func()) {
	if svc.PrivateEvents == nil {
		return func() {}
	}
	return svc.PrivateEvents.LockEntityPublish(
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ATTENTION,
		tabAttentionEntityKey(tabType, tabID),
	)
}

func isAttentionTabType(tabType leapmuxv1.TabType) bool {
	return tabType == leapmuxv1.TabType_TAB_TYPE_AGENT || tabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL
}

func isValidAttentionKind(kind leapmuxv1.TabAttentionKind) bool {
	switch kind {
	case leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR,
		leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT,
		leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED,
		leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ACTIVITY,
		leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT:
		return true
	default:
		return false
	}
}

func tabAttentionProto(row db.TabAttention) *leapmuxv1.TabAttentionState {
	state := &leapmuxv1.TabAttentionState{
		Tab: &leapmuxv1.TabIdent{
			TabType: row.TabType,
			TabId:   row.TabID,
		},
		AttentionSeq:   uint64(max(row.AttentionSeq, 0)),
		AckSeq:         uint64(max(row.AckSeq, 0)),
		SnoozedByAgent: row.SnoozedByAgent,
	}
	if row.AttentionKind != nil {
		state.Kind = *row.AttentionKind
	}
	if row.ExitCode.Valid {
		state.ExitCode = new(int32(row.ExitCode.Int64))
	}
	if row.OccurredAt.Valid {
		state.OccurredAtMs = row.OccurredAt.Time.UnixMilli()
	}
	if row.SnoozedUntil.Valid {
		state.SnoozedUntilMs = new(row.SnoozedUntil.Time.UnixMilli())
	}
	return state
}

// RecordTabAttention durably records a Needs Attention event for an open agent
// or terminal tab in SQLite and publishes the updated TabAttentionState to
// PrivateEvents. Quake terminals are ignored because they have no persistent
// tab row.
func (svc *Service) RecordTabAttention(
	ctx context.Context,
	tabType leapmuxv1.TabType,
	tabID string,
	kind leapmuxv1.TabAttentionKind,
	exitCode *int32,
) {
	if !svc.takesTabAttention(tabType, tabID, kind) {
		return
	}
	unlock := svc.lockTabAttention(tabType, tabID)
	recorded := svc.recordTabAttentionLocked(ctx, tabType, tabID, kind, exitCode)
	unlock()
	if recorded {
		svc.notifyTabAttention(tabID, kind)
	}
}

// takesTabAttention reports whether a tab can hold an entry of this kind.
func (svc *Service) takesTabAttention(tabType leapmuxv1.TabType, tabID string, kind leapmuxv1.TabAttentionKind) bool {
	if svc == nil || svc.Queries == nil || tabID == "" || !isAttentionTabType(tabType) || !isValidAttentionKind(kind) {
		return false
	}
	return tabType != leapmuxv1.TabType_TAB_TYPE_TERMINAL || svc.QuakeTerminals == nil || !svc.QuakeTerminals.Has(tabID)
}

func (svc *Service) recordTabAttentionLocked(
	ctx context.Context,
	tabType leapmuxv1.TabType,
	tabID string,
	kind leapmuxv1.TabAttentionKind,
	exitCode *int32,
) bool {
	now := svc.Clock.Now()
	var nullExitCode sql.NullInt64
	if exitCode != nil {
		nullExitCode = sql.NullInt64{Int64: int64(*exitCode), Valid: true}
	}
	kindCopy := kind
	row, err := svc.Queries.UpsertTabAttention(ctx, db.UpsertTabAttentionParams{
		TabID:         tabID,
		TabType:       tabType,
		AttentionKind: &kindCopy,
		ExitCode:      nullExitCode,
		OccurredAt:    sqltime.SQLiteNullTimeOf(now),
		UpdatedAt:     sqltime.NewSQLiteTime(now),
	})
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to record tab attention", "tab_type", tabType, "tab_id", tabID, "kind", kind, "error", err)
		}
		return false
	}
	if svc.PrivateEvents != nil {
		svc.PrivateEvents.PublishTabAttention(svc.agentPublicationOwner(tabID), tabAttentionProto(row))
	}
	return true
}

// reconcileInputTabAttention serializes under WORKER_STATE_DOMAIN_ATTENTION and
// checks pending control requests once:
//   - When at least one control request is pending and requested is true, it
//     records TAB_ATTENTION_KIND_INPUT.
//   - When no control request remains pending, it acknowledges an unacked
//     TAB_ATTENTION_KIND_INPUT row while leaving higher-severity unacked rows
//     (ERROR, EXIT, COMPLETED, ACTIVITY) untouched.
func (svc *Service) reconcileInputTabAttention(ctx context.Context, agentID string, requested bool) {
	if svc == nil || svc.Queries == nil || svc.Output == nil || agentID == "" {
		return
	}
	defer svc.lockTabAttention(leapmuxv1.TabType_TAB_TYPE_AGENT, agentID)()
	hasPending, err := svc.Output.HasPendingControlRequests(ctx, agentID)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to check pending control requests before reconciling input attention", "agent_id", agentID, "error", err)
		}
		return
	}
	if hasPending {
		if requested {
			svc.recordTabAttentionLocked(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT, nil)
		}
		return
	}
	svc.acknowledgeTabAttentionLocked(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, func(kind leapmuxv1.TabAttentionKind) bool {
		return kind == leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT
	})
}

// acknowledgeTabAttention acknowledges the present entry of a tab, whatever it says.
func (svc *Service) acknowledgeTabAttention(ctx context.Context, tabType leapmuxv1.TabType, tabID string) {
	defer svc.lockTabAttention(tabType, tabID)()
	svc.acknowledgeTabAttentionLocked(ctx, tabType, tabID, func(leapmuxv1.TabAttentionKind) bool { return true })
}

// acknowledgeTabAttentionLocked acknowledges the present entry of a tab when matches accepts its kind, and publishes
// the state. The caller holds the lock of lockTabAttention.
func (svc *Service) acknowledgeTabAttentionLocked(ctx context.Context, tabType leapmuxv1.TabType, tabID string, matches func(leapmuxv1.TabAttentionKind) bool) {
	row, err := svc.Queries.GetTabAttention(ctx, db.GetTabAttentionParams{TabID: tabID, TabType: tabType})
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to read tab attention before acknowledging it", "tab_type", tabType, "tab_id", tabID, "error", err)
		}
		return
	}
	if row.AttentionSeq <= row.AckSeq || row.AttentionKind == nil || !matches(*row.AttentionKind) {
		return
	}
	updated, err := svc.Queries.AckTabAttention(ctx, db.AckTabAttentionParams{
		ThroughSeq: row.AttentionSeq,
		UpdatedAt:  sqltime.NewSQLiteTime(svc.Clock.Now()),
		TabID:      tabID,
		TabType:    tabType,
	})
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			slog.Warn("failed to acknowledge tab attention", "tab_type", tabType, "tab_id", tabID, "error", err)
		}
		return
	}
	if svc.PrivateEvents != nil {
		svc.PrivateEvents.PublishTabAttention(svc.agentPublicationOwner(tabID), tabAttentionProto(updated))
	}
}

// ClearTabAttention deletes any tab_attention row for a closing agent or
// terminal tab and publishes a cleared TabAttentionState (attention_seq ==
// ack_seq) so subscribed clients clear badges immediately.
func (svc *Service) ClearTabAttention(ctx context.Context, tabType leapmuxv1.TabType, tabID string) {
	if svc == nil || svc.Queries == nil || tabID == "" || !isAttentionTabType(tabType) {
		return
	}
	defer svc.lockTabAttention(tabType, tabID)()
	existing, err := svc.Queries.DeleteTabAttentionReturning(ctx, db.DeleteTabAttentionReturningParams{
		TabID:   tabID,
		TabType: tabType,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to delete tab attention", "tab_type", tabType, "tab_id", tabID, "error", err)
		}
		return
	}
	if svc.PrivateEvents != nil {
		seq := uint64(max(existing.AttentionSeq, 0))
		svc.PrivateEvents.PublishTabAttention(svc.RegisteredBy(), &leapmuxv1.TabAttentionState{
			Tab: &leapmuxv1.TabIdent{
				TabType: tabType,
				TabId:   tabID,
			},
			AttentionSeq: seq,
			AckSeq:       seq,
		})
	}
}

// SnapshotTabAttention loads tab_attention rows for all provided open agent and
// terminal IDs, including already-acknowledged rows where ack_seq ==
// attention_seq so reconnecting clients reconcile badges cleared on another
// device and prune persisted pending acks.
func (svc *Service) SnapshotTabAttention(
	ctx context.Context,
	openAgentIDs []string,
	openTerminalIDs []string,
) ([]*leapmuxv1.TabAttentionState, error) {
	if svc == nil || svc.Queries == nil {
		return nil, nil
	}
	agentSet := make(map[string]struct{}, len(openAgentIDs))
	terminalSet := make(map[string]struct{}, len(openTerminalIDs))
	allIDs := make([]string, 0, len(openAgentIDs)+len(openTerminalIDs))
	for _, id := range openAgentIDs {
		if id == "" {
			continue
		}
		if _, dup := agentSet[id]; dup {
			continue
		}
		agentSet[id] = struct{}{}
		allIDs = append(allIDs, id)
	}
	for _, id := range openTerminalIDs {
		if id == "" {
			continue
		}
		if _, dup := terminalSet[id]; dup {
			continue
		}
		terminalSet[id] = struct{}{}
		if _, inAgents := agentSet[id]; !inAgents {
			allIDs = append(allIDs, id)
		}
	}
	if len(allIDs) == 0 {
		return nil, nil
	}
	var items []*leapmuxv1.TabAttentionState
	for start := 0; start < len(allIDs); start += tabAttentionIDBatchSize {
		end := min(start+tabAttentionIDBatchSize, len(allIDs))
		rows, err := svc.Queries.ListTabAttentionByIDs(ctx, allIDs[start:end])
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			switch row.TabType {
			case leapmuxv1.TabType_TAB_TYPE_AGENT:
				if _, ok := agentSet[row.TabID]; !ok {
					continue
				}
			case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
				if _, ok := terminalSet[row.TabID]; !ok {
					continue
				}
			default:
				continue
			}
			items = append(items, tabAttentionProto(row))
		}
	}
	return items, nil
}

// mayChangeTabAttention reports whether the caller may acknowledge or snooze the attention of a
// tab through throughSeq. It answers the refusal itself.
func (svc *Service) mayChangeTabAttention(
	ctx context.Context,
	caller channel.Caller,
	tab *leapmuxv1.TabIdent,
	throughSeq uint64,
	sender channel.ResponseWriter,
) bool {
	tabType := tab.GetTabType()
	tabID := tab.GetTabId()
	if tabID == "" {
		sendInvalidArgument(sender, "tab is required")
		return false
	}
	if !isAttentionTabType(tabType) {
		sendInvalidArgument(sender, "tab_type must be AGENT or TERMINAL")
		return false
	}
	if throughSeq == 0 || throughSeq > math.MaxInt64 {
		sendInvalidArgument(sender, "through_seq must be between 1 and math.MaxInt64")
		return false
	}

	kind, scope := "agent", leapmuxv1.Scope_SCOPE_AGENT_WRITE
	if tabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL {
		kind, scope = "terminal", leapmuxv1.Scope_SCOPE_TERMINAL_WRITE
	}
	if !caller.Allows(scope) {
		sendPermissionDenied(sender, fmt.Sprintf("changing the attention of %s tabs requires %s:write", kind, kind))
		return false
	}
	var closed sqltime.SQLiteNullTime
	var archived bool
	var err error
	if tabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL {
		var row db.Terminal
		row, err = svc.Queries.GetTerminal(ctx, tabID)
		closed, archived = row.ClosedAt, row.WorkspaceArchived
	} else {
		var row db.Agent
		row, err = svc.Queries.GetAgentByID(ctx, tabID)
		closed, archived = row.ClosedAt, row.WorkspaceArchived
	}
	if errors.Is(err, sql.ErrNoRows) || (err == nil && closed.Valid) {
		sendNotFoundError(sender, kind+" not found")
		return false
	}
	if err != nil {
		slog.Error("failed to look up the tab of an attention change", "tab_type", tabType, "tab_id", tabID, "error", err)
		sendInternalError(sender, "failed to look up "+kind)
		return false
	}
	return !refuseArchivedWrite(sender, scope, archived, kind)
}

// handleAckTabAttention acknowledges Needs Attention through through_seq for an
// open, non-archived agent or terminal tab and broadcasts the updated
// TabAttentionState to PrivateEvents.
func (svc *Service) handleAckTabAttention(
	ctx context.Context,
	caller channel.Caller,
	r *leapmuxv1.AckTabAttentionRequest,
	sender channel.ResponseWriter,
) {
	tabType, tabID := r.GetTab().GetTabType(), r.GetTab().GetTabId()
	throughSeq := r.GetThroughSeq()
	if !svc.mayChangeTabAttention(ctx, caller, r.GetTab(), throughSeq, sender) {
		return
	}

	defer svc.lockTabAttention(tabType, tabID)()

	updated, err := svc.Queries.AckTabAttention(ctx, db.AckTabAttentionParams{
		ThroughSeq: int64(throughSeq),
		UpdatedAt:  sqltime.NewSQLiteTime(svc.Clock.Now()),
		TabID:      tabID,
		TabType:    tabType,
	})
	if errors.Is(err, sql.ErrNoRows) {
		sendProtoResponse(sender, &leapmuxv1.AckTabAttentionResponse{
			State: &leapmuxv1.TabAttentionState{
				Tab: &leapmuxv1.TabIdent{TabType: tabType, TabId: tabID},
			},
		})
		return
	}
	if err != nil {
		slog.Error("failed to acknowledge tab attention", "tab_type", tabType, "tab_id", tabID, "error", err)
		sendInternalError(sender, "failed to acknowledge tab attention")
		return
	}
	state := tabAttentionProto(updated)
	if svc.PrivateEvents != nil {
		svc.PrivateEvents.PublishTabAttention(caller.UserID, state)
	}
	sendProtoResponse(sender, &leapmuxv1.AckTabAttentionResponse{State: state})
}

// handleListTabAttention returns tab_attention rows for open tabs visible to
// the caller's read scopes (agent:read and/or terminal:read).
func (svc *Service) handleListTabAttention(
	ctx context.Context,
	caller channel.Caller,
	r *leapmuxv1.ListTabAttentionRequest,
	sender channel.ResponseWriter,
) {
	var filterSet map[string]struct{}
	if reqIDs := r.GetTabIds(); len(reqIDs) > 0 {
		filterSet = make(map[string]struct{}, len(reqIDs))
		for _, id := range reqIDs {
			if id != "" {
				filterSet[id] = struct{}{}
			}
		}
	}

	var openAgentIDs []string
	if caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_READ) {
		ids, err := svc.Queries.ListAllOpenAgentIDs(ctx)
		if err != nil {
			slog.Error("failed to list open agents for attention query", "error", err)
			sendInternalError(sender, "failed to list tab attention")
			return
		}
		openAgentIDs = filterTabIDs(ids, filterSet)
	}

	var openTerminalIDs []string
	if caller.Allows(leapmuxv1.Scope_SCOPE_TERMINAL_READ) {
		ids, err := svc.Queries.ListAllOpenTerminalIDs(ctx)
		if err != nil {
			slog.Error("failed to list open terminals for attention query", "error", err)
			sendInternalError(sender, "failed to list tab attention")
			return
		}
		openTerminalIDs = filterTabIDs(ids, filterSet)
	}

	items, err := svc.SnapshotTabAttention(ctx, openAgentIDs, openTerminalIDs)
	if err != nil {
		slog.Error("failed to read tab attention rows", "error", err)
		sendInternalError(sender, "failed to list tab attention")
		return
	}
	sendProtoResponse(sender, &leapmuxv1.ListTabAttentionResponse{Items: items})
}

func filterTabIDs(ids []string, allow map[string]struct{}) []string {
	if allow == nil {
		return ids
	}
	out := make([]string, 0, min(len(ids), len(allow)))
	for _, id := range ids {
		if _, ok := allow[id]; ok {
			out = append(out, id)
		}
	}
	return out
}
