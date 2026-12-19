package sqlite

import (
	"context"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/sqlite/generated/db"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type workspaceSectionItemStore struct {
	conn *sqliteConn
}

var _ store.WorkspaceSectionItemStore = (*workspaceSectionItemStore)(nil)

func (s *workspaceSectionItemStore) Set(ctx context.Context, p store.SetWorkspaceSectionItemParams) error {
	return s.conn.queryError(s.conn.q.SetWorkspaceSectionItem(ctx, gendb.SetWorkspaceSectionItemParams{
		UserID:      p.UserID.String(),
		WorkspaceID: p.WorkspaceID,
		SectionID:   stringToNull(p.SectionID),
		Position:    p.Position,
	}))
}

func (s *workspaceSectionItemStore) Get(ctx context.Context, p store.GetWorkspaceSectionItemParams) (*store.WorkspaceSectionItem, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return nil, store.ErrNotFound
	}
	item, err := s.conn.q.GetWorkspaceSectionItem(ctx, gendb.GetWorkspaceSectionItemParams{
		UserID:      owner,
		WorkspaceID: p.WorkspaceID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return &store.WorkspaceSectionItem{
		UserID:      item.UserID,
		WorkspaceID: item.WorkspaceID,
		SectionID:   item.SectionID.String,
		Position:    item.Position,
	}, nil
}

func (s *workspaceSectionItemStore) ListByUser(ctx context.Context, userID userid.UserID) ([]store.WorkspaceSectionItem, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return nil, nil
	}
	rows, err := s.conn.q.ListWorkspaceSectionItemsByUser(ctx, owner)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	result := make([]store.WorkspaceSectionItem, len(rows))
	for i, item := range rows {
		result[i] = store.WorkspaceSectionItem{
			UserID:      item.UserID,
			WorkspaceID: item.WorkspaceID,
			SectionID:   item.SectionID.String,
			Position:    item.Position,
		}
	}
	return result, nil
}

func (s *workspaceSectionItemStore) Delete(ctx context.Context, p store.DeleteWorkspaceSectionItemParams) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. This method reports only an error,
		// so returning nil would tell the caller the mutation SUCCEEDED while
		// addressing no row -- the shape a revocation must never have. See
		// userid.OwnerFilter.
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteWorkspaceSectionItem(ctx, gendb.DeleteWorkspaceSectionItemParams{
		UserID:      owner,
		WorkspaceID: p.WorkspaceID,
	}))
}

func (s *workspaceSectionItemStore) DeleteBySection(ctx context.Context, sectionID string) error {
	return s.conn.queryError(s.conn.q.DeleteWorkspaceSectionItemsBySection(ctx, stringToNull(sectionID)))
}

func (s *workspaceSectionItemStore) HasItemsBySection(ctx context.Context, sectionID string) (bool, error) {
	n, err := s.conn.q.HasWorkspaceSectionItemsBySection(ctx, stringToNull(sectionID))
	if err != nil {
		return false, s.conn.queryError(err)
	}
	return n, nil
}

func (s *workspaceSectionItemStore) IsInArchivedSection(ctx context.Context, p store.IsWorkspaceInArchivedSectionParams) (bool, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return false, nil
	}
	ok, err := s.conn.q.IsWorkspaceInArchivedSection(ctx, gendb.IsWorkspaceInArchivedSectionParams{
		UserID:      owner,
		WorkspaceID: p.WorkspaceID,
		// Bound from the enum rather than spelled as a literal in the SQL, so a
		// SectionType renumber propagates instead of silently changing which
		// sections count as archived.
		SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
	})
	return ok, s.conn.queryError(err)
}
