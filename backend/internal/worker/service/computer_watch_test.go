package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// startComputerWatch runs a stream of the user, and returns after its first event.
func startComputerWatch(t *testing.T, td *testServiceDispatcher, tabID string, sender channel.ResponseWriter, received *testResponseWriter) (done <-chan struct{}) {
	t.Helper()
	payload, err := proto.Marshal(&leapmuxv1.WatchComputerRequest{TabId: tabID, ViewerId: "owner", Config: &leapmuxv1.MediaStreamConfig{
		MaxWidth: 640, MaxHeight: 480, SupportedCodecs: []leapmuxv1.MediaCodec{leapmuxv1.MediaCodec_MEDIA_CODEC_H264, leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG},
	}})
	require.NoError(t, err)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		dispatchTestRequest(td, context.Background(), computerDirectCaller(), &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerComputerServiceWatchComputerProcedure, Payload: payload}, sender)
	}()
	eventuallyTrue(t, "the first event", func() bool { return len(received.streamsSnapshot()) != 0 })
	t.Cleanup(func() {
		received.deliverStreamRequest(nil, true)
		awaitWatchEnd(t, ended)
	})
	return ended
}

func sendDesktopPacket(t *testing.T, fake *fakeServiceCompanion, tabID string, generation uint64, packet *leapmuxv1.MediaPacket) {
	t.Helper()
	require.NoError(t, fake.write(&computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_MediaPacket{
		MediaPacket: &computeripcv1.MediaPacketEvent{TabId: tabID, SessionGeneration: generation, Packet: packet},
	}}))
}

func desktopPicture(seq uint64, codec leapmuxv1.MediaCodec, keyframe bool, size int) *leapmuxv1.MediaPacket {
	return &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Video{Video: &leapmuxv1.MediaVideoFrame{Seq: seq, Codec: codec, Keyframe: keyframe, Data: make([]byte, size)}}}
}

func streamedPictures(t *testing.T, w *testResponseWriter) []uint64 {
	t.Helper()
	var seqs []uint64
	for _, message := range w.streamsSnapshot() {
		var event leapmuxv1.ComputerEvent
		if len(message.GetPayload()) != 0 && proto.Unmarshal(message.GetPayload(), &event) == nil && event.GetMedia().GetVideo() != nil {
			seqs = append(seqs, event.GetMedia().GetVideo().GetSeq())
		}
	}
	return seqs
}

// The receive loop of a channel serves every stream of it, so one tab that starts must
// not stop the messages of the others.
func TestComputerViewerReportDoesNotWaitForTheStartOfAnotherTab(t *testing.T) {
	t.Parallel()
	svc, td, fake := setupTwoDesktops(t)
	registerComputerTabInMode(t, svc, "comp-a", physicalMode, "")
	registerComputerTabInMode(t, svc, "comp-b", virtualMode, "")
	w := newTestWriter()
	startComputerWatch(t, td, "comp-a", w, w)
	held, release := fake.holdReplies(func(request *computeripcv1.IpcEnvelope) bool { return request.GetStartSession() != nil })
	defer release()
	opening := startComputerCall(td, computerDirectCaller(), inspectComputer, computerQuery("comp-b", "windows"))
	testutil.Receive(t, held, "the start of the other tab")

	report, err := proto.Marshal(&leapmuxv1.WatchComputerRequest{TabId: "comp-a", Config: &leapmuxv1.MediaStreamConfig{MaxWidth: 320, MaxHeight: 240}})
	require.NoError(t, err)
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		w.deliverStreamRequest(report, false)
	}()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("the report of a viewer waited for the start of another tab")
	}
	release()
	require.Empty(t, testutil.Receive(t, opening, "the other tab to open").rejections())
}

func TestUnreadComputerReportKeepsWhatTheViewerSendsOnce(t *testing.T) {
	t.Parallel()
	config := &leapmuxv1.MediaStreamConfig{MaxWidth: 320, MaxHeight: 240}
	merged := mergeComputerUpdate(
		mergeComputerUpdate(nil, &leapmuxv1.WatchComputerRequest{DisplayId: "disp-2", Config: config, Feedback: &leapmuxv1.MediaFeedback{RequestKeyframe: true, LastDecodedSeq: 9}}),
		&leapmuxv1.WatchComputerRequest{Feedback: &leapmuxv1.MediaFeedback{LastDecodedSeq: 4, DecodeQueueDepth: 2}},
	)
	assert.Equal(t, "disp-2", merged.GetDisplayId())
	assert.True(t, proto.Equal(config, merged.GetConfig()))
	assert.True(t, proto.Equal(&leapmuxv1.MediaFeedback{RequestKeyframe: true, LastDecodedSeq: 9, DecodeQueueDepth: 2}, merged.GetFeedback()))

	merged = mergeComputerUpdate(merged, &leapmuxv1.WatchComputerRequest{DisplayId: "disp-1", Config: &leapmuxv1.MediaStreamConfig{MaxWidth: 640}})
	assert.Equal(t, "disp-1", merged.GetDisplayId())
	assert.EqualValues(t, 640, merged.GetConfig().GetMaxWidth())
	assert.True(t, merged.GetFeedback().GetRequestKeyframe(), "an update without feedback keeps the unread one")
}

// A viewer that gets no picture and no error shows its last picture as a live one.
func TestComputerStreamEndsWithAnErrorForAPictureAboveTheMessageLimit(t *testing.T) {
	t.Parallel()
	svc, td, fake := setupComputerServiceTest(t, true)
	const tabID = "comp-large-picture"
	registerTestComputerTab(t, svc, tabID, "")
	generation := ensureComputer(t, svc, tabID, physicalMode, "").GetSessionGeneration()
	w := newTestWriter()
	done := startComputerWatch(t, td, tabID, &budgetedWatchWriter{testResponseWriter: w, budget: 4096}, w)
	sendDesktopPacket(t, fake, tabID, generation, desktopPicture(1, leapmuxv1.MediaCodec_MEDIA_CODEC_H264, true, 8192))
	testutil.Receive(t, done, "the stream to end")
	messages := w.streamsSnapshot()
	last := messages[len(messages)-1]
	require.True(t, last.GetEnd())
	assert.Equal(t, int32(codes.ResourceExhausted), last.GetError().GetCode())
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER, last.GetError().GetDomain())
	assert.Contains(t, last.GetError().GetMessage(), "max_message_size")
	assert.Empty(t, streamedPictures(t, w))
}

func TestComputerStreamDropsAnOptionalEventAboveTheMessageLimit(t *testing.T) {
	t.Parallel()
	svc, td, fake := setupComputerServiceTest(t, true)
	const tabID = "comp-large-cursor"
	registerTestComputerTab(t, svc, tabID, "")
	generation := ensureComputer(t, svc, tabID, physicalMode, "").GetSessionGeneration()
	w := newTestWriter()
	startComputerWatch(t, td, tabID, &budgetedWatchWriter{testResponseWriter: w, budget: 4096}, w)
	sendDesktopPacket(t, fake, tabID, generation, &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Audio{Audio: &leapmuxv1.MediaAudioPacket{Data: make([]byte, 8192)}}})
	sendDesktopPacket(t, fake, tabID, generation, desktopPicture(1, leapmuxv1.MediaCodec_MEDIA_CODEC_H264, true, 100))
	eventuallyTrue(t, "the picture after the dropped event", func() bool { return len(streamedPictures(t, w)) == 1 })
	assert.Empty(t, w.rejections())
}

// brokenPictureWriter fails to send a picture although the stream is live.
type brokenPictureWriter struct{ *testResponseWriter }

func (w brokenPictureWriter) SendStream(ctx context.Context, message *leapmuxv1.InnerStreamMessage) error {
	var event leapmuxv1.ComputerEvent
	if proto.Unmarshal(message.GetPayload(), &event) == nil && event.GetMedia() != nil {
		return errors.New("the channel refused the message")
	}
	return w.testResponseWriter.SendStream(ctx, message)
}

func TestComputerStreamReportsAPictureThatItCannotSend(t *testing.T) {
	t.Parallel()
	svc, td, fake := setupComputerServiceTest(t, true)
	const tabID = "comp-broken-send"
	registerTestComputerTab(t, svc, tabID, "")
	generation := ensureComputer(t, svc, tabID, physicalMode, "").GetSessionGeneration()
	w := newTestWriter()
	done := startComputerWatch(t, td, tabID, brokenPictureWriter{w}, w)
	sendDesktopPacket(t, fake, tabID, generation, desktopPicture(1, leapmuxv1.MediaCodec_MEDIA_CODEC_H264, true, 100))
	testutil.Receive(t, done, "the stream to end")
	messages := w.streamsSnapshot()
	assert.Equal(t, int32(codes.Unavailable), messages[len(messages)-1].GetError().GetCode())
}

// stalledEndWriter holds an End message until its context ends, as a channel does whose
// client no longer reads.
type stalledEndWriter struct {
	*testResponseWriter
	held chan struct{}
	once *sync.Once
}

func (w stalledEndWriter) SendStream(ctx context.Context, message *leapmuxv1.InnerStreamMessage) error {
	if !message.GetEnd() {
		return w.testResponseWriter.SendStream(ctx, message)
	}
	w.once.Do(func() { close(w.held) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(20 * time.Second):
		return errors.New("the End message had no time limit")
	}
}

func TestComputerStreamDoesNotWaitForAClientThatReadsNoEnd(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	const tabID = "comp-stalled-end"
	registerTestComputerTab(t, svc, tabID, "")
	w := newTestWriter()
	stalled := stalledEndWriter{testResponseWriter: w, held: make(chan struct{}), once: &sync.Once{}}
	done := startComputerWatch(t, td, tabID, stalled, w)
	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: tabID})
	testutil.Receive(t, stalled.held, "the End message")
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream waited for a client that does not read")
	}
}

func TestStreamThatEndsBeforeASendStillSendsItsEnd(t *testing.T) {
	t.Parallel()
	inner := newTestWriter()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	sender := watchSender{ResponseWriter: inner, ctx: t.Context()}
	require.ErrorIs(t, sender.SendStream(ctx, &leapmuxv1.InnerStreamMessage{Payload: []byte("picture")}), context.Canceled)
	messages := inner.streamsSnapshot()
	require.Len(t, messages, 1)
	assert.True(t, messages[0].GetEnd())
	assert.Empty(t, messages[0].GetPayload())
}

func TestComputerStreamGoesOnOnlyWithoutAnOptionalEvent(t *testing.T) {
	t.Parallel()
	large := make([]byte, 8192)
	media := func(packet *leapmuxv1.MediaPacket) *leapmuxv1.ComputerEvent {
		return &leapmuxv1.ComputerEvent{Event: &leapmuxv1.ComputerEvent_Media{Media: packet}}
	}
	for name, tc := range map[string]struct {
		event  *leapmuxv1.ComputerEvent
		goesOn bool
	}{
		"a keycap":        {&leapmuxv1.ComputerEvent{Event: &leapmuxv1.ComputerEvent_Keycap{Keycap: &leapmuxv1.ComputerKeycapEvent{Label: string(large)}}}, true},
		"a still patch":   {media(&leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_StillPatch{StillPatch: &leapmuxv1.MediaStillPatch{Image: large}}}), true},
		"a pointer":       {media(&leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Cursor{Cursor: &leapmuxv1.MediaCursorUpdate{Rgba: large}}}), true},
		"a delta picture": {media(desktopPicture(2, leapmuxv1.MediaCodec_MEDIA_CODEC_H264, false, len(large))), false},
		"a state":         {&leapmuxv1.ComputerEvent{Event: &leapmuxv1.ComputerEvent_State{State: &leapmuxv1.ComputerState{BlockedMessage: string(large)}}}, false},
		"a clear frame":   {&leapmuxv1.ComputerEvent{Event: &leapmuxv1.ComputerEvent_ClearFrame{ClearFrame: &leapmuxv1.ComputerClearFrameEvent{Message: string(large)}}}, false},
	} {
		w := newTestWriter()
		sender := watchSender{ResponseWriter: &budgetedWatchWriter{testResponseWriter: w, budget: 4096}, ctx: t.Context()}
		assert.Equal(t, tc.goesOn, sendComputerEvent(t.Context(), sender, tc.event), name)
		if tc.goesOn {
			assert.Empty(t, w.streamsSnapshot(), name)
			continue
		}
		require.Len(t, w.streamsSnapshot(), 1, name)
		assert.Equal(t, int32(codes.ResourceExhausted), w.streamsSnapshot()[0].GetError().GetCode(), name)
	}
}
