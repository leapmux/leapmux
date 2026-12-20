package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

var errPendingPermissionPresetChanged = errors.New("the pending permission preset changed")

func pendingPresetAfterOptionEdit(registry *agent.Registry, row db.Agent, wanted OptionMap) sql.NullInt64 {
	pending := row.PendingPermissionPreset
	if pending.Valid {
		preset := registry.PermissionPreset(row.AgentProvider, leapmuxv1.PermissionPresetKind(pending.Int64))
		for id := range preset.GetOptions() {
			if wanted[id] != "" {
				return sql.NullInt64{}
			}
		}
	}
	return pending
}

// writeAgentOptionsAndPendingPreset updates the requested keys and the pending
// selection together. A newer selection always wins over stale confirmation.
func writeAgentOptionsAndPendingPreset(ctx context.Context, queries *db.Queries, row db.Agent, next sql.NullInt64, options OptionMap) (optionsCASResult, error) {
	expected := row.PendingPermissionPreset
	result := optionsCASResult{}
	for range optionsCASMaxAttempts {
		if row.PendingPermissionPreset != expected {
			return result, errPendingPermissionPresetChanged
		}
		merged := marshalOptions(mergeOptions(parseCASOptions(row.Options, &result), options))
		changed, err := queries.SetAgentOptionsAndPendingPresetIfUnchanged(ctx, db.SetAgentOptionsAndPendingPresetIfUnchangedParams{
			ID: row.ID, Options: merged, PendingPermissionPreset: next,
			ExpectedOptions: row.Options, ExpectedPreset: expected,
		})
		if err != nil {
			return result, err
		}
		if changed > 0 {
			return result.settled(merged, true), nil
		}
		row, err = queries.GetAgentByID(ctx, row.ID)
		if err != nil {
			return result, err
		}
	}
	return result, errPendingPermissionPresetChanged
}

// preparePendingPermissionPreset overlays the user's pending selection on the
// launch. Confirmation consumes the selection before the Manager registers it.
func (svc *Service) preparePendingPermissionPreset(ctx context.Context, opts agent.Options) (agent.Options, error) {
	pending, err := svc.Queries.GetAgentPendingPermissionPreset(ctx, opts.AgentID)
	if err != nil || !pending.Valid {
		return opts, err
	}
	selection := svc.Agents.Registry().PermissionPreset(opts.AgentProvider, leapmuxv1.PermissionPresetKind(pending.Int64))
	if selection == nil {
		return opts, agent.ErrPermissionPresetUnavailable
	}
	opts.RequiredPermissionPreset = selection
	opts.Options = mergeOptions(opts.Options, selection.GetOptions())
	opts.NewSessionDefaultOptionIDs = maps.Clone(opts.NewSessionDefaultOptionIDs)
	for id := range selection.GetOptions() {
		delete(opts.NewSessionDefaultOptionIDs, id)
	}
	agentID := opts.AgentID
	opts.CommitPendingPermissionPreset = func(ctx context.Context) error {
		if err := commitPendingPreset(ctx, svc.Queries, agentID, pending, selection.GetOptions()); err != nil {
			return err
		}
		svc.publishAgentState(bgCtx(), agentID, "", 0)
		return nil
	}
	return opts, nil
}

func commitPendingPreset(ctx context.Context, q *db.Queries, agentID string, pending sql.NullInt64, options OptionMap) error {
	row, err := q.GetAgentByID(ctx, agentID)
	if err != nil {
		return err
	}
	if row.PendingPermissionPreset != pending {
		return errPendingPermissionPresetChanged
	}
	result, err := writeAgentOptionsAndPendingPreset(ctx, q, row, sql.NullInt64{}, options)
	result.report(agentID)
	if err != nil {
		return fmt.Errorf("confirm the pending permission preset: %w", err)
	}
	return nil
}
