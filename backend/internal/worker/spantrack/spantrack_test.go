package spantrack

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTrackerWithSeed builds a SpanTracker with a deterministic RNG so tests
// that depend on randomized branches are reproducible.
func newTrackerWithSeed(seed uint64) *SpanTracker {
	return &SpanTracker{rng: rand.New(rand.NewPCG(seed, seed^0x9E3779B97F4A7C15))}
}

// snapshotColor returns the color a given active span has by inspecting the
// tracker's serialized span lines.
func snapshotColor(t *testing.T, tracker *SpanTracker, spanID string) int {
	t.Helper()
	_, lines, _ := tracker.Snapshot("", "", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	for _, l := range parsed {
		if l != nil && l.SpanID == spanID {
			return l.Color
		}
	}
	t.Fatalf("span %q not found in snapshot", spanID)
	return 0
}

func TestSpanTracker_OpenClose(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	// Initially empty.
	depth, lines, _ := tracker.Snapshot("", "", false)
	assert.Equal(t, int32(0), depth)
	assert.Equal(t, "[]", lines)

	depth, _, _ = tracker.Snapshot("span-1", "", false)
	assert.Equal(t, int32(0), depth)

	// Open first span (subagent).
	tracker.OpenSpan("span-1", "")
	depth, lines, _ = tracker.Snapshot("span-1", "", false)
	assert.Equal(t, int32(1), depth)

	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 1)
	assert.Equal(t, "span-1", parsed[0].SpanID)
	assert.GreaterOrEqual(t, parsed[0].Color, 1)
	assert.LessOrEqual(t, parsed[0].Color, spanPaletteSize)

	// Close the span.
	tracker.CloseSpan("span-1")
	depth, lines, _ = tracker.Snapshot("span-1", "", false)
	assert.Equal(t, int32(0), depth)
	assert.Equal(t, "[]", lines)
}

func TestSpanTracker_NestedSpans(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	tracker.OpenSpan("span-1", "")
	tracker.OpenSpan("span-2", "span-1")

	depth1, _, _ := tracker.Snapshot("span-1", "", false)
	depth2, lines, _ := tracker.Snapshot("span-2", "", false)
	assert.Equal(t, int32(1), depth1)
	assert.Equal(t, int32(2), depth2)

	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 2)
	assert.Equal(t, "span-1", parsed[0].SpanID)
	assert.Equal(t, "span-2", parsed[1].SpanID)
	for _, l := range parsed {
		assert.GreaterOrEqual(t, l.Color, 1)
		assert.LessOrEqual(t, l.Color, spanPaletteSize)
	}
	assert.NotEqual(t, parsed[0].Color, parsed[1].Color, "parent and nested child should not share a color when palette has free slots")
}

func TestSpanTracker_ColumnReuse(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	tracker.OpenSpan("span-1", "")
	tracker.OpenSpan("span-2", "")
	tracker.CloseSpan("span-1")
	tracker.OpenSpan("span-3", "")

	_, lines, _ := tracker.Snapshot("", "", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 3)

	assert.Nil(t, parsed[0])
	assert.Equal(t, "span-2", parsed[1].SpanID)
	assert.Equal(t, "span-3", parsed[2].SpanID)
}

func TestSpanTracker_RootSpanAppendsAfterRightmostActiveColumn(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	tracker.OpenSpan("spawn-1", "")        // col 0
	tracker.OpenSpan("child-1", "spawn-1") // col 1
	tracker.OpenSpan("spawn-2", "")        // col 2
	tracker.OpenSpan("child-2", "spawn-2") // col 3
	tracker.CloseSpan("spawn-1")           // free col 0, child-1 stays active
	tracker.CloseSpan("child-1")           // free col 1
	tracker.OpenSpan("wait", "")           // should append at col 4, not reuse 0

	_, lines, _ := tracker.Snapshot("", "", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 5)

	assert.Nil(t, parsed[0])
	assert.Nil(t, parsed[1])
	assert.Equal(t, "spawn-2", parsed[2].SpanID)
	assert.Equal(t, "child-2", parsed[3].SpanID)
	assert.Equal(t, "wait", parsed[4].SpanID)
}

func TestSpanTracker_ParallelSpans(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	tracker.OpenSpan("span-A", "")
	tracker.OpenSpan("span-B", "")
	tracker.OpenSpan("span-C", "")

	_, lines, _ := tracker.Snapshot("", "", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 3)

	seen := make(map[int]bool, 3)
	for _, l := range parsed {
		assert.GreaterOrEqual(t, l.Color, 1)
		assert.LessOrEqual(t, l.Color, spanPaletteSize)
		seen[l.Color] = true
	}
	assert.Len(t, seen, 3, "three concurrently active spans must have three distinct colors")
}

func TestSpanTracker_CloseNonexistent(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.CloseSpan("nonexistent")
	_, lines, _ := tracker.Snapshot("", "", false)
	assert.Equal(t, "[]", lines)
}

func TestSpanTracker_DepthForMainScope(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.OpenSpan("span-1", "")
	depth, _, _ := tracker.Snapshot("", "", false)
	assert.Equal(t, int32(0), depth)
}

func TestSpanTracker_ColorAfterClose(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	tracker.OpenSpan("span-1", "")
	tracker.CloseSpan("span-1")
	tracker.OpenSpan("span-2", "")

	_, lines, _ := tracker.Snapshot("span-2", "", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 1)
	assert.GreaterOrEqual(t, parsed[0].Color, 1)
	assert.LessOrEqual(t, parsed[0].Color, spanPaletteSize)
}

func TestSpanTracker_ReserveSpanColor(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	// Reserving for span-1 returns a color in palette range.
	c1 := tracker.ReserveSpanColor("span-1", "")
	assert.GreaterOrEqual(t, c1, int32(1))
	assert.LessOrEqual(t, c1, int32(spanPaletteSize))

	// Reserving again with the same span ID is idempotent.
	assert.Equal(t, c1, tracker.ReserveSpanColor("span-1", ""))

	// OpenSpan consumes the reservation; the active span has the reserved color.
	tracker.OpenSpan("span-1", "")
	assert.Equal(t, int(c1), snapshotColor(t, tracker, "span-1"))

	// Reserving for span-2 while span-1 is active must avoid span-1's color.
	c2 := tracker.ReserveSpanColor("span-2", "")
	assert.GreaterOrEqual(t, c2, int32(1))
	assert.LessOrEqual(t, c2, int32(spanPaletteSize))
	assert.NotEqual(t, c1, c2, "second reservation must avoid the active span's color")
}

func TestSpanTracker_PaletteSaturation(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	// Open the full palette of root-level spans simultaneously.
	for i := 0; i < spanPaletteSize; i++ {
		tracker.OpenSpan(fmt.Sprintf("s%d", i), "")
	}

	_, lines, _ := tracker.Snapshot("", "", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, spanPaletteSize)

	seen := make(map[int]bool, spanPaletteSize)
	for _, l := range parsed {
		assert.GreaterOrEqual(t, l.Color, 1)
		assert.LessOrEqual(t, l.Color, spanPaletteSize)
		seen[l.Color] = true
	}
	assert.Len(t, seen, spanPaletteSize, "saturating the palette must use every color exactly once")
}

func TestSpanTracker_RenderingHints(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	tracker.OpenSpan("span-A", "")
	tracker.OpenSpan("span-B", "")
	colorA := snapshotColor(t, tracker, "span-A")

	// Snapshot for a message connecting to span-A (col 0).
	// Col 0 = connector, col 1 = active_passthrough with passthrough_color = colorA.
	_, lines, _ := tracker.Snapshot("", "span-A", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 2)
	assert.Equal(t, SpanLineConnector, parsed[0].Type)
	assert.Equal(t, SpanLineActivePassthrough, parsed[1].Type)
	assert.Equal(t, colorA, parsed[1].PassthroughColor)

	// Snapshot for a message connecting to span-B (col 1).
	// Col 0 = active (no passthrough needed), col 1 = connector.
	_, lines, _ = tracker.Snapshot("", "span-B", false)
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 2)
	assert.Equal(t, SpanLineActive, parsed[0].Type)
	assert.Equal(t, SpanLineConnector, parsed[1].Type)

	// No connector span — all columns are active.
	_, lines, _ = tracker.Snapshot("", "", false)
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 2)
	assert.Equal(t, SpanLineActive, parsed[0].Type)
	assert.Equal(t, SpanLineActive, parsed[1].Type)
}

func TestSpanTracker_ConnectorEnd(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	// Two parallel spans: A (col 0) and B (col 1).
	tracker.OpenSpan("span-A", "")
	tracker.OpenSpan("span-B", "")
	colorA := snapshotColor(t, tracker, "span-A")

	// Closing snapshot for span-A: col 0 = connector_end (└), col 1 = active_passthrough.
	_, lines, _ := tracker.Snapshot("", "span-A", true)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 2)
	assert.Equal(t, SpanLineConnectorEnd, parsed[0].Type)
	assert.Equal(t, SpanLineActivePassthrough, parsed[1].Type)
	assert.Equal(t, colorA, parsed[1].PassthroughColor)

	// Closing snapshot for span-B: col 0 = active, col 1 = connector_end (└).
	_, lines, _ = tracker.Snapshot("", "span-B", true)
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 2)
	assert.Equal(t, SpanLineActive, parsed[0].Type)
	assert.Equal(t, SpanLineConnectorEnd, parsed[1].Type)

	// Non-closing snapshot still uses connector (├).
	_, lines, _ = tracker.Snapshot("", "span-A", false)
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	assert.Equal(t, SpanLineConnector, parsed[0].Type)
}

// CloseSpan frees the column but KEEPS the recorded type; only Reset clears
// types, at the turn boundary. Every reader wants the type after the span leaves
// the active set -- a provider's closing message reads it back to persist
// span_type, and an ACP history replay re-delivers that message much later.
func TestSpanTracker_CloseSpanKeepsTheTypeAndResetClearsIt(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.SetSpanType("span-a", "task")
	tracker.SetSpanType("span-b", "read")
	tracker.OpenSpan("span-a", "")
	tracker.OpenSpan("span-b", "")

	tracker.CloseSpan("span-a")
	tracker.CloseSpan("span-b")

	_, lines, _ := tracker.Snapshot("", "", false)
	assert.Equal(t, "[]", lines, "both spans left the active set")
	assert.Equal(t, "task", tracker.GetSpanType("span-a"),
		"a closed span keeps its type: a replayed closing message still reads it")
	assert.Equal(t, "read", tracker.GetSpanType("span-b"))

	tracker.Reset()
	assert.Empty(t, tracker.GetSpanType("span-a"), "the turn boundary clears types")
	assert.Empty(t, tracker.GetSpanType("span-b"))
}

// Closing a span frees its column, so the next span starts at column 0 rather
// than being pushed right by a rail nobody draws.
func TestSpanTracker_CloseSpanFreesTheColumn(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.OpenSpan("span-spawn", "")
	tracker.CloseSpan("span-spawn")
	tracker.OpenSpan("span-next", "")

	_, lines, _ := tracker.Snapshot("", "", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 1, "the next span reuses column 0")
	assert.Equal(t, "span-next", parsed[0].SpanID)
}

// A reservation that OpenSpan never consumed must not survive the close, or its
// color stays blocked for the rest of the turn.
func TestSpanTracker_CloseSpanDropsAnUnconsumedReservation(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	reserved := tracker.ReserveSpanColor("span-spawn", "")
	require.NotZero(t, reserved)

	tracker.CloseSpan("span-spawn")

	// With the reservation gone, the whole palette is free again, so a span that
	// opens now can draw the color that the discarded one reserved. Sample until
	// it does; a surviving reservation would block it forever.
	drewReservedColor := false
	for i := 0; i < 200 && !drewReservedColor; i++ {
		id := fmt.Sprintf("span-%d", i)
		tracker.OpenSpan(id, "")
		drewReservedColor = snapshotColor(t, tracker, id) == int(reserved)
		tracker.CloseSpan(id)
	}
	assert.True(t, drewReservedColor, "the reserved color returned to the pool")
}

// Closing the last span clears the parent chain.
func TestSpanTracker_CloseSpanClearsParentageWhenLast(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.OpenSpan("span-parent", "")
	tracker.OpenSpan("span-child", "span-parent")
	tracker.CloseSpan("span-child")
	tracker.CloseSpan("span-parent")

	depth, lines, _ := tracker.Snapshot("span-child", "", false)
	assert.Equal(t, "[]", lines)
	assert.Equal(t, int32(0), depth, "the parent chain is gone, so nothing is nested")
}

func TestSpanTracker_CloseSpanUnknownIDIsNoOp(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.OpenSpan("span-A", "")
	tracker.CloseSpan("span-nope")

	_, lines, _ := tracker.Snapshot("", "", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 1)
	assert.Equal(t, "span-A", parsed[0].SpanID)
}

// The rendering contract for a subagent spawn: a closing row whose span was
// never opened draws no connector_end, and every other column stays a plain
// vertical. This is the "spawn nested inside an open Read" shape.
func TestSpanTracker_SnapshotClosingUnopenedSpanDrawsNoConnector(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.OpenSpan("span-read", "")

	// "span-spawn" was never opened -- it is the spawn's tool_result closing.
	depth, lines, connectorColor := tracker.Snapshot("", "span-spawn", true)
	assert.Equal(t, int32(0), depth)
	assert.Equal(t, int32(0), connectorColor, "no connector column was found")

	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 1, "only the Read column")
	assert.Equal(t, SpanLineActive, parsed[0].Type, "a plain vertical, not a connector_end")
	assert.Equal(t, "span-read", parsed[0].SpanID)
}

// With nothing else open, a spawn row carries no span lines at all.
func TestSpanTracker_SnapshotUnopenedSpanAloneIsEmpty(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	depth, lines, connectorColor := tracker.Snapshot("", "span-spawn", true)
	assert.Equal(t, int32(0), depth)
	assert.Equal(t, "[]", lines)
	assert.Equal(t, int32(0), connectorColor)
}

func TestSpanTracker_PassthroughWithNullSlot(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	// Three spans: A (col 0), B (col 1), C (col 2). Close B to create a null slot.
	tracker.OpenSpan("span-A", "")
	tracker.OpenSpan("span-B", "")
	tracker.OpenSpan("span-C", "")
	colorA := snapshotColor(t, tracker, "span-A")
	tracker.CloseSpan("span-B")

	// Connect to span-A: col 0 = connector, col 1 = passthrough (null slot),
	// col 2 = active_passthrough.
	_, lines, _ := tracker.Snapshot("", "span-A", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 3)
	assert.Equal(t, SpanLineConnector, parsed[0].Type)
	require.NotNil(t, parsed[1])
	assert.Equal(t, SpanLinePassthrough, parsed[1].Type)
	assert.Equal(t, colorA, parsed[1].PassthroughColor)
	assert.Equal(t, SpanLineActivePassthrough, parsed[2].Type)
	assert.Equal(t, colorA, parsed[2].PassthroughColor)
}

func TestSpanTracker_SpanLinesNullSlots(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	tracker.OpenSpan("span-A", "")
	tracker.OpenSpan("span-B", "")
	tracker.OpenSpan("span-C", "")
	tracker.CloseSpan("span-B")

	_, lines, _ := tracker.Snapshot("", "", false)
	var parsed []json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 3)

	assert.NotEqual(t, "null", string(parsed[0]))
	assert.Equal(t, "null", string(parsed[1]))
	assert.NotEqual(t, "null", string(parsed[2]))
}

func TestSpanTracker_ChildSpanColumnAfterSiblingClose(t *testing.T) {
	t.Parallel()

	// Regression: when a sibling span closes and frees a column to the LEFT
	// of a parent span, a new child of that parent must still be placed to
	// the RIGHT of its parent — not in the freed left-side slot.
	//
	// Scenario: main context spawns A, B, C, D (columns 0-3).
	// C closes (frees col 2). D opens tool D-1 (child of D at col 3).
	// D-1 must get col 4 (or any col > 3), NOT col 2.
	tracker := &SpanTracker{}

	tracker.OpenSpan("span-A", "") // col 0
	tracker.OpenSpan("span-B", "") // col 1
	tracker.OpenSpan("span-C", "") // col 2
	tracker.OpenSpan("span-D", "") // col 3
	tracker.CloseSpan("span-C")    // frees col 2

	// D-1 is a tool_use inside D → child of span-D.
	tracker.OpenSpan("span-D1", "span-D") // must be col 4, not col 2

	_, lines, _ := tracker.Snapshot("span-D", "", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))

	// Expect 5 columns: A@0, B@1, null@2, D@3, D-1@4
	require.Len(t, parsed, 5)
	assert.Equal(t, "span-A", parsed[0].SpanID)
	assert.Equal(t, "span-B", parsed[1].SpanID)
	assert.Nil(t, parsed[2]) // freed slot from span-C
	assert.Equal(t, "span-D", parsed[3].SpanID)
	assert.Equal(t, "span-D1", parsed[4].SpanID)

	// Now close D-1 and verify the connector_end is at col 4 (to the right of D).
	_, lines, _ = tracker.Snapshot("span-D", "span-D1", true)
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 5)
	assert.Equal(t, SpanLineActive, parsed[0].Type)
	assert.Equal(t, SpanLineActive, parsed[1].Type)
	assert.Nil(t, parsed[2])
	assert.Equal(t, SpanLineActive, parsed[3].Type)
	assert.Equal(t, SpanLineConnectorEnd, parsed[4].Type)
}

func TestSpanTracker_ChildSpanAfterDescendantClose(t *testing.T) {
	t.Parallel()

	// Regression: when a child span (D) of parent (C) closes but D's own
	// child (E) remains active, a new child of C (F) must be placed to the
	// RIGHT of E — not in D's freed column.
	//
	// Scenario:
	//   Open A(col0) → B(col1) → C(col2) → D(col3) → E(col4)
	//   Close D (frees col 3, but E at col 4 is still active)
	//   Open F (child of C) → must get col 5, NOT col 3
	tracker := &SpanTracker{}

	tracker.OpenSpan("span-A", "")       // col 0
	tracker.OpenSpan("span-B", "span-A") // col 1
	tracker.OpenSpan("span-C", "span-B") // col 2
	tracker.OpenSpan("span-D", "span-C") // col 3
	tracker.OpenSpan("span-E", "span-D") // col 4
	tracker.CloseSpan("span-D")          // frees col 3; E still active at col 4

	// F is a new child of C — must go to col 5, not col 3.
	tracker.OpenSpan("span-F", "span-C")

	_, lines, _ := tracker.Snapshot("span-C", "", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))

	// Expect 6 columns: A@0, B@1, C@2, null@3, E@4, F@5
	require.Len(t, parsed, 6, "expected 6 columns: A@0, B@1, C@2, null@3, E@4, F@5")
	assert.Equal(t, "span-A", parsed[0].SpanID)
	assert.Equal(t, "span-B", parsed[1].SpanID)
	assert.Equal(t, "span-C", parsed[2].SpanID)
	assert.Nil(t, parsed[3]) // freed slot from span-D
	assert.Equal(t, "span-E", parsed[4].SpanID)
	assert.Equal(t, "span-F", parsed[5].SpanID)

	// Verify F's connector_end is at col 5 (not col 3).
	_, lines, _ = tracker.Snapshot("span-C", "span-F", true)
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 6)
	assert.Equal(t, SpanLineConnectorEnd, parsed[5].Type)
}

func TestSpanTracker_ChildSpanSkipsNonDescendantGap(t *testing.T) {
	t.Parallel()

	// Regression: when a span closes and frees a column between the parent's
	// subtree and a non-descendant span, a new child must be placed AFTER
	// the non-descendant span — not in the freed gap.
	//
	// Scenario (mirrors the real bug):
	//   Agent@1 has child s2@2 (descendant). Unrelated s4@4 is NOT a
	//   descendant. A previously closed span freed col 3.
	//   Opening Bash (child of Agent) must get col 5, not col 3.
	tracker := &SpanTracker{}

	tracker.OpenSpan("root", "")      // col 0
	tracker.OpenSpan("agent", "root") // col 1
	tracker.OpenSpan("s2", "agent")   // col 2
	tracker.OpenSpan("old", "agent")  // col 3
	tracker.OpenSpan("s4", "root")    // col 4
	tracker.CloseSpan("old")          // frees col 3

	// Bash is a child of agent — must go to col 5, not col 3.
	tracker.OpenSpan("bash", "agent")

	_, lines, _ := tracker.Snapshot("agent", "", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))

	// Expect 6 columns: root@0, agent@1, s2@2, null@3, s4@4, bash@5
	require.Len(t, parsed, 6, "expected 6 columns")
	assert.Equal(t, "root", parsed[0].SpanID)
	assert.Equal(t, "agent", parsed[1].SpanID)
	assert.Equal(t, "s2", parsed[2].SpanID)
	assert.Nil(t, parsed[3])
	assert.Equal(t, "s4", parsed[4].SpanID)
	assert.Equal(t, "bash", parsed[5].SpanID)
}

func TestSpanTracker_DeepNestingDepth(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	// A → B → C → D (depths 1, 2, 3, 4).
	tracker.OpenSpan("span-A", "")
	tracker.OpenSpan("span-B", "span-A")
	tracker.OpenSpan("span-C", "span-B")
	tracker.OpenSpan("span-D", "span-C")

	depth, _, _ := tracker.Snapshot("span-A", "", false)
	assert.Equal(t, int32(1), depth)
	depth, _, _ = tracker.Snapshot("span-B", "", false)
	assert.Equal(t, int32(2), depth)
	depth, _, _ = tracker.Snapshot("span-C", "", false)
	assert.Equal(t, int32(3), depth)
	depth, _, _ = tracker.Snapshot("span-D", "", false)
	assert.Equal(t, int32(4), depth)
}

func TestSpanTracker_DepthAfterIntermediateClose(t *testing.T) {
	t.Parallel()

	// A → B → C. Close B. C's depth should still be 3 (not affected
	// by the intermediate parent closing).
	tracker := &SpanTracker{}

	tracker.OpenSpan("span-A", "")
	tracker.OpenSpan("span-B", "span-A")
	tracker.OpenSpan("span-C", "span-B")

	// Verify C is depth 3 before closing B.
	depth, _, _ := tracker.Snapshot("span-C", "", false)
	assert.Equal(t, int32(3), depth)

	// Close B — C's depth must remain 3.
	tracker.CloseSpan("span-B")
	depth, _, _ = tracker.Snapshot("span-C", "", false)
	assert.Equal(t, int32(3), depth)

	// A's depth must remain 1.
	depth, _, _ = tracker.Snapshot("span-A", "", false)
	assert.Equal(t, int32(1), depth)
}

func TestSpanTracker_MultipleChildrenDepth(t *testing.T) {
	t.Parallel()

	// Parent P with three children C1, C2, C3 — all should have same depth.
	tracker := &SpanTracker{}

	tracker.OpenSpan("P", "")
	tracker.OpenSpan("C1", "P")
	tracker.OpenSpan("C2", "P")
	tracker.OpenSpan("C3", "P")

	for _, spanID := range []string{"C1", "C2", "C3"} {
		depth, _, _ := tracker.Snapshot(spanID, "", false)
		assert.Equal(t, int32(2), depth, "depth for %s", spanID)
	}
}

func TestSpanTracker_SnapshotConnectorColor(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	tracker.OpenSpan("span-A", "")
	tracker.OpenSpan("span-B", "")
	colorA := snapshotColor(t, tracker, "span-A")
	colorB := snapshotColor(t, tracker, "span-B")

	// Connector to A should return A's color.
	_, _, connColor := tracker.Snapshot("", "span-A", false)
	assert.Equal(t, int32(colorA), connColor)

	// Connector to B should return B's color.
	_, _, connColor = tracker.Snapshot("", "span-B", false)
	assert.Equal(t, int32(colorB), connColor)

	// No connector returns 0.
	_, _, connColor = tracker.Snapshot("", "", false)
	assert.Equal(t, int32(0), connColor)

	// Connector to nonexistent span returns 0.
	_, _, connColor = tracker.Snapshot("", "nonexistent", false)
	assert.Equal(t, int32(0), connColor)
}

func TestSpanTracker_ConnectorOnNestedChild(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	// A (col 0) → B (col 1). Connect to B while A is active.
	tracker.OpenSpan("span-A", "")
	tracker.OpenSpan("span-B", "span-A")
	colorB := snapshotColor(t, tracker, "span-B")

	// Connector to B: A = active, B = connector.
	_, lines, connColor := tracker.Snapshot("span-A", "span-B", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 2)
	assert.Equal(t, SpanLineActive, parsed[0].Type)
	assert.Equal(t, SpanLineConnector, parsed[1].Type)
	assert.Equal(t, int32(colorB), connColor)

	// Closing connector to B: A = active, B = connector_end.
	_, lines, _ = tracker.Snapshot("span-A", "span-B", true)
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 2)
	assert.Equal(t, SpanLineActive, parsed[0].Type)
	assert.Equal(t, SpanLineConnectorEnd, parsed[1].Type)
}

func TestSpanTracker_ConnectorWithDepthAndPassthrough(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	// A (col 0) → B (col 1) → C (col 2). Connect to A while B, C active.
	tracker.OpenSpan("span-A", "")
	tracker.OpenSpan("span-B", "span-A")
	tracker.OpenSpan("span-C", "span-B")
	colorA := snapshotColor(t, tracker, "span-A")
	colorB := snapshotColor(t, tracker, "span-B")

	_, lines, _ := tracker.Snapshot("", "span-A", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 3)
	assert.Equal(t, SpanLineConnector, parsed[0].Type)
	assert.Equal(t, SpanLineActivePassthrough, parsed[1].Type)
	assert.Equal(t, colorA, parsed[1].PassthroughColor)
	assert.Equal(t, SpanLineActivePassthrough, parsed[2].Type)
	assert.Equal(t, colorA, parsed[2].PassthroughColor)

	// Connect to B: A = active, B = connector, C = active_passthrough.
	_, lines, _ = tracker.Snapshot("span-A", "span-B", false)
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 3)
	assert.Equal(t, SpanLineActive, parsed[0].Type)
	assert.Equal(t, SpanLineConnector, parsed[1].Type)
	assert.Equal(t, SpanLineActivePassthrough, parsed[2].Type)
	assert.Equal(t, colorB, parsed[2].PassthroughColor)
}

func TestSpanTracker_SpanType(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	// GetSpanType returns "" for unknown spans.
	assert.Equal(t, "", tracker.GetSpanType("unknown"))
	assert.Equal(t, "", tracker.GetSpanType(""))

	// SetSpanType stores the type.
	tracker.SetSpanType("span-1", "Grep")
	assert.Equal(t, "Grep", tracker.GetSpanType("span-1"))

	// SetSpanType with empty spanID or spanType is a no-op.
	tracker.SetSpanType("", "Edit")
	tracker.SetSpanType("span-2", "")
	assert.Equal(t, "", tracker.GetSpanType("span-2"))

	// CloseSpan KEEPS the span type; only Reset clears it.
	tracker.SetSpanType("span-3", "Read")
	assert.Equal(t, "Read", tracker.GetSpanType("span-3"))
	tracker.CloseSpan("span-3")
	assert.Equal(t, "Read", tracker.GetSpanType("span-3"))
	tracker.Reset()
	assert.Equal(t, "", tracker.GetSpanType("span-3"))
}

func TestSpanTracker_ParentMapClearedOnAllClose(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	// Open nested spans A → B → C and verify depth works.
	tracker.OpenSpan("span-A", "")
	tracker.OpenSpan("span-B", "span-A")
	tracker.OpenSpan("span-C", "span-B")

	depth, _, _ := tracker.Snapshot("span-C", "", false)
	assert.Equal(t, int32(3), depth)

	// Close all spans in reverse order.
	tracker.CloseSpan("span-C")
	assert.NotEmpty(t, tracker.parentMap, "parentMap should still have entries while spans are active")
	tracker.CloseSpan("span-B")
	assert.NotEmpty(t, tracker.parentMap)
	tracker.CloseSpan("span-A")

	// parentMap should be cleared when all spans are closed.
	assert.Empty(t, tracker.parentMap, "parentMap should be cleared when all spans close")

	// Open new spans and verify depth/ancestry still works after the map was cleared.
	tracker.OpenSpan("span-X", "")
	tracker.OpenSpan("span-Y", "span-X")
	tracker.OpenSpan("span-Z", "span-Y")

	depth, _, _ = tracker.Snapshot("span-Z", "", false)
	assert.Equal(t, int32(3), depth)
	depth, _, _ = tracker.Snapshot("span-Y", "", false)
	assert.Equal(t, int32(2), depth)
	depth, _, _ = tracker.Snapshot("span-X", "", false)
	assert.Equal(t, int32(1), depth)
}

func TestSpanTracker_Reset(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	// Open nested spans and set types.
	tracker.OpenSpan("span-A", "")
	tracker.OpenSpan("span-B", "span-A")
	tracker.SetSpanType("span-A", "Agent")
	tracker.SetSpanType("span-B", "Grep")

	// Verify state exists before reset.
	depth, lines, _ := tracker.Snapshot("span-B", "", false)
	assert.Equal(t, int32(2), depth)
	assert.NotEqual(t, "[]", lines)
	assert.Equal(t, "Agent", tracker.GetSpanType("span-A"))

	// Reset clears everything.
	tracker.Reset()

	depth, lines, _ = tracker.Snapshot("", "", false)
	assert.Equal(t, int32(0), depth)
	assert.Equal(t, "[]", lines)
	assert.Equal(t, "", tracker.GetSpanType("span-A"))
	assert.Equal(t, "", tracker.GetSpanType("span-B"))

	// Reservation slot is cleared — a new reserve returns a valid color.
	c := tracker.ReserveSpanColor("span-X", "")
	assert.GreaterOrEqual(t, c, int32(1))
	assert.LessOrEqual(t, c, int32(spanPaletteSize))

	// Tracker is fully reusable after reset.
	tracker.OpenSpan("span-X", "")
	depth, lines, _ = tracker.Snapshot("span-X", "", false)
	assert.Equal(t, int32(1), depth)

	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 1)
	assert.Equal(t, "span-X", parsed[0].SpanID)
	assert.Equal(t, int(c), parsed[0].Color, "OpenSpan must consume the reserved color")
}

func TestSpanTracker_ResetClearsPending(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}

	tracker.ReserveSpanColor("a", "")
	require.NotNil(t, tracker.pending, "reservation populates pending")

	tracker.Reset()
	assert.Nil(t, tracker.pending, "Reset must clear pending")
}

func TestSpanTracker_ResetClearsDeck(t *testing.T) {
	t.Parallel()

	tracker := newTrackerWithSeed(1)

	// Drain the deck partway by opening and closing a few spans.
	for i := 0; i < 3; i++ {
		spanID := fmt.Sprintf("s%d", i)
		tracker.OpenSpan(spanID, "")
		tracker.CloseSpan(spanID)
	}
	require.NotEmpty(t, tracker.deck, "deck should hold remaining cards mid-round")

	tracker.Reset()
	assert.Empty(t, tracker.deck, "Reset must drop the in-progress deck so the next turn starts with a fresh shuffle")
}

func TestSpanTracker_ColorAvoidsActiveColors(t *testing.T) {
	t.Parallel()

	tracker := newTrackerWithSeed(1)

	// Open spanPaletteSize-1 spans so exactly one color remains free.
	for i := 0; i < spanPaletteSize-1; i++ {
		tracker.OpenSpan(fmt.Sprintf("s%d", i), "")
	}

	// Determine which color is currently free.
	used := make(map[int]bool)
	for i := 0; i < spanPaletteSize-1; i++ {
		used[snapshotColor(t, tracker, fmt.Sprintf("s%d", i))] = true
	}
	freeColor := -1
	for c := 1; c <= spanPaletteSize; c++ {
		if !used[c] {
			freeColor = c
			break
		}
	}
	require.NotEqual(t, -1, freeColor, "exactly one color should be free")

	// The next span MUST get that unique free color.
	tracker.OpenSpan("last", "")
	assert.Equal(t, freeColor, snapshotColor(t, tracker, "last"))
}

func TestSpanTracker_ColorAvoidsParentWhenAvailable(t *testing.T) {
	t.Parallel()

	for seed := uint64(1); seed <= 20; seed++ {
		tracker := newTrackerWithSeed(seed)
		tracker.OpenSpan("parent", "")
		tracker.OpenSpan("child", "parent")

		parentColor := snapshotColor(t, tracker, "parent")
		childColor := snapshotColor(t, tracker, "child")
		assert.NotEqual(t, parentColor, childColor, "child must not share color with parent (seed=%d)", seed)
	}
}

func TestSpanTracker_ExhaustedPaletteAvoidsParentAndAdjacent(t *testing.T) {
	t.Parallel()

	for seed := uint64(1); seed <= 20; seed++ {
		tracker := newTrackerWithSeed(seed)

		// Open 8 root-level spans; this saturates the palette.
		for i := 0; i < spanPaletteSize; i++ {
			tracker.OpenSpan(fmt.Sprintf("s%d", i), "")
		}

		// Open a 9th span as a child of s3 (col 3). Its column lands at 8
		// (rightmost), so the only column-adjacent active span is s7 at col 7.
		tracker.OpenSpan("ninth", "s3")
		ninthColor := snapshotColor(t, tracker, "ninth")
		parentColor := snapshotColor(t, tracker, "s3")
		leftColor := snapshotColor(t, tracker, "s7")

		assert.GreaterOrEqual(t, ninthColor, 1, "color in palette range (seed=%d)", seed)
		assert.LessOrEqual(t, ninthColor, spanPaletteSize, "color in palette range (seed=%d)", seed)
		assert.NotEqual(t, parentColor, ninthColor, "saturated branch must avoid parent color (seed=%d)", seed)
		assert.NotEqual(t, leftColor, ninthColor, "saturated branch must avoid left-adjacent color (seed=%d)", seed)
	}
}

func TestSpanTracker_ReserveMatchesOpenSpan(t *testing.T) {
	t.Parallel()

	tracker := newTrackerWithSeed(42)

	cases := []struct {
		spanID, parentSpanID string
	}{
		{"a", ""},
		{"b", "a"},
		{"c", "a"},
		{"d", "b"},
	}

	for _, tc := range cases {
		reserved := tracker.ReserveSpanColor(tc.spanID, tc.parentSpanID)
		tracker.OpenSpan(tc.spanID, tc.parentSpanID)
		actual := snapshotColor(t, tracker, tc.spanID)
		assert.Equal(t, int(reserved), actual, "spanID=%q: OpenSpan must use the reserved color", tc.spanID)
	}
}

func TestSpanTracker_ReserveIsIdempotentForSameSpanID(t *testing.T) {
	t.Parallel()

	tracker := newTrackerWithSeed(7)

	first := tracker.ReserveSpanColor("a", "")
	second := tracker.ReserveSpanColor("a", "")
	assert.Equal(t, first, second, "repeated reserve for same spanID must return the same color")

	// Reservation for a different ID computes independently.
	other := tracker.ReserveSpanColor("b", "")
	assert.GreaterOrEqual(t, other, int32(1))
	assert.LessOrEqual(t, other, int32(spanPaletteSize))
}

func TestSpanTracker_DistributionUsesAllColors(t *testing.T) {
	t.Parallel()

	tracker := newTrackerWithSeed(99)
	seen := make(map[int]bool, spanPaletteSize)

	for i := 0; i < 200; i++ {
		spanID := fmt.Sprintf("s%d", i)
		tracker.OpenSpan(spanID, "")
		seen[snapshotColor(t, tracker, spanID)] = true
		tracker.CloseSpan(spanID)
	}

	assert.Len(t, seen, spanPaletteSize, "200 root-level openings must observe every palette color at least once")
}

func TestSpanTracker_ShuffleVisitsAllColorsInWindowOf8(t *testing.T) {
	t.Parallel()

	// With shuffle-deck selection, any 8 sequential single-span openings
	// (no concurrent spans constraining the deck) must use all 8 palette
	// colors before any repeats. Repeat across many seeds and across
	// multiple back-to-back windows on the same tracker.
	for seed := uint64(1); seed <= 25; seed++ {
		tracker := newTrackerWithSeed(seed)
		for window := 0; window < 3; window++ {
			seen := make(map[int]bool, spanPaletteSize)
			for i := 0; i < spanPaletteSize; i++ {
				spanID := fmt.Sprintf("w%d-s%d", window, i)
				tracker.OpenSpan(spanID, "")
				seen[snapshotColor(t, tracker, spanID)] = true
				tracker.CloseSpan(spanID)
			}
			assert.Lenf(t, seen, spanPaletteSize,
				"seed=%d window=%d: 8 sequential opens must visit all 8 palette colors", seed, window)
		}
	}
}

func TestSpanTracker_PendingCountsAsInUseForNextReserve(t *testing.T) {
	t.Parallel()

	tracker := newTrackerWithSeed(3)

	first := tracker.ReserveSpanColor("a", "")
	second := tracker.ReserveSpanColor("b", "")

	assert.NotEqual(t, first, second, "pending color from a previous reserve must count as in use")
	assert.GreaterOrEqual(t, second, int32(1))
	assert.LessOrEqual(t, second, int32(spanPaletteSize))
}

func TestSpanTracker_PendingClearedOnReserveDifferentSpan(t *testing.T) {
	t.Parallel()

	tracker := newTrackerWithSeed(5)

	tracker.ReserveSpanColor("a", "")
	bColor := tracker.ReserveSpanColor("b", "")

	// pending now refers to b; opening a recomputes a fresh color.
	tracker.OpenSpan("a", "")
	aColor := snapshotColor(t, tracker, "a")

	assert.GreaterOrEqual(t, aColor, 1)
	assert.LessOrEqual(t, aColor, spanPaletteSize)
	assert.NotEqual(t, int(bColor), aColor, "a's recomputed color must avoid b's pending color (it counts as in use)")
}

func TestSpanTracker_CloseClearsPendingForSameSpan(t *testing.T) {
	t.Parallel()

	tracker := newTrackerWithSeed(11)

	tracker.ReserveSpanColor("a", "")
	require.NotNil(t, tracker.pending)

	tracker.CloseSpan("a")
	assert.Nil(t, tracker.pending, "CloseSpan for the pending span must clear pending")
}

// ActiveSpans is the read side the agent package's test double delegates to. It
// reports each open span WITH its column, in column order, which is the order
// the service layer renders span_lines in.
//
// resolveColumn happens to assign columns in increasing order today, so the
// tracker's own slice is already sorted; ActiveSpans sorts anyway so its
// contract does not rest on that. The assertion below states the contract, not
// the coincidence.
func TestSpanTracker_ActiveSpansReportsOpenSpansByColumn(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	assert.Empty(t, tracker.ActiveSpans(), "an empty tracker holds nothing")

	tracker.OpenSpan("span-A", "")       // col 0
	tracker.OpenSpan("span-B", "span-A") // col 1
	tracker.OpenSpan("span-C", "")       // col 2
	tracker.CloseSpan("span-B")          // frees col 1, leaving a gap

	active := tracker.ActiveSpans()
	require.Len(t, active, 2, "a closed span is gone from the active set")
	assert.Equal(t, "span-A", active[0].SpanID)
	assert.Equal(t, 0, active[0].Column)
	assert.Equal(t, "span-C", active[1].SpanID)
	assert.Equal(t, 2, active[1].Column, "the gap the close left is preserved")
	assert.True(t, slices.IsSortedFunc(active, func(a, b ActiveSpan) int { return a.Column - b.Column }))

	// The returned slice is a copy: mutating it must not corrupt the tracker.
	active[0].SpanID = "clobbered"
	assert.Equal(t, "span-A", tracker.ActiveSpans()[0].SpanID)
}

// ParentOf exposes the parentage the tracker records. It outlives a close, so a
// row persisted after its parent closed still reports the chain it belonged to;
// emptying the active set clears it.
func TestSpanTracker_ParentOf(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	assert.Empty(t, tracker.ParentOf("unknown"), "an unknown span has no parent")

	tracker.OpenSpan("span-A", "")
	tracker.OpenSpan("span-B", "span-A")
	assert.Empty(t, tracker.ParentOf("span-A"), "a root span reports no parent")
	assert.Equal(t, "span-A", tracker.ParentOf("span-B"))

	tracker.CloseSpan("span-B")
	assert.Equal(t, "span-A", tracker.ParentOf("span-B"),
		"parentage outlives a close while any span is still active")

	tracker.CloseSpan("span-A")
	assert.Empty(t, tracker.ParentOf("span-B"), "the last close clears the chain")
}

func TestSpanTracker_FreezePreservesIndependentGeometry(t *testing.T) {
	t.Parallel()
	tracker := &SpanTracker{}
	tracker.OpenSpan("parent", "")
	tracker.OpenSpan("child", "parent")
	depth, lines, color := tracker.Snapshot("parent", "child", true)
	frozen := tracker.Freeze()
	tracker.Reset()
	tracker.OpenSpan("replacement", "")
	actualDepth, actualLines, actualColor := frozen.Snapshot("parent", "child", true)
	assert.Equal(t, depth, actualDepth)
	assert.Equal(t, lines, actualLines)
	assert.Equal(t, color, actualColor)
}

func TestSpanTrackerCapsClosedSpanTypes(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.SetSpanType("active-1", "Bash")
	tracker.OpenSpan("active-1", "")
	tracker.SetSpanType("active-2", "Read")
	tracker.OpenSpan("active-2", "")

	const totalClosed = 1500
	for i := 0; i < totalClosed; i++ {
		id := fmt.Sprintf("closed-%d", i)
		tracker.SetSpanType(id, "Tool")
		tracker.OpenSpan(id, "")
		tracker.CloseSpan(id)
	}

	assert.Equal(t, "Bash", tracker.GetSpanType("active-1"))
	assert.Equal(t, "Read", tracker.GetSpanType("active-2"))

	evictBoundary := totalClosed - maxClosedSpanTypes
	for i := 0; i < evictBoundary; i++ {
		assert.Empty(t, tracker.GetSpanType(fmt.Sprintf("closed-%d", i)), "oldest closed span %d must evict", i)
	}
	for i := evictBoundary; i < totalClosed; i++ {
		assert.Equal(t, "Tool", tracker.GetSpanType(fmt.Sprintf("closed-%d", i)), "recent closed span %d must survive", i)
	}
	assert.LessOrEqual(t, len(tracker.spanTypes), maxClosedSpanTypes+2)
	assert.LessOrEqual(t, len(tracker.closedSpanTypes), maxClosedSpanTypes)
}

func TestSpanTrackerRetainsReopenedAndPendingSpanTypesDuringEviction(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.SetSpanType("S", "Shell")
	tracker.OpenSpan("S", "")
	tracker.CloseSpan("S")
	tracker.OpenSpan("S", "")

	tracker.SetSpanType("P", "PendingTool")
	tracker.OpenSpan("P", "")
	tracker.CloseSpan("P")
	tracker.ReserveSpanColor("P", "")

	for i := 0; i < 1100; i++ {
		id := fmt.Sprintf("other-%d", i)
		tracker.SetSpanType(id, "Other")
		tracker.OpenSpan(id, "")
		tracker.CloseSpan(id)
	}

	assert.Equal(t, "Shell", tracker.GetSpanType("S"), "reopened active span must survive eviction of its earlier closed slot")
	assert.Equal(t, "PendingTool", tracker.GetSpanType("P"), "pending reserved span must survive eviction of its earlier closed slot")
}

func TestSpanTrackerHasActiveSpansAndHasSpan(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	assert.False(t, tracker.HasActiveSpans())
	assert.False(t, tracker.HasSpan(""))
	assert.False(t, tracker.HasSpan("span-1"))

	tracker.OpenSpan("span-1", "")
	assert.True(t, tracker.HasActiveSpans())
	assert.True(t, tracker.HasSpan("span-1"))
	assert.False(t, tracker.HasSpan("span-2"))

	tracker.OpenSpan("span-2", "span-1")
	assert.True(t, tracker.HasActiveSpans())
	assert.True(t, tracker.HasSpan("span-2"))

	tracker.CloseSpan("span-1")
	assert.True(t, tracker.HasActiveSpans())
	assert.False(t, tracker.HasSpan("span-1"))
	assert.True(t, tracker.HasSpan("span-2"))

	tracker.Reset()
	assert.False(t, tracker.HasActiveSpans())
	assert.False(t, tracker.HasSpan("span-2"))
}

func TestSpanTrackerEdgeTransitions(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	assert.False(t, tracker.Reset(), "empty reset is not a transition")
	assert.False(t, tracker.CloseSpan("missing"), "closing while empty is not a transition")

	assert.True(t, tracker.OpenSpan("s1", ""), "0 -> 1 must report change")
	assert.False(t, tracker.OpenSpan("s2", ""), "1 -> 2 must not report change")
	assert.False(t, tracker.OpenSpan("s2", ""), "duplicate open while non-empty must not report change")

	assert.False(t, tracker.CloseSpan("missing"), "closing unknown span while active must not report change")
	assert.False(t, tracker.CloseSpan("s1"), "2 -> 1 must not report change")
	assert.True(t, tracker.CloseSpan("s2"), "1 -> 0 must report change")
	assert.False(t, tracker.CloseSpan("s2"), "duplicate close while empty must not report change")

	assert.True(t, tracker.OpenSpan("s3", ""), "0 -> 1 after close must report change")
	assert.True(t, tracker.Reset(), ">0 -> 0 via Reset must report change")
	assert.False(t, tracker.Reset(), "second Reset must not report change")
}

func TestOpenSpanIsIdempotentForAlreadyActiveSpan(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.ReserveSpanColor("s1", "")
	assert.True(t, tracker.OpenSpan("s1", ""))
	tracker.ReserveSpanColor("s1", "")
	assert.False(t, tracker.OpenSpan("s1", ""))

	active := tracker.ActiveSpans()
	require.Len(t, active, 1, "re-opening an active span must not append a duplicate column")
	assert.Equal(t, "s1", active[0].SpanID)
	assert.Equal(t, 0, active[0].Column)
	assert.Nil(t, tracker.pending, "re-opening an active span must clear its matching pending color reservation")

	_, lines, _ := tracker.Snapshot("", "s1", false)
	var parsed []*SpanLine
	require.NoError(t, json.Unmarshal([]byte(lines), &parsed))
	require.Len(t, parsed, 1)
	require.NotNil(t, parsed[0])
	assert.Equal(t, "s1", parsed[0].SpanID)
	assert.Equal(t, SpanLineConnector, parsed[0].Type)

	assert.True(t, tracker.CloseSpan("s1"), "one CloseSpan must close the single active span")
	assert.Empty(t, tracker.ActiveSpans())
}

func TestSpanTrackerCapsParentMapWhileActiveSpanRemainsOpen(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.OpenSpan("bg-root", "")
	tracker.OpenSpan("bg-mid", "bg-root")
	tracker.OpenSpan("bg-leaf", "bg-mid")
	tracker.CloseSpan("bg-root")
	tracker.CloseSpan("bg-mid")

	const totalClosed = 1500
	for i := 0; i < totalClosed; i++ {
		id := fmt.Sprintf("turn-span-%d", i)
		tracker.OpenSpan(id, "")
		tracker.CloseSpan(id)
	}

	assert.LessOrEqual(t, len(tracker.parentMap), maxClosedParentEntries+3,
		"parentMap must stay capped across closed spans while one span remains open")
	assert.Equal(t, "bg-mid", tracker.ParentOf("bg-leaf"))
	assert.Equal(t, "bg-root", tracker.ParentOf("bg-mid"))
	depth, _, _ := tracker.Snapshot("bg-leaf", "", false)
	assert.Equal(t, int32(3), depth, "active ancestor chain depth must survive pruning")
}

func TestSpanTrackerCapsSetSpanTypeOnlyEntries(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	tracker.SetSpanType("active-1", "Bash")
	tracker.OpenSpan("active-1", "")
	tracker.SetSpanType("active-2", "Read")
	tracker.OpenSpan("active-2", "")

	const totalNoSpan = 1500
	for i := 0; i < totalNoSpan; i++ {
		tracker.SetSpanType(fmt.Sprintf("nospan-%d", i), "Glob")
	}

	assert.Equal(t, "Bash", tracker.GetSpanType("active-1"))
	assert.Equal(t, "Read", tracker.GetSpanType("active-2"))

	evictBoundary := totalNoSpan - maxClosedSpanTypes
	for i := 0; i < evictBoundary; i++ {
		assert.Empty(t, tracker.GetSpanType(fmt.Sprintf("nospan-%d", i)), "oldest SetSpanType-only entry %d must evict", i)
	}
	for i := evictBoundary; i < totalNoSpan; i++ {
		assert.Equal(t, "Glob", tracker.GetSpanType(fmt.Sprintf("nospan-%d", i)), "recent SetSpanType-only entry %d must survive", i)
	}
	assert.LessOrEqual(t, len(tracker.spanTypes), maxClosedSpanTypes+2)
	assert.LessOrEqual(t, len(tracker.closedSpanTypes), maxClosedSpanTypes)
}

func TestSpanTrackerCommitAppliesTransitionsOnlyOnSuccess(t *testing.T) {
	t.Parallel()

	tracker := &SpanTracker{}
	commitErr := errors.New("commit failed")

	// 1. Failed commit must not mutate spans, spanTypes, parentMap, or pending.
	res, err := tracker.Commit(SpanTransition{
		Open: []SpanOpen{{SpanID: "s1", SpanType: "bash", Color: 3}},
	}, func() error { return commitErr })
	require.ErrorIs(t, err, commitErr)
	assert.Equal(t, CommitResult{}, res)
	assert.False(t, tracker.HasSpan("s1"))
	assert.Empty(t, tracker.GetSpanType("s1"))

	// 2. Successful commit ignores empty SpanID, honors Color and SpanType, and opens multiple spans.
	res, err = tracker.Commit(SpanTransition{
		Open: []SpanOpen{
			{SpanID: "", SpanType: "ignored"},
			{SpanID: "s1", SpanType: "bash", Color: 3},
			{SpanID: "s2"},
		},
	}, func() error { return nil })
	require.NoError(t, err)
	assert.Equal(t, CommitResult{BecameActive: true, BecameEmpty: false}, res)
	assert.Equal(t, "bash", tracker.GetSpanType("s1"))
	active := tracker.ActiveSpans()
	require.Len(t, active, 2)
	assert.Equal(t, "s1", active[0].SpanID)
	assert.Equal(t, 3, active[0].ColorIndex)
	assert.Equal(t, "s2", active[1].SpanID)

	// 3. Empty SpanTransition returns zero CommitResult and leaves active spans unchanged.
	assert.True(t, (SpanTransition{}).IsZero())
	res, err = tracker.Commit(SpanTransition{}, func() error { return nil })
	require.NoError(t, err)
	assert.Equal(t, CommitResult{}, res)
	assert.Len(t, tracker.ActiveSpans(), 2)

	// 4. Combined Open and Close in one Commit.
	res, err = tracker.Commit(SpanTransition{
		Open:  []SpanOpen{{SpanID: "s3"}},
		Close: []string{"s1"},
	}, func() error { return nil })
	require.NoError(t, err)
	assert.Equal(t, CommitResult{BecameActive: false, BecameEmpty: false}, res)
	assert.False(t, tracker.HasSpan("s1"))
	assert.True(t, tracker.HasSpan("s2"))
	assert.True(t, tracker.HasSpan("s3"))

	// 5. Closing all remaining spans blocks a concurrent Snapshot until the transition finishes.
	committed := make(chan struct{})
	snapshotLines := make(chan string, 1)
	go func() {
		<-committed
		_, lines, _ := tracker.Snapshot("", "", false)
		snapshotLines <- lines
	}()
	res, err = tracker.Commit(SpanTransition{
		Close: []string{"s2", "s3"},
	}, func() error {
		close(committed)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, CommitResult{BecameActive: false, BecameEmpty: true}, res)
	assert.Empty(t, tracker.ActiveSpans())
	assert.Equal(t, "[]", <-snapshotLines)

	// 6. Nil *SpanTracker forwards commit and returns zero CommitResult.
	var nilTracker *SpanTracker
	res, err = nilTracker.Commit(SpanTransition{Open: []SpanOpen{{SpanID: "x"}}}, func() error { return nil })
	require.NoError(t, err)
	assert.Equal(t, CommitResult{}, res)
	res, err = nilTracker.Commit(SpanTransition{Open: []SpanOpen{{SpanID: "x"}}}, func() error { return commitErr })
	require.ErrorIs(t, err, commitErr)
	assert.Equal(t, CommitResult{}, res)
}

func TestSpanTracker_CommitWithSnapshotBlocksConcurrentResetUntilTransitionApplied(t *testing.T) {
	t.Parallel()
	tracker := &SpanTracker{}
	tracker.OpenSpan("s1", "")

	inCommit := make(chan struct{})
	release := make(chan struct{})
	resetDone := make(chan struct{})

	var (
		gotDepth     int32
		gotSpanLines string
	)
	commitDone := make(chan error, 1)
	go func() {
		_, err := tracker.CommitWithSnapshot(
			SpanTransition{Open: []SpanOpen{{SpanID: "s2", ParentSpanID: "s1"}}},
			&SnapshotRequest{ParentSpanID: "s1", ConnectorSpanID: "s1"},
			func(depth int32, spanLines string, _ int32) error {
				gotDepth = depth
				gotSpanLines = spanLines
				close(inCommit)
				<-release
				return nil
			},
		)
		commitDone <- err
	}()

	<-inCommit
	go func() {
		tracker.Reset()
		close(resetDone)
	}()

	// Reset must remain blocked until CommitWithSnapshot finishes applying the transition.
	select {
	case <-resetDone:
		t.Fatal("Reset completed while CommitWithSnapshot still held the tracker lock")
	default:
	}

	close(release)
	require.NoError(t, <-commitDone)
	<-resetDone

	assert.Equal(t, int32(1), gotDepth)
	assert.Contains(t, gotSpanLines, `"span_id":"s1"`)
	assert.False(t, tracker.HasActiveSpans(), "Reset must clear both s1 and s2 after CommitWithSnapshot completes")
}

func TestSpanTracker_CloneDeepCopiesLiveStateIndependently(t *testing.T) {
	t.Parallel()
	live := &SpanTracker{}
	live.SetSpanType("parent", "Task")
	parentColor := live.ReserveSpanColor("parent", "")
	live.OpenSpan("parent", "")
	live.SetSpanType("child", "Bash")
	live.OpenSpan("child", "parent")
	live.SetSpanType("closed-span", "Read")
	live.OpenSpan("closed-span", "parent")
	live.CloseSpan("closed-span")
	live.ReserveSpanColor("pending-only", "")

	cloned := live.Clone()

	assert.Nil(t, cloned.pending, "Clone must drop unconsumed pending reservations")
	assert.Equal(t, live.ActiveSpans(), cloned.ActiveSpans())
	assert.Equal(t, "Task", cloned.GetSpanType("parent"))
	assert.Equal(t, "Bash", cloned.GetSpanType("child"))
	assert.Equal(t, "Read", cloned.GetSpanType("closed-span"))
	assert.Equal(t, "parent", cloned.ParentOf("child"))
	assert.Equal(t, "parent", cloned.ParentOf("closed-span"))

	// Closing a span on the clone snapshots the exact color and column of the live span.
	liveDepth, liveLines, liveColor := live.Snapshot("", "parent", true)
	cloneDepth, cloneLines, cloneColor := cloned.Snapshot("", "parent", true)
	assert.Equal(t, parentColor, liveColor)
	assert.Equal(t, liveDepth, cloneDepth)
	assert.Equal(t, liveLines, cloneLines)
	assert.Equal(t, liveColor, cloneColor)

	// Mutations on the clone do not affect the live tracker.
	cloned.CloseSpan("child")
	cloned.SetSpanType("parent", "Mutated")
	cloned.OpenSpan("clone-only", "")
	assert.True(t, live.HasSpan("child"))
	assert.False(t, live.HasSpan("clone-only"))
	assert.Equal(t, "Task", live.GetSpanType("parent"))

	// Mutations on the live tracker do not affect the clone.
	live.Reset()
	assert.True(t, cloned.HasSpan("parent"))
	assert.True(t, cloned.HasSpan("clone-only"))
	assert.Equal(t, "Mutated", cloned.GetSpanType("parent"))

	// Cloning an empty tracker returns an independent empty tracker.
	emptyClone := (&SpanTracker{}).Clone()
	assert.False(t, emptyClone.HasActiveSpans())
	assert.True(t, emptyClone.OpenSpan("fresh", ""))
	assert.True(t, emptyClone.HasSpan("fresh"))
}
