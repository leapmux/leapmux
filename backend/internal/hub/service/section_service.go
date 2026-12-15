package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/sections"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/util/validate"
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

func (s *SectionService) CreateSection(
	ctx context.Context,
	req *leapmuxv1.CreateSectionRequest,
) (*leapmuxv1.CreateSectionResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	name, err := validate.SanitizeName(req.GetName())
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, fmt.Errorf("name: %w", err))
	}

	// The same rule MoveSection applies, so a section cannot be created into a
	// sidebar it could not then be moved to.
	sidebar := req.GetSidebar()
	if sidebar != leapmuxv1.Sidebar_SIDEBAR_LEFT && sidebar != leapmuxv1.Sidebar_SIDEBAR_RIGHT {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "sidebar must be LEFT or RIGHT")
	}
	clientID := req.GetClientId()
	clientSeq := req.GetClientSeq()
	if err := validateSyncClientMeta(clientID, clientSeq); err != nil {
		return nil, err
	}

	sectionID := id.Generate()
	var position string
	var rev uint64
	if err := s.store.RunInTransaction(ctx, func(tx store.Store) error {
		nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, user.ID)
		if err != nil {
			return err
		}
		sections, err := tx.WorkspaceSections().ListByUserID(ctx, user.ID)
		if err != nil {
			return err
		}
		pos := nextSectionPosition(sections, sidebar)
		if err := tx.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID:          sectionID,
			UserID:      user.ID,
			Name:        name,
			Position:    pos,
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM,
			Sidebar:     sidebar,
		}); err != nil {
			return err
		}
		if err := upsertSyncClientAck(ctx, tx, user.ID, clientID, clientSeq); err != nil {
			return err
		}
		position = pos
		rev = nextRev
		return nil
	}); err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	publishSync(s.broadcaster, user.ID, syncbus.Notification{
		Rev:             rev,
		Domains:         syncbus.DomainSections,
		OriginClientID:  clientID,
		OriginClientSeq: clientSeq,
	})

	// The whole row, because the SERVER computed the position. A client that
	// got only the id would have to re-derive the lexorank rule to place the
	// section in its own list, which is a second source of truth for the order.
	return &leapmuxv1.CreateSectionResponse{
		Section: sectionToProto(store.WorkspaceSection{
			ID:          sectionID,
			Name:        name,
			Position:    position,
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM,
			Sidebar:     sidebar,
		}),
	}, nil
}

func (s *SectionService) RenameSection(
	ctx context.Context,
	req *leapmuxv1.RenameSectionRequest,
) (*leapmuxv1.RenameSectionResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	name, err := validate.SanitizeName(req.GetName())
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, fmt.Errorf("name: %w", err))
	}
	clientID := req.GetClientId()
	clientSeq := req.GetClientSeq()
	if err := validateSyncClientMeta(clientID, clientSeq); err != nil {
		return nil, err
	}

	// Diagnose the two refusals apart BEFORE the write. The query carries its
	// own `section_type = custom` filter, so a built-in came back as rows == 0
	// and the handler could only answer "not found or not a custom section" --
	// a message that admits it cannot tell the caller which. A section deleted
	// in the window between the pre-flight read and the transaction still lands
	// on the rows == 0 rollback branch below.
	if err := s.requireCustomSection(ctx, user.ID, req.GetSectionId(), "rename"); err != nil {
		return nil, err
	}

	var notFound bool
	var rev uint64
	if err := s.store.RunInTransaction(ctx, func(tx store.Store) error {
		nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, user.ID)
		if err != nil {
			return err
		}
		rows, err := tx.WorkspaceSections().Rename(ctx, store.RenameWorkspaceSectionParams{
			Name:   name,
			ID:     req.GetSectionId(),
			UserID: user.ID,
		})
		if err != nil {
			return err
		}
		if rows == 0 {
			notFound = true
			return errSectionDeleteRollback
		}
		if err := upsertSyncClientAck(ctx, tx, user.ID, clientID, clientSeq); err != nil {
			return err
		}
		rev = nextRev
		return nil
	}); err != nil {
		if notFound {
			return nil, connect.Errorf(connect.CodeNotFound, "section not found")
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	publishSync(s.broadcaster, user.ID, syncbus.Notification{
		Rev:             rev,
		Domains:         syncbus.DomainSections,
		OriginClientID:  clientID,
		OriginClientSeq: clientSeq,
	})

	return &leapmuxv1.RenameSectionResponse{}, nil
}

func (s *SectionService) DeleteSection(
	ctx context.Context,
	req *leapmuxv1.DeleteSectionRequest,
) (*leapmuxv1.DeleteSectionResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	sectionID := req.GetSectionId()
	clientID := req.GetClientId()
	clientSeq := req.GetClientSeq()
	if err := validateSyncClientMeta(clientID, clientSeq); err != nil {
		return nil, err
	}

	// Same pre-flight as RenameSection: separate "gone" from "built-in" while
	// the answer is still available. Inside the transaction the delete's own
	// `section_type = custom` filter collapses both into rows == 0.
	if err := s.requireCustomSection(ctx, user.ID, sectionID, "delete"); err != nil {
		return nil, err
	}

	// The whole move-then-delete sequence runs in one transaction: the
	// previous code looped N `Set` calls and then a `Delete` outside
	// any transaction, so a mid-loop failure (ctx cancel, DB blip)
	// left items split between the doomed section and "In progress"
	// with the row itself still around. The single bulk UPDATE this
	// loop replaced was implicitly atomic at SQL level; rebuilding
	// atomicity at the application boundary restores the same
	// invariant while keeping the per-item lexorank stamping that
	// avoids position collisions.
	var notFound bool
	var rev uint64
	if err := s.store.RunInTransaction(ctx, func(tx store.Store) error {
		nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, user.ID)
		if err != nil {
			return err
		}
		// Find the "In progress" section to move orphaned workspaces there.
		sections, err := tx.WorkspaceSections().ListByUserID(ctx, user.ID)
		if err != nil {
			return err
		}

		inProgressID := findSectionOfType(sections, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS)
		if inProgressID == "" {
			return fmt.Errorf("in_progress section not found")
		}

		// Move items from the deleted section into "In progress",
		// reassigning positions so the relocated items APPEND past
		// the existing in_progress items. A blind bulk UPDATE
		// preserving each item's old position would collide with
		// in_progress items at the same lexorank value
		// (lexorank.First() always returns "n", so any two
		// "first into a section" items both hold position "n"). The
		// collision then bubbles up as the sidebar shuffling
		// workspaces on every refresh -- items in tie come back in
		// planner-defined order. Iterating in stable order and
		// stamping fresh `After(lastPos)` ranks keeps the relative
		// ordering of the moved items intact while guaranteeing
		// uniqueness against the destination's existing ranks.
		allItems, err := tx.WorkspaceSectionItems().ListByUser(ctx, user.ID)
		if err != nil {
			return err
		}
		// Find the highest position currently in in_progress so we
		// can extend past it.
		lastInProgressPos := lastPositionInSection(allItems, inProgressID)
		// Walk source items in the same sort order so the relocated
		// block keeps its original relative order in the destination.
		for _, item := range allItems {
			if item.SectionID != sectionID {
				continue
			}
			newPos := lexorank.After(lastInProgressPos)
			if err := tx.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
				UserID:      user.ID,
				WorkspaceID: item.WorkspaceID,
				SectionID:   inProgressID,
				Position:    newPos,
			}); err != nil {
				return err
			}
			lastInProgressPos = newPos
		}

		// Verify the section is empty after moving items (race
		// protection). HasItemsBySection runs inside the same tx so
		// a sibling SetWorkspaceSectionItem committed between the
		// loop and this check can't slip past the guard.
		hasItems, err := tx.WorkspaceSectionItems().HasItemsBySection(ctx, sectionID)
		if err != nil {
			return err
		}
		if hasItems {
			return store.ErrSectionNotEmpty
		}

		rows, err := tx.WorkspaceSections().Delete(ctx, store.DeleteWorkspaceSectionParams{
			ID:     sectionID,
			UserID: user.ID,
		})
		if err != nil {
			return err
		}
		if rows == 0 {
			notFound = true
			// Roll back so we don't commit the orphan moves against
			// a phantom delete. The outer handler maps notFound to
			// CodeNotFound.
			return errSectionDeleteRollback
		}
		if err := upsertSyncClientAck(ctx, tx, user.ID, clientID, clientSeq); err != nil {
			return err
		}
		rev = nextRev
		return nil
	}); err != nil {
		if notFound {
			return nil, connect.Errorf(connect.CodeNotFound, "section not found")
		}
		if errors.Is(err, store.ErrSectionNotEmpty) {
			return nil, wrappedConnectError(connect.CodeFailedPrecondition, store.ErrSectionNotEmpty)
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	publishSync(s.broadcaster, user.ID, syncbus.Notification{
		Rev:             rev,
		Domains:         syncbus.DomainSections,
		OriginClientID:  clientID,
		OriginClientSeq: clientSeq,
	})

	return &leapmuxv1.DeleteSectionResponse{}, nil
}

// errSectionDeleteRollback is a sentinel used only inside DeleteSection
// to roll back the surrounding transaction when the target section row
// doesn't exist. The handler swallows it and re-maps to CodeNotFound;
// callers will never see this value.
var errSectionDeleteRollback = errors.New("section delete: roll back to surface NotFound")

// requireOwnedSection loads a workspace_sections row by id and verifies
// it belongs to the caller. Returns the section on success, or a
// pre-coded *connect.Error suitable for direct `return nil, err` from
// the RPC handler. Non-owner hits masquerade as CodeNotFound by design
// — disclosing "exists but not yours" would leak section ids to
// unrelated users. Both MoveSection and MoveWorkspace need the same
// existence + ownership gate, and an earlier duplicate-by-hand copy
// risked one side diverging on the auth contract (e.g. one branch
// switching to CodePermissionDenied without the other).
// It takes a userid.UserID rather than a string and compares through Matches --
// the same mechanism loadOwnedWorkspaceOr403 uses -- so this, the package's
// OTHER resource-ownership predicate, cannot fail open by matching a blank
// workspace_sections.user_id against a caller whose id never got populated.
// sectionToProto projects one stored section onto the wire.
//
// ONE mapping for every handler that answers with a Section, so a new field
// cannot reach ListSections and miss CreateSection.
func sectionToProto(sec store.WorkspaceSection) *leapmuxv1.Section {
	return &leapmuxv1.Section{
		Id:          sec.ID,
		Name:        sec.Name,
		Position:    sec.Position,
		SectionType: sec.SectionType,
		Sidebar:     sec.Sidebar,
	}
}

// nextSectionPosition gives a new custom section its place on `sidebar`.
//
// The rule is one rule: a custom section lands directly above "Archived", and
// at the end when that sidebar holds no Archived row. `sections` arrives in
// (sidebar, position) order from ListByUserID, so the row before Archived is
// simply the previous row of the same sidebar.
//
// It reads the ORDER rather than reconstructing it from section types, because
// MoveSection writes any position a client asks for. The earlier code kept the
// last CUSTOM position and the Archived position and called lexorank.Mid on the
// pair, which breaks as soon as a user drags a section past another: a custom
// section below Archived made the pair descending, and lexorank.between
// documents that it takes an ascending pair. A descending pair also produced a
// rank equal to the second argument, which collides with a live section.
//
// Every empty-string case falls out of lexorank.Mid's own semantics, so this
// needs no special case: Mid("", archived) heads the sidebar, Mid(prev, "")
// appends past prev, and Mid("", "") answers First() for an empty sidebar.
func nextSectionPosition(sections []store.WorkspaceSection, sidebar leapmuxv1.Sidebar) string {
	var prev string
	for _, sec := range sections {
		if sec.Sidebar != sidebar {
			continue
		}
		if sec.SectionType == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED {
			return lexorank.Mid(prev, sec.Position)
		}
		prev = sec.Position
	}
	return lexorank.Mid(prev, "")
}

// requireWorkspaceSection refuses a section that cannot hold a workspace.
//
// Shared by the sidebar move and the archive move, so a section type added
// later cannot become legal for one of them and refused by the other.
func requireWorkspaceSection(section *store.WorkspaceSection) error {
	switch section.SectionType {
	case leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM,
		leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS,
		leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED:
		return nil
	default:
		return connect.Errorf(connect.CodeInvalidArgument,
			"section %s cannot contain workspaces", section.ID)
	}
}

// findSectionOfType returns the id of the user's section of this type, or ""
// when they have none. Only a BUILT-IN type answers usefully: a user holds at
// most one of each, while CUSTOM sections repeat.
func findSectionOfType(sections []store.WorkspaceSection, sectionType leapmuxv1.SectionType) string {
	for _, section := range sections {
		if section.SectionType == sectionType {
			return section.ID
		}
	}
	return ""
}

// lastPositionInSection returns the greatest lexorank currently held in
// sectionID, or "" when the section is empty. Pair it with lexorank.After to
// append past everything already there.
//
// It depends on the ORDER its argument arrives in:
// WorkspaceSectionItems().ListByUser orders by (ws.position, wsi.position,
// wsi.workspace_id), so one section's rows are contiguous and the last one this
// loop sees holds the greatest position within it. A caller that sorts the
// slice differently must not use this function.
//
// Two callers share it -- DeleteSection's relocation and the archive move --
// because both append into a built-in section, and a second hand-written scan
// is where the two would drift.
func lastPositionInSection(items []store.WorkspaceSectionItem, sectionID string) string {
	last := ""
	for _, item := range items {
		if item.SectionID == sectionID {
			last = item.Position
		}
	}
	return last
}

func (s *SectionService) requireOwnedSection(ctx context.Context, userID userid.UserID, sectionID string) (*store.WorkspaceSection, error) {
	return requireOwnedSection(ctx, s.store, userID, sectionID)
}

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

// requireCustomSection refuses a section that is missing, not the caller's, or
// built-in.
//
// Rename and Delete apply to CUSTOM sections only, and both store queries carry
// that rule as their own `section_type = custom` filter -- which is what keeps
// the invariant true for any caller. What the filter cannot do is SAY which
// rule refused: a built-in and a missing row both come back as zero rows, so
// the handler answered NotFound for both and its own message admitted it
// ("not found or not a custom section").
//
// FailedPrecondition for the built-in, because the section exists, the caller
// owns it, and its STATE forbids the operation -- the same code the sibling
// archived-workspace guard uses, so two near-identical state rules answer with
// one code rather than two.
//
// `verb` states the refused operation in the message, so a client that logs the
// error alone still knows what was refused.
func (s *SectionService) requireCustomSection(
	ctx context.Context, userID userid.UserID, sectionID, verb string,
) error {
	section, err := s.requireOwnedSection(ctx, userID, sectionID)
	if err != nil {
		return err
	}
	if section.SectionType != leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM {
		return connect.Errorf(
			connect.CodeFailedPrecondition,
			"cannot %s a built-in section", verb,
		)
	}
	return nil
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
	clientID := req.GetClientId()
	clientSeq := req.GetClientSeq()
	if err := validateSyncClientMeta(clientID, clientSeq); err != nil {
		return nil, err
	}

	if _, err := s.requireOwnedSection(ctx, user.ID, req.GetSectionId()); err != nil {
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
		Rev:             rev,
		Domains:         syncbus.DomainSections,
		OriginClientID:  clientID,
		OriginClientSeq: clientSeq,
	})

	return &leapmuxv1.MoveSectionResponse{}, nil
}
