package optionids

import (
	"testing"

	"github.com/stretchr/testify/assert"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestGroupByID(t *testing.T) {
	groups := []*leapmuxv1.AvailableOptionGroup{
		{Id: Model, CurrentValue: "opus"},
		{Id: Effort, CurrentValue: "high"},
	}

	assert.Equal(t, "opus", GroupByID(groups, Model).GetCurrentValue())
	assert.Nil(t, GroupByID(groups, PermissionMode), "an absent id returns nil")
	assert.Nil(t, GroupByID(nil, Model), "a nil catalog returns nil")
}

func TestCurrentValue(t *testing.T) {
	groups := []*leapmuxv1.AvailableOptionGroup{
		{Id: Model, CurrentValue: "opus"},
		{Id: Effort},
	}

	assert.Equal(t, "opus", CurrentValue(groups, Model))
	assert.Equal(t, "", CurrentValue(groups, Effort), "a present group with no current yields empty")
	assert.Equal(t, "", CurrentValue(groups, PrimaryAgent), "an absent id yields empty (nil-safe)")
}

func TestPermissionPresetName(t *testing.T) {
	assert.Equal(t, "smart", PermissionPresetName(leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART))
	assert.Equal(t, "bypass", PermissionPresetName(leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS))
}

func TestPermissionPresetTitle(t *testing.T) {
	assert.Equal(t, "Smart", PermissionPresetTitle(leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART))
	assert.Equal(t, "Bypass", PermissionPresetTitle(leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS))
}

func TestPermissionPresetNames(t *testing.T) {
	assert.Equal(t, []string{"smart", "bypass"}, PermissionPresetNames(), "the words follow the enum, without unspecified")
}

func TestParsePermissionPreset(t *testing.T) {
	for _, name := range PermissionPresetNames() {
		kind, ok := ParsePermissionPreset(name)
		assert.Truef(t, ok, "%q parses", name)
		assert.Equal(t, name, PermissionPresetName(kind), "a word parses to the kind that spells it")
	}
	for _, word := range []string{"", "unspecified", "UNSPECIFIED", "Smart", "BYPASS", "yolo", " smart", "permission_preset_kind_smart"} {
		kind, ok := ParsePermissionPreset(word)
		assert.Falsef(t, ok, "%q does not parse", word)
		assert.Equal(t, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED, kind)
	}
}
