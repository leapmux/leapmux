package commandcode

import (
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	for _, observed := range []string{"expected", "other", ""} {
		t.Run("observed "+observed, func(t *testing.T) {
			t.Parallel()
			var a *Agent
			var sink *agenttest.Sink
			a, sink = agentWithPeerSink(t, func(method string, _ json.RawMessage) agenttest.RPCReply {
				require.Equal(t, methodInitialize, method)
				feedEvent(t, a, map[string]any{"type": "text_delta", "delta": "first"})
				feedEvent(t, a, map[string]any{"type": "text_delta", "delta": "second"})
				require.Empty(t, sink.ProgressUpdates())
				return agenttest.RPCReply{Result: json.RawMessage(`{"protocolVersion":1,"session":{"id":"` + observed + `","model":"native/model","permissionMode":"plan"}}`)}
			})
			a.sessionID = ""
			var proof *agent.ResumeOutput
			proofs := 0
			proof = agent.NewResumeOutput("expected", "expected", func(agent.ResumeProof) error {
				require.Empty(t, sink.ProgressUpdates())
				require.Empty(t, a.generation.ScopeIDs())
				proofs++
				return proof.CommitIfPending(func() error { return nil })
			}, nil)
			a.resumeFrames = providerkit.NewResumeFrames(proof)
			err := a.initializeSession(agent.Options{Session: agent.ResumeSession("expected"), ResumeOutput: proof})
			if observed != "expected" {
				require.Error(t, err)
				assert.Empty(t, a.sessionID)
				a.resumeFrames.Discard()
				a.resumeFrames.Release()
				assert.Empty(t, sink.ProgressUpdates())
				assert.Empty(t, a.generation.ScopeIDs())
				assert.Zero(t, proofs)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 1, proofs)
			a.resumeFrames.Release()
			assert.Equal(t, []agent.ProgressUpdate{
				agent.ModelTextProgress("text", "first"),
				agent.ModelTextProgress("text", "second"),
			}, sink.ProgressUpdates())
			kind, text, open := a.generation.ScopeSnapshot("text")
			require.True(t, open)
			assert.Equal(t, agent.AssembledMessageKindText, kind)
			assert.Equal(t, "firstsecond", text)
		})
	}
}

func TestResumeReaderEOFUsesCommittedVerdict(t *testing.T) {
	t.Parallel()
	for _, proofFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("proof first=%v", proofFirst), func(t *testing.T) {
			t.Parallel()
			a, sink := testAgent(t)
			a.sessionID = ""
			stdout, peer := io.Pipe()
			defer func() { _ = peer.Close() }()
			defer func() { _ = stdout.Close() }()
			request := make(chan int64, 1)
			stdin := agenttest.NopStdin(agenttest.WriterFunc(func(raw []byte) (int, error) {
				var line providerkit.ParsedLine
				if err := json.Unmarshal(raw, &line); err != nil {
					return 0, err
				}
				id, _ := line.IDInt64()
				request <- id
				return len(raw), nil
			}))
			a.JSONRPCProcess = providerkit.JSONRPCProcess{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
				Cmd: &exec.Cmd{}, Ctx: t.Context(), Stdin: stdin,
			})}
			a.outputDone = make(chan struct{})
			verifying := make(chan struct{})
			resume := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(resume) })
			defer unblock()
			var proof *agent.ResumeOutput
			proof = agent.NewResumeOutput("expected", "expected", func(agent.ResumeProof) error {
				commit := func() error { return proof.CommitIfPending(func() error { return nil }) }
				if proofFirst {
					err := commit()
					close(verifying)
					<-resume
					return err
				}
				close(verifying)
				<-resume
				return commit()
			}, nil)
			a.resumeFrames = providerkit.NewResumeFrames(proof)
			go a.readOutputLoop(stdout)
			initialized := make(chan error, 1)
			go func() {
				initialized <- a.initializeSession(agent.Options{Session: agent.ResumeSession("expected"), ResumeOutput: proof})
			}()
			id := testutil.Receive(t, request, "initialize request")
			const staged = `{"method":"future/event"}`
			_, err := fmt.Fprintf(peer, "%s\n"+`{"id":%d,"result":{"protocolVersion":1,"session":{"id":"expected","model":"native/model","permissionMode":"plan"}}}`+"\n", staged, id)
			require.NoError(t, err)
			testutil.Receive(t, verifying, "the matching response reached verification")
			require.NoError(t, peer.Close())
			testutil.Receive(t, a.ProcessDone(), "Command Code reader recorded exit")
			assert.Empty(t, sink.Messages())
			if proofFirst {
				select {
				case <-a.outputDone:
					t.Error("the reader finalized the stream before the admitted drain")
				default:
				}
			}
			unblock()
			err = testutil.Receive(t, initialized, "startup completion")
			testutil.Receive(t, a.outputDone, "the reader finalized the stream")
			if proofFirst {
				require.NoError(t, err)
				require.True(t, proof.OutputAdmitted())
				messages := sink.Messages()
				require.Len(t, messages, 1)
				assert.Equal(t, []byte(staged), messages[0].Content)
			} else {
				assert.ErrorIs(t, err, agent.ErrResumeUnverified)
				assert.False(t, proof.OutputAdmitted())
				assert.Empty(t, sink.Messages(), "an unverified reader cannot release its staged output after exit")
			}
		})
	}
}
