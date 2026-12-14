package service

import (
	"context"
	"errors"
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// PrivateEventsBus is the worker-local pub/sub for the E2EE-only events of
// WorkerPrivateEvent: the tab facts (TabRenamed, TabPayloadRegistered,
// TabPayloadRevoked, TabStatusChanged, TabTunnelsChanged), SSH host inventory
// snapshots (SshHostsChanged), and the commands to the frontends
// (QuakePanelCommand, UserNotification, TabRevealCommand). It mirrors the
// hub-side WorkspaceEventBus shape but lives on the worker so titles and
// paths never leave E2EE.
//
// Subscribers are keyed by OWNER, not by workspace. A worker stores no
// workspace id, so a per-workspace bus had nothing to key on -- and the
// per-workspace shape was actively wrong for the thing it fed: a client had
// to open one stream per (workspace, worker) pair derived from the tabs it
// could already see, which left a workspace with no tabs yet unsubscribed and
// its first tab's events undelivered.
//
// The owner axis is not tenancy bookkeeping the worker gate already covers --
// it is the same id-uniqueness requirement worker_tab_payloads is keyed by (a
// FILE tab id is minted client-side and unique only within a user). Keying the
// bus the same way keeps "which rows may this subscriber see?" answered
// identically at the bus and at the store.
//
// Shutdown shape, and why it looks like this.
//
// `closed` is a plain bool under `mu`, NOT an atomic. An atomic read outside
// the lock is a check on state the lock protects, and the gap between the two
// is long enough to lose a whole Stop: a subscriber that read "open" and then
// blocked on the mutex would wake up after Stop had already emptied the map.
//
// Each subscriber has a context for its snapshot, queued sends, and retirement.
// Publishers leave the event channels open and cancel an overloaded subscriber.
type PrivateEventsBus struct {
	mu          sync.RWMutex
	subscribers map[string]map[string]privateEventSubscriber
	closed      bool
	bufSize     int
}

type privateEventSubscriber struct {
	events  chan *leapmuxv1.WorkerPrivateEvent
	ctx     context.Context
	cancel  context.CancelCauseFunc
	visible func(*leapmuxv1.WorkerPrivateEvent) bool
}

var errPrivateEventOverflow = errors.New("the private event subscription fell behind")

// NewPrivateEventsBus returns a ready-to-use bus.
func NewPrivateEventsBus() *PrivateEventsBus {
	return &PrivateEventsBus{
		subscribers: make(map[string]map[string]privateEventSubscriber),
		bufSize:     32,
	}
}

// Stop retires every live subscriber and stops accepting new ones. Idempotent.
func (b *PrivateEventsBus) Stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for _, subscribers := range b.subscribers {
		for _, sub := range subscribers {
			sub.cancel(nil)
		}
	}
}

// HasSubscribers reports whether owner currently has at least one active
// subscriber on this bus. Publishers that build expensive snapshots can skip
// that work when no subscriber is listening.
func (b *PrivateEventsBus) HasSubscribers(owner userid.UserID) bool {
	if owner.IsZero() {
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, sub := range b.subscribers[owner.String()] {
		if sub.ctx.Err() == nil {
			return true
		}
	}
	return false
}

// publish broadcasts evt to every subscriber owned by owner. An unminted
// owner reaches nobody: SnapshotAndSubscribe refuses to register one, so no
// key can exist for it.
func (b *PrivateEventsBus) publish(owner userid.UserID, evt *leapmuxv1.WorkerPrivateEvent) {
	if owner.IsZero() {
		return
	}
	// The sends happen UNDER the read lock rather than against a copied slice.
	// Every send is select+default, so it never waits on a consumer and the
	// hold is bounded by the subscriber count -- and holding it means a
	// subscriber cannot be retired between the copy and the send.
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for _, sub := range b.subscribers[owner.String()] {
		if sub.ctx.Err() != nil {
			continue
		}
		if sub.visible != nil && !sub.visible(evt) {
			continue
		}
		select {
		case sub.events <- evt:
		default:
			sub.cancel(errPrivateEventOverflow)
		}
	}
}

func (b *PrivateEventsBus) PublishArtifactRevisionsChanged(owner userid.UserID, artifactID string) {
	b.publish(owner, &leapmuxv1.WorkerPrivateEvent{
		Event: &leapmuxv1.WorkerPrivateEvent_ArtifactRevisionsChanged{
			ArtifactRevisionsChanged: &leapmuxv1.ArtifactRevisionsChanged{ArtifactId: artifactID},
		},
	})
}

// PublishTabRenamed broadcasts a TabRenamed private event to owner's
// subscribers. originClientID is included so receivers can suppress echoes of
// their own renames.
func (b *PrivateEventsBus) PublishTabRenamed(owner userid.UserID, tabID string, tabType leapmuxv1.TabType, title, originClientID string) {
	b.publish(owner, &leapmuxv1.WorkerPrivateEvent{
		Event: &leapmuxv1.WorkerPrivateEvent_TabRenamed{
			TabRenamed: &leapmuxv1.TabRenamed{
				TabId:          tabID,
				TabType:        tabType,
				Title:          title,
				OriginClientId: originClientID,
			},
		},
	})
}

// PublishTabPayloadRegistered broadcasts a TabPayloadRegistered event to
// owner's subscribers. The payload is plaintext on the wire — the bus only
// carries E2EE-bound traffic, so callers must ensure the surrounding
// transport is E2EE.
//
// The payload is the STORED one, not the one the client sent: its working_dir
// is the resolved value, and a peer that groups the tab by what it hears here
// has to see the same dir the worker will answer branch-context questions with.
func (b *PrivateEventsBus) PublishTabPayloadRegistered(owner userid.UserID, tabID string, payload *leapmuxv1.TabPayload) {
	b.publish(owner, &leapmuxv1.WorkerPrivateEvent{
		Event: &leapmuxv1.WorkerPrivateEvent_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{
				TabId:   tabID,
				Payload: payload,
			},
		},
	})
}

// PublishTabPayloadRevoked broadcasts a TabPayloadRevoked event to owner's
// subscribers.
func (b *PrivateEventsBus) PublishTabPayloadRevoked(owner userid.UserID, tabID string, kind leapmuxv1.TabType) {
	b.publish(owner, &leapmuxv1.WorkerPrivateEvent{
		Event: &leapmuxv1.WorkerPrivateEvent_TabPayloadRevoked{
			TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{
				TabId:   tabID,
				TabType: kind,
			},
		},
	})
}

// PublishQuakePanelCommand broadcasts a QuakePanelCommand to owner's
// subscribers.
//
// The only publisher is the Control CLI's SetQuakePanel. A frontend toggles its
// own panel in-process and never round-trips, so there is no echo to suppress
// and the event carries no origin client id.
//
// Nothing is stored, and that is deliberate rather than an omission: the panel's
// open state is per-client, like which tab is active in a tile. This event is
// therefore excluded from the bootstrap replay in SnapshotAndSubscribe -- see
// the comment there.
func (b *PrivateEventsBus) PublishQuakePanelCommand(owner userid.UserID, workingDir string, action leapmuxv1.QuakePanelAction) {
	b.publish(owner, &leapmuxv1.WorkerPrivateEvent{
		Event: &leapmuxv1.WorkerPrivateEvent_QuakePanelCommand{
			QuakePanelCommand: &leapmuxv1.QuakePanelCommand{
				WorkingDir: workingDir,
				Action:     action,
			},
		},
	})
}

// PublishTabRevealCommand broadcasts a TabRevealCommand for the tab tabID of
// kind tabType to owner's subscribers. Like a QuakePanelCommand it is
// live-only: which tab a client shows is client-local state, and a replay on
// reconnect would move the user to a tab that they left.
func (b *PrivateEventsBus) PublishTabRevealCommand(owner userid.UserID, tabType leapmuxv1.TabType, tabID string) {
	b.publish(owner, &leapmuxv1.WorkerPrivateEvent{
		Event: &leapmuxv1.WorkerPrivateEvent_TabRevealCommand{
			TabRevealCommand: &leapmuxv1.TabRevealCommand{TabId: tabID, TabType: tabType},
		},
	})
}

// PublishTabStatusChanged broadcasts a TabStatusChanged for the tab tabID of
// kind tabType to owner's subscribers. A nil status reports that the status
// was cleared.
//
// TabStatusStore is the only publisher, and it publishes under its own lock,
// so the events of one tab leave in the order the store applied them.
func (b *PrivateEventsBus) PublishTabStatusChanged(owner userid.UserID, tabType leapmuxv1.TabType, tabID string, status *leapmuxv1.TabStatus) {
	b.publish(owner, tabStatusChangedEvent(tabType, tabID, status))
}

// tabStatusChangedEvent builds the TabStatusChanged event of one tab, for the
// live publish and for the bootstrap replay alike.
func tabStatusChangedEvent(tabType leapmuxv1.TabType, tabID string, status *leapmuxv1.TabStatus) *leapmuxv1.WorkerPrivateEvent {
	return &leapmuxv1.WorkerPrivateEvent{
		Event: &leapmuxv1.WorkerPrivateEvent_TabStatusChanged{
			TabStatusChanged: &leapmuxv1.TabStatusChanged{
				TabId:   tabID,
				TabType: tabType,
				Status:  status,
			},
		},
	}
}

// PublishTabTunnelsChanged broadcasts the whole list of owner's tab tunnel
// sessions to owner's subscribers. An empty list reports that none is open.
//
// TabTunnelStore is the only publisher, and it publishes under its own lock,
// so the lists leave in the order the store changed.
func (b *PrivateEventsBus) PublishTabTunnelsChanged(owner userid.UserID, sessions []*leapmuxv1.TabTunnelInfo) {
	b.publish(owner, tabTunnelsChangedEvent(sessions))
}

// tabTunnelsChangedEvent builds the TabTunnelsChanged event of one owner's
// list, for the live publish and for the bootstrap replay alike.
func tabTunnelsChangedEvent(sessions []*leapmuxv1.TabTunnelInfo) *leapmuxv1.WorkerPrivateEvent {
	return &leapmuxv1.WorkerPrivateEvent{
		Event: &leapmuxv1.WorkerPrivateEvent_TabTunnelsChanged{
			TabTunnelsChanged: &leapmuxv1.TabTunnelsChanged{Sessions: sessions},
		},
	}
}

// PublishTabCloseFinished broadcasts the outcome of the close closeID of tab to
// owner's subscribers. tabCloseOutcomes is the only publisher: it keeps the
// outcome before it publishes, so the bootstrap of a later subscription
// replays it.
func (b *PrivateEventsBus) PublishTabCloseFinished(owner userid.UserID, tab *leapmuxv1.TabIdent, closeID string, outcome *leapmuxv1.TabCloseOutcome) {
	b.publish(owner, tabCloseFinishedEvent(tab, closeID, outcome))
}

// tabCloseFinishedEvent builds the TabCloseFinished event of one close, for
// the live publish and for the bootstrap replay alike.
func tabCloseFinishedEvent(tab *leapmuxv1.TabIdent, closeID string, outcome *leapmuxv1.TabCloseOutcome) *leapmuxv1.WorkerPrivateEvent {
	return &leapmuxv1.WorkerPrivateEvent{
		Event: &leapmuxv1.WorkerPrivateEvent_TabCloseFinished{
			TabCloseFinished: &leapmuxv1.TabCloseFinished{Tab: tab, CloseId: closeID, Outcome: outcome},
		},
	}
}

// PublishSshHostsChanged broadcasts the complete list of SSH hosts supervised
// by this Worker for owner. Callers serialize reads and publishes under
// Service.sshPublishMu so overlapping status updates and deletes keep order.
func (b *PrivateEventsBus) PublishSshHostsChanged(owner userid.UserID, hosts []*leapmuxv1.SshHost) {
	b.publish(owner, sshHostsChangedEvent(hosts))
}

// sshHostsChangedEvent builds an SshHostsChanged event for live publishes and
// WatchWorkerPrivateEvents bootstrap snapshots alike.
func sshHostsChangedEvent(hosts []*leapmuxv1.SshHost) *leapmuxv1.WorkerPrivateEvent {
	return &leapmuxv1.WorkerPrivateEvent{
		Event: &leapmuxv1.WorkerPrivateEvent_SshHostsChanged{
			SshHostsChanged: &leapmuxv1.SshHostsChanged{Hosts: hosts},
		},
	}
}

// PublishWorkerRenamed broadcasts a live WorkerRenamed event to owner's
// subscribers when this Worker's display name changes.
func (b *PrivateEventsBus) PublishWorkerRenamed(owner userid.UserID, name string) {
	b.publish(owner, &leapmuxv1.WorkerPrivateEvent{
		Event: &leapmuxv1.WorkerPrivateEvent_WorkerRenamed{
			WorkerRenamed: &leapmuxv1.WorkerRenamed{Name: name},
		},
	})
}

// SnapshotAndSubscribe registers the subscriber under the bus mutex, takes the
// snapshot after releasing it, then streams that snapshot before any live event.
// This is the bootstrap-replay pattern the CRDT plan requires for
// TabPayloadRegistered events: the worker registers the live subscriber, reads
// the caller's `worker_tab_payloads` rows, and sends them as
// `TabPayloadRegistered` events ahead of any live traffic.
//
// Register-then-snapshot, not snapshot-then-register: registering first means
// concurrent changes enter the subscriber's queue or retire the subscription
// on overflow. An event can appear in both the snapshot and the live stream.
// The client applies these state updates by tab ID.
//
// Quake commands, notification events and tab reveals belong to the live
// stream. Replaying them would change the client view on every reconnect.
// TabStatusChanged and TabTunnelsChanged describe current state, which is why
// the production snapshotFn replays each status that is set, and the list of
// the open tab tunnel sessions.
//
// snapshotFn receives the owner and returns the events that precede the live
// stream. The bus releases its mutex before calling it so the SQLite read can
// proceed while publishers fill the live queue.
//
// An unminted owner is refused rather than registered under a blank key: it
// would receive nothing (publish refuses the same id) while still holding a
// buffered channel and a map entry for the life of the stream.
func (b *PrivateEventsBus) SnapshotAndSubscribe(
	ctx context.Context,
	owner userid.UserID,
	visible func(*leapmuxv1.WorkerPrivateEvent) bool,
	snapshotFn func(context.Context, userid.UserID) []*leapmuxv1.WorkerPrivateEvent,
	sendFn func(context.Context, *leapmuxv1.WorkerPrivateEvent) error,
) error {
	if owner.IsZero() {
		return nil
	}
	ownerKey := owner.String()
	subID := id.Generate()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	sub := privateEventSubscriber{
		events:  make(chan *leapmuxv1.WorkerPrivateEvent, b.bufSize),
		ctx:     ctx,
		cancel:  cancel,
		visible: visible,
	}

	b.mu.Lock()
	// Re-checked HERE, under the lock, not before it. The pre-lock read this
	// replaced could observe "open", lose the CPU, and resume after Stop had
	// finished -- registering a subscriber nothing would ever wake.
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	byID, ok := b.subscribers[ownerKey]
	if !ok {
		byID = make(map[string]privateEventSubscriber)
		b.subscribers[ownerKey] = byID
	}
	byID[subID] = sub
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		if byID, ok := b.subscribers[ownerKey]; ok {
			delete(byID, subID)
			if len(byID) == 0 {
				delete(b.subscribers, ownerKey)
			}
		}
		b.mu.Unlock()
	}()

	// Snapshot AFTER releasing the lock. The registration above is what makes
	// that safe: every publication reaches the queue or retires this subscriber.
	//
	// It used to run under the WRITE lock, and the only production snapshotFn
	// issues a SQLite query on a context with no deadline. Every publisher takes
	// the read lock, so one subscriber's query stalled every other client's tab
	// renames and file-tab events on that worker for its duration -- limited only
	// by the connection pool, because SQLite waits for a lock without a
	// practical limit (`sqlitedb.Open`). The sibling decision in
	// crdt.Manager backgrounds an analogous DB lookup for exactly this reason.
	var snapshot []*leapmuxv1.WorkerPrivateEvent
	if snapshotFn != nil {
		snapshot = snapshotFn(ctx, owner)
	}

	for _, evt := range snapshot {
		if ctx.Err() != nil {
			break
		}
		if visible != nil && !visible(evt) {
			continue
		}
		if err := sendFn(ctx, evt); err != nil && ctx.Err() == nil {
			return err
		}
	}

	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case evt := <-sub.events:
			if ctx.Err() != nil {
				break
			}
			if err := sendFn(ctx, evt); err != nil && ctx.Err() == nil {
				return err
			}
		}
	}
	if errors.Is(context.Cause(ctx), errPrivateEventOverflow) {
		return errPrivateEventOverflow
	}
	return nil
}
