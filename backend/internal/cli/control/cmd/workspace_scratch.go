package cmd

import (
	"context"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

func newWorkspaceScratchCommand() *cobra.Command {
	return withSshPolicy(cli.Group("scratch", "List and delete the scratch folders of a Worker",
		cli.NewLeaf(cli.Leaf{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   "List the scratch folders that a Worker keeps",
			Long: `List the scratch folders of a Worker. A scratch folder stays on the Worker after
its tabs close, until you delete it.`,
			Examples: []cli.Example{
				{Command: "leapmux workspace scratch list"},
				{Command: `leapmux workspace scratch list --worker "name:build-box"`},
			},
			Flags: addWorkerFlag,
			Run:   runScratchList,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:         "delete <scratch>",
			Aliases:     []string{"rm"},
			Short:       "Delete a scratch folder with every file in it",
			Mutates:     true,
			Destructive: true,
			Long: `Delete a scratch folder with every file in it. You cannot undo it. The Worker
refuses a folder that a tab uses, also a tab of an archived workspace.`,
			Args: map[string]string{
				"scratch": `The id of a scratch folder, or a unique prefix of it, as "leapmux workspace scratch list" prints it.`,
			},
			Examples: []cli.Example{
				{Command: "leapmux workspace scratch delete 7Hq2mX4d"},
			},
			Flags: addWorkerFlag,
			Run:   runScratchDelete,
		}),
	), commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

type scratchRow struct {
	ID        string `json:"id" table:"ID,short"`
	WorkerID  string `json:"worker_id"`
	Path      string `json:"path" table:"PATH"`
	CreatedAt string `json:"created_at,omitempty" table:"CREATED,dim"`
}

func listScratchFolders(ctx context.Context, c control.Peer, workerID string) ([]scratchRow, error) {
	rows := []scratchRow{}
	err := withWorkerChannel(ctx, c, workerID, func(w workerCall) error {
		after := ""
		for {
			var resp leapmuxv1.ListScratchFoldersResponse
			if err := w.Call(ctx, leapmuxv1connect.WorkerPrivateServiceListScratchFoldersProcedure, &leapmuxv1.ListScratchFoldersRequest{AfterId: after}, &resp); err != nil {
				return err
			}
			for _, folder := range resp.GetFolders() {
				rows = append(rows, scratchRow{ID: folder.GetScratchId(), WorkerID: workerID, Path: folder.GetPath(), CreatedAt: folder.GetCreatedAt()})
			}
			if resp.GetNextAfterId() == "" || resp.GetNextAfterId() == after {
				return nil
			}
			after = resp.GetNextAfterId()
		}
	})
	return rows, err
}

func runScratchList(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	rows, err := listScratchFolders(s.ctx, s.c, workerID)
	if err != nil {
		return nil, err
	}
	return struct {
		Folders []scratchRow `json:"folders"`
	}{rows}, nil
}

func runScratchDelete(inv *cli.Invocation) (any, error) {
	input := strings.TrimSpace(inv.Arg("scratch"))
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	scratchID := input
	if !resolve.IsGeneratedID(input) {
		rows, err := listScratchFolders(s.ctx, s.c, workerID)
		if err != nil {
			return nil, err
		}
		if scratchID, err = matchScratchFolder(rows, input); err != nil {
			return nil, err
		}
	}
	if err := deleteScratchFolder(s.ctx, s.c, workerID, scratchID); err != nil {
		return nil, err
	}
	return struct {
		ID       string `json:"id"`
		WorkerID string `json:"worker_id"`
	}{scratchID, workerID}, nil
}

func matchScratchFolder(rows []scratchRow, prefix string) (string, error) {
	if len(prefix) < resolve.MinPrefixLength {
		return "", cli.Usagef("type at least %d characters of the id", resolve.MinPrefixLength)
	}
	match, ambiguous, ok := lookupByIDPrefixMin(rows, prefix, resolve.MinPrefixLength, func(row scratchRow) string { return row.ID })
	if ok {
		return match.ID, nil
	}
	if len(ambiguous) == 0 {
		return "", cli.Newf(cli.CodeNotFound, "no scratch folder on this Worker matches the id prefix %s", prefix).
			WithHint(`list the folders with "leapmux workspace scratch list"`)
	}
	failure := cli.Newf(cli.CodeAmbiguousTarget, "%d scratch folders match the id prefix %s", len(ambiguous), prefix).
		WithHint("type more characters of the id, or the full id")
	for _, row := range ambiguous {
		failure.Candidates = append(failure.Candidates, cli.Candidate{ID: row.ID, Kind: "scratch folder", Title: row.Path})
	}
	return "", failure
}

func deleteScratchFolder(ctx context.Context, c control.Peer, workerID, scratchID string) error {
	return callInnerRPC(ctx, c, workerID, leapmuxv1connect.WorkerPrivateServiceDeleteScratchFolderProcedure,
		&leapmuxv1.DeleteScratchFolderRequest{ScratchId: scratchID}, &leapmuxv1.DeleteScratchFolderResponse{}, untimedIPCLane)
}

// scratchDeletion is the outcome of the deletion of one folder by `workspace delete`.
type scratchDeletion struct {
	ScratchID string `json:"scratch_id" table:"SCRATCH ID,short"`
	WorkerID  string `json:"worker_id" table:"WORKER,short"`
	Status    string `json:"status" table:"STATUS,state"`
	Error     string `json:"error,omitempty" table:"ERROR"`
}

// scratchFoldersOf finds the scratch folders that tabs use. Only the Workers know them, so a
// Worker that does not answer fails the call. The caller then changes nothing, instead of a
// deletion that leaves a folder without a word.
func scratchFoldersOf(ctx context.Context, c control.Peer, tabs []*leapmuxv1.WorkspaceTab) ([]scratchDeletion, error) {
	details := fetchTabDetails(ctx, c, tabs)
	var folders []scratchDeletion
	for _, tab := range tabs {
		kind := tab.GetTab().GetTabType()
		if kind != leapmuxv1.TabType_TAB_TYPE_AGENT && kind != leapmuxv1.TabType_TAB_TYPE_TERMINAL {
			continue
		}
		detail, known := details[tab.GetTab().GetTabId()]
		if !known {
			return nil, cli.Newf(cli.CodeWorkerOffline, "the Worker %s did not say whether the workspace uses a scratch folder", cli.ShortID(tab.GetWorkerId())).
				WithHint("start the Worker, or run the command without --delete-scratch")
		}
		scratchID := detail.Agent.GetScratchId()
		if scratchID == "" {
			scratchID = detail.Terminal.GetScratchId()
		}
		folder := scratchDeletion{ScratchID: scratchID, WorkerID: tab.GetWorkerId()}
		if scratchID != "" && !slices.Contains(folders, folder) {
			folders = append(folders, folder)
		}
	}
	return folders, nil
}

// deleteScratchFolders runs after the Workers cleaned the workspace up. A Worker waits for
// the tabs that still stop, and it refuses a folder that a tab of another workspace uses.
func deleteScratchFolders(ctx context.Context, c control.Peer, folders []scratchDeletion, cleanup []workerCleanup) (failed bool) {
	for i := range folders {
		folder := &folders[i]
		folder.Status = "ok"
		var err error
		if entry := slices.IndexFunc(cleanup, func(w workerCleanup) bool { return w.WorkerID == folder.WorkerID }); entry >= 0 && cleanup[entry].Status == "failed" {
			err = cli.Newf(cli.CodeUnavailable, "the Worker did not close every tab of the workspace")
		} else {
			err = deleteScratchFolder(ctx, c, folder.WorkerID, folder.ScratchID)
		}
		if err != nil {
			folder.Status, folder.Error, failed = "failed", err.Error(), true
		}
	}
	return failed
}
