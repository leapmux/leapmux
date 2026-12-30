package db

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	workerdbqueries "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestSaveAndClearDisplayName(t *testing.T) {
	t.Parallel()

	missingPath := filepath.Join(t.TempDir(), "worker.db")
	require.NoError(t, ClearDisplayName(t.Context(), missingPath))
	assert.NoFileExists(t, missingPath)

	require.NoError(t, SaveRegistrationSettings(t.Context(), missingPath, "Studio Mac", contracts.WorkerOSIconDarwin, leapmuxv1.WorkerColor_WORKER_COLOR_BLUE))
	assert.FileExists(t, missingPath)

	sqlDB, err := Open(missingPath, sqlitedb.Config{})
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()

	got, err := workerdbqueries.New(sqlDB).GetWorkerSettings(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "Studio Mac", got.DisplayName)
	assert.Equal(t, contracts.WorkerOSIconDarwin, got.Icon)
	require.NotNil(t, got.Color)
	assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_BLUE, *got.Color)

	// ClearDisplayName must clear only display_name and preserve icon and color.
	require.NoError(t, ClearDisplayName(t.Context(), missingPath))
	afterClear, err := workerdbqueries.New(sqlDB).GetWorkerSettings(t.Context())
	require.NoError(t, err)
	assert.Empty(t, afterClear.DisplayName)
	assert.Equal(t, contracts.WorkerOSIconDarwin, afterClear.Icon)
	require.NotNil(t, afterClear.Color)
	assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_BLUE, *afterClear.Color)

	// SaveDisplayName must preserve icon and color as well.
	require.NoError(t, SaveDisplayName(t.Context(), missingPath, "Renamed Mac"))
	afterSave, err := workerdbqueries.New(sqlDB).GetWorkerSettings(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "Renamed Mac", afterSave.DisplayName)
	assert.Equal(t, contracts.WorkerOSIconDarwin, afterSave.Icon)
	require.NotNil(t, afterSave.Color)
	assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_BLUE, *afterSave.Color)
}

func TestWorkerAppearanceSettings(t *testing.T) {
	t.Parallel()

	t.Run("DefaultIconForOS", func(t *testing.T) {
		assert.Equal(t, contracts.WorkerOSIconLinux, DefaultIconForOS("linux"))
		assert.Equal(t, contracts.WorkerOSIconDarwin, DefaultIconForOS("darwin"))
		assert.Equal(t, contracts.WorkerOSIconDarwin, DefaultIconForOS("macos"))
		assert.Equal(t, contracts.WorkerOSIconWindows, DefaultIconForOS("windows"))
		assert.Equal(t, contracts.WorkerOSIconFallback, DefaultIconForOS("freebsd"))
		assert.Equal(t, contracts.WorkerOSIconFallback, DefaultIconForOS(""))
	})

	t.Run("RandomWorkerColor stays within chromatic slots", func(t *testing.T) {
		for range 64 {
			c := RandomWorkerColor()
			assert.True(t, slices.Contains(contracts.WorkerColorRandomEligible, c), "expected chromatic color, got %v", c)
			assert.NotEqual(t, leapmuxv1.WorkerColor_WORKER_COLOR_NEUTRAL, c)
			assert.NotEqual(t, leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED, c)
		}
	})

	t.Run("ValidateWorkerIcon", func(t *testing.T) {
		valid := []string{
			"os:linux",
			"os:macos",
			"os:windows",
			"os:debian",
			"os:arch-linux",
			"platform:docker",
			"platform:kubernetes",
			"lucide:server",
			"lucide:cpu",
			"lucide:a",
			"lucide:arrow-up-0-1",
			"lucide:" + strings.Repeat("a", 64),
		}
		for _, icon := range valid {
			assert.NoError(t, ValidateWorkerIcon(icon), "expected valid icon %q", icon)
		}
		invalid := []string{
			"",
			"server",
			"os:freebsd",
			"os:unknown",
			"platform:",
			"platform:unknown",
			"platform:ubuntu",
			"os:docker",
			"os:LINUX",
			"lucide:",
			"lucide:Server",
			"lucide:1icon",
			"lucide:-bad",
			"lucide:../bad",
			"lucide:bad_name",
			"lucide:" + strings.Repeat("a", 65),
			"custom:rocket",
		}
		for _, icon := range invalid {
			assert.Error(t, ValidateWorkerIcon(icon), "expected invalid icon %q", icon)
		}
	})

	t.Run("ValidateWorkerColor and ParseWorkerColor", func(t *testing.T) {
		assert.Error(t, ValidateWorkerColor(leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED))
		assert.Error(t, ValidateWorkerColor(leapmuxv1.WorkerColor(99)))
		assert.NoError(t, ValidateWorkerColor(leapmuxv1.WorkerColor_WORKER_COLOR_RED))
		assert.NoError(t, ValidateWorkerColor(leapmuxv1.WorkerColor_WORKER_COLOR_NEUTRAL))

		for _, color := range []leapmuxv1.WorkerColor{
			leapmuxv1.WorkerColor_WORKER_COLOR_LIME,
			leapmuxv1.WorkerColor_WORKER_COLOR_MINT,
			leapmuxv1.WorkerColor_WORKER_COLOR_SKY,
			leapmuxv1.WorkerColor_WORKER_COLOR_ROSE,
		} {
			assert.NoError(t, ValidateWorkerColor(color))
			assert.Contains(t, contracts.WorkerColorRandomEligible, color)
			slug := strings.ToLower(strings.TrimPrefix(color.String(), "WORKER_COLOR_"))
			for _, token := range []string{slug, color.String()} {
				got, err := ParseWorkerColor(token)
				require.NoError(t, err)
				assert.Equal(t, color, got)
			}
		}

		got, err := ParseWorkerColor("blue")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_BLUE, got)

		got, err = ParseWorkerColor("  ORANGE  ")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_ORANGE, got)

		got, err = ParseWorkerColor("WORKER_COLOR_NEUTRAL")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_NEUTRAL, got)

		got, err = ParseWorkerColor("worker_color_teal")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_TEAL, got)

		_, err = ParseWorkerColor("")
		assert.Error(t, err)
		_, err = ParseWorkerColor("WORKER_COLOR_UNSPECIFIED")
		assert.Error(t, err)
		_, err = ParseWorkerColor("purple")
		assert.Error(t, err)
	})

	t.Run("EnsureAppearance seeds empty DB and is idempotent", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "worker.db")
		sqlDB, err := Open(dbPath, sqlitedb.Config{})
		require.NoError(t, err)
		defer func() { _ = sqlDB.Close() }()
		require.NoError(t, Migrate(t.Context(), sqlDB))

		first, err := EnsureAppearance(t.Context(), sqlDB, "linux")
		require.NoError(t, err)
		assert.Equal(t, contracts.WorkerOSIconLinux, first.Icon)
		assert.True(t, slices.Contains(contracts.WorkerColorRandomEligible, first.Color))

		// Second call with different goos keeps persisted icon and color unchanged.
		second, err := EnsureAppearance(t.Context(), sqlDB, "darwin")
		require.NoError(t, err)
		assert.Equal(t, first, second)
	})

	t.Run("EnsureAppearance repairs row with display_name only", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "worker.db")
		require.NoError(t, SaveDisplayName(t.Context(), dbPath, "Existing Box"))

		sqlDB, err := Open(dbPath, sqlitedb.Config{})
		require.NoError(t, err)
		defer func() { _ = sqlDB.Close() }()

		got, err := EnsureAppearance(t.Context(), sqlDB, "windows")
		require.NoError(t, err)
		assert.Equal(t, contracts.WorkerOSIconWindows, got.Icon)
		assert.True(t, slices.Contains(contracts.WorkerColorRandomEligible, got.Color))

		row, err := workerdbqueries.New(sqlDB).GetWorkerSettings(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "Existing Box", row.DisplayName)
		assert.Equal(t, got.Icon, row.Icon)
		require.NotNil(t, row.Color)
		assert.Equal(t, got.Color, *row.Color)
	})

	t.Run("SaveRegistrationSettings and EnsureRegistrationSettings validate and preserve persisted appearance", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "worker.db")
		assert.Error(t, SaveRegistrationSettings(t.Context(), dbPath, "Box", "invalid", leapmuxv1.WorkerColor_WORKER_COLOR_RED))
		assert.Error(t, SaveRegistrationSettings(t.Context(), dbPath, "Box", "lucide:rocket", leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED))
		assert.NoFileExists(t, dbPath)

		require.NoError(t, SaveRegistrationSettings(t.Context(), dbPath, "Box", "lucide:rocket", leapmuxv1.WorkerColor_WORKER_COLOR_TEAL))

		// Cleanup rerun without explicit flags must preserve the previously persisted settings.
		name, appearance, err := EnsureRegistrationSettings(t.Context(), dbPath, "linux", "", "", leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED)
		require.NoError(t, err)
		assert.Equal(t, "Box", name)
		assert.Equal(t, WorkerAppearance{Icon: "lucide:rocket", Color: leapmuxv1.WorkerColor_WORKER_COLOR_TEAL}, appearance)

		// Explicit overrides replace only the specified fields.
		name, appearance, err = EnsureRegistrationSettings(t.Context(), dbPath, "linux", "", "lucide:cpu", leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED)
		require.NoError(t, err)
		assert.Equal(t, "Box", name)
		assert.Equal(t, WorkerAppearance{Icon: "lucide:cpu", Color: leapmuxv1.WorkerColor_WORKER_COLOR_TEAL}, appearance)
	})
}
