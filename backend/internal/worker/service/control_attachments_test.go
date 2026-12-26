package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/uploads"
)

func claudeAskUserQuestionPayload(t *testing.T, requestID string, questions []map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"type":       "control_request",
		"request_id": requestID,
		"request": map[string]any{
			"subtype":   "can_use_tool",
			"tool_name": "AskUserQuestion",
			"input":     map[string]any{"questions": questions},
		},
	})
	require.NoError(t, err)
	return b
}

func claudeExitPlanModePayload(t *testing.T, requestID, planText string) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"type":       "control_request",
		"request_id": requestID,
		"request": map[string]any{
			"subtype":   "can_use_tool",
			"tool_name": "ExitPlanMode",
			"input":     map[string]any{"plan": planText},
		},
	})
	require.NoError(t, err)
	return b
}

func museUserInputPayload(t *testing.T, userInputID string, questions []map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"method": contracts.MuseMethodUserInputRequested,
		"params": map[string]any{
			"sessionId":   "session-1",
			"userInputId": userInputID,
			"questions":   questions,
		},
	})
	require.NoError(t, err)
	return b
}

func readUploadBatches(t *testing.T, workingDir string) []string {
	t.Helper()
	uploadsDir := filepath.Join(workingDir, ".leapmux", "uploads")
	entries, err := os.ReadDir(uploadsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, filepath.Join(uploadsDir, entry.Name()))
	}
	return names
}

func assertNoControlClaimRow(t *testing.T, svc *Service, agentID, requestID, claimToken string) {
	t.Helper()
	_, err := svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken,
	})
	assert.ErrorIs(t, err, sql.ErrNoRows, "rejected control answer must not create a claim row")
}

type customControlProvider struct {
	agent.ProviderDefaults
	prompt            *leapmuxv1.ControlPrompt
	dropFeedback      bool
	withhold          bool
	expandFollowUp    string
	expandPlanReject  string
	planPromptControl bool
}

func (p customControlProvider) ControlRequestKey(payload []byte, _ string) (string, bool) {
	var env struct {
		RequestID string `json:"request_id"`
	}
	if json.Unmarshal(payload, &env) != nil || env.RequestID == "" {
		return "", false
	}
	return env.RequestID, true
}

func (p customControlProvider) ControlResponseRequestID(content []byte) string {
	id, _, _, _ := agent.DecodeControlBehavior(content)
	return id
}

func (p customControlProvider) ReadControlRequest(agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	return proto.CloneOf(p.prompt)
}

func (p customControlProvider) AnswerControlRequest(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	switch input.Prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Permission:
		decision, option, err := agent.PermissionDecisionOf(input)
		if err != nil {
			return agent.ControlAnswer{}, err
		}
		if agent.IsAllowOption(option) {
			return agent.ControlAnswer{Content: agent.AllowResponse(input.RequestID, agent.ControlToolInput(input.Request.Payload))}, nil
		}
		if p.dropFeedback {
			return agent.ControlAnswer{Content: agent.DenyResponse(input.RequestID, "")}, nil
		}
		if p.expandFollowUp != "" && decision.GetFeedback() != "" {
			return agent.ControlAnswer{
				Content:  agent.DenyResponse(input.RequestID, ""),
				FollowUp: p.expandFollowUp,
			}, nil
		}
		return agent.ControlAnswer{Content: agent.DenyResponse(input.RequestID, decision.GetFeedback())}, nil
	case *leapmuxv1.ControlPrompt_Plan:
		decision, err := agent.PlanDecisionOf(input)
		if err != nil {
			return agent.ControlAnswer{}, err
		}
		if p.dropFeedback && !decision.GetApprove() {
			return agent.ControlAnswer{Content: agent.DenyResponse(input.RequestID, "")}, nil
		}
		if p.expandPlanReject != "" && !decision.GetApprove() && decision.GetFeedback() != "" {
			return agent.ControlAnswer{Content: agent.DenyResponse(input.RequestID, p.expandPlanReject)}, nil
		}
		return agent.AnswerNeutralPlan(input)
	case *leapmuxv1.ControlPrompt_Question:
		return agent.ControlAnswer{Content: agent.DenyResponse(input.RequestID, "ok")}, nil
	default:
		return agent.ControlAnswer{}, agent.InvalidControlDecision("unsupported prompt")
	}
}

func (p customControlProvider) ResolveControlResponse(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	res := agent.ControlResponseResolution{Content: ctx.ResponseContent}
	if p.withhold {
		res.Withhold = true
	}
	if p.planPromptControl {
		res.PlanModeControl = agent.PlanModeControlPrompt
	}
	return res
}

func customProviderFixture(t *testing.T, provider customControlProvider, workingDir string) (*Service, *testServiceDispatcher, *[][]byte) {
	t.Helper()
	reg, ok := testRegistry.Registration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.True(t, ok)
	reg.Plugin = provider
	svc, d, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1", ClaimToken: "claim-1",
		Payload: []byte(`{"request_id":"req-1","request":{"tool_name":"Edit","input":{}}}`),
	})
	delivered := &[][]byte{}
	svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
		*delivered = append(*delivered, append([]byte(nil), answer.Data...))
		return nil
	}
	return svc, d, delivered
}

// Scenario A: Single and multi-page Question answers with mixed attachments.
func TestAnswerControl_QuestionAttachmentsStagePathsAndStripRawBytes(t *testing.T) {
	t.Parallel()
	workingDir := t.TempDir()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	payload := claudeAskUserQuestionPayload(t, "req-q1", []map[string]any{
		{"question": "Which header layout?", "header": "Layout", "options": []any{map[string]any{"label": "Compact"}}},
		{"question": "Any reference binary?", "header": "Artifact", "options": []any{map[string]any{"label": "Skip"}}},
	})
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-q1", ClaimToken: "claim-1", Payload: payload,
	})
	var delivered [][]byte
	svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
		delivered = append(delivered, append([]byte(nil), answer.Data...))
		return nil
	}

	req := &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: "req-q1", ClaimToken: "claim-1",
		Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
			Answers: []*leapmuxv1.QuestionAnswer{
				{
					CustomText: "Match this mockup:",
					Attachments: []*leapmuxv1.Attachment{
						{Filename: "shot", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}},
						{Filename: "spec", MimeType: "application/pdf", Data: []byte("%PDF-1.7")},
					},
				},
				{
					CustomText: "   ",
					Attachments: []*leapmuxv1.Attachment{
						{Filename: "trace.bin", MimeType: "application/octet-stream", Data: []byte{0x00, 0x01, 0xfe}},
					},
				},
			},
		}}},
	}

	resp, errs := answerControl(t, d, req)
	require.Empty(t, errs)
	assert.Empty(t, resp.GetError())
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, resp.GetState())
	require.Len(t, delivered, 1)

	batches := readUploadBatches(t, workingDir)
	require.Len(t, batches, 1)
	batchDir := batches[0]
	shotPath := filepath.Join(batchDir, "shot.png")
	specPath := filepath.Join(batchDir, "spec.pdf")
	binPath := filepath.Join(batchDir, "trace.bin")

	for path, want := range map[string][]byte{
		shotPath: {0x89, 'P', 'N', 'G'},
		specPath: []byte("%PDF-1.7"),
		binPath:  {0x00, 0x01, 0xfe},
	} {
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}

	var envelope struct {
		Response struct {
			Response struct {
				UpdatedInput struct {
					Answers map[string]string `json:"answers"`
				} `json:"updatedInput"`
			} `json:"response"`
		} `json:"response"`
	}
	require.NoError(t, json.Unmarshal(delivered[0], &envelope))
	assert.Equal(t,
		"Match this mockup:\n\nAttached files (read with your tools):\n- "+shotPath+"\n- "+specPath,
		envelope.Response.Response.UpdatedInput.Answers["Which header layout?"],
	)
	assert.Equal(t,
		"Attached file (read with your tools):\n- "+binPath,
		envelope.Response.Response.UpdatedInput.Answers["Any reference binary?"],
	)

	// DB answer row carries no raw attachment bytes (Claude AskUserQuestion is self-displayed).
	storedAnswer, err := svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{
		AgentID: "agent-1", RequestID: "req-q1", ClaimToken: "claim-1",
	})
	require.NoError(t, err)
	var storedDecision leapmuxv1.ControlDecision
	require.NoError(t, proto.Unmarshal(storedAnswer.Decision, &storedDecision))
	for _, ans := range storedDecision.GetQuestion().GetAnswers() {
		assert.Empty(t, ans.GetAttachments(), "stored decision must clear attachments")
	}

	// Idempotent retry creates no second upload batch.
	retryResp, retryErrs := answerControl(t, d, req)
	require.Empty(t, retryErrs)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, retryResp.GetState())
	assert.Len(t, readUploadBatches(t, workingDir), 1)
}

// Scenario B: Permission and Plan refusal feedback (inline and follow-up).
func TestAnswerControl_PermissionAndPlanRefusalAttachments(t *testing.T) {
	t.Parallel()

	t.Run("Claude permission attachment-only refusal", func(t *testing.T) {
		t.Parallel()
		workingDir := t.TempDir()
		svc, d, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
			ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "req-1", ClaimToken: "claim-1", Payload: []byte(claudeEditRequest),
		})
		var delivered [][]byte
		svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
			delivered = append(delivered, append([]byte(nil), answer.Data...))
			return nil
		}

		resp, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
			AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1",
			Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
				OptionId: "deny",
				Attachments: []*leapmuxv1.Attachment{
					{Filename: "expected.png", MimeType: "image/png", Data: []byte{1, 2, 3}},
				},
			}}},
		})
		require.Empty(t, errs)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, resp.GetState())
		require.Len(t, delivered, 1)

		batches := readUploadBatches(t, workingDir)
		require.Len(t, batches, 1)
		wantPath := filepath.Join(batches[0], "expected.png")
		_, behavior, msg, ok := agent.DecodeControlBehavior(delivered[0])
		require.True(t, ok)
		assert.Equal(t, contracts.ControlAnswerBehaviorDeny, behavior)
		assert.Equal(t, "Attached file (read with your tools):\n- "+wantPath, msg)

		storedDecision := recordedControlDecision(t, svc)
		assert.Empty(t, storedDecision.GetPermission().GetAttachments())
	})

	t.Run("ACP Devin permission refusal queues CONTROL_FEEDBACK follow-up", func(t *testing.T) {
		t.Parallel()
		workingDir := t.TempDir()
		svc, d, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
			ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN,
		}))
		payload := `{"jsonrpc":"2.0","id":7,"method":"session/request_permission","params":{"toolCall":{"toolCallId":"call-1","title":"Run"},"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}}`
		createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "jsonrpc:7", ClaimToken: "claim-1", Payload: []byte(payload),
		})
		var delivered [][]byte
		svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
			delivered = append(delivered, append([]byte(nil), answer.Data...))
			return nil
		}

		resp, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
			AgentId: "agent-1", RequestId: "jsonrpc:7", ClaimToken: "claim-1",
			Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
				OptionId: "no",
				Feedback: "See attached screenshot.",
				Attachments: []*leapmuxv1.Attachment{
					{Filename: "err.png", MimeType: "image/png", Data: []byte{4, 5}},
				},
			}}},
		})
		require.Empty(t, errs)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, resp.GetState())
		require.Len(t, delivered, 1)

		batches := readUploadBatches(t, workingDir)
		require.Len(t, batches, 1)
		wantPath := filepath.Join(batches[0], "err.png")

		answer, err := svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{
			AgentID: "agent-1", RequestID: "jsonrpc:7", ClaimToken: "claim-1",
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK, answer.FollowUpKind)
		assert.Equal(t, "See attached screenshot.\n\nAttached file (read with your tools):\n- "+wantPath, answer.FollowUp)
	})

	t.Run("Claude plan refusal with text and attachment", func(t *testing.T) {
		t.Parallel()
		workingDir := t.TempDir()
		svc, d, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
			ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "req-plan", ClaimToken: "claim-1",
			Payload: claudeExitPlanModePayload(t, "req-plan", "1. Do X."),
		})
		var delivered [][]byte
		svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
			delivered = append(delivered, append([]byte(nil), answer.Data...))
			return nil
		}

		resp, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
			AgentId: "agent-1", RequestId: "req-plan", ClaimToken: "claim-1",
			Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Plan{Plan: &leapmuxv1.PlanDecision{
				Approve:  false,
				Feedback: "Adjust the footer.",
				Attachments: []*leapmuxv1.Attachment{
					{Filename: "layout.png", MimeType: "image/png", Data: []byte{7, 8}},
				},
			}}},
		})
		require.Empty(t, errs)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, resp.GetState())
		require.Len(t, delivered, 1)

		batches := readUploadBatches(t, workingDir)
		require.Len(t, batches, 1)
		wantPath := filepath.Join(batches[0], "layout.png")
		_, behavior, msg, ok := agent.DecodeControlBehavior(delivered[0])
		require.True(t, ok)
		assert.Equal(t, contracts.ControlAnswerBehaviorDeny, behavior)
		assert.Equal(t, "Adjust the footer.\n\nAttached file (read with your tools):\n- "+wantPath, msg)
	})

	t.Run("Claude plan attachment-only refusal", func(t *testing.T) {
		t.Parallel()
		workingDir := t.TempDir()
		svc, d, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
			ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "req-plan", ClaimToken: "claim-1",
			Payload: claudeExitPlanModePayload(t, "req-plan", "1. Do X."),
		})
		var delivered [][]byte
		svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
			delivered = append(delivered, append([]byte(nil), answer.Data...))
			return nil
		}

		resp, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
			AgentId: "agent-1", RequestId: "req-plan", ClaimToken: "claim-1",
			Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Plan{Plan: &leapmuxv1.PlanDecision{
				Approve: false,
				Attachments: []*leapmuxv1.Attachment{
					{Filename: "layout.png", MimeType: "image/png", Data: []byte{9, 10}},
				},
			}}},
		})
		require.Empty(t, errs)
		assert.Empty(t, resp.GetError())
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, resp.GetState())
		require.Len(t, delivered, 1)

		batches := readUploadBatches(t, workingDir)
		require.Len(t, batches, 1)
		wantPath := filepath.Join(batches[0], "layout.png")
		gotFile, err := os.ReadFile(wantPath)
		require.NoError(t, err)
		assert.Equal(t, []byte{9, 10}, gotFile)
		_, behavior, msg, ok := agent.DecodeControlBehavior(delivered[0])
		require.True(t, ok)
		assert.Equal(t, contracts.ControlAnswerBehaviorDeny, behavior)
		wantMsg := "Attached file (read with your tools):\n- " + wantPath
		assert.Equal(t, wantMsg, msg)

		storedDecision := storedAnswerDecision(t, svc, "req-plan")
		require.NotNil(t, storedDecision.GetPlan())
		assert.False(t, storedDecision.GetPlan().GetApprove())
		assert.Equal(t, wantMsg, storedDecision.GetPlan().GetFeedback())
		assert.Empty(t, storedDecision.GetPlan().GetAttachments(), "stored plan decision must clear attachments")
	})
}

// Scenario C: Muse 500-rune limit fails before any file is written.
func TestAnswerControl_Muse500RuneLimitWritesZeroFiles(t *testing.T) {
	t.Parallel()
	workingDir := t.TempDir()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE,
	}))
	payload := museUserInputPayload(t, "input-1", []map[string]any{
		{
			"id":        "q1",
			"question":  "Describe the change",
			"header":    "Detail",
			"options":   []any{map[string]any{"label": "A"}},
			"selection": map[string]any{"mode": "single"},
		},
	})
	requestID, ok := svc.Agents.Registry().Plugin(leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE).ControlRequestKey(payload, "")
	require.True(t, ok)
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: requestID, ClaimToken: "claim-1", Payload: payload,
	})
	var delivered [][]byte
	svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
		delivered = append(delivered, append([]byte(nil), answer.Data...))
		return nil
	}

	_, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: requestID, ClaimToken: "claim-1",
		Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
			Answers: []*leapmuxv1.QuestionAnswer{{
				CustomText: strings.Repeat("a", 460),
				Attachments: []*leapmuxv1.Attachment{
					{Filename: "mockup.png", MimeType: "image/png", Data: []byte{1, 2, 3}},
				},
			}},
		}}},
	})
	require.Len(t, errs, 1)
	assert.Equal(t, codeInvalidArgument, errs[0].code)
	assert.Contains(t, errs[0].message, "500 characters")
	assert.Empty(t, delivered)
	assert.Empty(t, readUploadBatches(t, workingDir), "no upload batch may be written when Muse rejects the length")
	assert.NoDirExists(t, filepath.Join(workingDir, ".leapmux"))
}

// Scenario D: Validation, dropped feedback, post-expansion size, and pre-write failures.
func TestAnswerControl_AttachmentPreWriteRejectionsLeaveZeroFiles(t *testing.T) {
	t.Parallel()
	smallFile := &leapmuxv1.Attachment{Filename: "a.txt", MimeType: "text/plain", Data: []byte("hi")}

	t.Run("secret prompt rejects attachments", func(t *testing.T) {
		t.Parallel()
		workingDir := t.TempDir()
		svc, d, delivered := customProviderFixture(t, customControlProvider{
			prompt: &leapmuxv1.ControlPrompt{
				Kind: &leapmuxv1.ControlPrompt_Dialog{Dialog: &leapmuxv1.DialogPrompt{
					Title: "API key", Variant: leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET,
				}},
				EditorPurpose: leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_ANSWER,
			},
		}, workingDir)
		_, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
			AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1",
			Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
				OptionId: contracts.ControlAnswerOptionDeny, Attachments: []*leapmuxv1.Attachment{smallFile},
			}}},
		})
		require.Len(t, errs, 1)
		assert.Equal(t, codeInvalidArgument, errs[0].code)
		assert.Empty(t, *delivered)
		assertNoControlClaimRow(t, svc, "agent-1", "req-1", "claim-1")
		assert.NoDirExists(t, filepath.Join(workingDir, ".leapmux"))
	})

	t.Run("CONTROL_EDITOR_PURPOSE_NONE rejects attachments", func(t *testing.T) {
		t.Parallel()
		workingDir := t.TempDir()
		svc, d, delivered := customProviderFixture(t, customControlProvider{
			prompt: &leapmuxv1.ControlPrompt{
				Kind:          &leapmuxv1.ControlPrompt_Permission{Permission: &leapmuxv1.PermissionPrompt{Options: agent.AllowDenyOptions()}},
				EditorPurpose: leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE,
			},
		}, workingDir)
		_, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
			AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1",
			Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
				OptionId: contracts.ControlAnswerOptionDeny, Attachments: []*leapmuxv1.Attachment{smallFile},
			}}},
		})
		require.Len(t, errs, 1)
		assert.Equal(t, codeInvalidArgument, errs[0].code)
		assert.Empty(t, *delivered)
		assertNoControlClaimRow(t, svc, "agent-1", "req-1", "claim-1")
		assert.NoDirExists(t, filepath.Join(workingDir, ".leapmux"))
	})

	t.Run("runtime dropping refusal feedback rejects attachments with zero files", func(t *testing.T) {
		t.Parallel()
		for _, kind := range []string{"permission", "plan"} {
			t.Run(kind, func(t *testing.T) {
				t.Parallel()
				workingDir := t.TempDir()
				prompt := agent.GenericPermissionPrompt()
				decision := &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId: contracts.ControlAnswerOptionDeny, Feedback: "no", Attachments: []*leapmuxv1.Attachment{smallFile},
				}}}
				if kind == "plan" {
					prompt = &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Plan{Plan: &leapmuxv1.PlanPrompt{}}}
					decision = &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Plan{Plan: &leapmuxv1.PlanDecision{
						Approve: false, Feedback: "no", Attachments: []*leapmuxv1.Attachment{smallFile},
					}}}
				}
				svc, d, delivered := customProviderFixture(t, customControlProvider{
					prompt:       prompt,
					dropFeedback: true,
				}, workingDir)
				_, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
					AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1", Decision: decision,
				})
				require.Len(t, errs, 1)
				assert.Equal(t, codeInvalidArgument, errs[0].code)
				assert.Contains(t, errs[0].message, "does not accept refusal attachments")
				assert.Empty(t, *delivered)
				assertNoControlClaimRow(t, svc, "agent-1", "req-1", "claim-1")
				assert.NoDirExists(t, filepath.Join(workingDir, ".leapmux"))
			})
		}
	})

	t.Run("validation errors on allow_custom_text=false, approval, metadata, and limits", func(t *testing.T) {
		t.Parallel()
		tooMany := make([]*leapmuxv1.Attachment, contracts.MaxAgentInputAttachmentsPerItem+1)
		for i := range tooMany {
			tooMany[i] = smallFile
		}
		nearLimitText := strings.Repeat("x", contracts.MaxAgentInputItemBytes-10)

		for _, tc := range []struct {
			name     string
			prompt   *leapmuxv1.ControlPrompt
			decision *leapmuxv1.ControlDecision
		}{
			{
				name: "allow_custom_text=false",
				prompt: &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Question{Question: &leapmuxv1.QuestionPrompt{
					Questions: []*leapmuxv1.ControlQuestion{{
						Question: "Pick", AllowCustomText: new(false), Options: []*leapmuxv1.QuestionOption{{Label: "A"}},
					}},
				}}},
				decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
					Answers: []*leapmuxv1.QuestionAnswer{{Attachments: []*leapmuxv1.Attachment{smallFile}}},
				}}},
			},
			{
				name:   "approval with attachment",
				prompt: agent.GenericPermissionPrompt(),
				decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId: contracts.ControlAnswerOptionAllow, Attachments: []*leapmuxv1.Attachment{smallFile},
				}}},
			},
			{
				name:   "nil attachment entry",
				prompt: agent.GenericPermissionPrompt(),
				decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId: contracts.ControlAnswerOptionDeny, Attachments: []*leapmuxv1.Attachment{nil},
				}}},
			},
			{
				name:   "empty filename",
				prompt: agent.GenericPermissionPrompt(),
				decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId: contracts.ControlAnswerOptionDeny, Attachments: []*leapmuxv1.Attachment{{Filename: "", Data: []byte("x")}},
				}}},
			},
			{
				name:   "filename exceeds MaxAttachmentFilenameBytes",
				prompt: agent.GenericPermissionPrompt(),
				decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId:    contracts.ControlAnswerOptionDeny,
					Attachments: []*leapmuxv1.Attachment{{Filename: strings.Repeat("a", inputqueue.MaxAttachmentFilenameBytes+1), Data: []byte("x")}},
				}}},
			},
			{
				name:   "mime exceeds MaxAttachmentMIMETypeBytes",
				prompt: agent.GenericPermissionPrompt(),
				decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId:    contracts.ControlAnswerOptionDeny,
					Attachments: []*leapmuxv1.Attachment{{Filename: "a.txt", MimeType: strings.Repeat("m", inputqueue.MaxAttachmentMIMETypeBytes+1), Data: []byte("x")}},
				}}},
			},
			{
				name:   "null byte in text",
				prompt: agent.GenericPermissionPrompt(),
				decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId: contracts.ControlAnswerOptionDeny, Feedback: "bad\x00text", Attachments: []*leapmuxv1.Attachment{smallFile},
				}}},
			},
			{
				name:   "null byte in filename",
				prompt: agent.GenericPermissionPrompt(),
				decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId: contracts.ControlAnswerOptionDeny, Attachments: []*leapmuxv1.Attachment{{Filename: "a\x00.txt", Data: []byte("x")}},
				}}},
			},
			{
				name:   "null byte in mime",
				prompt: agent.GenericPermissionPrompt(),
				decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId: contracts.ControlAnswerOptionDeny, Attachments: []*leapmuxv1.Attachment{{Filename: "a.txt", MimeType: "text/\x00plain", Data: []byte("x")}},
				}}},
			},
			{
				name:   "exceeds MaxAgentInputAttachmentsPerItem",
				prompt: agent.GenericPermissionPrompt(),
				decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId: contracts.ControlAnswerOptionDeny, Attachments: tooMany,
				}}},
			},
			{
				name:   "exceeds MaxAgentInputItemBytes",
				prompt: agent.GenericPermissionPrompt(),
				decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId: contracts.ControlAnswerOptionDeny,
					Attachments: []*leapmuxv1.Attachment{{
						Filename: "huge.bin", Data: make([]byte, contracts.MaxAgentInputItemBytes+1),
					}},
				}}},
			},
			{
				name:   "post-expansion feedback exceeds MaxAgentInputItemBytes",
				prompt: agent.GenericPermissionPrompt(),
				decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId: contracts.ControlAnswerOptionDeny, Feedback: nearLimitText, Attachments: []*leapmuxv1.Attachment{smallFile},
				}}},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				workingDir := t.TempDir()
				svc, d, delivered := customProviderFixture(t, customControlProvider{prompt: tc.prompt}, workingDir)
				_, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
					AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1", Decision: tc.decision,
				})
				require.Len(t, errs, 1)
				assert.Equal(t, codeInvalidArgument, errs[0].code)
				assert.Empty(t, *delivered)
				assertNoControlClaimRow(t, svc, "agent-1", "req-1", "claim-1")
				assert.NoDirExists(t, filepath.Join(workingDir, ".leapmux"))
			})
		}
	})

	t.Run("processControlAnswer validates CONTROL_FEEDBACK follow-up and plan refusal before writing", func(t *testing.T) {
		t.Parallel()
		oversized := strings.Repeat("z", contracts.MaxAgentInputItemBytes+1)

		t.Run("text-only null-byte CONTROL_FEEDBACK follow-up", func(t *testing.T) {
			t.Parallel()
			workingDir := t.TempDir()
			svc, d, delivered := customProviderFixture(t, customControlProvider{
				prompt:         agent.GenericPermissionPrompt(),
				expandFollowUp: "bad\x00follow-up",
			}, workingDir)
			resp, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
				AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1",
				Decision: permissionDecisionOf(contracts.ControlAnswerOptionDeny, "ok"),
			})
			require.Empty(t, errs)
			assert.Contains(t, resp.GetError(), "validate the response input")
			assert.Empty(t, *delivered)
			assertNoControlClaimRow(t, svc, "agent-1", "req-1", "claim-1")
			assert.NoDirExists(t, filepath.Join(workingDir, ".leapmux"))
		})

		t.Run("text-only null-byte and oversized isPlanPrompt refusal", func(t *testing.T) {
			t.Parallel()
			for _, tc := range []struct {
				name     string
				feedback string
			}{
				{name: "null byte", feedback: "bad\x00plan"},
				{name: "oversized", feedback: oversized},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					workingDir := t.TempDir()
					svc, d, delivered := customProviderFixture(t, customControlProvider{
						prompt:            &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Plan{Plan: &leapmuxv1.PlanPrompt{}}},
						planPromptControl: true,
					}, workingDir)
					resp, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
						AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1",
						Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Plan{Plan: &leapmuxv1.PlanDecision{
							Approve: false, Feedback: tc.feedback,
						}}},
					})
					require.Empty(t, errs)
					assert.Contains(t, resp.GetError(), "validate the response input")
					assert.Empty(t, *delivered)
					assertNoControlClaimRow(t, svc, "agent-1", "req-1", "claim-1")
					assert.NoDirExists(t, filepath.Join(workingDir, ".leapmux"))
				})
			}
		})

		t.Run("attachment with provider-expanded oversized CONTROL_FEEDBACK writes zero files", func(t *testing.T) {
			t.Parallel()
			workingDir := t.TempDir()
			svc, d, delivered := customProviderFixture(t, customControlProvider{
				prompt:         agent.GenericPermissionPrompt(),
				expandFollowUp: oversized,
			}, workingDir)
			resp, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
				AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1",
				Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId: contracts.ControlAnswerOptionDeny, Attachments: []*leapmuxv1.Attachment{smallFile},
				}}},
			})
			require.Empty(t, errs)
			assert.Contains(t, resp.GetError(), "validate the response input")
			assert.Empty(t, *delivered)
			assertNoControlClaimRow(t, svc, "agent-1", "req-1", "claim-1")
			assert.NoDirExists(t, filepath.Join(workingDir, ".leapmux"))
		})

		t.Run("attachment with provider-expanded oversized isPlanPrompt refusal writes zero files", func(t *testing.T) {
			t.Parallel()
			workingDir := t.TempDir()
			svc, d, delivered := customProviderFixture(t, customControlProvider{
				prompt:            &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Plan{Plan: &leapmuxv1.PlanPrompt{}}},
				expandPlanReject:  oversized,
				planPromptControl: true,
			}, workingDir)
			resp, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
				AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1",
				Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Plan{Plan: &leapmuxv1.PlanDecision{
					Approve: false, Attachments: []*leapmuxv1.Attachment{smallFile},
				}}},
			})
			require.Empty(t, errs)
			assert.Contains(t, resp.GetError(), "validate the response input")
			assert.Empty(t, *delivered)
			assertNoControlClaimRow(t, svc, "agent-1", "req-1", "claim-1")
			assert.NoDirExists(t, filepath.Join(workingDir, ".leapmux"))
		})
	})

	t.Run("relative or missing working directory, stale claim, and Withhold leave zero files", func(t *testing.T) {
		t.Parallel()
		for _, badDir := range []string{"relative/path", filepath.Join(t.TempDir(), "missing")} {
			svc, d, delivered := customProviderFixture(t, customControlProvider{prompt: agent.GenericPermissionPrompt()}, badDir)
			_, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
				AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1",
				Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
					OptionId: contracts.ControlAnswerOptionDeny, Attachments: []*leapmuxv1.Attachment{smallFile},
				}}},
			})
			require.Len(t, errs, 1)
			assert.Empty(t, *delivered)
			assertNoControlClaimRow(t, svc, "agent-1", "req-1", "claim-1")
		}

		workingDir := t.TempDir()
		svc, d, delivered := customProviderFixture(t, customControlProvider{prompt: agent.GenericPermissionPrompt()}, workingDir)
		resp, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
			AgentId: "agent-1", RequestId: "req-1", ClaimToken: "stale-claim",
			Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
				OptionId: contracts.ControlAnswerOptionDeny, Attachments: []*leapmuxv1.Attachment{smallFile},
			}}},
		})
		require.Empty(t, errs)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, resp.GetState())
		assert.Empty(t, *delivered)
		assertNoControlClaimRow(t, svc, "agent-1", "req-1", "stale-claim")
		assertNoControlClaimRow(t, svc, "agent-1", "req-1", "claim-1")
		assert.NoDirExists(t, filepath.Join(workingDir, ".leapmux"))

		withholdDir := t.TempDir()
		svc2, d2, delivered2 := customProviderFixture(t, customControlProvider{
			prompt:   agent.GenericPermissionPrompt(),
			withhold: true,
		}, withholdDir)
		resp2, errs2 := answerControl(t, d2, &leapmuxv1.AnswerControlRequest{
			AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1",
			Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
				OptionId: contracts.ControlAnswerOptionDeny, Attachments: []*leapmuxv1.Attachment{smallFile},
			}}},
		})
		require.Empty(t, errs2)
		assert.NotEmpty(t, resp2.GetError())
		assert.Empty(t, *delivered2)
		assertNoControlClaimRow(t, svc2, "agent-1", "req-1", "claim-1")
		assert.NoDirExists(t, filepath.Join(withholdDir, ".leapmux"))
	})
}

// Scenario E: Post-write rollback on lost claim race, claim query failure, and
// definite delivery failure; preserved on ErrDeliveryUncertain.
func TestAnswerControl_PostWriteRollbackAndUncertainRetention(t *testing.T) {
	t.Parallel()
	smallFile := &leapmuxv1.Attachment{Filename: "shot.png", MimeType: "image/png", Data: []byte{1, 2, 3}}

	t.Run("lost claim race removes written batch", func(t *testing.T) {
		t.Parallel()
		workingDir := t.TempDir()
		svc, d, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
			ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "req-1", ClaimToken: "claim-1", Payload: []byte(claudeEditRequest),
		})
		svc.sendControlResponseFn = func(_ string, _ agent.RawInput) error { return nil }

		// Retire the control request right after uploadBatch.Write finishes so claimControlResponseAnswer returns empty deliveryID.
		t.Cleanup(uploads.BeforeUploadReturnsForTest(workingDir, func() {
			svc.Output.ClearPendingControlRequests("agent-1")
		}))

		resp, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
			AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1",
			Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
				OptionId: "deny", Attachments: []*leapmuxv1.Attachment{smallFile},
			}}},
		})
		require.Empty(t, errs)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, resp.GetState())
		assert.Empty(t, readUploadBatches(t, workingDir), "lost claim race must roll back written upload batch")
	})

	t.Run("claim query failure removes written batch", func(t *testing.T) {
		t.Parallel()
		workingDir := t.TempDir()
		svc, d, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
			ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "req-1", ClaimToken: "claim-1", Payload: []byte(claudeEditRequest),
		})
		var delivered [][]byte
		svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
			delivered = append(delivered, append([]byte(nil), answer.Data...))
			return nil
		}

		// Inject a SQLite trigger right after uploadBatch.Write finishes so claimControlResponseAnswer returns an error.
		var triggerErr error
		var batchesBeforeClaim int
		t.Cleanup(uploads.BeforeUploadReturnsForTest(workingDir, func() {
			entries, readErr := os.ReadDir(filepath.Join(workingDir, ".leapmux", "uploads"))
			if readErr == nil {
				batchesBeforeClaim = len(entries)
			}
			_, triggerErr = svc.DB.ExecContext(context.Background(), `CREATE TRIGGER fail_control_claim BEFORE INSERT ON control_deliveries BEGIN SELECT RAISE(ABORT, 'claim failed'); END`)
		}))

		resp, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
			AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1",
			Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
				OptionId: "deny", Attachments: []*leapmuxv1.Attachment{smallFile},
			}}},
		})
		require.NoError(t, triggerErr)
		assert.Equal(t, 1, batchesBeforeClaim, "upload batch must be written before claim runs")
		require.Empty(t, errs)
		assert.Contains(t, resp.GetError(), "reserve the control response")
		assert.Contains(t, resp.GetError(), "claim failed")
		assert.Empty(t, delivered)
		assert.Empty(t, readUploadBatches(t, workingDir), "claim query failure must roll back written upload batch")
		assertNoControlClaimRow(t, svc, "agent-1", "req-1", "claim-1")
	})

	t.Run("definite delivery failure removes written batch", func(t *testing.T) {
		t.Parallel()
		workingDir := t.TempDir()
		svc, d, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
			ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "req-1", ClaimToken: "claim-1", Payload: []byte(claudeEditRequest),
		})
		svc.sendControlResponseFn = func(_ string, _ agent.RawInput) error {
			return errors.New("agent not running")
		}

		resp, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
			AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1",
			Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
				OptionId: "deny", Attachments: []*leapmuxv1.Attachment{smallFile},
			}}},
		})
		require.Empty(t, errs)
		assert.Contains(t, resp.GetError(), "agent not running")
		assert.Empty(t, readUploadBatches(t, workingDir), "definite delivery failure must roll back written upload batch")
	})

	t.Run("uncertain delivery preserves written batch", func(t *testing.T) {
		t.Parallel()
		workingDir := t.TempDir()
		svc, d, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
			ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "req-1", ClaimToken: "claim-1", Payload: []byte(claudeEditRequest),
		})
		svc.sendControlResponseFn = func(_ string, _ agent.RawInput) error {
			return agent.ErrDeliveryUncertain
		}

		resp, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
			AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1",
			Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{
				OptionId: "deny", Attachments: []*leapmuxv1.Attachment{smallFile},
			}}},
		})
		require.Empty(t, errs)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN, resp.GetState())
		batches := readUploadBatches(t, workingDir)
		require.Len(t, batches, 1, "uncertain delivery must keep the upload batch intact")
		assert.FileExists(t, filepath.Join(batches[0], "shot.png"))
	})
}

// Scenario F: AnswerControlGroup with attachments, aggregate caps, rollback, and idempotent retry.
func TestAnswerControlGroup_AttachmentsSharedBatchCapsRollbackAndRetry(t *testing.T) {
	t.Parallel()

	t.Run("shared upload batch across two async questions and idempotent retry", func(t *testing.T) {
		t.Parallel()
		workingDir := t.TempDir()
		svc, d, _ := setupTestService(t)
		ctx := t.Context()
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
		require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
		_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
		require.NoError(t, err)

		q1Payload := codexAsyncQuestionControlPayload("codex-async-question-call_1-0", "call_1", 0, "Which color?", "Blue", "Red")
		q2Payload := codexAsyncQuestionControlPayload("codex-async-question-call_2-0", "call_2", 0, "Which shape?", "Round", "Square")
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "codex-async-question-call_1-0", ClaimToken: "claim-1",
			Payload: q1Payload, NonBlocking: true,
		})
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "codex-async-question-call_2-0", ClaimToken: "claim-2",
			Payload: q2Payload, NonBlocking: true,
		})

		req := &leapmuxv1.AnswerControlGroupRequest{
			AgentId: "agent-1",
			Items: []*leapmuxv1.AnswerControlGroupItem{
				{
					RequestId: "codex-async-question-call_1-0", ClaimToken: "claim-1",
					Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
						Answers: []*leapmuxv1.QuestionAnswer{{
							CustomText: "Use this palette",
							Attachments: []*leapmuxv1.Attachment{
								{Filename: "ref.png", MimeType: "image/png", Data: []byte{1, 2}},
							},
						}},
					}}},
				},
				{
					RequestId: "codex-async-question-call_2-0", ClaimToken: "claim-2",
					Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
						Answers: []*leapmuxv1.QuestionAnswer{{
							Attachments: []*leapmuxv1.Attachment{
								{Filename: "ref.png", MimeType: "image/png", Data: []byte{3, 4}},
							},
						}},
					}}},
				},
			},
		}

		resp, errs := answerControlGroup(t, d, req)
		require.Empty(t, errs)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, resp.GetState())

		batches := readUploadBatches(t, workingDir)
		require.Len(t, batches, 1, "both grouped items must share one upload batch")
		path1 := filepath.Join(batches[0], "ref.png")
		path2 := filepath.Join(batches[0], "ref-2.png")
		assert.FileExists(t, path1)
		assert.FileExists(t, path2)

		queue, err := svc.InputQueue.Snapshot(ctx, "agent-1")
		require.NoError(t, err)
		require.Len(t, queue.Items, 1)
		dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
		require.NoError(t, err)
		resolved, err := svc.resolveControlInput(inputqueue.DispatchItem{
			ID: queue.Items[0].ID, AgentID: "agent-1",
			Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER,
		}, dbAgent)
		require.NoError(t, err)
		assert.Contains(t, resolved.text, path1)
		assert.Contains(t, resolved.text, path2)

		// Idempotent retry writes no second upload batch.
		retryResp, retryErrs := answerControlGroup(t, d, req)
		require.Empty(t, retryErrs)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, retryResp.GetState())
		assert.Len(t, readUploadBatches(t, workingDir), 1)
	})

	t.Run("aggregate count and byte cap exceeded across items writes zero files", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			a1   []*leapmuxv1.Attachment
			a2   []*leapmuxv1.Attachment
		}{
			{
				name: "count cap",
				a1:   makeAttachments(contracts.MaxAgentInputAttachmentsPerItem-1, 1),
				a2:   makeAttachments(2, 1),
			},
			{
				name: "byte cap",
				a1:   []*leapmuxv1.Attachment{{Filename: "half1.bin", Data: make([]byte, contracts.MaxAgentInputItemBytes/2+1)}},
				a2:   []*leapmuxv1.Attachment{{Filename: "half2.bin", Data: make([]byte, contracts.MaxAgentInputItemBytes/2+1)}},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				workingDir := t.TempDir()
				svc, d, _ := setupTestService(t)
				ctx := t.Context()
				require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
					ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
				}))
				require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
				createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
					AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "q1", ClaimToken: "c1",
					Payload: codexAsyncQuestionControlPayload("q1", "call_1", 0, "Q1?", "A"), NonBlocking: true,
				})
				createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
					AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "q2", ClaimToken: "c2",
					Payload: codexAsyncQuestionControlPayload("q2", "call_2", 0, "Q2?", "B"), NonBlocking: true,
				})

				_, errs := answerControlGroup(t, d, &leapmuxv1.AnswerControlGroupRequest{
					AgentId: "agent-1",
					Items: []*leapmuxv1.AnswerControlGroupItem{
						{
							RequestId: "q1", ClaimToken: "c1",
							Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
								Answers: []*leapmuxv1.QuestionAnswer{{Attachments: tc.a1}},
							}}},
						},
						{
							RequestId: "q2", ClaimToken: "c2",
							Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
								Answers: []*leapmuxv1.QuestionAnswer{{Attachments: tc.a2}},
							}}},
						},
					},
				})
				require.Len(t, errs, 1)
				assert.Equal(t, codeInvalidArgument, errs[0].code)
				assert.NoDirExists(t, filepath.Join(workingDir, ".leapmux"))
			})
		}
	})

	t.Run("session change during Write rolls back shared batch", func(t *testing.T) {
		t.Parallel()
		workingDir := t.TempDir()
		svc, d, _ := setupTestService(t)
		ctx := t.Context()
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: workingDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
		require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "q1", ClaimToken: "c1",
			Payload: codexAsyncQuestionControlPayload("q1", "call_1", 0, "Q1?", "A"), NonBlocking: true,
		})
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "q2", ClaimToken: "c2",
			Payload: codexAsyncQuestionControlPayload("q2", "call_2", 0, "Q2?", "B"), NonBlocking: true,
		})

		t.Cleanup(uploads.BeforeUploadReturnsForTest(workingDir, func() {
			_ = svc.Queries.UpdateAgentSessionID(context.Background(), db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-2"})
		}))

		resp, errs := answerControlGroup(t, d, &leapmuxv1.AnswerControlGroupRequest{
			AgentId: "agent-1",
			Items: []*leapmuxv1.AnswerControlGroupItem{
				{
					RequestId: "q1", ClaimToken: "c1",
					Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
						Answers: []*leapmuxv1.QuestionAnswer{{Attachments: []*leapmuxv1.Attachment{{Filename: "a.png", MimeType: "image/png", Data: []byte{1}}}}},
					}}},
				},
				{
					RequestId: "q2", ClaimToken: "c2",
					Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
						Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"B"}}},
					}}},
				},
			},
		})
		require.Empty(t, errs)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, resp.GetState())
		assert.Empty(t, readUploadBatches(t, workingDir), "failed group commit must roll back shared upload batch")
	})
}

func makeAttachments(n, size int) []*leapmuxv1.Attachment {
	out := make([]*leapmuxv1.Attachment, n)
	for i := range out {
		out[i] = &leapmuxv1.Attachment{Filename: "f.bin", Data: make([]byte, size)}
	}
	return out
}
