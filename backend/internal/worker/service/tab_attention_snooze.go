package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// maxTabSnooze is the longest time for which a user can hide an entry that needs attention.
const maxTabSnooze = 7 * 24 * time.Hour

// snoozeRecheckInterval is the longest that the snooze timer sleeps before it reads the wall
// clock again. A timer measures the monotonic clock, which stops while the host sleeps, and the
// deadline is a time of the wall clock.
const snoozeRecheckInterval = time.Minute

// tabSnoozeTimerTag identifies the snooze timer on the clock, so a test can trap it.
const tabSnoozeTimerTag = "tab-snooze"

// tabSnoozeTimer is the one timer for the earliest deadline of all snoozed entries. The rows are
// the only record of the deadlines, so the timer reads them again after each change.
type tabSnoozeTimer struct {
	mu    sync.Mutex
	timer *quartz.Timer
	// arm identifies the present timer. The callback of an older one does nothing.
	arm     uint64
	stopped bool
	running sync.WaitGroup
}

// handleSnoozeTabAttention hides the attention of a tab until a time. The entry returns earlier
// when a new event arrives, and it changes nothing when an event arrived that the caller did not
// see. Both rules keep a snooze from hiding something new.
func (svc *Service) handleSnoozeTabAttention(
	ctx context.Context,
	caller channel.Caller,
	r *leapmuxv1.SnoozeTabAttentionRequest,
	sender channel.ResponseWriter,
) {
	tabType, tabID := r.GetTab().GetTabType(), r.GetTab().GetTabId()
	if !svc.mayChangeTabAttention(ctx, caller, r.GetTab(), r.GetThroughSeq(), sender) {
		return
	}
	now := svc.Clock.Now()
	until := time.UnixMilli(r.GetSnoozedUntilMs())
	switch {
	case !until.After(now):
		sendInvalidArgument(sender, "snoozed_until_ms must be in the future")
		return
	case until.After(now.Add(maxTabSnooze)):
		sendInvalidArgument(sender, "snoozed_until_ms must be at most 7 days ahead")
		return
	}

	state, changed, err := svc.snoozeTabAttention(ctx, caller, db.SnoozeTabAttentionParams{
		SnoozedUntil:   sqltime.SQLiteNullTimeOf(until),
		SnoozedByAgent: len(caller.Agents) > 0,
		UpdatedAt:      sqltime.NewSQLiteTime(now),
		TabID:          tabID,
		TabType:        tabType,
		ThroughSeq:     int64(r.GetThroughSeq()),
	})
	if err != nil {
		slog.Error("failed to snooze tab attention", "tab_type", tabType, "tab_id", tabID, "error", err)
		sendInternalError(sender, "failed to snooze tab attention")
		return
	}
	if changed {
		svc.armTabSnooze(0)
	}
	sendProtoResponse(sender, &leapmuxv1.SnoozeTabAttentionResponse{State: state})
}

// snoozeTabAttention stores the deadline and publishes the state. Without a change, it returns
// the present state.
func (svc *Service) snoozeTabAttention(ctx context.Context, caller channel.Caller, params db.SnoozeTabAttentionParams) (state *leapmuxv1.TabAttentionState, changed bool, err error) {
	defer svc.lockTabAttention(params.TabType, params.TabID)()
	row, err := svc.Queries.SnoozeTabAttention(ctx, params)
	if errors.Is(err, sql.ErrNoRows) {
		row, err = svc.Queries.GetTabAttention(ctx, db.GetTabAttentionParams{TabID: params.TabID, TabType: params.TabType})
		if errors.Is(err, sql.ErrNoRows) {
			return &leapmuxv1.TabAttentionState{Tab: &leapmuxv1.TabIdent{TabType: params.TabType, TabId: params.TabID}}, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		return tabAttentionProto(row), false, nil
	}
	if err != nil {
		return nil, false, err
	}
	state = tabAttentionProto(row)
	if svc.PrivateEvents != nil {
		svc.PrivateEvents.PublishTabAttention(caller.UserID, state)
	}
	return state, true, nil
}

// armTabSnooze sets the timer for the next deadline, but at least for the time notBefore from
// now. The lock covers the read, so of two calls the later one sees the rows of both.
func (svc *Service) armTabSnooze(notBefore time.Duration) {
	t := &svc.tabSnooze
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped {
		return
	}
	delay := snoozeRecheckInterval
	next, err := svc.Queries.NextTabAttentionSnoozeDeadline(bgCtx())
	switch {
	case errors.Is(err, sql.ErrNoRows):
		t.cancelLocked()
		return
	case err != nil:
		// The entry must still return, so the timer tries again.
		slog.Error("failed to read the next snooze deadline", "error", err)
	default:
		delay = min(max(next.Time.Sub(svc.Clock.Now()), notBefore), snoozeRecheckInterval)
	}
	t.cancelLocked()
	arm := t.arm
	t.timer = svc.Clock.AfterFunc(delay, func() { svc.endDueTabSnoozes(arm) }, tabSnoozeTimerTag)
}

// cancelLocked makes the present timer do nothing. The caller holds t.mu.
func (t *tabSnoozeTimer) cancelLocked() {
	t.arm++
	if t.timer != nil {
		t.timer.Stop(tabSnoozeTimerTag)
		t.timer = nil
	}
}

// begin reports whether the callback of the timer arm may run. After it, the callback must call
// t.running.Done.
func (t *tabSnoozeTimer) begin(arm uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped || t.arm != arm {
		return false
	}
	t.timer = nil
	t.running.Add(1)
	return true
}

// stop ends the timer for good, and waits for a callback that runs.
func (t *tabSnoozeTimer) stop() {
	t.mu.Lock()
	t.stopped = true
	t.cancelLocked()
	t.mu.Unlock()
	t.running.Wait()
}

// endDueTabSnoozes shows each entry again whose deadline passed, and sets the timer for the
// next one.
func (svc *Service) endDueTabSnoozes(arm uint64) {
	if !svc.tabSnooze.begin(arm) {
		return
	}
	defer svc.tabSnooze.running.Done()
	now := svc.Clock.Now()
	// After a failure, a deadline stays in the past. Without a pause, the timer would run in a loop.
	pause := time.Duration(0)
	due, err := svc.Queries.ListDueTabAttentionSnoozes(bgCtx(), sqltime.SQLiteNullTimeOf(now))
	if err != nil {
		slog.Error("failed to list the snoozed tabs", "error", err)
		pause = snoozeRecheckInterval
	}
	for _, tab := range due {
		if err := svc.endTabSnooze(tab.TabType, tab.TabID, now); err != nil {
			slog.Error("failed to end a snooze", "tab_type", tab.TabType, "tab_id", tab.TabID, "error", err)
			pause = snoozeRecheckInterval
		}
	}
	svc.armTabSnooze(pause)
}

func (svc *Service) endTabSnooze(tabType leapmuxv1.TabType, tabID string, now time.Time) error {
	defer svc.lockTabAttention(tabType, tabID)()
	row, err := svc.Queries.ClearDueTabAttentionSnooze(bgCtx(), db.ClearDueTabAttentionSnoozeParams{
		UpdatedAt: sqltime.NewSQLiteTime(now), TabID: tabID, TabType: tabType, Now: sqltime.SQLiteNullTimeOf(now),
	})
	if errors.Is(err, sql.ErrNoRows) {
		// A new event, an acknowledgement, or a new snooze came first.
		return nil
	}
	if err != nil {
		return err
	}
	if svc.PrivateEvents != nil {
		svc.PrivateEvents.PublishTabAttention(svc.agentPublicationOwner(tabID), tabAttentionProto(row))
	}
	return nil
}
