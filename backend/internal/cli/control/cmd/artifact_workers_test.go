package cmd

import (
	"context"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

func startSingleArtifactWorker(t *testing.T, worker controlipc.LocalDispatcher) {
	t.Helper()
	startSpawnIPC(t, &recordingHub{workers: onlineWorkers("worker-A")}, worker)
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
}

func startArtifactWorkers(t *testing.T, workers []*leapmuxv1.Worker, local, remote *fakeBrowserWorker) {
	t.Helper()
	startBrowserIPC(t, &recordingHub{workers: workers}, local, func(r *controlipc.Router) {
		r.CrossWorker = &browserSiblings{workers: map[string]*fakeBrowserWorker{"worker-B": remote}}
		r.ArtifactRelayRefusal = func(context.Context, channel.Caller) *channelwire.RPCError { return nil }
	})
}

func catalogGroup(id, updated string) *leapmuxv1.ArtifactCatalogEntry {
	return &leapmuxv1.ArtifactCatalogEntry{Item: &leapmuxv1.ArtifactCatalogEntry_Group{
		Group: &leapmuxv1.ArtifactGroupSummary{GroupId: id, Title: id, UpdatedAt: updated},
	}}
}

func TestArtifactCLIOnlineCatalog(t *testing.T) {
	local, remote := &fakeBrowserWorker{}, &fakeBrowserWorker{}
	workers := append(onlineWorkers("worker-B", "worker-A"), &leapmuxv1.Worker{Id: "offline"})
	startArtifactWorkers(t, workers, local, remote)
	t.Setenv("LEAPMUX_SSH", "ambient")
	const latest = "2026-01-02T00:00:00.000Z"
	const earlier = "2026-01-01T00:00:00.000Z"
	local.setAnswer(groupListRPC, answerRPC(func(req *leapmuxv1.ListArtifactsRequest) (proto.Message, error) {
		return &leapmuxv1.ListArtifactsResponse{Entries: []*leapmuxv1.ArtifactCatalogEntry{catalogGroup("a", earlier)}}, nil
	}))
	remote.setAnswer(groupListRPC, answerRPC(func(req *leapmuxv1.ListArtifactsRequest) (proto.Message, error) {
		return &leapmuxv1.ListArtifactsResponse{Entries: []*leapmuxv1.ArtifactCatalogEntry{catalogGroup("b", latest)}}, nil
	}))
	for _, args := range [][]string{{"artifact", "list"}, {"artifact", "group", "list"}} {
		data := runControl(t, append(args, "--limit", "1", "--query", "test", "--all")...).Data(t)
		rows := data["artifacts"].([]any)
		require.Len(t, rows, 1)
		assert.Equal(t, "b", rows[0].(map[string]any)["groupId"])
		assert.Equal(t, "worker-B", rows[0].(map[string]any)["workerId"])
		assert.NotEmpty(t, data["nextCursor"])
	}
	for _, worker := range []*fakeBrowserWorker{local, remote} {
		calls := worker.recorded(groupListRPC)
		require.Len(t, calls, 2)
		req := decodeCall(t, calls[1], &leapmuxv1.ListArtifactsRequest{}).(*leapmuxv1.ListArtifactsRequest)
		assert.True(t, req.GetIncludeHidden())
		assert.Equal(t, "test", req.GetQuery())
		assert.Equal(t, leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_GROUPS_ONLY, req.GetMode())
	}
	both := runControlText(t, "artifact", "list", "--quiet")
	require.Zero(t, both.Code, both.Stderr)
	assert.Empty(t, both.Stderr)
	assert.Equal(t, "b\na\n", both.Stdout)
	explicit := runControlText(t, "artifact", "list", "--worker", "worker-A", "--quiet")
	require.Zero(t, explicit.Code, explicit.Stderr)
	assert.Equal(t, "a\n", explicit.Stdout)
	assert.Len(t, remote.recorded(groupListRPC), 3)
}

func TestArtifactCLIOnlineReadAndHide(t *testing.T) {
	local, remote := &fakeBrowserWorker{}, &fakeBrowserWorker{}
	startArtifactWorkers(t, onlineWorkers("worker-A", "worker-B"), local, remote)
	const history = leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure
	const get = leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure
	const hide = leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure
	local.setAnswer(history, func([]byte) (proto.Message, error) { return nil, connect.NewError(connect.CodeNotFound, "missing") })
	head := &leapmuxv1.ListArtifactRevisionsResponse{Revisions: []*leapmuxv1.ArtifactRevisionView{
		fakeArtifactView("a1", "r2", 2, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, "", "Plan", "", 4, nil),
	}}
	found := func([]byte) (proto.Message, error) { return head, nil }
	remote.setAnswer(history, found)
	remote.setAnswer(get, answerRPC(func(req *leapmuxv1.GetArtifactRequest) (proto.Message, error) {
		return &leapmuxv1.GetArtifactResponse{View: artifactReadView(req.Address, 4), Representation: req.GetRepresentation(), TotalSize: 4, Chunk: []byte("data")}, nil
	}))
	remote.setAnswer(hide, func([]byte) (proto.Message, error) { return &leapmuxv1.HideArtifactResponse{}, nil })
	got := runControlText(t, "artifact", "get", "a1")
	require.Zero(t, got.Code, got.Stderr)
	assert.Equal(t, "data", got.Stdout)
	got = runControlText(t, "artifact", "get", "a1", "--revision", "r1", "--source-message", "msg")
	require.Zero(t, got.Code, got.Stderr)
	requests := remote.recorded(get)
	require.Len(t, requests, 2)
	for i, rev := range []string{"r2", "r1"} {
		addr := decodeCall(t, requests[i], &leapmuxv1.GetArtifactRequest{}).(*leapmuxv1.GetArtifactRequest).GetAddress()
		assert.Equal(t, rev, addr.GetRef().GetRevisionId())
		if i == 1 {
			assert.Equal(t, "msg", addr.GetSource().GetMessageId())
		}
	}
	require.Zero(t, runControlText(t, "artifact", "hide", "a1").Code)
	local.setAnswer(history, found)
	runControl(t, "artifact", "hide", "a1").requireFailure(t, cli.CodeAmbiguousTarget)
	runControl(t, "artifact", "get", "a1").requireFailure(t, cli.CodeAmbiguousTarget)
	assert.Len(t, remote.recorded(hide), 1)
	assert.Empty(t, local.recorded(hide))
	assert.Len(t, remote.recorded(get), 2)
	assert.Empty(t, local.recorded(get))
}

func TestArtifactCLIOnlineGroupOperations(t *testing.T) {
	local, remote := &fakeBrowserWorker{}, &fakeBrowserWorker{}
	startArtifactWorkers(t, onlineWorkers("worker-A", "worker-B"), local, remote)
	missing := func([]byte) (proto.Message, error) {
		return nil, connect.NewError(connect.CodeNotFound, "group not found")
	}
	local.setAnswer(groupTreeRPC, missing)
	remote.setAnswer(groupTreeRPC, answerRPC(func(req *leapmuxv1.GetArtifactGroupTreeRequest) (proto.Message, error) {
		if req.GetAddress().GetRef().GetGroupId() != "g" {
			return missing(nil)
		}
		return groupTree("g", 1, 0, false, false, artifactNode("plan.md", "a")), nil
	}))
	remote.setAnswer(groupArchiveRPC, func([]byte) (proto.Message, error) {
		return &leapmuxv1.GetArtifactGroupArchiveResponse{ArchiveEtag: "etag", TotalSize: 3, Chunk: []byte("zip")}, nil
	})
	remote.setAnswer(groupUpdateRPC, func([]byte) (proto.Message, error) {
		return &leapmuxv1.ArtifactGroupSummary{GroupId: "g", Title: "New"}, nil
	})
	remote.setAnswer(leapmuxv1connect.WorkerArtifactServiceUnhideArtifactGroupProcedure, func([]byte) (proto.Message, error) { return &leapmuxv1.UnhideArtifactGroupResponse{}, nil })
	children := runControl(t, "artifact", "group", "list", "--parent", "g", "--all").Data(t)["artifacts"].([]any)
	require.Len(t, children, 1)
	assert.Equal(t, "worker-B", children[0].(map[string]any)["workerId"])
	assert.Equal(t, "a", children[0].(map[string]any)["artifactId"])
	assert.Equal(t, "zip", runControlText(t, "artifact", "group", "get", "g", "--output", "-").Stdout)
	runControl(t, "artifact", "group", "revise", "g", "--title", "New").Data(t)
	runControl(t, "artifact", "group", "hide", "g", "--undo").Data(t)
	runControl(t, "artifact", "group", "get", "absent").requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, []string{groupTreeRPC, groupTreeRPC, groupTreeRPC, groupTreeRPC, groupTreeRPC}, local.methods())
	assert.Len(t, remote.recorded(groupTreeRPC), 5)
	assert.Len(t, remote.recorded(groupUpdateRPC), 1)
	assert.Len(t, remote.recorded(leapmuxv1connect.WorkerArtifactServiceUnhideArtifactGroupProcedure), 1)
}

func TestArtifactCLIOnlinePartialResults(t *testing.T) {
	local, remote := &fakeBrowserWorker{}, &fakeBrowserWorker{}
	startArtifactWorkers(t, onlineWorkers("worker-A", "worker-B"), local, remote)
	unavailable := func([]byte) (proto.Message, error) {
		return nil, connect.NewError(connect.CodeUnavailable, "lost connection")
	}
	local.setAnswer(groupTreeRPC, unavailable)
	local.setAnswer(groupListRPC, unavailable)
	remote.setAnswer(groupListRPC, func([]byte) (proto.Message, error) {
		return &leapmuxv1.ListArtifactsResponse{
			Entries: []*leapmuxv1.ArtifactCatalogEntry{catalogGroup("g", "2026-01-02T00:00:00.000Z")},
		}, nil
	})
	remote.setAnswer(groupTreeRPC, func([]byte) (proto.Message, error) {
		return groupTree("g", 1, 0, false, false, artifactNode("plan.md", "a")), nil
	})
	got := runControlText(t, "artifact", "group", "get", "g")
	require.Zero(t, got.Code, got.Stderr)
	assert.Contains(t, got.Stderr, "worker-A")
	assert.Contains(t, got.Stdout, "plan.md")
	got = runControlText(t, "artifact", "list", "--quiet")
	require.Zero(t, got.Code, got.Stderr)
	assert.Contains(t, got.Stderr, "worker-A")
	assert.Equal(t, "g\n", got.Stdout)
	failure := runControl(t, "artifact", "group", "hide", "g").requireFailure(t, cli.CodeUnavailable)
	assert.Contains(t, failure.Hints[0], "--worker worker-B")
	assert.Empty(t, remote.recorded(leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure))
	remote.setAnswer(groupListRPC, unavailable)
	runControl(t, "artifact", "list").requireFailure(t, cli.CodeUnavailable)
}

func TestArtifactCLIOnlineEmptyAndInvalidLimits(t *testing.T) {
	local := &fakeBrowserWorker{}
	startArtifactWorkers(t, workerRows("worker-A"), local, &fakeBrowserWorker{})
	assert.Empty(t, runControl(t, "artifact", "list").Data(t)["artifacts"])
	runControl(t, "artifact", "get", "missing").requireFailure(t, cli.CodeWorkerOffline)
	for _, limit := range []string{"0", "101", "-1", "4294967296"} {
		assert.Equal(t, int(cli.ExitUsage), runControlText(t, "artifact", "list", "--limit", limit).Code, limit)
	}
	assert.Empty(t, local.methods())
}

func TestArtifactCLIOnlinePageEndsAtFirstIncompleteWorker(t *testing.T) {
	t.Parallel()
	const date = "2026-01-01T00:00:00.000Z"
	result := artifactCLIListResult{Artifacts: []artifactCLIListEntry{
		{WorkerID: "worker-B", UpdatedAt: date, ArtifactID: "other"},
		{WorkerID: "worker-A", UpdatedAt: date, ArtifactID: "first"},
		{WorkerID: "worker-A", UpdatedAt: date, GroupID: "last", workerHasMore: true},
	}}
	result.mergePages(10)
	require.Len(t, result.Artifacts, 2)
	assert.Equal(t, []string{"first", "last"}, result.QuietLines())
	assert.Equal(t, artifact.CatalogCursor{CreatedAt: date, WorkerID: "worker-A", ID: "last", KindRank: artifact.CatalogRankGroup}.Encode(), result.NextCursor)
}

func TestArtifactCLIOnlineReadDistinguishesMissingFromUnavailable(t *testing.T) {
	local, remote := &fakeBrowserWorker{}, &fakeBrowserWorker{}
	startArtifactWorkers(t, onlineWorkers("worker-A", "worker-B"), local, remote)
	local.setAnswer(groupTreeRPC, func([]byte) (proto.Message, error) { return nil, connect.NewError(connect.CodeNotFound, "absent") })
	remote.setAnswer(groupTreeRPC, func([]byte) (proto.Message, error) {
		return nil, connect.NewError(connect.CodePermissionDenied, "access denied")
	})
	runControl(t, "artifact", "group", "get", "g").requireFailure(t, cli.CodePermissionDenied)
	remote.setAnswer(groupTreeRPC, func([]byte) (proto.Message, error) { return groupTree("another-group", 1, 0, false, false), nil })
	result := runControlText(t, "artifact", "group", "get", "g")
	require.NotZero(t, result.Code)
	assert.Contains(t, result.Stderr, "invalid group ID")
}

func TestArtifactCLIOnlineRejectsBrokenPages(t *testing.T) {
	worker := &fakeBrowserWorker{}
	startSingleArtifactWorker(t, worker)
	for _, tc := range []struct {
		page    *leapmuxv1.ListArtifactsResponse
		message string
	}{
		{&leapmuxv1.ListArtifactsResponse{NextCursor: "more"}, "empty artifact page"},
		{&leapmuxv1.ListArtifactsResponse{Entries: []*leapmuxv1.ArtifactCatalogEntry{{Item: &leapmuxv1.ArtifactCatalogEntry_Artifact{Artifact: &leapmuxv1.ArtifactSummary{}}}}}, "artifact in a list of groups"},
	} {
		worker.setAnswer(groupListRPC, func([]byte) (proto.Message, error) { return tc.page, nil })
		res := runControlText(t, "artifact", "group", "list")
		require.NotZero(t, res.Code)
		assert.Contains(t, res.Stderr, tc.message)
	}
}
