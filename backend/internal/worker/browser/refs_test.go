package browser

import (
	"fmt"
	"sync"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func nodeAt(page string, frame cdp.FrameID, loader cdp.LoaderID, backend cdp.BackendNodeID) NodeRef {
	return NodeRef{PageID: page, SessionID: "s-" + page, FrameID: frame, LoaderID: loader, BackendNodeID: backend}
}

func TestRefTableAssignsOneRefPerNodeAndNeverReusesANumber(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	a := nodeAt("p1", "f1", "l1", 10)
	assert.Equal(t, "e1", refs.Assign(a))
	assert.Equal(t, "e1", refs.Assign(a), "the same node keeps its ref")
	assert.Equal(t, "e2", refs.Assign(nodeAt("p1", "f1", "l1", 11)))

	refs.FrameNavigated("f1", "l2")
	assert.Equal(t, "e3", refs.Assign(nodeAt("p1", "f1", "l2", 10)), "a node of a new document gets a new number")
	_, err := refs.Resolve("e1")
	require.ErrorIs(t, err, ErrStaleRef)
	got, err := refs.Resolve("@e3")
	require.NoError(t, err)
	assert.Equal(t, nodeAt("p1", "f1", "l2", 10), got)
}

func TestRefTableResolveTellsAStaleRefFromAnUnknownOne(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	refs.Assign(nodeAt("p1", "f1", "l1", 10))
	refs.Assign(nodeAt("p1", "f2", "l9", 20))
	for _, bad := range []string{"", "e", "e0", "e01", "x1", "@", "e-1", "e1x", "E1"} {
		_, err := refs.Resolve(bad)
		require.ErrorIs(t, err, ErrUnknownRef, "ref %q", bad)
	}
	_, err := refs.Resolve("e3")
	require.ErrorIs(t, err, ErrUnknownRef, "a ref that was never issued")

	refs.FrameNavigated("f1", "l1")
	_, err = refs.Resolve("e1")
	require.NoError(t, err, "a navigation event for the same document keeps the refs")

	refs.FrameDetached("f2")
	_, err = refs.Resolve("e2")
	require.ErrorIs(t, err, ErrStaleRef, "a detached frame's refs are stale")
	_, err = refs.Resolve("e1")
	require.NoError(t, err, "another frame's refs stay")
}

func TestRefTableForgetPageStalesOnlyThatPage(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	refs.Assign(nodeAt("p1", "f1", "l1", 10))
	refs.Assign(nodeAt("p2", "f2", "l2", 10))
	refs.ForgetPage("p1")
	_, err := refs.Resolve("e1")
	require.ErrorIs(t, err, ErrStaleRef)
	_, err = refs.Resolve("e2")
	require.NoError(t, err)
	assert.Equal(t, 1, refs.Len())
}

func TestRefTableAssignOfAnOlderDocumentIsStaleAtOnce(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	refs.FrameNavigated("f1", "l2")
	// A snapshot that read the frame before its navigation committed.
	ref := refs.Assign(nodeAt("p1", "f1", "l1", 10))
	_, err := refs.Resolve(ref)
	require.ErrorIs(t, err, ErrStaleRef)
}

func TestRefTableDropsTheOldestPastItsCap(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	refs.max = 3
	for backend := cdp.BackendNodeID(1); backend <= 5; backend++ {
		refs.Assign(nodeAt("p1", "f1", "l1", backend))
	}
	assert.Equal(t, 3, refs.Len())
	for _, dropped := range []string{"e1", "e2"} {
		_, err := refs.Resolve(dropped)
		require.ErrorIs(t, err, ErrUnknownRef, "a ref past the cap is forgotten")
	}
	for _, live := range []string{"e3", "e4", "e5"} {
		_, err := refs.Resolve(live)
		require.NoError(t, err)
	}
	// A gap left by a navigation does not confuse the cap.
	refs.FrameNavigated("f1", "l2")
	for backend := cdp.BackendNodeID(1); backend <= 4; backend++ {
		refs.Assign(nodeAt("p1", "f1", "l2", backend))
	}
	assert.Equal(t, 3, refs.Len())
	_, err := refs.Resolve("e9")
	require.NoError(t, err)
}

func TestRefTableIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 200 {
				ref := refs.Assign(nodeAt("p1", cdp.FrameID(fmt.Sprintf("f%d", worker)), "l1", cdp.BackendNodeID(i)))
				_, _ = refs.Resolve(ref)
				if i%50 == 0 {
					refs.FrameNavigated(cdp.FrameID(fmt.Sprintf("f%d", worker)), "l1")
				}
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, 8*200, refs.Len())
}

func TestRefTableForgetsTheOldestAt10001LiveRefs(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	for backend := cdp.BackendNodeID(1); backend <= maxLiveRefs+1; backend++ {
		refs.Assign(nodeAt("p1", "f1", "l1", backend))
	}
	assert.Equal(t, maxLiveRefs, refs.Len())
	_, err := refs.Resolve("e1")
	require.ErrorIs(t, err, ErrUnknownRef)
	_, err = refs.Resolve("e2")
	require.NoError(t, err)
	_, err = refs.Resolve(formatRef(maxLiveRefs + 1))
	require.NoError(t, err)
}

func TestRefTableKeepsACappedMemoryOfStaleRefs(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	refs.max = 2
	for loader := range 4 {
		l := cdp.LoaderID(fmt.Sprintf("l%d", loader))
		refs.FrameNavigated("f1", l)
		refs.Assign(nodeAt("p1", "f1", l, 1))
	}
	// e1, e2, and e3 went stale; the table remembers the newest two.
	assert.Len(t, refs.stale, 2)
	_, err := refs.Resolve("e1")
	require.ErrorIs(t, err, ErrUnknownRef, "the oldest stale ref is forgotten")
	_, err = refs.Resolve("e3")
	require.ErrorIs(t, err, ErrStaleRef)
	_, err = refs.Resolve("e4")
	require.NoError(t, err)
}

// A ref has one spelling, e<n> with an optional @, and n written as
// formatRef writes it: no sign, no leading zero, no space, and no number
// past the int range.
func TestRefTableResolveRefusesEveryOtherSpellingOfARef(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	refs.Assign(nodeAt("p1", "f1", "l1", 10))
	for _, good := range []string{"e1", "@e1"} {
		_, err := refs.Resolve(good)
		require.NoError(t, err, "ref %q", good)
	}
	for _, bad := range []string{"e+1", "@e+1", "e 1", "e1 ", " e1", "@@e1", "e１", "e99999999999999999999", "e-0"} {
		_, err := refs.Resolve(bad)
		assert.ErrorIs(t, err, ErrUnknownRef, "ref %q", bad)
	}
}

// A frame that comes back after a detach, or a page whose refs a close made
// stale, gets new refs for its new nodes, and the old refs stay stale.
func TestRefTableIssuesNewRefsAfterADetachAndAPageClose(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	old := refs.Assign(nodeAt("p1", "f1", "l1", 10))
	refs.FrameDetached("f1")
	again := refs.Assign(nodeAt("p1", "f1", "l2", 10))
	assert.Equal(t, "e2", again, "the frame's new document gets a new number")
	_, err := refs.Resolve(again)
	require.NoError(t, err, "the snapshot's read is the frame's current document")
	_, err = refs.Resolve(old)
	require.ErrorIs(t, err, ErrStaleRef)

	refs.ForgetPage("p1")
	_, err = refs.Resolve(again)
	require.ErrorIs(t, err, ErrStaleRef)
	assert.Zero(t, refs.Len())
	fresh := refs.Assign(nodeAt("p1", "f1", "l3", 10))
	assert.Equal(t, "e3", fresh, "a number is never reused")
	_, err = refs.Resolve(fresh)
	require.NoError(t, err)

	refs.FrameDetached("never-seen")
	refs.ForgetPage("p-never-seen")
	assert.Equal(t, 1, refs.Len(), "forgetting an unknown frame or page changes nothing")
}

// The table keeps each ref's node whole, the role and the name included, so
// the activity log can describe what the agent saw.
func TestRefTableResolveReturnsTheNodeAsAssigned(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	node := NodeRef{PageID: "p1", SessionID: "child-1", FrameID: "f9", LoaderID: "l9", BackendNodeID: 99, Role: "button", Name: "Pay"}
	ref := refs.Assign(node)
	got, err := refs.Resolve(ref)
	require.NoError(t, err)
	assert.Equal(t, node, got)
	renamed := node
	renamed.Name = "Pay now"
	renamed.Role = "link"
	assert.Equal(t, ref, refs.Assign(renamed), "the role and the name are not part of the node's identity")
	got, err = refs.Resolve(ref)
	require.NoError(t, err)
	assert.Equal(t, renamed, got, "re-assigning a live node refreshes its role and name")
}

func TestRefTableStaleOutOfOrderFramesDoesNotHangOrScanGaps(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	refs.max = 6
	r1 := refs.Assign(nodeAt("p1", "f1", "l1", 1))
	r2 := refs.Assign(nodeAt("p1", "f2", "l1", 2))
	r3 := refs.Assign(nodeAt("p1", "f3", "l1", 3))
	r4 := refs.Assign(nodeAt("p1", "f4", "l1", 4))
	r5 := refs.Assign(nodeAt("p1", "f5", "l1", 5))
	r6 := refs.Assign(nodeAt("p1", "f6", "l1", 6))
	refs.max = 2
	// Stale higher-numbered refs first (e4, e5, e6) so staleOldest advances past e1..e3.
	refs.FrameDetached("f4")
	refs.FrameDetached("f5")
	refs.FrameDetached("f6")
	// Now stale three lower-numbered refs (e1, e2, e3) out of order.
	refs.FrameDetached("f1")
	refs.FrameDetached("f2")
	refs.FrameDetached("f3")
	assert.Len(t, refs.stale, 2)
	for _, kept := range []string{r2, r3} {
		_, err := refs.Resolve(kept)
		require.ErrorIs(t, err, ErrStaleRef)
	}
	for _, forgotten := range []string{r1, r4, r5, r6} {
		_, err := refs.Resolve(forgotten)
		require.ErrorIs(t, err, ErrUnknownRef)
	}
}

func TestRefTableForgetsClosedPageLoadersWithNoLiveRefs(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	refs.max = 1
	refs.Assign(nodeAt("p1", "f1", "loader-1", 10))
	other := refs.Assign(nodeAt("p2", "f2", "loader-2", 20))
	require.Len(t, refs.loaders, 2)
	refs.ForgetPage("p1")
	assert.NotContains(t, refs.loaders, cdp.FrameID("f1"))
	_, err := refs.Resolve(other)
	require.NoError(t, err)
}
