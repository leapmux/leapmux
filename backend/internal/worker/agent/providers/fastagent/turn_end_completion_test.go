package fastagent

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/require"
)

func newTurnEndFastagentAgent(t *testing.T) (*Agent, *rootTurnObserver, func()) {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	a := &Agent{home: home, workingDir: cwd, nativeCommands: true, bypassPermissions: true}
	var exitOnce func()
	stdin := agenttest.OnCloseStdin(io.Discard, func() { exitOnce() })
	a.AttachPeerForTest(ctx, cancel, stdin, "test-agent", "session-1")
	exitOnce = sync.OnceFunc(a.SimulateExitForTest)

	observer := &rootTurnObserver{Sink: &agenttest.Sink{}, ended: make(chan struct{})}
	observer.UpdateSessionID("session-1")
	services := agent.NewOrderedProviderServices(observer.OutputQueue(), agent.NewProviderServices(observer))
	a.SetSinkForTest(services)
	*a.HooksForTest() = a.hooks("", services)
	a.ObserveCurrentMode("agent")
	a.WireTurnActiveForTest()
	require.NoError(t, a.initializeRootArchive(false))
	return a, observer, exitOnce
}

func waitFastagentTurnSettled(t *testing.T, a *Agent, observer *rootTurnObserver) {
	t.Helper()
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	select {
	case <-observer.ended:
	case <-ctx.Done():
		t.Fatal("Fast Agent root turn did not finish publishing")
	}
	a.rootArchiveWG.Wait()
	require.NoError(t, observer.OutputQueue().Flush())
}

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				a, observer, _ := newTurnEndFastagentAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "Done."))
				directory := writeFastagentRootArchive(t, a.home, "session-1", a.workingDir, nil)
				history := `{"messages":[{"role":"user","content":[{"type":"text","text":"hello"}]},{"role":"assistant","content":[{"type":"text","text":"Done."}],"stop_reason":"endTurn"}]}`
				require.NoError(t, os.WriteFile(filepath.Join(directory, "history_agent.json"), []byte(history), 0o600))
				a.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"end_turn"}`)}),
				))
				waitFastagentTurnSettled(t, a, observer)
				return observer.Sink
			},
		},
		{
			Name: "interrupted",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				a, observer, _ := newTurnEndFastagentAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "Partial."))
				a.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"cancelled"}`)}),
				))
				waitFastagentTurnSettled(t, a, observer)
				return observer.Sink
			},
		},
		{
			Name:           "failed",
			Want:           "",
			WantAgentError: true,
			Run: func(t *testing.T) *agenttest.Sink {
				a, observer, _ := newTurnEndFastagentAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"prompt failed"}`)}),
				))
				waitFastagentTurnSettled(t, a, observer)
				return observer.Sink
			},
		},
		{
			Name:           "process-exit",
			Want:           "",
			WantAgentError: true,
			Run: func(t *testing.T) *agenttest.Sink {
				a, observer, exit := newTurnEndFastagentAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(acptest.SessionUpdate(t, "session-1", json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"tool-exit","title":"bash","kind":"execute","status":"in_progress"}`)))
				a.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "partial answer"))
				exit()
				require.NoError(t, a.Wait())
				require.NoError(t, a.Wait())
				require.NoError(t, observer.OutputQueue().Flush())
				return observer.Sink
			},
		},
		{
			Name: "process-stop",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				a, observer, _ := newTurnEndFastagentAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(acptest.SessionUpdate(t, "session-1", json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"tool-stop","title":"bash","kind":"execute","status":"in_progress"}`)))
				a.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "partial answer"))
				stopDone := make(chan struct{})
				waitDone := make(chan error, 1)
				go func() {
					a.Stop()
					close(stopDone)
				}()
				go func() {
					waitDone <- a.Wait()
				}()
				ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
				defer cancel()
				select {
				case <-stopDone:
				case <-ctx.Done():
					t.Fatal("Fast Agent Stop did not finish")
				}
				select {
				case err := <-waitDone:
					require.NoError(t, err)
				case <-ctx.Done():
					t.Fatal("Fast Agent Wait did not finish")
				}
				require.NoError(t, observer.OutputQueue().Flush())
				return observer.Sink
			},
		},
		{
			Name: "process-exit-after-completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				a, observer, exit := newTurnEndFastagentAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "Done."))
				directory := writeFastagentRootArchive(t, a.home, "session-1", a.workingDir, nil)
				history := `{"messages":[{"role":"user","content":[{"type":"text","text":"hello"}]},{"role":"assistant","content":[{"type":"text","text":"Done."}],"stop_reason":"endTurn"}]}`
				require.NoError(t, os.WriteFile(filepath.Join(directory, "history_agent.json"), []byte(history), 0o600))
				a.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"end_turn"}`)}),
				))
				waitFastagentTurnSettled(t, a, observer)
				exit()
				require.NoError(t, a.Wait())
				require.NoError(t, observer.OutputQueue().Flush())
				return observer.Sink
			},
		},
	})
}
