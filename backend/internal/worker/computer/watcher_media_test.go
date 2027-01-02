package computer

import (
	"math"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestCompanionGetsTheRoundTripThatTheWorkerMeasured(t *testing.T) {
	t.Parallel()
	clock := quartz.NewMock(t)
	m := newTestManager(t, ManagerConfig{Clock: clock})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	watch := openTestWatch(t, m, "tab", "viewer", fullHDConfig())
	// The mock clock stops at each tick of the Manager, so it goes in small steps.
	pass := func(duration time.Duration) {
		for ; duration > 0; duration -= 20 * time.Millisecond {
			clock.Advance(20 * time.Millisecond).MustWait(t.Context())
		}
	}
	// acknowledge returns the round trip that the companion gets.
	acknowledge := func(seq uint64, after time.Duration) uint32 {
		t.Helper()
		pass(after)
		c.forgetRequests(t, m)
		require.Nil(t, watch.ApplyFeedback(t.Context(), "", nil, &leapmuxv1.MediaFeedback{LastDecodedSeq: seq, EstimatedRttMs: 9_999}))
		return c.awaitRequest(t, isFeedback).GetMediaFeedback().GetFeedback().GetEstimatedRttMs()
	}

	pushTestMedia(m, "tab", generation, testVideo(1))
	assert.EqualValues(t, 160, acknowledge(1, 160*time.Millisecond), "the Worker ignores the value of the client")
	assert.EqualValues(t, 160, acknowledge(1, time.Second), "a repeated acknowledgement measures nothing")

	pushTestMedia(m, "tab", generation, testVideo(2))
	assert.EqualValues(t, 240, acknowledge(2, 800*time.Millisecond), "one slow picture changes the value by an eighth")

	// The viewer acknowledges two pictures at once.
	pushTestMedia(m, "tab", generation, testVideo(3))
	pass(500 * time.Millisecond)
	pushTestMedia(m, "tab", generation, testVideo(4))
	assert.EqualValues(t, 230, acknowledge(4, 160*time.Millisecond), "the newest picture gives the round trip")

	pushTestMedia(m, "tab", generation, testVideo(5))
	assert.EqualValues(t, 201, acknowledge(5, 0))
}

func TestStaleAcknowledgementKeepsTheRestOfTheReport(t *testing.T) {
	t.Parallel()
	media := watcherMedia{generation: 1, firstNative: 5, firstDelivered: 5, lastDelivered: 8, estimatedRTT: 20 * time.Millisecond}
	now := time.Now()
	assert.Nil(t, media.feedback(1, nil, now))
	assert.Nil(t, media.feedback(1, &leapmuxv1.MediaFeedback{LastDecodedSeq: 9, EstimatedRttMs: 3}, now), "nothing remains of it")
	for _, seq := range []uint64{4, 9} {
		report := media.feedback(1, &leapmuxv1.MediaFeedback{LastDecodedSeq: seq, RequestKeyframe: true, DecodeQueueDepth: 3}, now)
		require.NotNil(t, report)
		assert.Zero(t, report.GetLastDecodedSeq())
		assert.True(t, report.GetRequestKeyframe())
		assert.EqualValues(t, 3, report.GetDecodeQueueDepth())
		assert.EqualValues(t, 20, report.GetEstimatedRttMs())
	}
	old := media.feedback(2, &leapmuxv1.MediaFeedback{LastDecodedSeq: 6, RequestKeyframe: true}, now)
	assert.Zero(t, old.GetLastDecodedSeq(), "the picture belongs to an earlier session")
	assert.True(t, old.GetRequestKeyframe())
}

func TestViewerThatAcknowledgesNothingKeepsALimitedList(t *testing.T) {
	t.Parallel()
	var media watcherMedia
	now := time.Now()
	for seq := range uint64(3 * maxSentPictures) {
		media.recordDelivery(seq+1, now)
	}
	assert.Len(t, media.sent, maxSentPictures)
	media.measureRoundTrip(1, now.Add(time.Second))
	assert.Zero(t, media.estimatedRTT, "the Worker does not know the time of that picture any more")
	media.measureRoundTrip(3*maxSentPictures, now.Add(time.Second))
	assert.Equal(t, time.Second, media.estimatedRTT)
	assert.Empty(t, media.sent)
}

func TestViewerWithItsOwnSequenceSharesTheBytesOfAPicture(t *testing.T) {
	t.Parallel()
	watch := &Watcher{media: watcherMedia{generation: 1, lastDelivered: 40}}
	picture := &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Video{Video: &leapmuxv1.MediaVideoFrame{
		Seq: 7, Keyframe: true, Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, EncodedWidth: 640, DisplayId: "disp-1",
		Data: []byte("picture"), CodecConfig: []byte("config"),
	}}}
	patch := &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_StillPatch{StillPatch: &leapmuxv1.MediaStillPatch{
		Seq: 8, BaseVideoSeq: 7, X: 5, Image: []byte("patch"),
	}}}
	originalPicture, originalPatch := proto.CloneOf(picture), proto.CloneOf(patch)

	delivered := watch.mediaForViewer(1, picture, time.Now())
	assert.EqualValues(t, 41, delivered.GetVideo().GetSeq())
	assert.Same(t, &picture.GetVideo().GetData()[0], &delivered.GetVideo().GetData()[0])
	assert.Same(t, &picture.GetVideo().GetCodecConfig()[0], &delivered.GetVideo().GetCodecConfig()[0])
	delivered.GetVideo().Seq = 7
	assert.True(t, proto.Equal(originalPicture, delivered), "each other field is the same")
	assert.True(t, proto.Equal(originalPicture, picture), "another viewer gets the original")

	delivered = watch.mediaForViewer(1, patch, time.Now())
	assert.EqualValues(t, 42, delivered.GetStillPatch().GetSeq())
	assert.EqualValues(t, 41, delivered.GetStillPatch().GetBaseVideoSeq())
	assert.Same(t, &patch.GetStillPatch().GetImage()[0], &delivered.GetStillPatch().GetImage()[0])
	delivered.GetStillPatch().Seq, delivered.GetStillPatch().BaseVideoSeq = 8, 7
	assert.True(t, proto.Equal(originalPatch, delivered))
	assert.True(t, proto.Equal(originalPatch, patch))
}

func TestTheSharedPictureIsLargeEnoughForEachPane(t *testing.T) {
	t.Parallel()
	pane := func(width, height int32, ratio float64) *leapmuxv1.MediaStreamConfig {
		return &leapmuxv1.MediaStreamConfig{MaxWidth: width, MaxHeight: height, DevicePixelRatio: ratio}
	}
	h264 := leapmuxv1.MediaCodec_MEDIA_CODEC_H264
	jpeg := leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG
	withCodecs := func(config *leapmuxv1.MediaStreamConfig, codecs ...leapmuxv1.MediaCodec) *leapmuxv1.MediaStreamConfig {
		config.SupportedCodecs = codecs
		return config
	}
	for name, tc := range map[string]struct {
		panes []*leapmuxv1.MediaStreamConfig
		want  *leapmuxv1.MediaStreamConfig
	}{
		"one pane":                                {panes: []*leapmuxv1.MediaStreamConfig{pane(1000, 700, 1)}, want: pane(1000, 700, 1)},
		"a small pane that opens later":           {panes: []*leapmuxv1.MediaStreamConfig{pane(2560, 1440, 1), pane(1000, 700, 1)}, want: pane(2560, 1440, 1)},
		"a large pane that opens later":           {panes: []*leapmuxv1.MediaStreamConfig{pane(1000, 700, 1), pane(2560, 1440, 1)}, want: pane(2560, 1440, 1)},
		"a smaller pane with more pixels":         {panes: []*leapmuxv1.MediaStreamConfig{pane(1000, 700, 2), pane(1600, 900, 1)}, want: pane(1000, 700, 2)},
		"a low and wide pane beside a taller one": {panes: []*leapmuxv1.MediaStreamConfig{pane(1600, 400, 1), pane(1400, 900, 1)}, want: pane(1600, 900, 1)},
		"the taller pane has another pixel ratio": {panes: []*leapmuxv1.MediaStreamConfig{pane(1000, 300, 2), pane(1400, 901, 1)}, want: pane(1000, 451, 2)},
		"a pixel ratio that no display has":       {panes: []*leapmuxv1.MediaStreamConfig{pane(1000, 700, math.NaN()), pane(1200, 800, math.Inf(1)), pane(1100, 750, -2)}, want: pane(1200, 800, math.Inf(1))},
		"a height that no display has":            {panes: []*leapmuxv1.MediaStreamConfig{pane(1000, 700, 0.5), pane(100, math.MaxInt32, 1)}, want: pane(1000, math.MaxInt32, 0.5)},
		"the codecs of both panes": {
			panes: []*leapmuxv1.MediaStreamConfig{withCodecs(pane(2560, 1440, 1), h264, jpeg), withCodecs(pane(1000, 700, 1), jpeg)},
			want:  withCodecs(pane(2560, 1440, 1), jpeg),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var watchers []*Watcher
			for i, config := range tc.panes {
				watchers = append(watchers, &Watcher{id: uint64(i + 1), streamConfig: proto.CloneOf(config)})
			}
			got, compatible := sharedTierConfig(watchers)
			assert.True(t, compatible)
			assert.True(t, proto.Equal(tc.want, got), "got %v", got)
			for i, config := range tc.panes {
				assert.True(t, proto.Equal(config, watchers[i].streamConfig), "the configuration of pane %d stays", i)
			}
		})
	}
}

func TestANewPaneMakesNoOtherPictureSmaller(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	width := func() int32 {
		return c.awaitRequest(t, isStreamConfig).GetUpdateStreamConfig().GetStreamConfig().GetMaxWidth()
	}
	large := openTestWatch(t, m, "tab", "viewer-1", &leapmuxv1.MediaStreamConfig{MaxWidth: 2560, MaxHeight: 1440, MaxFps: 30})
	assert.EqualValues(t, 2560, width())
	c.forgetRequests(t, m)
	openTestWatch(t, m, "tab", "viewer-2", &leapmuxv1.MediaStreamConfig{MaxWidth: 1000, MaxHeight: 700, MaxFps: 30})
	assert.EqualValues(t, 2560, width())
	c.forgetRequests(t, m)
	large.Close()
	assert.EqualValues(t, 1000, width(), "the smaller pane needs no larger picture alone")
}

// pushTierVideo sends one picture of one of the two encoders.
func pushTierVideo(m *Manager, generation uint64, lowTier bool, seq uint64) {
	m.handleCompanionEvent(presentCompanion(m), &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_MediaPacket{
		MediaPacket: &computeripcv1.MediaPacketEvent{TabId: "tab", SessionGeneration: generation, LowTier: lowTier, Packet: testVideo(seq)},
	}})
}

func TestAViewerThatFellBehindGetsTheSmallStream(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	fast := openTestWatch(t, m, "tab", "fast", fullHDConfig())
	slow := openTestWatch(t, m, "tab", "slow", fullHDConfig())
	settle(t, m)
	assert.Nil(t, c.awaitRequest(t, isStreamConfig).GetUpdateStreamConfig().GetLowTierConfig(), "both start with the large stream")
	discardEvents(fast, slow)
	seq := uint64(0)
	for slow.Context().Err() == nil {
		seq++
		require.LessOrEqual(t, seq, uint64(watcherQueueSize+1))
		pushTierVideo(m, generation, false, seq)
		discardEvents(fast)
	}
	slow.Close()
	c.forgetRequests(t, m)

	// The pane connects again with the same viewer ID.
	again := openTestWatch(t, m, "tab", "slow", fullHDConfig())
	settle(t, m)
	update := c.awaitRequest(t, isStreamConfig).GetUpdateStreamConfig()
	assert.EqualValues(t, 1920, update.GetStreamConfig().GetMaxWidth())
	require.NotNil(t, update.GetLowTierConfig())
	requested := c.awaitRequest(t, isFeedback).GetMediaFeedback()
	assert.True(t, requested.GetLowTier())
	assert.True(t, requested.GetFeedback().GetRequestKeyframe())
	discardEvents(fast, again)
	pushTierVideo(m, generation, false, seq+1)
	assert.Len(t, readEvents(fast), 1, "the fast viewer continues")
	assert.Empty(t, again.events)
	pushTierVideo(m, generation, true, 1)
	assert.Len(t, readEvents(again), 1)
	assert.Empty(t, fast.events)

	// A hidden view gets a new chance when it shows again.
	c.forgetRequests(t, m)
	require.Nil(t, again.ApplyFeedback(t.Context(), "", &leapmuxv1.MediaStreamConfig{}, nil))
	require.Nil(t, again.ApplyFeedback(t.Context(), "", fullHDConfig(), nil))
	settle(t, m)
	assert.Nil(t, c.awaitRequest(t, isStreamConfig).GetUpdateStreamConfig().GetLowTierConfig())
	discardEvents(fast, again)
	pushTierVideo(m, generation, false, seq+2)
	assert.Len(t, readEvents(again), 1)
}

func TestASlowViewerThatIsAloneGetsTheLargeStream(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	slow := openTestWatch(t, m, "tab", "slow", fullHDConfig())
	for seq := range uint64(2 * watcherQueueSize) {
		pushTierVideo(m, generation, false, seq+1)
	}
	require.Error(t, slow.Context().Err())
	slow.Close()
	c.forgetRequests(t, m)
	again := openTestWatch(t, m, "tab", "slow", fullHDConfig())
	settle(t, m)
	update := c.awaitRequest(t, isStreamConfig).GetUpdateStreamConfig()
	assert.EqualValues(t, 1920, update.GetStreamConfig().GetMaxWidth())
	assert.Nil(t, update.GetLowTierConfig())
	discardEvents(again)
	pushTierVideo(m, generation, false, 2*watcherQueueSize+1)
	assert.Len(t, readEvents(again), 1)
}
