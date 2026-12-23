package sendq

import (
	"cmp"
	"errors"
	"slices"
)

// Lanes let one overflowing channel close alone.
//
// A Writer usually carries many channels: every channel of one browser tab, or
// every channel of every client on one Worker. A writer without lanes gives up
// on the whole writer when its queue goes over the byte budget, so one channel
// that floods the queue closes every channel beside it. Config.Lane gives the
// channel of each frame, and the writer then sheds the LANE that holds the most
// queued bytes instead of giving up: it removes that lane's queued data frames,
// refunds them, and reports the shed through Config.OnLaneShed, so the owner
// closes that one channel end to end. The other lanes keep their frames in
// order.
//
// The empty lane is the connection lane. It carries what belongs to no channel
// (a handshake, a heartbeat, a frame with no channel id), so it is never shed:
// when it holds the most, no channel is to blame, and the writer gives up as a
// writer without lanes does.
//
// Only a byte-budget verdict sheds. A stall, a write timeout, and a write error
// mean that the link itself is dead, and every lane shares the link, so they
// still give up on the whole writer.

// ErrLaneShed is returned for a frame of a lane that the writer has shed: by
// Enqueue when the frame's own lane is the one it shed, and by Enqueue and
// EnqueueWait for any later frame of that lane until the owner calls
// ForgetLane. TryEnqueue reports the same refusal as false.
var ErrLaneShed = errors.New("sendq: lane shed")

// connectionLane is the lane of a frame that belongs to no channel, and of
// every frame of a writer without Config.Lane. It is never shed.
const connectionLane = ""

// laneLedger is a writer's account of its lanes. The writer's mutex guards it.
type laneLedger struct {
	// bytes is the sheddable (data-frame) charge that each lane holds in the
	// queue. Control frames are excluded because no shed removes them, so
	// victim and rankedChannels never pick a control-only lane. A lane leaves
	// the map when it holds nothing, so the map does not grow with every
	// channel the writer ever carried.
	bytes map[string]int64
	// shed holds the lanes that the writer shed and that its owner has not
	// forgotten yet. A frame of a shed lane is refused on every data path.
	shed map[string]struct{}
}

func (l *laneLedger) add(lane string, size int64) {
	if size == 0 {
		return
	}
	if l.bytes == nil {
		l.bytes = make(map[string]int64)
	}
	l.bytes[lane] += size
}

func (l *laneLedger) remove(lane string, size int64) {
	if size == 0 {
		return
	}
	left := l.bytes[lane] - size
	if left <= 0 {
		delete(l.bytes, lane)
		return
	}
	l.bytes[lane] = left
}

// reset forgets every lane, for a writer that discarded its whole queue on the
// way out.
func (l *laneLedger) reset() {
	l.bytes = nil
	l.shed = nil
}

func (l *laneLedger) isShed(lane string) bool {
	_, shed := l.shed[lane]
	return shed
}

func (l *laneLedger) markShed(lane string) {
	if l.shed == nil {
		l.shed = make(map[string]struct{})
	}
	l.shed[lane] = struct{}{}
}

func (l *laneLedger) forget(lane string) {
	delete(l.shed, lane)
}

// victim picks the lane to shed when a frame of the asker's lane, charged size
// bytes, does not fit: the lane that holds the most, counting the frame toward
// the asker's lane. Picking the lane of whichever frame did not fit instead
// would close a small RPC reply behind another channel's terminal flood.
//
// The asker's lane wins a tie, because the frame that did not fit is its own.
// Between two other lanes, a channel wins a tie against the connection lane,
// because shedding a channel ends less than giving up on the writer; two
// channels tie-break by name, so the choice does not depend on map order. A
// lane already shed is not a candidate: its data frames are gone, and what it
// still holds is control frames that no shed removes.
func (l *laneLedger) victim(asker string, size int64) string {
	victim, most := asker, l.bytes[asker]+size
	for lane, held := range l.bytes {
		if lane == asker || l.isShed(lane) {
			continue
		}
		if held > most || (held == most && victim != asker && preferredOnTie(lane, victim)) {
			victim, most = lane, held
		}
	}
	return victim
}

type laneCharge struct {
	lane  string
	bytes int64
}

// rankedChannels returns all unshed channel lanes (never the connection lane)
// sorted largest first, breaking ties by smaller lane name, for an eviction
// that sheds down to the pool floor in one pass.
func (l *laneLedger) rankedChannels() []laneCharge {
	var channels []laneCharge
	for lane, held := range l.bytes {
		if lane == connectionLane || l.isShed(lane) {
			continue
		}
		channels = append(channels, laneCharge{lane: lane, bytes: held})
	}
	slices.SortFunc(channels, func(a, b laneCharge) int {
		if a.bytes != b.bytes {
			return cmp.Compare(b.bytes, a.bytes)
		}
		return cmp.Compare(a.lane, b.lane)
	})
	return channels
}

// preferredOnTie reports whether lane beats current when both hold the same
// bytes and neither is the asker's: a channel beats the connection lane, and
// between two channels the smaller name wins.
func preferredOnTie(lane, current string) bool {
	if current == connectionLane {
		return true
	}
	if lane == connectionLane {
		return false
	}
	return lane < current
}

// laneShedReport is what one shed removed, for Config.OnLaneShed.
type laneShedReport struct {
	lane   string
	reason GiveUpReason
	frames int
	bytes  int64
}

// laneVerdict is how Enqueue answers a byte-budget verdict.
type laneVerdict int

const (
	// laneVerdictGiveUp: the connection lane holds the most, or the writer
	// has no lanes, or it closed meanwhile. Give up as a writer without lanes
	// does.
	laneVerdictGiveUp laneVerdict = iota
	// laneVerdictAdmitted: enough memory became available before the verdict
	// and the frame entered the queue.
	laneVerdictAdmitted
	// laneVerdictShedOther: another lane was shed. Retry the admission.
	laneVerdictShedOther
	// laneVerdictShedAsker: the asker's own lane was shed, by this call or by
	// another one meanwhile. The frame is dropped with it.
	laneVerdictShedAsker
)

// laneOf returns the lane of item: Config.Lane's answer, or the connection
// lane for a writer without lanes.
func (w *Writer[T]) laneOf(item T) string {
	if w.cfg.Lane == nil {
		return connectionLane
	}
	return w.cfg.Lane(item)
}

// ForgetLane takes lane out of the shed set, so the data paths admit its
// frames again. The owner calls it once the channel that the lane carried is
// closed end to end. Until then every frame of the lane is refused, which is
// what keeps a frame that raced the shed from reaching a peer that has a hole
// in the stream before it.
func (w *Writer[T]) ForgetLane(lane string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lanes.forget(lane)
}

// shedLaneLocked removes lane's queued data frames, refunds their stored
// charge, and marks the lane shed. Control frames stay: a control frame is how
// the owner closes the channel, and no shed may remove it. The frames of every
// other lane keep their order. Caller holds mu.
func (w *Writer[T]) shedLaneLocked(lane string, reason GiveUpReason) laneShedReport {
	report := laneShedReport{lane: lane, reason: reason}
	kept := w.queue[:0]
	for _, f := range w.queue {
		if f.lane == lane && !f.admission.isControl() {
			report.frames++
			report.bytes += f.size
			continue
		}
		kept = append(kept, f)
	}
	// Zero the tail, so the backing array does not pin the removed frames.
	clear(w.queue[len(kept):])
	w.queue = kept
	w.lanes.remove(lane, report.bytes)
	w.lanes.markShed(lane)
	w.member.Release(report.bytes)
	return report
}

// applyPressureVerdict retries admission before choosing a victim. A drain
// may have freed memory while the enqueue waited for a pool verdict. An
// unfittable frame sheds its own lane because no occupancy can admit it. reason is
// what Enqueue found for the refusal, and a shed reports it.
func (w *Writer[T]) applyPressureVerdict(item T, asker string, size int64, reason GiveUpReason, unfittable bool) laneVerdict {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return laneVerdictGiveUp
	}
	if w.lanes.isShed(asker) {
		// Another call shed the asker's lane after this one tested it, and that
		// call reported the shed.
		w.mu.Unlock()
		return laneVerdictShedAsker
	}
	victim := asker
	if !unfittable {
		if w.admitDataLocked(item, asker, size) == Admitted {
			w.mu.Unlock()
			w.signalWake()
			return laneVerdictAdmitted
		}
		victim = w.lanes.victim(asker, size)
	}
	if victim == connectionLane {
		w.mu.Unlock()
		return laneVerdictGiveUp
	}
	report := w.shedLaneLocked(victim, reason)
	w.mu.Unlock()
	w.afterShed([]laneShedReport{report})
	if victim == asker {
		return laneVerdictShedAsker
	}
	return laneVerdictShedOther
}

// shedToFloorLocked sheds channel lanes, largest first, until the member's
// charge is at or below the pool's floor, using a single O(L log L + Q) pass,
// and reports what was shed and whether the writer reached the floor. It never
// sheds the connection lane, so a writer whose connection lane alone holds
// more than the floor sheds every channel and still reports survived=false.
// The reason of each shed is this writer's own backlog, because the pool nominates
// only a member that holds more than its floor. Caller holds mu.
func (w *Writer[T]) shedToFloorLocked() (reports []laneShedReport, survived bool) {
	floor := w.member.pool.floor()
	remaining := w.member.Charged()
	if remaining <= floor {
		return nil, true
	}
	channels := w.lanes.rankedChannels()
	if len(channels) == 0 {
		return nil, false
	}
	picked := make(map[string]int, len(channels))
	for _, ch := range channels {
		if remaining <= floor {
			break
		}
		picked[ch.lane] = len(reports)
		reports = append(reports, laneShedReport{lane: ch.lane, reason: GiveUpOverBudget})
		remaining -= ch.bytes
	}
	if len(reports) == 0 {
		return nil, remaining <= floor
	}
	var shedBytes int64
	kept := w.queue[:0]
	for _, f := range w.queue {
		if !f.admission.isControl() {
			if idx, ok := picked[f.lane]; ok {
				reports[idx].frames++
				reports[idx].bytes += f.size
				shedBytes += f.size
				continue
			}
		}
		kept = append(kept, f)
	}
	// Zero the tail, so the backing array does not pin the removed frames.
	clear(w.queue[len(kept):])
	w.queue = kept
	for _, report := range reports {
		w.lanes.remove(report.lane, report.bytes)
		w.lanes.markShed(report.lane)
	}
	w.member.Release(shedBytes)
	return reports, w.member.Charged() <= floor
}

// evict is this writer's answer to a pool nomination. A writer with lanes
// closes its channels, largest first, until it is back at its floor, and keeps
// its connection. When channels alone cannot get it there, or the writer has
// no lanes, it gives up atomically under the same lock acquisition, so Close,
// Enqueue, or Flush cannot interleave between shedding and giving up.
func (w *Writer[T]) evict(err error) (survived bool) {
	if w.cfg.Lane == nil {
		w.GiveUp(GiveUpPoolPressure, err)
		return false
	}
	// w.member is read under mu: newWriter assigns it under mu, and the pool
	// can reach this eviction before that assignment returns.
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return false
	}
	reports, survived := w.shedToFloorLocked()
	if survived {
		w.mu.Unlock()
		w.afterShed(reports)
		return true
	}
	w.abandonLockedWithSheds(GiveUpPoolPressure, err, false, reports)
	return false
}

// afterShed wakes what a shed can unblock and reports each shed to the owner,
// with no lock held: OnLaneShed is caller code, and the owner's natural
// reaction to a shed is to send a close through this same writer.
func (w *Writer[T]) afterShed(reports []laneShedReport) {
	if len(reports) == 0 {
		return
	}
	// A shed frees budget for EnqueueWait, and may empty the queue that Flush
	// waits on.
	w.signalBudgetFreed()
	w.signalDrained()
	for _, report := range reports {
		w.cfg.OnLaneShed(report.lane, report.reason, report.frames, report.bytes)
	}
}
