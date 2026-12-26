package cmd

import (
	"context"
	"math"
	"strings"

	"github.com/spf13/cobra"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

func tabAttentionModeTokens() []string {
	return enumTokens(leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED)
}

func parseTabAttentionModeFlag(raw string) (leapmuxv1.TabAttentionMode, error) {
	return parseEnumFlag[leapmuxv1.TabAttentionMode]("attention", raw)
}

func parseTabAttentionModeArg(raw string) (leapmuxv1.TabAttentionMode, error) {
	n, ok := parseEnumToken(leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED, raw)
	if !ok {
		return leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED, cli.Usagef(
			"<mode> must be one of %s; got %q", strings.Join(tabAttentionModeTokens(), ", "), raw,
		)
	}
	return leapmuxv1.TabAttentionMode(n), nil
}

func formatTabAttentionMode(mode leapmuxv1.TabAttentionMode) string {
	if tok := enumToken(mode); tok != "" {
		return tok
	}
	return enumToken(leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL)
}

func publishedAttentionMode(published, requested leapmuxv1.TabAttentionMode) leapmuxv1.TabAttentionMode {
	if published != leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED {
		return published
	}
	return requested
}

// resolveLaunchAttentionMode resolves the effective TabAttentionMode for a tab
// creation command: explicit --attention wins, otherwise parented tabs default
// to DELEGATED and top-level tabs default to NORMAL.
func resolveLaunchAttentionMode(inv *cli.Invocation, hasParent bool) (leapmuxv1.TabAttentionMode, error) {
	if inv != nil && inv.Command != nil && inv.Command.Flag("attention") != nil && inv.Changed("attention") {
		mode, err := parseTabAttentionModeFlag(stringFlag(inv, "attention"))
		if err != nil {
			return leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED, err
		}
		if mode == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED && !hasParent {
			return leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED, cli.Usagef("--attention delegated requires --child or --parent")
		}
		return mode, nil
	}
	if hasParent {
		return leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, nil
	}
	return leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, nil
}

// ackTabAttentionBestEffort acknowledges prior Worker tab_attention rows when a
// CLI command promotes or detaches a previously suppressed tab to NORMAL so
// historical suppressed events do not surface in connected or future browsers.
func ackTabAttentionBestEffort(ctx context.Context, c control.Peer, tabs ...*leapmuxv1.LayoutTabRecord) {
	for _, tab := range tabs {
		if tab == nil || tab.GetWorkerId() == "" || tab.GetTab().GetTabId() == "" {
			continue
		}
		tt := tab.GetTab().GetTabType()
		if tt != leapmuxv1.TabType_TAB_TYPE_AGENT && tt != leapmuxv1.TabType_TAB_TYPE_TERMINAL {
			continue
		}
		var resp leapmuxv1.AckTabAttentionResponse
		_ = callInnerRPC(ctx, c, tab.GetWorkerId(), leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, &leapmuxv1.AckTabAttentionRequest{
			Tab:        tab.GetTab(),
			ThroughSeq: math.MaxInt64,
		}, &resp)
	}
}

func completeTabSetAttentionArgs(cmd *cobra.Command, spec cli.ArgSpec, toComplete string) ([]string, cobra.ShellCompDirective) {
	if spec.Name == "mode" {
		return tabAttentionModeTokens(), cobra.ShellCompDirectiveNoFileComp
	}
	return completeTargets(cmd, spec, toComplete)
}

func newTabSetAttentionLeaf() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:     "set-attention <tab> <mode>",
		Short:   "Set how a tab notifies you (normal, delegated, or muted)",
		Mutates: true,
		Args: map[string]string{
			"mode": "Attention mode: normal, delegated (requires an ordinary child tab with a parent), or muted.",
		},
		Examples: []cli.Example{
			{Command: "leapmux tab set-attention id:5df1 muted"},
			{Command: "leapmux tab set-attention id:5df1 normal"},
			{Command: "leapmux tab set-attention id:5df1 delegated"},
		},
		Complete: completeTabSetAttentionArgs,
		Run:      runTabSetAttention,
	})
}

func runTabSetAttention(inv *cli.Invocation) (any, error) {
	mode, err := parseTabAttentionModeArg(inv.Arg("mode"))
	if err != nil {
		return nil, err
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	subject, err := s.resolveTab(resolve.KindTab, inv.Arg("tab"), resolve.Need{WorkspaceID: true, WorkerID: true, Want: resolve.Wants{TabType: true}})
	if err != nil {
		return nil, err
	}
	lc, err := s.openLayout(subject.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if err := preflightTab(lc.bs.State, subject.WorkspaceID, subject.ID, subject.Type); err != nil {
		return nil, err
	}
	subjectRecord := lc.bs.State.Tabs[subject.ID]
	if mode == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED {
		if !ordinaryTabRecord(subjectRecord) || subjectRecord.GetParentTabId() == "" {
			return nil, cli.Newf(cli.CodeConflict, "delegated attention mode requires an ordinary child tab with a parent")
		}
	}
	cmd := &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_SetTabAttentionMode{
			SetTabAttentionMode: &leapmuxv1.SetTabAttentionModeCommand{
				Tab:           &leapmuxv1.TabIdent{TabType: subject.Type, TabId: subject.ID},
				AttentionMode: mode,
			},
		},
	}
	if err := lc.submitCommands(cmd); err != nil {
		return nil, err
	}
	if mode == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL &&
		(subjectRecord.GetAttentionMode() == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED ||
			subjectRecord.GetAttentionMode() == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED) {
		ackTabAttentionBestEffort(s.ctx, s.c, subjectRecord)
	}
	return struct {
		ID            string `json:"id"`
		AttentionMode string `json:"attention_mode"`
	}{
		ID:            subject.ID,
		AttentionMode: formatTabAttentionMode(mode),
	}, nil
}
