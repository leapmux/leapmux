package opencode

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// openCodeRefusedRow decorates services so that the first write of one key
// fails for real, as an ordered sink reports a row that it cannot take. It
// sits above the output queue, so the queue does not hold the write.
type openCodeRefusedRow struct {
	agent.ProviderServices
	key     string
	refused atomic.Bool
}

func (services *openCodeRefusedRow) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	if services.key != "" && content.IdempotencyKey == services.key && !services.refused.Swap(true) {
		return errors.New("the store refused the row")
	}
	return services.ProviderServices.PersistMessage(source, content, span)
}

// openCodeHoldsEveryWrite fails the first attempt of every write, so the
// output queue holds each write until a later write or flush retries it.
func openCodeHoldsEveryWrite(string) bool { return true }

// openCodeLiveTurn drives one live turn with a lead input and a steer.
type openCodeLiveTurn struct {
	agent *Agent
	sink  *openCodeFailOnceSink
	mu    sync.Mutex
	// submitted holds the native IDs of the lead and the steer, in order.
	submitted []string
}

// newOpenCodeLiveTurn starts the turn. When held is true, the output queue
// holds every write at its first attempt.
func newOpenCodeLiveTurn(t *testing.T, held bool) *openCodeLiveTurn {
	t.Helper()
	turn := &openCodeLiveTurn{sink: &openCodeFailOnceSink{ControlSink: &agenttest.ControlSink{}}}
	if held {
		turn.sink.fails = openCodeHoldsEveryWrite
	}
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/session/ses_1/prompt":
			var prompt openCodePrompt
			assert.NoError(t, json.NewDecoder(request.Body).Decode(&prompt))
			turn.mu.Lock()
			turn.submitted = append(turn.submitted, prompt.ID)
			turn.mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"data":{"id":%q,"sessionID":"ses_1","type":"user"}}`, prompt.ID)
		case "/api/session/ses_1/message":
			turn.mu.Lock()
			lead, steer := turn.submitted[0], turn.submitted[1]
			turn.mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"data":[
				{"id":"msg_done","type":"idle","outcome":"succeeded"},
				{"id":"msg_b","type":"assistant","content":[{"type":"text","text":"after the steer"}],"time":{"completed":18}},
				{"id":%q,"type":"user"},
				{"id":"msg_a","type":"assistant","content":[
					{"type":"text","text":"first part"},
					{"type":"tool","id":"call_1","name":"read","state":{"status":"completed","input":{},"content":[{"type":"text","text":"file"}]}},
					{"type":"text","text":"second part"}],"time":{"completed":12}},
				{"id":%q,"type":"user"}
			],"cursor":{}}`, steer, lead)
		default:
			t.Errorf("unexpected OpenCode request %s %s", request.Method, request.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	turn.agent = assemblyAgentWithServices(t, rpc, openCodeOrderedServices(turn.sink))
	_, err := turn.agent.SendInput(agent.Input{Text: "lead prompt"})
	require.NoError(t, err)
	_, err = turn.agent.SteerInput(openCodeTestSteerRequest("queued-steer", "steer prompt"))
	require.NoError(t, err)
	return turn
}

// events returns the native events of the turn. Each one has a durable
// position, so the run records the last one that it finished.
func (turn *openCodeLiveTurn) events() []string {
	turn.mu.Lock()
	steer := turn.submitted[1]
	turn.mu.Unlock()
	data := []struct{ kind, fields string }{
		{"execution.started", ``},
		{"step.started", `"assistantMessageID":"msg_a"`},
		{"text.started", `"assistantMessageID":"msg_a","ordinal":0`},
		{"text.delta", `"assistantMessageID":"msg_a","ordinal":0,"delta":"first"`},
		{"text.ended", `"assistantMessageID":"msg_a","ordinal":0,"text":"first part"`},
		{"tool.input.started", `"assistantMessageID":"msg_a","id":"call_1","name":"read"`},
		{"tool.called", `"assistantMessageID":"msg_a","id":"call_1","input":{},"executed":false`},
		{"tool.progress", `"assistantMessageID":"msg_a","id":"call_1","metadata":{"step":1}`},
		{"tool.success", `"assistantMessageID":"msg_a","id":"call_1","executed":false,"content":[{"type":"text","text":"file"}]`},
		{"text.started", `"assistantMessageID":"msg_a","ordinal":1`},
		{"text.ended", `"assistantMessageID":"msg_a","ordinal":1,"text":"second part"`},
		{"step.ended", `"assistantMessageID":"msg_a","tokens":{"input":10,"output":5,"reasoning":0,"cache":{"read":0,"write":0}}`},
		{"retry.scheduled", `"assistantMessageID":"msg_retry","attempt":1,"at":0,"error":{"type":"provider.unknown","message":"Service unavailable"}`},
		{"step.started", `"assistantMessageID":"msg_b"`},
		{"step.first-token", `"assistantMessageID":"msg_b"`},
		{"text.ended", `"assistantMessageID":"msg_b","ordinal":0,"text":"after the steer"`},
		{"inbox.delivered", fmt.Sprintf(`"inboxID":%q`, steer)},
		{"step.ended", `"assistantMessageID":"msg_b","tokens":{"input":20,"output":7,"reasoning":0,"cache":{"read":0,"write":0}}`},
		{"execution.succeeded", ``},
	}
	events := make([]string, 0, len(data))
	for index, event := range data {
		id := fmt.Sprintf("evt_%d", index+1)
		if event.kind == "execution.succeeded" {
			id = "evt_done"
		}
		fields := `"sessionID":"ses_1"`
		if event.fields != "" {
			fields += "," + event.fields
		}
		events = append(events, fmt.Sprintf(`{"id":%q,"created":%d,"type":"session.%s","durable":{"aggregateID":"ses_1","seq":%d,"version":1},"data":{%s}}`, id, index+1, event.kind, index+1, fields))
	}
	return events
}

// state is what the events left behind once the store took every held write,
// with each native input ID replaced by its role, because each turn submits
// its own IDs.
func (turn *openCodeLiveTurn) state(t *testing.T) string {
	t.Helper()
	run := turn.agent.root
	require.NoError(t, run.sink.OutputQueue().Flush())
	run.mu.Lock()
	active, compacting := run.active, run.compacting
	run.mu.Unlock()
	var rows []string
	for _, row := range turn.sink.Messages() {
		rows = append(rows, row.IdempotencyKey+" "+string(row.Content))
	}
	var notes []string
	for _, note := range turn.sink.PersistedNotifications() {
		notes = append(notes, string(note.Content))
	}
	raw, err := json.Marshal(map[string]any{
		"rows": rows, "notes": notes, "leapmux": turn.sink.LeapMuxNotifications(),
		"sessionInfos": turn.sink.SessionInfos(), "steers": turn.sink.SteerResolutions(),
		"replies": turn.sink.NativeReplyTurns(), "active": active, "compacting": compacting,
		"lastSeq": run.lastSeq, "retryPending": run.retryResolution.Pending(),
	})
	require.NoError(t, err)
	state := string(raw)
	turn.mu.Lock()
	defer turn.mu.Unlock()
	for index, role := range []string{"lead", "steer"} {
		state = strings.ReplaceAll(state, turn.submitted[index], role)
	}
	return state
}

func TestOpenCodeToolStartDuringAnotherFlush(t *testing.T) {
	t.Parallel()
	turn := newOpenCodeLiveTurn(t, false)
	events := turn.events()
	for _, event := range events[:5] {
		require.NoError(t, turn.agent.acceptNativeEvent(t.Context(), []byte(event)))
	}
	run := turn.agent.root
	require.NoError(t, run.text.flushEnded(""))
	var err error
	run.sink.OutputQueue().RunOrAppendDeferred(agent.NewOutputOwner(), "another flush", func() {
		err = turn.agent.acceptNativeEvent(t.Context(), []byte(events[5]))
	})
	assert.NoError(t, err)
	assert.EqualValues(t, 6, run.lastSeq)
	require.Contains(t, run.tools.tools, openCodeToolIdentity{messageID: "msg_a", callID: "call_1"})
	require.NoError(t, turn.agent.acceptNativeEvent(t.Context(), []byte(events[6])))
}

func TestOpenCodeLiveEventsFinishTheirWorkBehindAHeldWrite(t *testing.T) {
	t.Parallel()
	plain := newOpenCodeLiveTurn(t, false)
	held := newOpenCodeLiveTurn(t, true)
	plainEvents, heldEvents := plain.events(), held.events()
	for index := range plainEvents {
		require.NoError(t, plain.agent.acceptNativeEvent(t.Context(), []byte(plainEvents[index])))
		err := held.agent.acceptNativeEvent(t.Context(), []byte(heldEvents[index]))
		assert.False(t, agent.OutputFailed(err), "event %d: a held write is not a failure: %v", index+1, err)
		require.Equal(t, plain.state(t), held.state(t), "event %d must finish its work behind a held write: %s", index+1, heldEvents[index])
	}
	assert.NotEmpty(t, held.sink.NativeReplyTurns())
	assert.Len(t, held.sink.SteerResolutions(), 1)
}

// newOpenCodeEndingRun starts a run with an open tool and unfinished text,
// so its end writes the tool result and the text. The output queue holds
// every write at its first attempt, and the tool row of refusedKey fails for
// real.
func newOpenCodeEndingRun(t *testing.T, refusedKey string) (*Agent, *agenttest.ControlSink) {
	t.Helper()
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, request *http.Request) {
		t.Errorf("unexpected OpenCode request %s %s", request.Method, request.URL)
		w.WriteHeader(http.StatusNotFound)
	})
	sink := &openCodeFailOnceSink{ControlSink: &agenttest.ControlSink{}, fails: openCodeHoldsEveryWrite}
	a := assemblyAgentWithServices(t, rpc, openCodeOrderedServices(sink))
	a.root.tools.sink = &openCodeRefusedRow{ProviderServices: a.root.tools.sink, key: refusedKey}
	for _, event := range []string{
		`{"id":"evt_1","created":1,"type":"session.tool.input.started","data":{"sessionID":"ses_1","assistantMessageID":"msg_a","id":"call_1","name":"read"}}`,
		`{"id":"evt_2","created":2,"type":"session.tool.called","data":{"sessionID":"ses_1","assistantMessageID":"msg_a","id":"call_1","input":{},"executed":false}}`,
		`{"id":"evt_3","created":3,"type":"session.text.delta","data":{"sessionID":"ses_1","assistantMessageID":"msg_a","ordinal":0,"delta":"unfinished"}}`,
	} {
		require.False(t, agent.OutputFailed(a.acceptNativeEvent(t.Context(), []byte(event))))
	}
	return a, sink.ControlSink
}

func TestOpenCodeRunEndKeepsARealFailureBesideAHeldWrite(t *testing.T) {
	t.Parallel()
	a, sink := newOpenCodeEndingRun(t, openCodeToolSpanID("msg_a", "call_1")+":result")
	err := a.acceptNativeEvent(t.Context(), []byte(`{"id":"evt_deleted","created":4,"type":"session.deleted","data":{"sessionID":"ses_1"}}`))
	assert.True(t, agent.OutputFailed(err), "the failed tool result must not pass as held: %v", err)
	require.NoError(t, a.root.sink.OutputQueue().Flush())
	assert.Contains(t, openCodeRowTexts(sink), "unfinished", "the held text still lands")
}

func TestOpenCodeShutdownReportsOnlyARealFailure(t *testing.T) {
	t.Parallel()
	t.Run("only held writes", func(t *testing.T) {
		t.Parallel()
		a, sink := newOpenCodeEndingRun(t, "")
		a.dispatch.Lock()
		err := a.finishNativeOutputs(agent.MessageCompletionInterrupted)
		a.dispatch.Unlock()
		assert.NoError(t, err, "a held write is not a failure to finish the transcript")
		require.NoError(t, a.root.sink.OutputQueue().Flush())
		assert.Contains(t, openCodeRowTexts(sink), "unfinished")
	})
	t.Run("a real failure beside a held write", func(t *testing.T) {
		t.Parallel()
		a, _ := newOpenCodeEndingRun(t, openCodeToolSpanID("msg_a", "call_1")+":result")
		a.dispatch.Lock()
		err := a.finishNativeOutputs(agent.MessageCompletionInterrupted)
		a.dispatch.Unlock()
		assert.True(t, agent.OutputFailed(err), "the failed tool result must not pass as held: %v", err)
	})
}
