//go:build unix

package claude

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	agentapi "github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHelperProcess is a test helper that acts as a mock Claude process.
// It reads stdin lines and echoes them back as NDJSON output.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}

	// Simple echo: read stdin lines and write them to stdout.
	buf := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			break
		}
		_, _ = os.Stdout.Write(buf[:n])
	}
	os.Exit(0)
}

// TestHelperProcessControlResponder is a test helper that acts as a
// control-protocol mock. For each control_request line on stdin it emits a
// canned control_response determined by the LEAPMUX_TEST_CONTROL_SCRIPT env
// var, a "|"-separated list where each entry is:
//
//	success           — emit a success control_response
//	error:<text>      — emit an error control_response with the given text
//	skip              — ignore the request (simulate a timeout / no reply)
//
// Each incoming control_request body is appended to
// LEAPMUX_TEST_CONTROL_LOG (if set) as one JSON line, in the order
// received. Non-control lines on stdin are ignored.
func TestHelperProcessControlResponder(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS_RESPONDER") != "1" {
		return
	}

	scriptRaw := os.Getenv("LEAPMUX_TEST_CONTROL_SCRIPT")
	var script []string
	if scriptRaw != "" {
		script = strings.Split(scriptRaw, "|")
	}

	var logFile *os.File
	if p := os.Getenv("LEAPMUX_TEST_CONTROL_LOG"); p != "" {
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			logFile = f
			defer func() { _ = f.Close() }()
		}
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
	idx := 0
	for scanner.Scan() {
		var env struct {
			Type      string          `json:"type"`
			RequestID string          `json:"request_id"`
			Request   json.RawMessage `json:"request"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &env); err != nil {
			continue
		}
		if env.Type != "control_request" {
			continue
		}
		if logFile != nil {
			_, _ = logFile.Write(env.Request)
			_, _ = logFile.WriteString("\n")
			_ = logFile.Sync()
		}

		var action string
		if idx < len(script) {
			action = script[idx]
		}
		idx++

		switch {
		case action == "success":
			resp := map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "success",
					"request_id": env.RequestID,
					"response":   map[string]any{},
				},
			}
			b, _ := json.Marshal(resp)
			fmt.Println(string(b))
		case strings.HasPrefix(action, "error:"):
			resp := map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "error",
					"request_id": env.RequestID,
					"error":      strings.TrimPrefix(action, "error:"),
				},
			}
			b, _ := json.Marshal(resp)
			fmt.Println(string(b))
		case action == "skip":
			// no response — the waiter will time out.
		}
	}
	os.Exit(0)
}

// mockStartWithResponder spawns TestHelperProcessControlResponder as the
// child process and wires it up as an Agent. script is forwarded
// as LEAPMUX_TEST_CONTROL_SCRIPT; logPath (optional) as
// LEAPMUX_TEST_CONTROL_LOG.
func mockStartWithResponder(ctx context.Context, opts agentapi.Options, sink agentapi.ProviderServices, script, logPath string) (*Agent, error) {
	env := []string{
		"GO_WANT_HELPER_PROCESS_RESPONDER=1",
		"LEAPMUX_TEST_CONTROL_SCRIPT=" + script,
	}
	if logPath != "" {
		env = append(env, "LEAPMUX_TEST_CONTROL_LOG="+logPath)
	}
	return spawnMockClaudeAgent(ctx, "TestHelperProcessControlResponder", env, opts, sink)
}

// mockStart spawns a test helper process instead of the real claude binary.
func mockStart(ctx context.Context, opts agentapi.Options, sink agentapi.ProviderServices) (*Agent, error) {
	return spawnMockClaudeAgent(ctx, "TestHelperProcess", []string{"GO_WANT_HELPER_PROCESS=1"}, opts, sink)
}

func TestAgent_StartAndStop(t *testing.T) {
	ctx := context.Background()
	sink := &agenttest.Sink{}

	agent, err := mockStart(ctx, agentapi.Options{
		AgentID:    "test-workspace",
		Options:    map[string]string{agentapi.OptionIDModel: "test"},
		WorkingDir: t.TempDir(),
	}, agentapi.NewProviderServices(sink))
	require.NoError(t, err, "mockStart")

	// Send a valid assistant NDJSON message that HandleOutput will persist.
	require.NoError(t, agent.SendRawInput(agentapi.RawInput{Data: []byte(`{"type":"assistant","message":{"role":"assistant","content":"hi"}}` + "\n")}), "SendRawInput")

	// Wait for the message to be processed by HandleOutput and persisted via the sink.
	testutil.AssertEventually(t, func() bool {
		return sink.MessageCount() > 0
	}, "expected at least one persisted message")

	// Stop the agent.
	agent.Stop()

	if err := agent.Wait(); err != nil {
		// Context cancellation causes a non-nil exit error; that's expected.
		t.Logf("agent exited with: %v (expected)", err)
	}

	// Verify double-stop is safe.
	agent.Stop()
}

func TestAgent_SendInputAfterStop(t *testing.T) {
	ctx := context.Background()

	agent, err := mockStart(ctx, agentapi.Options{
		AgentID:    "test-workspace-2",
		Options:    map[string]string{agentapi.OptionIDModel: "test"},
		WorkingDir: t.TempDir(),
	}, agenttest.Nop())
	require.NoError(t, err, "mockStart")

	agent.Stop()
	_ = agent.Wait()

	assert.Error(t, agenttest.SendInput(agent, "should fail", nil), "expected error sending input after stop")
}

func TestAgent_AgentID(t *testing.T) {
	ctx := context.Background()

	agent, err := mockStart(ctx, agentapi.Options{
		AgentID:    "my-agent",
		Options:    map[string]string{agentapi.OptionIDModel: "test"},
		WorkingDir: t.TempDir(),
	}, agenttest.Nop())
	require.NoError(t, err, "mockStart")
	defer agent.Stop()

	assert.Equal(t, "my-agent", agent.AgentID())
}

func TestAgent_WorkingDir(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	// Create a marker file in the temp dir.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "marker.txt"), []byte("ok"), 0o644))

	agent, err := mockStart(ctx, agentapi.Options{
		AgentID:    "wd-test",
		Options:    map[string]string{agentapi.OptionIDModel: "test"},
		WorkingDir: dir,
	}, agenttest.Nop())
	require.NoError(t, err, "mockStart")
	defer func() {
		agent.Stop()
		_ = agent.Wait()
	}()

	// The process started in dir — this is verified by the mock starting successfully.
	assert.Equal(t, dir, agent.workingDir)
}

// TestHelperProcessWithInit is a test helper that acts as a mock Claude process
// that outputs an init message with a session_id on startup, then echoes stdin.
func TestHelperProcessWithInit(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS_WITH_INIT") != "1" {
		return
	}

	// Write init message immediately.
	fmt.Println(`{"type":"system","subtype":"init","session_id":"test-session-abc123"}`)
	_ = os.Stdout.Sync()

	// Then echo stdin.
	buf := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			break
		}
		_, _ = os.Stdout.Write(buf[:n])
	}
	os.Exit(0)
}

// mockStartWithInit spawns a test helper process that outputs an init line
// with a session_id, simulating real Claude Code behavior.
func mockStartWithInit(ctx context.Context, opts agentapi.Options, sink agentapi.ProviderServices) (*Agent, error) {
	return spawnMockClaudeAgent(ctx, "TestHelperProcessWithInit",
		[]string{"GO_WANT_HELPER_PROCESS_WITH_INIT=1"}, opts, sink)
}

// TestAgent_InitMessageFlowsThrough verifies that the init message with
// session_id is processed by HandleOutput and forwarded to the sink.
func TestAgent_InitMessageFlowsThrough(t *testing.T) {
	ctx := context.Background()
	sink := &agenttest.Sink{}

	agent, err := mockStartWithInit(ctx, agentapi.Options{
		AgentID:    "init-test",
		Options:    map[string]string{agentapi.OptionIDModel: "test"},
		WorkingDir: t.TempDir(),
	}, agentapi.NewProviderServices(sink))
	require.NoError(t, err, "mockStartWithInit")
	defer func() {
		agent.Stop()
		_ = agent.Wait()
	}()

	// The init message should trigger UpdateSessionID on the sink.
	testutil.AssertEventually(t, func() bool {
		return sink.SessionIDCount() >= 1
	}, "expected init message to trigger UpdateSessionID")

	assert.Equal(t, "test-session-abc123", sink.LastSessionID(),
		"session ID should match the init message")

	// Send additional input (an assistant message) and verify it flows through too.
	require.NoError(t, agent.SendRawInput(agentapi.RawInput{Data: []byte(`{"type":"assistant","message":{"role":"assistant","content":"reply"}}` + "\n")}))
	testutil.AssertEventually(t, func() bool {
		return sink.MessageCount() >= 1
	}, "expected additional output after input")
}

// TestAgent_ToolUseCountSurvivesToolResult verifies that the turn tool use
// counter is not reset by tool_result (user) messages, only by user text echoes.
func TestAgent_ToolUseCountSurvivesToolResult(t *testing.T) {
	ctx := context.Background()
	sink := &agenttest.Sink{}

	agent, err := mockStartWithInit(ctx, agentapi.Options{
		AgentID:    "tool-count-test",
		Options:    map[string]string{agentapi.OptionIDModel: "test"},
		WorkingDir: t.TempDir(),
	}, agentapi.NewProviderServices(sink))
	require.NoError(t, err, "mockStartWithInit")
	defer func() {
		agent.Stop()
		_ = agent.Wait()
	}()

	// Wait for init to be processed.
	testutil.AssertEventually(t, func() bool {
		return sink.SessionIDCount() >= 1
	}, "expected init message")

	// 1. User text echo — resets counter to 0.
	userEcho := `{"type":"user","message":{"role":"user","content":"Run pwd"}}` + "\n"
	require.NoError(t, agent.SendRawInput(agentapi.RawInput{Data: []byte(userEcho)}))
	time.Sleep(50 * time.Millisecond)

	// 2. Assistant with tool_use — counter should become 1.
	assistantToolUse := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"pwd"}}]},"session_id":"test-session","uuid":"uuid1"}` + "\n"
	require.NoError(t, agent.SendRawInput(agentapi.RawInput{Data: []byte(assistantToolUse)}))
	time.Sleep(50 * time.Millisecond)

	// 3. Tool result (user type, array content) — should NOT reset counter.
	toolResult := `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"/home/user"}]}}` + "\n"
	require.NoError(t, agent.SendRawInput(agentapi.RawInput{Data: []byte(toolResult)}))
	time.Sleep(50 * time.Millisecond)

	// 4. Assistant with text (no tool_use) — counter stays 1.
	assistantText := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"The current directory is /home/user"}]},"session_id":"test-session","uuid":"uuid2"}` + "\n"
	require.NoError(t, agent.SendRawInput(agentapi.RawInput{Data: []byte(assistantText)}))
	time.Sleep(50 * time.Millisecond)

	// 5. The result keeps its original bytes and stores the tool count separately.
	resultMsg := `{"type":"result","subtype":"turn_end"}` + "\n"
	require.NoError(t, agent.SendRawInput(agentapi.RawInput{Data: []byte(resultMsg)}))

	testutil.AssertEventually(t, func() bool {
		msgs := sink.Messages()
		for _, m := range msgs {
			if m.TurnEnd {
				return true
			}
		}
		return false
	}, "expected result message to be persisted")

	// Find the result and verify its separate tool count.
	msgs := sink.Messages()
	var resultContent []byte
	var resultMetadata []byte
	for _, m := range msgs {
		if m.TurnEnd {
			resultContent = m.Content
			resultMetadata = m.Metadata
		}
	}
	require.NotNil(t, resultContent, "result message should exist")
	assert.Equal(t, strings.TrimSuffix(resultMsg, "\n"), string(resultContent))

	var enriched map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(resultMetadata, &enriched))
	numToolUsesRaw, ok := enriched["num_tool_uses"]
	require.True(t, ok, "metadata must contain the tool count")

	var numToolUses int
	require.NoError(t, json.Unmarshal(numToolUsesRaw, &numToolUses))
	assert.Equal(t, 1, numToolUses, "num_tool_uses should be 1 (tool_result should not reset the counter)")
}

// TestAgent_SpanTypeSetOnToolUseAndResult verifies that span_type is set
// to the tool name for both tool_use (assistant) and tool_result (user) messages.
func TestAgent_SpanTypeSetOnToolUseAndResult(t *testing.T) {
	ctx := context.Background()
	sink := &agenttest.Sink{}

	agent, err := mockStartWithInit(ctx, agentapi.Options{
		AgentID:    "span-type-test",
		Options:    map[string]string{agentapi.OptionIDModel: "test"},
		WorkingDir: t.TempDir(),
	}, agentapi.NewProviderServices(sink))
	require.NoError(t, err, "mockStartWithInit")
	defer func() {
		agent.Stop()
		_ = agent.Wait()
	}()

	// Wait for init to be processed.
	testutil.AssertEventually(t, func() bool {
		return sink.SessionIDCount() >= 1
	}, "expected init message")

	initialCount := sink.MessageCount()

	// Send a tool_use (assistant) message with tool name "Grep".
	toolUseMsg := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_test123","name":"Grep","input":{"pattern":"foo"}}]},"session_id":"test-session","uuid":"uuid1"}` + "\n"
	require.NoError(t, agent.SendRawInput(agentapi.RawInput{Data: []byte(toolUseMsg)}))

	testutil.AssertEventually(t, func() bool {
		return sink.MessageCount() > initialCount
	}, "expected tool_use message to be persisted")

	msgs := sink.Messages()
	toolUse := msgs[len(msgs)-1]
	assert.Equal(t, "toolu_test123", toolUse.SpanID, "tool_use span ID")
	assert.Equal(t, "Grep", toolUse.SpanType, "tool_use span type should be the tool name")

	// Send a tool_result (user) message referencing the same tool_use_id.
	toolResultMsg := `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_test123","content":"Found 3 files"}]},"session_id":"test-session","uuid":"uuid2","tool_use_result":{"mode":"files_with_matches","filenames":["a.go","b.go","c.go"],"numFiles":3}}` + "\n"
	require.NoError(t, agent.SendRawInput(agentapi.RawInput{Data: []byte(toolResultMsg)}))

	testutil.AssertEventually(t, func() bool {
		return sink.MessageCount() > initialCount+1
	}, "expected tool_result message to be persisted")

	msgs = sink.Messages()
	toolResult := msgs[len(msgs)-1]
	assert.Equal(t, "toolu_test123", toolResult.SpanID, "tool_result span ID")
	assert.Equal(t, "Grep", toolResult.SpanType, "tool_result span type should match the tool_use")
}

// TestAgent_ParallelToolUseClosesAllSpans verifies that when a user message
// contains multiple tool_result blocks (parallel tool calls), all corresponding
// spans are closed — not just the first one.
func TestAgent_ParallelToolUseClosesAllSpans(t *testing.T) {
	ctx := context.Background()
	sink := &agenttest.Sink{}

	agent, err := mockStartWithInit(ctx, agentapi.Options{
		AgentID:    "parallel-span-test",
		Options:    map[string]string{agentapi.OptionIDModel: "test"},
		WorkingDir: t.TempDir(),
	}, agentapi.NewProviderServices(sink))
	require.NoError(t, err, "mockStartWithInit")
	defer func() {
		agent.Stop()
		_ = agent.Wait()
	}()

	testutil.AssertEventually(t, func() bool {
		return sink.SessionIDCount() >= 1
	}, "expected init message")

	// Assistant calls two tools in parallel.
	toolUseMsg := `{"type":"assistant","message":{"role":"assistant","content":[` +
		`{"type":"tool_use","id":"toolu_A","name":"Grep","input":{"pattern":"foo"}},` +
		`{"type":"tool_use","id":"toolu_B","name":"Bash","input":{"command":"ls"}}` +
		`]},"session_id":"test-session","uuid":"uuid1"}` + "\n"
	require.NoError(t, agent.SendRawInput(agentapi.RawInput{Data: []byte(toolUseMsg)}))

	testutil.AssertEventually(t, func() bool {
		return len(sink.OpenSpans()) >= 2
	}, "expected both spans to be opened")

	assert.ElementsMatch(t, []string{"toolu_A", "toolu_B"}, []string{sink.OpenSpans()[0].SpanID, sink.OpenSpans()[1].SpanID})
	assert.Equal(t, "Grep", sink.GetSpanType("toolu_A"))
	assert.Equal(t, "Bash", sink.GetSpanType("toolu_B"))

	// Single user message with two tool_result blocks.
	toolResultMsg := `{"type":"user","message":{"role":"user","content":[` +
		`{"type":"tool_result","tool_use_id":"toolu_A","content":"match found"},` +
		`{"type":"tool_result","tool_use_id":"toolu_B","content":"file list"}` +
		`]},"session_id":"test-session","uuid":"uuid2"}` + "\n"
	require.NoError(t, agent.SendRawInput(agentapi.RawInput{Data: []byte(toolResultMsg)}))

	testutil.AssertEventually(t, func() bool {
		return sink.ClosedSpanCount() >= 2
	}, "expected both spans to be closed")

	assert.ElementsMatch(t, []string{"toolu_A", "toolu_B"}, sink.ClosedSpans())
}

func TestAgent_ParallelToolResultMarksLaterSelfDisplayingControlResponse(t *testing.T) {
	ctx := context.Background()
	sink := &agenttest.Sink{}

	agent, err := mockStartWithInit(ctx, agentapi.Options{
		AgentID:    "parallel-control-response-test",
		Options:    map[string]string{agentapi.OptionIDModel: "test"},
		WorkingDir: t.TempDir(),
	}, agentapi.NewProviderServices(sink))
	require.NoError(t, err, "mockStartWithInit")
	defer func() {
		agent.Stop()
		_ = agent.Wait()
	}()

	testutil.AssertEventually(t, func() bool {
		return sink.SessionIDCount() >= 1
	}, "expected init message")

	toolUseMsg := `{"type":"assistant","message":{"role":"assistant","content":[` +
		`{"type":"tool_use","id":"toolu_A","name":"Bash","input":{"command":"ls"}},` +
		`{"type":"tool_use","id":"toolu_B","name":"AskUserQuestion","input":{"question":"Proceed?"}}` +
		`]},"session_id":"test-session","uuid":"uuid1"}` + "\n"
	require.NoError(t, agent.SendRawInput(agentapi.RawInput{Data: []byte(toolUseMsg)}))

	testutil.AssertEventually(t, func() bool {
		return len(sink.OpenSpans()) >= 2
	}, "expected both spans to be opened")

	toolResultMsg := `{"type":"user","message":{"role":"user","content":[` +
		`{"type":"tool_result","tool_use_id":"toolu_A","content":"file list"},` +
		`{"type":"tool_result","tool_use_id":"toolu_B","content":"Yes, continue."}` +
		`]},"session_id":"test-session","uuid":"uuid2"}` + "\n"
	messageCountBeforeResult := len(sink.Messages())
	require.NoError(t, agent.SendRawInput(agentapi.RawInput{Data: []byte(toolResultMsg)}))

	testutil.AssertEventually(t, func() bool {
		msgs := sink.Messages()
		return len(msgs) > messageCountBeforeResult && msgs[len(msgs)-1].SpanID == "toolu_A"
	}, "expected persisted user envelope")

	msgs := sink.Messages()
	toolResult := msgs[len(msgs)-1]
	assert.Equal(t, "toolu_A", toolResult.SpanID, "span metadata still anchors the row on the first result")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, toolResult.LandmarkKind,
		"a later self-displaying control result in the same user envelope must still carry the control-response landmark")
}

// TestHelperProcessEarlyExit is a test helper that writes an error to stderr
// and exits immediately, simulating Claude Code detecting CLAUDECODE env var.
func TestHelperProcessEarlyExit(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS_EARLY_EXIT") != "1" {
		return
	}
	fmt.Fprintln(os.Stderr, "Error: Claude Code cannot be launched inside another Claude Code session")
	os.Exit(1)
}

// TestHelperProcessUnresponsive is a test helper that reads stdin but never
// produces any output, simulating a hung agent.
func TestHelperProcessUnresponsive(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS_UNRESPONSIVE") != "1" {
		return
	}
	// Read stdin forever but never write anything.
	buf := make([]byte, 4096)
	for {
		_, err := os.Stdin.Read(buf)
		if err != nil {
			break
		}
	}
	os.Exit(0)
}

func TestAgent_StartTimeoutCleansUpProcess(t *testing.T) {
	ctx := context.Background()

	// Use mock infra to test the timeout path: a process that reads stdin
	// but never writes a control_response, causing the handshake to timeout.
	startUnresponsive := func(ctx context.Context, opts agentapi.Options, sink agentapi.ProviderServices) (*Agent, error) {
		ctx2, cancel := context.WithCancel(ctx)

		cmd := exec.CommandContext(ctx2, os.Args[0], "-test.run=TestHelperProcessUnresponsive", "--")
		cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS_UNRESPONSIVE=1")
		cmd.Dir = opts.WorkingDir

		stdin, err := cmd.StdinPipe()
		if err != nil {
			cancel()
			return nil, err
		}

		stdout, err := cmd.StdoutPipe()
		if err != nil {
			cancel()
			return nil, err
		}

		cmd.Stderr = nil

		a := &Agent{
			Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
				AgentID:     opts.AgentID,
				Cmd:         cmd,
				Stdin:       stdin,
				Ctx:         ctx2,
				Cancel:      cancel,
				ProcessDone: make(chan struct{}),
				StderrDone:  make(chan struct{}),
			}),
			model:      opts.Model(),
			workingDir: opts.WorkingDir,
			sink:       sink,
		}
		a.SkipStderr()

		if err := cmd.Start(); err != nil {
			cancel()
			return nil, err
		}

		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
		a.startOutputReader(scanner)

		// Replicate the startup handshake from Start().
		mode := cmp.Or(opts.PermissionMode(), contracts.ClaudeModeDefault)
		body := fmt.Sprintf(`{"subtype":"set_permission_mode","mode":%q}`, mode)
		response, err := a.sendControlAndWait(ctx2, body, opts.EffectiveStartupTimeout())
		if err != nil {
			a.Stop()
			_ = a.Wait()
			return nil, err
		}
		a.confirmedPermissionMode = response.Mode

		return a, nil
	}

	agent, err := startUnresponsive(ctx, agentapi.Options{
		AgentID:        "timeout-test-mock",
		Options:        map[string]string{agentapi.OptionIDModel: "test"},
		WorkingDir:     t.TempDir(),
		StartupTimeout: 200 * time.Millisecond,
	}, agenttest.Nop())

	assert.Nil(t, agent, "agent should be nil on timeout")
	require.Error(t, err, "expected timeout error")
	assert.Contains(t, err.Error(), "timeout", "error should mention timeout")
}

func TestAgent_EarlyExitDetected(t *testing.T) {
	ctx := context.Background()

	// Spawn a process that writes to stderr and exits immediately,
	// simulating Claude Code rejecting a nested session.
	startEarlyExit := func(ctx context.Context, opts agentapi.Options, sink agentapi.ProviderServices) (*Agent, error) {
		ctx2, cancel := context.WithCancel(ctx)

		cmd := exec.CommandContext(ctx2, os.Args[0], "-test.run=TestHelperProcessEarlyExit", "--")
		cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS_EARLY_EXIT=1")
		cmd.Dir = opts.WorkingDir

		stdin, err := cmd.StdinPipe()
		if err != nil {
			cancel()
			return nil, err
		}

		stdout, err := cmd.StdoutPipe()
		if err != nil {
			cancel()
			return nil, err
		}

		a := &Agent{
			Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
				AgentID:     opts.AgentID,
				Cmd:         cmd,
				Stdin:       stdin,
				Ctx:         ctx2,
				Cancel:      cancel,
				ProcessDone: make(chan struct{}),
				StderrDone:  make(chan struct{}),
			}),
			model:      opts.Model(),
			workingDir: opts.WorkingDir,
			sink:       sink,
		}
		cmd.Stderr = a.StderrWriterForTest()
		a.SkipStderr() // stderr is captured synchronously via cmd.Stderr

		if err := cmd.Start(); err != nil {
			cancel()
			return nil, err
		}

		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
		a.startOutputReader(scanner)

		cleanup := func() {
			a.Stop()
			_ = a.Wait()
		}

		// Attempt the initialize handshake — should detect early exit.
		if _, err := a.sendControlAndWait(ctx2, `{"subtype":"initialize"}`, opts.EffectiveStartupTimeout()); err != nil {
			cleanup()
			return nil, a.FormatStartupError("initialize", err)
		}

		return a, nil
	}

	// Named so the assertion below can be expressed as a fraction of the very
	// timeout it must not reach, rather than as a literal that drifts if this
	// one is retuned.
	const startupTimeout = 30 * time.Second

	start := time.Now()
	agent, err := startEarlyExit(ctx, agentapi.Options{
		AgentID:        "early-exit-test",
		Options:        map[string]string{agentapi.OptionIDModel: "test"},
		WorkingDir:     t.TempDir(),
		StartupTimeout: startupTimeout,
	}, agenttest.Nop())
	elapsed := time.Since(start)

	assert.Nil(t, agent, "agent should be nil on early exit")
	require.Error(t, err, "expected error from early exit")
	assert.Contains(t, err.Error(), "agent process exited with code",
		"error should include the exit code")
	assert.Contains(t, err.Error(), "cannot be launched inside another Claude Code session",
		"error should include the stderr message from the crashed process")
	// Detection must not wait out the startup timeout. Expressed as a fraction
	// OF that timeout, so the two outcomes stay far apart by construction: a
	// crashed process is reaped in milliseconds, and the timeout path cannot
	// finish under 30s. A free-standing 2s literal against a 5s timeout left
	// only a 3s margin and would silently narrow if the timeout were lowered.
	assert.Less(t, elapsed, startupTimeout/3,
		"should detect early exit quickly, not wait for the full startup timeout")
}

// TestHelperProcessWithPreamble is a test helper that outputs preamble lines
// to both stdout and stderr, then a delimiter on stdout, then NDJSON.
func TestHelperProcessWithPreamble(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS_PREAMBLE") != "1" {
		return
	}

	delimiter := os.Getenv("GO_PREAMBLE_DELIMITER")

	// Output preamble to stdout.
	_, _ = fmt.Fprintln(os.Stdout, "Welcome to my shell")
	_, _ = fmt.Fprintln(os.Stdout, "Loading .zshrc ...")

	// Output preamble to stderr.
	_, _ = fmt.Fprintln(os.Stderr, "stderr preamble line 1")
	_, _ = fmt.Fprintln(os.Stderr, "stderr preamble line 2")

	// Output delimiter on stdout.
	_, _ = fmt.Fprintln(os.Stdout, delimiter)

	// Then echo stdin as NDJSON.
	buf := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			break
		}
		_, _ = os.Stdout.Write(buf[:n])
	}
	os.Exit(0)
}

func TestAgent_PreambleSkipping(t *testing.T) {
	ctx := context.Background()

	delimiter := "__LEAPMUX_READY_testdelimiter__"
	sink := &agenttest.Sink{}

	// Start process with preamble.
	ctx2, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx2, os.Args[0], "-test.run=TestHelperProcessWithPreamble", "--")
	cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS_PREAMBLE=1", "GO_PREAMBLE_DELIMITER="+delimiter)
	cmd.Dir = t.TempDir()

	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	stderrPipe, err := cmd.StderrPipe()
	require.NoError(t, err)

	stderrDone := make(chan struct{})
	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
			AgentID:           "preamble-test",
			Cmd:               cmd,
			Stdin:             stdin,
			Ctx:               ctx2,
			Cancel:            cancel,
			ProcessDone:       make(chan struct{}),
			StderrDone:        stderrDone,
			PreambleDelimiter: delimiter,
			PreambleMeta:      make(map[string]string),
		}),
		model:      "test",
		workingDir: t.TempDir(),
		sink:       agentapi.NewProviderServices(sink),
	}

	require.NoError(t, cmd.Start())

	// Drain stderr in background. The drain closes stderrDone when the pipe ends.
	a.DrainStderr(stderrPipe)

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
	a.startOutputReader(scanner)

	// Send a valid assistant NDJSON message to trigger output after delimiter.
	require.NoError(t, a.SendRawInput(agentapi.RawInput{Data: []byte(`{"type":"assistant","message":{"role":"assistant","content":"hello"}}` + "\n")}))

	// Wait for output to arrive via the sink.
	testutil.AssertEventually(t, func() bool {
		return sink.MessageCount() > 0
	}, "expected output after preamble")

	// Verify preamble was captured.
	preamble := a.PreambleOutput()
	assert.Contains(t, preamble, "Welcome to my shell")
	assert.Contains(t, preamble, "Loading .zshrc ...")

	// Verify stderr was captured.
	testutil.AssertEventually(t, func() bool {
		return strings.Contains(a.Stderr(), "stderr preamble line 1")
	}, "expected stderr to be captured")

	a.Stop()
	_ = a.Wait()
}

// TestHelperProcessWithPreambleMeta is a test helper that outputs metadata lines,
// preamble, delimiter, then echoes stdin.
func TestHelperProcessWithPreambleMeta(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS_PREAMBLE_META") != "1" {
		return
	}

	delimiter := os.Getenv("GO_PREAMBLE_DELIMITER")
	metaPrefix := os.Getenv("GO_META_PREFIX")

	// Output preamble
	_, _ = fmt.Fprintln(os.Stdout, "shell preamble line")
	// Output metadata line
	_, _ = fmt.Fprintln(os.Stdout, metaPrefix+"can_change_model_and_effort=false")
	// Output delimiter
	_, _ = fmt.Fprintln(os.Stdout, delimiter)

	// Echo stdin
	buf := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			break
		}
		_, _ = os.Stdout.Write(buf[:n])
	}
	os.Exit(0)
}

func TestAgent_PreambleMetaParsing(t *testing.T) {
	ctx := context.Background()

	delimiter := "__LEAPMUX_READY_testmeta__"
	metaPrefix := "__LEAPMUX_META_testmeta__ "
	sink := &agenttest.Sink{}

	ctx2, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx2, os.Args[0], "-test.run=TestHelperProcessWithPreambleMeta", "--")
	cmd.Env = append(os.Environ(),
		"GO_WANT_HELPER_PROCESS_PREAMBLE_META=1",
		"GO_PREAMBLE_DELIMITER="+delimiter,
		"GO_META_PREFIX="+metaPrefix,
	)
	cmd.Dir = t.TempDir()

	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)

	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
			AgentID:            "meta-test",
			Cmd:                cmd,
			Stdin:              stdin,
			Ctx:                ctx2,
			Cancel:             cancel,
			ProcessDone:        make(chan struct{}),
			StderrDone:         make(chan struct{}),
			PreambleDelimiter:  delimiter,
			PreambleMetaPrefix: metaPrefix,
			PreambleMeta:       make(map[string]string),
		}),
		model:      "test",
		workingDir: t.TempDir(),
		sink:       agentapi.NewProviderServices(sink),
	}
	a.SkipStderr()

	require.NoError(t, cmd.Start())

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
	a.startOutputReader(scanner)

	// Send a valid assistant NDJSON message to trigger post-preamble output.
	require.NoError(t, a.SendRawInput(agentapi.RawInput{Data: []byte(`{"type":"assistant","message":{"role":"assistant","content":"hello"}}` + "\n")}))

	testutil.AssertEventually(t, func() bool {
		return sink.MessageCount() > 0
	}, "expected output after preamble")

	// Verify metadata was parsed.
	assert.Equal(t, "false", a.PreambleMetaValue("can_change_model_and_effort"))

	// Verify preamble output does NOT contain the metadata line.
	preamble := a.PreambleOutput()
	assert.Contains(t, preamble, "shell preamble line")
	assert.NotContains(t, preamble, "can_change_model_and_effort")

	a.Stop()
	_ = a.Wait()
}

func readHandshakeModes(t *testing.T, logPath string) []string {
	t.Helper()
	data, err := os.ReadFile(logPath)
	require.NoError(t, err, "read control log")
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	modes := make([]string, 0, len(lines))
	for _, line := range lines {
		var body struct {
			Subtype string `json:"subtype"`
			Mode    string `json:"mode"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &body))
		require.Equal(t, "set_permission_mode", body.Subtype)
		modes = append(modes, body.Mode)
	}
	return modes
}

func TestApplyStartupPermissionMode(t *testing.T) {
	cases := []struct {
		name          string
		agentID       string
		script        string
		requested     string
		wantAuto      bool
		wantMode      string
		wantModes     []string
		wantErrSubstr string // non-empty means the call must fail; checks err contains it
		wantPlanExit  string // the mode that an approved plan returns to, when non-empty
	}{
		{
			name:      "AutoAccepted",
			agentID:   "handshake-auto-ok",
			script:    "success",
			requested: contracts.ClaudeModeAuto,
			wantAuto:  true,
			wantMode:  contracts.ClaudeModeAuto,
			wantModes: []string{contracts.ClaudeModeAuto},
		},
		{
			name:      "AutoRejectedFallsBack",
			agentID:   "handshake-auto-reject",
			script:    "error:Cannot set permission mode to auto: auto mode disabled by settings|success",
			requested: contracts.ClaudeModeAuto,
			wantAuto:  false,
			wantMode:  contracts.ClaudeModeDefault,
			wantModes: []string{contracts.ClaudeModeAuto, contracts.ClaudeModeDefault},
		},
		{
			// EVERY new session requests auto, so a transient failure here must cost the
			// picker one entry and not the whole tab -- the same rule NonAutoProbeTransient
			// below already applies to the probe. A session that is genuinely broken still
			// fails, because the fallback call's own error propagates (AutoAndFallbackFail).
			name:      "AutoTransientErrorFallsBack",
			agentID:   "handshake-auto-transient",
			script:    "error:some unrelated runtime error|success",
			requested: contracts.ClaudeModeAuto,
			wantAuto:  false,
			wantMode:  contracts.ClaudeModeDefault,
			wantModes: []string{contracts.ClaudeModeAuto, contracts.ClaudeModeDefault},
		},
		{
			name:          "AutoAndFallbackFail",
			agentID:       "handshake-auto-both-fail",
			script:        "error:some unrelated runtime error|error:transport is gone",
			requested:     contracts.ClaudeModeAuto,
			wantAuto:      false,
			wantModes:     []string{contracts.ClaudeModeAuto, contracts.ClaudeModeDefault},
			wantErrSubstr: "transport is gone",
		},
		{
			name:      "NonAutoProbesAutoAvailable",
			agentID:   "handshake-probe-ok",
			script:    "success|success",
			requested: contracts.ClaudeModeDefault,
			wantAuto:  true,
			wantMode:  contracts.ClaudeModeDefault,
			wantModes: []string{contracts.ClaudeModeAuto, contracts.ClaudeModeDefault},
		},
		{
			name:      "NonAutoProbeRejected",
			agentID:   "handshake-probe-reject",
			script:    "error:Cannot set permission mode to auto: auto mode disabled by settings|success|success",
			requested: contracts.ClaudeModePlan,
			wantAuto:  false,
			wantMode:  contracts.ClaudeModePlan,
			wantModes: []string{contracts.ClaudeModeAuto, contracts.ClaudeModeDefault, contracts.ClaudeModePlan},
		},
		{
			// Claude Code returns from a plan to the mode from before it. The probe's mode
			// must not be that one, because nobody chose it.
			name:         "PlanStartsFromDefault",
			agentID:      "handshake-plan",
			script:       "success|success|success",
			requested:    contracts.ClaudeModePlan,
			wantAuto:     true,
			wantMode:     contracts.ClaudeModePlan,
			wantModes:    []string{contracts.ClaudeModeAuto, contracts.ClaudeModeDefault, contracts.ClaudeModePlan},
			wantPlanExit: contracts.ClaudeModeDefault,
		},
		{
			name:          "PlanWithoutDefaultFails",
			agentID:       "handshake-plan-default-fails",
			script:        "success|error:transport is gone",
			requested:     contracts.ClaudeModePlan,
			wantAuto:      true,
			wantModes:     []string{contracts.ClaudeModeAuto, contracts.ClaudeModeDefault},
			wantErrSubstr: "transport is gone",
		},
		{
			name:      "NonAutoProbeTransient",
			agentID:   "handshake-probe-transient",
			script:    "error:some unrelated runtime error|success",
			requested: contracts.ClaudeModeDefault,
			wantAuto:  false,
			wantMode:  contracts.ClaudeModeDefault,
			wantModes: []string{contracts.ClaudeModeAuto, contracts.ClaudeModeDefault},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			logPath := filepath.Join(t.TempDir(), "control.log")
			agent, err := mockStartWithResponder(ctx,
				agentapi.Options{AgentID: tc.agentID, WorkingDir: t.TempDir()},
				agenttest.Nop(), tc.script, logPath)
			require.NoError(t, err, "mockStartWithResponder")
			defer func() { agent.Stop(); _ = agent.Wait() }()

			resp, err := agent.applyStartupPermissionMode(ctx, tc.requested, 2*time.Second)
			if tc.wantErrSubstr == "" {
				require.NoError(t, err)
				assert.Equal(t, tc.wantMode, resp.Mode)
			} else {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrSubstr)
				assert.NotContains(t, err.Error(), autoModeUnavailableErrorPrefix)
			}

			assert.Equal(t, tc.wantAuto, agent.autoModeAvailable)
			assert.Equal(t, tc.wantModes, readHandshakeModes(t, logPath))
			if tc.wantPlanExit != "" {
				assert.Equal(t, tc.wantPlanExit, agent.PlanExitMode())
			}
		})
	}
}

func TestAgent_LeapMuxWorkerEnvAlwaysSet(t *testing.T) {
	// Verify that LEAPMUX_WORKER=1 is always present for Claude Code and that
	// CLAUDECODE=1 is injected only for login shells.
	ctx := context.Background()

	// Without login shell.
	cmd := exec.CommandContext(ctx, "echo", "test")
	cmd.Dir = t.TempDir()
	cmd.Env = envutil.FilterEnv(cmd.Environ(), "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT")
	cmd.Env = append(cmd.Env, "CLAUDE_CODE_ENTRYPOINT=sdk-ts", "LEAPMUX_WORKER=1")

	foundWorker := false
	foundClaudeCode := false
	for _, e := range cmd.Env {
		if e == "LEAPMUX_WORKER=1" {
			foundWorker = true
		}
		if e == "CLAUDECODE=1" {
			foundClaudeCode = true
		}
	}
	assert.True(t, foundWorker, "LEAPMUX_WORKER=1 should be in env")
	assert.False(t, foundClaudeCode, "CLAUDECODE=1 should NOT be in env without login shell")

	// With login shell - verify the env is set on the command.
	prepared, wrapErr := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell:        testutil.TestShell(),
		LoginShell:   true,
		Launch:       shellwrap.Spec{Program: "claude"},
		StripEnvKeys: []string{"CLAUDECODE"},
		BaseArgs:     []string{"--output-format", "stream-json"},
		EnvGated:     claudeModelEffortGate([]string{"--model", "test"}),
		WorkingDir:   t.TempDir(),
	})
	require.NoError(t, wrapErr)
	t.Cleanup(func() { require.NoError(t, prepared.Close()) })
	shellCmd := prepared.Cmd

	shellCmd.Env = envutil.FilterEnv(shellCmd.Environ(), "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT")
	shellCmd.Env = append(shellCmd.Env, "CLAUDE_CODE_ENTRYPOINT=sdk-ts", "LEAPMUX_WORKER=1", "CLAUDECODE=1")

	foundWorker = false
	foundClaudeCode = false
	for _, e := range shellCmd.Env {
		if e == "LEAPMUX_WORKER=1" {
			foundWorker = true
		}
		if e == "CLAUDECODE=1" {
			foundClaudeCode = true
		}
	}
	assert.True(t, foundWorker, "LEAPMUX_WORKER=1 should be in shell-wrapped env")
	assert.True(t, foundClaudeCode, "CLAUDECODE=1 should be in shell-wrapped env")
}

// The startup auto probe and the requested mode are two separate
// set_permission_mode requests. A probe that times out records its OWN request id
// as the deferred permission-mode ack, and the requested mode that follows it must
// drop that id.
//
// The id decides two things. SettingsSnapshot reports the permission-mode axis
// UNRESOLVED while an id is set, so applyPlanOptionsLocked refuses every plan that
// specifies the permission mode. And claudeCodeHandleControlResponse folds the mode of
// the matching ack back into the confirmed state, so a late probe ack would replace
// the mode this session runs with the mode the probe asked for.
func TestApplyStartupPermissionMode_TimedOutProbeLeavesNoDeferredAck(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	logPath := filepath.Join(t.TempDir(), "control.log")
	// "skip" answers nothing, so the auto probe times out. The requested mode
	// and the default mode before it are acknowledged.
	a, err := mockStartWithResponder(ctx,
		agentapi.Options{AgentID: "handshake-probe-timeout", WorkingDir: t.TempDir()},
		agenttest.Nop(), "skip|success|success", logPath)
	require.NoError(t, err, "mockStartWithResponder")
	defer func() { a.Stop(); _ = a.Wait() }()

	resp, err := a.applyStartupPermissionMode(ctx, contracts.ClaudeModePlan, 2*time.Second)
	require.NoError(t, err)
	assert.Equal(t, contracts.ClaudeModePlan, resp.Mode)
	assert.Equal(t, []string{contracts.ClaudeModeAuto, contracts.ClaudeModeDefault, contracts.ClaudeModePlan}, readHandshakeModes(t, logPath))

	a.Mu.Lock()
	deferred, confirmed := a.permissionModeChange, a.confirmedPermissionMode
	a.Mu.Unlock()
	assert.Empty(t, deferred,
		"the acknowledged mode supersedes the timed-out probe, so no ack stays deferred")
	assert.Equal(t, contracts.ClaudeModePlan, confirmed,
		"the acknowledged mode is the confirmed one, not the probed one")
	assert.NotEqual(t, agentapi.OptionSettlementUnresolved,
		a.SettingsSnapshot().Settlements[agentapi.OptionIDPermissionMode].State,
		"a session whose mode the CLI acknowledged must report the axis as settled")
}

func TestClaudeReaderReservesTheFinalHoldBeforeStopAndWait(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	queue := sink.OutputQueue()
	services := agentapi.NewOrderedProviderServices(queue, agentapi.NewProviderServices(sink))
	cmd := exec.CommandContext(t.Context(), "sh", "-c", "exit 0")
	require.NoError(t, cmd.Start())
	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
			Cmd: cmd, Ctx: t.Context(), ProcessDone: make(chan struct{}),
		}),
		sink:                   services,
		readerFinalReservation: make(chan struct{}),
	}
	blocked := true
	queue.Append(agentapi.OutputWrite{Label: "block Claude output", Run: func() error {
		if blocked {
			return errors.New("storage unavailable")
		}
		return nil
	}})
	a.readOutputLoop(bufio.NewScanner(strings.NewReader(
		`{"type":"assistant","uuid":"final","is_api_error_message":true,"message":{"content":[{"type":"text","text":"EOF error"}]}}`,
	)))
	var rowsAtSentinel []agenttest.Message
	queue.Append(agentapi.OutputWrite{Label: "observe the reader reservation", Run: func() error {
		rowsAtSentinel = sink.Messages()
		return nil
	}})
	deadline, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	waitDone := make(chan error, 1)
	stopDone := make(chan struct{})
	go func() { waitDone <- a.Wait() }()
	go func() {
		a.Stop()
		close(stopDone)
	}()
	select {
	case err := <-waitDone:
		require.NoError(t, err)
	case <-deadline.Done():
		t.Fatal("Wait did not join the reader reservation")
	}
	select {
	case <-stopDone:
	case <-deadline.Done():
		t.Fatal("Stop did not join the reader reservation")
	}
	blocked = false
	require.NoError(t, agentapi.FlushPendingOutput(services))
	require.Len(t, rowsAtSentinel, 1, "the reader reserved the final hold before the later writer")
	assert.Equal(t, "final", rowsAtSentinel[0].IdempotencyKey)
	assert.Len(t, sink.Messages(), 1, "Stop and Wait share the reader's reservation")
}

type claudeBlockingFinalReservationSink struct {
	agenttest.Sink
	reserving chan struct{}
	resume    chan struct{}
}

func (sink *claudeBlockingFinalReservationSink) ReserveTranscriptOutput(queue *agentapi.OutputQueue, writes ...agentapi.OutputWrite) ([]*agentapi.OutputTicket, error) {
	if len(writes) == 1 && writes[0].Label == "flush Claude API error at EOF" {
		close(sink.reserving)
		<-sink.resume
	}
	return sink.Sink.ReserveTranscriptOutput(queue, writes...)
}

func TestClaudeStopAndWaitJoinThePendingReaderReservation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		sink := &claudeBlockingFinalReservationSink{reserving: make(chan struct{}), resume: make(chan struct{})}
		queue := sink.OutputQueue()
		services := agentapi.NewOrderedProviderServices(queue, agentapi.NewProviderServices(sink))
		processDone := make(chan struct{})
		a := &Agent{
			Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{Ctx: t.Context(), ProcessDone: processDone}),
			sink:    services, readerFinalReservation: make(chan struct{}),
		}
		blocker := agentapi.NewOutputOwner()
		queue.Append(agentapi.OutputWrite{Owner: blocker, Label: "block Claude output", Run: func() error {
			return errors.New("storage unavailable")
		}})
		a.HandleOutput([]byte(`{"type":"assistant","uuid":"final","is_api_error_message":true,"message":{"content":[{"type":"text","text":"EOF error"}]}}`))
		// ReadOutput reports process exit before the reader reserves its final write.
		close(processDone)
		readerReturned := make(chan struct{})
		go func() {
			defer close(readerReturned)
			a.flushHeldAPIError()
		}()
		<-sink.reserving
		waited := make(chan error, 1)
		stopped := make(chan struct{})
		go func() { waited <- a.Wait() }()
		go func() {
			a.Stop()
			close(stopped)
		}()
		synctest.Wait()
		assert.Empty(t, waited, "Wait remains blocked until the reader publishes its reservation")
		select {
		case <-stopped:
			t.Error("Stop returned before the reader reserved the final write")
		default:
		}
		close(sink.resume)
		require.NoError(t, <-waited)
		<-stopped
		// Stop and Wait join the reservation. The reader can still be draining
		// the blocked queue, and another flush would return while it runs.
		<-readerReturned
		var rowsAtSentinel []agenttest.Message
		queue.Append(agentapi.OutputWrite{Label: "verify reader ordering", Run: func() error {
			rowsAtSentinel = sink.Messages()
			return nil
		}})
		queue.ClearOwner(blocker)
		require.NoError(t, agentapi.FlushPendingOutput(services))
		require.Len(t, rowsAtSentinel, 1)
		assert.Equal(t, "final", rowsAtSentinel[0].IdempotencyKey)
	})
}
