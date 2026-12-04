//go:build setup_e2e

package bootstrap

import (
	"log/slog"
	"os"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWireRecoversInterruptedSetupBeforeRestoringAgents(t *testing.T) {
	t.Setenv("LEAPMUX_SETUP_TEST_ROOT", "")
	for _, ephemeral := range []string{"0", "1"} {
		t.Run("ephemeral="+ephemeral, func(t *testing.T) {
			t.Setenv(sshworker.EphemeralSetupEnv, ephemeral)
			logPath := t.TempDir() + "/worker.log"
			output, err := os.Create(logPath)
			require.NoError(t, err)
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(output, nil)))
			t.Cleanup(func() { slog.SetDefault(previous); require.NoError(t, output.Close()) })
			wiring, _ := wireForTest(t, pb.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)
			require.NotNil(t, wiring.Service)
			data, err := os.ReadFile(logPath)
			require.NoError(t, err)
			if ephemeral == "1" {
				assert.NotContains(t, string(data), "the setup acceptance account is missing")
			} else {
				assert.Contains(t, string(data), "the setup acceptance account is missing")
			}
		})
	}
}
