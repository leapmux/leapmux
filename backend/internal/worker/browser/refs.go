package browser

import (
	"container/list"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/chromedp/cdproto/cdp"
)

// maxLiveRefs caps the refs that a session keeps; past it the oldest go.
const maxLiveRefs = 10_000

var (
	// ErrStaleRef is a ref whose frame navigated, detached, or closed since
	// the snapshot that issued it.
	ErrStaleRef = errors.New("the ref is stale: the page changed since the snapshot; run `leapmux browser snapshot` again")
	// ErrUnknownRef is a ref that the session never issued, or one that it
	// dropped to stay under its cap of live refs.
	ErrUnknownRef = errors.New("the ref is unknown; run `leapmux browser snapshot` again")
)

// NodeRef is the node that a ref points at.
type NodeRef struct {
	PageID string
	// SessionID is the CDP session of the node's frame: the page's own, or an
	// out-of-process iframe's.
	SessionID     string
	FrameID       cdp.FrameID
	LoaderID      cdp.LoaderID
	BackendNodeID cdp.BackendNodeID
	// Role and Name are the node's accessible role and name when the ref was
	// issued: what the agent saw when it chose the ref. The activity log
	// describes the element with them. They are not part of the node's
	// identity.
	Role, Name string
}

type refKey struct {
	page    string
	session string
	frame   cdp.FrameID
	loader  cdp.LoaderID
	backend cdp.BackendNodeID
}

func (n NodeRef) key() refKey {
	return refKey{n.PageID, n.SessionID, n.FrameID, n.LoaderID, n.BackendNodeID}
}

// RefTable maps the refs of one session (e1, e2, …) to nodes. A ref number
// is never reused within the session. A node keeps its ref while its frame's
// document lives; a navigation of the frame makes its refs stale.
type RefTable struct {
	mu      sync.Mutex
	issued  int
	refs    map[int]NodeRef
	byKey   map[refKey]int
	byFrame map[cdp.FrameID]map[int]struct{}
	// loaders holds each frame's current document, from its navigations and
	// from the snapshots that read it.
	loaders        map[cdp.FrameID]cdp.LoaderID
	loaderRevision uint64
	// framePages tracks ownership after a ref is evicted, until the frame
	// detaches or the page closes.
	framePages map[cdp.FrameID]string
	// liveOrder starts with the ref whose last issuance was earliest.
	liveOrder      list.List
	liveOrderEntry map[int]*list.Element
	max            int
	// stale holds the numbers of the refs that a navigation, a detach, or a
	// page close removed, so Resolve tells them from unknown ones. staleOrder
	// tracks them in staleness order so eviction is O(1) and keeps the most
	// recently staled max refs.
	stale      map[int]struct{}
	staleOrder list.List
}

// NewRefTable returns an empty table.
func NewRefTable() *RefTable {
	return &RefTable{
		refs:           map[int]NodeRef{},
		byKey:          map[refKey]int{},
		byFrame:        map[cdp.FrameID]map[int]struct{}{},
		loaders:        map[cdp.FrameID]cdp.LoaderID{},
		framePages:     map[cdp.FrameID]string{},
		liveOrderEntry: map[int]*list.Element{},
		max:            maxLiveRefs,
		stale:          map[int]struct{}{},
	}
}

func formatRef(n int) string { return "e" + strconv.Itoa(n) }

// parseRef reads "e5" or "@e5".
func parseRef(ref string) (int, bool) {
	digits, ok := strings.CutPrefix(strings.TrimPrefix(ref, "@"), "e")
	if !ok || digits == "" || digits[0] < '1' || digits[0] > '9' {
		return 0, false
	}
	n, err := strconv.Atoi(digits)
	return n, err == nil && n > 0
}

// Assign returns the ref of node: the same ref for the same node while its
// frame's document lives, and a new number otherwise.
func (t *RefTable) Assign(node NodeRef) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n, ok := t.byKey[node.key()]; ok {
		t.refs[n] = node
		t.liveOrder.MoveToBack(t.liveOrderEntry[n])
		return formatRef(n)
	}
	t.framePages[node.FrameID] = node.PageID
	if _, known := t.loaders[node.FrameID]; !known {
		// A frame whose navigation the session never saw, such as an
		// out-of-process iframe that committed before its session attached:
		// the snapshot's read is its current document.
		t.loaders[node.FrameID] = node.LoaderID
		t.loaderRevision++
	}
	t.issued++
	n := t.issued
	t.refs[n] = node
	t.liveOrderEntry[n] = t.liveOrder.PushBack(n)
	t.byKey[node.key()] = n
	frame := t.byFrame[node.FrameID]
	if frame == nil {
		frame = map[int]struct{}{}
		t.byFrame[node.FrameID] = frame
	}
	frame[n] = struct{}{}
	for len(t.refs) > t.max {
		// A ref past the cap is forgotten, not stale: no change of its page
		// explains it.
		t.removeLocked(t.liveOrder.Front().Value.(int))
	}
	return formatRef(n)
}

// Resolve returns the node of a ref. It fails with ErrUnknownRef for a ref
// that the table never issued, and with ErrStaleRef for one whose frame
// changed its document since.
func (t *RefTable) Resolve(ref string) (NodeRef, error) {
	n, ok := parseRef(ref)
	if !ok {
		return NodeRef{}, fmt.Errorf("%q is not a ref such as e5: %w", ref, ErrUnknownRef)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if n > t.issued {
		return NodeRef{}, fmt.Errorf("%s: %w", formatRef(n), ErrUnknownRef)
	}
	node, live := t.refs[n]
	if !live {
		if _, stale := t.stale[n]; stale {
			return NodeRef{}, fmt.Errorf("%s: %w", formatRef(n), ErrStaleRef)
		}
		return NodeRef{}, fmt.Errorf("%s: %w", formatRef(n), ErrUnknownRef)
	}
	if t.loaders[node.FrameID] != node.LoaderID {
		return NodeRef{}, fmt.Errorf("%s: %w", formatRef(n), ErrStaleRef)
	}
	return node, nil
}

// FrameNavigated records a frame's new document: the refs of its earlier
// documents become stale.
func (t *RefTable) FrameNavigated(frameID cdp.FrameID, loaderID cdp.LoaderID) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.frameNavigatedLocked(frameID, loaderID)
}

// RecordFrameNavigated records a frame's new document for pageID, marks refs
// of earlier documents stale, and returns the frame's previous loader ID.
func (t *RefTable) RecordFrameNavigated(pageID string, frameID cdp.FrameID, loaderID cdp.LoaderID) cdp.LoaderID {
	t.mu.Lock()
	defer t.mu.Unlock()
	previous := t.loaders[frameID]
	t.framePages[frameID] = pageID
	t.frameNavigatedLocked(frameID, loaderID)
	return previous
}

// SeedFrame records a frame discovered during initial page setup if the table
// does not already know a loader for it.
func (t *RefTable) SeedFrame(pageID string, frameID cdp.FrameID, loaderID cdp.LoaderID) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.framePages[frameID] = pageID
	if _, known := t.loaders[frameID]; !known {
		t.loaders[frameID] = loaderID
		t.loaderRevision++
	}
}

// FrameLoader returns the current loader ID of frameID, if known.
func (t *RefTable) FrameLoader(frameID cdp.FrameID) (cdp.LoaderID, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	loader, ok := t.loaders[frameID]
	return loader, ok
}

// FramePage returns the page ID that owns frameID, if known.
func (t *RefTable) FramePage(frameID cdp.FrameID) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	pageID, ok := t.framePages[frameID]
	return pageID, ok
}

// PageFrames returns a snapshot of frameID -> loaderID for every known frame
// owned by pageID together with the current document revision.
func (t *RefTable) PageFrames(pageID string) (map[cdp.FrameID]cdp.LoaderID, uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[cdp.FrameID]cdp.LoaderID)
	for frameID, owner := range t.framePages {
		if owner == pageID {
			if loader, ok := t.loaders[frameID]; ok {
				out[frameID] = loader
			}
		}
	}
	return out, t.loaderRevision
}

// recordOutlineDocuments rejects observations superseded by a frame event
// or another outline during the read.
func (t *RefTable) recordOutlineDocuments(revision uint64, pageID string, frames *pageFrames, read map[cdp.FrameID]bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if revision != t.loaderRevision {
		return false
	}
	for frameID := range read {
		if frame := frames.byID[frameID]; frame != nil {
			t.framePages[frameID] = pageID
			t.frameNavigatedLocked(frameID, frame.ref.LoaderID)
		}
	}
	return true
}

func (t *RefTable) frameNavigatedLocked(frameID cdp.FrameID, loaderID cdp.LoaderID) {
	if previous, known := t.loaders[frameID]; known && previous == loaderID {
		return
	}
	t.loaders[frameID] = loaderID
	t.loaderRevision++
	for n := range t.byFrame[frameID] {
		if t.refs[n].LoaderID != loaderID {
			t.staleLocked(n)
		}
	}
}

// FrameDetached makes every ref of a frame stale.
func (t *RefTable) FrameDetached(frameID cdp.FrameID) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.detachFrameLocked(frameID)
}

// ForgetPage makes every ref of a page stale, for a page that closed.
func (t *RefTable) ForgetPage(pageID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for frameID, owner := range t.framePages {
		if owner == pageID {
			t.detachFrameLocked(frameID)
		}
	}
}

func (t *RefTable) detachFrameLocked(frameID cdp.FrameID) {
	if _, known := t.loaders[frameID]; known {
		delete(t.loaders, frameID)
		t.loaderRevision++
	}
	delete(t.framePages, frameID)
	for n := range t.byFrame[frameID] {
		t.staleLocked(n)
	}
	delete(t.byFrame, frameID)
}

// Len is the number of live refs.
func (t *RefTable) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.refs)
}

// staleLocked removes a live ref and remembers it as stale.
func (t *RefTable) staleLocked(n int) {
	if _, live := t.refs[n]; !live {
		return
	}
	t.removeLocked(n)
	t.stale[n] = struct{}{}
	t.staleOrder.PushBack(n)
	for len(t.stale) > t.max {
		oldest := t.staleOrder.Front()
		t.staleOrder.Remove(oldest)
		delete(t.stale, oldest.Value.(int))
	}
}

func (t *RefTable) removeLocked(n int) {
	node, ok := t.refs[n]
	if !ok {
		return
	}
	delete(t.refs, n)
	t.liveOrder.Remove(t.liveOrderEntry[n])
	delete(t.liveOrderEntry, n)
	if t.byKey[node.key()] == n {
		delete(t.byKey, node.key())
	}
	if frame := t.byFrame[node.FrameID]; frame != nil {
		delete(frame, n)
		if len(frame) == 0 {
			delete(t.byFrame, node.FrameID)
		}
	}
}
