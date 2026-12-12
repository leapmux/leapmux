package devtools

import (
	"errors"
	"os"
	"path/filepath"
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
			claimed, err := h.ClaimSuggestion(t.Context())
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

		claimed, err := h.ClaimSuggestion(t.Context())
		require.NoError(t, err)
		assert.True(t, claimed)
		assert.Zero(t, discoveries)

		// Second claim returns false without discovering shells.
		claimed, err = h.ClaimSuggestion(t.Context())
		require.NoError(t, err)
		assert.False(t, claimed)
		assert.Zero(t, discoveries)
	})

	t.Run("deliver error restores suggestion_claimed to false", func(t *testing.T) {
		h, a := newTestHost(t)
		boom := errors.New("delivery failed")
		claimed, err := h.PresentSuggestion(t.Context(), func() error { return boom })
		require.ErrorIs(t, err, boom)
		assert.False(t, claimed)

		st, err := readAccountState(a)
		require.NoError(t, err)
		assert.False(t, st.SuggestionClaimed)

		// Subsequent claim succeeds.
		claimed, err = h.ClaimSuggestion(t.Context())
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
		claimed, err := h.ClaimSuggestion(t.Context())
		require.NoError(t, err)
		assert.False(t, claimed)

		// Verify state.json exists and no legacy state.pb was written.
		assert.FileExists(t, stateFilePath(a))
		assert.NoFileExists(t, filepath.Join(a.stateRoot(), "state.pb"))
	})

	t.Run("ephemeral host never claims", func(t *testing.T) {
		h, a := newTestHost(t)
		h.cfg.Ephemeral = true
		claimed, err := h.ClaimSuggestion(t.Context())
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
