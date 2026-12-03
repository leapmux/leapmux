package agent

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
)

// PermissionPresets maps each standard permission preset that a provider
// offers to the complete settings change that selects it: option values keyed
// by option-group id.
//
// A preset sets the axes that its provider needs, and nothing more. Claude Code
// switches one permission mode. Codex switches the approval policy and the
// permission profile together. Cursor switches a launch option that is not the
// permission mode at all. So no key is guaranteed.
type PermissionPresets map[leapmuxv1.PermissionPresetKind]map[string]string

// The standard permission presets, by the names that a Registration states
// them with.
const (
	PermissionPresetSmart  = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART
	PermissionPresetBypass = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS
)

var (
	// ErrPermissionPresetUnavailable refuses a preset that the provider does not
	// offer.
	ErrPermissionPresetUnavailable = errors.New("the provider offers no such permission preset")
	// ErrPermissionPresetConflict refuses a preset that sets an option to
	// another value than the request gives it.
	ErrPermissionPresetConflict = errors.New("the permission preset conflicts with an option of the request")
)

// validatePermissionPresets refuses a preset that could not select anything:
//
//   - a kind that is UNSPECIFIED or not a PermissionPresetKind value;
//   - a preset that sets no option;
//   - an option id outside known, the ids that the provider can carry;
//   - an empty option value;
//   - with fixedModes, a permission mode that the static group of the
//     provider does not list.
func validatePermissionPresets(presets PermissionPresets, known map[string]bool, groups []*leapmuxv1.AvailableOptionGroup, fixedModes bool) error {
	var errs []error
	for _, kind := range slices.Sorted(maps.Keys(presets)) {
		if _, valid := leapmuxv1.PermissionPresetKind_name[int32(kind)]; !valid || kind == leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
			errs = append(errs, fmt.Errorf("permission preset %v: not a standard preset", kind))
			continue
		}
		options := presets[kind]
		if len(options) == 0 {
			errs = append(errs, fmt.Errorf("%s permission preset: sets no option", optionids.PermissionPresetName(kind)))
		}
		for _, id := range slices.Sorted(maps.Keys(options)) {
			value := options[id]
			switch {
			case !known[id]:
				errs = append(errs, fmt.Errorf("%s permission preset: sets %q, which the provider does not carry", optionids.PermissionPresetName(kind), id))
			case value == "":
				errs = append(errs, fmt.Errorf("%s permission preset: sets %q to an empty value", optionids.PermissionPresetName(kind), id))
			case fixedModes && id == OptionIDPermissionMode && !groupOffers(groups, id, value):
				errs = append(errs, fmt.Errorf("%s permission preset: sets %q to %q, which the static group does not list", optionids.PermissionPresetName(kind), id, value))
			}
		}
	}
	return errors.Join(errs...)
}

// groupOffers reports whether the group id among groups lists value.
func groupOffers(groups []*leapmuxv1.AvailableOptionGroup, id, value string) bool {
	group := optionids.GroupByID(groups, id)
	return group != nil && slices.ContainsFunc(group.GetOptions(), func(option *leapmuxv1.AvailableOption) bool {
		return option.GetId() == value
	})
}

// PermissionPresets returns the presets that the provider offers, in the order
// of their kinds, as AgentInfo.permission_presets publishes them. Each call
// returns new messages, so the caller may change them.
func (r *Registry) PermissionPresets(provider leapmuxv1.AgentProvider) []*leapmuxv1.PermissionPreset {
	presets := r.byProvider[provider].PermissionPresets
	published := make([]*leapmuxv1.PermissionPreset, 0, len(presets))
	for _, kind := range slices.Sorted(maps.Keys(presets)) {
		published = append(published, &leapmuxv1.PermissionPreset{Kind: kind, Options: maps.Clone(presets[kind])})
	}
	return published
}

// ApplyPermissionPreset returns options with the provider's preset of kind
// added, in a new map. UNSPECIFIED adds nothing and returns options itself.
//
// It refuses, with ErrPermissionPresetUnavailable, a kind that the provider
// does not offer. It refuses, with ErrPermissionPresetConflict, a preset that
// sets an option to another value than options gives it, because the request
// then asks for two things at once. An option that options sets to the
// preset's own value is not a conflict.
func (r *Registry) ApplyPermissionPreset(provider leapmuxv1.AgentProvider, kind leapmuxv1.PermissionPresetKind, options map[string]string) (map[string]string, error) {
	if kind == leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
		return options, nil
	}
	preset, offered := r.byProvider[provider].PermissionPresets[kind]
	if !offered {
		return nil, fmt.Errorf("%w: %s offers no %s permission preset", ErrPermissionPresetUnavailable, agentlabels.DisplayName(provider), optionids.PermissionPresetName(kind))
	}
	applied := maps.Clone(options)
	if applied == nil {
		applied = make(map[string]string, len(preset))
	}
	for _, id := range slices.Sorted(maps.Keys(preset)) {
		value := preset[id]
		if current, set := applied[id]; set && current != value {
			return nil, fmt.Errorf("%w: the %s permission preset sets %q to %q, and the request sets it to %q", ErrPermissionPresetConflict, optionids.PermissionPresetName(kind), id, value, current)
		}
		applied[id] = value
	}
	return applied, nil
}
