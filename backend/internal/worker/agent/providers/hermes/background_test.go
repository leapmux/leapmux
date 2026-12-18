package hermes

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

func process(id, status string, values object) object {
	entry := object{"session_id": id, "command": "npm run dev", "status": status}
	for name, value := range values {
		entry[name] = value
	}
	return entry
}

func (r *rig) startProcess(admission string) {
	r.t.Helper()
	r.emit("tool.start", admission, object{"tool_id": "c1", "name": "terminal", "args": object{"command": "npm run dev", "background": true}})
	r.emit("tool.complete", admission, object{
		"tool_id": "c1", "name": "terminal", "args": object{"command": "npm run dev", "background": true},
		"result": `{"output":"Background process started","session_id":"proc-1","pid":42,"exit_code":0}`,
	})
	r.settle()
}

func TestStaleProcessListPreservesANewerStart(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	id := r.prompt("Run.")
	r.sink.OnCloseBackgroundTask = func(key string, _ bgtask.Status) {
		assert.NotEqual(t, "hermes-process:proc-1", key, "a stale list must not close the new row")
	}
	started, release := make(chan struct{}), make(chan struct{})
	r.gateway.handle(methodProcessList, func(object) any {
		close(started)
		<-release
		return object{"processes": []any{}}
	})
	r.agent.readProcesses()
	<-started
	r.gateway.reply(methodProcessList, object{"processes": []any{process("proc-1", "running", nil)}})
	r.emit("tool.start", id, object{"tool_id": "c1", "name": "terminal", "args": object{"command": "run", "background": true}})
	r.emit("tool.complete", id, object{"tool_id": "c1", "name": "terminal", "result": `{"session_id":"proc-1"}`})
	close(release)
	r.settle()
	row, ok := r.sink.BackgroundTask("hermes-process:proc-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	r.sink.OnCloseBackgroundTask = nil
}

func TestABackgroundCommandStaysInTheRegistryUntilItEnds(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.reply(methodProcessList, object{"processes": []any{process("proc-1", "running", nil)}})
	admission := r.prompt("Serve.")
	r.startProcess(admission)
	r.finish(admission, "completed", nil)
	row, found := r.sink.BackgroundTask("hermes-process:proc-1")
	require.True(t, found)
	assert.Equal(t, "npm run dev", row.Title)
	assert.Equal(t, bgtask.StatusRunning, row.Status)

	// No event reports the end.
	r.gateway.reply(methodProcessList, object{"processes": []any{process("proc-1", "exited", object{"exit_code": 0})}})
	r.advance(processPollInterval)
	r.settle()
	row, _ = r.sink.BackgroundTask("hermes-process:proc-1")
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
	reads := len(r.gateway.called(methodProcessList))
	r.advance(5 * processPollInterval)
	r.settle()
	assert.Len(t, r.gateway.called(methodProcessList), reads, "the agent reads the list only while a command runs")
}

func TestTheEndOfABackgroundCommand(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		list []any
		want bgtask.Status
	}{
		"a failure":                 {[]any{process("proc-1", "exited", object{"exit_code": 2})}, bgtask.StatusFailed},
		"a kill":                    {[]any{process("proc-1", "exited", object{"exit_code": -15, "completion_reason": "killed"})}, bgtask.StatusStopped},
		"a command that is gone":    {[]any{}, bgtask.StatusEndedWithUnknownOutcome},
		"an entry without an id":    {[]any{process("", "running", nil)}, bgtask.StatusEndedWithUnknownOutcome},
		"a command that still runs": {[]any{process("proc-1", "running", nil)}, bgtask.StatusRunning},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.gateway.reply(methodProcessList, object{"processes": []any{process("proc-1", "running", nil)}})
			r.startProcess(r.prompt("Serve."))
			r.gateway.reply(methodProcessList, object{"processes": tc.list})
			r.emit("agent.terminal.output", "", object{"process_id": "proc-1", "chunk": "tick"})
			r.settle()
			row, _ := r.sink.BackgroundTask("hermes-process:proc-1")
			assert.Equal(t, tc.want, row.Status)
		})
	}
}

func TestAProcessListThatCannotBeReadIsReadAgain(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.refuse(methodProcessList, "busy")
	r.startProcess(r.prompt("Serve."))
	row, _ := r.sink.BackgroundTask("hermes-process:proc-1")
	assert.Equal(t, bgtask.StatusRunning, row.Status, "the result of the call proves the process")
	r.gateway.reply(methodProcessList, object{"processes": []any{process("proc-1", "exited", object{"exit_code": 0})}})
	r.advance(processPollInterval)
	r.settle()
	row, _ = r.sink.BackgroundTask("hermes-process:proc-1")
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

func TestAForegroundCommandHasNoRow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Work.")
	for _, result := range []any{`{"output":"a","exit_code":0}`, "plain text", nil} {
		r.emit("tool.complete", admission, object{"tool_id": "c", "name": "terminal", "result": result})
	}
	r.settle()
	assert.Empty(t, r.sink.BackgroundTasks())
	assert.Empty(t, r.gateway.called(methodProcessList))
}
