package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/solo/solotest"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/util/useronly"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type packagedSkillChoice struct {
	Label    string `json:"label"`
	Selected bool   `json:"selected"`
}

func packagedSkillChoices(t *testing.T, inventory *pb.InspectSetupResponse) []packagedSkillChoice {
	t.Helper()
	choices := []packagedSkillChoice{
		{Label: "Command-line tools"},
		{Label: "Shell completion"},
		{Label: "Agent Skills", Selected: true},
	}
	var skill, target bool
	for _, option := range inventory.Options {
		key := option.GetKey()
		switch key.GetOption().(type) {
		case *pb.SetupKey_SkillName:
			selected := key.GetSkillName() == "leapmux-review"
			skill = skill || selected
			choices = append(choices, packagedSkillChoice{Label: key.GetSkillName(), Selected: selected})
		case *pb.SetupKey_SkillTarget:
			selected := key.GetSkillTarget() == "agents"
			if selected {
				target = true
				require.Truef(t, option.Applicable, "cannot use the agents directory %v: %s", option.ResolvedPaths, option.Reason)
			}
			choices = append(choices, packagedSkillChoice{Label: key.GetSkillTarget() + " skill directory", Selected: selected})
		}
	}
	require.True(t, skill, "the package must include leapmux-review")
	require.True(t, target, "the inventory must include the agents directory")
	return choices
}

func checkPackagedSkillWindow(t *testing.T, checkout, cli, sidecar, home string) bool {
	t.Helper()
	skillRoot := filepath.Join(home, ".agents", "skills")
	stageNativeDirectory(t, skillRoot)
	stageNativeDirectory(t, nativeDeveloperToolsState(t, home))
	config, err := configPath()
	require.NoError(t, err)
	assertNativePath(t, filepath.Join(home, ".config", "leapmux", "desktop", "desktop.json"), config)
	stageNativeDirectory(t, filepath.Dir(config))

	inventory := nativeStatus(t, cli)
	assertNativePath(t, home, inventory.Home)
	choices, err := json.Marshal(packagedSkillChoices(t, inventory))
	require.NoError(t, err)
	choicesPath := filepath.Join(t.TempDir(), "skill choices.json")
	require.NoError(t, os.WriteFile(choicesPath, choices, 0o600))

	skill := filepath.Join(skillRoot, "leapmux-review", "SKILL.md")
	require.NoFileExists(t, skill)
	// Leave time for the independent sidecar check if the WebView stops responding.
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	var command *exec.Cmd
	var ownedMac *procutil.ProcessIdentity
	if runtime.GOOS == "darwin" {
		hub := solotest.Start(t)
		driver := filepath.Join("testdata", "native_setup_window.swift")
		app := launchNativeMacWindow(t, ctx, driver, filepath.Join(checkout, "LeapMux Desktop.app"))
		ownedMac = &app
		command = exec.CommandContext(ctx, "swift", driver, "drive", strconv.Itoa(app.PID), strconv.FormatInt(app.StartTime, 10), checkout, skill, hub.HubURL, choicesPath)
		command.Stdin = strings.NewReader(solotest.LoginPassword)
	} else {
		app := filepath.Join(filepath.Dir(sidecar), "LeapMuxDesktop.exe")
		command = exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-MTA", "-File", filepath.Join("testdata", "native_setup_window.ps1"), app, skill, choicesPath)
		// Solo's embedded Worker stores its skill policy below the Hub data directory.
		command.Env = append(command.Environ(), "LEAPMUX_HUB_DATA_DIR="+t.TempDir())
	}
	trace := strings.TrimSpace(string(nativeWindowOutput(t, command)))
	t.Log(trace)
	skipped, err := packagedWindowUnavailable(trace, ownedMac)
	require.NoError(t, err)
	if skipped {
		return false
	}
	require.Contains(t, trace, "PACKAGED_GUI_APPLIED")
	require.Equal(t, nativeDigest(t, filepath.Join(checkout, "skills", "leapmux-review", "SKILL.md")), nativeDigest(t, skill), "the reviewed file must match the bundled skill")
	entries, err := os.ReadDir(skillRoot)
	require.NoError(t, err)
	require.Len(t, entries, 1, "only the explicitly selected skill can be written")
	require.Equal(t, "leapmux-review", entries[0].Name())
	return true
}

func capturedNativeDirectory(t *testing.T, path string) os.FileInfo {
	t.Helper()
	dir, err := os.Open(path)
	require.NoError(t, err)
	defer func() { assert.NoError(t, dir.Close()) }()
	info, err := dir.Stat()
	require.NoError(t, err)
	return info
}

func removeNativeDirectory(path string, identity os.FileInfo, remove func(string) error) error {
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if identity == nil || !current.IsDir() || !os.SameFile(identity, current) {
		return errors.New("the directory no longer belongs to this fixture")
	}
	return remove(path)
}

func createNativeFixtureParent(t *testing.T, path string) {
	t.Helper()
	if info, err := os.Lstat(path); os.IsNotExist(err) {
		require.NotEqual(t, path, filepath.Dir(path), "the fixture volume must exist")
		createNativeFixtureParent(t, filepath.Dir(path))
		require.NoError(t, useronly.Mkdir(path))
		identity := capturedNativeDirectory(t, path)
		t.Cleanup(func() { assert.NoError(t, removeNativeDirectory(path, identity, os.Remove)) })
	} else {
		require.NoError(t, err)
		require.True(t, info.IsDir(), path)
		canonical, err := filepath.EvalSymlinks(path)
		require.NoError(t, err)
		assertNativePath(t, path, canonical)
	}
}

func stageNativeDirectory(t *testing.T, path string) {
	t.Helper()
	require.True(t, filepath.IsAbs(path), path)
	createNativeFixtureParent(t, filepath.Dir(path))
	var identity os.FileInfo
	preserveNativeEntry(t, path, func() error {
		return removeNativeDirectory(path, identity, os.RemoveAll)
	})
	require.NoError(t, useronly.Mkdir(path))
	identity = capturedNativeDirectory(t, path)
}

func TestPackagedSetupRestoresFixtureDirectoryBetweenAttempts(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	root := filepath.Join(home, "owned skills")
	require.NoError(t, os.Mkdir(root, 0o700))
	original := filepath.Join(root, "existing.md")
	require.NoError(t, os.WriteFile(original, []byte("pre-existing skill"), 0o600))
	rootIdentity := capturedNativeDirectory(t, root)
	policy := filepath.Join(home, "saved policy")
	require.NoError(t, os.Mkdir(policy, 0o700))
	state := filepath.Join(policy, "state.pb")
	require.NoError(t, os.WriteFile(state, []byte("pre-existing policy"), 0o600))
	policyIdentity := capturedNativeDirectory(t, policy)

	for _, attempt := range []string{"initial", "repeat"} {
		require.True(t, t.Run(attempt, func(t *testing.T) {
			stageNativeDirectory(t, root)
			stageNativeDirectory(t, policy)
			require.NoFileExists(t, original)
			require.NoFileExists(t, state)
			require.NoError(t, os.WriteFile(state, []byte("fixture policy"), 0o600))
			installed := filepath.Join(root, "leapmux-review", "SKILL.md")
			require.NoError(t, os.MkdirAll(filepath.Dir(installed), 0o700))
			require.NoError(t, os.WriteFile(installed, []byte("fixture skill"), 0o600))
		}))
		contents, err := os.ReadFile(original)
		require.NoError(t, err)
		require.Equal(t, "pre-existing skill", string(contents))
		require.NoDirExists(t, filepath.Join(root, "leapmux-review"))
		contents, err = os.ReadFile(state)
		require.NoError(t, err)
		require.Equal(t, "pre-existing policy", string(contents))
		require.True(t, os.SameFile(rootIdentity, capturedNativeDirectory(t, root)))
		require.True(t, os.SameFile(policyIdentity, capturedNativeDirectory(t, policy)))
	}
}

func TestPackagedSetupRemovesParentsCreatedForTheFixture(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	parent := filepath.Join(home, "missing parent")
	require.True(t, t.Run("install", func(t *testing.T) {
		root := filepath.Join(parent, "missing intermediate", "fixture")
		stageNativeDirectory(t, root)
		for _, directory := range []string{parent, filepath.Dir(root), root} {
			require.NoError(t, useronly.VerifyDirectory(directory))
		}
		require.NoError(t, os.WriteFile(filepath.Join(root, "installed"), []byte("fixture"), 0o600))
	}))
	require.NoDirExists(t, parent)
}

func TestPackagedSetupKeepsAnUnrecognizedReplacementDirectory(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "fixture")
	require.NoError(t, os.Mkdir(path, 0o700))
	identity := capturedNativeDirectory(t, path)
	moved := filepath.Join(home, "moved")
	require.NoError(t, os.Rename(path, moved))
	require.NoError(t, os.Mkdir(path, 0o700))
	file := filepath.Join(path, "unrecognized")
	require.NoError(t, os.WriteFile(file, []byte("keep"), 0o600))

	require.ErrorContains(t, removeNativeDirectory(path, identity, os.RemoveAll), "no longer belongs to this fixture")
	contents, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, "keep", string(contents))
	require.DirExists(t, moved)
}

func TestPackagedSetupSelectsOneSkillAndOneDirectory(t *testing.T) {
	inventory := &pb.InspectSetupResponse{Options: []*pb.SetupOption{
		{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillName{SkillName: "leapmux"}}, SelectedByDefault: true},
		{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillName{SkillName: "leapmux-review"}}, SelectedByDefault: true},
		{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillTarget{SkillTarget: "agents"}}, Applicable: true},
		{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillTarget{SkillTarget: "claude"}}, Applicable: true, SelectedByDefault: true},
	}}
	require.Equal(t, []packagedSkillChoice{
		{Label: "Command-line tools"},
		{Label: "Shell completion"},
		{Label: "Agent Skills", Selected: true},
		{Label: "leapmux"},
		{Label: "leapmux-review", Selected: true},
		{Label: "agents skill directory", Selected: true},
		{Label: "claude skill directory"},
	}, packagedSkillChoices(t, inventory))
}
