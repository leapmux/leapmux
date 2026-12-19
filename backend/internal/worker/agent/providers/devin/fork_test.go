package devin

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

// answerForks answers the requests of a fork. steps is the reply of the step list.
func answerForks(steps string) func(peerRequest) (agenttest.RPCReply, bool) {
	return func(request peerRequest) (agenttest.RPCReply, bool) {
		switch request.Method {
		case devinListStepsMethod:
			return agenttest.RPCReply{Result: json.RawMessage(steps)}, true
		case devinForkFromStepMethod:
			return agenttest.RPCReply{Result: json.RawMessage(`{"forkedSessionId":"forked-1"}`)}, true
		default:
			return agenttest.RPCReply{}, false
		}
	}
}

const devinTwoSteps = `{"steps":[{"stepId":"a","stepNumber":1,"forkTargetNodeId":49},{"stepId":"b","stepNumber":2,"revertTargetNodeId":49,"forkTargetNodeId":53}]}`

func newDevinForkPeer(t *testing.T, answer func(peerRequest) (agenttest.RPCReply, bool)) *devinPeer {
	t.Helper()
	p := newDevinPeer(t, answer)
	p.agent.readInitializeResponse([]byte(`{"agentCapabilities":{"_meta":{"cognition.ai/revert":true}}}`))
	return p
}

func TestDevinForkCapabilityComesFromTheHandshake(t *testing.T) {
	t.Parallel()
	a := &Agent{}
	for response, want := range map[string]bool{
		`{"agentCapabilities":{"_meta":{"cognition.ai/revert":true}}}`:  true,
		`{"agentCapabilities":{"_meta":{"cognition.ai/revert":false}}}`: false,
		`{"agentCapabilities":{}}`:                                      false,
	} {
		a.readInitializeResponse([]byte(response))
		assert.Equal(t, want, a.SupportsNativeFork(), response)
	}
	a.readInitializeResponse([]byte(`{"agentCapabilities":{"_meta":{"cognition.ai/revert":true}}}`))
	a.readInitializeResponse([]byte(`not JSON`))
	assert.True(t, a.SupportsNativeFork(), "an unreadable reply states nothing")
}

// The request states the node behind the last step. The id of the step would lose the last turn.
func TestDevinForksItsOwnSessionForAnotherTab(t *testing.T) {
	t.Parallel()
	p := newDevinForkPeer(t, answerForks(devinTwoSteps))
	forkedID, held, err := p.agent.ForkHeldSession(context.Background(), devinTestSession)
	require.NoError(t, err)
	assert.True(t, held)
	assert.Equal(t, "forked-1", forkedID)
	assert.Equal(t, map[string]any{"sessionId": devinTestSession, "targetNodeId": float64(53)}, p.await(devinForkFromStepMethod).Params)
	assert.Empty(t, p.sent(acp.MethodSessionLoad), "the process already holds the session")
}

func TestDevinHoldsOnlyItsCurrentSession(t *testing.T) {
	t.Parallel()
	p := newDevinForkPeer(t, answerForks(devinTwoSteps))
	for _, sessionID := range []string{"", "session-other"} {
		forkedID, held, err := p.agent.ForkHeldSession(context.Background(), sessionID)
		require.NoError(t, err)
		assert.False(t, held)
		assert.Empty(t, forkedID)
	}
	assert.Empty(t, p.sent(devinListStepsMethod))
}

func TestDevinForkOfASessionWithoutAStepIsANewSession(t *testing.T) {
	t.Parallel()
	p := newDevinForkPeer(t, answerForks(`{"steps":[]}`))
	forkedID, held, err := p.agent.ForkHeldSession(context.Background(), devinTestSession)
	require.NoError(t, err)
	assert.True(t, held)
	assert.Empty(t, forkedID)
	assert.Empty(t, p.sent(devinForkFromStepMethod))
}

func TestDevinForkFailures(t *testing.T) {
	t.Parallel()
	refusal := agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"broken"}`)}
	for name, tc := range map[string]struct {
		method string
		reply  agenttest.RPCReply
		want   string
	}{
		"refused step list":        {devinListStepsMethod, refusal, "list the steps"},
		"unreadable step list":     {devinListStepsMethod, agenttest.RPCReply{Result: json.RawMessage(`{"steps":3}`)}, "read the steps"},
		"a step without a target":  {devinListStepsMethod, agenttest.RPCReply{Result: json.RawMessage(`{"steps":[{"stepId":"a"}]}`)}, "fork target"},
		"refused fork":             {devinForkFromStepMethod, refusal, "fork the session"},
		"a fork without a session": {devinForkFromStepMethod, agenttest.RPCReply{Result: json.RawMessage(`{}`)}, "states no session"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			forks := answerForks(devinTwoSteps)
			p := newDevinForkPeer(t, func(request peerRequest) (agenttest.RPCReply, bool) {
				if request.Method == tc.method {
					return tc.reply, true
				}
				return forks(request)
			})
			_, held, err := p.agent.ForkHeldSession(context.Background(), devinTestSession)
			assert.True(t, held, "the process holds the session, so no other process can fork it")
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func forkOptions(held func(context.Context, string) (string, bool, error)) agent.Options {
	return agent.Options{Session: agent.ForkSession("source-1", "/source"), WorkingDir: "/work", ForkHeldSession: held}
}

// A session that no process holds is opened, forked and released by the process of the new tab.
func TestDevinForksASessionThatNobodyHolds(t *testing.T) {
	t.Parallel()
	p := newDevinForkPeer(t, answerForks(devinTwoSteps))
	asked := ""
	forkedID, err := p.agent.forkSession(forkOptions(func(_ context.Context, sessionID string) (string, bool, error) {
		asked = sessionID
		return "", false, nil
	}))
	require.NoError(t, err)
	assert.Equal(t, "forked-1", forkedID)
	assert.Equal(t, "source-1", asked)
	load := p.await(acp.MethodSessionLoad)
	assert.Equal(t, "source-1", load.Params["sessionId"])
	assert.Equal(t, "/source", load.Params["cwd"])
	assert.Equal(t, "source-1", p.await(devinListStepsMethod).Params["sessionId"])
	closed := p.await(acp.MethodSessionClose)
	assert.Equal(t, "source-1", closed.Params["sessionId"])
	assert.Equal(t, true, closed.meta(devinMetaForce), "a plain close keeps the lock of the session")
}

func TestDevinForkTakesTheForkOfTheHolder(t *testing.T) {
	t.Parallel()
	p := newDevinForkPeer(t, answerForks(devinTwoSteps))
	forkedID, err := p.agent.forkSession(forkOptions(func(context.Context, string) (string, bool, error) { return "forked-9", true, nil }))
	require.NoError(t, err)
	assert.Equal(t, "forked-9", forkedID)
	_, err = p.agent.forkSession(forkOptions(func(context.Context, string) (string, bool, error) { return "", true, errors.New("the holder stopped") }))
	assert.ErrorContains(t, err, "the holder stopped")
	assert.Empty(t, p.sent(acp.MethodSessionLoad), "the session has a lock, so this process cannot open it")
}

func TestDevinForkNeedsTheCapability(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, answerForks(devinTwoSteps))
	_, err := p.agent.forkSession(forkOptions(nil))
	assert.ErrorContains(t, err, "cannot fork a session")
}

func TestDevinForkReportsASourceThatItCannotOpenOrRelease(t *testing.T) {
	t.Parallel()
	for method, want := range map[string]string{acp.MethodSessionLoad: "open the source session", acp.MethodSessionClose: "release the source session"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			forks := answerForks(devinTwoSteps)
			p := newDevinForkPeer(t, func(request peerRequest) (agenttest.RPCReply, bool) {
				if request.Method == method {
					return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32015,"message":"locked"}`)}, true
				}
				return forks(request)
			})
			_, err := p.agent.forkSession(forkOptions(nil))
			assert.ErrorContains(t, err, want)
		})
	}
}
