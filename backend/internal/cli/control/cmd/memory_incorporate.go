package cmd

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func newMemoryIncorporateCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:     "incorporate [entry]...",
		Short:   "Let an agent write entries of a repository into its AGENTS.md",
		Mutates: true,
		Long: `Give an agent the task to write entries of a repository into its AGENTS.md. Without
an entry, the task has every entry of the repository.

The command opens a new agent in a new git worktree, so that its changes stay on a
branch. With --agent, it sends the task to an agent that runs already.

LeapMux deletes an entry of the task when its passage is on the default branch of the
repository, also a confirmed one. Bring it back with "leapmux memory restore". When an
agent starts the task itself, you still decide about each confirmed entry.`,
		Args: map[string]string{"entry": memoryEntryHelp},
		Examples: []cli.Example{
			{Command: "leapmux memory incorporate"},
			{Command: "leapmux memory incorporate 8f2k q7r2 --agent 3b9c"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("agent", "", "send the task to this agent, and open no new one")
			cli.SetFlagGroup(fs, "agent", "Agent")
			fs.String("provider", "", `provider of the new agent. When unset, uses account launch defaults ("leapmux agent defaults"), $LEAPMUX_CONTROL_AGENT_PROVIDER, or the sole provider on the Worker`)
			cli.SetEnvDefault(fs, "provider", controlenv.AgentProviderVariable)
			cli.SetFlagGroup(fs, "provider", "Agent")
			addWorkingDirFlag(fs, "a directory of the repository")
			cli.SetFlagGroup(fs, "dir", "Git & Directory")
			addPlacementFlags(fs)
		},
		Complete: completeMemoryEntries,
		FlagComplete: mergeFlagCompletions(
			map[string]cobra.CompletionFunc{"agent": completeAgentFlag, "provider": completeProviderFlag},
			tabPositionFlagCompletions(),
		),
		Run: runMemoryIncorporate,
	}), commandSshPolicy{ambientWorker: true})
}

// memoryTask is the result of `memory incorporate`: the agent that got the task.
type memoryTask struct {
	ID string `json:"id"`
	// TaskID is empty for a task that an agent started.
	TaskID string `json:"task_id,omitempty"`
	// Branch is the branch of the new worktree. It is empty for an agent that ran already.
	Branch      string             `json:"branch,omitempty"`
	WorkspaceID string             `json:"workspace_id,omitempty"`
	WorkerID    string             `json:"worker_id"`
	InputID     string             `json:"input_id,omitempty"`
	Delivery    inputDeliveryState `json:"delivery,omitempty"`
}

func (t memoryTask) RenderText(w io.Writer) error {
	text := fmt.Sprintf("Sent the task to agent %s.", cli.ShortID(t.ID))
	if t.Branch != "" {
		text = fmt.Sprintf("Opened agent %s with the task, in a new worktree on the branch %s.", cli.ShortID(t.ID), t.Branch)
	}
	_, err := fmt.Fprintln(w, termsanitize.SingleLine(text))
	return err
}

func runMemoryIncorporate(inv *cli.Invocation) (any, error) {
	handles, err := readMemoryHandles(inv.Variadic("entry"))
	if err != nil {
		return nil, err
	}
	for i, handle := range handles {
		if handle.version != "" {
			return nil, cli.Usagef("%q states a version, but the task has the present text of each entry", inv.Variadic("entry")[i])
		}
	}
	agent := strings.TrimSpace(stringFlag(inv, "agent"))
	if inv.Changed("agent") {
		if agent == "" {
			return nil, cli.Usagef("--agent is empty")
		}
		var others []string
		inv.Command.Flags().Visit(func(f *pflag.Flag) {
			if f.Name != "agent" && inv.Command.LocalNonPersistentFlags().Lookup(f.Name) != nil {
				others = append(others, "--"+f.Name)
			}
		})
		if len(others) > 0 {
			return nil, cli.Usagef("%s applies only to a new agent, so it cannot be combined with --agent", strings.Join(others, " and "))
		}
	}
	if inv.Changed("dir") && strings.TrimSpace(stringFlag(inv, "dir")) == "" {
		return nil, cli.Usagef("--dir is empty")
	}
	if err := validateFocusFlags(inv); err != nil {
		return nil, err
	}
	if err := validatePositionFlags(inv); err != nil {
		return nil, err
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	if agent != "" {
		return s.incorporateWithAgent(agent, handles)
	}
	return s.incorporateWithNewAgent(handles)
}

// incorporationPrompt gets the task from the machine where the agent works, because the agent reports
// there, and only that machine knows the task.
func (s *session) incorporationPrompt(workerID, dir string, handles []memoryHandle) (*leapmuxv1.GetMemoryIncorporationPromptResponse, error) {
	if err := maybePreflightWorker(s.ctx, s.c, workerID); err != nil {
		return nil, err
	}
	call := func(procedure string, req, resp proto.Message) error {
		return callInnerRPC(s.ctx, s.c, workerID, procedure, req, resp)
	}
	request := &leapmuxv1.GetMemoryIncorporationPromptRequest{WorkingDir: dir}
	if len(handles) > 0 {
		// Another machine can have saved the entry.
		if err := call(leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure, &leapmuxv1.GetAccountStoreRequest{Refresh: true}, &leapmuxv1.GetAccountStoreResponse{}); err != nil {
			return nil, err
		}
		list := &leapmuxv1.ListMemoryResponse{}
		if err := call(leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{}, list); err != nil {
			return nil, err
		}
		for _, handle := range handles {
			view, err := findMemoryEntry(call, list.GetEntries(), handle.id)
			if err != nil {
				return nil, err
			}
			request.EntryIds = append(request.EntryIds, view.GetEntryId())
		}
	}
	resp := &leapmuxv1.GetMemoryIncorporationPromptResponse{}
	return resp, call(leapmuxv1connect.WorkerMemoryServiceGetMemoryIncorporationPromptProcedure, request, resp)
}

func (s *session) incorporateWithAgent(handle string, handles []memoryHandle) (any, error) {
	target, err := s.resolveTab(resolve.KindAgent, handle, resolve.Need{WorkerID: true})
	if err != nil {
		return nil, err
	}
	info, err := s.agentInfo(target)
	if err != nil {
		return nil, err
	}
	task, err := s.incorporationPrompt(target.WorkerID, info.GetWorkingDir(), handles)
	if err != nil {
		return nil, err
	}
	inputID := id.Generate()
	ack, err := enqueueAgentInput(s.ctx, s.c, target, userMessage{text: task.GetPrompt()}.request(target.ID, inputID))
	if err != nil {
		return nil, err
	}
	state, hint := inputDelivery(target.ID, ack.GetSnapshot(), ack.GetAcceptedSeq(), inputID, time.Now())
	noticeInputDelivery(s.inv, hint)
	return memoryTask{ID: target.ID, TaskID: task.GetTaskId(), WorkerID: target.WorkerID, InputID: inputID, Delivery: state}, nil
}

func (s *session) incorporateWithNewAgent(handles []memoryHandle) (any, error) {
	p, err := s.placement()
	if err != nil {
		return nil, err
	}
	if err := s.requireWorker(p); err != nil {
		return nil, err
	}
	dir := stringFlag(s.inv, "dir")
	if !s.inv.Changed("dir") {
		if dir = s.defaultWorkerDir(p.WorkerID); dir == "" {
			return nil, cli.Usagef("give a directory of the repository with --dir")
		}
	}
	task, err := s.incorporationPrompt(p.WorkerID, dir, handles)
	if err != nil {
		return nil, err
	}
	// Two tasks of one repository need two branches.
	branch := "agents-md-" + strings.ToLower(id.Generate()[:6])
	var result *openAgentResult
	err = withWorkerChannel(s.ctx, s.c, p.WorkerID, func(w workerCall) error {
		var provider leapmuxv1.AgentProvider
		if s.inv.Changed("provider") {
			if provider, err = parseProviderFlag(stringFlag(s.inv, "provider")); err != nil {
				return err
			}
		}
		if provider, err = resolveAgentLaunchProvider(s.ctx, w.Call, launchProviderRequest{
			provider:        provider,
			providerFlagSet: s.inv.Changed("provider"),
			agentTab:        isAgentTab(),
		}); err != nil {
			return err
		}
		prompt := task.GetPrompt()
		result, err = openAgentAndAddTab(s.ctx, s.c, w, openAgentArgs{
			ParentTabID: p.ParentTabID, WorkspaceID: p.WorkspaceID, WorkerID: p.WorkerID, TileID: p.TileID, Position: p.Position,
			Launch: &leapmuxv1.AgentLaunch{
				AgentProvider: provider,
				WorkingDir:    dir,
				GitSetup:      &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CreateWorktree{CreateWorktree: &leapmuxv1.GitCreateWorktree{Branch: branch}}},
			},
			InitialMessage: &prompt, RequestID: id.Generate(),
		})
		if err != nil {
			return err
		}
		revealTabBestEffort(s.ctx, w, shouldFocusNewTab(s.inv), result.Agent.GetId())
		return nil
	})
	if err != nil {
		return nil, err
	}
	return memoryTask{ID: result.Agent.GetId(), TaskID: task.GetTaskId(), Branch: branch, WorkspaceID: p.WorkspaceID, WorkerID: p.WorkerID}, nil
}
