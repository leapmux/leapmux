package cmd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/innerstream"
	"github.com/leapmux/leapmux/internal/worker/search/rank"
)

const searchStreamCancelTimeout = 2 * time.Second

// errStreamCapReached is returned by an onStreamHit callback when --limit or
// --max-bytes has been satisfied; it stops the stream cleanly without marking
// the Worker as failed or incomplete.
var errStreamCapReached = errors.New("search stream cap reached")

// workerStreamOutcome captures the collected stream frames from one Worker RPC.
type workerStreamOutcome struct {
	workerID string
	hits     []*leapmuxv1.SearchHit
	end      *leapmuxv1.SearchStreamEnd
	err      error
}

// streamWorkerSearchEvents opens a server-streaming WorkerSearchService RPC
// over either the local IPC socket or an E2EE Hub channel, cleanly terminating
// on End: true without misclassifying normal EOF as CodeUnavailable and
// preserving channelwire.RPCError details (code, domain, reason).
func streamWorkerSearchEvents(
	ctx context.Context,
	peer control.Peer,
	workerID string,
	procedure string,
	req proto.Message,
	onEvent func(*leapmuxv1.SearchStreamEvent) error,
) error {
	payload, err := proto.Marshal(req)
	if err != nil {
		return cli.Newf(cli.CodeInternal, "marshal search request: %v", err)
	}

	var (
		mu       sync.Mutex
		doneCh   = make(chan struct{})
		doneOnce sync.Once
		finished bool
		finalErr error
		rawRef   *innerstream.Stream
	)
	finish := func(err error) {
		mu.Lock()
		finished = true
		if finalErr == nil && err != nil {
			finalErr = err
		}
		mu.Unlock()
		doneOnce.Do(func() { close(doneCh) })
	}

	cb := innerstream.Callbacks{
		OnFrame: func(frame *leapmuxv1.InnerStreamMessage) bool {
			if frame == nil {
				return false
			}
			if rpcErr := frame.GetError(); rpcErr != nil {
				finish(rpcErrorToCLI(workerID, &channelwire.RPCError{
					Code:    rpcErr.GetCode(),
					Message: rpcErr.GetMessage(),
					Domain:  rpcErr.GetDomain(),
					Reason:  rpcErr.GetReason(),
				}))
				return true
			}
			if len(frame.GetPayload()) > 0 {
				var ev leapmuxv1.SearchStreamEvent
				if err := proto.Unmarshal(frame.GetPayload(), &ev); err != nil {
					finish(cli.Newf(cli.CodeInternal, "decode search event from worker %s: %v", workerID, err))
					return true
				}
				if onEvent != nil {
					if err := onEvent(&ev); err != nil {
						finish(err)
						mu.Lock()
						ref := rawRef
						mu.Unlock()
						if ref != nil {
							ref.Cancel()
						}
						return true
					}
				}
			}
			if frame.GetEnd() {
				finish(nil)
				return true
			}
			return false
		},
		OnRejected: func(rejErr error) {
			finish(rpcErrorToCLI(workerID, rejErr))
		},
		OnClosed: func(closeErr error) {
			if closeErr != nil {
				finish(rpcErrorToCLI(workerID, closeErr))
			} else {
				finish(nil)
			}
		},
		OnCancel: func(cancelErr error) {
			finish(cancelErr)
		},
		CancelTimeout: searchStreamCancelTimeout,
	}

	attachStream := func(raw *innerstream.Stream) {
		mu.Lock()
		rawRef = raw
		alreadyDone := finished
		mu.Unlock()
		if alreadyDone {
			raw.Cancel()
		}
	}

	switch c := peer.(type) {
	case *control.WorkerIPCClient:
		ipcClient, ipcErr := c.ControlIPCStreamService()
		if ipcErr != nil {
			return rpcErrorToCLI(workerID, ipcErr)
		}
		raw, openErr := innerstream.OpenLocalIPC(ctx, ipcClient, workerID, procedure, payload, cb)
		if openErr != nil {
			return rpcErrorToCLI(workerID, openErr)
		}
		attachStream(raw)
		defer raw.Cancel()

	case *control.HubClient:
		openCtx, cancelOpen := rpcDeadline(ctx)
		ch, openErr := c.OpenE2EEChannel(openCtx, ctx, workerID)
		cancelOpen()
		if openErr != nil {
			return rpcErrorToCLI(workerID, openErr)
		}
		defer ch.Close()
		raw, streamErr := innerstream.OpenChannel(ctx, ch, procedure, payload, cb)
		if streamErr != nil {
			return rpcErrorToCLI(workerID, streamErr)
		}
		attachStream(raw)
		defer raw.Cancel()

	default:
		return cli.Newf(cli.CodeInternal, "unsupported control peer %T", peer)
	}

	select {
	case <-doneCh:
	case <-ctx.Done():
		// Mark finished BEFORE calling ref.Cancel() because innerstream.Stream.Cancel
		// sets closed=true and suppresses cb.OnCancel, which would otherwise deadlock <-doneCh.
		finish(rpcErrorToCLI(workerID, ctx.Err()))
		mu.Lock()
		ref := rawRef
		mu.Unlock()
		if ref != nil {
			ref.Cancel()
		}
	}
	mu.Lock()
	defer mu.Unlock()
	return finalErr
}

func rpcErrorToCLI(workerID string, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*cli.Error](err); ok {
		return err
	}
	mapped := cli.FromError(inBandError(err))
	if strings.TrimSpace(mapped.Message) == "" {
		mapped.Message = fmt.Sprintf("worker %s search stream failed", workerID)
	}
	return mapped
}

// collectWorkerSearch executes one streaming WorkerSearchService call and returns
// its hits, final SearchStreamEnd, and optional error.
func collectWorkerSearch(
	ctx context.Context,
	peer control.Peer,
	workerID string,
	procedure string,
	req proto.Message,
	onHit func(*leapmuxv1.SearchHit) error,
) workerStreamOutcome {
	out := workerStreamOutcome{workerID: workerID}
	err := streamWorkerSearchEvents(ctx, peer, workerID, procedure, req, func(ev *leapmuxv1.SearchStreamEvent) error {
		switch e := ev.Event.(type) {
		case *leapmuxv1.SearchStreamEvent_Hits:
			for _, h := range e.Hits.GetHits() {
				if h.WorkerId == "" {
					h.WorkerId = workerID
				}
				out.hits = append(out.hits, h)
				if onHit != nil {
					if cbErr := onHit(h); cbErr != nil {
						return cbErr
					}
				}
			}
		case *leapmuxv1.SearchStreamEvent_End:
			out.end = e.End
		}
		return nil
	})
	if err == nil && out.end == nil {
		err = cli.Newf(cli.CodeUnavailable, "worker %s closed search stream before completion", workerID)
	}
	out.err = err
	return out
}

// searchFanoutSpec defines a single-domain federated search request across one
// or more Workers.
type searchFanoutSpec struct {
	domain       leapmuxv1.SearchDomain
	procedure    string
	workerIDs    []string
	sortMode     leapmuxv1.SearchSort
	limit        int
	cursor       string
	activeWS     string
	buildRequest func(workerID string, common *leapmuxv1.SearchCommonQuery) proto.Message
	baseCommon   *leapmuxv1.SearchCommonQuery
	onStreamHit  func(*leapmuxv1.SearchHit) error
}

type workerPageState struct {
	startOffset   int
	returned      int
	hasMore       bool
	failed        bool
	exhaustedIn   bool
	priorCursor   string
	endNextCursor string
}

type searchFanoutResult struct {
	domain       leapmuxv1.SearchDomain
	hits         []*leapmuxv1.SearchHit
	corpusStats  *leapmuxv1.SearchCorpusStats
	nextCursor   string
	hasMore      bool
	complete     bool
	approximate  bool
	indexWarming bool
	skippedBin   uint32
	skippedLarge uint32
	queried      int
	succeeded    int
	failures     []workerSearchFailure
	warnings     []string
	workerStates map[string]workerPageState
}

// buildCompositeNextCursor computes the next per-Worker composite cursor and
// exhausted-Worker set from the exact number of hits actually consumed per Worker.
func (r *searchFanoutResult) buildCompositeNextCursor(consumedByWorker map[string]int) (cursor string, hasMore bool) {
	if len(r.workerStates) == 0 {
		return "", false
	}
	nextCursors := make(map[string]string, len(r.workerStates))
	var exhausted []string
	anyMore := false
	for wid, st := range r.workerStates {
		if st.exhaustedIn {
			exhausted = append(exhausted, wid)
			continue
		}
		if st.failed {
			if st.priorCursor != "" {
				nextCursors[wid] = st.priorCursor
			}
			continue
		}
		consumed := consumedByWorker[wid]
		if consumed < st.returned || st.hasMore {
			switch {
			case consumed == st.returned && st.hasMore && st.endNextCursor != "":
				nextCursors[wid] = st.endNextCursor
			case consumed == 0 && st.priorCursor != "":
				nextCursors[wid] = st.priorCursor
			default:
				nextCursors[wid] = rank.EncodeWorkerCursor(st.startOffset + consumed)
			}
			anyMore = true
		} else {
			exhausted = append(exhausted, wid)
		}
	}
	if !anyMore {
		return "", false
	}
	return rank.EncodeCompositeCursorWithExhausted(nextCursors, exhausted, r.corpusStats), true
}

// executeDomainFanout runs a domain search across spec.workerIDs, performing
// the fast stats_only pre-pass when >1 Worker is queried under SEARCH_SORT_BEST
// on an inverted-index domain so page 1 and page 2+ both use identical
// global_corpus_stats.
func executeDomainFanout(ctx context.Context, peer control.Peer, spec searchFanoutSpec) searchFanoutResult {
	res := searchFanoutResult{
		domain:       spec.domain,
		complete:     true,
		queried:      len(spec.workerIDs),
		workerStates: make(map[string]workerPageState, len(spec.workerIDs)),
	}
	if len(spec.workerIDs) == 0 {
		return res
	}

	workerCursors, exhaustedIn, globalStats, cursorErr := rank.DecodeCompositeCursorWithExhausted(spec.cursor)
	if cursorErr != nil {
		// If caller passed a single-Worker cursor, apply it when querying 1 Worker.
		if len(spec.workerIDs) == 1 {
			if _, wErr := rank.DecodeWorkerCursor(spec.cursor); wErr == nil {
				workerCursors = map[string]string{spec.workerIDs[0]: spec.cursor}
				cursorErr = nil
			}
		}
		if cursorErr != nil {
			res.complete = false
			res.failures = append(res.failures, workerSearchFailure{workerID: spec.workerIDs[0], err: cli.Newf(cli.CodeInvalidArgument, "%s", cursorErr.Error())})
			return res
		}
	}

	var activeWorkers []string
	for _, wid := range spec.workerIDs {
		if exhaustedIn[wid] {
			res.workerStates[wid] = workerPageState{exhaustedIn: true}
			res.succeeded++
			continue
		}
		activeWorkers = append(activeWorkers, wid)
	}
	if len(activeWorkers) == 0 {
		return res
	}

	invertedDomain := spec.domain != leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE
	needStatsPrepass := invertedDomain &&
		len(activeWorkers) > 1 &&
		globalStats == nil &&
		(spec.sortMode == leapmuxv1.SearchSort_SEARCH_SORT_UNSPECIFIED || spec.sortMode == leapmuxv1.SearchSort_SEARCH_SORT_BEST)

	// Step 1: fast stats_only pre-pass for multi-Worker Distributed BM25 on page 1.
	if needStatsPrepass {
		statsList := make([]*leapmuxv1.SearchCorpusStats, len(activeWorkers))
		var wg sync.WaitGroup
		for i, wid := range activeWorkers {
			wg.Add(1)
			go func(idx int, w string) {
				defer wg.Done()
				c := proto.CloneOf(spec.baseCommon)
				c.StatsOnly = true
				c.Limit = 1
				out := collectWorkerSearch(ctx, peer, w, spec.procedure, spec.buildRequest(w, c), nil)
				if out.err == nil && out.end != nil {
					statsList[idx] = out.end.GetCorpusStats()
				}
			}(i, wid)
		}
		wg.Wait()
		globalStats = rank.MergeCorpusStats(statsList)
	}

	// Step 2: parallel fan-out across active Workers.
	outcomes := make([]workerStreamOutcome, len(activeWorkers))
	startOffsets := make([]int, len(activeWorkers))
	var wg sync.WaitGroup
	sem := make(chan struct{}, detailFanoutLimit)
	for i, wid := range activeWorkers {
		if cur, ok := workerCursors[wid]; ok && cur != "" {
			if off, err := rank.DecodeWorkerCursor(cur); err == nil {
				startOffsets[i] = off
			}
		}
		wg.Add(1)
		go func(idx int, w string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			c := proto.CloneOf(spec.baseCommon)
			c.StatsOnly = false
			c.Limit = uint32(min(max(spec.limit, 1), contracts.SearchMaxLimit))
			if cur, ok := workerCursors[w]; ok {
				c.Cursor = cur
			}
			if globalStats != nil {
				c.GlobalCorpusStats = globalStats
			}
			outcomes[idx] = collectWorkerSearch(ctx, peer, w, spec.procedure, spec.buildRequest(w, c), spec.onStreamHit)
		}(i, wid)
	}
	wg.Wait()

	var corpusList []*leapmuxv1.SearchCorpusStats
	for i, out := range outcomes {
		st := workerPageState{
			startOffset: startOffsets[i],
			returned:    len(out.hits),
			priorCursor: workerCursors[out.workerID],
		}
		if out.err != nil {
			if errors.Is(out.err, errStreamCapReached) {
				res.succeeded++
				res.hits = append(res.hits, out.hits...)
				st.hasMore = true
				res.hasMore = true
				res.workerStates[out.workerID] = st
				continue
			}
			st.failed = true
			res.workerStates[out.workerID] = st
			res.complete = false
			res.failures = append(res.failures, workerSearchFailure{workerID: out.workerID, err: out.err})
			res.warnings = append(res.warnings, fmt.Sprintf("worker %s: %v", out.workerID, out.err))
			continue
		}
		res.succeeded++
		res.hits = append(res.hits, out.hits...)
		if out.end != nil {
			if out.end.GetCorpusStats() != nil {
				corpusList = append(corpusList, out.end.GetCorpusStats())
			}
			if !out.end.GetComplete() {
				res.complete = false
			}
			if out.end.GetHasMore() {
				st.hasMore = true
				st.endNextCursor = out.end.GetNextCursor()
				res.hasMore = true
			}
			if out.end.GetApproximate() {
				res.approximate = true
			}
			if out.end.GetIndexWarming() {
				res.indexWarming = true
			}
			if out.end.GetWarning() != "" {
				res.warnings = append(res.warnings, out.end.GetWarning())
			}
			res.skippedBin += out.end.GetSkippedBinaryFiles()
			res.skippedLarge += out.end.GetSkippedLargeFiles()
		}
		res.workerStates[out.workerID] = st
	}

	if globalStats == nil {
		globalStats = rank.MergeCorpusStats(corpusList)
	}
	res.corpusStats = globalStats
	rank.SortHits(res.hits, spec.sortMode, globalStats, time.Now().UnixMilli(), spec.activeWS)

	if spec.limit > 0 && len(res.hits) > spec.limit {
		res.hits = res.hits[:spec.limit]
		res.hasMore = true
	}
	consumed := make(map[string]int, len(activeWorkers))
	for _, h := range res.hits {
		consumed[h.GetWorkerId()]++
	}
	nextCur, more := res.buildCompositeNextCursor(consumed)
	if more {
		res.hasMore = true
		res.nextCursor = nextCur
	}
	slices.Sort(res.warnings)
	return res
}

func procedureForDomain(domain leapmuxv1.SearchDomain) string {
	switch domain {
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT:
		return leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE:
		return leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT:
		return leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_MEMORY:
		return leapmuxv1connect.WorkerSearchServiceSearchMemoryProcedure
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW:
		return leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure
	case leapmuxv1.SearchDomain_SEARCH_DOMAIN_AUTOMATION:
		return leapmuxv1connect.WorkerSearchServiceSearchAutomationsProcedure
	default:
		return ""
	}
}
