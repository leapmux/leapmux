// Package sections owns the default sidebar sections every user starts with.
//
// It sits below the service layer on purpose. CreateUser writes the defaults
// in the same transaction as the user row via InitDefaults, and ListSections
// calls EnsureDefaults to backfill any built-in section added after a user was
// created. Keeping the definition and both writers here lets the production
// path and test fixtures share one implementation -- the fixtures live in a
// package the service layer imports, so they cannot call back into it.
package sections

import (
	"context"
	"errors"
	"sort"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// defaultSection is one starting section: its name, its type, and the sidebar
// it belongs to.
type defaultSection struct {
	name        string
	sectionType leapmuxv1.SectionType
	sidebar     leapmuxv1.Sidebar
}

// defaults lists the starting sections in the order they appear, per sidebar.
// Adding one is a line here rather than a seventh copy of the Create block in
// InitDefaults -- which is what keeps their UserID, error handling, and id
// generation identical by construction instead of by inspection.
// An ARRAY, not a slice, so len() below stays a constant expression.
var defaults = [...]defaultSection{
	{"Needs attention", leapmuxv1.SectionType_SECTION_TYPE_NEEDS_ATTENTION, leapmuxv1.Sidebar_SIDEBAR_LEFT},
	{"In progress", leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS, leapmuxv1.Sidebar_SIDEBAR_LEFT},
	{"Archived", leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED, leapmuxv1.Sidebar_SIDEBAR_LEFT},
	{"Workers", leapmuxv1.SectionType_SECTION_TYPE_WORKERS, leapmuxv1.Sidebar_SIDEBAR_LEFT},
	{"Files", leapmuxv1.SectionType_SECTION_TYPE_FILES, leapmuxv1.Sidebar_SIDEBAR_RIGHT},
	{"Artifacts", leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS, leapmuxv1.Sidebar_SIDEBAR_RIGHT},
	{"Goals & To-dos", leapmuxv1.SectionType_SECTION_TYPE_TODOS, leapmuxv1.Sidebar_SIDEBAR_RIGHT},
	{"Background tasks", leapmuxv1.SectionType_SECTION_TYPE_BACKGROUND_TASKS, leapmuxv1.Sidebar_SIDEBAR_RIGHT},
}

// Count is how many sections InitDefaults writes. Tests assert against it so a
// new default section does not silently break an expectation that spelled the
// number out.
const Count = len(defaults)

// InitDefaults writes the default sections for one user.
//
// Call it inside the transaction that writes the user row, so a brand-new user
// starts with the full set in one transaction. It takes the store rather than
// a service, because seeding needs nothing else.
func InitDefaults(ctx context.Context, st store.Store, userID userid.UserID) error {
	// Each sidebar is ranked independently, starting at First() and chaining
	// After() down the list -- the same left/right split the literals encoded by
	// hand, now a consequence of the table's order rather than of separately
	// computed variables that had to be paired with the right rows.
	lastPos := map[leapmuxv1.Sidebar]string{}
	for _, section := range defaults {
		position := lexorank.First()
		if prev, ok := lastPos[section.sidebar]; ok {
			position = lexorank.After(prev)
		}
		lastPos[section.sidebar] = position

		if err := st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID:          id.Generate(),
			UserID:      userID,
			Name:        section.name,
			Position:    position,
			SectionType: section.sectionType,
			Sidebar:     section.sidebar,
		}); err != nil {
			return err
		}
	}
	return nil
}

// NeedsDefaults reports whether existing is missing any built-in default
// section or carries a drifted built-in section name. Callers inside a
// read-only transaction can use this pure check to avoid a redundant pre-tx
// ListByUserID on steady-state accounts and only run EnsureDefaults outside
// the transaction when backfill or rename reconciliation is actually needed.
func NeedsDefaults(existing []store.WorkspaceSection) bool {
	present := presentDefaults(existing)
	for _, def := range defaults {
		sec, ok := present[def.sectionType]
		if !ok || sec.Name != def.name {
			return true
		}
	}
	return false
}

func presentDefaults(existing []store.WorkspaceSection) map[leapmuxv1.SectionType]store.WorkspaceSection {
	present := make(map[leapmuxv1.SectionType]store.WorkspaceSection, len(existing))
	for _, sec := range existing {
		if sec.SectionType != leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM {
			present[sec.SectionType] = sec
		}
	}
	return present
}

// EnsureDefaults inserts any built-in default sections missing from existing
// for userID and syncs the name of any existing built-in section whose stored
// label has drifted from defaults. It returns true when at least one default
// section was missing or had a stale name.
//
// Call it outside a transaction: each Create is independent so a concurrent
// duplicate hits idx_workspace_sections_user_default_type, returns
// store.ErrConflict, and is ignored without aborting a Postgres transaction.
// When every default section already exists with its canonical name,
// EnsureDefaults writes nothing and returns (false, nil).
func EnsureDefaults(
	ctx context.Context,
	st store.Store,
	userID userid.UserID,
	existing []store.WorkspaceSection,
) (bool, error) {
	present := presentDefaults(existing)
	if !NeedsDefaults(existing) {
		return false, nil
	}

	positionsBySidebar := make(map[leapmuxv1.Sidebar][]string, 2)
	for _, sec := range existing {
		positionsBySidebar[sec.Sidebar] = append(positionsBySidebar[sec.Sidebar], sec.Position)
	}
	for sb := range positionsBySidebar {
		sort.Strings(positionsBySidebar[sb])
	}

	for i, def := range defaults {
		if sec, ok := present[def.sectionType]; ok {
			if sec.Name != def.name {
				if err := st.WorkspaceSections().UpdateDefaultName(ctx, store.RenameWorkspaceSectionParams{
					ID:     sec.ID,
					UserID: userID,
					Name:   def.name,
				}); err != nil {
					return false, err
				}
			}
			continue
		}

		position := backfillPosition(def.sidebar, i, present, positionsBySidebar[def.sidebar])
		if err := st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID:          id.Generate(),
			UserID:      userID,
			Name:        def.name,
			Position:    position,
			SectionType: def.sectionType,
			Sidebar:     def.sidebar,
		}); err != nil && !errors.Is(err, store.ErrConflict) {
			return false, err
		}

		present[def.sectionType] = store.WorkspaceSection{
			SectionType: def.sectionType,
			Sidebar:     def.sidebar,
			Position:    position,
		}
		positionsBySidebar[def.sidebar] = insertSorted(positionsBySidebar[def.sidebar], position)
	}

	return true, nil
}

// backfillPosition chooses a non-colliding lexorank on sidebar for defaults[idx].
// It anchors after the nearest preceding default still on sidebar, or before the
// nearest following default still on sidebar, or appends to sidebar when neither
// anchor exists.
func backfillPosition(
	sidebar leapmuxv1.Sidebar,
	idx int,
	present map[leapmuxv1.SectionType]store.WorkspaceSection,
	sortedPositions []string,
) string {
	var prevPos string
	for j := idx - 1; j >= 0; j-- {
		if defaults[j].sidebar != sidebar {
			continue
		}
		if sec, ok := present[defaults[j].sectionType]; ok && sec.Sidebar == sidebar {
			prevPos = sec.Position
			break
		}
	}
	if prevPos != "" {
		// Narrow to the smallest existing position strictly after prevPos so
		// the new rank never collides with a custom or reordered section.
		var upper string
		for _, pos := range sortedPositions {
			if pos > prevPos {
				upper = pos
				break
			}
		}
		return lexorank.Mid(prevPos, upper)
	}

	var nextPos string
	for j := idx + 1; j < len(defaults); j++ {
		if defaults[j].sidebar != sidebar {
			continue
		}
		if sec, ok := present[defaults[j].sectionType]; ok && sec.Sidebar == sidebar {
			nextPos = sec.Position
			break
		}
	}
	if nextPos != "" {
		var lower string
		for _, pos := range sortedPositions {
			if pos < nextPos {
				lower = pos
			} else {
				break
			}
		}
		return lexorank.Mid(lower, nextPos)
	}

	var last string
	if len(sortedPositions) > 0 {
		last = sortedPositions[len(sortedPositions)-1]
	}
	return lexorank.Mid(last, "")
}

func insertSorted(sorted []string, pos string) []string {
	idx := sort.SearchStrings(sorted, pos)
	sorted = append(sorted, "")
	copy(sorted[idx+1:], sorted[idx:])
	sorted[idx] = pos
	return sorted
}
