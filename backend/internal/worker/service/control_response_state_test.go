package service

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/db/dbtest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestControlResponseReportsDeliveryState(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name           string
		deliveryError  error
		recordingError bool
		state          leapmuxv1.ControlResponseState
	}{
		{"completed", nil, false, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED},
		{"not sent", errors.New("provider refused the response"), false, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY},
		{"uncertain", agent.ErrDeliveryUncertain, false, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN},
		{"recording failed", nil, true, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			svc, dispatcher, writer := setupTestService(t)
			createClaimTestAgent(t, svc, "agent-1")
			createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
				AgentID: "agent-1", RequestID: "jsonrpc:1", ClaimToken: "claim",
				Payload: []byte(`{"id":1,"method":"item/commandExecution/requestApproval"}`),
			})
			sends := 0
			svc.sendControlResponseFn = func(string, agent.RawInput) error { sends++; return scenario.deliveryError }
			if scenario.recordingError {
				_, err := svc.DB.ExecContext(t.Context(), fmt.Sprintf(`CREATE TRIGGER fail_control_recording BEFORE INSERT ON messages WHEN NEW.landmark_kind=%d BEGIN SELECT RAISE(ABORT, 'response storage unavailable'); END`, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE))
				require.NoError(t, err)
			}
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			state, errText, err := svc.deliverControlAnswer(row, "jsonrpc:1", workerAnswer{
				claimToken: "claim",
				content:    []byte(`{"id":"jsonrpc:1","result":{"decision":"accept"}}`),
			})
			require.NoError(t, err, "delivery outcomes must carry their typed state")
			require.Equal(t, scenario.state, state)
			require.Equal(t, scenario.deliveryError != nil || scenario.recordingError, errText != "")
			require.Equal(t, 1, sends)
			if scenario.recordingError {
				_, err := svc.DB.ExecContext(t.Context(), "DROP TRIGGER fail_control_recording")
				require.NoError(t, err)
			}
			dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceRecordControlResponseProcedure, &leapmuxv1.RecordControlResponseRequest{
				AgentId: "agent-1", RequestId: "jsonrpc:1", ClaimToken: "claim",
			}, writer)
			require.Empty(t, writer.errors)
			require.Len(t, writer.responses, 1)
			var response leapmuxv1.RecordControlResponseResponse
			require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &response))
			expected := scenario.state
			if expected == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED {
				expected = leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED
			}
			require.Equal(t, expected, response.State)
			require.Equal(t, 1, sends, "checking or recording a response must never send to the provider")
		})
	}
}

// An answer that addresses a request other than the one that the Worker read
// and the provider answered reaches no agent, and it claims neither request.
// Both requests exist, so only the refusal keeps the answer from the agent.
func TestDeliverControlAnswerRefusesAnAnswerToAnotherRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, requestID, content, want string
	}{
		{"another request", "other", `{"id":"request","result":{"decision":"accept"}}`, `the answer addresses the request "request", not "other"`},
		{"no request", "other", `{"result":{"decision":"accept"}}`, `the answer addresses the request "", not "other"`},
		{"a missing request ID", "", `{"result":{"decision":"accept"}}`, "the control request ID is missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			createClaimTestAgent(t, svc, "agent-1")
			for _, requestID := range []string{"request", "other"} {
				createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
					AgentID: "agent-1", RequestID: requestID, ClaimToken: "claim",
					Payload: []byte(`{"id":"` + requestID + `","method":"item/commandExecution/requestApproval"}`),
				})
			}
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			svc.sendControlResponseFn = func(string, agent.RawInput) error {
				t.Fatal("an answer to another request cannot reach the agent")
				return nil
			}

			state, errText, err := svc.deliverControlAnswer(row, tc.requestID, workerAnswer{claimToken: "claim", content: []byte(tc.content)})

			require.EqualError(t, err, tc.want)
			assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED, state)
			assert.Empty(t, errText)
			for _, requestID := range []string{"request", "other"} {
				pending := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", requestID)
				assert.Equal(t, "claim", pending.ClaimToken)
				_, err = svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: requestID, ClaimToken: "claim"})
				assert.ErrorIs(t, err, sql.ErrNoRows, "the refusal claims no answer for %q", requestID)
			}
		})
	}
}

// A recording addresses one request instance, so a request with no ID fails,
// and the RPC answers InvalidArgument.
func TestRecordControlResponseRefusesAMissingRequestID(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	svc.sendControlResponseFn = func(string, agent.RawInput) error {
		t.Fatal("a recording cannot send to the agent")
		return nil
	}

	response, err := svc.recordControlResponse(row, &leapmuxv1.RecordControlResponseRequest{ClaimToken: "claim"})
	require.EqualError(t, err, "the control request ID is missing")
	assert.Nil(t, response)

	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceRecordControlResponseProcedure, &leapmuxv1.RecordControlResponseRequest{
		AgentId: "agent-1", ClaimToken: "claim",
	}, writer)
	require.Len(t, writer.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), writer.errors[0].code)
	assert.Equal(t, "the control request ID is missing", writer.errors[0].message)
	assert.Empty(t, writer.responses)
}

// A recording of a request that has no saved answer only reports the state of
// the instance: READY while the instance waits, and CANCELED once the request
// is gone or another instance replaced it. It sends nothing to the agent, and
// it claims, deletes and writes nothing.
func TestRecordControlResponseOnlyReportsTheStateOfAnUnansweredRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		stored     bool
		claimToken string
		want       leapmuxv1.ControlResponseState
	}{
		{"a waiting instance", true, "claim", leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY},
		{"a replaced instance", true, "retired-claim", leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED},
		{"a gone request", false, "claim", leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			createClaimTestAgent(t, svc, "agent-1")
			if tc.stored {
				createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
					AgentID: "agent-1", RequestID: "request", ClaimToken: "claim",
					Payload: []byte(`{"id":"request","method":"item/commandExecution/requestApproval"}`),
				})
			}
			rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
			before := len(rec.snapshot())
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			svc.sendControlResponseFn = func(string, agent.RawInput) error {
				t.Fatal("a recording cannot send to the agent")
				return nil
			}

			response, err := svc.recordControlResponse(row, &leapmuxv1.RecordControlResponseRequest{RequestId: "request", ClaimToken: tc.claimToken})

			require.NoError(t, err)
			assert.Equal(t, tc.want, response.GetState())
			assert.Empty(t, response.GetError())
			requests, err := svc.Output.ListControlRequests(t.Context(), "agent-1")
			require.NoError(t, err)
			if tc.stored {
				require.Len(t, requests, 1, "a recording leaves the request open")
				assert.Equal(t, "claim", requests[0].ClaimToken)
			} else {
				assert.Empty(t, requests)
			}
			_, err = svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "request", ClaimToken: tc.claimToken})
			assert.ErrorIs(t, err, sql.ErrNoRows, "a recording claims no answer")
			messages, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: "agent-1"})
			require.NoError(t, err)
			assert.Empty(t, messages)
			var published *leapmuxv1.AgentControlsState
			require.Eventually(t, func() bool {
				for _, evt := range rec.snapshot()[before:] {
					if ctrl := evt.GetStateUpdate().GetAgentControls(); ctrl != nil && ctrl.GetAgentId() == "agent-1" {
						published = ctrl
					}
				}
				return published != nil
			}, inputQueueWait, 10*time.Millisecond)
			if tc.want == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY {
				require.Len(t, published.GetRequests(), 1, "every window learns the state of the waiting instance")
				assert.Equal(t, tc.want, published.GetRequests()[0].GetResponseState())
				assert.Equal(t, tc.claimToken, published.GetRequests()[0].GetClaimToken())
			} else {
				for _, req := range published.GetRequests() {
					assert.NotEqual(t, tc.claimToken, req.GetClaimToken(),
						"an instance that no longer waits and has no answer must not appear in published controls")
				}
			}
		})
	}
}

func TestControlRequestReplayRetainsResponseState(t *testing.T) {
	t.Parallel()
	for _, state := range []struct {
		stored leapmuxv1.ControlDeliveryState
		wire   leapmuxv1.ControlResponseState
	}{
		{storedStatePending, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING},
		{storedStateUncertain, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN},
		{storedStateDelivered, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED},
		{storedStateCompleted, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED},
	} {
		t.Run(state.wire.String(), func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			createClaimTestAgent(t, svc, "agent-1")
			payload := []byte(` {"id":9007199254740993,"method":"item/commandExecution/requestApproval"} `)
			createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
				AgentID: "agent-1", RequestID: "request", ClaimToken: "claim", Payload: payload,
			})
			err := dbtest.StoreControlResponse(t.Context(), svc.DB, db.ControlResponseAnswer{
				AgentID: "agent-1", RequestID: "request", ClaimToken: "claim", State: state.stored,
			})
			require.NoError(t, err)
			replayed, err := buildAgentControlRequest(svc.Output, agent.ProviderDefaults{}, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
				agent.ControlRequest{RequestID: "request", Payload: payload}, "claim")
			require.NoError(t, err)
			require.Equal(t, payload, replayed.Payload)
			// Stored delivery states map to public response states.
			require.Equal(t, state.wire, replayed.ResponseState)
			newRequest, err := buildAgentControlRequest(svc.Output, agent.ProviderDefaults{}, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
				agent.ControlRequest{RequestID: "request", Payload: payload}, "replacement-claim")
			require.NoError(t, err)
			require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, newRequest.ResponseState)
		})
	}
}

func TestControlResponseBroadcastsDeliveryProgress(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
	payload := []byte(`{"id":1,"method":"item/commandExecution/requestApproval"}`)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "jsonrpc:1", Payload: payload}))

	latestControl := func() *leapmuxv1.AgentControlRequest {
		var latest *leapmuxv1.AgentControlRequest
		for _, evt := range rec.snapshot() {
			ctrl := evt.GetStateUpdate().GetAgentControls()
			if ctrl == nil || ctrl.GetAgentId() != "agent-1" {
				continue
			}
			for _, req := range ctrl.GetRequests() {
				if req.GetRequestId() == "jsonrpc:1" {
					latest = req
				}
			}
		}
		return latest
	}
	var first *leapmuxv1.AgentControlRequest
	require.Eventually(t, func() bool {
		first = latestControl()
		return first != nil && first.GetResponseState() == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY
	}, inputQueueWait, 10*time.Millisecond)
	require.Equal(t, payload, first.GetPayload())

	_, err := svc.DB.ExecContext(t.Context(), fmt.Sprintf(`CREATE TRIGGER fail_control_broadcast BEFORE INSERT ON messages WHEN NEW.landmark_kind=%d BEGIN SELECT RAISE(ABORT, 'response storage unavailable'); END`, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE))
	require.NoError(t, err)
	svc.sendControlResponseFn = func(string, agent.RawInput) error {
		var pending *leapmuxv1.AgentControlRequest
		require.Eventually(t, func() bool {
			pending = latestControl()
			return pending != nil && pending.GetResponseState() == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING
		}, inputQueueWait, 10*time.Millisecond)
		require.Equal(t, payload, pending.GetPayload())
		require.Equal(t, first.GetClaimToken(), pending.GetClaimToken())
		return nil
	}
	deliverControlAnswerForTest(t, svc, "agent-1", "jsonrpc:1", workerAnswer{
		claimToken: first.GetClaimToken(),
		content:    []byte(`{"id":"jsonrpc:1","result":{"decision":"accept"}}`),
	})
	var delivered *leapmuxv1.AgentControlRequest
	require.Eventually(t, func() bool {
		delivered = latestControl()
		return delivered != nil && delivered.GetResponseState() == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED
	}, inputQueueWait, 10*time.Millisecond)
	require.Equal(t, payload, delivered.GetPayload())
	require.Equal(t, first.GetClaimToken(), delivered.GetClaimToken())
}

func TestControlResponseReplayRecoversADeletedRequest(t *testing.T) {
	t.Parallel()
	for _, replaced := range []bool{false, true} {
		t.Run(fmt.Sprint(replaced), func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			createClaimTestAgent(t, svc, "agent-1")
			payload := []byte(` {"id":1,"method":"item/commandExecution/requestApproval","params":{"command":"pwd"}} `)
			createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
				AgentID: "agent-1", RequestID: "jsonrpc:1", ClaimToken: "old", Payload: payload, SourceSeq: 23,
			})
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			_, err = svc.DB.ExecContext(t.Context(), fmt.Sprintf(`CREATE TRIGGER fail_control_replay BEFORE INSERT ON messages WHEN NEW.landmark_kind=%d BEGIN SELECT RAISE(ABORT, 'response storage unavailable'); END`, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE))
			require.NoError(t, err)
			sends := 0
			svc.sendControlResponseFn = func(string, agent.RawInput) error { sends++; return nil }
			require.Error(t, svc.processControlAnswer(row, workerAnswer{content: []byte(`{"id":"jsonrpc:1","result":{"decision":"accept"}}`), claimToken: "old"}))
			svc.Output.ClearPendingControlRequests("agent-1")
			if replaced {
				createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
					AgentID: "agent-1", RequestID: "jsonrpc:1", ClaimToken: "new", SourceSeq: 99,
					Payload: []byte(`{"id":1,"method":"item/commandExecution/requestApproval","params":{"command":"date"}}`),
				})
			}
			rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
			var recovered *leapmuxv1.AgentControlRequest
			for _, evt := range rec.snapshot() {
				ctrl := evt.GetStateUpdate().GetAgentControls()
				if ctrl == nil || ctrl.GetAgentId() != "agent-1" {
					continue
				}
				for _, request := range ctrl.GetRequests() {
					if request.GetClaimToken() == "old" {
						require.Nil(t, recovered, "a saved response needs only one recovery control")
						recovered = request
					}
				}
			}
			require.NotNil(t, recovered)
			require.Equal(t, payload, recovered.GetPayload())
			require.Equal(t, int64(23), recovered.GetSourceSeq())
			require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED, recovered.GetResponseState())

			beforeRecord := len(rec.snapshot())
			_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER fail_control_replay")
			require.NoError(t, err)
			response, err := svc.recordControlResponse(row, &leapmuxv1.RecordControlResponseRequest{
				RequestId: "jsonrpc:1", ClaimToken: "old",
			})
			require.NoError(t, err)
			require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.State)
			require.Equal(t, 1, sends)
			require.Eventually(t, func() bool {
				for _, evt := range rec.snapshot()[beforeRecord:] {
					ctrl := evt.GetStateUpdate().GetAgentControls()
					if ctrl == nil || ctrl.GetAgentId() != "agent-1" {
						continue
					}
					hasOld := false
					hasNew := false
					for _, req := range ctrl.GetRequests() {
						if req.GetClaimToken() == "old" {
							hasOld = true
						}
						if req.GetClaimToken() == "new" {
							hasNew = true
						}
					}
					if !hasOld && (!replaced || hasNew) {
						return true
					}
				}
				return false
			}, inputQueueWait, 10*time.Millisecond, "every window must remove the completed recovery control")
			if replaced {
				remaining := requireLookupControlRequest(t, t.Context(), svc.Output, "agent-1", "jsonrpc:1")
				require.Equal(t, "new", remaining.ClaimToken)
			}
		})
	}
}

// The bootstrap replay carries the non_blocking flag on both recovery paths: a
// stored request row, and a delivered answer whose request row is gone.
func TestControlRequestReplayCarriesNonBlocking(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	payload := []byte(` {"id":"question","method":"item/tool/requestUserInput"} `)
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "question-1", ClaimToken: "claim-1", Payload: payload, NonBlocking: true,
	})
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "approval-1", ClaimToken: "claim-2",
		Payload: []byte(` {"id":"approval","method":"item/commandExecution/requestApproval"} `),
	})
	require.NoError(t, dbtest.StoreControlResponse(t.Context(), svc.DB, db.ControlResponseAnswer{
		AgentID: "agent-1", RequestID: "question-2", ClaimToken: "claim-3", State: storedStateDelivered,
		RequestPayload: payload, NonBlocking: true,
	}))
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)

	replayed := map[string]*leapmuxv1.AgentControlRequest{}
	for _, evt := range rec.snapshot() {
		ctrl := evt.GetStateUpdate().GetAgentControls()
		if ctrl == nil || ctrl.GetAgentId() != "agent-1" {
			continue
		}
		for _, request := range ctrl.GetRequests() {
			replayed[request.GetRequestId()] = request
		}
	}
	require.Contains(t, replayed, "question-1")
	require.Contains(t, replayed, "question-2")
	require.Contains(t, replayed, "approval-1")
	assert.True(t, replayed["question-1"].GetNonBlocking())
	assert.True(t, replayed["question-2"].GetNonBlocking(), "the answer replay keeps the presentation of its request")
	assert.False(t, replayed["approval-1"].GetNonBlocking())
}

func TestBroadcastControlResponseStateCarriesNonBlocking(t *testing.T) {
	for _, branch := range []string{"request row", "answer row"} {
		t.Run(branch, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			createClaimTestAgent(t, svc, "agent-1")
			rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			payload := []byte(` {"id":"question","method":"item/tool/requestUserInput"} `)
			if branch == "request row" {
				createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
					AgentID: "agent-1", RequestID: "question-1", ClaimToken: "claim-1", Payload: payload, NonBlocking: true,
				})
			} else {
				require.NoError(t, dbtest.StoreControlResponse(t.Context(), svc.DB, db.ControlResponseAnswer{
					AgentID: "agent-1", RequestID: "question-1", ClaimToken: "claim-1", State: storedStateDelivered,
					RequestPayload: payload, NonBlocking: true,
				}))
			}
			before := len(rec.snapshot())

			svc.broadcastControlResponseState(row, "question-1", "claim-1")

			var published *leapmuxv1.AgentControlRequest
			require.Eventually(t, func() bool {
				for _, evt := range rec.snapshot()[before:] {
					ctrl := evt.GetStateUpdate().GetAgentControls()
					if ctrl == nil || ctrl.GetAgentId() != "agent-1" {
						continue
					}
					for _, req := range ctrl.GetRequests() {
						if req.GetRequestId() == "question-1" {
							published = req
							return true
						}
					}
				}
				return false
			}, inputQueueWait, 10*time.Millisecond)
			assert.True(t, published.GetNonBlocking(), "the state change carries the presentation of its request")
			want := leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY
			if branch == "answer row" {
				want = leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED
			}
			assert.Equal(t, want, published.GetResponseState())
		})
	}
}

func TestControlCancellationRetainsConfirmedDelivery(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "request", Payload: []byte(`{"id":1}`)}))

	var request *leapmuxv1.AgentControlRequest
	require.Eventually(t, func() bool {
		for _, evt := range rec.snapshot() {
			ctrl := evt.GetStateUpdate().GetAgentControls()
			if ctrl == nil || ctrl.GetAgentId() != "agent-1" {
				continue
			}
			for _, req := range ctrl.GetRequests() {
				if req.GetRequestId() == "request" {
					request = req
					return true
				}
			}
		}
		return false
	}, inputQueueWait, 10*time.Millisecond)

	err := dbtest.StoreControlResponse(t.Context(), svc.DB, db.ControlResponseAnswer{
		AgentID: "agent-1", RequestID: "request", ClaimToken: request.GetClaimToken(),
		State: storedStateDelivered,
	})
	require.NoError(t, err)
	beforeCancel := len(rec.snapshot())
	sink.CancelControlRequest("request")

	var afterCancel *leapmuxv1.AgentControlRequest
	require.Eventually(t, func() bool {
		for _, evt := range rec.snapshot()[beforeCancel:] {
			ctrl := evt.GetStateUpdate().GetAgentControls()
			if ctrl == nil || ctrl.GetAgentId() != "agent-1" {
				continue
			}
			for _, req := range ctrl.GetRequests() {
				if req.GetRequestId() == "request" && req.GetClaimToken() == request.GetClaimToken() {
					afterCancel = req
					return true
				}
			}
		}
		return false
	}, inputQueueWait, 10*time.Millisecond)
	require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED, afterCancel.GetResponseState())
}

func TestControlDeliveryPendingOriginClientIDAndRestartUncertain(t *testing.T) {
	t.Parallel()

	t.Run("active in RAM reports origin_client_id and empty error", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name       string
			originIn   string
			wantOrigin string
		}{
			{"explicit client id", "tab-instance-A:worker-meta", "tab-instance-A:worker-meta"},
			{"empty defaults to cli", "", defaultPeerControlOriginLabel},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				svc, _, _ := setupTestService(t)
				createClaimTestAgent(t, svc, "agent-1")
				payload := []byte(`{"id":1,"method":"item/commandExecution/requestApproval"}`)
				createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
					AgentID: "agent-1", RequestID: "jsonrpc:1", ClaimToken: "claim-1", Payload: payload,
				})
				row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
				require.NoError(t, err)
				rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)

				inFlight := make(chan struct{})
				releaseSend := make(chan struct{})
				svc.sendControlResponseFn = func(string, agent.RawInput) error {
					close(inFlight)
					<-releaseSend
					return nil
				}

				type deliverResult struct {
					state   leapmuxv1.ControlResponseState
					errText string
					err     error
				}
				done := make(chan deliverResult, 1)
				go func() {
					st, errText, deliverErr := svc.deliverControlAnswer(row, "jsonrpc:1", workerAnswer{
						claimToken:     "claim-1",
						originClientID: tc.originIn,
						content:        []byte(`{"id":"jsonrpc:1","result":{"decision":"accept"}}`),
					})
					done <- deliverResult{state: st, errText: errText, err: deliverErr}
				}()
				select {
				case <-inFlight:
				case res := <-done:
					t.Fatalf("deliverControlAnswer returned before reaching sendControlResponseFn: state=%v errText=%q err=%v", res.state, res.errText, res.err)
				}

				// PrivateEvents must surface PENDING with the active in-RAM origin_client_id.
				var pendingEvt *leapmuxv1.AgentControlRequest
				require.Eventually(t, func() bool {
					for _, evt := range rec.snapshot() {
						ctrl := evt.GetStateUpdate().GetAgentControls()
						if ctrl == nil || ctrl.GetAgentId() != "agent-1" {
							continue
						}
						for _, req := range ctrl.GetRequests() {
							if req.GetRequestId() == "jsonrpc:1" && req.GetResponseState() == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING {
								pendingEvt = req
								return true
							}
						}
					}
					return false
				}, inputQueueWait, 10*time.Millisecond)
				assert.Equal(t, tc.wantOrigin, pendingEvt.GetOriginClientId())

				// ListControlRequests agrees on PENDING + origin_client_id.
				listed, err := svc.listControlRequests(row)
				require.NoError(t, err)
				require.Len(t, listed.GetRequests(), 1)
				assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING, listed.GetRequests()[0].GetResponseState())
				assert.Equal(t, tc.wantOrigin, listed.GetRequests()[0].GetOriginClientId())

				// Recording while the delivery is still active in RAM returns PENDING with NO error.
				recordResp, err := svc.recordControlResponse(row, &leapmuxv1.RecordControlResponseRequest{
					RequestId: "jsonrpc:1", ClaimToken: "claim-1",
				})
				require.NoError(t, err)
				assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING, recordResp.GetState())
				assert.Empty(t, recordResp.GetError(), "an active in-RAM delivery must not report ErrDeliveryUncertain")

				// A peer calling AnswerControl while the delivery is still active in RAM
				// also receives PENDING with NO error.
				peerResp, err := svc.answerControl(row, &leapmuxv1.AnswerControlRequest{
					AgentId:    "agent-1",
					RequestId:  "jsonrpc:1",
					ClaimToken: "claim-1",
					ClientId:   "peer-tab:worker-meta",
					NativeResponse: &leapmuxv1.NativeControlAnswer{
						Content: []byte(`{"id":"jsonrpc:1","result":{"decision":"accept"}}`),
					},
				})
				require.NoError(t, err)
				assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING, peerResp.GetState())
				assert.Empty(t, peerResp.GetError(), "peer AnswerControl during active in-RAM delivery must not report ErrDeliveryUncertain")

				close(releaseSend)
				res := <-done
				require.NoError(t, res.err)
				assert.Empty(t, res.errText)
				assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, res.state)
			})
		}
	})

	t.Run("recovered PENDING after restart omits origin_client_id and reports ErrDeliveryUncertain", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		createClaimTestAgent(t, svc, "agent-1")
		payload := []byte(`{"id":"jsonrpc:1","method":"item/commandExecution/requestApproval"}`)
		createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
			AgentID: "agent-1", RequestID: "jsonrpc:1", ClaimToken: "claim-1", Payload: payload,
		})
		// Persist a PENDING row without any active RAM entry (the exact state after a Worker restart).
		require.NoError(t, dbtest.StoreControlResponse(t.Context(), svc.DB, db.ControlResponseAnswer{
			DeliveryID: "pre-restart-delivery",
			AgentID:    "agent-1", RequestID: "jsonrpc:1", ClaimToken: "claim-1",
			State: storedStatePending, RequestPayload: payload,
		}))
		row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
		require.NoError(t, err)

		rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
		var bootstrapped *leapmuxv1.AgentControlRequest
		for _, evt := range rec.snapshot() {
			ctrl := evt.GetStateUpdate().GetAgentControls()
			if ctrl == nil || ctrl.GetAgentId() != "agent-1" {
				continue
			}
			for _, req := range ctrl.GetRequests() {
				if req.GetRequestId() == "jsonrpc:1" {
					bootstrapped = req
				}
			}
		}
		require.NotNil(t, bootstrapped)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING, bootstrapped.GetResponseState())
		assert.Empty(t, bootstrapped.GetOriginClientId(), "a recovered PENDING row after restart has no active in-RAM origin")

		listed, err := svc.listControlRequests(row)
		require.NoError(t, err)
		require.Len(t, listed.GetRequests(), 1)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING, listed.GetRequests()[0].GetResponseState())
		assert.Empty(t, listed.GetRequests()[0].GetOriginClientId())

		recordResp, err := svc.recordControlResponse(row, &leapmuxv1.RecordControlResponseRequest{
			RequestId: "jsonrpc:1", ClaimToken: "claim-1",
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING, recordResp.GetState())
		assert.Contains(t, recordResp.GetError(), agent.ErrDeliveryUncertain.Error(),
			"a recovered PENDING row after restart must surface ErrDeliveryUncertain")
	})
}

func TestControlInlinePayloadTruncationAndListControlRequestsDeliveredFallback(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	createClaimTestAgent(t, svc, "agent-1")

	largeCommand := strings.Repeat("x", maxInlineControlPayloadBytes+4096)
	largeLivePayload := []byte(fmt.Sprintf(`{"id":"large-live","method":"item/commandExecution/requestApproval","params":{"command":"echo %s"}}`, largeCommand))
	largeDeliveredPayload := []byte(fmt.Sprintf(`{"id":"large-delivered","method":"item/commandExecution/requestApproval","params":{"command":"printf %s"}}`, largeCommand))
	require.Greater(t, len(largeLivePayload), maxInlineControlPayloadBytes)
	require.Greater(t, len(largeDeliveredPayload), maxInlineControlPayloadBytes)

	// 1. Live request > 64 KiB.
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "large-live", ClaimToken: "claim-live", Payload: largeLivePayload,
	})
	// 2. Unfinalized DELIVERED answer > 64 KiB whose control_requests row is gone.
	require.NoError(t, dbtest.StoreControlResponse(t.Context(), svc.DB, db.ControlResponseAnswer{
		AgentID: "agent-1", RequestID: "large-delivered", ClaimToken: "claim-delivered",
		State: storedStateDelivered, RequestPayload: largeDeliveredPayload,
	}))
	// 3. Gone PENDING and UNCERTAIN answer rows must never be resurrected.
	require.NoError(t, dbtest.StoreControlResponse(t.Context(), svc.DB, db.ControlResponseAnswer{
		AgentID: "agent-1", RequestID: "gone-pending", ClaimToken: "claim-pending",
		State: storedStatePending, RequestPayload: []byte(`{"id":"gone-pending","method":"item/commandExecution/requestApproval"}`),
	}))
	require.NoError(t, dbtest.StoreControlResponse(t.Context(), svc.DB, db.ControlResponseAnswer{
		AgentID: "agent-1", RequestID: "gone-uncertain", ClaimToken: "claim-uncertain",
		State: storedStateUncertain, RequestPayload: []byte(`{"id":"gone-uncertain","method":"item/commandExecution/requestApproval"}`),
	}))

	// PrivateEvents caps inline raw payload at 64 KiB (payload_truncated=true) while
	// still populating the parsed ControlPrompt.
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
	byID := map[string]*leapmuxv1.AgentControlRequest{}
	for _, evt := range rec.snapshot() {
		ctrl := evt.GetStateUpdate().GetAgentControls()
		if ctrl == nil || ctrl.GetAgentId() != "agent-1" {
			continue
		}
		for _, req := range ctrl.GetRequests() {
			byID[req.GetRequestId()] = req
		}
	}
	require.Len(t, byID, 2)
	require.Contains(t, byID, "large-live")
	require.Contains(t, byID, "large-delivered")
	assert.NotContains(t, byID, "gone-pending")
	assert.NotContains(t, byID, "gone-uncertain")
	for _, id := range []string{"large-live", "large-delivered"} {
		req := byID[id]
		assert.True(t, req.GetPayloadTruncated(), "%s should be truncated inline on PrivateEvents", id)
		assert.Empty(t, req.GetPayload(), "%s inline raw payload must be omitted when truncated", id)
		assert.NotNil(t, req.GetPrompt(), "%s parsed ControlPrompt must still be populated", id)
	}
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, byID["large-live"].GetResponseState())
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED, byID["large-delivered"].GetResponseState())

	// ListControlRequests serves full untruncated payload bytes for both live requests
	// and unfinalized DELIVERED rows (and still omits gone PENDING/UNCERTAIN rows).
	row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	listed, err := svc.listControlRequests(row)
	require.NoError(t, err)
	listedByID := map[string]*leapmuxv1.AgentControlRequest{}
	for _, req := range listed.GetRequests() {
		listedByID[req.GetRequestId()] = req
	}
	require.Len(t, listedByID, 2)
	require.Contains(t, listedByID, "large-live")
	require.Contains(t, listedByID, "large-delivered")
	assert.NotContains(t, listedByID, "gone-pending")
	assert.NotContains(t, listedByID, "gone-uncertain")
	assert.False(t, listedByID["large-live"].GetPayloadTruncated())
	assert.Equal(t, largeLivePayload, listedByID["large-live"].GetPayload())
	assert.NotNil(t, listedByID["large-live"].GetPrompt())
	assert.False(t, listedByID["large-delivered"].GetPayloadTruncated())
	assert.Equal(t, largeDeliveredPayload, listedByID["large-delivered"].GetPayload())
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED, listedByID["large-delivered"].GetResponseState())
	assert.NotNil(t, listedByID["large-delivered"].GetPrompt())
}

func TestControlDelivery_ConcurrentMultiAgentRaceSafety(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	const agentCount = 8
	rows := make([]db.Agent, agentCount)
	for i := range agentCount {
		agentID := fmt.Sprintf("agent-conc-%d", i)
		createClaimTestAgent(t, svc, agentID)
		createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
			AgentID:    agentID,
			RequestID:  fmt.Sprintf("jsonrpc:%d", i),
			ClaimToken: fmt.Sprintf("claim-%d", i),
			Payload:    []byte(fmt.Sprintf(`{"id":%d,"method":"item/commandExecution/requestApproval"}`, i)),
		})
		row, err := svc.Queries.GetAgentByID(t.Context(), agentID)
		require.NoError(t, err)
		rows[i] = row
	}

	inFlight := make(chan string, agentCount)
	releaseAll := make(chan struct{})
	svc.sendControlResponseFn = func(agentID string, _ agent.RawInput) error {
		inFlight <- agentID
		<-releaseAll
		return nil
	}

	type result struct {
		agentID string
		state   leapmuxv1.ControlResponseState
		errText string
		err     error
	}
	results := make(chan result, agentCount)
	var wg sync.WaitGroup
	for i := range agentCount {
		row := rows[i]
		reqID := fmt.Sprintf("jsonrpc:%d", i)
		claim := fmt.Sprintf("claim-%d", i)
		origin := fmt.Sprintf("tab-%d:worker-meta", i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, errText, err := svc.deliverControlAnswer(row, reqID, workerAnswer{
				claimToken:     claim,
				originClientID: origin,
				content:        []byte(fmt.Sprintf(`{"id":%q,"result":{"decision":"accept"}}`, reqID)),
			})
			results <- result{agentID: row.ID, state: st, errText: errText, err: err}
		}()
	}

	// Wait for all agents to enter sendControlResponseFn concurrently.
	for range agentCount {
		select {
		case <-inFlight:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for concurrent multi-agent deliveries to enter sendControlResponseFn")
		}
	}

	// Concurrently inspect state from peer AnswerControl, RecordControlResponse, and ListControlRequests.
	var peerWG sync.WaitGroup
	for i := range agentCount {
		row := rows[i]
		reqID := fmt.Sprintf("jsonrpc:%d", i)
		claim := fmt.Sprintf("claim-%d", i)
		wantOrigin := fmt.Sprintf("tab-%d:worker-meta", i)
		peerWG.Add(3)
		go func() {
			defer peerWG.Done()
			resp, err := svc.answerControl(row, &leapmuxv1.AnswerControlRequest{
				AgentId:        row.ID,
				RequestId:      reqID,
				ClaimToken:     claim,
				ClientId:       "peer:worker-meta",
				NativeResponse: &leapmuxv1.NativeControlAnswer{Content: []byte(`{"result":{"decision":"accept"}}`)},
			})
			assert.NoError(t, err)
			assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING, resp.GetState())
			assert.Empty(t, resp.GetError())
		}()
		go func() {
			defer peerWG.Done()
			resp, err := svc.recordControlResponse(row, &leapmuxv1.RecordControlResponseRequest{
				RequestId: reqID, ClaimToken: claim,
			})
			assert.NoError(t, err)
			assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING, resp.GetState())
			assert.Empty(t, resp.GetError())
		}()
		go func() {
			defer peerWG.Done()
			listed, err := svc.listControlRequests(row)
			assert.NoError(t, err)
			if len(listed.GetRequests()) == 1 {
				assert.Equal(t, wantOrigin, listed.GetRequests()[0].GetOriginClientId())
			}
		}()
	}
	peerWG.Wait()

	close(releaseAll)
	wg.Wait()
	close(results)

	for res := range results {
		require.NoErrorf(t, res.err, "agent %s delivery failed", res.agentID)
		assert.Emptyf(t, res.errText, "agent %s unexpected error text", res.agentID)
		assert.Equalf(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, res.state, "agent %s state", res.agentID)
	}

	svc.activeControlDeliveriesMu.Lock()
	assert.Empty(t, svc.activeControlDeliveries, "all active control deliveries must be cleaned up after completion")
	svc.activeControlDeliveriesMu.Unlock()
}
