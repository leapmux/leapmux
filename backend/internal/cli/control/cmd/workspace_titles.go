package cmd

import (
	"context"
	"log/slog"
	"slices"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
)

// lockedTitle stands for the title of a workspace that nothing reachable opens for the caller.
const lockedTitle = "(locked)"

// openWorkspaceTitles opens the titles of workspaces, by workspace ID, and omits each title
// that the caller cannot open. The Hub stores only sealed titles. A command outside a tab
// opens them with the keys of this computer, or lets an online Worker open them when its
// credential cannot read the keys (see control.AccountKeys.OpenTitles). A process in a tab
// holds no key, so its own Worker opens them.
func openWorkspaceTitles(ctx context.Context, c control.Peer, workspaces []*leapmuxv1.Workspace) (map[string]string, error) {
	if len(workspaces) == 0 {
		return map[string]string{}, nil
	}
	if hub, ok := c.(*control.HubClient); ok {
		return hub.AccountKeys().OpenTitles(ctx, workspaces)
	}
	return control.OpenTitlesAtWorker(workspaces, func(method string, in, out proto.Message) error {
		// An empty Worker ID selects the Worker of the tab.
		return callInnerRPC(ctx, c, "", method, in, out)
	})
}

// currentWorkspaceTitles returns the title that each of the workspaces ids has now. It omits
// a workspace that is gone. A failure to read the titles also omits them, because an event
// is useful without its title.
func currentWorkspaceTitles(ctx context.Context, c control.Peer, ids []string) map[string]string {
	ctx, cancel := rpcDeadline(ctx)
	defer cancel()
	workspaces, err := listWorkspacesWithPrefix(ctx, c, "")
	if err != nil {
		slog.Debug("cannot read the workspaces of the replayed events", "error", err)
		return nil
	}
	workspaces = slices.DeleteFunc(workspaces, func(w *leapmuxv1.Workspace) bool { return !slices.Contains(ids, w.GetId()) })
	opened, err := openWorkspaceTitles(ctx, c, workspaces)
	if err != nil {
		slog.Debug("cannot open the workspace titles of the replayed events", "error", err)
	}
	titles := make(map[string]string, len(workspaces))
	for _, workspace := range workspaces {
		titles[workspace.GetId()] = titleOrLocked(opened, workspace.GetId())
	}
	return titles
}

// titleOrLocked returns the opened title of a workspace, or the text for a locked one.
func titleOrLocked(titles map[string]string, workspaceID string) string {
	if title, known := titles[workspaceID]; known {
		return title
	}
	return lockedTitle
}

// workspaceOwnerClient returns the client of a command that seals a title.
func workspaceOwnerClient(c control.Peer) (*control.HubClient, error) {
	return accountOwnerClient(c, "create or rename a workspace")
}

// accountOwnerClient returns the client of a command that needs the account keys. A process
// in a tab cannot read them, and the Hub refuses its changes of a workspace also, so the
// command ends here with the way out.
func accountOwnerClient(c control.Peer, what string) (*control.HubClient, error) {
	if hub, ok := c.(*control.HubClient); ok {
		return hub, nil
	}
	return nil, cli.Newf(cli.CodePermissionDenied, "a process in a LeapMux tab cannot %s", what).
		WithHint("run the command outside a LeapMux tab, or pass --hub <url> to use your own sign-in")
}
