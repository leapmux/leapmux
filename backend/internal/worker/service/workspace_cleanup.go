package service

import (
	"context"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// registerCleanupHandlers registers workspace cleanup inner RPC handlers.
func registerCleanupHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure, dispatchTracked, handleCleanupWorkspace(svc))
}

// handleCleanupWorkspace stops the processes and closes the rows for a deleted workspace.
// It preserves Git directories and branches: every close passes WORKTREE_ACTION_KEEP and
// drops the tab's worktree_tabs link.
// The Hub supplies its owned tab set from inside the workspace deletion transaction.
// This includes tabs that the rendered projection hides and tabs created before deletion commits.
// The tracked handler lets shutdown wait until teardown completes.
//
// workspace:write alone authorizes the call, and CloseTab's per-type scopes do not
// apply. That grant already stops these processes within seconds through a layout
// close, an archive or a delete, so a per-type check here would only delay them.
func handleCleanupWorkspace(svc *Service) func(_ context.Context, caller channel.Caller, r *leapmuxv1.CleanupWorkspaceRequest, sender channel.ResponseWriter) {
	return func(ctx context.Context, caller channel.Caller, r *leapmuxv1.CleanupWorkspaceRequest, sender channel.ResponseWriter) {
		response := &leapmuxv1.CleanupWorkspaceResponse{}
		eligible := make([]*leapmuxv1.TabIdent, 0, len(r.GetTabs()))
		for _, tab := range r.GetTabs() {
			tabID := tab.GetTabId()
			if tabID == "" {
				continue
			}
			if tabcreation.IsArtifactViewerTabType(tab.GetTabType()) {
				// Inventory and workspace cleanup provide no artifact close proof.
				continue
			}
			if tab.GetTabType() == leapmuxv1.TabType_TAB_TYPE_AGENT {
				agent, err := svc.Queries.GetAgentLifecycleMeta(ctx, tabID)
				if err == nil && agent.ParentAgentID.Valid {
					continue
				}
			}
			eligible = append(eligible, tab)
		}
		for i, result := range svc.closeRetiredTabs(ctx, caller.UserID.String(), eligible) {
			switch result.GetTeardownState() {
			case teardownConfirmed:
			case teardownFailed:
				response.FailedTabs = append(response.FailedTabs, eligible[i])
			default:
				response.PendingTabs = append(response.PendingTabs, eligible[i])
			}
		}
		sendProtoResponse(sender, response)
	}
}
