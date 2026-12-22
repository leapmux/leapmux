package opencode

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNativeCompactionAdmission(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"accepted", "rejected", "uncertain admitted", "uncertain absent", "finished before receipt", "new activity before rejection"} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			var runtime *openCodeSessionRuntime
			var submissions, recoveries atomic.Int32
			var inputID atomic.Value
			rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/session/ses_1/compact":
					submissions.Add(1)
					var body openCodeCompactionRequest
					if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					assert.Equal(t, "queue", body.Delivery)
					assert.NotEmpty(t, body.ID)
					inputID.Store(body.ID)
					switch outcome {
					case "rejected", "new activity before rejection":
						if outcome == "new activity before rejection" {
							runtime.setNativeActivity(true, false)
						}
						w.WriteHeader(http.StatusConflict)
					case "uncertain admitted", "uncertain absent":
						w.WriteHeader(http.StatusInternalServerError)
					default:
						if outcome == "finished before receipt" {
							runtime.setNativeActivity(false, false)
						}
						_, err := fmt.Fprintf(w, `{"data":{"id":%q,"sessionID":"ses_1","type":"compaction"}}`, body.ID)
						assert.NoError(t, err)
					}
				case "/api/session/ses_1/inbox":
					if outcome == "uncertain admitted" {
						_, err := fmt.Fprintf(w, `{"data":[{"id":%q,"sessionID":"ses_1","type":"compaction"}]}`, inputID.Load())
						assert.NoError(t, err)
					} else {
						_, _ = w.Write([]byte(`{"data":[]}`))
					}
				case "/api/session/ses_1/message":
					_, _ = w.Write([]byte(`{"data":[],"cursor":{}}`))
				default:
					t.Errorf("unexpected compaction request: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			runtime = inputRuntime(t, rpc, &agenttest.Sink{})
			runtime.requestRecovery = func() { recoveries.Add(1) }
			err := runtime.compactNativeContext()
			switch outcome {
			case "rejected", "new activity before rejection":
				require.Error(t, err)
				assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain)
			case "uncertain absent":
				require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
			default:
				require.NoError(t, err)
			}
			assert.EqualValues(t, 1, submissions.Load(), "compaction admission must not resubmit an uncertain request")
			expectedRecoveries := int32(0)
			if outcome == "uncertain admitted" || outcome == "uncertain absent" {
				expectedRecoveries = 1
			}
			assert.Equal(t, expectedRecoveries, recoveries.Load())
			expectedActive := outcome != "rejected" && outcome != "finished before receipt"
			expectedSteerable := outcome == "new activity before rejection"
			assert.Equal(t, agent.TurnState{Active: expectedActive, Steerable: expectedSteerable}, runtime.PublishTurnActive())
			if outcome == "accepted" {
				assert.ErrorIs(t, runtime.compactNativeContext(), agent.ErrAgentBusy)
				assert.EqualValues(t, 1, submissions.Load())
			}
		})
	}
}

func TestNativeCompactionRefusesRetiredOwnership(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	runtime := inputRuntime(t, rpc, &agenttest.Sink{})
	runtime.claimTurnSequence = func() uint64 { return 0 }
	assert.ErrorIs(t, runtime.compactNativeContext(), agent.ErrInputSessionChanged)
	assert.Zero(t, calls.Load())
}

// The input queue and the chat read a running compaction from the session info,
// so OpenCode must state it there, for a manual and for an automatic one.
func TestNativeCompactionPublishesItsLiveState(t *testing.T) {
	t.Parallel()
	started := func(reason string) map[string]any {
		return map[string]any{"sessionID": "ses_1", "messageID": "msg_1", "reason": reason}
	}
	for _, tc := range []struct {
		name, trigger, end string
		data               map[string]any
	}{
		{"manual and completed", "manual", "session.compaction.ended", map[string]any{"sessionID": "ses_1", "messageID": "msg_1", "reason": "manual"}},
		{"automatic and failed", "auto", "session.compaction.failed", map[string]any{"sessionID": "ses_1", "messageID": "msg_1", "reason": "auto"}},
		{"no end before the turn ends", "auto", "session.execution.succeeded", map[string]any{"sessionID": "ses_1"}},
		{"no trigger", "", "session.compaction.ended", map[string]any{"sessionID": "ses_1", "messageID": "msg_1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rpc := openCodeTestRPC(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
			a, sink := assemblyAgent(t, rpc)
			a.root.setNativeActivity(true, false)
			live := map[string]any{}
			if tc.trigger != "" {
				live[contracts.CompactionFieldTrigger] = tc.trigger
			}
			require.NoError(t, a.acceptNativeEvent(t.Context(), assemblyEvent(t, "session.compaction.started", started(tc.trigger))))
			assert.Equal(t, []any{live}, sink.SessionInfoValues(contracts.SessionInfoKeyCompaction))
			require.NoError(t, a.acceptNativeEvent(t.Context(), assemblyEvent(t, tc.end, tc.data)))
			assert.Equal(t, []any{live, nil}, sink.SessionInfoValues(contracts.SessionInfoKeyCompaction))
		})
	}

	t.Run("an end without a start", func(t *testing.T) {
		t.Parallel()
		rpc := openCodeTestRPC(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
		a, sink := assemblyAgent(t, rpc)
		require.NoError(t, a.acceptNativeEvent(t.Context(), assemblyEvent(t, "session.compaction.ended", map[string]any{"sessionID": "ses_1", "messageID": "msg_1"})))
		assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyCompaction))
	})
}
