package antigravity

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentDirectories(t *testing.T) {
	t.Parallel()
	agenttest.CheckDirectories(t, Registration(), agent.DirectorySupport{Fresh: true, Resume: true, Fork: true})
}

func TestAntigravityAdditionalDirectoryCascadeConfig(t *testing.T) {
	t.Parallel()
	roots := []string{"/workspace/primary", "/workspace/extra"}

	defaultCfg := cascadeConfigForToken("MODEL", roots, nil)
	defaultPerms := defaultCfg["plannerConfig"].(map[string]any)["toolConfig"].(map[string]any)["permissionConfig"].(map[string]any)
	assert.Equal(t, map[string]any{
		"allow": []string{"read_file(/workspace/primary)", "read_file(/workspace/extra)"},
	}, defaultPerms["effectiveGrants"])

	autoCfg := cascadeConfigForToken("MODEL", roots, &autoPermissionSettings{Allow: []string{"command(git)"}})
	autoPerms := autoCfg["plannerConfig"].(map[string]any)["toolConfig"].(map[string]any)["permissionConfig"].(map[string]any)
	assert.Equal(t, map[string]any{
		"ask":   []string{"write_file(/)"},
		"allow": []string{"read_file(/workspace/primary)", "read_file(/workspace/extra)"},
	}, autoPerms["defaultGrants"])
	assert.Equal(t, map[string]any{
		"allow": []string{
			"read_file(/workspace/primary)", "write_file(/workspace/primary)",
			"read_file(/workspace/extra)", "write_file(/workspace/extra)",
			"command(git)",
		},
	}, autoPerms["effectiveGrants"])
}

func TestAntigravityResolveWorkspacesDeduplicatesAndResolvesSymlinks(t *testing.T) {
	t.Parallel()
	primary := t.TempDir()
	extra := t.TempDir()
	alias := filepath.Join(t.TempDir(), "primary-link")
	require.NoError(t, os.Symlink(primary, alias))

	wantPrimary, err := filepath.EvalSymlinks(primary)
	require.NoError(t, err)
	wantExtra, err := filepath.EvalSymlinks(extra)
	require.NoError(t, err)

	got := resolveWorkspaces(primary, []string{"", alias, extra, extra})
	assert.Equal(t, []string{wantPrimary, wantExtra}, got)

	missing := filepath.Join(t.TempDir(), "not-created-yet")
	assert.Equal(t, []string{missing}, resolveWorkspaces("", []string{"", missing, missing}))
	assert.False(t, pathWithinAnyWorkspace(nil, filepath.Join(primary, "file.txt")))
}

func TestAntigravityClearContextPreservesAdditionalDirs(t *testing.T) {
	t.Parallel()
	a, _ := testAgent(t)
	primary := filepath.Join(t.TempDir(), "primary")
	extra := filepath.Join(t.TempDir(), "extra dir")
	a.workingDir = primary
	a.workspaces = []string{primary, extra}

	var gotURIs []any
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "StartCascade":
			var req map[string]any
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			gotURIs, _ = req["workspaceUris"].([]any)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"cascadeId":"fresh-cascade"}`))
		case languageServerService + "StreamAgentStateUpdates":
			w.Header().Set("Content-Type", connectJSONContentType)
			_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"status":"CASCADE_RUN_STATUS_IDLE","fullyIdle":true}}`)))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}
	})
	t.Cleanup(func() {
		a.streamCancel()
		a.streamWG.Wait()
	})

	newID, err := a.ClearContext("")
	require.NoError(t, err)
	assert.Equal(t, "fresh-cascade", newID)
	assert.Equal(t, []any{fileURI(primary), fileURI(extra)}, gotURIs)
}
