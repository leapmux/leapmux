package qoder

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	const id = "opened-session"
	for _, tc := range []struct {
		name, selected, failure string
		before                  []string
		initFrame               string
		valid                   bool
	}{
		{name: "matching reply", selected: id, valid: true},
		{name: "foreign init during initialize", selected: id, valid: true, initFrame: `{"type":"system","subtype":"init","session_id":"foreign"}`},
		{name: "foreign reply", selected: "other"},
		{name: "missing reply identity", selected: id, failure: "missing session"},
		{name: "foreign init before reply", selected: id, before: []string{
			`{"type":"system","subtype":"init","session_id":"foreign"}`,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newGoalAgent(t)
			a.sessionID = ""
			a.opts.Session = agent.ResumeSession(tc.selected)
			a.opts.WorkingDir = "/work"
			var proof *agent.ResumeOutput
			proof = agent.NewResumeOutput(tc.selected, tc.selected, func(agent.ResumeProof) error {
				assert.Empty(t, sink.PersistedNotifications())
				return proof.CommitIfPending(func() error { return nil })
			}, nil)
			a.opts.ResumeOutput, a.resumeOutput = proof, proof
			a.resumeFrames = providerkit.NewResumeFrames(proof)
			early := []string{`{"type":"system","subtype":"hook_diagnostics","text":"staged notice"}`}
			peer := &daemonHandshakeStdin{agent: a, failure: tc.failure, initFrame: tc.initFrame, beforeOpen: append(early, tc.before...), directories: `{"directories":["/work"]}`}
			a.SetStdinForTest(peer)
			err := a.openDaemonSession([]string{"--resume", tc.selected})
			if !tc.valid {
				require.Error(t, err)
				assert.Empty(t, a.nativeSessionID())
				a.resumeFrames.Discard()
				a.resumeFrames.Release()
				assert.Empty(t, sink.PersistedNotifications())
				assert.Empty(t, sink.BackgroundTasks())
				return
			}
			require.NoError(t, err)
			assert.True(t, proof.OutputAdmitted())
			assert.NotContains(t, sink.SessionIDs(), "foreign")
			assert.JSONEq(t, `"opened-session"`, string(peer.frames[len(peer.frames)-1]["session_id"]))
			assert.Equal(t, id, a.nativeSessionID())
			a.finishStartup()
			a.HandleOutput([]byte(`{"type":"system","subtype":"init","session_id":"new-session"}`))
			assert.Equal(t, "new-session", a.nativeSessionID())
			require.Len(t, sink.PersistedNotifications(), 1)
			assert.Contains(t, string(sink.PersistedNotifications()[0].Content), "staged notice")
		})
	}
}

func TestManualResumeIdentityAdjacentInit(t *testing.T) {
	t.Parallel()
	const id = "opened-session"
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^$")
	require.NoError(t, cmd.Start())
	a, sink, _ := newGoalAgent(t)
	a.Process = providerkit.NewProcessFrom(providerkit.ProcessConfig{
		AgentID: "qoder-resume", ProviderName: "qoder", Ctx: t.Context(), Cmd: cmd,
	})
	a.opts.Session = agent.ResumeSession(id)
	a.opts.WorkingDir = "/work"
	a.sessionID = ""
	stdout, peer := io.Pipe()
	a.outputDone = make(chan struct{})
	defer func() { _ = peer.Close(); testutil.Receive(t, a.outputDone, "Qoder reader exit") }()
	write := func(raw []byte) {
		_, err := peer.Write(append(raw, '\n'))
		require.NoError(t, err)
	}
	a.resumeOutput = agent.NewResumeOutput(id, id, func(agent.ResumeProof) error {
		if err := a.resumeOutput.CommitIfPending(func() error { return nil }); err != nil {
			return err
		}
		// This reader has received the open reply, but the startup FIFO still
		// owns its next record. Use a matched reply to observe that boundary.
		ch, unregister, err := a.controls.Register("marker")
		require.NoError(t, err)
		defer unregister()
		write([]byte(`{"type":"system","subtype":"init","session_id":"foreign"}`))
		write([]byte(`{"type":"control_response","response":{"subtype":"success","request_id":"marker","response":{}}}`))
		testutil.Receive(t, ch, "reply behind the adjacent init")
		return nil
	}, nil)
	a.opts.ResumeOutput = a.resumeOutput
	a.resumeFrames = providerkit.NewResumeFrames(a.resumeOutput)
	a.SetStdinForTest(&daemonHandshakeStdin{agent: a, directories: `{"directories":["/work"]}`, output: write})
	go a.readOutputLoop(bufio.NewScanner(stdout))
	require.NoError(t, a.openDaemonSession([]string{"--resume", id}))
	assert.Equal(t, id, a.nativeSessionID())
	assert.NotContains(t, sink.SessionIDs(), "foreign")
}
