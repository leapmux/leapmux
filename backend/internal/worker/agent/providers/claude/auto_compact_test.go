package claude

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestClaudeContextUsageReplyAutoCompactInfo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		reply claudeContextUsageReply
		want  map[string]any
	}{
		{
			"states the window and the threshold",
			claudeContextUsageReply{MaxTokens: 400_000, AutoCompactThreshold: 367_000, IsAutoCompactEnabled: true},
			map[string]any{contracts.AutoCompactFieldWindow: int64(400_000), contracts.AutoCompactFieldThreshold: int64(367_000)},
		},
		{
			"states no threshold when automatic compaction is off",
			claudeContextUsageReply{MaxTokens: 1_000_000, AutoCompactThreshold: 967_000},
			map[string]any{contracts.AutoCompactFieldWindow: int64(1_000_000)},
		},
		{
			"states no threshold that the reply omits",
			claudeContextUsageReply{MaxTokens: 1_000_000, IsAutoCompactEnabled: true},
			map[string]any{contracts.AutoCompactFieldWindow: int64(1_000_000)},
		},
		{"states nothing without a window", claudeContextUsageReply{AutoCompactThreshold: 967_000, IsAutoCompactEnabled: true}, map[string]any{}},
		{"states nothing for a negative window", claudeContextUsageReply{MaxTokens: -1}, map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.reply.autoCompactInfo())
		})
	}
}

// autoCompactRig is an agent on the fake CLI whose get_context_usage reply a test can change.
type autoCompactRig struct {
	*Agent
	recorded  *agenttest.Sink
	replyFile string
}

func newAutoCompactRig(t *testing.T) *autoCompactRig {
	t.Helper()
	replyFile := filepath.Join(t.TempDir(), "context-usage.json")
	a := newTestAgentWithControlProtocolEnv(t, "GO_HELPER_CONTEXT_USAGE="+replyFile)
	t.Cleanup(func() { stopTestAgent(a) })
	recorded := &agenttest.Sink{}
	a.sink = agent.NewProviderServices(recorded)
	return &autoCompactRig{Agent: a, recorded: recorded, replyFile: replyFile}
}

func (r *autoCompactRig) reply(t *testing.T, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(r.replyFile, []byte(body), 0o600))
}

// published waits for the background request and returns every auto_compact value that the agent published.
func (r *autoCompactRig) published(t *testing.T) []interface{} {
	t.Helper()
	require.Eventually(t, r.autoCompactWork.Idle, 30*time.Second, time.Millisecond)
	return r.recorded.SessionInfoValues(contracts.SessionInfoKeyAutoCompact)
}

const (
	claudeContextUsage400K = `{"totalTokens":12000,"maxTokens":400000,"autoCompactThreshold":367000,"isAutoCompactEnabled":true}`
	claudeContextUsage200K = `{"totalTokens":12000,"maxTokens":200000,"autoCompactThreshold":167000,"isAutoCompactEnabled":true}`
)

var (
	claudeAutoCompact400K = map[string]any{contracts.AutoCompactFieldWindow: int64(400_000), contracts.AutoCompactFieldThreshold: int64(367_000)}
	claudeAutoCompact200K = map[string]any{contracts.AutoCompactFieldWindow: int64(200_000), contracts.AutoCompactFieldThreshold: int64(167_000)}
)

func TestAutoCompactRefreshesWhenATurnEnds(t *testing.T) {
	t.Parallel()
	r := newAutoCompactRig(t)
	r.reply(t, claudeContextUsage400K)
	r.HandleOutput([]byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hello"}],"usage":{"input_tokens":100,"output_tokens":50}}}`))
	assert.Empty(t, r.published(t), "an answer inside a turn asks for nothing")
	r.HandleOutput([]byte(claudeResultFinished))
	assert.Equal(t, []interface{}{claudeAutoCompact400K}, r.published(t))
}

func TestAutoCompactRefreshesAfterAModelChange(t *testing.T) {
	t.Parallel()
	r := newAutoCompactRig(t)
	r.reply(t, claudeContextUsage200K)
	require.True(t, r.UpdateSettings(map[string]string{agent.OptionIDModel: "sonnet"}).AppliedLive)
	assert.Equal(t, []interface{}{claudeAutoCompact200K}, r.published(t))
}

// A failed request keeps the value of the running model. The value of an earlier model is wrong for the new one, so
// the agent withdraws it.
func TestAutoCompactRequestFailure(t *testing.T) {
	t.Parallel()
	r := newAutoCompactRig(t)
	r.reply(t, claudeContextUsage400K)
	r.publishAutoCompact()
	require.Equal(t, []interface{}{claudeAutoCompact400K}, r.published(t))

	require.NoError(t, os.Remove(r.replyFile))
	r.publishAutoCompact()
	assert.Equal(t, []interface{}{claudeAutoCompact400K}, r.published(t), "the value still describes the model")

	r.reply(t, `"not an object"`)
	r.publishAutoCompact()
	assert.Equal(t, []interface{}{claudeAutoCompact400K}, r.published(t), "an unreadable reply is a failure")

	require.NoError(t, os.Remove(r.replyFile))
	r.Mu.Lock()
	r.model = "sonnet"
	r.Mu.Unlock()
	r.publishAutoCompact()
	r.publishAutoCompact()
	assert.Equal(t, []interface{}{claudeAutoCompact400K, map[string]any{}}, r.published(t), "the withdrawal happens once")
}

func TestAutoCompactPublishesNothingAfterTheAgentStops(t *testing.T) {
	t.Parallel()
	r := newAutoCompactRig(t)
	r.reply(t, claudeContextUsage400K)
	stopTestAgent(r.Agent)
	r.refreshAutoCompact()
	assert.Empty(t, r.published(t))
}

// Claude Code answers a local command, such as /autocompact, with a message of its own that states zero for each count.
func TestHandleOutput_ALocalCommandKeepsTheContextReading(t *testing.T) {
	t.Parallel()
	recorded := &outputTestSink{}
	a := newTestAgent(agent.NewProviderServices(recorded))
	a.HandleOutput([]byte(`{"type":"assistant","message":{"role":"assistant","model":"claude-opus-5-6","content":[{"type":"text","text":"hello"}],"usage":{"input_tokens":12000,"output_tokens":40}}}`))
	a.HandleOutput([]byte(claudeResultFinished))
	a.HandleOutput([]byte(`{"type":"assistant","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"Set the auto-compact window."}],"usage":{"input_tokens":0,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}`))
	a.HandleOutput([]byte(claudeResultFinished))
	reading, ok := recorded.LastSessionInfo()[contracts.SessionInfoKeyContextUsage].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, int64(12_000), reading[contracts.ContextUsageFieldInputTokens])
	assert.Equal(t, int64(12_000), a.contextUsage.InputTokens)
}
