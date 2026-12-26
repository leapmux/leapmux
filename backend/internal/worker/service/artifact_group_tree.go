package service

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"sort"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// artifactGroupView states what a caller can see of a group tree.
type artifactGroupView struct {
	// direct tells that the caller is the owner. Any other caller sees no revision
	// whose own origin is archived.
	direct        bool
	includeHidden bool
}

func (v artifactGroupView) excludeArchived() int64 {
	if v.direct {
		return 0
	}
	return 1
}

// artifactGroupNode is one visible group with everything visible below it.
type artifactGroupNode struct {
	group          db.ArtifactGroup
	authorArchived bool
	groups         []*artifactGroupNode
	artifacts      []db.ListArtifactFamiliesRow
	// whole is the unfiltered group of a filtered copy. The totals come from it.
	whole *artifactGroupNode
}

// walk visits the group and every group below it, parents first.
func (n *artifactGroupNode) walk(visit func(*artifactGroupNode)) {
	visit(n)
	for _, child := range n.groups {
		child.walk(visit)
	}
}

// find returns the node of a group at or below n, and nil when the caller cannot
// see that group.
func (n *artifactGroupNode) find(groupID string) *artifactGroupNode {
	var found *artifactGroupNode
	n.walk(func(node *artifactGroupNode) {
		if node.group.ID == groupID {
			found = node
		}
	})
	return found
}

// leaves returns every artifact at or below n in tree order.
func (n *artifactGroupNode) leaves() []db.ListArtifactFamiliesRow {
	var all []db.ListArtifactFamiliesRow
	n.walk(func(node *artifactGroupNode) { all = append(all, node.artifacts...) })
	return all
}

// loadArtifactGroupForest reads the trees of the given root groups and removes what
// the view hides. keep specifies a group that stays although it is hidden, because
// the caller asked for that group. The artifacts of a group come before its
// subgroups, each in their stored order.
func loadArtifactGroupForest(ctx context.Context, q *db.Queries, owner userid.UserID, rootIDs []string, view artifactGroupView, keep string) (map[string]*artifactGroupNode, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errArtifactAccess
	}
	if len(rootIDs) == 0 {
		return nil, nil
	}
	groups, err := q.ListArtifactGroupsByRoots(ctx, db.ListArtifactGroupsByRootsParams{OwnerUserID: ownerID, RootGroupIds: rootIDs})
	if err != nil {
		return nil, err
	}
	artifacts, err := q.ListGroupedArtifactsByRoots(ctx, db.ListGroupedArtifactsByRootsParams{
		OwnerUserID: ownerID, RootGroupIds: rootIDs, ExcludeArchived: view.excludeArchived(),
	})
	if err != nil {
		return nil, err
	}
	nodes := make(map[string]*artifactGroupNode, len(groups))
	roots := make(map[string]*artifactGroupNode, len(rootIDs))
	// The query returns each parent before its children.
	for _, row := range groups {
		node := &artifactGroupNode{group: row.ArtifactGroup, authorArchived: row.AuthorArchived != 0}
		nodes[node.group.ID] = node
		if !node.group.ParentGroupID.Valid {
			roots[node.group.ID] = node
		} else if parent := nodes[node.group.ParentGroupID.String]; parent != nil {
			parent.groups = append(parent.groups, node)
		}
	}
	for _, row := range artifacts {
		artifactRow := db.ListArtifactFamiliesRow(row)
		if !view.includeHidden && artifactRow.ArtifactFamily.HiddenFromLibraryAt.Valid {
			continue
		}
		if parent := nodes[artifactRow.ArtifactFamily.ParentGroupID.String]; parent != nil {
			parent.artifacts = append(parent.artifacts, artifactRow)
		}
	}
	for id, root := range roots {
		active, containsKeep := root.prune(view, keep)
		if !containsKeep {
			if !view.includeHidden && root.group.HiddenFromLibraryAt.Valid {
				delete(roots, id)
				continue
			}
			if !view.direct && !active {
				delete(roots, id)
			}
		}
	}
	return roots, nil
}

// prune removes the subgroups that the view hides, and returns whether anything at
// or below n has an origin that is not archived and whether n or any descendant
// matches keep.
func (n *artifactGroupNode) prune(view artifactGroupView, keep string) (bool, bool) {
	active := !n.authorArchived || len(n.artifacts) > 0
	containsKeep := keep != "" && n.group.ID == keep
	n.groups = slices.DeleteFunc(n.groups, func(child *artifactGroupNode) bool {
		childActive, childKeeps := child.prune(view, keep)
		if childKeeps {
			containsKeep = true
		} else {
			if !view.includeHidden && child.group.HiddenFromLibraryAt.Valid {
				return true
			}
			if !view.direct && !childActive {
				return true
			}
		}
		active = active || childActive
		return false
	})
	return active, containsKeep
}

// loadArtifactGroupTree returns the node of one group that the caller is allowed to
// read. The group itself stays visible when it, or a group above it, is hidden.
func loadArtifactGroupTree(ctx context.Context, q *db.Queries, owner userid.UserID, group db.ArtifactGroup, view artifactGroupView) (*artifactGroupNode, error) {
	forest, err := loadArtifactGroupForest(ctx, q, owner, []string{group.RootGroupID}, view, group.ID)
	if err != nil {
		return nil, err
	}
	root := forest[group.RootGroupID]
	if root == nil {
		return nil, errArtifactNotFound
	}
	node := root.find(group.ID)
	if node == nil {
		return nil, errArtifactNotFound
	}
	return node, nil
}

func artifactGroupLibrarySource() *leapmuxv1.ArtifactGroupSource {
	return &leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_Library{Library: true}}
}

// artifactSourceOfGroup returns the source that opens an artifact through the same
// reference as its group. An artifact that a group holds can have no message or
// tab reference of its own.
func artifactSourceOfGroup(source *leapmuxv1.ArtifactGroupSource) *leapmuxv1.ArtifactSource {
	switch reference := source.GetReference().(type) {
	case *leapmuxv1.ArtifactGroupSource_TabId:
		return &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_GroupTabId{GroupTabId: reference.TabId}}
	case *leapmuxv1.ArtifactGroupSource_MessageId:
		return &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_GroupMessageId{GroupMessageId: reference.MessageId}}
	default:
		return artifactLibrarySource()
	}
}

// artifactGroupPresenter converts visible nodes to messages for one caller.
type artifactGroupPresenter struct {
	view            artifactGroupView
	source          *leapmuxv1.ArtifactGroupSource
	artifactOrigins map[string]*leapmuxv1.ArtifactOrigin
	groupOrigins    map[string]*leapmuxv1.ArtifactOrigin
}

// newArtifactGroupPresenter reads the transcript destinations of the given trees.
func newArtifactGroupPresenter(ctx context.Context, q *db.Queries, owner userid.UserID, view artifactGroupView, source *leapmuxv1.ArtifactGroupSource, nodes ...*artifactGroupNode) (*artifactGroupPresenter, error) {
	var groupIDs, revisionIDs []string
	for _, node := range nodes {
		node.walk(func(n *artifactGroupNode) {
			groupIDs = append(groupIDs, n.group.ID)
			for _, row := range n.artifacts {
				revisionIDs = append(revisionIDs, row.ArtifactRevision.ID)
			}
		})
	}
	groupOrigins, err := batchArtifactGroupOrigins(ctx, q, owner, groupIDs, source.GetMessageId(), view.direct)
	if err != nil {
		return nil, err
	}
	artifactOrigins, err := batchArtifactOrigins(ctx, q, owner, revisionIDs, artifactSourceOfGroup(source), view.direct)
	if err != nil {
		return nil, err
	}
	return &artifactGroupPresenter{view: view, source: source, artifactOrigins: artifactOrigins, groupOrigins: groupOrigins}, nil
}

func (p *artifactGroupPresenter) artifact(row db.ListArtifactFamiliesRow) *leapmuxv1.ArtifactSummary {
	return artifactSummary(row, p.view.direct, artifactSourceOfGroup(p.source), p.artifactOrigins[row.ArtifactRevision.ID])
}

type artifactGroupStats struct {
	itemCount     uint32
	subgroupCount uint32
	totalSize     uint64
	kindCounts    []*leapmuxv1.ArtifactKindCount
}

// stats aggregates the counts, total byte size, and kind breakdown of n and
// every visible descendant below it.
func (n *artifactGroupNode) stats() artifactGroupStats {
	var stats artifactGroupStats
	counts := map[leapmuxv1.ArtifactKind]uint32{}
	n.walk(func(cur *artifactGroupNode) {
		if cur != n {
			stats.subgroupCount++
		}
		for _, row := range cur.artifacts {
			stats.itemCount++
			stats.totalSize += uint64(row.UncompressedSize)
			counts[row.Kind]++
		}
	})
	for kind, count := range counts {
		stats.kindCounts = append(stats.kindCounts, &leapmuxv1.ArtifactKindCount{Kind: kind, Count: count})
	}
	// The most frequent kind comes first. The enum order separates equal counts.
	slices.SortFunc(stats.kindCounts, func(a, b *leapmuxv1.ArtifactKindCount) int {
		return cmp.Or(cmp.Compare(b.GetCount(), a.GetCount()), cmp.Compare(a.GetKind(), b.GetKind()))
	})
	return stats
}

// summary describes a group with the totals of everything visible below it.
func (p *artifactGroupPresenter) summary(node *artifactGroupNode) *leapmuxv1.ArtifactGroupSummary {
	if node.whole != nil {
		node = node.whole
	}
	group := node.group
	stats := node.stats()
	summary := &leapmuxv1.ArtifactGroupSummary{
		GroupId: group.ID, ParentGroupId: group.ParentGroupID.String, RootGroupId: group.RootGroupID,
		Depth: uint32(group.Depth), RelativePath: group.RelativePath, Title: group.Title, Summary: group.Summary,
		AuthorAgentId: group.AuthorAgentID, AuthorTerminalId: group.AuthorTerminalID, WorkingDir: group.WorkingDir,
		Hidden:    group.HiddenFromLibraryAt.Valid,
		CreatedAt: timefmt.Format(group.CreatedAt.Time), UpdatedAt: timefmt.Format(group.UpdatedAt.Time),
		Source: p.source, Origin: p.groupOrigins[group.ID],
		ItemCount: stats.itemCount, SubgroupCount: stats.subgroupCount,
		TotalSize: stats.totalSize, KindCounts: stats.kindCounts,
	}
	if !p.view.direct && node.authorArchived {
		// Another tab still contributes to the group. The archived tab that created
		// it stays private.
		summary.AuthorAgentId, summary.AuthorTerminalId, summary.WorkingDir = "", "", ""
	}
	return summary
}

// children lists the direct children of a group, and the children of each subgroup
// down to depth levels. sort_order is the position in the returned list.
func (p *artifactGroupPresenter) children(node *artifactGroupNode, depth uint32) []*leapmuxv1.ArtifactGroupNode {
	if depth == 0 {
		return nil
	}
	children := make([]*leapmuxv1.ArtifactGroupNode, 0, len(node.artifacts)+len(node.groups))
	for _, row := range node.artifacts {
		children = append(children, &leapmuxv1.ArtifactGroupNode{
			SortOrder: uint32(len(children)), RelativePath: row.ArtifactFamily.GroupRelativePath,
			Entry: &leapmuxv1.ArtifactGroupNode_Artifact{Artifact: p.artifact(row)},
		})
	}
	for _, group := range node.groups {
		children = append(children, &leapmuxv1.ArtifactGroupNode{
			SortOrder: uint32(len(children)), RelativePath: group.group.RelativePath,
			Entry:    &leapmuxv1.ArtifactGroupNode_Group{Group: p.summary(group)},
			Children: p.children(group, depth-1),
		})
	}
	return children
}

// height returns the number of levels below a group.
func (n *artifactGroupNode) height() uint32 {
	var deepest uint32
	for _, group := range n.groups {
		deepest = max(deepest, group.height())
	}
	if len(n.artifacts) == 0 && len(n.groups) == 0 {
		return 0
	}
	return deepest + 1
}

func (svc *Service) getArtifactGroupTree(ctx context.Context, caller channel.Caller, req *leapmuxv1.GetArtifactGroupTreeRequest, sender channel.ResponseWriter) (*leapmuxv1.GetArtifactGroupTreeResponse, error) {
	launch := svc.artifactLaunch(caller)
	tx, err := svc.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	group, err := svc.authorizeArtifactGroupAddress(ctx, q, caller, req.GetAddress(), launch, false)
	if err != nil {
		return nil, err
	}
	view := artifactGroupView{direct: isDirectArtifactCaller(caller), includeHidden: req.GetIncludeHidden()}
	node, err := loadArtifactGroupTree(ctx, q, caller.UserID, group, view)
	if err != nil {
		return nil, err
	}
	presenter, err := newArtifactGroupPresenter(ctx, q, caller.UserID, view, req.GetAddress().GetSource(), node)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return fitArtifactGroupTree(presenter, node, req.GetMaxDepth(), svc.payloadBudget(sender))
}

func fitArtifactGroupTree(presenter *artifactGroupPresenter, node *artifactGroupNode, maxDepth uint32, budget int64) (*leapmuxv1.GetArtifactGroupTreeResponse, error) {
	depth := node.height()
	if maxDepth > 0 {
		depth = min(depth, maxDepth)
	}
	response := &leapmuxv1.GetArtifactGroupTreeResponse{
		Group: presenter.summary(node), Nodes: presenter.children(node, depth),
	}
	fits := func() bool { return int64(proto.Size(response)) <= budget }
	if fits() {
		return response, nil
	}
	// Reserve the flag before the search, because it takes bytes too.
	response.Truncated = true
	presenter.fitNodes(node, depth, &response.Nodes, fits, func() { response.DirectChildrenTruncated = true })
	if len(response.Nodes) == 0 {
		return nil, &rpcStatusError{code: codes.ResourceExhausted, message: "channel has insufficient space for an artifact group"}
	}
	return response, nil
}

// fitNodes shrinks nodes, which hold depth levels below node, until fits accepts
// them. It removes whole levels, the deepest first. A subgroup therefore lists
// all of its children or none of them, and a client can recognize a subgroup
// that it must load separately: it lists no child although its summary counts
// some. When even the direct children do not fit, it calls onDirectTruncated
// and removes direct children from the end.
func (p *artifactGroupPresenter) fitNodes(node *artifactGroupNode, depth uint32, nodes *[]*leapmuxv1.ArtifactGroupNode, fits func() bool, onDirectTruncated func()) {
	if fits() {
		return
	}
	for depth > 1 {
		depth--
		*nodes = p.children(node, depth)
		if fits() {
			return
		}
	}
	if onDirectTruncated != nil {
		onDirectTruncated()
	}
	all := *nodes
	keep := sort.Search(len(all), func(count int) bool {
		*nodes = all[:count+1]
		return !fits()
	})
	*nodes = all[:keep]
}

// batchArtifactGroupOrigins returns the message that shows each group, or a group
// above it. It prefers the message through which the caller opened the group.
func batchArtifactGroupOrigins(ctx context.Context, q *db.Queries, owner userid.UserID, groupIDs []string, preferredMessageID string, direct bool) (map[string]*leapmuxv1.ArtifactOrigin, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errArtifactAccess
	}
	if len(groupIDs) == 0 {
		return nil, nil
	}
	rows, err := q.ListArtifactGroupOrigins(ctx, db.ListArtifactGroupOriginsParams{
		OwnerUserID: ownerID, GroupIds: groupIDs, ExcludeArchived: artifactGroupView{direct: direct}.excludeArchived(),
	})
	if err != nil {
		return nil, err
	}
	origins := make(map[string]*leapmuxv1.ArtifactOrigin, len(groupIDs))
	for _, row := range rows {
		if _, exists := origins[row.GroupID]; !exists || row.MessageID == preferredMessageID {
			origins[row.GroupID] = &leapmuxv1.ArtifactOrigin{AgentId: row.AgentID, MessageId: row.MessageID, MessageSeq: row.Seq}
		}
	}
	return origins, nil
}

// authorizeArtifactGroupAddress returns the group of an address that the caller can
// read. A tab or a message gives access to the group that it pins and to everything
// below that group. A missing pin or group is not found, and a group outside the
// pinned one is refused.
func (svc *Service) authorizeArtifactGroupAddress(
	ctx context.Context,
	q *db.Queries,
	caller channel.Caller,
	address *leapmuxv1.ArtifactGroupAddress,
	launch artifactLaunch,
	requireUnarchivedSource bool,
) (db.ArtifactGroup, error) {
	direct, err := svc.authorizeArtifactCallerIdentity(caller, launch)
	if err != nil {
		return db.ArtifactGroup{}, err
	}
	if address.GetRef().GetGroupId() == "" {
		return db.ArtifactGroup{}, errArtifactAccess
	}
	if !direct {
		if err := verifyLocalArtifactCallerNotArchived(ctx, q, launch); err != nil {
			return db.ArtifactGroup{}, err
		}
	}
	target, err := loadArtifactGroup(ctx, q, caller.UserID, address.GetRef().GetGroupId())
	if err != nil {
		return db.ArtifactGroup{}, err
	}
	requireUnarchived := requireUnarchivedSource || !direct
	switch path := address.GetSource().GetReference().(type) {
	case *leapmuxv1.ArtifactGroupSource_Library:
		if !path.Library {
			return db.ArtifactGroup{}, errArtifactAccess
		}
	case *leapmuxv1.ArtifactGroupSource_TabId:
		err = authorizeThroughGroupTab(ctx, q, caller.UserID, path.TabId, requireUnarchived, target.RootGroupID, func(pinned db.ArtifactGroup) bool {
			return pinned.ID == target.ID || artifact.GroupPathContains(pinned.RelativePath, target.RelativePath)
		})
	case *leapmuxv1.ArtifactGroupSource_MessageId:
		err = authorizeThroughGroupMessage(ctx, q, caller.UserID, path.MessageId, requireUnarchived, target.RootGroupID, func(pinned db.ArtifactGroup) bool {
			return pinned.ID == target.ID || artifact.GroupPathContains(pinned.RelativePath, target.RelativePath)
		})
	default:
		err = errArtifactAccess
	}
	if err != nil {
		return db.ArtifactGroup{}, err
	}
	if !direct {
		if err := verifyArtifactGroupNotArchived(ctx, q, caller.UserID, target.ID); err != nil {
			return db.ArtifactGroup{}, err
		}
	}
	return target, nil
}

// authorizeThroughGroupTab checks that the group that a viewer tab pins belongs to
// the tree at rootGroupID and contains the target.
func authorizeThroughGroupTab(ctx context.Context, q *db.Queries, owner userid.UserID, tabID string, requireUnarchived bool, rootGroupID string, contains func(db.ArtifactGroup) bool) error {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok || tabID == "" {
		return errArtifactAccess
	}
	pinned, err := q.GetArtifactGroupTabAccess(ctx, db.GetArtifactGroupTabAccessParams{UserID: ownerID, TabID: tabID})
	if err != nil {
		return artifactNotFoundOrErr(err)
	}
	if pinned.RootGroupID != rootGroupID || !contains(pinned) {
		return errArtifactAccess
	}
	if requireUnarchived {
		return checkArtifactViewerTabNotArchived(ctx, q, owner, tabID)
	}
	return nil
}

// authorizeThroughGroupMessage does for a chat card what authorizeThroughGroupTab
// does for a viewer tab.
func authorizeThroughGroupMessage(ctx context.Context, q *db.Queries, owner userid.UserID, messageID string, requireUnarchived bool, rootGroupID string, contains func(db.ArtifactGroup) bool) error {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok || messageID == "" {
		return errArtifactAccess
	}
	rows, err := q.GetArtifactGroupMessageAccess(ctx, db.GetArtifactGroupMessageAccessParams{OwnerUserID: ownerID, MessageID: messageID})
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return errArtifactNotFound
	}
	for _, row := range rows {
		if row.ArtifactGroup.RootGroupID != rootGroupID || !contains(row.ArtifactGroup) {
			continue
		}
		if requireUnarchived {
			return checkArtifactMessageWorkspaceNotArchived(ctx, q, row.MessageAgentID)
		}
		return nil
	}
	return errArtifactAccess
}

// authorizeGroupedArtifact checks that the group of a tab or a message contains the
// artifact. authorize is authorizeThroughGroupTab or authorizeThroughGroupMessage.
func authorizeGroupedArtifact(
	ctx context.Context, q *db.Queries, owner userid.UserID, artifactID, referenceID string, requireUnarchived bool,
	authorize func(ctx context.Context, q *db.Queries, owner userid.UserID, referenceID string, requireUnarchived bool, rootGroupID string, contains func(db.ArtifactGroup) bool) error,
) error {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return errArtifactAccess
	}
	family, err := q.GetArtifactFamilyOwner(ctx, db.GetArtifactFamilyOwnerParams{OwnerUserID: ownerID, ID: artifactID})
	if err != nil {
		return artifactNotFoundOrErr(err)
	}
	return authorize(ctx, q, owner, referenceID, requireUnarchived, family.RootGroupID, func(pinned db.ArtifactGroup) bool {
		return family.ParentGroupID.Valid && artifact.GroupPathContains(pinned.RelativePath, family.GroupRelativePath)
	})
}
