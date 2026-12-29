package launch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLaunchVerification(t *testing.T) {
	t.Parallel()
	common := t.TempDir()
	info := filepath.Join(common, "info")
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	var calls []string
	changed := errors.New("changed")
	v := &Verification{
		GitCommonDir: common,
		VerifyDirectories: func() error {
			calls = append(calls, "directories")
			return changed
		},
		VerifyDestination: func(context.Context) error {
			calls = append(calls, "destination")
			return nil
		},
	}
	require.ErrorIs(t, v.Verify(canceled), context.Canceled)
	require.Empty(t, calls)
	writeErr, verifyErr := v.EnsureExcluded(t.TempDir())
	require.NoError(t, writeErr)
	require.ErrorIs(t, verifyErr, changed)
	require.NoDirExists(t, info)
	require.ErrorIs(t, v.Verify(t.Context()), changed)
	require.Equal(t, []string{"directories", "destination", "directories"}, calls)

	// A failed exclusion write is a warning. The destination check
	// must still run before the caller starts a process.
	v.VerifyDirectories = func() error { return nil }
	require.NoError(t, os.WriteFile(info, nil, 0600))
	writeErr, verifyErr = v.EnsureExcluded(t.TempDir())
	require.Error(t, writeErr)
	require.NoError(t, verifyErr)
	require.NoError(t, v.Verify(t.Context()))
	v.VerifyDestination = func(context.Context) error { return changed }
	require.ErrorIs(t, v.Verify(t.Context()), changed)
}
