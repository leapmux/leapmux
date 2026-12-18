package opencode

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/todoevents"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenCodeNativeTodoSnapshots(t *testing.T) {
	t.Parallel()
	provider := opencodeProvider{}
	for _, content := range []string{
		`{"type":"session.tool.success","data":{"name":"todowrite","metadata":{"todos":[{"content":"Inspect","status":"in_progress"},{"content":"Done","status":"completed"},{"content":"Removed","status":"cancelled"}]}}}`,
		`{"type":"tool","name":"todowrite","state":{"status":"completed","metadata":{"todos":[{"content":"Inspect","status":"in_progress"},{"content":"Done","status":"completed"},{"content":"Removed","status":"cancelled"}]}}}`,
	} {
		event, ok := provider.ExtractTodoEvent("result", []byte(content), nil)
		require.True(t, ok, content)
		require.Len(t, event.Snapshot, 3)
		assert.Equal(t, todoevents.StatusInProgress, event.Snapshot[0].Status)
		assert.Equal(t, todoevents.StatusCompleted, event.Snapshot[1].Status)
		assert.Equal(t, todoevents.StatusDeleted, event.Snapshot[2].Status)
	}
	event, ok := provider.ExtractTodoEvent("result", []byte(`{"type":"session.tool.success","data":{"name":"todowrite","metadata":{"todos":[]}}}`), nil)
	require.True(t, ok)
	assert.Empty(t, event.Snapshot)
	_, ok = provider.ExtractTodoEvent("todowrite", []byte(`{"type":"session.tool.success","data":{"metadata":{"todos":[]}}}`), nil)
	require.True(t, ok, "native success events omit the tool name")
	_, ok = provider.ExtractTodoEvent("shell", []byte(`{"type":"session.tool.success","data":{"metadata":{"todos":[]}}}`), nil)
	assert.False(t, ok, "another tool must not replace the native to-do list")
	for _, content := range []string{
		`{"type":"session.tool.failed","data":{"name":"todowrite","metadata":{"todos":[]}}}`,
		`{"type":"session.tool.success","data":{"name":"other","metadata":{"todos":[]}}}`,
		`{"type":"session.tool.success","data":{"name":"todowrite","metadata":{"todos":null}}}`,
		`{"type":"session.tool.success","data":{"name":"todowrite","metadata":{"todos":[{}]}}}`,
	} {
		_, ok := provider.ExtractTodoEvent("result", []byte(content), nil)
		assert.False(t, ok, content)
	}
}
