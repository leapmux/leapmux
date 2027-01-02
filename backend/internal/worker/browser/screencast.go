package browser

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"sync"
	"time"

	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/coder/quartz"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
	"github.com/leapmux/leapmux/util/ctxutil"
	"github.com/leapmux/leapmux/util/imageheader"
)

const (
	// screencastQuality is the JPEG quality of the frames.
	screencastQuality = 70
	// maxScreencastWidth and maxScreencastHeight cap a frame, in device px.
	maxScreencastWidth  = 2560
	maxScreencastHeight = 1600
	// maxScreencastDPR caps the device pixel ratio used to size screencast frames.
	maxScreencastDPR = 8.0
	// screencastDebounce delays a restart after a viewer's size or the active
	// page changes, so a pane that a drag resizes restarts once.
	screencastDebounce = 200 * time.Millisecond
	// A minimized static page may take much longer to produce its first live
	// frame. Give live capture a chance before requesting a still frame.
	windowFrameSeedDelay = 250 * time.Millisecond
	// defaultMaxFramesInFlight is the smallest window of unacknowledged frames. It
	// applies until the viewer measured a round trip.
	defaultMaxFramesInFlight = 2
	// maxAdaptiveFramesInFlight caps the in-flight window that follows the round
	// trip: min(8, ceil(RTT * fps) + 1).
	maxAdaptiveFramesInFlight = 8
	// settlePatchDelay triggers an optional sharp MediaStillPatch after motion
	// settles for viewers that opted into enable_still_patches.
	settlePatchDelay = 150 * time.Millisecond
	// maxSettlePatchDelay limits the delay of a still patch on a page that repaints at
	// intervals (backOffStillsLocked).
	maxSettlePatchDelay = 2 * time.Second
	// pointerRestDelay is how long the pointer must rest before a still patch, because a
	// click waits for a running capture (lockLayout).
	pointerRestDelay = 500 * time.Millisecond
	// stillJPEGQuality is the quality of a still patch whose PNG is too large. The
	// companion of a Computer tab uses the same one (STILL_JPEG_QUALITY).
	stillJPEGQuality int64 = 92
	// composeAfterStillLimit limits the wait for the page to compose itself at its own
	// scale after a still patch.
	composeAfterStillLimit = 500 * time.Millisecond
	// latePictureLimit is the largest distance at which an earlier picture counts as late.
	// A larger one comes from a system clock that was set back, and the pictures continue.
	latePictureLimit = time.Second
)

// TranscodedFrame is one encoded live frame produced by an optional FrameTranscoder.
type TranscodedFrame struct {
	Codec         leapmuxv1.MediaCodec
	Keyframe      bool
	Data          []byte
	CodecConfig   []byte
	EncodedWidth  int32
	EncodedHeight int32
}

// RecordingEncoder is a separate encoder session dedicated to FMP4 recording so
// recording keyframe/IDR cadence never disturbs live viewer streaming.
type RecordingEncoder interface {
	Encode(jpeg []byte, offsetMs int64, forceKeyframe bool) (sample mediarecord.FMP4Sample, stillJPEG []byte, err error)
	Close() error
}

// FrameTranscoder optionally transcodes CDP JPEG frames into H.264/HEVC/AV1 for
// live viewing and separate FMP4 recording. When nil, Browser streams direct
// MEDIA_CODEC_JPEG and records MEDIA_RECORDING_FORMAT_MJPEG.
type FrameTranscoder interface {
	EncodeLive(ctx context.Context, tabID string, jpeg []byte, codec leapmuxv1.MediaCodec, forceKeyframe bool) (TranscodedFrame, error)
	// EndLive releases every live encoder that EncodeLive opened for tabID. A later
	// EncodeLive opens a new one, whose first picture is a keyframe. A tab without
	// a live encoder has nothing to release.
	EndLive(tabID string)
	// StartRecordingEncoder opens an encoder that gives each picture the size of the first
	// one, because one video file holds one size.
	StartRecordingEncoder() (RecordingEncoder, error)
}

// FrameSeq returns the sequence number carried by a BrowserMediaFrame's packet.
func FrameSeq(f *leapmuxv1.BrowserMediaFrame) uint64 {
	if f == nil || f.GetPacket() == nil {
		return 0
	}
	switch p := f.GetPacket().GetPacket().(type) {
	case *leapmuxv1.MediaPacket_Video:
		return p.Video.GetSeq()
	case *leapmuxv1.MediaPacket_StillPatch:
		return p.StillPatch.GetSeq()
	default:
		return 0
	}
}

func setFrameSeq(f *leapmuxv1.BrowserMediaFrame, seq uint64) {
	if f == nil || f.GetPacket() == nil {
		return
	}
	switch p := f.GetPacket().GetPacket().(type) {
	case *leapmuxv1.MediaPacket_Video:
		p.Video.Seq = seq
	case *leapmuxv1.MediaPacket_StillPatch:
		p.StillPatch.Seq = seq
	}
}

// ViewSize is a viewer's pane in CSS px and its device pixel ratio. A pane in
// mid-layout reports 0×0, which counts for no size.
type ViewSize struct {
	Width, Height int
	DPR           float64
}

func (v ViewSize) empty() bool { return v.Width <= 0 || v.Height <= 0 }

func normalizeDPR(dpr float64) float64 {
	if math.IsNaN(dpr) || math.IsInf(dpr, 0) || dpr <= 0 {
		return 1
	}
	if dpr > maxScreencastDPR {
		return maxScreencastDPR
	}
	return dpr
}

func normalizeViewSize(v ViewSize) ViewSize {
	v.DPR = normalizeDPR(v.DPR)
	return v
}

func frameTargetSize(width, height int, dpr float64) (int64, int64) {
	if width <= 0 || height <= 0 {
		return 0, 0
	}
	dpr = normalizeDPR(dpr)
	w := math.Ceil(float64(width) * dpr)
	h := math.Ceil(float64(height) * dpr)
	outW, outH := int64(maxScreencastWidth), int64(maxScreencastHeight)
	if w < float64(maxScreencastWidth) {
		outW = int64(w)
	}
	if h < float64(maxScreencastHeight) {
		outH = int64(h)
	}
	return outW, outH
}

// newJPEGPacket is the packet of one JPEG picture of a page. The size is 0x0 when
// the header of data is unreadable.
func newJPEGPacket(data []byte, capturedUnixUs int64, logicalWidth, logicalHeight float64) *leapmuxv1.MediaPacket {
	// Read gives a zero Config with an error.
	size, _ := imageheader.Read(data)
	return &leapmuxv1.MediaPacket{
		Packet: &leapmuxv1.MediaPacket_Video{Video: &leapmuxv1.MediaVideoFrame{
			CapturedUnixUs: capturedUnixUs,
			Codec:          leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG,
			Keyframe:       true,
			EncodedWidth:   int32(size.Width),
			EncodedHeight:  int32(size.Height),
			SourceWidth:    int32(size.Width),
			SourceHeight:   int32(size.Height),
			LogicalWidth:   logicalWidth,
			LogicalHeight:  logicalHeight,
			Data:           data,
		}},
	}
}

// Viewer is one watcher of a session's screencast. In-flight credit starts at
// two frames and adapts to the measured round trip and the frame rate. A newer picture
// replaces an unread JPEG picture or still patch. An unread encoded picture stays,
// because the next one depends on it: the encoder waits for the viewer instead.
type Viewer struct {
	s *Session

	mu       sync.Mutex
	view     ViewSize
	nextSeq  uint64
	inFlight []sentFrame
	// reservedAt is the time of the reservation in frames.
	reservedAt       time.Time
	decodeQueueDepth uint32
	// estimatedRTT is the smoothed time from the delivery of a frame to its
	// acknowledgement. It is 0 before the first acknowledgement.
	estimatedRTT time.Duration
	targetFPS    int32
	// wantKeyframe means that the next encoded picture must be a keyframe.
	wantKeyframe    bool
	liveCodec       leapmuxv1.MediaCodec
	requestedCodec  leapmuxv1.MediaCodec
	supportedCodecs []leapmuxv1.MediaCodec
	stillPatches    bool
	// sourceSerial is the newest picture of the session, and videoSerial is the one
	// that the viewer got or that waits in pending. They differ while the viewer
	// lacks the newest picture (behindLocked).
	sourceSerial uint64
	videoSerial  uint64
	pending      *leapmuxv1.BrowserMediaFrame
	// patch is the sharp still of the newest picture. It follows that picture.
	patch  *leapmuxv1.BrowserMediaFrame
	closed bool

	// frames holds at most one reserved frame. The reservation becomes
	// delivered credit when the stream reader takes it from the channel.
	frames        chan *leapmuxv1.BrowserMediaFrame
	reserved      bool
	reservedPatch bool
	closeOnce     sync.Once
}

// sentFrame is a delivered frame that waits for its acknowledgement.
type sentFrame struct {
	seq uint64
	at  time.Time
}

// Watch registers a viewer of the session's active page. An empty ViewSize stays
// state-only (no capture is started until Resize supplies a non-empty view).
func (s *Session) Watch(view ViewSize) *Viewer {
	v := &Viewer{
		s:         s,
		view:      normalizeViewSize(view),
		targetFPS: 30,
		frames:    make(chan *leapmuxv1.BrowserMediaFrame, 1),
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		v.closeLocal()
		return v
	}
	if s.viewers == nil {
		s.viewers = map[*Viewer]struct{}{}
	}
	s.viewers[v] = struct{}{}
	hasSize := !v.view.empty()
	if hasSize {
		s.castForceRefresh = true
	}
	s.mu.Unlock()
	if hasSize {
		// The first sized viewer starts the screencast at once; a later size
		// change waits for the debounce.
		go s.updateScreencast()
	}
	return v
}

// Frames yields the viewer's LMSP media frames. It closes when the viewer closes.
func (v *Viewer) Frames() <-chan *leapmuxv1.BrowserMediaFrame { return v.frames }

// Ack acknowledges the frame of seq, and every frame before it. An
// acknowledgement of a seq that the viewer never received is ignored.
func (v *Viewer) Ack(seq uint64) {
	v.mu.Lock()
	v.recordDeliveryLocked()
	v.acknowledgeLocked(seq)
	encode := v.behindLocked() && v.hasCreditLocked()
	v.mu.Unlock()
	if encode {
		v.s.wakeLiveEncoder()
	}
}

func (v *Viewer) acknowledgeLocked(seq uint64) {
	index := slices.IndexFunc(v.inFlight, func(sent sentFrame) bool { return sent.seq == seq })
	if index < 0 {
		return
	}
	v.measureRoundTripLocked(v.s.m.clock.Since(v.inFlight[index].at))
	v.inFlight = slices.Delete(v.inFlight, 0, index+1)
	v.deliverLocked()
}

// measureRoundTripLocked adds one round trip to the estimate. It smooths with the
// factor 1/8, as TCP does, so one slow acknowledgement changes the window little.
func (v *Viewer) measureRoundTripLocked(roundTrip time.Duration) {
	if v.estimatedRTT == 0 {
		v.estimatedRTT = roundTrip
		return
	}
	v.estimatedRTT += (roundTrip - v.estimatedRTT) / 8
}

// ApplyUpdate applies a new configuration and a report of the client in one step, so a
// request for a keyframe gets one in the codec of that configuration. Each of them is
// nil when the client does not send it, and the present values then stay. It ignores
// estimated_rtt_ms, because the viewer measures the round trip itself. A request for
// a keyframe sends the newest picture again, also when the page is static.
func (v *Viewer) ApplyUpdate(config *leapmuxv1.MediaStreamConfig, feedback *leapmuxv1.MediaFeedback) {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return
	}
	codec, hadPatches := v.streamCodecLocked(), v.stillPatches
	v.recordDeliveryLocked()
	if config != nil {
		if len(config.GetSupportedCodecs()) > 0 {
			v.supportedCodecs = slices.Clone(config.GetSupportedCodecs())
		}
		if fps := config.GetMaxFps(); fps > 0 && fps <= 60 {
			v.targetFPS = fps
		}
		v.stillPatches = config.GetEnableStillPatches()
	}
	if feedback != nil {
		v.decodeQueueDepth = feedback.GetDecodeQueueDepth()
	}
	if feedback.GetRequestKeyframe() {
		// The viewer has no picture that a later one can depend on.
		v.wantKeyframe = true
		v.videoSerial = 0
	}
	v.acknowledgeLocked(feedback.GetLastDecodedSeq())
	v.deliverLocked()
	encode := (v.behindLocked() && v.hasCreditLocked()) || v.streamCodecLocked() != codec
	settle := v.stillPatches && (!hadPatches || feedback.GetRequestKeyframe())
	v.mu.Unlock()
	if encode {
		v.s.wakeLiveEncoder()
	}
	if settle {
		v.s.scheduleSettlePatch()
	}
}

func (v *Viewer) wantsStillPatches() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return !v.closed && !v.view.empty() && v.stillPatches
}

func preferredBrowserCodec(codecs []leapmuxv1.MediaCodec) leapmuxv1.MediaCodec {
	for _, codec := range codecs {
		switch codec {
		case leapmuxv1.MediaCodec_MEDIA_CODEC_UNSPECIFIED:
			continue
		case leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG,
			leapmuxv1.MediaCodec_MEDIA_CODEC_H264,
			leapmuxv1.MediaCodec_MEDIA_CODEC_H264_CONSTRAINED_BASELINE,
			leapmuxv1.MediaCodec_MEDIA_CODEC_HEVC_444,
			leapmuxv1.MediaCodec_MEDIA_CODEC_AV1:
			return codec
		}
	}
	return leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG
}

// Resize revises the viewer's size.
func (v *Viewer) Resize(view ViewSize) {
	view = normalizeViewSize(view)
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return
	}
	changed := v.view != view
	wasEmpty := v.view.empty()
	v.view = view
	if view.empty() {
		v.liveCodec = leapmuxv1.MediaCodec_MEDIA_CODEC_UNSPECIFIED
		v.pending, v.patch = nil, nil
		v.takeBackReservationLocked()
	}
	v.mu.Unlock()
	if view.empty() && !wasEmpty {
		// The viewer can be the last one of an encoded stream.
		v.s.wakeLiveEncoder()
	}
	if changed {
		if wasEmpty && !view.empty() {
			v.s.mu.Lock()
			if !v.s.closed {
				v.s.castForceRefresh = true
			}
			v.s.mu.Unlock()
		}
		v.s.scheduleScreencast()
	}
}

// closeLocal ends the viewer without the session. It reports whether this call
// closed the viewer.
func (v *Viewer) closeLocal() (closed bool) {
	v.closeOnce.Do(func() {
		v.mu.Lock()
		v.closed = true
		v.pending, v.patch = nil, nil
		v.takeBackReservationLocked()
		close(v.frames)
		v.mu.Unlock()
		closed = true
	})
	return closed
}

// Close leaves the screencast. The last viewer that leaves stops it, unless a
// recording in progress keeps it running.
func (v *Viewer) Close() {
	if !v.closeLocal() {
		return
	}
	v.s.mu.Lock()
	delete(v.s.viewers, v)
	closed := v.s.closed
	v.s.mu.Unlock()
	// The viewer can be the last one of an encoded stream.
	v.s.wakeLiveEncoder()
	if !closed {
		go v.s.updateScreencast()
	}
}

func (v *Viewer) size() ViewSize {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.view
}

func dependentCodec(codec leapmuxv1.MediaCodec) bool {
	return codec != leapmuxv1.MediaCodec_MEDIA_CODEC_UNSPECIFIED && codec != leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG
}

func (v *Viewer) recordDeliveryLocked() {
	if v.reserved && len(v.frames) == 0 {
		v.nextSeq++
		v.inFlight = append(v.inFlight, sentFrame{seq: v.nextSeq, at: v.reservedAt})
		v.reserved, v.reservedPatch = false, false
	}
}

func (v *Viewer) takeBackReservationLocked() {
	if v.reserved {
		select {
		case <-v.frames:
			v.reserved, v.reservedPatch = false, false
		default:
			v.recordDeliveryLocked()
		}
	}
}

// windowLocked is the number of delivered frames that can wait for an
// acknowledgement: the frames of one round trip, and one more.
func (v *Viewer) windowLocked() int {
	frames := math.Ceil(v.estimatedRTT.Seconds()*float64(v.targetFPS)) + 1
	return int(min(maxAdaptiveFramesInFlight, max(defaultMaxFramesInFlight, frames)))
}

// deliverLocked reserves the waiting picture, or else the still patch of the
// picture that the viewer has, when the viewer has credit for it.
func (v *Viewer) deliverLocked() {
	if v.closed || v.reserved || len(v.inFlight) >= v.windowLocked() {
		return
	}
	next := v.pending
	isPatch := next == nil && !v.behindLocked()
	if isPatch {
		next = v.patch
	}
	if next == nil {
		return
	}
	if isPatch {
		v.patch = nil
	} else {
		v.pending = nil
	}
	frame := cloneMediaFrame(next)
	setFrameSeq(frame, v.nextSeq+1)
	v.reserved, v.reservedPatch = true, isPatch
	// Nothing reports when the stream reader takes the frame. It waits for the
	// frame, except while it sends the one before, so the reservation counts as the
	// delivery.
	v.reservedAt = v.s.m.clock.Now()
	v.frames <- frame
}

// cloneMediaFrame copies f for a change of its fields. The copy shares the image
// and the codec configuration with f, because nobody changes these bytes after the
// capture.
func cloneMediaFrame(f *leapmuxv1.BrowserMediaFrame) *leapmuxv1.BrowserMediaFrame {
	clone := shallowClone(f)
	if f.GetPacket() == nil {
		return clone
	}
	clone.Packet = shallowClone(f.GetPacket())
	switch p := f.GetPacket().GetPacket().(type) {
	case *leapmuxv1.MediaPacket_Video:
		clone.Packet.Packet = &leapmuxv1.MediaPacket_Video{Video: shallowClone(p.Video)}
	case *leapmuxv1.MediaPacket_StillPatch:
		clone.Packet.Packet = &leapmuxv1.MediaPacket_StillPatch{StillPatch: shallowClone(p.StillPatch)}
	}
	return clone
}

// shallowClone copies each field of m, and shares what a field refers to. It uses
// reflection because a copy of the struct also copies a lock, and a list of the
// fields can miss a new one.
func shallowClone[M proto.Message](m M) M {
	source := m.ProtoReflect()
	clone := source.New()
	source.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		clone.Set(field, value)
		return true
	})
	return clone.Interface().(M)
}

// screencastState holds the session's screencast viewers, active stream, and
// timers. Session.mu guards every field except castMu and
// liveEncodeState.liveStreams.
//
// castMu serializes everything that changes the picture of a page as Chromium
// composes it: the start and the stop of a screencast, each capture, and each
// change of the device metrics of an open page. A capture must not overlap a change
// of the metrics: Chromium ends each capture with the metrics that the page had when
// the capture started. It must not overlap pointer input either (lockLayout). Lock
// castMu after actionMu and before mu. A capture can hold it for seconds, so a caller
// whose context can end locks it with that context.
type screencastState struct {
	castMu  ctxutil.Mutex
	viewers map[*Viewer]struct{}
	cast    screencast
	// castRevision changes with each start and stop of the screencast.
	castRevision uint64
	// latest is the newest picture of the present screencast. It stays for the
	// viewers that had no credit when it arrived, and nil means that no picture
	// arrived yet. frameSerial numbers it.
	latest      *sourceFrame
	frameSerial uint64
	// castPictureUs is the time of the newest picture that Chromium sent for the present
	// screencast, in microseconds since the Unix epoch.
	castPictureUs    int64
	castForceRefresh bool
	castScheduled    bool
	castTimer        *quartz.Timer
	windowFrameSeed  *screencast
	settleTimer      *quartz.Timer
	settleGen        uint64
	// settleDelay is how long the page must stay as it is before its next still patch.
	// Zero means settlePatchDelay.
	settleDelay time.Duration
	// stillAt is the time of the last capture for a still patch. It is zero after a new
	// picture of the page.
	stillAt time.Time
	// pointerAt is the time of the last pointer input.
	pointerAt time.Time
	liveEncodeState
}

// screencast is what the session asks Chromium to stream: a page, and the
// largest frame that a viewer wants.
type screencast struct {
	page          *Page
	width, height int64
}

// castWantedLocked reports whether anything wants the screencast: a sized viewer,
// or a recording in progress, which keeps it running with no viewer.
func (s *Session) castWantedLocked() bool {
	return s.recording != nil || s.hasSizedViewerLocked()
}

// wantedScreencastLocked is the screencast that the viewers want: the
// active page at the largest viewer's size times its pixel ratio, capped.
// With no viewer that has a size, a recording in progress wants the page at
// its viewport's size; nothing else wants a screencast then.
func (s *Session) wantedScreencastLocked() screencast {
	var width, height int64
	for v := range s.viewers {
		view := v.size()
		if view.empty() {
			continue
		}
		w, h := frameTargetSize(view.Width, view.Height, view.DPR)
		width = max(width, w)
		height = max(height, h)
	}
	if width == 0 && s.recording != nil && s.viewport != nil {
		width, height = frameTargetSize(int(s.viewport.GetWidth()), int(s.viewport.GetHeight()), s.viewport.GetDeviceScaleFactor())
	}
	page := s.readyPageLocked(s.active)
	if width == 0 || page == nil {
		return screencast{}
	}
	return screencast{page: page, width: min(width, maxScreencastWidth), height: min(height, maxScreencastHeight)}
}

// scheduleScreencast restarts the screencast after the debounce, when the
// viewers' sizes or the active page changed. It makes the timer outside the
// session's lock: a clock may block in AfterFunc, as a test's trap does, and nothing
// else may wait for the lock meanwhile.
func (s *Session) scheduleScreencast() {
	s.mu.Lock()
	if s.closed || s.castScheduled || (!s.castWantedLocked() && s.cast.page == nil) {
		s.mu.Unlock()
		return
	}
	s.castScheduled = true
	s.mu.Unlock()
	timer := s.m.clock.AfterFunc(screencastDebounce, func() {
		s.mu.Lock()
		s.castScheduled = false
		s.castTimer = nil
		closed := s.closed
		s.mu.Unlock()
		if !closed {
			s.updateScreencast()
		}
	}, "browser", "screencast")
	s.mu.Lock()
	stop := false
	if s.closed {
		s.castScheduled = false
		stop = true
	} else if s.castScheduled {
		s.castTimer = timer
	}
	s.mu.Unlock()
	if stop {
		timer.Stop()
	}
}

// updateScreencast starts, restarts, or stops the screencast so that it
// matches what the viewers and a recording in progress want.
func (s *Session) updateScreencast() {
	_ = s.castMu.Lock(context.Background())
	defer s.castMu.Unlock()
	s.applyScreencastLocked(false)
}

// applyScreencastLocked makes the screencast match the wanted one. A page runs one
// screencast at a time, so a viewer's screencast replaces the page's keep-alive
// screencast, and the keep-alive one starts again when the viewers leave (window.go).
//
// With force, it restarts a screencast that already matches, so Chromium sends a
// frame of the page as it is now. A change of the device metrics needs it: Chromium
// does not always send a frame after one, and a page that changes nothing by itself
// then shows a frame of the old size. The caller holds castMu.
func (s *Session) applyScreencastLocked(force bool) {
	defer s.applyKeepAliveLocked()
	s.mu.Lock()
	want := s.wantedScreencastLocked()
	have := s.cast
	forceRefresh := force || s.castForceRefresh
	s.castForceRefresh = false
	if want == have && !forceRefresh {
		s.mu.Unlock()
		return
	}
	keepAlive := want.page != nil && want.page.keepAlive
	s.resetCastLocked()
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(s.m.ctx, pageCallTimeout)
	defer cancel()
	if have.page != nil {
		_ = have.page.callDirect(ctx, cdppage.CommandStopScreencast, nil, nil)
	}
	if want.page != nil {
		if keepAlive {
			// Chromium refuses to start a screencast while one is already active.
			// Stop the keep-alive screencast of the minimized window first.
			if err := want.page.callDirect(ctx, cdppage.CommandStopScreencast, nil, nil); err != nil {
				slog.Debug("browser: stop the keep-alive screencast for a viewer", "tab_id", s.tabID, "page_id", want.page.id, "error", err)
				return
			}
		}
		s.mu.Lock()
		want.page.keepAlive = false
		s.cast = want
		var seed *screencast
		if want.page.proc.windowed && s.hasSizedViewerLocked() {
			seed = &want
			s.windowFrameSeed = seed
		}
		s.mu.Unlock()
		if s.startScreencast(ctx, want) && seed != nil {
			go s.seedWindowFrame(seed)
		}
	}
}

// startScreencast makes Chromium send the pictures of cast, which is the present
// screencast. It forgets cast after an error, so the next change tries again. The caller
// holds castMu.
func (s *Session) startScreencast(ctx context.Context, cast screencast) (started bool) {
	err := cast.page.callDirect(ctx, cdppage.CommandStartScreencast, &cdppage.StartScreencastParams{
		Format:        cdppage.StartScreencastFormatJpeg,
		Quality:       new(int64(screencastQuality)),
		MaxWidth:      cast.width,
		MaxHeight:     cast.height,
		EveryNthFrame: 1,
	}, nil)
	if err == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cast == cast {
		s.resetCastLocked()
	}
	return false
}

// resetCastLocked forgets the screencast and its pictures. The caller holds mu.
func (s *Session) resetCastLocked() {
	s.cast = screencast{}
	s.castRevision++
	s.windowFrameSeed = nil
	s.latest = nil
	s.castPictureUs = 0
	s.cancelSettlePatchLocked()
}

func (s *Session) hasSizedViewerLocked() bool {
	for v := range s.viewers {
		if !v.size().empty() {
			return true
		}
	}
	return false
}

func (s *Session) cancelSettlePatchLocked() {
	s.settleGen++
	if s.settleTimer != nil {
		s.settleTimer.Stop()
		s.settleTimer = nil
	}
}

// backOffStillsLocked sets the delay of the next still patch after a new picture of the
// page. A page that repaints soon after a still gets twice the delay for the next one, so a
// blinking caret or a clock soon gets none. The caller holds mu.
func (s *Session) backOffStillsLocked() {
	if s.stillAt.IsZero() {
		return
	}
	if s.m.clock.Since(s.stillAt) < maxSettlePatchDelay {
		s.settleDelay = min(2*max(s.settleDelay, settlePatchDelay), maxSettlePatchDelay)
	} else {
		s.settleDelay = 0
	}
	s.stillAt = time.Time{}
}

// scheduleSettlePatch captures the newest picture without loss when no other one
// follows within settleDelay. The capture waits longer until the pointer rests.
func (s *Session) scheduleSettlePatch() {
	s.mu.Lock()
	source := s.latest
	if s.closed || source == nil || !s.wantsStillPatchLocked() {
		s.mu.Unlock()
		return
	}
	s.cancelSettlePatchLocked()
	gen, delay := s.settleGen, max(s.settleDelay, settlePatchDelay)
	s.mu.Unlock()
	s.startSettleTimer(source, gen, delay, false)
}

// startSettleTimer captures source after delay. lastTry is true after a capture of source
// failed.
func (s *Session) startSettleTimer(source *sourceFrame, gen uint64, delay time.Duration, lastTry bool) {
	timer := s.m.clock.AfterFunc(delay, func() {
		s.captureSettlePatch(source, gen, lastTry)
	}, "browser", "settle-patch")
	s.mu.Lock()
	if s.closed || s.settleGen != gen {
		s.mu.Unlock()
		timer.Stop()
		return
	}
	s.settleTimer = timer
	s.mu.Unlock()
}

func (s *Session) wantsStillPatchLocked() bool {
	for v := range s.viewers {
		if v.wantsStillPatches() {
			return true
		}
	}
	return false
}

// captureSettlePatch captures the page of source, and offers the image while
// source is the newest picture. While the pointer does not rest, it only starts the timer
// again. A capture that fails gets one more try, because a static page sends no picture
// that would schedule the next one. A picture that is too large also as JPEG stays out, and
// the viewers keep the last picture of the video.
func (s *Session) captureSettlePatch(source *sourceFrame, gen uint64, lastTry bool) {
	_ = s.castMu.Lock(context.Background())
	defer s.castMu.Unlock()
	s.mu.Lock()
	valid := !s.closed && s.settleGen == gen && s.latest == source
	now := s.m.clock.Now()
	rest := pointerRestDelay - now.Sub(s.pointerAt)
	if valid && rest <= 0 {
		// A page that changes during the capture gets no still, and it must not cost one
		// capture after the other.
		s.stillAt = now
	}
	s.mu.Unlock()
	if !valid {
		return
	}
	if rest > 0 {
		s.startSettleTimer(source, gen, rest, lastTry)
		return
	}
	ctx, cancel := context.WithTimeout(source.page.ctx, pageCallTimeout)
	defer cancel()
	resume := source.page.pauseScreencastForStill(ctx)
	data, format, err := source.page.captureViewport(ctx)
	resume()
	if err != nil || len(data) == 0 {
		slog.Debug("browser: capture a still patch", "tab_id", s.tabID, "page_id", source.page.id, "last_try", lastTry, "error", err)
		if !lastTry {
			s.startSettleTimer(source, gen, maxSettlePatchDelay, true)
		}
		return
	}
	if len(data) >= channelwire.MaxStillPictureBytes {
		// A static page would give a picture of the same size again.
		slog.Debug("browser: skip a still patch that is too large", "tab_id", s.tabID, "page_id", source.page.id, "bytes", len(data))
		return
	}
	size, _ := imageheader.Read(data)
	w, h := int32(size.Width), int32(size.Height)
	patch := &leapmuxv1.BrowserMediaFrame{
		PageId: source.frame.GetPageId(),
		Packet: &leapmuxv1.MediaPacket{
			Packet: &leapmuxv1.MediaPacket_StillPatch{
				StillPatch: &leapmuxv1.MediaStillPatch{
					Format:      format,
					Width:       w,
					Height:      h,
					FrameWidth:  w,
					FrameHeight: h,
					Image:       data,
				},
			},
		},
		DeviceWidth:     source.frame.GetDeviceWidth(),
		DeviceHeight:    source.frame.GetDeviceHeight(),
		PageScaleFactor: source.frame.GetPageScaleFactor(),
		OffsetTop:       source.frame.GetOffsetTop(),
		ScrollOffsetX:   source.frame.GetScrollOffsetX(),
		ScrollOffsetY:   source.frame.GetScrollOffsetY(),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.settleGen != gen || s.latest != source {
		return
	}
	for v := range s.viewers {
		v.offerPatch(patch)
	}
}

// pauseScreencastForCrop stops the viewer stream before Chromium captures an
// element. A clipped screenshot temporarily resizes Chromium's compositor surface,
// which would otherwise send the crop to the viewers as a live frame. The caller must
// defer the returned function, so a failed capture also restores the stream.
func (p *Page) pauseScreencastForCrop(ctx context.Context) (func(), error) {
	s := p.s
	if err := s.castMu.Lock(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	active := s.cast.page == p
	s.mu.Unlock()
	if !active {
		return s.castMu.Unlock, nil
	}
	if err := p.callDirect(ctx, cdppage.CommandStopScreencast, nil, nil); err != nil {
		s.applyScreencastLocked(true)
		s.castMu.Unlock()
		return nil, err
	}
	s.mu.Lock()
	s.resetCastLocked()
	s.mu.Unlock()
	return func() {
		defer s.castMu.Unlock()
		// A capture that nobody waits for any more can still show the crop.
		_ = p.waitForCapture(s.m.ctx)
		s.applyScreencastLocked(false)
	}, nil
}

// pauseScreencastForStill stops the screencast of the page until resume runs, when a
// capture in device pixels changes the scale at which Chromium composes the page. With a
// running screencast, Chromium sends the page at that scale too. It also sends no picture of
// some changes that the page makes meanwhile, and a static page then stays at the old one.
//
// A new screencast sends the page as it is then. The session keeps its newest picture
// (latest), so the same one again starts no work. The caller holds castMu until resume
// returns.
func (p *Page) pauseScreencastForStill(ctx context.Context) (resume func()) {
	s := p.s
	s.mu.Lock()
	cast := s.cast
	s.mu.Unlock()
	// Headless Chromium composes a page with one device pixel for each CSS pixel, so only
	// this scale stays. A window has the scale of its display.
	unchanged := !p.proc.windowed && p.currentMetricsOverride().DeviceScaleFactor == 1
	if cast.page != p || unchanged {
		return func() {}
	}
	if err := p.callDirect(ctx, cdppage.CommandStopScreencast, nil, nil); err != nil {
		slog.Debug("browser: stop the screencast for a still patch", "tab_id", s.tabID, "page_id", p.id, "error", err)
	}
	return func() {
		// Without this wait, the first picture can still come from the capture.
		composeCtx, cancel := context.WithTimeout(p.ctx, composeAfterStillLimit)
		defer cancel()
		_ = p.call(composeCtx, runtime.CommandEvaluate, &runtime.EvaluateParams{Expression: composedFramesExpr, AwaitPromise: new(true)}, nil)
		startCtx, cancelStart := context.WithTimeout(p.ctx, pageCallTimeout)
		defer cancelStart()
		s.startScreencast(startCtx, cast)
	}
}

// seedWindowFrame supplies a viewer's first image if the minimized window
// stays static.
func (s *Session) seedWindowFrame(seed *screencast) {
	if err := sleep(seed.page.ctx, s.m.clock, windowFrameSeedDelay, "browser", "first-window-frame"); err != nil {
		return
	}
	frame := s.captureSeedFrame(seed)
	if frame == nil {
		return
	}
	transcoding := s.m.transcoder() != nil
	s.mu.Lock()
	if s.windowFrameSeed != seed || s.readyPageLocked(s.active) != seed.page {
		s.mu.Unlock()
		return
	}
	encode := s.publishLocked(seed.page, frame, transcoding)
	s.mu.Unlock()
	if encode {
		s.wakeLiveEncoder()
	}
}

// captureSeedFrame captures the still image of seed; nil when no viewer needs
// it any more, or when the capture fails.
func (s *Session) captureSeedFrame(seed *screencast) *leapmuxv1.BrowserMediaFrame {
	_ = s.castMu.Lock(context.Background())
	defer s.castMu.Unlock()
	s.mu.Lock()
	needed := s.windowFrameSeed == seed && s.readyPageLocked(s.active) == seed.page && s.hasSizedViewerLocked()
	s.mu.Unlock()
	if !needed {
		return nil
	}
	frame, err := seed.page.captureWindowFrame(seed.page.ctx, seed.width, seed.height)
	if err != nil {
		slog.Debug("browser: capture the initial window frame", "error", err)
		return nil
	}
	return frame
}

// onScreencastFrame gives a picture to the recording, to the viewers, and to the
// live encoder. It runs on the page's event loop, so it waits for none of them: a
// recording that falls behind delays the acknowledgement of the picture instead,
// and Chromium then sends fewer pictures (recording.enqueue).
func (p *Page) onScreencastFrame(ev *cdppage.EventScreencastFrame) {
	s := p.s
	capturedUnixUs := s.m.clock.Now().UnixMicro()
	var devW, devH, pageScale, offsetTop, scrollX, scrollY float64
	if m := ev.Metadata; m != nil {
		devW, devH = m.DeviceWidth, m.DeviceHeight
		pageScale, offsetTop = m.PageScaleFactor, m.OffsetTop
		scrollX, scrollY = m.ScrollOffsetX, m.ScrollOffsetY
		if m.Timestamp > 0 {
			capturedUnixUs = int64(m.Timestamp.Float64() * 1e6)
		}
	}
	// The acknowledgement goes without waiting for its answer.
	acknowledge := func() {
		pending, err := p.proc.conn.Start(p.sessionID, cdppage.CommandScreencastFrameAck, &cdppage.ScreencastFrameAckParams{SessionID: ev.SessionID})
		if err == nil {
			pending.Forget()
		}
	}
	transcoding := s.m.transcoder() != nil

	s.mu.Lock()
	if s.closed || s.cast.page != p {
		s.mu.Unlock()
		acknowledge()
		return
	}
	// Chromium encodes two pictures at the same time, so the older one can arrive last.
	// A page that does not change any more would then stay at its old picture.
	if late := s.castPictureUs - capturedUnixUs; late > 0 && late < latePictureLimit.Microseconds() {
		s.mu.Unlock()
		acknowledge()
		return
	}
	s.castPictureUs = capturedUnixUs
	// Chromium can report the scaled surface size while it settles a change
	// of device scale. Input coordinates use the emulated viewport in DIP.
	if viewport := p.metricsOverride; viewport != nil && viewport.Width > 0 && viewport.Height > 0 {
		devW, devH = float64(viewport.Width), float64(viewport.Height)
	}
	frame := &leapmuxv1.BrowserMediaFrame{
		PageId:          p.id,
		Packet:          newJPEGPacket(ev.Data, capturedUnixUs, devW, devH),
		DeviceWidth:     devW,
		DeviceHeight:    devH,
		PageScaleFactor: pageScale,
		OffsetTop:       offsetTop,
		ScrollOffsetX:   scrollX,
		ScrollOffsetY:   scrollY,
	}
	if s.latest.shows(frame) {
		// The capture of a still patch makes Chromium send the picture again. A
		// new patch for it would capture the static page without an end.
		s.mu.Unlock()
		acknowledge()
		return
	}
	encode := s.publishLocked(p, frame, transcoding)
	s.backOffStillsLocked()
	rec := s.recording
	s.mu.Unlock()
	if encode {
		s.wakeLiveEncoder()
	}
	s.scheduleSettlePatch()
	if rec != nil {
		rec.enqueue(recordingFrame{jpeg: ev.Data, capturedUnixMs: capturedUnixUs / 1000}, acknowledge)
	} else {
		acknowledge()
	}
}

// closeViewers ends every viewer of a session that closed.
func (s *Session) closeViewers() {
	s.mu.Lock()
	viewers := make([]*Viewer, 0, len(s.viewers))
	for v := range s.viewers {
		viewers = append(viewers, v)
	}
	timer := s.castTimer
	s.castTimer = nil
	s.castScheduled = false
	s.castForceRefresh = false
	s.latest = nil
	s.cancelSettlePatchLocked()
	s.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	for _, v := range viewers {
		v.Close()
	}
}
