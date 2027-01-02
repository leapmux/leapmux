package computer

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
)

func TestRequestThatEndsDuringItsWriteKeepsTheSharedConnection(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	m.mu.Lock()
	companion := m.companion
	m.mu.Unlock()

	// The companion works on another request and reads nothing.
	arrived, release := c.hold(t, isInspect)
	inspected := inBackground(func() error {
		_, err := m.Inspect(t.Context(), inspectQuery("tab", "ocr"), "")
		return err
	})
	await(t, arrived)
	awaitWriteSlot(t, companion, false)
	ctx, cancel := context.WithCancel(t.Context())
	encoded := inBackground(func() error {
		_, err := m.BrowserFrameTranscoder().EncodeLive(ctx, "browser", []byte{0xff, 0xd8}, leapmuxv1.MediaCodec_MEDIA_CODEC_H264, true)
		return err
	})
	// The request ends when half of its frame is on the wire.
	var header [4]byte
	_, err := io.ReadFull(c.conn, header[:])
	require.NoError(t, err)
	cancel()
	require.ErrorIs(t, await(t, encoded), context.Canceled)
	_, err = io.ReadFull(c.conn, make([]byte, binary.BigEndian.Uint32(header[:])))
	require.NoError(t, err, "the write must finish without its caller")

	release()
	require.NoError(t, await(t, inspected))
	_, err = m.Inspect(t.Context(), inspectQuery("tab", "ocr"), "")
	require.NoError(t, err)
	assert.Equal(t, statusActive, m.SessionState("tab").GetStatus())
	assert.True(t, m.Availability(t.Context()).GetCompanionConnected())
}

func TestBlockedWriteClosesTheConnectionOnlyAtItsOwnLimit(t *testing.T) {
	t.Parallel()
	const limit = 200 * time.Millisecond
	local, peer := net.Pipe()
	t.Cleanup(func() { _ = peer.Close() })
	companion := &companionConn{
		conn: local, writeTimeout: limit,
		closed: make(chan struct{}), pending: make(map[uint64]chan *computeripcv1.IpcEnvelope),
	}
	t.Cleanup(companion.close)
	ctx, cancel := context.WithCancel(t.Context())
	started := time.Now()
	called := inBackground(func() error {
		_, err := companion.call(ctx, &computeripcv1.IpcEnvelope{})
		return err
	})
	// The write began, and then the peer reads nothing more.
	_, err := peer.Read(make([]byte, 1))
	require.NoError(t, err)
	cancel()
	require.ErrorIs(t, await(t, called), context.Canceled)
	await(t, companion.closed)
	assert.GreaterOrEqual(t, time.Since(started), limit, "the end of one request closed the connection of all sessions")
	_, err = companion.call(t.Context(), &computeripcv1.IpcEnvelope{})
	require.ErrorContains(t, err, "disconnected")
}

func TestOversizedRequestFailsAlone(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	_, err := m.Act(t.Context(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{
		TabId: "tab", SessionGeneration: generation, StopOnError: true,
		Actions: []*leapmuxv1.ComputerAction{computeraction.ClipboardWrite(strings.Repeat("x", maxIPCFrameBytes+1))},
	})
	require.ErrorContains(t, err, "too large")
	assert.Empty(t, c.requestsWhere(isAction))
	assert.Equal(t, statusActive, m.SessionState("tab").GetStatus())
	_, err = m.Inspect(t.Context(), inspectQuery("tab", "ocr"), "")
	require.NoError(t, err)
}

func TestRepeatedAcknowledgementsKeepTheStreamConfiguration(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "")
	config := &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 800, MaxFps: 30}
	first := openTestWatch(t, m, "tab", "viewer-1", nil)
	second := openTestWatch(t, m, "tab", "viewer-2", nil)
	require.Nil(t, first.ApplyFeedback(t.Context(), "disp-1", config, nil))
	require.Nil(t, second.ApplyFeedback(t.Context(), "disp-2", config, nil))
	c.forgetRequests(t, m)

	for range 5 {
		require.Nil(t, first.ApplyFeedback(t.Context(), "", config, &leapmuxv1.MediaFeedback{DecodeQueueDepth: 1}))
		require.Nil(t, second.ApplyFeedback(t.Context(), "disp-2", config, &leapmuxv1.MediaFeedback{DecodeQueueDepth: 1}))
	}
	settle(t, m)
	assert.Empty(t, c.requestsWhere(isStreamConfig))
	assert.Len(t, c.requestsWhere(isFeedback), 10)
	assert.Equal(t, "disp-2", m.SessionState("tab").GetActiveDisplayId())

	// A resize sends the new size, and leaves the display that the other viewer selected.
	resized := &leapmuxv1.MediaStreamConfig{MaxWidth: 1400, MaxHeight: 800, MaxFps: 30}
	require.Nil(t, first.ApplyFeedback(t.Context(), "", resized, nil))
	sent := c.awaitRequest(t, isStreamConfig).GetUpdateStreamConfig()
	assert.Empty(t, sent.GetDisplayId())
	assert.Equal(t, "disp-2", m.SessionState("tab").GetActiveDisplayId())

	require.Nil(t, first.ApplyFeedback(t.Context(), "disp-1", nil, nil))
	assert.Equal(t, "disp-1", m.SessionState("tab").GetActiveDisplayId(), "a viewer can select the display of its first choice again")
}

func TestEndOfABrowserStreamReleasesItsEncoder(t *testing.T) {
	t.Parallel()
	const h264, av1 = leapmuxv1.MediaCodec_MEDIA_CODEC_H264, leapmuxv1.MediaCodec_MEDIA_CODEC_AV1
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	transcoder := &companionFrameTranscoder{manager: m}
	encode := func(tabID string, codec leapmuxv1.MediaCodec) string {
		t.Helper()
		c.forgetRequests(t, m)
		_, err := transcoder.EncodeLive(t.Context(), tabID, []byte{0xff, 0xd8}, codec, true)
		require.NoError(t, err)
		return c.awaitRequest(t, func(e *computeripcv1.IpcEnvelope) bool { return e.GetTranscodeFrame() != nil }).GetTranscodeFrame().GetStreamId()
	}
	ended := func() []string {
		t.Helper()
		settle(t, m)
		var ids []string
		for _, request := range c.requestsWhere(func(e *computeripcv1.IpcEnvelope) bool { return e.GetEndTranscodeStream() != nil }) {
			assert.Zero(t, request.GetRequestId(), "the companion sends no reply")
			ids = append(ids, request.GetEndTranscodeStream().GetStreamId())
		}
		return ids
	}

	left := []string{encode("left", h264), encode("left", h264), encode("left", av1)}
	require.Equal(t, left[0], left[1])
	right := encode("right", h264)
	transcoder.EndLive("left")
	assert.ElementsMatch(t, []string{left[0], left[2]}, ended())
	c.forgetRequests(t, m)
	transcoder.EndLive("left")
	assert.Empty(t, ended(), "the tab has no open encoder")
	transcoder.EndLive("right")
	assert.Equal(t, []string{right}, ended())

	recording, err := transcoder.StartRecordingEncoder()
	require.NoError(t, err)
	c.forgetRequests(t, m)
	_, _, err = recording.Encode([]byte{0xff, 0xd8}, 0, true)
	require.NoError(t, err)
	stream := c.awaitRequest(t, func(e *computeripcv1.IpcEnvelope) bool { return e.GetTranscodeFrame() != nil }).GetTranscodeFrame().GetStreamId()
	require.NoError(t, recording.Close())
	assert.Equal(t, []string{stream}, ended())

	// The end of the connection releases every encoder.
	m.mu.Lock()
	companion := m.companion
	m.mu.Unlock()
	m.detachCompanion(companion)
	require.NoError(t, recording.Close())
	transcoder.EndLive("right")
}

func TestAcknowledgementDoesNotWaitForAnotherSessionThatStarts(t *testing.T) {
	t.Parallel()
	config := &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 720}
	for _, tc := range []struct {
		name      string
		displayID string
		config    *leapmuxv1.MediaStreamConfig
	}{
		{name: "feedback alone"},
		{name: "feedback with the present configuration and display", displayID: "disp-1", config: config},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{})
			c := connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			watch := openTestWatch(t, m, "tab", "viewer", config)
			require.Nil(t, watch.ApplyFeedback(t.Context(), "disp-1", nil, nil))
			pushTestMedia(m, "tab", generation, testVideo(1))
			c.forgetRequests(t, m)
			m.mu.Lock()
			companion := m.companion
			m.mu.Unlock()
			arrived, release := c.hold(t, isStart)
			opened := inBackground(func() error {
				_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "other", Mode: modeVirtual, BoundAgentID: "agent"})
				return err
			})
			await(t, arrived)
			awaitWriteSlot(t, companion, false)

			acknowledged := inBackground(func() *DomainError {
				return watch.ApplyFeedback(t.Context(), tc.displayID, tc.config, &leapmuxv1.MediaFeedback{LastDecodedSeq: 1, DecodeQueueDepth: 2})
			})
			awaitWriteSlot(t, companion, true) // The feedback is on its way while the other session starts.
			release()
			require.Nil(t, await(t, acknowledged))
			require.NoError(t, await(t, opened))
			settle(t, m)
			feedback := c.requestsWhere(isFeedback)
			require.Len(t, feedback, 1)
			assert.Equal(t, uint64(1), feedback[0].GetMediaFeedback().GetFeedback().GetLastDecodedSeq())
			assert.Empty(t, c.requestsWhere(isStreamConfig))
		})
	}
}

// `leapmux daemon worker computer check` sends this request.
func TestALocalConnectionGetsTheAvailabilityAndKeepsTheCompanion(t *testing.T) {
	t.Parallel()
	m, err := startManager(ManagerConfig{SocketURL: locallistentest.UniqueListenURL(t, "comp-avail")})
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(m) })
	require.NoError(t, setLocalPolicy(t, m, policyControl))

	available, err := RequestAvailability(t.Context(), m.SocketURL())
	require.NoError(t, err)
	assert.False(t, available.GetCompanionConnected())
	assert.Equal(t, policyControl, available.GetEffectivePolicy())

	connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	companion := presentCompanion(m)
	available, err = RequestAvailability(t.Context(), m.SocketURL())
	require.NoError(t, err)
	assert.True(t, available.GetCompanionConnected())
	assert.Equal(t, []string{"test-h264"}, available.GetHwEncoders(), "the answer holds what the companion reports")
	assert.Same(t, companion, presentCompanion(m))
	assert.Equal(t, statusActive, m.SessionState("tab").GetStatus())
}

// encodedSizes answers each picture to encode with the size that the companion gives it: the
// requested one, or else the size of the picture itself.
func (c *testCompanion) encodedSizes(pictures ...[2]int32) {
	next := 0
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		transcode := request.GetTranscodeFrame()
		if transcode == nil {
			return nil, false
		}
		size := pictures[next]
		next++
		if transcode.GetFitWidth() > 0 && transcode.GetFitHeight() > 0 {
			size = [2]int32{transcode.GetFitWidth(), transcode.GetFitHeight()}
		}
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_TranscodeFrameResp{TranscodeFrameResp: &computeripcv1.TranscodeFrameResponse{
			Frame: &leapmuxv1.MediaVideoFrame{
				Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, Keyframe: true, EncodedWidth: size[0], EncodedHeight: size[1],
				CodecConfig: []byte{1, 66, 0, 10, 255, 225, 0, 4, 103, 66, 0, 10, 1, 0, 2, 104, 1}, Data: []byte{0, 0, 0, 1, 0x65, 0x88},
			},
		}}}, true
	})
}

func (c *testCompanion) requestedSizes() [][2]int32 {
	var sizes [][2]int32
	for _, request := range c.requestsWhere(func(e *computeripcv1.IpcEnvelope) bool { return e.GetTranscodeFrame() != nil }) {
		sizes = append(sizes, [2]int32{request.GetTranscodeFrame().GetFitWidth(), request.GetTranscodeFrame().GetFitHeight()})
	}
	return sizes
}

// A resize of the window changes the picture of a page, and a player on a Mac stops at a
// picture of another size.
func TestARecordingOfABrowserTabKeepsTheSizeOfItsFirstPicture(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{DataDir: t.TempDir()})
	c := connectTestCompanion(t, m)
	c.encodedSizes([2]int32{640, 360}, [2]int32{480, 640}, [2]int32{1280, 800}, [2]int32{390, 844}, [2]int32{390, 844})
	rec, err := m.recorder.Start(mediarecord.StartOptions{
		Kind: mediarecord.BrowserKind, TabID: "browser", ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4,
	})
	require.NoError(t, err)
	encoder, err := m.BrowserFrameTranscoder().StartRecordingEncoder()
	require.NoError(t, err)
	for i := range int64(3) {
		sample, _, err := encoder.Encode([]byte{0xff, 0xd8}, i*100, true)
		require.NoError(t, err)
		assert.Equal(t, []int{640, 360}, []int{sample.EncodedWidth, sample.EncodedHeight})
		assert.True(t, m.recorder.AppendFMP4Sample(rec, sample), "the recording continues after a resize")
	}
	m.recorder.Stop(rec, "")
	assert.EqualValues(t, 3, m.recorder.List(mediarecord.BrowserKind, "browser")[0].GetFrameCount())
	assert.Equal(t, [][2]int32{{0, 0}, {640, 360}, {640, 360}}, c.requestedSizes())

	// The next recording begins with the size that the page has then.
	next, err := m.BrowserFrameTranscoder().StartRecordingEncoder()
	require.NoError(t, err)
	sample, _, err := next.Encode([]byte{0xff, 0xd8}, 0, true)
	require.NoError(t, err)
	assert.Equal(t, []int{390, 844}, []int{sample.EncodedWidth, sample.EncodedHeight})
	// A viewer shows each picture in its own size.
	live, err := m.BrowserFrameTranscoder().EncodeLive(t.Context(), "browser", []byte{0xff, 0xd8}, leapmuxv1.MediaCodec_MEDIA_CODEC_H264, true)
	require.NoError(t, err)
	assert.EqualValues(t, 390, live.EncodedWidth)
	assert.Equal(t, [][2]int32{{0, 0}, {0, 0}}, c.requestedSizes()[3:])
}

func TestAPictureThatFailedGivesARecordingNoSize(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	c.refuse(func(e *computeripcv1.IpcEnvelope) bool { return e.GetTranscodeFrame() != nil })
	encoder, err := m.BrowserFrameTranscoder().StartRecordingEncoder()
	require.NoError(t, err)
	_, _, err = encoder.Encode([]byte{0xff, 0xd8}, 0, true)
	require.Error(t, err)
	c.encodedSizes([2]int32{640, 360})
	sample, _, err := encoder.Encode([]byte{0xff, 0xd8}, 100, true)
	require.NoError(t, err)
	assert.Equal(t, 640, sample.EncodedWidth)
	assert.Equal(t, [][2]int32{{0, 0}, {0, 0}}, c.requestedSizes())
}
