package cmd

import (
	"context"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func newTreeCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:     "tree",
		Aliases: []string{"overview", "ps"},
		Short:   "Show a hierarchical overview of sections, workspaces, tiles, agents, terminals and files",
		Next: []string{
			"leapmux agent get <id>",
			`leapmux agent send <id> "..." --wait`,
			"leapmux terminal read <id>",
		},
		Examples: []cli.Example{
			{Command: "leapmux tree"},
			{Comment: "Show only one workspace.", Command: "leapmux tree --workspace self"},
			{Comment: "Include finished unopened subagents.", Command: "leapmux tree --all"},
			{Comment: "Include archived workspaces.", Command: "leapmux tree --archived"},
			{Comment: "Print a flat table of every tab.", Command: "leapmux tree --flat"},
			{Comment: "Show only tabs needing user attention.", Command: "leapmux tree --attention"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("workspace", "", `show only this workspace (an id, a prefix, "title:<title>" or "self")`)
			fs.String("worker", "", `show only tabs hosted by this Worker (an id, a prefix, "name:<name>", "ssh:<target>", or "self")`)
			fs.Bool("all", false, "include finished unopened subagents")
			fs.Bool("archived", false, "include archived workspaces")
			fs.Bool("flat", false, "print a flat table of tabs instead of a hierarchy")
			fs.Bool("attention", false, "show only tabs that need user attention (pending requests, errors, exited, completed, activity)")
		},
		Run: runFleetTree,
	})
}

type treeTab struct {
	ID              string    `json:"id" table:"ID,short"`
	Type            string    `json:"type" table:"TYPE"`
	Title           string    `json:"title,omitempty" table:"TITLE"`
	Provider        string    `json:"provider,omitempty" table:"PROVIDER"`
	State           string    `json:"state,omitempty" table:"STATE,state"`
	Branch          string    `json:"branch,omitempty" table:"BRANCH"`
	Dirty           bool      `json:"dirty,omitempty"`
	Worker          string    `json:"worker,omitempty" table:"WORKER"`
	WorkerID        string    `json:"worker_id"`
	WorkspaceID     string    `json:"workspace_id" table:"WORKSPACE,short"`
	TileID          string    `json:"tile_id,omitempty"`
	ParentTabID     string    `json:"parent_tab_id"`
	AttentionMode   string    `json:"attention_mode"`
	Here            bool      `json:"here,omitempty"`
	RunningCommands []string  `json:"running_commands,omitempty"`
	PendingRequests []string  `json:"pending_requests,omitempty"`
	AttentionReason string    `json:"attention_reason,omitempty"`
	Children        []treeTab `json:"children,omitempty"`
}

type treeTile struct {
	ID       string    `json:"id"`
	Floating bool      `json:"floating,omitempty"`
	Tabs     []treeTab `json:"tabs"`
}

type treeWorkspace struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	Section  string     `json:"section,omitempty"`
	Archived bool       `json:"archived,omitempty"`
	Tiles    []treeTile `json:"tiles"`
}

type treeSection struct {
	Name       string          `json:"name"`
	Archived   bool            `json:"archived,omitempty"`
	Workspaces []treeWorkspace `json:"workspaces"`
}

type treeResult struct {
	Sections           []treeSection `json:"sections"`
	ArchivedWorkspaces int           `json:"archived_workspaces,omitempty"`
	HiddenSubagents    int           `json:"hidden_subagents,omitempty"`
}

func (r treeResult) QuietLines() []string {
	var ids []string
	var walk func(tabs []treeTab)
	walk = func(tabs []treeTab) {
		for _, t := range tabs {
			if t.ID != "" {
				ids = append(ids, t.ID)
			}
			walk(t.Children)
		}
	}
	for _, sec := range r.Sections {
		for _, ws := range sec.Workspaces {
			for _, tile := range ws.Tiles {
				walk(tile.Tabs)
			}
		}
	}
	return ids
}

func (r treeResult) RenderText(w io.Writer) error {
	if len(r.Sections) == 0 && r.ArchivedWorkspaces == 0 {
		_, err := fmt.Fprintln(w, "(no workspaces)")
		return err
	}
	for sIdx, sec := range r.Sections {
		if sIdx > 0 {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		if sec.Name != "" {
			if _, err := fmt.Fprintln(w, termsanitize.SingleLine(sec.Name)); err != nil {
				return err
			}
		}
		for wIdx, ws := range sec.Workspaces {
			wsConn, wsPrefix := treeBranch("", wIdx == len(sec.Workspaces)-1)
			header := fmt.Sprintf("%sworkspace %s  %q", wsConn, cli.ShortID(ws.ID), termsanitize.SingleLine(ws.Title))
			if ws.Archived {
				header += " [archived]"
			}
			if len(ws.Tiles) == 0 {
				header += " (empty)"
			}
			if _, err := fmt.Fprintln(w, header); err != nil {
				return err
			}
			for tIdx, tile := range ws.Tiles {
				tileConn, tilePrefix := treeBranch(wsPrefix, tIdx == len(ws.Tiles)-1)
				kind := "tile"
				if tile.Floating {
					kind = "floating tile"
				}
				if _, err := fmt.Fprintf(w, "%s%s%s %s\n", wsPrefix, tileConn, kind, cli.ShortID(tile.ID)); err != nil {
					return err
				}
				if err := renderTreeTabs(w, tile.Tabs, tilePrefix); err != nil {
					return err
				}
			}
		}
	}
	if r.HiddenSubagents > 0 {
		if _, err := fmt.Fprintf(w, "Hidden (%s; pass --all to show)\n", pluralize(r.HiddenSubagents, "finished subagent")); err != nil {
			return err
		}
	}
	if r.ArchivedWorkspaces > 0 {
		if _, err := fmt.Fprintf(w, "Archived (%s; pass --archived to show)\n", pluralize(r.ArchivedWorkspaces, "workspace")); err != nil {
			return err
		}
	}
	return nil
}

func renderTreeTabs(w io.Writer, tabs []treeTab, prefix string) error {
	for i, tab := range tabs {
		conn, childPrefix := treeBranch(prefix, i == len(tabs)-1)
		line := prefix + conn + formatTreeTabLine(tab)
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
		if len(tab.Children) > 0 {
			if err := renderTreeTabs(w, tab.Children, childPrefix); err != nil {
				return err
			}
		}
	}
	return nil
}

func formatTreeTabLine(tab treeTab) string {
	var parts []string
	parts = append(parts, cli.ShortID(tab.ID), tab.Type)
	if tab.Provider != "" {
		parts = append(parts, tab.Provider)
	}
	if tab.State != "" {
		parts = append(parts, tab.State)
	}
	if tab.Branch != "" {
		br := termsanitize.SingleLine(tab.Branch)
		if tab.Dirty {
			br += " *"
		}
		parts = append(parts, "["+br+"]")
	}
	if tab.Title != "" {
		parts = append(parts, fmt.Sprintf("%q", termsanitize.SingleLine(tab.Title)))
	}
	if len(tab.PendingRequests) > 0 {
		parts = append(parts, fmt.Sprintf("[%s: %s]", pluralize(len(tab.PendingRequests), "request"), strings.Join(tab.PendingRequests, ", ")))
	} else if tab.AttentionReason != "" {
		parts = append(parts, fmt.Sprintf("[attention: %s]", tab.AttentionReason))
	}
	if len(tab.RunningCommands) > 0 {
		parts = append(parts, "(running: "+termsanitize.SingleLine(strings.Join(tab.RunningCommands, ", "))+")")
	}
	var childTabs, subagents int
	for _, child := range tab.Children {
		if child.ParentTabID == tab.ID {
			childTabs++
		} else {
			subagents++
		}
	}
	if childTabs > 0 {
		parts = append(parts, fmt.Sprintf("(%s)", pluralize(childTabs, "child tab")))
	}
	if subagents > 0 {
		parts = append(parts, fmt.Sprintf("(%s)", pluralize(subagents, "subagent")))
	}
	if tab.Here {
		parts = append(parts, "◀ here")
	}
	return strings.Join(parts, "  ")
}

type treeTileKey struct {
	wsID, tileID string
}

type treeSnapshot struct {
	workspaces     []*leapmuxv1.Workspace
	titles         resolve.WorkspaceTitles
	sections       []*leapmuxv1.Section
	sectionIdx     *sectionIndex
	tabs           []*leapmuxv1.WorkspaceTab
	wdata          workerTabData
	floatingTiles  map[string]bool
	workerFilterID string
	archivedHidden int
}

type assembledTreeTabs struct {
	flatRows        []treeTab
	tabsByTile      map[treeTileKey][]treeTab
	tileOrderByWS   map[string][]string
	hiddenSubagents int
}

func runFleetTree(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	flat := boolFlag(inv, "flat")
	includeFinished := boolFlag(inv, "all")
	attention := boolFlag(inv, "attention")
	snap, err := fetchTreeSnapshot(s, inv, flat)
	if err != nil {
		return nil, err
	}
	assembled := assembleTreeTabs(snap.tabs, snap.wdata, callingTabID(), includeFinished)
	if flat {
		rows := assembled.flatRows
		if attention {
			filtered := make([]treeTab, 0, len(rows))
			for _, row := range rows {
				reason := tabAttentionReason(snap.wdata.details[row.ID], snap.wdata.pendingReqs[row.ID], snap.wdata.tabAttention[row.ID])
				if reason == "" {
					continue
				}
				row.AttentionReason = reason
				filtered = append(filtered, row)
			}
			sort.SliceStable(filtered, func(i, j int) bool {
				return attentionTier(filtered[i].AttentionReason) < attentionTier(filtered[j].AttentionReason)
			})
			rows = filtered
		}
		return struct {
			Tabs []treeTab `json:"tabs"`
		}{Tabs: rows}, nil
	}
	res := groupTreeSections(
		snap.workspaces,
		snap.titles,
		snap.sections,
		snap.sectionIdx,
		assembled,
		snap.floatingTiles,
		snap.workerFilterID != "",
		snap.archivedHidden,
	)
	if attention {
		res.Sections = filterTreeAttention(res.Sections, snap.wdata.details, snap.wdata.pendingReqs, snap.wdata.tabAttention)
	}
	return res, nil
}

// fetchTreeSnapshot gathers the Hub workspace/section lists, optional worker
// filter resolution, visible tabs, Worker-side details, and (in hierarchy
// mode) floating-window tiles with independent RPCs overlapped.
func fetchTreeSnapshot(s *session, inv *cli.Invocation, flat bool) (treeSnapshot, error) {
	var (
		allWorkspaces  []*leapmuxv1.Workspace
		secResp        leapmuxv1.ListSectionsResponse
		workerFilterID string
	)
	g, gctx := errgroup.WithContext(s.ctx)
	includeArchived := boolFlag(inv, "archived")
	g.Go(func() (err error) {
		if includeArchived || inv.Changed("workspace") {
			allWorkspaces, err = listWorkspacesWithPrefix(gctx, s.c, "")
		} else {
			allWorkspaces, err = listActiveWorkspaces(gctx, s.c, "")
		}
		return err
	})
	g.Go(func() error {
		err := hubCallUnary(gctx, s.c, leapmuxv1connect.SectionServiceListSectionsProcedure, &leapmuxv1.ListSectionsRequest{}, &secResp)
		// Tolerate PermissionDenied from a narrow delegation bearer that cannot read
		// sidebar sections, while propagating every other Hub or transport failure.
		if err != nil && connect.CodeOf(err) != connect.CodePermissionDenied {
			return err
		}
		return nil
	})
	if s.hasActiveWorkerFilter() {
		g.Go(func() error {
			wid, err := s.resolveWorkerTargetCtx(gctx, workerTargetFilter)
			if err != nil {
				return err
			}
			workerFilterID = wid
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return treeSnapshot{}, err
	}

	var wsFilterID string
	if inv.Changed("workspace") {
		listing := s.listing()
		listing.Workspaces = func(context.Context) ([]*leapmuxv1.Workspace, error) {
			return allWorkspaces, nil
		}
		listing.WorkspacesByIDPrefix = nil
		wsInput := stringFlag(inv, "workspace")
		if wsInput == "" {
			wsInput = resolve.SelfTarget
		}
		ws, err := resolve.Canonical(s.ctx, listing, resolve.KindWorkspace, wsInput)
		if err != nil {
			return treeSnapshot{}, err
		}
		wsFilterID = ws.ID
	}

	secIdx := indexSections(&secResp)
	workspaces := allWorkspaces
	archivedHidden := 0
	switch {
	case wsFilterID != "":
		workspaces = slices.DeleteFunc(slices.Clone(allWorkspaces), func(ws *leapmuxv1.Workspace) bool { return ws.GetId() != wsFilterID })
	case !includeArchived:
		archivedHidden = secIdx.archivedCount()
	}

	wsIDs := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		wsIDs = append(wsIDs, ws.GetId())
	}

	var (
		tabs          []*leapmuxv1.WorkspaceTab
		wdata         workerTabData
		floatingTiles map[string]bool
		titles        resolve.WorkspaceTitles
	)
	if len(wsIDs) > 0 {
		g2, g2ctx := errgroup.WithContext(s.ctx)
		g2.Go(func() error {
			var err error
			tabs, err = listTabsInWorkspaces(g2ctx, s.c, wsIDs)
			if err != nil {
				return err
			}
			if workerFilterID != "" {
				tabs = filterTabsByWorker(tabs, workerFilterID)
			}
			wdata = fetchWorkerTabData(g2ctx, s.c, tabs, workerTabDataOptions{
				IncludeDescendants:       true,
				IncludeTerminalProcesses: true,
				IncludeControlRequests:   true,
				IncludeTabAttention:      true,
				IncludeWorkerNames:       true,
			})
			return nil
		})
		if !flat {
			g2.Go(func() error {
				titles = s.workspaceTitles(g2ctx)
				return nil
			})
			g2.Go(func() error {
				// Best-effort layout snapshot to identify floating-window tiles accurately.
				if bs, berr := layoutBootstrap(g2ctx, s.c, wsIDs); berr == nil && bs != nil && bs.State != nil {
					floatingTiles = collectFloatingTiles(bs.State)
				}
				return nil
			})
		}
		if err := g2.Wait(); err != nil {
			return treeSnapshot{}, err
		}
	}

	return treeSnapshot{
		workspaces:     workspaces,
		titles:         titles,
		sections:       secResp.GetSections(),
		sectionIdx:     secIdx,
		tabs:           tabs,
		wdata:          wdata,
		floatingTiles:  floatingTiles,
		workerFilterID: workerFilterID,
		archivedHidden: archivedHidden,
	}, nil
}

// collectFloatingTiles returns every live tile node ID belonging to a live
// floating window.
func collectFloatingTiles(state *layoutSnapshot) map[string]bool {
	floating := map[string]bool{}
	if state == nil || len(state.FloatingWindows) == 0 {
		return floating
	}
	for _, fw := range state.FloatingWindows {
		if fw == nil || fw.GetRootNodeId() == "" {
			continue
		}
		for nid := range collectSubtreeNodeIDs(state, fw.GetRootNodeId()) {
			floating[nid] = true
		}
	}
	return floating
}

// isFinishedSubagent reports whether a is a virtual child agent whose canonical
// background-task row reached a final status.
func isFinishedSubagent(a *leapmuxv1.AgentInfo) bool {
	return a != nil && a.GetParentAgentId() != "" &&
		bgtask.Status(a.GetBackgroundTaskStatus()).IsFinished()
}

// subagentDisplayState returns the display state token for a tree entry.
// When a virtual child agent is not actively working or waiting on the user,
// a paused or finished canonical background-task status replaces "idle".
func subagentDisplayState(a *leapmuxv1.AgentInfo, fallback string) string {
	if a != nil && a.GetParentAgentId() != "" {
		act := a.GetActivityState()
		if act != leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING &&
			act != leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER {
			st := bgtask.Status(a.GetBackgroundTaskStatus())
			if st == bgtask.StatusPaused || st.IsFinished() {
				return enumToken(a.GetBackgroundTaskStatus())
			}
		}
	}
	if a != nil {
		if tok := enumToken(a.GetActivityState()); tok != "" {
			return tok
		}
	}
	return fallback
}

// keepVisibleAncestors marks every visible node and every ancestor along
// parentOf as kept, so a finished unopened intermediate subagent stays visible
// when it has an active, paused, opened, or spawned descendant.
func keepVisibleAncestors(allIDs []string, parentOf map[string]string, isHidden func(id string) bool) map[string]bool {
	kept := make(map[string]bool, len(allIDs))
	for _, id := range allIDs {
		if isHidden(id) {
			continue
		}
		for cur := id; cur != "" && !kept[cur]; cur = parentOf[cur] {
			kept[cur] = true
		}
	}
	return kept
}

// countHiddenSubtree counts id and every unvisited, unkept descendant
// reachable through childrenByParent.
func countHiddenSubtree(id string, childrenByParent map[string][]string, kept, counted map[string]bool) int {
	if counted[id] || kept[id] {
		return 0
	}
	counted[id] = true
	n := 1
	for _, cid := range childrenByParent[id] {
		n += countHiddenSubtree(cid, childrenByParent, kept, counted)
	}
	return n
}

// assembleTreeTabs joins Hub tab placements with Worker-side details, links
// opened and unopened subagent chains across arbitrary depth, optionally hides
// finished unopened subagents (preserving any needed as ancestors of visible
// descendants), and returns both the flat row list and the per-tile trees.
func assembleTreeTabs(tabs []*leapmuxv1.WorkspaceTab, wdata workerTabData, selfTab string, includeFinished bool) assembledTreeTabs {
	tabByID := make(map[string]*treeTab, len(tabs))
	tabWorkspace := make(map[string]string, len(tabs))
	openedOrder := make([]string, 0, len(tabs))

	for _, t := range tabs {
		id := t.GetTab().GetTabId()
		d := wdata.details[id]
		row := treeTab{
			ID:              id,
			Type:            resolve.TabTypeWireName(t.GetTab().GetTabType()),
			Title:           d.Title,
			State:           subagentDisplayState(d.Agent, d.State),
			Worker:          wdata.workerNames[t.GetWorkerId()],
			WorkerID:        t.GetWorkerId(),
			WorkspaceID:     t.GetWorkspaceId(),
			TileID:          t.GetTileId(),
			ParentTabID:     t.GetParentTabId(),
			AttentionMode:   formatTabAttentionMode(t.GetAttentionMode()),
			Here:            selfTab != "" && id == selfTab,
			RunningCommands: wdata.termProcs[id],
			PendingRequests: wdata.pendingReqs[id],
			AttentionReason: tabAttentionReason(d, wdata.pendingReqs[id], wdata.tabAttention[id]),
		}
		if d.Agent != nil {
			row.Provider = agentlabels.CLIAlias(d.Agent.GetAgentProvider())
			if g := d.Agent.GetGitStatus(); g != nil {
				row.Branch = g.GetBranch()
				row.Dirty = gitRepoIsDirty(g)
			}
		} else if d.Terminal != nil {
			if g := d.Terminal.GetGitStatus(); g != nil {
				row.Branch = g.GetBranch()
				row.Dirty = gitRepoIsDirty(g)
			}
		}
		if row.Worker == "" {
			row.Worker = cli.ShortID(row.WorkerID)
		}
		rowCopy := row
		tabByID[id] = &rowCopy
		tabWorkspace[id] = t.GetWorkspaceId()
		openedOrder = append(openedOrder, id)
	}

	// Resolve workspace IDs transitively along ParentAgentId so 3+-level chains
	// with unopened intermediates (A -> B (unopened) -> C) inherit A's workspace
	// regardless of Go map iteration order.
	resolvedWS := make(map[string]string, len(wdata.details))
	resolving := map[string]bool{}
	var resolveWorkspace func(id string) string
	resolveWorkspace = func(id string) string {
		if ws, ok := tabWorkspace[id]; ok {
			return ws
		}
		if ws, ok := resolvedWS[id]; ok {
			return ws
		}
		if resolving[id] {
			return ""
		}
		det, ok := wdata.details[id]
		if !ok || det.Agent == nil {
			return ""
		}
		parentID := det.Agent.GetParentAgentId()
		if parentID == "" || parentID == id {
			return ""
		}
		resolving[id] = true
		ws := resolveWorkspace(parentID)
		delete(resolving, id)
		resolvedWS[id] = ws
		return ws
	}

	// Include unopened descendant subagents returned by IncludeDescendants=true
	// and mark opened subagents before materializing flatRows.
	childIDsByParent := map[string][]string{}
	parentOf := map[string]string{}
	nestedChild := map[string]bool{}
	unopenedSubagent := map[string]bool{}
	for _, id := range openedOrder {
		parentID := tabByID[id].ParentTabID
		if parent := tabByID[parentID]; parent != nil && parentID != id && parent.WorkspaceID == tabByID[id].WorkspaceID {
			childIDsByParent[parentID] = append(childIDsByParent[parentID], id)
			parentOf[id] = parentID
			nestedChild[id] = true
		}
	}
	var unopenedIDs []string
	for aid, det := range wdata.details {
		if det.Agent == nil || nestedChild[aid] {
			continue
		}
		parentID := det.Agent.GetParentAgentId()
		if parentID == "" || parentID == aid {
			continue
		}
		if _, hasParent := wdata.details[parentID]; !hasParent {
			continue
		}
		parentWS := resolveWorkspace(parentID)
		if _, exists := tabByID[aid]; !exists {
			wkID := wdata.agentWorker[aid]
			wkName := wdata.workerNames[wkID]
			if wkName == "" {
				wkName = cli.ShortID(wkID)
			}
			row := &treeTab{
				ID:              aid,
				Type:            "subagent",
				Title:           det.Title,
				Provider:        agentlabels.CLIAlias(det.Agent.GetAgentProvider()),
				State:           subagentDisplayState(det.Agent, det.State),
				Worker:          wkName,
				WorkerID:        wkID,
				WorkspaceID:     parentWS,
				AttentionMode:   formatTabAttentionMode(leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL),
				Here:            selfTab != "" && aid == selfTab,
				PendingRequests: wdata.pendingReqs[aid],
				AttentionReason: tabAttentionReason(det, wdata.pendingReqs[aid], wdata.tabAttention[aid]),
			}
			if g := det.Agent.GetGitStatus(); g != nil {
				row.Branch = g.GetBranch()
				row.Dirty = gitRepoIsDirty(g)
			}
			tabByID[aid] = row
			unopenedSubagent[aid] = true
			unopenedIDs = append(unopenedIDs, aid)
		} else {
			if parentWS != tabWorkspace[aid] {
				continue
			}
			tabByID[aid].Type = "subagent"
		}
		childIDsByParent[parentID] = append(childIDsByParent[parentID], aid)
		parentOf[aid] = parentID
		nestedChild[aid] = true
	}
	for pid := range childIDsByParent {
		sort.Strings(childIDsByParent[pid])
	}
	sort.Strings(unopenedIDs)

	var kept map[string]bool
	if !includeFinished {
		allIDs := make([]string, 0, len(tabByID))
		for id := range tabByID {
			allIDs = append(allIDs, id)
		}
		kept = keepVisibleAncestors(allIDs, parentOf, func(id string) bool {
			if !unopenedSubagent[id] || (selfTab != "" && id == selfTab) {
				return false
			}
			det, ok := wdata.details[id]
			return ok && isFinishedSubagent(det.Agent)
		})
	}

	flatRows := make([]treeTab, 0, len(openedOrder)+len(unopenedIDs))
	for _, id := range openedOrder {
		flatRows = append(flatRows, *tabByID[id])
	}
	for _, id := range unopenedIDs {
		if !includeFinished && !kept[id] {
			continue
		}
		flatRows = append(flatRows, *tabByID[id])
	}

	var hiddenSubagents int
	countedHidden := map[string]bool{}
	// Recursively materialize nested subagents so 3+-level chains (A -> B -> C) stay intact.
	var buildTreeTab func(id string, visited map[string]bool) treeTab
	buildTreeTab = func(id string, visited map[string]bool) treeTab {
		node := *tabByID[id]
		if visited[id] {
			return node
		}
		visited[id] = true
		for _, cid := range childIDsByParent[id] {
			if tabByID[cid] == nil {
				continue
			}
			if !includeFinished && !kept[cid] {
				hiddenSubagents += countHiddenSubtree(cid, childIDsByParent, kept, countedHidden)
				continue
			}
			node.Children = append(node.Children, buildTreeTab(cid, visited))
		}
		return node
	}

	tabsByTile := map[treeTileKey][]treeTab{}
	tileOrderByWS := map[string][]string{}
	tileSeenByWS := map[string]map[string]bool{}
	for _, t := range tabs {
		id := t.GetTab().GetTabId()
		if nestedChild[id] {
			continue
		}
		wsID := t.GetWorkspaceId()
		tileID := t.GetTileId()
		if tileID == "" {
			tileID = "default"
		}
		row := buildTreeTab(id, map[string]bool{})
		key := treeTileKey{wsID: wsID, tileID: tileID}
		tabsByTile[key] = append(tabsByTile[key], row)
		if tileSeenByWS[wsID] == nil {
			tileSeenByWS[wsID] = map[string]bool{}
		}
		if !tileSeenByWS[wsID][tileID] {
			tileSeenByWS[wsID][tileID] = true
			tileOrderByWS[wsID] = append(tileOrderByWS[wsID], tileID)
		}
	}

	return assembledTreeTabs{
		flatRows:        flatRows,
		tabsByTile:      tabsByTile,
		tileOrderByWS:   tileOrderByWS,
		hiddenSubagents: hiddenSubagents,
	}
}

// groupTreeSections places workspaces and their tiles into sidebar sections,
// preserving the Hub's sidebar section order from sections.
func groupTreeSections(
	workspaces []*leapmuxv1.Workspace,
	titles resolve.WorkspaceTitles,
	sectionOrder []*leapmuxv1.Section,
	secIdx *sectionIndex,
	assembled assembledTreeTabs,
	floatingTiles map[string]bool,
	workerFiltered bool,
	archivedHidden int,
) treeResult {
	sectionMap := map[string]*treeSection{}
	for _, ws := range workspaces {
		secKey := ""
		secName := "Workspaces"
		secArchived := false
		if sec := secIdx.sectionOf(ws.GetId()); sec != nil {
			secKey = sec.GetId()
			if sec.GetName() != "" {
				secName = sec.GetName()
			}
			secArchived = sec.GetSectionType() == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED
		}
		var tiles []treeTile
		for _, tileID := range assembled.tileOrderByWS[ws.GetId()] {
			tiles = append(tiles, treeTile{
				ID:       tileID,
				Floating: floatingTiles[tileID],
				Tabs:     assembled.tabsByTile[treeTileKey{wsID: ws.GetId(), tileID: tileID}],
			})
		}
		if workerFiltered && len(tiles) == 0 {
			continue
		}
		ts, ok := sectionMap[secKey]
		if !ok {
			ts = &treeSection{Name: secName, Archived: secArchived}
			sectionMap[secKey] = ts
		}
		ts.Workspaces = append(ts.Workspaces, treeWorkspace{
			ID:       ws.GetId(),
			Title:    shownTitle(titles, ws.GetId()),
			Section:  secName,
			Archived: secArchived,
			Tiles:    tiles,
		})
	}
	sections := make([]treeSection, 0, len(sectionMap))
	emitted := map[string]bool{}
	for _, sec := range sectionOrder {
		if ts, ok := sectionMap[sec.GetId()]; ok {
			sections = append(sections, *ts)
			emitted[sec.GetId()] = true
		}
	}
	if ts, ok := sectionMap[""]; ok && !emitted[""] {
		sections = append(sections, *ts)
	}
	return treeResult{
		Sections:           sections,
		ArchivedWorkspaces: archivedHidden,
		HiddenSubagents:    assembled.hiddenSubagents,
	}
}

func gitRepoIsDirty(g *leapmuxv1.GitRepoStatus) bool {
	return g.GetModified() || g.GetAdded() || g.GetDeleted() || g.GetRenamed() || g.GetTypeChanged() || g.GetUntracked() || g.GetConflicted()
}

// filterTreeAttention prunes sections, workspaces, tiles, and tab subtrees down
// to tabs that need user attention, keeping ancestor nodes for matching
// children or subagents so blocked nested tabs stay visible in context.
func filterTreeAttention(sections []treeSection, details map[string]tabDetail, pending map[string][]string, attention map[string]*leapmuxv1.TabAttentionState) []treeSection {
	var pruneTabs func(tabs []treeTab) []treeTab
	pruneTabs = func(tabs []treeTab) []treeTab {
		var kept []treeTab
		for _, tab := range tabs {
			tab.Children = pruneTabs(tab.Children)
			reason := tabAttentionReason(details[tab.ID], pending[tab.ID], attention[tab.ID])
			tab.AttentionReason = reason
			if reason != "" || len(tab.Children) > 0 {
				kept = append(kept, tab)
			}
		}
		return kept
	}

	out := make([]treeSection, 0, len(sections))
	for _, sec := range sections {
		var keptWorkspaces []treeWorkspace
		for _, ws := range sec.Workspaces {
			var keptTiles []treeTile
			for _, tile := range ws.Tiles {
				tile.Tabs = pruneTabs(tile.Tabs)
				if len(tile.Tabs) > 0 {
					keptTiles = append(keptTiles, tile)
				}
			}
			if len(keptTiles) > 0 {
				ws.Tiles = keptTiles
				keptWorkspaces = append(keptWorkspaces, ws)
			}
		}
		if len(keptWorkspaces) > 0 {
			sec.Workspaces = keptWorkspaces
			out = append(out, sec)
		}
	}
	return out
}
