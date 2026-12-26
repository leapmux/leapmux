package control

import (
	"context"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/id"
)

// CreateWorkspace creates a workspace without a title, because the Hub stores none. A Worker saves
// the title afterwards. An empty sectionID means the section Workspaces. When nobody knows whether
// the workspace exists, the error has its ID.
func (c *HubClient) CreateWorkspace(ctx context.Context, sectionID string) (*leapmuxv1.Workspace, error) {
	request := &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate(), SectionId: sectionID}
	resp, err := c.WorkspaceService().CreateWorkspace(ctx, request)
	if err != nil && ctx.Err() == nil && isLostAnswer(err) {
		// The Hub can have the workspace although its answer is lost. The same ID gives the same
		// workspace, so one repetition settles it.
		resp, err = c.WorkspaceService().CreateWorkspace(ctx, request)
	}
	if err != nil && isLostAnswer(err) {
		failure := cli.FromError(err)
		return nil, cli.Newf(failure.Code, "the Hub did not say whether workspace %s exists now: %s", request.GetWorkspaceId(), failure.Message).
			WithHint("look at it: leapmux workspace get %s", request.GetWorkspaceId()).
			WithHint("delete it: leapmux workspace delete %s", request.GetWorkspaceId())
	}
	return resp.GetWorkspace(), err
}

// isLostAnswer reports a failure after which nobody knows whether the Hub did the work.
func isLostAnswer(err error) bool {
	switch connect.CodeOf(err) {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeCanceled, connect.CodeUnknown:
		return true
	default:
		return false
	}
}
