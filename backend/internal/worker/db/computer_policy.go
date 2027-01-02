package db

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	workerdbqueries "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// SaveComputerLocalOptIn opens and migrates the Worker database at dbPath, and saves the
// opt-in to Computer Use and the download permission in one transaction.
//
// The mode COMPUTER_POLICY_MODE_UNSPECIFIED keeps what the saved policy permits, so it
// never raises a host that permits only observation. When the saved policy permits
// nothing, that mode permits control. A nil allowOpenH264 keeps the saved permission.
func SaveComputerLocalOptIn(ctx context.Context, dbPath string, mode leapmuxv1.ComputerPolicyMode, allowOpenH264 *bool, now time.Time) (workerdbqueries.ComputerPolicy, error) {
	var row workerdbqueries.ComputerPolicy
	err := withMigratedDB(ctx, dbPath, "update computer policy", func(sqlDB *sql.DB) error {
		tx, err := sqlDB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		q := workerdbqueries.New(tx)
		ceiling, policy := mode, mode
		if mode == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_UNSPECIFIED {
			saved, err := q.GetComputerPolicy(ctx)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			ceiling = cmp.Or(permittedComputerMode(saved.LocalOptInCeiling), leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
			policy = cmp.Or(permittedComputerMode(saved.PolicyMode), ceiling)
		}
		updatedAt := sqltime.NewSQLiteTime(now)
		row, err = q.UpsertComputerLocalOptIn(ctx, workerdbqueries.UpsertComputerLocalOptInParams{
			LocalOptInCeiling: ceiling,
			PolicyMode:        policy,
			UpdatedAt:         updatedAt,
		})
		if err != nil {
			return err
		}
		if allowOpenH264 != nil {
			row, err = q.UpsertComputerAllowOpenH264Download(ctx, workerdbqueries.UpsertComputerAllowOpenH264DownloadParams{
				AllowOpenh264Download: *allowOpenH264,
				UpdatedAt:             updatedAt,
			})
			if err != nil {
				return err
			}
		}
		return tx.Commit()
	})
	return row, err
}

// permittedComputerMode returns mode when it permits something, and 0 otherwise.
func permittedComputerMode(mode leapmuxv1.ComputerPolicyMode) leapmuxv1.ComputerPolicyMode {
	if mode == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		return leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_UNSPECIFIED
	}
	return mode
}

// ReadComputerPolicy opens and migrates the Worker database at dbPath, and returns the
// saved policy. The error is sql.ErrNoRows when nobody saved one.
func ReadComputerPolicy(ctx context.Context, dbPath string) (workerdbqueries.ComputerPolicy, error) {
	var row workerdbqueries.ComputerPolicy
	err := withMigratedDB(ctx, dbPath, "read computer policy", func(sqlDB *sql.DB) error {
		var err error
		row, err = workerdbqueries.New(sqlDB).GetComputerPolicy(ctx)
		return err
	})
	return row, err
}

// DeclineComputerUse records the first local answer. Another process may
// have enabled Computer Use while the question was on the screen.
func DeclineComputerUse(ctx context.Context, dbPath string, now time.Time) error {
	return withMigratedDB(ctx, dbPath, "decline computer use", func(db *sql.DB) error {
		return workerdbqueries.New(db).DeclineComputerUse(ctx, sqltime.NewSQLiteTime(now))
	})
}
