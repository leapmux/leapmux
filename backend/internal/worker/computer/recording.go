package computer

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

const (
	msgAlreadyRecording      = "this computer tab is recording already; stop it with `leapmux computer record stop`"
	msgUserStartedRecording  = "the user started this recording"
	msgRecordingNotStarted   = "The companion could not start the recording."
	msgRecordingEndedAtStart = "The recording stopped while it started."
)

// computerRecording is the recording of a session with the queue of its writes. The
// goroutine that reads the companion fills the queue. It also reads each loss of the desktop
// and each reply, so it must not wait for the disk. Nor must the reply to an action.
type computerRecording struct {
	*mediarecord.Recording
	writes *mediarecord.WriteQueue
	// first is the display of the first picture, or nil when its size is unknown. It does not
	// change after the recording is in its session.
	first *desktopRect
	// skips is true after the queue had no room for a picture. The later ones depend on
	// it, so the recording continues with the next keyframe. Only the goroutine that reads
	// the companion uses it.
	skips bool
}

// take queues one picture of the companion.
func (rec *computerRecording) take(store *mediarecord.Recorder, chunk *computeripcv1.RecordingMediaChunkEvent) {
	video, still := chunk.GetPacket().GetVideo(), chunk.GetStillImage()
	hasVideo := len(video.GetData()) > 0
	if hasVideo && rec.skips && !video.GetKeyframe() {
		return
	}
	if rec.writes.Full() {
		if !rec.skips {
			slog.Warn("computer: a recording loses pictures, because the disk is too slow", "tab_id", chunk.GetTabId())
		}
		rec.skips = rec.skips || hasVideo
		return
	}
	rec.skips = rec.skips && !hasVideo
	rec.writes.Push(int64(len(video.GetData())+len(still)), func() { rec.store(store, chunk) }, nil)
}

func (rec *computerRecording) store(store *mediarecord.Recorder, chunk *computeripcv1.RecordingMediaChunkEvent) {
	video := chunk.GetPacket().GetVideo()
	capturedUs := video.GetCapturedUnixUs()
	if capturedUs == 0 {
		capturedUs = chunk.GetCapturedUnixUs()
	}
	offsetMs := max(capturedUs/1000-rec.StartUnixMs(), 0)
	if len(video.GetData()) > 0 {
		store.AppendFMP4Sample(rec.Recording, mediarecord.FMP4Sample{
			OffsetMs:      offsetMs,
			DurationMs:    33,
			Codec:         video.GetCodec(),
			CodecConfig:   video.GetCodecConfig(),
			EncodedWidth:  int(video.GetEncodedWidth()),
			EncodedHeight: int(video.GetEncodedHeight()),
			Keyframe:      video.GetKeyframe(),
			Data:          video.GetData(),
		})
	}
	if still := chunk.GetStillImage(); len(still) > 0 {
		mediaType := chunk.GetStillMediaType()
		if mediaType == "" {
			mediaType = "image/jpeg"
		}
		store.AppendStill(rec.Recording, offsetMs, mediaType, still)
	}
}

// finish ends the recording after each queued picture is on the disk. It does not wait
// for that (see writes.Wait).
func (rec *computerRecording) finish(store *mediarecord.Recorder, reason string) {
	rec.writes.Close(func() { store.Stop(rec.Recording, reason) })
}

// abandon drops the queued pictures, and ends the recording after its present write. It
// does not wait for that.
func (rec *computerRecording) abandon(store *mediarecord.Recorder, reason string) {
	rec.writes.Discard(func() { store.Stop(rec.Recording, reason) })
}

func recordingRefused(message string) *DomainError {
	return newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, message)
}

// SetRecording starts or stops the recording of a tab. An agent needs control for it, and
// a user does not.
func (m *Manager) SetRecording(ctx context.Context, actor Actor, req *leapmuxv1.SetComputerRecordingRequest) (*leapmuxv1.ComputerState, error) {
	if !tabcreation.ValidTabID(req.GetTabId()) {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "invalid tab_id")
	}
	sender := actionSender{
		tabID: req.GetTabId(), generation: req.GetSessionGeneration(), kind: actor.Kind, id: actor.ID,
		recordingOnly: actor.Kind == leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_VIEWER,
	}
	if err := m.takeControl(ctx, sender); err != nil {
		return nil, err
	}
	verb := "record_stop"
	var outcome actionOutcome
	var err error
	if req.GetActive() {
		verb = "record_start"
		outcome, err = m.startRecordingFor(ctx, sender)
	} else {
		outcome, err = m.stopRecordingFor(sender)
	}
	if outcome != actionNotSent {
		m.recordAudit(ctx, auditEntry{
			actor: actor, event: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_ACTION,
			tabID: sender.tabID, detail: verb + outcome.auditSuffix(), generation: sender.generation,
		})
	}
	if err != nil {
		return nil, err
	}
	state := m.SessionState(sender.tabID)
	if state == nil {
		return nil, newDomainError(codes.NotFound, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "computer session not found")
	}
	return state, nil
}

// startRecordingFor starts the recording that the sender asked for.
func (m *Manager) startRecordingFor(ctx context.Context, sender actionSender) (actionOutcome, error) {
	byAgent := sender.kind == leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT
	_, outcome, err := m.startRecording(ctx, sender.tabID, !byAgent, sender.id, func() (*computerSession, error) {
		return m.admitActionLocked(sender)
	})
	return outcome, err
}

// startRecording starts a fragmented MP4 recording with an encoder of its own. The
// recording runs when it returns without an error. Only AdmitRecordingStart uses ctx, because
// the end of a request must not stop a start: the companion could then record without the
// Worker.
//
// It creates the files before it takes a lock, because the disk can be slow, and the tab and
// each other one must not wait for it. So it calls admit two times under m.mu: before the
// files, and directly before the companion gets the request.
func (m *Manager) startRecording(ctx context.Context, tabID string, byUser bool, agentTabID string, admit func() (*computerSession, error)) (string, actionOutcome, error) {
	admitStart := func() (*computerSession, error) {
		s, err := admit()
		switch {
		case err != nil:
			return nil, err
		case s.recording != nil:
			return nil, recordingRefused(msgAlreadyRecording)
		case m.companion == nil:
			return nil, companionUnavailable("computer companion is not connected")
		}
		return s, nil
	}
	m.mu.Lock()
	_, err := admitStart()
	m.mu.Unlock()
	if err != nil {
		return "", actionNotSent, err
	}

	// The store can evict the recording at any time, and its stop must follow the start
	// on the wire. requested closes when the start holds the write slot, or when nobody
	// will write it. Nothing here waits for the reply: the goroutine that reads the
	// replies stops the recording when a pause begins.
	requested := make(chan struct{})
	closeRequested := sync.OnceFunc(func() { close(requested) })
	defer closeRequested()
	var started atomic.Pointer[computerRecording]
	stopReason := make(chan string, 1) // The recorder calls OnStop one time.
	stored, err := m.recorder.Start(mediarecord.StartOptions{
		Kind:       mediarecord.ComputerKind,
		TabID:      tabID,
		ByUser:     byUser,
		AgentTabID: agentTabID,
		Format:     leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4,
		OnStop: func(reason string) {
			stopReason <- reason
			m.recordingStopped(tabID, started.Load(), requested, reason)
		},
	})
	if err != nil {
		return "", actionNotSent, err
	}
	rec := &computerRecording{Recording: stored, writes: mediarecord.NewWriteQueue()}
	started.Store(rec)

	outcome, joined := actionNotSent, false
	begin := func() (err error) {
		outcome, joined, err = m.beginRecording(tabID, rec, admitStart, stopReason, closeRequested)
		return err
	}
	if m.cfg.AdmitRecordingStart != nil {
		err = m.cfg.AdmitRecordingStart(ctx, tabID, begin)
	} else {
		err = begin()
	}
	switch {
	case err == nil:
		m.reportBegunUse()
		return rec.ID(), outcome, nil
	case joined:
		// beginRecording ended it. The caller finds its files complete.
		rec.writes.Wait()
	default:
		// The companion never knew this recording, so nobody needs its files.
		rec.writes.Discard(nil)
		m.recorder.Discard(stored)
	}
	return "", outcome, err
}

// beginRecording gives rec to the session of the tab, and returns after the companion
// records it. After an error, it ended rec, and waited for no write, because it holds
// policyMu. joined is false when the session never had rec.
func (m *Manager) beginRecording(tabID string, rec *computerRecording, admit func() (*computerSession, error), stopReason <-chan string, closeRequested func()) (outcome actionOutcome, joined bool, err error) {
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	m.mu.Lock()
	// The sender can lose control, and the tab can close, while the disk creates the files.
	s, err := admit()
	if err != nil {
		m.mu.Unlock()
		return actionNotSent, false, err
	}
	// The first pictures can arrive before the reply, so the recording takes them from
	// now on. The state shows it only after the reply.
	rec.first = s.shownDisplayLocked()
	m.recorder.Begin(rec.Recording)
	s.recording = rec
	m.goLocked(rec.writes.Wait) // The shutdown waits for the last write.
	comp, generation := m.companion, s.generation
	m.mu.Unlock()

	outcome, err = m.startRecordingEncoder(comp, tabID, rec.ID(), generation, closeRequested)
	closeRequested()
	status := msgRecordingNotStarted
	if err == nil {
		// The store can wait for the disk now, so this asks only for a stop that it reported. A
		// later one comes to recordingStopped.
		select {
		case status = <-stopReason:
			err = companionUnavailable(msgRecordingEndedAtStart)
		default:
		}
	}
	m.mu.Lock()
	attached := m.sessions[tabID] == s && s.recording == rec
	switch {
	case !attached && err == nil:
		// A pause or an eviction stopped it, and the state gives the reason.
		err = companionUnavailable(msgRecordingEndedAtStart)
	case !attached:
	case err != nil:
		s.detachRecordingLocked()
		s.recordingStatus = status
		m.broadcastStateLocked(s)
	default:
		s.recordingRuns = true
		s.recordingStatus = ""
		m.broadcastStateLocked(s)
	}
	m.mu.Unlock()
	if err != nil {
		if attached && outcome != actionRefused {
			comp.stopRecording(tabID, rec.ID())
		}
		rec.abandon(m.recorder, status)
	}
	return outcome, true, err
}

// startRecordingEncoder returns after the companion records. It calls requested while
// the request holds the write slot, so a later request goes out after it.
func (m *Manager) startRecordingEncoder(comp *companionConn, tabID, recordingID string, generation uint64, requested func()) (actionOutcome, error) {
	ctx, cancel := context.WithTimeout(context.Background(), m.nativeCallTimeout)
	defer cancel()
	outcome := actionNotSent
	reply, err := comp.callAdmitted(ctx, &computeripcv1.IpcEnvelope{
		Body: &computeripcv1.IpcEnvelope_StartRecordingEncoder{
			StartRecordingEncoder: &computeripcv1.StartRecordingEncoderRequest{
				TabId:              tabID,
				RecordingId:        recordingID,
				SessionGeneration:  generation,
				KeyframeIntervalMs: 2_000,
			},
		},
	}, func() error {
		outcome = actionUnknown
		requested()
		return nil
	})
	switch {
	case companionRefused(err):
		return actionRefused, err
	case err != nil:
		return outcome, err
	case reply.GetStartRecordingEncoderResp() == nil:
		return outcome, companionUnavailable("The companion did not confirm that it records.")
	}
	return actionDone, nil
}

// recordingStopped handles a stop that the recorder decided, such as an eviction. Each
// other stop detaches the recording from its session before, so nothing remains to do.
// The writer of any recording can call it, so it waits for nothing.
func (m *Manager) recordingStopped(tabID string, rec *computerRecording, requested <-chan struct{}, reason string) {
	m.mu.Lock()
	s := m.sessions[tabID]
	if rec == nil || s == nil || s.recording != rec {
		m.mu.Unlock()
		return
	}
	s.detachRecordingLocked()
	s.recordingStatus = reason
	m.broadcastStateLocked(s)
	if comp := m.companion; comp != nil && !m.ending {
		m.goLocked(func() {
			<-requested
			comp.stopRecording(tabID, rec.ID())
		})
	}
	m.mu.Unlock()
	rec.writes.Discard(nil)
}

// detachRecordingLocked returns the recording of the session, or nil. The caller stops
// it with finish or abandon.
func (s *computerSession) detachRecordingLocked() *computerRecording {
	rec := s.recording
	s.recording, s.recordingRuns = nil, false
	return rec
}

func stopRecordingRequest(tabID, recordingID string) *computeripcv1.IpcEnvelope {
	return &computeripcv1.IpcEnvelope{
		Body: &computeripcv1.IpcEnvelope_StopRecordingEncoder{
			StopRecordingEncoder: &computeripcv1.StopRecordingEncoderRequest{TabId: tabID, RecordingId: recordingID},
		},
	}
}

// stopRecording stops the encoder of a recording that takes no more pictures.
func (c *companionConn) stopRecording(tabID, recordingID string) {
	if err := c.send(stopRecordingRequest(tabID, recordingID)); err != nil {
		slog.Warn("computer: tell the companion to stop a recording", "tab_id", tabID, "error", err)
		c.close()
	}
}

// recordingFinishLimit limits the wait for the last pictures of a recording. The companion
// serves one request at a time, so a request of another tab can take longer.
const recordingFinishLimit = time.Second

// finishRecording stops the encoder of a recording, and returns after its last picture
// arrived. Without an answer, the recording ends with the pictures that it has.
func (c *companionConn) finishRecording(tabID, recordingID string) {
	ctx, cancel := context.WithTimeout(context.Background(), recordingFinishLimit)
	defer cancel()
	sent := false
	_, err := c.callAdmitted(ctx, stopRecordingRequest(tabID, recordingID), func() error {
		sent = true
		return nil
	})
	if err == nil {
		return
	}
	slog.Warn("computer: the last picture of a recording can be missing, because the companion did not confirm its end", "tab_id", tabID, "error", err)
	if !sent {
		// Another request held the connection for the whole time. The encoder must stop.
		c.stopRecording(tabID, recordingID)
	}
}

// stopRecordingFor stops the recording of a tab for the sender. An agent cannot stop a
// recording that the user started. A stop without a recording succeeds.
func (m *Manager) stopRecordingFor(sender actionSender) (actionOutcome, error) {
	rec, err := m.takeRecordingOf(sender)
	if err != nil {
		return actionNotSent, err
	}
	if rec != nil {
		// The sender can read the complete recording then. No other operation waits for the
		// disk, because this holds no lock.
		rec.finish(m.recorder, "requested")
		rec.writes.Wait()
	}
	return actionDone, nil
}

// takeRecordingOf detaches the recording that the sender stops, after the companion sent
// its last picture. It returns nil when nothing records.
func (m *Manager) takeRecordingOf(sender actionSender) (*computerRecording, error) {
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	m.mu.Lock()
	// The sender can lose control while this waits for policyMu.
	s, err := m.admitActionLocked(sender)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if s.recording == nil {
		m.mu.Unlock()
		return nil, nil
	}
	if sender.kind == leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT && s.recording.ByUser() {
		m.mu.Unlock()
		return nil, recordingRefused(msgUserStartedRecording)
	}
	rec, comp := s.recording, m.companion
	m.mu.Unlock()

	if comp != nil {
		// The recording stays attached, because its last pictures come before the reply. Each
		// pause of the session still ends it at once.
		comp.finishRecording(sender.tabID, rec.ID())
	}
	m.mu.Lock()
	if m.sessions[sender.tabID] == s && s.recording == rec {
		s.detachRecordingLocked()
		m.broadcastStateLocked(s)
	}
	m.mu.Unlock()
	return rec, nil
}

// appendActionToTimeline shows an action in the recording of the session, with the point
// that it used and the area that it changed.
func (m *Manager) appendActionToTimeline(tabID string, summary actionSummary, reply *computeripcv1.ExecuteActionResponse, outcome actionOutcome) {
	m.mu.Lock()
	s := m.sessions[tabID]
	if s == nil || s.privateEntry || s.recording == nil {
		m.mu.Unlock()
		return
	}
	rec := s.recording
	event := &leapmuxv1.MediaTimelineEvent{
		OffsetMs:       max(m.clock.Now().UnixMilli()-rec.StartUnixMs(), 0),
		Kind:           "action",
		Label:          summary.verb + outcome.auditSuffix(),
		Detail:         summary.target,
		Redacted:       summary.redacted,
		ChangedPercent: reply.GetEffect().GetChangedPercent(),
	}
	if display := s.shownDisplayLocked(); display != nil {
		picture := display.pictureIn(rec.first)
		event.X, event.Y = picture.point(reply.GetPointer())
		event.ChangedArea = picture.area(reply.GetEffect().GetChangedRect())
	}
	m.mu.Unlock()
	rec.writes.PushKept(func() { m.recorder.AppendTimeline(rec.Recording, event) })
}

// desktopRect is a rectangle in the desktop space.
type desktopRect struct {
	left, top, width, height float64
}

// shownDisplayLocked returns the active display, or nil when its size is unknown.
func (s *computerSession) shownDisplayLocked() *desktopRect {
	for _, d := range s.displays {
		if d.GetDisplayId() == s.activeDisplayID && d.GetLogicalWidth() > 0 && d.GetLogicalHeight() > 0 {
			return &desktopRect{float64(d.GetOriginX()), float64(d.GetOriginY()), d.GetLogicalWidth(), d.GetLogicalHeight()}
		}
	}
	return nil
}

// recordedPicture converts a position of the desktop to shares of a picture of a recording,
// from 0 to 1. So they apply to a picture of any size.
type recordedPicture struct {
	// display is what the picture shows, and frame is the complete picture with its black bars,
	// both in the desktop space.
	display, frame desktopRect
}

// pictureIn returns the picture of a display in a recording whose first picture shows first.
// The recording keeps the size of that one. The companion scales each other display into it
// without a change of its shape, and puts black bars on both sides.
func (d desktopRect) pictureIn(first *desktopRect) recordedPicture {
	picture := recordedPicture{display: d, frame: d}
	if first != nil {
		scale := min(first.width/d.width, first.height/d.height)
		width, height := first.width/scale, first.height/scale
		picture.frame = desktopRect{d.left - (width-d.width)/2, d.top - (height-d.height)/2, width, height}
	}
	return picture
}

// point returns where a point of the desktop is, or nil for one outside of the display.
func (p recordedPicture) point(at *leapmuxv1.ComputerPosition) (x, y *float64) {
	d := p.display
	if at == nil || at.GetX() < d.left || at.GetX() >= d.left+d.width || at.GetY() < d.top || at.GetY() >= d.top+d.height {
		return nil, nil
	}
	return new((at.GetX() - p.frame.left) / p.frame.width), new((at.GetY() - p.frame.top) / p.frame.height)
}

// area returns the part of a rectangle of the desktop that is on the display, or nil.
func (p recordedPicture) area(rect *leapmuxv1.ComputerRect) *leapmuxv1.MediaPictureArea {
	d := p.display
	left, right := max(rect.GetX(), d.left), min(rect.GetX()+rect.GetWidth(), d.left+d.width)
	top, bottom := max(rect.GetY(), d.top), min(rect.GetY()+rect.GetHeight(), d.top+d.height)
	if rect == nil || right <= left || bottom <= top {
		return nil
	}
	return &leapmuxv1.MediaPictureArea{
		X: (left - p.frame.left) / p.frame.width, Y: (top - p.frame.top) / p.frame.height,
		Width: (right - left) / p.frame.width, Height: (bottom - top) / p.frame.height,
	}
}

// Recordings lists the saved recordings of a tab, the oldest first. It needs only the
// policy, as each other read of a recording does, and no session, because the recordings
// of a closed session stay.
func (m *Manager) Recordings(tabID string) ([]*leapmuxv1.MediaRecordingSummary, error) {
	if err := m.requireRecordingReadable(); err != nil {
		return nil, err
	}
	return m.recorder.List(mediarecord.ComputerKind, tabID), nil
}

// HasRecordings reports whether the close of a tab deletes a recording. It tells nothing about
// the content, so it does not depend on the policy.
func (m *Manager) HasRecordings(tabID string) bool {
	return len(m.recorder.List(mediarecord.ComputerKind, tabID)) != 0
}

// ReadRecording reads one page of a saved recording.
func (m *Manager) ReadRecording(ctx context.Context, req *leapmuxv1.ReadComputerRecordingRequest) (*leapmuxv1.MediaRecordingPage, error) {
	if err := m.requireRecordingReadable(); err != nil {
		return nil, err
	}
	return m.recorder.ReadRecording(ctx, mediarecord.ComputerKind, req.GetTabId(), req.GetRead())
}

// ReadRecordingFrame returns one picture of a saved recording.
func (m *Manager) ReadRecordingFrame(ctx context.Context, tabID string, query *leapmuxv1.MediaRecordingFrameQuery) (*leapmuxv1.MediaRecordedStill, error) {
	if err := m.requireRecordingReadable(); err != nil {
		return nil, err
	}
	return m.recorder.ReadRecordingFrame(ctx, mediarecord.ComputerKind, tabID, query)
}

// ExtractRecordingClip returns a part of a saved recording as an MP4 file of at most
// maxBytes. startUnixMs is the time at which the recording began, and not the clip. The
// offsets count from there, so the clip shows the desktop from startUnixMs+startOffsetMs.
func (m *Manager) ExtractRecordingClip(tabID, recordingID string, startOffsetMs, endOffsetMs int64, maxBytes int) (clip []byte, startUnixMs int64, err error) {
	// The store can evict the recording after the clip, so this reads the time first.
	startUnixMs, err = m.recordingStart(tabID, recordingID)
	if err != nil {
		return nil, 0, err
	}
	clip, err = m.recorder.ExtractClip(mediarecord.ComputerKind, tabID, recordingID, startOffsetMs, endOffsetMs, maxBytes)
	return clip, startUnixMs, err
}

// recordingStart returns the time at which a saved recording began, in milliseconds
// since the Unix epoch. An offset in the recording counts from there.
func (m *Manager) recordingStart(tabID, recordingID string) (int64, error) {
	if err := m.requireRecordingReadable(); err != nil {
		return 0, err
	}
	rec := m.recorder.RecordingByID(mediarecord.ComputerKind, tabID, recordingID)
	if rec == nil {
		return 0, &mediarecord.NotFoundError{Message: fmt.Sprintf("this tab has no recording %s", recordingID)}
	}
	return rec.StartUnixMs(), nil
}

// requireRecordingReadable refuses each read of a saved recording while Computer Use
// is off. A recording needs no live session.
func (m *Manager) requireRecordingReadable() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.checkPolicyLocked(leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE)
}
