package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/mentions"
)

func TestShowCommandStructuredOutputAllMentionKinds(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name               string
		uri                string
		wantKind           string
		wantID             string
		wantWorkerID       string
		wantCommandSnippet string
		wantTextSnippets   []string
	}{
		{
			name:               "agent",
			uri:                "leapmux:agent/ag_01HXYZ,worker=wk_1",
			wantKind:           "agent",
			wantID:             "ag_01HXYZ",
			wantWorkerID:       "wk_1",
			wantCommandSnippet: "leapmux agent get ag_01HXYZ",
			wantTextSnippets:   []string{"kind:", "agent", "ag_01HXYZ", "wk_1", "leapmux agent messages ag_01HXYZ --limit 20"},
		},
		{
			name:               "tab",
			uri:                "leapmux:tab/tb_01,worker=wk_1,kind=agent",
			wantKind:           "tab",
			wantID:             "tb_01",
			wantWorkerID:       "wk_1",
			wantCommandSnippet: "leapmux tab get tb_01",
			wantTextSnippets:   []string{"kind:", "tab", "tb_01", "wk_1", "agent", "leapmux tab get tb_01"},
		},
		{
			name:               "memory",
			uri:                "leapmux:memory/mem_42,worker=wk_1",
			wantKind:           "memory",
			wantID:             "mem_42",
			wantWorkerID:       "wk_1",
			wantCommandSnippet: "leapmux memory get mem_42",
			wantTextSnippets:   []string{"kind:", "memory", "mem_42", "wk_1", "leapmux memory get mem_42"},
		},
		{
			name:               "worker",
			uri:                "leapmux:worker/wk_main",
			wantKind:           "worker",
			wantID:             "wk_main",
			wantCommandSnippet: "leapmux worker get wk_main",
			wantTextSnippets:   []string{"kind:", "worker", "wk_main", "leapmux worker get wk_main"},
		},
		{
			name:               "artifact",
			uri:                "leapmux:artifact/art_123,worker=wk_1,rev=rev_7",
			wantKind:           "artifact",
			wantID:             "art_123",
			wantWorkerID:       "wk_1",
			wantCommandSnippet: "leapmux artifact get art_123 --revision rev_7 --worker wk_1",
			wantTextSnippets:   []string{"kind:", "artifact", "art_123", "rev:", "rev_7", "leapmux artifact get art_123 --revision rev_7 --worker wk_1"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// JSON output
			jsonCmd := NewCommand()
			var jsonOut, jsonErr bytes.Buffer
			jsonCmd.SetOut(&jsonOut)
			jsonCmd.SetErr(&jsonErr)
			jsonCmd.SetArgs([]string{"show", tc.uri, "--json"})
			require.NoError(t, jsonCmd.Execute(), "stderr=%s", jsonErr.String())

			var env struct {
				Data showResult `json:"data"`
			}
			require.NoError(t, json.Unmarshal(jsonOut.Bytes(), &env), "stdout=%s", jsonOut.String())
			got := env.Data
			assert.Equal(t, tc.wantKind, got.Kind)
			assert.Equal(t, tc.wantID, got.ID)
			assert.Equal(t, tc.wantWorkerID, got.WorkerID)
			assert.Equal(t, tc.uri, got.URI)
			require.NotEmpty(t, got.SuggestedCommands)
			assert.Contains(t, got.SuggestedCommands[0], tc.wantCommandSnippet)

			// Text output
			textCmd := NewCommand()
			var textOut, textErr bytes.Buffer
			textCmd.SetOut(&textOut)
			textCmd.SetErr(&textErr)
			textCmd.SetArgs([]string{"show", tc.uri})
			require.NoError(t, textCmd.Execute(), "stderr=%s", textErr.String())
			for _, snippet := range tc.wantTextSnippets {
				assert.Contains(t, textOut.String(), snippet)
			}
		})
	}
}

func TestShowCommandEnrichesFromHubSession(t *testing.T) {
	agentID := fullTestID("show-agent")
	disp := &tabMetadataDispatcher{
		agents: []*leapmuxv1.AgentInfo{
			{
				Id:            agentID,
				Title:         "API Audit",
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
				ActivityState: idle,
			},
		},
	}
	startSpawnIPC(t, &recordingHub{
		workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID},
			TileId:      "root-1",
			WorkerId:    "worker-A",
			WorkspaceId: "ws-1",
		},
	}, disp)

	t.Run("agent", func(t *testing.T) {
		var env struct {
			Data showResult `json:"data"`
		}
		require.NoError(t, json.Unmarshal(runControl(t, "show", "leapmux:agent/"+agentID).ok(t), &env))
		assert.Equal(t, "agent", env.Data.Kind)
		assert.Equal(t, agentID, env.Data.ID)
		assert.Equal(t, "API Audit", env.Data.Title)
		assert.Equal(t, "idle", env.Data.State)
		assert.Equal(t, "build-box", env.Data.Worker)
		assert.Equal(t, "worker-A", env.Data.WorkerID)

		text := runControlText(t, "show", "leapmux:agent/"+agentID)
		require.Equal(t, cli.ExitOK, text.Code, text.Stderr)
		assert.Contains(t, text.Stdout, "API Audit")
		assert.Contains(t, text.Stdout, "build-box")
	})

	t.Run("tab", func(t *testing.T) {
		var env struct {
			Data showResult `json:"data"`
		}
		require.NoError(t, json.Unmarshal(runControl(t, "show", "leapmux:tab/"+agentID).ok(t), &env))
		assert.Equal(t, "tab", env.Data.Kind)
		assert.Equal(t, agentID, env.Data.ID)
		assert.Equal(t, "API Audit", env.Data.Title)
		assert.Equal(t, "worker-A", env.Data.WorkerID)
	})

	t.Run("worker", func(t *testing.T) {
		var env struct {
			Data showResult `json:"data"`
		}
		require.NoError(t, json.Unmarshal(runControl(t, "show", "leapmux:worker/worker-A").ok(t), &env))
		assert.Equal(t, "worker", env.Data.Kind)
		assert.Equal(t, "worker-A", env.Data.ID)
		assert.Equal(t, "worker-A", env.Data.WorkerID)
		assert.Equal(t, "online", env.Data.State)
		assert.Equal(t, "build-box", env.Data.Title)
		assert.Equal(t, "build-box", env.Data.Worker)
	})
}

func TestShowCommandRejectsInvalidAndUnknownURIs(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		uri  string
	}{
		{name: "non-leapmux scheme", uri: "https://example.com"},
		{name: "unknown mention kind", uri: "leapmux:unknown/x"},
		{name: "missing id", uri: "leapmux:agent/"},
		{name: "malformed percent escape", uri: "leapmux:file/a%ZZb.ts"},
		{name: "dotdot traversal", uri: "leapmux:file/src/../../etc/passwd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd := NewCommand()
			var stdout, stderr bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetArgs([]string{"show", tc.uri})

			err := cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "invalid mention address")
		})
	}
}

func TestShowCommandTextOutput(t *testing.T) {
	t.Parallel()

	cmd := NewCommand()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"show", "leapmux:file/src/app.ts,dir=/repo"})

	err := cmd.Execute()
	require.NoError(t, err, "stderr=%s", stderr.String())
	text := stdout.String()
	assert.Contains(t, text, "kind:")
	assert.Contains(t, text, "file")
	assert.Contains(t, text, "src/app.ts")
	assert.Contains(t, text, "dir: /repo")
	assert.Contains(t, text, `leapmux file read /repo/src/app.ts`)
}

func TestShowSuggestionsUseDeclaredCommands(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ uri, want string }{
		{"leapmux:browser/page", "leapmux browser snapshot -i --tab page"},
		{"leapmux:computer/desk", "leapmux computer snapshot --tab desk"},
		{"leapmux:computer/desk", "leapmux tab get desk"},
		{"leapmux:automation/test,worker=w", "leapmux automation get test"},
		{"leapmux:worktree//repo,worker=w", "leapmux worktree get path:/repo --worker w"},
		{"leapmux:file/app.ts,dir=/repo", "leapmux file read /repo/app.ts"},
		{"leapmux:dir/docs,dir=/repo", "leapmux file list /repo/docs"},
		{"leapmux:agent/ag", "leapmux agent messages ag --limit 20"},
	} {
		m, err := mentions.Parse(tc.uri)
		require.NoError(t, err)
		lines := suggestedCommandsForMention(m)
		assert.Contains(t, lines, tc.want)
		for _, line := range lines {
			cmd, args, err := NewCommand().Find(strings.Fields(line)[1:])
			require.NoError(t, err)
			require.True(t, cmd.Runnable())
			assert.NoError(t, cmd.ParseFlags(args), line)
			if cmd.Args != nil {
				assert.NoError(t, cmd.Args(cmd, cmd.Flags().Args()), line)
			}
		}
	}
	assert.Empty(t, suggestedCommandsForMention(mentions.Mention{Kind: "skill", ID: "local-project-skill"}))
	assert.Equal(t, []string{"leapmux file read '/repo/$HOME.md'"}, suggestedCommandsForMention(mentions.Mention{Kind: "file", ID: "$HOME.md", Params: map[string]string{"dir": "/repo"}}))
}
