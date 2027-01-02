package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/coder/quartz"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/launchspec"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// The creation commands -- `agent open`, `terminal open` and `file open` --
// share one placement: the scope flags --workspace, --tile and --worker, and
// the position flags --first, --last, --before and --after.
//
// Each ordinary tab type uses Worker-owned creation and Hub publication. FILE
// payloads travel through RegisterTabPayload over the encrypted channel, so
// the hub never sees a file path -- only the opaque tab id and the
// presentation registers.

// addPlacementFlags registers the placement of a new tab.
func addPlacementFlags(fs *pflag.FlagSet) {
	fs.String("workspace", "", `workspace of the new tab (default: the workspace of this tab); the tab lands on its first tile unless --tile says otherwise`)
	addTabTileFlag(fs)
	addWorkerFlag(fs)
	addPositionFlags(fs, "put the new tab")
	fs.Bool("child", false, "open under the tab that ran the command")
	fs.String("parent", "", "open under this tab")
	fs.Bool("top-level", false, "open without a parent tab")
	fs.String("attention", "", "notification policy for the new tab (default: delegated with --child or --parent, normal otherwise)")
	cli.SetEnum(fs, "attention", tabAttentionModeTokens()...)
	addFocusFlags(fs)
	for _, name := range []string{"workspace", workerFlag, "first", "last", "before", "after", "child", "parent", "top-level", "attention", "focus", "no-focus"} {
		cli.SetFlagGroup(fs, name, "Placement")
	}
}

// addFocusFlags registers --focus and --no-focus. shouldFocusNewTab holds the
// default that the help states.
func addFocusFlags(fs *pflag.FlagSet) {
	fs.Bool("focus", false, "show the new tab in the open LeapMux windows (default: on in an interactive terminal, off in an agent tab, in CI, and in a script; $LEAPMUX_FOCUS_NEW overrides this)")
	fs.Bool("no-focus", false, "keep the new tab in the background")
}

func addTabTileFlag(fs *pflag.FlagSet) {
	fs.String("tile", "", "tile of the new tab (default: the tile of this tab)")
	cli.SetFlagGroup(fs, "tile", "Placement")
}

func validateFocusFlags(inv *cli.Invocation) error {
	if boolFlag(inv, "focus") && boolFlag(inv, "no-focus") {
		return cli.Usagef("--focus and --no-focus exclude each other")
	}
	return nil
}

// validatePositionFlags checks mutual exclusion among --first, --last,
// --before, and --after before any network session is opened.
func validatePositionFlags(inv *cli.Invocation) error {
	if inv.Command.Flag("top-level") != nil {
		if err := validateParentFlags(inv); err != nil {
			return err
		}
	}
	_, err := parsePositionSpec(
		boolFlag(inv, "first"),
		boolFlag(inv, "last"),
		stringFlag(inv, "before"),
		stringFlag(inv, "after"),
	)
	if err != nil {
		return cli.Usagef("%s", err.Error())
	}
	return nil
}

// shouldFocusNewTab decides whether a newly opened tab should be revealed in
// open LeapMux windows: explicit --focus / --no-focus wins, then
// $LEAPMUX_FOCUS_NEW, then automatic TTY + non-agent environment detection.
func shouldFocusNewTab(inv *cli.Invocation) bool {
	if inv.Changed("focus") && boolFlag(inv, "focus") {
		return true
	}
	if inv.Changed("no-focus") && boolFlag(inv, "no-focus") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("LEAPMUX_FOCUS_NEW"))) {
	case "1", "true", "yes":
		return true
	case "0", "false", "no":
		return false
	}
	if !isTerminalIO(inv.Stdin) || !isTerminalIO(inv.Command.OutOrStdout()) {
		return false
	}
	return !isAgentEnvironment()
}

// isAgentEnvironment reports whether the CLI runs inside an agent tab, CI,
// LEAPMUX_CONTROL_NO_PROMPT, or another known coding-agent process where
// stealing window focus is disruptive.
func isAgentEnvironment() bool {
	return cli.NonInteractiveReason() != ""
}

// isAgentTab reports whether the command runs in the tab of an agent.
func isAgentTab() bool {
	kind, _ := resolve.ParseTabType(os.Getenv(controlenv.TabTypeVariable))
	return kind == leapmuxv1.TabType_TAB_TYPE_AGENT
}

// workerPathForms states the forms of a directory on the Worker. The Worker
// expands a leading "~/" to its own home directory. An unquoted "~/" never
// reaches it, because the local shell expands it to the local home directory.
const workerPathForms = `an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it`

// addWorkingDirFlag registers --dir, the working directory of a new tab.
func addWorkingDirFlag(fs *pflag.FlagSet, usage string) {
	addAbsoluteDirFlag(fs, usage+": "+workerPathForms)
}

// addAbsoluteDirFlag registers --dir for a command whose Worker procedure
// takes an absolute path only.
func addAbsoluteDirFlag(fs *pflag.FlagSet, usage string) {
	fs.String("dir", "", usage)
	cli.SetEnvDefault(fs, "dir", controlenv.WorkingDirVariable)
}

// explicitOrTabWorkingDir returns explicit --dir verbatim (preserving literal
// leading and trailing whitespace), or $LEAPMUX_CONTROL_WORKING_DIR when
// targeting the calling tab's own local Worker so a local tab's working
// directory never leaks onto another or SSH Worker.
func (s *session) explicitOrTabWorkingDir(workerID string) string {
	if s.inv != nil && s.inv.Changed("dir") {
		return stringFlag(s.inv, "dir")
	}
	return s.tabWorkingDir(workerID)
}

// placement is where a creation command puts the new tab.
type placement struct {
	WorkspaceID string
	// TileID is empty when the tab lands on the first tile of the
	// workspace.
	TileID        string
	WorkerID      string
	Position      positionSpec
	ParentTabID   string
	AttentionMode leapmuxv1.TabAttentionMode
}

// placementDefaults supplies fallback placement fields when explicit flags and
// ambient context leave them empty (for example, `tab open-image` falling back
// to the source agent's placement without running Worker discovery).
type placementDefaults struct {
	WorkspaceID      string
	TileID           string
	WorkerID         string
	ExplicitWorkerID bool
}

// placement resolves the placement flags of a creation command.
//
// Without --workspace and --tile, the new tab lands beside the tab that
// runs the command: the resolver derives that tab's workspace and tile from
// the calling tab. When --before or --after is set without --workspace or
// --tile, the new tab follows the reference tab's workspace and tile instead.
// With --workspace or --tile, the ambient anchor is not used for the tile, so
// `--workspace W` puts the tab on W's first tile instead of on a tile of
// another workspace. The Worker is --worker, else the Worker of the tab that
// runs the command.
func (s *session) placement() (placement, error) {
	return s.placementWithDefaults(placementDefaults{})
}

// explicitPlacement holds the placement flags explicitly specified by the
// caller, plus the reference tab's workspace and tile when --before or --after
// was passed without explicit --workspace or --tile.
type explicitPlacement struct {
	Position     positionSpec
	Inputs       resolve.Inputs
	HasRefTarget bool
}

// resolveExplicitPlacement parses the position spec, explicit --tile,
// --workspace, and --worker flags, and (when neither --workspace nor --tile is
// set) resolves the reference tab's workspace and tile for --before / --after.
func (s *session) resolveExplicitPlacement() (explicitPlacement, error) {
	spec, err := s.positionSpec()
	if err != nil {
		return explicitPlacement{}, err
	}
	out := explicitPlacement{Position: spec}
	if s.inv.Changed("tile") {
		t, err := s.resolveOne(resolve.KindTile, stringFlag(s.inv, "tile"))
		if err != nil {
			return explicitPlacement{}, err
		}
		out.Inputs.TileID, out.Inputs.ExplicitTileID = t.ID, true
	}
	if s.inv.Changed("workspace") {
		w, err := s.resolveOne(resolve.KindWorkspace, stringFlag(s.inv, "workspace"))
		if err != nil {
			return explicitPlacement{}, err
		}
		out.Inputs.WorkspaceID, out.Inputs.ExplicitWorkspaceID = w.ID, true
	}
	if s.hasActiveWorkerFilter() {
		k, err := s.workerScope()
		if err != nil {
			return explicitPlacement{}, err
		}
		out.Inputs.WorkerID, out.Inputs.ExplicitWorkerID = k, true
	}
	if spec.kind == positionBefore || spec.kind == positionAfter {
		refGot, err := resolve.Resolve(s.ctx, s.deps(), resolve.Need{
			TabID:       true,
			WorkspaceID: true,
			TileID:      true,
		}, resolve.Inputs{
			TabID:         spec.refID,
			ExplicitTabID: true,
		})
		if err != nil {
			return explicitPlacement{}, err
		}
		out.Position.refID = refGot.TabID
		if !out.Inputs.ExplicitTileID && !out.Inputs.ExplicitWorkspaceID {
			// Relative placement without explicit --tile or --workspace follows
			// the reference tab's workspace and tile instead of pinning to the
			// caller's own ambient tab or source agent.
			out.Inputs.WorkspaceID = refGot.WorkspaceID
			out.Inputs.TileID = refGot.TileID
			out.HasRefTarget = true
		}
	}
	return out, nil
}

func (s *session) placementWithDefaults(defaults placementDefaults) (placement, error) {
	exp, err := s.resolveExplicitPlacement()
	if err != nil {
		return placement{}, err
	}
	parent, err := s.launchParent()
	if err != nil {
		return placement{}, err
	}
	in := exp.Inputs
	if !in.ExplicitWorkerID && defaults.ExplicitWorkerID && defaults.WorkerID != "" {
		in.WorkerID, in.ExplicitWorkerID = defaults.WorkerID, true
	}
	if !in.ExplicitWorkerID {
		ambientAllowed := s.inv != nil && commandUsesAmbientWorker(s.inv.Command)
		if ambientAllowed {
			if k, err := s.resolveWorkerTarget(workerTargetExplicitOrTab); err != nil {
				return placement{}, err
			} else if k != "" {
				in.WorkerID = k
			}
		}
		if in.WorkerID == "" && defaults.WorkerID != "" {
			in.WorkerID = defaults.WorkerID
		}
		if in.WorkerID == "" && !ambientAllowed {
			if envWorker := strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable)); envWorker != "" {
				in.WorkerID = envWorker
			}
		}
		if in.WorkerID == "" && ambientAllowed {
			// Best-effort zero-config default outside a LeapMux tab: context
			// ssh/worker or sole online worker. Leaves WorkerID empty if ambiguous
			// so `file open` can still infer the worker from the workspace,
			// while `agent open` / `terminal open` report the full error via
			// requireWorker.
			if k, err := s.workerScope(); err == nil {
				in.WorkerID = k
			}
		}
	}
	if in.TileID == "" && in.WorkspaceID == "" {
		if selfID := s.selfTabID(); selfID != "" {
			in.TabID = selfID
		} else if defaults.WorkspaceID != "" || defaults.TileID != "" {
			in.WorkspaceID = defaults.WorkspaceID
			in.TileID = defaults.TileID
		} else if parent != nil {
			in.WorkspaceID, in.TileID = parent.WorkspaceID, parent.TileID
		} else {
			defWS, err := s.defaultWorkspaceID()
			if err != nil {
				return placement{}, err
			}
			if defWS != "" {
				in.WorkspaceID = defWS
			}
		}
	}
	got, err := resolve.Resolve(s.ctx, s.deps(), resolve.Need{WorkspaceID: true, Want: resolve.Wants{TileID: true, WorkerID: true}}, in)
	if err != nil && in.TabID != "" && (defaults.WorkspaceID != "" || defaults.TileID != "") {
		// Ambient tab could not supply a workspace (for example, a quake
		// terminal); fall back to the caller-supplied defaults.
		in.TabID = ""
		in.WorkspaceID = defaults.WorkspaceID
		in.TileID = defaults.TileID
		got, err = resolve.Resolve(s.ctx, s.deps(), resolve.Need{WorkspaceID: true, Want: resolve.Wants{TileID: true, WorkerID: true}}, in)
	}
	if err != nil && parent != nil && in.TabID != "" {
		in.TabID = ""
		in.WorkspaceID, in.TileID = parent.WorkspaceID, parent.TileID
		got, err = resolve.Resolve(s.ctx, s.deps(), resolve.Need{WorkspaceID: true, Want: resolve.Wants{TileID: true, WorkerID: true}}, in)
	}
	if err != nil {
		return placement{}, err
	}
	return s.chooseParentPlacement(placement{WorkspaceID: got.WorkspaceID, TileID: got.TileID, WorkerID: got.WorkerID, Position: exp.Position}, exp, parent)
}

// requireWorker refuses a placement without a Worker, for a tab that runs
// on one.
func (s *session) requireWorker(p placement) error {
	if p.WorkerID != "" {
		return nil
	}
	if _, err := s.workerScope(); err != nil {
		return err
	}
	return cli.Usagef("no Worker selected").
		WithHint("pass --worker <worker>, or run the command inside a LeapMux tab")
}

// addGitSetupFlags registers how a new agent or terminal prepares its
// working directory. At most one of the four modes applies.
func addGitSetupFlags(fs *pflag.FlagSet) {
	fs.String("worktree", "", "create a git worktree on this new branch and start in it")
	fs.String("use-worktree", "", "start in an existing git worktree by path, path:<path>, or branch:<branch>")
	fs.String("checkout", "", "check out this existing branch first")
	fs.String("new-branch", "", "create this branch and check it out first")
	fs.String("base", "", "the branch that --worktree or --new-branch starts from (default: the current branch)")
	for _, name := range []string{"worktree", "use-worktree", "checkout", "new-branch", "base"} {
		cli.SetFlagGroup(fs, name, "Git & Directory")
	}
}

// gitSetup reads the git flags of the invocation. It returns nil when none
// is set.
func gitSetup(inv *cli.Invocation) (*leapmuxv1.GitSetup, error) {
	git := gitFlags(inv)
	setup, err := git.Setup(launchFlagName)
	return setup, specError(err)
}

// openedTab is the result of a creation command.
type openedTab struct {
	ID            string         `json:"id"`
	Type          string         `json:"type"`
	Title         string         `json:"title,omitempty"`
	WorkspaceID   string         `json:"workspace_id"`
	WorkerID      string         `json:"worker_id"`
	TileID        string         `json:"tile_id"`
	Position      string         `json:"position"`
	Pinned        bool           `json:"pinned,omitempty"`
	Path          string         `json:"path,omitempty"`
	RequestID     string         `json:"request_id,omitempty"`
	ParentTabID   string         `json:"parent_tab_id"`
	AttentionMode string         `json:"attention_mode"`
	Role          *openedTabRole `json:"role,omitempty"`
	Warnings      []string       `json:"warnings,omitempty"`
}

// RenderText prints a concise one-line creation summary with short IDs.
func (o openedTab) RenderText(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "opened %s %s", o.Type, cli.ShortID(o.ID))
	if o.Title != "" {
		fmt.Fprintf(&b, " %q", termsanitize.SingleLine(o.Title))
	}
	if o.Path != "" {
		fmt.Fprintf(&b, " (%s)", termsanitize.SingleLine(o.Path))
	}
	if o.WorkspaceID != "" {
		fmt.Fprintf(&b, " in workspace %s", cli.ShortID(o.WorkspaceID))
	}
	if o.TileID != "" {
		fmt.Fprintf(&b, " tile %s", cli.ShortID(o.TileID))
	}
	_, err := fmt.Fprintln(w, b.String())
	return err
}

// readAgentOpenMessage reads an optional positional [prompt] (supporting "-"),
// --message/-m (supporting "-"), or --file, plus repeatable --attach files,
// before any network connection is opened.
func readInlineOrStdin(stdin io.Reader, raw, label string) (string, error) {
	if raw == "-" {
		data, err := readStdinGuarded(stdin)
		if err != nil {
			return "", err
		}
		raw = string(data)
	}
	if strings.TrimSpace(raw) == "" {
		return "", cli.Usagef("%s is empty", label)
	}
	return raw, nil
}

func readAgentOpenMessage(inv *cli.Invocation) (*userMessage, error) {
	hasPrompt := len(inv.Args) > 0 && inv.HasArg("prompt")
	hasMsg := inv.Changed("message")
	hasFile := inv.Changed("file")
	attachPaths := inv.StringArray("attach")
	if hasPrompt && (hasMsg || hasFile) {
		return nil, cli.Usagef("give [prompt], --message, or --file, not more than one")
	}
	if hasMsg && hasFile {
		return nil, cli.Usagef("give --message or --file, not both")
	}
	if len(attachPaths) > contracts.MaxAgentInputAttachmentsPerItem {
		return nil, cli.Usagef("a message holds at most %d attachments; --attach gives %d", contracts.MaxAgentInputAttachmentsPerItem, len(attachPaths))
	}
	if !hasPrompt && !hasMsg && !hasFile && len(attachPaths) == 0 {
		return nil, nil
	}
	var text string
	switch {
	case hasFile:
		data, err := readFileOrStdin(inv.Stdin, stringFlag(inv, "file"), "--file")
		if err != nil {
			return nil, err
		}
		text = string(data)
		if strings.TrimSpace(text) == "" {
			return nil, cli.Usagef("--file is empty")
		}
	case hasMsg:
		var err error
		text, err = readInlineOrStdin(inv.Stdin, stringFlag(inv, "message"), "--message")
		if err != nil {
			return nil, err
		}
	case hasPrompt:
		var err error
		text, err = readInlineOrStdin(inv.Stdin, inv.Arg("prompt"), "prompt")
		if err != nil {
			return nil, err
		}
	}
	if len(text) > contracts.MaxAgentInputItemBytes {
		return nil, cli.Usagef("the message holds %d bytes; one message holds at most %d bytes", len(text), contracts.MaxAgentInputItemBytes)
	}
	attachments, err := readAttachments(attachPaths, int64(contracts.MaxAgentInputItemBytes-len(text)))
	if err != nil {
		return nil, err
	}
	return &userMessage{text: text, attachments: attachments}, nil
}

// agentLaunchFlags holds the validated CLI flags for `agent open` and
// `agent fork`.
type agentLaunchFlags struct {
	// spec is what the flags state about the new agent.
	spec launchspec.Spec
	// launch is spec as a launch, without the ID of the role that --role states. Only the Worker knows the roles.
	launch            *leapmuxv1.AgentLaunch
	roleAgent         int
	wait              bool
	all               bool
	timeout           time.Duration
	title             string
	msg               *userMessage
	schemaSpec        *outputSchemaSpec
	requestID         string
	explicitRequestID bool
	atomicInitialMsg  *string
	postOpenMsg       bool
	focus             bool
}

func validateWaitDependentFlags(inv *cli.Invocation, wait bool) error {
	if wait {
		return nil
	}
	for _, name := range []string{"all", "timeout", outputSchemaFlag, schemaRetriesFlag} {
		if inv.Changed(name) {
			return cli.Usagef("--%s needs --wait", name)
		}
	}
	return nil
}

// parseAgentLaunchFlags validates launch flags before opening a connection.
func parseAgentLaunchFlags(inv *cli.Invocation) (*agentLaunchFlags, error) {
	spec, err := launchSpecFlags(inv)
	if err != nil {
		return nil, err
	}
	launch, err := spec.BuildWithoutRole(launchFlagName)
	if err != nil {
		return nil, specError(err)
	}
	if spec.Scratch.V && inv.Changed("resume") {
		return nil, cli.Usagef("--scratch cannot be combined with --resume")
	}
	var roleAgent int
	if inv.Command.Flag(roleAgentFlag) != nil && inv.Changed(roleAgentFlag) {
		n, nerr := inv.Command.Flags().GetInt(roleAgentFlag)
		if nerr != nil {
			return nil, cli.Wrap(cli.CodeUsage, nerr, "read --"+roleAgentFlag)
		}
		if n < 1 {
			return nil, cli.Usagef("--%s must be at least 1", roleAgentFlag)
		}
		if !spec.Role.Set || strings.TrimSpace(spec.Role.V) == noRole {
			return nil, cli.Usagef("--%s needs --%s", roleAgentFlag, roleFlag)
		}
		if inv.Changed("provider") {
			return nil, cli.Usagef("--%s and --provider exclude each other", roleAgentFlag)
		}
		roleAgent = n
	}
	if err := validateFocusFlags(inv); err != nil {
		return nil, err
	}
	if err := validatePositionFlags(inv); err != nil {
		return nil, err
	}
	wait := boolFlag(inv, "wait")
	if err := validateWaitDependentFlags(inv, wait); err != nil {
		return nil, err
	}
	timeout, err := waitTimeoutFlag(inv)
	if err != nil {
		return nil, err
	}
	title := stringFlag(inv, "title")
	msg, err := readAgentOpenMessage(inv)
	if err != nil {
		return nil, err
	}
	all := boolFlag(inv, "all")
	if wait && all && msg == nil {
		return nil, cli.Usagef("--all needs [prompt], --message, --file, or --attach with --wait")
	}
	promptUsedStdin := (inv.HasArg("prompt") && inv.Arg("prompt") == "-") ||
		(inv.Changed("message") && stringFlag(inv, "message") == "-") ||
		(inv.Changed("file") && stringFlag(inv, "file") == "-")
	schemaSpec, err := readOutputSchemaSpec(inv, wait, msg != nil, promptUsedStdin)
	if err != nil {
		return nil, err
	}
	requestID, explicitRequestID, err := ensureRequestID(inv)
	if err != nil {
		return nil, err
	}
	// Pass initial_message atomically in OpenAgent when there are no attachments
	// and --wait is not requested. When --attach or --wait is used, send via
	// EnqueueAgentInput so attachments and exact reply tracking work uniformly.
	var atomicInitialMsg *string
	postOpenMsg := false
	if msg != nil {
		if len(msg.attachments) == 0 && !wait {
			text := msg.text
			atomicInitialMsg = &text
		} else {
			postOpenMsg = true
		}
	}
	return &agentLaunchFlags{
		spec:              spec,
		launch:            launch,
		roleAgent:         roleAgent,
		wait:              wait,
		all:               all,
		timeout:           timeout,
		title:             title,
		msg:               msg,
		schemaSpec:        schemaSpec,
		requestID:         requestID,
		explicitRequestID: explicitRequestID,
		atomicInitialMsg:  atomicInitialMsg,
		postOpenMsg:       postOpenMsg,
		focus:             shouldFocusNewTab(inv),
	}, nil
}

// prepareSpawnSession opens the session pair, resolves placement and Worker,
// and resolves the working directory (including --use-worktree lookup) for
// `agent open` and `terminal open`.
func prepareSpawnSession(inv *cli.Invocation, wait bool, setup *leapmuxv1.GitSetup) (stream, callSession *session, closeAll func(), p placement, dir string, err error) {
	return prepareSpawnSessionWithRole(inv, wait, setup, "")
}

func prepareSpawnSessionWithRole(inv *cli.Invocation, wait bool, setup *leapmuxv1.GitSetup, roleHandle string) (stream, callSession *session, closeAll func(), p placement, dir string, err error) {
	stream, callSession, closeAll, err = openWaitableSession(inv, wait)
	if err != nil {
		return nil, nil, nil, placement{}, "", err
	}
	var defaults placementDefaults
	if roleHandle != "" && roleHandle != noRole && !callSession.hasActiveWorkerFilter() {
		if roleName, onlyWorker := callSession.roleOnlyWorker(roleHandle); onlyWorker != "" {
			target, werr := callSession.resolveOne(resolve.KindWorker, "name:"+onlyWorker)
			if werr != nil {
				closeAll()
				base := cli.FromError(werr)
				return nil, nil, nil, placement{}, "", cli.Wrap(base.Code, werr, fmt.Sprintf("role %q allows only Worker %q", roleName, onlyWorker))
			}
			defaults.WorkerID = target.ID
			defaults.ExplicitWorkerID = true
			callSession.targetIntent = workerTargetIntent{source: targetSourceExplicitWorkerFlag, value: "name:" + onlyWorker}
			callSession.targetIntentSet = true
			callSession.sshWorkerID = ""
		}
	}
	p, err = callSession.placementWithDefaults(defaults)
	if err != nil {
		closeAll()
		return nil, nil, nil, placement{}, "", err
	}
	if err = callSession.requireWorker(p); err != nil {
		closeAll()
		return nil, nil, nil, placement{}, "", err
	}
	if inv.Changed("scratch") && boolFlag(inv, "scratch") {
		return
	}
	if inv.Changed("dir") {
		dir = stringFlag(inv, "dir")
	} else {
		dir = callSession.defaultWorkerDir(p.WorkerID)
		if dir == "" && callSession.ephemeral {
			var infoResp leapmuxv1.GetWorkerSystemInfoResponse
			if infoErr := callInnerRPC(callSession.ctx, callSession.c, p.WorkerID, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, &infoResp); infoErr == nil {
				dir = strings.TrimSpace(infoResp.GetHomeDir())
			}
		}
	}
	if selector := setup.GetUseWorktree(); selector != nil {
		dir, err = callSession.worktreeRepoDir(p.WorkerID, selector)
		if err != nil {
			closeAll()
			return nil, nil, nil, placement{}, "", err
		}
	}
	return stream, callSession, closeAll, p, dir, nil
}

// revealTabBestEffort asks the Worker to focus tabID in open frontends when
// focus is true. Reveal is a transient UI hint, so errors are ignored.
func revealTabBestEffort(ctx context.Context, w workerCall, focus bool, tabID string) {
	if !focus || tabID == "" {
		return
	}
	_ = w.Call(ctx, leapmuxv1connect.WorkerPrivateServiceRevealTabProcedure, &leapmuxv1.RevealTabRequest{TabId: tabID}, nil)
}

type agentLaunchMeta struct {
	verb    string
	receipt agentLaunchReceipt
	role    *openedTabRole
}

// finishAgentLaunch completes `agent open` or `agent fork` after the agent tab
// has been created: running sendAndWait for a waited message, waiting for the
// agent to settle when --wait has no message, or returning the openedTab.
func finishAgentLaunch(
	inv *cli.Invocation,
	s *session,
	p placement,
	result *openAgentResult,
	flags *agentLaunchFlags,
	meta agentLaunchMeta,
) (any, error) {
	tab := openedTab{
		ID:            result.Agent.GetId(),
		Type:          resolve.TabTypeWireName(leapmuxv1.TabType_TAB_TYPE_AGENT),
		Title:         result.Agent.GetTitle(),
		ParentTabID:   p.ParentTabID,
		AttentionMode: formatTabAttentionMode(publishedAttentionMode(result.AttentionMode, p.AttentionMode)),
		WorkspaceID:   p.WorkspaceID,
		WorkerID:      p.WorkerID,
		TileID:        result.TileID,
		Position:      result.Position,
		RequestID:     flags.requestID,
		Role:          meta.role,
		Warnings:      result.Warnings,
	}
	for _, warning := range tab.Warnings {
		_ = inv.Printer.Notice("warning: %s", termsanitize.SingleLine(warning))
	}
	agentTarget := tabTarget{
		ID:          tab.ID,
		Type:        leapmuxv1.TabType_TAB_TYPE_AGENT,
		WorkerID:    p.WorkerID,
		WorkspaceID: p.WorkspaceID,
		TileID:      result.TileID,
	}
	if flags.postOpenMsg && flags.wait {
		inputID := requestScopedID(flags.requestID, requestScopeAgentSend, agentTarget.ID)
		replyRes, outcome, msgStage, wErr := sendAndWait(s, sendAndWaitRequest{
			target:            agentTarget,
			message:           *flags.msg,
			requestID:         flags.requestID,
			explicitRequestID: flags.explicitRequestID,
			inputID:           inputID,
			delivery:          sendDeliveryNormal,
			all:               flags.all,
			timeout:           flags.timeout,
			schema:            flags.schemaSpec,
		})
		if wErr != nil {
			retryCommand := meta.receipt.retryCommand
			if replyRes.replacementObserved && msgStage != retryStageBeforeSend {
				retryCommand = ""
			}
			return nil, meta.receipt.finishError(wrapRetryReceipt(wErr, msgStage, retryReceipt{
				RequestID:      flags.requestID,
				Explicit:       flags.explicitRequestID,
				CreatedAgentID: agentTarget.ID,
				QueryCommand:   meta.receipt.routeCommand(buildAgentRequestStatusCmd(agentTarget.ID, flags.requestID)),
				RetryCommand:   retryCommand,
			}), true)
		}
		replyRes.RequestID = flags.requestID
		if inv != nil && inv.Printer != nil && inv.Printer.Format == cli.FormatText {
			verb := meta.verb
			if verb == "" {
				verb = "opened"
			}
			_ = inv.Printer.Notice("%s agent %s", verb, cli.ShortID(result.Agent.GetId()))
		}
		if outcome == replyWaitSettled {
			return tab.launchReply(replyRes), nil
		}
		return nil, agentLaunchReplyEnded(inv.Printer, replyRes, tab, outcome, flags.timeout, meta.receipt)
	}
	if flags.wait {
		return waitNewAgentSettled(inv, s, agentTarget, flags.timeout, tab)
	}
	return tab, nil
}

// runAgentOpen starts a new agent in a new tab with an optional first message.
func runAgentOpen(inv *cli.Invocation) (any, error) {
	flags, err := parseAgentLaunchFlags(inv)
	if err != nil {
		return nil, err
	}
	roleHandle := ""
	if flags.spec.Role.Set {
		roleHandle = strings.TrimSpace(flags.spec.Role.V)
	}
	s, callSession, closeAll, p, dir, err := prepareSpawnSessionWithRole(inv, flags.wait, flags.launch.GetGitSetup(), roleHandle)
	if err != nil {
		return nil, err
	}
	defer closeAll()

	if err := maybePreflightWorker(callSession.ctx, s.c, p.WorkerID); err != nil {
		return nil, err
	}

	result, receipt, err := launchAgent(inv, s, callSession, p, dir, flags)
	if err != nil {
		return nil, err
	}
	var roleSummary *openedTabRole
	if result.RoleView != nil {
		roleSummary = buildOpenedTabRole(callSession.ctx, s.c, p.WorkerID, result.RoleView, result)
		_ = inv.Printer.Notice("%s", formatStartedRoleNote(roleSummary, result.Agent.GetAgentProvider()))
	}
	return finishAgentLaunch(inv, s, p, result, flags, agentLaunchMeta{verb: "opened", receipt: receipt, role: roleSummary})
}

// awaitAgentDirectoryStartup reads the published agent until its provider
// accepts the directory grant or the Worker records a startup failure.
func awaitAgentDirectoryStartup(ctx context.Context, worker workerCall, agentID string) error {
	const startupPollInterval = 100 * time.Millisecond
	ticker := time.NewTicker(startupPollInterval)
	defer ticker.Stop()
	for {
		info, err := agentInfoOnChannel(ctx, worker, agentID)
		if err != nil {
			return fmt.Errorf("check startup of agent %s: %w", agentID, err)
		}
		switch info.GetStatus() {
		case leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE:
			return nil
		case leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED:
			return cli.Newf(cli.CodeConflict, "agent %s failed to start: %s", agentID, info.GetStartupError())
		case leapmuxv1.AgentStatus_AGENT_STATUS_STARTING:
			if info.GetStartupPrompt() != nil {
				return cli.Newf(cli.CodeAgentWaiting, "agent %s waits for a startup response", agentID)
			}
		default:
			return cli.Newf(cli.CodeConflict, "agent %s stopped before the provider confirmed startup", agentID)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for startup of agent %s: %w", agentID, ctx.Err())
		case <-ticker.C:
		}
	}
}

// launchAgent asks the Worker of session s to open an agent with the inputs of
// `agent open`, and queues a first message that does not wait for its reply.
// call limits the calls of the launch. It returns the agent that the Worker
// confirmed and the receipt of the launch. A failed launch returns its error
// with that receipt.
func launchAgent(inv *cli.Invocation, s, call *session, p placement, dir string, flags *agentLaunchFlags) (*openAgentResult, agentLaunchReceipt, error) {
	extras := flags.launch.GetAdditionalDirs()
	var (
		result   *openAgentResult
		roleView *leapmuxv1.MemoryRoleView
		opened   bool
	)
	stage := retryStageBeforeSend
	receipt := newAgentLaunchReceipt(s)
	err := withWorkerChannel(call.ctx, s.c, p.WorkerID, func(w workerCall) error {
		var cachedStore *leapmuxv1.GetAccountStoreResponse
		launch, rv, err := launchWithRole(&flags.spec, launchFlagName, func(handle string) (*leapmuxv1.MemoryRoleView, error) {
			view, store, err := call.roleOnWorker(func(method string, in, out proto.Message) error { return w.Call(call.ctx, method, in, out) }, roleDirForLaunch(dir, flags.launch), handle)
			cachedStore = store
			return view, err
		})
		if err != nil {
			return err
		}
		roleView = rv
		var selectedRoleAgent *leapmuxv1.RoleAgent
		if flags.roleAgent > 0 {
			agents := roleView.GetRole().GetAgents()
			if flags.roleAgent > len(agents) {
				return cli.Usagef("role %q has %d agent(s); --%s %d is out of range", roleView.GetRole().GetName(), len(agents), roleAgentFlag, flags.roleAgent)
			}
			selectedRoleAgent = proto.CloneOf(agents[flags.roleAgent-1])
		}
		rolePicksProvider := false
		if selectedRoleAgent != nil {
			rolePicksProvider = selectedRoleAgent.GetProvider() != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
		} else if roleView != nil {
			rolePicksProvider = roleHasProvider(roleView.GetRole())
		}
		launch.WorkingDir = dir
		launch.AgentProvider, err = resolveAgentLaunchProvider(call.ctx, w.Call, launchProviderRequest{
			provider:        launch.GetAgentProvider(),
			providerFlagSet: inv.Changed("provider"),
			rolePicks:       rolePicksProvider,
			resume:          stringFlag(inv, "resume") != "",
			extraDirs:       len(extras) > 0,
			agentTab:        isAgentTab(),
			cachedStore:     cachedStore,
		})
		if err != nil {
			return err
		}
		result, err = openAgentAndAddTab(call.ctx, s.c, w, openAgentArgs{
			ParentTabID:    p.ParentTabID,
			AttentionMode:  p.AttentionMode,
			WorkspaceID:    p.WorkspaceID,
			WorkerID:       p.WorkerID,
			TileID:         p.TileID,
			Title:          flags.title,
			Launch:         launch,
			RoleAgent:      selectedRoleAgent,
			InitialMessage: flags.atomicInitialMsg,
			SessionID:      stringFlag(inv, "resume"),
			Position:       p.Position,
			RequestID:      flags.requestID,
			BeforeSend: func(request *leapmuxv1.OpenAgentRequest) error {
				if err := receipt.freeze(inv, request, p, flags, ""); err != nil {
					return err
				}
				stage = retryStageDuringSend
				return nil
			},
		})
		if err != nil {
			return err
		}
		opened = true
		revealTabBestEffort(call.ctx, w, flags.focus, result.Agent.GetId())
		if len(extras) > 0 {
			if err := awaitAgentDirectoryStartup(call.ctx, w, result.Agent.GetId()); err != nil {
				stage = retryStageDuringWait
				return err
			}
		}
		if flags.postOpenMsg && !flags.wait {
			inputID := requestScopedID(flags.requestID, requestScopeAgentSend, result.Agent.GetId())
			if err := w.Call(call.ctx, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, flags.msg.request(result.Agent.GetId(), inputID), nil); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, receipt, receipt.finishLaunchError(err, stage, opened, flags)
	}
	result.RoleView = roleView
	return result, receipt, nil
}

func waitNewAgentSettled(inv *cli.Invocation, s *session, agentTarget tabTarget, timeout time.Duration, tab openedTab) (any, error) {
	spec := agentWaitSpec{
		agentIDs: []string{agentTarget.ID},
		until:    waitConditions{waitUntilSettled},
		timeout:  timeout,
	}
	waitCtx, waitCancel := context.WithCancel(s.ctx)
	events := make(chan activityEvent, 16)
	stopFeed := startActivityFeed(waitCtx, workerActivitySource(s.c, agentTarget.WorkerID), []string{agentTarget.ID}, events)
	defer stopFeed()
	defer waitCancel()
	ch := newPersistentWorkerChannel(s.c, agentTarget.WorkerID)
	defer ch.Close()
	queues := &queueWatch{
		read: func(ctx context.Context, agentID string) (*leapmuxv1.AgentInputQueueSnapshot, error) {
			response, err := channelReplyReader(ch, agentID).readQueue(ctx, "")
			return response.GetSnapshot(), err
		},
		notice: func(format string, args ...any) {
			_ = inv.Printer.Notice(format, args...)
		},
		now: time.Now,
	}
	waitRes, outcome, err := awaitAgents(waitCtx, quartz.NewReal(), events, queues.blocksWait, spec)
	if err != nil {
		return nil, err
	}
	if outcome != agentWaitHeld {
		return nil, agentWaitEnded(inv.Printer, waitRes, outcome, spec)
	}
	return tab, nil
}

// runTerminalOpen starts a new shell in a new tab, with the same channel
// ownership as `agent open`.
func runTerminalOpen(inv *cli.Invocation) (any, error) {
	if err := validateFocusFlags(inv); err != nil {
		return nil, err
	}
	if err := validatePositionFlags(inv); err != nil {
		return nil, err
	}
	wait, waitSpec, err := optionalTerminalWaitSpec(inv, terminalOpenWaitFlags)
	if err != nil {
		return nil, err
	}
	waitSpec.preOpenBaseline = true
	setup, err := gitSetup(inv)
	if err != nil {
		return nil, err
	}
	scratch := boolFlag(inv, "scratch")
	if scratch && (inv.Changed("dir") || inv.Changed("start-dir") || setup != nil) {
		return nil, cli.Usagef("--scratch cannot be combined with --dir, --start-dir or Git setup")
	}
	initialCommand, err := initialCommandOf(inv)
	if err != nil {
		return nil, err
	}
	s, callSession, closeAll, p, dir, err := prepareSpawnSession(inv, wait, setup)
	if err != nil {
		return nil, err
	}
	defer closeAll()
	if err := maybePreflightWorker(callSession.ctx, s.c, p.WorkerID); err != nil {
		return nil, err
	}
	focus := shouldFocusNewTab(inv)
	var result *openTerminalResult
	err = withWorkerChannel(callSession.ctx, s.c, p.WorkerID, func(w workerCall) error {
		var err error
		result, err = openTerminalAndAddTab(callSession.ctx, s.c, w, openTerminalArgs{
			ParentTabID:    p.ParentTabID,
			AttentionMode:  p.AttentionMode,
			WorkspaceID:    p.WorkspaceID,
			WorkerID:       p.WorkerID,
			TileID:         p.TileID,
			WorkingDir:     dir,
			Scratch:        scratch,
			Shell:          stringFlag(inv, "shell"),
			ShellStartDir:  stringFlag(inv, "start-dir"),
			Title:          stringFlag(inv, "title"),
			GitSetup:       setup,
			InitialCommand: initialCommand,
			Position:       p.Position,
		})
		if err != nil {
			return err
		}
		revealTabBestEffort(callSession.ctx, w, focus, result.TerminalID)
		return nil
	})
	if err != nil {
		return nil, err
	}
	attentionMode := formatTabAttentionMode(publishedAttentionMode(result.AttentionMode, p.AttentionMode))
	if wait {
		target := tabTarget{
			ID:          result.TerminalID,
			Type:        leapmuxv1.TabType_TAB_TYPE_TERMINAL,
			WorkerID:    p.WorkerID,
			WorkspaceID: p.WorkspaceID,
			TileID:      result.TileID,
		}
		waitSpec.openParentTabID = &p.ParentTabID
		waitSpec.openAttentionMode = attentionMode
		return waitTerminalForTarget(inv, s, target, waitSpec)
	}
	return openedTab{
		ID:            result.TerminalID,
		Type:          resolve.TabTypeWireName(leapmuxv1.TabType_TAB_TYPE_TERMINAL),
		Title:         result.Title,
		ParentTabID:   p.ParentTabID,
		AttentionMode: attentionMode,
		WorkspaceID:   p.WorkspaceID,
		WorkerID:      p.WorkerID,
		TileID:        result.TileID,
		Position:      result.Position,
	}, nil
}

// parseTabPresentation validates and builds a TabPresentation from CLI flag
// values. An empty value leaves its register unset.
func parseTabPresentation(displayMode, viewMode, diffBase string) (*leapmuxv1.TabPresentation, error) {
	presentation := &leapmuxv1.TabPresentation{}
	if displayMode != "" {
		mode, err := parseEnumFlag[leapmuxv1.TabDisplayMode]("display-mode", displayMode)
		if err != nil {
			return nil, err
		}
		presentation.DisplayMode = &mode
	}
	if viewMode != "" {
		mode, err := parseEnumFlag[leapmuxv1.TabFileViewMode]("view-mode", viewMode)
		if err != nil {
			return nil, err
		}
		presentation.FileViewMode = &mode
	}
	if diffBase != "" {
		base, err := parseEnumFlag[leapmuxv1.TabFileDiffBase]("diff-base", diffBase)
		if err != nil {
			return nil, err
		}
		presentation.FileDiffBase = &base
	}
	return presentation, nil
}

// resolvePlacementTile resolves p's destination tile against state and runs
// preflightTile to confirm the tile exists in p.WorkspaceID.
func resolvePlacementTile(state *layoutSnapshot, p placement) (string, error) {
	// --first and --last need a tile to be first or last on: the placement's
	// tile, else the first tile of the workspace. Relative insertion derives
	// the tile from the reference tab instead.
	tileID := p.TileID
	if tileID == "" && (p.Position.kind == positionFirst || p.Position.kind == positionLast) {
		ws, ok := state.Workspaces[p.WorkspaceID]
		if !ok || ws == nil {
			return "", cli.Newf(cli.CodeNotFound, "no such workspace: %s", p.WorkspaceID)
		}
		tileID = firstLiveLeaf(state, ws.GetRootNodeId())
	}
	resolvedTileID, err := resolvePositionSpec(state, tileID, "", p.Position)
	if err != nil {
		return "", err
	}
	if err := preflightTile(state, p.WorkspaceID, resolvedTileID); err != nil {
		return "", err
	}
	return resolvedTileID, nil
}

// registerTabPayload registers an encrypted FILE, IMAGE or BROWSER tab payload on w,
// validates the returned publication receipt, and optionally reveals the tab
// over the same Worker channel.
func registerTabPayload(ctx context.Context, w workerCall, tabType leapmuxv1.TabType, creation *leapmuxv1.TabCreation, payload *leapmuxv1.TabPayload, focus bool) (*leapmuxv1.RegisterTabPayloadResponse, error) {
	req := &leapmuxv1.RegisterTabPayloadRequest{Creation: creation, Payload: payload}
	var resp leapmuxv1.RegisterTabPayloadResponse
	if err := w.Call(ctx, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, req, &resp); err != nil {
		return nil, err
	}
	if err := validateTabPublication(creation, tabType, resp.GetPublication()); err != nil {
		return nil, err
	}
	revealTabBestEffort(ctx, w, focus, creation.GetTabId())
	return &resp, nil
}

// runFileOpen opens a file in a new viewer tab. The path travels to the
// Worker over the encrypted channel; the hub stores only the tab.
func runFileOpen(inv *cli.Invocation) (any, error) {
	if err := validateFocusFlags(inv); err != nil {
		return nil, err
	}
	if err := validatePositionFlags(inv); err != nil {
		return nil, err
	}
	filePath, err := requireNonEmptyArg(inv, "path")
	if err != nil {
		return nil, err
	}
	presentation, err := parseTabPresentation(
		stringFlag(inv, "display-mode"),
		stringFlag(inv, "view-mode"),
		stringFlag(inv, "diff-base"),
	)
	if err != nil {
		return nil, err
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	p, err := s.placement()
	if err != nil {
		return nil, err
	}
	lc, err := s.openLayout(p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	resolvedTileID, err := resolvePlacementTile(lc.bs.State, p)
	if err != nil {
		return nil, err
	}
	workerID := p.WorkerID
	if workerID == "" {
		workerID = findWorkerForWorkspaceInState(lc.bs.State, p.WorkspaceID)
		if workerID == "" {
			return nil, cli.Usagef("no Worker hosts a tab of this workspace yet").
				WithHint("pass --worker <worker>")
		}
	}
	if err := maybePreflightWorker(lc.ctx, lc.c, workerID); err != nil {
		return nil, err
	}
	// --dir defaults to $LEAPMUX_CONTROL_WORKING_DIR only when targeting the
	// calling tab's own local Worker, so a `file open` run from inside a local
	// tab with --ssh never leaks the local tab's working directory onto a
	// remote SSH host. Explicit --dir values keep literal whitespace verbatim.
	workingDir := s.explicitOrTabWorkingDir(workerID)
	creation, err := resolveTabCreation(lc.ctx, lc.c, id.Generate(), p.WorkspaceID, resolvedTileID, p.ParentTabID, p.AttentionMode, p.Position)
	if err != nil {
		return nil, err
	}
	creation.Presentation = presentation
	focus := shouldFocusNewTab(inv)
	var regResp *leapmuxv1.RegisterTabPayloadResponse
	err = withWorkerChannel(lc.ctx, lc.c, workerID, func(w workerCall) error {
		var regErr error
		regResp, regErr = registerTabPayload(lc.ctx, w, leapmuxv1.TabType_TAB_TYPE_FILE, creation, &leapmuxv1.TabPayload{
			WorkingDir: workingDir,
			Kind: &leapmuxv1.TabPayload_File{
				File: &leapmuxv1.FileTabPayload{FilePath: filePath},
			},
		}, focus)
		return regErr
	})
	if err != nil {
		return nil, err
	}
	publication := regResp.GetPublication()
	return openedTab{
		ID:            creation.GetTabId(),
		Type:          resolve.TabTypeWireName(leapmuxv1.TabType_TAB_TYPE_FILE),
		ParentTabID:   p.ParentTabID,
		AttentionMode: formatTabAttentionMode(publishedAttentionMode(publication.GetAttentionMode(), p.AttentionMode)),
		WorkspaceID:   p.WorkspaceID,
		WorkerID:      workerID,
		TileID:        publication.GetTileId(),
		Position:      publication.GetPosition(),
		Path:          filePath,
	}, nil
}

// findWorkerForWorkspaceInState returns the worker_id hosting the live tab
// with the lexicographically smallest tab_id in the given workspace, reading
// from the already-bootstrapped layout snapshot. Used by `file open`
// when neither --worker nor the tab that runs the command selects a worker —
// a workspace that has at least one live tab tells us which worker owns its
// filesystem context. Returns "" when no live worker is on file.
func findWorkerForWorkspaceInState(state *layoutSnapshot, workspaceID string) string {
	tabs := state.Tabs
	if len(tabs) == 0 {
		return ""
	}
	ids := make([]string, 0, len(tabs))
	for tabID := range tabs {
		ids = append(ids, tabID)
	}
	sort.Strings(ids)
	for _, tabID := range ids {
		t := tabs[tabID]
		if t == nil {
			continue
		}
		w := t.GetWorkerId()
		if w == "" {
			continue
		}
		ws := t.GetWorkspaceId()
		if ws == "" {
			ws = nodeWorkspaceFromState(state, t.GetTileId())
		}
		if ws == workspaceID {
			return w
		}
	}
	return ""
}
