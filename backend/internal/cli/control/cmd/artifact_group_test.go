package cmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/artifact"
)

const (
	groupPublishRPC = leapmuxv1connect.WorkerArtifactServicePublishArtifactGroupProcedure
	groupStageRPC   = leapmuxv1connect.WorkerArtifactServiceStageArtifactGroupUploadProcedure
	groupTreeRPC    = leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupTreeProcedure
	groupArchiveRPC = leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupArchiveProcedure
	groupUpdateRPC  = leapmuxv1connect.WorkerArtifactServiceUpdateArtifactGroupProcedure
	groupListRPC    = leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure
)

// answerRPC decodes the request before it calls fn.
func answerRPC[M any, PM interface {
	*M
	proto.Message
}](fn func(PM) (proto.Message, error)) func([]byte) (proto.Message, error) {
	return func(payload []byte) (proto.Message, error) {
		req := PM(new(M))
		if err := proto.Unmarshal(payload, req); err != nil {
			return nil, err
		}
		return fn(req)
	}
}

// fakeGroupWorker accepts group publications, directly or staged, and keeps each
// batch.
type fakeGroupWorker struct {
	*fakeBrowserWorker

	mu        sync.Mutex
	batches   []*leapmuxv1.ArtifactGroupBatch
	staged    []byte
	started   *leapmuxv1.StartArtifactGroupUpload
	chunks    []int
	cancelled []string
	// failAppend refuses the append with this index.
	failAppend int
}

func startGroupIPC(t *testing.T) *fakeGroupWorker {
	t.Helper()
	w := &fakeGroupWorker{failAppend: -1}
	w.fakeBrowserWorker = &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		groupPublishRPC: answerRPC(w.publish),
		groupStageRPC:   answerRPC(w.stage),
	}}
	startSingleArtifactWorker(t, w)
	return w
}

func (w *fakeGroupWorker) publish(req *leapmuxv1.PublishArtifactGroupRequest) (proto.Message, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	batch := req.GetBatch()
	if req.GetStagedTransferId() != "" {
		batch = new(leapmuxv1.ArtifactGroupBatch)
		if err := proto.Unmarshal(w.staged, batch); err != nil {
			return nil, err
		}
	}
	w.batches = append(w.batches, batch)
	response := &leapmuxv1.PublishArtifactGroupResponse{
		Group: &leapmuxv1.ArtifactGroupSummary{
			GroupId: "g1", Title: batch.GetTitle(), ItemCount: uint32(len(batch.GetItems())), SubgroupCount: uint32(len(batch.GetSubgroups())),
			Source: &leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_MessageId{MessageId: "m1"}},
			Origin: &leapmuxv1.ArtifactOrigin{MessageId: "m1", MessageSeq: 7},
		},
		CreatedCount: uint32(len(batch.GetItems())),
	}
	for i, item := range batch.GetItems() {
		response.Items = append(response.Items, &leapmuxv1.PublishedArtifactGroupItem{
			RelativePath: item.GetRelativePath(),
			View:         fakeArtifactView(fmt.Sprintf("a%d", i), fmt.Sprintf("r%d", i), 1, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, "", "", "", 1, nil),
		})
	}
	return response, nil
}

func (w *fakeGroupWorker) stage(req *leapmuxv1.StageArtifactGroupUploadRequest) (proto.Message, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch action := req.GetAction().(type) {
	case *leapmuxv1.StageArtifactGroupUploadRequest_Start:
		w.started, w.staged = action.Start, nil
		return &leapmuxv1.ArtifactGroupUploadProgress{TransferId: "t1"}, nil
	case *leapmuxv1.StageArtifactGroupUploadRequest_Append:
		if len(w.chunks) == w.failAppend {
			return nil, connect.NewError(connect.CodeUnavailable, "the disk is full")
		}
		if action.Append.GetOffset() != uint64(len(w.staged)) {
			return nil, connect.NewError(connect.CodeInvalidArgument, "wrong offset")
		}
		w.staged = append(w.staged, action.Append.GetData()...)
		w.chunks = append(w.chunks, len(action.Append.GetData()))
		return &leapmuxv1.ArtifactGroupUploadProgress{TransferId: "t1", Received: uint64(len(w.staged))}, nil
	default:
		w.cancelled = append(w.cancelled, req.GetCancelTransferId())
		return &leapmuxv1.ArtifactGroupUploadProgress{}, nil
	}
}

func (w *fakeGroupWorker) lastBatch(t *testing.T) *leapmuxv1.ArtifactGroupBatch {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	require.NotEmpty(t, w.batches)
	return w.batches[len(w.batches)-1]
}

func itemPaths(batch *leapmuxv1.ArtifactGroupBatch) []string {
	paths := []string{}
	for _, item := range batch.GetItems() {
		paths = append(paths, item.GetRelativePath())
	}
	return paths
}

func subgroupPaths(batch *leapmuxv1.ArtifactGroupBatch) []string {
	paths := []string{}
	for _, subgroup := range batch.GetSubgroups() {
		paths = append(paths, subgroup.GetRelativePath())
	}
	return paths
}

// writeTree writes files below a new directory. A path that ends with "/" gives an
// empty directory.
func writeTree(t *testing.T, name string, files map[string]string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.Mkdir(root, 0o700))
	for file, content := range files {
		target := filepath.Join(root, filepath.FromSlash(file))
		if strings.HasSuffix(file, "/") {
			require.NoError(t, os.MkdirAll(target, 0o700))
			continue
		}
		require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
		require.NoError(t, os.WriteFile(target, []byte(content), 0o600))
	}
	return root
}

func TestArtifactCLIGroupPublishDirectoryAndManifest(t *testing.T) {
	w := startGroupIPC(t)
	root := writeTree(t, "results", map[string]string{
		"summary.md": "# Summary", "b.csv": "a,b\n1,2\n", "raw.unknown": "data",
		"desktop/step-1.md": "one", "desktop/debug.log": "noise", "mobile/deep/x.md": "x",
		"empty/": "", ".git/config": "secret", "cache/big.bin": "skip",
	})

	t.Run("a directory in a fixed order", func(t *testing.T) {
		result := runControl(t, "artifact", "group", "publish", root, "--exclude", "*.log,cache", "--no-card", "--request-id", "run-1", "--summary", "All steps")
		data := result.Data(t)
		batch := w.lastBatch(t)
		assert.Equal(t, []string{"b.csv", "raw.unknown", "summary.md", "desktop/step-1.md", "mobile/deep/x.md"}, itemPaths(batch), "files first, then directories, each sorted by name")
		assert.Equal(t, []string{"empty"}, subgroupPaths(batch), "an empty directory stays a subgroup")
		assert.Equal(t, "results", batch.GetTitle(), "the directory gives the title")
		assert.Equal(t, "All steps", batch.GetSummary())
		assert.True(t, batch.GetSuppressCard())
		assert.Equal(t, "run-1", batch.GetRequestId())
		assert.False(t, batch.GetAllowEmpty())
		assert.Equal(t, []byte("a,b\n1,2\n"), batch.GetItems()[0].GetSource())
		assert.Equal(t, filepath.Join(root, "b.csv"), mustEvalSymlinks(t, batch.GetItems()[0].GetSourcePath(), root))
		assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED, batch.GetItems()[1].GetKind(), "the Worker selects the kind")
		assert.Equal(t, "g1", data["groupId"])
		assert.Equal(t, "m1", data["messageId"])
		assert.Equal(t, "7", data["seq"])
		items := data["items"].([]any)
		require.Len(t, items, 5)
		assert.Equal(t, "desktop/step-1.md", items[3].(map[string]any)["path"])
		assert.Equal(t, "a3", items[3].(map[string]any)["artifactId"])
	})
	t.Run("a pattern with a slash", func(t *testing.T) {
		result := runControlText(t, "artifact", "group", "publish", root, "--exclude", "desktop/*.log", "--exclude", "mobile/", "--exclude", "cache/", "--quiet")
		require.Zero(t, result.Code, result.Stderr)
		assert.Equal(t, []string{"b.csv", "raw.unknown", "summary.md", "desktop/step-1.md"}, itemPaths(w.lastBatch(t)))
		assert.Equal(t, "g1\n", result.Stdout, "--quiet prints the ID only")

		// The pattern counts from the directory, so it does not match a deeper entry.
		result = runControlText(t, "artifact", "group", "publish", root, "--exclude", "step-1.md/x,deep/x.md,cache")
		require.Zero(t, result.Code, result.Stderr)
		assert.Contains(t, itemPaths(w.lastBatch(t)), "mobile/deep/x.md")
	})
	t.Run("several paths keep their names", func(t *testing.T) {
		result := runControlText(t, "artifact", "group", "publish", filepath.Join(root, "summary.md"), filepath.Join(root, "desktop"), "--exclude", "desktop.log", "--title", "Mixed")
		require.Zero(t, result.Code, result.Stderr)
		assert.Equal(t, []string{"summary.md", "desktop/debug.log", "desktop/step-1.md"}, itemPaths(w.lastBatch(t)))
		assert.Equal(t, "Mixed", w.lastBatch(t).GetTitle())
		assert.NotEmpty(t, w.lastBatch(t).GetRequestId())
		assert.Equal(t, "g1 · Mixed · 3 artifacts (3 new, 0 revised, 0 unchanged) · message m1\n", result.Stdout)
	})
	t.Run("a manifest", func(t *testing.T) {
		manifest := filepath.Join(root, "group.json")
		require.NoError(t, os.WriteFile(manifest, []byte(`{
			"title": "Checkout", "summary": "From the manifest",
			"items": [
				{"file": "raw.unknown", "path": "raw.txt", "kind": "binary", "title": "Raw", "summary": "S", "mediaType": "text/plain", "fileName": "raw-download.txt"},
				{"path": "plan.md", "existingArtifactId": "old-1"}
			],
			"subgroups": [{"path": "desktop", "title": "Desktop", "items": [{"file": "desktop/step-1.md"}],
				"subgroups": [{"path": "later", "summary": "Nothing yet"}]}]
		}`), 0o600))
		result := runControlText(t, "artifact", "group", "publish", "--manifest", manifest, "--summary", "From the flag")
		require.Zero(t, result.Code, result.Stderr)
		batch := w.lastBatch(t)
		assert.Equal(t, "Checkout", batch.GetTitle())
		assert.Equal(t, "From the flag", batch.GetSummary(), "a flag takes priority over the manifest")
		assert.Equal(t, []string{"raw.txt", "plan.md", "desktop/step-1.md"}, itemPaths(batch))
		assert.Equal(t, []string{"desktop", "desktop/later"}, subgroupPaths(batch))
		assert.Equal(t, "Desktop", batch.GetSubgroups()[0].GetTitle())
		raw := batch.GetItems()[0]
		assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, raw.GetKind())
		assert.Equal(t, []string{"Raw", "S", "text/plain", "raw-download.txt"}, []string{raw.GetTitle(), raw.GetSummary(), raw.GetMediaType(), raw.GetFileName()})
		assert.Equal(t, "old-1", batch.GetItems()[1].GetExistingArtifactId())
		assert.Empty(t, batch.GetItems()[1].GetSource())
	})
	t.Run("a manifest from standard input", func(t *testing.T) {
		t.Chdir(root)
		result := runControlIn(t, `{"title":"Piped","items":[{"file":"summary.md"}]}`, "artifact", "group", "publish", "--manifest", "-")
		require.Zero(t, result.Code, result.Stderr)
		assert.Equal(t, []string{"summary.md"}, itemPaths(w.lastBatch(t)))
	})
	assert.Empty(t, w.recorded(groupStageRPC), "a small batch needs no staged transfer")
}

// mustEvalSymlinks returns path below the unresolved root, because a temporary
// directory can itself stand behind a symbolic link.
func mustEvalSymlinks(t *testing.T, path, root string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	relative, err := filepath.Rel(resolved, path)
	require.NoError(t, err)
	return filepath.Join(root, relative)
}

func TestArtifactCLIGroupPublishRefusesInvalidInputBeforeRPC(t *testing.T) {
	w := startGroupIPC(t)
	good := writeTree(t, "good", map[string]string{"a.md": "a"})
	manifest := func(t *testing.T, text string) []string {
		file := filepath.Join(t.TempDir(), "group.json")
		require.NoError(t, os.WriteFile(file, []byte(text), 0o600))
		return []string{"--title", "T", "--manifest", file}
	}
	oversized := writeTree(t, "large", map[string]string{"big.bin": ""})
	require.NoError(t, os.Truncate(filepath.Join(oversized, "big.bin"), contracts.MaxArtifactSourceBytes+1))
	batch := writeTree(t, "batch", nil)
	for i := range contracts.MaxArtifactGroupBatchBytes/contracts.MaxArtifactSourceBytes + 1 {
		file := filepath.Join(batch, fmt.Sprintf("%d.bin", i))
		require.NoError(t, os.WriteFile(file, nil, 0o600))
		require.NoError(t, os.Truncate(file, contracts.MaxArtifactSourceBytes))
	}
	many := writeTree(t, "many", nil)
	for i := range contracts.MaxArtifactGroupItems + 1 {
		require.NoError(t, os.WriteFile(filepath.Join(many, fmt.Sprintf("%d.txt", i)), []byte("x"), 0o600))
	}

	for name, tc := range map[string]struct {
		args    []string
		message string
	}{
		"no input":                     {[]string{"--title", "T"}, "specify the paths to publish, --manifest, or --artifact"},
		"an absent path":               {[]string{filepath.Join(good, "absent")}, "read group input"},
		"a blank path":                 {[]string{" ", "--title", "T"}, "non-empty path"},
		"an absent manifest":           {[]string{"--manifest", filepath.Join(good, "absent.json")}, "read manifest"},
		"a directory as a file":        {manifest(t, `{"items":[{"path":"a","file":"."}]}`), "is not a regular file"},
		"an oversized file":            {[]string{oversized}, "big.bin exceeds the size limit"},
		"an oversized batch":           {[]string{batch}, "one publication holds at most"},
		"too many files":               {[]string{many}, "at most 200 artifacts"},
		"an empty file":                {[]string{writeTree(t, "zero", map[string]string{"zero.md": ""})}, "zero.md is empty"},
		"an empty directory":           {[]string{writeTree(t, "none", nil)}, "holds no file"},
		"a file without a title":       {[]string{filepath.Join(good, "a.md")}, "specify --title"},
		"a blank title":                {[]string{good, "--title", " "}, "specify --title"},
		"a blank request ID":           {[]string{good, "--request-id", " "}, "--request-id must not be empty"},
		"an invalid pattern":           {[]string{good, "--exclude", "["}, "not a valid pattern"},
		"paths and a manifest":         {append(manifest(t, `{}`), good), "not both"},
		"a pattern and a manifest":     {append(manifest(t, `{}`), "--exclude", "x"), "applies to paths"},
		"an empty manifest":            {manifest(t, `{}`), "holds no file"},
		"an unknown field":             {manifest(t, `{"files":[]}`), "unknown field"},
		"two manifest objects":         {manifest(t, `{}{}`), "one JSON object"},
		"an item without a source":     {manifest(t, `{"items":[{"path":"a.md"}]}`), "existingArtifactId"},
		"an item with two sources":     {manifest(t, `{"items":[{"path":"a.md","file":"a.md","existingArtifactId":"x"}]}`), "existingArtifactId"},
		"an adopted item without path": {manifest(t, `{"items":[{"existingArtifactId":"x"}]}`), `needs a "path"`},
		"a path that leaves the group": {manifest(t, `{"items":[{"path":"../a.md","existingArtifactId":"x"}]}`), `must not contain ".."`},
		"a subgroup that leaves it":    {manifest(t, `{"subgroups":[{"path":"a/../../b"}]}`), `must not contain ".."`},
		"a subgroup without a path":    {manifest(t, `{"subgroups":[{"title":"x"}]}`), `needs a "path"`},
		"an unknown kind":              {manifest(t, `{"items":[{"path":"a","file":"a","kind":"video"}]}`), "unsupported artifact kind"},
		"a path without a parent":      {[]string{good, "--path", "x"}, "--path requires --parent"},
		"a nested path":                {[]string{good, "--parent", "g0", "--path", "x/y"}, "single name without a slash"},
	} {
		t.Run(name, func(t *testing.T) {
			result := runControlText(t, append([]string{"artifact", "group", "publish"}, tc.args...)...)
			require.NotZero(t, result.Code)
			assert.Contains(t, result.Stderr, tc.message)
		})
	}
	t.Run("another Hub, machine, or Worker", func(t *testing.T) {
		for _, command := range [][]string{{"publish", good}, {"revise", "g1", good}, {"create", "--title", "T"}} {
			for _, flag := range []string{"--hub=https://example.invalid", "--ssh=other", "--via-worker=sibling"} {
				result := runControlText(t, append(append([]string{"artifact", "group"}, command...), flag)...)
				require.NotZero(t, result.Code, "%v %s", command, flag)
				assert.Contains(t, result.Stderr, "local control socket", "%v %s", command, flag)
			}
		}
	})
	assert.Empty(t, w.calls, "every refusal happens before the first RPC")
}

// answerHeads gives each artifact ID the file name of its newest version.
func (w *fakeGroupWorker) answerHeads(names map[string]string) {
	w.setAnswer(leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure, answerRPC(func(req *leapmuxv1.ListArtifactRevisionsRequest) (proto.Message, error) {
		id := req.GetAddress().GetRef().GetArtifactId()
		name, exists := names[id]
		if !exists {
			return nil, connect.NewError(connect.CodeNotFound, "artifact not found")
		}
		return &leapmuxv1.ListArtifactRevisionsResponse{Revisions: []*leapmuxv1.ArtifactRevisionView{{Revision: &leapmuxv1.ArtifactRevision{
			Ref: &leapmuxv1.ArtifactRef{ArtifactId: id, RevisionId: "r-" + id}, FileName: name,
		}}}}, nil
	}))
}

func TestArtifactCLIGroupMovesExistingArtifacts(t *testing.T) {
	w := startGroupIPC(t)
	w.answerHeads(map[string]string{"a1": "plan.md", "a2": "plan.md", "a3": ""})
	root := writeTree(t, "shots", map[string]string{"cart.png": "x", "plan.md": "y"})
	existing := func() map[string]string {
		found := map[string]string{}
		for _, item := range w.lastBatch(t).GetItems() {
			if item.GetExistingArtifactId() != "" {
				assert.Empty(t, item.GetSource())
				found[item.GetRelativePath()] = item.GetExistingArtifactId()
			}
		}
		return found
	}

	result := runControlText(t, "artifact", "group", "publish", "--title", "Design", "--artifact", "a1", "--artifact", "a2=mockups/login=1.html", "--artifact", "a3=notes")
	require.Zero(t, result.Code, result.Stderr)
	assert.Equal(t, map[string]string{"plan.md": "a1", "mockups/login=1.html": "a2", "notes": "a3"}, existing(), "only the first = ends the ID")

	require.Zero(t, runControlText(t, "artifact", "group", "revise", "g1", filepath.Join(root, "cart.png"), "--artifact", "a1").Code)
	assert.Equal(t, "g1", w.lastBatch(t).GetTargetGroupId())
	assert.Equal(t, []string{"cart.png", "plan.md"}, itemPaths(w.lastBatch(t)))
	require.Zero(t, runControlText(t, "artifact", "group", "revise", "g1", "--artifact", "a1").Code, "without a path, it is no change of the metadata")

	before := len(w.batches)
	manifest := filepath.Join(t.TempDir(), "group.json")
	require.NoError(t, os.WriteFile(manifest, []byte(`{"items":[{"path":"a","existingArtifactId":"a1"}]}`), 0o600))
	for name, tc := range map[string]struct {
		args    []string
		message string
	}{
		"two artifacts with one name":  {[]string{"--artifact", "a1", "--artifact", "a2"}, "--artifact a2=<path>"},
		"a file with the same name":    {[]string{root, "--artifact", "a1"}, "a file and the artifact a1 have the same path"},
		"an artifact without a name":   {[]string{"--artifact", "a3"}, "--artifact a3=<path>"},
		"an absent artifact":           {[]string{"--artifact", "absent"}, "artifact not found"},
		"no ID":                        {[]string{"--artifact", "=a.md"}, "needs an artifact ID"},
		"an empty path":                {[]string{"--artifact", "a1="}, "needs an artifact ID"},
		"a path that leaves the group": {[]string{"--artifact", "a1=../a.md"}, `must not contain ".."`},
		"a manifest beside it":         {[]string{"--manifest", manifest, "--artifact", "a1"}, "either --artifact or --manifest"},
	} {
		t.Run(name, func(t *testing.T) {
			refused := runControlText(t, append([]string{"artifact", "group", "publish", "--title", "T"}, tc.args...)...)
			require.NotZero(t, refused.Code)
			assert.Contains(t, refused.Stderr, tc.message)
		})
	}
	assert.Len(t, w.batches, before)
}

func TestArtifactCLIGroupPublishChecksSymbolicLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symbolic link needs a privilege on Windows")
	}
	w := startGroupIPC(t)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o600))
	link := func(t *testing.T, target string) string {
		root := writeTree(t, "tree", map[string]string{"real/a.md": "a"})
		require.NoError(t, os.Symlink(target, filepath.Join(root, "link.md")))
		return root
	}

	for name, tc := range map[string]struct{ target, message string }{
		"outside":     {outside, "leaves"},
		"a directory": {"real", "points at a directory"},
		"dangling":    {"absent", "read group input"},
	} {
		t.Run(name, func(t *testing.T) {
			result := runControlText(t, "artifact", "group", "publish", link(t, tc.target))
			require.NotZero(t, result.Code)
			assert.Contains(t, result.Stderr, tc.message)
			assert.Empty(t, w.calls)
		})
	}
	t.Run("inside", func(t *testing.T) {
		result := runControlText(t, "artifact", "group", "publish", link(t, "real/a.md"))
		require.Zero(t, result.Code, result.Stderr)
		assert.Equal(t, []string{"link.md", "real/a.md"}, itemPaths(w.lastBatch(t)))
	})
	t.Run("excluded", func(t *testing.T) {
		result := runControlText(t, "artifact", "group", "publish", link(t, outside), "--exclude", "link.md")
		require.Zero(t, result.Code, result.Stderr)
		assert.Equal(t, []string{"real/a.md"}, itemPaths(w.lastBatch(t)))
	})
}

func TestArtifactCLIGroupPublishStagesALargeBatch(t *testing.T) {
	w := startGroupIPC(t)
	content := strings.Repeat("x", artifact.MaxInlineGroupBatchBytes+10)
	root := writeTree(t, "large", map[string]string{"large.txt": content})

	result := runControlText(t, "artifact", "group", "publish", root)
	require.Zero(t, result.Code, result.Stderr)
	assert.Equal(t, content, string(w.lastBatch(t).GetItems()[0].GetSource()))
	digest := sha256.Sum256(w.staged)
	assert.Equal(t, digest[:], w.started.GetSha256())
	assert.Equal(t, uint64(len(w.staged)), w.started.GetSize())
	require.Len(t, w.chunks, 3)
	assert.Equal(t, []int{artifact.MaxGroupUploadChunkBytes, artifact.MaxGroupUploadChunkBytes}, w.chunks[:2])
	assert.Empty(t, w.cancelled)
	for _, call := range w.recorded(groupStageRPC) {
		assert.Positive(t, call.deadline, "each call has a deadline of its own")
	}

	w.failAppend, w.chunks = 1, nil
	published := len(w.batches)
	result = runControlText(t, "artifact", "group", "publish", root)
	require.NotZero(t, result.Code)
	assert.Contains(t, result.Stderr, "the disk is full")
	assert.Equal(t, []string{"t1"}, w.cancelled, "a failed upload releases its place on the Worker")
	assert.Len(t, w.batches, published)
}

func TestStageArtifactGroupBatchChecksTheAnswersOfTheWorker(t *testing.T) {
	t.Parallel()
	batch := &leapmuxv1.ArtifactGroupBatch{Title: "Site"}
	for name, tc := range map[string]struct {
		transferID string
		received   uint64
		message    string
		cancelled  []string
	}{
		"no transfer ID":   {"", 0, "no transfer ID", nil},
		"a wrong position": {"t1", 1, "invalid upload position", []string{"t1"}},
	} {
		t.Run(name, func(t *testing.T) {
			var cancelled []string
			_, err := stageArtifactGroupBatch(t.Context(), func(_ string, _, resp proto.Message) error {
				progress := resp.(*leapmuxv1.ArtifactGroupUploadProgress)
				progress.TransferId, progress.Received = tc.transferID, tc.received
				return nil
			}, batch, func(_ context.Context, req *leapmuxv1.StageArtifactGroupUploadRequest) {
				cancelled = append(cancelled, req.GetCancelTransferId())
			})
			require.ErrorContains(t, err, tc.message)
			assert.Equal(t, tc.cancelled, cancelled)
		})
	}
}

func TestArtifactCLIGroupReviseTargetsAnotherWorkerOnlyForMetadata(t *testing.T) {
	local, remote := &fakeBrowserWorker{}, &fakeBrowserWorker{}
	startArtifactWorkers(t, onlineWorkers("worker-A", "worker-B"), local, remote)
	remote.setAnswer(groupUpdateRPC, answerRPC(func(req *leapmuxv1.UpdateArtifactGroupRequest) (proto.Message, error) {
		return &leapmuxv1.ArtifactGroupSummary{GroupId: req.GetGroupId(), Title: req.GetTitle()}, nil
	}))
	result := runControlText(t, "artifact", "group", "revise", "g1", "--worker", "worker-B", "--title", "Reviewed")
	require.Zero(t, result.Code, result.Stderr)
	calls := remote.recorded(groupUpdateRPC)
	require.Len(t, calls, 1)
	requireProtoEqual(t, &leapmuxv1.UpdateArtifactGroupRequest{GroupId: "g1", Title: new("Reviewed")},
		decodeCall(t, calls[0], &leapmuxv1.UpdateArtifactGroupRequest{}))

	for _, args := range [][]string{{"folder"}, {"--manifest", "manifest.json"}} {
		result := runControlText(t, append([]string{"artifact", "group", "revise", "g1", "--worker", "worker-B"}, args...)...)
		assert.Equal(t, int(cli.ExitUsage), result.Code)
		assert.Contains(t, result.Stderr, "--worker")
	}
	assert.Empty(t, local.methods())
	assert.Equal(t, []string{groupUpdateRPC}, remote.methods())
}

func TestArtifactCLIGroupReviseAndCreate(t *testing.T) {
	w := startGroupIPC(t)
	root := writeTree(t, "run-2", map[string]string{"a.md": "a"})

	result := runControlText(t, "artifact", "group", "revise", "g1", root, "--prune", "--request-id", "run-2")
	require.Zero(t, result.Code, result.Stderr)
	batch := w.lastBatch(t)
	assert.Equal(t, "g1", batch.GetTargetGroupId())
	assert.True(t, batch.GetPruneMissing())
	assert.Empty(t, batch.GetTitle(), "the name of the directory does not rename the group")
	assert.Equal(t, []string{"a.md"}, itemPaths(batch))

	require.Zero(t, runControlText(t, "artifact", "group", "revise", "g1", root, "--title", "New").Code)
	assert.Equal(t, "New", w.lastBatch(t).GetTitle())
	assert.False(t, w.lastBatch(t).GetPruneMissing())

	t.Run("only the metadata", func(t *testing.T) {
		var updates []*leapmuxv1.UpdateArtifactGroupRequest
		var treeReads int
		w.setAnswer(groupTreeRPC, answerRPC(func(req *leapmuxv1.GetArtifactGroupTreeRequest) (proto.Message, error) {
			treeReads++
			return &leapmuxv1.GetArtifactGroupTreeResponse{Group: &leapmuxv1.ArtifactGroupSummary{GroupId: req.GetAddress().GetRef().GetGroupId(), Title: "Old", Summary: "Old summary"}}, nil
		}))
		w.setAnswer(groupUpdateRPC, answerRPC(func(req *leapmuxv1.UpdateArtifactGroupRequest) (proto.Message, error) {
			updates = append(updates, req)
			title := "Old"
			if req.Title != nil {
				title = req.GetTitle()
			}
			return &leapmuxv1.ArtifactGroupSummary{GroupId: req.GetGroupId(), Title: title}, nil
		}))
		before := len(w.batches)
		require.Zero(t, runControlText(t, "artifact", "group", "revise", "g1", "--title", "Final").Code)
		require.Zero(t, runControlText(t, "artifact", "group", "revise", "g1", "--summary", "").Code)
		assert.Zero(t, treeReads, "partial metadata updates need no pre-read tree RPC")
		require.Len(t, updates, 2)
		assert.Equal(t, "g1", updates[0].GetGroupId())
		require.NotNil(t, updates[0].Title)
		assert.Equal(t, "Final", updates[0].GetTitle())
		assert.Nil(t, updates[0].Summary)
		assert.Equal(t, "g1", updates[1].GetGroupId())
		assert.Nil(t, updates[1].Title)
		require.NotNil(t, updates[1].Summary)
		assert.Equal(t, "", updates[1].GetSummary())
		assert.Len(t, w.batches, before)
		for _, args := range [][]string{{}, {"--prune", "--title", "x"}, {"--no-card", "--title", "x"}, {"--request-id", "x", "--title", "x"}, {"--exclude", "x", "--title", "x"}} {
			refused := runControlText(t, append([]string{"artifact", "group", "revise", "g1"}, args...)...)
			assert.Equal(t, int(cli.ExitUsage), refused.Code, "%v", args)
		}
		assert.Len(t, updates, 2)
	})

	t.Run("create", func(t *testing.T) {
		require.Zero(t, runControlText(t, "artifact", "group", "create", "--title", "Nightly", "--summary", "S").Code)
		batch := w.lastBatch(t)
		assert.True(t, batch.GetAllowEmpty())
		assert.Equal(t, []string{"Nightly", "S", "", ""}, []string{batch.GetTitle(), batch.GetSummary(), batch.GetParentGroupId(), batch.GetSubgroupPath()})
		require.Zero(t, runControlText(t, "artifact", "group", "create", "--title", "Mobile", "--parent", "g1", "--path", "mobile", "--no-card").Code)
		batch = w.lastBatch(t)
		assert.Equal(t, []string{"g1", "mobile"}, []string{batch.GetParentGroupId(), batch.GetSubgroupPath()})
		assert.True(t, batch.GetSuppressCard())
		assert.NotZero(t, runControlText(t, "artifact", "group", "create").Code)
		assert.NotZero(t, runControlText(t, "artifact", "group", "create", "--title", "x", "--parent", "").Code)
	})
}

func groupNode(path, id string, items, subgroups uint32, children ...*leapmuxv1.ArtifactGroupNode) *leapmuxv1.ArtifactGroupNode {
	return &leapmuxv1.ArtifactGroupNode{
		RelativePath: path, Children: children,
		Entry: &leapmuxv1.ArtifactGroupNode_Group{Group: &leapmuxv1.ArtifactGroupSummary{GroupId: id, Title: "Title " + id, ItemCount: items, SubgroupCount: subgroups}},
	}
}

func artifactNode(path, id string) *leapmuxv1.ArtifactGroupNode {
	return &leapmuxv1.ArtifactGroupNode{
		RelativePath: path,
		Entry: &leapmuxv1.ArtifactGroupNode_Artifact{Artifact: &leapmuxv1.ArtifactSummary{
			Latest: fakeArtifactView(id, id+"-r2", 2, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, "", "Title "+id, "", 5, nil),
		}},
	}
}

func groupTree(id string, items, subgroups uint32, truncated, directChildrenTruncated bool, nodes ...*leapmuxv1.ArtifactGroupNode) *leapmuxv1.GetArtifactGroupTreeResponse {
	return &leapmuxv1.GetArtifactGroupTreeResponse{
		Group: groupNode("", id, items, subgroups).GetGroup(), Nodes: nodes,
		Truncated: truncated, DirectChildrenTruncated: directChildrenTruncated,
	}
}

func TestArtifactCLIGroupGetPrintsTheTree(t *testing.T) {
	w := startGroupIPC(t)
	trees := map[string]*leapmuxv1.GetArtifactGroupTreeResponse{
		"whole": groupTree("whole", 2, 1, false, false, artifactNode("a.md", "a"), groupNode("desktop", "d", 1, 0, artifactNode("desktop/b.md", "b"))),
		// The first reply leaves out the content of s1, and s1 leaves out that of s2.
		"large": groupTree("large", 3, 2, true, false, artifactNode("a.md", "a"), groupNode("one", "s1", 2, 1)),
		"s1":    groupTree("s1", 2, 1, true, false, artifactNode("one/b.md", "b"), groupNode("one/two", "s2", 1, 0)),
		"s2":    groupTree("s2", 1, 0, false, false, artifactNode("one/two/c.md", "c")),
		// The reply of lost cannot hold every direct child.
		"lost":   groupTree("lost", 9, 0, true, true, artifactNode("a.md", "a")),
		"nested": groupTree("nested", 5, 1, true, false, groupNode("in", "lost2", 5, 0)),
		"lost2":  groupTree("lost2", 5, 0, true, true, artifactNode("in/a.md", "a")),
	}
	var requests []*leapmuxv1.GetArtifactGroupTreeRequest
	w.setAnswer(groupTreeRPC, answerRPC(func(req *leapmuxv1.GetArtifactGroupTreeRequest) (proto.Message, error) {
		requests = append(requests, req)
		tree := trees[req.GetAddress().GetRef().GetGroupId()]
		if tree == nil {
			return nil, connect.NewError(connect.CodeNotFound, "artifact group not found")
		}
		return tree, nil
	}))

	whole := runControlText(t, "artifact", "group", "get", "whole", "--source-message", "m1")
	require.Zero(t, whole.Code, whole.Stderr)
	assert.Equal(t, "whole · Title whole · 2 artifacts in 1 subgroup · 0 B\n"+
		"  a.md  markdown  v2  5 B  a\n"+
		"  desktop/  1 artifact  d\n"+
		"    b.md  markdown  v2  5 B  b\n", whole.Stdout)
	assert.Empty(t, whole.Stderr)
	require.Len(t, requests, 1)
	assert.Equal(t, "m1", requests[0].GetAddress().GetSource().GetMessageId())
	assert.Zero(t, requests[0].GetMaxDepth())

	requests = nil
	large := runControl(t, "artifact", "group", "get", "large", "--source-tab", "tab-1").Data(t)
	require.Len(t, requests, 3, "each unloaded subgroup takes one request, also at the second level")
	for _, req := range requests[1:] {
		assert.Equal(t, uint32(1), req.GetMaxDepth())
		assert.Equal(t, "tab-1", req.GetAddress().GetSource().GetTabId())
	}
	one := large["entries"].([]any)[1].(map[string]any)
	assert.Equal(t, "group", one["kind"])
	two := one["children"].([]any)[1].(map[string]any)
	assert.Equal(t, "one/two/c.md", two["children"].([]any)[0].(map[string]any)["path"])
	assert.NotContains(t, large, "truncated")

	for _, id := range []string{"lost", "nested"} {
		incomplete := runControlText(t, "artifact", "group", "get", id)
		require.Zero(t, incomplete.Code, incomplete.Stderr)
		assert.Contains(t, incomplete.Stderr, "the list is incomplete", id)
	}

	quiet := runControlText(t, "artifact", "group", "get", "whole", "--quiet")
	assert.Equal(t, "a\nb\n", quiet.Stdout)

	absent := runControl(t, "artifact", "group", "get", "absent").requireFailure(t, cli.CodeNotFound)
	require.NotEmpty(t, absent.Hints)
	assert.Contains(t, absent.Hints[0], "leapmux artifact group list")
}

func TestArtifactCLIGroupGetDownloadsTheArchive(t *testing.T) {
	w := startGroupIPC(t)
	first, second := bytes.Repeat([]byte("old-"), 10), bytes.Repeat([]byte("newer"), 10)
	const chunk = 16
	// serve answers from archives[version], and moves to the next version after
	// changeAfter replies of each version.
	var requests []*leapmuxv1.GetArtifactGroupArchiveRequest
	serve := func(archives [][]byte, changeAfter int) {
		requests = nil
		version, replies := 0, 0
		w.setAnswer(groupArchiveRPC, answerRPC(func(req *leapmuxv1.GetArtifactGroupArchiveRequest) (proto.Message, error) {
			requests = append(requests, req)
			if replies == changeAfter && version+1 < len(archives) {
				version, replies = version+1, 0
			}
			replies++
			data, etag := archives[version], fmt.Sprintf("etag-%d", version)
			if expected := req.GetExpectedArchiveEtag(); expected != "" && expected != etag {
				replies = 0
				return nil, connect.NewError(connect.CodeAborted, "the artifact group changed")
			}
			end := min(int(req.GetOffset())+chunk, len(data))
			return &leapmuxv1.GetArtifactGroupArchiveResponse{FileName: "x.zip", TotalSize: uint64(len(data)), Chunk: data[req.GetOffset():end], ArchiveEtag: etag}, nil
		}))
	}

	t.Run("in chunks", func(t *testing.T) {
		serve([][]byte{first}, 0)
		output := filepath.Join(t.TempDir(), "group.zip")
		result := runControlText(t, "artifact", "group", "get", "g1", "--output", output)
		require.Zero(t, result.Code, result.Stderr)
		data, err := os.ReadFile(output)
		require.NoError(t, err)
		assert.Equal(t, first, data)
		require.Len(t, requests, 3)
		assert.Empty(t, requests[0].GetExpectedArchiveEtag())
		assert.Equal(t, "etag-0", requests[1].GetExpectedArchiveEtag())
		assert.Equal(t, uint64(2*chunk), requests[2].GetOffset())
		for _, call := range w.recorded(groupArchiveRPC) {
			assert.Positive(t, call.deadline)
		}
	})
	t.Run("one change starts the download again", func(t *testing.T) {
		serve([][]byte{first, second}, 2)
		result := runControlText(t, "artifact", "group", "get", "g1", "--output", "-")
		require.Zero(t, result.Code, result.Stderr)
		assert.Equal(t, string(second), result.Stdout, "no byte of the first archive reaches the output")
	})
	t.Run("a second change fails", func(t *testing.T) {
		serve([][]byte{first, second, first, second, first}, 1)
		output := filepath.Join(t.TempDir(), "group.zip")
		require.NoError(t, os.WriteFile(output, []byte("previous"), 0o600))
		failure := runControl(t, "artifact", "group", "get", "g1", "--output", output).requireFailure(t, cli.CodeConflict)
		assert.Equal(t, "artifact group changed during download; try again", failure.Message)
		assert.Empty(t, failure.Hints)
		data, err := os.ReadFile(output)
		require.NoError(t, err)
		assert.Equal(t, "previous", string(data))
	})
	t.Run("an invalid reply", func(t *testing.T) {
		for name, response := range map[string]*leapmuxv1.GetArtifactGroupArchiveResponse{
			"an empty chunk":      {TotalSize: 5, ArchiveEtag: "e"},
			"too many bytes":      {TotalSize: 1, ArchiveEtag: "e", Chunk: []byte("abc")},
			"no etag":             {TotalSize: 3, Chunk: []byte("abc")},
			"total size past cap": {TotalSize: maxArtifactGroupArchiveBytes + 1, ArchiveEtag: "e", Chunk: []byte("abc")},
		} {
			w.setAnswer(groupArchiveRPC, func([]byte) (proto.Message, error) { return response, nil })
			result := runControlText(t, "artifact", "group", "get", "g1", "--output", "-")
			require.NotZero(t, result.Code, name)
			assert.Contains(t, result.Stderr, "invalid archive range", name)
			assert.Empty(t, result.Stdout, name)
		}
	})
	t.Run("a file in the LeapMux directory stays out of Git", func(t *testing.T) {
		serve([][]byte{first}, 0)
		repo := testutil.NewGitRepo(t)
		require.NoError(t, os.MkdirAll(filepath.Join(repo, ".leapmux", "tmp"), 0o700))
		result := runControlText(t, "artifact", "group", "get", "g1", "--output", filepath.Join(repo, ".leapmux", "tmp", "group.zip"))
		require.Zero(t, result.Code, result.Stderr)
		exclude, err := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
		require.NoError(t, err)
		assert.Contains(t, string(exclude), ".leapmux")
	})
	assert.Equal(t, int(cli.ExitUsage), runControlText(t, "artifact", "group", "get", "g1", "--output", "").Code)
}

func TestArtifactCLIGroupListAndHide(t *testing.T) {
	w := startGroupIPC(t)
	groupEntry := func(id string, hidden bool) *leapmuxv1.ArtifactCatalogEntry {
		return &leapmuxv1.ArtifactCatalogEntry{Item: &leapmuxv1.ArtifactCatalogEntry_Group{Group: &leapmuxv1.ArtifactGroupSummary{GroupId: id, Title: "Title " + id, ItemCount: 3, TotalSize: 9, Hidden: hidden}}}
	}
	pages := map[string]*leapmuxv1.ListArtifactsResponse{
		"":   {Entries: []*leapmuxv1.ArtifactCatalogEntry{groupEntry("g1", false), groupEntry("g2", true)}, NextCursor: "p2"},
		"p2": {Entries: []*leapmuxv1.ArtifactCatalogEntry{}},
	}
	var requests []*leapmuxv1.ListArtifactsRequest
	w.setAnswer(groupListRPC, answerRPC(func(req *leapmuxv1.ListArtifactsRequest) (proto.Message, error) {
		requests = append(requests, req)
		return pages[req.GetCursor()], nil
	}))

	full := runControl(t, "artifact", "group", "list", "--worker", "self", "--limit", "2", "--query", "title", "--all").Data(t)
	rows := full["artifacts"].([]any)
	require.Len(t, rows, 2)
	assert.Equal(t, "g1", rows[0].(map[string]any)["groupId"])
	assert.Equal(t, "p2", full["nextCursor"])
	require.Len(t, requests, 1)
	assert.Equal(t, leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_GROUPS_ONLY, requests[0].GetMode())
	assert.True(t, requests[0].GetIncludeHidden())
	assert.Equal(t, "title", requests[0].GetQuery())
	assert.Equal(t, uint32(2), requests[0].GetLimit())

	last := runControlText(t, "artifact", "group", "list", "--worker", "self", "--cursor", "p2")
	assert.Equal(t, "No artifact groups found.\n", last.Stdout)
	for _, limit := range []string{"0", "101"} {
		assert.Equal(t, int(cli.ExitUsage), runControlText(t, "artifact", "group", "list", "--limit", limit).Code, limit)
	}

	w.setAnswer(groupTreeRPC, answerRPC(func(req *leapmuxv1.GetArtifactGroupTreeRequest) (proto.Message, error) {
		assert.Equal(t, uint32(1), req.GetMaxDepth())
		assert.True(t, req.GetAddress().GetSource().GetLibrary())
		return groupTree("g1", 3, 1, false, false, artifactNode("a.md", "a"), groupNode("desktop", "d", 2, 0)), nil
	}))
	children := runControlText(t, "artifact", "group", "list", "--parent", "g1")
	require.Zero(t, children.Code, children.Stderr)
	assert.Contains(t, children.Stdout, "group (2)")
	assert.Contains(t, children.Stdout, "Title a")
	assert.Equal(t, int(cli.ExitUsage), runControlText(t, "artifact", "group", "list", "--parent", "g1", "--query", "x").Code)
	assert.NotZero(t, runControlText(t, "artifact", "group", "list", "--parent", "").Code)
	w.setAnswer(groupTreeRPC, answerRPC(func(*leapmuxv1.GetArtifactGroupTreeRequest) (proto.Message, error) {
		return groupTree("g1", 3, 0, true, true, artifactNode("a.md", "a")), nil
	}))
	shortened := runControlText(t, "artifact", "group", "list", "--parent", "g1")
	require.Zero(t, shortened.Code, shortened.Stderr)
	assert.Contains(t, shortened.Stderr, "the list is incomplete")
	assert.NotContains(t, shortened.Stdout, "incomplete", "a warning never reaches the table")

	var calls []string
	w.setAnswer(leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure, answerRPC(func(req *leapmuxv1.HideArtifactGroupRequest) (proto.Message, error) {
		calls = append(calls, "hide "+req.GetGroupId())
		return &leapmuxv1.HideArtifactGroupResponse{}, nil
	}))
	w.setAnswer(leapmuxv1connect.WorkerArtifactServiceUnhideArtifactGroupProcedure, answerRPC(func(req *leapmuxv1.UnhideArtifactGroupRequest) (proto.Message, error) {
		calls = append(calls, "unhide "+req.GetGroupId())
		return &leapmuxv1.UnhideArtifactGroupResponse{}, nil
	}))
	assert.Equal(t, "Hidden g1 from the Artifacts Library.\n", runControlText(t, "artifact", "group", "hide", "g1").Stdout)
	assert.Equal(t, "Restored g1 to the Artifacts Library.\n", runControlText(t, "artifact", "group", "hide", "g1", "--undo").Stdout)
	assert.Equal(t, []string{"hide g1", "unhide g1"}, calls)
	assert.Equal(t, "g1\n", runControlText(t, "artifact", "group", "hide", "g1", "--quiet").Stdout)
	w.setAnswer(leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure, func([]byte) (proto.Message, error) {
		return nil, connect.NewError(connect.CodeNotFound, "artifact source or revision was not found")
	})
	absent := runControlText(t, "artifact", "group", "hide", "gone")
	assert.NotZero(t, absent.Code)
	assert.Contains(t, absent.Stderr, "leapmux artifact group list", "the hint leads to the IDs of the groups")
	assert.NotZero(t, runControlText(t, "artifact", "group", "hide", "").Code)
}

func TestArtifactGroupParentFlagCompletesNoAgent(t *testing.T) {
	t.Parallel()
	root := NewCommand()
	for _, command := range []string{"publish", "create", "list"} {
		cmd, _, err := root.Find([]string{"artifact", "group", command})
		require.NoError(t, err)
		_, registered := cmd.GetFlagCompletionFunc("parent")
		assert.False(t, registered, command)
	}
}

func TestArtifactCLIGroupGetParallelBFSPreservesOrderAndPropagatesError(t *testing.T) {
	// Not parallel because startGroupIPC calls t.Setenv.
	w := startGroupIPC(t)

	subgroups := make([]*leapmuxv1.ArtifactGroupNode, 0, 6)
	for i := range 6 {
		name := fmt.Sprintf("sub-%02d", i)
		subgroups = append(subgroups, groupNode(name, name, 1, 0))
	}
	w.setAnswer(groupTreeRPC, answerRPC(func(req *leapmuxv1.GetArtifactGroupTreeRequest) (proto.Message, error) {
		id := req.GetAddress().GetRef().GetGroupId()
		if id == "root" {
			return groupTree("root", 6, 6, true, false, subgroups...), nil
		}
		return groupTree(id, 1, 0, false, false, artifactNode(id+"/item.md", id+"-art")), nil
	}))
	res := runControl(t, "artifact", "group", "get", "root")
	require.Zero(t, res.Code, res.Stderr)
	entries, ok := res.Data(t)["entries"].([]any)
	require.True(t, ok)
	require.Len(t, entries, 6)
	for i := range 6 {
		entry := entries[i].(map[string]any)
		assert.Equal(t, fmt.Sprintf("sub-%02d", i), entry["path"])
		children := entry["children"].([]any)
		require.Len(t, children, 1)
		assert.Equal(t, fmt.Sprintf("sub-%02d/item.md", i), children[0].(map[string]any)["path"])
	}

	// An error on one parallel subgroup fetch fails the whole command cleanly.
	w.setAnswer(groupTreeRPC, answerRPC(func(req *leapmuxv1.GetArtifactGroupTreeRequest) (proto.Message, error) {
		id := req.GetAddress().GetRef().GetGroupId()
		if id == "root" {
			return groupTree("root", 6, 6, true, false, subgroups...), nil
		}
		if id == "sub-03" {
			return nil, connect.NewError(connect.CodeInternal, "subgroup boom")
		}
		return groupTree(id, 1, 0, false, false, artifactNode(id+"/item.md", id+"-art")), nil
	}))
	failed := runControlText(t, "artifact", "group", "get", "root")
	assert.NotZero(t, failed.Code)
	assert.Contains(t, failed.Stderr, "subgroup boom")
}
