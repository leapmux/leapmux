package goose

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
)

func TestGooseSessionUpdateTracksActiveRunForSteering(t *testing.T) {
	t.Parallel()

	agent := &Agent{}
	agent.captureSteerRunID("session_info_update", map[string]json.RawMessage{"goose": json.RawMessage(`{"activeRunId":"run-7"}`)}, nil)
	assert.Equal(t, "run-7", agent.SteerRunIDForTest())
	agent.captureSteerRunID("session_info_update", map[string]json.RawMessage{"goose": json.RawMessage(`{"activeRunId":null}`)}, nil)
	assert.Empty(t, agent.SteerRunIDForTest())
}

// Goose ACKNOWLEDGES a steer on an update of its own, in the shape a live `goose acp`
// probe recorded: `{"messageId":"steer_...","runId":"run_..."}`, with no `activeRunId`
// beside it. The update must be CLAIMED -- an unclaimed one falls through and is
// persisted as a row the browser then hides -- and it must leave the tracked run
// alone, because the run it identifies is the one the steer already targets.
func TestGooseQueuedSteerIsClaimedAndKeepsTheActiveRun(t *testing.T) {
	t.Parallel()

	agent := &Agent{}
	agent.captureSteerRunID("session_info_update", map[string]json.RawMessage{"goose": json.RawMessage(`{"activeRunId":"run-7"}`)}, nil)

	claimed := agent.captureSteerRunID("session_info_update", map[string]json.RawMessage{
		"goose": json.RawMessage(`{"queuedSteer":{"messageId":"steer_1","runId":"run-7"}}`),
	}, nil)
	assert.True(t, claimed, "the acknowledgement is read here, not persisted as a row")
	assert.Equal(t, "run-7", agent.SteerRunIDForTest(), "a queued steer does not end the run it belongs to")
}

// An update whose `_meta.goose` holds neither field is NOT this handler's, so it must
// fall through to the dispatcher rather than being swallowed.
func TestGooseSessionUpdateLeavesAnUnrelatedMetaAlone(t *testing.T) {
	t.Parallel()

	agent := &Agent{}
	claimed := agent.captureSteerRunID("session_info_update", map[string]json.RawMessage{
		"goose": json.RawMessage(`{"messageCount":3,"userSetName":"a session"}`),
	}, nil)
	assert.False(t, claimed)
}

// Goose states its steer method in no capability list, so the hook supplies
// the method itself and only a zero-value agent claims no capability.
func TestGooseSteeringUsesTheNativeMethodWithoutAdvertisement(t *testing.T) {
	t.Parallel()
	assert.False(t, (&Agent{}).SupportsSteering())
	assert.Equal(t, gooseSteerMethod, gooseSteeringMethod(nil))
	assert.Equal(t, gooseSteerMethod, gooseSteeringMethod([]byte(`{"agentCapabilities":{}}`)))
}

func TestGooseSteeringTargetsTheActiveRun(t *testing.T) {
	t.Parallel()

	goose, requests := acptest.NewAgentForRPC(t,
		func() *Agent { return &Agent{} },
		func(agent *Agent) *acp.Base { return &agent.Base },
	)
	assert.False(t, goose.SupportsSteering())
	goose.SetSteerMethodForTest("_goose/unstable/session/steer")
	goose.SetPromptActiveForTest(true)
	goose.SetSteerRunIDForTest("run-1")
	assert.True(t, goose.SupportsSteering())
	require.NoError(t, agenttest.SteerInput(goose, agent.SteerRequest{Content: "guide"}))
	require.Len(t, requests(), 1)
	assert.Equal(t, "_goose/unstable/session/steer", requests()[0].Method)
	assert.Equal(t, "run-1", requests()[0].Params["expectedRunId"])
}

// A Goose that drops the unadvertised steer method answers -32601; the input
// then falls back to the queue instead of failing the turn.
func TestGooseSteerOfARemovedMethodFallsBackToTheQueue(t *testing.T) {
	t.Parallel()

	goose, _ := acptest.NewAgentForRPCWithResponder(t,
		func() *Agent { return &Agent{} },
		func(agent *Agent) *acp.Base { return &agent.Base },
		func(string) agenttest.RPCReply {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"method not found"}`)}
		},
	)
	goose.SetSteerMethodForTest("_goose/unstable/session/steer")
	goose.SetPromptActiveForTest(true)
	goose.SetSteerRunIDForTest("run-1")
	assert.ErrorIs(t, agenttest.SteerInput(goose, agent.SteerRequest{Content: "guide"}), agent.ErrSteeringUnsupported)
}

// A steer that reaches a turn that already ended maps to ErrNoActiveTurn.
func TestGooseAdvertisedSteerMapsEndedTurnResponse(t *testing.T) {
	t.Parallel()

	goose, _ := acptest.NewAgentForRPCWithResponder(t,
		func() *Agent { return &Agent{} },
		func(agent *Agent) *acp.Base { return &agent.Base },
		func(string) agenttest.RPCReply {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32602,"message":"session has no active prompt"}`)}
		},
	)
	goose.SetSteerMethodForTest("_goose/unstable/session/steer")
	goose.SetPromptActiveForTest(true)
	goose.SetSteerRunIDForTest("run-1")
	assert.ErrorIs(t, agenttest.SteerInput(goose, agent.SteerRequest{Content: "guide"}), agent.ErrNoActiveTurn)
}

func TestPDFPathDelivery(t *testing.T) {
	t.Parallel()
	goose, requests := acptest.NewAgentForRPC(t, func() *Agent { return &Agent{} }, func(a *Agent) *acp.Base { return &a.Base })
	dir := t.TempDir()
	goose.SetWorkingDirForTest(dir)
	goose.SetSteerMethodForTest(gooseSteerMethod)
	goose.SetPromptActiveForTest(true)
	pdf := agenttest.PDFAttachment()
	steer := func(text string, files ...*leapmuxv1.Attachment) error {
		return agenttest.SteerInput(goose, agent.SteerRequest{Content: text, Attachments: files})
	}
	require.ErrorIs(t, steer("", pdf), agent.ErrNoActiveTurn)
	goose.SetSteerRunIDForTest("run-1")
	require.ErrorContains(t, steer("", pdf, agenttest.BinaryAttachment()), "archive.bin")
	dirPath := filepath.Join(dir, ".leapmux")
	require.NoError(t, os.WriteFile(dirPath, nil, 0o600))
	require.Error(t, steer("", pdf))
	require.Empty(t, requests())
	require.NoError(t, os.Remove(dirPath))
	require.NoError(t, steer("", pdf))
	require.NoError(t, steer("Read.", pdf, &leapmuxv1.Attachment{Filename: "notes.txt", Data: []byte("keep")}))
	require.Len(t, requests(), 2)
	for i, request := range requests() {
		assert.Equal(t, "run-1", request.Params["expectedRunId"])
		blocks := request.Params["prompt"].([]any)
		require.Len(t, blocks, i+1)
		require.NoError(t, agenttest.CheckPDFPrompt(dir, blocks[0].(map[string]any)["text"].(string)))
		if i == 1 {
			assert.Equal(t, "keep", blocks[1].(map[string]any)["resource"].(map[string]any)["text"])
		}
	}
}
