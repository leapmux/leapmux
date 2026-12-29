package cmd

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/util/validate"
)

func newWorkspaceMoveCheckoutLeaf() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:     "move-checkout <workspace> <path>",
		Short:   "Move the tabs of one checkout to a new workspace",
		Mutates: true,
		Long: `Create a workspace, and move the tabs of one checkout to it. The new workspace has
the branch as its title, or the folder of the repository when the checkout is on
the default branch or has a detached HEAD. A tab moves together with the tabs that belong to it.

--archive also archives the new workspace after every tab moved, which stops its
agents and terminals. When a tab does not move, the command archives nothing.`,
		Args: map[string]string{
			"path": "The checkout, or a file or a folder in it: an absolute path on the Worker.",
		},
		Examples: []cli.Example{
			{Command: "leapmux workspace move-checkout 9f3kQ2aB ~/src/app-worktrees/pkce"},
			{Comment: "Put finished work away.", Command: "leapmux workspace move-checkout 9f3kQ2aB ~/src/app-worktrees/pkce --archive"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("archive", false, "archive the new workspace after every tab moved, which stops its agents and terminals")
			fs.String(workerFlag, "", "the Worker of the checkout, when more than one Worker has the path: "+workerSelectorForms)
		},
		Complete: completeTargets,
		Run:      runWorkspaceMoveCheckout,
	})
}

// checkoutMoveResult is the result of `workspace move-checkout`.
type checkoutMoveResult struct {
	// ID is the new workspace.
	ID    string   `json:"id"`
	Title string   `json:"title"`
	Moved []string `json:"moved"`
	// Stayed lists the tabs that did not move.
	Stayed   []string `json:"stayed,omitempty"`
	Archived bool     `json:"archived"`
}

func (r checkoutMoveResult) QuietLines() []string { return []string{r.ID} }

func runWorkspaceMoveCheckout(inv *cli.Invocation) (any, error) {
	location, err := requireNonEmptyArg(inv, "path")
	if err != nil {
		return nil, err
	}
	if !isAbsoluteWorkerPath(location) {
		return nil, cli.Usagef("%q is not an absolute path on the Worker", location)
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	if _, err := workspaceOwnerClient(s.c); err != nil {
		return nil, err
	}
	source, sections, err := s.resolveWorkspaceAndSections(inv.Arg("workspace"), true)
	if err != nil {
		return nil, err
	}
	places := indexSections(sections)
	if places.isArchived(source.ID) {
		return nil, cli.Newf(cli.CodeConflict, "workspace %s is archived, so its tabs cannot move", source.ID).
			WithHint("restore it first: leapmux workspace unarchive %s", source.ID)
	}
	var archive *leapmuxv1.Section
	if boolFlag(inv, "archive") {
		if archive = findSectionByType(sections.GetSections(), leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED); archive == nil {
			return nil, cli.Newf(cli.CodeNotFound, "no Archived sidebar section exists for this account")
		}
	}
	layout, err := s.openLayout(source.ID)
	if err != nil {
		return nil, err
	}
	tabs := liveTabsOfWorkspace(layout.bs.State, source.ID)
	checkout, err := s.findTabCheckout(layout.bs.State, source.ID, tabs, location)
	if err != nil {
		return nil, err
	}
	trees := checkoutTabTrees(layout.bs.State, tabs, checkout.tabs)
	if len(trees) == 0 {
		return nil, cli.Newf(cli.CodeConflict, "every tab of the checkout %s belongs to a tab of another checkout, and moves only with that tab", checkout.path)
	}
	if countTabTrees(trees) == len(tabs) {
		return nil, cli.Newf(cli.CodeConflict, "the checkout %s holds every tab of workspace %s, so the workspace would be empty after the move", checkout.path, source.ID).
			WithHint("archive it with \"leapmux workspace archive %[1]s\", or rename it with \"leapmux workspace rename %[1]s <title>\"", source.ID)
	}

	created, err := s.createWorkspace(checkoutTitle(checkout.repoRoot, checkout.branch, checkout.defaultBase), places.sectionOf(source.ID).GetId(), checkout.workerID)
	if err != nil {
		return nil, err
	}
	move, err := s.openCheckoutMove(created.id)
	if err != nil {
		return nil, cli.Wrap(cli.FromError(err).Code, err, "workspace "+created.id+" exists now, but no tab moved").
			WithHint("delete it before you try again: leapmux workspace delete %s", created.id)
	}
	reportMissingTitle(inv.Printer, created)
	for _, tree := range trees {
		move.moveTree(tree)
	}
	result := checkoutMoveResult{ID: created.id, Title: created.shownTitle(), Moved: move.moved, Stayed: move.stayed}
	for _, notice := range move.notices {
		_ = inv.Printer.Notice("%s", notice)
	}
	if len(result.Stayed) > 0 {
		if err := inv.Printer.Result(result); err != nil {
			return nil, err
		}
		return nil, &cli.ExitStatus{Code: cli.ExitCode(cli.CodeConflict)}
	}
	if archive != nil {
		if _, err := s.moveWorkspace(result.ID, archive, "", leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE); err != nil {
			return nil, cli.Wrap(cli.FromError(err).Code, err, "the tabs moved to workspace "+result.ID+", but it was not archived").
				WithHint("leapmux workspace archive %s", result.ID)
		}
		result.Archived = true
	}
	return result, nil
}

// tabCheckout is a Git checkout that tabs of a workspace use.
type tabCheckout struct {
	workerID string
	// path is the root of the checkout, with slashes.
	path string
	// repoRoot is the root of the repository, which its linked worktrees share.
	repoRoot string
	// branch is empty while HEAD is detached.
	branch string
	// defaultBase is the base that the Worker uses when nobody chooses one, such as origin/main. It
	// is empty for a repository without one.
	defaultBase string
	// tabs holds the IDs of the tabs that work in the checkout.
	tabs map[string]bool
}

// checkoutTitle is the title of the workspace that gets the tabs of a checkout: its branch, or the
// folder of the repository on the default branch, whose name says nothing about the work. The app
// follows the same rule (frontend/src/lib/workspaceTitle.ts), and
// testdata/checkout_title_conformance.json holds the cases of both.
func checkoutTitle(repoRoot, branch, defaultBase string) string {
	// A bare repository is app.git, or the folder .git in app.
	folder := strings.TrimRight(slashWorkerPath(repoRoot), "/")
	folder = path.Base(strings.TrimRight(strings.TrimSuffix(folder, ".git"), "/"))
	if folder == "." || folder == "/" || isWindowsWorkerPath(folder+"/") {
		// The root of a disk has no name.
		folder = ""
	}
	names := []string{branch, folder}
	if branch == strings.TrimPrefix(defaultBase, "origin/") {
		names = []string{folder, branch}
	}
	for _, name := range names {
		if title := validate.CleanName(name); title != "" {
			return title
		}
	}
	return "New workspace"
}

// findTabCheckout finds the checkout of the workspace that holds location. Only the Workers of its
// tabs know the checkouts, so each of them must answer: the path can exist on more than one.
func (s *session) findTabCheckout(state *layoutSnapshot, workspaceID string, tabs []layoutTabRef, location string) (*tabCheckout, error) {
	byWorker, order, _ := groupTabsByWorker(tabs, state)
	if s.hasActiveWorkerFilter() {
		workerID, err := s.resolveFilterWorker()
		if err != nil {
			return nil, err
		}
		order = slices.DeleteFunc(order, func(id string) bool { return id != workerID })
	}
	found := make([]*tabCheckout, len(order))
	var g errgroup.Group
	g.SetLimit(detailFanoutLimit)
	for i, workerID := range order {
		g.Go(func() (err error) {
			if found[i], err = s.checkoutOnWorker(workerID, byWorker[workerID], location); err != nil {
				return cli.Wrap(cli.FromError(err).Code, err, fmt.Sprintf("find the checkout on the Worker %s", workerID)).
					WithHint("select the Worker of the checkout with --worker")
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	found = slices.DeleteFunc(found, func(c *tabCheckout) bool { return c == nil })
	switch len(found) {
	case 0:
		return nil, cli.Newf(cli.CodeNotFound, "no tab of workspace %s works in a Git checkout that holds %s", workspaceID, location)
	case 1:
		return found[0], nil
	default:
		e := cli.Newf(cli.CodeAmbiguousTarget, "%d Workers have a checkout that holds %s", len(found), location).
			WithHint("select one of them with --worker")
		for _, c := range found {
			e.Candidates = append(e.Candidates, cli.Candidate{ID: c.workerID, Kind: resolve.KindWorker.String(), Title: c.path})
		}
		return nil, e
	}
}

// checkoutOnWorker returns the checkout of tabs that holds location, or nil when this Worker has
// none. When one checkout lies in another, the inner one holds the path, even when no tab uses it.
func (s *session) checkoutOnWorker(workerID string, tabs []layoutTabRef, location string) (*tabCheckout, error) {
	var result *tabCheckout
	err := withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		var stat leapmuxv1.StatFileResponse
		err := w.Call(s.ctx, leapmuxv1connect.WorkerFileServiceStatFileProcedure, &leapmuxv1.StatFileRequest{Path: location}, &stat)
		if connect.CodeOf(err) == connect.CodeNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		review, err := inspectTabsCloseOnChannel(s.ctx, w, tabs)
		if err != nil {
			return err
		}
		// A tab whose checkout is not known can belong to this one, and the command must not leave
		// it behind without a word.
		for _, item := range review.GetItems() {
			if hint := strings.TrimSpace(item.GetErrorHint()); hint != "" {
				return cli.Newf(cli.CodeUnavailable, "cannot read the checkout of tab %s: %s", item.GetTab().GetTabId(), hint)
			}
		}
		// GetGitInfo takes a folder. The folder of a file keeps its last slash, because "C:" without
		// it is not the root of the drive.
		folder := slashWorkerPath(stat.GetCanonicalPath())
		if !stat.GetInfo().GetIsDir() {
			folder = folder[:strings.LastIndex(folder, "/")+1]
		}
		// The review lists only the checkouts that tabs use, so it does not show a checkout without
		// tabs that lies inside one of them. It also gives a commit in place of the branch of a
		// detached HEAD.
		var info leapmuxv1.GetGitInfoResponse
		if err := w.Call(s.ctx, leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure, &leapmuxv1.GetGitInfoRequest{Path: folder}, &info); err != nil {
			return err
		}
		root := slashWorkerPath(info.GetCheckoutRoot())
		if root == "" {
			return nil
		}
		index := slices.IndexFunc(review.GetCheckouts(), func(checkout *leapmuxv1.TabCloseCheckoutReview) bool {
			relative, inside := relativeWorkerPath(root, slashWorkerPath(checkout.GetCheckoutPath()))
			return inside && relative == ""
		})
		if index < 0 {
			return nil
		}
		result = &tabCheckout{workerID: workerID, path: root, repoRoot: info.GetRepoRoot(), branch: info.GetAttachedBranch(), tabs: map[string]bool{}}
		for _, tab := range review.GetCheckouts()[index].GetTabs() {
			result.tabs[tab.GetTabId()] = true
		}
		if result.branch != "" {
			// A repository without a default base has no default branch.
			var changes leapmuxv1.ListGitBranchChangesResponse
			if err := w.Call(s.ctx, leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure, &leapmuxv1.ListGitBranchChangesRequest{Path: result.path}, &changes); err == nil {
				result.defaultBase = changes.GetBaseRef()
			}
		}
		return nil
	})
	return result, err
}

// tabTree is a tab with the tabs that belong to it.
type tabTree struct {
	row      *leapmuxv1.LayoutTabRecord
	children []*tabTree
}

func countTabTrees(trees []*tabTree) int {
	count := 0
	for _, tree := range trees {
		count += 1 + countTabTrees(tree.children)
	}
	return count
}

// checkoutTabTrees returns the root tabs of the checkout with every tab below them, in the order
// of the tab bar. A tab below a root moves with it, whatever its own checkout is. So a tab of
// the checkout whose root works in another checkout stays there.
func checkoutTabTrees(state *layoutSnapshot, tabs []layoutTabRef, inCheckout map[string]bool) []*tabTree {
	parentOf := func(row *leapmuxv1.LayoutTabRecord) string {
		if !ordinaryTabRecord(row) {
			return row.GetNativeRootAgentId()
		}
		return row.GetParentTabId()
	}
	nodes := make(map[string]*tabTree, len(tabs))
	for _, tab := range tabs {
		nodes[tab.TabID] = &tabTree{row: state.Tabs[tab.TabID]}
	}
	var roots []*tabTree
	for id, node := range nodes {
		if parent := nodes[parentOf(node.row)]; parent != nil {
			parent.children = append(parent.children, node)
		} else if inCheckout[id] {
			roots = append(roots, node)
		}
	}
	byPosition := func(a, b *tabTree) int {
		return cmp.Or(strings.Compare(a.row.GetPosition(), b.row.GetPosition()), strings.Compare(a.row.GetTab().GetTabId(), b.row.GetTab().GetTabId()))
	}
	for _, node := range nodes {
		slices.SortFunc(node.children, byPosition)
	}
	slices.SortFunc(roots, byPosition)
	return roots
}

// checkoutMove moves tabs to the first tile of a new workspace.
type checkoutMove struct {
	layout *layoutCall
	tileID string

	moved, stayed, notices []string
}

func (s *session) openCheckoutMove(workspaceID string) (*checkoutMove, error) {
	layout, err := s.openLayout(workspaceID)
	if err != nil {
		return nil, err
	}
	tileID := firstLiveLeaf(layout.bs.State, layout.bs.State.Workspaces[workspaceID].GetRootNodeId())
	if tileID == "" {
		return nil, cli.Newf(cli.CodeConflict, "the new workspace %s has no tile", workspaceID)
	}
	return &checkoutMove{layout: layout, tileID: tileID, moved: []string{}}, nil
}

// moveTree moves a tab, and then the tabs below it. Each move is its own command, so a refused
// move leaves only its tab and the tabs below it. It reports whether the tab moved.
func (m *checkoutMove) moveTree(tree *tabTree) bool {
	tab := tree.row.GetTab()
	if err := m.layout.submitCommands(&leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveTab{
		MoveTab: &leapmuxv1.MoveTabCommand{Tab: tab, TargetTileId: m.tileID, ClearSeparatedParents: true},
	}}); err != nil {
		m.stay(tree)
		m.notices = append(m.notices, fmt.Sprintf("tab %s did not move: %s", tab.GetTabId(), cli.FromError(err).Message))
		return false
	}
	m.moved = append(m.moved, tab.GetTabId())
	for _, child := range tree.children {
		// The move of the parent cleared the link of the child, because the two were in two
		// workspaces for a moment. A subagent keeps its link, which its provider owns.
		if !m.moveTree(child) || !ordinaryTabRecord(child.row) {
			continue
		}
		if err := m.layout.submitCommands(&leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SetTabParent{
			SetTabParent: &leapmuxv1.SetTabParentCommand{Tab: child.row.GetTab(), ParentTabId: tab.GetTabId()},
		}}); err != nil {
			m.notices = append(m.notices, fmt.Sprintf("tab %s moved, but it no longer belongs to tab %s: %s", child.row.GetTab().GetTabId(), tab.GetTabId(), cli.FromError(err).Message))
		}
	}
	return true
}

func (m *checkoutMove) stay(tree *tabTree) {
	m.stayed = append(m.stayed, tree.row.GetTab().GetTabId())
	for _, child := range tree.children {
		m.stay(child)
	}
}
