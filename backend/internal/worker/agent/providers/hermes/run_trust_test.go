package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit/providerkittest"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// runTrustSkill is a skill of a project, whose load the trust of Hermes controls.
var runTrustSkill = filepath.Join(".hermes", "skills", "deploy", "SKILL.md")

// writeTrustedDirs writes a profile whose list has the folders. Hermes replaces the
// file as a whole, so no other agent reads a part of it.
func writeTrustedDirs(t *testing.T, home string, folders []string) {
	t.Helper()
	content, err := json.Marshal(map[string]any{"skills": map[string]any{"trusted_project_dirs": folders}})
	require.NoError(t, err)
	require.NoError(t, atomicfile.WriteFile(filepath.Join(home, "config.yaml"), content, 0o600))
}

// readTrustedDirs reads the list of the profile.
func readTrustedDirs(t *testing.T, home string) []string {
	t.Helper()
	config, err := readProfileConfig(home)
	require.NoError(t, err)
	return config.Skills.trustedDirs()
}

// fakeTrustCommand does what `hermes skills trust` does: it reads the list, adds the
// folder, and writes the list again.
func fakeTrustCommand(t *testing.T, a *Agent, home string) {
	t.Helper()
	a.cli.run = func(_ context.Context, run providerkit.CLIRun) ([]byte, error) {
		assert.Equal(t, []string{"skills", "trust"}, run.Args[:2])
		listed := readTrustedDirs(t, home)
		// A second command in this moment would read the list without this folder.
		time.Sleep(5 * time.Millisecond)
		writeTrustedDirs(t, home, append(listed, run.Args[2]))
		return []byte("Trusted: " + run.Args[2]), nil
	}
}

// A run asks nobody. The profile gets the folder of the run when its list has the
// folder of the Automation.
func TestWorkspaceTrustOfARun(t *testing.T) {
	t.Parallel()
	for _, tc := range providerkittest.RunTrustCases(t, runTrustSkill) {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeTrustedDirs(t, home, tc.Trusted)
			sink := &agenttest.ControlSink{}
			a := newAgent(agent.Options{AgentID: "agent-1", WorkingDir: tc.WorkingDir, RunTrust: &agent.RunTrust{SameAs: tc.SameAs}},
				agent.NewProviderServices(sink), hermesCLI{}, testutil.NewQuartzMock(t))
			a.gateway, a.sessionID = &gatewayClient{profileID: home}, testSession
			fakeTrustCommand(t, a, home)
			a.checkWorkspaceTrust()

			assert.Zero(t, sink.PublishedControlCount(), "a run has nobody to ask")
			want := slices.Clone(tc.Trusted)
			if tc.WantExact && !slices.Contains(want, tc.WorkingDir) {
				want = append(want, tc.WorkingDir)
			}
			assert.ElementsMatch(t, want, readTrustedDirs(t, home))
			if tc.HoldsFile && !tc.WantExact {
				assert.Equal(t, []agenttest.UntrustedFolder{{Path: tc.WorkingDir, Configuration: []string{"skills"}}}, sink.UntrustedFolders())
			} else {
				assert.Empty(t, sink.UntrustedFolders())
			}
		})
	}
}

// An unreadable profile and a list that takes no entry leave the folder untrusted.
func TestWorkspaceTrustOfARunFailsClosed(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(t *testing.T, f *trustFixture){
		"a broken configuration": func(t *testing.T, f *trustFixture) { f.config(t, "skills: [") },
		"a command that fails": func(_ *testing.T, f *trustFixture) {
			f.agent.cli.run = func(context.Context, providerkit.CLIRun) ([]byte, error) { return nil, errors.New("exit status 1") }
		},
		"a command that changes nothing": func(_ *testing.T, f *trustFixture) {
			f.agent.cli.run = func(context.Context, providerkit.CLIRun) ([]byte, error) { return []byte("managed"), nil }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			proof := testutil.NewGitRepo(t)
			f := newTrustFixture(t, "", ".hermes/skills/deploy")
			writeTrustedDirs(t, f.home, []string{proof})
			f.agent.trust.Run = &agent.RunTrust{SameAs: proof}
			prepare(t, f)
			f.agent.checkWorkspaceTrust()
			assert.Zero(t, f.sink.PublishedControlCount())
			reports := f.sink.UntrustedFolders()
			require.Len(t, reports, 1)
			assert.True(t, agenttest.SamePath(t, f.root, reports[0].Path))
			assert.Equal(t, []string{"skills"}, reports[0].Configuration)
		})
	}
}

// An agent that starts after an input of the user asks about the folder that its run
// left untrusted.
func TestWorkspaceTrustAsksAfterTheRunBelongsToTheUser(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, "", ".hermes/skills/deploy")
	f.agent.trust.Run = &agent.RunTrust{}
	f.agent.checkWorkspaceTrust()
	require.Zero(t, f.sink.PublishedControlCount())
	require.Len(t, f.sink.UntrustedFolders(), 1)

	later := newAgent(agent.Options{AgentID: "agent-1", WorkingDir: f.root}, agent.NewProviderServices(f.sink), hermesCLI{}, testutil.NewQuartzMock(t))
	later.gateway, later.sessionID = f.agent.gateway, testSession
	later.checkWorkspaceTrust()
	assert.Equal(t, 1, f.sink.PublishedControlCount())
	assert.Len(t, f.sink.UntrustedFolders(), 1)
}

// `hermes skills trust` reads the whole profile and writes it again. Runs that start
// at the same time must not lose the folder of each other.
func TestRunsThatStartTogetherAllGetTheirTrust(t *testing.T) {
	t.Parallel()
	home, proof := t.TempDir(), testutil.NewGitRepo(t)
	writeTrustedDirs(t, home, []string{proof})
	const runs = 8
	sinks := make([]*agenttest.ControlSink, runs)
	folders := make([]string, runs)
	var starts sync.WaitGroup
	for i := range runs {
		folder, err := filepath.EvalSymlinks(testutil.NewGitRepo(t))
		require.NoError(t, err)
		agenttest.WriteFixtureFile(t, filepath.Join(folder, runTrustSkill), "---\nname: x\n---\n")
		sinks[i], folders[i] = &agenttest.ControlSink{}, folder
		a := newAgent(agent.Options{AgentID: "agent-1", WorkingDir: folder, RunTrust: &agent.RunTrust{SameAs: proof}},
			agent.NewProviderServices(sinks[i]), hermesCLI{}, testutil.NewQuartzMock(t))
		a.gateway, a.sessionID = &gatewayClient{profileID: home}, testSession
		fakeTrustCommand(t, a, home)
		starts.Go(a.checkWorkspaceTrust)
	}
	starts.Wait()
	assert.ElementsMatch(t, append(folders, proof), readTrustedDirs(t, home))
	for _, sink := range sinks {
		assert.Empty(t, sink.UntrustedFolders())
	}
}

// Reads of the profile trust list must wait while a trust command updates
// config.yaml so concurrent reads do not hit Windows file-replace sharing errors.
func TestTrustReadsWaitForTrustWrite(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	folder, err := filepath.EvalSymlinks(testutil.NewGitRepo(t))
	require.NoError(t, err)
	agenttest.WriteFixtureFile(t, filepath.Join(folder, runTrustSkill), "---\nname: x\n---\n")
	writeTrustedDirs(t, home, nil)

	entered := make(chan struct{})
	release := make(chan struct{})
	writer := newAgent(agent.Options{AgentID: "agent-writer", WorkingDir: folder},
		agent.NewProviderServices(&agenttest.ControlSink{}), hermesCLI{}, testutil.NewQuartzMock(t))
	writer.gateway, writer.sessionID = &gatewayClient{profileID: home}, testSession
	writer.cli.run = func(_ context.Context, run providerkit.CLIRun) ([]byte, error) {
		close(entered)
		<-release
		writeTrustedDirs(t, home, []string{run.Args[2]})
		return []byte("Trusted: " + run.Args[2]), nil
	}

	writeDone := make(chan error, 1)
	go func() { writeDone <- trustHost{writer}.TrustWorkspace() }()
	<-entered

	reader := newAgent(agent.Options{AgentID: "agent-reader", WorkingDir: folder},
		agent.NewProviderServices(&agenttest.ControlSink{}), hermesCLI{}, testutil.NewQuartzMock(t))
	reader.gateway, reader.sessionID = &gatewayClient{profileID: home}, testSession

	readTrustedStarted := make(chan struct{})
	readListedStarted := make(chan struct{})
	readTrustedDone := make(chan bool, 1)
	readListedDone := make(chan bool, 1)
	go func() {
		close(readTrustedStarted)
		trusted, readErr := trustHost{reader}.WorkspaceTrusted()
		assert.NoError(t, readErr)
		readTrustedDone <- trusted
	}()
	go func() {
		close(readListedStarted)
		listed, readErr := trustHost{reader}.ListsWorkspace(folder)
		assert.NoError(t, readErr)
		readListedDone <- listed
	}()
	<-readTrustedStarted
	<-readListedStarted
	assert.False(t, trustCommandMu.TryRLock())

	// Neither read may finish before the trust write releases the lock.
	select {
	case <-readTrustedDone:
		t.Fatal("WorkspaceTrusted completed while TrustWorkspace held the write lock")
	case <-readListedDone:
		t.Fatal("ListsWorkspace completed while TrustWorkspace held the write lock")
	case <-time.After(20 * time.Millisecond):
	}

	close(release)
	require.NoError(t, <-writeDone)
	assert.True(t, <-readTrustedDone)
	assert.True(t, <-readListedDone)
}

// The end of a worktree takes its folder out of the list, and nothing else.
func TestUntrustFolder(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeTrustedDirs(t, home, []string{"/kept", "/gone", "/also-kept"})
	cli := newHermesCLI(agent.Options{Shell: "/bin/zsh", LoginShell: true, WorkingDir: "/gone"}, hermesLocator)
	cli.run = func(_ context.Context, run providerkit.CLIRun) ([]byte, error) {
		assert.Equal(t, []string{"skills", "untrust", "/gone"}, run.Args)
		assert.Equal(t, "/gone", run.WorkingDir)
		assert.Equal(t, trustCommandTimeout, run.Timeout)
		assert.False(t, trustCommandMu.TryLock(), "a second command in this moment can lose the change")
		writeTrustedDirs(t, home, slices.DeleteFunc(readTrustedDirs(t, home), func(dir string) bool { return dir == run.Args[2] }))
		return []byte("Untrusted: /gone"), nil
	}
	require.NoError(t, cli.untrust(t.Context(), "/gone"))
	assert.Equal(t, []string{"/kept", "/also-kept"}, readTrustedDirs(t, home))

	cli.run = func(context.Context, providerkit.CLIRun) ([]byte, error) { return nil, errors.New("exit status 1") }
	require.EqualError(t, cli.untrust(t.Context(), "/gone"), "take /gone out of the trusted projects of Hermes: exit status 1")
	assert.NotNil(t, Registration().UntrustFolder)
}

// Hermes lists the skills to the model at the first turn, and the first input of a run
// follows its start at once. So the trust ends before the start does.
func TestStartDecidesTheTrustOfARunFirst(t *testing.T) {
	t.Parallel()
	home, proof := t.TempDir(), testutil.NewGitRepo(t)
	writeTrustedDirs(t, home, []string{proof})
	folder, err := filepath.EvalSymlinks(testutil.NewGitRepo(t))
	require.NoError(t, err)
	agenttest.WriteFixtureFile(t, filepath.Join(folder, runTrustSkill), "---\nname: x\n---\n")

	r, opts := connectRigWithProfile(t, newFakeGateway(t), home, agent.Options{WorkingDir: folder, RunTrust: &agent.RunTrust{SameAs: proof}})
	fakeTrustCommand(t, r.agent, home)
	require.NoError(t, r.agent.begin(testutil.WallClockContext(t), opts, nil))
	assert.Equal(t, []string{proof, folder}, readTrustedDirs(t, home), "the list has the folder before the first input")
	assert.Zero(t, r.sink.PublishedControlCount())
	assert.Empty(t, r.sink.UntrustedFolders())
	r.settle()
	assert.NotEmpty(t, r.prompt("Review the pull request."))
}
