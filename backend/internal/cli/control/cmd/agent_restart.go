package cmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

type agentRestartResult struct {
	ID              string   `json:"id"`
	IdentityPending bool     `json:"identity_pending,omitempty"`
	PausedChildIDs  []string `json:"paused_child_ids,omitempty"`
}

type agentRestartBatchResult struct {
	Agents []agentRestartResult `json:"agents"`
}

func newAgentRestartCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:   "restart <agent>...",
		Short: "Restart one or more agents in their existing tabs",
		Long: `Stop the process of each agent, and start a new one in the same tab. The new
process continues the saved conversation with the present settings.

Select agents that have a process of their own. A subagent shares the process of
its parent, so a selection that holds a subagent fails before any restart. A
Hermes tab shares a gateway process with other tabs. The owner of the Worker
restarts it in the app, with "Restart Hermes Gateway…".

A restart ends the running turn, open prompts, background tasks, and subagents.
The command refuses an agent that works, unless you pass --allow-busy. It stops
at the first failure. When the connection ends, look at the tab before you run
the command again. The new process can ask a question at its start: answer it in
the app or with "leapmux agent startup".`,
		Mutates:  true,
		Examples: []cli.Example{{Command: "leapmux agent restart 87a19d5f title:Reviewer"}, {Command: "leapmux agent restart self --allow-self --allow-busy"}},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("allow-busy", false, "allow interruption of active work on each selected agent")
			fs.Bool(allowSelfFlag, false, "restart the calling agent last, even if this ends the command before it receives a reply")
			cli.SetFlagGroup(fs, allowSelfFlag, "Safety")
			cli.SetFlagGroup(fs, "allow-busy", "Safety")
			addTargetWorkspaceFlag(fs)
		},
		Complete: completeTargets, Run: runAgentRestart,
	})
}

func restartBusy(id, detail string) error {
	return cli.Newf(cli.CodeTabBusyRefused, "cannot restart %s while %s", id, detail).WithHint("pass --allow-busy to interrupt this work and restart")
}

func (s *session) preflightAgentRestarts(targets []tabTarget, allowBusy bool) (map[string]leapmuxv1.AgentProvider, error) {
	groups, _ := groupAgentsByWorker(targets)
	providers := make(map[string]leapmuxv1.AgentProvider, len(targets))
	for _, group := range groups {
		if err := maybePreflightWorker(s.ctx, s.c, group.workerID); err != nil {
			return nil, err
		}
		var list leapmuxv1.ListAgentsResponse
		if err := callInnerRPC(s.ctx, s.c, group.workerID, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{TabIds: group.agentIDs}, &list); err != nil {
			return nil, err
		}
		byID := make(map[string]*leapmuxv1.AgentInfo, len(list.Agents))
		for _, info := range list.Agents {
			byID[info.GetId()] = info
		}
		for _, id := range group.agentIDs {
			info := byID[id]
			switch {
			case info == nil:
				return nil, cli.Newf(cli.CodeNotFound, "the Worker has no agent %s", id)
			case info.ParentAgentId != "":
				return nil, cli.Newf(cli.CodeConflict, "child %s shares its parent’s process", id)
			case info.AgentProvider == leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES:
				return nil, cli.Newf(cli.CodeConflict, "Hermes tab %s uses a shared gateway", id).WithHint("the Worker owner can choose Restart Hermes Gateway… from a Hermes tab or the Worker menu")
			case info.Status == leapmuxv1.AgentStatus_AGENT_STATUS_STARTING:
				return nil, cli.Newf(cli.CodeConflict, "agent %s is starting", id)
			case !info.SupportsAgentRestart:
				return nil, cli.Newf(cli.CodeConflict, "agent %s does not support process restart", id)
			}
			if detail := agentBusyDetail(info); !allowBusy && detail != "" {
				return nil, restartBusy(id, detail)
			}
			providers[id] = info.AgentProvider
		}
	}
	return providers, nil
}

func runAgentRestart(inv *cli.Invocation) (any, error) {
	inputs := inv.Variadic("agent")
	if len(inputs) == 0 || slices.ContainsFunc(inputs, func(raw string) bool { return strings.TrimSpace(raw) == "" }) {
		return nil, cli.Usagef("give at least one nonempty agent selector")
	}
	stream, timed, closeAll, err := openWaitableSession(inv, true)
	if err != nil {
		return nil, err
	}
	defer closeAll()
	targets, err := timed.resolveVariadicTabs(resolve.KindAgent, inputs, resolve.Need{WorkerID: true})
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, cli.Newf(cli.CodeNotFound, "no agents matched the selection")
	}
	self, _, err := timed.resolveSelfAgentIdentity(timed.listing())
	if err != nil {
		return nil, err
	}
	anchor := callingTabID()
	order := make([]int, 0, len(targets))
	for i, t := range targets {
		if t.Self || t.ID == self || t.ID == anchor {
			if !boolFlag(inv, allowSelfFlag) {
				return nil, errSelfTargetRefused("refusing to restart the calling agent " + t.ID)
			}
			targets[i].Self = true
		} else {
			order = append(order, i)
		}
	}
	for i, t := range targets {
		if t.Self {
			order = append(order, i)
		}
	}
	busy := boolFlag(inv, "allow-busy")
	providers, err := timed.preflightAgentRestarts(targets, busy)
	if err != nil {
		return nil, err
	}
	results := make([]agentRestartResult, len(targets))
	var warnings, completed []string
	for pos, index := range order {
		target := targets[index]
		result, err := restartOneAgent(stream, target, providers[target.ID], busy)
		if err != nil {
			failure := cli.FromError(err)
			if len(completed) > 0 {
				failure = failure.WithHint("restarted %s", strings.Join(completed, ", "))
			}
			for _, warning := range warnings {
				failure = failure.WithHint("%s", warning)
			}
			failure = failure.WithHint("check agent %s before trying again", target.ID)
			if pos+1 < len(order) {
				var remaining []string
				for _, i := range order[pos+1:] {
					remaining = append(remaining, targets[i].ID)
				}
				failure = failure.WithHint("not attempted: %s", strings.Join(remaining, ", "))
			}
			return nil, failure
		}
		results[index] = result
		completed = append(completed, target.ID)
		if result.IdentityPending {
			warnings = append(warnings, fmt.Sprintf("%s restarted. The next message will verify the saved session.", target.ID))
		}
		if len(result.PausedChildIDs) > 0 {
			warnings = append(warnings, fmt.Sprintf("%s restarted. Check child queues %s before resuming them.", target.ID, strings.Join(result.PausedChildIDs, ", ")))
		}
	}
	if inv.Printer.Format == cli.FormatText {
		for _, warning := range warnings {
			if err := inv.Printer.Notice("%s", warning); err != nil {
				return nil, err
			}
		}
	}
	if len(results) == 1 {
		return results[0], nil
	}
	return agentRestartBatchResult{Agents: results}, nil
}

func restartOneAgent(s *session, target tabTarget, provider leapmuxv1.AgentProvider, allowBusy bool) (agentRestartResult, error) {
	request := &leapmuxv1.RestartAgentRequest{AgentId: target.ID, AllowSelf: target.Self}
	unknown := func() error { return cli.Newf(cli.CodeInternal, "the restart outcome for %s is unknown", target.ID) }
	for {
		var reply leapmuxv1.RestartAgentResponse
		err := callInnerRPC(s.ctx, s.c, target.WorkerID, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, request, &reply, untimedIPCLane)
		if err != nil {
			var rpc *codedRPCError
			// Connect can report a lost IPC reply as Unavailable after dispatch.
			// The IPC stage also covers failure to reach the socket.
			_, ipc := s.c.(*control.WorkerIPCClient)
			if !errors.As(err, &rpc) || rpc.Code == stageRPCFailed || rpc.Code == stageUnmarshalFailed ||
				ipc && rpc.Code == stageChannelOpenFailed && connect.CodeOf(rpc.Cause) == connect.CodeUnavailable {
				return agentRestartResult{}, cli.FromError(err).WithHint("the restart outcome for %s is unknown", target.ID)
			}
			return agentRestartResult{}, err
		}
		if success := reply.GetRestarted(); success != nil {
			status := success.ActiveStatus
			if status == nil || status.Status != leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE || status.AgentProvider != provider {
				return agentRestartResult{}, unknown()
			}
			for i, id := range success.PausedChildIds {
				if id == "" || id == target.ID || i > 0 && id <= success.PausedChildIds[i-1] {
					return agentRestartResult{}, unknown()
				}
			}
			return agentRestartResult{ID: target.ID, IdentityPending: success.IdentityPending, PausedChildIDs: success.PausedChildIds}, nil
		}
		a := reply.GetConfirmationRequired()
		if a == nil || a.Stopped || a.AgentId != target.ID || a.AgentProvider != provider || a.ProcessInstanceId == "" || a.OutputGeneration <= 0 || a.SessionLifetimeId == "" {
			return agentRestartResult{}, unknown()
		}
		var work []string
		if a.TurnActive {
			work = append(work, "a turn is active")
		}
		if a.PromptPending {
			work = append(work, "a prompt awaits an answer")
		}
		if a.BackgroundWork {
			work = append(work, "background work is running")
		}
		if a.OtherWork {
			work = append(work, "other work is in progress")
		}
		if len(work) == 0 {
			return agentRestartResult{}, unknown()
		}
		if request.Approval != nil {
			return agentRestartResult{}, cli.Newf(cli.CodeConflict, "agent %s changed during restart approval", target.ID)
		}
		if !allowBusy {
			return agentRestartResult{}, restartBusy(target.ID, strings.Join(work, ", "))
		}
		request.Approval = a
	}
}
