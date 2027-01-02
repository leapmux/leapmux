package db

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestSaveComputerLocalOptInKeepsWhatTheCommandDoesNotState(t *testing.T) {
	t.Parallel()
	const (
		keep    = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_UNSPECIFIED
		off     = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF
		observe = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE
		control = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL
	)
	path := filepath.Join(t.TempDir(), "worker.db")
	_, err := ReadComputerPolicy(t.Context(), path)
	require.ErrorIs(t, err, sql.ErrNoRows)

	for i, step := range []struct {
		mode         leapmuxv1.ComputerPolicyMode
		download     *bool
		want         leapmuxv1.ComputerPolicyMode
		wantDownload bool
	}{
		{mode: keep, want: control, wantDownload: true},
		{mode: observe, download: new(false), want: observe},
		{mode: keep, want: observe},
		{mode: off, want: off},
		{mode: keep, download: new(true), want: control, wantDownload: true},
	} {
		now := time.UnixMilli(int64(i+1) * 1_000)
		saved, err := SaveComputerLocalOptIn(t.Context(), path, step.mode, step.download, now)
		require.NoError(t, err, i)
		assert.Equal(t, step.want, saved.LocalOptInCeiling, i)
		assert.Equal(t, step.want, saved.PolicyMode, i)
		assert.Equal(t, step.wantDownload, saved.AllowOpenh264Download, i)
		assert.Equal(t, now.UnixMilli(), saved.UpdatedAt.UnixMilli(), i)
		read, err := ReadComputerPolicy(t.Context(), path)
		require.NoError(t, err, i)
		assert.Equal(t, saved, read, i)
	}
}

// The mode of a user can be lower than the ceiling of the host, and both stay.
func TestSaveComputerLocalOptInKeepsALowerModeOfTheUser(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "worker.db")
	_, err := SaveComputerLocalOptIn(t.Context(), path, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, nil, time.UnixMilli(1_000))
	require.NoError(t, err)
	require.NoError(t, withMigratedDB(t.Context(), path, "lower the mode", func(sqlDB *sql.DB) error {
		_, err := sqlDB.ExecContext(t.Context(), "UPDATE computer_policy SET policy_mode = ?", int64(leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE))
		return err
	}))
	saved, err := SaveComputerLocalOptIn(t.Context(), path, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_UNSPECIFIED, new(true), time.UnixMilli(2_000))
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, saved.LocalOptInCeiling)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE, saved.PolicyMode)
}
