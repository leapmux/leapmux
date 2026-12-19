package acp

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func encodedMeta(t *testing.T, value map[string]any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return string(encoded)
}

func TestWithMeta_SetsAKeyAndKeepsTheRest(t *testing.T) {
	result := map[string]any{
		"outcome": map[string]any{"outcome": "selected", "optionId": "reject-once"},
		"_meta":   map[string]any{"other": 1},
	}
	got := WithMeta(result, "Use pnpm", "followup_message")
	assert.JSONEq(t, `{"outcome":{"outcome":"selected","optionId":"reject-once"},"_meta":{"other":1,"followup_message":"Use pnpm"}}`, encodedMeta(t, got))
}

func TestWithMeta_SetsANestedKeyAndKeepsEachLevel(t *testing.T) {
	result := map[string]any{
		"outcome": map[string]any{"outcome": "selected", "optionId": "reject"},
		"_meta":   map[string]any{"other": 1, "vendor": map[string]any{"editedCommand": "ls"}},
	}
	got := WithMeta(result, "Use rg", "vendor", "rejectionReason")
	assert.JSONEq(t, `{"outcome":{"outcome":"selected","optionId":"reject"},"_meta":{"other":1,"vendor":{"editedCommand":"ls","rejectionReason":"Use rg"}}}`, encodedMeta(t, got))
}

func TestWithMeta_AddsTheObjectsThatAResultLacks(t *testing.T) {
	got := WithMeta(map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, "why", "vendor", "rejectionReason")
	assert.JSONEq(t, `{"outcome":{"outcome":"cancelled"},"_meta":{"vendor":{"rejectionReason":"why"}}}`, encodedMeta(t, got))

	got = WithMeta(nil, "why", "followup_message")
	assert.JSONEq(t, `{"_meta":{"followup_message":"why"}}`, encodedMeta(t, got), "a nil result gains the whole path")
}

func TestWithMeta_ReplacesALevelThatIsNoObjectAndAnEarlierValue(t *testing.T) {
	got := WithMeta(map[string]any{"_meta": "x"}, "why", "followup_message")
	assert.JSONEq(t, `{"_meta":{"followup_message":"why"}}`, encodedMeta(t, got))

	got = WithMeta(map[string]any{"_meta": map[string]any{"other": 1, "vendor": "x"}}, "why", "vendor", "rejectionReason")
	assert.JSONEq(t, `{"_meta":{"other":1,"vendor":{"rejectionReason":"why"}}}`, encodedMeta(t, got))

	got = WithMeta(map[string]any{"_meta": map[string]any{"followup_message": "old"}}, "new", "followup_message")
	assert.JSONEq(t, `{"_meta":{"followup_message":"new"}}`, encodedMeta(t, got))
}

// The caller may still hold the result, so neither it nor a map inside it
// changes.
func TestWithMeta_LeavesTheResultItReceivedUnchanged(t *testing.T) {
	result := map[string]any{
		"outcome": map[string]any{"outcome": "selected", "optionId": "reject"},
		"_meta":   map[string]any{"vendor": map[string]any{"editedCommand": "ls"}},
	}
	before := encodedMeta(t, result)
	_ = WithMeta(result, "why", "vendor", "rejectionReason")
	_ = WithMeta(result, "why", "followup_message")
	assert.JSONEq(t, before, encodedMeta(t, result))
}
