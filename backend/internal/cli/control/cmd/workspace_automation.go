package cmd

import (
	"context"
	"log/slog"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

// automationOfWorkspace returns the info of a workspace that belongs to an Automation, or nil. The Hub does not know it, so a
// machine with every title answers. Without an online machine, nobody knows. The deletion then goes on as for each other
// workspace, and an Automation pauses when its machine is back.
func (s *session) automationOfWorkspace(workspaceID string) *leapmuxv1.WorkspaceInfo {
	machine, err := s.titleMachine(s.ctx, "")
	if err != nil {
		slog.Debug("nobody knows whether the workspace belongs to an Automation", "workspace_id", workspaceID, "error", err)
		return nil
	}
	return machine.automations[workspaceID]
}

// deleteAutomationOfWorkspace deletes the Automation of a workspace through its Worker, which also deletes the workspace. The
// result is nil when the Worker does not have the Automation any more.
func (s *session) deleteAutomationOfWorkspace(workspaceID string, owner *leapmuxv1.WorkspaceInfo, deleteScratch bool) (*workspaceDeleteResult, error) {
	// The Worker waits for the programs of the runs, so the limit of this command is too short.
	ctx, cancel := context.WithTimeout(s.inv.Context, automationSlowLimit)
	defer cancel()
	channel := newPersistentWorkerChannel(s.c, owner.GetAutomationWorkerId())
	defer channel.Close()
	resp := &leapmuxv1.ChangeAutomationStateResponse{}
	err := channel.CallFor(ctx, automationSlowLimit, leapmuxv1connect.WorkerAutomationServiceChangeAutomationStateProcedure, &leapmuxv1.ChangeAutomationStateRequest{
		AutomationId: owner.GetAutomationId(), Kind: kindDelete, DeleteScratch: deleteScratch,
	}, resp)
	switch {
	case err == nil:
	case !isWorkerUnreachable(err) && connect.CodeOf(err) == connect.CodeNotFound:
		return nil, nil
	default:
		return nil, err
	}
	return &workspaceDeleteResult{
		ID: workspaceID, Status: "ok", WorkerIDs: []string{owner.GetAutomationWorkerId()}, Cleanup: []workerCleanup{},
		AutomationID: owner.GetAutomationId(), KeptFolders: keptFoldersOf(resp.GetKeptFolders()),
	}, nil
}

// automationDeleteError says how to delete the workspace of an Automation whose Worker gives no answer.
func automationDeleteError(owner *leapmuxv1.WorkspaceInfo, err error) error {
	if !isWorkerUnreachable(err) {
		return err
	}
	return cli.Newf(cli.CodeWorkerOffline, "This workspace belongs to an Automation, and its Worker %s is offline.", cli.ShortID(owner.GetAutomationWorkerId())).
		WithHint("Start this Worker, and run the command again.").
		WithHint("To delete only the workspace, add --force. The Automation then pauses on that Worker when it is back.")
}
