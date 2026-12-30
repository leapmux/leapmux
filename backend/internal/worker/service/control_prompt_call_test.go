package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// callCase is a program whose request states only the ID of its call. What the call does stands in the row of the call.
type callCase struct {
	provider leapmuxv1.AgentProvider
	request  string
	// row is the opening row of the call with the number n, which states the text "call-<n>".
	row func(n int) agent.MessageContent
}

// callCases returns each program whose prompt reads the row of its call (agent.ControlRequestInput.SpanRequest). Every
// call has the ID agenttest.ShellCallID.
func callCases() []callCase {
	textRow := func(format string) func(int) agent.MessageContent {
		return func(n int) agent.MessageContent {
			return agent.MessageContent{Original: fmt.Appendf(nil, format, n)}
		}
	}
	cases := []callCase{
		{
			provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			request:  `{"id":7,"method":"` + contracts.CodexMethodFileChangeRequestApproval + `","params":{"itemId":"c1"}}`,
			row:      textRow(`{"` + contracts.CodexItemEnvelope + `":{"id":"c1","type":"fileChange","changes":[{"path":"/w/call-%d","kind":{"type":"add"},"diff":"x"}]}}`),
		},
		{
			provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
			request:  `{"id":5,"method":"session/request_permission","params":{"toolCall":{"toolCallId":"c1"},"options":[{"optionId":"allow-once","kind":"allow_once","name":"Yes"}]}}`,
			row:      textRow(`{"sessionUpdate":"tool_call","toolCallId":"c1","kind":"execute","rawInput":{"command":"echo call-%d"}}`),
		},
	}
	for _, c := range agenttest.ShellCommandCases() {
		switch c.Provider {
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN, leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS:
		default:
			continue
		}
		if c.Command == "" {
			continue
		}
		cases = append(cases, callCase{provider: c.Provider, request: c.Request, row: func(n int) agent.MessageContent {
			row := c.Row.Clone()
			row.Original = []byte(strings.ReplaceAll(string(row.Original), "Use the port 4327", fmt.Sprintf("call-%d", n)))
			return row
		}})
	}
	return cases
}

var (
	callOpens = agent.SpanInfo{SpanID: agenttest.ShellCallID, SpanType: "tool", Opening: true}
	callEnds  = agent.SpanInfo{SpanID: agenttest.ShellCallID, SpanType: "tool", Closing: true}
)

// callFixture is an agent whose program asks about its calls.
type callFixture struct {
	callCase
	t         *testing.T
	svc       *Service
	d         *testServiceDispatcher
	sink      agent.ProviderServices
	requestID string
}

func newCallFixture(t *testing.T, c callCase) *callFixture {
	t.Helper()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: c.provider}))
	f := &callFixture{callCase: c, t: t, svc: svc, d: d}
	f.start()
	var ok bool
	f.requestID, ok = svc.Agents.Registry().Plugin(c.provider).ControlRequestKey([]byte(c.request), "session-1")
	require.True(t, ok)
	return f
}

// forEachCallCase runs a test for each program whose prompt reads the row of its call.
func forEachCallCase(t *testing.T, run func(f *callFixture)) {
	t.Helper()
	for _, c := range callCases() {
		t.Run(c.provider.String(), func(t *testing.T) {
			t.Parallel()
			run(newCallFixture(t, c))
		})
	}
}

// start starts the process of the agent, or starts it again.
func (f *callFixture) start() {
	f.sink = newTestRootOutputSink(f.t, f.svc.Output, "agent-1", f.provider)
	f.sink.UpdateSessionID("session-1")
	f.sink.SetTurnState(agent.TurnState{Active: true}, 1)
}

// persist stores a row. A request can get its new claim in the background (transcriptOwner.beginCall).
func (f *callFixture) persist(content agent.MessageContent, span agent.SpanInfo) {
	f.t.Helper()
	require.NoError(f.t, f.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, span))
	f.svc.Output.WaitActivityRefreshes()
}

// open stores the opening row of the call with the number n.
func (f *callFixture) open(n int) { f.t.Helper(); f.persist(f.row(n), callOpens) }

// end stores the row of the result of the call that runs.
func (f *callFixture) end() {
	f.t.Helper()
	f.persist(agent.MessageContent{Original: []byte(`{"result":"done"}`)}, callEnds)
}

// ask publishes the request of the program. An empty instance is a program that states none.
func (f *callFixture) ask(instance string) {
	f.t.Helper()
	require.NoError(f.t, f.sink.PublishControlRequest(agent.ControlRequest{
		RequestID: f.requestID, InstanceID: instance, Payload: []byte(f.request), SpanID: agenttest.ShellCallID,
	}))
}

// pending returns the one request that waits for the user.
func (f *callFixture) pending() *leapmuxv1.AgentControlRequest {
	f.t.Helper()
	row, err := f.svc.Queries.GetAgentByID(f.t.Context(), "agent-1")
	require.NoError(f.t, err)
	listed, err := f.svc.listControlRequests(row)
	require.NoError(f.t, err)
	require.Len(f.t, listed.GetRequests(), 1)
	return listed.GetRequests()[0]
}

// assertStates checks that a prompt states the call with the number n and no other one. The number 0 means that the
// prompt states no call, and that it says so.
func (f *callFixture) assertStates(n int, prompt *leapmuxv1.ControlPrompt) {
	f.t.Helper()
	encoded, err := protojson.Marshal(prompt)
	require.NoError(f.t, err)
	for call := 1; call <= 4; call++ {
		if text := fmt.Sprintf("call-%d", call); call == n {
			assert.Contains(f.t, string(encoded), text)
		} else {
			assert.NotContains(f.t, string(encoded), text)
		}
	}
	permission := prompt.GetPermission()
	unknown := permission.GetCall().GetIncomplete()
	if f.provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX {
		unknown = permission.GetFileChanges() != nil && len(permission.GetFileChanges().GetChanges()) == 0
	}
	assert.Equal(f.t, n == 0, unknown, "the prompt says that LeapMux does not know every argument: %s", encoded)
}

// A model can give a later call the ID of an earlier one. The user must see the call that the answer is for.
func TestControlPrompt_StatesTheCallThatRuns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		earlier func(f *callFixture)
	}{
		{"the only call", func(*callFixture) {}},
		{"an earlier call with a result", func(f *callFixture) { f.open(1); f.end() }},
		{"an earlier call without a result", func(f *callFixture) { f.open(1) }},
		{"two earlier calls", func(f *callFixture) { f.open(1); f.end(); f.open(3); f.end() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			forEachCallCase(t, func(f *callFixture) {
				tc.earlier(f)
				f.open(2)
				f.ask("instance-1")
				f.assertStates(2, f.pending().GetPrompt())
			})
		})
	}
}

// A program can ask before LeapMux has the row of the call. The row of an earlier call with the same ID never takes its
// place, and the prompt gets the right row as soon as it arrives.
func TestControlPrompt_ARequestBeforeTheRowOfItsCall(t *testing.T) {
	t.Parallel()
	capture := func(f *callFixture, content agent.MessageContent, span agent.SpanInfo) agent.MessageContent {
		return f.sink.CaptureMessage(content, span)
	}
	for _, tc := range []struct {
		name string
		// earlier brings the calls of the past, and returns what the output queue writes after the request.
		earlier func(f *callFixture) (late func())
	}{
		{"the first call", func(f *callFixture) func() { return func() { f.open(2) } }},
		{"after a call with a result", func(f *callFixture) func() {
			f.open(1)
			f.end()
			return func() { f.open(2) }
		}},
		{"after a call without a result, while the new row waits in the output queue", func(f *callFixture) func() {
			f.open(1)
			second := capture(f, f.row(2), callOpens)
			return func() { f.persist(second, callOpens) }
		}},
		{"after a call whose result still waits in the output queue", func(f *callFixture) func() {
			f.open(1)
			result := capture(f, agent.MessageContent{Original: []byte(`{}`)}, callEnds)
			return func() { f.persist(result, callEnds); f.open(2) }
		}},
		{"while the rows of both calls wait in the output queue", func(f *callFixture) func() {
			first := capture(f, f.row(1), callOpens)
			result := capture(f, agent.MessageContent{Original: []byte(`{}`)}, callEnds)
			second := capture(f, f.row(2), callOpens)
			f.persist(first, callOpens)
			return func() { f.persist(result, callEnds); f.persist(second, callOpens) }
		}},
		{"while every row waits in the output queue", func(f *callFixture) func() {
			first := capture(f, f.row(1), callOpens)
			result := capture(f, agent.MessageContent{Original: []byte(`{}`)}, callEnds)
			second := capture(f, f.row(2), callOpens)
			return func() {
				f.persist(first, callOpens)
				f.assertStates(0, f.pending().GetPrompt())
				f.persist(result, callEnds)
				f.persist(second, callOpens)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			forEachCallCase(t, func(f *callFixture) {
				late := tc.earlier(f)
				f.ask("")
				asked := f.pending()
				f.assertStates(0, asked.GetPrompt())
				shown := newControlPublicationRecorder(f.t, f.svc, "agent-1")
				late()
				f.assertStates(2, f.pending().GetPrompt())
				require.Len(f.t, shown.latestControls(), 1)
				f.assertStates(2, shown.latestControls()[0].GetPrompt())

				f.ask("")
				again := f.pending()
				f.assertStates(2, again.GetPrompt())
				assert.Equal(f.t, asked.GetClaimToken(), again.GetClaimToken(), "it is the same request")
			})
		})
	}
}

// A request that arrived before the row of its call stays with this call. Another call that takes the ID, such as one of
// two parallel calls, never lends its text to the request.
func TestControlPrompt_AnEarlyRequestStaysWithItsCall(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// steps are what the output does after the request. Each one returns the call that the prompt states then.
		steps func(f *callFixture) []func() int
	}{
		{"the program asks before it announces the call", func(f *callFixture) []func() int {
			return []func() int{
				func() int { f.open(1); return 1 },
				func() int { f.open(2); return 0 },
			}
		}},
		{"the second call starts after the row of the first one", func(f *callFixture) []func() int {
			first := f.sink.CaptureMessage(f.row(1), callOpens)
			return []func() int{
				func() int { f.persist(first, callOpens); return 1 },
				func() int { f.open(2); return 0 },
			}
		}},
		{"both rows wait in the output queue", func(f *callFixture) []func() int {
			first, second := f.sink.CaptureMessage(f.row(1), callOpens), agent.MessageContent{}
			return []func() int{
				func() int { second = f.sink.CaptureMessage(f.row(2), callOpens); return 0 },
				func() int { f.persist(first, callOpens); return 0 },
				func() int { f.persist(second, callOpens); return 0 },
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			forEachCallCase(t, func(f *callFixture) {
				steps := tc.steps(f)
				f.ask("")
				asked := f.pending()
				f.assertStates(0, asked.GetPrompt())
				shown := newControlPublicationRecorder(f.t, f.svc, "agent-1")
				for _, step := range steps {
					states := step()
					f.assertStates(states, f.pending().GetPrompt())
				}
				require.Len(f.t, shown.latestControls(), 1)
				f.assertStates(0, shown.latestControls()[0].GetPrompt())
				f.end()
				f.assertStates(0, f.pending().GetPrompt())

				f.open(3)
				f.ask("")
				again := f.pending()
				f.assertStates(3, again.GetPrompt())
				assert.NotEqual(f.t, asked.GetClaimToken(), again.GetClaimToken(), "the program asks about another call")
			})
		})
	}
}

// Nobody can tell the early request of a second call from a request of the first one while the first one runs. The
// prompt stops stating the first call as soon as the second one starts, and the request gets a new claim. So a device
// that still shows the first call cannot allow the second one.
func TestControlPrompt_AnotherCallTakesTheIDOfACallThatRuns(t *testing.T) {
	t.Parallel()
	for _, waits := range []bool{false, true} {
		t.Run(fmt.Sprintf("the row of the second call waits in the output queue: %t", waits), func(t *testing.T) {
			t.Parallel()
			forEachCallCase(t, func(f *callFixture) {
				delivered, asked := f.countDeliveries(), f.countAttention()
				f.open(1)
				f.ask("")
				first := f.pending()
				f.assertStates(1, first.GetPrompt())
				shown := newControlPublicationRecorder(f.t, f.svc, "agent-1")
				row := f.row(2)
				if waits {
					row = f.sink.CaptureMessage(row, callOpens)
					f.svc.Output.WaitActivityRefreshes()
					assert.NotEqual(f.t, first.GetClaimToken(), f.pending().GetClaimToken(), "the first claim ends before the row is stored")
				}
				f.persist(row, callOpens)
				second := f.pending()
				f.assertStates(0, second.GetPrompt())
				assert.NotEqual(f.t, first.GetClaimToken(), second.GetClaimToken())
				require.Len(f.t, shown.latestControls(), 1)
				f.assertStates(0, shown.latestControls()[0].GetPrompt())
				assert.Equal(f.t, second.GetClaimToken(), shown.latestControls()[0].GetClaimToken())

				f.open(3)
				assert.Equal(f.t, second.GetClaimToken(), f.pending().GetClaimToken(), "the prompt did not change again")
				require.Len(f.t, shown.cancellationSnapshot(), 1)
				assert.Equal(f.t, first.GetClaimToken(), shown.cancellationSnapshot()[0].ClaimToken)
				assert.Equal(f.t, 2, asked())

				assert.Equal(f.t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, f.allow(first.GetClaimToken()).GetState())
				assert.Zero(f.t, delivered(), "the answer to the first prompt does not count")

				f.ask("")
				again := f.pending()
				f.assertStates(3, again.GetPrompt())
				assert.NotEqual(f.t, second.GetClaimToken(), again.GetClaimToken(), "the program asks about another call")
				assert.Equal(f.t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, f.allow(again.GetClaimToken()).GetState())
				assert.Equal(f.t, 1, delivered())
			})
		})
	}
}

// countDeliveries lets the program take each answer, and returns a function that counts them.
func (f *callFixture) countDeliveries() func() int {
	var count atomic.Int64
	f.svc.sendControlResponseFn = func(string, agent.RawInput) error { count.Add(1); return nil }
	return func() int { return int(count.Load()) }
}

// afterEachControlRequest calls fn after each control request that asks for the user.
func afterEachControlRequest(svc *Service, fn func()) {
	controlsChanged := svc.Output.onControlsChanged
	svc.Output.onControlsChanged = func(agentID string, requested bool) {
		controlsChanged(agentID, requested)
		if requested {
			fn()
		}
	}
}

// countAttention returns a function that counts how often a request asked for the user.
func (f *callFixture) countAttention() func() int {
	var count atomic.Int64
	afterEachControlRequest(f.svc, func() { count.Add(1) })
	return func() int { return int(count.Load()) }
}

// A normal call keeps the claim of its request until the answer, whatever the program does meanwhile.
func TestControlPrompt_ANormalCallKeepsItsClaim(t *testing.T) {
	t.Parallel()
	forEachCallCase(t, func(f *callFixture) {
		asked := f.countAttention()
		f.open(1)
		f.ask("instance-1")
		shown := newControlPublicationRecorder(f.t, f.svc, "agent-1")
		other := agent.SpanInfo{SpanID: "c2", SpanType: "tool", Opening: true}
		f.persist(f.row(2), other)
		f.persist(f.row(2), other)
		f.persist(agent.MessageContent{Original: []byte(`{}`)}, agent.SpanInfo{SpanID: "c2", SpanType: "tool", Closing: true})
		f.persist(f.row(3), agent.SpanInfo{SpanID: agenttest.ShellCallID, SpanType: "tool"})
		f.persist(agent.MessageContent{Original: []byte(`{}`)}, agent.SpanInfo{})
		f.ask("instance-1")
		f.end()
		f.ask("instance-1")
		assert.Equal(f.t, "instance-1", f.pending().GetClaimToken())
		f.assertStates(1, f.pending().GetPrompt())
		assert.Empty(f.t, shown.cancellationSnapshot())
		assert.Equal(f.t, 1, asked())
	})
}

// The first form of Grok Build states only the ID. The real one states every argument, so the prompt stays the same when
// another call takes the ID, and so does the claim.
func TestControlPrompt_ARequestThatStatesItsCall(t *testing.T) {
	t.Parallel()
	for name, event := range map[string]func(f *callFixture){
		"another call takes the ID":   func(f *callFixture) { f.open(2) },
		"the row of the call changes": func(f *callFixture) { f.announceAgain(2) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			forEachRevisedCallCase(t, func(f *callFixture) {
				if f.provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD {
					return
				}
				f.request = strings.Replace(f.request, `"toolCallId":"c1"`, `"toolCallId":"c1","kind":"execute","rawInput":{"command":"echo call-1"}`, 1)
				f.open(1)
				f.ask("instance-1")
				shown := newControlPublicationRecorder(f.t, f.svc, "agent-1")
				event(f)
				assert.Equal(f.t, "instance-1", f.pending().GetClaimToken())
				f.assertStates(1, f.pending().GetPrompt())
				assert.Empty(f.t, shown.cancellationSnapshot())
				assert.Empty(f.t, f.svc.Output.controls.blockingWhere("agent-1", func(record blockingControlRecord) bool { return record.lostRow != 0 }), "nothing waits for a new claim")
			})
		})
	}
}

// Another call takes the ID while the answer of the user is on its way, and the delivery fails. The request waits again.
func TestControlPrompt_AnotherCallTakesTheIDBeforeTheDeliveryFails(t *testing.T) {
	t.Parallel()
	forEachCallCase(t, func(f *callFixture) {
		f.open(1)
		f.ask("instance-1")
		f.svc.sendControlResponseFn = func(string, agent.RawInput) error {
			f.open(2)
			assert.Equal(f.t, "instance-1", f.pending().GetClaimToken(), "the Worker finds the request by the claim of the answer")
			return assert.AnError
		}
		assert.NotEmpty(f.t, f.allow("instance-1").GetError())
		again := f.pending()
		f.assertStates(0, again.GetPrompt())
		assert.Equal(f.t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, again.GetResponseState())
		assert.NotEqual(f.t, "instance-1", again.GetClaimToken())

		delivered := f.countDeliveries()
		assert.Equal(f.t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, f.allow("instance-1").GetState())
		assert.Zero(f.t, delivered())
		assert.Equal(f.t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, f.allow(again.GetClaimToken()).GetState())
		assert.Equal(f.t, 1, delivered())
	})
}

// snapshotPrompt returns the prompt that a device gets when it connects.
func (f *callFixture) snapshotPrompt() *leapmuxv1.ControlPrompt {
	f.t.Helper()
	snapshot, err := f.svc.buildPrivateEventsSnapshot(f.t.Context(), channel.LocalAgentCaller(f.svc.RegisteredBy()), PrivateSubscribeOptions{
		Domains: map[leapmuxv1.WorkerStateDomain]bool{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS: true},
	})
	require.NoError(f.t, err)
	var requests []*leapmuxv1.AgentControlRequest
	for _, update := range snapshot.Updates {
		requests = append(requests, update.GetAgentControls().GetRequests()...)
	}
	require.Len(f.t, requests, 1)
	return requests[0].GetPrompt()
}

// A device that connects gets the prompt from a snapshot, and not from the list of one agent.
func TestControlPrompt_InTheSnapshotOfADevice(t *testing.T) {
	t.Parallel()
	forEachCallCase(t, func(f *callFixture) {
		f.ask("")
		f.assertStates(0, f.snapshotPrompt())
		f.open(1)
		f.assertStates(1, f.snapshotPrompt())
		f.open(2)
		f.assertStates(0, f.snapshotPrompt())
	})
}

// The record of an answer states the call also when the program asked before the row of the call.
func TestControlPrompt_OfAnAnswerToAnEarlyRequest(t *testing.T) {
	t.Parallel()
	forEachCallCase(t, func(f *callFixture) {
		f.ask("instance-1")
		f.open(2)
		f.svc.sendControlResponseFn = func(string, agent.RawInput) error { return nil }
		assert.Equal(f.t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, f.allow("instance-1").GetState())
		f.assertStates(2, recordedControlPrompt(f.t, f.svc))
	})
}

// A program can publish its own instance again for the call that took the ID.
func TestControlPrompt_TheSameInstanceForAnotherCall(t *testing.T) {
	t.Parallel()
	forEachCallCase(t, func(f *callFixture) {
		f.open(1)
		f.ask("instance-1")
		f.ask("instance-1")
		assert.Equal(f.t, "instance-1", f.pending().GetClaimToken(), "the same call")
		f.open(2)
		f.ask("instance-1")
		second := f.pending()
		f.assertStates(2, second.GetPrompt())
		assert.NotEqual(f.t, "instance-1", second.GetClaimToken(), "an answer to the first prompt does not count for the second one")
		f.ask("instance-1")
		assert.Equal(f.t, second.GetClaimToken(), f.pending().GetClaimToken(), "the same call")
	})
}

// A call can start while the Worker publishes a request. The request then has no place in the store yet, so the call
// does not find it.
func TestControlPrompt_ACallThatStartsDuringThePublication(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		earlier func(f *callFixture)
		starts  int
		states  int
	}{
		{"the call of the request", func(*callFixture) {}, 1, 1},
		{"another call with the ID", func(f *callFixture) { f.open(1) }, 2, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			forEachCallCase(t, func(f *callFixture) {
				tc.earlier(f)
				var announced []*leapmuxv1.ControlPrompt
				record := f.svc.Watchers.recordAgentFact
				f.svc.Watchers.recordAgentFact = func(id string, fact semanticevents.AgentFactInput) {
					if fact.ControlRequest != nil {
						announced = append(announced, fact.ControlRequest.GetPrompt())
					}
					if record != nil {
						record(id, fact)
					}
				}
				st, _, release := f.svc.Output.lockControlMutation("agent-1", "agent-1")
				published := make(chan error, 1)
				go func() {
					published <- f.sink.PublishControlRequest(agent.ControlRequest{
						RequestID: f.requestID, InstanceID: "instance-1", Payload: []byte(f.request), SpanID: agenttest.ShellCallID,
					})
				}()
				require.Eventually(f.t, func() bool {
					st.mu.Lock()
					defer st.mu.Unlock()
					return st.controlMutations == 2
				}, inputQueueWait, time.Millisecond, "the publication waits for its turn")
				f.open(tc.starts)
				release()
				require.NoError(f.t, <-published)
				f.assertStates(tc.states, f.pending().GetPrompt())
				require.Len(f.t, announced, 1)
				f.assertStates(tc.states, announced[0])
				if tc.states == 0 {
					f.open(3)
					assert.Equal(f.t, "instance-1", f.pending().GetClaimToken(), "no prompt stated a call under this claim")
				}
			})
		})
	}
}

// forEachRevisedCallCase runs a test for each program whose adapter changes the row of a call that runs, when the
// program announces the call again (acp.Base).
func forEachRevisedCallCase(t *testing.T, run func(f *callFixture)) {
	t.Helper()
	for _, c := range callCases() {
		if c.provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN && c.provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD {
			continue
		}
		t.Run(c.provider.String(), func(t *testing.T) {
			t.Parallel()
			run(newCallFixture(t, c))
		})
	}
}

// revise changes one field of the row of the call that runs, as the adapter does for a second announcement of the call.
func (f *callFixture) revise(key string, value json.RawMessage) {
	f.t.Helper()
	row, err := f.sink.ReadToolRequest(agenttest.ShellCallID)
	require.NoError(f.t, err)
	var original map[string]json.RawMessage
	require.NoError(f.t, json.Unmarshal(row.Content.Original, &original))
	supplement := acp.NewToolSupplement(original)
	if len(row.Content.Supplemental) > 0 {
		require.NoError(f.t, json.Unmarshal(row.Content.Supplemental, &supplement))
	}
	supplement[key] = value
	encoded, err := json.Marshal(supplement)
	require.NoError(f.t, err)
	changed, err := f.sink.EnrichMessage(agent.MessageEnrichment{
		SpanID: agenttest.ShellCallID, OriginalContent: row.Content.Original, PreviousRevision: row.Revision, SupplementalContent: encoded,
	})
	require.NoError(f.t, err)
	require.True(f.t, changed)
}

// announceAgain gives the row of the call that runs the arguments of the call with the number n.
func (f *callFixture) announceAgain(n int) {
	f.t.Helper()
	var row map[string]json.RawMessage
	require.NoError(f.t, json.Unmarshal(f.row(n).Original, &row))
	f.revise(contracts.ACPSupplementRequestRawInput, row[contracts.ACPSupplementRequestRawInput])
}

// allow answers one instance of the request with the option that allows it once.
func (f *callFixture) allow(claim string) *leapmuxv1.AnswerControlResponse {
	f.t.Helper()
	response, errs := answerControl(f.t, f.d, &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: f.requestID, ClaimToken: claim,
		Decision: permissionDecisionOf(soleAllowOnce(f.pending().GetPrompt().GetPermission().GetOptions()), ""),
	})
	require.Empty(f.t, errs)
	return response
}

// The row of a call can get other arguments while the user looks at the prompt: the program announces the call in
// another form, or it announces a second call with the same ID. Nobody can tell the two cases apart, so the prompt states
// no call then, and an answer to the old prompt does not count.
func TestControlPrompt_TheRowOfTheCallChanges(t *testing.T) {
	t.Parallel()
	for _, instance := range []string{"instance-1", ""} {
		t.Run(fmt.Sprintf("the instance of the program: %q", instance), func(t *testing.T) {
			t.Parallel()
			forEachRevisedCallCase(t, func(f *callFixture) {
				var delivered []agent.RawInput
				f.svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
					delivered = append(delivered, answer)
					return nil
				}
				var asked int
				afterEachControlRequest(f.svc, func() { asked++ })
				f.open(1)
				f.ask(instance)
				first := f.pending()
				f.assertStates(1, first.GetPrompt())
				shown := newControlPublicationRecorder(f.t, f.svc, "agent-1")

				f.announceAgain(2)
				second := f.pending()
				f.assertStates(0, second.GetPrompt())
				assert.NotEqual(f.t, first.GetClaimToken(), second.GetClaimToken())
				assert.Equal(f.t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, second.GetResponseState())
				require.Len(f.t, shown.latestControls(), 1, "the user sees the change at once")
				f.assertStates(0, shown.latestControls()[0].GetPrompt())
				assert.Equal(f.t, second.GetClaimToken(), shown.latestControls()[0].GetClaimToken())
				require.Len(f.t, shown.cancellationSnapshot(), 1)
				assert.Equal(f.t, first.GetClaimToken(), shown.cancellationSnapshot()[0].ClaimToken)
				assert.Equal(f.t, 2, asked, "the user must look again")

				assert.Equal(f.t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, f.allow(first.GetClaimToken()).GetState())
				assert.Empty(f.t, delivered, "the answer to the old prompt does not count")

				f.announceAgain(3)
				assert.Equal(f.t, second.GetClaimToken(), f.pending().GetClaimToken(), "the prompt did not change again")
				f.assertStates(0, f.pending().GetPrompt())

				assert.Equal(f.t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, f.allow(second.GetClaimToken()).GetState())
				require.Len(f.t, delivered, 1)
				want := first.GetClaimToken()
				assert.Equal(f.t, want, delivered[0].ControlInstanceID, "the program knows the request by its first instance")
				f.assertStates(0, recordedControlPrompt(f.t, f.svc))
			})
		})
	}
}

// The request of the second call must not bring its text into the prompt of the first one. Nobody knows which call the
// second request is about either.
func TestControlPrompt_TheRequestOfACallThatTookTheRow(t *testing.T) {
	t.Parallel()
	forEachRevisedCallCase(t, func(f *callFixture) {
		f.open(1)
		f.ask("instance-1")
		f.announceAgain(2)
		payload := strings.Replace(f.request, `"id":`, `"id":4`, 1)
		require.NotEqual(f.t, f.request, payload)
		secondID, ok := f.svc.Agents.Registry().Plugin(f.provider).ControlRequestKey([]byte(payload), "session-1")
		require.True(f.t, ok)
		require.NoError(f.t, f.sink.PublishControlRequest(agent.ControlRequest{
			RequestID: secondID, InstanceID: "instance-2", Payload: []byte(payload), SpanID: agenttest.ShellCallID,
		}))
		row, err := f.svc.Queries.GetAgentByID(f.t.Context(), "agent-1")
		require.NoError(f.t, err)
		listed, err := f.svc.listControlRequests(row)
		require.NoError(f.t, err)
		require.Len(f.t, listed.GetRequests(), 2)
		for _, request := range listed.GetRequests() {
			f.assertStates(0, request.GetPrompt())
			if request.GetRequestId() == secondID {
				assert.Equal(f.t, "instance-2", request.GetClaimToken())
			} else {
				assert.NotEqual(f.t, "instance-1", request.GetClaimToken())
			}
		}
	})
}

// The program knows a request by its own instance, also after the user got another claim.
func TestControlPrompt_TheProgramEndsARequestWhoseRowChanged(t *testing.T) {
	t.Parallel()
	forEachRevisedCallCase(t, func(f *callFixture) {
		f.open(1)
		f.ask("instance-1")
		f.announceAgain(2)
		claim := f.pending().GetClaimToken()
		shown := newControlPublicationRecorder(f.t, f.svc, "agent-1")

		// The program publishes the same instance again. Still nobody knows the call, so nothing is new for the user.
		f.ask("instance-1")
		f.assertStates(0, f.pending().GetPrompt())
		assert.Equal(f.t, claim, f.pending().GetClaimToken())
		require.NoError(f.t, f.sink.SetNativeControlInputs(agent.NativeControlInputs{
			SessionID: "session-1", RequestID: f.requestID, InstanceID: "instance-1", InputIDs: []string{"input-1"},
		}))
		assert.True(f.t, f.svc.Output.controls.hasBlockingControlForInput("agent-1", "session-1", "", "input-1"))

		f.sink.CancelControlRequestInstance(f.requestID, "instance-2")
		require.NotNil(f.t, f.pending())
		f.sink.CancelControlRequestInstance(f.requestID, "instance-1")
		assert.Empty(f.t, shown.latestControls())
		require.Len(f.t, shown.cancellationSnapshot(), 1)
		assert.Equal(f.t, claim, shown.cancellationSnapshot()[0].ClaimToken)
	})
}

// The program can repeat a request after its call ended, or in another turn. It is the same request for the user.
func TestControlPrompt_ARepeatedRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		instance string
		steps    func(f *callFixture)
		states   int
	}{
		{"the call ended", "", func(f *callFixture) { f.open(1); f.sink.CloseSpan(agenttest.ShellCallID) }, 1},
		{"another call took the ID, and it ended", "", func(f *callFixture) { f.open(1); f.open(2); f.end() }, 0},
		{"another turn, for an instance of the program", "instance-1", func(f *callFixture) {
			f.open(1)
			f.sink.SetTurnState(agent.TurnState{}, 2)
			f.sink.SetTurnState(agent.TurnState{Active: true}, 3)
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			forEachCallCase(t, func(f *callFixture) {
				f.ask(tc.instance)
				tc.steps(f)
				claim := f.pending().GetClaimToken()
				f.assertStates(tc.states, f.pending().GetPrompt())
				f.ask(tc.instance)
				assert.Equal(f.t, claim, f.pending().GetClaimToken())
				f.assertStates(tc.states, f.pending().GetPrompt())
			})
		})
	}
}

// A stop ends the request under its new claim also, and in a later turn too.
func TestControlPrompt_AStopEndsARequestWhoseRowChanged(t *testing.T) {
	t.Parallel()
	forEachRevisedCallCase(t, func(f *callFixture) {
		f.svc.Agents.PutAgentForTest("agent-1", agenttest.NewRunningAgent("agent-1"))
		f.open(1)
		f.ask("instance-1")
		stop := f.svc.Output.NoteAgentStopRequested("agent-1", "agent-1")
		target, err := f.svc.Agents.CaptureStopTarget("agent-1")
		require.NoError(f.t, err)
		f.sink.SetTurnState(agent.TurnState{}, 2)
		f.sink.SetTurnState(agent.TurnState{Active: true}, 3)
		f.announceAgain(2)
		f.assertStates(0, f.pending().GetPrompt())
		shown := newControlPublicationRecorder(f.t, f.svc, "agent-1")
		stop.Delivered(target)
		assert.Empty(f.t, shown.latestControls())
		assert.False(f.t, f.svc.Output.controls.hasBlocking("agent-1"))
	})
}

// Devin sends a preview of a call and then the validated call, and it asks after both. Later changes of the row that say
// nothing new do not disturb the user.
func TestControlPrompt_AChangeOfTheRowThatSaysNothingNew(t *testing.T) {
	t.Parallel()
	const (
		arguments = `{"command":"echo call-2 && ls","timeout":5}`
		reordered = `{ "timeout": 5, "command": "echo call-2 && ls" }`
	)
	forEachRevisedCallCase(t, func(f *callFixture) {
		content := f.row(2)
		var row map[string]json.RawMessage
		require.NoError(f.t, json.Unmarshal(content.Original, &row))
		row[contracts.ACPSupplementRequestRawInput] = json.RawMessage(arguments)
		var encoded strings.Builder
		encoder := json.NewEncoder(&encoded)
		encoder.SetEscapeHTML(false)
		require.NoError(f.t, encoder.Encode(row))
		f.persist(agent.MessageContent{Original: []byte(encoded.String())}, callOpens)
		f.ask("instance-1")
		f.assertStates(2, f.pending().GetPrompt())
		shown := newControlPublicationRecorder(f.t, f.svc, "agent-1")

		f.revise(contracts.ACPSupplementRequestLocations, json.RawMessage(`[{"path":"/w/a"}]`))
		f.revise(contracts.ACPSupplementRequestRawInput, json.RawMessage(reordered))
		assert.Equal(f.t, "instance-1", f.pending().GetClaimToken())
		f.assertStates(2, f.pending().GetPrompt())
		assert.Empty(f.t, shown.cancellationSnapshot())
	})
	forEachCallCase(t, func(f *callFixture) {
		f.open(2)
		f.ask("instance-1")
		row, err := f.sink.ReadToolRequest(agenttest.ShellCallID)
		require.NoError(f.t, err)
		changed, err := f.sink.EnrichMessage(agent.MessageEnrichment{
			SpanID: agenttest.ShellCallID, OriginalContent: row.Content.Original, PreviousRevision: row.Revision,
			SupplementalContent: row.Content.Supplemental, Completion: agent.MessageCompletionFinished,
		})
		require.NoError(f.t, err)
		require.True(f.t, changed)
		assert.Equal(f.t, "instance-1", f.pending().GetClaimToken())
		f.assertStates(2, f.pending().GetPrompt())
	})
}

// A JSON text of a prompt can change its form without a change of what it says. Every other text counts exactly.
func TestSamePrompt(t *testing.T) {
	t.Parallel()
	prompt := func(edit func(*leapmuxv1.PermissionPrompt)) *leapmuxv1.ControlPrompt {
		permission := &leapmuxv1.PermissionPrompt{
			Command: "a && b", InputJson: `{"command":"a && b","n":1}`, Call: &leapmuxv1.PermissionCall{InputJson: `{"x":[1,2]}`},
			FileChanges: &leapmuxv1.RequestedFileChanges{
				Changes:            []*leapmuxv1.RequestedFileChange{{Path: "/w/a", Text: &leapmuxv1.RequestedFileChange_Whole{Whole: `{"a":1,"b":2}`}}},
				OtherArgumentsJson: `{"root":"/w","all":true}`,
			},
		}
		if edit != nil {
			edit(permission)
		}
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: permission}}
	}
	for _, tc := range []struct {
		name string
		edit func(*leapmuxv1.PermissionPrompt)
		same bool
	}{
		{"nothing", nil, true},
		{"the order and the spaces of the arguments", func(p *leapmuxv1.PermissionPrompt) { p.InputJson = `{ "n": 1, "command": "a \u0026\u0026 b" }` }, true},
		{"the order in the other arguments of a file", func(p *leapmuxv1.PermissionPrompt) {
			p.FileChanges.OtherArgumentsJson = `{"all":true,"root":"/w"}`
		}, true},
		{"an argument", func(p *leapmuxv1.PermissionPrompt) { p.InputJson = `{"command":"a && b","n":2}` }, false},
		{"the order of a list", func(p *leapmuxv1.PermissionPrompt) { p.Call.InputJson = `{"x":[2,1]}` }, false},
		{"arguments that are no JSON text", func(p *leapmuxv1.PermissionPrompt) { p.InputJson = `{"command":` }, false},
		{"no arguments", func(p *leapmuxv1.PermissionPrompt) { p.InputJson = "" }, false},
		{"the command", func(p *leapmuxv1.PermissionPrompt) { p.Command = "a && c" }, false},
		{"the text of a file, although it is JSON", func(p *leapmuxv1.PermissionPrompt) {
			p.FileChanges.Changes[0].Text = &leapmuxv1.RequestedFileChange_Whole{Whole: `{"b":2,"a":1}`}
		}, false},
		{"the path of a file", func(p *leapmuxv1.PermissionPrompt) { p.FileChanges.Changes[0].Path = "/w/b" }, false},
	} {
		first, second := prompt(nil), prompt(tc.edit)
		assert.Equal(t, tc.same, samePrompt(first, second), tc.name)
		assert.Equal(t, tc.same, samePrompt(second, first), tc.name)
		assert.JSONEq(t, `{"command":"a && b","n":1}`, first.GetPermission().GetInputJson(), "the prompts stay as they are")
	}
}

// Devin announces the call in two forms before it asks: a preview, and then the validated call. The second form can add
// arguments. Another value of an argument can be a second call with the same ID, so the prompt states no call then.
func TestControlPrompt_ACallThatIsAnnouncedTwiceBeforeItsRequest(t *testing.T) {
	t.Parallel()
	// open stores the row of the call 2 with other arguments, or without any for "".
	open := func(f *callFixture, arguments string) {
		var row map[string]json.RawMessage
		require.NoError(f.t, json.Unmarshal(f.row(2).Original, &row))
		delete(row, contracts.ACPSupplementRequestRawInput)
		if arguments != "" {
			row[contracts.ACPSupplementRequestRawInput] = json.RawMessage(arguments)
		}
		encoded, err := json.Marshal(row)
		require.NoError(f.t, err)
		f.persist(agent.MessageContent{Original: encoded}, callOpens)
	}
	for _, tc := range []struct {
		name     string
		announce func(f *callFixture)
		states   int
	}{
		{"a preview without arguments", func(f *callFixture) { open(f, ""); f.announceAgain(2) }, 2},
		{"a preview without the command", func(f *callFixture) { open(f, `{"command":"","timeout":5}`); f.announceAgain(2) }, 2},
		{"a preview with the same arguments", func(f *callFixture) {
			f.open(2)
			f.revise(contracts.ACPSupplementRequestTitle, json.RawMessage(`"Running a command"`))
			f.announceAgain(2)
		}, 2},
		{"another command", func(f *callFixture) { f.open(1); f.announceAgain(2) }, 0},
		{"another command after a preview without one", func(f *callFixture) { open(f, ""); f.announceAgain(1); f.announceAgain(2) }, 0},
		{"another command, and then the first one again", func(f *callFixture) { f.open(2); f.announceAgain(1); f.announceAgain(2) }, 0},
		{"another kind of call", func(f *callFixture) {
			f.open(2)
			f.revise(contracts.ACPSupplementRequestKind, json.RawMessage(`"edit"`))
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			forEachRevisedCallCase(t, func(f *callFixture) {
				tc.announce(f)
				f.ask("instance-1")
				assert.Equal(f.t, "instance-1", f.pending().GetClaimToken())
				f.assertStates(tc.states, f.pending().GetPrompt())
			})
		})
	}
}

// The row of the first call can still wait in the output queue when the program announces the second call, so the
// adapter cannot change it.
func TestControlPrompt_AnotherAnnouncementBeforeTheRowIsStored(t *testing.T) {
	t.Parallel()
	for _, asksFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("the program asks before the second announcement: %t", asksFirst), func(t *testing.T) {
			t.Parallel()
			testAnotherAnnouncementBeforeTheRowIsStored(t, asksFirst)
		})
	}
}

func testAnotherAnnouncementBeforeTheRowIsStored(t *testing.T, asksFirst bool) {
	t.Helper()
	forEachRevisedCallCase(t, func(f *callFixture) {
		first := f.sink.CaptureMessage(f.row(1), callOpens)
		if asksFirst {
			f.ask("instance-1")
		}
		var original, second map[string]json.RawMessage
		require.NoError(f.t, json.Unmarshal(f.row(1).Original, &original))
		require.NoError(f.t, json.Unmarshal(f.row(2).Original, &second))
		supplement := acp.NewToolSupplement(original)
		supplement[contracts.ACPSupplementRequestRawInput] = second[contracts.ACPSupplementRequestRawInput]
		encoded, err := json.Marshal(supplement)
		require.NoError(f.t, err)
		changed, err := f.sink.EnrichMessage(agent.MessageEnrichment{SpanID: agenttest.ShellCallID, OriginalContent: f.row(1).Original, SupplementalContent: encoded})
		require.NoError(f.t, err)
		require.False(f.t, changed)
		if !asksFirst {
			f.ask("instance-1")
		}
		f.persist(first, callOpens)
		f.assertStates(0, f.pending().GetPrompt())
		assert.Equal(f.t, "instance-1", f.pending().GetClaimToken(), "no prompt stated a call")
	})
}

// The arguments of the call arrive after the request. They only complete the call, but the user saw another prompt.
func TestControlPrompt_TheArgumentsArriveAfterTheRequest(t *testing.T) {
	t.Parallel()
	forEachRevisedCallCase(t, func(f *callFixture) {
		var row map[string]json.RawMessage
		require.NoError(f.t, json.Unmarshal(f.row(2).Original, &row))
		delete(row, contracts.ACPSupplementRequestRawInput)
		encoded, err := json.Marshal(row)
		require.NoError(f.t, err)
		f.persist(agent.MessageContent{Original: encoded}, callOpens)
		f.ask("instance-1")
		f.assertStates(0, f.pending().GetPrompt())
		f.announceAgain(2)
		assert.NotEqual(f.t, "instance-1", f.pending().GetClaimToken())
		f.assertStates(0, f.pending().GetPrompt())
	})
}

// The program continues after the answer, so the result and a later call have the same ID when the Worker writes the
// answer into the chat. A failure of that write also outlives the process of the agent.
func TestControlPrompt_OfAnAnsweredRequest(t *testing.T) {
	t.Parallel()
	for _, writes := range []bool{true, false} {
		t.Run(fmt.Sprintf("the row of the answer is written: %t", writes), func(t *testing.T) {
			t.Parallel()
			forEachCallCase(t, func(f *callFixture) {
				f.open(1)
				f.end()
				f.open(2)
				f.ask("instance-1")
				f.svc.sendControlResponseFn = func(string, agent.RawInput) error {
					f.end()
					f.open(3)
					if !writes {
						_, err := f.svc.DB.ExecContext(f.t.Context(), `CREATE TRIGGER no_row BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
						require.NoError(f.t, err)
					}
					return nil
				}
				response, errs := answerControl(f.t, f.d, &leapmuxv1.AnswerControlRequest{
					AgentId: "agent-1", RequestId: f.requestID, ClaimToken: "instance-1",
					Decision: permissionDecisionOf(soleAllowOnce(f.pending().GetPrompt().GetPermission().GetOptions()), ""),
				})
				require.Empty(f.t, errs)
				if writes {
					assert.Equal(f.t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.GetState(), response.GetError())
					f.assertStates(2, recordedControlPrompt(f.t, f.svc))
					return
				}
				assert.Equal(f.t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED, response.GetState())
				f.svc.Output.ClearPendingControlRequests("agent-1")
				f.start()
				f.assertStates(2, f.pending().GetPrompt())
			})
		})
	}
}

// A call can have several rows, and only the first one states what the program asks about.
func TestControlPrompt_OfACallWithSeveralRows(t *testing.T) {
	t.Parallel()
	forEachCallCase(t, func(f *callFixture) {
		f.open(1)
		f.end()
		f.open(2)
		f.persist(f.row(3), agent.SpanInfo{SpanID: agenttest.ShellCallID, SpanType: "tool"})
		f.ask("instance-1")
		f.assertStates(2, f.pending().GetPrompt())
	})
}

// A new process, and a session that the program opens again, know nothing about the calls before them.
func TestControlPrompt_AfterARestart(t *testing.T) {
	t.Parallel()
	for name, restart := range map[string]func(f *callFixture){
		"a new process":       func(f *callFixture) { f.start() },
		"the session resumes": func(f *callFixture) { f.sink.AdoptNativeSession("session-1") },
		"the spans are reset": func(f *callFixture) { f.sink.ResetSpans() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			forEachCallCase(t, func(f *callFixture) {
				f.open(1)
				restart(f)
				f.ask("instance-1")
				f.assertStates(0, f.pending().GetPrompt())
				f.open(2)
				f.assertStates(2, f.pending().GetPrompt())
			})
		})
	}
}

// A process that is gone can still have rows in its output queue. They say nothing about the requests of its successor.
func TestControlPrompt_ALateRowOfAnEarlierProcess(t *testing.T) {
	t.Parallel()
	forEachCallCase(t, func(f *callFixture) {
		earlier := f.sink
		f.start()
		f.ask("instance-1")
		earlier.CaptureMessage(f.row(1), callOpens)
		f.open(2)
		f.assertStates(2, f.pending().GetPrompt())
	})
}

// A spawn is a call without a span.
func TestControlPrompt_OfASpawn(t *testing.T) {
	t.Parallel()
	forEachCallCase(t, func(f *callFixture) {
		spawn := agent.SpanInfo{SpanID: agenttest.ShellCallID, SpanType: "tool", NoSpan: true}
		f.persist(f.row(1), spawn)
		f.persist(agent.MessageContent{Original: []byte(`{}`)}, agent.SpanInfo{SpanID: agenttest.ShellCallID, SpanType: "tool", Closing: true, NoSpan: true})
		f.ask("instance-1")
		f.assertStates(0, f.pending().GetPrompt())
		f.persist(f.row(2), spawn)
		f.assertStates(2, f.pending().GetPrompt())
	})
}

// Nobody knows the row of the call that runs, so the prompt states no call. The row of the earlier call stays out.
func TestControlPrompt_WithoutTheRowOfTheCall(t *testing.T) {
	t.Parallel()
	const other = "c0"
	for name, step := range map[string]func(f *callFixture){
		// A provider closes the span of a call whose result it could not store.
		"the span of the earlier call is closed": func(f *callFixture) { f.sink.CloseSpan(agenttest.ShellCallID) },
		"a row of another call ends the earlier call": func(f *callFixture) {
			f.persist(agent.MessageContent{Original: []byte(`{}`)}, agent.SpanInfo{SpanID: other, Closing: true, ExtraCloses: []string{agenttest.ShellCallID}})
		},
		"a row of another call opens the call": func(f *callFixture) {
			f.persist(agent.MessageContent{Original: []byte(`{}`)}, agent.SpanInfo{SpanID: other, Opening: true, ExtraOpens: []agent.SpanOpen{{SpanID: agenttest.ShellCallID}}})
		},
		"the database refuses the row": func(f *callFixture) {
			_, err := f.svc.DB.ExecContext(f.t.Context(), `CREATE TRIGGER no_row BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
			require.NoError(f.t, err)
			require.Error(f.t, requireRootOutputSink(f.t, f.svc.Output, "agent-1").PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, f.row(2), callOpens))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			forEachCallCase(t, func(f *callFixture) {
				f.open(1)
				step(f)
				f.ask("instance-1")
				f.assertStates(0, f.pending().GetPrompt())
			})
		})
	}
}

// Claude Code hands over a frame first, and the row of the call when the frame executes.
func TestControlPrompt_OfACallInAFrame(t *testing.T) {
	t.Parallel()
	forEachCallCase(t, func(f *callFixture) {
		f.open(1)
		frame := f.sink.CaptureMessage(agent.MessageContent{AuthorityOnly: true}, agent.SpanInfo{})
		content := f.row(2)
		content.Publication, content.AgentSessionID, content.WriteReceipt = frame.Publication, frame.AgentSessionID, agent.NewTranscriptWriteReceipt()
		row, err := agent.CaptureTranscriptFrame(f.sink, content, callOpens)
		require.NoError(f.t, err)
		require.NoError(f.t, row.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT))
		f.ask("instance-1")
		f.assertStates(2, f.pending().GetPrompt())
	})
}

// SpanRequest returns the source row only for the call of that row.
func TestControlRequestInput_SpanRequest(t *testing.T) {
	t.Parallel()
	f := newCallFixture(t, callCases()[0])
	f.open(1)
	require.NoError(t, f.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, f.row(2), agent.SpanInfo{SpanID: agenttest.ShellCallID}))
	plugin := f.svc.Agents.Registry().Plugin(f.provider)
	for _, tc := range []struct {
		name, callID, sessionID string
		sourceSeq               int64
		want                    int
	}{
		{"the call of the row", "c1", "session-1", 1, 1},
		{"another call", "c2", "session-1", 1, 0},
		{"no call", "", "session-1", 1, 0},
		{"another session", "c1", "session-2", 1, 0},
		{"no source row", "c1", "session-1", 0, 0},
		{"a source row that is gone", "c1", "session-1", 9, 0},
		{"a row of the user", "c1", "session-1", 2, 0},
	} {
		input := controlRequestInput(f.svc.Queries, plugin, "agent-1", agent.ControlRequest{
			Payload: []byte(f.request), SourceSeq: tc.sourceSeq, AgentSessionID: tc.sessionID, SpanID: "c1",
		})
		row, found := input.SpanRequest(tc.callID)
		assert.Equal(t, tc.want != 0, found, tc.name)
		if tc.want == 0 {
			assert.Empty(t, row.Original, tc.name)
			continue
		}
		assert.Equal(t, string(f.row(tc.want).Original), string(row.Original), tc.name)
	}
}

// The transcript row for an answered control request must record the prompt snapshot captured
// at claim time — before delivery — even if the late opening row arrives during sendControlResponseFn.
func TestControlResponse_PersistsClaimTimePromptSnapshot(t *testing.T) {
	t.Parallel()
	// Pick Grok Build: a request that arrives before its opening call row has incomplete=true at claim time.
	var grokCase callCase
	for _, c := range callCases() {
		if c.provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD {
			grokCase = c
			break
		}
	}
	require.NotEmpty(t, grokCase.request)

	f := newCallFixture(t, grokCase)
	f.ask("instance-1")
	asked := f.pending()
	f.assertStates(0, asked.GetPrompt())

	f.svc.sendControlResponseFn = func(_ string, _ agent.RawInput) error {
		// The call opening row arrives during delivery, after the user already answered the incomplete prompt.
		f.open(2)
		return nil
	}

	resp, errs := answerControl(t, f.d, &leapmuxv1.AnswerControlRequest{
		AgentId:    "agent-1",
		RequestId:  f.requestID,
		ClaimToken: asked.GetClaimToken(),
		Decision:   permissionDecisionOf("allow-once", ""),
	})
	require.Empty(t, errs)
	require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, resp.GetState())

	recorded := recordedControlPrompt(t, f.svc)
	f.assertStates(0, recorded)
}
