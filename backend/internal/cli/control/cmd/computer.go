package cmd

import (
	"cmp"
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

// The `computer` group drives Computer Use tabs on a Worker through
// WorkerComputerService. It mirrors `leapmux browser` ergonomics and exit
// codes (4=not_found, 5=computer_refused, 6=timeout, 7=unavailable).

const (
	computerTabFlag          = "tab"
	computerDisplayFlag      = "display"
	computerExpectAppFlag    = "expect-app"
	computerExpectWindowFlag = "expect-window"
	computerGenerationFlag   = "generation"
	computerShotFlag         = "shot"
	computerCoordSpaceFlag   = "coord-space"

	computerTargetGroup = "Target"
	computerGuardGroup  = "Guard"

	computerActionTimeout = 60 * time.Second
	// computerWaitMargin is how much longer the client waits than the condition. The
	// Worker can first start the session, which takes at most 15 s
	// (defaultIPCRPCTimeout in internal/worker/computer), and only then its timeout
	// begins.
	computerWaitMargin = 20 * time.Second
)

// newComputerCommand builds `leapmux computer` (alias `cu`).
func newComputerCommand() *cobra.Command {
	group := cli.SetAliases(cli.Group("computer", "Open, observe, and control authorized desktop sessions in Computer tabs on a Worker",
		newComputerOpenLeaf(),
		newComputerListLeaf(),
		newComputerStatusLeaf(),
		newComputerCloseLeaf(),
		newComputerDisplaysLeaf(),
		newComputerBindLeaf(),
		newComputerUnbindLeaf(),
		newComputerSnapshotLeaf(),
		newComputerFindLeaf(),
		newComputerReadLeaf(),
		newComputerScreenshotLeaf(),
		newComputerOCRLeaf(),
		newComputerAppsLeaf(),
		newComputerWindowsLeaf(),
		newComputerClipboardCommand(),
		newComputerPickLeaf(),
		newComputerAuditLeaf(),
		newComputerPointerLeaf(computerClick),
		newComputerPointerLeaf(computerDoubleClick),
		newComputerPointerLeaf(computerHover),
		newComputerMoveLeaf(),
		newComputerDragLeaf(),
		newComputerScrollLeaf(),
		newComputerFillLeaf(),
		newComputerTypeLeaf(),
		newComputerPressLeaf(),
		newComputerMenuLeaf(),
		newComputerAppCommand(),
		newComputerWindowCommand(),
		newComputerHandoffLeaf(),
		newComputerRecordCommand(),
		newComputerWaitLeaf(),
		newComputerRunLeaf(),
	), "cu")
	group.Long = `Open, observe, and control authorized desktop sessions in Computer tabs on a Worker.

An interruption is a time in which the operating system itself gives no picture or takes no
input, for example while the display sleeps. The session stays open, and the same controller
keeps control. A command that reads or controls the desktop then fails with exit status 7.
Repeat it later: "leapmux computer status" shows the interruption until it ends, and
"leapmux computer wait" continues to wait.`
	// The text to type, to fill in, and to copy is on the command line.
	cli.MarkPrivateInput(group)
	return withSshPolicy(group, commandSshPolicy{ambientWorker: true})
}

func addComputerWorkerFlag(fs *pflag.FlagSet) {
	addWorkerFlag(fs)
	cli.SetFlagGroup(fs, workerFlag, computerTargetGroup)
}

func addComputerTabFlag(fs *pflag.FlagSet) {
	fs.String(computerTabFlag, "", `computer tab: an id, a unique id prefix, "id:<id>", or "title:<title>" (default: the newest computer tab that this tab opened or that is bound to it)`)
	cli.SetFlagGroup(fs, computerTabFlag, computerTargetGroup)
}

func addComputerDisplayFlag(fs *pflag.FlagSet) {
	fs.String(computerDisplayFlag, "", "display id to inspect (default: the session's active display)")
	cli.SetFlagGroup(fs, computerDisplayFlag, computerTargetGroup)
}

func addComputerActionFlags(fs *pflag.FlagSet) {
	addComputerTabFlag(fs)
	fs.String(computerExpectAppFlag, "", "refuse the action unless the focused application matches this name or id")
	fs.String(computerExpectWindowFlag, "", "refuse the action unless the focused window title contains this text")
	addComputerGenerationFlag(fs)
	for _, name := range []string{computerExpectAppFlag, computerExpectWindowFlag} {
		cli.SetFlagGroup(fs, name, computerGuardGroup)
	}
}

func addComputerGenerationFlag(fs *pflag.FlagSet) {
	fs.Uint64(computerGenerationFlag, 0, "expected nonzero session generation (default: fetch the current generation before acting)")
	cli.SetFlagGroup(fs, computerGenerationFlag, computerGuardGroup)
}

// addComputerPointFlags adds the flags that state how to read an "<x>,<y>" point.
func addComputerPointFlags(fs *pflag.FlagSet) {
	fs.String(computerShotFlag, "", "shot id of an earlier screenshot, whose pixels the coordinates count")
	fs.String(computerCoordSpaceFlag, "", `coordinate space of the coordinates: shot, logical, or normalized (default: shot with --shot, and logical without it)`)
	cli.SetEnum(fs, computerCoordSpaceFlag, "shot", "logical", "normalized")
	for _, name := range []string{computerShotFlag, computerCoordSpaceFlag} {
		cli.SetFlagGroup(fs, name, computerTargetGroup)
	}
}

func computerTabInput(inv *cli.Invocation) string {
	if inv.Command.Flags().Lookup(computerTabFlag) == nil {
		return ""
	}
	return strings.TrimSpace(stringFlag(inv, computerTabFlag))
}

func computerDisplayInput(inv *cli.Invocation) string {
	if inv.Command.Flags().Lookup(computerDisplayFlag) == nil {
		return ""
	}
	return strings.TrimSpace(stringFlag(inv, computerDisplayFlag))
}

func computerExpectFlag(inv *cli.Invocation, name string) (string, error) {
	if inv.Command.Flags().Lookup(name) == nil || !inv.Changed(name) {
		return "", nil
	}
	v := strings.TrimSpace(stringFlag(inv, name))
	if v == "" {
		return "", cli.Usagef("--%s is empty", name)
	}
	return v, nil
}

func computerGenerationFlagValue(inv *cli.Invocation) (uint64, error) {
	if inv.Command.Flags().Lookup(computerGenerationFlag) == nil || !inv.Changed(computerGenerationFlag) {
		return 0, nil
	}
	v, err := inv.Command.Flags().GetUint64(computerGenerationFlag)
	if err != nil {
		return 0, cli.Wrap(cli.CodeUsage, err, "read --"+computerGenerationFlag)
	}
	if v == 0 {
		return 0, cli.Usagef("--%s must be greater than 0", computerGenerationFlag)
	}
	return v, nil
}

// computerLeaf builds a leaf of the computer group, adding --worker and
// refusing an explicit --hub inside a LeapMux tab so agent credentials cannot
// be escalated to the user's stored credential.
func computerLeaf(l cli.Leaf) *cobra.Command {
	flags := l.Flags
	l.Flags = func(fs *pflag.FlagSet) {
		if flags != nil {
			flags(fs)
		}
		addComputerWorkerFlag(fs)
	}
	run := l.Run
	l.Run = func(inv *cli.Invocation) (any, error) {
		if err := refuseComputerHubInTab(inv); err != nil {
			return nil, err
		}
		return run(inv)
	}
	cmd := cli.NewLeaf(l)
	if cmd.Flags().Lookup("name") != nil || cmd.Flags().Lookup("from-name") != nil {
		validate := cmd.Args
		cmd.Args = func(cmd *cobra.Command, args []string) error {
			if err := validate(cmd, args); err != nil {
				return err
			}
			return validateComputerTargets(cmd, args)
		}
	}
	return cmd
}

func refuseComputerHubInTab(inv *cli.Invocation) error {
	if os.Getenv(controlenv.SocketVariable) == "" || explicitHub(inv.Command) == "" {
		return nil
	}
	return cli.Usagef("computer commands do not take --hub inside a LeapMux tab").
		WithHint("--hub sends the command with your stored credential, which acts as the user; leave it out to act through this tab")
}

func computerLimit(timeout time.Duration) func(context.Context) (context.Context, context.CancelFunc) {
	return func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, timeout)
	}
}

// computerCall holds one Computer command's session, Worker, and resolved tab ID.
type computerCall struct {
	s        *session
	workerID string
	tabID    string
	// generation is the session generation that the lookup of the default tab
	// returned. It is 0 for an explicit tab, and for a tab without a session.
	generation uint64
}

func (c *computerCall) close() { c.s.Close() }

func (c *computerCall) invoke(method string, in, out proto.Message) error {
	return computerWorkerError(callInnerRPC(c.s.ctx, c.s.c, c.workerID, method, in, out, untimedIPCLane))
}

func (c *computerCall) inspect(req *leapmuxv1.InspectComputerRequest) (*leapmuxv1.InspectComputerResponse, error) {
	req.TabId = c.tabID
	var resp leapmuxv1.InspectComputerResponse
	if err := c.invoke(leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// listComputerSessions returns the state of each Computer tab on workerID that
// tabID selects. ListComputerSessionsRequest states what nil and "" select.
func (s *session) listComputerSessions(workerID string, tabID *string) ([]*leapmuxv1.ComputerState, error) {
	var resp leapmuxv1.ListComputerSessionsResponse
	if err := computerWorkerError(callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerComputerServiceListComputerSessionsProcedure, &leapmuxv1.ListComputerSessionsRequest{TabId: tabID}, &resp)); err != nil {
		return nil, err
	}
	return resp.GetSessions(), nil
}

// sessionState returns the state of the addressed tab, or nil when the Worker
// has no such tab.
func (c *computerCall) sessionState() (*leapmuxv1.ComputerState, error) {
	sessions, err := c.s.listComputerSessions(c.workerID, &c.tabID)
	if err != nil {
		return nil, err
	}
	for _, state := range sessions {
		if state.GetTabId() == c.tabID {
			return state, nil
		}
	}
	return nil, nil
}

// currentGeneration returns the nonzero session generation of the addressed
// tab, which each action must send. It is stated when the command gives one.
func (c *computerCall) currentGeneration(stated uint64) (uint64, error) {
	if stated != 0 {
		return stated, nil
	}
	if c.generation != 0 {
		return c.generation, nil
	}
	state, err := c.sessionState()
	if err != nil {
		return 0, err
	}
	if generation := state.GetSessionGeneration(); generation != 0 {
		return generation, nil
	}
	// A new tab has no session yet. This query starts it, and changes no control.
	insp, err := c.inspect(&leapmuxv1.InspectComputerRequest{Query: &leapmuxv1.InspectComputerRequest_Displays{Displays: &emptypb.Empty{}}})
	if err != nil {
		return 0, err
	}
	if insp.GetSessionGeneration() == 0 {
		return 0, cli.Newf(cli.CodeComputerRefused, "computer tab %s has no active session generation", cli.ShortID(c.tabID))
	}
	return insp.GetSessionGeneration(), nil
}

// bindAgent binds the addressed tab to agentID, or unbinds it with "".
func (c *computerCall) bindAgent(agentID string) (any, error) {
	var state leapmuxv1.ComputerState
	if err := c.invoke(leapmuxv1connect.WorkerComputerServiceBindComputerTabProcedure, &leapmuxv1.BindComputerTabRequest{
		TabId: c.tabID, BoundAgentId: agentID,
	}, &state); err != nil {
		return nil, err
	}
	return computerStateViewOf(&state), nil
}

func (c *computerCall) act(req *leapmuxv1.ActOnComputerRequest) (*leapmuxv1.ActOnComputerResponse, error) {
	generation, err := c.currentGeneration(req.GetSessionGeneration())
	if err != nil {
		return nil, err
	}
	req.TabId, req.SessionGeneration = c.tabID, generation
	var resp leapmuxv1.ActOnComputerResponse
	if err := c.invoke(leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// handOff asks the user for help, and returns the state of the session after it. A
// generation of 0 selects the current one.
func (c *computerCall) handOff(generation uint64, reason string) (*leapmuxv1.ComputerState, error) {
	generation, err := c.currentGeneration(generation)
	if err != nil {
		return nil, err
	}
	var state leapmuxv1.ComputerState
	if err := c.invoke(leapmuxv1connect.WorkerComputerServiceHandOffComputerProcedure, &leapmuxv1.HandOffComputerRequest{
		TabId: c.tabID, SessionGeneration: generation, Reason: reason,
	}, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

// setRecording starts or stops the recording of the tab. A generation of 0 selects the
// current one.
func (c *computerCall) setRecording(generation uint64, active bool) (*leapmuxv1.ComputerState, error) {
	generation, err := c.currentGeneration(generation)
	if err != nil {
		return nil, err
	}
	var state leapmuxv1.ComputerState
	if err := c.invoke(leapmuxv1connect.WorkerComputerServiceSetComputerRecordingProcedure, &leapmuxv1.SetComputerRecordingRequest{
		TabId: c.tabID, SessionGeneration: generation, Active: active,
	}, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

func (c *computerCall) wait(req *leapmuxv1.WaitForComputerRequest) (*leapmuxv1.WaitForComputerResponse, error) {
	req.TabId = c.tabID
	var resp leapmuxv1.WaitForComputerResponse
	if err := c.invoke(leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func openComputerCall(inv *cli.Invocation, limit func(context.Context) (context.Context, context.CancelFunc)) (*computerCall, error) {
	s, err := openSessionWith(inv, limit)
	if err != nil {
		return nil, err
	}
	cc, err := s.computerCallFor(computerTabInput(inv))
	if err != nil {
		s.Close()
		return nil, err
	}
	return cc, nil
}

func (s *session) computerCallFor(tabInput string) (*computerCall, error) {
	if tabInput != "" {
		t, err := s.resolveComputerTab(tabInput, resolve.Need{WorkerID: true})
		if err != nil {
			return nil, err
		}
		return &computerCall{s: s, workerID: t.WorkerID, tabID: t.ID}, nil
	}
	if !s.hasCallingTab() {
		return nil, cli.Usagef("give the computer tab with --%s", computerTabFlag).
			WithHint(`outside a LeapMux tab no computer tab is the default; list them with "leapmux computer list"`)
	}
	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	state, err := s.defaultComputerTab(workerID)
	if err != nil {
		return nil, err
	}
	return &computerCall{s: s, workerID: workerID, tabID: state.GetTabId(), generation: state.GetSessionGeneration()}, nil
}

// defaultComputerTab returns the Computer tab that the Worker selects for the
// calling tab. Only the Worker knows which tab the calling tab opened, so the CLI
// never selects one itself: the only open tab can belong to another agent.
func (s *session) defaultComputerTab(workerID string) (*leapmuxv1.ComputerState, error) {
	sessions, err := s.listComputerSessions(workerID, new(""))
	if err != nil && cli.FromError(err).Code != cli.CodeNotFound {
		return nil, err
	}
	if len(sessions) == 0 {
		return nil, cli.Newf(cli.CodeNotFound, "this tab has no computer tab on Worker %s", cli.ShortID(workerID)).
			WithHint(`open one with "leapmux computer open"`).
			WithHint(`or give another tab with --%s; list them with "leapmux computer list"`, computerTabFlag)
	}
	if len(sessions) != 1 || sessions[0].GetTabId() == "" {
		return nil, cli.Newf(cli.CodeInternal, "the Worker did not return one default computer tab")
	}
	return sessions[0], nil
}

func (s *session) resolveComputerTab(input string, need resolve.Need) (tabTarget, error) {
	need.Want.TabType = true
	explicitWorker := s.hasExplicitWorker()
	if explicitWorker {
		need.WorkerID = true
	}
	t, err := s.resolveTab(resolve.KindTab, input, need)
	if err != nil {
		return tabTarget{}, err
	}
	if t.Type != leapmuxv1.TabType_TAB_TYPE_COMPUTER {
		message := "tab " + cli.ShortID(t.ID) + " is not a computer tab"
		if kind := resolve.TabTypeWireName(t.Type); kind != "" {
			message += "; its type is " + kind
		}
		return tabTarget{}, cli.Newf(cli.CodeNotFound, "%s", message).
			WithHint(`list your computer tabs with "leapmux computer list"`)
	}
	if explicitWorker {
		workerID, err := s.workerScope()
		if err != nil {
			return tabTarget{}, err
		}
		if workerID != t.WorkerID {
			return tabTarget{}, cli.Usagef("computer tab %s runs on Worker %s, not on Worker %s", cli.ShortID(t.ID), cli.ShortID(t.WorkerID), cli.ShortID(workerID)).
				WithHint("leave out --worker: --tab selects the Worker that hosts the tab")
		}
	}
	return t, nil
}

// refusedAsPaused reports whether the Worker refused a request because the session
// waits until a user hands control back.
func refusedAsPaused(err error) bool {
	var rpcErr *channelwire.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Reason == leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_AWAITING_HANDBACK
}

// computerInterrupted reports whether a request failed because the system gives no picture
// or takes no input for a time.
func computerInterrupted(err error) bool {
	var rpcErr *channelwire.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Reason == leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_INTERRUPTED
}

// computerWorkerError converts a refusal of the Worker's computer domain to
// cli.CodeComputerRefused, which exits with 5. A refusal is a FailedPrecondition,
// or the PermissionDenied for a tab that another agent is bound to. A missing
// scope is a PermissionDenied without that reason, and it stays as it is. An
// interruption needs no user, so it becomes cli.CodeUnavailable, which exits with 7.
func computerWorkerError(err error) error {
	var coded *codedRPCError
	if !errors.As(err, &coded) || coded.Code != stageRPCError {
		return err
	}
	var rpcErr *channelwire.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Domain != leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER {
		return err
	}
	var refusal *connect.Error
	if !errors.As(err, &refusal) {
		return err
	}
	otherAgent := refusal.Code() == connect.CodePermissionDenied && rpcErr.Reason == leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD
	if refusal.Code() != connect.CodeFailedPrecondition && !otherAgent {
		return err
	}
	message := strings.TrimSpace(refusal.Message())
	if message == "" {
		message = "the Worker refused the computer command"
	}
	if computerInterrupted(err) {
		return cli.Newf(cli.CodeUnavailable, "%s", message).WithCause(err).
			WithHint(`try again when "leapmux computer status" shows no interruption`)
	}
	refused := cli.Newf(cli.CodeComputerRefused, "%s", message).WithCause(err)
	if otherAgent {
		return refused.WithHint(`The user can have chosen another agent for this tab. Open your own with "leapmux computer open". `+
			`Take this one with "leapmux computer bind self --%s <tab>" only when the user asks for it.`, computerTabFlag)
	}
	return refused
}

func newComputerOpenLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "open",
		Short: "Open a new Computer tab on a Worker",
		Long: "Open a new Computer tab on a Worker in physical or virtual session mode. Both modes require local opt-in on the host Worker (`leapmux daemon worker computer enable`)." + `

The agent of a virtual desktop takes control with its first action, and it needs no user for
that. On a physical desktop, the local user has control first: the agent can act after a user
clicks "Resume Agent" in the tab. "controller" in the output says which of the two applies.`,
		Mutates: true,
		Examples: []cli.Example{
			{Command: "leapmux computer open"},
			{Comment: "Open a Linux isolated virtual desktop tab.", Command: "leapmux computer open --mode virtual"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("mode", "", "session mode: physical or virtual (default: virtual on Linux, physical elsewhere)")
			cli.SetEnum(fs, "mode", "physical", "virtual")
			fs.String(computerDisplayFlag, "", "initial display id")
			fs.String("bind", "", "agent tab id to bind to this Computer tab (default: the calling agent tab)")
			fs.Bool("focus", false, "reveal and focus the Computer tab in open LeapMux windows")
			fs.String("after", "", "put the new Computer tab after this tab in manual workspace order")
			addTabTileFlag(fs)
			for _, name := range []string{"focus", "after"} {
				cli.SetFlagGroup(fs, name, "Placement")
			}
		},
		FlagComplete: map[string]cobra.CompletionFunc{"after": completeTabPositionFlag},
		Run:          runComputerOpen,
	})
}

func runComputerOpen(inv *cli.Invocation) (any, error) {
	var mode leapmuxv1.ComputerSessionMode
	switch strings.ToLower(strings.TrimSpace(stringFlag(inv, "mode"))) {
	case "":
		mode = leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_UNSPECIFIED
	case "physical":
		mode = leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL
	case "virtual":
		mode = leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL
	default:
		return nil, cli.Usagef("--mode must be physical or virtual")
	}
	displayID := computerDisplayInput(inv)
	bindInput := strings.TrimSpace(stringFlag(inv, "bind"))
	focus := boolFlag(inv, "focus")

	s, err := openSessionWith(inv, computerLimit(computerActionTimeout))
	if err != nil {
		return nil, err
	}
	defer s.Close()

	var dest placement
	var callerWorkerID string
	if inv.Changed("tile") {
		dest, err = s.placement()
		if err != nil {
			return nil, err
		}
	} else {
		after := stringFlag(inv, "after")
		if after == "" && !s.hasCallingTab() {
			return nil, cli.Usagef("choose a destination with --tile or --after").
				WithHint("outside a LeapMux tab, there is no calling tab to put the computer tab after")
		}
		ref, err := s.resolveTab(resolve.KindTab, after, resolve.Need{WorkspaceID: true, Want: resolve.Wants{TileID: true, WorkerID: true}})
		if err != nil {
			return nil, err
		}
		dest = placement{WorkspaceID: ref.WorkspaceID, TileID: ref.TileID}
		dest.Position = positionSpec{kind: positionAfter, refID: ref.ID}
		if after == "" {
			callerWorkerID = ref.WorkerID
		}
	}

	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	if mode == leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_UNSPECIFIED {
		var avail leapmuxv1.ComputerAvailability
		if err := callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerComputerServiceGetComputerAvailabilityProcedure, &leapmuxv1.GetComputerAvailabilityRequest{}, &avail); err != nil {
			return nil, computerWorkerError(err)
		}
		if avail.GetOs() == "linux" {
			mode = leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL
		} else {
			mode = leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL
		}
	}
	implicit := !inv.Changed("tile") && stringFlag(inv, "after") == ""
	if implicit && callerWorkerID != workerID {
		dest.Position = positionSpec{kind: positionLast}
	}

	var boundAgentID string
	if bindInput != "" {
		agentTab, err := s.resolveTab(resolve.KindTab, bindInput, resolve.Need{Want: resolve.Wants{TabType: true}})
		if err != nil {
			return nil, err
		}
		if agentTab.Type != leapmuxv1.TabType_TAB_TYPE_AGENT {
			return nil, cli.Usagef("--bind target %s is not an agent tab", cli.ShortID(agentTab.ID))
		}
		boundAgentID = agentTab.ID
	}

	creation, err := resolveTabCreation(s.ctx, s.c, id.Generate(), dest.WorkspaceID, dest.TileID, dest.ParentTabID, dest.AttentionMode, dest.Position)
	if err != nil {
		return nil, err
	}
	creation.Placement.PreferRelativeTab = implicit && dest.Position.kind == positionAfter
	payload := &leapmuxv1.TabPayload{
		Kind: &leapmuxv1.TabPayload_Computer{Computer: &leapmuxv1.ComputerTabPayload{
			Mode:         mode,
			DisplayId:    displayID,
			BoundAgentId: boundAgentID,
		}},
	}
	var resp *leapmuxv1.RegisterTabPayloadResponse
	err = withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		var regErr error
		resp, regErr = registerTabPayload(s.ctx, w, leapmuxv1.TabType_TAB_TYPE_COMPUTER, creation, payload, focus)
		return regErr
	})
	if err != nil {
		return nil, computerWorkerError(err)
	}
	result := computerOpenResult{
		TabID:        creation.GetTabId(),
		Mode:         enumToken(mode),
		DisplayID:    displayID,
		BoundAgentID: boundAgentID,
		WorkspaceID:  dest.WorkspaceID,
		TileID:       resp.GetPublication().GetTileId(),
		Position:     resp.GetPublication().GetPosition(),
	}
	// The Worker decides who controls a new tab. The tab is open already, so a failed read
	// leaves only this field out.
	if states, err := s.listComputerSessions(workerID, &result.TabID); err == nil {
		for _, state := range states {
			if state.GetTabId() == result.TabID {
				result.Controller = enumToken(state.GetController())
			}
		}
	}
	return result, nil
}

func newComputerListLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List active Computer sessions on a Worker",
		Examples: []cli.Example{
			{Command: "leapmux computer list"},
		},
		Run: func(inv *cli.Invocation) (any, error) {
			s, err := openSession(inv)
			if err != nil {
				return nil, err
			}
			defer s.Close()
			workerID, err := s.workerScope()
			if err != nil {
				return nil, err
			}
			sessions, err := s.listComputerSessions(workerID, nil)
			if err != nil {
				return nil, err
			}
			return computerSessionListOf(sessions), nil
		},
	})
}

func newComputerStatusLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "status",
		Short: "Show the status and availability of a Computer session or Worker",
		Long: `Show the status and availability of a Computer session or Worker.

"controller" says who has control:

- "agent": the agent of the tab.
- "viewer": a user, in a view of the tab.
- "local": the person at the machine. Only a physical desktop has this value. An agent can act
  after a user gives it control.
- "nobody": nobody. Only a virtual desktop has this value. The agent of the tab takes control
  with its next action, unless it asked a user for help with "handoff".`,
		Examples: []cli.Example{
			{Command: "leapmux computer status"},
			{Command: "leapmux computer status --tab 4cbb3f34"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addComputerTabFlag(fs)
			fs.Bool("availability", false, "show Worker Computer Use availability without addressing a session tab")
		},
		Run: func(inv *cli.Invocation) (any, error) {
			s, err := openSession(inv)
			if err != nil {
				return nil, err
			}
			defer s.Close()
			if boolFlag(inv, "availability") {
				workerID, err := s.workerScope()
				if err != nil {
					return nil, err
				}
				var avail leapmuxv1.ComputerAvailability
				if err := computerWorkerError(callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerComputerServiceGetComputerAvailabilityProcedure, &leapmuxv1.GetComputerAvailabilityRequest{}, &avail)); err != nil {
					return nil, err
				}
				return computerAvailabilityViewOf(&avail), nil
			}
			cc, err := s.computerCallFor(computerTabInput(inv))
			if err != nil {
				return nil, err
			}
			state, err := cc.sessionState()
			if err != nil {
				return nil, err
			}
			if state != nil {
				return computerStateViewOf(state), nil
			}
			return nil, cli.Newf(cli.CodeNotFound, "computer tab %s was not found on its Worker", cli.ShortID(cc.tabID))
		},
	})
}

func newComputerCloseLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:     "close",
		Aliases: []string{"rm"},
		Short:   "Close a Computer tab and stop its session",
		Long: `Close a Computer tab and stop its session.

An agent can close a tab that it controls. Without --force, the command refuses while
the tab records, because the close deletes the recording. It also refuses while another
agent or the user has control, and during Private Entry. An agent cannot use --force to
end what the user does.`,
		Mutates:     true,
		Destructive: true,
		Examples: []cli.Example{
			{Command: "leapmux computer close"},
			{Command: "leapmux computer close --tab 4cbb3f34 --force"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addComputerTabFlag(fs)
			fs.Bool("force", false, "close the tab also while it records, or while another agent or the user uses it")
		},
		Run: func(inv *cli.Invocation) (any, error) {
			force := boolFlag(inv, "force")
			s, err := openSession(inv)
			if err != nil {
				return nil, err
			}
			defer s.Close()
			tabInput := computerTabInput(inv)
			if tabInput == "" {
				cc, err := s.computerCallFor("")
				if err != nil {
					return nil, err
				}
				tabInput = "id:" + cc.tabID
			}
			got, err := s.resolveComputerTab(tabInput, resolve.Need{WorkspaceID: true, TileID: true, WorkerID: true})
			if err != nil {
				return nil, err
			}
			result, err := closeTabs(inv, s, []tabTarget{got}, tabCloseOptions{forceComputer: force})
			return result, computerWorkerError(err)
		},
	})
}

func newComputerDisplaysLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "displays",
		Short: "List the displays available to a Computer session",
		Examples: []cli.Example{
			{Command: "leapmux computer displays"},
		},
		Flags: addComputerTabFlag,
		Run: func(inv *cli.Invocation) (any, error) {
			tabID, resp, err := runComputerInspect(inv, defaultInnerRPCTimeout, &leapmuxv1.InspectComputerRequest{
				Query: &leapmuxv1.InspectComputerRequest_Displays{Displays: &emptypb.Empty{}},
			})
			if err != nil {
				return nil, err
			}
			if resp.GetDisplays() == nil {
				return nil, missingComputerResult("the displays")
			}
			return computerDisplayListResult{
				TabID:             tabID,
				SessionGeneration: resp.GetSessionGeneration(),
				Displays:          computerViews(resp.GetDisplays().GetDisplays(), computerDisplayViewOf),
			}, nil
		},
	})
}

func newComputerBindLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "bind <agent>",
		Short: "Bind a Computer tab to an agent tab",
		Long: `Bind a Computer tab to an agent tab.

The present agent loses control at once. The session and a recording continue. On a physical
desktop, the new agent can act after a user clicks "Resume Agent" in the tab. On a virtual
desktop, it takes control with its first action. A paused session stays paused.

While a user has control, is in Private Entry, or records, no agent can run this command. When
the user runs it then, the user keeps control.`,
		Mutates:  true,
		Complete: completeTargets,
		Args: map[string]string{
			"agent": "Agent tab target (id, prefix, or self).",
		},
		Examples: []cli.Example{
			{Command: "leapmux computer bind self --tab 4cbb3f34"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addComputerTabFlag(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			agentArg := strings.TrimSpace(inv.Arg("agent"))
			cc, err := openComputerCall(inv, computerLimit(defaultInnerRPCTimeout))
			if err != nil {
				return nil, err
			}
			defer cc.close()

			agentTab, err := cc.s.resolveTab(resolve.KindTab, agentArg, resolve.Need{Want: resolve.Wants{TabType: true}})
			if err != nil {
				return nil, err
			}
			if agentTab.Type != leapmuxv1.TabType_TAB_TYPE_AGENT {
				return nil, cli.Usagef("target %s is not an agent tab", cli.ShortID(agentTab.ID))
			}
			return cc.bindAgent(agentTab.ID)
		},
	})
}

func newComputerUnbindLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "unbind",
		Short: "Remove the agent of a Computer tab",
		Long: `Remove the agent of a Computer tab. The agent loses control at once, and the session
continues. No agent can act in the tab until somebody binds one to it.`,
		Mutates: true,
		Examples: []cli.Example{
			{Command: "leapmux computer unbind --tab 4cbb3f34"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addComputerTabFlag(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			cc, err := openComputerCall(inv, computerLimit(defaultInnerRPCTimeout))
			if err != nil {
				return nil, err
			}
			defer cc.close()
			return cc.bindAgent("")
		},
	})
}

func computerDefaultTabLabel(tabID string) string {
	return cmp.Or(cli.ShortID(tabID), "-")
}
