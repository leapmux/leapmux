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
		AttentionSeq: uint64(max(row.AttentionSeq, 0)),
		AckSeq:       uint64(max(row.AckSeq, 0)),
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
	if svc == nil || svc.Queries == nil || tabID == "" || !isAttentionTabType(tabType) || !isValidAttentionKind(kind) {
		return
	}
	if tabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL && svc.QuakeTerminals != nil && svc.QuakeTerminals.Has(tabID) {
		return
	}
	if svc.PrivateEvents != nil {
		unlock := svc.PrivateEvents.LockEntityPublish(
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ATTENTION,
			tabAttentionEntityKey(tabType, tabID),
		)
		defer unlock()
	}
	svc.recordTabAttentionLocked(ctx, tabType, tabID, kind, exitCode)
}

func (svc *Service) recordTabAttentionLocked(
	ctx context.Context,
	tabType leapmuxv1.TabType,
	tabID string,
	kind leapmuxv1.TabAttentionKind,
	exitCode *int32,
) {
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
		return
	}
	if svc.PrivateEvents != nil {
		svc.PrivateEvents.PublishTabAttention(svc.agentPublicationOwner(tabID), tabAttentionProto(row))
	}
}

// withAgentAttentionPendingCheck serializes under WORKER_STATE_DOMAIN_ATTENTION,
// checks whether agentID currently has any pending control requests, and runs fn
// while holding the entity publish lock.
func (svc *Service) withAgentAttentionPendingCheck(ctx context.Context, agentID, action string, fn func(hasPending bool)) {
	if svc == nil || svc.Queries == nil || svc.Output == nil || agentID == "" {
		return
	}
	if svc.PrivateEvents != nil {
		unlock := svc.PrivateEvents.LockEntityPublish(
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ATTENTION,
			tabAttentionEntityKey(leapmuxv1.TabType_TAB_TYPE_AGENT, agentID),
		)
		defer unlock()
	}
	hasPending, err := svc.Output.HasPendingControlRequests(ctx, agentID)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("failed to check pending control requests before "+action, "agent_id", agentID, "error", err)
		}
		return
	}
	fn(hasPending)
}

// recordInputTabAttentionIfPending records TAB_ATTENTION_KIND_INPUT for agentID
// only while at least one control request is still pending. Serializing under
// WORKER_STATE_DOMAIN_ATTENTION with ackInputTabAttentionIfClear prevents a
// fast concurrent cancel or answer from leaving a stale INPUT row behind.
func (svc *Service) recordInputTabAttentionIfPending(ctx context.Context, agentID string) {
	svc.withAgentAttentionPendingCheck(ctx, agentID, "recording input attention", func(hasPending bool) {
		if !hasPending {
			return
		}
		svc.recordTabAttentionLocked(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT, nil)
	})
}

// ackInputTabAttentionIfClear acknowledges an unacked TAB_ATTENTION_KIND_INPUT
// row once agentID has no remaining pending control requests. Higher-severity
// unacked rows (ERROR, EXIT, COMPLETED, ACTIVITY) stay untouched.
func (svc *Service) ackInputTabAttentionIfClear(ctx context.Context, agentID string) {
	svc.withAgentAttentionPendingCheck(ctx, agentID, "acking input attention", func(hasPending bool) {
		if hasPending {
			return
		}
		row, err := svc.Queries.GetTabAttention(ctx, db.GetTabAttentionParams{
			TabID:   agentID,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return
		}
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("failed to read tab attention before acking cleared input", "agent_id", agentID, "error", err)
			}
			return
		}
		if row.AttentionSeq <= row.AckSeq || row.AttentionKind == nil || *row.AttentionKind != leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT {
			return
		}
		updated, err := svc.Queries.AckTabAttention(ctx, db.AckTabAttentionParams{
			ThroughSeq: row.AttentionSeq,
			UpdatedAt:  sqltime.NewSQLiteTime(svc.Clock.Now()),
			TabID:      agentID,
			TabType:    leapmuxv1.TabType_TAB_TYPE_AGENT,
		})
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
				slog.Warn("failed to ack cleared input tab attention", "agent_id", agentID, "error", err)
			}
			return
		}
		if svc.PrivateEvents != nil {
			svc.PrivateEvents.PublishTabAttention(svc.agentPublicationOwner(agentID), tabAttentionProto(updated))
		}
	})
}

// ClearTabAttention deletes any tab_attention row for a closing agent or
// terminal tab and publishes a cleared TabAttentionState (attention_seq ==
// ack_seq) so subscribed clients clear badges immediately.
func (svc *Service) ClearTabAttention(ctx context.Context, tabType leapmuxv1.TabType, tabID string) {
	if svc == nil || svc.Queries == nil || tabID == "" || !isAttentionTabType(tabType) {
		return
	}
	if svc.PrivateEvents != nil {
		unlock := svc.PrivateEvents.LockEntityPublish(
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ATTENTION,
			tabAttentionEntityKey(tabType, tabID),
		)
		defer unlock()
	}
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

// handleAckTabAttention acknowledges Needs Attention through through_seq for an
// open, non-archived agent or terminal tab and broadcasts the updated
// TabAttentionState to PrivateEvents.
func (svc *Service) handleAckTabAttention(
	ctx context.Context,
	caller channel.Caller,
	r *leapmuxv1.AckTabAttentionRequest,
	sender channel.ResponseWriter,
) {
	tab := r.GetTab()
	tabType := tab.GetTabType()
	tabID := tab.GetTabId()
	if tab == nil || tabID == "" {
		sendInvalidArgument(sender, "tab is required")
		return
	}
	if !isAttentionTabType(tabType) {
		sendInvalidArgument(sender, "tab_type must be AGENT or TERMINAL")
		return
	}
	throughSeq := r.GetThroughSeq()
	if throughSeq == 0 || throughSeq > math.MaxInt64 {
		sendInvalidArgument(sender, "through_seq must be between 1 and math.MaxInt64")
		return
	}

	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		if !caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_WRITE) {
			sendPermissionDenied(sender, "acknowledging agent attention requires agent:write")
			return
		}
		agentRow, err := svc.Queries.GetAgentByID(ctx, tabID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && agentRow.ClosedAt.Valid) {
			sendNotFoundError(sender, "agent not found")
			return
		}
		if err != nil {
			slog.Error("failed to look up agent for attention ack", "agent_id", tabID, "error", err)
			sendInternalError(sender, "failed to look up agent")
			return
		}
		if refuseArchivedWrite(sender, leapmuxv1.Scope_SCOPE_AGENT_WRITE, agentRow.WorkspaceArchived, "agent") {
			return
		}
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		if !caller.Allows(leapmuxv1.Scope_SCOPE_TERMINAL_WRITE) {
			sendPermissionDenied(sender, "acknowledging terminal attention requires terminal:write")
			return
		}
		termRow, err := svc.Queries.GetTerminal(ctx, tabID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && termRow.ClosedAt.Valid) {
			sendNotFoundError(sender, "terminal not found")
			return
		}
		if err != nil {
			slog.Error("failed to look up terminal for attention ack", "terminal_id", tabID, "error", err)
			sendInternalError(sender, "failed to look up terminal")
			return
		}
		if refuseArchivedWrite(sender, leapmuxv1.Scope_SCOPE_TERMINAL_WRITE, termRow.WorkspaceArchived, "terminal") {
			return
		}
	case leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED,
		leapmuxv1.TabType_TAB_TYPE_FILE,
		leapmuxv1.TabType_TAB_TYPE_IMAGE,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACTS,
		leapmuxv1.TabType_TAB_TYPE_BROWSER,
		leapmuxv1.TabType_TAB_TYPE_USAGE:
		sendInvalidArgument(sender, "tab_type must be AGENT or TERMINAL")
		return
	}

	if svc.PrivateEvents != nil {
		unlock := svc.PrivateEvents.LockEntityPublish(
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ATTENTION,
			tabAttentionEntityKey(tabType, tabID),
		)
		defer unlock()
	}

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
