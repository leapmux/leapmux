package db

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	workerdbqueries "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// SaveDisplayName opens and migrates the Worker SQLite database at dbPath and
// persists name in worker_settings.display_name.
func SaveDisplayName(ctx context.Context, dbPath, name string) (result error) {
	sqlDB, err := Open(dbPath, sqlitedb.Config{})
	if err != nil {
		return fmt.Errorf("open worker db to save name: %w", err)
	}
	defer func() {
		if closeErr := sqlDB.Close(); closeErr != nil {
			result = errors.Join(result, fmt.Errorf("close worker db after saving name: %w", closeErr))
		}
	}()
	if err := Migrate(ctx, sqlDB); err != nil {
		return fmt.Errorf("migrate worker db to save name: %w", err)
	}
	if err := workerdbqueries.New(sqlDB).SetWorkerDisplayName(ctx, name); err != nil {
		return fmt.Errorf("save worker display name: %w", err)
	}
	return nil
}

// ClearDisplayName removes any persisted worker_settings.display_name row from
// an existing Worker SQLite database at dbPath. When dbPath does not exist, it
// returns nil without creating a database file.
func ClearDisplayName(ctx context.Context, dbPath string) (result error) {
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat worker db before clearing name: %w", err)
	}
	sqlDB, err := Open(dbPath, sqlitedb.Config{})
	if err != nil {
		return fmt.Errorf("open worker db to clear name: %w", err)
	}
	defer func() {
		if closeErr := sqlDB.Close(); closeErr != nil {
			result = errors.Join(result, fmt.Errorf("close worker db after clearing name: %w", closeErr))
		}
	}()
	if err := Migrate(ctx, sqlDB); err != nil {
		return fmt.Errorf("migrate worker db to clear name: %w", err)
	}
	if err := workerdbqueries.New(sqlDB).DeleteWorkerDisplayName(ctx); err != nil {
		return fmt.Errorf("clear worker display name: %w", err)
	}
	return nil
}
