package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/pressly/goose/v3"
)

//go:embed db/migrations/*.sql
var migrations embed.FS

// migrator changes the schema while no other process sets up the database.
type migrator struct {
	*sqlutil.GooseMigrator
	db *sql.DB
}

func newMigrator(sqlDB *sql.DB) (store.Migrator, error) {
	sub, _ := fs.Sub(migrations, "db/migrations")
	inner, err := sqlutil.NewGooseMigrator(goose.DialectSQLite3, sqlDB, sub)
	if err != nil {
		return nil, err
	}
	return &migrator{GooseMigrator: inner, db: sqlDB}, nil
}

func (m *migrator) Migrate(ctx context.Context) error {
	return sqlitedb.SetUp(ctx, m.db, func() error { return m.GooseMigrator.Migrate(ctx) })
}

func (m *migrator) MigrateTo(ctx context.Context, version int64) error {
	return sqlitedb.SetUp(ctx, m.db, func() error { return m.GooseMigrator.MigrateTo(ctx, version) })
}

// MigrateDB runs all pending database migrations.
func MigrateDB(db *sql.DB) error {
	m, err := newMigrator(db)
	if err != nil {
		return err
	}
	return m.Migrate(context.Background())
}
