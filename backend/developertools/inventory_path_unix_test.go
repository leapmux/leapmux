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
