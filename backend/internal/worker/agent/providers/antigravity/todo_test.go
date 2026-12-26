package antigravity

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

func updateStepsFrame(t *testing.T, status string, argumentsJSON string, genericSteps string) []byte {
	t.Helper()
	toolCall := map[string]any{
		"id":   "call-steps",
		"name": contracts.AntigravityToolUpdateSteps,
	}
	if argumentsJSON != "" {
		toolCall["argumentsJson"] = argumentsJSON
	}
	generic := map[string]any{
		"result": map[string]any{"result": "OK"},
	}
	if genericSteps != "" {
		generic["args"] = map[string]any{"steps": genericSteps}
	}
	raw, err := json.Marshal(map[string]any{
		"type":     contracts.AntigravityStepTypeGeneric,
		"status":   status,
		"metadata": map[string]any{"toolCall": toolCall},
		"generic":  generic,
	})
	require.NoError(t, err)
	return raw
}

func TestAntigravityExtractTodoEvent_MapsAllStatuses(t *testing.T) {
	t.Parallel()
	args := `{"steps":[` +
		`{"status":"done","title":"Inspect stack state"},` +
		`{"status":"in_progress","title":"Rebase branches"},` +
		`{"status":"pending","title":"Push updated stack"},` +
		`{"status":"skipped","title":"Skip optional lint"},` +
		`{"status":"failed","title":"Run integration suite"}` +
		`]}`
	ev, ok := (antigravityProvider{}).ExtractTodoEvent(
		contracts.AntigravityFrameStep,
		updateStepsFrame(t, contracts.AntigravityStepStatusDone, args, ""),
		nil,
	)
	require.True(t, ok)
	assert.Equal(t, todoevents.KindSnapshot, ev.Kind)
	assert.Equal(t, []todoevents.Item{
		{Content: "Inspect stack state", Status: todoevents.StatusCompleted},
		{Content: "Rebase branches", Status: todoevents.StatusInProgress},
		{Content: "Push updated stack", Status: todoevents.StatusPending},
		{Content: "Skip optional lint", Status: todoevents.StatusSkipped},
		{Content: "Run integration suite", Status: todoevents.StatusFailed},
	}, ev.Snapshot)
}

func TestAntigravityExtractTodoEvent_FallsBackToGenericArgs(t *testing.T) {
	t.Parallel()
	genericSteps := `[{"status":"done","title":"Step one"},{"status":"pending","title":"  Step two  "}]`
	ev, ok := (antigravityProvider{}).ExtractTodoEvent(
		contracts.AntigravityFrameStep,
		updateStepsFrame(t, contracts.AntigravityStepStatusDone, "", genericSteps),
		nil,
	)
	require.True(t, ok)
	assert.Equal(t, todoevents.KindSnapshot, ev.Kind)
	assert.Equal(t, []todoevents.Item{
		{Content: "Step one", Status: todoevents.StatusCompleted},
		{Content: "Step two", Status: todoevents.StatusPending},
	}, ev.Snapshot)
}

func TestAntigravityExtractTodoEvent_DropsBlankTitlesAndAllowsEmptySnapshot(t *testing.T) {
	t.Parallel()
	ev, ok := (antigravityProvider{}).ExtractTodoEvent(
		contracts.AntigravityFrameStep,
		updateStepsFrame(t, contracts.AntigravityStepStatusDone, `{"steps":[{"status":"pending","title":"   "},{"status":"done","title":"Keep"}]}`, ""),
		nil,
	)
	require.True(t, ok)
	assert.Equal(t, []todoevents.Item{{Content: "Keep", Status: todoevents.StatusCompleted}}, ev.Snapshot)

	emptyEv, emptyOK := (antigravityProvider{}).ExtractTodoEvent(
		contracts.AntigravityFrameStep,
		updateStepsFrame(t, contracts.AntigravityStepStatusDone, `{"steps":[]}`, ""),
		nil,
	)
	require.True(t, emptyOK)
	assert.Empty(t, emptyEv.Snapshot)
}

func TestAntigravityExtractTodoEvent_IgnoresNonDoneAndMalformedFrames(t *testing.T) {
	t.Parallel()
	validArgs := `{"steps":[{"status":"pending","title":"One"}]}`
	cases := map[string][]byte{
		"pending step":    updateStepsFrame(t, contracts.AntigravityStepStatusPending, validArgs, ""),
		"running step":    updateStepsFrame(t, contracts.AntigravityStepStatusRunning, validArgs, ""),
		"error step":      updateStepsFrame(t, contracts.AntigravityStepStatusError, validArgs, ""),
		"canceled step":   updateStepsFrame(t, contracts.AntigravityStepStatusCanceled, validArgs, ""),
		"missing steps":   updateStepsFrame(t, contracts.AntigravityStepStatusDone, `{"other":1}`, ""),
		"malformed args":  updateStepsFrame(t, contracts.AntigravityStepStatusDone, `{broken`, ""),
		"non-generic":     []byte(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"name":"update_steps","argumentsJson":"{\"steps\":[]}"}}}`),
		"other tool name": []byte(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"name":"run_workflow","argumentsJson":"{\"Description\":\"update_steps\"}"}}}`),
		"invalid json":    []byte(`{"update_steps"`),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, ok := (antigravityProvider{}).ExtractTodoEvent(contracts.AntigravityFrameStep, raw, nil)
			assert.False(t, ok)
		})
	}
}

func TestAntigravityExtractTodoEvent_NeverReadsPairedToolUse(t *testing.T) {
	t.Parallel()
	raw := updateStepsFrame(t, contracts.AntigravityStepStatusDone, `{"steps":[{"status":"pending","title":"One"}]}`, "")
	_, ok := (antigravityProvider{}).ExtractTodoEvent(contracts.AntigravityFrameStep, raw, func() []byte {
		t.Fatal("antigravity update_steps carries its own steps and must not read the paired request")
		return nil
	})
	require.True(t, ok)
}
