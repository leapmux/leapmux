package cmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/lexorank"
)

// The default creation placement is last. A move without a position flag
// keeps the rank inside its workspace.
type positionKind uint8

const (
	positionLast positionKind = iota
	positionFirst
	positionBefore
	positionAfter
)

// positionSpec describes where a new (or moved) tab should land
// in the manual workspace order. Exactly one of the four
// flag forms is captured per spec; `refID` is the tab id supplied to
// --before / --after and is empty for --first / --last.
type positionSpec struct {
	kind  positionKind
	refID string
}

// rankedItem pairs an entity ID with its LexoRank position for ordered
// placement calculations for sections and workspaces.
type rankedItem struct {
	ID       string
	Position string
}

// addPositionFlags registers the four placement flags that every
// tab-placement command shares: --first, --last, --before <tab> and
// --after <tab>. positionSpec reads them back.
func addPositionFlags(fs *pflag.FlagSet, verb string) {
	const limit = "in manual workspace order. Pinned tabs stay first"
	fs.Bool("first", false, fmt.Sprintf("%s first %s", verb, limit))
	fs.Bool("last", false, fmt.Sprintf("%s last %s", verb, limit))
	fs.String("before", "", fmt.Sprintf("%s before this tab %s", verb, limit))
	fs.String("after", "", fmt.Sprintf("%s after this tab %s", verb, limit))
}

// positionSpec reads the placement flags of the invocation. A tab that
// --before or --after gives accepts every target form, so it resolves to a
// full id here.
func (s *session) positionSpec() (positionSpec, error) {
	var before, after string
	if s.inv.Changed("before") {
		before = stringFlag(s.inv, "before")
	}
	if s.inv.Changed("after") {
		after = stringFlag(s.inv, "after")
	}
	first := s.inv.Changed("first") && boolFlag(s.inv, "first")
	last := s.inv.Changed("last") && boolFlag(s.inv, "last")
	spec, err := parsePositionSpec(first, last, before, after)
	if err != nil {
		return positionSpec{}, cli.Usagef("%s", err.Error())
	}
	return s.resolvePositionRef(spec)
}

// resolvePositionRef resolves a --before / --after target to a full tab ID and
// caches its Hub row on the session so later lookups skip a redundant LocateTab.
func (s *session) resolvePositionRef(spec positionSpec) (positionSpec, error) {
	if spec.refID != "" {
		ref, err := s.resolveOne(resolve.KindTab, spec.refID)
		if err != nil {
			return positionSpec{}, err
		}
		if ref.Tab != nil {
			s.cacheLocatedTab(ref.ID, ref.Tab)
		}
		spec.refID = ref.ID
	}
	return spec, nil
}

// parsePositionSpec validates the four placement flags are mutually
// exclusive and returns the resulting spec. None set → positionLast,
// matching the documented default.
func parsePositionSpec(first, last bool, beforeRef, afterRef string) (positionSpec, error) {
	set := 0
	if first {
		set++
	}
	if last {
		set++
	}
	if beforeRef != "" {
		set++
	}
	if afterRef != "" {
		set++
	}
	if set > 1 {
		return positionSpec{}, errors.New("--first, --last, --before, and --after are mutually exclusive")
	}
	switch {
	case first:
		return positionSpec{kind: positionFirst}, nil
	case beforeRef != "":
		return positionSpec{kind: positionBefore, refID: beforeRef}, nil
	case afterRef != "":
		return positionSpec{kind: positionAfter, refID: afterRef}, nil
	default:
		return positionSpec{kind: positionLast}, nil
	}
}

// flagLabelForPositionKind returns the user-facing CLI flag name for a
// positionKind so error messages can reference the actual flag the
// caller typed.
func flagLabelForPositionKind(k positionKind) string {
	switch k {
	case positionFirst:
		return "--first"
	case positionLast:
		return "--last"
	case positionBefore:
		return "--before"
	case positionAfter:
		return "--after"
	}
	return ""
}

// computeRankedPosition calculates a destination LexoRank among peers for an
// item being inserted or moved. It does not mutate peers, excludes movingID,
// rejects self-relative moves, and skips tied ranks when scanning for the
// nearest strictly smaller or strictly larger sibling.
func computeRankedPosition(peers []rankedItem, movingID string, spec positionSpec, noun string) (string, error) {
	filtered := make([]rankedItem, 0, len(peers))
	for _, peer := range peers {
		if movingID != "" && peer.ID == movingID {
			continue
		}
		filtered = append(filtered, peer)
	}
	slices.SortFunc(filtered, func(a, b rankedItem) int {
		if a.Position != b.Position {
			return strings.Compare(a.Position, b.Position)
		}
		return strings.Compare(a.ID, b.ID)
	})

	switch spec.kind {
	case positionBefore, positionAfter:
		if spec.refID == "" {
			return "", cli.Usagef("%s needs a %s", flagLabelForPositionKind(spec.kind), noun)
		}
		if movingID != "" && spec.refID == movingID {
			return "", cli.Usagef("cannot move %s relative to itself", noun)
		}
		idx := slices.IndexFunc(filtered, func(item rankedItem) bool {
			return item.ID == spec.refID
		})
		if idx < 0 {
			return "", cli.Newf(cli.CodeNotFound, "%s %s not found", noun, spec.refID)
		}
		refPos := filtered[idx].Position
		if spec.kind == positionBefore {
			var prevPos string
			for i := idx - 1; i >= 0; i-- {
				if filtered[i].Position < refPos {
					prevPos = filtered[i].Position
					break
				}
			}
			return lexorank.Mid(prevPos, refPos), nil
		}
		var nextPos string
		for i := idx + 1; i < len(filtered); i++ {
			if filtered[i].Position > refPos {
				nextPos = filtered[i].Position
				break
			}
		}
		if nextPos != "" {
			return lexorank.Mid(refPos, nextPos), nil
		}
		return lexorank.After(refPos), nil
	case positionFirst:
		if len(filtered) == 0 {
			return lexorank.First(), nil
		}
		return lexorank.Mid("", filtered[0].Position), nil
	case positionLast:
		if len(filtered) == 0 {
			return lexorank.First(), nil
		}
		return lexorank.After(filtered[len(filtered)-1].Position), nil
	default:
		return "", cli.Usagef("unknown position kind")
	}
}

func (spec positionSpec) insertion() leapmuxv1.TabInsertion {
	switch spec.kind {
	case positionFirst:
		return leapmuxv1.TabInsertion_TAB_INSERTION_FIRST
	case positionLast:
		return leapmuxv1.TabInsertion_TAB_INSERTION_LAST
	case positionBefore:
		return leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE
	case positionAfter:
		return leapmuxv1.TabInsertion_TAB_INSERTION_AFTER
	default:
		return leapmuxv1.TabInsertion_TAB_INSERTION_UNSPECIFIED
	}
}

// resolvePositionSpec checks the reference independently of the tile.
// Only a creation without a destination can take the reference's tile.
func resolvePositionSpec(state *layoutSnapshot, destTileID, movingTabID string, spec positionSpec) (string, error) {
	if spec.kind == positionFirst || spec.kind == positionLast {
		if destTileID == "" {
			return "", cli.Usagef("%s needs a destination tile", flagLabelForPositionKind(spec.kind))
		}
		return destTileID, nil
	}
	if spec.kind != positionBefore && spec.kind != positionAfter {
		return "", cli.Usagef("unknown position kind")
	}
	flag := flagLabelForPositionKind(spec.kind)
	if spec.refID == "" {
		return "", cli.Usagef("%s needs a tab", flag)
	}
	if spec.refID == movingTabID {
		return "", cli.Usagef("%s points at the tab being moved", flag)
	}
	ref := state.Tabs[spec.refID]
	if ref == nil {
		return "", cli.Newf(cli.CodeNotFound, "no such tab: %s", spec.refID)
	}
	if ref.TileId == "" {
		return "", cli.Newf(cli.CodeNotFound, "tab %s has no tile placement", spec.refID)
	}
	if destTileID == "" {
		if movingTabID == "" {
			return ref.TileId, nil
		}
		destTileID = state.Tabs[movingTabID].GetTileId()
	}
	if destTileID == "" || nodeWorkspaceFromState(state, destTileID) != ref.GetWorkspaceId() {
		return "", cli.Usagef("%s requires a tab in the same workspace as tile %s", flag, destTileID)
	}
	return destTileID, nil
}
