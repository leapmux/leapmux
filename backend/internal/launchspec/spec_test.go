package launchspec

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"
	"golang.org/x/tools/go/packages"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
)

const reviewerID = "role00000000000000reviewer"

// findReviewer stands for the search of the command line and of the Worker.
func findReviewer(handle string) (string, error) {
	if handle == "reviewer" || handle == "id:"+reviewerID {
		return reviewerID, nil
	}
	return "", errors.New("there is no role " + handle)
}

func nameOfReviewer(id string) string {
	if id == reviewerID {
		return "reviewer"
	}
	return ""
}

func readSpec(t *testing.T, file string) (Spec, error) {
	t.Helper()
	var spec Spec
	err := yamlfile.Read([]byte(file), func(o *yamlfile.Object) { spec = Read(o) })
	return spec, err
}

// build reads a file and returns its launch.
func build(t *testing.T, file string) (*leapmuxv1.AgentLaunch, error) {
	t.Helper()
	spec, err := readSpec(t, file)
	require.NoError(t, err, file)
	return spec.Build(nil, findReviewer)
}

func requireSameLaunch(t *testing.T, want, got *leapmuxv1.AgentLaunch, file string) {
	t.Helper()
	require.True(t, proto.Equal(want, got), "want %v\n got %v\nfile:\n%s", want, got, file)
}

// roundTrip writes a launch as YAML and as JSON, and reads both files again.
func roundTrip(t *testing.T, launch *leapmuxv1.AgentLaunch) string {
	t.Helper()
	spec := FromLaunch(launch, nameOfReviewer)
	asYAML, err := yaml.Marshal(spec)
	require.NoError(t, err)
	asJSON, err := json.MarshalIndent(spec, "", "  ")
	require.NoError(t, err)
	for _, file := range []string{string(asYAML), string(asJSON)} {
		again, err := build(t, file)
		require.NoError(t, err, file)
		requireSameLaunch(t, launch, again, file)
	}
	return string(asYAML)
}

func worktree(branch, base string) *leapmuxv1.GitSetup {
	return &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CreateWorktree{CreateWorktree: &leapmuxv1.GitCreateWorktree{Branch: branch, BaseBranch: base}}}
}

func TestBuild_AndFromLaunch_GiveTheSameLaunch(t *testing.T) {
	t.Parallel()
	const file = `role: reviewer
provider: codex
model: gpt-6
effort: high
permission_mode: plan
options:
    fastMode: "true"
permissions: smart
working_dir: ~/src/api
additional_dirs:
    - /src/ui
    - '/src/a,b '
worktree: review/api
base_branch: origin/main
workspace_memory: false
`
	want := &leapmuxv1.AgentLaunch{
		RoleId:                 new(reviewerID),
		AgentProvider:          leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		Options:                map[string]string{"model": "gpt-6", "effort": "high", "permissionMode": "plan", "fastMode": "true"},
		PermissionPreset:       leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART,
		WorkingDir:             "~/src/api",
		AdditionalDirs:         []string{"/src/ui", "/src/a,b "},
		GitSetup:               worktree("review/api", "origin/main"),
		WithoutWorkspaceMemory: new(true),
	}

	got, err := build(t, file)
	require.NoError(t, err)
	requireSameLaunch(t, want, got, file)
	assert.Equal(t, file, roundTrip(t, want))
}

func TestBuild_AnEmptyFileStatesNothing(t *testing.T) {
	t.Parallel()
	got, err := build(t, "{}")
	require.NoError(t, err)
	requireSameLaunch(t, &leapmuxv1.AgentLaunch{}, got, "{}")
	assert.Nil(t, got.RoleId, "an absent role is the one of the source for a fork")
	assert.Nil(t, got.WithoutWorkspaceMemory)
	assert.Equal(t, "{}\n", roundTrip(t, &leapmuxv1.AgentLaunch{}))
	assert.Equal(t, Spec{}, FromLaunch(nil, nil))
}

// noFile lists each field of AgentLaunch that belongs to no file, with its reason.
var noFile = map[protoreflect.Name]string{
	"checkout_pin_id": "A pin belongs to one workspace on one Worker. The app states it together with the folder, and a file has the folder.",
	"default_options": "Suppresses launch-default fill-in at creation time only; stripped before storing on Automations and never written to a file.",
}

// inFile has a launch for each other field.
var inFile = map[protoreflect.Name]*leapmuxv1.AgentLaunch{
	"working_dir":              {WorkingDir: "/src"},
	"agent_provider":           {AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
	"options":                  {Options: map[string]string{"sandbox": "read-only"}},
	"git_setup":                {GitSetup: worktree("topic", "")},
	"permission_preset":        {PermissionPreset: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS},
	"default_permissions":      {DefaultPermissions: true},
	"scratch":                  {Scratch: true},
	"additional_dirs":          {WorkingDir: "/src", AdditionalDirs: []string{"/other"}},
	"role_id":                  {RoleId: new(reviewerID)},
	"without_workspace_memory": {WithoutWorkspaceMemory: new(true)},
}

// Without this test, a new choice of the launcher gets lost in each export, and nobody sees it.
func TestFile_KnowsEachFieldOfALaunch(t *testing.T) {
	t.Parallel()
	fields := (&leapmuxv1.AgentLaunch{}).ProtoReflect().Descriptor().Fields()
	for i := range fields.Len() {
		field := fields.Get(i)
		launch, has := inFile[field.Name()]
		reason := noFile[field.Name()]
		require.NotEqual(t, has, reason != "",
			"AgentLaunch.%s needs a key in launchspec.Spec and a launch in inFile, or a reason in noFile", field.Name())
		if has {
			require.True(t, launch.ProtoReflect().Has(field), "the launch for %s must have the field", field.Name())
			roundTrip(t, launch)
		}
	}
	assert.Equal(t, fields.Len(), len(inFile)+len(noFile), "a field that is gone stands in a list")
}

func TestFile_KnowsEachModeOfAGitSetup(t *testing.T) {
	t.Parallel()
	setups := map[protoreflect.Name][]*leapmuxv1.GitSetup{
		"create_worktree": {worktree("topic", ""), worktree("topic", "main")},
		"use_worktree": {
			{Mode: &leapmuxv1.GitSetup_UseWorktree{UseWorktree: &leapmuxv1.GitWorktreeSelector{Selector: &leapmuxv1.GitWorktreeSelector_Path{Path: "/src/wt"}}}},
			{Mode: &leapmuxv1.GitSetup_UseWorktree{UseWorktree: &leapmuxv1.GitWorktreeSelector{Selector: &leapmuxv1.GitWorktreeSelector_Path{Path: "branch:x"}}}},
			{Mode: &leapmuxv1.GitSetup_UseWorktree{UseWorktree: &leapmuxv1.GitWorktreeSelector{Selector: &leapmuxv1.GitWorktreeSelector_Branch{Branch: "topic"}}}},
		},
		"checkout_branch": {{Mode: &leapmuxv1.GitSetup_CheckoutBranch{CheckoutBranch: "\u2003topic"}}},
		"create_branch": {
			{Mode: &leapmuxv1.GitSetup_CreateBranch{CreateBranch: &leapmuxv1.GitCreateBranch{Name: "2026"}}},
			{Mode: &leapmuxv1.GitSetup_CreateBranch{CreateBranch: &leapmuxv1.GitCreateBranch{Name: "topic", BaseBranch: "main"}}},
		},
	}
	modes := (&leapmuxv1.GitSetup{}).ProtoReflect().Descriptor().Fields()
	for i := range modes.Len() {
		mode := modes.Get(i)
		require.NotEmpty(t, setups[mode.Name()], "GitSetup.%s needs a key in launchspec.Git", mode.Name())
		for _, setup := range setups[mode.Name()] {
			require.True(t, setup.ProtoReflect().Has(mode))
			roundTrip(t, &leapmuxv1.AgentLaunch{WorkingDir: "/src", GitSetup: setup})
		}
	}
}

func TestFromLaunch_KnowsEachProvider(t *testing.T) {
	t.Parallel()
	for _, provider := range agentlabels.AllProviders() {
		roundTrip(t, &leapmuxv1.AgentLaunch{AgentProvider: provider})
	}
	unknown := FromLaunch(&leapmuxv1.AgentLaunch{AgentProvider: 9999}, nil)
	_, err := unknown.Build(nil, nil)
	assert.ErrorContains(t, err, `unknown provider "9999"`, "a file never drops a program without a word")
}

func TestFromLaunch_TheRole(t *testing.T) {
	t.Parallel()
	names := func(name string) func(string) string { return func(string) string { return name } }
	for name, tc := range map[string]struct {
		id    string
		names func(string) string
		want  string
	}{
		"its name":                         {reviewerID, names("Reviewer"), "Reviewer"},
		"no role":                          {"", names("Reviewer"), "none"},
		"nobody knows the names":           {reviewerID, nil, "id:" + reviewerID},
		"nobody knows this one":            {reviewerID, names(""), "id:" + reviewerID},
		"a name that means no role":        {reviewerID, names("none"), "id:" + reviewerID},
		"a name that only looks like none": {reviewerID, names("None"), "None"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			spec := FromLaunch(&leapmuxv1.AgentLaunch{RoleId: &tc.id}, tc.names)
			assert.Equal(t, yamlfile.Of(tc.want), spec.Role)
		})
	}
}

// The Worker takes an empty option for one that nobody chose, and Build refuses it. So the file must not have it.
func TestFromLaunch_LeavesOutAnEmptyOption(t *testing.T) {
	t.Parallel()
	spec := FromLaunch(&leapmuxv1.AgentLaunch{Options: map[string]string{"model": "", "sandbox": "", "fastMode": "true"}}, nil)
	assert.Equal(t, Spec{Options: map[string]Text{"fastMode": yamlfile.Of("true")}}, spec)
}

func TestBuild_TheRole(t *testing.T) {
	t.Parallel()
	got, err := build(t, "role: ' reviewer '\n")
	require.NoError(t, err)
	assert.Equal(t, reviewerID, got.GetRoleId())

	none := Spec{Role: yamlfile.Of("none")}
	got, err = none.Build(nil, func(string) (string, error) { return "", errors.New("nobody searches for this") })
	require.NoError(t, err)
	require.NotNil(t, got.RoleId, "an absent role would be the one of the source for a fork")
	assert.Empty(t, got.GetRoleId())

	_, err = build(t, "model: opus\nrole: tester\n")
	fault, ok := errors.AsType[*yamlfile.Error](err)
	require.True(t, ok)
	assert.EqualError(t, fault, "line 2: there is no role tester")
	assert.EqualError(t, fault.Err, "there is no role tester", "the caller keeps the code of its own error")
}

// The command line reports each other fault before it connects, and it cannot search for a role by then.
func TestBuildWithoutRole(t *testing.T) {
	t.Parallel()
	spec := Spec{Role: yamlfile.Of("reviewer"), WorkingDir: yamlfile.Of("/src")}
	launch, err := spec.BuildWithoutRole(nil)
	require.NoError(t, err)
	assert.Nil(t, launch.RoleId)
	assert.Equal(t, "/src", launch.GetWorkingDir())

	spec.WorkingDir = yamlfile.Of(" ")
	_, err = spec.BuildWithoutRole(nil)
	assert.EqualError(t, err, "working_dir is empty")
}

func TestBuild_SaysTheLineOfAFault(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ file, want string }{
		"an empty working folder":           {"working_dir: ' '\n", "line 1: working_dir is empty"},
		"scratch with a folder":             {"working_dir: /a\nscratch: true\n", "line 2: scratch cannot be combined with working_dir"},
		"scratch with additional folders":   {"scratch: true\nadditional_dirs:\n  - /a\n", "line 3: scratch cannot be combined with additional_dirs"},
		"scratch with a worktree":           {"scratch: true\nworktree: x\n", "line 2: scratch cannot be combined with worktree"},
		"scratch with a base branch":        {"scratch: true\nbase_branch: x\n", "line 2: scratch cannot be combined with base_branch"},
		"an empty additional folder":        {"working_dir: /a\nadditional_dirs:\n  - ''\n", "line 3: an additional directory is empty"},
		"an additional folder twice":        {"working_dir: /a\nadditional_dirs:\n  - /b\n  - /b\n", "line 4: choose each directory only once"},
		"the working folder twice":          {"working_dir: /a\nadditional_dirs: [/a]\n", "line 2: choose each directory only once"},
		"only additional folders":           {"additional_dirs: [/a]\n", "line 1: additional_dirs requires working_dir"},
		"an empty model":                    {"model: ''\n", "line 1: model is empty"},
		"an empty option":                   {"options:\n  sandbox: ''\n", "line 2: options.sandbox is empty"},
		"an option without an ID":           {"options:\n  '': x\n", `line 2: "" is not the ID of an option`},
		"an option with padding":            {"options:\n  ' model': x\n", `line 2: " model" is not the ID of an option`},
		"the model twice":                   {"model: a\noptions:\n  model: b\n", `line 3: option "model" is set more than once, by model and options.model; set it exactly once`},
		"the permission mode twice":         {"options:\n  permissionMode: plan\npermission_mode: plan\n", `line 3: option "permissionMode" is set more than once, by permission_mode and options.permissionMode; set it exactly once`},
		"an empty preset":                   {"permissions: ''\n", "line 1: permissions is empty"},
		"an unknown preset":                 {"permissions: yolo\n", `line 1: permissions is "yolo"; use smart, bypass, or default`},
		"an empty role":                     {"role: ''\n", "line 1: role is empty"},
		"an empty provider":                 {"provider: ''\n", "line 1: provider is empty"},
		"an unknown provider":               {"provider: clippy\n", `line 1: unknown provider "clippy"`},
		"a base branch alone":               {"base_branch: main\n", "line 1: base_branch needs worktree or new_branch"},
		"a base branch with a checkout":     {"checkout: x\nbase_branch: main\n", "line 2: base_branch applies only to worktree and new_branch"},
		"a base branch with a present tree": {"use_worktree: /wt\nbase_branch: main\n", "line 2: base_branch applies only to worktree and new_branch"},
		"two branches":                      {"worktree: a\nnew_branch: b\n", "line 2: worktree and new_branch exclude each other"},
		"four branches":                     {"new_branch: a\ncheckout: b\nuse_worktree: c\nworktree: d\n", "line 4: worktree and use_worktree and checkout and new_branch exclude each other"},
		"an empty branch":                   {"worktree: ' '\n", "line 1: worktree is empty"},
		"an empty worktree path":            {"use_worktree: 'path: '\n", "line 1: the worktree path is empty"},
		"an empty worktree branch":          {"use_worktree: 'branch:'\n", "line 1: the worktree branch is empty"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := build(t, tc.file)
			fault, ok := errors.AsType[*yamlfile.Error](err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, tc.want, fault.Error())
		})
	}
}

// These files look like the ones above, and nothing in them is wrong.
func TestBuild_AcceptsWhatIsNoContradiction(t *testing.T) {
	t.Parallel()
	for _, file := range []string{
		"scratch: false\nworking_dir: /a\n",
		"additional_dirs: []\n",
		"additional_dirs: []\nscratch: true\n",
		"options: {}\n",
		"permissions: smart\npermission_mode: plan\n", // The Worker compares the two.
		"worktree: x\nbase_branch: ''\n",
	} {
		_, err := build(t, file)
		assert.NoError(t, err, file)
	}
}

func TestBuild_AnUnknownProviderListsTheKnownOnes(t *testing.T) {
	t.Parallel()
	_, err := build(t, "provider: clippy\n")
	fault, ok := errors.AsType[*yamlfile.Error](err)
	require.True(t, ok)
	assert.True(t, strings.HasPrefix(fault.Hint, "accepted values: "), fault.Hint)
	assert.Contains(t, fault.Hint, "claude")
}

// A key of a tab, such as pinned, belongs to no launch.
func TestRead_RefusesAKeyThatBelongsToNoLaunch(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"pinned", "title", "prefer_permissions", "checkout_pin_id"} {
		_, err := readSpec(t, "model: opus\n"+key+": true\n")
		assert.EqualError(t, err, `line 2: the file has no key "`+key+`"`)
	}
}

// The names of the flags arrive in each message, and a flag has no line.
func TestBuild_SpellsTheNamesOfTheCaller(t *testing.T) {
	t.Parallel()
	names := func(key string) string { return "<" + key + ">" }
	text := yamlfile.Of[string]
	for want, spec := range map[string]Spec{
		"<working_dir> is empty":                       {WorkingDir: text("")},
		"<scratch> cannot be combined with <checkout>": {Scratch: yamlfile.Of(true), Git: Git{Checkout: text("x")}},
		"<additional_dirs> requires <working_dir>":     {AdditionalDirs: []Text{text("/a")}},
		"<effort> is empty":                            {OptionSet: OptionSet{Effort: text(" ")}},
		`option "effort" is set more than once, by <effort> and <options.effort>; set it exactly once`: {OptionSet: OptionSet{Effort: text("low"), Options: map[string]Text{"effort": text("high")}}},
		`<permissions> is "x"; use smart, bypass, or default`:                                          {Permissions: text("x")},
		"<permissions> default cannot be combined with <permission_mode>":                              {Permissions: text("default"), OptionSet: OptionSet{PermissionMode: text("plan")}},
		"<role> is empty": {Role: text("")},
		"<base_branch> needs <worktree> or <new_branch>": {Git: Git{BaseBranch: text("main")}},
		"<worktree> and <checkout> exclude each other":   {Git: Git{Worktree: text("a"), Checkout: text("b")}},
		`unknown <provider> "clippy"`:                    {Provider: text("clippy")},
	} {
		_, err := spec.BuildWithoutRole(names)
		assert.EqualError(t, err, want)
	}
}

func TestBuild_DefaultPermissions(t *testing.T) {
	t.Parallel()
	spec := Spec{Permissions: yamlfile.Of("default")}
	launch, err := spec.Build(nil, nil)
	require.NoError(t, err)
	assert.True(t, launch.GetDefaultPermissions())
	assert.Zero(t, launch.GetPermissionPreset())
}

// A fork gets its folder from the agent that it copies, so its additional folders need no other one.
func TestBuild_AForkInheritsItsFolder(t *testing.T) {
	t.Parallel()
	spec := Spec{AdditionalDirs: []Text{yamlfile.Of("/a")}, InheritsFolder: true}
	launch, err := spec.Build(nil, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"/a"}, launch.GetAdditionalDirs())
}

// The command line and the Worker both import this package, so it must not link either of them. gitutil stands below
// internal/worker, but it is a small package that the command line also uses.
func TestPackage_ImportsNeitherTheCommandLineNorTheWorker(t *testing.T) {
	t.Parallel()
	const module = "github.com/leapmux/leapmux/"
	allowed := map[string]bool{
		module + "internal/worker/gitutil":      true,
		module + "internal/worker/repoidentity": true, // From gitutil.
	}
	roots, err := packages.Load(&packages.Config{Mode: packages.NeedName | packages.NeedImports | packages.NeedDeps}, module+"internal/launchspec")
	require.NoError(t, err)
	require.Len(t, roots, 1)
	require.Empty(t, roots[0].Errors)
	linked := 0
	packages.Visit(roots, nil, func(p *packages.Package) {
		linked++
		for _, forbidden := range []string{"internal/cli", "internal/worker/", "internal/hub/"} {
			assert.False(t, strings.HasPrefix(p.PkgPath, module+forbidden) && !allowed[p.PkgPath], "launchspec links %s", p.PkgPath)
		}
	})
	assert.Greater(t, linked, 10, "the walk must reach the packages below")
}
