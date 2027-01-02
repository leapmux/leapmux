package browser

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// liveEncodeTimeout limits one EncodeLive call. The viewers get the JPEG picture
// when the encoder does not answer in time.
const liveEncodeTimeout = 3 * time.Second

// sourceFrame is one JPEG picture of a page, as the screencast sent it or as
// captureSeedFrame captured it.
type sourceFrame struct {
	frame *leapmuxv1.BrowserMediaFrame
	page  *Page
	// revision is the castRevision of the screencast that the picture belongs to.
	revision uint64
	// serial numbers the pictures of a session. The first one is 1.
	serial uint64
}

// shows reports whether frame is the picture of f again, at the same place of the
// page. Chromium sends such a frame after a capture, although the page did not
// change.
func (f *sourceFrame) shows(frame *leapmuxv1.BrowserMediaFrame) bool {
	if f == nil {
		return false
	}
	old := f.frame
	return old.GetDeviceWidth() == frame.GetDeviceWidth() &&
		old.GetDeviceHeight() == frame.GetDeviceHeight() &&
		old.GetPageScaleFactor() == frame.GetPageScaleFactor() &&
		old.GetOffsetTop() == frame.GetOffsetTop() &&
		old.GetScrollOffsetX() == frame.GetScrollOffsetX() &&
		old.GetScrollOffsetY() == frame.GetScrollOffsetY() &&
		bytes.Equal(old.GetPacket().GetVideo().GetData(), frame.GetPacket().GetVideo().GetData())
}

// liveEncodeState runs the encoder of the live view. One goroutine at a time
// calls the transcoder (runLiveEncoder), so a slow encoder delays no event of a
// page, and an end of a stream cannot run before an encode of it.
type liveEncodeState struct {
	// encodeWanted asks for one more pass of encodeLatest, and encodeRunning
	// reports the goroutine. Session.mu guards both.
	encodeWanted  bool
	encodeRunning bool
	// liveStreams holds each codec whose encoder is open, with the castRevision of
	// its last picture. Only the goroutine uses it.
	liveStreams map[leapmuxv1.MediaCodec]uint64
}

// publishLocked makes frame the newest picture of the screencast, and gives it to
// each JPEG viewer. It reports whether a viewer needs the picture from the
// encoder; the caller then calls wakeLiveEncoder without mu. The caller holds mu.
func (s *Session) publishLocked(p *Page, frame *leapmuxv1.BrowserMediaFrame, transcoding bool) (encode bool) {
	s.windowFrameSeed = nil
	s.frameSerial++
	s.latest = &sourceFrame{frame: frame, page: p, revision: s.castRevision, serial: s.frameSerial}
	for v := range s.viewers {
		if v.showSource(s.latest, transcoding) {
			encode = true
		}
	}
	return encode
}

// wakeLiveEncoder makes the encoder examine the viewers and the newest picture. Call
// it when a viewer needs a picture and has credit for it, and when a viewer stops
// to use an encoded stream. The caller holds no lock.
func (s *Session) wakeLiveEncoder() {
	s.mu.Lock()
	s.encodeWanted = true
	running := s.encodeRunning
	s.encodeRunning = true
	s.mu.Unlock()
	if !running {
		go s.runLiveEncoder()
	}
}

func (s *Session) runLiveEncoder() {
	for {
		s.mu.Lock()
		if !s.encodeWanted {
			s.encodeRunning = false
			s.mu.Unlock()
			return
		}
		s.encodeWanted = false
		s.mu.Unlock()
		s.encodeLatest()
	}
}

// encodeGroup is the viewers of one codec, which share its encoder.
type encodeGroup struct {
	// wanted reports whether a viewer with credit lacks the newest picture.
	wanted bool
	// receivers have credit, and excluded have none.
	receivers, excluded []*Viewer
	forceKeyframe       bool
}

// encodeLatest encodes the newest picture for each viewer that lacks it and has
// credit, and ends the encoders that no viewer uses.
func (s *Session) encodeLatest() {
	transcoder := s.m.transcoder()
	groups := map[leapmuxv1.MediaCodec]*encodeGroup{}
	s.mu.Lock()
	source := s.latest
	for v := range s.viewers {
		codec := v.streamCodec()
		if codec == leapmuxv1.MediaCodec_MEDIA_CODEC_UNSPECIFIED {
			continue
		}
		if transcoder == nil || !dependentCodec(codec) {
			if source != nil {
				v.showAgain(source)
			}
			continue
		}
		group := groups[codec]
		if group == nil {
			group = &encodeGroup{}
			groups[codec] = group
		}
		if source == nil {
			continue
		}
		behind, credit, force := v.encodeNeeds(source.serial, codec)
		if !credit {
			group.excluded = append(group.excluded, v)
			continue
		}
		group.wanted = group.wanted || behind
		group.receivers = append(group.receivers, v)
		group.forceKeyframe = group.forceKeyframe || force
	}
	s.mu.Unlock()

	for codec := range s.liveStreams {
		if groups[codec] == nil {
			// EndLive ends every encoder of the tab. The next picture of a codec
			// that still has viewers opens a new one with a keyframe.
			clear(s.liveStreams)
			if transcoder != nil {
				transcoder.EndLive(s.tabID)
			}
			break
		}
	}
	for codec, group := range groups {
		if group.wanted {
			s.encodeFor(transcoder, source, codec, group)
		}
	}
}

// encodeFor encodes source for the receivers of group. An encoded picture depends
// on the one before it, so a viewer that does not get this picture needs a
// keyframe next.
func (s *Session) encodeFor(transcoder FrameTranscoder, source *sourceFrame, codec leapmuxv1.MediaCodec, group *encodeGroup) {
	for _, v := range group.excluded {
		v.missEncoded()
	}
	revision, open := s.liveStreams[codec]
	force := group.forceKeyframe || !open || revision != source.revision
	if s.liveStreams == nil {
		s.liveStreams = map[leapmuxv1.MediaCodec]uint64{}
	}
	s.liveStreams[codec] = source.revision

	ctx, cancel := context.WithTimeout(source.page.ctx, liveEncodeTimeout)
	defer cancel()
	result, err := transcoder.EncodeLive(ctx, s.tabID, source.frame.GetPacket().GetVideo().GetData(), codec, force)
	if err != nil {
		slog.Debug("browser: encode a live picture", "tab_id", s.tabID, "codec", codec, "error", err)
	}
	var encoded *leapmuxv1.BrowserMediaFrame
	if err == nil && dependentCodec(result.Codec) && len(result.Data) > 0 && (result.Keyframe || !force) {
		encoded = encodedFrame(source.frame, result)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	current := !s.closed && s.castRevision == source.revision
	for _, v := range group.receivers {
		if !current {
			// The screencast of the picture ended while the encoder ran.
			v.missEncoded()
			continue
		}
		v.finishEncode(codec, source, encoded)
	}
}

// encodedFrame is the frame of a JPEG picture with the encoder's result as its
// picture.
func encodedFrame(jpeg *leapmuxv1.BrowserMediaFrame, result TranscodedFrame) *leapmuxv1.BrowserMediaFrame {
	frame := cloneMediaFrame(jpeg)
	video := frame.GetPacket().GetVideo()
	video.Codec = result.Codec
	video.Keyframe = result.Keyframe
	video.Data = result.Data
	video.CodecConfig = result.CodecConfig
	if result.EncodedWidth > 0 {
		video.EncodedWidth = result.EncodedWidth
	}
	if result.EncodedHeight > 0 {
		video.EncodedHeight = result.EncodedHeight
	}
	return frame
}

// ---- The viewer's side -------------------------------------------------------

// streamCodec is the codec that the viewer wants, or UNSPECIFIED when the viewer
// is closed or hidden.
func (v *Viewer) streamCodec() leapmuxv1.MediaCodec {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.streamCodecLocked()
}

func (v *Viewer) streamCodecLocked() leapmuxv1.MediaCodec {
	if v.closed || v.view.empty() {
		return leapmuxv1.MediaCodec_MEDIA_CODEC_UNSPECIFIED
	}
	return preferredBrowserCodec(v.supportedCodecs)
}

// showSource tells the viewer that source is the newest picture. A JPEG viewer
// takes it at once. For any other viewer, the result is true: it needs the
// picture from the encoder.
func (v *Viewer) showSource(source *sourceFrame, transcoding bool) (encode bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	codec := v.streamCodecLocked()
	if codec == leapmuxv1.MediaCodec_MEDIA_CODEC_UNSPECIFIED {
		return false
	}
	v.sourceSerial = source.serial
	// The still patch shows an older picture.
	v.patch = nil
	if v.reservedPatch {
		v.takeBackReservationLocked()
	}
	if transcoding && dependentCodec(codec) {
		return true
	}
	v.replacePictureLocked(source)
	return false
}

// showAgain gives source to a JPEG viewer that lost its picture (request_keyframe).
func (v *Viewer) showAgain(source *sourceFrame) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.closed && v.behindLocked() {
		v.replacePictureLocked(source)
	}
}

// replacePictureLocked queues the JPEG picture of source in place of each picture
// that the stream did not take yet. A JPEG picture needs none of them.
func (v *Viewer) replacePictureLocked(source *sourceFrame) {
	v.recordDeliveryLocked()
	v.takeBackReservationLocked()
	v.queuePictureLocked(source.frame, source.serial)
}

func (v *Viewer) queuePictureLocked(frame *leapmuxv1.BrowserMediaFrame, serial uint64) {
	v.liveCodec = frame.GetPacket().GetVideo().GetCodec()
	v.sourceSerial = max(v.sourceSerial, serial)
	v.videoSerial = serial
	v.wantKeyframe = false
	v.pending = frame
	v.deliverLocked()
}

// behindLocked reports whether the viewer lacks the newest picture.
func (v *Viewer) behindLocked() bool {
	return v.videoSerial != v.sourceSerial
}

// hasCreditLocked reports whether the viewer can take one more encoded picture.
// An encoded picture that waits cannot be replaced, so the encoder must not run
// before the stream took it.
func (v *Viewer) hasCreditLocked() bool {
	return !v.reserved && v.pending == nil && len(v.inFlight) < v.windowLocked() && v.decodeQueueDepth < maxAdaptiveFramesInFlight
}

// encodeNeeds reports whether the viewer lacks the picture of serial, whether it
// has credit for it, and whether the picture must be a keyframe.
func (v *Viewer) encodeNeeds(serial uint64, codec leapmuxv1.MediaCodec) (behind, credit, forceKeyframe bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.recordDeliveryLocked()
	forceKeyframe = v.wantKeyframe || v.requestedCodec != codec || !dependentCodec(v.liveCodec)
	return v.videoSerial != serial, v.hasCreditLocked(), forceKeyframe
}

// missEncoded records that the encoder advanced without this viewer.
func (v *Viewer) missEncoded() {
	v.mu.Lock()
	v.wantKeyframe = true
	v.mu.Unlock()
}

// finishEncode queues the encoded picture of source, or its JPEG picture when the
// viewer cannot use the encoded one. encoded is nil after a failed encode.
func (v *Viewer) finishEncode(codec leapmuxv1.MediaCodec, source *sourceFrame, encoded *leapmuxv1.BrowserMediaFrame) {
	v.mu.Lock()
	defer v.mu.Unlock()
	video := encoded.GetPacket().GetVideo()
	if v.streamCodecLocked() != codec || (v.wantKeyframe && encoded != nil && !video.GetKeyframe()) {
		// The viewer left the codec, or it asked for a keyframe while the encoder
		// ran. The next pass serves it.
		v.wantKeyframe = true
		return
	}
	v.requestedCodec = codec
	usable := encoded != nil && slices.Contains(v.supportedCodecs, video.GetCodec()) &&
		(video.GetKeyframe() || v.liveCodec == video.GetCodec())
	if !usable {
		encoded = source.frame
	}
	v.queuePictureLocked(encoded, source.serial)
}

// offerPatch queues the lossless still of the newest picture. The viewer gets it
// after that picture.
func (v *Viewer) offerPatch(patch *leapmuxv1.BrowserMediaFrame) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed || v.view.empty() || !v.stillPatches {
		return
	}
	v.recordDeliveryLocked()
	v.patch = patch
	v.deliverLocked()
}
