//go:build darwin || linux

package developertools

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestSkillInventoryReportsTheDirectoryThatFailedInspection(t *testing.T) {
	h, account := fileTestHost(t)
	parent := filepath.Join(account.Home, ".agents")
	root := filepath.Join(parent, "skills")
	inspect := func() *pb.SetupOption {
		t.Helper()
		inventory, err := h.Inspect(t.Context(), nil)
		require.NoError(t, err)
		for _, option := range inventory.Options {
			if option.Key.GetSkillTarget() == "agents" {
				require.Equal(t, []string{root}, option.ResolvedPaths)
				return option
			}
		}
		t.Fatal("the inventory omitted the agents skill directory")
		return nil
	}
	require.True(t, inspect().Applicable)
	require.NoDirExists(t, parent)
	require.NoError(t, os.Mkdir(parent, 0o700))
	// Only this synthetic parent inside the private test home is group-writable.
	require.NoError(t, os.Chmod(parent, 0o770))
	option := inspect()
	require.False(t, option.Applicable)
	assert.Contains(t, option.Reason, parent)
	assert.Contains(t, option.Reason, "write")
	assert.NotContains(t, option.Reason, root)
	assert.NoDirExists(t, root)
}

func TestInventoryIsolatesAnUnrepresentableShellPath(t *testing.T) {
	h, a := fileTestHost(t)
	invalid := filepath.Join(a.Home, "invalid-\xff")
	h.config.Getenv = func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return invalid
		}
		return ""
	}
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{"/opt/fish", filepath.Join(invalid, "unsupported")}, Default: "/opt/fish"}
	}
	inventory, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	_, err = proto.Marshal(inventory)
	require.NoError(t, err)
	index := slices.IndexFunc(inventory.Options, func(o *pb.SetupOption) bool { return o.Key.GetCompletion() == pb.SetupShell_SETUP_SHELL_FISH })
	require.NotEqual(t, -1, index)
	option := inventory.Options[index]
	assert.False(t, option.Applicable)
	assert.Contains(t, option.Reason, "UTF-8")
	assert.Empty(t, option.ResolvedPaths)
	req, _ := reviewedRequest(t, h, &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS}})
	_, err = h.Apply(t.Context(), req)
	require.NoError(t, err)
	_, err = os.Lstat(invalid)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestInventoryIsolatesAnUnrepresentableSkillDirectory(t *testing.T) {
	h, a := fileTestHost(t)
	config := filepath.Join(a.Home, "private-\xff")
	old := filepath.Join(a.Home, ".claude")
	require.NoError(t, os.Mkdir(old, 0o700))
	applySkillSelection(t, h, selectOneSkill(a, "leapmux-review", "claude"))
	installed := filepath.Join(old, "skills", "leapmux-review", "SKILL.md")
	original, err := os.ReadFile(installed)
	require.NoError(t, err)
	h.config.Getenv = func(key string) string {
		if key == "CLAUDE_CONFIG_DIR" {
			return config
		}
		return ""
	}
	inventory, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	_, err = proto.Marshal(inventory)
	require.NoError(t, err)
	for _, target := range []string{"agents", "claude"} {
		i := slices.IndexFunc(inventory.Options, func(o *pb.SetupOption) bool { return o.Key.GetSkillTarget() == target })
		require.NotEqual(t, -1, i)
		option := inventory.Options[i]
		if target == "agents" {
			assert.True(t, option.Applicable)
			continue
		}
		assert.False(t, option.Applicable)
		assert.Empty(t, option.ResolvedPaths)
		assert.Contains(t, option.Reason, "UTF-8")
	}
	req, _ := reviewedRequest(t, h, &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS}})
	_, err = h.Apply(t.Context(), req)
	require.NoError(t, err)
	assertFileBytes(t, installed, string(original))
	assert.NoDirExists(t, filepath.Join(a.Home, "private-�"))
}
