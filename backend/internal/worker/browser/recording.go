package browser

import (
	"context"
	"errors"
	"slices"
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

const stillIntervalMs int64 = 10_000

const (
	msgAlreadyRecording     = "this browser tab is recording already; stop it with `leapmux browser record stop`"
	msgNotRecording         = "this browser tab is not recording"
	msgUserStartedRecording = "the user started this recording"
)

// recordingState holds a session's active recording and the status message of
// the last recording that stopped on its own. Guarded by Session.mu.
type recordingState struct {
	recording       *recording
	recordingStatus string
}

// recording holds an active recording, the queue of its frames, and the optional FMP4
// encoder.
type recording struct {
	rec     *mediarecord.Recording
	id, dir string
	byUser  bool
	session *Session
	release func()
	enc     RecordingEncoder
	r       *recorder
	// writes encodes and stores the frames in order.
	writes *mediarecord.WriteQueue
	// Only a write uses the next five fields.
	lastStillMs    int64
	hasStill       bool
	lastKeyframeMs int64
	hasKeyframe    bool
	// actionStillDue asks for a still that shows the page after an agent's action.
	actionStillDue bool

	actionMu sync.Mutex
	// actionTimes holds the time of each agent's action that no frame followed yet,
	// in ascending order.
	actionTimes []int64
}

type recordingFrame struct {
	jpeg           []byte
	capturedUnixMs int64
}

// enqueue takes each frame and never waits, because the page's event loop calls
// it. acknowledge tells Chromium that it can send more frames. While the queue is
// full, the queue calls it later. Chromium stops after a few frames without an
// acknowledgement, so the queue grows by only a few frames more, and the recording
// loses none of them.
func (rec *recording) enqueue(frame recordingFrame, acknowledge func()) {
	rec.writes.Push(int64(len(frame.jpeg)), func() { rec.r.append(rec, frame) }, acknowledge)
}

// drainWriter writes each queued frame, refuses the later ones, and releases the encoder.
func (rec *recording) drainWriter() {
	rec.writes.Close(rec.closeEncoder)
	rec.writes.Wait()
}

func (rec *recording) closeEncoder() {
	if rec.enc != nil {
		_ = rec.enc.Close()
	}
}

// recorder adapts the shared mediarecord.Recorder to Browser sessions and their
// lifecycle holds and state notifications.
type recorder struct {
	m     *Manager
	store *mediarecord.Recorder

	mu     sync.Mutex
	active map[string]*recording
}

func newRecorder(m *Manager) *recorder {
	return &recorder{m: m, store: m.cfg.Recorder, active: map[string]*recording{}}
}

func mapMediaRecordErr(err error) error {
	if err == nil {
		return nil
	}
	var (
		argErr  *mediarecord.ArgumentError
		nfErr   *mediarecord.NotFoundError
		unavErr *mediarecord.UnavailableError
		precErr *mediarecord.FailedPreconditionError
	)
	switch {
	case errors.As(err, &argErr):
		return &ArgumentError{Message: argErr.Message}
	case errors.As(err, &nfErr):
		return &NotFoundError{Message: nfErr.Message}
	case errors.As(err, &precErr):
		return &RefusedError{Message: precErr.Message}
	case errors.As(err, &unavErr):
		return &UnavailableError{Reason: unavErr.Message}
	default:
		return err
	}
}

func (r *recorder) start(s *Session, actor Actor) error {
	r.mu.Lock()
	s.mu.Lock()
	closed, busy := s.closed, s.recording != nil
	s.mu.Unlock()
	switch {
	case closed:
		r.mu.Unlock()
		return errSessionClosed
	case busy:
		r.mu.Unlock()
		return &RefusedError{Message: msgAlreadyRecording}
	}

	format := leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG
	var enc RecordingEncoder
	if tc := r.m.transcoder(); tc != nil {
		if startedEnc, encErr := tc.StartRecordingEncoder(); encErr == nil && startedEnc != nil {
			enc = startedEnc
			format = leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4
		}
	}

	recWrapper := &recording{byUser: actor.User, session: s, enc: enc, r: r}
	storeRec, err := r.store.Start(mediarecord.StartOptions{
		Kind:       mediarecord.BrowserKind,
		TabID:      s.tabID,
		ByUser:     actor.User,
		AgentTabID: actor.AgentTabID,
		Format:     format,
		OnStop: func(reason string) {
			r.finishWrapper(recWrapper, reason)
		},
	})
	if err != nil {
		if enc != nil {
			_ = enc.Close()
		}
		r.mu.Unlock()
		return mapMediaRecordErr(err)
	}

	recWrapper.rec = storeRec
	recWrapper.id = storeRec.ID()
	recWrapper.dir = storeRec.Dir()
	recWrapper.writes = mediarecord.NewWriteQueue()
	recWrapper.release = r.m.Hold(s.tabID)
	r.active[s.tabID] = recWrapper
	s.mu.Lock()
	r.store.Begin(storeRec)
	s.recording = recWrapper
	s.recordingStatus = ""
	s.mu.Unlock()
	r.mu.Unlock()
	return nil
}

func (r *recorder) finishWrapper(rec *recording, reason string) {
	r.mu.Lock()
	if r.active[rec.sessionTabID()] == rec {
		delete(r.active, rec.sessionTabID())
	}
	release := rec.release
	rec.release = nil
	s := rec.session
	rec.session = nil
	r.mu.Unlock()

	// The viewers still use the screencast, so its held acknowledgements must go out.
	rec.writes.Discard(rec.closeEncoder)
	if release != nil {
		release()
	}
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.recording == rec {
		s.recording = nil
	}
	if reason != "" {
		s.recordingStatus = reason
	}
	s.mu.Unlock()
	go func() {
		s.changed()
		s.updateScreencast()
	}()
}

func (rec *recording) sessionTabID() string {
	if rec.session != nil {
		return rec.session.tabID
	}
	return ""
}

func (r *recorder) append(rec *recording, frame recordingFrame) {
	if rec == nil || len(frame.jpeg) == 0 {
		return
	}
	if rec.enc == nil {
		r.store.AppendMJPEGFrame(rec.rec, frame.jpeg, frame.capturedUnixMs)
		return
	}
	offsetMs := max(int64(0), frame.capturedUnixMs-rec.rec.StartUnixMs())
	// Choose by capture time. A slow encoder can still be writing frames
	// captured before the action when its timeline entry arrives.
	if rec.takeActionsUntil(frame.capturedUnixMs) {
		rec.actionStillDue = true
	}
	needStill := !rec.hasStill || offsetMs-rec.lastStillMs >= stillIntervalMs || rec.actionStillDue
	// A clip can start only at a keyframe, so the recording needs them more often
	// than stills.
	needKeyframe := needStill || !rec.hasKeyframe || offsetMs-rec.lastKeyframeMs >= mediarecord.DefaultFragmentDurationMs
	sample, stillJPEG, err := rec.enc.Encode(frame.jpeg, offsetMs, needKeyframe)
	if err != nil {
		r.store.Stop(rec.rec, "The recording stopped because LeapMux Computer Use ended or could not encode a frame.")
		return
	}
	if !r.store.AppendFMP4Sample(rec.rec, sample) {
		return
	}
	if sample.Keyframe {
		rec.lastKeyframeMs, rec.hasKeyframe = offsetMs, true
	}
	if !needStill || !sample.Keyframe {
		return
	}
	if len(stillJPEG) == 0 {
		stillJPEG = frame.jpeg
	}
	if r.store.AppendStill(rec.rec, offsetMs, "image/jpeg", stillJPEG) >= 0 {
		rec.lastStillMs = offsetMs
		rec.hasStill = true
		rec.actionStillDue = false
	}
}

// takeActionsUntil removes the actions at or before unixMs, and reports whether it
// found one. One picture shows the effect of all of them.
func (rec *recording) takeActionsUntil(unixMs int64) bool {
	rec.actionMu.Lock()
	defer rec.actionMu.Unlock()
	n, _ := slices.BinarySearch(rec.actionTimes, unixMs+1)
	rec.actionTimes = slices.Delete(rec.actionTimes, 0, n)
	return n > 0
}

func (r *recorder) recordAction(rec *recording, entry *leapmuxv1.BrowserActivityEntry) {
	if rec == nil || entry == nil {
		return
	}
	verb := entry.GetVerb()
	if verb == "record start" || verb == "record stop" {
		return
	}
	if rec.enc != nil {
		rec.actionMu.Lock()
		i, _ := slices.BinarySearch(rec.actionTimes, entry.GetTimeUnixMs())
		rec.actionTimes = slices.Insert(rec.actionTimes, i, entry.GetTimeUnixMs())
		rec.actionMu.Unlock()
	}
	offsetMs := max(int64(0), entry.GetTimeUnixMs()-rec.rec.StartUnixMs())
	kind := "agent_action"
	if entry.GetResult() != "" && entry.GetResult() != activityOK {
		kind = "error"
	}
	detail := entry.GetElement()
	if detail == "" {
		detail = entry.GetOrigin()
	}
	event := &leapmuxv1.MediaTimelineEvent{OffsetMs: offsetMs, Kind: kind, Label: verb, Detail: detail}
	// The reply of the action must not wait for the disk.
	rec.writes.PushKept(func() { r.store.AppendTimeline(rec.rec, event) })
}

func (r *recorder) stop(s *Session, actor Actor) error {
	rec := s.currentRecording()
	switch {
	case rec == nil:
		return &RefusedError{Message: msgNotRecording}
	case !actor.User && rec.byUser:
		return &RefusedError{Message: msgUserStartedRecording}
	}
	rec.drainWriter()
	r.store.Stop(rec.rec, "")
	return nil
}

func (r *recorder) stopSession(s *Session) {
	rec := s.currentRecording()
	if rec == nil {
		return
	}
	rec.drainWriter()
	r.store.Stop(rec.rec, "")
}

func (r *recorder) stopAll() {
	r.mu.Lock()
	running := make([]*recording, 0, len(r.active))
	for _, rec := range r.active {
		running = append(running, rec)
	}
	r.mu.Unlock()
	for _, rec := range running {
		rec.drainWriter()
	}
	r.store.StopAll(mediarecord.BrowserKind)
}

func (r *recorder) forgetTab(tabID string) {
	r.mu.Lock()
	rec := r.active[tabID]
	r.mu.Unlock()
	if rec != nil {
		rec.drainWriter()
	}
	r.store.ForgetTab(mediarecord.BrowserKind, tabID)
}

// ---- The session's side --------------------------------------------------------

func (s *Session) currentRecording() *recording {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recording
}

// record runs the `record` action: start or stop the session's recording. It is
// exempt from the controller rule (controllerExempt): a user may record an agent's
// work, and an agent may record its own.
func (s *Session) record(ctx context.Context, actor Actor, a *leapmuxv1.BrowserRecordAction) (*leapmuxv1.ActOnBrowserResponse, error) {
	switch a.GetOperation() {
	case leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START:
		if err := s.EnsureOpen(ctx); err != nil {
			return nil, err
		}
		if err := s.m.recorder.start(s, actor); err != nil {
			return nil, err
		}
		s.changed()
		// A static page sends no picture to a screencast that runs already, and
		// the recording needs a first one.
		s.mu.Lock()
		s.castForceRefresh = true
		s.mu.Unlock()
		s.updateScreencast()
	case leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_STOP:
		if err := s.m.recorder.stop(s, actor); err != nil {
			return nil, err
		}
	default:
		return nil, &ArgumentError{Message: "the record operation is missing: start or stop"}
	}
	return &leapmuxv1.ActOnBrowserResponse{Target: s.activeTargetInfo(), Effects: &leapmuxv1.BrowserEffects{}}, nil
}

func (s *Session) activeTargetInfo() *leapmuxv1.BrowserTargetInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	info := &leapmuxv1.BrowserTargetInfo{TabId: s.tabID, PageId: s.active}
	if p := s.readyPageLocked(s.active); p != nil {
		info.Url, info.Title = p.url, stripNUL(p.title)
	}
	return info
}

// Recordings lists the session's recordings, oldest first.
func (s *Session) Recordings() *leapmuxv1.BrowserRecordingsResult {
	return &leapmuxv1.BrowserRecordingsResult{Recordings: s.m.recorder.store.List(mediarecord.BrowserKind, s.tabID)}
}

// ReadRecording reads one page of one of the session's recordings.
func (s *Session) ReadRecording(ctx context.Context, read *leapmuxv1.MediaRecordingRead) (*leapmuxv1.MediaRecordingPage, error) {
	page, err := s.m.recorder.store.ReadRecording(ctx, mediarecord.BrowserKind, s.tabID, read)
	return page, mapMediaRecordErr(err)
}

// ReadRecordingFrame reads one exact frame from a tab's recording without
// opening or resuming Chromium.
func (s *Session) ReadRecordingFrame(ctx context.Context, query *leapmuxv1.MediaRecordingFrameQuery) (*leapmuxv1.MediaRecordedStill, error) {
	still, err := s.m.recorder.store.ReadRecordingFrame(ctx, mediarecord.BrowserKind, s.tabID, query)
	return still, mapMediaRecordErr(err)
}

// ExtractRecordingClip extracts a <=10 MiB fMP4 clip from an FMP4 recording
// (returning RefusedError / FailedPrecondition on MJPEG recordings). startUnixMs is the
// time at which the recording began, and the offsets count from there.
func (s *Session) ExtractRecordingClip(recordingID string, startOffsetMs, endOffsetMs int64, maxBytes int) (clip []byte, startUnixMs int64, err error) {
	// The store can evict the recording after the clip, so this reads the time first.
	if rec := s.m.recorder.store.RecordingByID(mediarecord.BrowserKind, s.tabID, recordingID); rec != nil {
		startUnixMs = rec.StartUnixMs()
	}
	clip, err = s.m.recorder.store.ExtractClip(mediarecord.BrowserKind, s.tabID, recordingID, startOffsetMs, endOffsetMs, maxBytes)
	if err != nil {
		return nil, 0, mapMediaRecordErr(err)
	}
	return clip, startUnixMs, nil
}
