package deepseekharness

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func newTurnEndProcessAgent(t *testing.T) (*Agent, *agenttest.Sink, io.WriteCloser) {
	t.Helper()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	done := make(chan struct{})
	stdin := agenttest.OnCloseStdin(io.Discard, sync.OnceFunc(func() { close(done) }))
	ctx, cancel := context.WithCancel(context.Background())
	a.Process = providerkit.NewProcessFrom(providerkit.ProcessConfig{
		AgentID:      "deepseek-turn-end",
		ProviderName: "dsh",
		Ctx:          ctx,
		Cancel:       cancel,
		Stdin:        stdin,
		ProcessDone:  done,
	})
	t.Cleanup(func() {
		a.Stop()
		cancel()
	})
	return a, sink, stdin
}

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newOfflineAgent(t, sink)
				a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"turn/start","seq":1,"time":1000,"data":{"turn":1}}}}`))
				a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"assistant/message","seq":2,"time":1500,"data":{"message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}}}}`))
				a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"turn/end","seq":3,"time":2000,"data":{"turn":1,"reason":{"kind":"completed"}}}}}`))
				return sink
			},
		},
		{
			Name: "interrupted",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newOfflineAgent(t, sink)
				a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"turn/start","seq":1,"time":1000,"data":{"turn":1}}}}`))
				a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"turn/end","seq":2,"time":2000,"data":{"turn":1,"reason":{"kind":"interrupted"}}}}}`))
				return sink
			},
		},
		{
			Name: "failed",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newOfflineAgent(t, sink)
				a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"turn/start","seq":1,"time":1000,"data":{"turn":1}}}}`))
				a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"turn/end","seq":2,"time":2000,"data":{"turn":1,"reason":{"kind":"error","error":{"message":"provider error"}}}}}}`))
				return sink
			},
		},
		{
			Name:           "process-exit",
			Want:           agent.MessageCompletionError,
			WantAgentError: true,
			Run: func(t *testing.T) *agenttest.Sink {
				dropStream := make(chan struct{})
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					conn, err := websocket.Accept(w, r, nil)
					if err != nil {
						return
					}
					defer func() { _ = conn.CloseNow() }()
					if _, _, err := conn.Read(r.Context()); err != nil {
						return
					}
					frames := []string{
						`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"turn/start","seq":1,"time":1000,"data":{"turn":1}}}}`,
						`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"tool/call","seq":2,"time":1100,"data":{"turn":1,"callId":"call-1","name":"bash","arguments":"{}"}}}}`,
					}
					for _, frame := range frames {
						if err := conn.Write(r.Context(), websocket.MessageText, []byte(frame)); err != nil {
							return
						}
					}
					select {
					case <-dropStream:
					case <-r.Context().Done():
					}
				}))
				t.Cleanup(server.Close)

				endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
				require.NoError(t, err)
				t.Cleanup(endpoint.Close)

				a, sink, _ := newTurnEndProcessAgent(t)
				a.rpc = remoteRPC{endpoint: endpoint}
				require.NoError(t, a.openConnection(a.Context()))
				require.Eventually(t, func() bool {
					return sink.MessageCount() >= 1
				}, 30*time.Second, 2*time.Millisecond, "the open tool call must be recorded before the stream drops")

				close(dropStream)
				_ = a.Wait()
				_ = a.Wait()
				return sink
			},
		},
		{
			Name: "process-exit-after-completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, stdin := newTurnEndProcessAgent(t)
				a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"turn/start","seq":1,"time":1000,"data":{"turn":1}}}}`))
				a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"assistant/message","seq":2,"time":1500,"data":{"message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}}}}`))
				a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"turn/end","seq":3,"time":2000,"data":{"turn":1,"reason":{"kind":"completed"}}}}}`))
				_ = stdin.Close()
				_ = a.Wait()
				return sink
			},
		},
		{
			Name:           "process-stop-stream-error",
			Want:           agent.MessageCompletionInterrupted,
			WantAgentError: true,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newTurnEndProcessAgent(t)
				a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"turn/start","seq":1,"time":1000,"data":{"turn":1}}}}`))
				a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"tool/call","seq":2,"time":1100,"data":{"turn":1,"callId":"call-1","name":"bash","arguments":"{}"}}}}`))
				a.NoteIntentionalStop()
				a.HandleOutput([]byte(`{"type":"error","streamId":"root","error":{"code":"internal","message":"stream interrupted"}}`))
				a.Stop()
				_ = a.Wait()
				return sink
			},
		},
	})
}

func TestDeepSeekHarnessStreamFailureWhileIdleWritesNoTurnEnd(t *testing.T) {
	t.Parallel()
	a, sink, _ := newTurnEndProcessAgent(t)
	a.reportStreamFailure(errors.New("connection dropped while idle"))
	a.Stop()
	_ = a.Wait()

	for _, msg := range sink.Messages() {
		assert.False(t, msg.TurnEnd, "stream failure while idle must write no turn-end row")
	}
	assert.Empty(t, sink.RefusedTurnEnds())
	assert.NotEmpty(t, agenttest.AgentErrorTexts(sink.LeapMuxNotifications()))
}

func TestDeepSeekHarnessStreamFailureWhileDiscardingWritesNoTurnEnd(t *testing.T) {
	t.Parallel()
	a, sink, _ := newTurnEndProcessAgent(t)
	a.HandleOutput([]byte(`{"type":"item","streamId":"root","value":{"type":"event","event":{"type":"turn/start","seq":1,"time":1000,"data":{"turn":1}}}}`))
	a.DiscardOutput()
	a.reportStreamFailure(errors.New("connection dropped while discarding"))
	a.Stop()
	_ = a.Wait()

	for _, msg := range sink.Messages() {
		assert.False(t, msg.TurnEnd, "stream failure while discarding must write no turn-end row")
	}
}
