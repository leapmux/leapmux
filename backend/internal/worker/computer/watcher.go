package computer

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
)

// Watcher represents one active WatchComputer server-streaming subscription.
type Watcher struct {
	id              uint64
	tabID           string
	viewerID        string
	isDirectAccount bool
	streamConfig    *leapmuxv1.MediaStreamConfig
	lowTier         bool
	media           watcherMedia
	waiting         waitingPointers
	// shapes holds the pointer shapes whose image this viewer has.
	shapes       map[string]bool
	streamCtx    context.Context
	cancelStream context.CancelFunc
	disconnected bool
	events       chan *leapmuxv1.ComputerEvent
	manager      *Manager
	closeOnce    sync.Once
}

// Events yields state, media, keycap, and clear_frame events for this watcher.
func (w *Watcher) Events() <-chan *leapmuxv1.ComputerEvent { return w.events }

// Context is canceled when the subscription is disconnected.
func (w *Watcher) Context() context.Context { return w.streamCtx }

// Close unsubscribes this watcher. When its viewer controls the session, the
// companion releases the inputs that the viewer holds, because no later event of
// this stream releases them. When this stream was the one in Private Entry, Private
// Entry ends also.
func (w *Watcher) Close() {
	w.closeOnce.Do(func() {
		w.manager.removeWatcher(w)
	})
}

// ApplyFeedback forwards the media feedback of a client, a new configuration, or its
// selection of a display to the companion. It also renews the VIEWER or Private Entry
// lease when this watcher holds control.
func (w *Watcher) ApplyFeedback(ctx context.Context, displayID string, cfg *leapmuxv1.MediaStreamConfig, fb *leapmuxv1.MediaFeedback) *DomainError {
	if ctx.Err() != nil {
		return nil
	}
	return w.manager.handleWatcherUpdate(w, streamUpdate{displayID: displayID, config: cfg, feedback: fb})
}

// Watch subscribes to a Computer session's live state, media, keycaps, and clear_frame
// events.
func (m *Manager) Watch(ctx context.Context, req *leapmuxv1.WatchComputerRequest, isDirectAccount bool) (*Watcher, error) {
	if req == nil || !tabcreation.ValidTabID(req.GetTabId()) {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "invalid tab_id")
	}
	m.mu.Lock()
	// While PrivateEntry is active, this refuses ANY concurrent WatchComputer open — even with the same viewer_id!
	s, err := m.admitLocked(admission{
		tabID: req.GetTabId(), policy: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE,
		generation: req.GetExpectedSessionGeneration(), allowPaused: true,
	})
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}

	m.nextWatcherID++
	streamCtx, cancelStream := context.WithCancel(ctx)
	w := &Watcher{
		id:              m.nextWatcherID,
		tabID:           s.tabID,
		viewerID:        strings.TrimSpace(req.GetViewerId()),
		isDirectAccount: isDirectAccount,
		streamCtx:       streamCtx,
		cancelStream:    cancelStream,
		events:          make(chan *leapmuxv1.ComputerEvent, watcherQueueSize),
		manager:         m,
	}
	s.watchers[w.id] = w

	// Reconnecting WatchComputer during AWAITING_HANDBACK with expected_session_generation == 0
	// emits ComputerClearFrameEvent(current_gen) + ComputerState(AWAITING_HANDBACK, current_gen)
	// with zero media frames so clients resync cleanly after a disconnect-before-lock race.
	if s.status == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK {
		w.tryEnqueue(&leapmuxv1.ComputerEvent{
			Event: &leapmuxv1.ComputerEvent_ClearFrame{
				ClearFrame: &leapmuxv1.ComputerClearFrameEvent{
					SessionGeneration: s.generation,
					Reason:            s.blockedReason,
					Message:           m.blockedMessageLocked(s),
				},
			},
		})
	}
	m.sendStateLocked(s, w)
	m.mu.Unlock()

	if hasViewport(req.GetConfig()) {
		if err := m.handleWatcherUpdate(w, streamUpdate{displayID: req.GetDisplayId(), config: req.GetConfig()}); err != nil {
			w.Close()
			return nil, err
		}
	}
	return w, nil
}

func (w *Watcher) disconnectLocked() {
	if w.disconnected {
		return
	}
	w.discardPendingEvents()
	w.disconnected = true
	w.cancelStream()
	close(w.events)
}

func (m *Manager) removeWatcher(w *Watcher) {
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	m.mu.Lock()
	w.disconnectLocked()
	s := m.sessions[w.tabID]
	if s == nil || s.watchers[w.id] != w {
		m.mu.Unlock()
		return
	}
	delete(s.watchers, w.id)
	gen := s.generation
	privateOwnerDisconnected := s.privateEntry && s.privateEntryStreamID == w.id
	controllerDisconnected := !s.privateEntry && w.viewerID != "" && w.viewerID == s.controllingViewerID
	nativeGen := s.nativeGeneration
	removedLowTier := w.lowTier
	comp := m.companion
	updateConfig := w.streamConfig != nil && s.status == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE
	config, _ := s.watchConfigLocked()
	requestPrimary, requestLow := s.assignWatcherTiersLocked(config.low != nil)
	m.mu.Unlock()

	if privateOwnerDisconnected {
		if err := m.endPrivateEntry(m.ctx, w.tabID, gen, "viewer disconnected"); err != nil {
			slog.Warn("computer: end Private Entry after viewer disconnected", "tab_id", w.tabID, "error", err)
		}
		return
	}
	if controllerDisconnected && comp != nil && nativeGen != 0 {
		// The viewer keeps control until its lease ends, so it can reconnect. releaseInputs
		// writes a failure to the log. The other viewers still need the new configuration when
		// an input stays pressed.
		if err := m.releaseInputs(comp, w.tabID, nativeGen); err != nil && !errors.Is(err, errInputsHeld) {
			return // The session paused.
		}
	}
	if comp != nil && updateConfig {
		comp.updateStreamConfig(w.tabID, gen, config)
		for _, low := range []bool{false, true} {
			if hasViewport(config.tier(low)) && (low == removedLowTier || (low && requestLow) || (!low && requestPrimary)) {
				comp.sendMediaFeedback(w.tabID, gen, low, &leapmuxv1.MediaFeedback{RequestKeyframe: true})
			}
		}
	}
}

// hiddenFromLocked reports whether another viewer is in Private Entry.
func (s *computerSession) hiddenFromLocked(w *Watcher) bool {
	return s.privateEntry && w.id != s.privateEntryStreamID
}

func hasViewport(cfg *leapmuxv1.MediaStreamConfig) bool {
	return cfg.GetMaxWidth() > 0 && cfg.GetMaxHeight() > 0
}

type watcherStreamConfig struct {
	primary *leapmuxv1.MediaStreamConfig
	low     *leapmuxv1.MediaStreamConfig
}

func (config watcherStreamConfig) tier(low bool) *leapmuxv1.MediaStreamConfig {
	if low {
		return config.low
	}
	return config.primary
}

func lowStreamTier(cfg *leapmuxv1.MediaStreamConfig) bool {
	return (cfg.GetMaxWidth() > 0 && cfg.GetMaxWidth() <= 960) || (cfg.GetMaxFps() > 0 && cfg.GetMaxFps() <= 15)
}

// watchConfigLocked returns the configuration of each encoder for the viewers that
// see the desktop now. The result is false when two viewers of one encoder decode no
// common codec.
func (s *computerSession) watchConfigLocked() (watcherStreamConfig, bool) {
	return s.sharedConfigLocked(func(w *Watcher) bool { return !s.hiddenFromLocked(w) })
}

// codecsAgreeLocked also counts the viewers that Private Entry hides now, because they
// see the desktop again at its end.
func (s *computerSession) codecsAgreeLocked() bool {
	_, compatible := s.sharedConfigLocked(func(*Watcher) bool { return true })
	return compatible
}

func (s *computerSession) sharedConfigLocked(includes func(*Watcher) bool) (watcherStreamConfig, bool) {
	var high, low []*Watcher
	var audio, separateCursor bool
	for _, w := range s.watchers {
		if w.disconnected || w.streamConfig == nil || !includes(w) {
			continue
		}
		audio = audio || w.streamConfig.GetEnableAudio()
		separateCursor = separateCursor || w.streamConfig.GetSeparateCursor()
		if s.usesLowTierLocked(w) {
			low = append(low, w)
		} else {
			high = append(high, w)
		}
	}
	// The primary field carries whichever tier exists when there is only one.
	if len(high) == 0 {
		high, low = low, nil
	}

	primaryConfig, primaryCompatible := sharedTierConfig(high)
	lowConfig, lowCompatible := sharedTierConfig(low)
	if primaryConfig == nil {
		primaryConfig = &leapmuxv1.MediaStreamConfig{}
	}
	// The primary configuration controls the shared audio and cursor streams.
	audio = audio && !s.privateEntry
	if primaryConfig.GetEnableAudio() != audio || primaryConfig.GetSeparateCursor() != separateCursor {
		primaryConfig = proto.CloneOf(primaryConfig)
		primaryConfig.EnableAudio = audio
		primaryConfig.SeparateCursor = separateCursor
	}
	return watcherStreamConfig{primary: primaryConfig, low: lowConfig}, primaryCompatible && lowCompatible
}

// sharedTierConfig takes the largest pane, and selects the codecs that every viewer in
// this tier can decode. An omitted codec list leaves the choice open.
func sharedTierConfig(watchers []*Watcher) (*leapmuxv1.MediaStreamConfig, bool) {
	if len(watchers) == 0 {
		return nil, true
	}
	var codecPreference *Watcher
	for _, w := range watchers {
		if len(w.streamConfig.GetSupportedCodecs()) > 0 && (codecPreference == nil || w.id > codecPreference.id) {
			codecPreference = w
		}
	}
	config := largestPane(watchers)
	if codecPreference == nil {
		return config, true
	}
	common := slices.Clone(codecPreference.streamConfig.GetSupportedCodecs())
	for _, w := range watchers {
		supported := w.streamConfig.GetSupportedCodecs()
		if len(supported) > 0 {
			common = slices.DeleteFunc(common, func(codec leapmuxv1.MediaCodec) bool {
				return !slices.Contains(supported, codec)
			})
		}
	}
	if len(common) == 0 {
		return nil, false
	}
	if !slices.Equal(common, config.GetSupportedCodecs()) {
		config = proto.CloneOf(config)
		config.SupportedCodecs = common
	}
	return config, true
}

func (m *Manager) blockedMessageLocked(s *computerSession) string {
	if m.companion == nil && s.blockedReason == leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED {
		if problem := m.companionProblemLocked(); problem != "" {
			return problem
		}
	}
	return s.blockedMessage
}

func (m *Manager) stateSnapshotLocked(s *computerSession, viewerID string, isBoundPrivateStream bool) *leapmuxv1.ComputerState {
	leaseHolder := s.leaseHolderID
	// Omit controlling_viewer_id (lease_holder_id) from non-controlling watchers when VIEWER / PrivateEntry is active.
	if s.controller == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER {
		if s.privateEntry && !isBoundPrivateStream {
			leaseHolder = ""
		} else if viewerID == "" || viewerID != s.controllingViewerID {
			leaseHolder = ""
		}
	}
	var recID string
	if s.recordingRuns {
		recID = s.recording.ID()
	}
	var handoffText string
	if s.handoff != nil {
		handoffText = s.handoff.Message
	}
	displays := make([]*leapmuxv1.ComputerDisplay, 0, len(s.displays))
	for _, d := range s.displays {
		displays = append(displays, proto.CloneOf(d))
	}
	return &leapmuxv1.ComputerState{
		TabId:              s.tabID,
		Mode:               s.mode,
		Status:             s.status,
		Controller:         s.controller,
		SessionGeneration:  s.generation,
		BlockedReason:      s.blockedReason,
		BlockedMessage:     m.blockedMessageLocked(s),
		PrivateEntry:       s.privateEntry,
		Recording:          s.recordingRuns,
		RecordingStatus:    s.recordingStatus,
		ActiveRecordingId:  recID,
		ActiveDisplayId:    s.activeDisplayID,
		Displays:           displays,
		LeaseHolderId:      leaseHolder,
		BoundAgentId:       s.boundAgentID,
		PickerActivationId: s.pickerActivationID,
		HandoffMessage:     handoffText,
		EffectivePolicy:    m.policy.effective(),
		LocalOptInCeiling:  m.policy.localCeiling,
		AuditSeq:           m.auditSeq,
		Interruption:       s.presentInterruptionLocked(),
	}
}

func (m *Manager) broadcastStateLocked(s *computerSession) {
	for _, w := range s.watchers {
		m.sendStateLocked(s, w)
	}
}

func (m *Manager) sendStateLocked(s *computerSession, w *Watcher) {
	w.tryEnqueue(&leapmuxv1.ComputerEvent{Event: &leapmuxv1.ComputerEvent_State{
		State: m.stateSnapshotLocked(s, w.viewerID, s.privateEntry && s.privateEntryStreamID == w.id),
	}})
}

func (m *Manager) broadcastClearFrameLocked(s *computerSession, reason leapmuxv1.ComputerBlockedReason, message string) {
	ev := &leapmuxv1.ComputerEvent{
		Event: &leapmuxv1.ComputerEvent_ClearFrame{
			ClearFrame: &leapmuxv1.ComputerClearFrameEvent{
				SessionGeneration: s.generation,
				Reason:            reason,
				Message:           message,
			},
		},
	}
	s.pointer = hostPointer{}
	for _, w := range s.watchers {
		w.discardPendingEvents()
		w.tryEnqueue(ev)
	}
}

func (m *Manager) emitKeycap(tabID string, gen uint64, label string, redacted bool) {
	m.mu.Lock()
	if s := m.sessions[tabID]; s != nil && s.generation == gen && s.status == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE {
		effectiveLabel := label
		effectiveRedacted := redacted
		if s.privateEntry {
			effectiveLabel = ""
			effectiveRedacted = true
		}
		ev := &leapmuxv1.ComputerEvent{
			Event: &leapmuxv1.ComputerEvent_Keycap{
				Keycap: &leapmuxv1.ComputerKeycapEvent{
					SessionGeneration: gen,
					Label:             effectiveLabel,
					Redacted:          effectiveRedacted,
					OccurredUnixMs:    m.clock.Now().UnixMilli(),
				},
			},
		}
		for _, w := range s.watchers {
			if s.privateEntry && w.id != s.privateEntryStreamID {
				continue
			}
			w.tryEnqueue(ev)
		}
	}
	m.mu.Unlock()
}
