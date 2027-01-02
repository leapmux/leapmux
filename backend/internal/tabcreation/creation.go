// Package tabcreation validates the public intent of a Worker-owned tab creation.
package tabcreation

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"google.golang.org/protobuf/proto"
)

const MaxTabIDBytes = 128

// ValidTabID reports whether id is a tab id that a creation may state: not
// empty, at most MaxTabIDBytes, with only ASCII letters, digits, '_' and '-'.
// Windows device names are refused on every platform.
// A Worker path that joins a tab id into a file path checks it first, so an
// id such as "../.." never reaches the file system.
func ValidTabID(id string) bool {
	if id == "" || len(id) > MaxTabIDBytes {
		return false
	}
	for _, character := range []byte(id) {
		if (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') && (character < '0' || character > '9') && character != '_' && character != '-' {
			return false
		}
	}
	upper := strings.ToUpper(id)
	switch upper {
	case "CON", "PRN", "AUX", "NUL":
		return false
	}
	if len(upper) != 4 || upper[3] < '0' || upper[3] > '9' {
		return true
	}
	return !strings.HasPrefix(upper, "COM") && !strings.HasPrefix(upper, "LPT")
}

// Validate checks the shared request boundary. Canonical layout and presentation
// validation remains on the Hub's manager when it commits the creation.
func Validate(creation *leapmuxv1.TabCreation, kind leapmuxv1.TabType) error {
	if _, known := leapmuxv1.TabType_name[int32(kind)]; !known || kind == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
		return errors.New("the tab type cannot be created")
	}
	if creation == nil || creation.GetTabId() == "" || len(creation.GetTabId()) > MaxTabIDBytes {
		return errors.New("a valid fresh tab ID is required")
	}
	if !ValidTabID(creation.GetTabId()) {
		return errors.New("the tab ID must be a portable path component using ASCII letters, digits, underscores, or hyphens")
	}
	placement := creation.GetPlacement()
	if placement == nil || placement.GetWorkspaceId() == "" {
		return errors.New("a destination workspace is required")
	}
	switch target := placement.GetDestination().(type) {
	case *leapmuxv1.TabPlacement_TileId:
		if target.TileId == "" {
			return errors.New("a destination tile is required")
		}
	case *leapmuxv1.TabPlacement_FirstLeaf:
		if target.FirstLeaf == nil {
			return errors.New("the first-leaf destination is missing")
		}
	default:
		return errors.New("an explicit tab destination is required")
	}
	if placement.ExpectedLeafRev != nil && (placement.GetTileId() == "" || placement.GetExpectedLeafRev() == 0) {
		return errors.New("a leaf revision requires an explicit tile and a positive revision")
	}
	switch placement.GetInsertion() {
	case leapmuxv1.TabInsertion_TAB_INSERTION_FIRST, leapmuxv1.TabInsertion_TAB_INSERTION_LAST:
		if placement.GetRelativeTabId() != "" || placement.GetPreferRelativeTab() {
			return errors.New("first and last insertion cannot specify a reference tab")
		}
	case leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, leapmuxv1.TabInsertion_TAB_INSERTION_AFTER:
		if placement.GetRelativeTabId() == "" {
			return errors.New("before and after insertion require a reference tab")
		}
		if placement.GetRelativeTabId() == creation.GetTabId() {
			return errors.New("a new tab cannot use itself as a neighbor")
		}
	default:
		return errors.New("a valid tab insertion is required")
	}
	attentionMode := creation.GetAttentionMode()
	if _, known := leapmuxv1.TabAttentionMode_name[int32(attentionMode)]; !known {
		return errors.New("the tab attention mode is invalid")
	}
	if attentionMode == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED && placement.GetParentTabId() == "" {
		return errors.New("delegated attention mode requires a parent tab")
	}
	return nil
}

// Fingerprint gives immutable protobuf requests one deterministic identity.
func Fingerprint(message proto.Message) ([]byte, error) {
	if message == nil || !message.ProtoReflect().IsValid() {
		return nil, errors.New("a creation request is required")
	}
	data, err := (proto.MarshalOptions{Deterministic: true}).Marshal(message)
	if err != nil {
		return nil, fmt.Errorf("encode creation request: %w", err)
	}
	sum := sha256.Sum256(data)
	return sum[:], nil
}

// TabTypeParticipatesInGit reports whether tabs of this kind have a Git
// working directory, link into worktree_tabs, or accept worktree actions on
// close. Exhaustive so every new TabType explicitly opts in or out.
func TabTypeParticipatesInGit(tt leapmuxv1.TabType) bool {
	switch tt {
	case leapmuxv1.TabType_TAB_TYPE_AGENT,
		leapmuxv1.TabType_TAB_TYPE_TERMINAL,
		leapmuxv1.TabType_TAB_TYPE_FILE,
		leapmuxv1.TabType_TAB_TYPE_BROWSER:
		return true
	case leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED,
		leapmuxv1.TabType_TAB_TYPE_IMAGE,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACTS,
		leapmuxv1.TabType_TAB_TYPE_USAGE,
		leapmuxv1.TabType_TAB_TYPE_SIDE_CHATS,
		leapmuxv1.TabType_TAB_TYPE_MEMORY,
		leapmuxv1.TabType_TAB_TYPE_AUTOMATION,
		leapmuxv1.TabType_TAB_TYPE_PREVIOUS_ATTEMPT,
		leapmuxv1.TabType_TAB_TYPE_OVERVIEW,
		leapmuxv1.TabType_TAB_TYPE_SEARCH,
		leapmuxv1.TabType_TAB_TYPE_COMPUTER:
		return false
	}
	return false
}

// IsArtifactViewerTabType reports whether a tab of this kind shows saved artifact
// data through a pin. The Hub records the lifetime of such a tab, and the Worker
// releases its pin only after a positive proof that the Hub closed the tab. An
// inventory that omits the tab is no proof.
func IsArtifactViewerTabType(tt leapmuxv1.TabType) bool {
	return tt == leapmuxv1.TabType_TAB_TYPE_ARTIFACT || tt == leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP
}
