package service

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/spantrack"
)

// blockingControlRecord stores a live blocking control request in memory.
type blockingControlRecord struct {
	AgentID        string
	AgentSessionID string
	NativeTurnID   string
	NativeInputIDs []string
	RequestID      string
	Payload        []byte
	// SourceSeq is the row that the provider stated for a request without a call. sourceRow says which row counts.
	SourceSeq int64
	SpanID    string
	// call is the tool call that the request is about, nil while the Worker knows none, or unknownCall.
	call *spantrack.Call
	// lostRow is the row that the prompt stated before the call became unknown, or 0. A device can still show it, so
	// the request needs a new claim (OutputHandler.renewLostRequests).
	lostRow int64
	// InstanceID identifies the request for its program (agent.ControlRequest.InstanceID), and ClaimToken identifies what
	// the user sees. Both are the same until the user gets a new claim for the request (OutputHandler.renewControl).
	InstanceID string
	ClaimToken string
	Plan       string // agent.RequestedPlan
	CreatedAt  time.Time
	publisher  any
	// hidden marks a request that LeapMux answers in place of the user (automatic_answer.go). No list
	// shows it, and nothing waits for the user because of it. answering is true until that answer has a
	// result.
	hidden, answering bool
}

// unknownCall is the call of a request that can be about one of several calls. It has no row, so the prompt states no
// call until the program asks again.
var unknownCall = new(spantrack.Call)

// sourceRow returns the row that the prompt reads, or 0 for none. The row that opened the call counts, also while it is
// not stored yet.
func (r blockingControlRecord) sourceRow() int64 {
	if r.call != nil {
		return r.call.Row()
	}
	return r.SourceSeq
}

// loseCall takes the call from the request, because nobody knows any more which call it is about.
func (r *blockingControlRecord) loseCall() {
	r.lostRow = cmp.Or(r.lostRow, r.sourceRow())
	r.call = unknownCall
}

// sameRequest reports whether a program announces the request of the record again. call is the call that runs with the
// ID of the request now, or nil. Another call with the same ID is another request, and so is another row: the user saw
// only the first one.
func (r blockingControlRecord) sameRequest(request agent.ControlRequest, call *spantrack.Call) bool {
	return r.sameCall(request.SourceSeq, call) && bytes.Equal(r.Payload, request.Payload) && r.AgentSessionID == request.AgentSessionID && r.Plan == request.Plan
}

func (r blockingControlRecord) sameCall(sourceSeq int64, call *spantrack.Call) bool {
	switch {
	case r.call == unknownCall:
		return call == unknownCall || call == nil && sourceSeq == 0
	case r.call != nil && call != nil:
		return r.call == call
	default:
		row := r.sourceRow()
		return row == sourceSeq || row == 0 || sourceSeq == 0
	}
}

func (r blockingControlRecord) matchesSnapshot(claimToken, sessionID string, payload []byte) bool {
	return r.ClaimToken == claimToken && r.AgentSessionID == sessionID && bytes.Equal(r.Payload, payload)
}

func (r blockingControlRecord) toStored() storedControlRequest {
	return storedControlRequest{
		AgentID:        r.AgentID,
		AgentSessionID: r.AgentSessionID,
		RequestID:      r.RequestID,
		Payload:        r.Payload,
		SourceSeq:      r.sourceRow(),
		SpanID:         r.SpanID,
		InstanceID:     r.InstanceID,
		ClaimToken:     r.ClaimToken,
		Plan:           r.Plan,
		NonBlocking:    false,
		CreatedAt:      r.CreatedAt,
	}
}

func storedControlFromDB(row db.ControlRequest) storedControlRequest {
	return storedControlRequest{
		AgentID:        row.AgentID,
		AgentSessionID: row.AgentSessionID,
		RequestID:      row.RequestID,
		Payload:        row.Payload,
		SourceSeq:      row.SourceSeq,
		SpanID:         row.SpanID,
		InstanceID:     row.ClaimToken,
		ClaimToken:     row.ClaimToken,
		NonBlocking:    true,
		CreatedAt:      row.CreatedAt.Time,
	}
}

func storedControlFromAnswer(answer db.ControlResponseAnswer) storedControlRequest {
	return storedControlRequest{
		AgentID:        answer.AgentID,
		AgentSessionID: answer.AgentSessionID,
		RequestID:      answer.RequestID,
		Payload:        answer.RequestPayload,
		SourceSeq:      answer.SourceSeq,
		ClaimToken:     answer.ClaimToken,
		NonBlocking:    answer.NonBlocking,
	}
}

// storedControlRequest unifies in-memory blocking control requests and SQLite
// non-blocking control requests behind one read shape.
//
// SourceSeq is the row that the prompt reads now (blockingControlRecord.sourceRow). A non-blocking
// request keeps the row that it got first: it states its question in its payload, and no provider
// publishes one about a tool call.
type storedControlRequest struct {
	AgentID        string
	AgentSessionID string
	RequestID      string
	Payload        []byte
	SourceSeq      int64
	SpanID         string
	InstanceID     string // blockingControlRecord.InstanceID
	ClaimToken     string
	// Plan is the plan that the request asks to approve (agent.RequestedPlan). A non-blocking
	// request holds none, because its row has no column for it. Each plan approval blocks its
	// agent, and a non-blocking one would only refuse Clear Context.
	Plan        string
	NonBlocking bool
	CreatedAt   time.Time
}

func (r storedControlRequest) controlRequest() agent.ControlRequest {
	return agent.ControlRequest{
		RequestID:      r.RequestID,
		Payload:        r.Payload,
		SourceSeq:      r.SourceSeq,
		SpanID:         r.SpanID,
		AgentSessionID: r.AgentSessionID,
		NonBlocking:    r.NonBlocking,
		Plan:           r.Plan,
	}
}

func cloneBlockingControlRecord(rec blockingControlRecord) blockingControlRecord {
	rec.Payload = slices.Clone(rec.Payload)
	rec.NativeInputIDs = slices.Clone(rec.NativeInputIDs)
	return rec
}

// controlRequestStore owns in-memory blocking control requests and unifies
// read lookups across memory (blocking) and SQLite (non-blocking).
// The zero value is ready to use.
type controlRequestStore struct {
	mu       sync.RWMutex
	blocking map[string]map[string]blockingControlRecord // agentID -> requestID -> record
	// answered holds the ID of each request that LeapMux answered in place of the user while the
	// process of the agent runs. A program that publishes such a request again still waits, so the
	// user answers it.
	answered map[string]map[string]struct{} // agentID -> requestID
}

// noteAnswered records that LeapMux answers a request in place of the user. It returns false for a
// request that it answered before.
func (s *controlRequestStore) noteAnswered(agentID, requestID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, before := s.answered[agentID][requestID]; before {
		return false
	}
	if s.answered == nil {
		s.answered = make(map[string]map[string]struct{})
	}
	if s.answered[agentID] == nil {
		s.answered[agentID] = make(map[string]struct{})
	}
	s.answered[agentID][requestID] = struct{}{}
	return true
}

// endAnswer records that the answer of LeapMux to a hidden request has a result, and that nobody knows
// whether the program got the answer. The request stays hidden.
func (s *controlRequestStore) endAnswer(agentID, requestID, claimToken string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if record, ok := s.blocking[agentID][requestID]; ok && record.ClaimToken == claimToken {
		record.answering = false
		s.blocking[agentID][requestID] = record
	}
}

// reveal makes a hidden request visible, and returns it. It returns false for a request that is gone,
// that another one replaced, or that is visible already.
func (s *controlRequestStore) reveal(agentID, requestID, claimToken string) (blockingControlRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.blocking[agentID][requestID]
	if !ok || !record.hidden || record.ClaimToken != claimToken {
		return blockingControlRecord{}, false
	}
	record.hidden, record.answering = false, false
	s.blocking[agentID][requestID] = record
	return cloneBlockingControlRecord(record), true
}

func (s *controlRequestStore) getBlocking(agentID, requestID string) (blockingControlRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	byReq := s.blocking[agentID]
	if byReq == nil {
		return blockingControlRecord{}, false
	}
	rec, ok := byReq[requestID]
	if !ok {
		return blockingControlRecord{}, false
	}
	return cloneBlockingControlRecord(rec), true
}

func (s *controlRequestStore) hasBlocking(agentID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.blocking[agentID]) > 0
}

// hasPending reports whether agentID has at least one pending control request
// in memory or in SQLite without loading payloads or sorting rows. It leaves out
// a hidden request, because the user never sees it.
func (s *controlRequestStore) hasPending(ctx context.Context, queries *db.Queries, agentID string) (bool, error) {
	if s.hasVisibleBlocking(agentID) {
		return true, nil
	}
	return queries.HasControlRequestsByAgentID(ctx, agentID)
}

func (s *controlRequestStore) hasVisibleBlocking(agentID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, record := range s.blocking[agentID] {
		if !record.hidden {
			return true
		}
	}
	return false
}

// updateBlocking changes one instance of a request, and returns it. It returns false for a request that is gone or that
// has another claim.
func (s *controlRequestStore) updateBlocking(agentID, requestID, claimToken string, change func(*blockingControlRecord)) (blockingControlRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.blocking[agentID][requestID]
	if !ok || record.ClaimToken != claimToken {
		return blockingControlRecord{}, false
	}
	change(&record)
	s.blocking[agentID][requestID] = record
	return cloneBlockingControlRecord(record), true
}

// beginCall tells the requests about the tool call callID that a call with this ID starts, or that nobody knows the call
// any more (unknownCall). A request keeps its first call:
//
//   - A request that waited for its call gets this one.
//   - For a request about an earlier call, nobody knows any more which one of the two calls the program asks about.
//
// It returns true when a prompt stated the earlier call. The caller then runs OutputHandler.renewLostRequests.
func (s *controlRequestStore) beginCall(agentID, callID string, call *spantrack.Call) (lost bool) {
	if call == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for requestID, record := range s.blocking[agentID] {
		if record.SpanID != callID || record.call == call {
			continue
		}
		if record.call == nil && record.SourceSeq == 0 {
			record.call = call
		} else {
			record.loseCall()
			lost = lost || record.lostRow != 0
		}
		s.blocking[agentID][requestID] = record
	}
	return lost
}

// blockingWhere returns the blocking requests that match, also the hidden ones.
func (s *controlRequestStore) blockingWhere(agentID string, match func(blockingControlRecord) bool) []blockingControlRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []blockingControlRecord
	for _, record := range s.blocking[agentID] {
		if match(record) {
			out = append(out, cloneBlockingControlRecord(record))
		}
	}
	slices.SortFunc(out, compareCreation)
	return out
}

// showsRequestOf reports whether the user sees a blocking request about the tool call callID.
func (s *controlRequestStore) showsRequestOf(agentID, callID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, record := range s.blocking[agentID] {
		if !record.hidden && record.SpanID == callID {
			return true
		}
	}
	return false
}

func (s *controlRequestStore) rangeBlockingAgentIDs(fn func(agentID string)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for id := range s.blocking {
		fn(id)
	}
}

func (s *controlRequestStore) hasBlockingSnapshot(agentID, requestID, claimToken, sessionID string, payload []byte) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	byReq := s.blocking[agentID]
	if byReq == nil {
		return false
	}
	rec, ok := byReq[requestID]
	return ok && rec.matchesSnapshot(claimToken, sessionID, payload)
}

func (s *controlRequestStore) setBlockingNativeControlInputs(agentID, sessionID, requestID, instanceID string, inputIDs []string) bool {
	if sessionID == "" || requestID == "" || instanceID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	byReq := s.blocking[agentID]
	if byReq == nil {
		return false
	}
	rec, ok := byReq[requestID]
	if !ok || rec.AgentSessionID != sessionID || rec.InstanceID != instanceID {
		return false
	}
	rec.NativeInputIDs = slices.Clone(inputIDs)
	byReq[requestID] = rec
	return true
}

func (s *controlRequestStore) hasBlockingControlForInput(agentID, sessionID, nativeTurnID, nativeInputID string) bool {
	if sessionID == "" || (nativeTurnID == "" && nativeInputID == "") {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, rec := range s.blocking[agentID] {
		if rec.hidden || rec.AgentSessionID != sessionID {
			continue
		}
		if nativeTurnID != "" && rec.NativeTurnID == nativeTurnID {
			return true
		}
		if nativeInputID != "" && slices.Contains(rec.NativeInputIDs, nativeInputID) {
			return true
		}
	}
	return false
}

func (s *controlRequestStore) upsertBlocking(rec blockingControlRecord) blockingControlRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.blocking == nil {
		s.blocking = make(map[string]map[string]blockingControlRecord)
	}
	byReq := s.blocking[rec.AgentID]
	if byReq == nil {
		byReq = make(map[string]blockingControlRecord)
		s.blocking[rec.AgentID] = byReq
	}
	rec = cloneBlockingControlRecord(rec)
	if existing, ok := byReq[rec.RequestID]; ok {
		sameInstance := existing.matchesSnapshot(rec.ClaimToken, rec.AgentSessionID, rec.Payload)
		if sameInstance && rec.SourceSeq == 0 {
			rec.SourceSeq = existing.SourceSeq
		}
		if sameInstance && rec.call == nil {
			rec.call = existing.call
		}
		if sameInstance {
			rec.lostRow = existing.lostRow
		}
		if sameInstance && rec.InstanceID == "" {
			rec.InstanceID = existing.InstanceID
		}
		if sameInstance && rec.SpanID == "" && existing.SpanID != "" {
			rec.SpanID = existing.SpanID
		}
		if sameInstance && len(rec.NativeInputIDs) == 0 && len(existing.NativeInputIDs) > 0 {
			rec.NativeInputIDs = slices.Clone(existing.NativeInputIDs)
		}
		if !existing.CreatedAt.IsZero() {
			rec.CreatedAt = existing.CreatedAt
		}
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = nowMillis()
	}
	rec.InstanceID = cmp.Or(rec.InstanceID, rec.ClaimToken)
	byReq[rec.RequestID] = rec
	return cloneBlockingControlRecord(rec)
}

func (s *controlRequestStore) deleteBlockingIf(agentID, requestID string, match func(blockingControlRecord) bool) (blockingControlRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	byReq := s.blocking[agentID]
	if byReq == nil {
		return blockingControlRecord{}, false
	}
	rec, ok := byReq[requestID]
	if !ok || !match(rec) {
		return blockingControlRecord{}, false
	}
	delete(byReq, requestID)
	if len(byReq) == 0 {
		delete(s.blocking, agentID)
	}
	return cloneBlockingControlRecord(rec), true
}

func (s *controlRequestStore) deleteBlocking(agentID, requestID, claimToken string) (blockingControlRecord, bool) {
	return s.deleteBlockingIf(agentID, requestID, func(rec blockingControlRecord) bool {
		return claimToken == "" || rec.ClaimToken == claimToken
	})
}

// deleteBlockingInstance removes the request that its program identifies by instanceID, or any one for "".
func (s *controlRequestStore) deleteBlockingInstance(agentID, requestID, instanceID string) (blockingControlRecord, bool) {
	return s.deleteBlockingIf(agentID, requestID, func(rec blockingControlRecord) bool {
		return instanceID == "" || rec.InstanceID == instanceID
	})
}

func (s *controlRequestStore) deleteObservedBlocking(agentID, requestID, claimToken, sessionID string, payload []byte) (blockingControlRecord, bool) {
	return s.deleteBlockingIf(agentID, requestID, func(rec blockingControlRecord) bool {
		return rec.matchesSnapshot(claimToken, sessionID, payload)
	})
}

// compareCreation orders requests by the time of their creation.
func compareCreation(a, b blockingControlRecord) int {
	return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.RequestID, b.RequestID))
}

// drainBlocking removes each blocking request of an agent whose process ends. The next process can use
// the IDs of its requests again.
func (s *controlRequestStore) drainBlocking(agentID string) []blockingControlRecord {
	s.mu.Lock()
	byReq := s.blocking[agentID]
	delete(s.blocking, agentID)
	delete(s.answered, agentID)
	s.mu.Unlock()
	if len(byReq) == 0 {
		return nil
	}
	out := make([]blockingControlRecord, 0, len(byReq))
	for _, rec := range byReq {
		out = append(out, cloneBlockingControlRecord(rec))
	}
	slices.SortFunc(out, compareCreation)
	return out
}

func (s *controlRequestStore) drainBlockingForPublisher(agentID string, publisher any) []blockingControlRecord {
	s.mu.Lock()
	byReq := s.blocking[agentID]
	var out []blockingControlRecord
	for reqID, rec := range byReq {
		if rec.publisher == publisher {
			out = append(out, cloneBlockingControlRecord(rec))
			delete(byReq, reqID)
		}
	}
	if len(byReq) == 0 {
		delete(s.blocking, agentID)
	}
	s.mu.Unlock()
	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, compareCreation)
	return out
}

// lookupClaim resolves the claim token of a pending control request from
// memory (blocking) or SQLite (non-blocking) without loading the SQLite payload.
func (s *controlRequestStore) lookupClaim(ctx context.Context, queries *db.Queries, agentID, requestID string) (string, bool, error) {
	if rec, ok := s.getBlocking(agentID, requestID); ok {
		return rec.ClaimToken, true, nil
	}
	claim, err := queries.GetControlRequestClaim(ctx, db.GetControlRequestClaimParams{AgentID: agentID, RequestID: requestID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return claim, true, nil
}

// lookup resolves a pending control request from memory (blocking) or SQLite (non-blocking).
func (s *controlRequestStore) lookup(ctx context.Context, queries *db.Queries, agentID, requestID string) (storedControlRequest, bool, error) {
	if rec, ok := s.getBlocking(agentID, requestID); ok {
		return rec.toStored(), true, nil
	}
	row, err := queries.GetControlRequest(ctx, db.GetControlRequestParams{AgentID: agentID, RequestID: requestID})
	if errors.Is(err, sql.ErrNoRows) {
		return storedControlRequest{}, false, nil
	}
	if err != nil {
		return storedControlRequest{}, false, err
	}
	return storedControlFromDB(row), true, nil
}

// list returns all pending control requests for an agent across in-memory
// blocking requests and SQLite non-blocking requests, ordered by creation time.
// It leaves out a hidden request.
func (s *controlRequestStore) list(ctx context.Context, queries *db.Queries, agentID string) ([]storedControlRequest, error) {
	rows, err := queries.ListControlRequestsByAgentID(ctx, agentID)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	byReq := s.blocking[agentID]
	out := make([]storedControlRequest, 0, len(rows)+len(byReq))
	for _, rec := range byReq {
		if !rec.hidden {
			out = append(out, cloneBlockingControlRecord(rec).toStored())
		}
	}
	s.mu.RUnlock()
	for _, row := range rows {
		out = append(out, storedControlFromDB(row))
	}
	slices.SortFunc(out, func(a, b storedControlRequest) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.RequestID, b.RequestID))
	})
	return out, nil
}

// listByAgentIDs is list for several agents.
func (s *controlRequestStore) listByAgentIDs(ctx context.Context, queries *db.Queries, agentIDs []string) (map[string][]storedControlRequest, error) {
	byAgent := make(map[string][]storedControlRequest)
	if len(agentIDs) == 0 {
		return byAgent, nil
	}
	for start := 0; start < len(agentIDs); start += privateSnapshotBatchSize {
		end := min(start+privateSnapshotBatchSize, len(agentIDs))
		rows, err := queries.ListControlRequestsByAgentIDs(ctx, agentIDs[start:end])
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			byAgent[row.AgentID] = append(byAgent[row.AgentID], storedControlFromDB(row))
		}
	}
	s.mu.RLock()
	for _, agentID := range agentIDs {
		for _, rec := range s.blocking[agentID] {
			if !rec.hidden {
				byAgent[agentID] = append(byAgent[agentID], cloneBlockingControlRecord(rec).toStored())
			}
		}
	}
	s.mu.RUnlock()
	for agentID, list := range byAgent {
		slices.SortFunc(list, func(a, b storedControlRequest) int {
			return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.RequestID, b.RequestID))
		})
		byAgent[agentID] = list
	}
	return byAgent, nil
}

// hasBlockingForRestartLocked reports whether the user must answer a request of the tree. The caller
// holds s.mu for reading. A new child can publish before the stored tree read includes its ID.
func (s *controlRequestStore) hasBlockingForRestartLocked(tree []string, root *agentOutputSink) bool {
	for agentID, requests := range s.blocking {
		inTree := slices.Contains(tree, agentID)
		for _, request := range requests {
			if !request.hidden && (inTree || request.publisher == root) {
				return true
			}
		}
	}
	return false
}
