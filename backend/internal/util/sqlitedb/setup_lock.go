package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/leapmux/leapmux/internal/util/canonicalpath"
	"github.com/leapmux/leapmux/internal/util/filelock"
)

// Several processes can open one database at the same moment. For example,
// `leapmux daemon worker computer enable` runs while the Worker of the first start
// creates its database. The locks of SQLite do not cover two steps of that setup:
//
//   - The change of a new file to the WAL mode. It upgrades a read transaction, and SQLite
//     refuses such an upgrade at once when another connection holds the lock.
//   - The migration. goose reads the applied version before the transaction that applies
//     the next one, so two processes can both apply the same version.
//
// So each of these steps holds the lock file beside the database. The system releases
// the lock when its process ends.

// setupLockSuffix makes the name of the lock file from the name of the database. The file
// stays, because another process can wait for it.
const setupLockSuffix = ".setup.lock"

// lockSetup waits until no other process sets up the database at path.
func lockSetup(ctx context.Context, path string) (release func() error, err error) {
	// Two processes can reach one database through different links.
	canonical, err := canonicalpath.Directory(path)
	if err != nil {
		return nil, err
	}
	file, err := filelock.Open(canonical+setupLockSuffix, false)
	if err != nil {
		return nil, fmt.Errorf("open the setup lock of the database: %w", err)
	}
	if err := filelock.Lock(ctx, file); err != nil {
		return nil, errors.Join(fmt.Errorf("lock the setup of the database %s: %w", canonical, err), file.Close())
	}
	return func() error { return errors.Join(filelock.Unlock(file), file.Close()) }, nil
}

// SetUp runs migrate while no other process sets up the database of db. Do not give goose
// its own lock for this: goose creates its version table before it takes that lock.
func SetUp(ctx context.Context, db *sql.DB, migrate func() error) (err error) {
	var path string
	if err := db.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		return fmt.Errorf("find the file of the database: %w", err)
	}
	if path != "" { // A database in memory belongs to one connection.
		release, lockErr := lockSetup(ctx, path)
		if lockErr != nil {
			return lockErr
		}
		defer func() { err = errors.Join(err, release()) }()
	}
	return migrate()
}
