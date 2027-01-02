package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/coder/quartz"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/util/validate"
)

func newShellCommand() *cobra.Command {
	cmd := cli.NewLeaf(cli.Leaf{
		Use:              "shell [worker]",
		Aliases:          []string{"sh"},
		Short:            "Open a new terminal on a Worker and attach to it interactively",
		Mutates:          true,
		QuietUnsupported: true,
		Long: `Open a new terminal tab in a Worker user's home directory and attach to it
interactively over the encrypted Worker channel.

By default, the tab closes automatically when the remote shell exits, and this
command exits with the remote shell's exit status. Pass --keep to leave the tab
and its scrollback open in LeapMux after exit.

Press Ctrl-] (ASCII 0x1d, or the key set by --detach) to detach cleanly without
closing the remote shell. LeapMux prints the command to re-attach later.

Outside a LeapMux tab, --workspace defaults to your CLI context workspace, else
the first active workspace on the Hub; if you have no active workspaces, LeapMux
creates one whose title is the name of the working folder.`,
		Examples: []cli.Example{
			{Comment: "Open an interactive shell on your default Worker.", Command: "leapmux worker shell"},
			{Comment: "Open a shell on a specific Worker by name.", Command: "leapmux worker shell name:gpu-box"},
			{Comment: "Start in a specific directory and run a command after startup.", Command: "leapmux worker shell name:gpu-box --dir '~/src/app' --command 'git status'"},
			{Comment: "Keep the tab open in LeapMux after the shell exits.", Command: "leapmux worker shell --keep"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("dir", "", "working directory of the terminal: "+workerPathForms+" (default: the home directory of the Worker's user)")
			fs.String("start-dir", "", "directory the shell starts in (default: --dir)")
			fs.String("shell", "", "shell to start (default: the Worker's default shell)")
			fs.String("command", "", "evaluate this command in the original shell after startup")
			fs.String("title", "", "tab title (default: the Worker picks one)")
			for _, name := range []string{"dir", "start-dir", "shell", "command", "title"} {
				cli.SetFlagGroup(fs, name, "Shell")
			}

			fs.String("detach", "ctrl-]", "key sequence that detaches without closing the remote shell (e.g. ctrl-], ctrl-b, ctrl-a)")
			fs.Bool("keep", false, "keep the terminal tab open after the shell exits")
			for _, name := range []string{"detach", "keep"} {
				cli.SetFlagGroup(fs, name, "Session")
			}

			fs.String("workspace", "", "workspace for the new tab (default: current tab, CLI context, first active workspace, or a new workspace)")
			fs.String("tile", "", "tile for the new tab (default: current tab's tile, else the workspace's first tile)")
			fs.Bool("focus", false, "reveal and focus the new tab in open LeapMux windows")
			fs.Bool("no-focus", false, "keep the new tab in the background without focusing it")
			for _, name := range []string{"workspace", "tile", "focus", "no-focus"} {
				cli.SetFlagGroup(fs, name, "Placement")
			}
		},
		Complete: completeTargets,
		FlagComplete: map[string]cobra.CompletionFunc{
			"shell": completeShellFlag,
		},
		Run: runShell,
	})
	cli.DisallowInheritedFlags(cmd, "json", "format", "fields")
	return withSshPolicy(cmd, commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

type shellRunDeps struct {
	openTransport        func(ctx context.Context) (*workerWatchTransport, error)
	fallbackCall         attachRPCCall
	clock                quartz.Clock
	queryInitialSize     func() (cols, rows int, ok bool)
	prepareLocalTerminal func() (cleanup func(), getSize func() (cols, rows int, ok bool), winch <-chan os.Signal, err error)
}

type shellRunOptions struct {
	WorkerID       string
	WorkspaceID    string
	TileID         string
	WorkingDir     string
	Shell          string
	ShellStartDir  string
	Title          string
	InitialCommand string
	DetachByte     byte
	Keep           bool
	Focus          bool
	Ephemeral      bool
}

func runShell(inv *cli.Invocation) (any, error) {
	if err := validateFocusFlags(inv); err != nil {
		return nil, err
	}
	detachByte, err := parseDetachByte(stringFlag(inv, "detach"))
	if err != nil {
		return nil, err
	}
	initialCommand, err := shellInitialCommandOf(inv)
	if err != nil {
		return nil, err
	}

	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	callSession := s.timed()
	workerID, err := callSession.resolveOptionalWorker(inv.Arg("worker"))
	if err == nil {
		err = maybePreflightWorker(callSession.ctx, s.c, workerID)
	}
	var workspaceID, tileID string
	if err == nil {
		workspaceID, tileID, err = resolveShellPlacement(callSession, inv, workerID)
	}
	callSession.Close()
	if err != nil {
		return nil, err
	}

	out := invocationOutWriter(inv)
	errOut := invocationErrWriter(inv)
	in := inv.Stdin
	if in == nil {
		in = os.Stdin
	}

	// Default to empty so the Worker normalizes it to its user's home directory
	// consistently across both local and remote Workers.
	var workingDir string
	if inv.Changed("dir") {
		workingDir = stringFlag(inv, "dir")
	}
	focus := inv.Changed("focus") && boolFlag(inv, "focus")

	opts := shellRunOptions{
		WorkerID:       workerID,
		WorkspaceID:    workspaceID,
		TileID:         tileID,
		WorkingDir:     workingDir,
		Shell:          stringFlag(inv, "shell"),
		ShellStartDir:  stringFlag(inv, "start-dir"),
		Title:          stringFlag(inv, "title"),
		InitialCommand: initialCommand,
		DetachByte:     detachByte,
		Keep:           boolFlag(inv, "keep"),
		Focus:          focus,
		Ephemeral:      s.ephemeral,
	}
	deps := shellRunDeps{
		openTransport: func(ctx context.Context) (*workerWatchTransport, error) {
			return newWorkerWatchTransport(ctx, s.c, workerID)
		},
		fallbackCall: func(ctx context.Context, method string, req, resp proto.Message) error {
			return callInnerRPC(ctx, s.c, workerID, method, req, resp)
		},
		clock: quartz.NewReal(),
		queryInitialSize: func() (int, int, bool) {
			return queryLocalTTYSize(in, out)
		},
		prepareLocalTerminal: func() (func(), func() (int, int, bool), <-chan os.Signal, error) {
			return prepareLocalTTY(in, out)
		},
	}
	return nil, runShellSession(s.ctx, s.c, opts, in, out, errOut, deps)
}

// resolveShellPlacement chooses the workspace and tile for `leapmux worker shell`:
//  1. Explicit --tile / --workspace flags (validating agreement when both are set).
//  2. Calling tab's workspace and tile when running inside an ordinary LeapMux tab.
//  3. Ephemeral Hub workspace when running under an ephemeral SSH session.
//  4. Configured CLI context workspace (context.json).
//  5. First active (non-archived) workspace from ListWorkspaces (deterministic).
//  6. A new workspace with the title shellWorkspaceTitle, when no active workspace
//     exists. The Worker of the shell saves the title.
func resolveShellPlacement(s *session, inv *cli.Invocation, workerID string) (workspaceID, tileID string, err error) {
	hasTile := inv.Changed("tile")
	hasWS := inv.Changed("workspace")
	if hasTile || hasWS {
		var in resolve.Inputs
		if hasTile {
			t, terr := s.resolveOne(resolve.KindTile, stringFlag(inv, "tile"))
			if terr != nil {
				return "", "", terr
			}
			in.TileID, in.ExplicitTileID = t.ID, true
		}
		if hasWS {
			w, werr := s.resolveOne(resolve.KindWorkspace, stringFlag(inv, "workspace"))
			if werr != nil {
				return "", "", werr
			}
			in.WorkspaceID, in.ExplicitWorkspaceID = w.ID, true
		}
		if !hasTile {
			return in.WorkspaceID, "", nil
		}
		got, rerr := resolve.Resolve(s.ctx, s.deps(), resolve.Need{WorkspaceID: true, TileID: true}, in)
		if rerr != nil {
			return "", "", rerr
		}
		return got.WorkspaceID, got.TileID, nil
	}

	if selfID := s.selfTabID(); selfID != "" {
		got, rerr := resolve.Resolve(s.ctx, s.deps(), resolve.Need{WorkspaceID: true, Want: resolve.Wants{TileID: true}}, resolve.Inputs{TabID: selfID})
		if rerr == nil && got.WorkspaceID != "" {
			return got.WorkspaceID, got.TileID, nil
		}
	}

	if s.ephemeral && s.ephemeralWorkspaceID != "" {
		return s.ephemeralWorkspaceID, "", nil
	}

	if ctxCfg, cerr := control.LoadContext(); cerr == nil && ctxCfg.Workspace != "" {
		ws, werr := s.resolveExistingWorkspace(ctxCfg.Workspace)
		if werr != nil {
			return "", "", werr
		}
		return ws.ID, "", nil
	}

	active, err := listActiveWorkspaces(s.ctx, s.c, "")
	if err != nil {
		return "", "", err
	}
	if len(active) > 0 {
		return active[0].GetId(), "", nil
	}
	created, err := s.createWorkspace(shellWorkspaceTitle(stringFlag(inv, "dir")), "", workerID)
	if err != nil {
		return "", "", err
	}
	reportMissingTitle(inv.Printer, created)
	return created.id, "", nil
}

// shellWorkspaceTitle is the title of a workspace that a shell creates: the base name of its
// working folder. Without --dir, the shell starts in the home folder of the Worker, whose
// name this command does not know.
func shellWorkspaceTitle(workingDir string) string {
	if title := validate.CleanName(fileTabBasename(strings.TrimSpace(workingDir))); title != "" && title != "~" && title != "." {
		return title
	}
	return "New workspace"
}

// runShellSession opens a new terminal tab and attaches to it over one shared
// workerWatchTransport, closing the tab automatically when the shell exits
// unless opts.Keep is true.
func runShellSession(
	parentCtx context.Context,
	c control.Peer,
	opts shellRunOptions,
	in io.Reader,
	out io.Writer,
	errOut io.Writer,
	deps shellRunDeps,
) error {
	var initCols, initRows int
	if deps.queryInitialSize != nil {
		if cols, rows, ok := deps.queryInitialSize(); ok && cols > 0 && rows > 0 {
			initCols, initRows = cols, rows
		}
	}

	wt, err := deps.openTransport(parentCtx)
	if err != nil {
		return err
	}

	openCtx, openCancel := rpcDeadline(parentCtx)
	opened, err := openTerminalAndAddTab(openCtx, c, wt.caller, openTerminalArgs{
		WorkspaceID:    opts.WorkspaceID,
		WorkerID:       opts.WorkerID,
		TileID:         opts.TileID,
		WorkingDir:     opts.WorkingDir,
		Shell:          opts.Shell,
		ShellStartDir:  opts.ShellStartDir,
		Cols:           uint32(initCols),
		Rows:           uint32(initRows),
		Title:          opts.Title,
		InitialCommand: opts.InitialCommand,
		Position:       positionSpec{kind: positionLast},
	})
	if err == nil {
		revealTabBestEffort(openCtx, wt.caller, opts.Focus, opened.TerminalID)
	}
	openCancel()
	if err != nil {
		wt.close()
		return err
	}

	attachDeps := attachSessionDeps{
		openTransport:    deps.openTransport,
		initialTransport: wt,
		initialInfo: &leapmuxv1.TerminalInfo{
			TerminalId: opened.TerminalID,
			Status:     leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTING,
			Cols:       uint32(initCols),
			Rows:       uint32(initRows),
		},
		initialCols:          initCols,
		initialRows:          initRows,
		fallbackCall:         deps.fallbackCall,
		clock:                deps.clock,
		prepareLocalTerminal: deps.prepareLocalTerminal,
		beforeClose: func(_ context.Context, res attachResult, _ error, call attachRPCCall) {
			if opts.Keep || opts.Ephemeral {
				return
			}
			if res.Outcome == attachOutcomeExited || res.Outcome == attachOutcomeStartupFailed {
				closeShellTabBestEffort(c, opts.WorkspaceID, opened.TerminalID, call, errOut)
			}
		},
	}

	res, runErr := runTerminalAttachSession(parentCtx, opened.TerminalID, opts.DetachByte, in, out, attachDeps)
	if runErr != nil {
		return runErr
	}
	switch res.Outcome {
	case attachOutcomeDetached, attachOutcomeCanceled:
		writeDetachHint(errOut, opened.TerminalID, opts.Ephemeral)
		return nil
	case attachOutcomeExited:
		return shellExitStatusError(res.ExitCode)
	default:
		return nil
	}
}

func shellInitialCommandOf(inv *cli.Invocation) (string, error) {
	if !inv.Changed("command") {
		return "", nil
	}
	raw := stringFlag(inv, "command")
	if raw == "-" {
		return "", cli.Usagef(`--command "-" is not supported on interactive shell sessions because stdin is attached to the terminal`).
			WithHint(`pass the command inline, or use "leapmux terminal open --command -" to read from stdin`)
	}
	return readCommandLine(inv, raw, "--command", false)
}

func shellExitStatusError(exitCode *int32) error {
	if exitCode == nil || *exitCode == 0 {
		return nil
	}
	if *exitCode < 0 {
		return &cli.ExitStatus{Code: cli.ExitFailure}
	}
	return &cli.ExitStatus{Code: int(*exitCode)}
}

// closeShellTabBestEffort closes the shell's tab via LayoutService and asks
// the Worker to retire its terminal row. Failures print a warning to errOut so
// cleanup never masks the remote shell's exit code.
func closeShellTabBestEffort(c control.Peer, workspaceID, terminalID string, call attachRPCCall, errOut io.Writer) {
	closeCtx, cancel := rpcDeadline(context.Background())
	defer cancel()
	bs, err := layoutBootstrap(closeCtx, c, []string{workspaceID})
	if err != nil {
		writeShellCloseWarning(errOut, terminalID, err)
		return
	}
	topology := freezeTabClose(bs.State, []layoutTabRef{{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabID: terminalID}})
	if len(topology.ordinary) == 0 {
		return
	}
	// A pin on the shell's own tab keeps it open on purpose, as --keep does.
	if bs.State.Tabs[terminalID].GetPinned() {
		return
	}
	if err := checkNoPinnedTabs(bs.State, topology.all()); err != nil {
		writeShellCloseWarning(errOut, terminalID, err)
		return
	}
	lc := &layoutCall{ctx: closeCtx, c: c, bs: bs}
	// The shell ended, but its close also closes the tabs that it opened. Only the use of a
	// Computer tab keeps them open: its session ends with the tab, and a Browser tab opens again.
	computers := slices.DeleteFunc(slices.Clone(topology.ordinary), func(tab layoutTabRef) bool {
		return tab.TabType != leapmuxv1.TabType_TAB_TYPE_COMPUTER
	})
	if _, err := guardBulkCloseTabsWithOptions(nil, lc, computers, bulkCloseGuardOptions{allowBusy: true}); err != nil {
		writeShellCloseWarning(errOut, terminalID, err)
		return
	}
	if err := lc.submitCloseCommand(topology.closeTabsCommand(), topology.all()); err != nil {
		writeShellCloseWarning(errOut, terminalID, err)
		return
	}
	if err := call(closeCtx, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
		Tab:     &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: terminalID},
		CloseId: uuid.NewString(),
	}, &leapmuxv1.CloseTabResponse{}); err != nil {
		writeShellCloseWarning(errOut, terminalID, err)
	}
}

func writeShellCloseWarning(errOut io.Writer, terminalID string, err error) {
	if errOut == nil || err == nil {
		return
	}
	_, _ = fmt.Fprintf(errOut, "warning: could not close terminal tab %s: %v\n", cli.ShortID(terminalID), err)
}
