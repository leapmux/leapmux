package developertools

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnavailableSuggestionSkipsShellDiscovery(t *testing.T) {
	for _, choice := range []pb.SetupSuggestion{pb.SetupSuggestion_SETUP_SUGGESTION_CONSUMED, pb.SetupSuggestion_SETUP_SUGGESTION_MUTED} {
		t.Run(choice.String(), func(t *testing.T) {
			host, account := newTestHost(t)
			discoveries := 0
			host.config.Shells = func() shelldiscovery.Inventory {
				discoveries++
				return shelldiscovery.Inventory{}
			}
			require.NoError(t, withAccountLock(t.Context(), account, func() error {
				return savePrivateRecord(filepath.Join(account.stateRoot(), "state.pb"), &pb.SetupAccountState{Suggestions: choice}, false)
			}))
			claimed, err := host.ClaimSuggestion(t.Context())
			require.NoError(t, err)
			assert.False(t, claimed)
			assert.Zero(t, discoveries)
		})
	}
}

func TestActionableSuggestionDoesNotReadReceiptHistory(t *testing.T) {
	host, account := newTestHost(t)
	host.config.CommandSource = filepath.Join(account.Home, commandFilename("fixture"))
	testutil.WriteExecutable(t, host.config.CommandSource, "fixture CLI")
	_, principal, err := host.destination(t.Context())
	require.NoError(t, err)
	store := journalStore{account, principal}
	path := store.path(uuid.NewString())
	require.NoError(t, withAccountLock(t.Context(), account, func() error {
		return savePrivateBytes(path, []byte("unreadable receipt"), true)
	}))
	_, err = host.Inspect(t.Context(), nil)
	require.Error(t, err, "full inspection reads receipt history")

	claimed, err := host.ClaimSuggestion(t.Context())
	require.NoError(t, err)
	assert.True(t, claimed)
	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "unreadable receipt", string(contents))
}

func TestSuggestionDoesNotStartAShellToInspectItsProfile(t *testing.T) {
	host, account := newTestHost(t)
	host.config.CommandSource = ""
	host.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{filepath.Join(account.Home, "pwsh")}}
	}
	host.probeProfile = func(context.Context, Account, *shelldiscoveryProfileProbe) string {
		t.Fatal("an invitation to configure setup must not start a shell to resolve its profile")
		return ""
	}
	_, _, err := host.probeSuggestion(t.Context(), account)
	require.NoError(t, err)
}
