package service

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"google.golang.org/protobuf/proto"
)

// watchSession owns one client's WatchEvents stream for the life of that
// stream: the interest it currently holds, the goroutine that applies revisions
// to it in order, and the registrations it leaves in the WatcherManager.
//
// It exists because the stream is now long-lived. A revision arrives on the
// session's receive goroutine, which must not block, while applying one does
// batched DB reads, git shell-outs and a replay burst -- so the frame handler
// only parks the request and the loop does the work.
type watchSession struct {
	svc       *Service
	channelID string
	sessionID uint64
	sender    channel.ResponseWriter
	// caller carries the grant the channel was opened with. WatchEvents is a
	// MULTIPLEXER -- one stream carries agents and terminals -- so its method
	// scope can only be a floor, and the real gate is per entity here.
	caller channel.Caller
	ctx    context.Context
	cancel context.CancelFunc

	// pending is a COALESCING SLOT, not a queue: every request states the whole
	// interest, so a newer one supersedes an older one outright.
	mu           sync.Mutex
	pending      *leapmuxv1.WatchEventsRequest
	latestUpdate uint64
	notify       chan struct{} // cap 1
}

func newWatchSession(parent context.Context, svc *Service, caller channel.Caller, sender channel.ResponseWriter) *watchSession {
	ctx, cancel := context.WithCancel(parent)
	channelID := sender.ChannelID()
	return &watchSession{
		svc:       svc,
		channelID: channelID,
		sessionID: svc.Watchers.BeginSession(channelID),
		sender:    sender,
		caller:    caller,
		ctx:       ctx,
		cancel:    cancel,
		notify:    make(chan struct{}, 1),
	}
}

// submit replaces the pending request unless its nonzero update ID is older.
// Zero supports clients that do not track revisions.
func (s *watchSession) submit(req *leapmuxv1.WatchEventsRequest) {
	s.mu.Lock()
	if req.GetUpdateId() != 0 && req.GetUpdateId() < s.latestUpdate {
		s.mu.Unlock()
		return
	}
	s.latestUpdate = max(s.latestUpdate, req.GetUpdateId())
	s.pending = req
	s.mu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// OnClientFrame implements channel.StreamController. Unmarshal failure logs and
// drops -- a malformed revision must not kill a healthy subscription.
func (s *watchSession) OnClientFrame(payload []byte) {
	var req leapmuxv1.WatchEventsRequest
	if err := proto.Unmarshal(payload, &req); err != nil {
		slog.Warn("WatchEvents: dropping undecodable revision",
			"channel_id", s.channelID, "error", err)
		return
	}
	s.submit(&req)
}

// OnCancel implements channel.StreamController. Idempotent.
func (s *watchSession) OnCancel() {
	s.svc.Watchers.UnwatchSession(s.channelID, s.sessionID)
	s.cancel()
}

// current reports whether this session still serves its stream: OnCancel has
// not run, and no successor owns the channel. The channel still sends a frame on
// a stream that the client cancelled, so a session that is not current must send
// nothing more.
func (s *watchSession) current() bool {
	return s.ctx.Err() == nil && s.svc.Watchers.isOwner(s.channelID, s.sessionID)
}

func (s *watchSession) run(release func()) {
	if release != nil {
		defer release()
	}
	defer s.svc.Watchers.UnwatchSession(s.channelID, s.sessionID)
	for {
		select {
		case <-s.ctx.Done():
			_ = s.sender.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{End: true})
			return
		case <-s.notify:
			s.mu.Lock()
			req := s.pending
			s.pending = nil
			s.mu.Unlock()
			if req == nil {
				continue
			}
			s.apply(req)
		}
	}
}

type resolveResult struct {
	applied    bool
	entries    []watchEntry
	rejections []*leapmuxv1.WatchRejection
	// Agent-only (set by resolveAgents; ignored for terminals).
	agentRows []db.Agent
	agentReqs []*leapmuxv1.WatchAgentEntry
	// Terminal-only (set by resolveTerminals; ignored for agents).
	termRows []terminalRecord
	termReqs []*leapmuxv1.WatchTerminalEntry
}

func (s *watchSession) apply(r *leapmuxv1.WatchEventsRequest) {
	if s.ctx.Err() != nil {
		return
	}
	// The PER-ENTITY gate. A grant that covers one kind and not the other must
	// subscribe what it covers and say precisely what it did not -- refusing
	// the whole request would take away the half the account did grant.
	//
	// A forbidden kind is reported as though the request had listed those
	// entities and they were refused, and it is applied as an EMPTY interest:
	// registration is replace-semantics, so an app whose grant narrows must end
	// up watching nothing of that kind rather than keeping what it had.
	agentReq, agentDenied := partitionByScope(s.caller, r.GetAgents(), leapmuxv1.Scope_SCOPE_AGENT_READ, agentEntryIDs)
	termReq, termDenied := partitionByScope(s.caller, r.GetTerminals(), leapmuxv1.Scope_SCOPE_TERMINAL_READ, terminalEntryIDs)

	agentResult := s.resolveAgents(agentReq)
	termResult := s.resolveTerminals(termReq)
	agentResult.rejections = append(agentResult.rejections, agentDenied...)
	termResult.rejections = append(termResult.rejections, termDenied...)

	// Re-check after DB work: OnCancel may have retired this session, or a
	// successor may own the channel — either way, do not re-register.
	if !s.current() {
		return
	}

	previousAgents, currentAgents, owned, err := s.svc.Watchers.ApplyAgentWatchesForSession(s.channelID, s.sessionID, agentResult.entries, agentResult.applied, s.sender)
	if !owned {
		return
	}
	if err != nil {
		s.OnCancel()
		sendInvalidArgument(s.sender, err.Error())
		return
	}
	terminals, owned := s.svc.Watchers.ApplyTerminalWatchesForSession(s.channelID, s.sessionID, termResult.entries, termResult.applied, s.sender)
	if !owned {
		return
	}
	for _, done := range terminals.detached {
		select {
		case <-done:
		case <-s.ctx.Done():
			return
		}
	}
	terminalIDs := slices.Sorted(maps.Keys(terminals.current))

	// A successor may have claimed the channel during the delivery wait.
	if !s.current() {
		return
	}

	ack := &leapmuxv1.WatchUpdateAck{
		UpdateId:          r.GetUpdateId(),
		RejectedAgents:    agentResult.rejections,
		RejectedTerminals: termResult.rejections,
		TerminalIds:       terminalIDs,
	}
	agentIDs := make([]string, 0, len(currentAgents))
	for id := range currentAgents {
		agentIDs = append(agentIDs, id)
	}
	sort.Strings(agentIDs)
	for _, id := range agentIDs {
		entry := currentAgents[id]
		ack.AgentStates = append(ack.AgentStates, &leapmuxv1.WatchAgentState{AgentId: id, ReplayId: entry.replay.replayID})
	}
	_ = broadcastWatchEvent(s.sender, &leapmuxv1.WatchEventsResponse{
		Event: &leapmuxv1.WatchEventsResponse_UpdateAck{UpdateAck: ack},
	})

	// Compute promotions for applied kinds only (every WatchEvents subscription is FULL).
	var promotedAgents []*leapmuxv1.WatchAgentEntry
	var promotedAgentRows []db.Agent
	if agentResult.applied {
		for i, e := range agentResult.entries {
			prior, exists := previousAgents[e.id]
			if !exists || prior.replay.replayID != e.replay.replayID {
				promotedAgents = append(promotedAgents, agentResult.agentReqs[i])
				promotedAgentRows = append(promotedAgentRows, agentResult.agentRows[i])
			}
		}
	}

	var promotedTerminals []*leapmuxv1.WatchTerminalEntry
	var promotedTermRows []terminalRecord
	if termResult.applied {
		for i, e := range termResult.entries {
			previous, exists := terminals.previous[e.id]
			if !exists || e.geometry != previous.geometry || (e.resyncID != 0 && e.resyncID != previous.resyncID) {
				promotedTerminals = append(promotedTerminals, termResult.termReqs[i])
				promotedTermRows = append(promotedTermRows, termResult.termRows[i])
			}
		}
	}

	if len(promotedAgents) == 0 && len(promotedTerminals) == 0 {
		return
	}

	// Re-check ownership before the catch-up burst: OnCancel or a successor
	// BeginSession can retire this session during the resolve/register window.
	if !s.current() {
		return
	}

	sink := newReplaySink(s.sender, r.GetUpdateId(), s.OnCancel, s.current)

	// Terminal catch-up FIRST on the wire to minimize overlap between the live
	// PTY stream and the snapshot.
	for i, entry := range promotedTerminals {
		if !sink.alive() {
			break
		}
		s.svc.replayTerminalCatchUp(sink, entry, promotedTermRows[i])
	}

	// Cold panes need independent pages. A child can wait for its root's
	// task lists after receiving its own page. Keep a separate ordered sink
	// per replay and join this revision before applying the next one.
	var cold []int
	for i, entry := range promotedAgents {
		if entry.GetReplay() == leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_INITIAL_PAGE {
			cold = append(cold, i)
		}
	}
	var pages sync.WaitGroup
	const maxConcurrentPages = 4
	var next atomic.Int64
	for range min(len(cold), maxConcurrentPages) {
		pages.Go(func() {
			for s.current() {
				i := int(next.Add(1)) - 1
				if i >= len(cold) {
					return
				}
				index := cold[i]
				entry := promotedAgents[index]
				initial := newReplaySink(s.sender, entry.GetReplayId(), s.OnCancel, s.current)
				initial.initial = true
				s.svc.replayAgentCatchUp(initial, entry, promotedAgentRows[index])
			}
		})
	}
	for i, entry := range promotedAgents {
		if !sink.alive() {
			break
		}
		if entry.GetReplay() != leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_INITIAL_PAGE {
			sink.replayID = entry.GetReplayId()
			s.svc.replayAgentCatchUp(sink, entry, promotedAgentRows[i])
		}
	}
	pages.Wait()
}

// lookupFailedRejections builds a LOOKUP_FAILED rejection for every requested
// id. Shared by resolveAgents and resolveTerminals so the transient-failure
// ack shape is stated once — a List*ByIDs miss says nothing about whether an
// entity exists, so every requested id is reported with the transient reason
// and that kind's prior registrations are left untouched.
func lookupFailedRejections(ids []string) []*leapmuxv1.WatchRejection {
	rejections := make([]*leapmuxv1.WatchRejection, len(ids))
	for i, id := range ids {
		rejections[i] = &leapmuxv1.WatchRejection{
			EntityId: id,
			Reason:   leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_LOOKUP_FAILED,
		}
	}
	return rejections
}

func (s *watchSession) resolveAgents(agents []*leapmuxv1.WatchAgentEntry) resolveResult {
	requestedIDs := make([]string, 0, len(agents))
	entries := make([]*leapmuxv1.WatchAgentEntry, 0, len(agents))
	seen := make(map[string]struct{}, len(agents))
	for _, a := range agents {
		id := a.GetAgentId()
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		requestedIDs = append(requestedIDs, id)
		entries = append(entries, a)
	}

	if len(requestedIDs) == 0 {
		return resolveResult{applied: true}
	}

	rows, err := s.svc.Queries.ListAgentsByIDs(bgCtx(), requestedIDs)
	if err != nil {
		slog.Error("WatchEvents: ListAgentsByIDs failed", "error", err)
		return resolveResult{applied: false, rejections: lookupFailedRejections(requestedIDs)}
	}

	byID := make(map[string]db.Agent, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}

	var (
		outEntries []watchEntry
		outReqs    []*leapmuxv1.WatchAgentEntry
		outRows    []db.Agent
		rejections []*leapmuxv1.WatchRejection
	)
	for _, a := range entries {
		id := a.GetAgentId()
		row, ok := byID[id]
		if !ok {
			rejections = append(rejections, &leapmuxv1.WatchRejection{
				EntityId: id,
				Reason:   leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_NOT_FOUND,
			})
			continue
		}
		replay := agentReplayTuple{
			replayID:        a.GetReplayId(),
			replayMode:      a.GetReplay(),
			cursorSeq:       a.GetCursorSeq(),
			windowTailSet:   a.WindowTailSeq != nil,
			windowTailSeq:   a.GetWindowTailSeq(),
			replayPageLimit: a.GetReplayPageLimit(),
		}
		entry := watchEntry{id: id, includeReplyText: a.GetIncludeReplyText(), replay: replay}
		if row.ParentAgentID.Valid {
			entry.rootID = s.svc.rootAgentIDFor(bgCtx(), id)
		}
		outEntries = append(outEntries, entry)
		outReqs = append(outReqs, a)
		outRows = append(outRows, row)
	}
	return resolveResult{
		applied:    true,
		entries:    outEntries,
		agentReqs:  outReqs,
		agentRows:  outRows,
		rejections: rejections,
	}
}

func (s *watchSession) resolveTerminals(terminals []*leapmuxv1.WatchTerminalEntry) resolveResult {
	requestedIDs := make([]string, 0, len(terminals))
	requests := make(map[string]*leapmuxv1.WatchTerminalEntry, len(terminals))
	for _, t := range terminals {
		id := t.GetTerminalId()
		if _, dup := requests[id]; dup {
			continue
		}
		requestedIDs = append(requestedIDs, id)
		requests[id] = t
	}

	if len(requestedIDs) == 0 {
		return resolveResult{applied: true}
	}

	rows, err := s.svc.terminalCatalog().listByIDs(bgCtx(), requestedIDs)
	if err != nil {
		slog.Warn("WatchEvents: listTerminalsByIDs failed", "error", err)
		return resolveResult{applied: false, rejections: lookupFailedRejections(requestedIDs)}
	}

	byID := make(map[string]terminalRecord, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}

	var (
		outEntries []watchEntry
		outRows    []terminalRecord
		outReqs    []*leapmuxv1.WatchTerminalEntry
		rejections []*leapmuxv1.WatchRejection
	)
	for _, id := range requestedIDs {
		row, ok := byID[id]
		if !ok {
			rejections = append(rejections, &leapmuxv1.WatchRejection{
				EntityId: id,
				Reason:   leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_NOT_FOUND,
			})
			continue
		}
		request := requests[id]
		// A Quake terminal has no persisted screen after retirement.
		if row.IsQuake {
			row.watchScreen = s.svc.Terminals.ScreenSource(id)
		}
		outEntries = append(outEntries, watchEntry{id: id, geometry: request.GetScreenGeometry(), resyncID: request.GetResyncId()})
		outRows = append(outRows, row)
		outReqs = append(outReqs, request)
	}
	return resolveResult{
		applied:    true,
		entries:    outEntries,
		termRows:   outRows,
		termReqs:   outReqs,
		rejections: rejections,
	}
}

// partitionByScope splits a requested entity list into the part this caller's
// grant reaches and the part it does not.
//
// It is generic over the two entry kinds because the RULE is the same for both
// and only the id accessor differs -- two copies would be two chances for one
// kind's gate to drift from the other's, on a stream that carries them
// together.
//
// A caller WITH the scope keeps its whole request. A caller without it gets an
// EMPTY request plus one FORBIDDEN rejection per entity it named: the empty
// request matters because registration is replace-semantics, so a grant that
// narrows must leave the session watching nothing of that kind rather than
// keeping whatever it had before.
func partitionByScope[T any](
	caller channel.Caller,
	requested []T,
	scope leapmuxv1.Scope,
	idOf func(T) string,
) ([]T, []*leapmuxv1.WatchRejection) {
	if caller.Allows(scope) {
		return requested, nil
	}
	rejections := make([]*leapmuxv1.WatchRejection, 0, len(requested))
	for _, entry := range requested {
		rejections = append(rejections, &leapmuxv1.WatchRejection{
			EntityId: idOf(entry),
			Reason:   leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_FORBIDDEN,
		})
	}
	return nil, rejections
}

// agentEntryIDs and terminalEntryIDs are the id accessors partitionByScope
// needs. They exist because Go has no generic METHOD, so the shared rule is a
// free function and each kind hands it the one thing that differs.
func agentEntryIDs(e *leapmuxv1.WatchAgentEntry) string { return e.GetAgentId() }

func terminalEntryIDs(e *leapmuxv1.WatchTerminalEntry) string { return e.GetTerminalId() }
