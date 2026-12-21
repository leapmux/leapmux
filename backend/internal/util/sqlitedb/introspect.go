package sqlitedb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// TableExists reports whether SQLite contains a table or view named tableName.
func TableExists(ctx context.Context, db *sql.DB, tableName string) (bool, error) {
	var count int
	err := db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE (type = 'table' OR type = 'view') AND name = ?`,
		tableName,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// TableColumns returns the set of lowercase column names declared on tableName.
func TableColumns(ctx context.Context, db *sql.DB, tableName string) (map[string]bool, error) {
	if !isSafeSQLiteIdent(tableName) {
		return nil, fmt.Errorf("invalid sqlite table name %q", tableName)
	}
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(`+tableName+`)`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	cols := make(map[string]bool)
	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &pk); err != nil {
			return nil, err
		}
		cols[strings.ToLower(strings.TrimSpace(name))] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return cols, nil
}

// FirstColumnExpr returns a COALESCE expression for the first candidate column
// present in cols, qualified by alias when non-empty, or fallback when none match.
func FirstColumnExpr(cols map[string]bool, alias, fallback string, candidates ...string) string {
	for _, c := range candidates {
		if cols[strings.ToLower(strings.TrimSpace(c))] {
			if alias != "" {
				return "COALESCE(" + alias + "." + c + ", " + fallback + ")"
			}
			return "COALESCE(" + c + ", " + fallback + ")"
		}
	}
	return fallback
}

// MaxRowID returns COALESCE(MAX(<rowIDCol>), 0) from tableName so incremental
// rowid scanners can detect database truncation or recreation.
func MaxRowID(ctx context.Context, db *sql.DB, tableName, rowIDCol string) (int64, error) {
	if !isSafeSQLiteIdent(tableName) || !isSafeSQLiteIdent(rowIDCol) {
		return 0, fmt.Errorf("invalid sqlite identifier %q.%q", tableName, rowIDCol)
	}
	var maxID int64
	query := `SELECT COALESCE(MAX(` + rowIDCol + `), 0) FROM ` + tableName
	if err := db.QueryRowContext(ctx, query).Scan(&maxID); err != nil {
		return 0, err
	}
	return maxID, nil
}

func isSafeSQLiteIdent(name string) bool {
	if name == "" {
		return false
	}
	for i := range len(name) {
		ch := name[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_' || (i > 0 && ch >= '0' && ch <= '9') {
			continue
		}
		return false
	}
	return true
}
