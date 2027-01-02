package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"google.golang.org/protobuf/proto"
)

// fakeBrowserManager is the browserManager of the service tests. It records
// each call, and for a CloseSession whether the payload row was already gone,
// so a test can see that the close committed first.
type fakeBrowserManager struct {
	svc *Service

	mu         sync.Mutex
	sessions   map[string]*fakeBrowserSession
	registered []browser.SessionKey
	closed     []string
	rowGone    []bool
	suspended  []string
	holds      int
	// sessionErr, when set, is the error of Session.
	sessionErr error
	// waitReadyErr, when set, is the error of WaitReady.
	waitReadyErr error
	// onWaitReady, when set, runs during WaitReady outside f.mu.
	onWaitReady func(context.Context) error
	// browserPIDs is what BrowserPIDs returns: empty stands for no running
	// browser.
	browserPIDs []int
	// availability, when set, is what Availability returns.
	availability *browser.Availability
	// shutdowns records the budget of each Shutdown; onShutdown, when set,
	// runs inside each Shutdown, so a test sees the state at that point.
	shutdowns  []time.Duration
	onShutdown func()
}

func newFakeBrowserManager(svc *Service) *fakeBrowserManager {
	return &fakeBrowserManager{svc: svc, sessions: map[string]*fakeBrowserSession{}}
}

func (f *fakeBrowserManager) Session(_ context.Context, key browser.SessionKey) (browserSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessionErr != nil {
		return nil, f.sessionErr
	}
	if s, ok := f.sessions[key.TabID]; ok {
		return s, nil
	}
	f.registered = append(f.registered, key)
	s := newFakeBrowserSession(key)
	f.sessions[key.TabID] = s
	return s, nil
}

func (f *fakeBrowserManager) Registered(tabID string) (browserSession, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[tabID]
	if !ok {
		return nil, false
	}
	return s, true
}

func (f *fakeBrowserManager) session(tabID string) *fakeBrowserSession {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions[tabID]
}

func (f *fakeBrowserManager) CloseSession(userID userid.UserID, tabID string) {
	var gone bool
	if f.svc != nil {
		_, err := f.svc.TabPayloads.Get(context.Background(), userID.String(), tabID)
		gone = errors.Is(err, ErrTabPayloadNotFound)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, userID.String()+"/"+tabID)
	f.rowGone = append(f.rowGone, gone)
	if session := f.sessions[tabID]; session != nil {
		session.setUserRecording(false)
	}
	delete(f.sessions, tabID)
}

func (f *fakeBrowserManager) SuspendSession(tabID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.suspended = append(f.suspended, tabID)
	if s := f.sessions[tabID]; s != nil {
		if s.key.ProfileID != "" {
			s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
		}
		s.mu.Lock()
		s.state.Status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
		s.mu.Unlock()
	}
}

func (f *fakeBrowserManager) RemoveProfile(context.Context, string) error       { return nil }
func (f *fakeBrowserManager) WaitProfileInactive(context.Context, string) error { return nil }

func (f *fakeBrowserManager) Hold(string) func() {
	f.mu.Lock()
	f.holds++
	f.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			f.holds--
			f.mu.Unlock()
		})
	}
}

func (f *fakeBrowserManager) Availability(context.Context) browser.Availability {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.availability != nil {
		return *f.availability
	}
	return browser.Availability{Available: true, Executable: "/fake/chrome", Version: "158.0.8127.107"}
}

func (f *fakeBrowserManager) BrowserPIDs() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.browserPIDs)
}

func (f *fakeBrowserManager) WaitReady(ctx context.Context) error {
	f.mu.Lock()
	hook := f.onWaitReady
	err := f.waitReadyErr
	f.mu.Unlock()
	if hook != nil {
		return hook(ctx)
	}
	return err
}

func (f *fakeBrowserManager) setBrowserPIDs(pids ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.browserPIDs = pids
}

func (f *fakeBrowserManager) Shutdown(budget time.Duration) {
	f.mu.Lock()
	f.shutdowns = append(f.shutdowns, budget)
	onShutdown := f.onShutdown
	f.mu.Unlock()
	if onShutdown != nil {
		onShutdown()
	}
}

func (f *fakeBrowserManager) shutdownBudgets() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.shutdowns)
}

func (f *fakeBrowserManager) calls() ([]string, []bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.closed...), append([]bool(nil), f.rowGone...)
}

func (f *fakeBrowserManager) registrations() []browser.SessionKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]browser.SessionKey(nil), f.registered...)
}

// fakeBrowserSession is a session that records what the handlers ask of it,
// and applies the controller rule of Session.Act, so a test of the handlers
// sees the refusals that the real session gives.
type fakeBrowserSession struct {
	identity           *browser.SessionIdentity
	key                browser.SessionKey
	onEnsureOpen       func()
	afterTabPageSample func(browser.TabPageMetadata)

	mu          sync.Mutex
	state       *leapmuxv1.BrowserState
	url         string
	acts        []*leapmuxv1.ActOnBrowserRequest
	inputs      int
	viewers     []*fakeBrowserViewer
	subscribers []chan struct{}

	pickerCalls     []pickerCall
	picks           []*leapmuxv1.BrowserPick
	pickSubscribers []chan *leapmuxv1.BrowserPick
	activity        []*leapmuxv1.BrowserActivityEntry
	recordings      []*leapmuxv1.MediaRecordingSummary
	recordingReads  []string
	recordingFrames map[string][]*leapmuxv1.MediaRecordedStill
	recordingClips  map[string][]byte
	userRecording   bool
	downloads       []*leapmuxv1.BrowserDownload
	downloadBodies  map[string][]byte
	downloadReads   []string
	provided        []*leapmuxv1.ProvideBrowserFilesRequest

	onScreenshot       func(ctx context.Context, pageID string, q *leapmuxv1.BrowserScreenshotQuery, actor browser.Actor) (*leapmuxv1.BrowserScreenshotResult, *leapmuxv1.BrowserTargetInfo, error)
	onDiagnosticData   func(ctx context.Context, pageID string, actor browser.Actor, q *leapmuxv1.BrowserDiagnosticReportQuery) (*browser.DiagnosticData, error)
	onViewportMatrix   func(ctx context.Context, pageID string, actor browser.Actor, q *leapmuxv1.BrowserViewportMatrixQuery) (*browser.ViewportMatrixData, error)
	screenshots        int
	diagnosticReports  int
	viewportMatrices   int
	ensureOpens        int
	profileGrant       context.Context
	cancelProfileGrant context.CancelFunc
	profileAgentID     string
	profileWorkerID    string

	cdpOpeners []browser.Actor
}

func newFakeBrowserSession(key browser.SessionKey) *fakeBrowserSession {
	controller := leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER
	if key.OwnerTabID != "" {
		controller = leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT
	}
	return &fakeBrowserSession{
		identity: new(browser.SessionIdentity),
		key:      key,
		url:      key.URL,
		state: &leapmuxv1.BrowserState{
			TabId:        key.TabID,
			ProfileId:    key.ProfileID,
			BoundAgentId: key.BoundAgentID,
			Status:       leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY,
			Controller:   controller,
			ActivePageId: "p1",
			Pages:        []*leapmuxv1.BrowserPage{{PageId: "p1", Url: key.URL, Title: "Fake page"}},
		},
	}
}

func (s *fakeBrowserSession) TabID() string         { return s.key.TabID }
func (s *fakeBrowserSession) UserID() userid.UserID { return s.key.UserID }

func (s *fakeBrowserSession) URL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.url
}

func (s *fakeBrowserSession) TabPage() (browser.TabPageMetadata, bool) {
	s.mu.Lock()
	metadata := browser.TabPageMetadata{URL: s.url}
	active := false
	for _, page := range s.state.GetPages() {
		if page.GetPageId() == s.state.GetActivePageId() {
			metadata.Title = page.GetTitle()
			active = true
			break
		}
	}
	s.mu.Unlock()
	if s.afterTabPageSample != nil {
		s.afterTabPageSample(metadata)
	}
	return metadata, active
}

// navigate stands for a committed main-frame navigation: the URL moves and
// the manager's callback runs.
func (s *fakeBrowserSession) navigate(url string, onChange func(string)) {
	s.mu.Lock()
	s.url = url
	s.state.Pages[0].Url = url
	s.mu.Unlock()
	s.changed()
	if onChange != nil {
		onChange(s.key.TabID)
	}
}

func (s *fakeBrowserSession) LifecycleSnapshot() (browser.LifecycleSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Status == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING {
		return browser.LifecycleSnapshot{}, errors.New("the browser session is changing")
	}
	return browser.LifecycleSnapshot{
		Identity:   s.identity,
		Generation: s.state.RestartId,
		Live:       s.state.Status == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY,
	}, nil
}

func (s *fakeBrowserSession) State() *leapmuxv1.BrowserState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneFakeState(s.state)
}

func cloneFakeState(st *leapmuxv1.BrowserState) *leapmuxv1.BrowserState {
	return proto.CloneOf(st)
}

func (s *fakeBrowserSession) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.subscribers = append(s.subscribers, ch)
	s.mu.Unlock()
	return ch, func() {}
}

func (s *fakeBrowserSession) changed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ch := range s.subscribers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *fakeBrowserSession) EnsureOpen(context.Context) error {
	s.mu.Lock()
	s.ensureOpens++
	s.mu.Unlock()
	if s.onEnsureOpen != nil {
		s.onEnsureOpen()
	}
	return nil
}

func (s *fakeBrowserSession) Watch(view browser.ViewSize) browserViewer {
	v := &fakeBrowserViewer{frames: make(chan *leapmuxv1.BrowserMediaFrame, 4), view: view}
	s.mu.Lock()
	s.viewers = append(s.viewers, v)
	s.mu.Unlock()
	return v
}

func (s *fakeBrowserSession) viewer(i int) *fakeBrowserViewer {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i >= len(s.viewers) {
		return nil
	}
	return s.viewers[i]
}

func (s *fakeBrowserSession) ApplyInput(context.Context, string, uint64, []*leapmuxv1.BrowserInputEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Controller != leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		return &browser.RefusedError{Message: "take control first"}
	}
	s.inputs++
	return nil
}

func (s *fakeBrowserSession) Controller() leapmuxv1.BrowserController {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Controller
}

func (s *fakeBrowserSession) SetController(c leapmuxv1.BrowserController) {
	s.mu.Lock()
	s.state.Controller = c
	if c == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER && s.cancelProfileGrant != nil {
		s.cancelProfileGrant()
	}
	s.mu.Unlock()
	s.changed()
}

func (s *fakeBrowserSession) SetProfileBinding(agentID string) {
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	s.mu.Lock()
	s.state.BoundAgentId = agentID
	s.mu.Unlock()
	s.changed()
}

func (s *fakeBrowserSession) ProfileAccess(workerID, agentID string) context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if workerID == s.profileWorkerID && agentID == s.profileAgentID {
		return s.profileGrant
	}
	return nil
}

func (s *fakeBrowserSession) GrantProfileAccess(generation, workerID, agentID string) error {
	s.mu.Lock()
	if generation == "" || generation != s.state.GetProfileSessionId() || agentID != s.state.GetBoundAgentId() {
		s.mu.Unlock()
		return &browser.RefusedError{Message: "the browser profile session or binding changed"}
	}
	if s.cancelProfileGrant != nil {
		s.cancelProfileGrant()
	}
	s.profileGrant, s.cancelProfileGrant = context.WithCancel(context.Background())
	s.profileWorkerID, s.profileAgentID = workerID, agentID
	s.state.Controller = leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT
	s.mu.Unlock()
	s.changed()
	return nil
}

// Act applies Session.Act's controller rule, from which `record` and the
// user's `window` are exempt; the ownership rule is the handler's, which a
// test of the handler checks.
func (s *fakeBrowserSession) Act(_ context.Context, actor browser.Actor, req *leapmuxv1.ActOnBrowserRequest, options browser.ActionOptions) (*leapmuxv1.ActOnBrowserResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := browser.CheckActionActor(actor, req); err != nil {
		return nil, err
	}
	_, record := req.GetAction().(*leapmuxv1.ActOnBrowserRequest_Record)
	_, window := req.GetAction().(*leapmuxv1.ActOnBrowserRequest_Window)
	switch {
	case record, window:
	case actor.User && s.state.Controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT:
		return nil, &browser.RefusedError{Message: "take control first"}
	case !actor.User && s.state.Controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER:
		return nil, &browser.RefusedError{Message: "the user controls this browser tab; wait with `leapmux browser wait --agent-control`"}
	}
	if req.GetUpload() != nil && options.BeforeUploadDispatch != nil {
		options.BeforeUploadDispatch()
	}
	s.acts = append(s.acts, req)
	return &leapmuxv1.ActOnBrowserResponse{Target: &leapmuxv1.BrowserTargetInfo{TabId: s.key.TabID, PageId: "p1"}, Effects: &leapmuxv1.BrowserEffects{}}, nil
}

func (s *fakeBrowserSession) actions() []*leapmuxv1.ActOnBrowserRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*leapmuxv1.ActOnBrowserRequest(nil), s.acts...)
}

func (s *fakeBrowserSession) Wait(context.Context, *leapmuxv1.WaitForBrowserRequest) (*leapmuxv1.WaitForBrowserResponse, error) {
	return &leapmuxv1.WaitForBrowserResponse{Met: true, Target: &leapmuxv1.BrowserTargetInfo{TabId: s.key.TabID}}, nil
}

func (s *fakeBrowserSession) TextInputAt(_ context.Context, pageID string, _ *leapmuxv1.BrowserPoint) (bool, *leapmuxv1.BrowserTargetInfo, error) {
	return false, targetInfo(s, pageID), nil
}

func (s *fakeBrowserSession) Snapshot(_ context.Context, pageID string, _ *leapmuxv1.BrowserSnapshotQuery) (*leapmuxv1.BrowserSnapshotResult, *leapmuxv1.BrowserTargetInfo, error) {
	return &leapmuxv1.BrowserSnapshotResult{Text: "- page \"Fake page\"\n"}, targetInfo(s, pageID), nil
}

func (s *fakeBrowserSession) Find(_ context.Context, pageID string, _ *leapmuxv1.BrowserFindQuery) (*leapmuxv1.BrowserFindResult, *leapmuxv1.BrowserTargetInfo, error) {
	return &leapmuxv1.BrowserFindResult{}, targetInfo(s, pageID), nil
}

func (s *fakeBrowserSession) Screenshot(ctx context.Context, pageID string, q *leapmuxv1.BrowserScreenshotQuery, actor browser.Actor) (*leapmuxv1.BrowserScreenshotResult, *leapmuxv1.BrowserTargetInfo, error) {
	s.mu.Lock()
	s.screenshots++
	fn := s.onScreenshot
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, pageID, q, actor)
	}
	return &leapmuxv1.BrowserScreenshotResult{MimeType: "image/png"}, targetInfo(s, pageID), nil
}

func (s *fakeBrowserSession) Console(_ context.Context, pageID string, _ string, _ *leapmuxv1.BrowserConsoleQuery) (*leapmuxv1.BrowserConsoleResult, *leapmuxv1.BrowserTargetInfo, error) {
	return &leapmuxv1.BrowserConsoleResult{}, targetInfo(s, pageID), nil
}

func (s *fakeBrowserSession) NetworkList(_ context.Context, pageID string, _ string, _ *leapmuxv1.BrowserNetworkListQuery) (*leapmuxv1.BrowserNetworkListResult, *leapmuxv1.BrowserTargetInfo, error) {
	return &leapmuxv1.BrowserNetworkListResult{}, targetInfo(s, pageID), nil
}

func (s *fakeBrowserSession) NetworkGet(_ context.Context, pageID string, _ *leapmuxv1.BrowserNetworkGetQuery) (*leapmuxv1.BrowserNetworkGetResult, *leapmuxv1.BrowserTargetInfo, error) {
	return &leapmuxv1.BrowserNetworkGetResult{}, targetInfo(s, pageID), nil
}

func (s *fakeBrowserSession) Read(_ context.Context, pageID string, _ *leapmuxv1.BrowserReadQuery, _ browser.Actor) (*leapmuxv1.BrowserReadResult, *leapmuxv1.BrowserTargetInfo, error) {
	return &leapmuxv1.BrowserReadResult{}, targetInfo(s, pageID), nil
}

type pickerCall struct {
	active       bool
	activationID string
}

func (s *fakeBrowserSession) SetPicker(_ context.Context, active bool, activationID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pickerCalls = append(s.pickerCalls, pickerCall{active: active, activationID: activationID})
	return nil
}

func (s *fakeBrowserSession) Picks(string, *leapmuxv1.BrowserPicksQuery) (*leapmuxv1.BrowserPicksResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &leapmuxv1.BrowserPicksResult{Picks: append([]*leapmuxv1.BrowserPick(nil), s.picks...)}, nil
}

func (s *fakeBrowserSession) PickByID(pickID string) (*leapmuxv1.BrowserPick, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.picks {
		if p.GetPickId() == pickID {
			return p, nil
		}
	}
	return nil, &browser.NotFoundError{Message: fmt.Sprintf("this browser tab has no pick %q", pickID)}
}

func (s *fakeBrowserSession) SubscribePicks() (<-chan *leapmuxv1.BrowserPick, func()) {
	ch := make(chan *leapmuxv1.BrowserPick, 4)
	s.mu.Lock()
	s.pickSubscribers = append(s.pickSubscribers, ch)
	s.mu.Unlock()
	return ch, func() {}
}

// pick stands for a pick that the session made: it keeps it and sends it to
// every subscriber.
func (s *fakeBrowserSession) pick(p *leapmuxv1.BrowserPick) {
	s.mu.Lock()
	s.picks = append(s.picks, p)
	subscribers := append([]chan *leapmuxv1.BrowserPick(nil), s.pickSubscribers...)
	s.mu.Unlock()
	for _, ch := range subscribers {
		ch <- p
	}
}

func (s *fakeBrowserSession) Activity(*leapmuxv1.BrowserActivityQuery) (*leapmuxv1.BrowserActivityResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &leapmuxv1.BrowserActivityResult{Entries: append([]*leapmuxv1.BrowserActivityEntry(nil), s.activity...)}, nil
}

// LogRefusal records the refusal as the real session does: an agent's
// action, with the error as its result.
func (s *fakeBrowserSession) LogRefusal(actor browser.Actor, req *leapmuxv1.ActOnBrowserRequest, err error) {
	if actor.User {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activity = append(s.activity, &leapmuxv1.BrowserActivityEntry{Seq: uint64(len(s.activity) + 1), AgentId: actor.AgentTabID, Verb: fmt.Sprintf("%T", req.GetAction()), Result: err.Error()})
}

func (s *fakeBrowserSession) Recordings() *leapmuxv1.BrowserRecordingsResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &leapmuxv1.BrowserRecordingsResult{Recordings: slices.Clone(s.recordings)}
}

// readStills reads each still of a recording.
func readStills(recordingID string) *leapmuxv1.MediaRecordingRead {
	return &leapmuxv1.MediaRecordingRead{RecordingId: recordingID, Range: &leapmuxv1.MediaRecordingRead_Stills{Stills: &leapmuxv1.MediaRecordingStillRange{}}}
}

// stillAt selects one still of a recording.
func stillAt(recordingID string, index uint32) *leapmuxv1.MediaRecordingFrameQuery {
	return &leapmuxv1.MediaRecordingFrameQuery{RecordingId: recordingID, Frame: &leapmuxv1.MediaRecordingFrameQuery_StillIndex{StillIndex: index}}
}

// ReadRecording answers any id with the end of an empty recording; the
// lookup rules are the real session's, which its own tests check.
func (s *fakeBrowserSession) ReadRecording(_ context.Context, read *leapmuxv1.MediaRecordingRead) (*leapmuxv1.MediaRecordingPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recordingReads = append(s.recordingReads, read.GetRecordingId())
	return &leapmuxv1.MediaRecordingPage{StillsEnd: true}, nil
}

func (s *fakeBrowserSession) ReadRecordingFrame(_ context.Context, query *leapmuxv1.MediaRecordingFrameQuery) (*leapmuxv1.MediaRecordedStill, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recordingID, frameIndex := query.GetRecordingId(), query.GetStillIndex()
	frames, ok := s.recordingFrames[recordingID]
	if !ok {
		return nil, &browser.NotFoundError{Message: fmt.Sprintf("this browser tab has no recording %s", recordingID)}
	}
	if at, ok := query.GetFrame().(*leapmuxv1.MediaRecordingFrameQuery_OffsetMs); ok {
		for _, f := range frames {
			if f.GetOffsetMs() == at.OffsetMs {
				return f, nil
			}
		}
		return nil, &browser.NotFoundError{Message: fmt.Sprintf("recording %s has no frame at offset %d", recordingID, at.OffsetMs)}
	}
	if int(frameIndex) >= len(frames) {
		return nil, &browser.NotFoundError{Message: fmt.Sprintf("recording %s has no frame %d", recordingID, frameIndex)}
	}
	return frames[frameIndex], nil
}

// fakeRecordingStart is the start of each recording of a fakeBrowserSession.
const fakeRecordingStart = 1_765_110_000_000

func (s *fakeBrowserSession) ExtractRecordingClip(recordingID string, _, _ int64, _ int) (clip []byte, startUnixMs int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	clip, ok := s.recordingClips[recordingID]
	if !ok {
		return nil, 0, &browser.RefusedError{Message: "recording has no fMP4 video track"}
	}
	return append([]byte(nil), clip...), fakeRecordingStart, nil
}

func (s *fakeBrowserSession) UserIsRecording() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.userRecording
}

func (s *fakeBrowserSession) Downloads() *leapmuxv1.BrowserDownloadsResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &leapmuxv1.BrowserDownloadsResult{Downloads: append([]*leapmuxv1.BrowserDownload(nil), s.downloads...)}
}

// ReadDownload answers any id with the end of an empty file; the lookup
// rules are the real session's, which its own tests check.
func (s *fakeBrowserSession) ReadDownload(req *leapmuxv1.ReadBrowserDownloadRequest) (*leapmuxv1.ReadBrowserDownloadResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.downloadReads = append(s.downloadReads, req.GetDownloadId())
	return &leapmuxv1.ReadBrowserDownloadResponse{End: true}, nil
}

func (s *fakeBrowserSession) ReadDownloadAll(downloadID string, maxBytes int) ([]byte, *leapmuxv1.BrowserDownload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found *leapmuxv1.BrowserDownload
	for _, d := range s.downloads {
		if d.GetDownloadId() == downloadID {
			found = d
			break
		}
	}
	if found == nil {
		return nil, nil, &browser.NotFoundError{Message: fmt.Sprintf("this browser tab has no download %q", downloadID)}
	}
	if !found.GetComplete() {
		return nil, nil, &browser.RefusedError{Message: "the download is still in progress"}
	}
	body := s.downloadBodies[downloadID]
	if len(body) == 0 {
		return nil, nil, &browser.LimitError{Message: "the download is empty"}
	}
	if len(body) > maxBytes {
		return nil, nil, &browser.LimitError{Message: fmt.Sprintf("the download exceeds the %d-byte limit", maxBytes)}
	}
	return append([]byte(nil), body...), found, nil
}

// ProvideFiles applies the real session's validation order before calling
// resolve lazily, then records the merged batch.
func (s *fakeBrowserSession) ProvideFiles(ctx context.Context, req *leapmuxv1.ProvideBrowserFilesRequest, resolve browser.ProvidedFilesResolver) error {
	if req.GetChooserId() == "" {
		return &browser.ArgumentError{Message: "chooser_id is required"}
	}
	inlineFiles := req.GetFiles()
	artifactFiles := req.GetArtifactFiles()
	totalCount := len(inlineFiles) + len(artifactFiles)
	if totalCount > contracts.BrowserProvidedFilesMax {
		return &browser.ArgumentError{Message: fmt.Sprintf("at most %d files may be uploaded at once", contracts.BrowserProvidedFilesMax)}
	}
	var inlineBytes int64
	reserved := make(map[string]struct{}, totalCount)
	checkName := func(name string) error {
		if name == "" || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
			return &browser.ArgumentError{Message: fmt.Sprintf("invalid file name %q", name)}
		}
		lower := strings.ToLower(name)
		if _, dup := reserved[lower]; dup {
			return &browser.ArgumentError{Message: fmt.Sprintf("duplicate file name %q", name)}
		}
		reserved[lower] = struct{}{}
		return nil
	}
	for _, f := range inlineFiles {
		if err := checkName(f.GetFileName()); err != nil {
			return err
		}
		inlineBytes += int64(len(f.GetData()))
		if inlineBytes > int64(contracts.BrowserProvidedBytesMax) {
			return &browser.ArgumentError{Message: "provided files exceed the size limit"}
		}
	}
	for _, af := range artifactFiles {
		if override := af.GetFileName(); override != "" {
			if err := checkName(override); err != nil {
				return err
			}
		}
	}
	s.mu.Lock()
	controller := s.state.Controller
	chooser := s.state.FileChooser
	s.mu.Unlock()
	if controller != leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		return &browser.RefusedError{Message: "take control first"}
	}
	if len(artifactFiles) > 0 {
		if chooser == nil || chooser.GetChooserId() != req.GetChooserId() {
			return &browser.ArgumentError{Message: fmt.Sprintf("the file chooser %q is not open on the active page", req.GetChooserId())}
		}
		if !chooser.GetMultiple() && totalCount > 1 {
			return &browser.ArgumentError{Message: "the page's file input takes one file"}
		}
	}
	effective := req
	if resolve != nil {
		extra, err := resolve(ctx, inlineBytes, reserved)
		if err != nil {
			return err
		}
		merged := make([]*leapmuxv1.BrowserProvidedFile, 0, len(inlineFiles)+len(extra))
		merged = append(merged, inlineFiles...)
		merged = append(merged, extra...)
		var totalBytes int64
		for _, f := range merged {
			totalBytes += int64(len(f.GetData()))
			if totalBytes > int64(contracts.BrowserProvidedBytesMax) {
				return &browser.ArgumentError{Message: "provided files exceed the size limit"}
			}
		}
		effective = &leapmuxv1.ProvideBrowserFilesRequest{
			TabId:     req.GetTabId(),
			ChooserId: req.GetChooserId(),
			Files:     merged,
		}
	}
	s.mu.Lock()
	s.provided = append(s.provided, effective)
	s.mu.Unlock()
	return nil
}

// OpenCDPEndpoint follows the tab controller.
func (s *fakeBrowserSession) OpenCDPEndpoint(_ context.Context, actor browser.Actor) (*leapmuxv1.OpenBrowserCdpEndpointResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		return nil, &browser.RefusedError{Message: "the user controls this browser tab"}
	}
	s.cdpOpeners = append(s.cdpOpeners, actor)
	return &leapmuxv1.OpenBrowserCdpEndpointResponse{WsUrl: "ws://127.0.0.1:1/devtools/browser/fake-token", ExpiresUnixMs: 1}, nil
}

func (s *fakeBrowserSession) cdpOpenerList() []browser.Actor {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]browser.Actor(nil), s.cdpOpeners...)
}

func (s *fakeBrowserSession) CollectDiagnosticData(ctx context.Context, pageID string, actor browser.Actor, q *leapmuxv1.BrowserDiagnosticReportQuery) (*browser.DiagnosticData, error) {
	s.mu.Lock()
	s.diagnosticReports++
	fn := s.onDiagnosticData
	tabID := s.key.TabID
	url := s.url
	vp := proto.CloneOf(s.state.GetViewport())
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, pageID, actor, q)
	}
	if pageID == "" {
		pageID = "p1"
	}
	if vp == nil {
		vp = &leapmuxv1.BrowserViewport{Width: 1280, Height: 800, DeviceScaleFactor: 1}
	}
	return &browser.DiagnosticData{
		Target:   &leapmuxv1.BrowserTargetInfo{TabId: tabID, PageId: pageID, Url: url, Title: "App"},
		PageURL:  browser.SanitizeProvenanceURL(url),
		Viewport: vp,
	}, nil
}

func (s *fakeBrowserSession) CaptureViewportMatrixImages(ctx context.Context, pageID string, actor browser.Actor, q *leapmuxv1.BrowserViewportMatrixQuery) (*browser.ViewportMatrixData, error) {
	s.mu.Lock()
	s.viewportMatrices++
	fn := s.onViewportMatrix
	controller := s.state.GetController()
	tabID := s.key.TabID
	url := s.url
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, pageID, actor, q)
	}
	if !actor.User && controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		return nil, &browser.RefusedError{Message: "the user controls this browser tab"}
	}
	if actor.User && controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT {
		return nil, &browser.RefusedError{Message: "take control first"}
	}
	if pageID == "" {
		pageID = "p1"
	}
	sanitized := browser.SanitizeProvenanceURL(url)
	vp := &leapmuxv1.BrowserViewport{Width: 1280, Height: 800, DeviceScaleFactor: 1}
	if len(q.GetViewports()) > 0 {
		vp = q.GetViewports()[0]
	}
	return &browser.ViewportMatrixData{
		Target:  &leapmuxv1.BrowserTargetInfo{TabId: tabID, PageId: pageID, Url: url, Title: "App"},
		PageURL: sanitized,
		Shots: []browser.ViewportShot{{
			Viewport: vp,
			Shot:     &leapmuxv1.BrowserScreenshotResult{Image: fakeBrowserJPEG, MimeType: "image/jpeg", Width: vp.GetWidth(), Height: vp.GetHeight()},
			PageURL:  sanitized,
		}},
	}, nil
}

var fakeBrowserJPEG = func() []byte {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		panic(err)
	}
	return buf.Bytes()
}()

// setUserRecording stands for a recording that the user started, or its stop.
func (s *fakeBrowserSession) setUserRecording(recording bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userRecording = recording
}

// browserViewerUpdate is one call of ApplyUpdate.
type browserViewerUpdate struct {
	config   *leapmuxv1.MediaStreamConfig
	feedback *leapmuxv1.MediaFeedback
}

// fakeBrowserViewer records what a WatchBrowser stream asks of its viewer.
type fakeBrowserViewer struct {
	frames chan *leapmuxv1.BrowserMediaFrame

	mu      sync.Mutex
	view    browser.ViewSize
	acks    []uint64
	applied []browserViewerUpdate
	closed  bool
}

func (v *fakeBrowserViewer) Frames() <-chan *leapmuxv1.BrowserMediaFrame { return v.frames }

func (v *fakeBrowserViewer) Ack(seq uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.acks = append(v.acks, seq)
}

func (v *fakeBrowserViewer) ApplyUpdate(config *leapmuxv1.MediaStreamConfig, feedback *leapmuxv1.MediaFeedback) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.applied = append(v.applied, browserViewerUpdate{config, feedback})
	if seq := feedback.GetLastDecodedSeq(); seq != 0 {
		v.acks = append(v.acks, seq)
	}
}

// updates returns what the stream applied, in its order.
func (v *fakeBrowserViewer) updates() []browserViewerUpdate {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.applied)
}

func (v *fakeBrowserViewer) Resize(view browser.ViewSize) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.view = view
}

func (v *fakeBrowserViewer) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.closed = true
}

func (v *fakeBrowserViewer) snapshot() (browser.ViewSize, []uint64, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.view, append([]uint64(nil), v.acks...), v.closed
}

func (f *fakeBrowserManager) LifecycleSessions() ([]browserSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sessions := make([]browserSession, 0, len(f.sessions))
	for _, s := range f.sessions {
		sessions = append(sessions, s)
	}
	return sessions, f.sessionErr
}
