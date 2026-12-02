package pi

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPiQuestionSourceConformance(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(testutil.RepoPath(t, "testdata", "pi_question_source_conformance.json"))
	require.NoError(t, err)
	var fixture struct {
		Cases []struct {
			Name          string           `json:"name"`
			Dialog        piQuestionDialog `json:"dialog"`
			Args          json.RawMessage  `json:"args"`
			ExpectedIndex *int             `json:"expectedIndex"`
		} `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(data, &fixture))
	for _, item := range fixture.Cases {
		t.Run(item.Name, func(t *testing.T) {
			index, matched := piQuestionIndex(item.Dialog, item.Args)
			assert.Equal(t, item.ExpectedIndex != nil, matched)
			if item.ExpectedIndex != nil {
				assert.Equal(t, *item.ExpectedIndex, index)
			}
		})
	}
}

func TestPiQuestionIndexRejectsDifferentAndAmbiguousDialogs(t *testing.T) {
	t.Parallel()
	args := json.RawMessage(`{"questions":[{"question":"Choose","options":[{"label":"A","description":"first"},{"label":"B","description":"second"}]}]}`)
	for _, dialog := range []piQuestionDialog{
		{Method: "select", Title: "Different", Options: []string{"1. A — first", "2. B — second", "3. Other"}},
		{Method: "select", Title: "Choose", Options: []string{"1. A — changed", "2. B — second", "3. Other"}},
		{Method: "select", Title: "Choose", Options: []string{"1. A — first", "2. B — second"}},
		{Method: "confirm", Title: "Choose"},
	} {
		_, matches := piQuestionIndex(dialog, args)
		assert.False(t, matches)
	}
	duplicate := json.RawMessage(`{"questions":[{"question":"Choose","options":[{"label":"A","description":"first"}]},{"question":"Choose","options":[{"label":"A","description":"first"}]}]}`)
	_, matches := piQuestionIndex(piQuestionDialog{Method: "select", Title: "Choose", Options: []string{"1. A — first", "2. Other"}}, duplicate)
	assert.False(t, matches)
}

func TestPiQuestionIndexMatchesMultiSelectAndCustomInput(t *testing.T) {
	t.Parallel()
	args := json.RawMessage(`{"questions":[{"question":"Choose","header":"Layout","multiSelect":true,"options":[{"label":"A","description":"first"}]},{"question":"Explain","options":[{"label":"B","description":"second"}]}]}`)
	index, matches := piQuestionIndex(piQuestionDialog{Method: "input", Title: "[Layout] Choose\n\n1. A — first\n\nLocalized instructions", Placeholder: contracts.PiQuestionDialogMultiSelectPlaceholder}, args)
	assert.True(t, matches)
	assert.Equal(t, 0, index)
	index, matches = piQuestionIndex(piQuestionDialog{Method: "input", Title: "Explain\n\nLocalized custom answer prompt"}, args)
	assert.True(t, matches)
	assert.Equal(t, 1, index)
}

// The runtime's matcher reads the questions as the prompt does: a question
// that the dialog cannot have asked is skipped, not a reason to refuse the
// whole call. (The matcher once decoded the list into one struct, and a
// question of the wrong shape refused every other question with it.)
func TestPiQuestionIndexSkipsAQuestionThatTheDialogCannotAsk(t *testing.T) {
	t.Parallel()
	args := json.RawMessage(`{"questions":[7,{"question":"Bad","options":[{"label":5,"description":"x"}]},{"question":"Choose","options":[{"label":"A","description":"first"}]}]}`)
	index, matches := piQuestionIndex(piQuestionDialog{Method: "select", Title: "Choose", Options: []string{"1. A — first", "2. Other"}}, args)
	assert.True(t, matches)
	assert.Equal(t, 2, index, "the index is the question's place in the call's own list")

	_, matches = piQuestionIndex(piQuestionDialog{Method: "select", Title: "Choose", Options: []string{"1. A — first", "2. Other"}}, json.RawMessage(`{"questions":"text"}`))
	assert.False(t, matches)
	_, matches = piQuestionIndex(piQuestionDialog{Method: "select", Title: "Choose", Options: []string{"1. A — first", "2. Other"}}, json.RawMessage(`not json`))
	assert.False(t, matches)

	dialog := piQuestionDialog{Method: "select", Title: "Choose", Options: []string{"1. A — first", "2. Other"}}
	for name, rawArgs := range map[string]json.RawMessage{
		"nil args":   nil,
		"empty args": {},
	} {
		idx, ok := piQuestionIndex(dialog, rawArgs)
		assert.False(t, ok, name)
		assert.Zero(t, idx, name)
	}
}

func TestPiControlSourceRejectsAmbiguousAndChangedTools(t *testing.T) {
	for _, change := range []string{"second tool", "completed", "changed arguments"} {
		t.Run(change, func(t *testing.T) {
			a := newPiAgentWithSink(agent.NewProviderServices(&agenttest.ControlSink{}))
			handlePiOutput(a, providerkit.ParseLine([]byte(`{"type":"tool_execution_start","toolCallId":"mcp","toolName":"mcp__probe__read","args":{}}`)))
			switch change {
			case "second tool":
				handlePiOutput(a, providerkit.ParseLine([]byte(`{"type":"tool_execution_start","toolCallId":"other","toolName":"read","args":{"path":"sample.py"}}`)))
			case "completed":
				handlePiOutput(a, providerkit.ParseLine([]byte(`{"type":"tool_execution_end","toolCallId":"mcp","toolName":"mcp__probe__read","result":{"content":[]}}`)))
			case "changed arguments":
				a.toolStates["mcp"].Args = json.RawMessage(`{"different":true}`)
			}
			seq, spanID := a.piControlSourceSeq(nil)
			assert.Zero(t, seq)
			if change == "changed arguments" {
				assert.Equal(t, "mcp", spanID)
			} else {
				assert.Empty(t, spanID)
			}
		})
	}
}

type piNilToolRequestSink struct {
	*agenttest.ControlSink
}

func (piNilToolRequestSink) ReadToolRequest(string) (*agent.StoredMessage, error) {
	return nil, nil
}

func TestPiControlSourceReturnsSpanIDForUniqueAndEmptyForAmbiguous(t *testing.T) {
	t.Parallel()

	t.Run("unique matched tool with stored row returns seq and spanID", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.ControlSink{}
		a := newPiAgentWithSink(agent.NewProviderServices(sink))
		handlePiOutput(a, providerkit.ParseLine([]byte(`{"type":"tool_execution_start","toolCallId":"pi-1","toolName":"bash","args":{"cmd":"ls"}}`)))
		seq, spanID := a.piControlSourceSeq(nil)
		assert.Equal(t, int64(1), seq)
		assert.Equal(t, "pi-1", spanID)

		// Also verify handlePiExtensionUIRequest forwards SpanID on published control.
		a.handlePiExtensionUIRequest([]byte(`{"type":"extension_ui_request","id":"dlg-1","method":"confirm","title":"Allow?"}`))
		require.Equal(t, 1, sink.PublishedControlCount())
		assert.Equal(t, "pi-1", sink.LastPublishedControl().SpanID)
		assert.Equal(t, int64(1), sink.LastPublishedControl().SourceSeq)
	})

	t.Run("unique matched tool returns spanID even when ReadToolRequest returns nil", func(t *testing.T) {
		t.Parallel()
		sink := piNilToolRequestSink{ControlSink: &agenttest.ControlSink{}}
		a := newPiAgentWithSink(agent.NewProviderServices(sink))
		handlePiOutput(a, providerkit.ParseLine([]byte(`{"type":"tool_execution_start","toolCallId":"pi-1","toolName":"bash","args":{"cmd":"ls"}}`)))
		seq, spanID := a.piControlSourceSeq(nil)
		assert.Zero(t, seq)
		assert.Equal(t, "pi-1", spanID)
	})

	t.Run("ambiguous two-tool match returns zero and empty spanID", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		a := newPiAgentWithSink(agent.NewProviderServices(sink))
		handlePiOutput(a, providerkit.ParseLine([]byte(`{"type":"tool_execution_start","toolCallId":"pi-1","toolName":"bash","args":{}}`)))
		handlePiOutput(a, providerkit.ParseLine([]byte(`{"type":"tool_execution_start","toolCallId":"pi-2","toolName":"read","args":{}}`)))
		seq, spanID := a.piControlSourceSeq(nil)
		assert.Zero(t, seq)
		assert.Empty(t, spanID)
	})
}
