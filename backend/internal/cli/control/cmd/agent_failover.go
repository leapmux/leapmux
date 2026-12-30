package cmd

import (
	"context"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/launchspec"
	"github.com/leapmux/leapmux/internal/util/id"
)

func newAgentFailoverCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:      "failover <agent>",
		Short:    "Replace an agent with a different provider in the same tab position",
		Mutates:  true,
		Examples: []cli.Example{{Command: `leapmux agent failover 87a19d5f --provider codex --note "Continue the review"`}},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("provider", "", "replacement provider")
			fs.String("model", "", "model for the replacement")
			fs.String("effort", "", "reasoning effort for the replacement")
			fs.String("note", "", "handoff note for the replacement")
			fs.String("request-id", "", "idempotency key for a repeat of the same failover")
			addLaunchPermissionsFlag(fs)
			addTargetWorkspaceFlag(fs)
		},
		FlagComplete: map[string]cobra.CompletionFunc{"provider": completeProviderFlag},
		Complete:     completeTargets,
		Run:          runAgentFailover,
	})
}

type agentFailoverResult struct {
	ID                    string `json:"id"`
	ReplacedAgentID       string `json:"replaced_agent_id"`
	RequestID             string `json:"request_id"`
	MigratedQueueItems    uint32 `json:"migrated_queue_items"`
	ReparentedChildren    uint32 `json:"reparented_children"`
	UndeliveredQueueItems uint32 `json:"undelivered_queue_items"`
}

func runAgentFailover(inv *cli.Invocation) (any, error) {
	options, err := optionFlags(stringFlag(inv, "model"), stringFlag(inv, "effort"), "", nil)
	if err != nil {
		return nil, err
	}
	spec := launchspec.Spec{Provider: writtenFlag(inv, "provider"), OptionSet: options, Permissions: writtenFlag(inv, permissionsFlag)}
	launch, err := spec.BuildWithoutRole(launchFlagName)
	if err != nil {
		return nil, specError(err)
	}
	if launch.GetAgentProvider() == v1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return nil, cli.Usagef("--provider is required")
	}
	s, setup, closeAll, err := openWaitableSession(inv, true)
	if err != nil {
		return nil, err
	}
	defer closeAll()
	target, err := resolveLiveAgentAttempt(setup, inv.Args[0])
	if err != nil {
		return nil, err
	}
	requestID := strings.TrimSpace(stringFlag(inv, "request-id"))
	if requestID == "" {
		requestID = id.Generate()
	}
	sourceID := target.ID
	if inv.Changed("request-id") && inv.Args[0] != "" && inv.Args[0] != "self" && inv.Args[0] != "parent" {
		// Keep the retired ID on a retry. A fresh call uses the resolved attempt.
		if located, err := setup.deps().LocateTab(setup.ctx, v1.TabType_TAB_TYPE_AGENT, inv.Args[0]); err == nil && located.GetTab().GetTabId() != inv.Args[0] {
			sourceID = inv.Args[0]
		}
	}
	var response v1.FailoverAgentResponse
	request := &v1.FailoverAgentRequest{
		AgentId: sourceID, TargetProvider: launch.GetAgentProvider(), Options: launch.GetOptions(),
		PermissionPreset: launch.GetPermissionPreset(), DefaultPermissions: launch.GetDefaultPermissions(),
		DefaultOptions: launch.GetDefaultOptions(), HandoffNote: stringFlag(inv, "note"), RequestId: requestID,
	}
	if err := withWorkerChannel(setup.ctx, s.c, target.WorkerID, func(w workerCall) error {
		untimedIPCLane(&w)
		return w.Call(s.ctx, rpc.WorkerAgentServiceFailoverAgentProcedure, request, &response)
	}); err != nil {
		return nil, cli.FromError(err).WithHint("repeat using agent ID %s and --request-id %s to check this operation", sourceID, requestID)
	}
	return agentFailoverResult{
		ID: response.GetAgent().GetId(), ReplacedAgentID: response.GetReplacedAgentId(), RequestID: requestID,
		MigratedQueueItems: response.GetMigratedQueueItems(), ReparentedChildren: response.GetReparentedChildren(),
		UndeliveredQueueItems: response.GetUndeliveredQueueItems(),
	}, nil
}

func resolveLiveAgentAttempt(s *session, input string) (tabTarget, error) {
	target, err := s.resolveTab(resolve.KindAgent, input, resolve.Need{WorkerID: true})
	if err != nil && cli.FromError(err).Code != cli.CodeNotFound {
		return tabTarget{}, err
	}
	lookupID := target.ID
	if lookupID == "" {
		lookupID = input
	}
	located, locateErr := s.deps().LocateTab(s.ctx, v1.TabType_TAB_TYPE_AGENT, lookupID)
	if locateErr != nil {
		if err != nil {
			return tabTarget{}, err
		}
		return target, nil
	}
	if s.hasTargetWorkspaceScope() {
		ws, err := s.resolveExistingWorkspace(stringFlag(s.inv, "workspace"))
		if err != nil {
			return tabTarget{}, err
		}
		if err := verifyTabInWorkspace(located.GetTab().GetTabId(), located.GetWorkspaceId(), ws.ID); err != nil {
			return tabTarget{}, err
		}
	}
	return tabTarget{ID: located.GetTab().GetTabId(), WorkerID: located.GetWorkerId(), WorkspaceID: located.GetWorkspaceId(),
		TileID: located.GetTileId(), Type: v1.TabType_TAB_TYPE_AGENT, Row: located}, nil
}

func locatedReplacement(ctx context.Context, locate func(context.Context, v1.TabType, string) (*v1.WorkspaceTab, error), workerID, oldID string) (string, error) {
	tab, err := locate(ctx, v1.TabType_TAB_TYPE_AGENT, oldID)
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound || connect.CodeOf(err) == connect.CodePermissionDenied {
			return "", nil
		}
		return "", err
	}
	next := tab.GetTab().GetTabId()
	if tab.GetWorkerId() != workerID || next == oldID {
		return "", nil
	}
	return next, nil
}
