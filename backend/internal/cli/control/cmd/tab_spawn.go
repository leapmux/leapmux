package cmd

import (
	"context"
	"errors"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"google.golang.org/protobuf/types/known/emptypb"
)

// openAgentArgs is the resolved input to openAgentAndAddTab. All
// fields are set by the caller after env-default + tile→workspace
// derivation; the helper does not consult os.Getenv itself.
type openAgentArgs struct {
	ParentTabID   string
	AttentionMode leapmuxv1.TabAttentionMode
	WorkspaceID   string
	WorkerID      string
	TileID        string
	Provider      leapmuxv1.AgentProvider
	Title         string
	// Options holds the initial provider option map (model, effort,
	// permission mode, and provider-specific axes) applied at launch.
	Options map[string]string
	// PermissionPreset asks the Worker to add the options of a standard
	// permission preset to Options. UNSPECIFIED adds none.
	PermissionPreset          leapmuxv1.PermissionPresetKind
	PreferredPermissionPreset leapmuxv1.PermissionPresetKind
	WorkingDir                string
	Scratch                   bool
	AdditionalDirs            []string
	InitialMessage            *string
	// SessionID resumes the agent's earlier session (`--resume`).
	SessionID string
	// ForkSource identifies the source agent whose conversation history is forked.
	ForkSource *leapmuxv1.AgentForkSource
	// GitSetup prepares the working directory; nil uses it as it is.
	GitSetup *leapmuxv1.GitSetup
	// Position spec captures the caller's --first / --last /
	// --before / --after intent. The Hub resolves its committed rank.
	Position positionSpec
	// RequestID derives the tab ID so the Worker can recognize a retry.
	RequestID string
	// RequestScope scopes RequestID derivation; empty defaults to requestScopeAgentOpen.
	RequestScope string
	// BeforeSend checks the resolved request before the Worker can receive it.
	BeforeSend func(*leapmuxv1.OpenAgentRequest) error
}

// spawnOptions builds the OpenAgent initial option map from the CLI's --model / --effort /
// --permission-mode flags, omitting empty values so the worker fills provider defaults. The
// permission mode rides in here -- applied at LAUNCH alongside model/effort (resolveProviderDefaults
// for the catalog providers, the startup permission-mode apply for ACP) -- rather than via a
// redundant post-spawn UpdateAgentSettings that would re-set the already-applied mode (and, for a
// provider that applies the mode via restart, force a spawn-time relaunch). This treats permission
// mode uniformly with every other axis, closing the last special-cased seam in the spawn path.
func spawnOptions(model, effort, permissionMode string) map[string]string {
	options := map[string]string{}
	if model != "" {
		options[optionids.Model] = model
	}
	if effort != "" {
		options[optionids.Effort] = effort
	}
	if permissionMode != "" {
		options[optionids.PermissionMode] = permissionMode
	}
	return options
}

// openAgentResult is what openAgentAndAddTab emits on success.
type openAgentResult struct {
	Agent         *leapmuxv1.AgentInfo
	TileID        string
	Position      string
	AttentionMode leapmuxv1.TabAttentionMode
}

// resolveTabCreation captures placement before the Worker admits creation.
// Only a reference without an explicit tile needs a bootstrap to find its tile.
// The Hub validates the intent and calculates its canonical rank at commit.
//
// tabID is the id of the new tab. The Worker takes a repeated creation of one
// tab id as the same creation, so the caller chooses it: a fresh id, or one
// that a request id derives.
func resolveTabCreation(ctx context.Context, c control.Peer, tabID, workspaceID, tileID, parentTabID string, attentionMode leapmuxv1.TabAttentionMode, spec positionSpec) (*leapmuxv1.TabCreation, error) {
	placement := &leapmuxv1.TabPlacement{WorkspaceId: workspaceID, RelativeTabId: spec.refID, ParentTabId: parentTabID}
	switch spec.kind {
	case positionFirst:
		placement.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_FIRST
	case positionLast:
		placement.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_LAST
	case positionBefore, positionAfter:
		if spec.refID == "" {
			return nil, cli.Usagef("%s needs a tab", flagLabelForPositionKind(spec.kind))
		}
		placement.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE
		if spec.kind == positionAfter {
			placement.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_AFTER
		}
		if tileID == "" {
			bootstrap, err := layoutBootstrap(ctx, c, []string{workspaceID})
			if err != nil {
				return nil, err
			}
			if err := preflightTab(bootstrap.State, workspaceID, spec.refID, leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED); err != nil {
				return nil, err
			}
			tileID = bootstrap.State.Tabs[spec.refID].GetTileId()
		}
	default:
		return nil, cli.Usagef("unknown position kind")
	}
	if tileID == "" {
		placement.Destination = &leapmuxv1.TabPlacement_FirstLeaf{FirstLeaf: &emptypb.Empty{}}
	} else {
		placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: tileID}
	}
	return &leapmuxv1.TabCreation{TabId: tabID, Placement: placement, AttentionMode: attentionMode}, nil
}

// validateTabPublication checks the result before the CLI reports a usable tab.
func validateTabPublication(creation *leapmuxv1.TabCreation, kind leapmuxv1.TabType, publication *leapmuxv1.PublishedTab) error {
	if publication.GetTab().GetTabId() != creation.GetTabId() || publication.GetTab().GetTabType() != kind || publication.GetWorkspaceId() != creation.GetPlacement().GetWorkspaceId() || publication.GetParentTabId() != creation.GetPlacement().GetParentTabId() {
		return errors.New("the Worker returned a publication for a different tab")
	}
	if gotMode := publication.GetAttentionMode(); gotMode != leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED {
		wantMode := creation.GetAttentionMode()
		if wantMode == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED {
			wantMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL
		}
		if gotMode != wantMode {
			return errors.New("the Worker returned a publication for a different tab")
		}
	}
	if publication.GetTileId() == "" || publication.GetPosition() == "" {
		return errors.New("the Worker returned an incomplete tab publication")
	}
	return nil
}

// openAgentAndAddTab asks the Worker to create and publish an agent. A successful
// reply supplies the committed placement. The Worker commits any initial message
// with the agent, so a retry cannot change it or queue it twice.
func openAgentAndAddTab(ctx context.Context, c control.Peer, w workerCall, args openAgentArgs) (*openAgentResult, error) {
	if args.WorkspaceID == "" || args.WorkerID == "" {
		return nil, cli.Usagef("an agent needs a workspace and a Worker")
	}
	scope := args.RequestScope
	if scope == "" {
		scope = requestScopeAgentOpen
	}
	creation, err := resolveTabCreation(ctx, c, requestScopedID(args.RequestID, scope, args.WorkerID), args.WorkspaceID, args.TileID, args.ParentTabID, args.AttentionMode, args.Position)
	if err != nil {
		return nil, err
	}
	if args.SessionID != "" && args.ForkSource != nil {
		return nil, cli.Usagef("cannot both resume a session and fork from an agent")
	}
	opts := args.Options
	if opts == nil {
		opts = map[string]string{}
	}
	request := &leapmuxv1.OpenAgentRequest{
		Creation:                  creation,
		AgentProvider:             args.Provider,
		Options:                   opts,
		PermissionPreset:          args.PermissionPreset,
		PreferredPermissionPreset: args.PreferredPermissionPreset,
		Title:                     args.Title,
		WorkingDir:                args.WorkingDir,
		Scratch:                   args.Scratch, AdditionalDirs: args.AdditionalDirs,
		GitSetup:       args.GitSetup,
		InitialMessage: args.InitialMessage,
	}
	switch {
	case args.ForkSource != nil:
		request.SessionSource = &leapmuxv1.OpenAgentRequest_ForkSource{ForkSource: args.ForkSource}
	case args.SessionID != "":
		request.SessionSource = &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: args.SessionID}
	}
	if args.InitialMessage != nil && strings.TrimSpace(args.RequestID) != "" {
		initMsgID := requestScopedID(args.RequestID, requestScopeAgentSend, creation.GetTabId())
		request.InitialMessageId = &initMsgID
	}
	if args.BeforeSend != nil {
		if err := args.BeforeSend(request); err != nil {
			return nil, err
		}
	}
	var response leapmuxv1.OpenAgentResponse
	if err := w.Call(ctx, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, request, &response); err != nil {
		return nil, err
	}
	if err := validateTabPublication(creation, leapmuxv1.TabType_TAB_TYPE_AGENT, response.GetPublication()); err != nil {
		return nil, err
	}
	if response.GetAgent().GetId() != creation.GetTabId() || response.GetAgent().GetWorkerId() != args.WorkerID {
		return nil, cli.Newf(cli.CodeInternal, "the Worker returned a different agent identity")
	}
	return &openAgentResult{
		Agent:         response.GetAgent(),
		TileID:        response.GetPublication().GetTileId(),
		Position:      response.GetPublication().GetPosition(),
		AttentionMode: response.GetPublication().GetAttentionMode(),
	}, nil
}

// openTerminalArgs mirrors openAgentArgs for terminal spawns. Shell and
// ShellStartDir are terminal-only. Cols and Rows are optional: zero leaves
// the Worker to apply its 80x25 default, while interactive attach callers
// pass the local TTY dimensions to avoid an initial reflow flash.
type openTerminalArgs struct {
	ParentTabID   string
	AttentionMode leapmuxv1.TabAttentionMode
	WorkspaceID   string
	WorkerID      string
	TileID        string
	WorkingDir    string
	Shell         string
	ShellStartDir string
	Cols          uint32
	Rows          uint32
	// Title is optional, and empty means "you pick one": the worker then takes
	// a random `Terminal <Name>` from the shared pool, the same answer it gives
	// the quick-open buttons. It reaches the same field OpenAgentRequest has, so
	// `--title` means one thing for both tab types.
	Title string
	// GitSetup prepares the working directory; nil uses it as it is.
	GitSetup *leapmuxv1.GitSetup
	// InitialCommand is the command line that the new shell runs once it is
	// ready (`--command`). Empty runs nothing.
	InitialCommand string
	Position       positionSpec
}

// terminalOpenRequest carries one immutable ordinary-tab creation intent.
// Zero Cols/Rows let the Worker apply its default dimensions before attachment.
func terminalOpenRequest(args openTerminalArgs, creation *leapmuxv1.TabCreation) *leapmuxv1.OpenTerminalRequest {
	return &leapmuxv1.OpenTerminalRequest{WorkingDir: args.WorkingDir, Shell: args.Shell, ShellStartDir: args.ShellStartDir, Cols: args.Cols, Rows: args.Rows, Title: args.Title, GitSetup: args.GitSetup, InitialCommand: args.InitialCommand, Target: &leapmuxv1.OpenTerminalRequest_Creation{Creation: creation}}
}

type openTerminalResult struct {
	TerminalID    string
	Title         string
	TileID        string
	Position      string
	AttentionMode leapmuxv1.TabAttentionMode
}

// openTerminalAndAddTab returns the placement committed by the Worker operation.
func openTerminalAndAddTab(ctx context.Context, c control.Peer, w workerCall, args openTerminalArgs) (*openTerminalResult, error) {
	if args.WorkspaceID == "" || args.WorkerID == "" {
		return nil, cli.Usagef("a terminal needs a workspace and a Worker")
	}
	creation, err := resolveTabCreation(ctx, c, id.Generate(), args.WorkspaceID, args.TileID, args.ParentTabID, args.AttentionMode, args.Position)
	if err != nil {
		return nil, err
	}
	var response leapmuxv1.OpenTerminalResponse
	if err := w.Call(ctx, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, terminalOpenRequest(args, creation), &response); err != nil {
		return nil, err
	}
	if err := validateTabPublication(creation, leapmuxv1.TabType_TAB_TYPE_TERMINAL, response.GetPublication()); err != nil {
		return nil, err
	}
	if response.GetTerminalId() != creation.GetTabId() {
		return nil, cli.Newf(cli.CodeInternal, "the Worker returned a different terminal identity")
	}
	return &openTerminalResult{
		TerminalID:    response.GetTerminalId(),
		Title:         response.GetTitle(),
		TileID:        response.GetPublication().GetTileId(),
		Position:      response.GetPublication().GetPosition(),
		AttentionMode: response.GetPublication().GetAttentionMode(),
	}, nil
}
