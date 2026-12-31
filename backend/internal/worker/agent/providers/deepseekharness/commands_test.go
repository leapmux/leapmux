package deepseekharness

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeepSeekHarnessCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, deepseekHarnessProvider{})
}

func TestDeepSeekHarnessDiscoversDshHomeAndBuiltins(t *testing.T) {
	t.Parallel()

	dshHome := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dshHome, "skills", "triage"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dshHome, "skills", "triage", "SKILL.md"), []byte("---\nname: triage\ndescription: Triage bugs\n---\n"), 0o644))

	cfg := (deepseekHarnessProvider{}).CommandDiscoveryConfig(context.Background(), agent.CommandDiscoveryQuery{
		HomeDir: t.TempDir(),
		Env:     map[string]string{"DSH_HOME": dshHome},
	})
	entries, err := skills.DiscoverEntries(context.Background(), skills.ScanConfig{Roots: cfg.Roots})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "triage", entries[0].Name)

	builtinNames := make([]string, 0, len(cfg.Builtins))
	for _, b := range cfg.Builtins {
		builtinNames = append(builtinNames, b.Name)
	}
	assert.Contains(t, builtinNames, "plan")
	assert.Contains(t, builtinNames, "permission")
	assert.Contains(t, builtinNames, "goal")
	for _, token := range []string{"/plan", "/permission", "/goal"} {
		assert.True(t, (deepseekHarnessProvider{}).CanSteerCommand(token, nil))
	}
}

func TestDeepSeekHarnessSendInputLeadingCommandWithMemory(t *testing.T) {
	t.Parallel()

	type recordedCall struct {
		path   string
		params map[string]any
	}
	var (
		mu    sync.Mutex
		calls []recordedCall
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID      string `json:"rpcId"`
			Payload struct {
				Args map[string]any `json:"args"`
			} `json:"payload"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		mu.Lock()
		calls = append(calls, recordedCall{path: r.URL.Path, params: req.Payload.Args})
		mu.Unlock()
		value := map[string]any{"accepted": true}
		if r.URL.Path == "/api/commands/execute" {
			value = map[string]any{"result": map[string]any{"kind": "success"}}
		}
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  req.ID,
			"result": map[string]any{"ok": true, "value": value},
		}))
	}))
	t.Cleanup(server.Close)
	endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
	require.NoError(t, err)
	t.Cleanup(endpoint.Close)

	memory := "<leapmux-memory>fact</leapmux-memory>"

	t.Run("local userCommand matches before JoinMemory", func(t *testing.T) {
		sink := &agenttest.Sink{}
		a := newOfflineAgent(t, sink)
		a.rpc = remoteRPC{endpoint: endpoint}

		_, err := a.SendInput(agent.Input{Text: "/plan on", Memory: memory})
		require.NoError(t, err)

		mu.Lock()
		last := calls[len(calls)-1]
		mu.Unlock()
		assert.Equal(t, "/api/commands/execute", last.path)
		assert.Equal(t, "/plan on", last.params["line"])
	})

	t.Run("non-local slash command appends memory after command without dropping it", func(t *testing.T) {
		sink := &agenttest.Sink{}
		a := newOfflineAgent(t, sink)
		a.rpc = remoteRPC{endpoint: endpoint}

		_, err := a.SendInput(agent.Input{Text: "/review main", Memory: memory})
		require.NoError(t, err)

		mu.Lock()
		last := calls[len(calls)-1]
		mu.Unlock()
		assert.Equal(t, "/api/session/prompt", last.path)
		reqMap, ok := last.params["request"].(map[string]any)
		require.True(t, ok)
		parts, ok := reqMap["content"].([]any)
		require.True(t, ok)
		require.NotEmpty(t, parts)
		firstText, _ := parts[0].(map[string]any)["text"].(string)
		assert.True(t, strings.HasPrefix(firstText, "/review main"), "leading slash command must stay at the start, got %q", firstText)
		assert.Contains(t, firstText, memory, "input.Memory must not be dropped")
		assert.Greater(t, strings.Index(firstText, memory), strings.Index(firstText, "/review main"))
	})

	t.Run("plain text prompt prepends memory normally", func(t *testing.T) {
		sink := &agenttest.Sink{}
		a := newOfflineAgent(t, sink)
		a.rpc = remoteRPC{endpoint: endpoint}

		_, err := a.SendInput(agent.Input{Text: "hello", Memory: memory})
		require.NoError(t, err)

		mu.Lock()
		last := calls[len(calls)-1]
		mu.Unlock()
		assert.Equal(t, "/api/session/prompt", last.path)
		reqMap, ok := last.params["request"].(map[string]any)
		require.True(t, ok)
		parts, ok := reqMap["content"].([]any)
		require.True(t, ok)
		require.NotEmpty(t, parts)
		firstText, _ := parts[0].(map[string]any)["text"].(string)
		assert.True(t, strings.HasPrefix(firstText, memory), "plain prompt should prepend memory, got %q", firstText)
		assert.Contains(t, firstText, "hello")
	})
}
