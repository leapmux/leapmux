package claudetest

import (
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStartEchoAcceptsRawServiceFramesWithoutNativeRequests(t *testing.T) {
	running, err := StartEcho(t.Context(), agent.Options{AgentID: "echo", WorkingDir: t.TempDir()}, agent.NewProviderServices(&agenttest.ControlSink{}))
	require.NoError(t, err)
	t.Cleanup(func() {
		running.Stop()
		_ = running.Wait()
	})
	frame := []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"service-request","response":{"behavior":"allow"}}}`)
	require.NoError(t, running.SendRawInput(agent.RawInput{Data: frame}))
	running.Stop()
	require.ErrorContains(t, running.SendRawInput(agent.RawInput{Data: frame}), "stopped")
}

func TestStartEchoReturnsRawFramesWhileTheProcessStaysOpen(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	running, err := StartEcho(t.Context(), agent.Options{AgentID: "echo", WorkingDir: t.TempDir()}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	t.Cleanup(func() { running.Stop(); _ = running.Wait() })
	goals, ok := running.(agent.GoalCapable)
	require.True(t, ok)
	assert.Empty(t, goals.SupportedGoalActions())
	require.NoError(t, running.SendRawInput(agent.RawInput{Data: []byte("{\"type\":\"system\",\"subtype\":\"init\",\"slash_commands\":[\"goal\"]}\n")}))
	require.Eventually(t, func() bool {
		return len(goals.SupportedGoalActions()) != 0
	}, 30*time.Second, time.Millisecond)
	assert.Equal(t, []agent.GoalAction{agent.GoalActionSet, agent.GoalActionClear}, goals.SupportedGoalActions())
	assert.False(t, running.IsStopped())
}

func TestStartEchoWithGoalCommandAdvertisesBeforeReturning(t *testing.T) {
	t.Parallel()
	running, err := StartEchoWithGoalCommand(t.Context(), agent.Options{AgentID: "goal-echo", WorkingDir: t.TempDir()}, agent.NewProviderServices(&agenttest.Sink{}))
	require.NoError(t, err)
	t.Cleanup(func() { running.Stop(); _ = running.Wait() })
	goals, ok := running.(agent.GoalCapable)
	require.True(t, ok)
	assert.Equal(t, []agent.GoalAction{agent.GoalActionSet, agent.GoalActionClear}, goals.SupportedGoalActions())
	running.HandleOutput([]byte(`{"type":"system","subtype":"commands_changed","commands":[]}`))
	assert.Empty(t, goals.SupportedGoalActions(), "later output still controls the advertised capability")
}

func TestStartEchoWithGoalCommandRejectsAMissingWorkingDirectory(t *testing.T) {
	t.Parallel()
	running, err := StartEchoWithGoalCommand(t.Context(), agent.Options{AgentID: "missing-directory", WorkingDir: filepath.Join(t.TempDir(), "missing")}, agent.NewProviderServices(&agenttest.Sink{}))
	require.Error(t, err)
	assert.Nil(t, running)
}

func TestStartSilentDrainsItsInputAndAnswersNothing(t *testing.T) {
	t.Parallel()
	running, err := StartSilent(t.Context(), agent.Options{AgentID: "silent", WorkingDir: t.TempDir()}, agent.NewProviderServices(&agenttest.Sink{}))
	require.NoError(t, err)
	t.Cleanup(func() { running.Stop(); _ = running.Wait() })
	// The init frame makes an echoing process advertise /goal. It is larger than a pipe buffer, so the write ends only
	// when the process reads it.
	frame := `{"type":"system","subtype":"init","slash_commands":["goal"],"padding":"` + strings.Repeat("x", 1<<20) + `"}`
	require.NoError(t, running.SendRawInput(agent.RawInput{Data: []byte(frame)}))
	running.Stop()
	_ = running.Wait()
	goals, ok := running.(agent.GoalCapable)
	require.True(t, ok)
	assert.Empty(t, goals.SupportedGoalActions())
}

func TestRunMockProcess(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		role           mockProcessRole
		stdin          io.Reader
		code           int
		stdout, stderr string
	}{
		"echo":         {role: echoProcess, stdin: strings.NewReader("one\ntwo"), stdout: "one\ntwo"},
		"echo nothing": {role: echoProcess, stdin: strings.NewReader("")},
		"silent":       {role: silentProcess, stdin: strings.NewReader("one\ntwo")},
		"unknown":      {role: "other", stdin: strings.NewReader("one"), code: 2, stderr: "unknown mock process \"other\"\n"},
		"read failure": {role: echoProcess, stdin: iotest.ErrReader(errors.New("the input broke")), code: 1, stderr: "the input broke\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr strings.Builder
			assert.Equal(t, tc.code, runMockProcess(tc.role, tc.stdin, &stdout, &stderr))
			assert.Equal(t, tc.stdout, stdout.String())
			assert.Equal(t, tc.stderr, stderr.String())
		})
	}
}
