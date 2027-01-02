package computer

import (
	"context"
	"log/slog"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// streamUpdate is what a viewer changes in its open stream. A viewer sends each part
// once, when it changes, so an update must not get lost.
type streamUpdate struct {
	// displayID is empty when the viewer selects no display.
	displayID string
	// config is nil when the viewer keeps its configuration.
	config   *leapmuxv1.MediaStreamConfig
	feedback *leapmuxv1.MediaFeedback
}

// handleWatcherUpdate applies an update of a viewer. Only a change of the
// configuration or of the display needs policyMu, because the start or the stop of any
// session can hold it for seconds, and the frames of this viewer stop without its
// acknowledgements.
func (m *Manager) handleWatcherUpdate(w *Watcher, update streamUpdate) *DomainError {
	m.mu.Lock()
	s := m.watchedSessionLocked(w)
	if s == nil {
		m.mu.Unlock()
		return nil
	}
	if s.changesStreamLocked(w, update) {
		m.mu.Unlock()
		refusal := m.changeWatchedStream(w, update)
		m.reportBegunUse()
		return refusal
	}
	m.renewLeaseOfViewerLocked(s, w)
	comp, generation, lowTier := m.companion, s.generation, w.lowTier
	var feedback *leapmuxv1.MediaFeedback
	if s.status == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE && !s.hiddenFromLocked(w) && w.streamConfig != nil {
		feedback = w.media.feedback(generation, update.feedback, m.clock.Now())
	}
	m.mu.Unlock()
	if comp != nil && feedback != nil {
		comp.sendMediaFeedback(w.tabID, generation, lowTier, feedback)
	}
	return nil
}

func (m *Manager) watchedSessionLocked(w *Watcher) *computerSession {
	s := m.sessions[w.tabID]
	if s == nil || s.watchers[w.id] != w || w.disconnected {
		return nil
	}
	return s
}

func (s *computerSession) changesStreamLocked(w *Watcher, update streamUpdate) bool {
	return w.changesConfigLocked(update.config) || (update.displayID != "" && update.displayID != s.activeDisplayID)
}

// changesConfigLocked compares sized configurations. A hidden view sends a
// configuration without a size, and the companion then sends it no frames.
func (w *Watcher) changesConfigLocked(config *leapmuxv1.MediaStreamConfig) bool {
	return config != nil && !proto.Equal(sizedConfig(config), w.streamConfig)
}

func sizedConfig(config *leapmuxv1.MediaStreamConfig) *leapmuxv1.MediaStreamConfig {
	if hasViewport(config) {
		return config
	}
	return nil
}

func (m *Manager) renewLeaseOfViewerLocked(s *computerSession, w *Watcher) {
	if s.controller == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER &&
		w.viewerID != "" && s.controllingViewerID == w.viewerID {
		s.leaseExpiresAt = m.clock.Now().Add(m.viewerLeaseTTLLocked(s))
	}
}

// changeWatchedStream changes the shared encoders for one viewer. policyMu keeps the
// configurations of two viewers, and a configuration and a start, in their order.
func (m *Manager) changeWatchedStream(w *Watcher, update streamUpdate) *DomainError {
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	m.mu.Lock()
	s := m.watchedSessionLocked(w)
	if s == nil {
		m.mu.Unlock()
		return nil
	}
	m.renewLeaseOfViewerLocked(s, w)
	previous := w.streamConfig
	configChanged := w.changesConfigLocked(update.config)
	oldConfig, _ := s.watchConfigLocked()
	newConfig := oldConfig
	var requestPrimary, requestLow bool
	if configChanged {
		w.streamConfig = proto.CloneOf(sizedConfig(update.config))
		if !s.codecsAgreeLocked() {
			w.streamConfig = previous
			m.mu.Unlock()
			return newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE, "Computer viewers in this quality tier do not share a common video codec")
		}
		newConfig, _ = s.watchConfigLocked()
		if w.streamConfig == nil {
			w.media.reset()
			// The hidden view gets a new chance with the large stream when it shows again.
			delete(s.slowViewers, w.viewerID)
		}
		requestPrimary, requestLow = s.assignWatcherTiersLocked(newConfig.low != nil)
	}
	if s.hiddenFromLocked(w) {
		// The end of Private Entry gives the configuration of every viewer to the companion.
		m.mu.Unlock()
		return nil
	}

	sized := w.streamConfig != nil
	comp, generation, lowTier := m.companion, s.generation, w.lowTier
	active := comp != nil && s.status == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE
	displayID := update.displayID
	switch {
	case displayID == "" || displayID == s.activeDisplayID:
		displayID = ""
	case !sized || !s.selectsDisplayLocked(w):
		// The viewer cannot change the display now, and it waits for a state that tells
		// which one it sees.
		displayID = ""
		m.sendStateLocked(s, w)
	case !active:
		// The next start of the session selects this display.
		s.activeDisplayID = displayID
		m.broadcastStateLocked(s)
	}
	qualityTierChanged := previous != nil && sized && lowStreamTier(previous) != lowStreamTier(w.streamConfig)
	feedback := w.media.feedback(generation, update.feedback, m.clock.Now())
	if active && w.streamConfig.GetSeparateCursor() && !previous.GetSeparateCursor() && s.pointer.generation == generation && s.pointer.last != nil {
		w.sendPointer(&s.pointer, s.pointer.last)
	}
	m.mu.Unlock()

	if !active {
		return nil
	}
	switch {
	case displayID != "":
		changed, running := m.changeDisplay(comp, w.tabID, generation, displayID, newConfig)
		if !running {
			return nil
		}
		if !changed && configChanged {
			// The companion refused the display and the configuration together.
			comp.updateStreamConfig(w.tabID, generation, newConfig)
		}
	case configChanged:
		comp.updateStreamConfig(w.tabID, generation, newConfig)
	}
	for _, low := range []bool{false, true} {
		isViewerTier := sized && low == lowTier
		newTierConfig := newConfig.tier(low)
		codecsChanged := hasViewport(newTierConfig) &&
			!slices.Equal(oldConfig.tier(low).GetSupportedCodecs(), newTierConfig.GetSupportedCodecs())
		requestKeyframe := codecsChanged || (isViewerTier && (previous == nil || qualityTierChanged)) ||
			(low && requestLow) || (!low && requestPrimary)
		var tierFeedback *leapmuxv1.MediaFeedback
		if isViewerTier {
			tierFeedback = feedback
		}
		if requestKeyframe {
			// A new decoder cannot use the shared encoder's existing delta frames.
			if tierFeedback == nil {
				tierFeedback = &leapmuxv1.MediaFeedback{}
			} else {
				tierFeedback = proto.CloneOf(tierFeedback)
			}
			tierFeedback.RequestKeyframe = true
		}
		if tierFeedback != nil {
			comp.sendMediaFeedback(w.tabID, generation, low, tierFeedback)
		}
	}
	return nil
}

// selectsDisplayLocked reports whether w can change the display that each viewer and the
// recording show. While a viewer has control, only this one can, because its picture would
// change under its pointer. This includes Private Entry, where changeWatchedStream ignores
// the display of each other view before it asks here. An agent never selects the display.
func (s *computerSession) selectsDisplayLocked(w *Watcher) bool {
	return w.isDirectAccount &&
		(s.controller != leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER || w.viewerID == s.controllingViewerID)
}

// changeDisplay shows another display in a running session. The state names the new
// display only after the companion shows it, so a pick and a screenshot never use a
// display that nobody sees. It runs with policyMu held and without m.mu. running is
// false when the session paused meanwhile, or when the companion is gone.
func (m *Manager) changeDisplay(comp *companionConn, tabID string, generation uint64, displayID string, config watcherStreamConfig) (changed, running bool) {
	ctx, cancel := context.WithTimeout(context.Background(), m.nativeCallTimeout)
	err := comp.selectDisplay(ctx, tabID, generation, displayID, config)
	cancel()
	if err != nil {
		slog.Warn("computer: the companion did not change the display", "tab_id", tabID, "display_id", displayID, "error", err)
		if !companionRefused(err) {
			// The companion can show one display while the state names the other one.
			m.detachCompanion(comp)
			return false, false
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[tabID]
	if s == nil || s.generation != generation || m.companion != comp {
		return false, false
	}
	if err == nil {
		s.activeDisplayID = displayID
		m.reportDisplayLocked(s)
	}
	// A refusal also needs the state, because the viewer waits for the answer.
	m.broadcastStateLocked(s)
	return err == nil, true
}
