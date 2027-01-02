package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"os"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	workerdbqueries "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// WorkerAppearance holds a Worker's persisted icon identifier and theme palette slot.
type WorkerAppearance struct {
	Icon  string
	Color leapmuxv1.WorkerColor
}

// DefaultIconForOS returns the prefixed OS icon ID for goos (such as runtime.GOOS),
// falling back to contracts.WorkerOSIconFallback for unrecognized operating systems.
func DefaultIconForOS(goos string) string {
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "linux":
		return contracts.WorkerOSIconLinux
	case "darwin", "macos":
		return contracts.WorkerOSIconDarwin
	case "windows":
		return contracts.WorkerOSIconWindows
	default:
		return contracts.WorkerOSIconFallback
	}
}

// RandomWorkerColor chooses a chromatic WorkerColor uniformly at random using crypto/rand.
func RandomWorkerColor() leapmuxv1.WorkerColor {
	choices := contracts.WorkerColorRandomEligible
	n, err := rand.Int(rand.Reader, big.NewInt(int64(len(choices))))
	if err != nil {
		return choices[0]
	}
	return choices[n.Int64()]
}

// ValidateWorkerIcon checks that icon matches a built-in OS or platform icon
// or a valid lucide:<kebab-name> identifier within the maximum length.
func ValidateWorkerIcon(icon string) error {
	if icon == "" {
		return errors.New("worker icon cannot be empty")
	}
	if len(icon) > contracts.WorkerIconMaxLength {
		return fmt.Errorf("worker icon exceeds %d characters", contracts.WorkerIconMaxLength)
	}
	if strings.HasPrefix(icon, contracts.WorkerIconPrefixOS) || strings.HasPrefix(icon, contracts.WorkerIconPrefixPlatform) {
		if slices.Contains(contracts.WorkerCustomIcons, icon) {
			return nil
		}
		return fmt.Errorf("unsupported built-in Worker icon %q", icon)
	}
	if name, ok := strings.CutPrefix(icon, contracts.WorkerIconPrefixLucide); ok {
		if len(name) == 0 {
			return fmt.Errorf("invalid lucide icon name in %q", icon)
		}
		if name[0] < 'a' || name[0] > 'z' {
			return fmt.Errorf("invalid lucide icon name in %q", icon)
		}
		for i := 1; i < len(name); i++ {
			c := name[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return fmt.Errorf("invalid lucide icon name in %q", icon)
			}
		}
		return nil
	}
	return fmt.Errorf("worker icon %q must start with %q, %q, or %q", icon, contracts.WorkerIconPrefixOS, contracts.WorkerIconPrefixPlatform, contracts.WorkerIconPrefixLucide)
}

// ValidateWorkerColor checks that color is an assigned non-zero WorkerColor slot.
func ValidateWorkerColor(color leapmuxv1.WorkerColor) error {
	if slug, ok := contracts.WorkerColorSlug[color]; !ok || slug == "" {
		return fmt.Errorf("worker color must be one of %s", contracts.WorkerColorAcceptedTokens)
	}
	return nil
}

// ParseWorkerColor parses a CLI or config WorkerColor string (slug or proto enum name).
func ParseWorkerColor(raw string) (leapmuxv1.WorkerColor, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED, fmt.Errorf("worker color cannot be empty; expected one of %s", contracts.WorkerColorAcceptedTokens)
	}
	if color, ok := contracts.WorkerColorParseAliases[strings.ToLower(trimmed)]; ok {
		return color, nil
	}
	return leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED, fmt.Errorf("unknown worker color %q; expected one of %s", raw, contracts.WorkerColorAcceptedTokens)
}

// withMigratedDB runs fn on the Worker database at dbPath, for a command that needs no
// running Worker. op says in an error what the command wanted to do.
func withMigratedDB(ctx context.Context, dbPath, op string, fn func(*sql.DB) error) (result error) {
	sqlDB, err := Open(dbPath, sqlitedb.Config{})
	if err != nil {
		return fmt.Errorf("open worker db to %s: %w", op, err)
	}
	defer func() {
		if closeErr := sqlDB.Close(); closeErr != nil {
			result = errors.Join(result, fmt.Errorf("close worker db after %s: %w", op, closeErr))
		}
	}()
	if err := Migrate(ctx, sqlDB); err != nil {
		return fmt.Errorf("migrate worker db to %s: %w", op, err)
	}
	return fn(sqlDB)
}

// SaveDisplayName opens and migrates the Worker SQLite database at dbPath and
// persists name in worker_settings.display_name without disturbing icon or color.
func SaveDisplayName(ctx context.Context, dbPath, name string) error {
	return withMigratedDB(ctx, dbPath, "save name", func(sqlDB *sql.DB) error {
		q := workerdbqueries.New(sqlDB)
		if err := q.SetWorkerDisplayName(ctx, name); err != nil {
			return fmt.Errorf("save worker display name: %w", err)
		}
		return nil
	})
}

// ClearDisplayName clears worker_settings.display_name in an existing Worker
// SQLite database at dbPath while preserving persisted icon and color settings.
// When dbPath does not exist, it returns nil without creating a database file.
func ClearDisplayName(ctx context.Context, dbPath string) error {
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat worker db before clearing name: %w", err)
	}
	return withMigratedDB(ctx, dbPath, "clear name", func(sqlDB *sql.DB) error {
		q := workerdbqueries.New(sqlDB)
		if err := q.ClearWorkerDisplayName(ctx); err != nil {
			return fmt.Errorf("clear worker display name: %w", err)
		}
		return nil
	})
}

// SaveRegistrationSettings opens and migrates the Worker SQLite database at dbPath
// and atomically persists displayName (may be empty), icon, and color.
func SaveRegistrationSettings(ctx context.Context, dbPath, displayName, icon string, color leapmuxv1.WorkerColor) error {
	if err := ValidateWorkerIcon(icon); err != nil {
		return err
	}
	if err := ValidateWorkerColor(color); err != nil {
		return err
	}
	return withMigratedDB(ctx, dbPath, "save registration settings", func(sqlDB *sql.DB) error {
		q := workerdbqueries.New(sqlDB)
		c := color
		if err := q.SetWorkerRegistrationSettings(ctx, workerdbqueries.SetWorkerRegistrationSettingsParams{
			DisplayName: displayName,
			Icon:        icon,
			Color:       &c,
		}); err != nil {
			return fmt.Errorf("save worker registration settings: %w", err)
		}
		return nil
	})
}

// EnsureRegistrationSettings preserves already-persisted worker_settings on a
// registration cleanup rerun, applying only explicitly provided overrides and
// seeding OS/random defaults for any still-missing fields. It returns the
// effective persisted display name, icon, and color.
func EnsureRegistrationSettings(ctx context.Context, dbPath, goos, explicitName, explicitIcon string, explicitColor leapmuxv1.WorkerColor) (name string, appearance WorkerAppearance, err error) {
	if explicitIcon != "" {
		if err := ValidateWorkerIcon(explicitIcon); err != nil {
			return "", WorkerAppearance{}, err
		}
	}
	if explicitColor != leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED {
		if err := ValidateWorkerColor(explicitColor); err != nil {
			return "", WorkerAppearance{}, err
		}
	}
	err = withMigratedDB(ctx, dbPath, "ensure registration settings", func(sqlDB *sql.DB) error {
		q := workerdbqueries.New(sqlDB)
		row, getErr := q.GetWorkerSettings(ctx)
		if getErr != nil && !errors.Is(getErr, sql.ErrNoRows) {
			return fmt.Errorf("read worker registration settings: %w", getErr)
		}
		needsSave := errors.Is(getErr, sql.ErrNoRows)
		if getErr == nil {
			name = row.DisplayName
			appearance.Icon = row.Icon
			if row.Color != nil {
				appearance.Color = *row.Color
			}
		}
		if explicitName != "" && explicitName != name {
			name = explicitName
			needsSave = true
		}
		if explicitIcon != "" && explicitIcon != appearance.Icon {
			appearance.Icon = explicitIcon
			needsSave = true
		}
		if explicitColor != leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED && explicitColor != appearance.Color {
			appearance.Color = explicitColor
			needsSave = true
		}
		if ValidateWorkerIcon(appearance.Icon) != nil {
			appearance.Icon = DefaultIconForOS(goos)
			needsSave = true
		}
		if ValidateWorkerColor(appearance.Color) != nil {
			appearance.Color = RandomWorkerColor()
			needsSave = true
		}
		if !needsSave {
			return nil
		}
		c := appearance.Color
		if err := q.SetWorkerRegistrationSettings(ctx, workerdbqueries.SetWorkerRegistrationSettingsParams{
			DisplayName: name,
			Icon:        appearance.Icon,
			Color:       &c,
		}); err != nil {
			return fmt.Errorf("save worker registration settings: %w", err)
		}
		return nil
	})
	return name, appearance, err
}

// EnsureAppearance reads the persisted Worker icon and color from sqlDB. When
// either value is absent or invalid, it fills the missing fields with the OS
// default icon and a random chromatic color, persists them, and returns the
// resulting appearance.
func EnsureAppearance(ctx context.Context, sqlDB *sql.DB, goos string) (WorkerAppearance, error) {
	q := workerdbqueries.New(sqlDB)
	row, err := q.GetWorkerSettings(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return WorkerAppearance{}, fmt.Errorf("read worker appearance: %w", err)
	}
	var (
		icon     string
		color    leapmuxv1.WorkerColor
		needsSet bool
	)
	if err == nil {
		icon = row.Icon
		if row.Color != nil {
			color = *row.Color
		}
	}
	if ValidateWorkerIcon(icon) != nil {
		icon = DefaultIconForOS(goos)
		needsSet = true
	}
	if ValidateWorkerColor(color) != nil {
		color = RandomWorkerColor()
		needsSet = true
	}
	if needsSet {
		c := color
		if err := q.SetWorkerAppearance(ctx, workerdbqueries.SetWorkerAppearanceParams{
			Icon:  icon,
			Color: &c,
		}); err != nil {
			return WorkerAppearance{}, fmt.Errorf("persist default worker appearance: %w", err)
		}
	}
	return WorkerAppearance{Icon: icon, Color: color}, nil
}
