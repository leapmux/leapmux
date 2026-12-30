package cmd

import (
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

func canParentTabType(t leapmuxv1.TabType) bool {
	return t == leapmuxv1.TabType_TAB_TYPE_AGENT || t == leapmuxv1.TabType_TAB_TYPE_TERMINAL
}

func validateParentRow(row *leapmuxv1.LayoutTabRecord, unavailableMsg string) error {
	if !ordinaryTabRecord(row) {
		return cli.Newf(cli.CodeConflict, "%s", unavailableMsg)
	}
	if !canParentTabType(row.GetTab().GetTabType()) {
		return cli.Newf(cli.CodeConflict, "only agent and terminal tabs can be parents")
	}
	return nil
}

func validateParentFlags(inv *cli.Invocation) error {
	hasChild := boolFlag(inv, "child")
	hasParent := inv.Changed("parent")
	if boolFlag(inv, "top-level") && (hasChild || hasParent) {
		return cli.Usagef("--top-level conflicts with --child and --parent")
	}
	if hasChild && hasParent {
		return cli.Usagef("--child conflicts with --parent")
	}
	if hasParent && stringFlag(inv, "parent") == "" {
		return cli.Usagef("--parent requires a tab selector")
	}
	if _, err := resolveLaunchAttentionMode(inv, hasChild || hasParent); err != nil {
		return err
	}
	return nil
}

func (s *session) launchParent() (*tabTarget, error) {
	if s.inv.Command.Flag("parent") == nil && s.inv.Command.Flag("child") == nil && s.inv.Command.Flag("top-level") == nil {
		return nil, nil
	}
	if err := validateParentFlags(s.inv); err != nil {
		return nil, err
	}
	selector := stringFlag(s.inv, "parent")
	if selector == "" {
		if !boolFlag(s.inv, "child") {
			return nil, nil
		}
		if s.selfTabID() == "" {
			return nil, cli.Usagef("--child requires --parent when run outside an agent or terminal tab")
		}
		selector = "id:" + s.selfTabID()
	}
	parent, err := s.resolveTab(resolve.KindTab, selector, resolve.Need{WorkspaceID: true, TileID: true, WorkerID: true})
	if err != nil {
		return nil, err
	}
	lc, err := s.openLayout(parent.WorkspaceID)
	if err != nil {
		return nil, err
	}
	row := lc.bs.State.Tabs[parent.ID]
	if err := validateParentRow(row, "the selected parent is unavailable. Choose an open tab in this workspace"); err != nil {
		return nil, err
	}
	return &parent, nil
}

func (s *session) chooseParentPlacement(p placement, explicit explicitPlacement, parent *tabTarget) (placement, error) {
	if parent != nil {
		destinationSpecified := explicit.Inputs.ExplicitWorkspaceID || explicit.Inputs.ExplicitTileID || explicit.HasRefTarget
		if destinationSpecified && p.WorkspaceID != parent.WorkspaceID {
			return placement{}, cli.Usagef("the parent and destination must belong to the same workspace")
		}
		if p.Position.refID != "" {
			anchor, err := s.resolveTab(resolve.KindTab, "id:"+p.Position.refID, resolve.Need{WorkspaceID: true})
			if err != nil {
				return placement{}, err
			}
			if anchor.WorkspaceID != parent.WorkspaceID {
				return placement{}, cli.Usagef("the parent and relative tab must belong to the same workspace")
			}
		}
		if !destinationSpecified && (p.WorkspaceID != parent.WorkspaceID || p.TileID == "") {
			p.WorkspaceID, p.TileID = parent.WorkspaceID, parent.TileID
		}
		p.ParentTabID = parent.ID
	}
	mode, err := resolveLaunchAttentionMode(s.inv, p.ParentTabID != "")
	if err != nil {
		return placement{}, err
	}
	p.AttentionMode = mode
	return p, nil
}

func newTabSetParentLeaf() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:     "set-parent <tab> [parent-tab]",
		Short:   "Attach a tab to another tab in its workspace, or move it to the top level",
		Mutates: true,
		Examples: []cli.Example{
			{Command: "leapmux tab set-parent id:5df1 id:039f"},
			{Command: "leapmux tab set-parent id:5df1 --top-level"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("top-level", false, "clear the tab's parent")
		},
		Complete: completeTargets,
		Run:      runTabSetParent,
	})
}

func runTabSetParent(inv *cli.Invocation) (any, error) {
	selector := inv.Arg("parent-tab")
	topLevel := boolFlag(inv, "top-level")
	if topLevel == (selector != "") {
		return nil, cli.Usagef("give either a parent tab or --top-level")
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
	parentID := ""
	if !topLevel {
		parent, err := s.resolveTab(resolve.KindTab, selector, resolve.Need{WorkspaceID: true, WorkerID: true})
		if err != nil {
			return nil, err
		}
		if parent.WorkspaceID != subject.WorkspaceID || subject.ID == parent.ID {
			return nil, cli.Usagef("choose another tab in the same workspace")
		}
		parentID = parent.ID
	}
	lc, err := s.openLayout(subject.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if err := preflightTab(lc.bs.State, subject.WorkspaceID, subject.ID, subject.Type); err != nil {
		return nil, err
	}
	subjectRecord := lc.bs.State.Tabs[subject.ID]
	if !ordinaryTabRecord(subjectRecord) {
		return nil, cli.Newf(cli.CodeConflict, "the selected tab does not support ordinary parenting")
	}
	if parentID != "" {
		if err := validateParentRow(lc.bs.State.Tabs[parentID], "the selected parent is no longer available"); err != nil {
			return nil, err
		}
	}
	cmd := &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_SetTabParent{
			SetTabParent: &leapmuxv1.SetTabParentCommand{
				Tab:         &leapmuxv1.TabIdent{TabType: subject.Type, TabId: subject.ID},
				ParentTabId: parentID, ExpectedParent: &leapmuxv1.ExpectedTabParent{WorkspaceId: subject.WorkspaceID, ParentTabId: subjectRecord.ParentTabId, ParentRev: subjectRecord.ParentRev},
			},
		},
	}
	if err := lc.submitCommands(cmd); err != nil {
		return nil, err
	}
	if parentID == "" && subjectRecord.GetAttentionMode() == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED {
		ackTabAttentionBestEffort(s.ctx, s.c, subjectRecord)
	}
	resultingMode := subjectRecord.GetAttentionMode()
	if refreshed, rErr := layoutBootstrap(s.ctx, s.c, []string{subject.WorkspaceID}); rErr == nil {
		if updated := refreshed.State.Tabs[subject.ID]; updated != nil {
			resultingMode = updated.GetAttentionMode()
		}
	} else if parentID == "" && resultingMode == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED {
		resultingMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL
	}
	return struct {
		ID            string `json:"id"`
		ParentTabID   string `json:"parent_tab_id"`
		AttentionMode string `json:"attention_mode"`
	}{
		ID:            subject.ID,
		ParentTabID:   parentID,
		AttentionMode: formatTabAttentionMode(resultingMode),
	}, nil
}

// separatedParentLinks finds ordinary child tabs whose parent edges separate
// across workspaces when tabs move to destinations.
func separatedParentLinks(state *layoutSnapshot, destinations map[string]string) []*leapmuxv1.LayoutTabRecord {
	workspaceOf := func(row *leapmuxv1.LayoutTabRecord) string {
		if workspace, moved := destinations[row.GetTab().GetTabId()]; moved {
			return workspace
		}
		if ws := row.GetWorkspaceId(); ws != "" {
			return ws
		}
		return nodeWorkspaceFromState(state, row.GetTileId())
	}
	var separated []*leapmuxv1.LayoutTabRecord
	for _, child := range state.Tabs {
		parentID := child.GetParentTabId()
		if parentID == "" || !ordinaryTabRecord(child) {
			continue
		}
		parent := state.Tabs[parentID]
		if ordinaryTabRecord(parent) && workspaceOf(child) != workspaceOf(parent) {
			separated = append(separated, child)
		}
	}
	return separated
}
