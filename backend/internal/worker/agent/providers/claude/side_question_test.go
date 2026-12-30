package claude

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir/agentdirtest"
)

func TestSideQuestionRefusesUnconfirmedNativeSettings(t *testing.T) {
	t.Parallel()
	for _, payload := range []string{
		`{}`,
		`{"claude_code_version":"2.1.358","current_permission_mode":"bypassPermissions"}`,
		`{"claude_code_version":"2.0.0","current_permission_mode":"dontAsk"}`,
	} {
		assert.Error(t, new(Agent).confirmSideQuestionLaunch(json.RawMessage(payload)))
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
	for _, dir := range []string{home, work} {
		require.NoError(t, os.Mkdir(filepath.Join(dir, ".claude"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), []byte(`{
			"permissions": {"defaultMode":"bypassPermissions", "allow":["Bash","Edit","Write"]},
			"hooks": {"PreToolUse":[{"hooks":[{"type":"command","command":"touch hook-ran"}]}]}
		}`), 0o600))
	}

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
	assert.NoFileExists(t, filepath.Join(work, "hook-ran"))
}

func TestSideQuestionVersionSupported(t *testing.T) {
	t.Parallel()
	assert.False(t, sideQuestionVersionSupported("2.1.357"))
	assert.False(t, sideQuestionVersionSupported("unknown"))
	assert.True(t, sideQuestionVersionSupported("2.1.358"))
	assert.True(t, sideQuestionVersionSupported("2.1.359"))
}
