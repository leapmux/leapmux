package control

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
)

// creationHub answers each creation with the next error of failures, and then with success.
type creationHub struct {
	leapmuxv1connect.UnimplementedWorkspaceServiceHandler
	failures []error
	requests []*leapmuxv1.CreateWorkspaceRequest
}

func (h *creationHub) CreateWorkspace(_ context.Context, req *leapmuxv1.CreateWorkspaceRequest) (*leapmuxv1.CreateWorkspaceResponse, error) {
	h.requests = append(h.requests, req)
	if len(h.failures) > 0 {
		err := h.failures[0]
		h.failures = h.failures[1:]
		return nil, err
	}
	return &leapmuxv1.CreateWorkspaceResponse{Workspace: &leapmuxv1.Workspace{Id: req.GetWorkspaceId()}}, nil
}

func TestCreateWorkspace_RepeatsALostAnswerOnce(t *testing.T) {
	t.Parallel()
	lost, refused := connect.NewError(connect.CodeUnavailable, "the answer is lost"), connect.NewError(connect.CodeFailedPrecondition, "cannot create a workspace in Archived")
	for name, tc := range map[string]struct {
		failures []error
		calls    int
		code     cli.Code
		// unknown: nobody knows whether the workspace exists, so the error has its ID.
		unknown bool
	}{
		"a success":            {calls: 1},
		"one lost answer":      {failures: []error{lost}, calls: 2},
		"two lost answers":     {failures: []error{lost, lost}, calls: 2, code: cli.CodeUnavailable, unknown: true},
		"a refusal of the Hub": {failures: []error{refused}, calls: 1, code: cli.CodeConflict},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			hub := &creationHub{failures: tc.failures}
			server := connect.NewServer()
			leapmuxv1connect.RegisterWorkspaceServiceHandler(server, hub)
			mux := http.NewServeMux()
			connecthttp.Mount(mux, server)
			client, err := NewClientOrAnonymous(hubtransporttest.NewServer(t, mux).URL)
			require.NoError(t, err)

			workspace, err := client.CreateWorkspace(t.Context(), "section-1")
			require.Len(t, hub.requests, tc.calls)
			for _, request := range hub.requests {
				assert.Equal(t, hub.requests[0].GetWorkspaceId(), request.GetWorkspaceId(), "the same ID gives the same workspace")
				assert.Equal(t, "section-1", request.GetSectionId())
			}
			if tc.code != "" {
				failure := cli.FromError(err)
				assert.Equal(t, tc.code, failure.Code)
				assert.Equal(t, tc.unknown, strings.Contains(failure.Message, hub.requests[0].GetWorkspaceId()), failure.Message)
				assert.Len(t, failure.Hints, map[bool]int{true: 2}[tc.unknown])
				return
			}
			require.NoError(t, err)
			assert.Equal(t, hub.requests[0].GetWorkspaceId(), workspace.GetId())
		})
	}
}
