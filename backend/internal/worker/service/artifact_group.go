package service

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// artifactGroupPlacement is the position of one artifact in a group tree. The
// zero value is a standalone artifact.
type artifactGroupPlacement struct {
	parentGroupID sql.NullString
	rootGroupID   string
	relativePath  string
	sortOrder     int64
}

// artifactGroupUsage is what the limits of one tree count, with the hidden rows.
type artifactGroupUsage struct {
	subgroups, items, bytes int64
}

func loadArtifactGroupUsage(ctx context.Context, q *db.Queries, owner userid.UserID, rootGroupID string) (artifactGroupUsage, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return artifactGroupUsage{}, errArtifactAccess
	}
	row, err := q.GetArtifactGroupTreeUsage(ctx, db.GetArtifactGroupTreeUsageParams{OwnerUserID: ownerID, RootGroupID: rootGroupID})
	if err != nil {
		return artifactGroupUsage{}, artifactNotFoundOrErr(err)
	}
	return artifactGroupUsage{subgroups: row.SubgroupCount, items: row.ItemCount, bytes: row.TotalBytes}, nil
}

func (u artifactGroupUsage) check() error {
	switch {
	case u.items > contracts.MaxArtifactGroupItems:
		return artifactInvalid(fmt.Sprintf("an artifact group holds at most %d artifacts", contracts.MaxArtifactGroupItems))
	case u.subgroups > contracts.MaxArtifactGroupSubgroups:
		return artifactInvalid(fmt.Sprintf("an artifact group holds at most %d subgroups", contracts.MaxArtifactGroupSubgroups))
	case u.bytes > contracts.MaxArtifactGroupTotalBytes:
		return artifactInvalid(fmt.Sprintf("the newest versions in an artifact group hold at most %d bytes", contracts.MaxArtifactGroupTotalBytes))
	default:
		return nil
	}
}

func loadArtifactGroup(ctx context.Context, q *db.Queries, owner userid.UserID, groupID string) (db.ArtifactGroup, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return db.ArtifactGroup{}, errArtifactAccess
	}
	group, err := q.GetArtifactGroupByID(ctx, db.GetArtifactGroupByIDParams{OwnerUserID: ownerID, ID: groupID})
	return group, artifactNotFoundOrErr(err)
}

// loadWritableArtifactGroup returns a group that the caller can change. The
// owner can change every group. A tab needs one contributor
// that is not archived.
func loadWritableArtifactGroup(ctx context.Context, q *db.Queries, caller channel.Caller, groupID string) (db.ArtifactGroup, error) {
	group, err := loadArtifactGroup(ctx, q, caller.UserID, groupID)
	if err != nil || isDirectArtifactCaller(caller) {
		return group, err
	}
	return group, verifyArtifactGroupNotArchived(ctx, q, caller.UserID, group.ID)
}

// verifyArtifactGroupNotArchived allows a group while the group, or anything
// below it, has an origin that is not archived.
func verifyArtifactGroupNotArchived(ctx context.Context, q *db.Queries, owner userid.UserID, groupID string) error {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return errArtifactAccess
	}
	active, err := q.CountActiveArtifactGroupContributors(ctx, db.CountActiveArtifactGroupContributorsParams{
		OwnerUserID: ownerID, GroupID: groupID,
	})
	if err != nil {
		return artifactNotFoundOrErr(err)
	}
	if active == 0 {
		return errArtifactAccess
	}
	return nil
}

func joinArtifactGroupPath(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "/" + name
}

// artifactGroupSegment is the name of an artifact directly inside a group when the caller
// states none: its file name, or its title when it has no file name.
func artifactGroupSegment(fileName, title string) string {
	return artifact.GroupSegmentFromName(cmp.Or(fileName, title))
}

// checkArtifactGroupPathFree refuses a path that a subgroup or an artifact of the
// tree already uses. A group and an artifact share one set of paths, because an
// archive cannot hold a file and a directory with the same name.
func checkArtifactGroupPathFree(ctx context.Context, q *db.Queries, owner userid.UserID, rootGroupID, path string) error {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return errArtifactAccess
	}
	taken := artifactInvalid(fmt.Sprintf("the group already has an entry at %q", path))
	_, err := q.GetArtifactGroupByRelativePath(ctx, db.GetArtifactGroupByRelativePathParams{
		OwnerUserID: ownerID, RootGroupID: rootGroupID, RelativePath: path,
	})
	if err == nil {
		return taken
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = q.GetArtifactFamilyByRootGroupPath(ctx, db.GetArtifactFamilyByRootGroupPathParams{
		OwnerUserID: ownerID, RootGroupID: rootGroupID, RelativePath: path,
	})
	if err == nil {
		return taken
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

// placeArtifactInGroup reserves the position of one new artifact directly inside
// the requested group and shows every hidden group that contains it.
func (svc *Service) placeArtifactInGroup(
	ctx context.Context, q *db.Queries, caller channel.Caller, prepared preparedArtifactPublication,
) (artifactGroupPlacement, error) {
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return artifactGroupPlacement{}, errArtifactAccess
	}
	parent, err := loadWritableArtifactGroup(ctx, q, caller, prepared.parentGroupID)
	if err != nil {
		return artifactGroupPlacement{}, err
	}
	name := prepared.groupRelativePath
	if name == "" {
		name = artifactGroupSegment(prepared.envelope.FileName, prepared.envelope.Title)
	}
	path := joinArtifactGroupPath(parent.RelativePath, name)
	if err := artifact.ValidateGroupPath(path); err != nil {
		return artifactGroupPlacement{}, err
	}
	if err := checkArtifactGroupPathFree(ctx, q, caller.UserID, parent.RootGroupID, path); err != nil {
		return artifactGroupPlacement{}, err
	}
	usage, err := loadArtifactGroupUsage(ctx, q, caller.UserID, parent.RootGroupID)
	if err != nil {
		return artifactGroupPlacement{}, err
	}
	usage.items++
	usage.bytes += int64(prepared.snapshot.UncompressedSize)
	if err := usage.check(); err != nil {
		return artifactGroupPlacement{}, err
	}
	sortOrder, err := q.NextArtifactGroupSortOrder(ctx, db.NextArtifactGroupSortOrderParams{OwnerUserID: ownerID, GroupID: parent.ID})
	if err != nil {
		return artifactGroupPlacement{}, err
	}
	if err := unhideArtifactGroupsAt(ctx, q, caller.UserID, parent.RootGroupID, path); err != nil {
		return artifactGroupPlacement{}, err
	}
	return artifactGroupPlacement{
		parentGroupID: sql.NullString{String: parent.ID, Valid: true},
		rootGroupID:   parent.RootGroupID,
		relativePath:  path,
		sortOrder:     sortOrder,
	}, nil
}

// unhideArtifactGroupsAt shows the group at path and every group above it.
func unhideArtifactGroupsAt(ctx context.Context, q *db.Queries, owner userid.UserID, rootGroupID, path string) error {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return errArtifactAccess
	}
	return q.UnhideArtifactGroupAncestors(ctx, db.UnhideArtifactGroupAncestorsParams{
		OwnerUserID: ownerID, RootGroupID: rootGroupID, Path: path,
	})
}

// prepareGroupedRevision admits a revision of an artifact that already belongs to
// a group. It checks the size of the tree with the new head in place of the old
// one, and shows every hidden group that contains the artifact.
func prepareGroupedRevision(ctx context.Context, q *db.Queries, owner userid.UserID, family db.ArtifactFamily, oldHeadBytes, newHeadBytes int64) error {
	usage, err := loadArtifactGroupUsage(ctx, q, owner, family.RootGroupID)
	if err != nil {
		return err
	}
	usage.bytes += newHeadBytes - oldHeadBytes
	if err := usage.check(); err != nil {
		return err
	}
	return unhideArtifactGroupsAt(ctx, q, owner, family.RootGroupID, family.GroupRelativePath)
}

func updateArtifactGroupMetadata(ctx context.Context, q *db.Queries, owner userid.UserID, groupID, title, summary string, now sqltime.SQLiteTime) error {
	if err := artifact.ValidateMetadata(title, summary); err != nil {
		return err
	}
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return errArtifactAccess
	}
	updated, err := q.UpdateArtifactGroupMetadata(ctx, db.UpdateArtifactGroupMetadataParams{
		Title: title, Summary: summary, UpdatedAt: now, OwnerUserID: ownerID, ID: groupID,
	})
	if err != nil {
		return err
	}
	if updated == 0 {
		return errArtifactNotFound
	}
	return nil
}

// changeArtifactGroup runs one change of a group row for the owner or for a
// tab, and reports the change after the commit.
func (svc *Service) changeArtifactGroup(ctx context.Context, caller channel.Caller, groupID string, change func(ctx context.Context, q *db.Queries, group db.ArtifactGroup) error) error {
	if !caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE) {
		return errArtifactAccess
	}
	launch := svc.artifactLaunch(caller)
	if _, err := svc.authorizeArtifactCallerIdentity(caller, launch); err != nil {
		return err
	}
	if strings.TrimSpace(groupID) == "" {
		return artifactInvalid("artifact group ID is required")
	}
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	if err := verifyArtifactCallerWorkspace(ctx, q, caller, launch); err != nil {
		return err
	}
	group, err := loadWritableArtifactGroup(ctx, q, caller, groupID)
	if err != nil {
		return err
	}
	if err := change(ctx, q, group); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	svc.PrivateEvents.PublishArtifactRevisionsChanged(caller.UserID, group.RootGroupID)
	return nil
}

// updateArtifactGroup updates the title and/or summary fields present on req.
// Omitted optional fields keep their existing values; an explicit empty summary
// clears the summary.
func (svc *Service) updateArtifactGroup(ctx context.Context, caller channel.Caller, req *leapmuxv1.UpdateArtifactGroupRequest, _ channel.ResponseWriter) (*leapmuxv1.ArtifactGroupSummary, error) {
	if req.Title == nil && req.Summary == nil {
		return nil, artifactInvalid("specify title or summary to update")
	}
	var summary *leapmuxv1.ArtifactGroupSummary
	err := svc.changeArtifactGroup(ctx, caller, req.GetGroupId(), func(ctx context.Context, q *db.Queries, group db.ArtifactGroup) error {
		ownerID, ok := userid.OwnerFilter(caller.UserID)
		if !ok {
			return errArtifactAccess
		}
		title := group.Title
		if req.Title != nil {
			title = req.GetTitle()
		}
		summaryText := group.Summary
		if req.Summary != nil {
			summaryText = req.GetSummary()
		}
		now := sqltime.NewSQLiteTime(svc.Clock.Now())
		if err := updateArtifactGroupMetadata(ctx, q, caller.UserID, group.ID, title, summaryText, now); err != nil {
			return err
		}
		if err := q.BumpArtifactGroupUpdatedAt(ctx, db.BumpArtifactGroupUpdatedAtParams{
			OwnerUserID: ownerID, RootGroupID: group.RootGroupID, Path: group.RelativePath, UpdatedAt: now,
		}); err != nil {
			return err
		}
		view := artifactGroupView{direct: isDirectArtifactCaller(caller)}
		node, err := loadArtifactGroupTree(ctx, q, caller.UserID, group, view)
		if err != nil {
			return err
		}
		presenter, err := newArtifactGroupPresenter(ctx, q, caller.UserID, view, artifactGroupLibrarySource(), node)
		if err != nil {
			return err
		}
		summary = presenter.summary(node)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return summary, nil
}

func (svc *Service) hideArtifactGroup(ctx context.Context, caller channel.Caller, req *leapmuxv1.HideArtifactGroupRequest, _ channel.ResponseWriter) (*leapmuxv1.HideArtifactGroupResponse, error) {
	err := svc.changeArtifactGroup(ctx, caller, req.GetGroupId(), func(ctx context.Context, q *db.Queries, group db.ArtifactGroup) error {
		ownerID, ok := userid.OwnerFilter(caller.UserID)
		if !ok {
			return errArtifactAccess
		}
		now := svc.Clock.Now()
		_, err := q.HideArtifactGroup(ctx, db.HideArtifactGroupParams{
			HiddenFromLibraryAt: sqltime.NewSQLiteNullTime(&now), OwnerUserID: ownerID, ID: group.ID,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.HideArtifactGroupResponse{}, nil
}

func (svc *Service) unhideArtifactGroup(ctx context.Context, caller channel.Caller, req *leapmuxv1.UnhideArtifactGroupRequest, _ channel.ResponseWriter) (*leapmuxv1.UnhideArtifactGroupResponse, error) {
	err := svc.changeArtifactGroup(ctx, caller, req.GetGroupId(), func(ctx context.Context, q *db.Queries, group db.ArtifactGroup) error {
		ownerID, ok := userid.OwnerFilter(caller.UserID)
		if !ok {
			return errArtifactAccess
		}
		_, err := q.UnhideArtifactGroup(ctx, db.UnhideArtifactGroupParams{OwnerUserID: ownerID, ID: group.ID})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.UnhideArtifactGroupResponse{}, nil
}
