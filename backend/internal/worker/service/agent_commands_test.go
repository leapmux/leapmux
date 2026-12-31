package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/devtools"
	"github.com/leapmux/leapmux/devtools/devtoolstest"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

type liveCatalogTestAgent struct {
	*agenttest.RunningAgent
	commands []agent.CommandEntry
	ready    bool
	rev      uint64
}

func (a *liveCatalogTestAgent) LiveCommands(context.Context) ([]agent.CommandEntry, bool, uint64) {
	return agent.CloneCommands(a.commands), a.ready, a.rev
}

func writeTestSkill(t *testing.T, rootDir, name, description string) string {
	t.Helper()
	dir := filepath.Join(rootDir, name)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path := filepath.Join(dir, "SKILL.md")
	content := "---\nname: " + name + "\ndescription: " + description + "\n---\n# " + name + "\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func callListAgentCommands(t *testing.T, d testRPCDispatcher, req *leapmuxv1.ListAgentCommandsRequest) (*leapmuxv1.ListAgentCommandsResponse, []testError) {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentCommandsProcedure, req, w)
	if len(w.errors) > 0 {
		return nil, w.errors
	}
	var resp leapmuxv1.ListAgentCommandsResponse
	lastResponse(t, w, &resp)
	return &resp, nil
}

func TestListAgentCommands_ValidationAndScratch(t *testing.T) {
	t.Parallel()
	homeDir := t.TempDir()
	writeTestSkill(t, filepath.Join(homeDir, ".agents", "skills"), "user-skill", "User-level helper")

	svc, d, _ := setupTestService(t)
	svc.HomeDir = homeDir

	t.Run("unset target returns INVALID_ARGUMENT", func(t *testing.T) {
		_, errs := callListAgentCommands(t, d, &leapmuxv1.ListAgentCommandsRequest{})
		require.Len(t, errs, 1)
		assert.Equal(t, codeInvalidArgument, errs[0].code)
	})

	t.Run("unknown agent_id returns NOT_FOUND", func(t *testing.T) {
		_, errs := callListAgentCommands(t, d, &leapmuxv1.ListAgentCommandsRequest{
			Target: &leapmuxv1.ListAgentCommandsRequest_AgentId{AgentId: "does-not-exist"},
		})
		require.Len(t, errs, 1)
		assert.Equal(t, codeNotFound, errs[0].code)
	})

	t.Run("traversal in draft working_dir and additional_dirs is refused", func(t *testing.T) {
		_, errs := callListAgentCommands(t, d, &leapmuxv1.ListAgentCommandsRequest{
			Target: &leapmuxv1.ListAgentCommandsRequest_Draft{
				Draft: &leapmuxv1.AgentCommandDraft{
					Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
					WorkingDir: "../escape",
				},
			},
		})
		require.Len(t, errs, 1)
		assert.Equal(t, codeInvalidArgument, errs[0].code)

		_, errs = callListAgentCommands(t, d, &leapmuxv1.ListAgentCommandsRequest{
			Target: &leapmuxv1.ListAgentCommandsRequest_Draft{
				Draft: &leapmuxv1.AgentCommandDraft{
					Provider:       leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
					WorkingDir:     homeDir,
					AdditionalDirs: []string{"../bad"},
				},
			},
		})
		require.Len(t, errs, 1)
		assert.Equal(t, codeInvalidArgument, errs[0].code)
	})

	t.Run("Scratch draft with empty working_dir scans user and builtin roots only", func(t *testing.T) {
		resp, errs := callListAgentCommands(t, d, &leapmuxv1.ListAgentCommandsRequest{
			Target: &leapmuxv1.ListAgentCommandsRequest_Draft{
				Draft: &leapmuxv1.AgentCommandDraft{
					Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
					WorkingDir: "",
				},
			},
		})
		require.Empty(t, errs)
		assert.Equal(t, leapmuxv1.AgentCommandOrigin_AGENT_COMMAND_ORIGIN_PREDICTED, resp.GetOrigin())
		names := make([]string, 0, len(resp.GetCommands()))
		for _, c := range resp.GetCommands() {
			names = append(names, c.GetName())
		}
		assert.Contains(t, names, "user-skill")
		assert.Contains(t, names, "clear")
		assert.Contains(t, names, "compact")
	})
}

func TestListAgentCommands_LiveMergeAndLastSessionFallback(t *testing.T) {
	t.Parallel()
	homeDir := t.TempDir()
	// Discovery returns the resolved path of a skill.
	workDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	skillPath := writeTestSkill(t, filepath.Join(workDir, ".agents", "skills"), "deploy", "Deploy from disk metadata")

	svc, d, _ := setupTestService(t)
	svc.HomeDir = homeDir
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID:            "agent-live",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir:    workDir,
	}))

	liveAgent := &liveCatalogTestAgent{
		RunningAgent: agenttest.NewRunningAgent("agent-live"),
		ready:        true,
		rev:          9,
		commands: []agent.CommandEntry{
			{
				Name:          "deploy",
				Kind:          leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
				UserInvocable: true,
			},
		},
	}
	svc.Agents.PutAgentForTest("agent-live", liveAgent)
	sink, err := svc.Output.NewRootSink("agent-live", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.NoError(t, err)
	sink.NotifyCommandsChanged(liveAgent.commands)

	resp, errs := callListAgentCommands(t, d, &leapmuxv1.ListAgentCommandsRequest{
		Target: &leapmuxv1.ListAgentCommandsRequest_AgentId{AgentId: "agent-live"},
	})
	require.Empty(t, errs)
	assert.Equal(t, leapmuxv1.AgentCommandOrigin_AGENT_COMMAND_ORIGIN_LIVE, resp.GetOrigin())
	assert.GreaterOrEqual(t, resp.GetRevision(), uint64(9))

	var deploy *leapmuxv1.AgentCommand
	for _, c := range resp.GetCommands() {
		if c.GetName() == "deploy" {
			deploy = c
		}
	}
	require.NotNil(t, deploy)
	assert.Equal(t, "Deploy from disk metadata", deploy.GetDescription(), "live entry enriched with disk description")
	assert.Equal(t, skillPath, deploy.GetSourcePath(), "live entry enriched with disk source path")

	// Stop the running process: subsequent ListAgentCommands falls back to LAST_SESSION cache.
	svc.Agents.StopAndWaitAgent("agent-live")
	resp, errs = callListAgentCommands(t, d, &leapmuxv1.ListAgentCommandsRequest{
		Target: &leapmuxv1.ListAgentCommandsRequest_AgentId{AgentId: "agent-live"},
	})
	require.Empty(t, errs)
	assert.Equal(t, leapmuxv1.AgentCommandOrigin_AGENT_COMMAND_ORIGIN_LAST_SESSION, resp.GetOrigin())
}

func TestListAgentCommands_CacheTTLModTimeForceRefreshAndWorkerSkillsInvalidation(t *testing.T) {
	t.Parallel()
	clock := quartz.NewMock(t)
	homeDir := t.TempDir()
	workDir := t.TempDir()
	skillsDir := filepath.Join(workDir, ".agents", "skills")
	writeTestSkill(t, skillsDir, "first-skill", "First")

	svc, d, _ := setupTestService(t, withClock(clock))
	svc.HomeDir = homeDir
	svc.SetupAccount = func(context.Context) (devtools.Account, error) {
		return devtoolstest.WithDefaultDataRoot(devtools.Account{
			ID:             "test",
			Name:           "test",
			Home:           homeDir,
			InstallationID: "test",
			LocalData:      homeDir,
			RoamingData:    homeDir,
			Documents:      homeDir,
		}), nil
	}
	draftReq := func(force bool) *leapmuxv1.ListAgentCommandsRequest {
		return &leapmuxv1.ListAgentCommandsRequest{
			Target: &leapmuxv1.ListAgentCommandsRequest_Draft{
				Draft: &leapmuxv1.AgentCommandDraft{
					Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
					WorkingDir: workDir,
				},
			},
			ForceRefresh: force,
		}
	}
	commandNames := func(resp *leapmuxv1.ListAgentCommandsResponse) []string {
		out := make([]string, 0, len(resp.GetCommands()))
		for _, c := range resp.GetCommands() {
			out = append(out, c.GetName())
		}
		return out
	}

	resp, errs := callListAgentCommands(t, d, draftReq(false))
	require.Empty(t, errs)
	assert.Contains(t, commandNames(resp), "first-skill")

	// Add a second skill while preserving the directory mtime so the TTL cache initially hits.
	origInfo, err := os.Stat(skillsDir)
	require.NoError(t, err)
	writeTestSkill(t, skillsDir, "second-skill", "Second")
	require.NoError(t, os.Chtimes(skillsDir, origInfo.ModTime(), origInfo.ModTime()))

	resp, errs = callListAgentCommands(t, d, draftReq(false))
	require.Empty(t, errs)
	assert.NotContains(t, commandNames(resp), "second-skill", "cached within 10s TTL when mtime unchanged")

	// force_refresh bypasses the cache immediately.
	resp, errs = callListAgentCommands(t, d, draftReq(true))
	require.Empty(t, errs)
	assert.Contains(t, commandNames(resp), "second-skill")

	// Advance clock past 10s TTL to pick up a third skill even with unchanged mtime.
	writeTestSkill(t, skillsDir, "third-skill", "Third")
	require.NoError(t, os.Chtimes(skillsDir, origInfo.ModTime(), origInfo.ModTime()))
	clock.Advance(11 * time.Second)
	resp, errs = callListAgentCommands(t, d, draftReq(false))
	require.Empty(t, errs)
	assert.Contains(t, commandNames(resp), "third-skill")

	// Changing directory ModTime invalidates within TTL.
	writeTestSkill(t, skillsDir, "fourth-skill", "Fourth")
	futureMod := origInfo.ModTime().Add(5 * time.Second)
	require.NoError(t, os.Chtimes(skillsDir, futureMod, futureMod))
	resp, errs = callListAgentCommands(t, d, draftReq(false))
	require.Empty(t, errs)
	assert.Contains(t, commandNames(resp), "fourth-skill")

	// Write a fifth skill while preserving the directory mtime so the TTL cache
	// still serves the prior snapshot until UpdateWorkerSkills invalidates it.
	writeTestSkill(t, skillsDir, "fifth-skill", "Fifth")
	require.NoError(t, os.Chtimes(skillsDir, futureMod, futureMod))
	resp, errs = callListAgentCommands(t, d, draftReq(false))
	require.Empty(t, errs)
	assert.NotContains(t, commandNames(resp), "fifth-skill", "cached before UpdateWorkerSkills when mtime unchanged")

	// UpdateWorkerSkills invalidates cache and publishes worker-wide AgentCommandsRevisionLevel.
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	_, code, updateErr := svc.updateWorkerSkills(t.Context(), &leapmuxv1.UpdateWorkerSkillsRequest{
		DryRun: false,
	})
	require.NoError(t, updateErr)
	assert.Equal(t, int32(0), int32(code))
	require.Eventually(t, func() bool {
		for _, evt := range rec.snapshot() {
			if rev := evt.GetStateUpdate().GetAgentCommandsRevision(); rev != nil && rev.GetAgentId() == "" && rev.GetRevision() > 0 {
				return true
			}
		}
		return false
	}, inputQueueWait, 10*time.Millisecond)

	resp, errs = callListAgentCommands(t, d, draftReq(false))
	require.Empty(t, errs)
	assert.Contains(t, commandNames(resp), "fifth-skill", "UpdateWorkerSkills must invalidate the disk scan cache")
}

func TestNotifyCommandsChanged_PublishesRevisionRefreshesCanSteerAndGuardsRetiredSink(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir:    t.TempDir(),
	}))
	sink1, err := svc.Output.NewRootSink("agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.NoError(t, err)
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)

	_, err = svc.InputQueue.TurnStarted(ctx, "agent-1", true)
	require.NoError(t, err)
	_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: "cmd-1", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "/status",
	})
	require.NoError(t, err)

	snap, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, snap.Items, 1)
	assert.False(t, snap.Items[0].CanSteer)

	watch := newTestWriter()
	registerAgentWatch(svc, "browser", "agent-1", watch)
	// NotifyCommandsChanged marks /status steerable and asynchronously refreshes queued CanSteer.
	sink1.NotifyCommandsChanged([]agent.CommandEntry{
		{Name: "status", Steerable: true, UserInvocable: true},
	})
	svc.Output.WaitActivityRefreshes()

	require.Eventually(t, func() bool {
		for _, evt := range rec.snapshot() {
			if rev := evt.GetStateUpdate().GetAgentCommandsRevision(); rev != nil && rev.GetAgentId() == "agent-1" && rev.GetRevision() > 0 {
				return true
			}
		}
		return false
	}, inputQueueWait, 10*time.Millisecond)

	require.Eventually(t, func() bool {
		for _, stream := range watch.streamsSnapshot() {
			items := decodeWatchAgentEvent(t, stream).GetInputQueueChanged().GetSnapshot().GetItems()
			if len(items) == 1 && items[0].GetId() == "cmd-1" && items[0].GetCanSteer() {
				return true
			}
		}
		return false
	}, inputQueueWait, 10*time.Millisecond)

	// Replacing the root sink retires sink1; calls on sink1 must be ignored.
	_, err = svc.Output.NewRootSink("agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.NoError(t, err)
	beforeRev := svc.commands.revision.Load()
	sink1.NotifyCommandsChanged([]agent.CommandEntry{{Name: "stale", Steerable: false}})
	assert.Equal(t, beforeRev, svc.commands.revision.Load(), "retired sink must not publish command updates")
}

func TestCatalogInvocationIdentity(t *testing.T) {
	t.Parallel()
	commands := []agent.CommandEntry{
		{Name: "clear", LeadingText: "$clear ", UserInvocable: true},
		{Name: "review", LeadingText: "/review "},
		{Name: "review", LeadingText: "/skill:review "},
		{Name: "compact", LeadingText: "/compact ", Description: "shadow"},
	}
	builtins := agent.DefaultFastPathBuiltins()
	for _, source := range []struct {
		name    string
		entries []agent.CommandEntry
	}{
		{"live", mergeLiveCommandsWithDisk(commands, nil, builtins)},
		{"draft", mergePredictedCommands(nil, commands, builtins)},
	} {
		t.Run(source.name, func(t *testing.T) {
			byText := map[string]agent.CommandEntry{}
			for _, entry := range source.entries {
				byText[entry.LeadingText] = entry
			}
			assert.Len(t, source.entries, 5)
			assert.Equal(t, builtins[0], byText["/clear"])
			assert.Equal(t, builtins[1], byText["/compact "])
			assert.Equal(t, commands[0], byText["$clear "])
			assert.Contains(t, byText, "/review ")
			assert.Contains(t, byText, "/skill:review ")
		})
	}
}

func TestCommandCatalogFollowsRootLifetime(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	root := t.TempDir()
	svc.HomeDir = t.TempDir()
	for _, id := range []string{"a", "b"} {
		require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{ID: id, AgentProvider: provider, WorkingDir: root}))
	}
	sink, err := svc.Output.NewRootSink("a", provider)
	require.NoError(t, err)
	list := func(id string) []string {
		resp, errs := callListAgentCommands(t, d, &leapmuxv1.ListAgentCommandsRequest{Target: &leapmuxv1.ListAgentCommandsRequest_AgentId{AgentId: id}})
		require.Empty(t, errs)
		var names []string
		for _, c := range resp.GetCommands() {
			names = append(names, c.Name)
		}
		return names
	}
	sink.NotifyCommandsChanged([]agent.CommandEntry{{Name: "status", Steerable: true}})
	assert.True(t, svc.canSteerText("a", "/status"))
	assert.NotContains(t, list("b"), "status")
	other, err := svc.Output.NewRootSink("a", provider)
	require.NoError(t, err)
	assert.False(t, svc.canSteerText("a", "/status"))
	assert.Contains(t, list("a"), "status")
	other.NotifyCommandsChanged(nil)
	assert.NotContains(t, list("a"), "status")
	svc.Agents.PutAgentForTest("a", &liveCatalogTestAgent{RunningAgent: agenttest.NewRunningAgent("a"), ready: true, commands: []agent.CommandEntry{{Name: "outdated", Steerable: true}}})
	list("a")
	assert.False(t, svc.canSteerText("a", "/outdated"))
}

func TestPredictedCatalogDoesNotRestoreDisabledSkills(t *testing.T) {
	t.Parallel()
	disk := agent.CommandEntry{Name: "hidden", LeadingText: "$hidden ", UserInvocable: true}
	disabled := disk
	disabled.UserInvocable = false
	disabled.Availability = leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_REFERENCE_ONLY
	entries := mergePredictedCommands([]agent.CommandEntry{disabled}, []agent.CommandEntry{disk}, nil)
	assert.Empty(t, entries)
}

func TestCanceledCommandDiscoveryDoesNotPopulateCache(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeTestSkill(t, root, "review", "Review")
	c := newAgentCommandsStore(nil)
	roots := []skills.ScanRoot{{Dir: root}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.Empty(t, c.scanRoots(ctx, roots, false))
	require.Len(t, c.scanRoots(t.Context(), roots, false), 1)
}
