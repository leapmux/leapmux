package cmd

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

func newWorkspaceCommand() *cobra.Command {
	return cli.SetAliases(cli.Group("workspace", "List, create, organize, export, apply, and delete workspaces",
		cli.NewLeaf(cli.Leaf{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   "List your workspaces",
			Examples: []cli.Example{
				{Command: "leapmux workspace list"},
				{Comment: "Include archived workspaces.", Command: "leapmux workspace list --archived"},
				{Comment: "Print the groups that the sidebar shows for each repository.", Command: "leapmux workspace list --by-repository"},
				{Comment: "Print only the ids.", Command: "leapmux workspace list -q"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Bool("archived", false, "include archived workspaces")
				fs.Bool("by-repository", false, "group the workspaces by the repositories of their tabs and of their pinned folders, which each online Worker reports")
			},
			Run: runWorkspaceList,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:   "get [workspace]",
			Short: "Show one workspace (default: the workspace of this tab)",
			Examples: []cli.Example{
				{Command: "leapmux workspace get"},
				{Command: `leapmux workspace get "title:Release 1.4"`},
			},
			Complete: completeTargets,
			Run:      runWorkspaceGet,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "create <title>",
			Aliases: []string{"new"},
			Mutates: true,
			Short:   "Create a workspace",
			Next: []string{
				`leapmux agent open --workspace <id>`,
				`leapmux terminal open --workspace <id>`,
				`leapmux tree --workspace <id>`,
			},
			Examples: []cli.Example{
				{Comment: "Create a workspace and keep its id.", Command: `W=$(leapmux workspace create "Release 1.4" -q)`},
			},
			Run: runWorkspaceCreate,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "rename <workspace> <title>",
			Short:   "Rename a workspace",
			Mutates: true,
			Examples: []cli.Example{
				{Command: `leapmux workspace rename 9f3kQ2aB "Release 1.5"`},
			},
			Complete: completeTargets,
			Run:      runWorkspaceRename,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "pin <workspace>",
			Short:   "Pin a workspace, so the sidebar shows it first",
			Mutates: true,
			Examples: []cli.Example{
				{Command: "leapmux workspace pin 9f3kQ2aB"},
			},
			Complete: completeTargets,
			Run:      func(inv *cli.Invocation) (any, error) { return runWorkspacePin(inv, true) },
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "unpin <workspace>",
			Short:   "Unpin a workspace",
			Mutates: true,
			Examples: []cli.Example{
				{Command: "leapmux workspace unpin 9f3kQ2aB"},
			},
			Complete: completeTargets,
			Run:      func(inv *cli.Invocation) (any, error) { return runWorkspacePin(inv, false) },
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "archive <workspace>",
			Short:   "Archive a workspace (moves it to the Archived section and pauses its tabs)",
			Mutates: true,
			Examples: []cli.Example{
				{Command: "leapmux workspace archive 9f3kQ2aB"},
			},
			Complete: completeTargets,
			Run:      runWorkspaceArchive,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "unarchive <workspace>",
			Short:   "Restore an archived workspace back to an active section",
			Mutates: true,
			Examples: []cli.Example{
				{Command: "leapmux workspace unarchive 9f3kQ2aB"},
				{Command: `leapmux workspace unarchive 9f3kQ2aB --section "Workspaces"`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("section", "", `destination active section (default: "Workspaces")`)
			},
			FlagComplete: map[string]cobra.CompletionFunc{
				"section": completeSectionFlag,
			},
			Complete: completeTargets,
			Run:      runWorkspaceUnarchive,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "move <workspace>",
			Aliases: []string{"mv"},
			Short:   "Move a workspace to another sidebar section or reorder it within a section",
			Mutates: true,
			Examples: []cli.Example{
				{Command: `leapmux workspace move 9f3kQ2aB --section "Workspaces" --last`},
				{Command: `leapmux workspace move 9f3kQ2aB --first`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("section", "", "destination sidebar section (id, prefix, or name; default: current section)")
				fs.Bool("first", false, "put the workspace first in the section")
				fs.Bool("last", false, "put the workspace last in the section")
				fs.String("before", "", "put the workspace before this workspace in the section")
				fs.String("after", "", "put the workspace after this workspace in the section")
			},
			FlagComplete: map[string]cobra.CompletionFunc{
				"section": completeSectionFlag,
				"before":  completeWorkspacePositionFlag,
				"after":   completeWorkspacePositionFlag,
			},
			Complete: completeTargets,
			Run:      runWorkspaceMove,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "delete <workspace>",
			Aliases: []string{"rm"},
			Short:   "Delete a workspace and close every tab it owns at deletion time",
			Long: "Delete the workspace and retire every tab it owns at deletion time, including tabs that arrive after the safety checks. " +
				"Hub retirement and Worker teardown may still be pending after the workspace is deleted. " +
				"The entries of the shared memory that belong to the workspace go to the deleted ones, where LeapMux keeps them for 30 days. " +
				"To keep an entry, move it first with \"leapmux memory move <entry> --to repository\". " +
				"The workspace of an Automation goes with the Automation, which its Worker deletes. While this Worker is offline, the command needs --force, and the Automation then pauses there.",
			Mutates:     true,
			Destructive: true,
			Examples: []cli.Example{
				{Command: "leapmux workspace delete 9f3kQ2aB"},
				{Comment: "Also delete the scratch folders that its tabs used.", Command: "leapmux workspace delete 9f3kQ2aB --delete-scratch"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Bool("delete-scratch", false, "also delete the scratch folders of its tabs, or of the runs of its Automation, with every file in them")
				fs.Bool("force", false, "delete the workspace of an Automation also while its Worker is offline")
				fs.Bool("allow-busy", false, allowBusyFlagHelp)
				fs.Bool(allowSelfFlag, false, "delete the workspace even when this tab lives in it, which ends this tab's process too")
			},
			Complete: completeTargets,
			Run:      runWorkspaceDelete,
		}),
		newWorkspaceMoveCheckoutLeaf(),
		newWorkspaceExportCommand(),
		newWorkspaceApplyCommand(),
		newWorkspaceScratchCommand(),
	), "ws")
}

// workspaceRow is one workspace in a result.
type workspaceRow struct {
	ID string `json:"id" table:"ID,short"`
	// Title is unavailableTitle when no machine gave the titles, and TitleAvailable is then false. It
	// is noTitle for a workspace without a title.
	Title          string `json:"title" table:"TITLE"`
	TitleAvailable *bool  `json:"title_available,omitempty"`
	Pinned         bool   `json:"pinned,omitempty"`
	Archived       bool   `json:"archived,omitempty"`
	ForAutomation  bool   `json:"for_automation,omitempty"`
	CreatedBy      string `json:"created_by,omitempty"`
	CreatedAt      string `json:"created_at,omitempty" table:"CREATED,dim"`
}

func workspaceRowOf(ws *leapmuxv1.Workspace, titles resolve.WorkspaceTitles) workspaceRow {
	return workspaceRow{
		ID:             ws.GetId(),
		Title:          shownTitle(titles, ws.GetId()),
		TitleAvailable: falseWhenUnknown(titles, ws.GetId()),
		Pinned:         ws.GetPinned(),
		Archived:       isArchivedWorkspace(ws),
		ForAutomation:  ws.GetForAutomation(),
		CreatedBy:      ws.GetCreatedBy(),
		CreatedAt:      formatTime(ws.GetCreatedAt()),
	}
}

// runWorkspaceList enumerates the caller's own workspaces. The hub takes the
// tenant from the session, so the command needs no target at all. Archived
// workspaces are hidden unless --archived is passed.
func runWorkspaceList(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	list := listActiveWorkspaces
	if boolFlag(inv, "archived") {
		list = listWorkspacesWithPrefix
	}
	workspaces, err := list(s.ctx, s.c, "")
	if err != nil {
		return nil, err
	}
	var titles resolve.WorkspaceTitles
	if len(workspaces) > 0 {
		titles = s.workspaceTitles(s.ctx)
	}
	rows := make([]workspaceRow, 0, len(workspaces))
	for _, workspace := range workspaces {
		rows = append(rows, workspaceRowOf(workspace, titles))
	}
	if boolFlag(inv, "by-repository") {
		return runWorkspaceListByRepository(inv, s, rows)
	}
	return struct {
		Workspaces []workspaceRow `json:"workspaces"`
	}{rows}, nil
}

func runWorkspaceGet(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	wsInput := inv.Arg("workspace")
	wsID := resolve.ExplicitID(resolve.KindWorkspace, wsInput)
	if wsID == "" {
		target, err := s.resolveWorkspaceOrDefault(wsInput)
		if err != nil {
			return nil, err
		}
		wsID = target.ID
	}
	var resp leapmuxv1.GetWorkspaceResponse
	if err := hubCallUnary(s.ctx, s.c, leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure, &leapmuxv1.GetWorkspaceRequest{WorkspaceId: wsID}, &resp); err != nil {
		return nil, err
	}
	return workspaceRowOf(resp.GetWorkspace(), s.workspaceTitles(s.ctx)), nil
}

// runWorkspaceCreate provisions a new workspace for the authenticated user.
// The hub takes the owner from the session.
func runWorkspaceCreate(inv *cli.Invocation) (any, error) {
	title := strings.TrimSpace(inv.Arg("title"))
	if title == "" {
		return nil, cli.Usagef("the title is empty")
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	created, err := s.createWorkspace(title, "", "")
	if err != nil {
		return nil, err
	}
	if created.titleErr != nil {
		return nil, inv.Printer.PartialResult(workspaceRowOf(&leapmuxv1.Workspace{Id: created.id}, resolve.WorkspaceTitles{}), created.titleErr)
	}
	return workspaceRow{ID: created.id, Title: created.title}, nil
}

func runWorkspaceRename(inv *cli.Invocation) (any, error) {
	title := strings.TrimSpace(inv.Arg("title"))
	if title == "" {
		return nil, cli.Usagef("the title is empty")
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	target, err := s.resolveOne(resolve.KindWorkspace, inv.Arg("workspace"))
	if err != nil {
		return nil, err
	}
	title, err = s.renameWorkspace(target.ID, title, "")
	if err != nil {
		return nil, err
	}
	return workspaceRow{ID: target.ID, Title: title}, nil
}

func runWorkspacePin(inv *cli.Invocation, pinned bool) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	target, err := s.resolveOne(resolve.KindWorkspace, inv.Arg("workspace"))
	if err != nil {
		return nil, err
	}
	if err := hubCallUnary(s.ctx, s.c, leapmuxv1connect.WorkspaceServiceSetWorkspacePinnedProcedure,
		&leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: target.ID, Pinned: pinned}, &leapmuxv1.SetWorkspacePinnedResponse{}); err != nil {
		return nil, err
	}
	return struct {
		ID     string `json:"id"`
		Pinned bool   `json:"pinned"`
	}{target.ID, pinned}, nil
}

type workspaceMoveResult struct {
	ID          string `json:"id"`
	SectionID   string `json:"section_id"`
	SectionName string `json:"section_name,omitempty"`
	Position    string `json:"position,omitempty"`
	Archived    bool   `json:"archived"`
}

func findSectionByType(sections []*leapmuxv1.Section, want leapmuxv1.SectionType) *leapmuxv1.Section {
	for _, sec := range sections {
		if sec.GetSectionType() == want {
			return sec
		}
	}
	return nil
}

func (s *session) resolveWorkspaceAndSections(input string, verifyExists bool) (resolve.Target, *leapmuxv1.ListSectionsResponse, error) {
	var (
		target resolve.Target
		list   *leapmuxv1.ListSectionsResponse
	)
	g, gctx := errgroup.WithContext(s.ctx)
	g.Go(func() error {
		gs := *s
		gs.ctx = gctx
		var err error
		if verifyExists {
			target, err = gs.resolveExistingWorkspace(input)
		} else {
			target, err = gs.resolveOne(resolve.KindWorkspace, input)
		}
		return err
	})
	g.Go(func() error {
		gs := *s
		gs.ctx = gctx
		var err error
		list, err = gs.listSections()
		return err
	})
	if err := g.Wait(); err != nil {
		return resolve.Target{}, nil, err
	}
	return target, list, nil
}

func (s *session) moveWorkspace(wsID string, destSec *leapmuxv1.Section, pos string, curState leapmuxv1.WorkspaceArchiveState) (workspaceMoveResult, error) {
	var resp leapmuxv1.MoveWorkspaceResponse
	if err := hubCallUnary(s.ctx, s.c, leapmuxv1connect.WorkspaceServiceMoveWorkspaceProcedure, &leapmuxv1.MoveWorkspaceRequest{
		WorkspaceId:          wsID,
		SectionId:            destSec.GetId(),
		Position:             pos,
		ExpectedArchiveState: curState,
	}, &resp); err != nil {
		return workspaceMoveResult{}, err
	}
	return workspaceMoveResult{
		ID:          wsID,
		SectionID:   destSec.GetId(),
		SectionName: destSec.GetName(),
		Position:    pos,
		Archived:    destSec.GetSectionType() == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
	}, nil
}

func runWorkspaceArchive(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	target, list, err := s.resolveWorkspaceAndSections(inv.Arg("workspace"), false)
	if err != nil {
		return nil, err
	}
	archivedSec := findSectionByType(list.GetSections(), leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED)
	if archivedSec == nil {
		return nil, cli.Newf(cli.CodeNotFound, "no Archived sidebar section exists for this account")
	}
	secIdx := indexSections(list)
	curState := secIdx.archiveState(target.ID)
	if curState == leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED {
		return workspaceMoveResult{ID: target.ID, SectionID: archivedSec.GetId(), SectionName: archivedSec.GetName(), Archived: true}, nil
	}
	return s.moveWorkspace(target.ID, archivedSec, "", curState)
}

func runWorkspaceUnarchive(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	target, list, err := s.resolveWorkspaceAndSections(inv.Arg("workspace"), true)
	if err != nil {
		return nil, err
	}
	var destSec *leapmuxv1.Section
	if inv.Changed("section") {
		destSec, err = resolveSection(list.GetSections(), stringFlag(inv, "section"))
		if err != nil {
			return nil, err
		}
		if destSec.GetSectionType() == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED {
			return nil, cli.Usagef("destination section %q is the Archived section", destSec.GetName())
		}
	} else {
		destSec = findSectionByType(list.GetSections(), leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS)
		if destSec == nil {
			return nil, cli.Newf(cli.CodeNotFound, "no Workspaces sidebar section exists for this account")
		}
	}
	secIdx := indexSections(list)
	curState := secIdx.archiveState(target.ID)
	if curState == leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE && !inv.Changed("section") {
		if curSec := secIdx.sectionOf(target.ID); curSec != nil {
			destSec = curSec
		}
		return workspaceMoveResult{ID: target.ID, SectionID: destSec.GetId(), SectionName: destSec.GetName(), Archived: false}, nil
	}
	return s.moveWorkspace(target.ID, destSec, "", curState)
}

func runWorkspaceMove(inv *cli.Invocation) (any, error) {
	first := boolFlag(inv, "first")
	last := boolFlag(inv, "last")
	beforeRaw := strings.TrimSpace(stringFlag(inv, "before"))
	afterRaw := strings.TrimSpace(stringFlag(inv, "after"))
	if inv.Changed("before") && beforeRaw == "" {
		return nil, cli.Usagef("--before must not be empty")
	}
	if inv.Changed("after") && afterRaw == "" {
		return nil, cli.Usagef("--after must not be empty")
	}
	hasPosition := first || last || beforeRaw != "" || afterRaw != ""
	spec, err := parsePositionSpec(first, last, beforeRaw, afterRaw)
	if err != nil {
		return nil, cli.Usagef("%s", err.Error())
	}
	if !inv.Changed("section") && !hasPosition {
		return nil, cli.Usagef("specify --section or a position flag (--first, --last, --before, --after)")
	}

	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	var (
		target resolve.Target
		list   *leapmuxv1.ListSectionsResponse
		refWS  resolve.Target
	)
	g, gctx := errgroup.WithContext(s.ctx)
	g.Go(func() error {
		gs := *s
		gs.ctx = gctx
		var rerr error
		target, rerr = gs.resolveOne(resolve.KindWorkspace, inv.Arg("workspace"))
		return rerr
	})
	g.Go(func() error {
		gs := *s
		gs.ctx = gctx
		var lerr error
		list, lerr = gs.listSections()
		return lerr
	})
	if spec.refID != "" {
		refInput := spec.refID
		g.Go(func() error {
			gs := *s
			gs.ctx = gctx
			var rerr error
			refWS, rerr = gs.resolveOne(resolve.KindWorkspace, refInput)
			return rerr
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	secIdx := indexSections(list)
	var destSec *leapmuxv1.Section
	if inv.Changed("section") {
		destSec, err = resolveSection(list.GetSections(), stringFlag(inv, "section"))
		if err != nil {
			return nil, err
		}
	} else {
		destSec = secIdx.sectionOf(target.ID)
		if destSec == nil {
			destSec = findSectionByType(list.GetSections(), leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS)
		}
		if destSec == nil {
			return nil, cli.Newf(cli.CodeNotFound, "workspace %s is not assigned to a sidebar section; pass --section <section>", cli.ShortID(target.ID))
		}
	}
	if spec.refID != "" {
		spec.refID = refWS.ID
	}
	pos := ""
	if hasPosition {
		var peers []rankedItem
		for _, item := range list.GetItems() {
			if secIdx.sectionOf(item.GetWorkspaceId()).GetId() == destSec.GetId() && item.GetWorkspaceId() != target.ID {
				peers = append(peers, rankedItem{ID: item.GetWorkspaceId(), Position: item.GetPosition()})
			}
		}
		pos, err = computeRankedPosition(peers, target.ID, spec, "workspace")
		if err != nil {
			return nil, err
		}
	}
	return s.moveWorkspace(target.ID, destSec, pos, secIdx.archiveState(target.ID))
}

// workspaceDeleteResult is the result of `workspace delete`.
type workspaceDeleteResult struct {
	ID string `json:"id"`
	// Status is "partial" when a Worker reports pending or failed cleanup.
	Status    string          `json:"status"`
	WorkerIDs []string        `json:"worker_ids"`
	Cleanup   []workerCleanup `json:"cleanup"`
	// Scratch lists the scratch folders that --delete-scratch deleted, or tried to.
	Scratch []scratchDeletion `json:"scratch,omitempty"`
	// AutomationID is the Automation that went with its workspace, and KeptFolders are the scratch folders of its runs that
	// --delete-scratch did not delete.
	AutomationID string                 `json:"automation_id,omitempty"`
	KeptFolders  []automationKeptFolder `json:"kept_folders,omitempty"`
	// MemoryEntries counts the entries of the shared memory that belong to the workspace. It is absent
	// when no machine could count them.
	MemoryEntries *int `json:"memory_entries,omitempty"`
}

// workerCleanup is the outcome of one Worker's cleanup.
type workerCleanup struct {
	WorkerID    string   `json:"worker_id" table:"WORKER,short"`
	Status      string   `json:"status" table:"STATUS,state"`
	Error       string   `json:"error,omitempty" table:"ERROR"`
	PendingTabs []string `json:"pending_tabs,omitempty"`
	FailedTabs  []string `json:"failed_tabs,omitempty"`
}

// runWorkspaceDelete drops the workspace row and fans out CleanupWorkspace
// to every worker that hosted a tab.
//
// The hub-side delete cascades into a worker-side CleanupWorkspace fan-out
// that kills every PTY in the workspace — so running this from a terminal
// tab inside the target workspace will sever the caller's own shell
// mid-response. `guardWorkspaceDelete` rejects that case unless
// --allow-self is supplied.
func runWorkspaceDelete(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	target, err := s.resolveOne(resolve.KindWorkspace, inv.Arg("workspace"))
	if err != nil {
		return nil, err
	}
	if err := guardWorkspaceDelete(s.ctx, s.c, target.ID, boolFlag(inv, allowSelfFlag)); err != nil {
		return nil, err
	}
	// The layout snapshot opens even under --allow-busy: the guard always applies
	// the Browser close rule, which the flag does not override.
	lc, err := s.openLayout(target.ID)
	if err != nil {
		return nil, err
	}
	wsTabs := liveTabsOfWorkspace(lc.bs.State, target.ID)
	wsTabs = slices.DeleteFunc(wsTabs, func(tab layoutTabRef) bool {
		return !ordinaryTabRecord(lc.bs.State.Tabs[tab.TabID])
	})
	archived, err := s.isArchivedWithComputerTab(target.ID, wsTabs)
	if err != nil {
		return nil, err
	}
	if _, err := guardBulkCloseTabsWithOptions(inv.Printer, lc, wsTabs, bulkCloseGuardOptions{
		allowBusy:            boolFlag(inv, "allow-busy"),
		allowArchivedBrowser: true,
		skipComputerClose:    archived,
	}); err != nil {
		return nil, err
	}
	// The memory knows a deleted workspace no more.
	entries := s.memoryEntriesOfWorkspace(target.ID)
	owner := s.automationOfWorkspace(target.ID)
	if owner != nil {
		result, err := s.deleteAutomationOfWorkspace(target.ID, owner, boolFlag(inv, "delete-scratch"))
		switch {
		case result != nil:
			noteDeletedEntries(inv, entries)
			result.MemoryEntries = entries
			return *result, nil
		case err == nil:
			owner = nil // Nothing on the Worker belongs to the workspace.
		case !isWorkerUnreachable(err) || !boolFlag(inv, "force"):
			return nil, automationDeleteError(owner, err)
		}
	}
	// The Workers know the scratch folders only as long as the tabs exist.
	var scratch []scratchDeletion
	if boolFlag(inv, "delete-scratch") {
		tabs, err := listTabsInWorkspaces(s.ctx, s.c, []string{target.ID})
		if err != nil {
			return nil, err
		}
		if scratch, err = scratchFoldersOf(s.ctx, s.c, tabs); err != nil {
			return nil, err
		}
	}
	var resp leapmuxv1.DeleteWorkspaceResponse
	if err := hubCallUnary(s.ctx, s.c, leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: target.ID}, &resp); err != nil {
		return nil, err
	}

	// Mirror the frontend's two-step delete: the hub drops the workspace
	// row and returns each hosting worker WITH the tabs it must tear down
	// (read inside the delete transaction), then we fan out
	// CleanupWorkspace over E2EE. The fan-out logic is in
	// runWorkspaceCleanupFanout so it can be exercised by unit tests
	// without standing up a real E2EE worker harness.
	//
	// No pre-delete ListTabs read any more: this command used to resolve
	// its own list beforehand and swallow that read's error to nil, which
	// silently degraded the whole fan-out to "close nothing".
	noteDeletedEntries(inv, entries)
	if owner != nil {
		_ = inv.Printer.Notice("The Worker %s is offline. When it is back, the Automation of this workspace pauses there. Delete or resume it then with: leapmux automation delete %s, or leapmux automation resume %s",
			cli.ShortID(owner.GetAutomationWorkerId()), cli.ShortID(owner.GetAutomationId()), cli.ShortID(owner.GetAutomationId()))
	}
	status, cleanup := runWorkspaceCleanupFanout(s.ctx, resp.GetWorkerTabs(), cliCleanupCaller(s.c))

	workerIDs := make([]string, 0, len(resp.GetWorkerTabs()))
	for _, wt := range resp.GetWorkerTabs() {
		workerIDs = append(workerIDs, wt.GetWorkerId())
	}
	if deleteScratchFolders(s.ctx, s.c, scratch, cleanup) {
		status = "partial"
	}
	return workspaceDeleteResult{ID: target.ID, Status: status, WorkerIDs: workerIDs, Cleanup: cleanup, Scratch: scratch, MemoryEntries: entries}, nil
}

// isArchivedWithComputerTab reports whether workspaceID is archived. It reads the
// sections only when one of its tabs is a Computer tab. A credential that cannot
// read them gets false, and the Worker then decides about the tab.
func (s *session) isArchivedWithComputerTab(workspaceID string, tabs []layoutTabRef) (bool, error) {
	if !slices.ContainsFunc(tabs, func(tab layoutTabRef) bool { return tab.TabType == leapmuxv1.TabType_TAB_TYPE_COMPUTER }) {
		return false, nil
	}
	sections, err := s.listSections()
	if connect.CodeOf(err) == connect.CodePermissionDenied {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return indexSections(sections).isArchived(workspaceID), nil
}

// noteDeletedEntries says what becomes of the entries of the shared memory in a deleted workspace.
func noteDeletedEntries(inv *cli.Invocation, entries *int) {
	switch {
	case entries == nil:
		_ = inv.Printer.Notice("No online machine could count the entries of the shared memory in this workspace. LeapMux moves them to Deleted, and keeps them there for 30 days.")
	case *entries > 0:
		_ = inv.Printer.Notice("%s of the shared memory in this workspace: LeapMux moves them to Deleted, and keeps them there for 30 days. Bring one back with: leapmux memory restore <entry> --to repository",
			pluralize(*entries, "entry", "entries"))
	}
}

// cleanupCaller is the seam workspace-delete uses to fan out a
// `CleanupWorkspace` inner-RPC per worker. The CLI binds it to the
// real Client+E2EE channel; unit tests pass a fake that exercises the
// surrounding aggregation logic without spinning up worker plumbing.
type cleanupCaller func(ctx context.Context, workerID string, tabs []*leapmuxv1.TabIdent) (*leapmuxv1.CleanupWorkspaceResponse, error)

// cliCleanupCaller wires runWorkspaceCleanupFanout to the production
// transport: every worker_id gets its own E2EE channel and a
// CleanupWorkspace inner-RPC.
func cliCleanupCaller(c control.Peer) cleanupCaller {
	return func(ctx context.Context, workerID string, tabs []*leapmuxv1.TabIdent) (*leapmuxv1.CleanupWorkspaceResponse, error) {
		req := &leapmuxv1.CleanupWorkspaceRequest{Tabs: tabs}
		var resp leapmuxv1.CleanupWorkspaceResponse
		if err := callInnerRPC(ctx, c, workerID, leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure, req, &resp); err != nil {
			return nil, err
		}
		return &resp, nil
	}
}

// liveTabsOfWorkspace collects every live tab placed in wsID (both its main
// tile tree and any live floating windows anchored in wsID), sorted by TabID.
func liveTabsOfWorkspace(state *layoutSnapshot, wsID string) []layoutTabRef {
	var out []layoutTabRef
	for _, t := range state.Tabs {
		if t == nil {
			continue
		}
		ws := t.GetWorkspaceId()
		if ws == "" {
			ws = nodeWorkspaceFromState(state, t.GetTileId())
		}
		if ws == wsID {
			out = append(out, refForTab(t))
		}
	}
	slices.SortFunc(out, func(a, b layoutTabRef) int {
		return strings.Compare(a.TabID, b.TabID)
	})
	return out
}

// runWorkspaceCleanupFanout invokes call per worker in parallel and
// assembles the per-worker status entries the CLI emits, preserving the
// input workerIDs order. Returns ("ok", …) when every call succeeds,
// ("partial", …) when at least one fails, and ("ok", []) when there
// are no workers (the workspace had no tabs — the hub-side delete is
// the only step).
//
// workerTabs pairs each worker with the tabs it hosts, as the hub read them
// inside the delete transaction -- so a worker in this list always arrives with
// its own tab list rather than depending on a separate, racier read.
//
// Failures DO NOT short-circuit: the user needs per-worker visibility
// so they can decide whether to retry only the failures or rerun the
// whole delete. errgroup.Group (no context cancellation) is used so
// one worker's failure doesn't cancel the others' in-flight calls.
func runWorkspaceCleanupFanout(ctx context.Context, workerTabs []*leapmuxv1.WorkerTabs, call cleanupCaller) (string, []workerCleanup) {
	entries := make([]workerCleanup, len(workerTabs))
	var failed atomic.Bool
	var g errgroup.Group
	g.SetLimit(8)
	for i, wt := range workerTabs {
		g.Go(func() error {
			entry := workerCleanup{WorkerID: wt.GetWorkerId(), Status: "ok"}
			response, err := call(ctx, wt.GetWorkerId(), wt.GetTabs())
			if err != nil {
				entry.Status = "failed"
				entry.Error = err.Error()
				failed.Store(true)
			} else {
				for _, tab := range response.GetPendingTabs() {
					entry.PendingTabs = append(entry.PendingTabs, tab.GetTabId())
				}
				for _, tab := range response.GetFailedTabs() {
					entry.FailedTabs = append(entry.FailedTabs, tab.GetTabId())
				}
				if len(entry.FailedTabs) != 0 {
					entry.Status = "failed"
					failed.Store(true)
				} else if len(entry.PendingTabs) != 0 {
					entry.Status = "pending"
					failed.Store(true)
				}
			}
			entries[i] = entry
			return nil
		})
	}
	_ = g.Wait()
	status := "ok"
	if failed.Load() {
		status = "partial"
	}
	return status, entries
}
