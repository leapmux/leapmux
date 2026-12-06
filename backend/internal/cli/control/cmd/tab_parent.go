package cmd

import (
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/hub/crdt"
)

func canBeParentTabType(t leapmuxv1.TabType) bool {
	switch t {
	case leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		return true
	default:
		return false
	}
}

func validateParentFlags(inv *cli.Invocation) error {
	if boolFlag(inv, "top-level") && (boolFlag(inv, "child") || inv.Changed("parent")) {
		return cli.Usagef("--top-level conflicts with --child and --parent")
	}
	if inv.Changed("parent") && stringFlag(inv, "parent") == "" {
		return cli.Usagef("--parent requires a tab selector")
	}
	return nil
}

func (s *session) launchParent() (*tabTarget, error) {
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
	cc, err := s.openCRDT(parent.WorkspaceID)
	if err != nil {
		return nil, err
	}
	row := cc.bs.State.GetTabs()[parent.ID]
	if row == nil || row.GetParentTabId() == nil || row.GetNativeRootAgentId() != nil || !crdt.HLCIsZero(row.GetTombstoneAt()) {
		return nil, cli.Newf(cli.CodeConflict, "the selected parent is unavailable. Choose an open tab in this workspace")
	}
	if !canBeParentTabType(row.GetTabType()) {
		return nil, cli.Newf(cli.CodeConflict, "only agent and terminal tabs can be parents")
	}
	return &parent, nil
}

func (s *session) chooseParentPlacement(p placement, explicit explicitPlacement, parent *tabTarget) (placement, error) {
	if parent == nil {
		return p, nil
	}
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
	cc, err := s.openCRDT(subject.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if err := preflightTab(cc.bs.State, subject.WorkspaceID, subject.ID, subject.Type); err != nil {
		return nil, err
	}
	subjectRecord := cc.bs.State.GetTabs()[subject.ID]
	if subjectRecord.GetParentTabId() == nil || subjectRecord.GetNativeRootAgentId() != nil {
		return nil, cli.Newf(cli.CodeConflict, "the selected tab does not support ordinary parenting")
	}
	if parentID != "" {
		record := cc.bs.State.GetTabs()[parentID]
		if record == nil || record.GetParentTabId() == nil || record.GetNativeRootAgentId() != nil ||
			!crdt.HLCIsZero(record.GetTombstoneAt()) {
			return nil, cli.Newf(cli.CodeConflict, "the selected parent is no longer available")
		}
		if !canBeParentTabType(record.GetTabType()) {
			return nil, cli.Newf(cli.CodeConflict, "only agent and terminal tabs can be parents")
		}
	}
	op := opSetTabParent(cc.bs, subject.Type, subject.ID, parentID)
	if err := cc.submitOps([]*leapmuxv1.CrdtOp{op}); err != nil {
		return nil, err
	}
	return struct {
		ID          string `json:"id"`
		ParentTabID string `json:"parent_tab_id"`
	}{ID: subject.ID, ParentTabID: parentID}, nil
}

// clearMovedTabParents clears each edge whose endpoints end up in different
// workspaces. The caller submits these ops with the physical move.
func clearMovedTabParents(bs *CRDTBootstrap, destinations map[string]string) []*leapmuxv1.CrdtOp {
	workspaceOf := func(row *leapmuxv1.TabRecord) string {
		if workspace, moved := destinations[row.GetTabId()]; moved {
			return workspace
		}
		return nodeWorkspaceFromState(bs.State, row.GetTileId().GetValue())
	}
	var detached []*leapmuxv1.TabRecord
	for _, child := range bs.State.GetTabs() {
		parentID := child.GetParentTabId().GetValue()
		if parentID == "" || !ordinaryTabRecord(child) {
			continue
		}
		parent := bs.State.GetTabs()[parentID]
		if ordinaryTabRecord(parent) && workspaceOf(child) != workspaceOf(parent) {
			detached = append(detached, child)
		}
	}
	slices.SortFunc(detached, func(a, b *leapmuxv1.TabRecord) int { return strings.Compare(a.GetTabId(), b.GetTabId()) })
	ops := make([]*leapmuxv1.CrdtOp, 0, len(detached))
	for _, tab := range detached {
		ops = append(ops, opSetTabParent(bs, tab.GetTabType(), tab.GetTabId(), ""))
	}
	return ops
}
