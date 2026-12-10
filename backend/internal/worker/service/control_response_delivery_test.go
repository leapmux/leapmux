package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestControlResponseDoesNotDeliverAnUnmatchedAnswer(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	sends := 0
	svc.sendControlResponseFn = func(string, agent.RawInput) error { sends++; return nil }
	err = svc.processControlAnswer(row, workerAnswer{content: []byte(`{"id":"request","result":{"decision":"accept"}}`), claimToken: "old-claim"})
	require.Error(t, err)
	require.Zero(t, sends)
}

func TestControlResponseRefusesAReplacedProviderSession(t *testing.T) {
	t.Parallel()
	for _, staleSnapshot := range []bool{false, true} {
		t.Run(fmt.Sprint(staleSnapshot), func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			createClaimTestAgent(t, svc, "agent-1")
			require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "old-session"}))
			oldAgent, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
				AgentID: "agent-1", AgentSessionID: "old-session", RequestID: "jsonrpc:1", ClaimToken: "claim",
				Payload: []byte(`{"id":1,"method":"item/commandExecution/requestApproval"}`),
			})
			require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "new-session"}))
			currentAgent, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			if staleSnapshot {
				currentAgent = oldAgent
			}
			sends := 0
			svc.sendControlResponseFn = func(string, agent.RawInput) error { sends++; return nil }
			err = svc.processControlAnswer(currentAgent, workerAnswer{content: []byte(`{"id":"jsonrpc:1","result":{"decision":"accept"}}`), claimToken: "claim"})
			require.ErrorContains(t, err, "session")
			require.Zero(t, sends, "an earlier session cannot approve a request in its replacement")
		})
	}
}

func TestClearContextDoesNotSuppressOtherControlResponses(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"Bash", "EnterPlanMode", "UnknownTool"} {
		t.Run(tool, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
				ID: "agent-1", WorkingDir: t.TempDir(),
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			}))
			createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
				AgentID: "agent-1", RequestID: "request", ClaimToken: "claim",
				Payload: []byte(fmt.Sprintf(`{"type":"control_request","request_id":"request","request":{"tool_name":%q}}`, tool)),
			})
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			var sent [][]byte
			svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
				sent = append(sent, append([]byte(nil), answer.Data...))
				return nil
			}
			response := []byte(`{"type":"control_response","clearContext":true,"response":{"subtype":"success","request_id":"request","response":{"behavior":"allow"}}}`)
			require.NoError(t, svc.processControlAnswer(row, workerAnswer{content: response, claimToken: "claim"}))
			require.Len(t, sent, 1, "only a plan exit can replace native delivery with context clearing")
			require.JSONEq(t, string(response), string(sent[0]))
			require.NoError(t, svc.processControlAnswer(row, workerAnswer{content: response, claimToken: "claim"}))
			require.Len(t, sent, 1, "a completed response must not send again")
		})
	}
}

type controlResponseEncoderForTest struct {
	agent.Provider
	content []byte
}

func (encoder *controlResponseEncoderForTest) ResolveControlResponse(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	result := encoder.Provider.ResolveControlResponse(ctx)
	result.Content = append([]byte(nil), encoder.content...)
	return result
}

func TestControlResponseRecoveryKeepsTheBytesThatWereDelivered(t *testing.T) {
	t.Parallel()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	encoder := &controlResponseEncoderForTest{
		Provider: testRegistry.Plugin(provider),
		content:  []byte(` {"id":"jsonrpc:1","result":{"decision":"accept","encoder":"first"}} `),
	}
	svc, _, _ := setupTestService(t, withRegistry(registryWithPlugin(t, provider, encoder)))
	createClaimTestAgent(t, svc, "agent-1")
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "jsonrpc:1", ClaimToken: "claim",
		Payload: []byte(`{"id":1,"method":"item/commandExecution/requestApproval"}`),
	})
	row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), `CREATE TRIGGER fail_control_encoding BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'answer storage failed'); END`)
	require.NoError(t, err)
	var sent [][]byte
	svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
		sent = append(sent, append([]byte(nil), answer.Data...))
		return nil
	}
	response := []byte(`{"id":"jsonrpc:1","result":{"decision":"accept"}}`)
	require.ErrorContains(t, svc.processControlAnswer(row, workerAnswer{content: response, claimToken: "claim"}), "answer storage failed")
	require.Len(t, sent, 1)
	encoder.content = []byte(`{"id":"jsonrpc:1","result":{"decision":"accept","encoder":"changed"}}`)
	_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER fail_control_encoding")
	require.NoError(t, err)
	require.NoError(t, svc.processControlAnswer(row, workerAnswer{content: response, claimToken: "claim"}))
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	stored := decodeStructuredControlResponse(t, rows[0])
	require.Equal(t, string(sent[0]), string(stored.Response))
	require.Len(t, sent, 1)
}

func TestLeapMuxPlanApprovalKeepsTheRequestWhenRecordingFails(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "plan", ClaimToken: "claim",
		Payload: []byte(`{"type":"control_request","request_id":"plan","request":{"tool_name":"CodexPlanModePrompt"}}`),
	})
	row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), fmt.Sprintf(`CREATE TRIGGER fail_control_answer BEFORE INSERT ON messages WHEN NEW.landmark_kind=%d BEGIN SELECT RAISE(ABORT, 'answer storage failed'); END`, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE))
	require.NoError(t, err)
	svc.sendControlResponseFn = func(string, agent.RawInput) error {
		t.Fatal("LeapMux plan approval must not send a native control response")
		return nil
	}
	response := []byte(`{"response":{"request_id":"plan","response":{"behavior":"deny"}}}`)
	require.ErrorContains(t, svc.processControlAnswer(row, workerAnswer{content: response, claimToken: "claim"}), "answer storage failed")
	request := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "plan")
	require.Equal(t, "claim", request.ClaimToken)
	_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER fail_control_answer")
	require.NoError(t, err)
	require.NoError(t, svc.processControlAnswer(row, workerAnswer{content: response, claimToken: "claim"}))
}

func TestLeapMuxPlanApprovalRejectsMissingDecisions(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "plan", ClaimToken: "claim",
		Payload: []byte(`{"type":"control_request","request_id":"plan","request":{"tool_name":"CodexPlanModePrompt"}}`),
	})
	row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	sends := 0
	svc.sendControlResponseFn = func(string, agent.RawInput) error { sends++; return nil }
	err = svc.processControlAnswer(row, workerAnswer{content: []byte(`{"response":{"request_id":"plan"}}`), claimToken: "claim"})
	require.Error(t, err)
	require.Zero(t, sends)
}

func TestControlResponseRecoversRecordingWithoutRepeatingDelivery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		replaceRequest bool
		nonBlocking    bool
	}{
		{name: "same request"},
		{name: "reissued request", replaceRequest: true},
		{name: "reissued non-blocking request", replaceRequest: true, nonBlocking: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			createClaimTestAgent(t, svc, "agent-1")
			createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
				AgentID: "agent-1", RequestID: "jsonrpc:1", ClaimToken: "claim", NonBlocking: tc.nonBlocking,
				Payload: []byte(`{"id":1,"method":"item/commandExecution/requestApproval","params":{"command":"pwd"}}`),
			})
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			_, err = svc.DB.ExecContext(t.Context(), fmt.Sprintf(`CREATE TRIGGER fail_control_answer BEFORE INSERT ON messages WHEN NEW.landmark_kind=%d BEGIN SELECT RAISE(ABORT, 'answer storage failed'); END`, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE))
			require.NoError(t, err)
			sends := 0
			send := func(string, agent.RawInput) error { sends++; return nil }
			svc.sendControlResponseFn = send
			response := []byte(`{"id":"jsonrpc:1","result":{"decision":"accept","count":0,"enabled":false,"text":""}}`)
			err = svc.processControlAnswer(row, workerAnswer{content: response, claimToken: "claim"})
			require.ErrorContains(t, err, "answer storage failed")
			require.Equal(t, 1, sends)
			request := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "jsonrpc:1")
			require.Equal(t, "claim", request.ClaimToken)
			_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER fail_control_answer")
			require.NoError(t, err)

			if tc.replaceRequest {
				createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
					AgentID: "agent-1", RequestID: "jsonrpc:1", ClaimToken: "new-claim", NonBlocking: tc.nonBlocking,
					Payload: []byte(`{"id":1,"method":"item/commandExecution/requestApproval","params":{"command":"date"}}`),
				})
			}
			restored := New(svc.Config)
			t.Cleanup(restored.InputQueue.StopAndWait)
			restored.sendControlResponseFn = send
			changedAnswer := []byte(`{"id":"jsonrpc:1","result":{"decision":"decline"}}`)
			require.NoError(t, restored.processControlAnswer(row, workerAnswer{content: changedAnswer, claimToken: "claim"}))
			require.Equal(t, 1, sends, "recovery must retain the response that already reached the provider")
			rows, err := restored.Queries.ListMessagesByAgentID(t.Context(), db.ListMessagesByAgentIDParams{AgentID: "agent-1", Limit: 10})
			require.NoError(t, err)
			answers := controlResponseRows(rows)
			require.Len(t, answers, 1)
			stored := decodeStructuredControlResponse(t, answers[0])
			// The runtime received its own id, which the Worker restored.
			require.JSONEq(t, strings.Replace(string(response), `"jsonrpc:1"`, `1`, 1), string(stored.Response))
			requests, err := restored.Output.ListControlRequests(t.Context(), "agent-1")
			require.NoError(t, err)
			if tc.replaceRequest && tc.nonBlocking {
				require.Len(t, requests, 1)
				require.Equal(t, "new-claim", requests[0].ClaimToken)
			} else {
				require.Empty(t, requests)
			}
		})
	}
}

func TestControlResponseKeepsTheRequestWhenTheAgentCannotReceiveIt(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "jsonrpc:1", ClaimToken: "claim",
		Payload: []byte(`{"id":1,"method":"item/commandExecution/requestApproval","params":{"command":"pwd"}}`),
	})
	state, errText := deliverControlAnswerForTest(t, svc, "agent-1", "jsonrpc:1", workerAnswer{
		claimToken: "claim",
		content:    []byte(`{"id":"jsonrpc:1","result":{"decision":"accept"}}`),
	})
	require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, state)
	require.NotEmpty(t, errText)
	request := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "jsonrpc:1")
	require.Equal(t, "claim", request.ClaimToken)
	rows, err := svc.Queries.ListMessagesByAgentID(t.Context(), db.ListMessagesByAgentIDParams{AgentID: "agent-1", Limit: 10})
	require.NoError(t, err)
	require.Empty(t, controlResponseRows(rows), "an undelivered answer must not appear as an accepted response")
}

func TestControlResponseRetriesOnlyAfterConfirmedDeliveryFailure(t *testing.T) {
	t.Parallel()
	for _, uncertain := range []bool{false, true} {
		t.Run(map[bool]string{false: "not sent", true: "uncertain"}[uncertain], func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			createClaimTestAgent(t, svc, "agent-1")
			createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
				AgentID: "agent-1", RequestID: "jsonrpc:1", ClaimToken: "claim",
				Payload: []byte(`{"id":1,"method":"item/commandExecution/requestApproval","params":{"command":"pwd"}}`),
			})
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			sends := 0
			failure := errors.New("the response was not written")
			if uncertain {
				failure = agent.ErrDeliveryUncertain
			}
			svc.sendControlResponseFn = func(string, agent.RawInput) error {
				sends++
				if sends == 1 {
					return failure
				}
				return nil
			}
			response := []byte(`{"id":"jsonrpc:1","result":{"decision":"accept"}}`)
			err = svc.processControlAnswer(row, workerAnswer{content: response, claimToken: "claim"})
			require.ErrorIs(t, err, failure)
			requests, err := svc.Output.ListControlRequests(t.Context(), "agent-1")
			require.NoError(t, err)
			require.Len(t, requests, 1)
			err = svc.processControlAnswer(row, workerAnswer{content: response, claimToken: "claim"})
			if uncertain {
				require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
				require.Equal(t, 1, sends)
			} else {
				require.NoError(t, err)
				require.Equal(t, 2, sends)
			}
		})
	}
}

func TestDeliveredControlResponseKeepsAReissuedRequest(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "jsonrpc:1", ClaimToken: "old-claim",
		Payload: []byte(`{"id":1,"method":"item/commandExecution/requestApproval","params":{"command":"pwd"}}`),
	})
	row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	svc.sendControlResponseFn = func(string, agent.RawInput) error {
		createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "jsonrpc:1", ClaimToken: "new-claim",
			Payload: []byte(`{"id":1,"method":"item/commandExecution/requestApproval","params":{"command":"date"}}`),
		})
		return nil
	}
	err = svc.processControlAnswer(row, workerAnswer{content: []byte(`{"id":"jsonrpc:1","result":{"decision":"accept"}}`), claimToken: "old-claim"})
	require.NoError(t, err)
	request := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "jsonrpc:1")
	require.Equal(t, "new-claim", request.ClaimToken)
}

// deliverControlAnswerForTest delivers one answer as AnswerControl does after
// the provider builds it. It loads the agent row as the RPC guard does, and it
// fails the test when deliverControlAnswer refuses the call itself. It returns
// the state of the request instance and the error text that AnswerControl
// answers with.
func deliverControlAnswerForTest(t *testing.T, svc *Service, agentID, requestID string, answer workerAnswer) (leapmuxv1.ControlResponseState, string) {
	t.Helper()
	row, err := svc.Queries.GetAgentByID(t.Context(), agentID)
	require.NoError(t, err)
	state, errText, err := svc.deliverControlAnswer(row, requestID, answer)
	require.NoError(t, err)
	return state, errText
}

// processControlAnswerForTest captures bytes at the native delivery boundary.
// The caller owns the service and invokes this helper without concurrent dispatch.
func processControlAnswerForTest(svc *Service, row db.Agent, content []byte, claimToken string) ([]byte, bool, error) {
	previous := svc.sendControlResponseFn
	defer func() { svc.sendControlResponseFn = previous }()
	var received []byte
	delivered := false
	svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
		received = append([]byte(nil), answer.Data...)
		delivered = true
		return nil
	}
	err := svc.processControlAnswer(row, workerAnswer{content: content, claimToken: claimToken})
	return received, delivered, err
}

func TestExecuteControlResponseRoutesVirtualChildToRootProcess(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "root")
	root, err := svc.Queries.GetAgentByID(t.Context(), "root")
	require.NoError(t, err)
	child := createControlResponseChild(t, svc, root, "child")
	plan := pendingControlResponsePlan(t, svc, child)
	var owner string
	svc.sendControlResponseFn = func(agentID string, _ agent.RawInput) error {
		owner = agentID
		return nil
	}
	err = svc.executeControlResponse(child.ID, child, plan)
	require.NoError(t, err)
	require.Equal(t, root.ID, owner)
}

func createControlResponseChild(t *testing.T, svc *Service, parent db.Agent, id string) db.Agent {
	t.Helper()
	require.NoError(t, svc.Queries.CreateChildAgent(t.Context(), db.CreateChildAgentParams{
		ID: id, ParentAgentID: sqlString(parent.ID), ProviderChildKey: "native-" + id,
		WorkingDir: parent.WorkingDir, Title: "Child", Options: parent.Options,
		AgentProvider: parent.AgentProvider, AgentSessionID: id + "-session",
	}))
	child, err := svc.Queries.GetAgentByID(t.Context(), id)
	require.NoError(t, err)
	return child
}

func pendingControlResponsePlan(t *testing.T, svc *Service, row db.Agent) controlResponsePlan {
	t.Helper()
	payload := []byte(`{"id":1,"method":"item/commandExecution/requestApproval"}`)
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: row.ID, RequestID: "jsonrpc:1", ClaimToken: "claim", AgentSessionID: row.AgentSessionID, Payload: payload,
	})
	return controlResponsePlan{
		requestMeta: controlResponseRequestMetadata{
			RequestID: "jsonrpc:1", ClaimToken: "claim", AgentSessionID: row.AgentSessionID,
			Payload: payload, Exists: true, Loaded: true,
		},
		resolution: agent.ControlResponseResolution{Content: []byte(`{"id":"jsonrpc:1","result":{"decision":"accept"}}`)},
	}
}

func TestExecuteControlResponseWaitsForRootLifecycle(t *testing.T) {
	t.Parallel()
	for _, depth := range []int{1, 2} {
		for _, mutation := range []string{"unchanged", "retired", "replaced", "provider-changed"} {
			t.Run(fmt.Sprintf("depth=%d/%s", depth, mutation), func(t *testing.T) {
				svc, _, _ := setupTestService(t)
				createClaimTestAgent(t, svc, "root")
				root, err := svc.Queries.GetAgentByID(t.Context(), "root")
				require.NoError(t, err)
				child := root
				for index := 0; index < depth; index++ {
					child = createControlResponseChild(t, svc, child, fmt.Sprintf("child-%d", index))
				}
				plan := pendingControlResponsePlan(t, svc, child)
				var sends atomic.Int32
				delivered := make(chan string, 1)
				svc.sendControlResponseFn = func(owner string, _ agent.RawInput) error {
					sends.Add(1)
					delivered <- owner
					return nil
				}
				unlock := sync.OnceFunc(svc.Agents.LockAgent(root.ID))
				t.Cleanup(unlock)
				done := make(chan error, 1)
				var finished atomic.Bool
				go func() {
					done <- svc.executeControlResponse(child.ID, child, plan)
					finished.Store(true)
				}()
				require.Eventually(t, func() bool {
					return svc.Agents.LifecycleLockCallersForTest(root.ID) >= 2 || sends.Load() > 0 || finished.Load()
				}, 30*time.Second, 5*time.Millisecond)
				assert.Equal(t, 2, svc.Agents.LifecycleLockCallersForTest(root.ID))
				assert.Zero(t, sends.Load(), "delivery must wait for the root process lifecycle")
				switch mutation {
				case "retired":
					_, ok := svc.Output.controls.deleteBlocking(child.ID, plan.requestMeta.RequestID, plan.requestMeta.ClaimToken)
					require.True(t, ok)
				case "replaced":
					createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
						AgentID: child.ID, RequestID: plan.requestMeta.RequestID, ClaimToken: "replacement-claim",
						AgentSessionID: child.AgentSessionID, Payload: plan.requestMeta.Payload,
					})
				case "provider-changed":
					_, err := svc.DB.ExecContext(t.Context(), "UPDATE agents SET agent_provider = ? WHERE id = ?",
						leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, root.ID)
					require.NoError(t, err)
				}
				unlock()
				ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
				defer cancel()
				select {
				case err := <-done:
					switch mutation {
					case "retired":
						assert.ErrorIs(t, err, agent.ErrControlRequestNotPending)
						assert.NotErrorIs(t, err, agent.ErrControlInstanceReplaced, "a retired request has no replacement")
						assert.Zero(t, sends.Load())
					case "replaced":
						assert.ErrorIs(t, err, agent.ErrControlInstanceReplaced)
						assert.Zero(t, sends.Load())
					case "provider-changed":
						assert.ErrorContains(t, err, "different provider")
						assert.Zero(t, sends.Load())
					default:
						require.NoError(t, err)
						assert.Equal(t, int32(1), sends.Load())
						assert.Equal(t, root.ID, <-delivered)
					}
				case <-ctx.Done():
					t.Fatalf("wait for child control delivery: %v", ctx.Err())
				}
			})
		}
	}
}

func TestFinalizeControlResponseRetainsBlockingRequestOnCommitFailure(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	payload := []byte(`{"id":"req-retry","method":"item/commandExecution/requestApproval","params":{"command":"pwd"}}`)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-retry", Payload: payload}))
	stored := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "req-retry")
	response := []byte(`{"id":"req-retry","result":{"decision":"accept"}}`)
	deliveryID, err := svc.Output.claimControlResponseAnswer(db.StoreControlResponseAnswerParams{
		AgentID:         "agent-1",
		RequestID:       "req-retry",
		ClaimToken:      stored.ClaimToken,
		RequestPayload:  stored.Payload,
		ResponseContent: response,
		ResolvedContent: response,
	}, true, "")
	require.NoError(t, err)
	require.NotEmpty(t, deliveryID)
	_, err = svc.Queries.SetControlDeliveryState(t.Context(), db.SetControlDeliveryStateParams{
		ID:            deliveryID,
		State:         storedStateDelivered,
		RequiredState: storedStatePending,
	})
	require.NoError(t, err)
	answer, err := svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{
		AgentID: "agent-1", RequestID: "req-retry", ClaimToken: stored.ClaimToken,
	})
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), "CREATE TRIGGER fail_finalize_commit BEFORE UPDATE ON control_deliveries BEGIN SELECT RAISE(ABORT, 'finalize commit failed'); END")
	require.NoError(t, err)

	err = svc.finalizeControlResponse(t.Context(), answer)
	require.ErrorContains(t, err, "finalize commit failed")
	retained := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "req-retry")
	assert.Equal(t, stored.ClaimToken, retained.ClaimToken)

	_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER fail_finalize_commit")
	require.NoError(t, err)
	require.NoError(t, svc.finalizeControlResponse(t.Context(), answer))
	requireNoControlRequest(t, t.Context(), svc.Output, "agent-1", "req-retry")
}
