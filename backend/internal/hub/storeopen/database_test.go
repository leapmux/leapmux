package storeopen_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/storeopen"
)

// A command prints the database, so no part of the credentials may reach the
// text or the JSON, whatever the form of the DSN.
func TestDatabaseOfLeavesOutTheCredentials(t *testing.T) {
	t.Setenv("PGPASSWORD", "s3cret")
	t.Setenv("PGPASSFILE", filepath.Join(t.TempDir(), "absent"))
	for _, tc := range []struct {
		name    string
		storage config.StorageConfig
		want    string
		value   storeopen.Database
	}{
		{
			name:    "a PostgreSQL URL",
			storage: config.StorageConfig{Type: config.StorageTypePostgres, Postgres: config.PostgresConfig{DSN: "postgres://leapmux:s3cret@db.example.com:6432/hubdata?sslmode=disable"}},
			want:    "PostgreSQL database hubdata on db.example.com:6432",
			value:   storeopen.Database{Type: config.StorageTypePostgres, Address: "db.example.com:6432", Name: "hubdata"},
		},
		{
			name:    "a PostgreSQL URL with the password in the query",
			storage: config.StorageConfig{Type: config.StorageTypePostgres, Postgres: config.PostgresConfig{DSN: "postgres://db/hubdata?user=leapmux&password=s3cret"}},
			want:    "PostgreSQL database hubdata on db:5432",
			value:   storeopen.Database{Type: config.StorageTypePostgres, Address: "db:5432", Name: "hubdata"},
		},
		{
			name:    "a PostgreSQL keyword list",
			storage: config.StorageConfig{Type: config.StorageTypeCockroachDB, CockroachDB: config.PostgresConfig{DSN: "host=crdb port=26257 user=root password=s3cret dbname=hubdata"}},
			want:    "CockroachDB database hubdata on crdb:26257",
			value:   storeopen.Database{Type: config.StorageTypeCockroachDB, Address: "crdb:26257", Name: "hubdata"},
		},
		{
			name:    "a PostgreSQL URL with an IPv6 address",
			storage: config.StorageConfig{Type: config.StorageTypeYugabyteDB, YugabyteDB: config.PostgresConfig{DSN: "postgres://leapmux:s3cret@[::1]:5433/hubdata"}},
			want:    "YugabyteDB database hubdata on [::1]:5433",
			value:   storeopen.Database{Type: config.StorageTypeYugabyteDB, Address: "[::1]:5433", Name: "hubdata"},
		},
		{
			name:    "a MySQL DSN",
			storage: config.StorageConfig{Type: config.StorageTypeMySQL, MySQL: config.MySQLConfig{DSN: "leapmux:s3cret@tcp(db:3306)/hubdata"}},
			want:    "MySQL database hubdata on db:3306",
			value:   storeopen.Database{Type: config.StorageTypeMySQL, Address: "db:3306", Name: "hubdata"},
		},
		{
			name:    "a MySQL socket",
			storage: config.StorageConfig{Type: config.StorageTypeTiDB, TiDB: config.MySQLConfig{DSN: "leapmux:s3cret@unix(/run/db.sock)/hubdata"}},
			want:    "TiDB database hubdata on /run/db.sock",
			value:   storeopen.Database{Type: config.StorageTypeTiDB, Address: "/run/db.sock", Name: "hubdata"},
		},
		{
			name:    "a DSN that the driver refuses",
			storage: config.StorageConfig{Type: config.StorageTypePostgres, Postgres: config.PostgresConfig{DSN: "postgres://leapmux:s3cret@db:not-a-port/hubdata"}},
			want:    "PostgreSQL database",
			value:   storeopen.Database{Type: config.StorageTypePostgres},
		},
		{
			name:    "no DSN",
			storage: config.StorageConfig{Type: config.StorageTypeMySQL},
			want:    "MySQL database on 127.0.0.1:3306",
			value:   storeopen.Database{Type: config.StorageTypeMySQL, Address: "127.0.0.1:3306"},
		},
		{
			name:    "a type that LeapMux does not know",
			storage: config.StorageConfig{Type: "oracle"},
			want:    `"oracle" database`,
			value:   storeopen.Database{Type: "oracle"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := storeopen.DatabaseOf(&config.Config{DataDir: t.TempDir(), Storage: tc.storage})
			assert.Equal(t, tc.value, database)
			assert.Equal(t, tc.want, database.String())
			encoded, err := json.Marshal(database)
			require.NoError(t, err)
			assert.NotContains(t, string(encoded)+database.String(), "s3cret")
		})
	}
}

func TestDatabaseOfGivesTheAbsolutePathOfASQLiteFile(t *testing.T) {
	directory := t.TempDir()
	database := storeopen.DatabaseOf(&config.Config{DataDir: directory})
	assert.Equal(t, storeopen.Database{Type: config.StorageTypeSQLite, Path: filepath.Join(directory, "hub.db")}, database)
	assert.Equal(t, "SQLite database "+filepath.Join(directory, "hub.db"), database.String())

	t.Chdir(directory)
	absolute, err := filepath.Abs("relative.db")
	require.NoError(t, err)
	database = storeopen.DatabaseOf(&config.Config{Storage: config.StorageConfig{Type: config.StorageTypeSQLite, SQLite: config.SQLiteConfig{Path: "relative.db"}}})
	assert.Equal(t, absolute, database.Path)
}
