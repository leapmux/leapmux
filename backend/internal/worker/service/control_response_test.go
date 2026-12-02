package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/codex"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/qoder"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/internal/worker/db/dbtest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/spantrack"
)

func decodeMessageContent(t *testing.T, content []byte, compression leapmuxv1.ContentCompression) string {
	t.Helper()
	raw, err := msgcodec.Decompress(content, compression)
	require.NoError(t, err)

	var body struct {
		Content string `json:"content"`
	}
	require.NoError(t, json.Unmarshal(raw, &body))
	return body.Content
}

// decodedControlResponse keeps independent wire field names in the storage assertions.
type decodedControlResponse struct {
	RequestID  string
	ClaimToken string
	Request    json.RawMessage
	Response   json.RawMessage
}

func decodeStructuredControlResponse(t *testing.T, row db.Message) decodedControlResponse {
	t.Helper()
	raw, err := msgcodec.Decompress(row.Content, row.ContentCompression)
	require.NoError(t, err)
	supplement, err := msgcodec.Decompress(row.SupplementalContent, row.SupplementalContentCompression)
	require.NoError(t, err)
	var fields struct {
		Provider json.RawMessage `json:"provider"`
		Metadata struct {
			RequestID  string `json:"control_request_id"`
			ClaimToken string `json:"control_request_claim_token"`
		} `json:"metadata"`
	}
	require.NoError(t, json.Unmarshal(supplement, &fields))
	return decodedControlResponse{
		RequestID:  fields.Metadata.RequestID,
		ClaimToken: fields.Metadata.ClaimToken,
		Request:    fields.Provider,
		Response:   raw,
	}
}

func persistControlResponseForTest(t *testing.T, svc *Service, agentID string, provider leapmuxv1.AgentProvider, plan controlResponsePlan) {
	t.Helper()
	content, err := controlResponseMessageContent(plan, nil)
	require.NoError(t, err)
	content.LandmarkKind = leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE
	require.NoError(t, svc.Output.persistAndBroadcast(agentID, provider, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, content,
		agent.SpanInfo{}, nil))
}

func persistControlResponseAnswerForTest(t *testing.T, svc *Service, agentID string, provider leapmuxv1.AgentProvider, plan controlResponsePlan) {
	t.Helper()
	if plan.needsTranscriptRow() {
		persistControlResponseForTest(t, svc, agentID, provider, plan)
	}
}

// controlResponseRows returns the CONTROL_RESPONSE-marked rows, isolating the single structured
// answer row from any async plan-execution rows a clear-context path may append.
func controlResponseRows(rows []db.Message) []db.Message {
	marked := make([]db.Message, 0, len(rows))
	for _, row := range rows {
		if workerdb.StorageEnumValue(row.LandmarkKind) == leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE {
			marked = append(marked, row)
		}
	}
	return marked
}

func TestDeliverControlAnswer_PersistsCodexUserInputRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID:   "agent-1",
		RequestID: "jsonrpc:7",
		Payload: []byte(`{
			"jsonrpc":"2.0",
			"id":7,
			"method":"item/tool/requestUserInput",
			"params":{
				"questions":[
					{"header":"Task","id":"task"},
					{"header":"Reason","id":"reason"}
				]
			}
		}`),
	})

	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID:    "agent-1",
		Options:    map[string]string{agent.OptionIDModel: "opus"},
		WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	// The answer addresses the stored key, and the Worker restores the
	// runtime's own id before the runtime receives it.
	response := []byte(`{
		"jsonrpc":"2.0",
		"id":"jsonrpc:7",
		"result":{
			"answers":{
				"task":{"answers":["Inspect the renderer"]},
				"reason":{"answers":["Need parity with Claude Code"]}
			}
		}
	}`)
	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "jsonrpc:7", workerAnswer{content: response})
	require.Empty(t, errText)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{
		AgentID: "agent-1",
		Seq:     0,
		Limit:   10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source)
	cr := decodeStructuredControlResponse(t, rows[0])
	assert.Equal(t, "jsonrpc:7", cr.RequestID)
	assert.JSONEq(t, `{
		"jsonrpc":"2.0","id":7,
		"method":"item/tool/requestUserInput",
		"params":{"questions":[{"id":"task","header":"Task"},{"id":"reason","header":"Reason"}]}
	}`, string(cr.Request), "the complete request retains the native identity and question labels")
	assert.Equal(t, strings.Replace(string(response), `"jsonrpc:7"`, `7`, 1), string(cr.Response), "the native answer payload is retained verbatim, with the runtime's own id")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind), "a control-response answer draws a scroll-rail jump dot")
}

func TestControlResponseRejectsAnUnansweredOlderInstance(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	first := agent.ControlRequest{RequestID: "jsonrpc:7", Payload: []byte(`{"id":7,"method":"item/commandExecution/requestApproval","params":{"command":"first"}}`)}
	require.NoError(t, sink.PublishControlRequest(first))
	old := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "jsonrpc:7")
	second := agent.ControlRequest{RequestID: "jsonrpc:7", Payload: []byte(`{"id":7,"method":"item/commandExecution/requestApproval","params":{"command":"second"}}`)}
	require.NoError(t, sink.PublishControlRequest(second))
	current := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "jsonrpc:7")
	row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	_, forward, responseErr := processControlAnswerForTest(svc, row, []byte(`{"jsonrpc":"2.0","id":"jsonrpc:7","result":{"decision":"accept"}}`), old.ClaimToken)
	require.NoError(t, responseErr)
	assert.False(t, forward)
	remaining := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "jsonrpc:7")
	assert.Equal(t, current.ClaimToken, remaining.ClaimToken)
	assert.Equal(t, second.Payload, remaining.Payload)
}

func TestDeliverControlAnswer_PersistsCodexDenyFeedbackRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID:   "agent-1",
		RequestID: "req-1",
		Payload: []byte(`{
			"type":"control_request",
			"request_id":"req-1",
			"request":{"tool_name":"ExitPlanMode"}
		}`),
	})

	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID:    "agent-1",
		Options:    map[string]string{agent.OptionIDModel: "opus"},
		WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	response := []byte(`{
		"type":"control_response",
		"response":{
			"subtype":"success",
			"request_id":"req-1",
			"response":{
				"behavior":"deny",
				"message":"Please add tests before exiting plan mode."
			}
		}
	}`)
	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-1", workerAnswer{content: response})
	require.Empty(t, errText)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{
		AgentID: "agent-1",
		Seq:     0,
		Limit:   10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source)
	cr := decodeStructuredControlResponse(t, rows[0])
	assert.Equal(t, "req-1", cr.RequestID)
	// The typed feedback lives inside the native response; the frontend extracts and renders it.
	assert.Equal(t, string(response), string(cr.Response))
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind), "a control-response answer draws a scroll-rail jump dot")
}

// TestDeliverControlAnswer_CodexPlanModePromptDenyFeedbackIsMarked covers the Codex
// plan-mode-prompt DENY-with-feedback path. The user's typed rejection reason is their own answer,
// forwarded to the agent as a real user message that draws a scroll-rail jump dot -- it stays the
// plain {content} shape, not the structured control-response row.
func TestDeliverControlAnswer_CodexPlanModePromptDenyFeedbackIsMarked(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "plan-session"}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "plan-session",
		RequestID: "plan-1",
		Payload:   []byte(`{"type":"control_request","request_id":"plan-1","request":{"tool_name":"CodexPlanModePrompt"}}`),
	})

	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		Session:    agent.ResumeSession("plan-session"),
		AgentID:    "agent-1",
		Options:    map[string]string{agent.OptionIDModel: "opus"},
		WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "plan-1", workerAnswer{
		content: []byte(`{
			"response":{
				"request_id":"plan-1",
				"response":{
					"behavior":"deny",
					"message":"Not yet -- split the migration first."
				}
			}
		}`),
	})
	require.Empty(t, errText)

	rows := waitForMessageCount(t, svc, "agent-1", 1)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source)
	assert.Equal(t, "Not yet -- split the migration first.", decodeMessageContent(t, rows[0].Content, rows[0].ContentCompression))
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind),
		"a plan-mode-prompt denial's typed feedback is the user's control answer and draws a rail dot")
}

// TestDeliverControlAnswer_CodexPlanModePromptBareDenyPersistsStructuredRow covers the plan-prompt
// deny path when the user gave NO reason: agent.DenyResponse auto-fills the contracts.ControlAnswerMessageRejectedByUser
// placeholder, so there is no typed feedback to forward as a user message. The planner persists the
// structured control-response row instead, retaining the native response verbatim (the frontend --
// not the backend -- collapses the placeholder when rendering).
func TestDeliverControlAnswer_CodexPlanModePromptBareDenyPersistsStructuredRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID:   "agent-1",
		RequestID: "plan-1",
		Payload:   []byte(`{"type":"control_request","request_id":"plan-1","request":{"tool_name":"CodexPlanModePrompt"}}`),
	})

	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID:    "agent-1",
		Options:    map[string]string{agent.OptionIDModel: "opus"},
		WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	// The sentinel has no JSON-special characters, so embedding the constant keeps the wire
	// value in lockstep with the backend's rule without a fmt import.
	response := []byte(`{"response":{"request_id":"plan-1","response":{"behavior":"deny","message":"` + contracts.ControlAnswerMessageRejectedByUser + `"}}}`)
	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "plan-1", workerAnswer{content: response})
	require.Empty(t, errText)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source,
		"a bare denial persists the structured control-response row (USER-sourced), identified by its {controlResponse} shape rather than a forwarded {content} feedback row")
	cr := decodeStructuredControlResponse(t, rows[0])
	assert.JSONEq(t, `{"type":"control_request","request_id":"plan-1","request":{"tool_name":"CodexPlanModePrompt"}}`, string(cr.Request))
	// The native response is retained verbatim -- the placeholder is not collapsed backend-side;
	// the frontend collapses it to render "Rejected".
	assert.Equal(t, string(response), string(cr.Response))
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
}

func TestDeliverControlAnswer_CodexPlanModePromptAllowPersistsMarkedApproval(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		Options:       marshalOptions(map[string]string{contracts.CodexOptionCollaborationMode: codex.CollaborationDefault}),
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "plan-session"}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentSessionID: "plan-session",
		AgentID:        "agent-1",
		RequestID:      "plan-1",
		Payload:        []byte(`{"type":"control_request","request_id":"plan-1","request":{"tool_name":"CodexPlanModePrompt"}}`),
	})

	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		Session:    agent.ResumeSession("plan-session"),
		AgentID:    "agent-1",
		Options:    map[string]string{agent.OptionIDModel: "opus"},
		WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	confirmPlanCollaborationForTest(t, svc)

	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "plan-1", workerAnswer{
		content: []byte(`{
			"response":{
				"request_id":"plan-1",
				"response":{"behavior":"allow"}
			}
		}`),
	})
	require.Empty(t, errText)

	rows := waitForMessageCount(t, svc, "agent-1", 2)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source)
	cr := decodeStructuredControlResponse(t, rows[0])
	assert.JSONEq(t, `{"response":{"request_id":"plan-1","response":{"behavior":"allow"}}}`, string(cr.Response))
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind),
		"the user's plan-mode approval must have a scroll-rail control-response dot")
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[1].Source)
	assert.Equal(t, "Implement the plan.", decodeMessageContent(t, rows[1].Content, rows[1].ContentCompression))
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED, workerdb.StorageEnumValue(rows[1].LandmarkKind),
		"the auto-injected prompt is not the user's own answer")
}

func TestDeliverControlAnswer_CodexPlanModePromptBypassAppliesAllSettings(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		Options: marshalOptions(map[string]string{
			agent.OptionIDPermissionMode:           codex.DefaultPermissionMode,
			contracts.CodexOptionPermissionProfile: contracts.CodexPermissionProfileWorkspace,
			contracts.CodexOptionCollaborationMode: codex.CollaborationPlan,
		}),
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID:   "agent-1",
		RequestID: "plan-1",
		Payload:   []byte(`{"type":"control_request","request_id":"plan-1","request":{"tool_name":"CodexPlanModePrompt"}}`),
	})
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)

	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "plan-1", workerAnswer{
		content: []byte(`{
			"response":{"request_id":"plan-1","response":{"behavior":"allow"}}
		}`),
		planApproval: &leapmuxv1.PlanApprovalSettings{PermissionMode: contracts.CodexPermissionModeNever},
	})
	require.Empty(t, errText)

	dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	options := loadOptions(testRegistry, dbAgent.Options, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	assert.Equal(t, contracts.CodexPermissionModeNever, options[agent.OptionIDPermissionMode])
	assert.Equal(t, contracts.CodexPermissionProfileDangerFullAccess, options[contracts.CodexOptionPermissionProfile])
	assert.Equal(t, codex.CollaborationDefault, options[contracts.CodexOptionCollaborationMode])
}

// TestDeliverControlAnswer_CodexPlanModePromptDuplicateAnswerAppliesOnce pins the plan-prompt side of
// the idempotency claim: a plan-prompt answer processed twice -- with the request re-stored so BOTH
// answers resolve as a LOADED plan-prompt, mirroring a true concurrent retry rather than the
// request-gone path -- runs handleControlResponsePromptPlan (which persists the structured row AND
// applies plan-mode side effects like the "Implement the plan." prompt) exactly ONCE, not per retry.
func TestDeliverControlAnswer_CodexPlanModePromptDuplicateAnswerAppliesOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		Options:       marshalOptions(map[string]string{contracts.CodexOptionCollaborationMode: codex.CollaborationDefault}),
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "plan-session"}))
	storeRequest := func() {
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentSessionID: "plan-session",
			AgentID:        "agent-1", RequestID: "plan-1",
			Payload: []byte(`{"type":"control_request","request_id":"plan-1","request":{"tool_name":"CodexPlanModePrompt"}}`),
		})
	}
	storeRequest()
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		Session: agent.ResumeSession("plan-session"),
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	answer := workerAnswer{content: []byte(`{"response":{"request_id":"plan-1","response":{"behavior":"allow"}}}`)}
	confirmPlanCollaborationForTest(t, svc)

	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "plan-1", answer)
	require.Empty(t, errText)
	// The first answer deleted the request; re-store it so the duplicate ALSO resolves as a loaded
	// plan-prompt. The idempotency claim -- not a request-gone short-circuit -- must stop the reapply.
	storeRequest()
	_, errText = deliverControlAnswerForTest(t, svc, "agent-1", "plan-1", answer)
	require.Empty(t, errText)

	rows := waitForMessageCount(t, svc, "agent-1", 2)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
	assert.Equal(t, "Implement the plan.", decodeMessageContent(t, rows[1].Content, rows[1].ContentCompression))
}

func TestBuildControlResponsePlan_MalformedPlanPromptHasNoDecision(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID:   "agent-1",
		RequestID: "plan-1",
		Payload:   []byte(`{"request":{"tool_name":"CodexPlanModePrompt"}}`),
	})
	dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)

	plan := buildControlResponsePlanForTest(t, svc, "agent-1", dbAgent, []byte(`{"response":{"request_id":"plan-1"},"clearContext":true}`))

	assert.True(t, plan.requestMeta.Loaded)
	assert.Equal(t, agent.PlanModeControlPrompt, plan.resolution.PlanModeControl)
	assert.False(t, plan.hasDecision)
}

// The service reads the fields of a stored request's `request` object with
// the readers of package agent, which the provider tests read through too.
// Each field reads alone, so a sibling of the wrong type hides nothing, and
// only a payload that is no JSON object leaves the request unread.
func TestCompleteControlRequestMetadata_ReadsEachRequestFieldAlone(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		payload             string
		toolName, toolUseID string
		loaded              bool
	}{
		"a well-formed request":            {`{"request":{"tool_name":"ExitPlanMode","tool_use_id":"toolu-1"}}`, "ExitPlanMode", "toolu-1", true},
		"a tool use id of the wrong type":  {`{"request":{"tool_name":"ExitPlanMode","tool_use_id":7}}`, "ExitPlanMode", "", true},
		"a tool name of the wrong type":    {`{"request":{"tool_name":7,"tool_use_id":"toolu-1"}}`, "", "toolu-1", true},
		"a request that is no object":      {`{"request":"text"}`, "", "", true},
		"a request with no tool":           {`{"jsonrpc":"2.0","id":7}`, "", "", true},
		"no payload, as of a gone request": {``, "", "", false},
		"a payload that is no JSON":        {`not json`, "", "", false},
		"a payload that is no object":      {`[1]`, "", "", false},
	} {
		meta := completeControlRequestMetadata(controlResponseRequestMetadata{Payload: json.RawMessage(test.payload)})
		assert.Equal(t, test.toolName, meta.ToolName, name)
		assert.Equal(t, agent.ControlToolName([]byte(test.payload)), meta.ToolName, "%s: the service reads the tool name as package agent does", name)
		assert.Equal(t, test.toolUseID, meta.ToolUseID, name)
		assert.Equal(t, test.loaded, meta.Loaded, name)
	}
}

func TestBuildControlResponsePlan_WhitespacePaddedBehaviorStillDecides(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID:   "agent-1",
		RequestID: "plan-1",
		Payload:   []byte(`{"request":{"tool_name":"CodexPlanModePrompt"}}`),
	})
	dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)

	// A behavior string with surrounding whitespace must still resolve to a decision: the envelope is
	// normalized at construction (mirroring agent.DecodeControlBehavior's trimming read), so behavior()
	// reads the trimmed value, hasDecision holds, and the plan-mode handling is not silently skipped.
	plan := buildControlResponsePlanForTest(t, svc, "agent-1", dbAgent, []byte(`{"response":{"request_id":"plan-1","response":{"behavior":" allow "}}}`))

	assert.True(t, plan.requestMeta.Loaded)
	assert.Equal(t, contracts.ControlAnswerBehaviorAllow, plan.behavior(), "behavior() reads the value trimmed at construction")
	assert.True(t, plan.hasDecision, "a whitespace-padded allow still counts as a decision")
}

// TestBuildControlResponsePlan_RequestIDNormalizedConsistently pins that the response envelope's
// request_id is trimmed ONCE at construction, so the hasDecision gate and the plan-mode mutation
// request-id match read the SAME normalized value and can never disagree. A padded-but-nonempty id
// trims and still decides (matching the trimmed requestMeta id); an all-whitespace id normalizes to
// "" and is treated as no-decision on BOTH gates (previously hasDecision read it untrimmed as
// non-empty while the mutation gate trimmed it to "" and skipped -- the inconsistency this closes).
func TestBuildControlResponsePlan_RequestIDNormalizedConsistently(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID:   "agent-1",
		RequestID: "plan-1",
		Payload:   []byte(`{"request":{"tool_name":"CodexPlanModePrompt"}}`),
	})
	dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)

	// A padded-but-nonempty request_id trims to the loaded id, so it decides and its plan-mode
	// mutation gate would match (both read "plan-1").
	padded := buildControlResponsePlanForTest(t, svc, "agent-1", dbAgent, []byte(`{"response":{"request_id":" plan-1 ","response":{"behavior":"allow"}}}`))
	assert.Equal(t, "plan-1", padded.decision.Response.RequestID, "request_id is trimmed at construction")
	assert.True(t, padded.hasDecision, "a padded-nonempty request_id still counts as a decision")

	// An all-whitespace request_id normalizes to "" -> no decision, consistently on both gates (the
	// hasDecision gate no longer reads it untrimmed-nonempty while the mutation gate trims it to "").
	blank := buildControlResponsePlanForTest(t, svc, "agent-1", dbAgent, []byte(`{"response":{"request_id":"   ","response":{"behavior":"allow"}}}`))
	assert.Equal(t, "", blank.decision.Response.RequestID, "an all-whitespace request_id normalizes to empty")
	assert.False(t, blank.hasDecision, "an all-whitespace request_id is no decision on the hasDecision gate too")
}

func TestDeliverControlAnswer_BroadcastsCancelBeforeSyntheticMessage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID:   "agent-1",
		RequestID: "req-1",
		Payload: []byte(`{
			"type":"control_request",
			"request_id":"req-1",
			"request":{"tool_name":"ExitPlanMode"}
		}`),
	})

	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID:    "agent-1",
		Options:    map[string]string{agent.OptionIDModel: "opus"},
		WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	registerAgentWatch(svc, "test-ch", "agent-1", leapmuxv1.WatchMode_WATCH_MODE_FULL, w)

	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-1", workerAnswer{
		content: []byte(`{
			"type":"control_response",
			"response":{
				"subtype":"success",
				"request_id":"req-1",
				"response":{
					"behavior":"deny",
					"message":"Please revise the plan."
				}
			}
		}`),
	})
	require.Empty(t, errText)

	var kinds []string
	for _, stream := range w.streamsSnapshot() {
		ev := decodeWatchAgentEvent(t, stream)
		switch ev.GetEvent().(type) {
		case *leapmuxv1.AgentEvent_ControlCancel:
			kinds = append(kinds, "cancel")
		case *leapmuxv1.AgentEvent_AgentMessage:
			kinds = append(kinds, "message")
		}
	}
	require.GreaterOrEqual(t, len(kinds), 2)
	assert.Equal(t, []string{"cancel", "message"}, kinds[:2])
}

func TestDeliverControlAnswer_PersistsOpenCodeQuestionRow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE}))
	const requestID = "opencode:form:ses_1:frm_1"
	request := marshalJSON(t, map[string]any{
		"type": contracts.OpenCodeNativeEventFormCreated,
		"data": map[string]any{"form": map[string]any{
			"id": "frm_1", "sessionID": "ses_1",
			"metadata": map[string]any{"kind": "question"},
			"fields": []any{
				map[string]any{"key": "task", "type": "string", "title": "Pick a task", "options": []any{map[string]any{"value": "Build", "label": "Build"}}},
				map[string]any{"key": "env", "type": "string", "title": "Pick an environment", "options": []any{map[string]any{"value": "Dev", "label": "Dev"}}},
			},
		}},
	})
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{AgentID: "agent-1", RequestID: requestID, Payload: request})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir()}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")
	// OpenCode builds the answer from the question decision, as AnswerControl does.
	answer, err := agenttest.AnswerControl(svc.Agents.Registry().Plugin(leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE), request, requestID,
		agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{Selected: []string{"Build"}}, &leapmuxv1.QuestionAnswer{Selected: []string{"Dev"}}))
	require.NoError(t, err)
	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", requestID, workerAnswer{content: answer.Content})
	require.Empty(t, errText)
	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source)
	cr := decodeStructuredControlResponse(t, rows[0])
	assert.Equal(t, requestID, cr.RequestID)
	assert.JSONEq(t, string(request), string(cr.Request), "native field keys and titles remain available to label stored answers")
	assert.JSONEq(t, `{"request_id":"opencode:form:ses_1:frm_1","answer":{"task":"Build","env":"Dev"}}`, string(cr.Response), "the stored answer retains the translated native field values")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind), "a control-response answer draws a scroll-rail jump dot")
}

func TestDeliverControlAnswer_PersistsACPPermissionSelectionRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GOOSE,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID:   "agent-1",
		RequestID: "jsonrpc:7",
		Payload: []byte(`{
			"jsonrpc":"2.0",
			"id":7,
			"method":"session/request_permission",
			"params":{
				"options":[
					{"optionId":"proceed_once","name":"Allow once","kind":"allow_once"},
					{"optionId":"cancel","name":"Deny","kind":"reject_once"}
				]
			}
		}`),
	})

	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID:    "agent-1",
		Options:    map[string]string{agent.OptionIDModel: "auto"},
		WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_GOOSE), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	// The answer addresses the stored key, and the Worker restores the
	// runtime's own id before the runtime receives it.
	response := []byte(`{
		"jsonrpc":"2.0",
		"id":"jsonrpc:7",
		"result":{
			"outcome":{"outcome":"selected","optionId":"proceed_once"}
		}
	}`)
	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "jsonrpc:7", workerAnswer{content: response})
	require.Empty(t, errText)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{
		AgentID: "agent-1",
		Seq:     0,
		Limit:   10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source)
	cr := decodeStructuredControlResponse(t, rows[0])
	assert.JSONEq(t, `{
		"jsonrpc":"2.0","id":7,
		"method":"session/request_permission",
		"params":{"options":[
			{"optionId":"proceed_once","name":"Allow once","kind":"allow_once"},
			{"optionId":"cancel","name":"Deny","kind":"reject_once"}
		]}
	}`, string(cr.Request), "the complete permission options retain their native values and labels")
	assert.Equal(t, strings.Replace(string(response), `"jsonrpc:7"`, `7`, 1), string(cr.Response))
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind), "a control-response answer draws a scroll-rail jump dot")
}

// TestDeliverControlAnswer_PersistsClaudePermissionRow covers the Claude permission path: Bash is
// not self-displaying, so the planner's structured control-response row IS the answer and must
// carry the CONTROL_RESPONSE mark.
func TestDeliverControlAnswer_PersistsClaudePermissionRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1",
		Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	response := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-1","response":{"behavior":"allow"}}}`)
	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-1", workerAnswer{content: response})
	require.Empty(t, errText)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source)
	cr := decodeStructuredControlResponse(t, rows[0])
	assert.Equal(t, "req-1", cr.RequestID)
	assert.JSONEq(t, `{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`, string(cr.Request))
	assert.Equal(t, string(response), string(cr.Response))
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind), "the structured row draws the rail jump dot")
}

// TestDeliverControlAnswer_ClaudePermissionBareDenyRetainsNativeResponse covers the deny path when
// the user gave NO reason: agent.DenyResponse auto-fills the contracts.ControlAnswerMessageRejectedByUser placeholder,
// which is now RETAINED verbatim inside the native response (the frontend collapses it to render
// "Rejected"). The backend no longer derives or normalizes label text.
func TestDeliverControlAnswer_ClaudePermissionBareDenyRetainsNativeResponse(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1",
		Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	response := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-1","response":{"behavior":"deny","message":"` + contracts.ControlAnswerMessageRejectedByUser + `"}}}`)
	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-1", workerAnswer{content: response})
	require.Empty(t, errText)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	cr := decodeStructuredControlResponse(t, rows[0])
	assert.Equal(t, string(response), string(cr.Response),
		"the backend retains the native deny response verbatim; the frontend collapses the placeholder")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
}

// TestDeliverControlAnswer_ClaudePermissionDenyWithReasonRetainsMessage is the counterpart: a REAL
// typed reason survives verbatim into the native response for the frontend to render as feedback.
func TestDeliverControlAnswer_ClaudePermissionDenyWithReasonRetainsMessage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1",
		Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	response := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-1","response":{"behavior":"deny","message":"use ripgrep instead"}}}`)
	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-1", workerAnswer{content: response})
	require.Empty(t, errText)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	cr := decodeStructuredControlResponse(t, rows[0])
	assert.Equal(t, string(response), string(cr.Response), "a genuine typed rejection reason survives verbatim into the native response")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
}

func TestDeliverControlAnswer_UsesNestedRequestIDWhenTopLevelIDAlsoExists(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1",
		Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-1", workerAnswer{
		content: []byte(`{
			"id":"jsonrpc-req",
			"type":"control_response",
			"response":{"subtype":"success","request_id":"req-1","response":{"behavior":"allow"}}
		}`),
	})
	require.Empty(t, errText)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	cr := decodeStructuredControlResponse(t, rows[0])
	assert.Equal(t, "req-1", cr.RequestID, "the nested control-response request_id keys the row, not the top-level JSON-RPC id")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
}

func TestDeliverControlAnswerRejectsUnknownRequests(t *testing.T) {
	for _, provider := range []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	} {
		t.Run(provider.String(), func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
				ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: provider,
			}))
			sends := 0
			svc.sendControlResponseFn = func(string, agent.RawInput) error { sends++; return nil }
			state, errText := deliverControlAnswerForTest(t, svc, "agent-1", "missing", workerAnswer{content: []byte(`{"response":{"request_id":"missing","response":{"behavior":"allow"}}}`)})
			require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, state)
			require.NotEmpty(t, errText)
			require.Zero(t, sends)
			rows, err := svc.Queries.ListMessagesByAgentID(t.Context(), db.ListMessagesByAgentIDParams{AgentID: "agent-1", Limit: 10})
			require.NoError(t, err)
			require.Empty(t, rows)
		})
	}
}

// TestDeliverControlAnswer_WithholdsDuplicateAnswerRow pins the idempotency claim: the SAME control
// request answered twice -- an RPC retry, or a second window answering before it received the cancel
// broadcast -- persists exactly ONE structured row + one scroll-rail dot, never two. The first
// answer claims the request id and does all the work; the duplicate (whose request row was deleted by
// the first) is a deduped no-op -- it draws no second row and is NOT re-forwarded to the agent.
func TestDeliverControlAnswer_WithholdsDuplicateAnswerRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1", ClaimToken: "", Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	answer := workerAnswer{content: []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-1","response":{"behavior":"allow"}}}`)}
	for range 2 {
		_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-1", answer)
		require.Empty(t, errText, "neither answer fails -- the winner forwards, the duplicate is a deduped no-op")
	}

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1, "answering the same request twice draws exactly one row, not two")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
}

// TestDeliverControlAnswer_DuplicateAnswerDeletesRequestOnce pins the delete-control half of the
// idempotency claim: firstAnswer controls deleteControlRequest, so ONLY the claim winner deletes
// the pending request and broadcasts its cancel. A duplicate answer (an RPC retry / a second window)
// therefore draws exactly ONE ControlCancel and one row -- never a second delete. Restricting the
// delete to the winner is also what keeps the winner's request read while-present, so a concurrent
// duplicate can't tear the request out from under it and force a context-less / double-marked row.
func TestDeliverControlAnswer_DuplicateAnswerDeletesRequestOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1",
		Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	registerAgentWatch(svc, "test-ch", "agent-1", leapmuxv1.WatchMode_WATCH_MODE_FULL, w)

	answer := workerAnswer{content: []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-1","response":{"behavior":"allow"}}}`)}
	for range 2 {
		_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-1", answer)
		require.Empty(t, errText, "neither answer fails -- the winner forwards, the duplicate is a deduped no-op")
	}

	cancels := 0
	for _, stream := range w.streamsSnapshot() {
		if _, ok := decodeWatchAgentEvent(t, stream).GetEvent().(*leapmuxv1.AgentEvent_ControlCancel); ok {
			cancels++
		}
	}
	assert.Equal(t, 1, cancels, "only the claim winner deletes the request, so the duplicate re-broadcasts no second cancel")

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1, "the duplicate draws no second row")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
}

// TestDeliverControlAnswer_DuplicateDoesNotForward pins winner-only forwarding: a duplicate answer
// (RPC retry / second window) must NOT forward its response to the agent. A request-gone duplicate's
// resolution diverges from the winner's -- here a Codex plan-mode PROMPT approval, which the winner
// handles entirely server-side and never forwards, but whose duplicate resolves PlanModeControl==None
// (request-gone) and, before the fix, forwarded the stray approval envelope onto the agent's stdin.
// The forward is observed via a STOPPED agent: a duplicate that ATTEMPTED to forward would hit
// SendRawInput -> "agent not running" and surface an error; winner-only forward draws none.
func TestDeliverControlAnswer_DuplicateDoesNotForward(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		Options:       marshalOptions(map[string]string{contracts.CodexOptionCollaborationMode: codex.CollaborationDefault}),
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "plan-session"}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentSessionID: "plan-session",
		AgentID:        "agent-1", RequestID: "plan-1",
		Payload: []byte(`{"type":"control_request","request_id":"plan-1","request":{"tool_name":"CodexPlanModePrompt"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		Session: agent.ResumeSession("plan-session"),
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), claudetest.StartEcho)
	require.NoError(t, err)

	// A plan-mode prompt approval with the DEFAULT clearContext=false. The winner handles it
	// server-side (never forwarded) and deletes the request, so the duplicate below reads request-gone
	// A duplicate must not forward this LeapMux-handled response.
	answer := workerAnswer{content: []byte(`{"response":{"request_id":"plan-1","response":{"behavior":"allow"}}}`)}
	confirmPlanCollaborationForTest(t, svc)

	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "plan-1", answer)
	require.Empty(t, errText)
	_ = waitForMessageCount(t, svc, "agent-1", 2)

	// Stop the agent so any forward the duplicate ATTEMPTS surfaces as an "agent not running" error.
	svc.Agents.StopAgent("agent-1")
	_, errText = deliverControlAnswerForTest(t, svc, "agent-1", "plan-1", answer)
	require.Empty(t, errText,
		"a request-gone duplicate must not forward its diverged response -- winner-only forward draws no error even to a stopped agent")

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 2,
		"the duplicate is a no-op: only the winner's one structured row + 'Implement the plan.' prompt, undoubled")
}

// An answer whose content addresses no request cannot answer the request that
// the Worker read, so the Worker refuses it before anything reaches the agent.
func TestDeliverControlAnswerRejectsUnattributableContent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1",
		Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")
	row, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)

	_, _, err = svc.deliverControlAnswer(row, "req-1", workerAnswer{content: []byte(`{"foo":"bar"}`)})
	require.EqualError(t, err, `the answer addresses the request "", not "req-1"`)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Empty(t, rows, "an unattributable answer (no request id) persists no row")
	requireLookupControlRequest(t, ctx, svc.Output, "agent-1", "req-1")
}

// TestDeliverControlAnswer_SkipsStructuredRowForSelfDisplayingTool asserts NO structured row is
// persisted for a self-displaying tool (ExitPlanMode) that is NOT clearing context -- its own
// ingested tool_result carries the mark, so a second synthetic row would double the rail dot.
func TestDeliverControlAnswer_SkipsStructuredRowForSelfDisplayingTool(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1",
		Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"ExitPlanMode"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	// Approve WITHOUT clearContext, so no plan execution / synthetic prompt is persisted.
	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-1", workerAnswer{
		content: []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-1","response":{"behavior":"allow"}}}`),
	})
	require.Empty(t, errText)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Empty(t, rows, "a self-displaying tool's answer lives on its ingested tool_result, not a synthetic row")
}

func TestDeliverControlAnswer_RestoresClaudeSelfDisplayedToolUseType(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-ask",
		Payload: []byte(`{"type":"control_request","request_id":"req-ask","request":{"tool_name":"AskUserQuestion","tool_use_id":"toolu-ask"}}`),
	})
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink.ResetSpans()
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, sink, claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-ask", workerAnswer{
		content: []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-ask","response":{"behavior":"allow","message":"Yes, continue."}}}`),
	})
	require.Empty(t, errText)

	assert.Equal(t, claude.ToolNameAskUserQuestion, sink.GetSpanType("toolu-ask"),
		"the later Claude tool_result relies on this mapping to carry the CONTROL_RESPONSE mark")
}

func TestDeliverControlAnswer_ClaudeExitPlanModeClearContextMarksStructuredRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	planPath := filepath.Join(t.TempDir(), "plan.md")
	writeTestPlanFile(t, planPath, "# Plan\n\nKeep the approval in the transcript.\n")
	require.NoError(t, svc.Queries.UpdateAgentPlan(ctx, db.UpdateAgentPlanParams{
		ID: "agent-1", PlanFilePath: planPath, PlanTitle: "Plan",
	}))
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1",
		Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"ExitPlanMode","tool_use_id":"toolu-exit"}}`),
	})
	_, err = svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-1", workerAnswer{
		planApproval: &leapmuxv1.PlanApprovalSettings{ClearContext: true},
		content:      []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-1","response":{"behavior":"allow"}}}`),
	})
	require.Empty(t, errText)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)

	// A context-clearing plan exit wipes Claude's own tool_result, so the structured row carries the
	// mark instead. Filter to CONTROL_RESPONSE rows to isolate it from any async plan-execution rows.
	controlRows := controlResponseRows(rows)
	require.Len(t, controlRows, 1)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, controlRows[0].Source)
	cr := decodeStructuredControlResponse(t, controlRows[0])
	assert.JSONEq(t, `{"type":"control_request","request_id":"req-1","request":{"tool_name":"ExitPlanMode","tool_use_id":"toolu-exit"}}`, string(cr.Request))
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(controlRows[0].LandmarkKind),
		"clear-context skips Claude's self-displayed tool_result, so the structured row must carry the rail dot")
}

// TestDeliverControlAnswer_EnterPlanModeAllowTrimsRequestID pins the "trim everywhere" rule for
// the plan-mode transition: a control response whose request_id carries surrounding whitespace
// must still switch the agent to plan mode.
func TestDeliverControlAnswer_EnterPlanModeAllowTrimsRequestID(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1",
		Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"EnterPlanMode","tool_use_id":"toolu-enter"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	// The request_id carries surrounding whitespace on the wire.
	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-1", workerAnswer{
		content: []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"  req-1  ","response":{"behavior":"allow"}}}`),
	})
	require.Empty(t, errText)

	dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	got := loadOptions(testRegistry, dbAgent.Options, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	assert.Equal(t, contracts.ClaudeModePlan, got[agent.OptionIDPermissionMode],
		"a whitespace-padded request_id must still apply the EnterPlanMode transition")
}

// TestApplyControlResponsePlanModeMutations pins the once-only plan-mode side effects the WINNER
// applies (the handler calls this inside `if firstAnswer`, so a duplicate never reaches it): an
// approved EnterPlanMode switches the agent into plan mode, while a request-gone answer -- which
// cannot resolve the transition -- touches nothing.
func TestApplyControlResponsePlanModeMutations(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1",
		Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"EnterPlanMode","tool_use_id":"toolu-enter"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	content := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-1","response":{"behavior":"allow"}}}`)
	dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	plan := buildControlResponsePlanForTest(t, svc, "agent-1", dbAgent, content)
	require.True(t, plan.requestMeta.Loaded)
	require.Equal(t, agent.PlanModeControlEnter, plan.resolution.PlanModeControl)

	before := loadOptions(testRegistry, dbAgent.Options, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)[agent.OptionIDPermissionMode]
	require.NotEqual(t, contracts.ClaudeModePlan, before, "sanity: the agent is not already in plan mode")

	require.NoError(t, svc.applyControlResponsePlanModeMutations(dbAgent, plan))
	dbAgent, err = svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, contracts.ClaudeModePlan, loadOptions(testRegistry, dbAgent.Options, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)[agent.OptionIDPermissionMode],
		"an approved EnterPlanMode applies the plan-mode switch")

	// A request-gone answer (no stored request to resolve the transition) mutates nothing.
	svc.Output.ClearPendingControlRequests("agent-1")
	gonePlan := buildControlResponsePlanForTest(t, svc, "agent-1", dbAgent, content)
	require.False(t, gonePlan.requestMeta.Loaded, "sanity: the request is gone")
	// Reset to Default so a no-op is distinguishable from a re-applied Enter transition (which sets Plan).
	dbAgent = svc.setAgentPermissionModeWithAgent(dbAgent, contracts.ClaudeModeDefault)
	require.NoError(t, svc.applyControlResponsePlanModeMutations(dbAgent, gonePlan))
	dbAgent, err = svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, contracts.ClaudeModeDefault, loadOptions(testRegistry, dbAgent.Options, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)[agent.OptionIDPermissionMode],
		"a request-gone answer resolves no transition, so it mutates nothing")
}

// TestDeliverControlAnswer_DuplicateStraddlingRestartStillDeduped is the #258 regression guard for
// the clear-context path: the approved answer's OWN restart (e.g. a clear-context ExitPlanMode) runs
// ClearAgentRuntimeState, which tears down every in-memory tracker -- but the idempotency claim is a
// DURABLE row, keyed by (agent, request, claim_token), so it survives that teardown. A DUPLICATE of the
// answer (an RPC retry, or a second window) echoing the SAME claim_token and arriving AFTER the restart
// is still deduped, drawing exactly ONE row, not two. Because the claim is durable rather than
// in-memory, this also holds across a full worker-PROCESS restart. Contrast
// TestDeliverControlAnswer_ReusedRequestIDAfterRelaunchPersists, where the new subprocess re-issues the
// id with a FRESH claim_token, so a genuine post-relaunch answer persists.
func TestDeliverControlAnswer_DuplicateStraddlingRestartStillDeduped(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1", ClaimToken: "instA", Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	// Both answers echo the SAME instance token (a genuine duplicate -- an RPC retry / a second window
	// on the same instance), so the claim dedups on (agent, req, token).
	answer := workerAnswer{
		content:    []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-1","response":{"behavior":"allow"}}}`),
		claimToken: "instA",
	}
	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-1", answer)
	require.Empty(t, errText, "the winner forwards without an error")
	// The full restart the clear-context plan exit triggers (initiatePlanExecutionRestart ->
	// ClearAgentRuntimeState = ClearPendingControlRequests + CleanupAgent). Neither touches the durable
	// answer claim, so the claim survives and the duplicate below (same token) is deduped.
	svc.Output.ClearAgentRuntimeState("agent-1")
	_, errText = deliverControlAnswerForTest(t, svc, "agent-1", "req-1", answer)
	require.Empty(t, errText, "the straddling duplicate is a deduped no-op")

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1, "a duplicate straddling the restart is deduped -- the surviving claim draws exactly one row")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
}

// TestDeliverControlAnswer_ReusedRequestIDAfterRelaunchPersists is the counterpart: after a relaunch,
// the new subprocess re-issues a request that REUSES the id (its JSON-RPC counter restarted from
// scratch). PublishControlRequest mints a FRESH claim_token for that new instance, which the frontend
// echoes back, so the genuine post-relaunch answer claims a distinct key and persists its OWN row --
// while a stale duplicate of the PRE-relaunch instance (old token) is still deduped, so the reuse
// window stays closed. The distinct claim_token -- not a release step -- is what tells the two apart.
func TestDeliverControlAnswer_ReusedRequestIDAfterRelaunchPersists(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1", ClaimToken: "instA", Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, sink, claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	content := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-1","response":{"behavior":"allow"}}}`)
	// Instance A answers with its echoed token.
	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-1", workerAnswer{content: content, claimToken: "instA"})
	require.Empty(t, errText)

	// Relaunch, then the new subprocess re-issues a request that reuses id "req-1" -- PublishControlRequest
	// mints a fresh token, which the frontend would echo. Read it back (as the frontend does via the
	// broadcast) and answer with it: this genuine post-relaunch answer claims a distinct key and persists.
	svc.Output.ClearPendingControlRequests("agent-1")
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-1", Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`)}))
	reissued := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "req-1")
	require.NotEqual(t, "instA", reissued.ClaimToken, "the reissued instance minted a distinct token")
	_, errText = deliverControlAnswerForTest(t, svc, "agent-1", "req-1", workerAnswer{content: content, claimToken: reissued.ClaimToken})
	require.Empty(t, errText)

	// A stale duplicate of the PRE-relaunch instance (old token) is still deduped -- the reuse window is closed.
	_, errText = deliverControlAnswerForTest(t, svc, "agent-1", "req-1", workerAnswer{content: content, claimToken: "instA"})
	require.Empty(t, errText)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 2, "the two distinct instances persist their own rows; instance A's stale duplicate draws none")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[1].LandmarkKind))
}

// TestDeliverControlAnswer_CursorCreatePlanPersistsOnlyStructuredRow covers the Cursor createPlan
// path, where the provider REWRITES resolution.Content into an ACP outcome. The answer must route
// to exactly ONE structured row (marked CONTROL_RESPONSE) whose response is the transformed outcome
// forwarded to the agent -- never two rows.
func TestDeliverControlAnswer_CursorCreatePlanPersistsOnlyStructuredRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CURSOR,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "jsonrpc:7",
		Payload: []byte(`{"jsonrpc":"2.0","id":7,"method":"cursor/create_plan","params":{}}`),
	})
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CURSOR), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "jsonrpc:7", workerAnswer{
		content: []byte(`{"response":{"request_id":"jsonrpc:7","response":{"behavior":"deny","message":"Needs tests."}}}`),
	})
	require.Empty(t, errText)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{
		AgentID: "agent-1", Seq: 0, Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1, "exactly the structured answer row -- no double-render")
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source)
	cr := decodeStructuredControlResponse(t, rows[0])
	assert.JSONEq(t, `{"jsonrpc":"2.0","id":7,"method":"cursor/create_plan","params":{}}`, string(cr.Request))
	// The response is the TRANSFORMED ACP outcome that was forwarded to Cursor, not the raw envelope.
	var outcome struct {
		Result struct {
			Outcome struct {
				Outcome string `json:"outcome"`
				Reason  string `json:"reason"`
			} `json:"outcome"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(cr.Response, &outcome))
	assert.Equal(t, "rejected", outcome.Result.Outcome.Outcome)
	assert.Equal(t, "Needs tests.", outcome.Result.Outcome.Reason)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind),
		"a control-response answer draws a scroll-rail jump dot")
}

// TestDeliverControlAnswer_CursorCreatePlanApprovePersistsOnlyStructuredRow is the ALLOW sibling:
// createPlan is PlanModeControlNone, so the Allow branch must be a NO-OP (no permission-mode
// switch) while the answer still routes to the single structured "accepted" row.
func TestDeliverControlAnswer_CursorCreatePlanApprovePersistsOnlyStructuredRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CURSOR,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "jsonrpc:8",
		Payload: []byte(`{"jsonrpc":"2.0","id":8,"method":"cursor/create_plan","params":{}}`),
	})
	before, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	_, err = svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", Options: map[string]string{agent.OptionIDModel: "opus"}, WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CURSOR), claudetest.StartEcho)
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")

	_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "jsonrpc:8", workerAnswer{
		content: []byte(`{"response":{"request_id":"jsonrpc:8","response":{"behavior":"allow"}}}`),
	})
	require.Empty(t, errText)

	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{
		AgentID: "agent-1", Seq: 0, Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1, "exactly the structured answer row -- no double-render")
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source)
	cr := decodeStructuredControlResponse(t, rows[0])
	var outcome struct {
		Result struct {
			Outcome struct {
				Outcome string `json:"outcome"`
			} `json:"outcome"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(cr.Response, &outcome))
	assert.Equal(t, "accepted", outcome.Result.Outcome.Outcome)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))

	// createPlan is PlanModeControlNone, so the Allow branch must not touch permission mode.
	after, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, before.Options, after.Options, "approving createPlan must not change agent options/permission mode")
}

// TestNeedsStructuredRow pins the single "does this answer get a synthetic structured row" rule.
// A resolvable request id is required. A genuinely self-displayed answer draws no row except when a
// context-clearing plan exit wipes its echoed tool_result. Otherwise the answer gets the row -- for
// EVERY provider, and even when the stored request is gone (#258): there is no provider-capability
// guard here. #258 survives for an answer CLAIMED while its request existed --
// ListControlResponsesAwaitingRecording recovers that delivered answer after a restart deleted the
// request row. An answer that ARRIVES with no request row never reaches this decision, because
// processControlAnswer refuses it. The "answered twice" duplicate (whose first answer's tool_result
// already carries the mark) is deduped one layer up by processControlAnswer's idempotency claim, so it
// never reaches this decision a second time -- the withhold guard the old SelfDisplaysControlAnswers
// capability provided is subsumed by that claim and intentionally gone.
func TestNeedsStructuredRow(t *testing.T) {
	t.Parallel()

	// mk sets only the fields needsTranscriptRow reads: the resolvable request id and the resolved
	// self-display flag. requestMeta.Loaded no longer participates -- the "answered twice" duplicate
	// is deduped one layer up by processControlAnswer's idempotency claim, not here.
	mk := func(requestID string, selfDisplayed bool) controlResponsePlan {
		var plan controlResponsePlan
		plan.requestMeta.RequestID = requestID
		plan.resolution.SelfDisplayed = selfDisplayed
		return plan
	}
	// selfDisplayedExit builds a genuinely self-displayed plan for the exitPlanClearingContext branch.
	selfDisplayedExit := func(clear bool) controlResponsePlan {
		plan := mk("req-1", true)
		plan.decision.Response.Response.Behavior = contracts.ControlAnswerBehaviorAllow
		plan.resolution.PlanModeControl = agent.PlanModeControlExit
		plan.settings = &leapmuxv1.PlanApprovalSettings{ClearContext: clear}
		return plan
	}

	assert.False(t, mk("", false).needsTranscriptRow(),
		"no request id -> the answer is unattributable and draws no row")

	// Not self-displayed: the answer gets the row for EVERY provider -- Claude permission answers
	// included, and even when the stored request is gone (#258: an answer claimed while its request
	// existed, which the replay sweep recovers after the request row disappeared). No
	// provider-capability guard here: a request-gone duplicate whose first answer already carries
	// the mark is stopped earlier by the idempotency claim, so it never reaches this decision twice.
	assert.True(t, mk("req-1", false).needsTranscriptRow(),
		"not self-displayed -> structured row")

	// A genuinely self-displayed answer: its own tool_result owns the mark, except a context-clearing
	// plan exit wipes that row, where the structured row carries it instead.
	assert.False(t, selfDisplayedExit(false).needsTranscriptRow(),
		"self-displayed, not clearing context -> tool_result owns the mark, no structured row")
	assert.True(t, selfDisplayedExit(true).needsTranscriptRow(),
		"self-displayed, context-clearing plan exit wipes the tool_result -> structured row carries the mark")
}

func TestExitPlanClearingContext(t *testing.T) {
	t.Parallel()

	// The single triple that needsTranscriptRow keys the mark-carrying row off (and that controls the
	// once-only initiatePlanExecution): an APPROVED ExitPlanMode that ALSO clears context (the
	// transcript row is wiped, so the structured row carries the mark and the approval is not
	// forwarded). The stored request must identify a plan exit.
	mk := func(behavior string, ctrl agent.PlanModeControlKind, clear bool) controlResponsePlan {
		var plan controlResponsePlan
		plan.decision.Response.Response.Behavior = behavior
		plan.settings = &leapmuxv1.PlanApprovalSettings{ClearContext: clear}
		plan.resolution.PlanModeControl = ctrl
		return plan
	}
	assert.True(t, mk(contracts.ControlAnswerBehaviorAllow, agent.PlanModeControlExit, true).exitPlanClearingContext())
	assert.False(t, mk(contracts.ControlAnswerBehaviorDeny, agent.PlanModeControlExit, true).exitPlanClearingContext(), "deny is not an approval")
	assert.False(t, mk(contracts.ControlAnswerBehaviorAllow, agent.PlanModeControlEnter, true).exitPlanClearingContext(), "enter is not exit")
	assert.False(t, mk(contracts.ControlAnswerBehaviorAllow, agent.PlanModeControlExit, false).exitPlanClearingContext(), "not clearing context")
}

func TestResolveTargetMode(t *testing.T) {
	t.Parallel()

	// The permission mode that the plan decision states wins when present.
	assert.Equal(t, contracts.ClaudeModePlan, resolveTargetMode(contracts.ClaudeModePlan, contracts.ClaudeModeDefault))
	// Empty falls back to the caller's default -- the ONE thing the plan-prompt path
	// (contracts.ClaudeModeDefault) and the ExitPlanMode path (contracts.ClaudeModeAcceptEdits) differ on.
	assert.Equal(t, contracts.ClaudeModeDefault, resolveTargetMode("", contracts.ClaudeModeDefault))
	assert.Equal(t, contracts.ClaudeModeAcceptEdits, resolveTargetMode("", contracts.ClaudeModeAcceptEdits))
}

// An empty response must remain empty and retain its transcript row.
func TestPersistControlResponseRow_EmptyContentPersistsRowNotDropped(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	var plan controlResponsePlan
	plan.requestMeta.RequestID = "req-1"
	plan.resolution.Content = []byte{}

	persistControlResponseForTest(t, svc, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, plan)

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 1, "an empty-but-non-nil Content must not silently drop the answer row")
	cr := decodeStructuredControlResponse(t, rows[0])
	assert.Equal(t, "req-1", cr.RequestID)
	assert.Empty(t, cr.Response)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
}

// Malformed response bytes must remain available in the transcript and Raw JSON view.
func TestPersistControlResponseRow_InvalidJSONContentPersistsRowNotDropped(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	var plan controlResponsePlan
	plan.requestMeta.RequestID = "req-1"
	plan.resolution.Content = []byte("not json at all")

	persistControlResponseForTest(t, svc, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, plan)

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 1, "a non-empty but invalid-JSON Content must not silently drop the answer row")
	cr := decodeStructuredControlResponse(t, rows[0])
	assert.Equal(t, "req-1", cr.RequestID)
	assert.Equal(t, "not json at all", string(cr.Response))
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
}

// TestPersistControlResponseRow_IsUserSourcedCountsAsUserMessage pins that the structured
// control-response row is USER-sourced (not LEAPMUX). A control answer is the user's own response to
// the agent, so -- matching how every non-Claude provider-resolved answer was persisted on the
// pre-#258 path (a USER {content} row) -- it counts toward HasUserMessages (the resume-decision
// predicate in resolveResumeSessionID: answering a control request alone can make a session
// resumable) and its bubble exposes data-role="user". The isSynthetic flag, NOT the source, routes it
// to the control_response renderer, so USER source does not make it render as a plain user bubble. The
// row seq (1) is above the default session_start_seq (0), so HasUserMessages returning true is due to
// the USER source, not the seq gate.
func TestPersistControlResponseRow_IsUserSourcedCountsAsUserMessage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	var plan controlResponsePlan
	plan.requestMeta.RequestID = "req-1"
	plan.resolution.Content = []byte(`{"jsonrpc":"2.0","id":7,"result":{"decision":"accept"}}`)
	persistControlResponseForTest(t, svc, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, plan)

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source,
		"a control-response answer is the user's own response, persisted as a USER row")
	assert.Greater(t, rows[0].Seq, int64(0), "sanity: the row is above the default session_start_seq, so only the source decides HasUserMessages")

	hasUser, err := svc.Queries.HasUserMessages(ctx, "agent-1")
	require.NoError(t, err)
	assert.True(t, hasUser,
		"a control-response answer counts as a user message for resolveResumeSessionID -- answering alone can make a session resumable")
}

// TestPersistControlResponseRow_MakesSessionResumable pins the USER-source decision at the actual
// resume DECISION point (resolveResumeSessionID), not just its HasUserMessages building block: a
// non-resumed agent whose ONLY interaction is answering a control request -- no typed prompt -- goes
// from not-resumable to resumable once the answer row is persisted, because that row is now a USER
// message. This is the auto-started / control-answer-only session the pre-uniform-USER LEAPMUX source
// excluded from resume; uniform USER includes it. The seq of the answer row is above the
// session_start_seq recorded at UpdateAgentSessionID, so the flip is due to the source, not the seq gate.
func TestPersistControlResponseRow_MakesSessionResumable(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	// Agent startup assigns a session ID (and records session_start_seq). resumed==0, so resumability
	// hinges entirely on whether a USER message exists past session_start_seq.
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		AgentSessionID: "session-A", ID: "agent-1",
	}))

	dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	require.Empty(t, svc.resolveResumeSessionID("agent-1", dbAgent.AgentSessionID, dbAgent.Resumed),
		"before any answer, a never-typed-into session is not resumable")

	var plan controlResponsePlan
	plan.requestMeta.RequestID = "req-1"
	plan.resolution.Content = []byte(`{"jsonrpc":"2.0","id":7,"result":{"decision":"accept"}}`)
	persistControlResponseForTest(t, svc, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, plan)

	dbAgent, err = svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "session-A",
		svc.resolveResumeSessionID("agent-1", dbAgent.AgentSessionID, dbAgent.Resumed),
		"answering a control request alone makes the session resumable -- the answer is a USER row")
}

// TestProcessControlAnswer pins the forward decision of processControlAnswer, which
// deliverControlAnswer runs for AnswerControl. A plain answer forwards its bytes, and a deduped
// duplicate or a server-side plan-mode prompt forwards nothing. processControlAnswerForTest captures
// the bytes at the native delivery boundary, so the test needs no channel sender.
func TestProcessControlAnswer(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("forwards a plain permission answer, then dedups its duplicate", func(t *testing.T) {
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "req-1", ClaimToken: "tok-1",
			Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`),
		})
		dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
		require.NoError(t, err)
		content := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-1","response":{"behavior":"allow"}}}`)

		bytes, forward, responseErr := processControlAnswerForTest(svc, dbAgent, content, "tok-1")
		require.NoError(t, responseErr)
		require.True(t, forward, "a plain permission answer is forwarded to the agent")
		assert.Equal(t, content, bytes, "the forwarded bytes are the (unrewritten) response content")

		// The duplicate echoes the SAME instance token, so it lost the idempotency claim taken by the
		// first call and forwards nothing.
		bytes, forward, responseErr = processControlAnswerForTest(svc, dbAgent, content, "tok-1")
		require.NoError(t, responseErr)
		assert.False(t, forward, "a duplicate answer (same claim token) is a deduped no-op and is not re-forwarded")
		assert.Nil(t, bytes)
	})

	t.Run("a reissued instance's answer (fresh claim token) forwards despite the reused request_id", func(t *testing.T) {
		// The id-reuse closure at the processControlAnswer level: a stale duplicate of a prior instance
		// (old token) is deduped, but the genuine answer to a reissued request whose new instance minted a
		// FRESH token is forwarded, not withheld as a duplicate of the reused id.
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "req-1", ClaimToken: "instA",
			Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`),
		})
		dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
		require.NoError(t, err)
		content := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-1","response":{"behavior":"allow"}}}`)

		_, forward, responseErr := processControlAnswerForTest(svc, dbAgent, content, "instA")
		require.NoError(t, responseErr)
		require.True(t, forward, "instance A's answer forwards")
		// Re-store req-1 (the reissued instance) and answer with a DIFFERENT token.
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "req-1", ClaimToken: "instB",
			Payload: []byte(`{"type":"control_request","request_id":"req-1","request":{"tool_name":"Bash"}}`),
		})
		_, forward, responseErr = processControlAnswerForTest(svc, dbAgent, content, "instB")
		require.NoError(t, responseErr)
		assert.True(t, forward, "the reissued instance's answer (fresh token) forwards -- not withheld as a duplicate of the reused id")

		// A stale duplicate of instance A (old token) is STILL deduped.
		_, forward, responseErr = processControlAnswerForTest(svc, dbAgent, content, "instA")
		require.NoError(t, responseErr)
		assert.False(t, forward, "instance A's stale duplicate stays deduped even after instance B answered")
	})

	t.Run("does not forward a plan-mode prompt (handled server-side)", func(t *testing.T) {
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			Options:       marshalOptions(map[string]string{contracts.CodexOptionCollaborationMode: codex.CollaborationDefault}),
		}))
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "plan-1",
			Payload: []byte(`{"type":"control_request","request_id":"plan-1","request":{"tool_name":"CodexPlanModePrompt"}}`),
		})
		dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
		require.NoError(t, err)

		bytes, forward, responseErr := processControlAnswerForTest(svc, dbAgent,
			[]byte(`{"response":{"request_id":"plan-1","response":{"behavior":"allow"}}}`), "plan-tok")
		require.NoError(t, responseErr)
		assert.False(t, forward, "a plan-mode prompt is handled server-side, never forwarded")
		assert.Nil(t, bytes)
	})

	// A provider that cannot build a frame its agent can parse refuses the
	// resolution, and the refusal states why. An empty Content cannot carry that
	// meaning: resolveControlResponsePlan backfills the raw answer bytes over
	// it, so clearing Content forwards the exact envelope the provider refused
	// to send -- a frame the app-server cannot parse, on its stdin.
	t.Run("a provider's withheld resolution is not forwarded", func(t *testing.T) {
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
		}))
		// The stored request has no native wire ID, so the provider must refuse
		// delivery. It agrees with its key, so the provider's own refusal is the
		// one that stops the answer.
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "req-gone", ClaimToken: "tok-1",
			Payload: []byte(`{"type":"control_request","request_id":"req-gone","method":"interaction/requestPermission","request":{"tool_name":"Bash"}}`),
		})
		dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
		require.NoError(t, err)
		content := []byte(`{"type":"control_response","response":{"request_id":"req-gone","response":{"behavior":"allow"}}}`)

		bytes, forward, responseErr := processControlAnswerForTest(svc, dbAgent, content, "tok-1")
		require.EqualError(t, responseErr, agent.RefusalUnreadableRequest)
		assert.False(t, forward, "no frame may reach the app-server's stdin")
		assert.Nil(t, bytes)
	})

	// The plan-exit fallback mode is the PROVIDER's own word. Shared code that stamped
	// Claude's `acceptEdits` persisted a mode ZCode's session/setMode rejects, so the
	// mode chip showed a value the session had never entered.
	t.Run("an approved plan exit lands on the provider's own mode", func(t *testing.T) {
		cases := []struct {
			name     string
			provider leapmuxv1.AgentProvider
			toolName string
			want     string
			// payload is the stored request. Empty uses the control_request shape
			// that Claude and ZCode share.
			payload string
			// requestID is the key that payload gives. Empty is the key of the
			// shared shape, plan-1.
			requestID string
		}{
			{
				name: "claude", provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				toolName: claude.ToolNameExitPlanMode, want: contracts.ClaudeModeAcceptEdits,
			},
			{
				name: "zcode", provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
				toolName: contracts.ZCodeToolNameExitPlanMode, want: contracts.ZCodeModeBuild,
			},
			{
				name: "mimo", provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_MIMO_CODE,
				toolName: contracts.MiMoToolPlanExit, want: contracts.MiMoModeBuild,
				requestID: "mimo-question:que_1",
				payload: `{"type":"question.asked","properties":{"id":"que_1","sessionID":"ses_1",` +
					`"questions":[{"key":"plan_exit","params":{"plan":"plan.md"}}]},` +
					`"request":{"tool_name":"plan_exit","tool_use_id":"call-1"}}`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				svc, _, _ := setupTestService(t)
				require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
					ID: "agent-1", WorkingDir: t.TempDir(),
					AgentProvider: tc.provider,
				}))
				payload := tc.payload
				if payload == "" {
					payload = `{"type":"control_request","request_id":"plan-1","id":7,` +
						`"method":"interaction/requestUserInput",` +
						`"request":{"tool_name":"` + tc.toolName + `","tool_use_id":"call-1"}}`
				}
				requestID := tc.requestID
				if requestID == "" {
					requestID = "plan-1"
				}
				createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
					AgentID: "agent-1", RequestID: requestID, Payload: []byte(payload), ClaimToken: "plan-tok",
				})
				dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
				require.NoError(t, err)

				// Approve with NO permissionMode: the banner's unchecked state, which is
				// what makes the provider's own fallback the answer.
				_, _, responseErr := processControlAnswerForTest(svc, dbAgent,
					agent.ControlResponseEnvelope(requestID, map[string]any{"behavior": contracts.ControlAnswerBehaviorAllow}),
					"plan-tok")
				require.NoError(t, responseErr)

				updated, err := svc.Queries.GetAgentByID(ctx, "agent-1")
				require.NoError(t, err)
				opts := map[string]string{}
				require.NoError(t, json.Unmarshal([]byte(updated.Options), &opts))
				assert.Equal(t, tc.want, opts[agent.OptionIDPermissionMode])
			})
		}
	})
}

func TestDeliverControlAnswerKeepsInvalidAnswersRetryable(t *testing.T) {
	t.Parallel()
	// Each request is stored under the key that its provider publishes it
	// under, and each answer addresses that key.
	for _, test := range []struct {
		name      string
		provider  leapmuxv1.AgentProvider
		requestID string
		request   string
		invalid   string
		valid     string
	}{
		{
			name:      "mcp elicitation",
			provider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			requestID: "jsonrpc:1",
			request:   `{"id":1,"method":"mcpServer/elicitation/request","params":{"message":"Choose a value","requestedSchema":{"type":"object"}}}`,
			invalid:   `{"response":{"request_id":"jsonrpc:1","response":{"action":"invalid"}}}`,
			valid:     `{"response":{"request_id":"jsonrpc:1","response":{"action":"decline"}}}`,
		},
		{
			name:      "pi mcp approval",
			provider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
			requestID: "req-1",
			request:   `{"type":"extension_ui_request","id":"req-1","method":"select","title":"MCP: form_probe_echo\n\nArguments:\n{}","options":["Allow once","Allow for session","Deny"]}`,
			invalid:   `{"response":{"request_id":"req-1","response":{"action":"accept","_meta":{"persist":"always"}}}}`,
			valid:     `{"response":{"request_id":"req-1","response":{"action":"decline"}}}`,
		},
		{
			name:      "zcode permission",
			provider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
			requestID: "req-1",
			request:   `{"type":"control_request","request_id":"req-1","id":7,"method":"interaction/requestUserInput","request":{"tool_name":"Bash","tool_use_id":"call-1"}}`,
			invalid:   `{"response":{"request_id":"req-1","response":{"behavior":"invalid"}}}`,
			valid:     `{"response":{"request_id":"req-1","response":{"behavior":"deny"}}}`,
		},
		{
			name:      "mimo question",
			provider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_MIMO_CODE,
			requestID: "mimo-question:que_1",
			request:   `{"type":"question.asked","properties":{"id":"que_1","sessionID":"ses_1","questions":[{"question":"Pick","options":[{"label":"A"}]}]},"request":{"tool_name":"question","tool_use_id":"call-1"}}`,
			invalid:   `{"response":{"request_id":"mimo-question:que_1","response":{"behavior":"allow"}}}`,
			valid:     `{"jsonrpc":"2.0","id":"mimo-question:que_1","result":{"answers":[["A"]]}}`,
		},
		{
			name:      "mimo permission",
			provider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_MIMO_CODE,
			requestID: "mimo-permission:per_1",
			request:   `{"type":"permission.asked","properties":{"id":"per_1","sessionID":"ses_1","permission":"bash"},"request":{"tool_name":"bash","tool_use_id":"call-1"}}`,
			invalid:   `{"jsonrpc":"2.0","id":"mimo-permission:per_1","result":{"outcome":{"outcome":"selected","optionId":"forever"}}}`,
			valid:     `{"jsonrpc":"2.0","id":"mimo-permission:per_1","result":{"outcome":{"outcome":"selected","optionId":"always"}}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			svc, _, _ := setupTestService(t)
			require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
				ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: test.provider,
			}))
			createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
				AgentID: "agent-1", RequestID: test.requestID, ClaimToken: "claim-1", Payload: []byte(test.request),
			})
			row, err := svc.Queries.GetAgentByID(ctx, "agent-1")
			require.NoError(t, err)
			state, errText := deliverControlAnswerForTest(t, svc, "agent-1", test.requestID, workerAnswer{
				content: []byte(test.invalid), claimToken: "claim-1",
			})
			require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, state)
			require.NotEmpty(t, errText)
			assert.NotEqual(t, agent.RefusalUnreadableRequest, errText, "the answer is at fault, not the stored request")
			pending := requireLookupControlRequest(t, ctx, svc.Output, "agent-1", test.requestID)
			assert.Equal(t, "claim-1", pending.ClaimToken)
			_, forward, responseErr := processControlAnswerForTest(svc, row, []byte(test.valid), "claim-1")
			require.NoError(t, responseErr)
			assert.True(t, forward, "the invalid answer must not consume the response claim")
		})
	}
}

func buildControlResponsePlanForTest(t *testing.T, svc *Service, agentID string, row db.Agent, content []byte) controlResponsePlan {
	t.Helper()
	plugin := testRegistry.Plugin(row.AgentProvider)
	meta, err := svc.loadControlResponseRequestMetadata(agentID, plugin.ControlResponseRequestID(content))
	require.NoError(t, err)
	return resolveControlResponsePlan(plugin, meta, content, nil)
}

// confirmPlanCollaborationForTest acknowledges only the expected Codex plan-mode change.
// The process fixture supplies input delivery; this callback supplies the separate settings protocol.
func confirmPlanCollaborationForTest(t *testing.T, svc *Service) {
	t.Helper()
	svc.updateAgentSettingsFn = func(agentID string, options OptionMap) agent.SettingsApplyResult {
		assert.Equal(t, "agent-1", agentID)
		assert.Equal(t, OptionMap{contracts.CodexOptionCollaborationMode: codex.CollaborationDefault}, options)
		value := codex.CollaborationDefault
		return agent.SettingsApplyResult{
			AppliedLive:     true,
			Settlements:     agent.OptionSettlements{contracts.CodexOptionCollaborationMode: {State: agent.OptionSettlementConfirmed, Value: &value}},
			SurfacedOptions: OptionMap{contracts.CodexOptionCollaborationMode: value},
		}
	}
}

type qoderPlanTestAgent struct{ agent.Agent }

func (*qoderPlanTestAgent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	return qoder.Registration().OptionGroups
}

func (*qoderPlanTestAgent) SettingsSnapshot() agent.SettingsApplyResult {
	return agent.ConfirmedSettings(map[string]string{agent.OptionIDPermissionMode: contracts.QoderModePlan})
}

func TestDeliverControlAnswer_QoderPlanExitAppliesSelectedMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		confirmNative  bool
		wantStoredMode string
		wantError      bool
	}{
		{name: "native confirmation", confirmNative: true, wantStoredMode: contracts.QoderModeAuto},
		{name: "native refusal", confirmNative: false, wantStoredMode: contracts.QoderModePlan, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			svc, _, _ := setupTestService(t)
			require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
				ID: "agent-1", WorkingDir: t.TempDir(),
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER,
				Options:       `{"permissionMode":"plan"}`,
			}))
			createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
				AgentID: "agent-1", RequestID: "qoder-exit",
				Payload: []byte(`{"type":"control_request","request_id":"qoder-exit","request":{"tool_name":"ExitPlanMode","tool_use_id":"exit-plan"}}`),
			})
			stored, err := svc.Queries.GetAgentByID(ctx, "agent-1")
			require.NoError(t, err)
			decision := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"qoder-exit","response":{"behavior":"allow"}}}`)
			plan := buildControlResponsePlanForTest(t, svc, "agent-1", stored, decision)
			require.Equal(t, agent.PlanModeControlExit, plan.resolution.PlanModeControl)
			start := func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
				base, err := claudetest.StartSilent(ctx, opts, sink)
				if err != nil {
					return nil, err
				}
				return &qoderPlanTestAgent{Agent: base}, nil
			}
			_, err = svc.Agents.StartAgentWith(ctx, agent.Options{
				AgentID: "agent-1", Options: map[string]string{agent.OptionIDPermissionMode: contracts.QoderModePlan}, WorkingDir: t.TempDir(),
			}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER), start)
			require.NoError(t, err)
			defer svc.Agents.StopAgent("agent-1")
			svc.sendControlResponseFn = func(string, agent.RawInput) error { return nil }
			nativeWrites := 0
			svc.updateAgentSettingsFn = func(agentID string, options OptionMap) agent.SettingsApplyResult {
				nativeWrites++
				assert.Equal(t, "agent-1", agentID)
				assert.Equal(t, OptionMap{agent.OptionIDPermissionMode: contracts.QoderModeAuto}, options)
				if !tc.confirmNative {
					return agent.SettingsApplyResult{AppliedLive: false, Settlements: agent.OptionSettlements{
						agent.OptionIDPermissionMode: {State: agent.OptionSettlementUnresolved},
					}}
				}
				mode := contracts.QoderModeAuto
				return agent.SettingsApplyResult{
					AppliedLive: true,
					Settlements: agent.OptionSettlements{
						agent.OptionIDPermissionMode: {State: agent.OptionSettlementConfirmed, Value: &mode},
					},
					SurfacedOptions: OptionMap{agent.OptionIDPermissionMode: mode},
				}
			}

			_, errText := deliverControlAnswerForTest(t, svc, "agent-1", "qoder-exit", workerAnswer{
				planApproval: &leapmuxv1.PlanApprovalSettings{PermissionMode: contracts.QoderModeAuto},
				content:      decision,
			})
			assert.Equal(t, 1, nativeWrites, "an approved exit must apply the mode to Qoder")
			if tc.wantError {
				require.NotEmpty(t, errText)
			} else {
				require.Empty(t, errText)
			}
			row, err := svc.Queries.GetAgentByID(ctx, "agent-1")
			require.NoError(t, err)
			assert.Equal(t, tc.wantStoredMode, loadOptions(testRegistry, row.Options, row.AgentProvider)[agent.OptionIDPermissionMode])
		})
	}
}

// planExitDeferrerStub records the modes the service hands to a running provider
// that defers an approved plan exit's mode. IdleAgent carries the rest of the
// agent interface, except Wait: it must block until Stop, or the manager's exit
// watcher retires the agent the moment StartAgentWith returns.
type planExitDeferrerStub struct {
	agenttest.IdleAgent
	done  chan struct{}
	modes []string
}

func newPlanExitDeferrerStub() *planExitDeferrerStub {
	return &planExitDeferrerStub{done: make(chan struct{})}
}

func (stub *planExitDeferrerStub) DeferPlanExitMode(mode string) {
	stub.modes = append(stub.modes, mode)
}

func (stub *planExitDeferrerStub) Stop() {
	select {
	case <-stub.done:
	default:
		close(stub.done)
	}
}

func (stub *planExitDeferrerStub) Wait() error {
	<-stub.done
	return nil
}

// TestRecordControlResponsePlanModeHandsTheExitModeToARunningDeferrer pins the
// hand-off for a provider whose native plan exit must complete before its mode
// can change. ZCode is the case: session/setMode turns the plan flag off, so a
// mode sent while its ExitPlanMode still runs fails the exit ("You are not in
// plan mode"). The service persists the chosen mode and hands the SAME value to
// the running provider, which applies it once its own event reports the exit
// finished. Without the hand-off, the saved mode never reached the session.
func TestRecordControlResponsePlanModeHandsTheExitModeToARunningDeferrer(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
	}))
	deferrer := newPlanExitDeferrerStub()
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: "agent-1", WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE),
		func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			return deferrer, nil
		})
	require.NoError(t, err)
	defer svc.Agents.StopAgent("agent-1")
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		ID: "agent-1", AgentSessionID: "zcode-session-1",
	}))

	plan := controlResponsePlan{
		requestMeta: controlResponseRequestMetadata{
			RequestID: "req-1", AgentSessionID: "zcode-session-1", Loaded: true,
		},
		resolution:  agent.ControlResponseResolution{PlanModeControl: agent.PlanModeControlExit},
		settings:    &leapmuxv1.PlanApprovalSettings{PermissionMode: contracts.ZCodeModeYolo},
		hasDecision: true,
	}
	plan.decision.Response.RequestID = "req-1"
	plan.decision.Response.Response.Behavior = contracts.ControlAnswerBehaviorAllow

	require.NoError(t, svc.recordControlResponsePlanMode(t.Context(), "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, plan))
	assert.Equal(t, []string{contracts.ZCodeModeYolo}, deferrer.modes,
		"an approved exit hands its chosen mode to the running provider that defers it")

	// The denial path hands nothing: a rejected exit keeps the session's mode.
	deferrer.modes = nil
	plan.decision.Response.Response.Behavior = contracts.ControlAnswerBehaviorDeny
	plan.resolution.PlanModeControl = agent.PlanModeControlNone
	require.NoError(t, svc.recordControlResponsePlanMode(t.Context(), "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, plan))
	assert.Empty(t, deferrer.modes, "no approval means no deferred mode")
}

// asyncQuestionPayload is the request payload the worker stores for one Codex
// async question (see the Codex provider's publish path).
func asyncQuestionPayload(requestID string) []byte {
	return []byte(`{"type":"control_request","request_id":"` + requestID + `","request":{"tool_name":"` +
		contracts.CodexControlToolAsyncQuestion + `","input":{"question_item_id":"[\"request_user_input_async\",\"call_1\",0]",` +
		`"title":"Which color should I use?","options":["Blue","Red"]}}}`)
}

// questionAnswerResponse is the neutral answer to one async question.
func questionAnswerResponse(requestID, answer string) []byte {
	// String-only fields cannot fail JSON encoding.
	encoded, _ := json.Marshal(map[string]any{"response": map[string]any{
		"request_id": requestID, "response": map[string]string{"behavior": "allow", "answer": answer},
	}})
	return encoded
}

// questionSkipResponse is the neutral skip of one async question.
func questionSkipResponse(requestID string) []byte {
	return []byte(`{"response":{"request_id":"` + requestID + `","response":{"behavior":"deny"}}}`)
}

// createAsyncQuestionTestAgent stores one non-blocking async question request
// for an agent whose session matches it, and keeps the queue paused so the
// queued answer stays observable.
func createAsyncQuestionTestAgent(t *testing.T, svc *Service) db.Agent {
	t.Helper()
	ctx := t.Context()
	createClaimTestAgent(t, svc, "agent-1")
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "question-1", ClaimToken: "claim-1",
		Payload: asyncQuestionPayload("question-1"), NonBlocking: true,
	})
	row, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	return row
}

func TestProcessControlAnswer_AsyncQuestionAnswerQueuesTheQuestionAnswer(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := createAsyncQuestionTestAgent(t, svc)
	ctx := t.Context()

	_, forward, responseErr := processControlAnswerForTest(svc, row, questionAnswerResponse("question-1", "Red"), "claim-1")

	require.NoError(t, responseErr)
	assert.False(t, forward, "LeapMux owns the question, so no response reaches the provider")
	answer, err := svc.Queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "question-1", ClaimToken: "claim-1"})
	require.NoError(t, err)
	queue, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, queue.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER, queue.Items[0].Kind)
	assert.Equal(t, "Red", queue.Items[0].TextPreview)
	assert.NotEmpty(t, answer.InputID)
	assert.Equal(t, answer.InputID, queue.Items[0].ID, "the input carries the answer's queue identity")
	rows, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, controlResponseRows(rows), "the queued input's own row shows the answer")
	_, err = svc.Queries.GetControlRequest(ctx, db.GetControlRequestParams{AgentID: "agent-1", RequestID: "question-1"})
	assert.ErrorIs(t, err, sql.ErrNoRows, "the answered request is deleted")
}

func TestProcessControlAnswer_AsyncQuestionSkipRecordsTheControlRow(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := createAsyncQuestionTestAgent(t, svc)
	ctx := t.Context()

	_, forward, responseErr := processControlAnswerForTest(svc, row, questionSkipResponse("question-1"), "claim-1")

	require.NoError(t, responseErr)
	assert.False(t, forward, "a skip sends nothing")
	queue, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Empty(t, queue.Items)
	rows := waitForMessageCount(t, svc, "agent-1", 1)
	marked := controlResponseRows(rows)
	require.Len(t, marked, 1, "a skip records one control-response row")
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, marked[0].Source)
	_, err = svc.Queries.GetControlRequest(ctx, db.GetControlRequestParams{AgentID: "agent-1", RequestID: "question-1"})
	assert.ErrorIs(t, err, sql.ErrNoRows, "the skipped request is deleted")
}

func TestProcessControlAnswer_AsyncQuestionSkipSurvivesASessionChange(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := createAsyncQuestionTestAgent(t, svc)
	ctx := t.Context()
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-2"}))

	_, forward, responseErr := processControlAnswerForTest(svc, row, questionSkipResponse("question-1"), "claim-1")

	require.NoError(t, responseErr, "a skip sends nothing, so the session does not matter")
	assert.False(t, forward)
	_, err := svc.Queries.GetControlRequest(ctx, db.GetControlRequestParams{AgentID: "agent-1", RequestID: "question-1"})
	assert.ErrorIs(t, err, sql.ErrNoRows, "the skipped request is deleted")
}

// fixedResolutionTestProvider answers every control response with one stored
// resolution, so a test can state an invariant violation the shipped providers
// never produce.
type fixedResolutionTestProvider struct {
	agent.Provider
	resolution agent.ControlResponseResolution
}

func (p fixedResolutionTestProvider) ResolveControlResponse(agent.ControlResponseContext) agent.ControlResponseResolution {
	return p.resolution
}

func TestProcessControlAnswerRefusesAnInvalidFollowUp(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		resolution agent.ControlResponseResolution
		want       string
	}{
		{
			name:       "a question answer without LeapMux ownership",
			resolution: agent.ControlResponseResolution{FollowUp: agent.QuestionAnswerFollowUp("Red")},
			want:       "a question-answer follow-up requires a question that LeapMux owns",
		},
		{
			name: "a kind with no text",
			resolution: agent.ControlResponseResolution{
				FollowUp: agent.ControlFollowUp{Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK},
			},
			want: "the resolution states a follow-up that is neither empty nor a queueable kind with its text",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
			plugin := fixedResolutionTestProvider{Provider: testRegistry.Plugin(provider), resolution: tc.resolution}
			svc, _, _ := setupTestService(t, withRegistry(registryWithPlugin(t, provider, plugin)))
			createClaimTestAgent(t, svc, "agent-1")
			createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
				AgentID: "agent-1", RequestID: "question-1", ClaimToken: "claim-1", Payload: asyncQuestionPayload("question-1"),
			})
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)

			_, forward, responseErr := processControlAnswerForTest(svc, row, questionAnswerResponse("question-1", "Red"), "claim-1")

			require.ErrorContains(t, responseErr, tc.want)
			assert.False(t, forward)
			_, err = svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "question-1", ClaimToken: "claim-1"})
			assert.ErrorIs(t, err, sql.ErrNoRows, "nothing is stored")
			requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "question-1")
			rows, err := svc.Queries.ListMessagesByAgentID(t.Context(), db.ListMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0, Limit: 10})
			require.NoError(t, err)
			assert.Empty(t, rows)
		})
	}
}

func TestControlResponseAnswerStoresTheFollowUpKind(t *testing.T) {
	t.Parallel()

	t.Run("a question answer", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		row := createAsyncQuestionTestAgent(t, svc)

		_, _, responseErr := processControlAnswerForTest(svc, row, questionAnswerResponse("question-1", "Red"), "claim-1")

		require.NoError(t, responseErr)
		answer, err := svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "question-1", ClaimToken: "claim-1"})
		require.NoError(t, err)
		assert.Equal(t, "Red", answer.FollowUp)
		assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER, answer.FollowUpKind)
		assert.EqualValues(t, 7, answer.FollowUpKind, "the row stores the AgentInputKind ordinal")
	})

	t.Run("blocking feedback", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
		}))
		require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
		_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
		require.NoError(t, err)
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "request-1", ClaimToken: "claim-1",
			Payload: []byte(`{"id":7,"method":"interaction/requestUserInput","request_id":"request-1","request":{"tool_name":"AskUserQuestion","tool_use_id":"tool-1","input":{"questions":[{"question":"Review"}]}}}`),
		})
		row, err := svc.Queries.GetAgentByID(ctx, "agent-1")
		require.NoError(t, err)

		_, forward, responseErr := processControlAnswerForTest(svc, row,
			[]byte(`{"response":{"request_id":"request-1","response":{"behavior":"deny","message":"Keep this feedback."}}}`), "claim-1")

		require.NoError(t, responseErr)
		require.True(t, forward, "the provider's decline still reaches the agent")
		answer, err := svc.Queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "request-1", ClaimToken: "claim-1"})
		require.NoError(t, err)
		assert.Equal(t, "Keep this feedback.", answer.FollowUp)
		assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK, answer.FollowUpKind)
		assert.EqualValues(t, 6, answer.FollowUpKind, "the row stores the AgentInputKind ordinal")
		assert.False(t, answer.NonBlocking, "the request was blocking")
	})
}

func TestResumeControlResponseFinalizationQueuesTheQuestionAnswerOnce(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	createClaimTestAgent(t, svc, "agent-1")
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	require.NoError(t, dbtest.StoreControlResponse(ctx, svc.DB, db.ControlResponseAnswer{
		AgentID: "agent-1", RequestID: "question-1", ClaimToken: "claim-1", State: storedStateDelivered,
		RequestPayload: asyncQuestionPayload("question-1"), ResponseContent: questionAnswerResponse("question-1", "Red"),
		FollowUp: "Red", FollowUpKind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER,
		InputID: "control-recovery", AgentSessionID: "session-1",
		NonBlocking: true,
	}))
	answer, err := svc.Queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "question-1", ClaimToken: "claim-1"})
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER, answer.FollowUpKind)

	require.NoError(t, svc.resumeControlResponseFinalization(t.Context(), answer))
	queue, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, queue.Items, 1)
	assert.Equal(t, "control-recovery", queue.Items[0].ID)
	assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER, queue.Items[0].Kind)
	assert.Equal(t, "Red", queue.Items[0].TextPreview)

	require.NoError(t, svc.resumeControlResponseFinalization(t.Context(), answer))
	again, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, queue.Items, again.Items, "the resumed finalization queues its input exactly once")
}

// recordingQuestionAgent records the two provider deliveries of an answer: the
// steer into the running turn, and the ordinary session input of a new turn.
type recordingQuestionAgent struct {
	agenttest.IdleAgent
	mu      sync.Mutex
	steered []string
	sent    []string
}

func (a *recordingQuestionAgent) SendInputForSession(_ string, content string, _ []*leapmuxv1.Attachment) (agent.NativeInputReceipt, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sent = append(a.sent, content)
	return agent.NativeInputReceipt{}, nil
}

func (a *recordingQuestionAgent) SteerInput(request agent.SteerRequest) (agent.NativeInputReceipt, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.steered = append(a.steered, request.Content)
	return agent.NativeInputReceipt{}, nil
}

func (a *recordingQuestionAgent) SupportsSteering() bool { return true }

func (a *recordingQuestionAgent) deliveries() (steered, sent []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.steered...), append([]string(nil), a.sent...)
}

// setupQuestionDeliveryTest creates an unpaused queue and a recording provider.
func setupQuestionDeliveryTest(t *testing.T) (*Service, db.Agent, *recordingQuestionAgent) {
	t.Helper()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	plugin := &questionReplyTestPlugin{Provider: testRegistry.Plugin(provider)}
	svc, _, _ := setupTestService(t, withRegistry(registryWithPlugin(t, provider, plugin)))
	ctx := t.Context()
	createClaimTestAgent(t, svc, "agent-1")
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
	stub := &recordingQuestionAgent{}
	svc.Agents.PutAgentForTest("agent-1", stub)
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "question-1", ClaimToken: "claim-1",
		Payload: asyncQuestionPayload("question-1"), NonBlocking: true,
	})
	row, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	return svc, row, stub
}

func TestQuestionAnswerSteersIntoTheActiveTurn(t *testing.T) {
	t.Parallel()
	svc, row, stub := setupQuestionDeliveryTest(t)
	ctx := t.Context()
	liveMessages := make(chan *leapmuxv1.AgentChatMessage, 1)
	writer := &turnAdmissionWatchingWriter{testResponseWriter: &testResponseWriter{channelID: "question-answer-source"}}
	writer.onEvent = func(event *leapmuxv1.AgentEvent) {
		if message := event.GetAgentMessage(); message != nil && message.Source == leapmuxv1.MessageSource_MESSAGE_SOURCE_USER {
			liveMessages <- message
		}
	}
	registerAgentWatch(svc, writer.channelID, row.ID, leapmuxv1.WatchMode_WATCH_MODE_FULL, writer)
	_, err := svc.InputQueue.TurnStarted(ctx, "agent-1", true)
	require.NoError(t, err)

	_, forward, responseErr := processControlAnswerForTest(svc, row, questionAnswerResponse("question-1", "Red"), "claim-1")

	require.NoError(t, responseErr)
	assert.False(t, forward)
	messages := waitForMessageCount(t, svc, "agent-1", 1)
	steered, sent := stub.deliveries()
	assert.Equal(t, []string{questionReplyTestInput}, steered, "the steer carries the provider-built reply")
	assert.Empty(t, sent)
	queue, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Empty(t, queue.Items, "the item leaves the queue as a steered input")
	answer, err := svc.Queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "question-1", ClaimToken: "claim-1"})
	require.NoError(t, err)
	assert.Equal(t, answer.InputID, messages[0].ID, "the steered input records the answer's row")
	raw := decodeMessageContent(t, messages[0].Content, messages[0].ContentCompression)
	assert.Equal(t, "Red", raw)
	supplement, err := msgcodec.Decompress(messages[0].SupplementalContent, messages[0].SupplementalContentCompression)
	require.NoError(t, err)
	source, err := agent.DecodeMessageSupplement(nil, supplement)
	require.NoError(t, err)
	assert.JSONEq(t, string(asyncQuestionPayload("question-1")), string(source.Supplemental))
	select {
	case live := <-liveMessages:
		assert.Equal(t, messages[0].Content, live.Content)
		assert.Equal(t, messages[0].ContentCompression, live.ContentCompression)
		assert.Equal(t, messages[0].SupplementalContent, live.SupplementalContent)
		assert.Equal(t, messages[0].SupplementalContentCompression, live.SupplementalContentCompression)
	case <-time.After(inputQueueWait):
		t.Fatal("the accepted answer did not reach the watcher")
	}
}

func TestQuestionAnswerDispatchesWhenNoTurnIsActive(t *testing.T) {
	t.Parallel()
	svc, row, stub := setupQuestionDeliveryTest(t)
	ctx := t.Context()

	_, forward, responseErr := processControlAnswerForTest(svc, row, questionAnswerResponse("question-1", "Red"), "claim-1")

	require.NoError(t, responseErr)
	assert.False(t, forward)
	require.Eventually(t, func() bool {
		_, sent := stub.deliveries()
		if len(sent) != 1 {
			return false
		}
		queue, err := svc.InputQueue.Snapshot(ctx, "agent-1")
		return err == nil && len(queue.Items) == 0
	}, inputQueueWait, 10*time.Millisecond, "the queued answer starts the next turn")
	steered, sent := stub.deliveries()
	assert.Equal(t, []string{questionReplyTestInput}, sent, "the provider receives its own reply")
	assert.Empty(t, steered, "no turn runs, so there is nothing to steer into")
}

func (a *recordingQuestionAgent) SteerInputForSession(_ string, request agent.SteerRequest) (agent.NativeInputReceipt, error) {
	return a.SteerInput(request)
}

func TestProcessControlAnswerRejectsInvalidQueuedAnswerBeforeClaim(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		answer string
		want   error
	}{
		{name: "null character", answer: "red\x00blue", want: inputqueue.ErrInvalidInput},
		{name: "oversized answer", answer: strings.Repeat("x", inputqueue.MaxItemBytes+1), want: inputqueue.ErrItemTooLarge},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			row := createAsyncQuestionTestAgent(t, svc)
			_, forwarded, err := processControlAnswerForTest(svc, row, questionAnswerResponse("question-1", test.answer), "claim-1")
			require.ErrorIs(t, err, test.want)
			assert.False(t, forwarded)
			_, err = svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{AgentID: row.ID, RequestID: "question-1", ClaimToken: "claim-1"})
			assert.ErrorIs(t, err, sql.ErrNoRows, "an invalid answer must not reserve the request")
			_, _, err = processControlAnswerForTest(svc, row, questionAnswerResponse("question-1", "Red"), "claim-1")
			require.NoError(t, err, "the user can correct the answer")
			snapshot, err := svc.InputQueue.Snapshot(t.Context(), row.ID)
			require.NoError(t, err)
			require.Len(t, snapshot.Items, 1)
			assert.Equal(t, "Red", snapshot.Items[0].TextPreview)
		})
	}
}

func TestProcessControlAnswerAcceptsTheMaximumQueuedAnswer(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := createAsyncQuestionTestAgent(t, svc)
	answer := strings.Repeat("x", inputqueue.MaxItemBytes)
	_, _, err := processControlAnswerForTest(svc, row, questionAnswerResponse("question-1", answer), "claim-1")
	require.NoError(t, err)
	stored, err := svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{AgentID: row.ID, RequestID: "question-1", ClaimToken: "claim-1"})
	require.NoError(t, err)
	assert.Equal(t, storedStateCompleted, stored.State)
	assert.Equal(t, answer, stored.FollowUp)
}

func TestQuestionAnswerRespectsAPausedActiveQueue(t *testing.T) {
	t.Parallel()
	for _, explicitSteer := range []bool{false, true} {
		t.Run(fmt.Sprint(explicitSteer), func(t *testing.T) {
			t.Parallel()
			svc, row, stub := setupQuestionDeliveryTest(t)
			_, err := svc.InputQueue.TurnStarted(t.Context(), row.ID, true)
			require.NoError(t, err)
			_, err = svc.InputQueue.SetPaused(t.Context(), row.ID, true)
			require.NoError(t, err)

			require.NoError(t, svc.processControlAnswer(row, workerAnswer{
				content: questionAnswerResponse("question-1", "Red"), claimToken: "claim-1",
			}))

			snapshot, err := svc.InputQueue.Snapshot(t.Context(), row.ID)
			require.NoError(t, err)
			require.True(t, snapshot.Paused)
			require.Len(t, snapshot.Items, 1, "automatic delivery must respect the pause")
			steered, sent := stub.deliveries()
			assert.Empty(t, steered)
			assert.Empty(t, sent)
			if explicitSteer {
				_, err = svc.InputQueue.Steer(t.Context(), row.ID, snapshot.Items[0].ID)
			} else {
				_, err = svc.InputQueue.SetPaused(t.Context(), row.ID, false)
			}
			require.NoError(t, err)
			waitForMessageCount(t, svc, row.ID, 1)
			steered, sent = stub.deliveries()
			assert.Len(t, steered, 1)
			assert.Empty(t, sent)
		})
	}
}

type heldQuestionSteerer struct {
	recordingQuestionAgent
	first   sync.Once
	entered chan struct{}
	release chan struct{}
}

func (a *heldQuestionSteerer) SteerInput(request agent.SteerRequest) (agent.NativeInputReceipt, error) {
	a.first.Do(func() { close(a.entered); <-a.release })
	return a.recordingQuestionAgent.SteerInput(request)
}

func (a *heldQuestionSteerer) SteerInputForSession(_ string, request agent.SteerRequest) (agent.NativeInputReceipt, error) {
	return a.SteerInput(request)
}

func TestConcurrentQuestionAnswersReachTheActiveTurnInOrder(t *testing.T) {
	t.Parallel()
	svc, row, _ := setupQuestionDeliveryTest(t)
	stub := &heldQuestionSteerer{entered: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(stub.release) }) }
	defer release()
	svc.Agents.PutAgentForTest(row.ID, stub)
	_, err := svc.InputQueue.TurnStarted(t.Context(), row.ID, true)
	require.NoError(t, err)
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: row.ID, AgentSessionID: row.AgentSessionID, RequestID: "question-2", ClaimToken: "claim-2",
		Payload: asyncQuestionPayload("question-2"), NonBlocking: true,
	})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- svc.processControlAnswer(row, workerAnswer{
			content: questionAnswerResponse("question-1", "Red"), claimToken: "claim-1",
		})
	}()
	select {
	case <-stub.entered:
	case <-time.After(inputQueueWait):
		t.Fatal("the first answer did not reach steering")
	}
	require.NoError(t, svc.processControlAnswer(row, workerAnswer{
		content: questionAnswerResponse("question-2", "Blue"), claimToken: "claim-2",
	}))
	release()
	require.NoError(t, <-firstDone)
	messages := waitForMessageCount(t, svc, row.ID, 2)
	steered, sent := stub.deliveries()
	assert.Len(t, steered, 2, "both answers must reach the same active turn")
	assert.Empty(t, sent)
	for index, identity := range []struct{ request, claim string }{{"question-1", "claim-1"}, {"question-2", "claim-2"}} {
		answer, err := svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{
			AgentID: row.ID, RequestID: identity.request, ClaimToken: identity.claim,
		})
		require.NoError(t, err)
		assert.Equal(t, answer.InputID, messages[index].ID, "the transcript must preserve answer order")
	}
}

func TestQueuedQuestionAnswersContinueAfterTheFirstStartsATurn(t *testing.T) {
	t.Parallel()
	svc, row, stub := setupQuestionDeliveryTest(t)
	_, err := svc.InputQueue.SetPaused(t.Context(), row.ID, true)
	require.NoError(t, err)
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: row.ID, AgentSessionID: row.AgentSessionID, RequestID: "question-2", ClaimToken: "claim-2",
		Payload: asyncQuestionPayload("question-2"), NonBlocking: true,
	})
	for _, reply := range []struct{ request, claim, text string }{{"question-1", "claim-1", "Red"}, {"question-2", "claim-2", "Blue"}} {
		require.NoError(t, svc.processControlAnswer(row, workerAnswer{
			content: questionAnswerResponse(reply.request, reply.text), claimToken: reply.claim,
		}))
	}
	_, err = svc.InputQueue.SetPaused(t.Context(), row.ID, false)
	require.NoError(t, err)
	messages := waitForMessageCount(t, svc, row.ID, 2)
	steered, sent := stub.deliveries()
	assert.Len(t, sent, 1, "the first answer starts the turn")
	assert.Len(t, steered, 1, "the second answer enters that turn without a later event")
	first, err := svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{
		AgentID: row.ID, RequestID: "question-1", ClaimToken: "claim-1",
	})
	require.NoError(t, err)
	assert.Equal(t, first.InputID, messages[0].ID)
}

func TestFinalizeControlResponseSetsSpanTypeForSelfDisplayedBlockingTool(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink.ResetSpans()
	payload := []byte(`{"type":"control_request","request_id":"req-self-display","request":{"tool_name":"AskUserQuestion","tool_use_id":"toolu-self-display"}}`)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-self-display", Payload: payload}))
	stored := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "req-self-display")
	response := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-self-display","response":{"behavior":"allow","message":"Yes"}}}`)
	deliveryID, err := svc.Output.claimControlResponseAnswer(db.StoreControlResponseAnswerParams{
		AgentID:         "agent-1",
		RequestID:       "req-self-display",
		ClaimToken:      stored.ClaimToken,
		RequestPayload:  stored.Payload,
		ResponseContent: response,
		ResolvedContent: response,
	}, false, "")
	require.NoError(t, err)
	require.NotEmpty(t, deliveryID)
	_, err = svc.Queries.SetControlDeliveryState(ctx, db.SetControlDeliveryStateParams{
		ID:            deliveryID,
		State:         storedStateDelivered,
		RequiredState: storedStatePending,
	})
	require.NoError(t, err)
	answer, err := svc.Queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{
		AgentID: "agent-1", RequestID: "req-self-display", ClaimToken: stored.ClaimToken,
	})
	require.NoError(t, err)

	require.NoError(t, svc.finalizeControlResponse(ctx, answer))
	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "req-self-display")
	assert.Equal(t, claude.ToolNameAskUserQuestion, sink.GetSpanType("toolu-self-display"))
}

func TestControlResponseOrderBeforeFastToolResult(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink := agent.NewModelProgressResetSink(rawSink)

	color := sink.ReserveSpanColor("s0", "")
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"s0","name":"Bash"}]}}`)},
		agent.SpanInfo{SpanID: "s0", SpanType: "Bash", SpanColor: color},
	))
	sink.OpenSpan("s0", "")

	payload := []byte(`{"type":"control_request","request_id":"req-fast","request":{"tool_name":"Bash","tool_use_id":"s0"}}`)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-fast",
		Payload:   payload,
	}))
	stored := requireLookupControlRequest(t, ctx, svc.Output, "agent-1", "req-fast")

	// Simulate a fast tool result that completes and closes s0 synchronously as soon as approval is delivered.
	svc.sendControlResponseFn = func(_ string, _ agent.RawInput) error {
		if err := sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"s0","content":"ok"}]}}`)},
			agent.SpanInfo{SpanID: "s0", SpanType: "Bash", Closing: true},
		); err != nil {
			return err
		}
		sink.CloseSpan("s0")
		return nil
	}

	response := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-fast","response":{"behavior":"allow"}}}`)
	state, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-fast", workerAnswer{content: response, claimToken: stored.ClaimToken})
	require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, state)
	require.Empty(t, errText)

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)
	var answerRow, closeRow *db.Message
	for i := range rows {
		row := &rows[i]
		if workerdb.StorageEnumValue(row.LandmarkKind) == leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE {
			answerRow = row
		} else if row.SpanID == "s0" && strings.Contains(row.SpanLines, string(SpanLineConnectorEnd)) {
			closeRow = row
		}
	}
	require.NotNil(t, answerRow, "expected a persisted control_response row")
	require.NotNil(t, closeRow, "expected a closing tool_result row for s0")
	assert.Less(t, answerRow.Seq, closeRow.Seq, "control_response must land at a strictly lower seq than s0's closing tool_result")

	parsed := parseSpanLinesJSON(t, answerRow.SpanLines)
	require.Len(t, parsed, 1, "control_response must retain s0 in SpanLines")
	require.NotNil(t, parsed[0])
	assert.Equal(t, "s0", parsed[0].SpanID)
}

func TestControlResponseRecoveryPreservesPreDeliveryOrder(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink := agent.NewModelProgressResetSink(rawSink)

	color := sink.ReserveSpanColor("s0", "")
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"s0","name":"Bash"}]}}`)},
		agent.SpanInfo{SpanID: "s0", SpanType: "Bash", SpanColor: color},
	))
	sink.OpenSpan("s0", "")

	payload := []byte(`{"type":"control_request","request_id":"req-recover","request":{"tool_name":"Bash","tool_use_id":"s0"}}`)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-recover",
		Payload:   payload,
	}))
	stored := requireLookupControlRequest(t, ctx, svc.Output, "agent-1", "req-recover")

	svc.sendControlResponseFn = func(_ string, _ agent.RawInput) error { return nil }
	// Fail the COMPLETED state transition so delivery reaches DELIVERED and stops before finalization, simulating a crash.
	_, err := svc.DB.ExecContext(ctx, fmt.Sprintf(
		"CREATE TRIGGER block_control_complete BEFORE UPDATE ON control_deliveries WHEN NEW.state = %d BEGIN SELECT RAISE(ABORT, 'simulated crash before finalize'); END",
		storedStateCompleted,
	))
	require.NoError(t, err)

	agentRow, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	response := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-recover","response":{"behavior":"allow"}}}`)
	err = svc.processControlAnswer(agentRow, workerAnswer{content: response, claimToken: stored.ClaimToken})
	require.ErrorContains(t, err, "simulated crash before finalize")

	_, err = svc.DB.ExecContext(ctx, "DROP TRIGGER block_control_complete")
	require.NoError(t, err)

	// Persist a later message after delivery, then clear the tracker as if the Worker restarted.
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"later"}]}}`)},
		agent.SpanInfo{},
	))
	sink.ResetSpans()

	require.True(t, svc.recordRetiredAgentResponses(ctx, "agent-1"))

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)
	var answerRow, laterRow *db.Message
	for i := range rows {
		row := &rows[i]
		if workerdb.StorageEnumValue(row.LandmarkKind) == leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE {
			answerRow = row
		} else if row.SpanID == "" {
			laterRow = row
		}
	}
	require.NotNil(t, answerRow, "expected recovered control_response row")
	require.NotNil(t, laterRow, "expected later message row")
	assert.Less(t, answerRow.Seq, laterRow.Seq, "recovered control_response must land before the later message")

	parsed := parseSpanLinesJSON(t, answerRow.SpanLines)
	require.Len(t, parsed, 1, "recovered control_response must retain s0 in SpanLines")
	require.NotNil(t, parsed[0])
	assert.Equal(t, "s0", parsed[0].SpanID)
}

func TestControlResponseConnectsToOpenToolSpanBeforeFastToolResultClosesIt(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, _, w := setupTestService(t)
	rawSink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink := agent.NewModelProgressResetSink(rawSink)

	spanIDs := []string{"s0", "s1", "s2", "s3", "s4", "s5"}
	for _, id := range spanIDs {
		color := sink.ReserveSpanColor(id, "")
		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":%q,"name":"Read"}]}}`, id))},
			agent.SpanInfo{SpanID: id, SpanType: "Read", Opening: true, SpanColor: color},
		))
		sink.OpenSpan(id, "")
	}

	payload := []byte(`{"type":"control_request","request_id":"req-6col","request":{"tool_name":"Read","tool_use_id":"s0"}}`)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-6col",
		SpanID:    "s0",
		Payload:   payload,
	}))
	stored := requireLookupControlRequest(t, ctx, svc.Output, "agent-1", "req-6col")

	svc.sendControlResponseFn = func(_ string, _ agent.RawInput) error {
		if err := sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"s0","content":"done"}]}}`)},
			agent.SpanInfo{SpanID: "s0", SpanType: "Read", Closing: true},
		); err != nil {
			return err
		}
		sink.CloseSpan("s0")
		return nil
	}

	response := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-6col","response":{"behavior":"allow"}}}`)
	state, errText := deliverControlAnswerForTest(t, svc, "agent-1", "req-6col", workerAnswer{content: response, claimToken: stored.ClaimToken})
	require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, state)
	require.Empty(t, errText)

	// Persist an unrelated message and s1's closing tool_result after s0 closes.
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"after s0"}]}}`)},
		agent.SpanInfo{},
	))
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"s1","content":"done s1"}]}}`)},
		agent.SpanInfo{SpanID: "s1", SpanType: "Read", Closing: true},
	))
	sink.CloseSpan("s1")

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)
	var answerRow, closeS0Row, unrelatedRow, closeS1Row *db.Message
	for i := range rows {
		row := &rows[i]
		switch {
		case workerdb.StorageEnumValue(row.LandmarkKind) == leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE:
			answerRow = row
		case row.SpanID == "s0" && strings.Contains(row.SpanLines, string(SpanLineConnectorEnd)):
			closeS0Row = row
		case row.SpanID == "s1" && strings.Contains(row.SpanLines, string(SpanLineConnectorEnd)):
			closeS1Row = row
		case row.SpanID == "" && workerdb.StorageEnumValue(row.LandmarkKind) == leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED:
			unrelatedRow = row
		}
	}
	require.NotNil(t, answerRow)
	require.NotNil(t, closeS0Row)
	require.NotNil(t, unrelatedRow)
	require.NotNil(t, closeS1Row)

	// 1. Allow once lands strictly before s0's closing tool_result.
	assert.Less(t, answerRow.Seq, closeS0Row.Seq)

	// 2. Allow once keeps root-session fields and connects to col 0 (s0) with passthroughs on cols 1..5.
	assert.Empty(t, answerRow.SpanID)
	assert.Empty(t, answerRow.ParentSpanID)
	assert.Zero(t, answerRow.Depth)
	assert.Zero(t, answerRow.SpanColor)
	answerLines := parseSpanLinesJSON(t, answerRow.SpanLines)
	require.Len(t, answerLines, 6)
	require.NotNil(t, answerLines[0])
	assert.Equal(t, "s0", answerLines[0].SpanID)
	assert.Equal(t, SpanLineConnector, answerLines[0].Type)
	col0Color := answerLines[0].Color
	assert.Positive(t, col0Color)
	for col := 1; col < 6; col++ {
		require.NotNil(t, answerLines[col])
		assert.Equal(t, spanIDs[col], answerLines[col].SpanID)
		assert.Equal(t, spantrack.SpanLineActivePassthrough, answerLines[col].Type)
		assert.Equal(t, col0Color, answerLines[col].PassthroughColor)
	}

	// 3. s0's tool_result closes col 0 with connector_end and active_passthrough on cols 1..5.
	closeS0Lines := parseSpanLinesJSON(t, closeS0Row.SpanLines)
	require.Len(t, closeS0Lines, 6)
	require.NotNil(t, closeS0Lines[0])
	assert.Equal(t, "s0", closeS0Lines[0].SpanID)
	assert.Equal(t, SpanLineConnectorEnd, closeS0Lines[0].Type)
	for col := 1; col < 6; col++ {
		require.NotNil(t, closeS0Lines[col])
		assert.Equal(t, spanIDs[col], closeS0Lines[col].SpanID)
		assert.Equal(t, spantrack.SpanLineActivePassthrough, closeS0Lines[col].Type)
	}

	// 4. Unrelated message after s0 closes has nil at col 0 and active on cols 1..5.
	unrelatedLines := parseSpanLinesJSON(t, unrelatedRow.SpanLines)
	require.Len(t, unrelatedLines, 6)
	assert.Nil(t, unrelatedLines[0])
	for col := 1; col < 6; col++ {
		require.NotNil(t, unrelatedLines[col])
		assert.Equal(t, spanIDs[col], unrelatedLines[col].SpanID)
		assert.Equal(t, SpanLineActive, unrelatedLines[col].Type)
	}

	// 5. s1's closing tool_result has nil at col 0, connector_end at col 1, active_passthrough on cols 2..5.
	closeS1Lines := parseSpanLinesJSON(t, closeS1Row.SpanLines)
	require.Len(t, closeS1Lines, 6)
	assert.Nil(t, closeS1Lines[0])
	require.NotNil(t, closeS1Lines[1])
	assert.Equal(t, "s1", closeS1Lines[1].SpanID)
	assert.Equal(t, SpanLineConnectorEnd, closeS1Lines[1].Type)
	for col := 2; col < 6; col++ {
		require.NotNil(t, closeS1Lines[col])
		assert.Equal(t, spanIDs[col], closeS1Lines[col].SpanID)
		assert.Equal(t, spantrack.SpanLineActivePassthrough, closeS1Lines[col].Type)
	}

	// 6. Live watcher broadcast for Allow once matches stored Seq and SpanLines.
	var broadcastMsg *leapmuxv1.AgentChatMessage
	for _, stream := range w.streamsSnapshot() {
		if msg := decodeWatchAgentEvent(t, stream).GetAgentMessage(); msg != nil && msg.GetId() == answerRow.ID {
			broadcastMsg = msg
		}
	}
	require.NotNil(t, broadcastMsg, "expected live watcher broadcast for Allow once")
	assert.Equal(t, answerRow.Seq, broadcastMsg.GetSeq())
	assert.Equal(t, answerRow.SpanLines, broadcastMsg.GetSpanLines())
}

func TestControlResponseRecoveryPreservesReservedSeqAndSpanLines(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink := agent.NewModelProgressResetSink(rawSink)

	color := sink.ReserveSpanColor("s0", "")
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"s0","name":"Bash"}]}}`)},
		agent.SpanInfo{SpanID: "s0", SpanType: "Bash", Opening: true, SpanColor: color},
	))
	sink.OpenSpan("s0", "")

	payload := []byte(`{"type":"control_request","request_id":"req-recover-conn","request":{"tool_name":"Bash","tool_use_id":"s0"}}`)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
		RequestID: "req-recover-conn",
		SpanID:    "s0",
		Payload:   payload,
	}))
	stored := requireLookupControlRequest(t, ctx, svc.Output, "agent-1", "req-recover-conn")

	svc.sendControlResponseFn = func(_ string, _ agent.RawInput) error { return nil }
	_, err := svc.DB.ExecContext(ctx, fmt.Sprintf(
		"CREATE TRIGGER block_control_complete_conn BEFORE UPDATE ON control_deliveries WHEN NEW.state = %d BEGIN SELECT RAISE(ABORT, 'simulated crash before finalize'); END",
		storedStateCompleted,
	))
	require.NoError(t, err)

	agentRow, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	response := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-recover-conn","response":{"behavior":"allow"}}}`)
	err = svc.processControlAnswer(agentRow, workerAnswer{content: response, claimToken: stored.ClaimToken})
	require.ErrorContains(t, err, "simulated crash before finalize")

	_, err = svc.DB.ExecContext(ctx, "DROP TRIGGER block_control_complete_conn")
	require.NoError(t, err)

	// Insert a later message after delivery, then drop the agent's SpanTracker to simulate a cold Worker restart.
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"after delivery"}]}}`)},
		agent.SpanInfo{},
	))
	svc.Output.trackers.delete("agent-1")

	require.True(t, svc.recordRetiredAgentResponses(ctx, "agent-1"))

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)
	var answerRow, laterRow *db.Message
	for i := range rows {
		row := &rows[i]
		if workerdb.StorageEnumValue(row.LandmarkKind) == leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE {
			answerRow = row
		} else if row.SpanID == "" {
			laterRow = row
		}
	}
	require.NotNil(t, answerRow)
	require.NotNil(t, laterRow)
	assert.Less(t, answerRow.Seq, laterRow.Seq, "recovered control_response must land at reserved_seq before the later message")
	assert.Empty(t, answerRow.SpanID)
	assert.Zero(t, answerRow.Depth)

	parsed := parseSpanLinesJSON(t, answerRow.SpanLines)
	require.Len(t, parsed, 1)
	require.NotNil(t, parsed[0])
	assert.Equal(t, "s0", parsed[0].SpanID)
	assert.Equal(t, SpanLineConnector, parsed[0].Type)
}

type firstLiveThenRealDBTX struct {
	db.DBTX
	canWatchCalls atomic.Int32
}

func (w *firstLiveThenRealDBTX) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "-- name: CanWatchAgentHistory :one") && w.canWatchCalls.Add(1) == 1 {
		return w.DBTX.QueryRowContext(ctx, "SELECT 1")
	}
	return w.DBTX.QueryRowContext(ctx, query, args...)
}

func TestControlResponseEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("empty and unknown SpanID render active without connector", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		sink := agent.NewModelProgressResetSink(rawSink)

		c1 := sink.ReserveSpanColor("s1", "")
		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"s1","name":"Bash"}]}}`)},
			agent.SpanInfo{SpanID: "s1", SpanType: "Bash", Opening: true, SpanColor: c1},
		))
		sink.OpenSpan("s1", "")
		svc.sendControlResponseFn = func(string, agent.RawInput) error { return nil }

		agentRow, err := svc.Queries.GetAgentByID(ctx, "agent-1")
		require.NoError(t, err)
		for _, tc := range []struct {
			reqID  string
			spanID string
		}{
			{reqID: "req-empty-span", spanID: ""},
			{reqID: "req-unknown-span", spanID: "unknown"},
		} {
			payload := []byte(fmt.Sprintf(`{"type":"control_request","request_id":%q,"request":{"tool_name":"Bash"}}`, tc.reqID))
			require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: tc.reqID, SpanID: tc.spanID, Payload: payload}))
			stored := requireLookupControlRequest(t, ctx, svc.Output, "agent-1", tc.reqID)
			resp := []byte(fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"behavior":"allow"}}}`, tc.reqID))
			require.NoError(t, svc.processControlAnswer(agentRow, workerAnswer{content: resp, claimToken: stored.ClaimToken}))
		}

		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
		require.NoError(t, err)
		var answers []db.Message
		for _, row := range rows {
			if workerdb.StorageEnumValue(row.LandmarkKind) == leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE {
				answers = append(answers, row)
			}
		}
		require.Len(t, answers, 2)
		for _, answer := range answers {
			assert.Empty(t, answer.SpanID)
			assert.Empty(t, answer.ParentSpanID)
			assert.Zero(t, answer.Depth)
			assert.Zero(t, answer.SpanColor)
			parsed := parseSpanLinesJSON(t, answer.SpanLines)
			require.Len(t, parsed, 1)
			require.NotNil(t, parsed[0])
			assert.Equal(t, "s1", parsed[0].SpanID)
			assert.Equal(t, SpanLineActive, parsed[0].Type)
		}
	})

	t.Run("non-delivery error releases claim and retry reserves fresh seq and spans", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		sink := agent.NewModelProgressResetSink(rawSink)

		for _, id := range []string{"s0", "s1"} {
			c := sink.ReserveSpanColor(id, "")
			require.NoError(t, sink.PersistMessage(
				leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
				agent.MessageContent{Original: []byte(fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":%q,"name":"Bash"}]}}`, id))},
				agent.SpanInfo{SpanID: id, SpanType: "Bash", Opening: true, SpanColor: c},
			))
			sink.OpenSpan(id, "")
		}

		payload := []byte(`{"type":"control_request","request_id":"req-retry-span","request":{"tool_name":"Bash","tool_use_id":"s0"}}`)
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-retry-span", SpanID: "s0", Payload: payload}))
		stored := requireLookupControlRequest(t, ctx, svc.Output, "agent-1", "req-retry-span")
		agentRow, err := svc.Queries.GetAgentByID(ctx, "agent-1")
		require.NoError(t, err)
		resp := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-retry-span","response":{"behavior":"allow"}}}`)

		// First delivery fails with a certain non-delivery error, releasing the claim.
		svc.sendControlResponseFn = func(string, agent.RawInput) error { return errors.New("stdin closed before write") }
		err = svc.processControlAnswer(agentRow, workerAnswer{content: resp, claimToken: stored.ClaimToken})
		require.ErrorContains(t, err, "stdin closed before write")

		// Close s0 while s1 remains open, then retry the answer.
		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
			agent.MessageContent{Original: []byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"s0","content":"done"}]}}`)},
			agent.SpanInfo{SpanID: "s0", SpanType: "Bash", Closing: true},
		))
		sink.CloseSpan("s0")

		svc.sendControlResponseFn = func(string, agent.RawInput) error { return nil }
		require.NoError(t, svc.processControlAnswer(agentRow, workerAnswer{content: resp, claimToken: stored.ClaimToken}))

		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
		require.NoError(t, err)
		var closeRow, answerRow *db.Message
		for i := range rows {
			row := &rows[i]
			if workerdb.StorageEnumValue(row.LandmarkKind) == leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE {
				answerRow = row
			} else if row.SpanID == "s0" && strings.Contains(row.SpanLines, string(SpanLineConnectorEnd)) {
				closeRow = row
			}
		}
		require.NotNil(t, closeRow)
		require.NotNil(t, answerRow)
		assert.Greater(t, answerRow.Seq, closeRow.Seq, "retry must reserve a fresh seq after s0 closed")
		parsed := parseSpanLinesJSON(t, answerRow.SpanLines)
		require.Len(t, parsed, 2)
		assert.Nil(t, parsed[0], "closed s0 column must be nil on retry")
		require.NotNil(t, parsed[1])
		assert.Equal(t, "s1", parsed[1].SpanID)
		assert.Equal(t, SpanLineActive, parsed[1].Type)
	})

	t.Run("self-displayed control request does not reserve seq or advance hwm", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		sink := agent.NewModelProgressResetSink(rawSink)
		c0 := sink.ReserveSpanColor("s0", "")
		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"s0","name":"AskUserQuestion"}]}}`)},
			agent.SpanInfo{SpanID: "s0", SpanType: "AskUserQuestion", Opening: true, SpanColor: c0},
		))
		sink.OpenSpan("s0", "")

		var beforeHWM int64
		require.NoError(t, svc.DB.QueryRowContext(ctx, `SELECT message_seq_hwm FROM agents WHERE id = ?`, "agent-1").Scan(&beforeHWM))

		payload := []byte(`{"type":"control_request","request_id":"req-self","request":{"tool_name":"AskUserQuestion","tool_use_id":"s0"}}`)
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-self", SpanID: "s0", Payload: payload}))
		stored := requireLookupControlRequest(t, ctx, svc.Output, "agent-1", "req-self")
		agentRow, err := svc.Queries.GetAgentByID(ctx, "agent-1")
		require.NoError(t, err)
		svc.sendControlResponseFn = func(string, agent.RawInput) error { return nil }
		resp := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-self","response":{"behavior":"allow","message":"Yes"}}}`)
		require.NoError(t, svc.processControlAnswer(agentRow, workerAnswer{content: resp, claimToken: stored.ClaimToken}))

		answer, err := svc.Queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{
			AgentID: "agent-1", RequestID: "req-self", ClaimToken: stored.ClaimToken,
		})
		require.NoError(t, err)
		assert.Zero(t, answer.ReservedSeq)
		assert.Equal(t, "[]", answer.SpanLines)

		var afterHWM int64
		require.NoError(t, svc.DB.QueryRowContext(ctx, `SELECT message_seq_hwm FROM agents WHERE id = ?`, "agent-1").Scan(&afterHWM))
		assert.Equal(t, beforeHWM, afterHWM)
	})

	t.Run("finalizeControlResponse falls back to live snapshot when ReservedSeq is 0", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
		sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
		sink.OpenSpan("s1", "")

		payload := []byte(`{"id":"req-fixture","method":"item/commandExecution/requestApproval","params":{"command":"pwd"}}`)
		resp := []byte(`{"id":"req-fixture","result":{"decision":"accept"}}`)
		require.NoError(t, dbtest.StoreControlResponse(ctx, svc.DB, db.ControlResponseAnswer{
			AgentID:         "agent-1",
			RequestID:       "req-fixture",
			ClaimToken:      "tok-fixture",
			State:           storedStateDelivered,
			RequestPayload:  payload,
			ResponseContent: resp,
			ResolvedContent: resp,
		}))
		answer, err := svc.Queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{
			AgentID: "agent-1", RequestID: "req-fixture", ClaimToken: "tok-fixture",
		})
		require.NoError(t, err)
		require.Zero(t, answer.ReservedSeq)

		require.NoError(t, svc.finalizeControlResponse(ctx, answer))

		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		parsed := parseSpanLinesJSON(t, rows[0].SpanLines)
		require.Len(t, parsed, 1)
		require.NotNil(t, parsed[0])
		assert.Equal(t, "s1", parsed[0].SpanID)
		assert.Equal(t, SpanLineActive, parsed[0].Type)
	})

	t.Run("finalizeControlResponse retries cleanly on closed-agent fallback", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		sink := agent.NewModelProgressResetSink(rawSink)
		c0 := sink.ReserveSpanColor("s0", "")
		require.NoError(t, sink.PersistMessage(
			leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"s0","name":"Bash"}]}}`)},
			agent.SpanInfo{SpanID: "s0", SpanType: "Bash", Opening: true, SpanColor: c0},
		))
		sink.OpenSpan("s0", "")

		payload := []byte(`{"type":"control_request","request_id":"req-close-race","request":{"tool_name":"Bash","tool_use_id":"s0"}}`)
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-close-race", SpanID: "s0", Payload: payload}))
		stored := requireLookupControlRequest(t, ctx, svc.Output, "agent-1", "req-close-race")
		resp := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-close-race","response":{"behavior":"deny","message":"stop"}}}`)
		deliveryID, err := svc.Output.claimControlResponseAnswer(db.StoreControlResponseAnswerParams{
			AgentID:         "agent-1",
			RequestID:       "req-close-race",
			ClaimToken:      stored.ClaimToken,
			AgentSessionID:  stored.AgentSessionID,
			RequestPayload:  stored.Payload,
			ResponseContent: resp,
			ResolvedContent: resp,
			FollowUp:        "please stop",
			FollowUpKind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK,
			InputID:         "in-close-race",
		}, true, "s0")
		require.NoError(t, err)
		require.NotEmpty(t, deliveryID)
		require.NoError(t, setControlDeliveryState(svc.Queries, deliveryID, storedStatePending, storedStateDelivered))
		answer, err := svc.Queries.GetControlResponseAnswer(ctx, db.GetControlResponseAnswerParams{
			AgentID: "agent-1", RequestID: "req-close-race", ClaimToken: stored.ClaimToken,
		})
		require.NoError(t, err)

		// Close the agent in DB while faking the first CanWatchAgentHistory check as live
		// so finalizeControlResponse enters EnqueueWithMutation, fails with !live, and falls back to record().
		_, err = svc.Queries.CloseAgent(ctx, "agent-1")
		require.NoError(t, err)
		origQueries := svc.Queries
		svc.Queries = db.New(&firstLiveThenRealDBTX{DBTX: svc.DB})
		defer func() { svc.Queries = origQueries }()

		require.NoError(t, svc.finalizeControlResponse(ctx, answer))

		rows, err := origQueries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
		require.NoError(t, err)
		var controlRows []db.Message
		for _, row := range rows {
			if workerdb.StorageEnumValue(row.LandmarkKind) == leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE {
				controlRows = append(controlRows, row)
			}
		}
		require.Len(t, controlRows, 1)
		assert.Equal(t, answer.ReservedSeq, controlRows[0].Seq)
		parsed := parseSpanLinesJSON(t, controlRows[0].SpanLines)
		require.Len(t, parsed, 1)
		require.NotNil(t, parsed[0])
		assert.Equal(t, "s0", parsed[0].SpanID)
		assert.Equal(t, SpanLineConnector, parsed[0].Type)
	})

	t.Run("UpdateSessionHandle keeps pending controls answerable while UpdateSessionID rejects them", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		rawSink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		sink := agent.NewModelProgressResetSink(rawSink)
		sink.UpdateSessionID("s1")

		// Publish EnterPlanMode control under session "s1", then relocate handle to "/moved/s1.jsonl".
		payload1 := []byte(`{"type":"control_request","request_id":"req-handle-ok","request":{"tool_name":"EnterPlanMode","tool_use_id":"toolu-enter"}}`)
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-handle-ok", Payload: payload1}))
		stored1 := requireLookupControlRequest(t, ctx, svc.Output, "agent-1", "req-handle-ok")
		sink.UpdateSessionHandle("/moved/s1.jsonl")

		agentRow, err := svc.Queries.GetAgentByID(ctx, "agent-1")
		require.NoError(t, err)
		assert.Equal(t, "/moved/s1.jsonl", agentRow.AgentSessionID)

		svc.sendControlResponseFn = func(string, agent.RawInput) error { return nil }
		resp1 := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-handle-ok","response":{"behavior":"allow"}}}`)
		require.NoError(t, svc.processControlAnswer(agentRow, workerAnswer{content: resp1, claimToken: stored1.ClaimToken}))

		// Verify recordControlResponsePlanMode matched the relocated handle and switched permission_mode to plan.
		afterPlan, err := svc.Queries.GetAgentByID(ctx, "agent-1")
		require.NoError(t, err)
		gotOpts := loadOptions(testRegistry, afterPlan.Options, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		assert.Equal(t, contracts.ClaudeModePlan, gotOpts[agent.OptionIDPermissionMode],
			"EnterPlanMode answer after UpdateSessionHandle must update permission_mode")

		// sendResolvedInput and steerResolvedInput must validate prior handle "s1" and forward live handle "/moved/s1.jsonl" to the provider.
		stub := &strictSessionInputAgent{liveHandle: "/moved/s1.jsonl"}
		svc.Agents.PutAgentForTest("agent-1", stub)
		ci := controlInput{text: "follow-up", source: &db.GetControlResponseSourcesForInputRow{AgentSessionID: "s1"}}
		require.NoError(t, ci.validateSession(svc.Output, agentRow))
		_, err = svc.sendResolvedInput("agent-1", ci, nil)
		require.NoError(t, err, "sendResolvedInput must forward the live relocated session handle to the provider")
		_, err = svc.steerResolvedInput("agent-1", ci, agent.SteerRequest{InputID: "in-steer-1", Content: "steer-follow-up"})
		require.NoError(t, err, "steerResolvedInput must forward the live relocated session handle to the provider")
		assert.Equal(t, []string{"/moved/s1.jsonl"}, stub.sentSessions)
		assert.Equal(t, []string{"/moved/s1.jsonl"}, stub.steeredSessions)

		// Real session replacement ("s2") rejects controls from the old session, skips plan-mode updates, and rejects follow-up inputs.
		payload2 := []byte(`{"type":"control_request","request_id":"req-session-replaced","request":{"tool_name":"ExitPlanMode","tool_use_id":"toolu-exit"}}`)
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-session-replaced", Payload: payload2}))
		stored2 := requireLookupControlRequest(t, ctx, svc.Output, "agent-1", "req-session-replaced")
		sink.UpdateSessionID("s2")

		agentRow2, err := svc.Queries.GetAgentByID(ctx, "agent-1")
		require.NoError(t, err)
		assert.Equal(t, "s2", agentRow2.AgentSessionID)
		resp2 := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"req-session-replaced","response":{"behavior":"allow"}}}`)
		err = svc.processControlAnswer(agentRow2, workerAnswer{content: resp2, claimToken: stored2.ClaimToken})
		require.ErrorContains(t, err, "different provider session")
		require.ErrorIs(t, ci.validateSession(svc.Output, agentRow2), agent.ErrInputSessionChanged)

		// Direct recordControlResponsePlanMode with stale session metadata must not alter permission_mode after real replacement.
		staleExitPlan := resolveControlResponsePlan(
			testRegistry.Plugin(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE),
			storedControlRequestMetadata(stored2),
			resp2,
			nil,
		)
		require.True(t, staleExitPlan.requestMeta.Loaded)
		require.True(t, staleExitPlan.hasDecision)
		require.Equal(t, agent.PlanModeControlExit, staleExitPlan.resolution.PlanModeControl)
		require.Equal(t, "/moved/s1.jsonl", staleExitPlan.requestMeta.AgentSessionID)
		require.NoError(t, svc.recordControlResponsePlanMode(ctx, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, staleExitPlan))
		afterReplaced, err := svc.Queries.GetAgentByID(ctx, "agent-1")
		require.NoError(t, err)
		gotOptsAfter := loadOptions(testRegistry, afterReplaced.Options, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		assert.Equal(t, contracts.ClaudeModePlan, gotOptsAfter[agent.OptionIDPermissionMode],
			"recordControlResponsePlanMode must not update permission_mode after UpdateSessionID replaces the session")
	})
}

type strictSessionInputAgent struct {
	recordingQuestionAgent
	liveHandle      string
	sentSessions    []string
	steeredSessions []string
}

func (a *strictSessionInputAgent) SendInputForSession(sessionID, content string, attachments []*leapmuxv1.Attachment) (agent.NativeInputReceipt, error) {
	if sessionID != a.liveHandle {
		return agent.NativeInputReceipt{}, agent.ErrInputSessionChanged
	}
	a.sentSessions = append(a.sentSessions, sessionID)
	return a.recordingQuestionAgent.SendInputForSession(sessionID, content, attachments)
}

func (a *strictSessionInputAgent) SteerInputForSession(sessionID string, request agent.SteerRequest) (agent.NativeInputReceipt, error) {
	if sessionID != a.liveHandle {
		return agent.NativeInputReceipt{}, agent.ErrInputSessionChanged
	}
	a.steeredSessions = append(a.steeredSessions, sessionID)
	return a.recordingQuestionAgent.SteerInputForSession(sessionID, request)
}
