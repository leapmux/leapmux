package control

import (
	"context"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/util/validate"
)

// CreateWorkspace creates a workspace with a sealed title. The Hub cannot read the title, so
// the rules for a name apply here, before the seal. An empty sectionID means the section
// Workspaces.
func (c *HubClient) CreateWorkspace(ctx context.Context, title, sectionID string) (*leapmuxv1.Workspace, string, error) {
	title, err := validate.SanitizeName(title)
	if err != nil {
		return nil, "", cli.Wrap(cli.CodeUsage, err, "the title of the workspace")
	}
	workspaceID := id.Generate()
	sealed, err := c.AccountKeys().SealTitle(ctx, workspaceID, title)
	if err != nil {
		return nil, "", err
	}
	request := &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: workspaceID, SealedMeta: sealed, SectionId: sectionID}
	resp, err := c.WorkspaceService().CreateWorkspace(ctx, request)
	if code := connect.CodeOf(err); err != nil && ctx.Err() == nil && (code == connect.CodeUnavailable || code == connect.CodeDeadlineExceeded || code == connect.CodeUnknown) {
		// The Hub can have the workspace although its answer is lost. The same ID gives the same
		// workspace, so one repetition settles it.
		resp, err = c.WorkspaceService().CreateWorkspace(ctx, request)
	}
	if err != nil {
		return nil, "", err
	}
	return resp.GetWorkspace(), title, nil
}

// SetWorkspaceTitle seals a new title. The Hub refuses it when somebody else renamed the
// workspace between the two calls.
func (c *HubClient) SetWorkspaceTitle(ctx context.Context, workspaceID, title string) (string, error) {
	title, err := validate.SanitizeName(title)
	if err != nil {
		return "", cli.Wrap(cli.CodeUsage, err, "the title of the workspace")
	}
	current, err := c.WorkspaceService().GetWorkspace(ctx, &leapmuxv1.GetWorkspaceRequest{WorkspaceId: workspaceID})
	if err != nil {
		return "", err
	}
	sealed, err := c.AccountKeys().SealTitle(ctx, workspaceID, title)
	if err != nil {
		return "", err
	}
	_, err = c.WorkspaceService().UpdateWorkspaceMeta(ctx, &leapmuxv1.UpdateWorkspaceMetaRequest{
		WorkspaceId: workspaceID, SealedMeta: sealed, ExpectedRevision: current.GetWorkspace().GetRevision(),
	})
	return title, err
}
