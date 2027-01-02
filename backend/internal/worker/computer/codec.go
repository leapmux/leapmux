package computer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"google.golang.org/grpc/codes"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

// The companion encodes the pictures of Browser tabs, and decodes the recordings of both tab
// types.

// BrowserFrameTranscoder returns a browser.FrameTranscoder backed by the
// connected leapmux-computer-use companion's hardware encoder.
func (m *Manager) BrowserFrameTranscoder() browser.FrameTranscoder {
	return &companionFrameTranscoder{manager: m}
}

// CompanionDecoder returns a mediarecord.CompanionDecoder backed by the
// connected leapmux-computer-use companion's exact/paced fMP4 decoder.
func (m *Manager) CompanionDecoder() mediarecord.CompanionDecoder {
	return &companionRecordingDecoder{manager: m}
}

type companionFrameTranscoder struct {
	manager  *Manager
	streamID atomic.Uint64

	mu sync.Mutex
	// live holds the encoder streams of each Browser tab, by stream ID, with the
	// companion that keeps the encoder.
	live map[string]map[string]*companionConn
}

var errCompanionNotConnected = errors.New("computer companion not connected")

// currentCompanion returns the connected companion and what it last reported, or nil.
func (m *Manager) currentCompanion() (*companionConn, *leapmuxv1.ComputerAvailability) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.companion == nil {
		return nil, nil
	}
	return m.companion, m.companion.availability
}

// transcode encodes one picture. An answer without a picture is an error.
func (c *companionConn) transcode(ctx context.Context, request *computeripcv1.TranscodeFrameRequest) (*leapmuxv1.MediaVideoFrame, error) {
	reply, err := c.call(ctx, &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_TranscodeFrame{TranscodeFrame: request}})
	if err != nil {
		return nil, err
	}
	frame := reply.GetTranscodeFrameResp().GetFrame()
	if len(frame.GetData()) == 0 {
		return nil, errors.New("companion returned empty transcoded frame")
	}
	return frame, nil
}

// endTranscode releases the encoder of a stream. The end of the connection releases
// each encoder also, so a closed connection is not an error.
func (c *companionConn) endTranscode(streamID string) error {
	err := c.send(&computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_EndTranscodeStream{
		EndTranscodeStream: &computeripcv1.EndTranscodeStreamRequest{StreamId: streamID},
	}})
	select {
	case <-c.closed:
		return nil
	default:
		return err
	}
}

func (t *companionFrameTranscoder) keepLiveStream(tabID, streamID string, comp *companionConn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.live == nil {
		t.live = make(map[string]map[string]*companionConn)
	}
	if t.live[tabID] == nil {
		t.live[tabID] = make(map[string]*companionConn)
	}
	t.live[tabID][streamID] = comp
}

// EndLive releases each encoder that EncodeLive opened for the tab. The caller makes
// sure that no EncodeLive for the tab runs at the same time. A later EncodeLive opens
// a new encoder, whose first frame is a keyframe.
func (t *companionFrameTranscoder) EndLive(tabID string) {
	t.mu.Lock()
	streams := t.live[tabID]
	delete(t.live, tabID)
	t.mu.Unlock()
	for streamID, comp := range streams {
		if err := comp.endTranscode(streamID); err != nil {
			slog.Warn("computer: an encoder of a Browser tab stays open until the companion ends", "tab_id", tabID, "error", err)
		}
	}
}

func (t *companionFrameTranscoder) EncodeLive(ctx context.Context, tabID string, jpeg []byte, codec leapmuxv1.MediaCodec, forceKeyframe bool) (browser.TranscodedFrame, error) {
	comp, _ := t.manager.currentCompanion()
	if comp == nil {
		return browser.TranscodedFrame{}, errCompanionNotConnected
	}
	streamID := fmt.Sprintf("browser-live-%d-%s", codec, tabID)
	// The companion can open the encoder although this request fails or ends.
	t.keepLiveStream(tabID, streamID, comp)
	f, err := comp.transcode(ctx, &computeripcv1.TranscodeFrameRequest{
		StreamId:          streamID,
		Jpeg:              jpeg,
		TargetCodec:       codec,
		ForceKeyframe:     forceKeyframe,
		TargetBitrateKbps: 3_000,
	})
	if err != nil {
		return browser.TranscodedFrame{}, err
	}
	return browser.TranscodedFrame{
		Codec:         f.GetCodec(),
		Keyframe:      f.GetKeyframe(),
		Data:          f.GetData(),
		CodecConfig:   f.GetCodecConfig(),
		EncodedWidth:  f.GetEncodedWidth(),
		EncodedHeight: f.GetEncodedHeight(),
	}, nil
}

func (t *companionFrameTranscoder) StartRecordingEncoder() (browser.RecordingEncoder, error) {
	comp, available := t.manager.currentCompanion()
	if comp == nil {
		return nil, errCompanionNotConnected
	}
	if !available.GetOpenh264Available() && !slices.ContainsFunc(available.GetHwEncoders(), func(encoder string) bool {
		return strings.HasSuffix(encoder, "h264")
	}) {
		return nil, errors.New("computer companion has no H.264 encoder")
	}
	return &companionRecordingEncoder{
		companion: comp,
		streamID:  fmt.Sprintf("browser-rec-%d", t.streamID.Add(1)),
	}, nil
}

// companionRecordingEncoder encodes the pictures of one recording. The page can change its
// size during it, and the companion then scales each later picture into the first size, with
// black bars.
type companionRecordingEncoder struct {
	companion *companionConn
	streamID  string
	// width and height are the encoded size of the first picture, or 0 before it. Only
	// Encode uses them, and the recording encodes one picture at a time.
	width, height int32
}

func (e *companionRecordingEncoder) Encode(jpeg []byte, offsetMs int64, forceKeyframe bool) (mediarecord.FMP4Sample, []byte, error) {
	f, err := e.companion.transcode(context.Background(), &computeripcv1.TranscodeFrameRequest{
		StreamId:          e.streamID,
		Jpeg:              jpeg,
		TargetCodec:       leapmuxv1.MediaCodec_MEDIA_CODEC_H264,
		ForceKeyframe:     forceKeyframe,
		TargetBitrateKbps: 4_000,
		FitWidth:          e.width,
		FitHeight:         e.height,
	})
	if err != nil {
		return mediarecord.FMP4Sample{}, nil, err
	}
	if f.GetCodec() != leapmuxv1.MediaCodec_MEDIA_CODEC_H264 {
		return mediarecord.FMP4Sample{}, nil, errors.New("companion returned no H.264 recording frame")
	}
	if e.width == 0 {
		e.width, e.height = f.GetEncodedWidth(), f.GetEncodedHeight()
	}
	var still []byte
	if f.GetKeyframe() {
		still = jpeg
	}
	return mediarecord.FMP4Sample{
		OffsetMs:      offsetMs,
		DurationMs:    33,
		Codec:         f.GetCodec(),
		CodecConfig:   f.GetCodecConfig(),
		EncodedWidth:  int(f.GetEncodedWidth()),
		EncodedHeight: int(f.GetEncodedHeight()),
		Keyframe:      f.GetKeyframe(),
		Data:          f.GetData(),
	}, still, nil
}

func (e *companionRecordingEncoder) Close() error { return e.companion.endTranscode(e.streamID) }

type companionRecordingDecoder struct {
	manager *Manager
}

// Available reports whether the companion can decode the video of a recording now. A
// connected companion can have no decoder, and the player then shows the stills.
func (d *companionRecordingDecoder) Available() bool {
	d.manager.mu.Lock()
	defer d.manager.mu.Unlock()
	comp := d.manager.companion
	return comp != nil && (comp.availability.GetH264DecodeAvailable() || comp.openH264Configured)
}

func (d *companionRecordingDecoder) DecodeFrames(ctx context.Context, videoPath string, startOffsetMs int64, maxFrames int32, targetFPS int32) ([]mediarecord.DecodedFrame, error) {
	comp, _ := d.manager.currentCompanion()
	if comp == nil {
		return nil, &mediarecord.UnavailableError{Message: "LeapMux Computer Use is not connected, so the video cannot be decoded"}
	}
	resp, err := comp.call(ctx, &computeripcv1.IpcEnvelope{
		Body: &computeripcv1.IpcEnvelope_DecodeRecordingFrames{
			DecodeRecordingFrames: &computeripcv1.DecodeRecordingFramesRequest{
				Mp4Path:       videoPath,
				StartOffsetMs: startOffsetMs,
				MaxFrames:     maxFrames,
				TargetFps:     targetFPS,
			},
		},
	})
	if err != nil {
		return nil, recorderError(err)
	}
	dr := resp.GetDecodeRecordingFramesResp()
	if dr == nil {
		return nil, nil
	}
	frames := make([]mediarecord.DecodedFrame, 0, len(dr.GetFrames()))
	for _, f := range dr.GetFrames() {
		frames = append(frames, mediarecord.DecodedFrame{
			OffsetMs:  f.GetOffsetMs(),
			MediaType: f.GetMediaType(),
			Image:     f.GetImage(),
		})
	}
	return frames, nil
}

// recorderError translates an error of a companion call to the types that
// mediarecord.CompanionDecoder promises. The recorder knows no DomainError.
func recorderError(err error) error {
	var domain *DomainError
	if !errors.As(err, &domain) {
		return err // The request of the caller ended.
	}
	switch domain.Code {
	case codes.NotFound:
		return &mediarecord.NotFoundError{Message: domain.Message}
	case codes.InvalidArgument, codes.OutOfRange:
		return &mediarecord.ArgumentError{Message: domain.Message}
	case codes.FailedPrecondition:
		return &mediarecord.FailedPreconditionError{Message: domain.Message}
	case codes.Unavailable:
		return &mediarecord.UnavailableError{Message: domain.Message}
	case codes.DeadlineExceeded:
		return fmt.Errorf("%s: %w", domain.Message, context.DeadlineExceeded)
	default:
		return err
	}
}
