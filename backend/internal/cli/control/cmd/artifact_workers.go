package cmd

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/artifact"
)

// Each call has its own deadline so a large transfer can span many calls.
type artifactCall func(method string, req, resp proto.Message) error

// An explicit target selects one library. A tab, saved context or SSH
// environment variable does not restrict a search.
func artifactWorkers(parent *session) ([]*leapmuxv1.Worker, error) {
	// Give discovery its own deadline. A slow Worker must not use up
	// the time for other Workers that have yet to start their calls.
	s := parent.timed()
	defer s.Close()
	if s.hasActiveWorkerFilter() {
		id, err := s.workerScope()
		if err != nil {
			return nil, err
		}
		return []*leapmuxv1.Worker{{Id: id, Online: true}}, nil
	}
	workers, err := listAllWorkers(s.ctx, s.c)
	if err != nil {
		return nil, err
	}
	workers = slices.DeleteFunc(workers, func(w *leapmuxv1.Worker) bool { return !w.GetOnline() || w.GetId() == "" })
	slices.SortFunc(workers, func(a, b *leapmuxv1.Worker) int { return strings.Compare(a.GetId(), b.GetId()) })
	return workers, nil
}

type artifactWorkerResult[T any] struct {
	workerID string
	value    T
	err      error
}

// Keep results in Worker ID order so errors and ties never depend on which
// Worker answers first.
func queryArtifactWorkers[T any](s *session, workers []*leapmuxv1.Worker, query func(artifactCall) (T, error)) []artifactWorkerResult[T] {
	results := make([]artifactWorkerResult[T], len(workers))
	opts := workerProbeOptions{contextForWorker: workerProbeTimeout(defaultInnerRPCTimeout)}
	probeOnlineWorkers(s.ctx, s.c, workers, opts, func(ctx context.Context, i int, w *leapmuxv1.Worker, call workerCall, err error) {
		result := &results[i]
		result.workerID, result.err = w.GetId(), err
		if err == nil {
			result.value, result.err = query(func(method string, req, resp proto.Message) error { return call.Call(ctx, method, req, resp) })
		}
	})
	return results
}

func warnArtifactWorkers(inv *cli.Invocation, failures []workerSearchFailure) error {
	for _, f := range failures {
		if err := inv.Printer.Notice("warning: skipped Worker %s: %s", f.workerID, cli.FromError(f.err).Message); err != nil {
			return err
		}
	}
	return nil
}

// Resolve the full ID with read-only calls. A mutation and every chunk of a
// download go to exactly one Worker. A single target needs no preliminary call.
func withArtifactTarget[T any](inv *cli.Invocation, id string, probe func(artifactCall) (T, error), use func(string, artifactCall, T) error) error {
	s, err := openStreamSession(inv)
	if err != nil {
		return err
	}
	defer s.Close()
	workers, err := artifactWorkers(s)
	if err != nil {
		return err
	}
	if len(workers) == 0 {
		return cli.Newf(cli.CodeWorkerOffline, "no Workers are online")
	}
	match := artifactWorkerResult[T]{workerID: workers[0].GetId()}
	if len(workers) > 1 {
		match, err = selectArtifactWorker(inv, id, queryArtifactWorkers(s, workers, probe))
		if err != nil {
			return err
		}
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	openCtx, cancel := rpcDeadline(s.ctx)
	defer cancel()
	err = withWorkerChannel(openCtx, s.c, match.workerID, func(w workerCall) error {
		call := func(method string, req, resp proto.Message) error {
			ctx, cancel := rpcDeadline(s.ctx)
			defer cancel()
			return w.Call(ctx, method, req, resp)
		}
		return use(match.workerID, call, match.value)
	})
	if err != nil {
		return err
	}
	return s.ctx.Err()
}

// Only an in-band NotFound rules a Worker out. A channel that failed
// to open tells us nothing about the library on that Worker.
func selectArtifactWorker[T any](inv *cli.Invocation, id string, results []artifactWorkerResult[T]) (artifactWorkerResult[T], error) {
	var match artifactWorkerResult[T]
	var candidates []cli.Candidate
	var failures []workerSearchFailure
	for _, result := range results {
		if result.err == nil {
			match = result
			candidates = append(candidates, cli.Candidate{Kind: "worker", ID: result.workerID})
			continue
		}
		if rpc, ok := errors.AsType[*codedRPCError](result.err); ok && rpc.Code == stageRPCError && connect.CodeOf(rpc) == connect.CodeNotFound {
			continue
		}
		failures = append(failures, workerSearchFailure{workerID: result.workerID, err: result.err})
	}
	switch len(candidates) {
	case 0:
		if len(failures) > 0 {
			return match, failures[0].err
		}
		return match, results[0].err
	case 1:
		if len(failures) > 0 && cli.IsMutating(inv.Command) {
			f := failures[0]
			return match, cli.Newf(cli.CodeUnavailable, "could not check Worker %s: %s", f.workerID, cli.FromError(f.err).Message).
				WithHint("use --worker %s to change the match on that Worker", match.workerID)
		}
		return match, warnArtifactWorkers(inv, failures)
	default:
		err := cli.Newf(cli.CodeAmbiguousTarget, "ID %q matches items on multiple Workers", id).WithHint("select one with --worker")
		err.Candidates = candidates
		return match, err
	}
}

func withArtifactWorker(inv *cli.Invocation, address *leapmuxv1.ArtifactAddress, fn func(artifactCall) error) error {
	id := address.GetRef().GetArtifactId()
	err := withArtifactTarget(inv, id, func(call artifactCall) (string, error) {
		head, err := resolveArtifactHeadRevision(call, address)
		if err != nil {
			return "", err
		}
		return head.GetRef().GetRevisionId(), nil
	}, func(_ string, call artifactCall, head string) error {
		if address.Ref.RevisionId == "" {
			address.Ref.RevisionId = head
		}
		return fn(call)
	})
	return artifactHintError(inv, err)
}

func withArtifactGroupWorker(inv *cli.Invocation, request *leapmuxv1.GetArtifactGroupTreeRequest, fn func(string, artifactCall, *leapmuxv1.GetArtifactGroupTreeResponse) error) error {
	id := request.GetAddress().GetRef().GetGroupId()
	if id == "" {
		return cli.Usagef("specify an artifact group ID")
	}
	return withArtifactTarget(inv, id, func(call artifactCall) (*leapmuxv1.GetArtifactGroupTreeResponse, error) {
		var tree leapmuxv1.GetArtifactGroupTreeResponse
		if err := call(leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupTreeProcedure, request, &tree); err != nil {
			return nil, err
		}
		if tree.GetGroup().GetGroupId() != id {
			return nil, errors.New("the Worker returned an invalid group ID")
		}
		return &tree, nil
	}, fn)
}

func listArtifactCatalog(inv *cli.Invocation, req *leapmuxv1.ListArtifactsRequest, empty string) (artifactCLIListResult, error) {
	out := artifactCLIListResult{Artifacts: []artifactCLIListEntry{}, empty: empty}
	if req.Limit < 1 || req.Limit > 100 {
		return out, cli.Usagef("--limit must be between 1 and 100")
	}
	s, err := openStreamSession(inv)
	if err != nil {
		return out, err
	}
	defer s.Close()
	workers, err := artifactWorkers(s)
	if err != nil {
		return out, err
	}
	results := queryArtifactWorkers(s, workers, func(call artifactCall) (*leapmuxv1.ListArtifactsResponse, error) {
		var page leapmuxv1.ListArtifactsResponse
		if err := call(leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, req, &page); err != nil {
			return nil, err
		}
		if len(page.GetEntries()) == 0 && page.GetNextCursor() != "" {
			return nil, errors.New("the Worker returned an empty artifact page with a cursor")
		}
		for _, entry := range page.GetEntries() {
			// The CLI lists only the root rows. Release potentially large
			// subtrees before collecting the other Workers' replies.
			entry.MatchingNodes = nil
			if req.Mode == leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_GROUPS_ONLY && entry.GetGroup() == nil {
				return nil, errors.New("the Worker returned an artifact in a list of groups")
			}
		}
		return &page, nil
	})
	if err := s.ctx.Err(); err != nil {
		return out, err
	}
	var failures []workerSearchFailure
	for _, result := range results {
		if result.err != nil {
			failures = append(failures, workerSearchFailure{workerID: result.workerID, err: result.err})
			continue
		}
		for _, entry := range result.value.GetEntries() {
			out.Artifacts = append(out.Artifacts, artifactListEntry(result.workerID, entry))
		}
		if next := result.value.GetNextCursor(); next != "" {
			if s.hasActiveWorkerFilter() {
				out.NextCursor = next
			} else {
				out.Artifacts[len(out.Artifacts)-1].workerHasMore = true
			}
		}
	}
	if len(failures) > 0 && len(failures) == len(results) {
		return out, failures[0].err
	}
	if err := warnArtifactWorkers(inv, failures); err != nil {
		return out, err
	}
	if !s.hasActiveWorkerFilter() {
		out.mergePages(int(req.Limit))
	}
	return out, nil
}

// The Worker formats all timestamps as UTC with millisecond precision.
// Preserve its order for ties within one Worker. If a reply reached its
// byte limit, stop at its last row before an unseen newer row can be lost.
func (r *artifactCLIListResult) mergePages(limit int) {
	slices.SortStableFunc(r.Artifacts, func(a, b artifactCLIListEntry) int {
		return cmp.Or(strings.Compare(b.UpdatedAt, a.UpdatedAt), strings.Compare(a.WorkerID, b.WorkerID))
	})
	end := min(limit, len(r.Artifacts))
	for i, item := range r.Artifacts[:end] {
		if item.workerHasMore {
			end = i + 1
			break
		}
	}
	if end == 0 || end == len(r.Artifacts) && !r.Artifacts[end-1].workerHasMore {
		return
	}
	r.Artifacts = r.Artifacts[:end]
	last := r.Artifacts[end-1]
	cursor := artifact.CatalogCursor{CreatedAt: last.UpdatedAt, WorkerID: last.WorkerID, ID: last.id()}
	if last.GroupID != "" {
		cursor.KindRank = artifact.CatalogRankGroup
	}
	r.NextCursor = cursor.Encode()
}
