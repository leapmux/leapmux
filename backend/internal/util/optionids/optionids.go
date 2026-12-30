// Package optionids defines the well-known agent option-group ids and small,
// dependency-light lookups over an option-group catalog. It is a leaf package (importing
// only the generated proto types), so the thin remote CLI can reference option ids and
// resolve a current value WITHOUT importing the worker-agent runtime. This is their canonical
// home: the worker/agent package re-exposes the ids under OptionID* constants for its many
// internal callers and calls GroupByID/CurrentValue directly.
package optionids

import (
	"maps"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// Well-known option-group ids. Every agent configuration axis is a generic
// AvailableOptionGroup; these ids let the callers that genuinely need a specific axis
// (e.g. "the current model") fetch it by id. Provider-specific axes (fast mode, sandbox
// policy, ...) use their own ids and need no constant here.
const (
	Model          = "model"
	Effort         = "effort"
	PermissionMode = "permissionMode"
	PrimaryAgent   = "primaryAgent"
)

// GroupByID returns the group with the given id, or nil.
func GroupByID(groups []*leapmuxv1.AvailableOptionGroup, id string) *leapmuxv1.AvailableOptionGroup {
	for _, g := range groups {
		if g.GetId() == id {
			return g
		}
	}
	return nil
}

// CurrentValue returns the current value of the group with the given id, or "".
func CurrentValue(groups []*leapmuxv1.AvailableOptionGroup, id string) string {
	return GroupByID(groups, id).GetCurrentValue()
}

// permissionPresetPrefix opens the name of each PermissionPresetKind value.
const permissionPresetPrefix = "PERMISSION_PRESET_KIND_"

// PermissionPresetName returns the word of a standard permission preset, as
// the CLI's --permissions flag and the error messages spell it: "smart" or
// "bypass". It derives the word from the name of the enum value, so a new
// kind has its word with no edit here.
func PermissionPresetName(kind leapmuxv1.PermissionPresetKind) string {
	return strings.ToLower(strings.TrimPrefix(kind.String(), permissionPresetPrefix))
}

// PermissionPresetNames returns the word of each standard permission preset,
// in the order of the enum, without UNSPECIFIED.
func PermissionPresetNames() []string {
	kinds := slices.Sorted(maps.Keys(leapmuxv1.PermissionPresetKind_name))
	names := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		if kind != int32(leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED) {
			names = append(names, PermissionPresetName(leapmuxv1.PermissionPresetKind(kind)))
		}
	}
	return names
}

// PermissionPresetTitle returns the name of a preset in the app: "Smart" or "Bypass".
func PermissionPresetTitle(kind leapmuxv1.PermissionPresetKind) string {
	name := PermissionPresetName(kind)
	return strings.ToUpper(name[:1]) + name[1:]
}

// ParsePermissionPreset returns the standard permission preset whose word is
// word, and false when no preset has that word. It never returns UNSPECIFIED
// with true.
func ParsePermissionPreset(word string) (leapmuxv1.PermissionPresetKind, bool) {
	value, ok := leapmuxv1.PermissionPresetKind_value[permissionPresetPrefix+strings.ToUpper(word)]
	if !ok || value == int32(leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED) || PermissionPresetName(leapmuxv1.PermissionPresetKind(value)) != word {
		return leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED, false
	}
	return leapmuxv1.PermissionPresetKind(value), true
}
