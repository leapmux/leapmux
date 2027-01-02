package service

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sync"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// tabLifetime orders the calls that use the tabs of one kind against the steps that
// end such a use: the close of a tab, the archive of its workspace, a new binding, and
// the stop of the Worker. BROWSER and COMPUTER tabs have one each.
//
// The lock of a tab serializes the steps that read or write its row: a call that
// resolves the row and starts a session, an archive, a binding, and a close. A call for
// a tab whose row is gone therefore starts no session after the close.
//
// A step that needs the locks of several tabs takes them with lockTabLifetimes.
type tabLifetime struct {
	// stopReason is the cause that a call gets when the Worker stops.
	stopReason error

	mu       sync.Mutex
	locks    map[string]*tabLock
	uses     map[string]map[*tabUse]struct{}
	closing  map[string]int
	inputs   map[string]tabInputMeta
	stopping bool
}

type tabLock struct {
	mu   sync.Mutex
	refs int
}

// tabUse is a resolved call, which a close, an archive or the shutdown can cancel.
type tabUse struct {
	owner userid.UserID
	// delegated is true for a call that a tab made, and not the user.
	delegated       bool
	cancelOnArchive bool
	cancel          context.CancelCauseFunc
}

// tabInputMeta holds what the input path needs of the row of a committed tab in an
// active workspace, so that an input batch reads and decodes no row. A close, an
// archive or a cancellation removes the entry.
type tabInputMeta struct {
	owner userid.UserID
	// routed and profiled describe a BROWSER tab.
	routed   bool
	profiled bool
}

func newTabLifetime(stopReason error) tabLifetime {
	return tabLifetime{
		stopReason: stopReason,
		locks:      map[string]*tabLock{},
		uses:       map[string]map[*tabUse]struct{}{},
		closing:    map[string]int{},
		inputs:     map[string]tabInputMeta{},
	}
}

// lock takes a tab's lock and returns its release.
func (l *tabLifetime) lock(tabID string) (unlock func()) {
	l.mu.Lock()
	held := l.locks[tabID]
	if held == nil {
		held = &tabLock{}
		l.locks[tabID] = held
	}
	held.refs++
	l.mu.Unlock()
	held.mu.Lock()
	return func() {
		held.mu.Unlock()
		l.mu.Lock()
		held.refs--
		if held.refs == 0 {
			delete(l.locks, tabID)
		}
		l.mu.Unlock()
	}
}

// beginClosing refuses new calls of a tab until the returned function runs. Two closes
// of one tab can overlap, and the tab stays closed for calls until both end.
func (l *tabLifetime) beginClosing(tabID string) (end func()) {
	l.mu.Lock()
	l.closing[tabID]++
	delete(l.inputs, tabID)
	l.mu.Unlock()
	return sync.OnceFunc(func() {
		l.mu.Lock()
		if l.closing[tabID] <= 1 {
			delete(l.closing, tabID)
		} else {
			l.closing[tabID]--
		}
		l.mu.Unlock()
	})
}

func (l *tabLifetime) isClosing(tabID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closing[tabID] > 0
}

// beginUse registers a call while the caller holds the tab's lock. The cause of the
// returned context tells why something else ended the call. After the stop of the
// Worker, the context has ended already.
func (l *tabLifetime) beginUse(ctx context.Context, tabID string, use tabUse) (context.Context, func()) {
	ctx, use.cancel = context.WithCancelCause(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopping {
		use.cancel(l.stopReason)
		return ctx, func() {}
	}
	return ctx, l.addUseLocked(tabID, &use)
}

func (l *tabLifetime) addUseLocked(tabID string, use *tabUse) (release func()) {
	if l.uses[tabID] == nil {
		l.uses[tabID] = make(map[*tabUse]struct{})
	}
	l.uses[tabID][use] = struct{}{}
	return func() {
		use.cancel(nil)
		l.mu.Lock()
		delete(l.uses[tabID], use)
		if len(l.uses[tabID]) == 0 {
			delete(l.uses, tabID)
		}
		l.mu.Unlock()
	}
}

// beginFastInputUse registers an input batch without the tab's lock and without a read
// of the row. It reports false when the entry of the tab is absent or belongs to
// another user. The caller then resolves the row.
func (l *tabLifetime) beginFastInputUse(ctx context.Context, owner userid.UserID, tabID string) (tabInputMeta, context.Context, func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	meta, known := l.inputs[tabID]
	if l.stopping || l.closing[tabID] > 0 || !known || !meta.owner.MatchesUser(owner) {
		return tabInputMeta{}, nil, nil, false
	}
	useCtx, cancel := context.WithCancelCause(ctx)
	return meta, useCtx, l.addUseLocked(tabID, &tabUse{owner: owner, cancelOnArchive: true, cancel: cancel}), true
}

// rememberInput caches the entry of a tab while the caller holds the tab's lock.
func (l *tabLifetime) rememberInput(tabID string, meta tabInputMeta) {
	l.mu.Lock()
	if !l.stopping && l.closing[tabID] == 0 {
		l.inputs[tabID] = meta
	}
	l.mu.Unlock()
}

func (l *tabLifetime) forgetInput(tabID string) {
	l.mu.Lock()
	delete(l.inputs, tabID)
	l.mu.Unlock()
}

// cancelUses ends calls of this user's tab with a reason, while the caller holds the
// tab's lock. A nil match ends each of them.
func (l *tabLifetime) cancelUses(owner userid.UserID, tabID string, reason error, match func(*tabUse) bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.inputs, tabID)
	for use := range l.uses[tabID] {
		if use.owner.MatchesUser(owner) && (match == nil || match(use)) {
			use.cancel(reason)
		}
	}
}

// stopUses ends each call, and each later one ends at once.
func (l *tabLifetime) stopUses() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopping = true
	clear(l.inputs)
	for _, uses := range l.uses {
		for use := range uses {
			use.cancel(l.stopReason)
		}
	}
}

// lockTabLifetimes takes the locks of BROWSER and COMPUTER tabs, and returns their
// release. Each step that holds more than one of these locks takes them here, so all of
// them use one order: the BROWSER locks, then the COMPUTER locks, each in the order of
// the tab IDs. With two orders, an archive and a failover can wait for each other for
// ever.
func (svc *Service) lockTabLifetimes(browserIDs, computerIDs []string) (unlock func()) {
	var held []func()
	for _, group := range []struct {
		lifetime *tabLifetime
		tabIDs   []string
	}{
		{&svc.browserTabs.tabLifetime, browserIDs},
		{&svc.computerTabs.tabLifetime, computerIDs},
	} {
		for _, tabID := range slices.Compact(slices.Sorted(slices.Values(group.tabIDs))) {
			held = append(held, group.lifetime.lock(tabID))
		}
	}
	return func() {
		for _, release := range slices.Backward(held) {
			release()
		}
	}
}

// tabCreationStatus reports whether a tab closes, and whether its creation is still
// pending. The caller holds the tab's lock.
func (svc *Service) tabCreationStatus(ctx context.Context, lifetime *tabLifetime, owner userid.UserID, tabID string) (closing bool, pending bool, err error) {
	if lifetime.isClosing(tabID) {
		return true, true, nil
	}
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return false, false, errCreationOwnerMissing
	}
	row, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{
		UserID: ownerID, WorkerID: svc.WorkerID, TabID: tabID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if row.State == creationCancelRequested || row.State == creationCanceled {
		return true, true, nil
	}
	return false, row.State != creationCommitted, nil
}

const defaultWatchEndTimeout = 250 * time.Millisecond

// watchSender ends the payloads of a stream when its caller loses the access. A payload
// can win the select of the stream over a ready cancellation, so each send checks it
// again. The End message has a limit of its own, because the client may not read any
// more.
//
// A send that does not go out, because its caller or the stream ended, sends the End
// message instead. The client otherwise shows its last picture as a live one.
type watchSender struct {
	channel.ResponseWriter
	ctx        context.Context
	endTimeout time.Duration
}

func (w watchSender) sendEnd(msg *leapmuxv1.InnerStreamMessage) error {
	timeout := w.endTimeout
	if timeout <= 0 {
		timeout = defaultWatchEndTimeout
	}
	base := w.ctx
	if base == nil || base.Err() != nil {
		base = context.Background()
	}
	endCtx, cancel := context.WithTimeout(base, timeout)
	defer cancel()
	return w.ResponseWriter.SendStream(endCtx, msg)
}

func (w watchSender) SendStream(ctx context.Context, msg *leapmuxv1.InnerStreamMessage) error {
	if msg.GetEnd() {
		return w.sendEnd(msg)
	}
	err := ctx.Err()
	if err == nil {
		err = sendStreamWhileActive(w.ctx, w.ResponseWriter, msg)
	}
	if err != nil && (ctx.Err() != nil || w.ctx.Err() != nil) {
		_ = w.sendEnd(&leapmuxv1.InnerStreamMessage{End: true})
	}
	return err
}

func sendStreamWhileActive(ctx context.Context, writer channel.ResponseWriter, msg *leapmuxv1.InnerStreamMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return writer.SendStream(ctx, msg)
}
