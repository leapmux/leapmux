package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/search/codeindex"
	"github.com/leapmux/leapmux/internal/worker/search/docindex"
)

// SearchEngine coordinates the Worker's disposable document index (search.db)
// and adaptive code index (search-code.db), serializing owner transitions
// against in-flight search queries and indexer cycles.
type SearchEngine struct {
	Docs *docindex.Store
	Code *codeindex.Store

	ownerMu    sync.RWMutex
	owner      userid.UserID
	generation atomic.Uint64

	loopMu     sync.Mutex
	loopCancel context.CancelFunc

	memCacheMu  sync.Mutex
	memCacheKey string
	memCache    *cachedMemoryCorpus
}

// NewSearchEngine builds a SearchEngine rooted at <dataDir>/search/. Both
// stores stay idle until ApplyOwner receives a non-zero owner.
func NewSearchEngine(dataDir string, workerDB *sql.DB, registry *agent.Registry) *SearchEngine {
	return &SearchEngine{
		Docs: docindex.NewStore(dataDir, workerDB, registry),
		Code: codeindex.NewStore(dataDir),
	}
}

// ApplyOwner serializes owner application across search.db and search-code.db,
// waiting for in-flight search handlers holding ownerMu.RLock before switching
// or unlinking databases. A zero uid leaves both stores idle.
func (e *SearchEngine) ApplyOwner(ctx context.Context, uid userid.UserID) error {
	if e == nil || uid.IsZero() {
		return nil
	}
	e.ownerMu.Lock()
	defer e.ownerMu.Unlock()

	ownerStr := uid.String()
	docErr := e.Docs.ApplyOwner(ctx, ownerStr)
	codeErr := e.Code.ApplyOwner(ctx, ownerStr)
	if docErr != nil {
		slog.Warn("search: apply owner to document index failed", "error", docErr)
	}
	if codeErr != nil {
		slog.Warn("search: apply owner to code index failed", "error", codeErr)
	}
	if docErr == nil && codeErr == nil {
		e.owner = uid
		e.generation.Add(1)
		e.invalidateMemoryCache()
		return nil
	}
	return errors.Join(docErr, codeErr)
}

// OwnerMatches reports whether the currently applied search owner matches uid.
func (e *SearchEngine) OwnerMatches(uid userid.UserID) bool {
	if e == nil || uid.IsZero() {
		return false
	}
	e.ownerMu.RLock()
	defer e.ownerMu.RUnlock()
	return !e.owner.IsZero() && e.owner.MatchesUser(uid)
}

// StartBackgroundLoop starts the docindex dirty-queue drainer & backfill loop,
// returning a channel that closes when the loop stops.
func (e *SearchEngine) StartBackgroundLoop(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	if e == nil || e.Docs == nil {
		close(done)
		return done
	}
	loopCtx, cancel := context.WithCancel(ctx)
	e.loopMu.Lock()
	e.loopCancel = cancel
	e.loopMu.Unlock()

	e.Docs.Start(loopCtx)
	go func() {
		defer close(done)
		<-loopCtx.Done()
		e.Docs.Stop()
	}()
	return done
}

// Stop cancels active background indexing loops during Service.Shutdown.
// Databases are NOT closed here; CloseDatabases closes them in Wiring.WaitHandlers
// after all in-flight RPC handlers have joined.
func (e *SearchEngine) Stop() {
	if e == nil {
		return
	}
	e.loopMu.Lock()
	cancel := e.loopCancel
	e.loopMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if e.Docs != nil {
		e.Docs.Stop()
	}
}

// CloseDatabases closes search.db and search-code.db after handlers finish.
func (e *SearchEngine) CloseDatabases() {
	if e == nil {
		return
	}
	e.ownerMu.Lock()
	defer e.ownerMu.Unlock()
	if e.Docs != nil {
		_ = e.Docs.Close()
	}
	if e.Code != nil {
		_ = e.Code.Close()
	}
	e.invalidateMemoryCache()
}

// RequestPhysicalScrub triggers physical FTS5 + WAL erasure on search.db.
func (e *SearchEngine) RequestPhysicalScrub() {
	if e == nil || e.Docs == nil {
		return
	}
	e.Docs.RequestPhysicalScrub(bgCtx())
}

func (e *SearchEngine) invalidateMemoryCache() {
	e.memCacheMu.Lock()
	e.memCacheKey = ""
	e.memCache = nil
	e.memCacheMu.Unlock()
}

// CloseSearchDatabases closes disposable search index databases once all
// in-flight handlers have drained (mirroring FinalizeSemanticEvents).
func (svc *Service) CloseSearchDatabases(handlersFinished bool) {
	if svc == nil || svc.Search == nil {
		return
	}
	if !handlersFinished {
		slog.Warn("search: closing search databases after handler drain timeout")
	}
	svc.Search.CloseDatabases()
}

func registerSearchHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, dispatchPlain, svc.handleSearchTranscripts)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, dispatchPlain, svc.handleSearchCode)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure, dispatchPlain, svc.handleSearchArtifacts)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSearchServiceSearchMemoryProcedure, dispatchPlain, svc.handleSearchMemory)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure, dispatchPlain, svc.handleSearchReviews)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSearchServiceSearchAutomationsProcedure, dispatchPlain, svc.handleSearchAutomations)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSearchServiceGetSearchIndexStatusProcedure, dispatchPlain, svc.handleGetSearchIndexStatus)
	registerUserOnly(d, leapmuxv1connect.WorkerSearchServiceManageSearchIndexProcedure, dispatchPlain, svc.handleManageSearchIndex)
}

// searchStreamControl binds StreamCancel to cancel an active search handler.
type searchStreamControl struct {
	cancel context.CancelFunc
}

func (c searchStreamControl) OnClientFrame([]byte) {}
func (c searchStreamControl) OnCancel()            { c.cancel() }

// searchStream wraps a server-streaming ResponseWriter for WorkerSearchService.
// It never calls SendResponse (respecting TestNoUnaryHandlerSendsStreamFrames).
type searchStream struct {
	ctx      context.Context
	cancel   context.CancelFunc
	release  func()
	sender   channel.ResponseWriter
	gen      uint64
	maxBytes int
	closed   bool
}

func (svc *Service) openSearchStream(parentCtx context.Context, sender channel.ResponseWriter, generation uint64) (*searchStream, bool) {
	ctx, cancel := context.WithTimeout(parentCtx, 30*time.Second)
	release, ok := sender.BindStream(searchStreamControl{cancel: cancel})
	if !ok {
		cancel()
		_ = sender.SendStream(context.Background(), channelwire.NewStreamError(int32(codes.FailedPrecondition), "stream binding unavailable"))
		return nil, false
	}
	budget := int(svc.payloadBudget(sender))
	maxBytes := contracts.SearchStreamFrameMaxBytes
	if budget > 0 && budget < maxBytes {
		maxBytes = max(4096, budget-1024)
	}
	return &searchStream{
		ctx:      ctx,
		cancel:   cancel,
		release:  release,
		sender:   sender,
		gen:      generation,
		maxBytes: maxBytes,
	}, true
}

func (st *searchStream) Close() {
	if st == nil {
		return
	}
	st.cancel()
	if st.release != nil {
		st.release()
		st.release = nil
	}
}

func (st *searchStream) SendError(code codes.Code, msg string) {
	if st.closed {
		return
	}
	st.closed = true
	_ = st.sender.SendStream(context.Background(), channelwire.NewStreamError(int32(code), msg))
}

func (st *searchStream) SendDomainError(code codes.Code, domain leapmuxv1.RpcErrorDomain, msg string) {
	if st.closed {
		return
	}
	st.closed = true
	_ = st.sender.SendStream(context.Background(), channelwire.NewStreamDomainError(int32(code), msg, domain))
}

func (st *searchStream) SendHits(hits []*leapmuxv1.SearchHit) bool {
	if st.closed || len(hits) == 0 {
		return !st.closed
	}
	batch := make([]*leapmuxv1.SearchHit, 0, min(len(hits), contracts.SearchStreamFrameMaxHits))
	batchBytes := 0
	flush := func() bool {
		if len(batch) == 0 {
			return true
		}
		ev := &leapmuxv1.SearchStreamEvent{
			QueryGeneration: st.gen,
			Event: &leapmuxv1.SearchStreamEvent_Hits{
				Hits: &leapmuxv1.SearchHitsBatch{Hits: batch},
			},
		}
		raw, err := proto.Marshal(ev)
		if err != nil {
			return false
		}
		if err := st.sender.SendStream(st.ctx, &leapmuxv1.InnerStreamMessage{Payload: raw}); err != nil {
			st.closed = true
			return false
		}
		batch = batch[:0]
		batchBytes = 0
		return true
	}

	for _, h := range hits {
		sz := proto.Size(h)
		if len(batch) > 0 && (len(batch) >= contracts.SearchStreamFrameMaxHits || batchBytes+sz > st.maxBytes) {
			if !flush() {
				return false
			}
		}
		batch = append(batch, h)
		batchBytes += sz
	}
	return flush()
}

func (st *searchStream) SendMatchLocations(locs []*leapmuxv1.SearchMatchLocation) bool {
	if st.closed || len(locs) == 0 {
		return !st.closed
	}
	batch := make([]*leapmuxv1.SearchMatchLocation, 0, min(len(locs), contracts.SearchStreamFrameMaxHits))
	batchBytes := 0
	flush := func() bool {
		if len(batch) == 0 {
			return true
		}
		ev := &leapmuxv1.SearchStreamEvent{
			QueryGeneration: st.gen,
			Event: &leapmuxv1.SearchStreamEvent_Locations{
				Locations: &leapmuxv1.SearchMatchLocationsBatch{Locations: batch},
			},
		}
		raw, err := proto.Marshal(ev)
		if err != nil {
			return false
		}
		if err := st.sender.SendStream(st.ctx, &leapmuxv1.InnerStreamMessage{Payload: raw}); err != nil {
			st.closed = true
			return false
		}
		batch = batch[:0]
		batchBytes = 0
		return true
	}

	for _, loc := range locs {
		sz := proto.Size(loc)
		if len(batch) > 0 && (len(batch) >= contracts.SearchStreamFrameMaxHits || batchBytes+sz > st.maxBytes) {
			if !flush() {
				return false
			}
		}
		batch = append(batch, loc)
		batchBytes += sz
	}
	return flush()
}

func (st *searchStream) SendEnd(end *leapmuxv1.SearchStreamEnd) {
	if st.closed {
		return
	}
	st.closed = true
	if end == nil {
		end = &leapmuxv1.SearchStreamEnd{Complete: true}
	}
	ev := &leapmuxv1.SearchStreamEvent{
		QueryGeneration: st.gen,
		Event:           &leapmuxv1.SearchStreamEvent_End{End: end},
	}
	raw, err := proto.Marshal(ev)
	if err != nil {
		_ = st.sender.SendStream(context.Background(), channelwire.NewStreamError(int32(codes.Internal), "marshal search stream end"))
		return
	}
	_ = st.sender.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{Payload: raw, End: true})
}

func clampSearchLimit(requested uint32) int {
	if requested == 0 {
		return contracts.SearchDefaultLimit
	}
	if int(requested) > contracts.SearchMaxLimit {
		return contracts.SearchMaxLimit
	}
	return int(requested)
}

func clampSnippetChars(requested uint32) int {
	if requested == 0 {
		return contracts.SearchDefaultSnippetChars
	}
	if requested < 32 {
		return 32
	}
	if requested > 1000 {
		return 1000
	}
	return int(requested)
}

// filterIndexStatusByCallerScope strips SearchIndexDomainStatus entries and
// indexed_roots for domains whose required read scope is not held by caller.
func filterIndexStatusByCallerScope(domains []*leapmuxv1.SearchIndexDomainStatus, caller channel.Caller) []*leapmuxv1.SearchIndexDomainStatus {
	out := make([]*leapmuxv1.SearchIndexDomainStatus, 0, len(domains))
	for _, d := range domains {
		if d == nil {
			continue
		}
		if !callerAllowsSearchDomain(caller, d.GetDomain()) {
			continue
		}
		cp := proto.CloneOf(d)
		if d.GetDomain() != leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE || !caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) {
			cp.IndexedRoots = nil
		}
		out = append(out, cp)
	}
	return out
}

func callerAllowsSearchDomain(caller channel.Caller, domain leapmuxv1.SearchDomain) bool {
	switch domain {
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT:
		return caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_READ)
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE:
		return caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ)
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT:
		return caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ)
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_MEMORY:
		return caller.Allows(leapmuxv1.Scope_SCOPE_MEMORY_READ)
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW:
		return caller.Allows(leapmuxv1.Scope_SCOPE_GIT_READ)
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_AUTOMATION:
		return caller.Allows(leapmuxv1.Scope_SCOPE_AUTOMATION_READ)
	default:
		return false
	}
}

func (svc *Service) ensureSearchOwnerReady(ctx context.Context, caller channel.Caller) bool {
	if svc.Search == nil {
		return false
	}
	if svc.Search.OwnerMatches(caller.UserID) {
		return true
	}
	// If the Worker already knows its owner (e.g. test fixture) and caller matches, apply lazily.
	if reg := svc.RegisteredBy(); !reg.IsZero() && reg.MatchesUser(caller.UserID) {
		_ = svc.Search.ApplyOwner(ctx, reg)
		return svc.Search.OwnerMatches(caller.UserID)
	}
	return false
}

func parseRFC3339Ms(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, trimmed); err == nil {
			return t.UTC().UnixMilli(), nil
		}
	}
	return 0, errors.New("timestamp must be RFC 3339 or YYYY-MM-DD")
}

func resolveCaseSensitive(mode leapmuxv1.SearchCaseMode, rawQuery string) bool {
	switch mode {
	case leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SENSITIVE:
		return true
	case leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SMART:
		for _, r := range rawQuery {
			if unicode.IsUpper(r) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func resolveSearchOffset(common *leapmuxv1.SearchCommonQuery, decodeCursor func(string) (int, error)) (int, error) {
	if common == nil {
		return 0, nil
	}
	if strings.TrimSpace(common.GetCursor()) != "" {
		return decodeCursor(common.GetCursor())
	}
	return int(common.GetOffset()), nil
}

func normalizeLowerSet(values []string) map[string]struct{} {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(values))
	for _, v := range values {
		if s := strings.ToLower(strings.TrimSpace(v)); s != "" {
			out[s] = struct{}{}
		}
	}
	return out
}
