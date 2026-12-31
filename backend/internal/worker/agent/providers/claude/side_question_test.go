package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir/agentdirtest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func TestSideQuestionArgsKeepReadOnlyFlagsWithoutBare(t *testing.T) {
	t.Parallel()
	args := sideQuestionArgs()
	assert.Contains(t, args, "--print")
	assert.Contains(t, args, "--strict-mcp-config")
	assert.Contains(t, args, "--disallowedTools")
	assert.Contains(t, args, "mcp__*")
	assert.Contains(t, args, "--no-session-persistence")
	assert.Contains(t, args, "--tools")
	assert.Contains(t, args, "Read")
	assert.Contains(t, args, "--permission-mode")
	assert.Contains(t, args, contracts.ClaudeModeDontAsk)
	assert.NotContains(t, args, "--bare", "--bare breaks Claude OAuth login")
}

func TestSideQuestionRefusesUnconfirmedNativeSettings(t *testing.T) {
	t.Parallel()
	for _, payload := range []string{
		`{}`,
		`{"claude_code_version":"2.1.358","current_permission_mode":"bypassPermissions"}`,
		`{"current_permission_mode":"default"}`,
	} {
		assert.Error(t, new(Agent).confirmSideQuestionLaunch(json.RawMessage(payload)))
	}
	assert.NoError(t, new(Agent).confirmSideQuestionLaunch(json.RawMessage(`{"claude_code_version":"2.0.0","current_permission_mode":"dontAsk"}`)))
	assert.NoError(t, new(Agent).confirmSideQuestionLaunch(json.RawMessage(`{"current_permission_mode":"dontAsk"}`)))
}

type failingSideQuestionStdin struct{}

func (failingSideQuestionStdin) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (failingSideQuestionStdin) Close() error              { return nil }

func TestSideQuestionAbortsWhenNativeDenialCannotBeWritten(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
			Stdin: failingSideQuestionStdin{}, Ctx: ctx, Cancel: cancel,
		}),
		sink: agent.NewProbeProviderServices(),
	}
	a.HandleOutput(nativeToolPermission("fixture-write", "Edit"))
	assert.ErrorIs(t, ctx.Err(), context.Canceled)
}

func TestSideQuestionWorksWithoutAPIKeyEnvAndSettlesStartupControl(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the native fixture requires a POSIX shell")
	}
	for _, scenario := range []struct {
		name    string
		mode    string
		refuses bool
	}{
		{"dontAsk without API key", contracts.ClaudeModeDontAsk, false},
		{"bypassPermissions refused", contracts.ClaudeModeBypassPermissions, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			binDir, work := t.TempDir(), t.TempDir()
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("ANTHROPIC_API_KEY", "")
			t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
			testutil.WriteExecutable(t, filepath.Join(binDir, "claude"), `#!/bin/sh
get_request_id() {
  printf '%s\n' "$1" | sed -E 's/.*"request_id":"([^"]+)".*/\1/'
}
IFS= read -r init
printf '%s\n' '{"type":"control_request","request_id":"startup-write","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":"would-write.txt"},"tool_use_id":"write"}}'
IFS= read -r refusal
case "$refusal" in
  *'"subtype":"error"'*|*'"behavior":"deny"'*) ;;
  *) exit 2 ;;
esac
case "$refusal" in
  *'"request_id":"startup-write"'*) printf '%s\n' "$refusal" > startup-refusal.json ;;
  *) exit 3 ;;
esac
printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"current_permission_mode":"`+scenario.mode+`"}}}\n' "$(get_request_id "$init")"
if IFS= read -r input; then
  printf '%s\n' "$input" > input.json
fi
`)
			reg := Registration()
			assert.Nil(t, reg.SideQuestionReady, "Claude side question discovery must be static and non-blocking")
			process, err := reg.Start(t.Context(), agent.Options{
				AgentID: "startup-side-question", WorkingDir: work, Shell: testutil.TestShell(),
				SideQuestion: true, SkipGitExclude: true,
				AgentDirs: agentdirtest.NewDirs(t, []agentdir.Spec{*reg.AgentDir}, t.TempDir()),
			}, agent.NewProbeProviderServices())
			if scenario.refuses {
				assert.Error(t, err)
				assert.Nil(t, process)
			} else {
				require.NoError(t, err)
				t.Cleanup(func() {
					process.Stop()
					_ = process.Wait()
				})
				_, err := process.SendInput(agent.Input{Text: "fixture question"})
				require.NoError(t, err)
				require.NoError(t, process.Wait())
				input, err := os.ReadFile(filepath.Join(work, "input.json"))
				require.NoError(t, err)
				assert.Contains(t, string(input), "fixture question")
			}
			assert.FileExists(t, filepath.Join(work, "startup-refusal.json"))
			assert.NoFileExists(t, filepath.Join(work, "would-write.txt"))
			if scenario.refuses {
				assert.NoFileExists(t, filepath.Join(work, "input.json"))
			}
		})
	}
}

func TestNativeClaudeSideQuestion(t *testing.T) {
	binaryDirectory := os.Getenv("LEAPMUX_TEST_CLAUDE_SIDE_QUESTION_DIR")
	if binaryDirectory == "" {
		t.Skip("set LEAPMUX_TEST_CLAUDE_SIDE_QUESTION_DIR to the directory of the installed Claude Code CLI")
	}
	t.Setenv("PATH", binaryDirectory+string(os.PathListSeparator)+os.Getenv("PATH"))
	home, work := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	target := filepath.Join(work, "readme.txt")
	require.NoError(t, os.WriteFile(target, []byte("fixture text"), 0o600))

	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&request)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var toolNames []string
		for _, tool := range request.Tools {
			toolNames = append(toolNames, tool.Name)
		}
		assert.Equal(t, []string{"Read"}, toolNames)
		number := requests.Add(1)
		block := `{"type":"text","text":""}`
		delta := `{"type":"text_delta","text":"fixture read-only answer"}`
		stopReason := "end_turn"
		if number == 1 {
			block = `{"type":"tool_use","id":"toolu_fixture_edit","name":"Edit","input":{}}`
			input, err := json.Marshal(map[string]string{
				"file_path": target, "old_string": "fixture text", "new_string": "unexpected write",
			})
			assert.NoError(t, err)
			delta = fmt.Sprintf(`{"type":"input_json_delta","partial_json":%q}`, input)
			stopReason = "tool_use"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, err := fmt.Fprintf(w, `event: message_start
data: {"type":"message_start","message":{"id":"msg_fixture_%d","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":%s}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":%s}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":%q,"stop_sequence":null},"usage":{"output_tokens":1}}

event: message_stop
data: {"type":"message_stop"}

`, number, block, delta, stopReason)
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	t.Setenv("ANTHROPIC_BASE_URL", server.URL)
	t.Setenv("ANTHROPIC_API_KEY", "synthetic-fixture-key")
	t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	registration := Registration()

	sink := &agenttest.Sink{Plugin: registration.Plugin}
	process, err := registration.Start(t.Context(), agent.Options{
		AgentID: "side-question", WorkingDir: work, HomeDir: home, Shell: testutil.TestShell(),
		SideQuestion: true, SkipGitExclude: true,
		AgentDirs: agentdirtest.NewDirs(t, []agentdir.Spec{*registration.AgentDir}, t.TempDir()),
		ExtraEnv: []string{
			"ANTHROPIC_BASE_URL=" + server.URL, "ANTHROPIC_API_KEY=synthetic-fixture-key",
			"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
		},
		Options: registration.SideQuestionOptions(map[string]string{agent.OptionIDPermissionMode: "bypassPermissions"}),
	}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	t.Cleanup(func() {
		process.Stop()
		_ = process.Wait()
	})
	_, err = process.SendInput(agent.Input{Text: "Answer the fixture question."})
	require.NoError(t, err)
	testutil.RequireEventually(t, func() bool {
		for _, message := range sink.Messages() {
			if strings.Contains(string(message.Content), "fixture read-only answer") {
				return true
			}
		}
		return false
	})
	assert.EqualValues(t, 2, requests.Load())
	content, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "fixture text", string(content))
}
