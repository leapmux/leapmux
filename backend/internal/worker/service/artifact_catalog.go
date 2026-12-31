package service

import (
	"context"
	"path"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// catalogScanBatch is the number of rows of one read when Go filters the rows.
const catalogScanBatch = 200

// afterEveryID sorts after every ID, and an empty string sorts before every ID. A
// cursor of the other rank uses them to include all rows, or no row, of one instant.
const afterEveryID = "\U0010FFFF"

type artifactListPosition struct {
	set  bool
	at   sqltime.SQLiteTime
	rank int
	id   string
}

func (p artifactListPosition) hasCursor() int64 {
	if p.set {
		return 1
	}
	return 0
}

// idFor returns the ID below which rows of one rank continue at the same instant.
func (p artifactListPosition) idFor(rank int) string {
	switch {
	case rank == p.rank:
		return p.id
	case rank > p.rank:
		return afterEveryID
	default:
		return ""
	}
}

// catalogRow is one standalone artifact or one root group of the library.
type catalogRow struct {
	position artifactListPosition
	artifact *db.ListArtifactFamiliesRow
	group    *artifactGroupNode
	// matches holds the entries of the group that match the filter. It is nil when
	// the request filters no content.
	matches *artifactGroupNode
}

// before orders two rows as the library shows them.
func (r catalogRow) before(other catalogRow) bool {
	a, b := r.position, other.position
	if !a.at.Equal(b.at.Time) {
		return a.at.After(b.at.Time)
	}
	if a.rank != b.rank {
		return a.rank < b.rank
	}
	return a.id > b.id
}

// queryArtifactFamilies runs the matching family listing query for the caller's
// archive visibility and top-level scope.
func queryArtifactFamilies(ctx context.Context, q *db.Queries, owner userid.UserID, filter parsedArtifactFilter, topLevelOnly bool, position artifactListPosition, pageSize int64) ([]db.ListArtifactFamiliesRow, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errArtifactAccess
	}
	if filter.excludeArchived == 1 {
		raw, err := q.ListActiveArtifactFamilies(ctx, filter.listActiveParams(ownerID, topLevelOnly, position, pageSize))
		if err != nil {
			return nil, err
		}
		rows := make([]db.ListArtifactFamiliesRow, len(raw))
		for i, r := range raw {
			rows[i] = db.ListArtifactFamiliesRow(r)
		}
		return rows, nil
	}
	if topLevelOnly {
		raw, err := q.ListTopLevelArtifactFamilies(ctx, filter.listTopLevelParams(ownerID, position, pageSize))
		if err != nil {
			return nil, err
		}
		rows := make([]db.ListArtifactFamiliesRow, len(raw))
		for i, r := range raw {
			rows[i] = db.ListArtifactFamiliesRow(r)
		}
		return rows, nil
	}
	return q.ListArtifactFamilies(ctx, filter.listParams(ownerID, position, pageSize))
}

// scanArtifactFamilies returns up to need families after a position. SQLite folds
// ASCII letters only, so Go filters a query with other letters across several reads.
func scanArtifactFamilies(ctx context.Context, q *db.Queries, owner userid.UserID, filter parsedArtifactFilter, topLevelOnly bool, position artifactListPosition, need int) ([]db.ListArtifactFamiliesRow, error) {
	if !filter.unicodeFilterInGo {
		return queryArtifactFamilies(ctx, q, owner, filter, topLevelOnly, position, int64(need))
	}
	direct := filter.excludeArchived == 0
	var rows []db.ListArtifactFamiliesRow
	cursor := position
	for {
		batch, err := queryArtifactFamilies(ctx, q, owner, filter, topLevelOnly, cursor, catalogScanBatch)
		if err != nil {
			return nil, err
		}
		for _, candidate := range batch {
			if matchesArtifactQuery(candidate, filter.queryLower, !direct) || filter.isSearchMatchedArtifact(candidate.ArtifactFamily.ID) {
				rows = append(rows, candidate)
				if len(rows) >= need {
					return rows, nil
				}
			}
		}
		if len(batch) < catalogScanBatch {
			return rows, nil
		}
		last := batch[len(batch)-1]
		cursor = artifactListPosition{set: true, at: artifactRowPositionTime(last, direct), rank: artifact.CatalogRankArtifact, id: last.ArtifactFamily.ID}
	}
}

// scanArtifactGroups returns up to need root groups after a position. SQL applies
// the scope and ASCII content filters to skip non-matching trees, and Go verifies
// the exact visible tree match (and handles Unicode case folding).
func scanArtifactGroups(ctx context.Context, q *db.Queries, owner userid.UserID, filter parsedArtifactFilter, view artifactGroupView, position artifactListPosition, need int) ([]catalogRow, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errArtifactAccess
	}
	batchSize := need
	if filter.unicodeFilterInGo {
		batchSize = catalogScanBatch
	}
	params := db.ListRootArtifactGroupsParams{
		OwnerUserID: ownerID, IncludeHidden: filter.includeHidden, ExcludeArchived: filter.excludeArchived,
		EnforceScope: filter.enforceScope, FilterAgents: filter.filterAgents, FilterWorkingDirs: filter.filterWorkingDirs,
		FilterArtifactIds: filter.filterArtifactIDs, FilterGroupIds: filter.filterGroupIDs,
		AgentIdsJson: filter.agentIDsJSON, WorkingDirsJson: filter.workingDirsJSON,
		ArtifactIdsJson: filter.artifactIDsJSON, GroupIdsJson: filter.groupIDsJSON,
		FilterKinds: filter.filterKinds, KindsJson: filter.kindsJSON,
		SourcePath: filter.sourcePath, QueryLower: filter.sqlQueryLower,
		HasCursor: position.hasCursor(), CursorUpdatedAt: position.at, CursorGroupID: position.idFor(artifact.CatalogRankGroup),
		PageSize: int64(batchSize),
	}
	var rows []catalogRow
	for {
		groups, err := q.ListRootArtifactGroups(ctx, params)
		if err != nil {
			return nil, err
		}
		rootIDs := make([]string, len(groups))
		for i, group := range groups {
			rootIDs[i] = group.ID
		}
		forest, err := loadArtifactGroupForest(ctx, q, owner, rootIDs, view, "")
		if err != nil {
			return nil, err
		}
		for _, group := range groups {
			node := forest[group.ID]
			if node == nil {
				continue
			}
			matches, matched := filter.matchGroup(node, false)
			if !matched {
				continue
			}
			rows = append(rows, catalogRow{
				position: artifactListPosition{set: true, at: group.UpdatedAt, rank: artifact.CatalogRankGroup, id: group.ID},
				group:    node, matches: matches,
			})
			if len(rows) >= need {
				return rows, nil
			}
		}
		if len(groups) < batchSize {
			return rows, nil
		}
		last := groups[len(groups)-1]
		batchSize = min(batchSize*2, catalogScanBatch)
		params.HasCursor, params.CursorUpdatedAt, params.CursorGroupID, params.PageSize = 1, last.UpdatedAt, last.ID, int64(batchSize)
	}
}

func (f parsedArtifactFilter) filtersContent() bool {
	return f.queryLower != "" || f.filtersArtifacts()
}

// filtersArtifacts tells that the filter tests a property that only an artifact has.
func (f parsedArtifactFilter) filtersArtifacts() bool {
	return f.filterKinds == 1 || f.sourcePath != ""
}

// matchGroup returns a copy of the group that holds only what matches, and whether
// anything does. The text of a group matches the group itself. Together with a
// filter for artifacts, the text of a group also selects the artifacts below it, so
// "checkout" with the kind image finds the images of the group "Checkout".
func (f parsedArtifactFilter) matchGroup(node *artifactGroupNode, ancestorMatches bool) (*artifactGroupNode, bool) {
	if !f.filtersContent() {
		return nil, true
	}
	textMatches := f.queryLower != "" && (f.containsQuery(node.group.Title, node.group.Summary, baseName(node.group.RelativePath)) || f.isSearchMatchedGroup(node.group.ID))
	matched := &artifactGroupNode{group: node.group, authorArchived: node.authorArchived, whole: node}
	inherited := (ancestorMatches || textMatches) && f.filtersArtifacts()
	for _, row := range node.artifacts {
		if f.matchArtifact(row, inherited) {
			matched.artifacts = append(matched.artifacts, row)
		}
	}
	for _, child := range node.groups {
		if match, ok := f.matchGroup(child, ancestorMatches || textMatches); ok {
			matched.groups = append(matched.groups, match)
		}
	}
	return matched, len(matched.artifacts) > 0 || len(matched.groups) > 0 || (textMatches && !f.filtersArtifacts())
}

func (f parsedArtifactFilter) matchArtifact(row db.ListArtifactFamiliesRow, inheritsText bool) bool {
	projected := f.excludeArchived == 1
	if f.filterKinds == 1 && !slices.Contains(f.kinds, row.Kind) {
		return false
	}
	if f.sourcePath != "" {
		sourcePath := row.ArtifactFamily.SourcePath
		if projected {
			sourcePath = row.ArtifactRevision.SourcePath
		}
		if sourcePath != f.sourcePath {
			return false
		}
	}
	return f.queryLower == "" || inheritsText || matchesArtifactQuery(row, f.queryLower, projected) ||
		f.containsQuery(baseName(row.ArtifactFamily.GroupRelativePath)) ||
		f.isSearchMatchedArtifact(row.ArtifactFamily.ID)
}

func (f parsedArtifactFilter) isSearchMatchedArtifact(artifactID string) bool {
	_, ok := f.searchMatchedArtifacts[artifactID]
	return ok
}

func (f parsedArtifactFilter) isSearchMatchedGroup(groupID string) bool {
	_, ok := f.searchMatchedGroups[groupID]
	return ok
}

func (f parsedArtifactFilter) containsQuery(texts ...string) bool {
	return slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(strings.ToLower(text), f.queryLower) })
}

// baseName returns the last segment of a group path, and "" for the root group.
func baseName(groupPath string) string {
	if groupPath == "" {
		return ""
	}
	return path.Base(groupPath)
}

// listArtifactCatalog lists artifacts and/or root groups as requested by mode:
//   - ARTIFACTS_ONLY: all artifacts (including grouped ones), omitting groups.
//   - ALL: standalone artifacts and root groups together (grouped artifacts appear only below their group).
//   - GROUPS_ONLY: root groups only, omitting standalone artifacts.
func (svc *Service) listArtifactCatalog(ctx context.Context, q *db.Queries, owner userid.UserID, filter parsedArtifactFilter, position artifactListPosition, limit int, budget int64, mode leapmuxv1.ArtifactListMode) (*leapmuxv1.ListArtifactsResponse, error) {
	view := artifactGroupView{direct: filter.excludeArchived == 0, includeHidden: filter.includeHidden == 1}
	// Read one row more than the page of each rank. The merge then knows whether
	// another page follows.
	var families []db.ListArtifactFamiliesRow
	if mode != leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_GROUPS_ONLY {
		topLevelOnly := mode == leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ALL
		var err error
		families, err = scanArtifactFamilies(ctx, q, owner, filter, topLevelOnly, position, limit+1)
		if err != nil {
			return nil, err
		}
	}
	var rows []catalogRow
	if mode != leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ARTIFACTS_ONLY {
		var err error
		rows, err = scanArtifactGroups(ctx, q, owner, filter, view, position, limit+1)
		if err != nil {
			return nil, err
		}
	}
	for i := range families {
		family := families[i].ArtifactFamily
		rows = append(rows, catalogRow{
			position: artifactListPosition{set: true, at: artifactRowPositionTime(families[i], view.direct), rank: artifact.CatalogRankArtifact, id: family.ID},
			artifact: &families[i],
		})
	}
	slices.SortFunc(rows, func(a, b catalogRow) int {
		if a.before(b) {
			return -1
		}
		if b.before(a) {
			return 1
		}
		return 0
	})
	page := rows[:min(len(rows), limit)]
	presenter, err := newCatalogPresenter(ctx, q, owner, view, page)
	if err != nil {
		return nil, err
	}

	response := &leapmuxv1.ListArtifactsResponse{}
	remaining := budget - listCursorReserve
	for i, row := range page {
		entry := presenter.entry(row, func(entry *leapmuxv1.ArtifactCatalogEntry) bool {
			return encodedEntrySize(entry) <= remaining
		}, i == 0)
		size := encodedEntrySize(entry)
		if size > remaining {
			break
		}
		response.Entries = append(response.Entries, entry)
		remaining -= size
	}
	if len(response.Entries) < len(rows) {
		if len(response.Entries) == 0 {
			return nil, &rpcStatusError{code: codes.ResourceExhausted, message: "channel has insufficient space for artifact listing"}
		}
		response.NextCursor = encodeArtifactListCursor(page[len(response.Entries)-1].position)
	}
	return response, nil
}

func encodedEntrySize(entry *leapmuxv1.ArtifactCatalogEntry) int64 {
	return int64(protowire.SizeTag(1) + protowire.SizeBytes(proto.Size(entry)))
}

type catalogPresenter struct {
	groups          *artifactGroupPresenter
	artifactOrigins map[string]*leapmuxv1.ArtifactOrigin
	direct          bool
}

func newCatalogPresenter(ctx context.Context, q *db.Queries, owner userid.UserID, view artifactGroupView, page []catalogRow) (*catalogPresenter, error) {
	var nodes []*artifactGroupNode
	var revisionIDs []string
	for _, row := range page {
		if row.artifact != nil {
			revisionIDs = append(revisionIDs, row.artifact.ArtifactRevision.ID)
			continue
		}
		// The page shows the root group and the matches, so it needs no origin of
		// any other entry.
		nodes = append(nodes, &artifactGroupNode{group: row.group.group})
		if row.matches != nil {
			nodes = append(nodes, row.matches)
		}
	}
	origins, err := batchArtifactOrigins(ctx, q, owner, revisionIDs, artifactLibrarySource(), view.direct)
	if err != nil {
		return nil, err
	}
	groups, err := newArtifactGroupPresenter(ctx, q, owner, view, artifactGroupLibrarySource(), nodes...)
	if err != nil {
		return nil, err
	}
	return &catalogPresenter{groups: groups, artifactOrigins: origins, direct: view.direct}, nil
}

// entry describes one row. The matches of the first row of a page shrink until the
// row fits, because a later page would not have more space for it. The matches of
// any other row stay complete, and the row moves to the next page instead.
func (p *catalogPresenter) entry(row catalogRow, fits func(*leapmuxv1.ArtifactCatalogEntry) bool, first bool) *leapmuxv1.ArtifactCatalogEntry {
	if row.artifact != nil {
		return &leapmuxv1.ArtifactCatalogEntry{Item: &leapmuxv1.ArtifactCatalogEntry_Artifact{
			Artifact: artifactSummary(*row.artifact, p.direct, artifactLibrarySource(), p.artifactOrigins[row.artifact.ArtifactRevision.ID]),
		}}
	}
	entry := &leapmuxv1.ArtifactCatalogEntry{Item: &leapmuxv1.ArtifactCatalogEntry_Group{Group: p.groups.summary(row.group)}}
	if row.matches == nil {
		return entry
	}
	depth := row.matches.height()
	entry.MatchingNodes = p.groups.children(row.matches, depth)
	if first && !fits(entry) {
		entry.MatchingNodesTruncated = true
		p.groups.fitNodes(row.matches, depth, &entry.MatchingNodes, func() bool { return fits(entry) }, nil)
	}
	return entry
}
