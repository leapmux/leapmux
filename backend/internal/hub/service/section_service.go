package service

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/sections"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// SectionService implements the SectionServiceHandler interface.
type SectionService struct {
	store       store.Store
	broadcaster syncbus.SyncBroadcaster
}

// NewSectionService creates a new SectionService.
func NewSectionService(st store.Store) *SectionService {
	return &SectionService{store: st}
}

// WithBroadcaster attaches a post-commit sync broadcaster to the service.
func (s *SectionService) WithBroadcaster(b syncbus.SyncBroadcaster) *SectionService {
	s.broadcaster = b
	return s
}

func (s *SectionService) ListSections(
	ctx context.Context,
	req *leapmuxv1.ListSectionsRequest,
) (*leapmuxv1.ListSectionsResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	prefix := req.GetIdPrefix()
	var result *leapmuxv1.ListSectionsResponse
	for attempt := range 2 {
		var missing []store.WorkspaceSection
		var needsDefaults bool
		err := s.store.RunInTransaction(ctx, func(tx store.Store) error {
			rev, err := tx.UserSync().EnsureAndLockRev(ctx, user.ID)
			if err != nil {
				return err
			}
			if strings.TrimSpace(prefix) != "" {
				result, err = listSectionsByPrefix(ctx, tx, user.ID, prefix, rev)
				return err
			}
			delta, rows, err := readSectionsDeltaFromTx(ctx, tx, user, nil, rev)
			if err != nil {
				return err
			}
			needsDefaults = attempt == 0 && sections.NeedsDefaults(rows)
			if needsDefaults {
				missing = rows
				return nil
			}
			result = &leapmuxv1.ListSectionsResponse{Rev: rev, Sections: delta.Sections, Items: delta.Items}
			return nil
		})
		if err != nil {
			return nil, storeConnectError(err, "list sections")
		}
		if !needsDefaults {
			break
		}
		if _, err := sections.EnsureDefaults(ctx, s.store, user.ID, missing); err != nil {
			return nil, storeConnectError(err, "ensure default sections")
		}
	}
	return result, nil
}

func listSectionsByPrefix(ctx context.Context, tx store.Store, owner userid.UserID, prefix string, rev uint64) (*leapmuxv1.ListSectionsResponse, error) {
	rows, err := tx.WorkspaceSections().ListByIDPrefix(ctx, owner, prefix)
	if err != nil {
		return nil, err
	}
	result := &leapmuxv1.ListSectionsResponse{Rev: rev}
	if len(rows) == 0 {
		return result, nil
	}
	matched := make(map[string]bool, len(rows))
	for _, row := range rows {
		matched[row.ID] = true
		result.Sections = append(result.Sections, sectionToProto(row))
	}
	items, err := tx.WorkspaceSectionItems().ListByUser(ctx, owner)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if matched[item.SectionID] {
			result.Items = append(result.Items, sectionItemToProto(item))
		}
	}
	return result, nil
}

func sectionItemToProto(item store.WorkspaceSectionItem) *leapmuxv1.SectionItem {
	return &leapmuxv1.SectionItem{WorkspaceId: item.WorkspaceID, SectionId: item.SectionID, Position: item.Position, ArchivedLayoutRev: item.ArchivedLayoutRev}
}

func sectionToProto(sec store.WorkspaceSection) *leapmuxv1.Section {
	return &leapmuxv1.Section{
		Id:          sec.ID,
		Name:        sec.Name,
		Position:    sec.Position,
		SectionType: sec.SectionType,
		Sidebar:     sec.Sidebar,
	}
}

// requireWorkspaceSection refuses a section that cannot hold a workspace.
//
// Shared by the sidebar move and the archive move, so a section type added
// later cannot become legal for one of them and refused by the other.
func requireWorkspaceSection(section *store.WorkspaceSection) error {
	switch section.SectionType {
	case leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS,
		leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED:
		return nil
	default:
		return connect.Errorf(connect.CodeInvalidArgument,
			"section %s cannot contain workspaces", section.ID)
	}
}

// Return NotFound for unknown and foreign sections alike. Matches also
// rejects an uninitialized user ID before any change to the sidebar.
func requireOwnedSection(ctx context.Context, st store.Store, userID userid.UserID, sectionID string) (*store.WorkspaceSection, error) {
	section, err := st.WorkspaceSections().GetByID(ctx, sectionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, connect.Errorf(connect.CodeNotFound, "section not found")
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	if !userID.Matches(section.UserID) {
		return nil, connect.Errorf(connect.CodeNotFound, "section not found")
	}
	return section, nil
}

func (s *SectionService) MoveSection(
	ctx context.Context,
	req *leapmuxv1.MoveSectionRequest,
) (*leapmuxv1.MoveSectionResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	sidebar := req.GetSidebar()
	if sidebar != leapmuxv1.Sidebar_SIDEBAR_LEFT && sidebar != leapmuxv1.Sidebar_SIDEBAR_RIGHT {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "sidebar must be LEFT or RIGHT")
	}
	if !lexorank.Valid(req.GetPosition()) {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "position is not a valid rank")
	}
	clientID := req.GetClientId()
	clientSeq := req.GetClientSeq()
	if err := validateSyncClientMeta(clientID, clientSeq); err != nil {
		return nil, err
	}

	if _, err := requireOwnedSection(ctx, s.store, user.ID, req.GetSectionId()); err != nil {
		return nil, err
	}

	var rev uint64
	if err := s.store.RunInTransaction(ctx, func(tx store.Store) error {
		nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, user.ID)
		if err != nil {
			return err
		}
		if err := tx.WorkspaceSections().UpdateSidebarPosition(ctx, store.UpdateWorkspaceSectionSidebarPositionParams{
			Sidebar:  sidebar,
			Position: req.GetPosition(),
			ID:       req.GetSectionId(),
			UserID:   user.ID,
		}); err != nil {
			return err
		}
		if err := upsertSyncClientAck(ctx, tx, user.ID, clientID, clientSeq); err != nil {
			return err
		}
		rev = nextRev
		return nil
	}); err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	publishSync(s.broadcaster, user.ID, syncbus.Notification{
		Rev:     rev,
		Domains: syncbus.DomainSections,
	})

	return &leapmuxv1.MoveSectionResponse{}, nil
}
