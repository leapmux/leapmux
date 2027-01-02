package computer

import (
	"cmp"
	"math"
	"slices"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// watcherMedia translates one native encoder sequence to a sequence that stays
// monotonic on a WatchComputer stream. After a tier or session change only
// acknowledgements for the newly delivered range can reach the new encoder.
type watcherMedia struct {
	generation      uint64
	firstNative     uint64
	firstDelivered  uint64
	lastDelivered   uint64
	lastNativeVideo uint64
	// sent holds the delivered pictures that wait for an acknowledgement, the oldest
	// first.
	sent []sentPicture
	// estimatedRTT is the smoothed time from the delivery of a picture to its
	// acknowledgement. It is 0 before the first acknowledgement. It describes the
	// connection of the viewer, so it stays when the encoder changes.
	estimatedRTT time.Duration
}

type sentPicture struct {
	seq uint64
	at  time.Time
}

// maxSentPictures limits the pictures whose delivery time a viewer keeps. The credit
// of a faster viewer keeps the shared encoder running, so a slow one can fall behind
// by more pictures than one window.
const maxSentPictures = 64

func (m *watcherMedia) reset() {
	m.firstNative = 0
	m.lastNativeVideo = 0
	m.sent = nil
}

func (m *watcherMedia) recordDelivery(seq uint64, now time.Time) {
	m.lastDelivered = seq
	if len(m.sent) == maxSentPictures {
		m.sent = slices.Delete(m.sent, 0, 1)
	}
	m.sent = append(m.sent, sentPicture{seq, now})
}

// measureRoundTrip reads the time on the clock of the Worker, because the viewer has no
// time of the delivery. It smooths with the factor 1/8, as TCP does and as the viewer of
// a Browser tab does, so one slow acknowledgement changes the window of the encoder
// little.
func (m *watcherMedia) measureRoundTrip(acknowledged uint64, now time.Time) {
	i := slices.IndexFunc(m.sent, func(picture sentPicture) bool { return picture.seq >= acknowledged })
	if i < 0 {
		return
	}
	if m.sent[i].seq == acknowledged {
		roundTrip := now.Sub(m.sent[i].at)
		if m.estimatedRTT == 0 {
			m.estimatedRTT = roundTrip
		} else {
			m.estimatedRTT += (roundTrip - m.estimatedRTT) / 8
		}
		i++
	}
	m.sent = slices.Delete(m.sent, 0, i)
}

// feedback translates a report of the viewer for the encoder. An acknowledgement for a
// range that the viewer left acknowledges nothing, and the rest of its report stays:
// a lost request for a keyframe would stop the picture. The result is nil when nothing
// remains.
func (m *watcherMedia) feedback(generation uint64, fb *leapmuxv1.MediaFeedback, now time.Time) *leapmuxv1.MediaFeedback {
	if fb == nil {
		return nil
	}
	translated := proto.CloneOf(fb)
	translated.EstimatedRttMs = 0
	if delivered := fb.GetLastDecodedSeq(); delivered != 0 {
		if generation != m.generation || m.firstNative == 0 || delivered < m.firstDelivered || delivered > m.lastDelivered {
			translated.LastDecodedSeq = 0
			if proto.Size(translated) == 0 {
				return nil
			}
		} else {
			m.measureRoundTrip(delivered, now)
			translated.LastDecodedSeq = m.firstNative + (delivered - m.firstDelivered)
		}
	}
	if m.estimatedRTT > 0 {
		// 0 means that nobody measured it.
		translated.EstimatedRttMs = uint32(max(1, m.estimatedRTT.Milliseconds()))
	}
	return translated
}

func (w *Watcher) mediaForViewer(generation uint64, packet *leapmuxv1.MediaPacket, now time.Time) *leapmuxv1.MediaPacket {
	m := &w.media
	if generation != m.generation {
		m.reset()
		m.generation = generation
	}

	if video := packet.GetVideo(); video != nil {
		if supported := w.streamConfig.GetSupportedCodecs(); len(supported) > 0 && !slices.Contains(supported, video.GetCodec()) {
			return nil
		}
		if m.firstNative == 0 {
			if !video.GetKeyframe() || video.GetSeq() == 0 {
				return nil
			}
			m.firstNative = video.GetSeq()
			m.firstDelivered = max(video.GetSeq(), m.lastDelivered+1)
		}
		delivered := m.translate(video.GetSeq())
		if delivered == 0 {
			return nil
		}
		m.lastNativeVideo = video.GetSeq()
		m.recordDelivery(delivered, now)
		if delivered != video.GetSeq() {
			video = copySharingBytes(video)
			video.Seq = delivered
			packet = &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Video{Video: video}}
		}
	}
	if patch := packet.GetStillPatch(); patch != nil {
		if m.lastNativeVideo == 0 || patch.GetBaseVideoSeq() != m.lastNativeVideo {
			return nil
		}
		delivered := m.translate(patch.GetSeq())
		if delivered == 0 {
			return nil
		}
		m.recordDelivery(delivered, now)
		base := m.firstDelivered + (patch.GetBaseVideoSeq() - m.firstNative)
		if delivered != patch.GetSeq() {
			patch = copySharingBytes(patch)
			patch.Seq, patch.BaseVideoSeq = delivered, base
			packet = &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_StillPatch{StillPatch: patch}}
		}
	}
	return packet
}

// copySharingBytes copies each field of a message, and shares the content of its byte
// fields with the original. The viewers of one encoder already share a packet, so nobody
// changes these bytes.
func copySharingBytes[T proto.Message](original T) T {
	copied := original.ProtoReflect().New()
	original.ProtoReflect().Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		copied.Set(field, value)
		return true
	})
	return copied.Interface().(T)
}

func (m *watcherMedia) translate(nativeSeq uint64) uint64 {
	if nativeSeq < m.firstNative {
		return 0
	}
	delivered := m.firstDelivered + (nativeSeq - m.firstNative)
	if delivered <= m.lastDelivered {
		return 0
	}
	return delivered
}

// largestPane is the configuration of the widest pane, and of the newest one for equal
// widths. It gets the height of the tallest pane, because a wide pane can be low. So the
// shared picture has enough pixels for each pane. watchers is not empty.
func largestPane(watchers []*Watcher) *leapmuxv1.MediaStreamConfig {
	widest := slices.MaxFunc(watchers, func(a, b *Watcher) int {
		return cmp.Or(cmp.Compare(a.devicePixels(a.streamConfig.GetMaxWidth()), b.devicePixels(b.streamConfig.GetMaxWidth())), cmp.Compare(a.id, b.id))
	})
	config := widest.streamConfig
	height := widest.devicePixels(config.GetMaxHeight())
	tallest := height
	for _, w := range watchers {
		tallest = max(tallest, w.devicePixels(w.streamConfig.GetMaxHeight()))
	}
	if tallest > height {
		config = proto.CloneOf(config)
		config.MaxHeight = int32(min(math.Ceil(tallest/widest.pixelRatio()), math.MaxInt32))
	}
	return config
}

func (w *Watcher) devicePixels(size int32) float64 { return float64(size) * w.pixelRatio() }

// pixelRatio is 1 for a value that no display has, as in the companion.
func (w *Watcher) pixelRatio() float64 {
	if ratio := w.streamConfig.GetDevicePixelRatio(); ratio > 0 && !math.IsInf(ratio, 1) {
		return ratio
	}
	return 1
}

// noteSlowViewerLocked remembers that the queue of w is full. The fastest viewer of an
// encoder keeps it running, so a slow one falls behind again after each new connection. Its
// pane keeps its viewer ID when it connects again, and then gets the small stream.
func (m *Manager) noteSlowViewerLocked(w *Watcher) {
	s := m.sessions[w.tabID]
	if s == nil || w.viewerID == "" || w.streamConfig == nil {
		return
	}
	if s.slowViewers == nil {
		s.slowViewers = map[string]struct{}{}
	}
	s.slowViewers[w.viewerID] = struct{}{}
}

func (s *computerSession) usesLowTierLocked(w *Watcher) bool {
	_, slow := s.slowViewers[w.viewerID]
	return slow || lowStreamTier(w.streamConfig)
}

// assignWatcherTiersLocked resets the delivery range of each watcher that
// changes encoder, including when all low-quality watchers move together.
func (s *computerSession) assignWatcherTiersLocked(dual bool) (requestPrimary, requestLow bool) {
	for _, w := range s.watchers {
		if w.disconnected || w.streamConfig == nil || s.hiddenFromLocked(w) {
			continue
		}
		low := dual && s.usesLowTierLocked(w)
		if low == w.lowTier {
			continue
		}
		w.lowTier = low
		w.media.reset()
		requestPrimary = requestPrimary || !low
		requestLow = requestLow || low
	}
	return
}
