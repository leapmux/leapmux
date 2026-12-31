package acp

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// newReopeningTestAgent is an agent of session-1 that advertises session/close
// and answers each request with reply, or `{}`.
func newReopeningTestAgent(t *testing.T, reply func(method string) agenttest.RPCReply) (*testAgent, *agenttest.Sink, func() []agenttest.RecordedRequest) {
	t.Helper()
	a, requests := newTestAgentForRPCWithResponder(t, func(method string) agenttest.RPCReply {
		if reply != nil {
			if answer := reply(method); answer.Result != nil || answer.Error != nil {
				return answer
			}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	sink := &agenttest.Sink{}
	a.sink = agent.NewProviderServices(sink)
	a.SetClosesSessionsForTest(true)
	return a, sink, requests
}

// The agent closes the session and resumes it under the same id, and the
// response of the resume refreshes the settings, as the response of an opening
// session does.
func TestACPReopenSessionClosesAndResumesTheSameSession(t *testing.T) {
	t.Parallel()
	a, sink, requests := newReopeningTestAgent(t, func(method string) agenttest.RPCReply {
		if method == MethodSessionResume {
			return agenttest.RPCReply{Result: json.RawMessage(`{"modes":{"currentModeId":"plan"}}`)}
		}
		return agenttest.RPCReply{}
	})
	a.permissionMode = "agent"
	a.refreshFromSession = a.applySessionRefresh

	require.NoError(t, a.ReopenSession("session-1"))
	syncTestPeer(t, a)

	lines := requests()
	assert.Equal(t, []string{"session-1"}, sessionIDsOf(lines, MethodSessionClose))
	assert.Equal(t, []string{"session-1"}, sessionIDsOf(lines, MethodSessionResume))
	assert.Less(t, indexOfMethod(lines, MethodSessionClose), indexOfMethod(lines, MethodSessionResume))
	assert.Empty(t, sessionIDsOf(lines, MethodSessionNew), "the conversation stays in its session")
	assert.Equal(t, "session-1", a.CurrentSessionID())
	assert.Equal(t, "plan", a.permissionMode)
	assert.Equal(t, "plan", sink.LastSettingsRefresh().PermissionMode)
}

// session/close ends the work that the session left running, so a session
// that runs a turn or holds an open registry row is not reopened.
func TestACPReopenSessionRefusesASessionThatWorks(t *testing.T) {
	t.Parallel()
	for name, busy := range map[string]func(a *testAgent){
		"a running turn":  func(a *testAgent) { a.SetPromptActiveForTest(true) },
		"an open row":     func(a *testAgent) { a.openRows.opened("background-1") },
		"a renamed row":   func(a *testAgent) { a.openRows.opened("spawn-1"); a.openRows.renamed("spawn-1", "child-1") },
		"one row of many": func(a *testAgent) { a.openRows.opened("a"); a.openRows.opened("b"); a.openRows.closed("a") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, _, requests := newReopeningTestAgent(t, nil)
			busy(a)

			require.ErrorIs(t, a.ReopenSession("session-1"), ErrSessionBusy)
			syncTestPeer(t, a)
			assert.Empty(t, sessionIDsOf(requests(), MethodSessionClose))
		})
	}
}

func TestACPReopenSessionNeedsTheCloseOfTheAgent(t *testing.T) {
	t.Parallel()
	a, _, requests := newReopeningTestAgent(t, nil)
	a.SetClosesSessionsForTest(false)

	require.Error(t, a.ReopenSession("session-1"))
	syncTestPeer(t, a)
	assert.Empty(t, sessionIDsOf(requests(), MethodSessionClose))
}

// A refused close leaves the session open, so nothing resumes it.
func TestACPReopenSessionStopsAtAFailedClose(t *testing.T) {
	t.Parallel()
	a, _, requests := newReopeningTestAgent(t, func(method string) agenttest.RPCReply {
		if method == MethodSessionClose {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"refused"}`)}
		}
		return agenttest.RPCReply{}
	})

	err := a.ReopenSession("session-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "close the session")
	assert.NotErrorIs(t, err, ErrSessionNotResumed, "the session stays open")
	syncTestPeer(t, a)
	assert.Empty(t, sessionIDsOf(requests(), MethodSessionResume))
	assert.Equal(t, "session-1", a.CurrentSessionID())
}

// A refused resume follows a close that succeeded, so the agent holds no open
// session under that id. The error states it, so the caller can tell the
// reader.
func TestACPReopenSessionReportsAResumeThatLeftTheSessionClosed(t *testing.T) {
	t.Parallel()
	a, _, _ := newReopeningTestAgent(t, func(method string) agenttest.RPCReply {
		if method == MethodSessionResume {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"refused"}`)}
		}
		return agenttest.RPCReply{}
	})

	err := a.ReopenSession("session-1")
	require.ErrorIs(t, err, ErrSessionNotResumed)
	assert.Contains(t, err.Error(), "refused")
	delivery, err := a.SendInput(agent.Input{Text: "Do not lose this."})
	assert.ErrorIs(t, err, ErrSessionNotResumed)
	assert.Empty(t, delivery.Receipt)
}

func TestACPReopenOwnsSessionUpdatesDuringRefresh(t *testing.T) {
	t.Parallel()
	a, _, _ := newReopeningTestAgent(t, nil)
	a.refreshFromSession = func(json.RawMessage) {
		a.childDispatch.mu.Lock()
		defer a.childDispatch.mu.Unlock()
		assert.NotNil(t, a.childDispatch.paused, "a concurrent clear must wait until refresh and replay finish")
	}
	require.NoError(t, a.ReopenSession("session-1"))
}

// A stopping agent reopens nothing. A request that fails because the agent
// stops meanwhile reports the stop too, so the caller can tell it from a
// failure of the reopen.
func TestACPReopenSessionReportsAStop(t *testing.T) {
	t.Parallel()
	t.Run("before the reopen", func(t *testing.T) {
		t.Parallel()
		a, _, requests := newReopeningTestAgent(t, nil)
		a.SetStoppedForTest(true)

		require.ErrorIs(t, a.ReopenSession("session-1"), ErrAgentStopped)
		syncTestPeer(t, a)
		assert.Empty(t, sessionIDsOf(requests(), MethodSessionClose))
	})
	for _, method := range []string{MethodSessionClose, MethodSessionResume} {
		t.Run("during "+method, func(t *testing.T) {
			t.Parallel()
			var a *testAgent
			a, _, _ = newReopeningTestAgent(t, func(requested string) agenttest.RPCReply {
				if requested != method {
					return agenttest.RPCReply{}
				}
				a.SetStoppedForTest(true)
				return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"the process exits"}`)}
			})

			err := a.ReopenSession("session-1")
			require.ErrorIs(t, err, ErrAgentStopped)
			assert.NotErrorIs(t, err, ErrSessionNotResumed)
			assert.Contains(t, err.Error(), "the process exits")
		})
	}
}
