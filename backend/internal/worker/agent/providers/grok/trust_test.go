package grok

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

// newTrustingGrokAgent is an agent of grokTestSession whose Grok advertises
// session/close, as Grok Build 2.0 does, and that holds one folder trust
// request with wire id 31. respond answers each request, or nil answers `{}`.
func newTrustingGrokAgent(t *testing.T, respond func(agenttest.RecordedRequest) agenttest.RPCReply) (*Agent, *agenttest.ControlSink, func() []agenttest.RecordedRequest) {
	t.Helper()
	a, sink, requests := newGrokAgent(t, agent.Options{}, respond)
	a.SetClosesSessionsForTest(true)
	a.HandleOutput(frame(t, map[string]any{
		"jsonrpc": "2.0", "id": 31, "method": contracts.GrokMethodFolderTrust,
		"params": map[string]any{"sessionId": grokTestSession, "cwd": "/w", "configKinds": []string{"mcp"}},
	}))
	require.Len(t, sink.PublishedControls(), 1, "the trust request reaches the reader")
	return a, sink, requests
}

// answer is the frame that the Worker delivers for the request of wire id id,
// with result.
func answer(t *testing.T, sink *agenttest.ControlSink, id int, result any) agent.RawInput {
	t.Helper()
	data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	require.NoError(t, err)
	return sink.Answer("jsonrpc:"+strconv.Itoa(id), data)
}

// trustAnswer is the answer to the trust request with outcome.
func trustAnswer(t *testing.T, sink *agenttest.ControlSink, outcome string) agent.RawInput {
	t.Helper()
	return answer(t, sink, 31, map[string]string{"outcome": outcome})
}

// reopenRequests returns the session/close and session/resume requests in
// the order the agent sent them.
func reopenRequests(requests []agenttest.RecordedRequest) []string {
	var methods []string
	for _, request := range requests {
		if request.Method == acp.MethodSessionClose || request.Method == acp.MethodSessionResume {
			sessionID, _ := request.Params["sessionId"].(string)
			methods = append(methods, request.Method+" "+sessionID)
		}
	}
	return methods
}

// trustNotes returns each status and error line of the transcript, in order.
func trustNotes(sink *agenttest.ControlSink) []string {
	var notes []string
	for _, notification := range sink.Notifications() {
		switch notification[contracts.NotificationFieldType] {
		case contracts.NotificationTypeAgentStatus:
			text, _ := notification[contracts.NotificationFieldText].(string)
			notes = append(notes, "status: "+text)
		case contracts.NotificationTypeAgentError:
			text, _ := notification[contracts.NotificationFieldError].(string)
			notes = append(notes, "error: "+text)
		}
	}
	return notes
}

// settleTrustReopen waits until no reopen runs. A reopen tells the reader its
// outcome before it ends, so the transcript then holds that line.
func settleTrustReopen(t *testing.T, a *Agent) {
	t.Helper()
	require.Eventually(t, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		return !a.trust.reopening
	}, 10*time.Second, 10*time.Millisecond)
}

// grokBackgroundWork is one kind of Grok's work that outlives a turn: the
// frames that start it and end it.
type grokBackgroundWork struct {
	start, end func(t *testing.T) []byte
}

// grokBackgroundWorks holds each kind of work that keeps a registry row open.
var grokBackgroundWorks = map[string]grokBackgroundWork{
	"a workflow run": {
		start: func(t *testing.T) []byte { return workflowUpdated(t, "active") },
		end:   func(t *testing.T) []byte { return workflowUpdated(t, "complete") },
	},
	"a background command": {
		start: func(t *testing.T) []byte {
			return frame(t, map[string]any{
				"method": grokTaskBackgroundedMethod,
				"params": map[string]any{"sessionId": grokTestSession, "update": map[string]any{
					"sessionUpdate": "task_backgrounded", "task_id": "t1", "command": "npm run dev",
				}},
			})
		},
		end: func(t *testing.T) []byte {
			return frame(t, map[string]any{
				"method": grokTaskCompletedMethod,
				"params": map[string]any{"sessionId": grokTestSession, "update": map[string]any{
					"sessionUpdate": "task_completed", "task_snapshot": map[string]any{"task_id": "t1", "exit_code": 0},
				}},
			})
		},
	},
	"a subagent": {
		start: func(t *testing.T) []byte { return spawned(t, "sub-1", "Research", nil) },
		end:   func(t *testing.T) []byte { return finished(t, "sub-1", "completed", "Done.") },
	},
}

// workflowUpdated is Grok's report of the workflow run run-1 in status.
func workflowUpdated(t *testing.T, status string) []byte {
	t.Helper()
	return notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "workflow_updated", "run_id": "run-1", "name": "deep-research", "status": status,
	})
}

// grokTrustWaitNote is the line that tells the reader why the trusted
// configuration loads later.
const grokTrustWaitNote = "status: Grok Build loads the configuration of the trusted working folder, such as its MCP servers, after the running turn and background tasks end."

// grokTrustLoadedNote is the line that tells the reader that the trusted
// configuration loaded after the reopen waited.
const grokTrustLoadedNote = "status: Grok Build loaded the configuration of the trusted working folder."

// Grok Build 2.0 loads the MCP servers of a trusted repository only in a
// session that opens after the trust, so the trust reopens the session under
// the same id. A reopen that did not wait has nothing to tell the reader.
func TestGrokTrustReopensTheSession(t *testing.T) {
	t.Parallel()
	a, sink, requests := newTrustingGrokAgent(t, nil)

	require.NoError(t, a.SendRawInput(trustAnswer(t, sink, contracts.GrokTrustOutcomeTrust)))

	require.Eventually(t, func() bool { return len(reopenRequests(requests())) == 2 }, 10*time.Second, 10*time.Millisecond)
	settleTrustReopen(t, a)
	assert.Equal(t, []string{"session/close " + grokTestSession, "session/resume " + grokTestSession}, reopenRequests(requests()))
	assert.Equal(t, grokTestSession, a.CurrentSessionID())
	assert.Empty(t, trustNotes(sink))
}

// A rejection, an unreadable outcome, an error, the answer of another
// request, and a second answer after a rejection reopen nothing.
func TestGrokTrustReopensOnlyForATrustOfARememberedRequest(t *testing.T) {
	t.Parallel()
	for name, answers := range map[string]func(*testing.T, *Agent, *agenttest.ControlSink) []agent.RawInput{
		"a rejection": func(t *testing.T, _ *Agent, sink *agenttest.ControlSink) []agent.RawInput {
			return []agent.RawInput{trustAnswer(t, sink, contracts.GrokTrustOutcomeReject)}
		},
		"an unreadable outcome": func(t *testing.T, _ *Agent, sink *agenttest.ControlSink) []agent.RawInput {
			return []agent.RawInput{answer(t, sink, 31, map[string]any{"outcome": 7})}
		},
		"an error": func(t *testing.T, _ *Agent, sink *agenttest.ControlSink) []agent.RawInput {
			return []agent.RawInput{sink.Answer("jsonrpc:31", []byte(`{"jsonrpc":"2.0","id":31,"error":{"code":-32603,"message":"x"}}`))}
		},
		// A question's answer that happens to state Grok's trust word trusts nothing.
		"another request": func(t *testing.T, a *Agent, sink *agenttest.ControlSink) []agent.RawInput {
			a.HandleOutput(frame(t, map[string]any{
				"jsonrpc": "2.0", "id": 32, "method": contracts.GrokMethodAskUserQuestion,
				"params": map[string]any{"sessionId": grokTestSession, "questions": []any{}},
			}))
			return []agent.RawInput{answer(t, sink, 32, map[string]string{"outcome": contracts.GrokTrustOutcomeTrust})}
		},
		"a repeat after a rejection": func(t *testing.T, _ *Agent, sink *agenttest.ControlSink) []agent.RawInput {
			return []agent.RawInput{trustAnswer(t, sink, contracts.GrokTrustOutcomeReject), trustAnswer(t, sink, contracts.GrokTrustOutcomeTrust)}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, sink, requests := newTrustingGrokAgent(t, nil)
			for _, raw := range answers(t, a, sink) {
				// The base can refuse a frame, as it refuses a second answer;
				// either way the session must not reopen.
				_ = a.SendRawInput(raw)
			}
			syncPeer(t, a)
			assert.Empty(t, reopenRequests(requests()))
		})
	}
}

// session/close ends the work that the session left running, so a trust that
// arrives during a turn reopens the session when the turn ends.
func TestGrokTrustDuringATurnReopensTheSessionWhenTheTurnEnds(t *testing.T) {
	t.Parallel()
	a, sink, requests := newTrustingGrokAgent(t, nil)
	a.HandleOutput(queueChanged(t, grokTestSession, "remote-turn-1"))
	require.True(t, a.PromptActive())

	require.NoError(t, a.SendRawInput(trustAnswer(t, sink, contracts.GrokTrustOutcomeTrust)))
	// The reopen of the answer finds the turn before the turn ends.
	settleTrustReopen(t, a)
	syncPeer(t, a)
	assert.Empty(t, reopenRequests(requests()), "the turn still runs")

	a.HandleOutput(turnCompleted(t, "remote-turn-1"))
	require.False(t, a.PromptActive())
	require.Eventually(t, func() bool { return len(reopenRequests(requests())) == 2 }, 10*time.Second, 10*time.Millisecond)
	settleTrustReopen(t, a)
	assert.Equal(t, []string{grokTrustWaitNote, grokTrustLoadedNote}, trustNotes(sink))
}

// A context clear opens a session that reads the trusted configuration, so a
// reopen that waited is not needed any more.
func TestGrokContextClearDropsAWaitingReopen(t *testing.T) {
	t.Parallel()
	a, sink, requests := newTrustingGrokAgent(t, nil)
	a.HandleOutput(queueChanged(t, grokTestSession, "remote-turn-1"))
	require.NoError(t, a.SendRawInput(trustAnswer(t, sink, contracts.GrokTrustOutcomeTrust)))
	// The reopen of the answer finds the turn and waits.
	require.Eventually(t, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		return a.trust.reopen != "" && !a.trust.reopening
	}, 10*time.Second, 10*time.Millisecond)

	a.clearProviderState()
	a.reopenTrustedSession()
	syncPeer(t, a)
	assert.Empty(t, reopenRequests(requests()))
}

// A trust that arrives while work runs waits for that work, and the reader
// learns when the configuration loads.
func TestTrustCannotReopenAReplacementSession(t *testing.T) {
	t.Parallel()
	a, sink, requests := newTrustingGrokAgent(t, nil)
	require.True(t, a.observeTrustAnswer(trustAnswer(t, sink, contracts.GrokTrustOutcomeTrust).Data))
	a.SetSessionIDForTest("replacement")
	a.reopenTrustedSession()
	settleTrustReopen(t, a)
	syncPeer(t, a)
	assert.Empty(t, reopenRequests(requests()))
}

func TestGrokTrustDuringWorkStatesWhenTheConfigurationLoads(t *testing.T) {
	t.Parallel()
	a, sink, requests := newTrustingGrokAgent(t, nil)
	a.HandleOutput(queueChanged(t, grokTestSession, "remote-turn-1"))

	require.NoError(t, a.SendRawInput(trustAnswer(t, sink, contracts.GrokTrustOutcomeTrust)))
	settleTrustReopen(t, a)

	assert.Equal(t, []string{grokTrustWaitNote}, trustNotes(sink))
	syncPeer(t, a)
	assert.Empty(t, reopenRequests(requests()), "the turn still runs")
}

// The reopen that waited runs when the last work ends, also when that work
// outlives the turn. A second wait states nothing new, and the reopen that
// ends the wait says that the configuration loaded.
func TestGrokTrustReopensTheSessionWhenTheLastWorkEnds(t *testing.T) {
	t.Parallel()
	for name, work := range grokBackgroundWorks {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, sink, requests := newTrustingGrokAgent(t, nil)
			a.HandleOutput(queueChanged(t, grokTestSession, "remote-turn-1"))
			a.HandleOutput(work.start(t))
			require.NoError(t, a.SendRawInput(trustAnswer(t, sink, contracts.GrokTrustOutcomeTrust)))
			settleTrustReopen(t, a)

			a.HandleOutput(turnCompleted(t, "remote-turn-1"))
			require.False(t, a.PromptActive())
			settleTrustReopen(t, a)
			syncPeer(t, a)
			assert.Empty(t, reopenRequests(requests()), "the background work still runs")

			a.HandleOutput(work.end(t))
			require.Eventually(t, func() bool { return len(reopenRequests(requests())) == 2 }, 10*time.Second, 10*time.Millisecond)
			settleTrustReopen(t, a)
			assert.Equal(t, []string{"session/close " + grokTestSession, "session/resume " + grokTestSession}, reopenRequests(requests()))
			assert.Equal(t, []string{grokTrustWaitNote, grokTrustLoadedNote}, trustNotes(sink))
		})
	}
}

// A reopen that fails tells the reader why, and whether the session still
// runs: a refused close leaves it as it was, and a refused resume leaves it
// closed. The failure ends the reopen, so a later end of work tries nothing.
func TestGrokTrustStatesAReopenThatFails(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		refused string
		note    string
	}{
		"a refused close": {
			refused: acp.MethodSessionClose,
			note:    "error: Grok Build could not load the configuration of the trusted working folder: close the session: json-rpc error -32603: refused. The session continues with its earlier configuration.",
		},
		"a refused resume": {
			refused: acp.MethodSessionResume,
			note:    "error: Grok Build could not load the configuration of the trusted working folder: resume the closed session: json-rpc error -32603: refused. Restart the agent before sending another message.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, sink, requests := newTrustingGrokAgent(t, func(request agenttest.RecordedRequest) agenttest.RPCReply {
				if request.Method == tc.refused {
					return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"refused"}`)}
				}
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			})
			a.HandleOutput(queueChanged(t, grokTestSession, "remote-turn-1"))
			require.NoError(t, a.SendRawInput(trustAnswer(t, sink, contracts.GrokTrustOutcomeTrust)))
			settleTrustReopen(t, a)

			a.HandleOutput(turnCompleted(t, "remote-turn-1"))
			settleTrustReopen(t, a)
			assert.Equal(t, []string{grokTrustWaitNote, tc.note}, trustNotes(sink))

			a.reopenTrustedSession()
			settleTrustReopen(t, a)
			syncPeer(t, a)
			assert.Len(t, requestsFor(requests(), acp.MethodSessionClose), 1)
		})
	}
}

// A stop ends the work that the reopen waited for. The agent then reopens
// nothing and reports no failure.
func TestGrokTrustStatesNoFailureWhenTheAgentStops(t *testing.T) {
	t.Parallel()
	a, sink, requests := newTrustingGrokAgent(t, nil)
	a.HandleOutput(queueChanged(t, grokTestSession, "remote-turn-1"))
	require.NoError(t, a.SendRawInput(trustAnswer(t, sink, contracts.GrokTrustOutcomeTrust)))
	settleTrustReopen(t, a)

	a.SetStoppedForTest(true)
	a.reopenTrustedSession()
	settleTrustReopen(t, a)

	assert.Equal(t, []string{grokTrustWaitNote}, trustNotes(sink))
	// A stopped agent sends no request, so the sync needs a running one.
	a.SetStoppedForTest(false)
	syncPeer(t, a)
	assert.Empty(t, reopenRequests(requests()))
}

// A run has nobody to ask, so its agent rejects the request at once and reports the
// folder. Grok finds the trust of a linked worktree by itself and asks nothing
// there, so a request is always about a repository that the user never trusted.
func TestGrokRejectsTheTrustRequestOfARun(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		params map[string]any
		want   string
	}{
		"the workspace":         {params: map[string]any{"sessionId": grokTestSession, "workspace": "/work/project", "cwd": "/work/run-1"}, want: "/work/project"},
		"the working directory": {params: map[string]any{"sessionId": grokTestSession, "cwd": "/work/run-1"}, want: "/work/run-1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// The proof changes nothing: Grok never asks about a repository that it trusts.
			a, sink, requests := newGrokAgent(t, agent.Options{RunTrust: &agent.RunTrust{SameAs: "/work/project"}}, nil)
			a.HandleOutput(frame(t, map[string]any{"id": 31, "method": contracts.GrokMethodFolderTrust, "params": tc.params}))
			syncPeer(t, a)
			assert.Empty(t, sink.PublishedControls(), "a run has nobody to ask")
			assert.Equal(t, []string{`{"jsonrpc":"2.0","id":31,"result":{"outcome":"reject"}}`}, repliesOf(requests()))
			assert.Equal(t, []agenttest.UntrustedFolder{{Path: tc.want, Configuration: []string{"Grok Build configuration"}}}, sink.UntrustedFolders())
			assert.Empty(t, reopenRequests(requests()))
		})
	}
}

// An agent of a run still asks the user everything else.
func TestGrokOfARunAsksItsOtherQuestions(t *testing.T) {
	t.Parallel()
	a, sink, requests := newGrokAgent(t, agent.Options{RunTrust: &agent.RunTrust{}}, nil)
	a.HandleOutput(frame(t, map[string]any{
		"id": 32, "method": contracts.GrokMethodAskUserQuestion,
		"params": map[string]any{"sessionId": grokTestSession, "questions": []any{}},
	}))
	syncPeer(t, a)
	assert.Len(t, sink.PublishedControls(), 1)
	assert.Empty(t, repliesOf(requests()))
	assert.Empty(t, sink.UntrustedFolders())
}

// repliesOf returns the frames that answer a request of Grok, in order.
func repliesOf(requests []agenttest.RecordedRequest) []string {
	var replies []string
	for _, request := range requests {
		if request.Method == "" {
			replies = append(replies, request.Raw)
		}
	}
	return replies
}
