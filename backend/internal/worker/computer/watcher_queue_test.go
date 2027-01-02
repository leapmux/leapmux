package computer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func testPointer(cursor *leapmuxv1.MediaCursorUpdate) *leapmuxv1.MediaPacket {
	return &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Cursor{Cursor: cursor}}
}

func openQueueTest(t *testing.T) (*Manager, *Watcher, uint64) {
	t.Helper()
	m := newTestManager(t, ManagerConfig{})
	connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	watch := openTestWatch(t, m, "tab", "viewer", &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 720, EnableAudio: true, SeparateCursor: true})
	discardEvents(watch)
	return m, watch, generation
}

func readEvents(w *Watcher) []*leapmuxv1.ComputerEvent {
	var out []*leapmuxv1.ComputerEvent
	for len(w.events) != 0 {
		out = append(out, <-w.events)
	}
	return out
}

func TestBurstOfSoundAndPointerPositionsKeepsTheStream(t *testing.T) {
	t.Parallel()
	m, watch, generation := openQueueTest(t)
	for i := range 40 {
		pushTestMedia(m, "tab", generation, &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Audio{Audio: &leapmuxv1.MediaAudioPacket{Seq: uint64(i + 1)}}})
		pushTestMedia(m, "tab", generation, testPointer(&leapmuxv1.MediaCursorUpdate{Visible: true, X: float64(i)}))
		m.emitKeycap("tab", generation, "Enter", false)
	}
	pushTestMedia(m, "tab", generation, testVideo(1))
	require.NoError(t, watch.Context().Err())
	events := readEvents(watch)
	assert.Len(t, events, watcherQueueForStateless+1)
	assert.NotNil(t, events[len(events)-1].GetMedia().GetVideo())

	// The pointer rests at its last position, which must arrive without another event of
	// the companion.
	m.sendWaitingPointers()
	last := readEvents(watch)
	require.Len(t, last, 1)
	assert.InDelta(t, 39, last[0].GetMedia().GetCursor().GetX(), 0)
	m.sendWaitingPointers()
	assert.Empty(t, watch.events)
}

func TestImageOfAPointerIsNeverDropped(t *testing.T) {
	t.Parallel()
	m, watch, generation := openQueueTest(t)
	for i := range watcherQueueForStateless + 1 {
		pushTestMedia(m, "tab", generation, testPointer(&leapmuxv1.MediaCursorUpdate{Visible: true, X: float64(i)}))
	}
	pushTestMedia(m, "tab", generation, testPointer(&leapmuxv1.MediaCursorUpdate{Visible: true, X: 100, CursorId: "hand", Rgba: []byte{1, 2, 3, 4}}))
	m.sendWaitingPointers()
	events := readEvents(watch)
	require.Len(t, events, watcherQueueForStateless+1)
	assert.Equal(t, "hand", events[len(events)-1].GetMedia().GetCursor().GetCursorId())
	m.sendWaitingPointers()
	assert.Empty(t, watch.events, "the older position must not arrive after the newer one")
}

func TestPositionsOfTheTwoPointersWaitForEachOther(t *testing.T) {
	t.Parallel()
	m, watch, generation := openQueueTest(t)
	for range watcherQueueForStateless {
		m.emitKeycap("tab", generation, "Enter", false)
	}
	pushTestMedia(m, "tab", generation, testPointer(&leapmuxv1.MediaCursorUpdate{Visible: true, X: 1}))
	m.mu.Lock()
	for _, x := range []float64{2, 3} {
		watch.tryEnqueue(&leapmuxv1.ComputerEvent{Event: &leapmuxv1.ComputerEvent_Media{Media: testPointer(&leapmuxv1.MediaCursorUpdate{Visible: true, X: x, AgentCursor: true})}})
	}
	m.mu.Unlock()
	readEvents(watch)
	m.sendWaitingPointers()
	waiting := readEvents(watch)
	require.Len(t, waiting, 2)
	assert.InDelta(t, 1, waiting[0].GetMedia().GetCursor().GetX(), 0)
	assert.InDelta(t, 3, waiting[1].GetMedia().GetCursor().GetX(), 0)
}

func TestViewerThatJoinsLaterGetsThePointerAndItsImage(t *testing.T) {
	t.Parallel()
	m, first, generation := openQueueTest(t)
	image := &leapmuxv1.MediaCursorUpdate{
		Visible: true, X: 10, Y: 20, CursorId: "hand", HotspotX: 3, HotspotY: 4, Width: 2, Height: 1,
		Rgba: []byte{1, 2, 3, 4, 5, 6, 7, 8}, ImageScale: 2, SessionGeneration: generation,
	}
	pushTestMedia(m, "tab", generation, testPointer(image))
	moved := &leapmuxv1.MediaCursorUpdate{Visible: true, X: 11, Y: 21, CursorId: "hand", SessionGeneration: generation}
	pushTestMedia(m, "tab", generation, testPointer(moved))
	events := readEvents(first)
	require.Len(t, events, 2)
	assert.NotEmpty(t, events[0].GetMedia().GetCursor().GetRgba())
	assert.Empty(t, events[1].GetMedia().GetCursor().GetRgba(), "the viewer has the image already")

	config := &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 720, SeparateCursor: true}
	second := openTestWatch(t, m, "tab", "later", config)
	joined := readEvents(second)
	cursor := joined[len(joined)-1].GetMedia().GetCursor()
	require.NotNil(t, cursor, "the pointer rests, so the companion sends no update")
	assert.Equal(t, []float64{11, 21}, []float64{cursor.GetX(), cursor.GetY()})
	assert.Equal(t, image.GetRgba(), cursor.GetRgba())
	assert.Equal(t, []int32{3, 4, 2, 1}, []int32{cursor.GetHotspotX(), cursor.GetHotspotY(), cursor.GetWidth(), cursor.GetHeight()})
	assert.InDelta(t, 2, cursor.GetImageScale(), 0)

	pushTestMedia(m, "tab", generation, testPointer(moved))
	again := readEvents(second)
	require.Len(t, again, 1)
	assert.Empty(t, again[0].GetMedia().GetCursor().GetRgba())
}

func TestAPauseForgetsThePointer(t *testing.T) {
	t.Parallel()
	for _, private := range []bool{false, true} {
		name := "pause"
		if private {
			name = "Private Entry"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{})
			c := connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			openTestWatch(t, m, "tab", "viewer", nil)
			pushTestMedia(m, "tab", generation, testPointer(&leapmuxv1.MediaCursorUpdate{Visible: true, CursorId: "hand", Rgba: []byte{1, 2, 3, 4}}))
			if private {
				enterPrivateEntry(t, m, "tab", "viewer")
			} else {
				pauseByStopShortcut(t, m, c, "tab")
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			assert.Nil(t, m.sessions["tab"].pointer.last)
			assert.Empty(t, m.sessions["tab"].pointer.shapes)
		})
	}
}

func TestSessionKeepsALimitedNumberOfPointerShapes(t *testing.T) {
	t.Parallel()
	var pointer hostPointer
	for i := range maxPointerShapes + 5 {
		pointer.keep(1, &leapmuxv1.MediaCursorUpdate{CursorId: string(rune('a' + i)), Rgba: []byte{byte(i)}})
	}
	pointer.keep(1, &leapmuxv1.MediaCursorUpdate{CursorId: string(rune('a' + maxPointerShapes)), Rgba: []byte{99}})
	assert.Len(t, pointer.shapes, maxPointerShapes)
	assert.Nil(t, pointer.shape("a"))
	assert.Equal(t, []byte{99}, pointer.shape(string(rune('a'+maxPointerShapes))).GetRgba())
	pointer.keep(2, &leapmuxv1.MediaCursorUpdate{})
	assert.Empty(t, pointer.shapes, "the companion sends each image again in a new session")
}

func TestLongBatchOfAnAgentKeepsTheStreamOfASlowViewer(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	watch := openTestWatch(t, m, "tab", "viewer", nil)
	grantControl(t, m, "tab", controllerAgent, "")
	actions := make([]*leapmuxv1.ComputerAction, 2*watcherQueueSize)
	for i := range actions {
		actions[i] = testClick()
	}
	_, err := act(t, m, actorAgent, "agent", generation, actions...)
	require.NoError(t, err)
	require.NoError(t, watch.Context().Err())
	readEvents(watch)
	m.announceAudit()
	last := readEvents(watch)
	require.Len(t, last, 1)
	assert.Equal(t, m.SessionState("tab").GetAuditSeq(), last[0].GetState().GetAuditSeq())
}
