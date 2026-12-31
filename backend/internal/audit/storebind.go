package audit

// ownerColumns are the columns that name a row's owner. A query filtering on
// one of these in its WHERE clause is an ownership predicate, and the Go method
// that runs it must refuse an unminted caller before binding.
//
// This slice is the single source of truth for BOTH halves of the rule: the
// regex that recognises an ownership predicate in a sqlc query is built from
// it, and the function-level scan over runtime-composed SQL reads it directly
// (mentionsOwnerColumn). A column added here is therefore covered everywhere at
// once. It used to be restated inside that regex, and the rule's one silent
// failure mode is a column the scan does not know -- the query is simply never
// classified as an ownership predicate, and nothing anywhere reports a gap.
//
// A provenance column with a foreign key onto users belongs here too, because
// of the rule's polarity: this list decides which WHERE clauses get classified
// at all, so a column left off it is silently outside every check. One that a
// query starts filtering on later is then classified from the first day rather
// than from the day somebody notices.
//
// verified_by_user_id is NOT here, and the tripwire below is why: it is the one
// provenance column that carries no foreign key onto users, so listing it would
// be a stale entry rather than early coverage. See the oauth_clients migration
// for why it cannot have one.
var ownerColumns = []string{
	"user_id", "owner_user_id", "registered_by", "created_by",
}

// unguardedOwnerFilterQueries are the queries whose WHERE clause names an owner
// column but whose caller deliberately does NOT route the bind through
// userid.OwnerFilter, each with why.
//
// The rule this backs is the one that actually shipped a live fail-open: a zero
// userid.UserID unwraps to "", and "" does not fail to match a `WHERE user_id =
// ?` predicate -- it MATCHES every row whose owner column is blank, which all
// three dialects permit. ListAccessibleWorkspaces bound it raw and returned
// every blank-owner workspace for that user.
//
// It is derived from the SQL rather than from the Go on purpose. An INSERT has
// no WHERE, so writes are out of scope automatically and need no allowlist; the
// ~37 raw unwraps that remain are column VALUES, not predicates, and this rule
// never looks at them.
//
// Deriving the rule from the SQL made it precise enough that the HUB half needs
// no entries at all, and that is the outcome to preserve there: writes have no
// WHERE and never enter scope, `UPDATE ... SET user_id = ?` binds a value rather
// than a predicate, and LockUserAuthState filters `users.id` -- a primary key,
// not an owner reference. An entry here should be rare and always carry a reason
// a reviewer can check.
//
// The three entries below are all one argument, and it is a property of the
// SCHEMA rather than of any caller: worktree_tabs.user_id is deliberately the empty string for
// AGENT/TERMINAL links. Agent and terminal ids are globally unique, so those
// links need no owner to disambiguate them, and worker/service.worktreeTabUserID
// normalizes BOTH the write and every read to that same empty string. The blank owner these
// queries bind is therefore the value the row was written with, not an unminted
// caller -- refusing it would make every agent/terminal tab close a silent no-op
// and leak the worktree it was meant to release. FILE links, where the owner IS
// load-bearing (file tab ids are unique only within a user), carry a real owner
// through the same parameter, and checkOwnerScopedQueries independently requires
// each of these queries to specify user_id so that half stays scoped.
var unguardedOwnerFilterQueries = map[string]string{
	"GetWorktreeForTab":         "worktree_tabs.user_id is '' by design for AGENT/TERMINAL links; see the block comment above",
	"RemoveWorktreeTab":         "worktree_tabs.user_id is '' by design for AGENT/TERMINAL links; see the block comment above",
	"DeleteWorktreeTabsByTabID": "worktree_tabs.user_id is '' by design for AGENT/TERMINAL links; see the block comment above",
	// Cleanup binds no caller ID. The owner comparison matches each stored link to its own liveness row.
	"DeleteDeadWorktreeTabs": "This maintenance query binds a worktree ID. Its user_id comparison joins stored keys and accepts no caller ID.",
	// Cross-user TTL sweeps bind only a cutoff timestamp. Their PostgreSQL CTE joins stored user_id keys and accepts no caller ID.
	"DeleteExpiredCommandReceipts":            "Cross-user TTL sweep binding only a cutoff timestamp. Its PostgreSQL CTE joins stored user_id keys and accepts no caller ID.",
	"DeleteExpiredRetiredReplacementReceipts": "Cross-user TTL sweep binding only a cutoff timestamp and batch limit. Its PostgreSQL CTE and NOT EXISTS join stored user_id keys and accept no caller ID.",
	"DeleteExpiredTabReplacements":            "Cross-user TTL sweep binding only a cutoff timestamp and batch limit. Its PostgreSQL CTE joins stored owner_user_id keys and accepts no caller ID.",
	"PruneClientAcksBefore":                   "Cross-user TTL sweep binding only a cutoff timestamp. Its PostgreSQL CTE joins stored user_id keys and accepts no caller ID.",
	"ListAccountStoresToClean":                "the cleanup looks for the accounts with a change that waits too long, so it reads every account. The owner column only joins a change with the positions of its account",
	"HardDeleteWorkspacesBefore":              "the cleanup covers every account. The owner column only joins a workspace with its title in the account store, and no caller gives an owner",
	// The per-user disconnect authorization-code spend. Its user_id is not a
	// CALLER id: it identifies WHOSE outstanding codes to spend. It takes a
	// typed userid.UserID, and each Go wrapper refuses a zero id with
	// ErrInvalidArgument before binding. The scanner recognizes
	// userid.OwnerFilter/userid.New spellings, not the IsZero check on an
	// already-typed value, so it is registered here with that reason rather
	// than contorting the guard into a re-mint round trip.
	"ConsumeActiveAuthorizationCodesForUserClient": "the disconnect's outstanding-code spend; refuses a zero typed userid.UserID before binding",
}

// unscopedOwnerKeyedQueries are the queries that touch an owner-keyed table --
// one whose PRIMARY KEY is composite AND contains an owner column -- without
// naming that column in their WHERE clause, each with why.
//
// The rule this backs (checkOwnerScopedQueries) is the UNIVERSAL half of the
// store-bind rule, and it exists because the other half is a conditional: "IF a
// query binds an owner column, THEN its caller must refuse an unminted id". A
// query that simply omits the owner column is outside that domain, so it is
// never classified and nothing reports it -- green by construction. That is how
// a cross-tenant read of an owner-keyed table (such as layout_tabs), filtered on
// workspace_id alone while the row identity is (user_id, tab_id), shipped past
// both SQL-derived rules.
//
// An entry here is a claim that the query is owner-blind ON PURPOSE and that
// matching another user's row is the intended behaviour -- a whole-table sweep,
// a ref-count, a cascade. That is a much narrower claim than "this caller is
// trusted", which is why the composite-key narrowing matters: widening the
// population to every table with an owner FK measured at ~200 queries
// repo-wide, and an exemption table that size is a rubber stamp rather than a
// reviewed list.
var unscopedOwnerKeyedQueries = map[string]string{
	"ListLiveTabWorkingDirs":      "Worktree safety checks require every owner's live tabs. The payload join matches tab type, tab ID, and owner.",
	"GetOpenTabIDForMint":         "Worker-global delegation mint picker; returns any live root agent, terminal, or BROWSER tab on this single-owner Worker and accepts no caller ID.",
	"DeleteClosedAgentsBefore":    "agents are Worker-global and their ids are globally unique; the owner-blind tab_creations check can only retain an agent longer, never select or delete another owner's resource",
	"DeleteClosedTerminalsBefore": "terminals are Worker-global and their ids are globally unique; the owner-blind tab_creations check can only retain a terminal longer, never select or delete another owner's resource",

	// ---- deliberately cross-owner sweeps ----
	//
	// Each of these exists to walk EVERY owner's rows; naming the owner column
	// would not narrow a mistake, it would break the feature.

	// Provider teardown: deleting an oauth_providers row must take every
	// user's link with it, which is what the FK cascade would do anyway.
	"DeleteOAuthUserLinksByProvider": "deleting a provider must drop every owner's link to it; the users(id) FK cascades the other axis identically",
	"PruneClientAcksBefore":          "cross-user TTL sweep removing stale user_client_acks rows older than cutoff; accepts no caller ID",
	"DeleteExpiredCommandReceipts":   "cross-user TTL sweep removing expired user_command_receipts rows older than cutoff; accepts no caller ID",

	// ---- the non-owner half IS a key ----

	// oauth_user_links carries UNIQUE INDEX (provider_id, provider_subject),
	// so this lookup cannot match a second row -- and it is the query that
	// DISCOVERS the owner during a provider login, so it has none to bind.
	"GetOAuthUserLink": "idx_oauth_user_links_provider_subject makes (provider_id, provider_subject) unique, and this is the login lookup that resolves WHICH user the external subject maps to",

	// ---- worker: deliberately cross-owner ----

	// The reconciler and the backfill both walk the whole table on purpose;
	// the per-row owner is read back out and used to scope everything they do
	// with it (see OrphanReconciler.reconcileTabPayloads' ownerScope guard).
	"ListAllWorkerTabPayloads": "the orphan reconciler and the worktree-link backfill walk EVERY owner's rows by design, and re-scope per row from the user_id they read back",
	// worktree_tabs ref-counting is cross-owner BY DEFINITION: the count
	// exists to stop one user's close from removing a worktree another user
	// still has a file tab open in.
	"CountWorktreeTabs": "the worktree ref-count must see every owner's links, or one user's close removes a worktree another user is still working in",
	// The cascade half of the same ref-count.
	"DeleteWorktreeTabsByWorktreeID": "the worktree row is gone, so every owner's link to it must go with it",
	// The artifact expiry sweep walks every owner's families on purpose.
	"DeleteExpiredArtifactFamilies": "the expiry sweep walks every owner's families; its artifact_tab_refs EXISTS can only keep a referenced revision alive, never select or delete another owner's row",
	// The group sweeps walk every owner's trees for the same reason.
	"DeleteExpiredArtifactGroups": "the expiry sweep walks every owner's group trees; its tab-reference EXISTS checks can only keep a pinned tree alive, never select or delete another owner's row",
	"DeleteUnpinnedEmptySubgroup": "the DELETE binds owner_user_id on artifact_groups; only its artifact_group_tab_refs check is owner-blind, and that check can only keep a pinned subgroup",
	// Worker lifecycle impact inspection must see open terminal creations for
	// every owner so a foreign-owned or incomplete terminal blocks shutdown.
	"ListLifecycleTerminalOwners": "lifecycle impact inspection reads open terminal creation owners across all users on purpose so any foreign, blank-owner, or uncommitted terminal fails closed",
}
