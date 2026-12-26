package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func newAgentLaunchStatusLeaf() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:   "launch-status <attempt-id>",
		Short: "Check an exact agent open or fork attempt",
		Args:  map[string]string{"attempt-id": "The full ID from the launch receipt."},
		Flags: func(fs *pflag.FlagSet) {
			fs.String(workerFlag, "", "the Worker from the launch receipt (required)")
		},
		Examples: []cli.Example{
			{Command: "leapmux agent launch-status id:019c1234-abcd-7000-8000-0123456789ab --worker id:worker-1234"},
		},
		Run: runAgentLaunchStatus,
	})
}

type agentLaunchStatusResult struct {
	AttemptID   string     `json:"attempt_id"`
	Status      string     `json:"status"`
	Publication *openedTab `json:"publication,omitempty"`
	Failure     string     `json:"failure_message,omitempty"`
}

func (r agentLaunchStatusResult) RenderText(w io.Writer) error {
	if _, err := fmt.Fprintf(w, "Agent launch %s is %s\n", cli.ShortID(r.AttemptID), r.Status); err != nil {
		return err
	}
	if r.Failure != "" {
		if _, err := fmt.Fprintln(w, termsanitize.SingleLine(r.Failure)); err != nil {
			return err
		}
	}
	if r.Publication != nil && r.Status == "ready" {
		return r.Publication.RenderText(w)
	}
	return nil
}

func runAgentLaunchStatus(inv *cli.Invocation) (any, error) {
	if !inv.Changed(workerFlag) {
		return nil, cli.Usagef("pass the Worker from the launch receipt with --worker")
	}
	attempt := strings.TrimPrefix(strings.TrimSpace(inv.Arg("attempt-id")), "id:")
	if attempt == "" {
		return nil, cli.Usagef("pass the full attempt ID from the launch receipt")
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	if err := maybePreflightWorker(s.ctx, s.c, workerID); err != nil {
		return nil, err
	}
	response := &leapmuxv1.GetAgentLaunchStatusResponse{}
	err = withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		return w.Call(s.ctx, leapmuxv1connect.WorkerTabServiceGetAgentLaunchStatusProcedure,
			&leapmuxv1.GetAgentLaunchStatusRequest{AttemptedAgentId: attempt}, response)
	})
	if err != nil {
		return nil, err
	}
	status := enumToken(response.GetStatus())
	result := agentLaunchStatusResult{AttemptID: attempt, Status: status, Failure: response.GetFailureMessage()}
	if placement := response.GetPublication(); placement != nil {
		if placement.GetTab().GetTabId() != attempt || placement.GetTab().GetTabType() != leapmuxv1.TabType_TAB_TYPE_AGENT {
			return nil, cli.Newf(cli.CodeInternal, "the Worker returned a different launch attempt")
		}
		result.Publication = &openedTab{
			ID: attempt, Type: "agent", WorkerID: workerID, WorkspaceID: placement.GetWorkspaceId(),
			TileID: placement.GetTileId(), Position: placement.GetPosition(), ParentTabID: placement.GetParentTabId(),
			AttentionMode: formatTabAttentionMode(placement.GetAttentionMode()),
		}
	}
	return result, nil
}

func buildAgentLaunchStatusCmd(attemptID, workerID string) string {
	return "leapmux agent launch-status " + shellquote.POSIX.Arg("id:"+attemptID) + " --worker " + shellquote.POSIX.Arg("id:"+workerID)
}
