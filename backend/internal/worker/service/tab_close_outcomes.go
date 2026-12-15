package service

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/coder/quartz"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// tabCloseOutcomes keeps the outcome of each close that a client requested
// with a close_id, and publishes it as TabCloseFinished.
//
// CloseTab replies before the close ends, so a client learns the outcome only
// from the private event stream. The stream can drop the live event: the
// client can be between two subscriptions, or the bus can drop the event for
// a slow subscriber. So the Worker keeps each outcome for
// contracts.TabCloseOutcomeLifetime, and the bootstrap of every subscription
// replays the kept outcomes.
//
// Only a close that a client requested reports an outcome. The reconciler,
// the drain, and the workspace cleanup report none: the reconciler's call can
// end before it closes anything, as during the orphan grace.
type tabCloseOutcomes struct {
	clock  quartz.Clock
	events *PrivateEventsBus

	mu   sync.Mutex
	kept map[string]*keptTabCloseOutcome
	// reported closes and is replaced on each report, to wake wait.
	reported chan struct{}
}

type keptTabCloseOutcome struct {
	// owner is the String of the owner's userid.UserID, which is not
	// comparable itself.
	owner     string
	finished  *leapmuxv1.TabCloseFinished
	expiresAt time.Time
}

func newTabCloseOutcomes(clock quartz.Clock, events *PrivateEventsBus) *tabCloseOutcomes {
	return &tabCloseOutcomes{
		clock:    clock,
		events:   events,
		kept:     make(map[string]*keptTabCloseOutcome),
		reported: make(chan struct{}),
	}
}

// report keeps the outcome of the close closeID and publishes it. It does
// nothing for an empty closeID: that client does not wait.
func (o *tabCloseOutcomes) report(owner userid.UserID, tab *leapmuxv1.TabIdent, closeID string, outcome *leapmuxv1.TabCloseOutcome) {
	if closeID == "" {
		return
	}
	finished := &leapmuxv1.TabCloseFinished{Tab: proto.CloneOf(tab), CloseId: closeID, Outcome: proto.CloneOf(outcome)}
	now := o.clock.Now()
	o.mu.Lock()
	o.pruneLocked(now)
	o.kept[closeID] = &keptTabCloseOutcome{owner: owner.String(), finished: finished, expiresAt: now.Add(contracts.TabCloseOutcomeLifetime)}
	o.mu.Unlock()
	o.events.PublishTabCloseFinished(owner, finished.GetTab(), closeID, finished.GetOutcome())
	o.mu.Lock()
	close(o.reported)
	o.reported = make(chan struct{})
	o.mu.Unlock()
}

// replay returns one TabCloseFinished for each outcome of owner that has not
// expired, oldest first, for the bootstrap of a subscription.
func (o *tabCloseOutcomes) replay(owner userid.UserID) []*leapmuxv1.WorkerStateUpdate {
	now := o.clock.Now()
	o.mu.Lock()
	var kept []*keptTabCloseOutcome
	for _, entry := range o.kept {
		if entry.owner == owner.String() && now.Before(entry.expiresAt) {
			kept = append(kept, entry)
		}
	}
	o.mu.Unlock()
	slices.SortFunc(kept, func(a, b *keptTabCloseOutcome) int { return a.expiresAt.Compare(b.expiresAt) })
	events := make([]*leapmuxv1.WorkerStateUpdate, 0, len(kept))
	for _, entry := range kept {
		events = append(events, tabCloseFinishedUpdate(entry.finished.GetTab(), entry.finished.GetCloseId(), entry.finished.GetOutcome()))
	}
	return events
}

// wait returns the kept outcome of closeID, or waits until a report keeps
// it. A test seam: a client learns the outcome from the event stream.
func (o *tabCloseOutcomes) wait(ctx context.Context, closeID string) (*leapmuxv1.TabCloseOutcome, error) {
	for {
		o.mu.Lock()
		entry := o.kept[closeID]
		reported := o.reported
		o.mu.Unlock()
		if entry != nil {
			return proto.CloneOf(entry.finished.GetOutcome()), nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-reported:
		}
	}
}

func (o *tabCloseOutcomes) pruneLocked(now time.Time) {
	for closeID, entry := range o.kept {
		if !now.Before(entry.expiresAt) {
			delete(o.kept, closeID)
		}
	}
}
