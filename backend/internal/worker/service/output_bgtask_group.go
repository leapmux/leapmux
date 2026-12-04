package service

import (
	"context"
	"database/sql"
	"errors"

	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/validate"
)

// identifiesStoredGroup reports whether a row can hold groupKey as its group:
// bgtask.ValidateGroupKey accepts the empty key, which means "not grouped".
func identifiesStoredGroup(groupKey string) bool {
	return groupKey != "" && bgtask.ValidateGroupKey(groupKey) == nil
}

// LookupBackgroundTaskGroupLabel reads the label of the newest row of a group
// that states a label, from the table. The display cache holds only the newest
// rows of each kind, so a group whose rows all left it still answers. A key
// that no row can hold misses.
func (sink *agentOutputSink) LookupBackgroundTaskGroupLabel(groupKey string) (string, bool, error) {
	if !identifiesStoredGroup(groupKey) {
		return "", false, nil
	}
	label, err := sink.h.queries.GetNewestAgentBackgroundTaskGroupLabel(sink.h.bgTaskCtx(), db.GetNewestAgentBackgroundTaskGroupLabelParams{
		OwnerAgentID: sink.rootAgentID, GroupKey: groupKey,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return label, true, nil
}

// ListBackgroundTaskGroupRowKeys reads the row keys of a group from the table,
// oldest first, so a row past the display cap counts. A key that no row can
// hold lists none.
func (sink *agentOutputSink) ListBackgroundTaskGroupRowKeys(groupKey string) ([]string, error) {
	if !identifiesStoredGroup(groupKey) {
		return nil, nil
	}
	return sink.h.queries.ListAgentBackgroundTaskRowKeysByGroup(sink.h.bgTaskCtx(), db.ListAgentBackgroundTaskRowKeysByGroupParams{
		OwnerAgentID: sink.rootAgentID, GroupKey: groupKey,
	})
}

// RelabelBackgroundTaskGroup gives every row of a group a new label in one
// registry write. The label is cleaned by the rule of every other group label
// (bgtask.Upsert.Clean). The write changes only the label and updated_at, so
// no row's lifecycle or linkage changes, and a row that the display cache does
// not hold stays out of it: a label is not the activity that earns a place in
// the sidebar. A row that a newer output generation owns refuses the whole
// write, as it refuses every other write of a stale writer.
func (sink *agentOutputSink) RelabelBackgroundTaskGroup(groupKey, label string) error {
	label = validate.CleanNameTo(label, bgtask.LabelByteLimit)
	if !identifiesStoredGroup(groupKey) || label == "" {
		return nil
	}
	generation := sink.outputGeneration
	change, err := sink.h.mutateBackgroundTaskRegistry(sink.rootAgentID, generation, nil, func(ctx context.Context, reg bgTaskView, meta *bgTaskEphemeral) error {
		now := nowMillis()
		keys, err := reg.queries.RelabelAgentBackgroundTaskGroup(ctx, db.RelabelAgentBackgroundTaskGroupParams{
			GroupLabel: label, UpdatedAt: sqltime.NewSQLiteTime(now), OwnerAgentID: sink.rootAgentID, GroupKey: groupKey,
		})
		if err != nil {
			return err
		}
		for _, key := range keys {
			if meta.rowGeneration(key) > generation {
				return errBackgroundTaskSuperseded
			}
		}
		for _, key := range keys {
			if index := reg.cache.indexOf(key); index >= 0 {
				reg.cache.Rows[index].GroupLabel = label
				reg.cache.Rows[index].UpdatedAt = now
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	sink.publishBackgroundTaskChange(change, settleHeld)
	return nil
}
