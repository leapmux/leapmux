package developertools

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func digestBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestSet_SingleCapabilityDryRunAndPartialFlush(t *testing.T) {
	t.Run("omitted capability unchanged and dry_run makes zero disk changes", func(t *testing.T) {
		h, a := newTestHost(t)
		src := filepath.Join(a.Home, commandFilename("leapmux-src"))
		testutil.WriteExecutable(t, src, "cli")
		h.cfg.CommandSource = src

		on := true
		dryResp, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{
			Terminal: &on,
			Agents:   &on,
			DryRun:   true,
		})
		require.NoError(t, err)
		assert.NotEmpty(t, dryResp.GetChanges())
		assert.NoFileExists(t, stateFilePath(a))
		assert.NoFileExists(t, filepath.Join(userCommandDir(a), commandFilename("leapmux")))
		assert.NoDirExists(t, filepath.Join(a.Home, ".agents", "skills", "leapmux"))

		// Enable only Terminal; Agents stays OFF.
		resp, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
		require.NoError(t, err)
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, resp.GetStatus().GetTerminal().GetState())
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, resp.GetStatus().GetAgents().GetState())

		// Enable only Agents; Terminal stays ON.
		resp, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Agents: &on})
		require.NoError(t, err)
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, resp.GetStatus().GetTerminal().GetState())
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, resp.GetStatus().GetAgents().GetState())
	})

	t.Run("unknown resolve_note_ids returns ErrInvalidArgument", func(t *testing.T) {
		h, _ := newTestHost(t)
		_, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{
			ResolveNoteIds: []string{"nonexistent:note"},
		})
		require.ErrorIs(t, err, ErrInvalidArgument)
	})

	t.Run("malformed state.json returns clear error", func(t *testing.T) {
		h, a := newTestHost(t)
		require.NoError(t, ensurePrivateDir(a.stateRoot()))
		require.NoError(t, atomicfile.WriteFileDurable(stateFilePath(a), []byte("{not json"), 0o600))
		_, err := h.Get(t.Context(), &pb.GetDeveloperToolsRequest{})
		require.ErrorContains(t, err, "parse developer tools settings")
	})

	t.Run("mid-run error flushes already-written managed_cli_paths via defer", func(t *testing.T) {
		h, a := newTestHost(t)
		src := filepath.Join(a.Home, commandFilename("leapmux-src"))
		testutil.WriteExecutable(t, src, "cli")
		h.cfg.CommandSource = src

		// Block ~/.agents/skills with a regular file so Agents fails AFTER Terminal CLI installs.
		require.NoError(t, os.MkdirAll(filepath.Join(a.Home, ".agents"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(a.Home, ".agents", "skills"), []byte("blocker"), 0o644))

		on := true
		_, err := h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on, Agents: &on})
		require.Error(t, err)

		// Managed CLI paths written before the Agents failure must be persisted in state.json.
		st, rErr := readAccountState(a)
		require.NoError(t, rErr)
		assert.True(t, st.TerminalEnabled)
		assert.Len(t, st.ManagedCLIPaths, 2)
	})

	t.Run("concurrent Set and RefreshOnStartup are race-free", func(t *testing.T) {
		h, a := newTestHost(t)
		src := filepath.Join(a.Home, commandFilename("leapmux-src"))
		testutil.WriteExecutable(t, src, "cli")
		h.cfg.CommandSource = src

		on := true
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, _ = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on, Agents: &on})
			}()
			go func() {
				defer wg.Done()
				_ = h.RefreshOnStartup(t.Context())
			}()
		}
		wg.Wait()

		resp, err := h.Get(t.Context(), &pb.GetDeveloperToolsRequest{})
		require.NoError(t, err)
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, resp.GetStatus().GetTerminal().GetState())
		assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, resp.GetStatus().GetAgents().GetState())
	})
}

func TestSet_EphemeralUnavailable(t *testing.T) {
	h, _ := newTestHost(t)
	h.cfg.Ephemeral = true

	resp, err := h.Get(t.Context(), &pb.GetDeveloperToolsRequest{})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE, resp.GetStatus().GetTerminal().GetState())
	assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE, resp.GetStatus().GetAgents().GetState())
	assert.NotEmpty(t, resp.GetStatus().GetTerminal().GetUnavailableReason())

	on := true
	_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
	require.ErrorIs(t, err, ErrEphemeral)
}
