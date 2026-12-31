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
		finalErr error
		rawRef   *innerstream.Stream
	)
	finish := func(err error) {
		mu.Lock()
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
		mu.Lock()
		rawRef = raw
		alreadyDone := finalErr != nil
		mu.Unlock()
		if alreadyDone {
			raw.Cancel()
		}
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
		mu.Lock()
		rawRef = raw
		alreadyDone := finalErr != nil
		mu.Unlock()
		if alreadyDone {
			raw.Cancel()
		}
		defer raw.Cancel()

	default:
		return cli.Newf(cli.CodeInternal, "unsupported control peer %T", peer)
	}

	select {
	case <-doneCh:
	case <-ctx.Done():
		mu.Lock()
		ref := rawRef
		mu.Unlock()
		if ref != nil {
			ref.Cancel()
		}
		<-doneCh
	}
	mu.Lock()
	defer mu.Unlock()
	return finalErr
}

func rpcErrorToCLI(workerID string, err error) error {
	if err == nil {
		return nil
	}
	if rpcErr, ok := errors.AsType[*channelwire.RPCError](err); ok {
		return mapRPCError(workerID, rpcErr)
	}
	if _, ok := errors.AsType[*cli.Error](err); ok {
		return err
	}
	return cli.Wrap(cli.CodeUnavailable, err, fmt.Sprintf("worker %s search stream failed", workerID))
}

func mapRPCError(workerID string, rpcErr *channelwire.RPCError) error {
	msg := strings.TrimSpace(rpcErr.Message)
	if msg == "" {
		msg = fmt.Sprintf("worker %s returned error code %d", workerID, rpcErr.Code)
	}
	switch rpcErr.Code {
	case 3: // InvalidArgument
		return cli.Newf(cli.CodeInvalidArgument, "%s", msg)
	case 4: // DeadlineExceeded
		return cli.Newf(cli.CodeUnavailable, "%s", msg)
	case 5: // NotFound
		return cli.Newf(cli.CodeNotFound, "%s", msg)
	case 7: // PermissionDenied
		return cli.Newf(cli.CodePermissionDenied, "%s", msg)
	case 9: // FailedPrecondition
		return cli.Newf(cli.CodeConflict, "%s", msg)
	case 14: // Unavailable
		return cli.Newf(cli.CodeUnavailable, "%s", msg)
	default:
		return cli.Newf(cli.CodeInternal, "%s", msg)
	}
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

type searchFanoutResult struct {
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
}

// executeDomainFanout runs a domain search across spec.workerIDs, performing
// the fast stats_only pre-pass when >1 Worker is queried under SEARCH_SORT_BEST
// on an inverted-index domain so page 1 and page 2+ both use identical
// global_corpus_stats.
func executeDomainFanout(ctx context.Context, peer control.Peer, spec searchFanoutSpec) searchFanoutResult {
	res := searchFanoutResult{
		complete: true,
		queried:  len(spec.workerIDs),
	}
	if len(spec.workerIDs) == 0 {
		return res
	}

	workerCursors, globalStats, cursorErr := rank.DecodeCompositeCursor(spec.cursor)
	if cursorErr != nil {
		// If caller passed a single-Worker cursor, apply it when querying 1 Worker.
		if len(spec.workerIDs) == 1 {
			workerCursors = map[string]string{spec.workerIDs[0]: spec.cursor}
		} else {
			res.complete = false
			res.failures = append(res.failures, workerSearchFailure{workerID: spec.workerIDs[0], err: cli.Newf(cli.CodeInvalidArgument, "%s", cursorErr.Error())})
			return res
		}
	}

	invertedDomain := spec.domain != leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE
	needStatsPrepass := invertedDomain &&
		len(spec.workerIDs) > 1 &&
		globalStats == nil &&
		(spec.sortMode == leapmuxv1.SearchSort_SEARCH_SORT_UNSPECIFIED || spec.sortMode == leapmuxv1.SearchSort_SEARCH_SORT_BEST)

	// Step 1: fast stats_only pre-pass for multi-Worker Distributed BM25 on page 1.
	if needStatsPrepass {
		statsList := make([]*leapmuxv1.SearchCorpusStats, len(spec.workerIDs))
		var wg sync.WaitGroup
		for i, wid := range spec.workerIDs {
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

	// Step 2: parallel fan-out across target Workers.
	outcomes := make([]workerStreamOutcome, len(spec.workerIDs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, detailFanoutLimit)
	for i, wid := range spec.workerIDs {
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
	nextWorkerCursors := make(map[string]string)
	for _, out := range outcomes {
		if out.err != nil {
			if errors.Is(out.err, errStreamCapReached) {
				res.succeeded++
				res.hits = append(res.hits, out.hits...)
				res.hasMore = true
				continue
			}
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
				res.hasMore = true
			}
			if out.end.GetApproximate() {
				res.approximate = true
			}
			if out.end.GetIndexWarming() {
				res.indexWarming = true
			}
			if out.end.GetNextCursor() != "" {
				nextWorkerCursors[out.workerID] = out.end.GetNextCursor()
			}
			if out.end.GetWarning() != "" {
				res.warnings = append(res.warnings, out.end.GetWarning())
			}
			res.skippedBin += out.end.GetSkippedBinaryFiles()
			res.skippedLarge += out.end.GetSkippedLargeFiles()
		}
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
	if res.hasMore && len(nextWorkerCursors) > 0 {
		res.nextCursor = rank.EncodeCompositeCursor(nextWorkerCursors, globalStats)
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
