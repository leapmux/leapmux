package sqlite

import (
	"context"
	"database/sql"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWorkersIndexesServeCompositeKeyset pins the worker index set now that no
// column stores a status. Every keyset listing filters the live/deleted
// predicate it reads from deleted_at, so each rides a PARTIAL index on that
// predicate (pinned below and in TestPaginatedListingsRideTheirKeysetIndexes).
// The HardDeleteUsersBefore NOT EXISTS (workers.registered_by = users.id)
// point probe, and the registered_by foreign key, must see soft-deleted rows
// too, so they need a NON-partial registered_by index of their own. This is a
// plan-level concern: a regression leaves the result rows identical and would
// slip through every result-based storetest, so it needs a schema assertion.
func TestWorkersIndexesServeCompositeKeyset(t *testing.T) {
	_, db := newSessionTestStore(t)

	type idx struct{ name, sql string }
	rows, err := db.QueryContext(context.Background(),
		`SELECT name, sql FROM sqlite_master WHERE type='index' AND tbl_name='workers' AND name LIKE 'idx_workers_%'`)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, rows.Close()) })

	got := map[string]string{}
	for rows.Next() {
		var ix idx
		require.NoError(t, rows.Scan(&ix.name, &ix.sql))
		got[ix.name] = ix.sql
	}
	require.NoError(t, rows.Err())

	probe, ok := got["idx_workers_registered_by"]
	require.True(t, ok, "the registered_by probe index is missing; got %v", got)
	assert.NotContains(t, strings.ToUpper(probe), "WHERE",
		"the registered_by index must be non-partial: the HardDeleteUsersBefore probe and the foreign key must see soft-deleted rows")
	for name, sqlText := range got {
		assert.NotContains(t, strings.ToLower(sqlText), "status",
			"%s indexes a status column; the status is derived and no column stores it", name)
	}
}

// indexSQL returns the CREATE INDEX statement for the named index, failing the
// test if it is absent. Pinning index presence + shape via sqlite_master catches
// regressions that result-level storetests cannot: a partial-vs-non-partial flip
// or a dropped `id DESC` tiebreaker leaves result rows identical while regressing
// every keyset page to a full scan plus sort.
func indexSQL(t *testing.T, db *sql.DB, table, indexName string) string {
	t.Helper()
	var sqlText string
	err := db.QueryRowContext(context.Background(),
		`SELECT sql FROM sqlite_master WHERE type='index' AND tbl_name=? AND name=?`, table, indexName,
	).Scan(&sqlText)
	require.NoError(t, err, "index %s on %s missing", indexName, table)
	return sqlText
}

// assertCompositeKeysetIndex pins that a keyset-serving index carries the exact
// column list the composite ORDER BY (col DESC, id DESC) needs -- so a leading-
// column flip (e.g. last_active_at -> created_at) regresses to a sort, not just a
// dropped trailing id -- plus the right partial-ness: wantPartial is the exact
// partial predicate (e.g. "WHERE deleted_at IS NULL") when the index's query
// carries the matching filter (so the planner can match the partial index), or
// empty when it does not (so a WHERE clause cannot make the index ineligible).
func assertCompositeKeysetIndex(t *testing.T, db *sql.DB, table, indexName, wantColumns, wantPartial string) {
	t.Helper()
	sqlText := strings.ToUpper(indexSQL(t, db, table, indexName))
	assert.Contains(t, sqlText, strings.ToUpper(wantColumns),
		"%s must carry the column list %s so the composite ORDER BY rides the index; a leading-column change silently regresses every page to a sort while result-level tests stay green", indexName, wantColumns)
	if wantPartial != "" {
		assert.Contains(t, sqlText, strings.ToUpper(wantPartial),
			"%s must be partial `%s`: its query carries the matching filter, and a non-partial match is impossible to guarantee once the planner considers OR-probes", indexName, wantPartial)
	} else {
		assert.NotContains(t, sqlText, "WHERE",
			"%s must be non-partial: its query carries no matching filter, and a WHERE clause would make it ineligible", indexName)
	}
}

// TestWorkersRegisteredByCreatedIndex pins the index behind the per-user live
// listing (ListWorkersAdminLiveByUser: registered_by=?,
// deleted_at IS NULL). It must be partial on deleted_at (the queries filter it)
// and carry the trailing id DESC; without it every per-user page top-N sorts.
func TestWorkersRegisteredByCreatedIndex(t *testing.T) {
	_, db := newSessionTestStore(t)
	assertCompositeKeysetIndex(t, db, "workers", "idx_workers_registered_by_created", "registered_by, created_at DESC, id DESC", "WHERE deleted_at IS NULL")
}

// TestUsersKeysetIndexShape pins idx_users_created_at: ListAllUsers and
// SearchUsers filter `deleted_at IS NULL`, so the index must be partial on it
// (matching the query exactly) and carry the trailing id DESC.
func TestUsersKeysetIndexShape(t *testing.T) {
	_, db := newSessionTestStore(t)
	assertCompositeKeysetIndex(t, db, "users", "idx_users_created_at", "created_at DESC, id DESC", "WHERE deleted_at IS NULL")
}

// TestRegistrationKeysKeysetIndexShape pins idx_worker_registration_keys_created_at:
// ListRegistrationKeysAdmin filters `expires_at > now` (not deleted_at --
// worker_registration_keys has no deleted_at column), so the index must be
// non-partial and carry the trailing id DESC.
func TestRegistrationKeysKeysetIndexShape(t *testing.T) {
	_, db := newSessionTestStore(t)
	assertCompositeKeysetIndex(t, db, "worker_registration_keys", "idx_worker_registration_keys_created_at", "created_at DESC, id DESC", "")
}

// TestSessionsKeysetIndexShape pins idx_user_sessions_last_active:
// ListAllActiveSessions filters `expires_at > now` (user_sessions has no
// deleted_at column) and orders by (last_active_at DESC, id DESC), so the index
// must be non-partial and carry the trailing id DESC.
func TestSessionsKeysetIndexShape(t *testing.T) {
	_, db := newSessionTestStore(t)
	assertCompositeKeysetIndex(t, db, "user_sessions", "idx_user_sessions_last_active", "last_active_at DESC, id DESC", "")
}

// TestSessionsUserKeysetIndexShape pins idx_user_sessions_user_last_active: the
// per-user session listing ListUserSessionsByUserID (user_id =, expires_at
// residual, ORDER BY last_active_at DESC, id DESC) both seeks the leading
// user_id column and rides the trailing (last_active_at DESC, id DESC) order;
// the same index serves the plain user_id lookups (DeleteUserSessionsByUser,
// DeleteOtherUserSessions) via its prefix, so no separate user_id-only index
// exists. Non-partial: user_sessions has no deleted_at column.
func TestSessionsUserKeysetIndexShape(t *testing.T) {
	_, db := newSessionTestStore(t)
	assertCompositeKeysetIndex(t, db, "user_sessions", "idx_user_sessions_user_last_active", "user_id, last_active_at DESC, id DESC", "")
}

// TestWorkersDeletedKeysetIndexes pins the two indexes behind the deleted half
// of the admin worker listing (ListWorkersAdminDeleted and
// ListWorkersAdminDeletedByUser). Both queries filter `deleted_at IS NOT NULL`,
// so the indexes must be partial on exactly that predicate and carry the
// trailing id DESC.
func TestWorkersDeletedKeysetIndexes(t *testing.T) {
	_, db := newSessionTestStore(t)
	assertCompositeKeysetIndex(t, db, "workers", "idx_workers_deleted_created", "created_at DESC, id DESC", "WHERE deleted_at IS NOT NULL")
	assertCompositeKeysetIndex(t, db, "workers", "idx_workers_registered_by_deleted_created", "registered_by, created_at DESC, id DESC", "WHERE deleted_at IS NOT NULL")
}

// TestWorkersCreatedAtIndex pins idx_workers_created_at: the all-user live
// admin listing (ListWorkersAdminLive) filters `deleted_at IS NULL`, so the
// index must be partial on it (matching the query exactly so the planner can
// use it) and carry the trailing id DESC.
func TestWorkersCreatedAtIndex(t *testing.T) {
	_, db := newSessionTestStore(t)
	assertCompositeKeysetIndex(t, db, "workers", "idx_workers_created_at", "created_at DESC, id DESC", "WHERE deleted_at IS NULL")
}

// TestAPITokensKeysetIndexShape pins idx_api_tokens_created_at: the admin
// ListAllAPITokens listing filters `revoked_at IS NULL`, so the index must be
// partial on it (matching the query exactly so the planner can use it) and
// carry the trailing id DESC.
func TestAPITokensKeysetIndexShape(t *testing.T) {
	_, db := newSessionTestStore(t)
	assertCompositeKeysetIndex(t, db, "api_tokens", "idx_api_tokens_created_at", "created_at DESC, id DESC", "WHERE revoked_at IS NULL")
}

// TestDelegationTokensKeysetIndexShape pins idx_delegation_tokens_created_at:
// the admin ListAllDelegationTokens listing filters `revoked_at IS NULL`, so
// the index must be partial on it and carry the trailing id DESC.
func TestDelegationTokensKeysetIndexShape(t *testing.T) {
	_, db := newSessionTestStore(t)
	assertCompositeKeysetIndex(t, db, "delegation_tokens", "idx_delegation_tokens_created_at", "created_at DESC, id DESC", "WHERE revoked_at IS NULL")
}

// TestAPITokensUserKeysetIndexShape pins idx_api_tokens_user_created: the
// admin ListAllAPITokensByUser listing (the --user-id path) seeks the leading
// user_id equality and rides (created_at DESC, id DESC); without this index
// the per-user page seeks idx_api_tokens_user and pays a TEMP B-TREE sort.
// Partial on revoked_at IS NULL, matching the query's live-token filter.
func TestAPITokensUserKeysetIndexShape(t *testing.T) {
	_, db := newSessionTestStore(t)
	assertCompositeKeysetIndex(t, db, "api_tokens", "idx_api_tokens_user_created", "user_id, created_at DESC, id DESC", "WHERE revoked_at IS NULL")
}

// TestDelegationTokensUserKeysetIndexShape is the delegation twin of
// TestAPITokensUserKeysetIndexShape.
func TestDelegationTokensUserKeysetIndexShape(t *testing.T) {
	_, db := newSessionTestStore(t)
	assertCompositeKeysetIndex(t, db, "delegation_tokens", "idx_delegation_tokens_user_created", "user_id, created_at DESC, id DESC", "WHERE revoked_at IS NULL")
}

// loadQuerySQL extracts one named query from a db/queries file and rewrites
// it to plain executable SQL: the block runs from the `-- name:` marker to the
// next marker (comment lines are stripped BEFORE cutting at the terminating
// semicolon, since comment prose may legally contain one), `sqlc.embed(x)`
// becomes `x.*`, and every sqlc.arg/sqlc.narg becomes a bare `?`. Reading the
// REAL query text keeps these plan pins incapable of drifting from the SQL
// sqlc compiles.
func loadQuerySQL(t *testing.T, file, name string) string {
	t.Helper()
	data, err := os.ReadFile("db/queries/" + file)
	require.NoError(t, err)
	src := string(data)
	loc := regexp.MustCompile(`-- name: ` + name + ` :\w+\n`).FindStringIndex(src)
	require.NotNil(t, loc, "query %s not found in %s", name, file)
	block := src[loc[1]:]
	if next := strings.Index(block, "\n-- name: "); next >= 0 {
		block = block[:next]
	}
	block = regexp.MustCompile(`(?m)^--[^\n]*\n?`).ReplaceAllString(block, "")
	sql, _, found := strings.Cut(block, ";")
	require.True(t, found, "query %s in %s has no terminating semicolon", name, file)
	sql = regexp.MustCompile(`sqlc\.embed\((\w+)\)`).ReplaceAllString(sql, "$1.*")
	sql = regexp.MustCompile(`sqlc\.n?arg\('?\w+'?\)`).ReplaceAllString(sql, "?")
	return sql
}

// TestPaginatedListingsRideTheirKeysetIndexes pins the query PLAN of every
// keyset-paginated listing: each must read its expected index (a SEARCH seek
// for the equality-prefixed queries, an ordered SCAN for the full listings)
// with NO `USE TEMP B-TREE FOR ORDER BY`. This closes the failure mode the
// DDL-shape pins above cannot see: a QUERY-side edit that leaves the index
// intact but makes it ineligible -- a re-added residual filter that breaks
// partial-index matching, a function wrapped around the ORDER BY column, a
// predicate rewrite the planner cannot push into the seek -- regresses every
// page to scan-plus-sort while result rows (and every result-level test) stay
// identical. The four IncludingRevoked forensics variants are deliberately
// absent: they have no matching partial index and may top-N sort by design
// (see their query comments).
func TestPaginatedListingsRideTheirKeysetIndexes(t *testing.T) {
	_, db := newSessionTestStore(t)

	// Admin worker pages select IDs before owner metadata; their actual
	// adapter plans and fetch limits are covered by the worker-plan suite.
	cases := []struct{ file, query, index string }{
		{"users.sql", "ListAllUsers", "idx_users_created_at"},
		{"users.sql", "SearchUsers", "idx_users_created_at"},
		{"workers.sql", "ListWorkersByUserID", "idx_workers_registered_by_created"},
		{"worker_registration_keys.sql", "ListRegistrationKeysAdmin", "idx_worker_registration_keys_created_at"},
		{"user_sessions.sql", "ListUserSessionsByUserID", "idx_user_sessions_user_last_active"},
		{"user_sessions.sql", "ListAllActiveSessions", "idx_user_sessions_last_active"},
		{"api_tokens.sql", "ListAllAPITokens", "idx_api_tokens_created_at"},
		{"api_tokens.sql", "ListAllAPITokensByUser", "idx_api_tokens_user_created"},
		{"delegation_tokens.sql", "ListAllDelegationTokens", "idx_delegation_tokens_created_at"},
		{"delegation_tokens.sql", "ListAllDelegationTokensByUser", "idx_delegation_tokens_user_created"},
	}
	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			details := explainPlan(t, db, loadQuerySQL(t, tc.file, tc.query))
			// "USING INDEX" or "USING COVERING INDEX"; the LEFT JOIN users
			// branch contributes its own row, so match any row.
			assert.Condition(t, func() bool {
				for _, d := range details {
					if strings.Contains(d, "INDEX "+tc.index) {
						return true
					}
				}
				return false
			}, "%s must read %s; plan: %v", tc.query, tc.index, details)
			for _, d := range details {
				assert.NotContains(t, d, "USE TEMP B-TREE FOR ORDER BY",
					"%s must ride its index order, not sort every page; plan: %v", tc.query, details)
			}
		})
	}
}

// explainPlan returns the detail column of EXPLAIN QUERY PLAN for sqlText.
// It uses the supplied arguments, or NULL for each placeholder when omitted.
func explainPlan(t *testing.T, db *sql.DB, sqlText string, args ...any) []string {
	t.Helper()
	if args == nil {
		args = make([]any, strings.Count(sqlText, "?"))
	}
	rows, err := db.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+sqlText, args...)
	require.NoError(t, err)
	var details []string
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notUsed, &detail))
		details = append(details, detail)
	}
	require.NoError(t, rows.Close())
	require.NoError(t, rows.Err())
	require.NotEmpty(t, details)
	return details
}

// assertQuerySeeksIndex pins that sqlText does not emit forbiddenScan and
// uses expectedIndex (optionally requiring predicate in the same plan line).
func assertQuerySeeksIndex(t *testing.T, db *sql.DB, label, sqlText, forbiddenScan, expectedIndex, predicate string) {
	t.Helper()
	details := explainPlan(t, db, sqlText)
	var seeks bool
	for _, d := range details {
		assert.NotContains(t, d, forbiddenScan,
			"%s must not full-scan; plan: %v", label, details)
		if strings.Contains(d, "INDEX "+expectedIndex) && (predicate == "" || strings.Contains(d, predicate)) {
			seeks = true
		}
	}
	assert.True(t, seeks,
		"%s must seek %s (%s); plan: %v", label, expectedIndex, predicate, details)
}

// TestRetentionAndBootstrapScansAreSargable pins the plans of the schema's
// remaining tuned index consumers (the keyset listings and revoked-token
// sweeps have their own pins above):
//
//   - GetFirstAdmin must read idx_users_is_admin. This pins the partial
//     predicate's SPELLING: SQLite's partial-index matcher is syntactic, so
//     rewriting the migration's `WHERE is_admin = 1` back to bare
//     `WHERE is_admin` silently orphans the index and this fails.
//   - DeleteExpiredDelegationTokensBefore must seek its expires_at index with
//     an upper limit.
//   - The revocation-events compaction subquery must SEEK an index rather
//     than scan. Both sqlite_autoindex(seq) and idx_revocation_events_published
//     are eligible now that published_at compares raw (sargable); which wins
//     is a stats-dependent cost choice, so only the seek is pinned.
//   - ListAccountStoresToClean must seek the index of each of its two times.
func TestRetentionAndBootstrapScansAreSargable(t *testing.T) {
	_, db := newSessionTestStore(t)

	admin := explainPlan(t, db, loadQuerySQL(t, "users.sql", "GetFirstAdmin"))
	assert.Contains(t, admin[0], "INDEX idx_users_is_admin",
		"GetFirstAdmin must ride the partial admin index; plan: %v", admin)

	assertQuerySeeksIndex(t, db, "DeleteExpiredDelegationTokensBefore",
		loadQuerySQL(t, "delegation_tokens.sql", "DeleteExpiredDelegationTokensBefore"),
		"SCAN ", "idx_delegation_tokens_expires_at", "expires_at<")

	compact := explainPlan(t, db, loadQuerySQL(t, "revocation_events.sql", "DeleteCompactablePublishedRevocationEvents"))
	var compactSeeks bool
	for _, d := range compact {
		require.NotContains(t, d, "SCAN ev",
			"the compaction subquery must not full-scan published events; plan: %v", compact)
		if strings.Contains(d, "SEARCH ev USING") {
			compactSeeks = true
		}
	}
	assert.True(t, compactSeeks, "the compaction subquery must seek an index; plan: %v", compact)

	// The revoked-session probe runs while the caller holds the user-auth row
	// lock, on a table that retains every sign-out, api-token revoke,
	// user_tokens fence and user_info event for the whole cleanup window. Its
	// partial index writes an entry only for the rarest of those kinds, so the
	// insert cost this was once left unindexed to avoid is close to zero.
	assertQuerySeeksIndex(t, db, "SessionRevokedEventExists",
		loadQuerySQL(t, "revocation_events.sql", "SessionRevokedEventExists"),
		"SCAN revocation_events", "idx_revocation_events_session_revoked", "")

	// The hourly cleanup of the account stores must read only the changes and the copies that are
	// old enough. Without the seeks, it reads every waiting change and every Worker of every user.
	clean := loadQuerySQL(t, "account_store.sql", "ListAccountStoresToClean")
	assertQuerySeeksIndex(t, db, "ListAccountStoresToClean, the changes",
		clean, "SCAN c", "idx_account_store_changes_committed", "committed_ms<")
	assertQuerySeeksIndex(t, db, "ListAccountStoresToClean, the copies",
		clean, "SCAN w", "idx_account_store_copies_started", "started_ms<")
}

// TestRevokedTokenSweepsAreSargable pins the query PLAN of the two hourly
// revoked-token retention sweeps: the raw-string `revoked_at < ?` compare
// (bound a canonical-layout SQLiteNullTime cutoff) must seek
// idx_*_revoked_at with an UPPER limit, touching only the cutoff-eligible
// rows. The prior `datetime(revoked_at) < datetime(?)` shape wrapped the
// indexed column in a function, so the planner emitted a lower-limit-only
// SEARCH (`revoked_at>?` -- the partial index's IS NOT NULL floor) and
// evaluated datetime() per revoked row on every sweep; the regression is
// plan-level only (deleted rows stay identical), so it needs an EXPLAIN
// assertion.
func TestRevokedTokenSweepsAreSargable(t *testing.T) {
	_, db := newSessionTestStore(t)
	for _, tc := range []struct{ file, query, table, index string }{
		{"api_tokens.sql", "DeleteRevokedAPITokensBefore", "api_tokens", "idx_api_tokens_revoked_at"},
		{"delegation_tokens.sql", "DeleteRevokedDelegationTokensBefore", "delegation_tokens", "idx_delegation_tokens_revoked_at"},
	} {
		assertQuerySeeksIndex(t, db, tc.table+" sweep",
			loadQuerySQL(t, tc.file, tc.query), "SCAN ", tc.index, "revoked_at<")
	}
}

// TestIDPrefixQueriesAreSargable pins that every server-side ID-prefix query
// (both full-ID exact lookup and short-prefix half-open range scan) seeks an
// index without a table scan, and that every global or composite-(user_id,id)
// prefix query rides primary-key order with no temporary sort.
func TestIDPrefixQueriesAreSargable(t *testing.T) {
	_, db := newSessionTestStore(t)
	cases := []struct {
		file          string
		query         string
		allowUserSort bool // single-user equality queries may seek user_id=? and sort the user's matching rows
	}{
		{"users.sql", "ListUsersByIDExact", false},
		{"users.sql", "ListUsersByIDPrefix", false},
		{"user_sessions.sql", "ListUserSessionsByUserIDExact", false},
		{"user_sessions.sql", "ListUserSessionsByUserIDPrefix", true},
		{"user_sessions.sql", "ListAllActiveSessionsByIDExact", false},
		{"user_sessions.sql", "ListAllActiveSessionsByIDPrefix", false},
		{"api_tokens.sql", "ListAPITokensByUserIDExact", false},
		{"api_tokens.sql", "ListAPITokensByUserIDPrefix", true},
		{"api_tokens.sql", "ListAllAPITokensByIDExact", false},
		{"api_tokens.sql", "ListAllAPITokensByIDPrefix", false},
		{"delegation_tokens.sql", "ListAllDelegationTokensByIDExact", false},
		{"delegation_tokens.sql", "ListAllDelegationTokensByIDPrefix", false},
		{"oauth_clients.sql", "ListOAuthClientsByIDExact", false},
		{"oauth_clients.sql", "ListOAuthClientsByIDPrefix", false},
		{"workers.sql", "ListWorkersByUserIDExact", false},
		{"workers.sql", "ListWorkersByUserIDPrefix", true},
		{"workers.sql", "ListWorkersAdminByIDExact", false},
		{"workers.sql", "ListWorkersAdminByIDPrefix", false},
		{"worker_registration_keys.sql", "ListRegistrationKeysAdminByIDExact", false},
		{"worker_registration_keys.sql", "ListRegistrationKeysAdminByIDPrefix", false},
		{"workspaces.sql", "ListAccessibleWorkspacesByIDExact", false},
		{"workspaces.sql", "ListAccessibleWorkspacesByIDPrefix", true},
		{"layout.sql", "ListTabsByIDExact", false},
		{"layout.sql", "ListTabsByIDPrefix", false},
		{"workspace_sections.sql", "ListWorkspaceSectionsByIDExact", false},
		{"workspace_sections.sql", "ListWorkspaceSectionsByIDPrefix", true},
		{"oauth_providers.sql", "ListOAuthProvidersByIDExact", false},
		{"oauth_providers.sql", "ListOAuthProvidersByIDPrefix", false},
		{"user_sync.sql", "ListClientAcksByPrefix", false},
	}
	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			plan := explainPlan(t, db, loadQuerySQL(t, tc.file, tc.query))
			joined := strings.Join(plan, "\n")
			assert.NotContains(t, joined, "SCAN ", "%s must not table-scan; plan:\n%s", tc.query, joined)
			if !tc.allowUserSort {
				assert.NotContains(t, joined, "TEMP B-TREE FOR ORDER BY", "%s must ride primary-key order without sorting; plan:\n%s", tc.query, joined)
			}
			assert.Contains(t, joined, "SEARCH ", "%s must perform an indexed SEARCH; plan:\n%s", tc.query, joined)
		})
	}
}

func TestLayoutTabLookupQueriesUseCompositeIndexes(t *testing.T) {
	_, db := newSessionTestStore(t)
	cases := []struct {
		query string
		index string
	}{
		{"RepointLayoutTabsTileBulk", "idx_layout_tabs_tile"},
		{"DetachLayoutTabsByParentIDs", "idx_layout_tabs_parent"},
	}
	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			sqlText := loadQuerySQL(t, "layout.sql", tc.query)
			sqlText = strings.ReplaceAll(sqlText, "sqlc.slice('from_tile_ids')", "?, ?")
			sqlText = strings.ReplaceAll(sqlText, "sqlc.slice('parent_tab_ids')", "?, ?")
			plan := explainPlan(t, db, sqlText)
			joined := strings.Join(plan, "\n")
			assert.NotContains(t, joined, "SCAN ", "%s must not table-scan; plan:\n%s", tc.query, joined)
			assert.Contains(t, joined, "INDEX "+tc.index, "%s must seek %s; plan:\n%s", tc.query, tc.index, joined)
		})
	}
}
