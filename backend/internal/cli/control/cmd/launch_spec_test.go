package cmd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// launchWorker is a Worker with roles that opens agents. Every path is a folder there.
type launchWorker struct {
	*roleAgents
}

func (d launchWorker) DispatchWith(ctx context.Context, caller channel.Caller, r *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	switch r.GetMethod() {
	case leapmuxv1connect.WorkerFileServiceStatFileProcedure:
		in := &leapmuxv1.StatFileRequest{}
		_ = proto.Unmarshal(r.GetPayload(), in)
		writeProtoResponse(w, &leapmuxv1.StatFileResponse{Info: &leapmuxv1.FileInfo{IsDir: true}, CanonicalPath: in.GetPath()})
	default:
		d.roleAgents.DispatchWith(ctx, caller, r, w)
	}
}

func startLaunches(t *testing.T) (*fakeMemory, launchWorker, *recordingHub) {
	t.Helper()
	machine, agents := newRoleAgents(t)
	agents.info.Status = leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE
	worker := launchWorker{agents}
	machine.others = worker
	hub := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...).hub
	hub.layout = newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").st
	hub.onExecuteCommand = func(*leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
		return &leapmuxv1.LayoutCommandResult{}, nil
	}
	recordTemplateCalls(hub, &agents.creationPublicationDispatcher)
	return machine, worker, hub
}

func applyTabs(t *testing.T, file string, args ...string) cliOutcome {
	t.Helper()
	return runControlIn(t, file, append([]string{"workspace", "apply", "-", "--workspace", "id:" + ciWorkspace, "--worker", "id:worker-A", "--json"}, args...)...)
}

// One choice has one rule, whether a person states it with a flag or in a file.
func TestLaunch_TheFlagsAndAFileGiveOneLaunch(t *testing.T) {
	_, worker, _ := startLaunches(t)
	for name, tc := range map[string]struct {
		flags []string
		keys  string
	}{
		"every option": {
			[]string{"--provider", "claude", "--model", "opus", "--effort", "high", "--permission-mode", "plan", "--option", "fastMode=true", "--dir", "/src"},
			"provider: claude, model: opus, effort: high, permission_mode: plan, options: {fastMode: true}, working_dir: /src",
		},
		"padding around an option": {
			[]string{"--provider", "claude", "--model", " opus ", "--dir", "/src"},
			"provider: claude, model: ' opus ', working_dir: /src",
		},
		"a role with its program":   {[]string{"--role", "code reviewer", "--dir", "/src"}, "role: code reviewer, working_dir: /src"},
		"a role without a program":  {[]string{"--role", "tst2", "--dir", "/src"}, "role: tst2, working_dir: /src"},
		"a role and a program":      {[]string{"--role", "rev1", "--provider", "claude", "--dir", "/src"}, "role: rev1, provider: claude, working_dir: /src"},
		"no role":                   {[]string{"--role", "none", "--dir", "/src"}, "role: none, working_dir: /src"},
		"a preset":                  {[]string{"--permissions", "bypass", "--dir", "/src"}, "permissions: bypass, working_dir: /src"},
		"no workspace memory":       {[]string{"--no-workspace-memory", "--dir", "/src"}, "workspace_memory: false, working_dir: /src"},
		"the workspace memory":      {[]string{"--no-workspace-memory=false", "--dir", "/src"}, "workspace_memory: true, working_dir: /src"},
		"a scratch folder":          {[]string{"--scratch"}, "scratch: true"},
		"additional folders":        {[]string{"--dir", "/src", "--add-dir", "/a,b", "--add-dir", "/c "}, "working_dir: /src, additional_dirs: ['/a,b', '/c ']"},
		"a new worktree":            {[]string{"--dir", "/src", "--worktree", " topic", "--base", "main"}, "working_dir: /src, worktree: ' topic', base_branch: main"},
		"a new branch":              {[]string{"--dir", "/src", "--new-branch", "topic", "--base", "main"}, "working_dir: /src, new_branch: topic, base_branch: main"},
		"a present branch":          {[]string{"--dir", "/src", "--checkout", "topic"}, "working_dir: /src, checkout: topic"},
		"a worktree by its path":    {[]string{"--dir", "/src", "--use-worktree", "/src/wt"}, "working_dir: /src, use_worktree: /src/wt"},
		"a worktree by its branch":  {[]string{"--dir", "/src", "--use-worktree", "branch:topic"}, "working_dir: /src, use_worktree: 'branch:topic'"},
		"a worktree by path:<path>": {[]string{"--dir", "/src", "--use-worktree", "path:branch:x"}, "working_dir: /src, use_worktree: 'path:branch:x'"},
	} {
		t.Run(name, func(t *testing.T) {
			runControl(t, append([]string{"agent", "open", "--workspace", ciWorkspace, "--worker", "worker-A"}, tc.flags...)...).Data(t)
			fromFlags := worker.lastOpen(t).GetLaunch()
			applyTabs(t, "tabs: [{type: agent, "+tc.keys+"}]").Data(t)
			fromFile := worker.lastOpen(t).GetLaunch()
			assert.NotSame(t, fromFlags, fromFile)
			assert.True(t, proto.Equal(fromFlags, fromFile), "flags %v\n file %v", fromFlags, fromFile)
		})
	}
}

// A role that does not exist stops the command before the workspace changes. The error keeps its code and its hint.
func TestWorkspaceApply_FindsEachRoleFirst(t *testing.T) {
	machine, worker, hub := startLaunches(t)
	changes := 0
	execute := hub.onExecuteCommand
	hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
		changes++
		return execute(env)
	}

	failure := applyTabs(t, "tabs:\n  - {type: agent, provider: claude}\n  - type: agent\n    role: nope\n").requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, `line 4: there is no role "nope"`, failure.Message)
	assert.Equal(t, []string{`list the roles with "leapmux role list"`}, failure.Hints)
	assert.Zero(t, changes)
	assert.Empty(t, worker.recorded())

	machine.set(func() {
		machine.roles = append(machine.roles, &leapmuxv1.MemoryRoleView{RoleId: "rev1second00", Role: &leapmuxv1.MemoryRole{Name: "Second reviewer"}})
	})
	failure = applyTabs(t, "tabs:\n  - {type: agent, role: rev1}\n").requireFailure(t, cli.CodeAmbiguousTarget)
	assert.Equal(t, `line 2: "rev1" matches 2 roles`, failure.Message)
	assert.Len(t, failure.Candidates, 2)
	assert.Empty(t, worker.recorded())

	before := len(called[*leapmuxv1.ListMemoryRolesRequest](machine, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure))
	applyTabs(t, "tabs: [{type: agent, role: tester}, {type: agent, role: code reviewer}, {type: agent, role: none}, {type: agent}]").Data(t)
	assert.Len(t, called[*leapmuxv1.ListMemoryRolesRequest](machine, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure), before+1, "one list serves every tab of a Worker")
	var roles []*string
	for _, call := range worker.recorded() {
		roles = append(roles, call.in.(*leapmuxv1.OpenAgentRequest).GetLaunch().RoleId)
	}
	assert.Equal(t, []*string{new(testerRole), new(reviewerRole), new(""), nil}, roles)
}

func TestWorkspaceApply_RoleWithProviderLeavesProviderOpenAlsoWithAdditionalDirs(t *testing.T) {
	_, worker, _ := startLaunches(t)
	applyTabs(t, "tabs:\n  - type: agent\n    role: code reviewer\n    working_dir: /src\n    additional_dirs: [/extra]\n").Data(t)
	launch := worker.lastOpen(t).GetLaunch()
	assert.Equal(t, reviewerRole, launch.GetRoleId())
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, launch.GetAgentProvider(), "role picks the provider, so the CLI leaves it open")
	assert.Equal(t, []string{"/extra"}, launch.GetAdditionalDirs())
}

// An exported file opens the same agent again, with every choice that the file knows.
func TestWorkspaceExport_AnAgentComesBackTheSame(t *testing.T) {
	machine, worker, hub := startLaunches(t)
	agentID := fullTestID("agent")
	hub.layout = newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").
		tabOnWorker(agentID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).st
	export := func() string {
		t.Helper()
		out := runControlText(t, "workspace", "export", "id:"+ciWorkspace)
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		return out.Stdout
	}
	want := &leapmuxv1.AgentLaunch{
		AgentProvider: codexAgents, WorkingDir: "/src", RoleId: new(reviewerRole), WithoutWorkspaceMemory: new(true),
		Options: map[string]string{optionids.Model: "gpt-old", optionids.Effort: "low", "sandbox": "read-only", "tier": "fast"},
	}

	file := export()
	assert.Contains(t, file, "role: Code reviewer\n", "a person reads the name")
	assert.Contains(t, file, "workspace_memory: false\n")
	applyTabs(t, file).Data(t)
	hub.layoutOf = nil
	assert.True(t, proto.Equal(want, worker.lastOpen(t).GetLaunch()), "%v", worker.lastOpen(t).GetLaunch())

	// The same in JSON.
	out := runControlText(t, "workspace", "export", "id:"+ciWorkspace, "--style", "json")
	recordTemplateCalls(hub, &worker.creationPublicationDispatcher)
	applyTabs(t, out.Stdout).Data(t)
	hub.layoutOf = nil
	assert.True(t, proto.Equal(want, worker.lastOpen(t).GetLaunch()), "%v", worker.lastOpen(t).GetLaunch())

	machine.set(func() { machine.roles = machine.roles[1:] })
	file = export()
	assert.NotContains(t, file, "role:", "nobody can start an agent with a role that is gone")
	recordTemplateCalls(hub, &worker.creationPublicationDispatcher)
	applyTabs(t, file).Data(t)
	assert.Nil(t, worker.lastOpen(t).GetLaunch().RoleId)
}

func TestSpecOfAgent_WithoutAnAnswerTheRoleHasItsID(t *testing.T) {
	spec := specOfAgent(&leapmuxv1.AgentInfo{RoleId: reviewerRole, ScratchId: "private", WorkingDir: "/data/scratch"}, nil)
	assert.Equal(t, "id:"+reviewerRole, spec.Role.V)
	assert.False(t, spec.WorkingDir.Set, "the path of a scratch folder is private")
	assert.False(t, spec.WorkspaceMemory.Set)

	repoSpec := specOfAgent(&leapmuxv1.AgentInfo{RoleId: "repository:Reviewer", WorkingDir: "/src/repo"}, map[string]string{reviewerRole: "Code reviewer"})
	assert.Equal(t, "id:repository:Reviewer", repoSpec.Role.V)
}

func TestWorkspaceApply_TwoFoldersRepositoryRoles(t *testing.T) {
	machine, worker, _ := startLaunches(t)
	machine.set(func() {
		machine.rolesByDir = func(dir string) ([]*leapmuxv1.MemoryRoleView, *leapmuxv1.RoleFile) {
			switch dir {
			case "/repo/a":
				return []*leapmuxv1.MemoryRoleView{{RoleId: "repository:Alpha", Role: &leapmuxv1.MemoryRole{Name: "Alpha"}}}, &leapmuxv1.RoleFile{Path: "/repo/a/.leapmux/conf/roles.yaml"}
			case "/repo/b":
				return []*leapmuxv1.MemoryRoleView{{RoleId: "repository:Beta", Role: &leapmuxv1.MemoryRole{Name: "Beta"}}}, &leapmuxv1.RoleFile{Path: "/repo/b/.leapmux/conf/roles.yaml"}
			default:
				return nil, nil
			}
		}
	})
	applyTabs(t, "tabs:\n  - {type: agent, working_dir: /repo/a, role: Alpha}\n  - {type: agent, working_dir: /repo/b, role: Beta}\n").Data(t)
	var roles []string
	for _, call := range worker.recorded() {
		roles = append(roles, call.in.(*leapmuxv1.OpenAgentRequest).GetLaunch().GetRoleId())
	}
	assert.Equal(t, []string{"repository:Alpha", "repository:Beta"}, roles)
}

// A terminal tab prepares its folder with the same keys as an agent tab.
func TestWorkspaceApply_TheGitKeysOfATerminal(t *testing.T) {
	_, worker, _ := startLaunches(t)
	applyTabs(t, "tabs: [{type: terminal, working_dir: /src, checkout: topic, shell: zsh, initial_command: make}]").Data(t)
	calls := worker.recorded()
	request := calls[len(calls)-1].in.(*leapmuxv1.OpenTerminalRequest)
	assert.Equal(t, "topic", request.GetGitSetup().GetCheckoutBranch())
	assert.Equal(t, "/src", request.GetWorkingDir())
	assert.Equal(t, "zsh", request.GetShell())
	assert.Equal(t, "make", request.GetInitialCommand())
}

func TestParseWorkspaceTemplate_SaysTheLineOfAFault(t *testing.T) {
	t.Parallel()
	tooLong := strings.Repeat("x", contracts.MaxAgentInputItemBytes+1)
	for name, tc := range map[string]struct{ file, want string }{
		"a base branch of a terminal":      {"tabs:\n  - type: terminal\n    base_branch: main\n", "line 3: base_branch needs worktree or new_branch"},
		"a scratch folder of a file":       {"tabs:\n  - type: file\n    path: /a\n    scratch: true\n", `line 4: a file tab has no key "scratch"`},
		"a role of a terminal":             {"tabs:\n  - type: terminal\n    role: reviewer\n", `line 3: a terminal tab has no key "role"`},
		"an unknown key at the top":        {"title: Demo\ntab: []\n", `line 2: a workspace file has no key "tab"`},
		"an unknown key of the layout":     {"tree:\n  kind: leaf\n  tile: t1\n", `line 3: tree has no key "tile"`},
		"an unknown type":                  {"tabs:\n  - type: browser\n    url: https://example.com\n", `line 2: unsupported tab type "browser" (want agent, terminal, or file)`},
		"no type":                          {"tabs:\n  - title: x\n", `line 2: unsupported tab type "" (want agent, terminal, or file)`},
		"an empty first message":           {"tabs:\n  - type: agent\n    initial_message: ' '\n", "line 3: initial_message is empty"},
		"a first message that is too long": {"tabs:\n  - type: agent\n    initial_message: " + tooLong + "\n", fmt.Sprintf("line 3: initial_message holds %d bytes; one message holds at most %d bytes", len(tooLong), contracts.MaxAgentInputItemBytes)},
		"a number that is a text":          {"floating_windows:\n  - x: left\n", "line 2: x must be a number"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parseWorkspaceTemplate([]byte(tc.file))
			require.Error(t, err)
			assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
			assert.Equal(t, tc.want, cli.FromError(err).Message)
		})
	}
}

// A script reads some of these messages, and the docs have them. They name the flags and no line.
func TestAgentOpen_NamesTheFlagsOfAFault(t *testing.T) {
	clearRemoteEnv(t)
	for want, args := range map[string][]string{
		"--dir is empty": {"--dir", " "},
		"--scratch cannot be combined with --dir":      {"--scratch", "--dir", "/a"},
		"--scratch cannot be combined with --add-dir":  {"--scratch", "--add-dir", "/a"},
		"--scratch cannot be combined with --resume":   {"--scratch", "--resume", "s"},
		"--scratch cannot be combined with --worktree": {"--scratch", "--worktree", "x"},
		"--add-dir requires --dir":                     {"--add-dir", "/a"},
		"an additional directory is empty":             {"--dir", "/a", "--add-dir", ""},
		"choose each directory only once":              {"--dir", "/a", "--add-dir", "/a"},
		"--model is empty":                             {"--model", " "},
		`option "effort" is set more than once, by --effort and --option effort; set it exactly once`: {"--effort", "high", "--option", "effort=low"},
		`option "sandbox" is set more than once, by two --option; set it exactly once`:                {"--option", "sandbox=a", "--option", "sandbox=b"},
		`--permissions is "x"; use smart, bypass, or default`:                                         {"--permissions", "x"},
		"--permissions default cannot be combined with --permission-mode":                             {"--permissions", "default", "--permission-mode", "plan"},
		"--role is empty":                                    {"--role", ""},
		"--base needs --worktree or --new-branch":            {"--base", "main"},
		"--base applies only to --worktree and --new-branch": {"--checkout", "x", "--base", "main"},
		"--worktree and --use-worktree exclude each other":   {"--use-worktree", "/a", "--worktree", "x"},
		"--new-branch is empty":                              {"--new-branch", ""},
		"the worktree path is empty":                         {"--use-worktree", "path:"},
		`unknown --provider "clippy"`:                        {"--provider", "clippy"},
	} {
		failure := runControl(t, append([]string{"agent", "open", "--hub", "https://stub.invalid"}, args...)...).requireFailure(t, cli.CodeUsage)
		assert.Equal(t, want, failure.Message)
	}
	failure := runControl(t, "agent", "open", "--provider", "clippy", "--hub", "https://stub.invalid").requireFailure(t, cli.CodeUsage)
	require.Len(t, failure.Hints, 1)
	assert.Contains(t, failure.Hints[0], "accepted values:")
}

// A script passes an empty variable for a choice that it leaves to the Worker.
func TestAgentOpen_AnEmptyOptionFlagStatesNothing(t *testing.T) {
	_, worker, _ := startLaunches(t)
	runControl(t, "agent", "open", "--workspace", ciWorkspace, "--worker", "worker-A", "--dir", "/src",
		"--provider", "", "--model", "", "--effort", "", "--permission-mode", "", "--worktree", "topic", "--base", "").Data(t)
	launch := worker.lastOpen(t).GetLaunch()
	assert.Empty(t, launch.GetOptions())
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, launch.GetAgentProvider(), "the only program of the Worker")
	assert.Empty(t, launch.GetGitSetup().GetCreateWorktree().GetBaseBranch(), "the current branch")
}

// Each key of a file that a flag can state has the name of a flag that exists.
func TestLaunchFlagName_NamesAFlag(t *testing.T) {
	flags := captureInvocationFromRealLeaf(t, findSubcommand(t, newAgentCommand(), "open")).Command.Flags()
	for _, key := range []string{
		"role", "provider", "model", "effort", "permission_mode", "permissions", "working_dir", "scratch",
		"additional_dirs", "worktree", "use_worktree", "checkout", "new_branch", "base_branch",
	} {
		name := strings.TrimPrefix(launchFlagName(key), "--")
		assert.NotNil(t, flags.Lookup(name), "%s: --%s", key, name)
	}
	assert.Equal(t, "--option sandbox", launchFlagName("options.sandbox"))
	var names []string
	flags.VisitAll(func(flag *pflag.Flag) { names = append(names, flag.Name) })
	assert.True(t, slices.Contains(names, "option"))
}

func TestSpecError(t *testing.T) {
	t.Parallel()
	require.NoError(t, specError(nil))
	other := errors.New("other")
	assert.Same(t, other, specError(other))

	usage := cli.FromError(specError(&yamlfile.Error{Line: 2, Message: "x is empty", Hint: "write one"}))
	assert.Equal(t, cli.CodeUsage, usage.Code)
	assert.Equal(t, "line 2: x is empty", usage.Message)
	assert.Equal(t, []string{"write one"}, usage.Hints)

	missing := cli.Newf(cli.CodeNotFound, "there is no role").WithHint("list them")
	found := cli.FromError(specError(&yamlfile.Error{Line: 2, Err: missing}))
	assert.Equal(t, cli.CodeNotFound, found.Code)
	assert.Equal(t, "line 2: there is no role", found.Message)
	assert.Equal(t, []string{"list them"}, found.Hints)
	assert.Equal(t, "there is no role", missing.Message, "the first error does not change")
	assert.Same(t, missing, specError(&yamlfile.Error{Err: missing}), "a flag has no line")
}
