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
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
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
	dir := t.TempDir()
	a, requests := acptest.NewAgentForRPCWithRequestResponder(t,
		func() *Agent { return &Agent{} },
		func(a *Agent) *acp.Base { return &a.Base },
		func(request agenttest.RecordedRequest) agenttest.RPCReply {
			assert.Equal(t, gooseSteerMethod, request.Method)
			assert.Equal(t, "session-1", request.Params["sessionId"])
			assert.Equal(t, "run-1", request.Params["expectedRunId"])
			blocks, _ := request.Params["prompt"].([]any)
			messageID := "steer-single"
			if assert.NotEmpty(t, blocks) {
				block, _ := blocks[0].(map[string]any)
				text, _ := block["text"].(string)
				assert.Equal(t, "text", block["type"])
				assert.NoError(t, agenttest.CheckPDFPrompt(dir, text))
			}
			if len(blocks) == 2 {
				messageID = "steer-mixed"
			}
			return agenttest.RPCReply{Result: json.RawMessage(`{"runId":"run-1","messageId":"` + messageID + `"}`)}
		},
	)
	sink := &agenttest.Sink{}
	a.SetSinkForTest(agent.NewProviderServices(sink))
	a.SetWorkingDirForTest(dir)
	a.SetSteerMethodForTest(gooseSteerMethod)
	a.SetPromptActiveForTest(true)
	pdf := agenttest.PDFAttachment()
	inputID := "queue-steer"
	steer := func(text string, files ...*leapmuxv1.Attachment) error {
		t.Helper()
		receipt, err := a.SteerInput(agent.SteerRequest{
			InputID: inputID, AttemptID: "attempt-" + inputID, Content: text, Attachments: files,
		})
		assert.Empty(t, receipt, "Goose reports admission through its native echo")
		if err != nil {
			assert.Empty(t, requests())
			a.dropPendingGooseSteers(agent.SteerOutcomeDropped)
			assert.Empty(t, sink.SteerResolutions())
		}
		return err
	}
	require.ErrorIs(t, steer("", pdf), agent.ErrNoActiveTurn)
	a.SetSteerRunIDForTest("run-1")
	require.ErrorContains(t, steer("", pdf, agenttest.BinaryAttachment()), "archive.bin")
	require.ErrorContains(t, steer("", &leapmuxv1.Attachment{Filename: "empty.pdf"}), "empty.pdf")
	dirPath := filepath.Join(dir, ".leapmux")
	require.NoDirExists(t, dirPath)
	require.NoError(t, os.WriteFile(dirPath, nil, 0o600))
	require.ErrorContains(t, steer("", pdf), "save PDF attachments")
	require.NoError(t, os.Remove(dirPath))

	require.NoError(t, steer("", pdf))
	inputID = "queue-mixed"
	require.NoError(t, steer("Read.", pdf, &leapmuxv1.Attachment{Filename: "notes.txt", Data: []byte("keep")}))
	recorded := requests()
	require.Len(t, recorded, 2)
	require.Len(t, recorded[0].Params["prompt"], 1)
	blocks := recorded[1].Params["prompt"].([]any)
	require.Len(t, blocks, 2)
	resource := blocks[1].(map[string]any)["resource"].(map[string]any)
	assert.Equal(t, "keep", resource["text"])
	assert.NotContains(t, resource, "blob")
	assert.True(t, a.SteerRunActive("run-1"))

	a.dropPendingGooseSteers(agent.SteerOutcomeDropped)
	assert.ElementsMatch(t, []agent.SteerResolution{
		{InputID: "queue-steer", AttemptID: "attempt-queue-steer", Outcome: agent.SteerOutcomeDropped},
		{InputID: "queue-mixed", AttemptID: "attempt-queue-mixed", Outcome: agent.SteerOutcomeDropped},
	}, sink.SteerResolutions())
}

func TestGoosePDFSteerRechecksTargetAndStopAfterUpload(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"ended", "stopped"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			a, requests := acptest.NewAgentForRPCWithRequestResponder(t,
				func() *Agent { return &Agent{} },
				func(a *Agent) *acp.Base { return &a.Base },
				func(agenttest.RecordedRequest) agenttest.RPCReply {
					return agenttest.RPCReply{Result: json.RawMessage(`{"runId":"run-1","messageId":"m1"}`)}
				},
			)
			sink := &agenttest.Sink{}
			a.SetSinkForTest(agent.NewProviderServices(sink))
			a.SetWorkingDirForTest(dir)
			a.SetSteerMethodForTest(gooseSteerMethod)
			a.SetPromptActiveForTest(true)
			a.SetSteerRunIDForTest("run-1")

			t.Cleanup(providerkit.BeforeUploadReturnsForTest(dir, func() {
				if mode == "stopped" {
					a.SetStoppedForTest(true)
				} else {
					a.SetSteerRunIDForTest("")
				}
			}))

			_, err := a.SteerInput(agent.SteerRequest{
				InputID: "queue-steer", AttemptID: "attempt-steer", Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()},
			})
			if mode == "stopped" {
				require.ErrorContains(t, err, "stopped")
				assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain)
			} else {
				require.ErrorIs(t, err, agent.ErrNoActiveTurn)
			}
			assert.Empty(t, requests())
			assert.Empty(t, sink.SteerResolutions())
		})
	}
}
