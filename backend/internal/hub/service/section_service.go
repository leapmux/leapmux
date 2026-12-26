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

	filterByPrefix := strings.TrimSpace(req.GetIdPrefix()) != ""
	var userSections []store.WorkspaceSection
	if filterByPrefix {
		userSections, err = s.store.WorkspaceSections().ListByIDPrefix(ctx, user.ID, req.GetIdPrefix())
	} else {
		userSections, err = s.store.WorkspaceSections().ListByUserID(ctx, user.ID)
	}
	if err != nil {
		return nil, storeConnectError(err, "list sections")
	}
	if filterByPrefix && len(userSections) == 0 {
		return &leapmuxv1.ListSectionsResponse{}, nil
	}

	// CreateUser seeds the default sections in the same transaction as the user
	// row, so a freshly created account already has them. Existing accounts
	// created before a new built-in section was introduced are backfilled here
	// idempotently: idx_workspace_sections_user_default_type prevents duplicate
	// default sections under concurrent calls, and steady-state reads perform
	// zero writes.
	if !filterByPrefix {
		backfilled, err := sections.EnsureDefaults(ctx, s.store, user.ID, userSections)
		if err != nil {
			return nil, storeConnectError(err, "ensure default sections")
		}
		if backfilled {
			userSections, err = s.store.WorkspaceSections().ListByUserID(ctx, user.ID)
			if err != nil {
				return nil, storeConnectError(err, "list sections")
			}
		}
	}

	items, err := s.store.WorkspaceSectionItems().ListByUser(ctx, user.ID)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	var matchedSectionIDs map[string]struct{}
	if filterByPrefix {
		matchedSectionIDs = make(map[string]struct{}, len(userSections))
		for _, sec := range userSections {
			matchedSectionIDs[sec.ID] = struct{}{}
		}
	}

	protoSections := make([]*leapmuxv1.Section, len(userSections))
	for i, sec := range userSections {
		protoSections[i] = sectionToProto(sec)
	}

	protoItems := make([]*leapmuxv1.SectionItem, 0, len(items))
	for _, item := range items {
		if matchedSectionIDs != nil {
			if _, ok := matchedSectionIDs[item.SectionID]; !ok {
				continue
			}
		}
		protoItems = append(protoItems, &leapmuxv1.SectionItem{
			WorkspaceId: item.WorkspaceID,
			SectionId:   item.SectionID,
			Position:    item.Position,
		})
	}

	return &leapmuxv1.ListSectionsResponse{
		Sections: protoSections,
		Items:    protoItems,
	}, nil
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
