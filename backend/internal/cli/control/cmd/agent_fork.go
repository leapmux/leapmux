package cmd

import (
	"context"
	"maps"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

type forkHintError struct {
	err  error
	hint string
}

var _ cli.HintProvider = (*forkHintError)(nil)

func (e *forkHintError) Error() string      { return e.err.Error() }
func (e *forkHintError) Unwrap() error      { return e.err }
func (e *forkHintError) CLIHints() []string { return []string{e.hint} }

func newAgentForkCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:     "fork <agent> [prompt]",
		Short:   "Fork an agent's conversation history and settings into a new agent tab",
		Mutates: true,
		Args: map[string]string{
			"prompt": `Optional first message to send to the forked agent ("-" reads stdin). Mutually exclusive with --message and --file.`,
		},
		Long: `Open a new agent tab with a copy of an agent's conversation history and
settings.

A copy of the history has these conditions:
  - The source agent is idle: it does not work and does not wait for an
    answer. An agent can therefore fork itself only with --fresh.
  - The provider can copy a session, and the agent has one.
  - Some providers copy the history only into the source directory. They
    refuse --worktree and another --dir.

--fresh copies only the settings (provider, model, effort, permission mode,
provider options, and working directory) into an empty session. It needs
none of these conditions, and it also takes another Worker with --worker.

The fork requests access to the primary directory only. Repeat --add-dir
for each additional directory on the target Worker. Use --fresh --scratch
to start with a new folder and no history.

Pass --worktree <branch> to fork the agent directly into a fresh git worktree,
or override individual settings (--model, --effort, --permission-mode,
--permissions, --option, --dir, --title).

--permissions selects a standard permission preset in place of the source
agent's settings for the axes that the preset sets. With --fresh,
--permissions default starts with the provider's own default permissions.

The fork keeps the role of the source agent. --role gives it another one, and the
choices of that role replace the settings of the source agent.`,
		Next: []string{
			`leapmux agent send <id> "Try an alternative approach" --wait`,
			`leapmux agent wait <id>`,
		},
		Examples: []cli.Example{
			{Command: "leapmux agent fork 87a19d5f"},
			{Command: `leapmux agent fork 87a19d5f "Try an alternative implementation" --worktree alt-approach --base main`},
			{Command: `leapmux agent fork self --fresh --model opus --title reviewer`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("model", "", "override model id")
			fs.String("effort", "", "override reasoning effort")
			fs.String("permission-mode", "", "override permission mode")
			addLaunchPermissionsFlag(fs)
			fs.StringArray("option", nil, "override provider option as key=value; repeat for more than one")
			fs.String("title", "", `tab title (default: "<source title> (fork)")`)
			for _, name := range []string{"model", "effort", "permission-mode", permissionsFlag, "option", "title"} {
				cli.SetFlagGroup(fs, name, "Agent")
			}
			addRoleFlags(fs)
			fs.Bool("fresh", false, "clone settings into a fresh empty session without copying conversation history")
			fs.StringP("message", "m", "", `queue a first message on the forked agent ("-" reads stdin)`)
			fs.String("file", "", `read the first message from this file ("-" reads stdin)`)
			fs.StringArray("attach", nil, "attach this file to the first message; repeat for more than one")
			addRequestIDFlag(fs)
			addLaunchReplayHashFlag(fs)
			for _, name := range []string{"fresh", "message", "file", "attach", "request-id"} {
				cli.SetFlagGroup(fs, name, "Session & Input")
			}
			fs.Bool("wait", false, "wait until the forked agent settles (and print its reply when a message was sent)")
			fs.Bool("all", false, "with --wait and a message, print every reply, not only the last one")
			fs.Duration("timeout", 0, "with --wait, stop waiting after this long, such as 90s or 30m; 0 waits without a limit")
			addOutputSchemaFlags(fs)
			for _, name := range []string{"wait", "all", "timeout", outputSchemaFlag, schemaRetriesFlag} {
				cli.SetFlagGroup(fs, name, "Wait")
			}
			fs.String("dir", "", "working directory of the new agent: "+workerPathForms+" (default: the directory of the source agent)")
			cli.SetFlagGroup(fs, "dir", "Git & Directory")
			addAgentDirectoryFlags(fs)
			addGitSetupFlags(fs)
			addPlacementFlags(fs)
		},
		FlagComplete: mergeFlagCompletions(
			agentOptionFlagCompletions(),
			map[string]cobra.CompletionFunc{roleFlag: completeRoleFlag},
			gitSetupFlagCompletions(),
			tabPositionFlagCompletions(),
		),
		Complete: completeTargets,
		Run:      runAgentFork,
	})
}

// presetOptions returns the options of the preset of kind among presets, or
// nil when presets holds none of that kind.
func presetOptions(presets []*leapmuxv1.PermissionPreset, kind leapmuxv1.PermissionPresetKind) map[string]string {
	if kind == leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
		return nil
	}
	for _, preset := range presets {
		if preset.GetKind() == kind {
			return preset.GetOptions()
		}
	}
	return nil
}

func clonedAgentOptions(groups []*leapmuxv1.AvailableOptionGroup) map[string]string {
	opts := map[string]string{}
	for _, g := range groups {
		if g == nil || g.GetId() == "" || g.GetCurrentValue() == "" {
			continue
		}
		// Include non-mutable runtime options too: a forked/exported agent is
		// launched fresh and accepts launch-time options (model, effort, etc.).
		opts[g.GetId()] = g.GetCurrentValue()
	}
	return opts
}

func runAgentFork(inv *cli.Invocation) (any, error) {
	fresh := boolFlag(inv, "fresh")
	if !fresh && boolFlag(inv, "scratch") {
		return nil, cli.Usagef("--scratch requires --fresh when forking")
	}
	flags, err := parseAgentLaunchFlags(inv)
	if err != nil {
		return nil, err
	}
	if !fresh && flags.launch.GetDefaultPermissions() {
		return nil, cli.Usagef("--permissions default requires --fresh when forking")
	}

	s, timed, closeAll, err := openWaitableSession(inv, flags.wait)
	if err != nil {
		return nil, err
	}
	defer closeAll()

	srcTarget, err := timed.resolveTab(resolve.KindAgent, inv.Arg("agent"), resolve.Need{WorkerID: true, WorkspaceID: true, TileID: true})
	if err != nil {
		return nil, err
	}

	// Default placement lands beside the source agent in the same workspace/tile/worker
	// unless overridden explicitly by placement flags.
	p, err := timed.placementForFork(srcTarget)
	if err != nil {
		return nil, err
	}

	if !fresh && p.WorkerID != srcTarget.WorkerID {
		return nil, cli.Usagef("cannot fork native conversation history across Workers (pass --fresh to clone settings on another Worker)")
	}

	if p.WorkerID == srcTarget.WorkerID {
		if err := maybePreflightWorker(timed.ctx, s.c, srcTarget.WorkerID); err != nil {
			return nil, err
		}
	} else {
		g, gctx := errgroup.WithContext(timed.ctx)
		g.Go(func() error {
			return maybePreflightWorker(gctx, s.c, srcTarget.WorkerID)
		})
		g.Go(func() error {
			return maybePreflightWorker(gctx, s.c, p.WorkerID)
		})
		if err := g.Wait(); err != nil {
			return nil, err
		}
	}

	resolveLaunchInputs := func(info *leapmuxv1.AgentInfo) (string, map[string]string, string, error) {
		launchTitle := flags.title
		if launchTitle == "" && info.GetTitle() != "" {
			launchTitle = info.GetTitle() + " (fork)"
		}
		opts := clonedAgentOptions(info.GetOptionGroups())
		// The preset replaces the source's value of each axis that it sets. An
		// explicit flag for such an axis stays, so the Worker refuses a flag
		// that contradicts the preset. With --permissions default, drop every
		// permission axis cloned from the source so the provider starts with
		// its own default.
		if flags.launch.GetDefaultPermissions() {
			delete(opts, "permissionMode")
			for _, preset := range info.GetPermissionPresets() {
				for id := range preset.GetOptions() {
					delete(opts, id)
				}
			}
		}
		for id := range presetOptions(info.GetPermissionPresets(), flags.launch.GetPermissionPreset()) {
			delete(opts, id)
		}
		maps.Copy(opts, flags.launch.GetOptions())

		var dir string
		if selector := flags.launch.GetGitSetup().GetUseWorktree(); selector != nil {
			if !inv.Changed("dir") && selector.GetBranch() != "" && p.WorkerID == srcTarget.WorkerID && strings.TrimSpace(info.GetWorkingDir()) != "" {
				dir = info.GetWorkingDir()
			} else {
				var dirErr error
				dir, dirErr = timed.worktreeRepoDir(p.WorkerID, selector)
				if dirErr != nil {
					return "", nil, "", dirErr
				}
			}
		} else if inv.Changed("dir") {
			dir = stringFlag(inv, "dir")
		} else if !flags.launch.GetScratch() {
			dir = info.GetWorkingDir()
		}
		return launchTitle, opts, dir, nil
	}

	var (
		srcInfo     *leapmuxv1.AgentInfo
		launchTitle string
		opts        map[string]string
		dir         string
	)
	if p.WorkerID != srcTarget.WorkerID {
		srcInfo, err = timed.agentInfo(srcTarget)
		if err != nil {
			return nil, err
		}
		launchTitle, opts, dir, err = resolveLaunchInputs(srcInfo)
		if err != nil {
			return nil, err
		}
	}

	var result *openAgentResult
	var opened bool
	stage := retryStageDuringSend
	launchReceipt := newAgentLaunchReceipt(s)
	err = withWorkerChannel(timed.ctx, s.c, p.WorkerID, func(w workerCall) error {
		if srcInfo == nil {
			var infoErr error
			srcInfo, infoErr = agentInfoOnChannel(timed.ctx, w, srcTarget.ID)
			if infoErr != nil {
				return infoErr
			}
			var inputErr error
			launchTitle, opts, dir, inputErr = resolveLaunchInputs(srcInfo)
			if inputErr != nil {
				return inputErr
			}
		}
		if len(flags.launch.GetAdditionalDirs()) > 0 {
			if strings.TrimSpace(dir) == "" {
				return cli.Usagef("--add-dir requires a primary directory")
			}
			providers, err := listAvailableProviders(timed.ctx, w.Call)
			if err != nil {
				return err
			}
			if _, err = directoryProvider(providers, srcInfo.GetAgentProvider(), false, !fresh); err != nil {
				return err
			}
		}
		roleID, roleAgent, err := timed.roleOfFork(w, dir, srcInfo, opts, flags, fresh)
		if err != nil {
			return err
		}
		launch := proto.CloneOf(flags.launch)
		launch.AgentProvider, launch.Options, launch.WorkingDir, launch.RoleId = srcInfo.GetAgentProvider(), opts, dir, roleID
		if launch.WithoutWorkspaceMemory == nil && srcInfo.GetWithoutWorkspaceMemory() {
			launch.WithoutWorkspaceMemory = new(true)
		}
		var forkSource *leapmuxv1.AgentForkSource
		if !fresh {
			if policy := srcInfo.GetForkCapabilities(); policy != nil {
				if policy.UnavailableReason != "" {
					return cli.Usagef("%s Pass --fresh to copy settings only.", policy.UnavailableReason)
				}
				// The Worker resolves existing selectors, symlinks and remote path syntax.
				if flags.launch.GetGitSetup().GetCreateWorktree() != nil && !policy.NewWorktree {
					return cli.Usagef("this provider can copy history only in the source directory. Pass --fresh to copy settings only")
				}
			}
			forkSource = &leapmuxv1.AgentForkSource{SourceAgentId: srcTarget.ID}
		}
		var openErr error
		result, openErr = openAgentAndAddTab(timed.ctx, s.c, w, openAgentArgs{
			ParentTabID:    p.ParentTabID,
			AttentionMode:  p.AttentionMode,
			WorkspaceID:    p.WorkspaceID,
			WorkerID:       p.WorkerID,
			TileID:         p.TileID,
			Title:          launchTitle,
			Launch:         launch,
			RoleAgent:      roleAgent,
			InitialMessage: flags.atomicInitialMsg,
			ForkSource:     forkSource,
			Position:       p.Position,
			RequestID:      flags.requestID,
			RequestScope:   requestScopeAgentFork,
			BeforeSend: func(request *leapmuxv1.OpenAgentRequest) error {
				return launchReceipt.freeze(inv, request, p, flags, srcTarget.ID)
			},
		})
		if openErr != nil {
			if !fresh && connect.CodeOf(openErr) == connect.CodeFailedPrecondition {
				return &forkHintError{
					err:  openErr,
					hint: "wait for the source agent to finish or pass --fresh to clone settings without history",
				}
			}
			return openErr
		}
		opened = true
		revealTabBestEffort(timed.ctx, w, flags.focus, result.Agent.GetId())
		if len(flags.launch.GetAdditionalDirs()) > 0 {
			if err := awaitAgentDirectoryStartup(timed.ctx, w, result.Agent.GetId()); err != nil {
				stage = retryStageDuringWait
				return err
			}
		}
		if flags.postOpenMsg && !flags.wait {
			inputID := requestScopedID(flags.requestID, requestScopeAgentSend, result.Agent.GetId())
			if err := w.Call(timed.ctx, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, flags.msg.request(result.Agent.GetId(), inputID), nil); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if launchReceipt.attemptID == "" {
			return nil, err
		}
		return nil, launchReceipt.finishLaunchError(err, stage, opened, flags)
	}

	return finishAgentLaunch(inv, s, p, result, flags, agentLaunchMeta{
		verb: "forked", receipt: launchReceipt,
	})
}

func agentInfoOnChannel(ctx context.Context, w workerCall, agentID string) (*leapmuxv1.AgentInfo, error) {
	return readAgentInfo(func(method string, in, out proto.Message) error { return w.Call(ctx, method, in, out) }, agentID)
}

// readAgentInfo reads the Worker's record of the agent agentID through call.
func readAgentInfo(call workerCaller, agentID string) (*leapmuxv1.AgentInfo, error) {
	var resp leapmuxv1.ListAgentsResponse
	if err := call(leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{TabIds: []string{agentID}}, &resp); err != nil {
		return nil, err
	}
	for _, a := range resp.GetAgents() {
		if a.GetId() == agentID {
			return a, nil
		}
	}
	return nil, cli.Newf(cli.CodeNotFound, "the Worker has no agent %s", agentID)
}

func (s *session) placementForFork(src tabTarget) (placement, error) {
	exp, err := s.resolveExplicitPlacement()
	if err != nil {
		return placement{}, err
	}
	p := placement{
		WorkspaceID: src.WorkspaceID,
		TileID:      src.TileID,
		WorkerID:    src.WorkerID,
		Position:    exp.Position,
	}
	if exp.Inputs.ExplicitWorkerID {
		p.WorkerID = exp.Inputs.WorkerID
	}
	switch {
	case exp.HasRefTarget:
		p.WorkspaceID = exp.Inputs.WorkspaceID
		p.TileID = exp.Inputs.TileID
	case exp.Inputs.ExplicitTileID:
		// Validate --tile against --workspace when both are set and derive the
		// workspace when only --tile is set.
		got, err := resolve.Resolve(s.ctx, s.deps(), resolve.Need{WorkspaceID: true, TileID: true}, resolve.Inputs{
			WorkspaceID:         exp.Inputs.WorkspaceID,
			ExplicitWorkspaceID: exp.Inputs.ExplicitWorkspaceID,
			TileID:              exp.Inputs.TileID,
			ExplicitTileID:      true,
		})
		if err != nil {
			return placement{}, err
		}
		p.WorkspaceID = got.WorkspaceID
		p.TileID = got.TileID
	case exp.Inputs.ExplicitWorkspaceID:
		p.WorkspaceID = exp.Inputs.WorkspaceID
		p.TileID = ""
	}
	parent, err := s.launchParent()
	if err != nil {
		return placement{}, err
	}
	return s.chooseParentPlacement(p, exp, parent)
}
