package hermes

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestSlashCommand(t *testing.T) {
	t.Parallel()
	for content, want := range map[string][2]string{
		"/plan write the test":   {"/plan", "write the test"},
		"  /Status  ":            {"/status", ""},
		"/plan\nwrite the test":  {"/plan", "write the test"},
		"/plan\nwrite the\ntest": {"/plan", "write the\ntest"},
		"/my-skill a/b":          {"/my-skill", "a/b"},
	} {
		name, argument, ok := slashCommand(content)
		assert.True(t, ok, content)
		assert.Equal(t, want[0], name, content)
		assert.Equal(t, strings.Fields(want[1]), strings.Fields(argument), content)
	}
	for _, content := range []string{"", "/", "plan", "/usr/bin/env is missing", "/ plan", "/1st", "//comment", "a /plan"} {
		_, _, ok := slashCommand(content)
		assert.False(t, ok, content)
	}
}

func TestHermesCommands(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		content string
		answer  any
		prompt  string
		output  string
		failure string
	}{
		"a command with a prompt":  {content: "/plan write it", answer: object{"type": "send", "message": "Plan first: write it"}, prompt: "Plan first: write it"},
		"a skill":                  {content: "/my-skill go", answer: object{"type": "skill", "message": "Use the skill."}, prompt: "Use the skill."},
		"a command with an output": {content: "/status", answer: object{"type": "exec", "output": "All good."}, output: "All good."},
		"a command with a message": {content: "/title", answer: object{"type": "exec", "message": "No title."}, output: "No title."},
		"a silent command":         {content: "/title x", answer: object{"type": "exec"}},
		"an unknown command":       {content: "/unknown thing", answer: fakeRefusal{reasonUnsupportedSlash}, prompt: "/unknown thing"},
		"a command of the terminal UI": {
			content: "/Model x", answer: fakeRefusal{reasonUnsupportedSlash}, failure: "only in the terminal UI of Hermes",
		},
		"another refusal": {content: "/status", answer: fakeRefusal{"session_busy"}, failure: "session_busy"},
		"a path":          {content: "/etc/hosts is wrong", prompt: "/etc/hosts is wrong"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.acceptPrompts()
			r.gateway.reply(methodCommandsCatalog, object{"pairs": []any{[]any{}, []any{"/model", "Change the model"}}})
			if tc.answer != nil {
				r.gateway.reply(methodSlashExec, tc.answer)
			}
			_, err := r.agent.SendInput(agent.Input{Text: tc.content})
			prompts := r.gateway.called(methodPromptSubmit)
			if tc.prompt != "" {
				require.NoError(t, err)
				require.Len(t, prompts, 1)
				assert.Equal(t, tc.prompt, prompts[0]["text"])
				return
			}
			assert.Empty(t, prompts)
			assert.False(t, r.agent.PublishTurnActive().Active, "the command left nothing that runs")
			if tc.failure != "" {
				require.ErrorContains(t, err, tc.failure)
				return
			}
			require.NoError(t, err)
			notices := r.sink.PersistedNotifications()
			if tc.output == "" {
				assert.Empty(t, notices)
				return
			}
			require.Len(t, notices, 1)
			assert.Equal(t, object{"type": contracts.HermesEventCommandOutput, "output": tc.output}, jsonOf(t, notices[0].Content))
		})
	}
}

func TestACatalogThatCannotBeReadKeepsThePrompt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.acceptPrompts()
	r.gateway.refuse(methodSlashExec, reasonUnsupportedSlash)
	r.gateway.refuse(methodCommandsCatalog, "busy")
	_, err := r.agent.SendInput(agent.Input{Text: "/model x"})
	require.NoError(t, err)
	assert.Equal(t, "/model x", r.gateway.called(methodPromptSubmit)[0]["text"])
}

func TestCompactContext(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	started, finish := make(chan struct{}), make(chan struct{})
	r.gateway.handle(methodSessionMutate, func(map[string]any) any {
		close(started)
		<-finish
		return object{"revision": 2}
	})
	done := make(chan error, 1)
	go func() { done <- r.agent.CompactContext() }()
	<-started
	assert.True(t, r.agent.PublishTurnActive().Active, "the queue keeps the prompts of the user")
	value, ok := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyCompaction)
	assert.True(t, ok)
	assert.Equal(t, object{contracts.CompactionFieldTrigger: "manual"}, value)
	_, err := r.agent.SendInput(agent.Input{Text: "Hi"})
	require.ErrorIs(t, err, agent.ErrAgentBusy)
	require.ErrorIs(t, r.agent.CompactContext(), agent.ErrAgentBusy)
	close(finish)
	require.NoError(t, testutil.Receive(t, done, "the end of the compaction"))
	assert.False(t, r.agent.PublishTurnActive().Active)
	value, _ = r.sink.LastSessionInfoValue(contracts.SessionInfoKeyCompaction)
	assert.Nil(t, value)
	mutation := r.gateway.called(methodSessionMutate)[0]
	assert.Equal(t, "compress", mutation["operation"])
	assert.Empty(t, mutation["payload"])
}

func TestCompressWithAFocus(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, err := r.agent.SendInput(agent.Input{Text: "/compress the API design"})
	require.NoError(t, err)
	assert.Empty(t, r.gateway.called(methodSlashExec), "the gateway leaves this command to its clients")
	assert.Equal(t, object{"focus": "the API design"}, r.gateway.called(methodSessionMutate)[0]["payload"])
}

func TestACompactionThatFails(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.refuse(methodSessionMutate, "nothing_to_compress")
	err := r.agent.CompactContext()
	require.ErrorContains(t, err, "nothing_to_compress")
	assert.False(t, r.agent.PublishTurnActive().Active)

	r.prompt("Work.")
	require.ErrorIs(t, r.agent.CompactContext(), agent.ErrAgentBusy)
	r.agent.opMu.Lock()
	require.ErrorIs(t, r.agent.compact(""), agent.ErrAgentBusy, "a turn can start while the request waits")
	r.agent.opMu.Unlock()
	r.agent.Stop()
	require.ErrorIs(t, r.agent.CompactContext(), errAgentStopped)
	assert.NotErrorIs(t, err, errAgentStopped)
}

func TestHermesCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, hermesProvider{})
}

func TestHermesProjectSkillTrustGateAndSteeringBlocked(t *testing.T) {
	t.Parallel()

	p := hermesProvider{}
	assert.False(t, p.CanSteerCommand("/compact", nil))
	assert.True(t, p.CanSteerCommand("hello world", nil))

	hermesHome := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(hermesHome, "config.yaml"), []byte("skills:\n  trusted_project_dirs: []\n"), 0o644))

	repo := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".hermes", "skills", "local-skill"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".hermes", "skills", "local-skill", "SKILL.md"), []byte("---\nname: local-skill\ndescription: Local\n---\n"), 0o644))

	query := agent.CommandDiscoveryQuery{
		WorkingDir: repo,
		HomeDir:    t.TempDir(),
		Env:        map[string]string{"HERMES_HOME": hermesHome},
	}
	cfg := p.CommandDiscoveryConfig(context.Background(), query)
	entries, err := skills.DiscoverEntries(context.Background(), skills.ScanConfig{Roots: cfg.Roots})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_TRUST_REQUIRED, cfg.AvailabilityFor(entries[0]))

	// Trusted project root marks the same project skill AVAILABLE.
	trustedRoot := projectRoot(repo)
	require.NotEmpty(t, trustedRoot)
	require.NoError(t, os.WriteFile(
		filepath.Join(hermesHome, "config.yaml"),
		[]byte("skills:\n  trusted_project_dirs:\n    - "+trustedRoot+"\n"),
		0o644,
	))
	assert.Equal(t, leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_TRUST_REQUIRED, cfg.AvailabilityFor(entries[0]), "all entries in a scan use one profile")
	trustedCfg := p.CommandDiscoveryConfig(context.Background(), query)
	assert.Equal(t, leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE, trustedCfg.AvailabilityFor(entries[0]))

	pairs := parseHermesCommandPairs([][]string{{"/compress", "Compress context"}, {"/help", "Show help"}})
	require.Len(t, pairs, 2)
	assert.Equal(t, "compress", pairs[0].Name)
	assert.Equal(t, "Compress context", pairs[0].Description)
}

func TestHermesLiveCommandsCaptureBroadcastRefreshAndRefusalTolerance(t *testing.T) {
	t.Parallel()

	t.Run("startup capture and skill-change broadcast refresh", func(t *testing.T) {
		t.Parallel()
		gateway := newFakeGateway(t)
		gateway.reply(methodCommandsCatalog, object{
			"pairs": []any{
				[]any{"/compress", "Compress context"},
				[]any{"/help", "Show help"},
			},
		})
		r := newRigWith(t, gateway, agent.Options{})

		live, ready, rev := r.agent.LiveCommands(context.Background())
		require.True(t, ready)
		assert.Equal(t, uint64(1), rev)
		require.Len(t, live, 2)
		assert.Equal(t, "compress", live[0].Name)
		assert.Equal(t, "help", live[1].Name)
		require.Len(t, r.sink.CommandUpdates(), 1)

		// Session-less skill-change broadcast triggers an asynchronous catalog refresh.
		gateway.reply(methodCommandsCatalog, object{
			"pairs": []any{
				[]any{"/compress", "Compress context"},
				[]any{"/help", "Show help"},
				[]any{"/review", "Review diff"},
			},
		})
		r.agent.handleEvent(gatewayEvent{Type: "skills.changed"})
		r.settle()

		live, ready, rev = r.agent.LiveCommands(context.Background())
		require.True(t, ready)
		assert.Equal(t, uint64(2), rev)
		require.Len(t, live, 3)
		assert.Equal(t, "review", live[2].Name)
		require.Len(t, r.sink.CommandUpdates(), 2)
	})

	t.Run("refusal on commands.catalog does not fail startup or panic", func(t *testing.T) {
		t.Parallel()
		gateway := newFakeGateway(t)
		gateway.refuse(methodCommandsCatalog, "method_not_found")
		r := newRigWith(t, gateway, agent.Options{})

		live, ready, _ := r.agent.LiveCommands(context.Background())
		assert.False(t, ready)
		assert.Empty(t, live)
		assert.Empty(t, r.sink.CommandUpdates())
	})
}
