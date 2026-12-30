package deepseekharness

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func TestDeepSeekMemoryConformance(t *testing.T) {
	t.Parallel()
	send := func(t *testing.T, active bool, deliver func(*Agent) error) []byte {
		var sent []byte
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var request struct {
				ID string `json:"rpcId"`
			}
			assert.NoError(t, json.Unmarshal(raw, &request))
			if r.URL.Path == "/api/session/prompt" {
				sent = raw
			}
			assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": request.ID, "result": map[string]any{"ok": true, "value": map[string]any{"accepted": true}}}))
		}))
		t.Cleanup(server.Close)
		endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
		require.NoError(t, err)
		t.Cleanup(endpoint.Close)
		a := newOfflineAgent(t, &agenttest.Sink{})
		a.rpc, a.active = remoteRPC{endpoint: endpoint}, active
		require.NoError(t, deliver(a))
		return sent
	}
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		Send: func(t *testing.T, input agent.Input) []byte {
			return send(t, false, func(a *Agent) error { _, err := a.SendInput(input); return err })
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			return send(t, true, func(a *Agent) error { _, err := a.SteerInput(request); return err })
		},
	})
}

type sessionPluginRow struct {
	ID     string            `json:"id"`
	Name   string            `json:"name"`
	Config map[string]string `json:"config"`
}

// Every launch keeps the default model of the user, and only a launch with a text has the other plugin.
func TestPrepareSessionPlugins(t *testing.T) {
	t.Parallel()
	read := func(t *testing.T, directory, text string) []sessionPluginRow {
		t.Helper()
		overlay, err := prepareSessionPlugins(directory, text)
		require.NoError(t, err)
		raw, err := os.ReadFile(overlay)
		require.NoError(t, err)
		var rows []struct {
			Insert []sessionPluginRow `json:"insert"`
		}
		require.NoError(t, json.Unmarshal(raw, &rows))
		require.Len(t, rows, 1)
		for _, plugin := range rows[0].Insert {
			require.FileExists(t, plugin.Name)
		}
		return rows[0].Insert
	}
	directory := t.TempDir()
	plugins := read(t, directory, "")
	require.Len(t, plugins, 1)
	assert.Equal(t, "leapmux-default-model", plugins[0].ID)

	const text = "The port is {{port}} and !!js."
	directory = t.TempDir()
	plugins = read(t, directory, text)
	require.Len(t, plugins, 2)
	assert.Equal(t, "leapmux-memory", plugins[1].ID)
	assert.Equal(t, filepath.Join(directory, "shared-memory.md"), plugins[1].Config["file"])
	stored, err := os.ReadFile(plugins[1].Config["file"])
	require.NoError(t, err)
	assert.Equal(t, text, string(stored), "the loader never evaluates the text")

	_, err = prepareSessionPlugins(filepath.Join(directory, "absent"), text)
	require.Error(t, err)
}
