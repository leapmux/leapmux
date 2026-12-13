package devtools

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaimAndPresentSuggestion(t *testing.T) {
	for _, existing := range []string{"leapmux", "lmx", "managed", "unmanaged", "blocked"} {
		t.Run(existing, func(t *testing.T) {
			t.Parallel()
			h, a := newTestHost(t)
			dir := filepath.Join(a.Home, ".agents", "skills")
			switch existing {
			case "managed":
				_, err := skills.Install(dir, []string{"leapmux"}, skills.Options{})
				require.NoError(t, err)
			case "unmanaged", "blocked":
				if existing == "unmanaged" {
					dir = filepath.Join(dir, "leapmux", "SKILL.md")
				}
				require.NoError(t, os.MkdirAll(filepath.Dir(dir), 0o700))
				require.NoError(t, os.WriteFile(dir, []byte("user"), 0o600))
			default:
				require.NoError(t, os.MkdirAll(userCommandDir(a), 0o700))
				testutil.WriteExecutable(t, filepath.Join(userCommandDir(a), commandFilename(existing)), "user")
			}
			claimed, err := h.ClaimDesktopSuggestion(t.Context())
			require.NoError(t, err)
			assert.False(t, claimed)
			assert.NoFileExists(t, stateFilePath(a))
		})
	}
	t.Run("claims once on fresh home and skips shell discovery once claimed", func(t *testing.T) {
		h, _ := newTestHost(t)
		discoveries := 0
		h.cfg.Shells = func() shelldiscovery.Inventory {
			discoveries++
			return shelldiscovery.Inventory{}
		}

		claimed, err := h.ClaimDesktopSuggestion(t.Context())
		require.NoError(t, err)
		assert.True(t, claimed)
		assert.Zero(t, discoveries)

		// Second claim returns false without discovering shells.
		claimed, err = h.ClaimDesktopSuggestion(t.Context())
		require.NoError(t, err)
		assert.False(t, claimed)
		assert.Zero(t, discoveries)
	})

	t.Run("deliver error restores suggestion_claimed to false", func(t *testing.T) {
		h, a := newTestHost(t)
		boom := errors.New("delivery failed")
		claimed, err := h.PresentCLISuggestion(t.Context(), func() error { return boom })
		require.ErrorIs(t, err, boom)
		assert.False(t, claimed)

		st, err := readAccountState(a)
		require.NoError(t, err)
		assert.False(t, st.SuggestionClaimed)

		// Subsequent claim succeeds.
		claimed, err = h.ClaimDesktopSuggestion(t.Context())
		require.NoError(t, err)
		assert.True(t, claimed)
	})

	t.Run("returns false when either capability is already configured", func(t *testing.T) {
		h, a := newTestHost(t)
		src := filepath.Join(a.Home, commandFilename("leapmux-src"))
		testutil.WriteExecutable(t, src, "cli")
		h.cfg.CommandSource = src

		on := true
		_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Agents: &on})
		require.NoError(t, err)

		// Even if suggestion_claimed were manually reset, agentsConfigured suppresses claim.
		require.NoError(t, withAccountLock(t.Context(), a, func() error {
			st, err := readAccountState(a)
			if err != nil {
				return err
			}
			st.SuggestionClaimed = false
			return saveAccountState(a, st)
		}))
		claimed, err := h.ClaimDesktopSuggestion(t.Context())
		require.NoError(t, err)
		assert.False(t, claimed)

		// Verify state.json exists and no legacy state.pb was written.
		assert.FileExists(t, stateFilePath(a))
		assert.NoFileExists(t, filepath.Join(a.stateRoot(), "state.pb"))
	})

	t.Run("ephemeral host never claims", func(t *testing.T) {
		h, a := newTestHost(t)
		h.cfg.Ephemeral = true
		claimed, err := h.ClaimDesktopSuggestion(t.Context())
		require.NoError(t, err)
		assert.False(t, claimed)
		assert.NoDirExists(t, a.stateRoot())
	})
}

func TestSuggestionDoesNotStartShell(t *testing.T) {
	h, a := newTestHost(t)
	h.cfg.Shells = func() shelldiscovery.Inventory {
		t.Fatal("suggestion eligibility must not run shell discovery")
		return shelldiscovery.Inventory{}
	}
	eligible, _, err := h.suggestionEligible(t.Context(), a, true)
	require.NoError(t, err)
	assert.True(t, eligible)
	_, err = os.Stat(a.stateRoot())
	assert.True(t, os.IsNotExist(err))
}

func TestSuggestionDetectsCommandsOutsideLauncherPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix discovery directories and symlinks")
	}
	fixture := func(t *testing.T) (*Host, Account, string) {
		t.Helper()
		host, a := newTestHost(t)
		t.Setenv("PATH", userCommandDir(a))
		source := filepath.Join(a.Home, "source")
		testutil.WriteExecutable(t, source, "bundled")
		h := New(Config{Account: host.cfg.Account, Shells: host.cfg.Shells, CommandSource: source})
		bin := filepath.Join(a.Home, "bin")
		require.NoError(t, os.Mkdir(bin, 0o700))
		require.NoError(t, os.Symlink(source, filepath.Join(bin, "lmx")))
		return h, a, source
	}
	t.Run("either spelling suppresses Desktop invitation", func(t *testing.T) {
		h, a, _ := fixture(t)
		claimed, err := h.ClaimDesktopSuggestion(t.Context())
		require.NoError(t, err)
		assert.False(t, claimed)
		assert.NoFileExists(t, stateFilePath(a))
	})
	t.Run("foreign launcher winner preserves discovery for invitations", func(t *testing.T) {
		h, a, source := fixture(t)
		foreignBin := filepath.Join(a.Home, "foreign")
		require.NoError(t, os.Mkdir(foreignBin, 0o700))
		foreign := filepath.Join(foreignBin, "lmx")
		testutil.WriteExecutable(t, foreign, "other command")
		secondaryBin := filepath.Join(a.Home, "secondary")
		require.NoError(t, os.Mkdir(secondaryBin, 0o700))
		require.NoError(t, os.Symlink(source, filepath.Join(secondaryBin, "lmx")))
		t.Setenv("PATH", foreignBin+string(os.PathListSeparator)+secondaryBin)

		status, err := h.Get(t.Context(), nil)
		require.NoError(t, err)
		require.Len(t, status.Status.Terminal.CliCommands, 2)
		assert.Equal(t, filepath.Join(userCommandDir(a), "lmx"), status.Status.Terminal.CliCommands[1].Path)
		assert.Equal(t, cliMissing, status.Status.Terminal.CliCommands[1].State)
		eligible, _, err := h.suggestionEligible(t.Context(), a, false)
		require.NoError(t, err)
		assert.True(t, eligible, "CLI still offers setup when only one spelling exists")

		claimed, err := h.ClaimDesktopSuggestion(t.Context())
		require.NoError(t, err)
		assert.False(t, claimed)
		require.NoFileExists(t, stateFilePath(a))

		require.NoError(t, os.Symlink(source, filepath.Join(a.Home, "bin", "leapmux")))
		presented, err := h.PresentCLISuggestion(t.Context(), func() error {
			assert.Fail(t, "CLI offered setup despite discovering both commands")
			return nil
		})
		require.NoError(t, err)
		assert.False(t, presented)
		assert.NoFileExists(t, stateFilePath(a))
	})

	t.Run("both spellings suppress CLI invitation", func(t *testing.T) {
		h, a, source := fixture(t)
		eligible, _, err := h.suggestionEligible(t.Context(), a, false)
		require.NoError(t, err)
		assert.True(t, eligible, "CLI still offers setup when only one spelling exists")

		require.NoError(t, os.Symlink(source, filepath.Join(a.Home, "bin", "leapmux")))
		presented, err := h.PresentCLISuggestion(t.Context(), func() error {
			assert.Fail(t, "CLI offered setup despite discovering both commands")
			return nil
		})
		require.NoError(t, err)
		assert.False(t, presented)
		assert.NoFileExists(t, stateFilePath(a))
	})
}
