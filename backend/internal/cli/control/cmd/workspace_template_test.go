package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

func TestWorkspaceTemplateDirectories(t *testing.T) {
	t.Parallel()
	for _, fields := range []string{"working_dir: ''", "working_dir: null", "working_dir: 42", "scratch: 'true'", "scratch: null", "scratch: true, working_dir: /a", "scratch: true, worktree: topic", "additional_dirs: [/b]", "additional_dirs: null", "working_dir: /a, additional_dirs: [3]", "working_dir: /a, additional_dirs: [/b,/b]", "working_dir: /a, additional_dirs: [/a]", "working_dir: /a, additional_dirs: [' ']"} {
		_, err := parseWorkspaceTemplate([]byte("tabs: [{type: agent}, {type: agent, " + fields + "}]"))
		require.Error(t, err, fields)
	}
	for _, bad := range []string{"{type: file, path: /a, scratch: true}", "{type: file, path: /a, additional_dirs: []}", "{type: terminal, additional_dirs: []}", "{type: terminal, scratch: true, working_dir: /a}", "{type: terminal, scratch: true, worktree: topic}"} {
		_, err := parseWorkspaceTemplate([]byte("tabs: [" + bad + "]"))
		require.Error(t, err)
	}
	for _, raw := range []string{"tabs: [{type: agent, scratch: true}, {type: agent, working_dir: /a, additional_dirs: ['/b,c', '/d e ']}]", `{"tabs":[{"type":"agent","scratch":true},{"type":"agent","working_dir":"/a","additional_dirs":["/b,c","/d e "]}]}`} {
		tmpl, err := parseWorkspaceTemplate([]byte(raw))
		require.NoError(t, err)
		data, err := json.Marshal(tmpl)
		require.NoError(t, err)
		require.Contains(t, string(data), `"scratch":true`)
		require.Contains(t, string(data), `"additional_dirs":["/b,c","/d e "]`)
	}
}

func TestParseWorkspaceTemplate_RejectsUnknownFields(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "unknown top-level key",
			yaml: "version: 1\ntitle: Demo\nunknown_key: true\n",
		},
		{
			name: "unknown tab key",
			yaml: "version: 1\ntitle: Demo\ntabs:\n  - type: terminal\n    bogus_field: 123\n",
		},
		{
			name: "unknown floating window key",
			yaml: "version: 1\ntitle: Demo\nfloating_windows:\n  - x: 0.1\n    y: 0.2\n    width: 0.4\n    height: 0.3\n    extra: 1\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseWorkspaceTemplate([]byte(tc.yaml))
			require.Error(t, err)
			assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
		})
	}
}

// A file must not hold something that `workspace apply` does nothing with. Each row fails before the command
// connects, with the line of the fault.
func TestWorkspaceApply_RefusesWhatItIgnored(t *testing.T) {
	for name, tc := range map[string]struct{ file, want string }{
		"a base branch without a branch": {
			"tabs:\n  - type: agent\n    provider: claude\n    working_dir: /src\n    base_branch: main\n",
			"line 5: base_branch needs worktree or new_branch",
		},
		"the model twice": {
			"tabs:\n  - type: agent\n    model: opus\n    options:\n      model: sonnet\n",
			`line 5: option "model" is set more than once, by model and options.model; set it exactly once`,
		},
		"a key of another tab type": {
			"tabs:\n  - type: agent\n    provider: claude\n    shell: /bin/zsh\n",
			`line 4: an agent tab has no key "shell"`,
		},
		"a second document": {
			"title: First\n---\ntitle: Second\n",
			"line 2: the file has a second document. Put everything into one document",
		},
		"an unknown key": {
			"title: Demo\ntabs:\n  - type: terminal\n    bogus_field: 123\n",
			`line 4: a terminal tab has no key "bogus_field"`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			hub := &recordingHub{workers: workerRows("worker-A")}
			worker := &creationPublicationDispatcher{}
			startSpawnIPC(t, hub, worker)

			failure := runControlIn(t, tc.file, "workspace", "apply", "-", "--dry-run", "--json").requireFailure(t, cli.CodeUsage)

			assert.Equal(t, tc.want, failure.Message)
			assert.Empty(t, hub.called())
			assert.Empty(t, worker.recorded())
		})
	}
}

func TestParseWorkspaceTemplate_RejectsTileRefOnNonLeaf(t *testing.T) {
	t.Parallel()
	t.Run("split node with tile_ref", func(t *testing.T) {
		raw := `
version: 1
title: Split
tree:
  tile_ref: bad-split
  kind: split
  direction: vertical
  children:
    - kind: leaf
      tile_ref: t1
    - kind: leaf
      tile_ref: t2
`
		_, err := parseWorkspaceTemplate([]byte(raw))
		require.Error(t, err)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
		assert.Contains(t, err.Error(), "only allowed on leaf nodes")
	})

	t.Run("grid node with tile_ref", func(t *testing.T) {
		raw := `
version: 1
title: Grid
tree:
  tile_ref: bad-grid
  kind: grid
  rows: 1
  cols: 2
  children:
    - kind: leaf
      tile_ref: t1
    - kind: leaf
      tile_ref: t2
`
		_, err := parseWorkspaceTemplate([]byte(raw))
		require.Error(t, err)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
		assert.Contains(t, err.Error(), "only allowed on leaf nodes")
	})

	t.Run("valid leaf tile_ref is retained on parsedTree", func(t *testing.T) {
		raw := `
version: 1
title: Valid
tree:
  kind: split
  direction: vertical
  children:
    - kind: leaf
      tile_ref: left
    - kind: leaf
      tile_ref: right
`
		tmpl, err := parseWorkspaceTemplate([]byte(raw))
		require.NoError(t, err)
		require.NotNil(t, tmpl.parsedTree)
		require.Len(t, tmpl.parsedTree.Children, 2)
		assert.Equal(t, "left", tmpl.parsedTree.Children[0].TileRef)
		assert.Equal(t, "right", tmpl.parsedTree.Children[1].TileRef)
	})
}

func TestParseWorkspaceTemplate_FloatingWindowValidationAndOpacity(t *testing.T) {
	t.Run("omitted opacity defaults to 1.0 and explicit 0.0 is preserved", func(t *testing.T) {
		raw := `
version: 1
title: Floating
floating_windows:
  - x: 0.1
    y: 0.15
    width: 0.5
    height: 0.6
  - x: 0.2
    y: 0.25
    width: 0.4
    height: 0.3
    opacity: 0.0
`
		tmpl, err := parseWorkspaceTemplate([]byte(raw))
		require.NoError(t, err)
		require.Len(t, tmpl.FloatingWindows, 2)
		assert.Nil(t, tmpl.FloatingWindows[0].Opacity)
		assert.InDelta(t, 1.0, tmpl.FloatingWindows[0].effectiveOpacity(), 1e-9)
		require.NotNil(t, tmpl.FloatingWindows[1].Opacity)
		assert.InDelta(t, 0.0, *tmpl.FloatingWindows[1].Opacity, 1e-9)
		assert.InDelta(t, 0.0, tmpl.FloatingWindows[1].effectiveOpacity(), 1e-9)
		assert.NotNil(t, tmpl.FloatingWindows[0].parsedTree)
		assert.NotNil(t, tmpl.FloatingWindows[1].parsedTree)
	})

	invalidCases := []struct {
		name string
		yaml string
	}{
		{
			name: "opacity below 0",
			yaml: "version: 1\nfloating_windows:\n  - x: 0\n    y: 0\n    width: 0.4\n    height: 0.5\n    opacity: -0.1\n",
		},
		{
			name: "opacity above 1",
			yaml: "version: 1\nfloating_windows:\n  - x: 0\n    y: 0\n    width: 0.4\n    height: 0.5\n    opacity: 1.5\n",
		},
		{
			name: "NaN x",
			yaml: "version: 1\nfloating_windows:\n  - x: .nan\n    y: 0\n    width: 0.4\n    height: 0.5\n",
		},
		{
			name: "Inf y",
			yaml: "version: 1\nfloating_windows:\n  - x: 0\n    y: .inf\n    width: 0.4\n    height: 0.5\n",
		},
		{
			name: "Inf width",
			yaml: "version: 1\nfloating_windows:\n  - x: 0\n    y: 0\n    width: .inf\n    height: 0.5\n",
		},
		{
			name: "NaN height",
			yaml: "version: 1\nfloating_windows:\n  - x: 0\n    y: 0\n    width: 0.4\n    height: .nan\n",
		},
		{
			name: "NaN opacity",
			yaml: "version: 1\nfloating_windows:\n  - x: 0\n    y: 0\n    width: 0.4\n    height: 0.5\n    opacity: .nan\n",
		},
		{
			name: "zero width",
			yaml: "version: 1\nfloating_windows:\n  - x: 0\n    y: 0\n    width: 0\n    height: 0.5\n",
		},
		{
			name: "negative height",
			yaml: "version: 1\nfloating_windows:\n  - x: 0\n    y: 0\n    width: 0.4\n    height: -0.1\n",
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseWorkspaceTemplate([]byte(tc.yaml))
			require.Error(t, err)
			assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
		})
	}

	assert.Error(t, validateFiniteFloat(math.NaN(), "x"))
	assert.Error(t, validateFiniteFloat(math.Inf(1), "y"))
	assert.Error(t, validateFiniteFloat(math.Inf(-1), "opacity"))
}

func TestParseWorkspaceTemplate_FileTabPresentation(t *testing.T) {
	t.Run("valid presentation is parsed and stored", func(t *testing.T) {
		raw := `
version: 1
title: Docs
tabs:
  - type: file
    path: README.md
    display_mode: source
    view_mode: unified_diff
    diff_base: head_vs_staged
`
		tmpl, err := parseWorkspaceTemplate([]byte(raw))
		require.NoError(t, err)
		require.Len(t, tmpl.Tabs, 1)
		pres := tmpl.Tabs[0].presentation
		require.NotNil(t, pres)
		assert.Equal(t, leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_SOURCE, pres.GetDisplayMode())
		assert.Equal(t, leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_UNIFIED_DIFF, pres.GetFileViewMode())
		assert.Equal(t, leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_HEAD_VS_STAGED, pres.GetFileDiffBase())
	})

	t.Run("invalid display_mode fails with usage", func(t *testing.T) {
		raw := `
version: 1
tabs:
  - type: file
    path: README.md
    display_mode: invalid_mode
`
		_, err := parseWorkspaceTemplate([]byte(raw))
		require.Error(t, err)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
	})

	t.Run("invalid view_mode fails with usage", func(t *testing.T) {
		raw := `
version: 1
tabs:
  - type: file
    path: README.md
    view_mode: invalid_view
`
		_, err := parseWorkspaceTemplate([]byte(raw))
		require.Error(t, err)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
	})

	t.Run("a Git reference as diff_base fails with usage", func(t *testing.T) {
		raw := `
version: 1
tabs:
  - type: file
    path: README.md
    diff_base: main
`
		_, err := parseWorkspaceTemplate([]byte(raw))
		require.Error(t, err)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
		assert.Contains(t, cli.FromError(err).Message, "head_vs_working, head_vs_staged")
	})
}

func TestWorkspaceApply_RejectsEmptyTitleBeforeDialing(t *testing.T) {
	hub := &recordingHub{}
	startSpawnIPC(t, hub, nil)

	const validTemplate = "version: 1\ntitle: Original\n"

	o := runControlIn(t, validTemplate, "workspace", "apply", "-", "--title", "   ", "--json")
	f := o.requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "--title")
	assert.Empty(t, hub.called())

	o = runControlIn(t, validTemplate, "workspace", "apply", "-", "--title", "", "--dry-run", "--json")
	f = o.requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "--title")
	assert.Empty(t, hub.called())
}

func TestWorkspaceApplyPartialError_PreservesCauseMetadata(t *testing.T) {
	t.Parallel()
	receipt := &cli.RetryReceipt{
		RequestID:   "req-123",
		Disposition: "uncertain",
	}
	cause := cli.Newf(cli.CodeAmbiguousTarget, "multiple providers installed").
		WithHint("pass --provider").
		WithReceipt(receipt).
		WithExitCode(cli.ExitWaitEnded)
	cause.Candidates = []cli.Candidate{
		{ID: "claude", Kind: "provider", Title: "Claude"},
	}

	wrapped := workspaceApplyPartialError("ws-9", 1, 3, "tabs[2] failed", cause)
	e := cli.FromError(wrapped)
	assert.Equal(t, cli.CodeAmbiguousTarget, e.Code)
	assert.Equal(t, cli.ExitWaitEnded, e.ExitCode())
	assert.Equal(t, receipt, e.Receipt)
	assert.Equal(t, cause.Candidates, e.Candidates)
	assert.Equal(t, []string{
		"pass --provider",
		`inspect workspace with "leapmux tab list --workspace ws-9"`,
	}, e.Hints)
	assert.Contains(t, e.Message, "tabs[2] failed")
	assert.Contains(t, e.Message, "multiple providers installed")
	assert.ErrorIs(t, wrapped, cause)
}

func TestCollectSubtreeNodeIDs_IncludesAllLiveNodes(t *testing.T) {
	t.Parallel()
	b := newStateBuilder().
		splitNode("fw-root", "", "a0").
		leafNode("leaf-b", "fw-root", "a1").
		leafNode("leaf-a", "fw-root", "a0")

	got := collectSubtreeNodeIDs(b.indexed(), "fw-root")
	assert.Equal(t, map[string]bool{"fw-root": true, "leaf-a": true, "leaf-b": true}, got)
}

type exportPayloadDispatcher struct {
	payloadCalls int
	filePath     string
	workingDir   string
}

func (d *exportPayloadDispatcher) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	if req.GetMethod() != leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure {
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
		return
	}
	d.payloadCalls++
	writeProtoResponse(rw, &leapmuxv1.GetTabPayloadResponse{
		Payload: &leapmuxv1.TabPayload{
			WorkingDir: d.workingDir,
			Kind: &leapmuxv1.TabPayload_File{
				File: &leapmuxv1.FileTabPayload{FilePath: d.filePath},
			},
		},
	})
}

func TestWorkspaceExportScratchOmitsLocalDetails(t *testing.T) {
	root, agentID := fullTestID("root"), fullTestID("scratch")
	state := newStateBuilder().workspace("ws-1", root).leafNode(root, "", "a0").tabOnWorker(agentID, root, "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).st
	hub := &recordingHub{workers: workerRows("worker-A"), layout: state}
	startSpawnIPC(t, hub, &codedWorkerDispatcher{fn: func(method string, _ []byte) (proto.Message, error) {
		if method != leapmuxv1connect.WorkerAgentServiceListAgentsProcedure {
			return nil, assert.AnError
		}
		return &leapmuxv1.ListAgentsResponse{Agents: []*leapmuxv1.AgentInfo{{Id: agentID, WorkerId: "worker-A", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ScratchId: "private", WorkingDir: "/scratch/private"}}}, nil
	}})
	data := runControl(t, "workspace", "export", "id:ws-1").Data(t)
	tabs := data["tabs"].([]any)
	require.Len(t, tabs, 1)
	tab := tabs[0].(map[string]any)
	require.Equal(t, true, tab["scratch"])
	require.NotContains(t, tab, "working_dir")
	require.NotContains(t, tab, "scratch_id")
}

func TestWorkspaceExport_UsesLayoutSnapshotAndSingleWorkerPass(t *testing.T) {
	rootID := fullTestID("root-exp")
	fwRootID := fullTestID("fw-exp")
	fileTabID := fullTestID("file-exp")
	b := newStateBuilder().
		workspace("ws-1", rootID).
		leafNode(rootID, "", "a0").
		leafNode(fwRootID, "", "a0").
		tabOnWorker(fileTabID, rootID, "worker-A", leapmuxv1.TabType_TAB_TYPE_FILE).
		floatingWindow("fw-1", "ws-1", fwRootID, 0.1, 0.15, 0.5, 0.4, 0.0)
	b.tabRecord(fileTabID).FileViewMode = leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_SPLIT_DIFF.Enum()
	b.tabRecord(fileTabID).FileDiffBase = leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_HEAD_VS_STAGED.Enum()

	disp := &exportPayloadDispatcher{
		filePath:   "/repo/README.md",
		workingDir: "/repo",
	}
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		layout:  b.st,
	}
	startSpawnIPC(t, hub, disp)

	data := runControl(t, "workspace", "export", "id:ws-1").Data(t)
	assert.Equal(t, "First", data["title"])
	assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceListTabsProcedure, "export must not issue a redundant ListTabs RPC")
	assert.Equal(t, 1, disp.payloadCalls, "export must hydrate file tab payload in one Worker pass via fetchTabDetails")

	tabs, ok := data["tabs"].([]any)
	require.True(t, ok)
	require.Len(t, tabs, 1)
	tabMap := tabs[0].(map[string]any)
	assert.Equal(t, "file", tabMap["type"])
	assert.Equal(t, "/repo/README.md", tabMap["path"])
	assert.Equal(t, "/repo", tabMap["working_dir"])
	assert.Equal(t, "split_diff", tabMap["view_mode"])
	assert.Equal(t, "head_vs_staged", tabMap["diff_base"], "workspace apply reads the exported token back")

	fws, ok := data["floating_windows"].([]any)
	require.True(t, ok)
	require.Len(t, fws, 1)
	fwMap := fws[0].(map[string]any)
	assert.Equal(t, float64(0), fwMap["opacity"], "explicit 0.0 floating window opacity must be preserved")
}

func TestWorkspaceExport_PartlyOffscreenBrowserWindowRemainsReapplicable(t *testing.T) {
	rootID := fullTestID("root-offscreen")
	fwRootID := fullTestID("fw-offscreen")
	b := newStateBuilder().
		workspace("ws-1", rootID).
		leafNode(rootID, "", "a0").
		leafNode(fwRootID, "", "a0").
		floatingWindow("fw-offscreen", "ws-1", fwRootID, -0.1, -0.05, 1.15, 1.05, 0.8)

	hub := &recordingHub{
		workers: workerRows("worker-A"),
		layout:  b.st,
	}
	startSpawnIPC(t, hub, nil)

	data := runControl(t, "workspace", "export", "id:ws-1").Data(t)
	raw, err := json.Marshal(data)
	require.NoError(t, err)

	parsed, err := parseWorkspaceTemplate(raw)
	require.NoError(t, err, "exported partly offscreen / oversized browser floating window must remain reapplicable")
	require.Len(t, parsed.FloatingWindows, 1)
	fw := parsed.FloatingWindows[0]
	assert.InDelta(t, -0.1, fw.X, 1e-9)
	assert.InDelta(t, -0.05, fw.Y, 1e-9)
	assert.InDelta(t, 1.15, fw.Width, 1e-9)
	assert.InDelta(t, 1.05, fw.Height, 1e-9)
	assert.InDelta(t, 0.8, fw.effectiveOpacity(), 1e-9)
}

func TestWorkspaceExport_RejectsBlankOutputAndAutoExcludesLeapMuxTmp(t *testing.T) {
	t.Run("rejects blank --output before dialing", func(t *testing.T) {
		hub := &recordingHub{}
		startSpawnIPC(t, hub, nil)

		for _, blank := range []string{"", "   "} {
			f := runControl(t, "workspace", "export", "id:ws-1", "--output", blank).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, "--output is empty")
		}
		assert.Empty(t, hub.called())
	})

	t.Run("creates missing parent dir and excludes .leapmux/tmp", func(t *testing.T) {
		rootID := fullTestID("root-exp-tmp")
		b := newStateBuilder().
			workspace("ws-1", rootID).
			leafNode(rootID, "", "a0")
		hub := &recordingHub{
			workers: workerRows("worker-A"),
			layout:  b.st,
		}
		startSpawnIPC(t, hub, nil)

		repo := testutil.NewGitRepo(t)
		outPath := filepath.Join(repo, ".leapmux", "tmp", "templates", "ws.yaml")

		data := runControl(t, "workspace", "export", "id:ws-1", "--output", outPath).Data(t)
		assert.Equal(t, outPath, data["output"])

		raw, err := os.ReadFile(outPath)
		require.NoError(t, err)
		assert.Contains(t, string(raw), "title: First")

		assertExcludesTheLeapMuxDirectory(t, repo)
	})
}

func TestWorkspaceApplyRejectsNullTabsBeforeMutation(t *testing.T) {
	for _, input := range []string{
		`{"tabs":[null,{"type":"agent","working_dir":42}]}`,
		`{"tabs":[null,{"type":"agent","scratch":true,"working_dir":"/work"}]}`,
		`{"tabs":[null,{"type":"agent","additional_dirs":["/other"]}]}`,
		"tabs: [null, {type: agent, working_dir: 42}]",
		"tabs: [null, {type: agent, scratch: true, working_dir: /work}]",
		"tabs: [null, {type: agent, additional_dirs: [/other]}]",
	} {
		t.Run(input, func(t *testing.T) {
			hub := &recordingHub{workers: workerRows("worker-A")}
			worker := &creationPublicationDispatcher{}
			startSpawnIPC(t, hub, worker)

			failure := runControlIn(t, input, "workspace", "apply", "-", "--worker", "worker-A", "--json").
				requireFailure(t, cli.CodeUsage)
			require.Contains(t, failure.Message, "tabs[0]")
			require.Empty(t, hub.called())
			require.Empty(t, worker.recorded())
		})
	}
}

func TestWorkspaceApplyRejectsDirectoryAliasesOnWorkerOverride(t *testing.T) {
	for _, alias := range []string{"/src/web/.", "/src/linked-web"} {
		t.Run(alias, func(t *testing.T) {
			state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
			var stats, mutations []string
			startPhase3BIPC(t, func(method string, _ []byte) (proto.Message, error) {
				switch method {
				case leapmuxv1connect.WorkerManagementServiceListWorkersProcedure:
					return &leapmuxv1.ListWorkersResponse{Workers: workerRows("worker-A", "worker-B")}, nil
				case leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure:
					return &leapmuxv1.ListWorkspacesResponse{Workspaces: []*leapmuxv1.Workspace{{Id: "ws-1"}}}, nil
				case leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure:
					return &leapmuxv1.GetLayoutSnapshotResponse{Snapshot: state}, nil
				case leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure:
					return &leapmuxv1.GetWorkerResponse{Worker: &leapmuxv1.Worker{Id: "worker-A"}}, nil
				case leapmuxv1connect.WorkspaceServiceCreateWorkspaceProcedure,
					leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure:
					mutations = append(mutations, method)
					return nil, errors.New("unexpected workspace mutation")
				default:
					return nil, errors.New("unexpected Hub method " + method)
				}
			}, func(method string, body []byte) (proto.Message, error) {
				switch method {
				case leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure:
					return &leapmuxv1.ListAvailableProvidersResponse{Providers: []*leapmuxv1.AvailableAgentProvider{{
						Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, SupportsAdditionalDirs: true,
					}}}, nil
				case leapmuxv1connect.WorkerFileServiceStatFileProcedure:
					req := &leapmuxv1.StatFileRequest{}
					if err := proto.Unmarshal(body, req); err != nil {
						return nil, err
					}
					stats = append(stats, req.GetPath())
					return &leapmuxv1.StatFileResponse{Info: &leapmuxv1.FileInfo{IsDir: true}, CanonicalPath: "/src/web"}, nil
				default:
					return nil, errors.New("unexpected Worker method " + method)
				}
			})
			input := "tabs: [{type: agent}, {type: agent, provider: claude, worker_id: worker-B, working_dir: /src/web, additional_dirs: [" + alias + "]}]"
			out := runControlIn(t, input, "workspace", "apply", "-", "--worker", "id:worker-A", "--workspace", "id:ws-1", "--json")
			assert.Empty(t, mutations, "directory validation must precede workspace changes")
			failure := out.requireFailure(t, cli.CodeUsage)
			assert.Contains(t, failure.Message, "tabs[1]")
			assert.Contains(t, failure.Message, "choose each directory only once")
			assert.Equal(t, []string{"/src/web", alias}, stats)
		})
	}
}

// A successful Worker publication appears in the next layout snapshot.
func recordTemplatePublication(state *leapmuxv1.LayoutStateSnapshot, creation *leapmuxv1.TabCreation, kind leapmuxv1.TabType) {
	var last string
	for _, row := range state.Tabs {
		if row.WorkspaceId == creation.Placement.WorkspaceId && !row.Pinned {
			last = max(last, row.Position)
		}
	}
	state.Tabs = append(state.Tabs, &leapmuxv1.LayoutTabRecord{
		Tab: &leapmuxv1.TabIdent{TabId: creation.TabId, TabType: kind}, WorkerId: "worker-A",
		WorkspaceId: creation.Placement.WorkspaceId, TileId: creation.Placement.GetTileId(),
		Position: lexorank.After(last),
	})
}

func recordTemplateCalls(hub *recordingHub, dispatcher *creationPublicationDispatcher) {
	hub.layoutOf = func([]string) (*leapmuxv1.LayoutStateSnapshot, error) {
		state := proto.CloneOf(hub.layout)
		for _, call := range dispatcher.recorded() {
			switch req := call.in.(type) {
			case *leapmuxv1.OpenAgentRequest:
				recordTemplatePublication(state, req.GetCreation(), leapmuxv1.TabType_TAB_TYPE_AGENT)
			case *leapmuxv1.OpenTerminalRequest:
				recordTemplatePublication(state, req.GetCreation(), leapmuxv1.TabType_TAB_TYPE_TERMINAL)
			case *leapmuxv1.RegisterTabPayloadRequest:
				recordTemplatePublication(state, req.GetCreation(), leapmuxv1.TabType_TAB_TYPE_FILE)
			}
		}
		return state, nil
	}
}

func TestWorkspaceApplyUsesTheOverrideWorkersDirectoryCatalog(t *testing.T) {
	const workspaceID = "ws-1"
	state := newStateBuilder().workspace(workspaceID, "root-1").leafNode("root-1", "", "m").st
	var layoutWrites, overrideCatalogReads, originalCatalogReads, opens int
	startSpawnIPC(t, &recordingHub{}, &phase3bWorker{fn: func(method string, body []byte) (proto.Message, error) {
		switch method {
		case leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure:
			overrideCatalogReads++
			return &leapmuxv1.ListAvailableProvidersResponse{Providers: []*leapmuxv1.AvailableAgentProvider{{
				Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, SupportsAdditionalDirs: true,
			}}}, nil
		case leapmuxv1connect.WorkerFileServiceStatFileProcedure:
			request := &leapmuxv1.StatFileRequest{}
			if err := proto.Unmarshal(body, request); err != nil {
				return nil, err
			}
			return &leapmuxv1.StatFileResponse{
				Info: &leapmuxv1.FileInfo{IsDir: true}, CanonicalPath: request.GetPath(),
			}, nil
		case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
			request := &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{}}
			if err := proto.Unmarshal(body, request); err != nil {
				return nil, err
			}
			opens++
			recordTemplatePublication(state, request.Creation, leapmuxv1.TabType_TAB_TYPE_AGENT)
			assert.Equal(t, []string{"/extra one ", "/extra,two"}, request.GetLaunch().GetAdditionalDirs())
			return &leapmuxv1.OpenAgentResponse{
				Agent:       &leapmuxv1.AgentInfo{Id: request.GetCreation().GetTabId(), WorkerId: "worker-A"},
				Publication: launchRecoveryPublication(request),
			}, nil
		case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
			request := &leapmuxv1.ListAgentsRequest{}
			if err := proto.Unmarshal(body, request); err != nil {
				return nil, err
			}
			var agents []*leapmuxv1.AgentInfo
			for _, agentID := range request.GetTabIds() {
				agents = append(agents, &leapmuxv1.AgentInfo{Id: agentID, Status: leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE})
			}
			return &leapmuxv1.ListAgentsResponse{Agents: agents}, nil
		default:
			return nil, fmt.Errorf("unexpected override Worker method %s", method)
		}
	}}, func(router *controlipc.Router) {
		router.Hub = &phase3bHub{fn: func(method string, _ []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkerManagementServiceListWorkersProcedure:
				return &leapmuxv1.ListWorkersResponse{Workers: workerRows("worker-A", "worker-B")}, nil
			case leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure:
				return &leapmuxv1.GetWorkerResponse{}, nil
			case leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure:
				return &leapmuxv1.ListWorkspacesResponse{Workspaces: []*leapmuxv1.Workspace{{Id: workspaceID}}}, nil
			case leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure:
				return &leapmuxv1.GetLayoutSnapshotResponse{Snapshot: state}, nil
			case leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure:
				layoutWrites++
				return &leapmuxv1.ExecuteLayoutCommandsResponse{
					Rev:     2,
					Results: []*leapmuxv1.LayoutCommandResult{{Outcome: &leapmuxv1.LayoutCommandResult_Committed{Committed: &leapmuxv1.LayoutCommandCommitted{Rev: 2}}}},
				}, nil
			default:
				return nil, fmt.Errorf("unexpected Hub method %s", method)
			}
		}}
		router.CrossWorker = &terminalPSCrossWorker{call: func(_ context.Context, target string, _ userid.UserID, request *leapmuxv1.InnerRpcRequest) ([]byte, error) {
			if target != "worker-B" || request.GetMethod() != leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure {
				return nil, fmt.Errorf("unexpected cross-Worker call to %s: %s", target, request.GetMethod())
			}
			originalCatalogReads++
			return proto.Marshal(&leapmuxv1.ListAvailableProvidersResponse{Providers: []*leapmuxv1.AvailableAgentProvider{{
				Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			}}})
		}}
	})
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
	const input = `{"tabs":[{"type":"agent","provider":"claude","worker_id":"worker-B","working_dir":"/primary","additional_dirs":["/extra one ","/extra,two"]}]}`
	args := []string{"workspace", "apply", "-", "--workspace", "id:" + workspaceID, "--json"}
	refusal := runControlIn(t, input, args...).requireFailure(t, cli.CodeUsage)
	require.Contains(t, refusal.Message, "does not support additional directories")
	assert.Equal(t, 1, originalCatalogReads)
	assert.Zero(t, overrideCatalogReads)
	assert.Zero(t, layoutWrites)
	assert.Zero(t, opens)

	accepted := runControlIn(t, input, append(args, "--worker", "id:worker-A")...).Data(t)
	assert.Equal(t, workspaceID, accepted["workspace_id"])
	assert.Equal(t, 1, originalCatalogReads)
	assert.Equal(t, 1, overrideCatalogReads)
	assert.Equal(t, 1, layoutWrites)
	assert.Equal(t, 1, opens)
}

func TestWorkspaceApplyReportsDirectoryStartupRefusalAfterPublication(t *testing.T) {
	const workspaceID = "ws-1"
	const refusal = "codex thread/start returned different working folders"
	const initialMessage = "Read both directories"
	state := newStateBuilder().workspace(workspaceID, "root-1").leafNode("root-1", "", "m").st
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		layout:  state,
		onExecuteCommand: func(*leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
			return &leapmuxv1.LayoutCommandResult{}, nil
		},
	}
	var mu sync.Mutex
	var opened []*leapmuxv1.OpenAgentRequest
	var statusReads []string
	var inputCalls int
	startSpawnIPC(t, hub, &phase3bWorker{fn: func(method string, body []byte) (proto.Message, error) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure:
			return &leapmuxv1.ListAvailableProvidersResponse{Providers: []*leapmuxv1.AvailableAgentProvider{{
				Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, SupportsAdditionalDirs: true, ChecksAdditionalDirsAtStart: true,
			}}}, nil
		case leapmuxv1connect.WorkerFileServiceStatFileProcedure:
			request := &leapmuxv1.StatFileRequest{}
			if err := proto.Unmarshal(body, request); err != nil {
				return nil, err
			}
			return &leapmuxv1.StatFileResponse{
				Info: &leapmuxv1.FileInfo{IsDir: true}, CanonicalPath: request.GetPath(),
			}, nil
		case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
			request := &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{}}
			if err := proto.Unmarshal(body, request); err != nil {
				return nil, err
			}
			publication := launchRecoveryPublication(request)
			opened = append(opened, request)
			return &leapmuxv1.OpenAgentResponse{
				Agent: &leapmuxv1.AgentInfo{
					Id: publication.GetTab().GetTabId(), WorkerId: "worker-A", Title: request.GetTitle(),
					Status: leapmuxv1.AgentStatus_AGENT_STATUS_STARTING,
				},
				Publication: publication,
			}, nil
		case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
			request := &leapmuxv1.ListAgentsRequest{}
			if err := proto.Unmarshal(body, request); err != nil {
				return nil, err
			}
			if len(opened) != 2 || len(request.GetTabIds()) != 1 || request.GetTabIds()[0] != opened[1].GetCreation().GetTabId() {
				return nil, fmt.Errorf("unexpected agent status request for %v", request.GetTabIds())
			}
			agentID := request.GetTabIds()[0]
			statusReads = append(statusReads, agentID)
			info := &leapmuxv1.AgentInfo{Id: agentID, Status: leapmuxv1.AgentStatus_AGENT_STATUS_STARTING}
			if len(statusReads) >= 2 {
				info.Status = leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED
				info.StartupError = refusal
			}
			return &leapmuxv1.ListAgentsResponse{Agents: []*leapmuxv1.AgentInfo{info}}, nil
		case leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure:
			inputCalls++
			return nil, errors.New("input dispatch must wait for startup")
		default:
			return nil, fmt.Errorf("unexpected Worker method %s", method)
		}
	}})

	const template = `tabs:
  - {type: agent, provider: codex, title: Earlier}
  - type: agent
    provider: codex
    title: Refused
    working_dir: /project
    additional_dirs: [/other]
    initial_message: ` + initialMessage + `
  - {type: agent, provider: codex, title: Later}
`
	failure := runControlIn(t, template, "workspace", "apply", "-", "--workspace", "id:"+workspaceID,
		"--worker", "id:worker-A", "--json").requireFailure(t, cli.CodeConflict)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, opened, 2, "keep the earlier publication and stop before opening the later tab")
	refusedID := opened[1].GetCreation().GetTabId()
	assert.Equal(t, "Earlier", opened[0].GetTitle())
	assert.NotEqual(t, opened[0].GetCreation().GetTabId(), refusedID)
	assert.Equal(t, "Refused", opened[1].GetTitle())
	assert.Equal(t, []string{"/other"}, opened[1].GetLaunch().GetAdditionalDirs())
	assert.Equal(t, initialMessage, opened[1].GetInitialMessage(), "the Worker queues the message with the publication")
	assert.Equal(t, []string{refusedID, refusedID}, statusReads)
	assert.Zero(t, inputCalls, "the CLI sends no input while the provider verdict is pending or refused")
	assert.Contains(t, failure.Message, "workspace "+workspaceID+" applied layout and opened 1/3 tab(s), but tabs[1] failed")
	assert.Contains(t, failure.Message, "agent "+refusedID+" failed to start: "+refusal)
	assert.Contains(t, failure.Hints, `inspect workspace with "leapmux tab list --workspace `+workspaceID+`"`)
}

func TestWorkspaceApply_PopulatesTabAttentionMode(t *testing.T) {
	const workspaceID = "ws-1"
	state := newStateBuilder().workspace(workspaceID, "root-1").leafNode("root-1", "", "m").st
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		layout:  state,
		onExecuteCommand: func(*leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
			return &leapmuxv1.LayoutCommandResult{}, nil
		},
	}
	worker := &creationPublicationDispatcher{}
	recordTemplateCalls(hub, worker)
	startSpawnIPC(t, hub, worker)

	const template = `tabs:
  - type: agent
    provider: claude
    title: Build Agent
  - type: terminal
    title: Dev Shell
  - type: file
    path: /repo/README.md
`
	data := runControlIn(t, template, "workspace", "apply", "-", "--workspace", "id:"+workspaceID, "--worker", "id:worker-A", "--json").Data(t)
	rawTabs, ok := data["tabs"].([]any)
	require.True(t, ok)
	require.Len(t, rawTabs, 3)

	wantTypes := []string{"agent", "terminal", "file"}
	for i, wantType := range wantTypes {
		tab, ok := rawTabs[i].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, wantType, tab["type"])
		assert.Equal(t, "normal", tab["attention_mode"], "tab %d (%s) must emit attention_mode", i, wantType)
	}
}

// A template exports pinned tabs first, regardless of their ranks.
func TestWorkspaceExport_ListsPinnedTabsFirst(t *testing.T) {
	first, pinned := fullTestID("export-unpinned"), fullTestID("export-pinned")
	b := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabAt(first, "root-1", "g", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tabAt(pinned, "root-1", "n", leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	b.tabRecord(first).WorkerId = "worker-A"
	b.tabRecord(pinned).WorkerId = "worker-A"
	b.tabRecord(pinned).Pinned = true
	hub := &recordingHub{layout: b.st, workers: workerRows("worker-A")}
	startSpawnIPC(t, hub, funcDispatcher(func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
		switch req.GetMethod() {
		case leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure:
			writeProtoResponse(rw, &leapmuxv1.ListTerminalsResponse{Terminals: []*leapmuxv1.TerminalInfo{
				{TerminalId: first, WorkingDir: "/unpinned"}, {TerminalId: pinned, WorkingDir: "/pinned"},
			}})
		default:
			_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
		}
	}), func(router *controlipc.Router) {
		router.LocalDispatcher.(titleDispatcher).titles.failWith(leapmuxv1connect.WorkerPrivateServiceListWorkspaceInfoProcedure, codes.Unavailable, "titles unavailable")
	})

	data := runControl(t, "workspace", "export", "ws-1").Data(t)

	assert.Empty(t, data["title"], "an unavailable title must not become a placeholder in the template")
	tabs, ok := data["tabs"].([]any)
	require.True(t, ok, data)
	dirs, pins := make([]any, 0, len(tabs)), make([]any, 0, len(tabs))
	for _, tab := range tabs {
		dirs = append(dirs, tab.(map[string]any)["working_dir"])
		pins = append(pins, tab.(map[string]any)["pinned"])
	}
	assert.Equal(t, []any{"/pinned", "/unpinned"}, dirs)
	assert.Equal(t, []any{true, nil}, pins, "an unpinned tab has no field")
}

// This test applies a template through the real layout engine. The fake
// Worker publishes each terminal there, as a real one does.
func TestWorkspaceApplyPinsTabs(t *testing.T) {
	const template = `tabs:
  - {type: terminal, title: Plain}
  - {type: terminal, title: First pin, pinned: true}
  - {type: terminal, title: Second pin, pinned: true}
`
	setup := func(t *testing.T, race string, onPin func(pin int) *leapmuxv1.LayoutCommandResult) (f tabCloseLayoutFixture, args []string, titles map[string]string) {
		t.Helper()
		f = newTabCloseLayoutFixture(t)
		workerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
		titles = map[string]string{}
		var peer string
		if race != "" {
			peer = f.addWorkspace(t, "peer-root")
		}
		transfer := func(tab *leapmuxv1.TabIdent) error {
			result, err := f.engine.ExecuteCommands(t.Context(), layout.ExecuteInput{
				Owner: f.owner, PrincipalID: f.owner.String(), ClientID: "other:layout",
				Commands: []*leapmuxv1.LayoutCommandEnvelope{{ClientSeq: 1, IdempotencyKey: "transfer", Command: &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveTab{MoveTab: &leapmuxv1.MoveTabCommand{Tab: tab, SourceWorkspaceId: f.workspaceID, SourceTileId: f.rootNodeID, TargetWorkspaceId: peer, TargetTileId: "peer-root"}}}}},
			})
			if err != nil {
				return err
			}
			if result.GetResults()[0].GetCommitted() == nil {
				return errors.New("the Hub refused the peer transfer")
			}
			return nil
		}
		hub, _ := f.engineHub(t, workerID)
		execute := hub.onExecuteCommand
		pins := 0
		hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
			if env.GetCommand().GetSetTabPinned() != nil {
				assert.Len(t, titles, 3, "the pins wait until every tab is open")
				pins++
				if race == "before pin" && pins == 1 {
					if err := transfer(env.GetCommand().GetSetTabPinned().GetTab()); err != nil {
						return nil, err
					}
				}
				if result := onPin(pins); result != nil {
					return result, nil
				}
			}
			result, err := execute(env)
			if err == nil && race == "after pin" && pins == 2 && env.GetCommand().GetSetTabPinned() != nil {
				err = transfer(env.GetCommand().GetSetTabPinned().GetTab())
			}
			return result, err
		}
		worker := &phase3bWorker{fn: func(method string, body []byte) (proto.Message, error) {
			if method != leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure {
				return nil, fmt.Errorf("unexpected Worker method %s", method)
			}
			request := &leapmuxv1.OpenTerminalRequest{}
			if err := proto.Unmarshal(body, request); err != nil {
				return nil, err
			}
			response, err := f.engine.PublishTab(context.Background(), f.owner, workerID, &leapmuxv1.TabPublication{
				TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, Creation: request.GetCreation(),
				InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
			}, allowTabCloseFixtureReach)
			if err != nil {
				return nil, err
			}
			titles[request.GetCreation().GetTabId()] = request.GetTitle()
			if race == "unpinned" {
				if err := transfer(&leapmuxv1.TabIdent{TabId: request.GetCreation().GetTabId(), TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}); err != nil {
					return nil, err
				}
			}
			return &leapmuxv1.OpenTerminalResponse{
				TerminalId: request.GetCreation().GetTabId(), Title: request.GetTitle(), Publication: response.GetPublished(),
			}, nil
		}}
		harness := startHubChannelHarness(t, hub, worker)
		return f, []string{"workspace", "apply", "-", "--workspace", "id:" + f.workspaceID, "--worker", "id:" + workerID, "--hub", harness.url}, titles
	}
	commit := func(int) *leapmuxv1.LayoutCommandResult { return nil }

	for _, phase := range []string{"before pin", "after pin", "unpinned"} {
		t.Run(phase, func(t *testing.T) {
			f, args, titles := setup(t, phase, commit)
			input := template
			if phase == "unpinned" {
				input = "tabs: [{type: terminal, title: Plain}]"
			}
			out := runControlIn(t, input, append(args, "--json")...)
			failure := out.requireFailure(t, cli.CodeConflict)
			if phase == "unpinned" {
				assert.NotContains(t, failure.Message, "the pin step failed")
			}
			peerNode, err := f.store.Layout().GetNode(t.Context(), f.owner, "peer-root")
			require.NoError(t, err)
			allRows, err := f.store.Layout().ListTabsByWorkspace(t.Context(), f.owner, peerNode.WorkspaceID)
			require.NoError(t, err)
			rows := allRows[:0]
			for _, row := range allRows {
				if row.TileID == "peer-root" {
					rows = append(rows, row)
				}
			}
			require.Len(t, rows, 1)
			assert.Equal(t, phase == "after pin", rows[0].Pinned)
			assert.Contains(t, titles, rows[0].TabID)
		})
	}
	t.Run("in the order of the template, after every tab is open", func(t *testing.T) {
		f, args, titles := setup(t, "", commit)

		data := runControlIn(t, template, append(args, "--json")...).Data(t)

		var order []string
		tabs := indexLayoutSnapshot(f.snapshot(t))
		for _, tab := range tabs.TabsByTile[tabs.Workspaces[f.workspaceID].GetRootNodeId()] {
			order = append(order, titles[tab.GetTab().GetTabId()])
		}
		assert.Equal(t, []string{"First pin", "Second pin", "Plain"}, order)
		result, ok := data["tabs"].([]any)
		require.True(t, ok)
		require.Len(t, result, 3)
		for i, pinned := range []any{nil, true, true} {
			tab := result[i].(map[string]any)
			assert.Equal(t, pinned, tab["pinned"], tab["title"])
			assert.Equal(t, tabs.Tabs[tab["id"].(string)].GetPosition(), tab["position"], "a pin changes the position")
		}
	})

	t.Run("a refused pin keeps the open tabs and says which step failed", func(t *testing.T) {
		f, args, _ := setup(t, "", func(pin int) *leapmuxv1.LayoutCommandResult {
			if pin == 1 {
				return nil
			}
			return &leapmuxv1.LayoutCommandResult{Outcome: &leapmuxv1.LayoutCommandResult_Rejected{Rejected: &leapmuxv1.LayoutCommandRejected{
				Reason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, Message: "tab not found",
			}}}
		})

		failure := runControlIn(t, template, append(args, "--json")...).requireFailure(t, cli.CodeConflict)

		assert.Contains(t, failure.Message, "opened 3/3 tab(s), but the pin step failed: ")
		assert.Contains(t, failure.Message, "tab not found")
		assert.Contains(t, failure.Hints, `inspect workspace with "leapmux tab list --workspace `+f.workspaceID+`"`)
		assert.Len(t, f.snapshot(t).GetTabs(), 3)
	})
}

// A scratch folder has a new path on each Worker and each application, so an export says
// "scratch" and not the path, and an application asks for a new folder.
func TestWorkspaceTemplateCarriesAScratchTerminal(t *testing.T) {
	const workspaceID = "ws-1"
	plain, scratch := fullTestID("tm-plain"), fullTestID("tm-scratch")
	state := newStateBuilder().workspace(workspaceID, "root-1").leafNode("root-1", "", "m").
		tabOnWorker(plain, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tabOnWorker(scratch, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).st
	var mu sync.Mutex
	var opened []*leapmuxv1.OpenTerminalRequest
	startSpawnIPC(t, &recordingHub{
		workers: workerRows("worker-A"), layout: state,
		onExecuteCommand: func(*leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
			return &leapmuxv1.LayoutCommandResult{}, nil
		},
	}, &phase3bWorker{fn: func(method string, body []byte) (proto.Message, error) {
		switch method {
		case leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure:
			return &leapmuxv1.ListTerminalsResponse{Terminals: []*leapmuxv1.TerminalInfo{
				{TerminalId: plain, WorkingDir: "/src"},
				{TerminalId: scratch, WorkingDir: "/data/scratch/abc", ScratchId: "abc"},
			}}, nil
		case leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure:
			var req leapmuxv1.OpenTerminalRequest
			if err := proto.Unmarshal(body, &req); err != nil {
				return nil, err
			}
			mu.Lock()
			recordTemplatePublication(state, req.GetCreation(), leapmuxv1.TabType_TAB_TYPE_TERMINAL)
			opened = append(opened, &req)
			mu.Unlock()
			return &leapmuxv1.OpenTerminalResponse{
				TerminalId: req.GetCreation().GetTabId(),
				Publication: &leapmuxv1.PublishedTab{
					Tab:         &leapmuxv1.TabIdent{TabId: req.GetCreation().GetTabId(), TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
					WorkspaceId: workspaceID, TileId: "root-1", Position: "z",
				},
			}, nil
		default:
			return nil, fmt.Errorf("unexpected Worker method %s", method)
		}
	}})
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")

	exported := runControlText(t, "workspace", "export", "id:"+workspaceID)
	require.Equal(t, cli.ExitOK, exported.Code, exported.Stderr)
	assert.Contains(t, exported.Stdout, "working_dir: /src")
	assert.Contains(t, exported.Stdout, "scratch: true")
	assert.NotContains(t, exported.Stdout, "/data/scratch")

	runControlIn(t, exported.Stdout, "workspace", "apply", "-", "--workspace", "id:"+workspaceID, "--json").ok(t)
	require.Len(t, opened, 2)
	slices.SortFunc(opened, func(a, b *leapmuxv1.OpenTerminalRequest) int {
		return strings.Compare(b.GetWorkingDir(), a.GetWorkingDir())
	})
	assert.Equal(t, "/src", opened[0].GetWorkingDir())
	assert.False(t, opened[0].GetScratch())
	assert.True(t, opened[1].GetScratch())
	assert.Empty(t, opened[1].GetWorkingDir())
}

func TestWorkspaceApply_ResolvesLaunchDefaultProvider(t *testing.T) {
	const workspaceID = "ws-1"
	state := newStateBuilder().workspace(workspaceID, "root-1").leafNode("root-1", "", "m").st
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		layout:  state,
		onExecuteCommand: func(*leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
			return &leapmuxv1.LayoutCommandResult{}, nil
		},
	}
	disp := &launchDefaultsOpenDispatcher{
		creationPublicationDispatcher: &creationPublicationDispatcher{},
		providers: []*leapmuxv1.AvailableAgentProvider{
			{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, SupportsAdditionalDirs: true},
			{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, SupportsAdditionalDirs: true},
		},
		defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{
				Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
			},
		},
	}
	recordTemplateCalls(hub, disp.creationPublicationDispatcher)
	startSpawnIPC(t, hub, disp)

	const template = `tabs:
  - type: agent
    title: Default Agent
    working_dir: /repo
`
	runControlIn(t, template, "workspace", "apply", "-", "--workspace", "id:"+workspaceID, "--worker", "id:worker-A", "--json").ok(t)
	calls := disp.recorded()
	require.Len(t, calls, 1)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, calls[0].in.(*leapmuxv1.OpenAgentRequest).GetLaunch().GetAgentProvider())
}

func TestWorkspaceApply_ResolvesLaunchDefaultProviderWithAdditionalDirs(t *testing.T) {
	const workspaceID = "ws-1"
	state := newStateBuilder().workspace(workspaceID, "root-1").leafNode("root-1", "", "m").st
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		layout:  state,
		onExecuteCommand: func(*leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
			return &leapmuxv1.LayoutCommandResult{}, nil
		},
	}
	var opened []*leapmuxv1.OpenAgentRequest
	startSpawnIPC(t, hub, &phase3bWorker{fn: func(method string, body []byte) (proto.Message, error) {
		switch method {
		case leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure:
			return &leapmuxv1.ListAvailableProvidersResponse{Providers: []*leapmuxv1.AvailableAgentProvider{
				{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, SupportsAdditionalDirs: true},
				{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, SupportsAdditionalDirs: true},
			}}, nil
		case leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure:
			return &leapmuxv1.GetAccountStoreResponse{
				Level: &leapmuxv1.AccountStoreLevel{
					Status: leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY,
					LaunchDefaults: &leapmuxv1.LaunchDefaults{
						NewTabs: &leapmuxv1.LaunchDefault{
							Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
							Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
						},
					},
				},
			}, nil
		case leapmuxv1connect.WorkerFileServiceStatFileProcedure:
			var req leapmuxv1.StatFileRequest
			if err := proto.Unmarshal(body, &req); err != nil {
				return nil, err
			}
			return &leapmuxv1.StatFileResponse{
				Info: &leapmuxv1.FileInfo{IsDir: true}, CanonicalPath: req.GetPath(),
			}, nil
		case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
			var req leapmuxv1.OpenAgentRequest
			if err := proto.Unmarshal(body, &req); err != nil {
				return nil, err
			}
			recordTemplatePublication(state, req.GetCreation(), leapmuxv1.TabType_TAB_TYPE_AGENT)
			opened = append(opened, &req)
			return &leapmuxv1.OpenAgentResponse{
				Agent:       &leapmuxv1.AgentInfo{Id: req.GetCreation().GetTabId(), WorkerId: "worker-A"},
				Publication: launchRecoveryPublication(&req),
			}, nil
		case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
			var agents []*leapmuxv1.AgentInfo
			for _, req := range opened {
				agents = append(agents, &leapmuxv1.AgentInfo{
					Id:     req.GetCreation().GetTabId(),
					Status: leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE,
				})
			}
			return &leapmuxv1.ListAgentsResponse{Agents: agents}, nil
		default:
			return nil, fmt.Errorf("unexpected Worker method %s", method)
		}
	}})

	const template = `tabs:
  - type: agent
    title: Default Agent With Extra Dir
    working_dir: /repo
    additional_dirs:
      - /extra
`
	runControlIn(t, template, "workspace", "apply", "-", "--workspace", "id:"+workspaceID, "--worker", "id:worker-A", "--json").ok(t)
	require.Len(t, opened, 1)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, opened[0].GetLaunch().GetAgentProvider())
	assert.Equal(t, []string{"/extra"}, opened[0].GetLaunch().GetAdditionalDirs())
}

func TestWorkspaceApplyInterleavedWorkers(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		t.Run(fmt.Sprintf("pinned=%t", pinned), func(t *testing.T) {
			f := newTabCloseLayoutFixture(t)
			a := storetest.SeedWorker(t, f.store, f.owner.String()).ID
			b := storetest.SeedWorker(t, f.store, f.owner.String()).ID
			f.commit(t, cmdSplitTile(f.rootNodeID, leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL, "left", "right", []float64{.5, .5}))
			hub, _ := f.engineHub(t, a, b)
			startSpawnIPC(t, hub, nil)
			client, err := control.NewClientFromEnv("")
			require.NoError(t, err)
			call := &layoutCall{ctx: t.Context(), c: client, bs: &LayoutBootstrap{ClientID: "template:layout"}}
			opened := []openedTab{
				{ID: "a1", Type: "terminal", WorkspaceID: f.workspaceID, WorkerID: a, TileID: "left"},
				{ID: "b1", Type: "terminal", WorkspaceID: f.workspaceID, WorkerID: b, TileID: "right"},
				{ID: "a2", Type: "terminal", WorkspaceID: f.workspaceID, WorkerID: a, TileID: "left"},
			}
			for _, i := range []int{1, 0, 2} {
				row := &opened[i]
				creation := f.creation(row.ID, "")
				creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: row.TileID}
				pub, err := f.engine.PublishTab(t.Context(), f.owner, row.WorkerID, &leapmuxv1.TabPublication{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, Creation: creation, InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}}}, allowTabCloseFixtureReach)
				require.NoError(t, err)
				require.NotNil(t, pub.GetPublished())
				row.Position = pub.GetPublished().Position
			}
			require.Less(t, opened[1].Position, opened[0].Position)
			template := []templateTab{{Pinned: pinned}, {Pinned: pinned}, {}}
			step, err := finalizeTemplateTabs(call, f.workspaceID, template, opened)
			require.NoError(t, err, step)
			snapshot := indexLayoutSnapshot(f.snapshot(t))
			for i, tab := range opened {
				record := snapshot.Tabs[tab.ID]
				assert.Equal(t, tab.TileID, record.TileId)
				assert.Equal(t, template[i].Pinned, record.Pinned)
				assert.Equal(t, tab.Position, record.Position)
				if i > 0 && template[i-1].Pinned == template[i].Pinned {
					assert.Less(t, opened[i-1].Position, tab.Position)
				}
			}
		})
	}
}
