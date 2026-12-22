package storeopen

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/keystore"
)

// LoadOrInitKeystore loads the encryption key ring that cfg selects, or
// generates a fresh key ring only when the target database contains no
// existing encrypted data. Refusing to auto-generate a key file against an
// existing database prevents a missing encryption.key from silently creating a
// mismatched key file on disk.
//
// The Hub and `leapmux recover create-admin` can both be the first process
// that opens a new database, so both load the key ring through this function.
func LoadOrInitKeystore(ctx context.Context, cfg *config.Config) (*keystore.Keystore, error) {
	keyPath := cfg.EncryptionKeyFilePath()
	_, err := keystore.LoadFromFile(keyPath)
	if err == nil {
		// Existing file found. LoadOrGenerate handles read-only rings and
		// upgrades legacy pre-pepper key files in place.
		return keystore.LoadOrGenerate(keyPath)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := ensureDatabaseHasNoEncryptedData(ctx, cfg, keyPath); err != nil {
		return nil, err
	}
	return keystore.LoadOrGenerate(keyPath)
}

func ensureDatabaseHasNoEncryptedData(ctx context.Context, cfg *config.Config, keyPath string) error {
	if cfg.Storage.Type == "" || cfg.Storage.Type == config.StorageTypeSQLite {
		if _, err := os.Stat(cfg.SQLiteDBPath()); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	probeKS, err := keystore.NewRandom()
	if err != nil {
		return fmt.Errorf("create probe keystore: %w", err)
	}
	probeStore, err := OpenWithoutMigrate(ctx, cfg, probeKS)
	if err != nil {
		return fmt.Errorf("probe database before generating %s: %w", keyPath, err)
	}
	defer func() { _ = probeStore.Close() }()

	curVer, err := probeStore.Migrator().CurrentVersion(ctx)
	if err != nil {
		return fmt.Errorf("check schema version before generating %s: %w", keyPath, err)
	}
	if curVer == 0 {
		return nil
	}
	if err := probeStore.KeyMaintenance().VerifyKeyring(ctx); err != nil {
		return fmt.Errorf("encryption key file %s is missing, but the database already contains encrypted data; restore %s first: %w", keyPath, keyPath, err)
	}
	return nil
}
