package providerkit

import (
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLiveGroup_DefaultsEmptyCurrentToTemplateDefault verifies the overlay helper
// reads order/default from the template and falls back to the default when the
// caller supplies no current value (so a group whose current wasn't wired still
// renders a valid, in-list selection rather than a blank one).
func TestLiveGroup_DefaultsEmptyCurrentToTemplateDefault(t *testing.T) {
	t.Parallel()

	tmpl := &leapmuxv1.AvailableOptionGroup{
		Id:           "x",
		Label:        "X",
		DefaultValue: "b",
		Order:        agent.OptionOrderProviderFirst,
		Options:      []*leapmuxv1.AvailableOption{{Id: "a"}, {Id: "b"}},
	}

	withCurrent := LiveGroup(tmpl, "a")
	assert.Equal(t, "a", withCurrent.GetCurrentValue())
	assert.Equal(t, agent.OptionOrderProviderFirst, withCurrent.GetOrder(), "order comes from the template")

	empty := LiveGroup(tmpl, "")
	assert.Equal(t, "b", empty.GetCurrentValue(), "an empty current falls back to the template default")
}

// TestLiveGroup_HonorsTemplateMutable verifies LiveGroup carries the template's Mutable
// flag through instead of forcing every projected group editable -- so a provider can
// project an agent-controlled, read-only axis through LiveGroup.
func TestLiveGroup_HonorsTemplateMutable(t *testing.T) {
	t.Parallel()

	mutable := LiveGroup(&leapmuxv1.AvailableOptionGroup{Id: "x", DefaultValue: "a", Mutable: true, Options: []*leapmuxv1.AvailableOption{{Id: "a"}}}, "a")
	assert.True(t, mutable.GetMutable(), "a mutable template projects a mutable group")

	readOnly := LiveGroup(&leapmuxv1.AvailableOptionGroup{Id: "x", DefaultValue: "a", Mutable: false, Options: []*leapmuxv1.AvailableOption{{Id: "a"}}}, "a")
	assert.False(t, readOnly.GetMutable(), "a read-only template projects a read-only group")
}

// TestFilterGroupOptions_PreservesTemplateFields verifies FilterGroupOptions narrows the
// option list while carrying every other template field (id/label/current/default/mutable/
// order) through unchanged and without mutating the shared template -- the field-preservation
// contract the shared clone helper (cloneOptionGroupTemplate) exists to keep mechanical as
// AvailableOptionGroup grows fields.
func TestFilterGroupOptions_PreservesTemplateFields(t *testing.T) {
	t.Parallel()

	tmpl := &leapmuxv1.AvailableOptionGroup{
		Id:           "perm",
		Label:        "Permission",
		CurrentValue: "plan",
		DefaultValue: "default",
		Mutable:      true,
		Order:        agent.OptionOrderPermissionMode,
		Options:      []*leapmuxv1.AvailableOption{{Id: "auto"}, {Id: "plan"}, {Id: "default"}},
	}

	filtered := FilterGroupOptions(tmpl, func(o *leapmuxv1.AvailableOption) bool { return o.GetId() != "auto" })

	require.NotNil(t, filtered)
	ids := make([]string, 0, len(filtered.GetOptions()))
	for _, o := range filtered.GetOptions() {
		ids = append(ids, o.GetId())
	}
	assert.Equal(t, []string{"plan", "default"}, ids, "the keep predicate drops 'auto'")
	assert.Equal(t, "perm", filtered.GetId())
	assert.Equal(t, "Permission", filtered.GetLabel())
	assert.Equal(t, "plan", filtered.GetCurrentValue(), "current carried from the template")
	assert.Equal(t, "default", filtered.GetDefaultValue(), "default carried from the template")
	assert.True(t, filtered.GetMutable(), "mutability carried from the template")
	assert.Equal(t, agent.OptionOrderPermissionMode, filtered.GetOrder(), "order carried from the template")

	assert.Len(t, tmpl.GetOptions(), 3, "filtering must not mutate the shared template")
	assert.Nil(t, FilterGroupOptions(nil, func(*leapmuxv1.AvailableOption) bool { return true }))
}

func TestReplaceGroupOptions_PreservesTemplateFields(t *testing.T) {
	t.Parallel()

	tmpl := &leapmuxv1.AvailableOptionGroup{
		Id:           "profile",
		Label:        "Permissions",
		DefaultValue: ":workspace",
		Mutable:      true,
		Order:        agent.OptionOrderProviderThird,
		Options:      []*leapmuxv1.AvailableOption{{Id: ":workspace"}, {Id: ":read-only"}},
	}
	discovered := []*leapmuxv1.AvailableOption{{Id: ":workspace"}, {Id: "team"}}

	replaced := ReplaceGroupOptions(tmpl, discovered)

	require.NotNil(t, replaced)
	assert.Equal(t, discovered, replaced.GetOptions())
	assert.Equal(t, "profile", replaced.GetId())
	assert.Equal(t, "Permissions", replaced.GetLabel())
	assert.Equal(t, ":workspace", replaced.GetDefaultValue())
	assert.True(t, replaced.GetMutable())
	assert.Equal(t, agent.OptionOrderProviderThird, replaced.GetOrder())
	assert.Len(t, tmpl.GetOptions(), 2, "replacing must not mutate the shared template")
	assert.Equal(t, ":read-only", tmpl.GetOptions()[1].GetId())
	assert.Nil(t, ReplaceGroupOptions(nil, discovered))
	assert.Empty(t, ReplaceGroupOptions(tmpl, nil).GetOptions(), "an empty list stays empty; the caller chooses the fallback")
}

// TestCloneOptionGroupTemplate_CopiesEveryField sets EVERY field of the option-group
// message. A new field of AvailableOptionGroup that the hand-written copy misses then
// fails here, and does not disappear from each projected group without notice. The
// read-only reason showed the need: a clone that dropped it replaced a provider's own
// words with the generic "controlled by the agent".
func TestCloneOptionGroupTemplate_CopiesEveryField(t *testing.T) {
	t.Parallel()

	tmpl := &leapmuxv1.AvailableOptionGroup{}
	fields := tmpl.ProtoReflect().Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		field := fields.Get(i)
		switch {
		case field.IsList() && field.Message() != nil:
			list := tmpl.ProtoReflect().Mutable(field).List()
			list.Append(protoreflect.ValueOfMessage((&leapmuxv1.AvailableOption{Id: "a", Name: "A"}).ProtoReflect()))
		case field.Kind() == protoreflect.StringKind:
			tmpl.ProtoReflect().Set(field, protoreflect.ValueOfString("value of "+string(field.Name())))
		case field.Kind() == protoreflect.BoolKind:
			tmpl.ProtoReflect().Set(field, protoreflect.ValueOfBool(true))
		case field.Kind() == protoreflect.Int32Kind:
			tmpl.ProtoReflect().Set(field, protoreflect.ValueOfInt32(7))
		default:
			t.Fatalf("field %s has a kind this test cannot fill; extend the test", field.Name())
		}
	}

	assert.True(t, proto.Equal(tmpl, cloneOptionGroupTemplate(tmpl)), "the clone carries every field")
	assert.True(t, proto.Equal(tmpl, LiveGroup(tmpl, tmpl.GetCurrentValue())), "LiveGroup carries every field")
	assert.Equal(t, "value of read_only_reason", LiveGroup(tmpl, "").GetReadOnlyReason())
}

// TestReadOnlyModelAndEffortGroups verifies the hidden-UI read-only projection: the model
// group surfaces the HUMANIZED display name (not the raw id) while keeping the raw id as
// the option value, the groups are non-mutable, and every chosen effort, Auto included, is
// surfaced with its label while an empty effort is suppressed.
func TestReadOnlyModelAndEffortGroups(t *testing.T) {
	t.Parallel()

	groups := ReadOnlyModelAndEffortGroups("opus[1m]", "Opus (1M context)", "high")
	mg := optionids.GroupByID(groups, agent.OptionIDModel)
	require.NotNil(t, mg)
	require.Len(t, mg.GetOptions(), 1)
	assert.Equal(t, "opus[1m]", mg.GetOptions()[0].GetId(), "the raw id stays as the option value")
	assert.Equal(t, "Opus (1M context)", mg.GetOptions()[0].GetName(),
		"the humanized display name is surfaced, not the raw bracketed id")
	assert.False(t, mg.GetMutable(), "the read-only model group is non-mutable")
	effort := optionids.GroupByID(groups, agent.OptionIDEffort)
	require.NotNil(t, effort, "a concrete effort is surfaced")
	assert.Equal(t, "high", effort.GetCurrentValue())
	assert.Equal(t, "High", effort.GetOptions()[0].GetName(), "the effort shows its label")
	assert.False(t, effort.GetMutable(), "the read-only effort group is non-mutable")

	// Auto is a choice, so it is surfaced too: a snapshot without it would let the Worker drop
	// the stored Auto as an axis that the session no longer surfaces.
	auto := optionids.GroupByID(ReadOnlyModelAndEffortGroups("opus[1m]", "Opus", agent.EffortAuto), agent.OptionIDEffort)
	require.NotNil(t, auto, "a chosen Auto is surfaced read-only")
	assert.Equal(t, agent.EffortAuto, auto.GetCurrentValue())
	assert.Equal(t, EffortLabel(agent.EffortAuto), auto.GetOptions()[0].GetName())
	assert.Nil(t, optionids.GroupByID(ReadOnlyModelAndEffortGroups("opus[1m]", "Opus", ""), agent.OptionIDEffort),
		"an empty effort is not surfaced read-only")

	// modelThenEffort omits an absent group rather than emitting a nil entry: an empty model with a
	// concrete effort yields the effort group ALONE (no model group, no panic), and both absent
	// yields an empty slice.
	effortOnly := ReadOnlyModelAndEffortGroups("", "", "high")
	assert.Nil(t, optionids.GroupByID(effortOnly, agent.OptionIDModel), "an empty model is not surfaced")
	require.NotNil(t, optionids.GroupByID(effortOnly, agent.OptionIDEffort), "the concrete effort still surfaces alone")
	assert.Len(t, effortOnly, 1, "only the effort group is present")
	assert.Empty(t, ReadOnlyModelAndEffortGroups("", "", ""), "absent model and effort yield no groups")
}
