package service

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// Dismiss and Snooze of the entries that an Automation has in Needs Attention. Only the user can call them.

var (
	errNoSuchEntry = &rpcStatusError{code: codes.InvalidArgument, message: "Needs Attention has no such entry of an Automation."}
	errEntryIsOld  = &rpcStatusError{code: codes.Aborted, message: "This Automation changed after you looked at it, so its entry stays. Look at it again."}
	errSnoozeTime  = &rpcStatusError{code: codes.InvalidArgument, message: "until must be in the future, and at most 7 days ahead."}
)

// dismissAutomationEntry ends an entry for good. An entry about a later reason comes again. The caller saw the Automation
// with the revision expected. When it has another one now, nothing changes, because the user did not see everything. The
// entry of a run needs no revision: it stands for one run and for the ones before it.
func (svc *Service) dismissAutomationEntry(ctx context.Context, automationID, entry string, expected uint64) error {
	if strings.HasPrefix(entry, oneRunEntry) || strings.HasPrefix(entry, runAndEarlierEntry) {
		if _, _, err := svc.automationOf(ctx, automationID); err != nil {
			return err
		}
		return svc.automations.dismissRunAlert(ctx, automationID, entry)
	}
	if entry != newsEntry && entry != conditionEntry {
		return errNoSuchEntry
	}
	return svc.changeEntryAsSeen(ctx, automationID, expected, func(q *db.Queries, row *db.Automation) error {
		if entry == conditionEntry {
			return clearConditionFailure(ctx, q, automationID)
		}
		if row.WorkspaceState == workspaceDeleted {
			return q.DeleteAutomation(ctx, automationID) // Its entry was the last thing of it.
		}
		return endNews(ctx, q, automationID)
	})
}

// snoozeAutomationEntry hides an entry until a time, or shows it again without one. It changes nothing for an entry that
// does not stand there any more. Otherwise the next one with the same reason would be hidden, and nobody saw that one.
func (svc *Service) snoozeAutomationEntry(ctx context.Context, automationID string, snooze *leapmuxv1.AutomationSnooze, expected uint64) error {
	row, err := svc.shownAutomation(ctx, svc.Queries, automationID)
	if err != nil {
		return err
	}
	entry := snooze.GetEntry()
	if snooze.GetUntil() == nil {
		if err := deleteSnooze(ctx, svc.Queries, automationID, entry); err != nil {
			return err
		}
		svc.automations.publish(automationID)
		return nil
	}
	until, now := snooze.GetUntil().AsTime(), svc.Clock.Now()
	if !until.After(now) || until.After(now.Add(maxTabSnooze)) {
		return errSnoozeTime
	}
	if strings.HasPrefix(entry, oneRunEntry) {
		expected = uint64(row.Revision) // As for dismissAutomationEntry.
	}
	level, err := svc.automations.level(ctx, &row)
	if err != nil {
		return err
	}
	if uint64(row.Revision) == expected && !hasEntry(level, entry) {
		return nil
	}
	return svc.changeEntryAsSeen(ctx, automationID, expected, func(q *db.Queries, _ *db.Automation) error {
		if err := q.SnoozeAutomationEntry(ctx, db.SnoozeAutomationEntryParams{AutomationID: automationID, Entry: entry, SnoozedUntil: sqltime.NewSQLiteTime(until)}); err != nil {
			return fmt.Errorf("hide an entry: %w", err)
		}
		return nil
	})
}

// changeEntryAsSeen calls change in a transaction when the Automation still has the revision that the user saw, and tells the
// apps.
func (svc *Service) changeEntryAsSeen(ctx context.Context, automationID string, expected uint64, change func(q *db.Queries, row *db.Automation) error) error {
	if err := svc.inTransaction(ctx, func(tx *sql.Tx) error {
		q := svc.Queries.WithTx(tx)
		row, err := svc.shownAutomation(ctx, q, automationID)
		if err != nil {
			return err
		}
		if uint64(row.Revision) != expected {
			return errEntryIsOld
		}
		return change(q, &row)
	}); err != nil {
		return err
	}
	svc.automations.publish(automationID)
	return nil
}

// hasEntry reports whether an Automation has an entry in Needs Attention that the user can hide. A deleted Automation has
// one that only Dismiss ends.
func hasEntry(level *leapmuxv1.Automation, entry string) bool {
	switch entry {
	case newsEntry:
		return level.GetNews() != leapmuxv1.AutomationNews_AUTOMATION_NEWS_UNSPECIFIED && level.GetNews() != leapmuxv1.AutomationNews_AUTOMATION_NEWS_DELETED
	case pausedEntry:
		return level.GetPauseReason() != leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_UNSPECIFIED
	case conditionEntry:
		return level.GetCondition().GetFailingSince() != nil
	}
	for _, event := range level.GetEvents() {
		if entry == failingCheckEntry+event.GetEventId() && event.GetFailingSince() != nil || entry == pausedEventEntry+event.GetEventId() && event.GetPausedSince() != nil {
			return true
		}
	}
	for _, alert := range level.GetRunAlerts() {
		if entry == oneRunEntry+alert.GetRunId() {
			return true
		}
	}
	return false
}
