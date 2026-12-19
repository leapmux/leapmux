package hermes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// trustFixture is an agent in a Git project, with the profile home that its
// gateway states.
type trustFixture struct {
	agent *Agent
	sink  *agenttest.ControlSink
	root  string
	home  string
	ran   [][]string
}

func newTrustFixture(t *testing.T, config string, skills ...string) *trustFixture {
	t.Helper()
	f := &trustFixture{sink: &agenttest.ControlSink{}, root: testutil.NewGitRepo(t), home: t.TempDir()}
	for _, skill := range skills {
		agenttest.WriteFixtureFile(t, filepath.Join(f.root, skill, "SKILL.md"), "---\nname: x\n---\n")
	}
	f.config(t, config)
	f.agent = newAgent(agent.Options{AgentID: "agent-1", WorkingDir: f.root}, agent.NewProviderServices(f.sink), hermesCLI{}, testutil.NewQuartzMock(t))
	f.agent.gateway = &gatewayClient{profileID: f.home}
	f.agent.sessionID = testSession
	f.agent.cli.run = func(_ context.Context, run providerkit.CLIRun) ([]byte, error) {
		f.ran = append(f.ran, run.Args)
		f.config(t, "skills:\n  trusted_project_dirs:\n    - "+f.root+"\n")
		return []byte("Trusted."), nil
	}
	return f
}

func (f *trustFixture) config(t *testing.T, content string) {
	t.Helper()
	if content != "" {
		agenttest.WriteFixtureFile(t, filepath.Join(f.home, "config.yaml"), content)
	}
}

func (f *trustFixture) answer(decision string) error {
	request := f.sink.LastPublishedControl()
	return f.agent.SendRawInput(f.sink.Answer(request.RequestID, agent.ControlResponseEnvelope(request.RequestID, map[string]string{"decision": decision})))
}

func TestAProjectWithUntrustedSkillsIsAsked(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, "", ".hermes/skills/deploy")
	f.agent.checkWorkspaceTrust()
	require.Equal(t, 1, f.sink.PublishedControlCount())
	agenttest.AssertPublishedControlKeys(t, hermesProvider{}, f.sink)
	assert.Contains(t, string(f.sink.LastPublishedControl().Payload), "skills")
	require.NoError(t, f.answer("trust"))
	require.Len(t, f.ran, 1)
	assert.Equal(t, []string{"skills", "trust"}, f.ran[0][:2])
	assert.True(t, agenttest.SamePath(t, f.root, f.ran[0][2]))
	trusted, err := trustHost{f.agent}.WorkspaceTrusted()
	require.NoError(t, err)
	assert.True(t, trusted)
	f.agent.checkWorkspaceTrust()
	assert.Equal(t, 1, f.sink.PublishedControlCount())
}

func TestWorkspaceTrusted(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		config string
		skills []string
		want   bool
		fails  string
	}{
		"no skills":                  {want: true},
		"an untrusted skill":         {skills: []string{".hermes/skills/deploy"}},
		"a shared skill directory":   {skills: []string{".agents/skills/team/deploy"}},
		"another project is trusted": {skills: []string{".hermes/skills/deploy"}, config: "skills:\n  trusted_project_dirs: [/elsewhere]\n"},
		"a list":                     {skills: []string{".hermes/skills/deploy"}, config: "skills:\n  trusted_project_dirs:\n    - /elsewhere\n    - ROOT\n", want: true},
		"one path":                   {skills: []string{".hermes/skills/deploy"}, config: "skills:\n  trusted_project_dirs: ROOT\n", want: true},
		"skills of projects are off": {skills: []string{".hermes/skills/deploy"}, config: "skills:\n  project_discovery: false\n", want: true},
		"skills of projects are on":  {skills: []string{".hermes/skills/deploy"}, config: "skills:\n  project_discovery: true\n"},
		"a broken configuration":     {skills: []string{".hermes/skills/deploy"}, config: "api_key: secret\n  bad: [", fails: "not valid YAML"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newTrustFixture(t, "", tc.skills...)
			f.config(t, strings.ReplaceAll(tc.config, "ROOT", f.root))
			trusted, err := trustHost{f.agent}.WorkspaceTrusted()
			if tc.fails != "" {
				require.ErrorContains(t, err, tc.fails)
				assert.NotContains(t, err.Error(), "secret", "the file can hold credentials")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, trusted)
		})
	}
}

func TestATrustThatHermesDoesNotKeep(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, "", ".hermes/skills/deploy")
	f.agent.cli.run = func(context.Context, providerkit.CLIRun) ([]byte, error) {
		return nil, errors.New("exit status 1: managed")
	}
	require.ErrorContains(t, trustHost{f.agent}.TrustWorkspace(), "managed")
	f.agent.cli.run = func(context.Context, providerkit.CLIRun) ([]byte, error) { return nil, nil }
	require.ErrorContains(t, trustHost{f.agent}.TrustWorkspace(), "do not list the project")
	f.agent.workingDir = t.TempDir()
	require.ErrorContains(t, trustHost{f.agent}.TrustWorkspace(), "no longer a Git project")
	f.agent.checkWorkspaceTrust()
	assert.Zero(t, f.sink.PublishedControlCount(), "a folder without Git has no project skills")
}

func TestAProfileThatTheGatewayDoesNotState(t *testing.T) {
	t.Parallel()
	_, err := readProfileConfig("")
	require.ErrorContains(t, err, "no profile home")
	config, err := readProfileConfig(t.TempDir())
	require.NoError(t, err, "a profile without a file has the defaults")
	assert.Empty(t, config.Skills.trustedDirs())
	home := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(home, "config.yaml"), 0o700))
	_, err = readProfileConfig(home)
	require.ErrorContains(t, err, "read the Hermes configuration")
}

func TestProjectRoot(t *testing.T) {
	t.Parallel()
	root := testutil.NewGitRepo(t)
	nested := filepath.Join(root, "a", "b")
	require.NoError(t, os.MkdirAll(nested, 0o700))
	assert.True(t, agenttest.SamePath(t, root, projectRoot(nested)))
	assert.Empty(t, projectRoot(t.TempDir()))
	assert.Empty(t, projectRoot(filepath.Join(root, "absent")))
}

func TestTheHomeDirectoryIsNoProject(t *testing.T) {
	home := testutil.NewGitRepo(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	assert.Empty(t, projectRoot(home))
}

func TestTrustedDirsExpandTheHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PROJECTS", "/srv/projects")
	profile := t.TempDir()
	agenttest.WriteFixtureFile(t, filepath.Join(profile, "config.yaml"), "skills:\n  trusted_project_dirs: ['~/one', ' $PROJECTS/two ']\n")
	config, err := readProfileConfig(profile)
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(home, "one"), "/srv/projects/two"}, config.Skills.trustedDirs())
}

func TestSameDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	assert.True(t, sameDirectory(dir, dir+string(filepath.Separator)))
	assert.False(t, sameDirectory(dir, ""))
	assert.False(t, sameDirectory("", ""))
	assert.False(t, sameDirectory(dir, t.TempDir()))
	assert.False(t, sameDirectory(dir, filepath.Join(dir, "absent")))
}
