package antigravity

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAntigravityCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, antigravityProvider{})
}

func TestAntigravitySlashCommandMatchesBeforeMemoryAndAppendsMemory(t *testing.T) {
	t.Parallel()

	info := json.RawMessage(`{"name":"review","type":"SLASH_COMMAND_TYPE_SKILL","description":"Review changes"}`)
	a, _ := testAgent(t)
	a.slashCommands = []listedSlashCommand{
		{Name: "review", Type: "SLASH_COMMAND_TYPE_SKILL", Info: info, DefinitionPath: "/repo/.agent/skills/review/SKILL.md"},
	}
	a.slashCommandsReady = true
	a.slashCommandsRev = 1

	live, ready, rev := a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(1), rev)
	require.Len(t, live, 1)
	assert.Equal(t, "review", live[0].Name)
	assert.Equal(t, "Review changes", live[0].Description)

	// Slash command matches raw input text before memory is joined, and memory is appended after slash item.
	cmdInfo, rest, matched := a.slashCommand("/review src/")
	require.True(t, matched)
	items, _, err := a.buildMessageItems(rest, agenttest.MemoryBlockForTest, nil, cmdInfo)
	require.NoError(t, err)
	require.Len(t, items, 2)
	_, hasSlash := items[0]["item"].(map[string]any)["slashCommand"]
	assert.True(t, hasSlash, "first item must be slashCommand")
	text, _ := items[1]["text"].(string)
	assert.Contains(t, text, "src/")
	assert.Contains(t, text, "leapmux-memory")

	// Argument-free slash command with memory still preserves memory after slash item.
	cmdInfo2, rest2, matched2 := a.slashCommand("/review")
	require.True(t, matched2)
	items2, _, err := a.buildMessageItems(rest2, agenttest.MemoryBlockForTest, nil, cmdInfo2)
	require.NoError(t, err)
	require.Len(t, items2, 2)
	text2, _ := items2[1]["text"].(string)
	assert.Contains(t, text2, "leapmux-memory")
}

func TestAntigravityLoadSlashCommandsNotifyAndDisappearedCommandRefusal(t *testing.T) {
	t.Parallel()

	var (
		slashResp atomic.Value
		mu        sync.Mutex
		sentMsgs  []map[string]any
	)
	slashResp.Store(`{"commands":[{"info":{"name":"review","type":"SLASH_COMMAND_TYPE_SKILL","description":"Review changes","definitionPath":"/repo/.agent/skills/review/SKILL.md"}}]}`)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case languageServerService + "GetSlashCommands":
			_, _ = w.Write([]byte(slashResp.Load().(string)))
		case languageServerService + "SendUserCascadeMessage":
			var decoded map[string]any
			_ = json.Unmarshal(body, &decoded)
			mu.Lock()
			sentMsgs = append(sentMsgs, decoded)
			mu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(server.Close)
	endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
	require.NoError(t, err)
	t.Cleanup(endpoint.Close)

	a, sink := testAgent(t)
	a.rpc = antigravityRPC{endpoint: endpoint, timeout: time.Second}

	_, readyBefore, _ := a.LiveCommands(context.Background())
	assert.False(t, readyBefore)

	a.loadSlashCommands(context.Background())
	live, ready, rev := a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(1), rev)
	require.Len(t, live, 1)
	assert.Equal(t, "review", live[0].Name)
	require.Len(t, sink.CommandUpdates(), 1)

	slashResp.Store(`{"commands":[{"info":{"name":"review","type":"SLASH_COMMAND_TYPE_SKILL","description":"Review changes","argumentHint":"[branch]","definitionPath":"/repo/.agent/skills/review/SKILL.md"}}]}`)
	a.loadSlashCommands(t.Context())
	live, _, rev = a.LiveCommands(t.Context())
	assert.Equal(t, "[branch]", live[0].ArgumentHint)
	assert.Equal(t, uint64(2), rev)

	// Command disappears from subsequent GetSlashCommands load.
	slashResp.Store(`{"commands":[]}`)
	a.loadSlashCommands(context.Background())
	live, ready, rev = a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(3), rev)
	assert.Empty(t, live)
	require.Len(t, sink.CommandUpdates(), 3)

	// Sending the disappeared /review command fails cleanly under Option A instead of sending plain text.
	_, err = a.SendInput(agent.Input{Text: "/review src/"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no longer available")
	mu.Lock()
	assert.Empty(t, sentMsgs)
	mu.Unlock()

	// Unrecognized /etc/hosts passes through to SendUserCascadeMessage as plain text.
	_, err = a.SendInput(agent.Input{Text: "/etc/hosts"})
	require.NoError(t, err)
	mu.Lock()
	require.Len(t, sentMsgs, 1)
	items := sentMsgs[0]["items"].([]any)
	assert.Equal(t, "/etc/hosts", items[0].(map[string]any)["text"])
	mu.Unlock()
}

func TestAntigravityLeadingWhitespaceSlashPassesThroughAsPlainText(t *testing.T) {
	t.Parallel()

	var (
		mu       sync.Mutex
		sentMsgs []map[string]any
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case languageServerService + "GetSlashCommands":
			_, _ = w.Write([]byte(`{"commands":[{"info":{"name":"review","type":"SLASH_COMMAND_TYPE_SKILL","description":"Review changes","definitionPath":"/repo/.agent/skills/review/SKILL.md"}}]}`))
		case languageServerService + "SendUserCascadeMessage":
			var decoded map[string]any
			_ = json.Unmarshal(body, &decoded)
			mu.Lock()
			sentMsgs = append(sentMsgs, decoded)
			mu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(server.Close)
	endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
	require.NoError(t, err)
	t.Cleanup(endpoint.Close)

	a, _ := testAgent(t)
	a.rpc = antigravityRPC{endpoint: endpoint, timeout: time.Second}

	a.loadSlashCommands(context.Background())

	// Leading whitespace before /review does not match byte-0 slashCommand, so it must
	// pass through as plain text rather than failing as "no longer available".
	_, err = a.SendInput(agent.Input{Text: " /review src/"})
	require.NoError(t, err)

	mu.Lock()
	require.Len(t, sentMsgs, 1)
	items := sentMsgs[0]["items"].([]any)
	require.Len(t, items, 1)
	assert.Equal(t, " /review src/", items[0].(map[string]any)["text"])
	mu.Unlock()
}
