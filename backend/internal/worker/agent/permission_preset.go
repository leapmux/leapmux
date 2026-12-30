package agent

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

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
// permission profile together. So no key is guaranteed.
type PermissionPresets map[leapmuxv1.PermissionPresetKind]map[string]string

// PermissionPresetMatches reports whether every option of a nonempty preset has its required value.
func PermissionPresetMatches(options map[string]string, valueFor func(string) string) bool {
	if len(options) == 0 {
		return false
	}
	for id, value := range options {
		if value == "" || valueFor(id) != value {
			return false
		}
	}
	return true
}

func (p PermissionPresets) clone() PermissionPresets {
	if p == nil {
		return nil
	}
	cloned := make(PermissionPresets, len(p))
	for kind, options := range p {
		cloned[kind] = maps.Clone(options)
	}
	return cloned
}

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

// PermissionPresetSessionError reports a preset refusal after the provider
// opened a native session. A startup retry can resume that session.
type PermissionPresetSessionError struct {
	ResumeHandle string
	Err          error
}

func (e *PermissionPresetSessionError) Error() string { return e.Err.Error() }
func (e *PermissionPresetSessionError) Unwrap() error { return e.Err }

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
			case strings.TrimSpace(id) == "":
				errs = append(errs, fmt.Errorf("%s permission preset: sets an empty option ID", optionids.PermissionPresetName(kind)))
			case !known[id]:
				errs = append(errs, fmt.Errorf("%s permission preset: sets %q, which the provider does not carry", optionids.PermissionPresetName(kind), id))
			case strings.TrimSpace(value) == "":
				errs = append(errs, fmt.Errorf("%s permission preset: sets %q to an empty value", optionids.PermissionPresetName(kind), id))
			case fixedModes && id == OptionIDPermissionMode && !groupListsValue(optionids.GroupByID(groups, id), value):
				errs = append(errs, fmt.Errorf("%s permission preset: sets %q to %q, which the static group does not list", optionids.PermissionPresetName(kind), id, value))
			}
		}
	}
	return errors.Join(errs...)
}

// groupListsValue reports whether the group lists value as a selection.
func groupListsValue(group *leapmuxv1.AvailableOptionGroup, value string) bool {
	return group != nil && slices.ContainsFunc(group.GetOptions(), func(option *leapmuxv1.AvailableOption) bool {
		return option.GetId() == value
	})
}

// PermissionPreset returns a caller-owned definition of kind, or nil if the
// provider does not offer it.
func (r *Registry) PermissionPreset(provider leapmuxv1.AgentProvider, kind leapmuxv1.PermissionPresetKind) *leapmuxv1.PermissionPreset {
	options, ok := r.byProvider[provider].PermissionPresets[kind]
	if !ok {
		return nil
	}
	return &leapmuxv1.PermissionPreset{Kind: kind, Options: maps.Clone(options)}
}

// PreferredPermissionPreset returns the whole preset when the provider offers
// it and the request agrees with every explicitly set option it selects.
func (r *Registry) PreferredPermissionPreset(provider leapmuxv1.AgentProvider, kind leapmuxv1.PermissionPresetKind, requested map[string]string) *leapmuxv1.PermissionPreset {
	preset := r.PermissionPreset(provider, kind)
	for id, value := range preset.GetOptions() {
		if current, set := requested[id]; set && current != value {
			return nil
		}
	}
	return preset
}

// ValidatePermissionPresetSelection checks the complete preset against the
// live catalog. An unchanged option may already have the required value.
func ValidatePermissionPresetSelection(preset *leapmuxv1.PermissionPreset, groups []*leapmuxv1.AvailableOptionGroup) error {
	options := preset.GetOptions()
	for _, id := range slices.Sorted(maps.Keys(options)) {
		group := optionids.GroupByID(groups, id)
		value := options[id]
		if group != nil && (group.GetCurrentValue() == value || (group.GetMutable() && groupListsValue(group, value))) {
			continue
		}
		return fmt.Errorf("%w: the %s preset requires %q to be %q, which this session cannot select", ErrPermissionPresetUnavailable, optionids.PermissionPresetName(preset.GetKind()), id, value)
	}
	return nil
}

// PermissionPresets returns the presets that the provider offers, in the order
// of their kinds, as AgentInfo.permission_presets publishes them. Each call
// returns new messages, so the caller may change them.
func (r *Registry) PermissionPresets(provider leapmuxv1.AgentProvider) []*leapmuxv1.PermissionPreset {
	presets := r.byProvider[provider].PermissionPresets
	published := make([]*leapmuxv1.PermissionPreset, 0, len(presets))
	for _, kind := range r.PermissionPresetKinds(provider) {
		published = append(published, &leapmuxv1.PermissionPreset{Kind: kind, Options: maps.Clone(presets[kind])})
	}
	return published
}

// PermissionPresetKinds lists the provider's registered presets in enum order.
func (r *Registry) PermissionPresetKinds(provider leapmuxv1.AgentProvider) []leapmuxv1.PermissionPresetKind {
	return slices.Sorted(maps.Keys(r.byProvider[provider].PermissionPresets))
}

// BelongsToPermissions reports whether optionID is a permission option of provider:
// any option that a permission preset of provider sets, or OptionIDPermissionMode
// when the provider declares no permission presets.
func (r *Registry) BelongsToPermissions(provider leapmuxv1.AgentProvider, optionID string) bool {
	presets := r.byProvider[provider].PermissionPresets
	if len(presets) == 0 {
		return optionID == OptionIDPermissionMode
	}
	for _, options := range presets {
		if _, ok := options[optionID]; ok {
			return true
		}
	}
	return false
}

// PrimaryPermissionOption returns the primary permission option ID of a provider:
// OptionIDPermissionMode when the provider's presets set it (or when it has no presets),
// otherwise the permission option ID set by its presets (such as "permissions" for
// DeepSeek Harness and OpenCode).
func (r *Registry) PrimaryPermissionOption(provider leapmuxv1.AgentProvider) string {
	presets := r.byProvider[provider].PermissionPresets
	if len(presets) == 0 {
		return OptionIDPermissionMode
	}
	var first string
	for _, options := range presets {
		if _, ok := options[OptionIDPermissionMode]; ok {
			return OptionIDPermissionMode
		}
		for id := range options {
			if first == "" || id < first {
				first = id
			}
		}
	}
	if first != "" {
		return first
	}
	return OptionIDPermissionMode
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
