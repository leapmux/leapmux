package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// checkoutMoveEnv is a Hub that applies the moves to its layout, and the Workers of its tabs. The
// workspace "source" holds every tab.
type checkoutMoveEnv struct {
	mu     sync.Mutex
	layout *stateBuilder
	hub    *recordingHub
	url    string
	titles *fakeTitles
	// checkouts maps the root of each checkout to its tabs, and branches to its branch. A checkout
	// without tabs exists on the Worker only.
	checkouts map[string][]string
	branches  map[string]string
	// defaultBase is the base of the repository. An empty one is a repository without a default.
	defaultBase string
	// archived reports that the source is in the archive.
	archived bool
	// refuse holds the tabs whose move the Hub refuses, and refuseParent those whose parent.
	refuse, refuseParent map[string]bool
	created              []*leapmuxv1.CreateWorkspaceRequest
	// unread holds the tabs whose checkout the Worker cannot read.
	unread map[string]bool
	// lostCreations is how many creations lose their answer, and noSnapshot fails each read of the
	// layout after a creation.
	lostCreations int
	noSnapshot    bool
	// log holds the applied changes in order.
	log           []string
	beforeCommand func(*leapmuxv1.LayoutCommand)
	loseReply     func(*leapmuxv1.LayoutCommand) bool
	lostKey       string
}

var (
	moveSource = fullTestID("source")
	// rootTab works in the checkout with child and grandchild below it, and subagent is a view of
	// one of its subagents. second is another root of the checkout. other works in the main
	// checkout, and guest is a child of other that works in the moved checkout.
	rootTab, childTab, grandchildTab = fullTestID("root"), fullTestID("child"), fullTestID("grandchild")
	subagentTab, secondTab           = fullTestID("subagent"), fullTestID("second")
	otherTab, guestTab               = fullTestID("other"), fullTestID("guest")
)

const (
	movedCheckout = "/src/app/worktrees/pkce"
	mainCheckout  = "/src/app"
)

func newCheckoutMoveEnv(t *testing.T) *checkoutMoveEnv {
	t.Helper()
	agent, terminal, file := leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL, leapmuxv1.TabType_TAB_TYPE_FILE
	b := newStateBuilder().workspace(moveSource, "source-tile").leafNode("source-tile", "", "a").
		tabOnWorker(otherTab, "source-tile", "worker-A", agent).
		tabOnWorker(rootTab, "source-tile", "worker-A", agent).
		tabOnWorker(childTab, "source-tile", "worker-A", terminal).
		tabOnWorker(grandchildTab, "source-tile", "worker-A", file).
		nativeTabOnWorker(subagentTab, rootTab, "source-tile", "worker-A").
		tabOnWorker(secondTab, "source-tile", "worker-A", terminal).
		tabOnWorker(guestTab, "source-tile", "worker-A", file)
	for i, id := range []string{otherTab, rootTab, childTab, grandchildTab, subagentTab, secondTab, guestTab} {
		b.tabRecord(id).Position = string(rune('b' + i))
	}
	b.tabRecord(childTab).ParentTabId = rootTab
	b.tabRecord(grandchildTab).ParentTabId = childTab
	b.tabRecord(guestTab).ParentTabId = otherTab
	e := &checkoutMoveEnv{
		layout: b,
		checkouts: map[string][]string{
			mainCheckout:  {otherTab},
			movedCheckout: {rootTab, childTab, grandchildTab, secondTab, guestTab},
		},
		branches:    map[string]string{movedCheckout: "feat/pkce", mainCheckout: "main"},
		defaultBase: "origin/main",
		refuse:      map[string]bool{}, refuseParent: map[string]bool{}, unread: map[string]bool{},
	}
	e.hub = &recordingHub{answer: e.answer}
	harness := startHubChannelHarness(t, e.hub, e)
	harness.dispatcher.Handle(leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure, channel.Registration{}, e.DispatchWith)
	e.url, e.titles = harness.url, harness.titles
	return e
}

func (e *checkoutMoveEnv) answer(procedure string, payload []byte) (proto.Message, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch procedure {
	case leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure:
		return &leapmuxv1.GetWorkspaceResponse{Workspace: &leapmuxv1.Workspace{Id: moveSource}}, nil
	case leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure:
		return &leapmuxv1.ListWorkspacesResponse{Workspaces: []*leapmuxv1.Workspace{{Id: moveSource}}}, nil
	case leapmuxv1connect.WorkerManagementServiceListWorkersProcedure:
		return &leapmuxv1.ListWorkersResponse{Workers: onlineWorkers("worker-A", "worker-B"), Page: &leapmuxv1.PageResponse{}}, nil
	case leapmuxv1connect.SectionServiceListSectionsProcedure:
		section := "progress"
		if e.archived {
			section = "archive"
		}
		return &leapmuxv1.ListSectionsResponse{
			Sections: []*leapmuxv1.Section{
				{Id: "progress", Name: "In Progress", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS},
				{Id: "archive", Name: "Archived", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED},
			},
			Items: []*leapmuxv1.SectionItem{{WorkspaceId: moveSource, SectionId: section}},
		}, nil
	case leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure:
		if e.noSnapshot && len(e.created) > 0 {
			return nil, connect.NewError(connect.CodeUnavailable, "the Hub is busy")
		}
		return &leapmuxv1.GetLayoutSnapshotResponse{Snapshot: proto.Clone(e.layout.st).(*leapmuxv1.LayoutStateSnapshot)}, nil
	case leapmuxv1connect.WorkspaceServiceCreateWorkspaceProcedure:
		in := &leapmuxv1.CreateWorkspaceRequest{}
		if err := proto.Unmarshal(payload, in); err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(e.created, func(other *leapmuxv1.CreateWorkspaceRequest) bool {
			return other.GetWorkspaceId() == in.GetWorkspaceId()
		}) {
			e.created = append(e.created, in)
			e.layout.workspace(in.GetWorkspaceId(), "new-tile").leafNode("new-tile", "", "a")
		}
		if e.lostCreations > 0 {
			e.lostCreations--
			return nil, connect.NewError(connect.CodeUnavailable, "the connection ended")
		}
		return &leapmuxv1.CreateWorkspaceResponse{Workspace: &leapmuxv1.Workspace{Id: in.GetWorkspaceId()}}, nil
	case leapmuxv1connect.WorkspaceServiceMoveWorkspaceProcedure:
		in := &leapmuxv1.MoveWorkspaceRequest{}
		if err := proto.Unmarshal(payload, in); err != nil {
			return nil, err
		}
		e.log = append(e.log, "archive "+in.GetSectionId())
		return &leapmuxv1.MoveWorkspaceResponse{}, nil
	case leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure:
		in := &leapmuxv1.ExecuteLayoutCommandsRequest{}
		if err := proto.Unmarshal(payload, in); err != nil {
			return nil, err
		}
		response := &leapmuxv1.ExecuteLayoutCommandsResponse{}
		for _, envelope := range in.GetCommands() {
			cmd := envelope.GetCommand()
			if e.lostKey != "" && e.lostKey == envelope.GetIdempotencyKey() {
				return nil, connect.NewError(connect.CodeUnavailable, "lost reply")
			}
			if e.beforeCommand != nil {
				e.beforeCommand(cmd)
			}
			result := e.apply(cmd)
			if e.loseReply != nil && e.loseReply(cmd) {
				e.lostKey = envelope.GetIdempotencyKey()
				return nil, connect.NewError(connect.CodeUnavailable, "lost reply")
			}
			result.ClientSeq = envelope.ClientSeq
			result.IdempotencyKey = envelope.IdempotencyKey
			response.Results = append(response.Results, result)
		}
		return response, nil
	default:
		return nil, connect.NewError(connect.CodeUnimplemented, procedure)
	}
}

// apply follows execMoveTab and execSetTabParent of the Hub.
func (e *checkoutMoveEnv) apply(command *leapmuxv1.LayoutCommand) *leapmuxv1.LayoutCommandResult {
	rejected := &leapmuxv1.LayoutCommandResult{Outcome: &leapmuxv1.LayoutCommandResult_Rejected{Rejected: &leapmuxv1.LayoutCommandRejected{
		Reason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, Message: "refused by the test",
	}}}
	if move := command.GetMoveTab(); move != nil {
		row := e.layout.tabRecord(move.GetTab().GetTabId())
		if e.refuse[row.GetTab().GetTabId()] || !move.GetClearSeparatedParents() {
			return rejected
		}
		if row.WorkspaceId != move.SourceWorkspaceId || row.TileId != move.SourceTileId || move.TargetWorkspaceId != e.created[0].WorkspaceId || move.TargetTileId != "new-tile" {
			return rejected
		}
		if ordinaryTabRecord(row) {
			expected := move.ExpectedHierarchy
			if expected == nil || expected.ParentRev != row.ParentRev || expected.ParentTabId != row.ParentTabId {
				return rejected
			}
			count := 0
			for _, child := range e.layout.st.Tabs {
				if child.ParentTabId != row.Tab.TabId {
					continue
				}
				count++
				if !slices.ContainsFunc(expected.Children, func(ref *leapmuxv1.SidebarTabRef) bool {
					return proto.Equal(ref.Tab, child.Tab) && ref.ParentRev == child.ParentRev && ref.ParentTabId == child.ParentTabId
				}) {
					return rejected
				}
			}
			if count != len(expected.Children) {
				return rejected
			}
		} else if move.ExpectedHierarchy != nil {
			return rejected
		}
		row.TileId = move.GetTargetTileId()
		row.WorkspaceId = e.created[0].GetWorkspaceId()
		if ordinaryTabRecord(row) {
			if row.ParentTabId != "" {
				row.ParentRev++
				row.ParentTabId = ""
			}
			for _, other := range e.layout.st.Tabs {
				if other.GetParentTabId() == row.GetTab().GetTabId() {
					other.ParentRev++
					other.ParentTabId = ""
				}
			}
		}
		e.log = append(e.log, "move "+shortTestID(row.GetTab().GetTabId()))
	}
	if link := command.GetSetTabParent(); link != nil {
		row, parent := e.layout.tabRecord(link.GetTab().GetTabId()), e.layout.tabRecord(link.GetParentTabId())
		if !ordinaryTabRecord(row) || row.GetWorkspaceId() != parent.GetWorkspaceId() || e.refuseParent[row.GetTab().GetTabId()] {
			return rejected
		}
		if link.ExpectedParent == nil || link.ExpectedParent.WorkspaceId != row.WorkspaceId || link.ExpectedParent.ParentTabId != row.ParentTabId || link.ExpectedParent.ParentRev != row.ParentRev {
			return rejected
		}
		row.ParentRev++
		row.ParentTabId = link.GetParentTabId()
		e.log = append(e.log, "link "+shortTestID(row.GetTab().GetTabId()))
	}
	return movedResult("n", 0)
}

func shortTestID(id string) string { return strings.TrimRight(id, "0") }

func (e *checkoutMoveEnv) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerFileServiceStatFileProcedure:
		var in leapmuxv1.StatFileRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		canonical, ok := strings.CutPrefix(in.GetPath(), "~")
		if ok {
			canonical = "/src/app" + canonical
		}
		if !strings.HasPrefix(canonical, "/src") && !isWindowsWorkerPath(canonical) {
			_ = rw.SendError(int32(codes.NotFound), "no such file")
			return
		}
		writeProtoResponse(rw, &leapmuxv1.StatFileResponse{CanonicalPath: canonical, Info: &leapmuxv1.FileInfo{IsDir: isTestDir(canonical)}})
	case leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure:
		var in leapmuxv1.InspectTabsCloseRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		resp := &leapmuxv1.InspectTabsCloseResponse{}
		for root, tabs := range e.checkouts {
			// The Worker gives the short commit in place of the branch of a detached HEAD.
			review := &leapmuxv1.TabCloseCheckoutReview{CheckoutPath: root, BranchName: "0123abc"}
			for _, tab := range in.GetTabs() {
				if slices.Contains(tabs, tab.GetTabId()) {
					review.Tabs = append(review.Tabs, tab)
				}
			}
			if len(review.GetTabs()) > 0 {
				resp.Checkouts = append(resp.Checkouts, review)
			}
		}
		for _, tab := range in.GetTabs() {
			if e.unread[tab.GetTabId()] {
				resp.Items = append(resp.Items, &leapmuxv1.TabCloseInspection{Tab: tab, ErrorHint: "git took too long"})
			}
		}
		writeProtoResponse(rw, resp)
	case leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure:
		var in leapmuxv1.GetGitInfoRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		if in.GetPath() == "D:" {
			_ = rw.SendError(int32(codes.PermissionDenied), "access denied: the path is not absolute")
			return
		}
		if !isTestDir(in.GetPath()) {
			_ = rw.SendError(int32(codes.Internal), "cannot change to '"+in.GetPath()+"': Not a directory")
			return
		}
		root := e.checkoutRoot(in.GetPath())
		if root == "" {
			writeProtoResponse(rw, &leapmuxv1.GetGitInfoResponse{CheckoutDiscovery: leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_NO_WORKTREE})
			return
		}
		writeProtoResponse(rw, &leapmuxv1.GetGitInfoResponse{IsGitRepo: true, RepoRoot: mainCheckout, CheckoutRoot: root, AttachedBranch: e.branches[root]})
	case leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure:
		var in leapmuxv1.ListGitBranchChangesRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		if e.defaultBase == "" || in.GetBaseRef() != "" {
			_ = rw.SendError(int32(codes.FailedPrecondition), "no default base")
			return
		}
		writeProtoResponse(rw, &leapmuxv1.ListGitBranchChangesResponse{BaseRef: e.defaultBase})
	default:
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}

// isTestDir reports whether a path of the Worker is a folder. Only a file has an extension there.
func isTestDir(p string) bool { return path.Ext(p) == "" }

// checkoutRoot returns the innermost checkout that holds dir, as Git finds it, or "".
func (e *checkoutMoveEnv) checkoutRoot(dir string) string {
	innermost := ""
	for root := range e.checkouts {
		if _, inside := relativeWorkerPath(root, dir); inside && len(root) > len(innermost) {
			innermost = root
		}
	}
	return innermost
}

func (e *checkoutMoveEnv) run(t *testing.T, args ...string) cliOutcome {
	t.Helper()
	return runControl(t, append([]string{"workspace", "move-checkout", "--hub", e.url}, args...)...)
}

// placement returns the parent of each tab of a workspace.
func (e *checkoutMoveEnv) placement(workspaceID string) map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	tabs := map[string]string{}
	for _, row := range e.layout.st.Tabs {
		if row.GetWorkspaceId() == workspaceID {
			tabs[shortTestID(row.GetTab().GetTabId())] = shortTestID(row.GetParentTabId())
		}
	}
	return tabs
}

func (e *checkoutMoveEnv) createdTitle(t *testing.T) string {
	t.Helper()
	require.Len(t, e.created, 1)
	return e.titles.title(e.created[0].GetWorkspaceId())
}

func TestWorkspaceMoveCheckout_MovesEachRootWithTheTabsBelowIt(t *testing.T) {
	e := newCheckoutMoveEnv(t)
	data := e.run(t, "id:"+moveSource, movedCheckout+"/src/login.ts").Data(t)
	created := e.created[0]
	assert.Equal(t, created.GetWorkspaceId(), data["id"])
	assert.Equal(t, "feat/pkce", data["title"])
	assert.Equal(t, false, data["archived"])
	assert.NotContains(t, data, "stayed")
	assert.Len(t, data["moved"], 5)
	assert.Equal(t, "feat/pkce", e.createdTitle(t))
	assert.Equal(t, "progress", created.GetSectionId(), "the new workspace stands beside the old one")

	assert.Equal(t, map[string]string{"root": "", "child": "root", "grandchild": "child", "subagent": "", "second": ""}, e.placement(created.GetWorkspaceId()))
	assert.Equal(t, map[string]string{"other": "", "guest": "other"}, e.placement(moveSource), "a tab stays with the tab that it belongs to")
	assert.Equal(t, []string{"move root", "move child", "move grandchild", "link grandchild", "link child", "move subagent", "move second"}, e.log)
}

func TestWorkspaceMoveCheckout_ConcurrentParentEdit(t *testing.T) {
	for _, phase := range []string{"parent", "child", "restore"} {
		t.Run(phase, func(t *testing.T) {
			e := newCheckoutMoveEnv(t)
			e.layout.tabRecord(guestTab).ParentTabId = rootTab
			child := e.layout.tabRecord(childTab)
			child.ParentRev = 4
			e.beforeCommand = func(cmd *leapmuxv1.LayoutCommand) {
				moved := cmd.GetMoveTab().GetTab().GetTabId()
				switch {
				case phase == "parent" && moved == rootTab:
					child.ParentTabId = ""
					child.ParentRev++
				case phase == "child" && moved == childTab:
					child.ParentTabId = otherTab
					child.ParentRev++
				case phase == "restore" && cmd.GetSetTabParent().GetTab().GetTabId() == childTab:
					child.ParentRev += 2
				}
			}
			out := e.run(t, "id:"+moveSource, movedCheckout)
			assert.Contains(t, e.log, "move second")
			switch phase {
			case "parent":
				assert.NotContains(t, e.log, "move root")
				assert.Equal(t, "root", e.placement(moveSource)["guest"])
				assert.Empty(t, child.GetParentTabId())
			case "child":
				assert.Equal(t, moveSource, child.GetWorkspaceId())
				assert.Equal(t, otherTab, child.GetParentTabId())
				assert.NotContains(t, e.log, "move grandchild")
			case "restore":
				assert.Equal(t, e.created[0].GetWorkspaceId(), child.GetWorkspaceId())
				assert.Empty(t, child.GetParentTabId())
				assert.Contains(t, out.Stderr, "no longer belongs")
			}
		})
	}
}

func TestWorkspaceMoveCheckout_LostReply(t *testing.T) {
	for _, operation := range []string{"move", "restore"} {
		for _, failRead := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/failRead=%t", operation, failRead), func(t *testing.T) {
				e := newCheckoutMoveEnv(t)
				e.loseReply = func(cmd *leapmuxv1.LayoutCommand) bool {
					e.noSnapshot = failRead
					if operation == "move" {
						return cmd.GetMoveTab().GetTab().GetTabId() == rootTab
					}
					return cmd.GetSetTabParent().GetTab().GetTabId() == childTab
				}
				out := e.run(t, "id:"+moveSource, movedCheckout, "--archive")
				require.NotEmpty(t, e.lostKey)
				report := out.Stdout + out.Stderr
				assert.Contains(t, report, moveSource)
				if failRead {
					assert.NotContains(t, report, "currently in workspace")
					assert.NotContains(t, report, "absent from both")
				} else {
					assert.Contains(t, report, "currently in workspace")
				}
				assert.Equal(t, cli.ExitCode(cli.CodeConflict), out.Code)
				assert.Contains(t, e.log, "move second")
				assert.NotContains(t, e.log, "archive archive")
				assert.Contains(t, out.Stdout+out.Stderr, e.created[0].GetWorkspaceId())
				assert.Regexp(t, "confirm|uncertain|unknown", out.Stdout+out.Stderr)
				if operation == "move" {
					assert.Contains(t, report, rootTab)
					assert.Contains(t, e.log, "move root")
					assert.NotContains(t, e.log, "move child")
					assert.NotContains(t, out.Stderr, "did not move")
				} else {
					assert.Contains(t, report, childTab)
					assert.Contains(t, e.log, "link child")
					assert.NotContains(t, out.Stderr, "no longer belongs")
				}
			})
		}
	}
}

func TestWorkspaceMoveCheckout_ArchivesAfterTheLastMove(t *testing.T) {
	e := newCheckoutMoveEnv(t)
	e.branches[movedCheckout] = ""
	data := e.run(t, "id:"+moveSource, "~/worktrees/pkce", "--archive").Data(t)
	assert.Equal(t, true, data["archived"])
	assert.Equal(t, "app", data["title"], "a detached HEAD has no branch, so the folder of the repository gives the title")
	assert.Equal(t, "archive archive", e.log[len(e.log)-1])
}

func TestWorkspaceMoveCheckout_ArchivesNothingAfterARefusedMove(t *testing.T) {
	e := newCheckoutMoveEnv(t)
	e.refuse[childTab] = true
	out := e.run(t, "id:"+moveSource, movedCheckout, "--archive")
	assert.Equal(t, cli.ExitCode(cli.CodeConflict), out.Code)
	assert.Contains(t, out.Stdout, `"stayed":["`+childTab+`","`+grandchildTab+`"]`)
	assert.Contains(t, out.Stdout, `"archived":false`)
	assert.Contains(t, out.Stderr, "tab "+childTab+" did not move")
	assert.Equal(t, map[string]string{"root": "", "subagent": "", "second": ""}, e.placement(e.created[0].GetWorkspaceId()))
	assert.Equal(t, map[string]string{"other": "", "guest": "other", "child": "", "grandchild": "child"}, e.placement(moveSource))
	assert.NotContains(t, e.log, "archive archive")
}

func TestWorkspaceMoveCheckout_SaysThatATabLostItsParent(t *testing.T) {
	e := newCheckoutMoveEnv(t)
	e.refuseParent[childTab] = true
	out := e.run(t, "id:"+moveSource, movedCheckout)
	assert.Len(t, out.Data(t)["moved"], 5, "every tab moved")
	assert.Contains(t, out.Stderr, "tab "+childTab+" moved, but it no longer belongs to tab "+rootTab)
}

// idleWorktree leaves the nested worktree without tabs.
func idleWorktree(e *checkoutMoveEnv) { e.checkouts[movedCheckout] = nil }

func TestWorkspaceMoveCheckout_TakesTheInnerCheckout(t *testing.T) {
	inMain := map[string]string{"other": "", "guest": "other"}
	inWorktree := map[string]string{"root": "", "child": "root", "grandchild": "child", "subagent": "", "second": ""}
	for _, tc := range []struct {
		name, path string
		change     func(e *checkoutMoveEnv)
		// title is the folder of the repository for the outer checkout, because the name of its
		// default branch says nothing about the work.
		title string
		moved map[string]string
	}{
		{name: "the outer checkout", path: mainCheckout, title: "app", moved: inMain},
		{name: "a file in the outer checkout", path: mainCheckout + "/main.go", title: "app", moved: inMain},
		{name: "the folder of the worktrees", path: mainCheckout + "/worktrees", title: "app", moved: inMain},
		{name: "the outer checkout of an idle worktree", path: mainCheckout, change: idleWorktree, title: "app", moved: inMain},
		{name: "the folder of an idle worktree", path: mainCheckout + "/worktrees", change: idleWorktree, title: "app", moved: inMain},
		{name: "the nested worktree", path: movedCheckout, title: "feat/pkce", moved: inWorktree},
		{name: "a folder in the nested worktree", path: movedCheckout + "/src", title: "feat/pkce", moved: inWorktree},
		{name: "a file at the root of the nested worktree", path: movedCheckout + "/main.go", title: "feat/pkce", moved: inWorktree},
		{
			name: "a file at the root of a Windows drive", path: `D:\main.go`, title: "app", moved: inMain,
			change: func(e *checkoutMoveEnv) { e.checkouts = map[string][]string{"D:/": {otherTab}} },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newCheckoutMoveEnv(t)
			if tc.change != nil {
				tc.change(e)
			}
			e.run(t, "id:"+moveSource, tc.path).Data(t)
			assert.Equal(t, tc.title, e.createdTitle(t))
			assert.Equal(t, tc.moved, e.placement(e.created[0].GetWorkspaceId()))
		})
	}
}

func TestWorkspaceMoveCheckout_TakesTheBranchOfARepositoryWithoutADefault(t *testing.T) {
	e := newCheckoutMoveEnv(t)
	e.defaultBase = ""
	assert.Equal(t, "main", e.run(t, "id:"+moveSource, mainCheckout).Data(t)["title"])
}

func TestWorkspaceMoveCheckout_TakesTheRepositoryForAWorktreeOnTheDefaultBranch(t *testing.T) {
	e := newCheckoutMoveEnv(t)
	e.branches[movedCheckout] = "main"
	assert.Equal(t, "app", e.run(t, "id:"+moveSource, movedCheckout).Data(t)["title"])
}

func TestCheckoutTitle_Conformance(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(testutil.RepoPath(t, "testdata", "checkout_title_conformance.json"))
	require.NoError(t, err)
	var corpus struct {
		Cases []struct{ Name, RepoRoot, Branch, DefaultBase, Title string } `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(raw, &corpus))
	require.NotEmpty(t, corpus.Cases)
	for _, tc := range corpus.Cases {
		assert.Equal(t, tc.Title, checkoutTitle(tc.RepoRoot, tc.Branch, tc.DefaultBase), tc.Name)
	}
}

func TestWorkspaceMoveCheckout_AsksForTheWorkerWhenTwoHaveThePath(t *testing.T) {
	e := newCheckoutMoveEnv(t)
	e.layout.tabRecord(secondTab).WorkerId = "worker-B"
	f := e.run(t, "id:"+moveSource, movedCheckout).requireFailure(t, cli.CodeAmbiguousTarget)
	assert.Contains(t, strings.Join(f.Hints, "\n"), "--worker")
	assert.Len(t, f.Candidates, 2)
	assert.Empty(t, e.created)

	e.run(t, "id:"+moveSource, movedCheckout, "--worker", "id:worker-B").Data(t)
	assert.Equal(t, map[string]string{"second": ""}, e.placement(e.created[0].GetWorkspaceId()))
}

// Each refusal comes before the new workspace, so it leaves nothing behind and stops no tab.
func TestWorkspaceMoveCheckout_Refusals(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		change     func(e *checkoutMoveEnv)
		code       cli.Code
		message    string
		hint       string
	}{
		{name: "a relative path", path: "worktrees/pkce", code: cli.CodeUsage, message: "is not an absolute path on the Worker"},
		{name: "a path outside every checkout", path: "/src/elsewhere", code: cli.CodeNotFound, message: "works in a Git checkout that holds /src/elsewhere"},
		{name: "a file outside every checkout", path: "/src/notes.txt", code: cli.CodeNotFound, message: "works in a Git checkout that holds /src/notes.txt"},
		{name: "a folder that holds a checkout", path: "/src", code: cli.CodeNotFound, message: "works in a Git checkout that holds /src"},
		{name: "a nested worktree that no tab uses", path: movedCheckout, change: idleWorktree, code: cli.CodeNotFound, message: "works in a Git checkout that holds " + movedCheckout},
		{name: "a file in a nested worktree that no tab uses", path: movedCheckout + "/src/login.ts", change: idleWorktree, code: cli.CodeNotFound, message: "works in a Git checkout that holds " + movedCheckout},
		{name: "a path that no Worker has", path: "/nowhere", code: cli.CodeNotFound, message: "works in a Git checkout that holds /nowhere"},
		{
			name: "every tab of the workspace", path: movedCheckout, code: cli.CodeConflict, message: "holds every tab of workspace", hint: "leapmux workspace archive",
			change: func(e *checkoutMoveEnv) {
				e.layout.st.Tabs = slices.DeleteFunc(e.layout.st.Tabs, func(row *leapmuxv1.LayoutTabRecord) bool {
					return row.GetTab().GetTabId() == otherTab || row.GetTab().GetTabId() == guestTab
				})
			},
		},
		{
			name: "only tabs below a tab of another checkout", path: movedCheckout, code: cli.CodeConflict, message: "belongs to a tab of another checkout",
			change: func(e *checkoutMoveEnv) { e.checkouts[movedCheckout] = []string{guestTab} },
		},
		{
			name: "an archived workspace", path: movedCheckout, code: cli.CodeConflict, message: "is archived", hint: "leapmux workspace unarchive",
			change: func(e *checkoutMoveEnv) { e.archived = true },
		},
	} {
		for _, flags := range [][]string{nil, {"--archive"}} {
			t.Run(strings.Join(append([]string{tc.name}, flags...), " "), func(t *testing.T) {
				e := newCheckoutMoveEnv(t)
				if tc.change != nil {
					tc.change(e)
				}
				f := e.run(t, append([]string{"id:" + moveSource, tc.path}, flags...)...).requireFailure(t, tc.code)
				assert.Contains(t, f.Message, tc.message)
				assert.Contains(t, strings.Join(f.Hints, "\n"), tc.hint)
				assert.Empty(t, e.created)
				assert.Empty(t, e.log)
			})
		}
	}
}

// The tab can belong to the checkout, so a move without it would leave its work behind unnoticed.
func TestWorkspaceMoveCheckout_RefusesWhileTheCheckoutOfATabIsNotKnown(t *testing.T) {
	e := newCheckoutMoveEnv(t)
	e.checkouts[movedCheckout] = []string{rootTab, childTab, grandchildTab, guestTab}
	e.unread[secondTab] = true
	f := e.run(t, "id:"+moveSource, movedCheckout, "--archive").requireFailure(t, cli.CodeUnavailable)
	assert.Contains(t, f.Message, secondTab)
	assert.Contains(t, f.Message, "git took too long")
	assert.Empty(t, e.created)
	assert.Empty(t, e.log)
}

func TestWorkspaceMoveCheckout_RepeatsACreationWhoseAnswerIsLost(t *testing.T) {
	e := newCheckoutMoveEnv(t)
	e.lostCreations = 1
	data := e.run(t, "id:"+moveSource, movedCheckout).Data(t)
	require.Len(t, e.created, 1, "the second request has the ID of the first one")
	assert.Equal(t, e.created[0].GetWorkspaceId(), data["id"])
}

func TestWorkspaceMoveCheckout_GivesTheNewWorkspaceWhenNoTabMoved(t *testing.T) {
	e := newCheckoutMoveEnv(t)
	e.noSnapshot = true
	f := e.run(t, "id:"+moveSource, movedCheckout).requireFailure(t, cli.CodeUnavailable)
	require.Len(t, e.created, 1)
	id := e.created[0].GetWorkspaceId()
	assert.Contains(t, f.Message, "workspace "+id+" exists now, but no tab moved")
	assert.Contains(t, strings.Join(f.Hints, "\n"), "leapmux workspace delete "+id)
}

func TestWorkspaceMoveCheckout_AProcessInATabMovesNothing(t *testing.T) {
	hub := &recordingHub{}
	startSpawnIPC(t, hub, nil)
	f := runControl(t, "workspace", "move-checkout", "id:"+moveSource, movedCheckout).requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, f.Message, "a process in a LeapMux tab cannot")
	assert.Empty(t, hub.called())
}

func TestWorkspaceMoveCheckout_QuietOutputGivesTheNewWorkspace(t *testing.T) {
	e := newCheckoutMoveEnv(t)
	out := runControlText(t, "workspace", "move-checkout", "--hub", e.url, "id:"+moveSource, movedCheckout, "-q")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.Equal(t, e.created[0].GetWorkspaceId()+"\n", out.Stdout)
}

func TestWorkspaceMoveCheckout_RequiresMatchingReceipts(t *testing.T) {
	for _, scenario := range []string{"missing", "empty", "key", "sequence"} {
		t.Run(scenario, func(t *testing.T) {
			client, calls := newLayoutSubmitTestClientWithResponder(t, func(request *leapmuxv1.ExecuteLayoutCommandsRequest) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
				env := request.Commands[0]
				result := movedResult("n", 0)
				result.IdempotencyKey, result.ClientSeq = env.IdempotencyKey, env.ClientSeq
				switch scenario {
				case "missing":
					return &leapmuxv1.ExecuteLayoutCommandsResponse{}, nil
				case "empty":
					result.Outcome = nil
				case "key":
					result.IdempotencyKey = "other"
				case "sequence":
					result.ClientSeq++
				}
				return &leapmuxv1.ExecuteLayoutCommandsResponse{Results: []*leapmuxv1.LayoutCommandResult{result}}, nil
			})
			call := &layoutCall{ctx: t.Context(), c: client, bs: &LayoutBootstrap{ClientID: "test:layout"}}
			move := checkoutMove{layout: call, workspaceID: "dest", tileID: "new-tile"}
			row := func(id, parent string) *leapmuxv1.LayoutTabRecord {
				return &leapmuxv1.LayoutTabRecord{Tab: &leapmuxv1.TabIdent{TabId: id, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, WorkspaceId: moveSource, TileId: "old-tile", ParentTabId: parent}
			}
			tree := &tabTree{row: row(rootTab, ""), children: []*tabTree{{row: row(childTab, rootTab), detached: true}}}
			assert.False(t, move.moveTree(tree))
			assert.Empty(t, move.moved)
			assert.Empty(t, move.stayed)
			assert.Equal(t, []string{rootTab}, move.uncertain)
			require.Len(t, calls, 1)
		})
	}
}
