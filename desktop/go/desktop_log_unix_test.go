//go:build !windows

package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
)

// The Hub and the Worker of solo mode run in the sidecar, and solo.Start
// installs the process logger again. Their records must still reach the file, up
// to the last line of the process: the shell closes standard error before the
// sidecar stops.
func TestSoloSidecarLogsTheHubAndTheWorkerWithoutTheirSecrets(t *testing.T) {
	setUniqueSoloLocalListen(t)
	home := locallistentest.SandboxHome(t)
	path := filepath.Join(home, ".local", "state", "leapmux", "desktop", "logs", desktopLogID+".log")
	t.Setenv(contracts.EnvDesktopLogFile, path)
	s := startSidecarSession(t)
	s.writeFrame(t, connectSoloFrame(1))
	response := s.readResponse(t, 1)
	require.Empty(t, response.GetError(), "ConnectSolo must succeed\nstderr:\n%s", s.stderrM.String())
	s.waitStderr(t, "connected to hub")
	s.writeFrame(t, &desktoppb.Frame{Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
		Id:     2,
		Method: &desktoppb.Request_Shutdown{Shutdown: &desktoppb.ShutdownRequest{}},
	}}})
	s.dropAsDeadShell()
	s.waitExit(t)

	text := readText(t, path)
	for _, line := range []string{
		"desktop sidecar started",
		"worker connected",
		"connected to hub",
		"released the Hub runtime lease",
		"desktop sidecar stopped",
	} {
		assert.Contains(t, text, line)
	}
	secrets := storedSecrets(t, home)
	require.NotEmpty(t, secrets["auth_token"], "the solo Worker stores its token")
	require.NotEmpty(t, secrets["mlkem_private_key"], "the solo Worker stores its keys")
	for name, value := range secrets {
		assert.NotContains(t, text, value, "the log file holds %s", name)
	}
}

// storedSecrets collects each token and each private key that a JSON file below
// root holds.
func storedSecrets(t *testing.T, root string) map[string]string {
	t.Helper()
	secrets := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() || filepath.Ext(path) != ".json" {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var fields map[string]any
		if json.Unmarshal(data, &fields) != nil {
			return nil
		}
		for name, value := range fields {
			text, ok := value.(string)
			if ok && text != "" && (strings.HasSuffix(name, "_token") || strings.HasSuffix(name, "private_key")) {
				secrets[name] = text
			}
		}
		return nil
	}))
	return secrets
}
