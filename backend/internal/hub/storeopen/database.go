package storeopen

import (
	"fmt"
	"net"
	"path/filepath"
	"strconv"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/leapmux/leapmux/internal/hub/config"
)

// Database says which database a configuration selects. It holds no
// credential, so a command can print it.
type Database struct {
	Type config.StorageType `json:"type"`
	// Path is the absolute path of the file of a SQLite database.
	Path string `json:"path,omitempty"`
	// Address is the host and the port of a database server, or the path of
	// its local socket.
	Address string `json:"address,omitempty"`
	// Name is the name of the database on its server.
	Name string `json:"name,omitempty"`
}

// databaseProducts spells the storage types for a person.
var databaseProducts = map[config.StorageType]string{
	config.StorageTypeSQLite:      "SQLite",
	config.StorageTypePostgres:    "PostgreSQL",
	config.StorageTypeMySQL:       "MySQL",
	config.StorageTypeCockroachDB: "CockroachDB",
	config.StorageTypeYugabyteDB:  "YugabyteDB",
	config.StorageTypeTiDB:        "TiDB",
}

// DatabaseOf says which database cfg selects. It opens nothing. It reads the
// address of a server through the parser of its driver, and it leaves out
// every other part of the DSN, because a DSN can hold a password in more than
// one place. For a DSN that the driver cannot parse, it gives the type alone:
// opening the store reports that error.
func DatabaseOf(cfg *config.Config) Database {
	switch storage := cfg.Storage; storage.Type {
	case "", config.StorageTypeSQLite:
		path := cfg.SQLiteDBPath()
		if absolute, err := filepath.Abs(path); err == nil {
			path = absolute
		}
		return Database{Type: config.StorageTypeSQLite, Path: path}
	case config.StorageTypePostgres:
		return postgresDatabase(storage.Type, storage.Postgres.DSN)
	case config.StorageTypeCockroachDB:
		return postgresDatabase(storage.Type, storage.CockroachDB.DSN)
	case config.StorageTypeYugabyteDB:
		return postgresDatabase(storage.Type, storage.YugabyteDB.DSN)
	case config.StorageTypeMySQL:
		return mysqlDatabase(storage.Type, storage.MySQL.DSN)
	case config.StorageTypeTiDB:
		return mysqlDatabase(storage.Type, storage.TiDB.DSN)
	default:
		return Database{Type: storage.Type}
	}
}

func postgresDatabase(kind config.StorageType, dsn string) Database {
	parsed, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return Database{Type: kind}
	}
	address := parsed.Host
	if !filepath.IsAbs(address) {
		address = net.JoinHostPort(address, strconv.Itoa(int(parsed.Port)))
	}
	return Database{Type: kind, Address: address, Name: parsed.Database}
}

func mysqlDatabase(kind config.StorageType, dsn string) Database {
	parsed, err := mysqldriver.ParseDSN(dsn)
	if err != nil {
		return Database{Type: kind}
	}
	return Database{Type: kind, Address: parsed.Addr, Name: parsed.DBName}
}

// String describes the database for a message, for example "SQLite database
// /srv/leapmux/hub.db" or "PostgreSQL database leapmux on db:5432".
func (d Database) String() string {
	product, known := databaseProducts[d.Type]
	if !known {
		product = strconv.Quote(string(d.Type))
	}
	text := product + " database"
	if d.Path != "" {
		return fmt.Sprintf("%s %s", text, d.Path)
	}
	if d.Name != "" {
		text += " " + d.Name
	}
	if d.Address != "" {
		text += " on " + d.Address
	}
	return text
}
