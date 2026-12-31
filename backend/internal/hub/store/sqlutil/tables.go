package sqlutil

import (
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// SQLTruncateTableOrder is the ordered list of SQL tables for truncation.
// Tables are ordered so that foreign key constraints are satisfied
// (children before parents).
var SQLTruncateTableOrder = []string{
	"artifact_viewer_lifetimes",
	"worker_tab_publications",
	"sealed_automation_events",
	"tab_replacements",
	"oauth_authorization_codes",
	"oauth_user_links", "oauth_providers",
	"altcha_used_salts", "hub_settings",
	"hub_runtime_lease", "revocation_events", "revocation_event_sequence",
	"initial_setup_lock",
	"workspace_location_order", "workspace_checkout_pins", "native_agent_tab_lineages", "layout_tabs",
	"layout_floating_windows", "layout_nodes", "user_command_receipts",
	"layout_event_entries", "layout_workspace_ends", "layout_event_heads",
	"workspace_section_items", "workspace_sections",
	"delegation_tokens", "api_tokens",
	// oauth_clients comes after every table whose foreign key points at it --
	// api_tokens and oauth_authorization_codes -- and
	// before users, which its own owner and vouch columns point at.
	"oauth_clients",
	"checkout_pin_reservations",
	"workspaces",
	"account_store_copy_pages", "account_store_copies", "account_store_workers",
	"account_store_change_keys", "account_store_changes", "account_store_revisions", "account_store_heads",
	"worker_registration_keys", "workers", "worker_enrollment_revisions",
	"passkey_credentials",
	"user_client_acks", "user_sync_heads",
	"user_sessions", "users",
}

// TruncateStatement is the DELETE one table needs to be emptied between tests.
//
// It handles tables whose rows are not all test data (oauth_clients built-in
// registrations seeded by store.SeedBuiltIns and the initial_setup_lock
// singleton row). Expressing their preservation as a predicate avoids a second
// copy of seeded VALUES and keeps one table list across every test helper.
func TruncateStatement(table string) string {
	switch table {
	case "oauth_clients":
		// The built-in registrations are schema, not fixture data.
		//
		// The ordinal is interpolated from the enum rather than spelled, so a
		// renumber moves the predicate with it. It cannot be a bound parameter:
		// callers pass this to Exec with no arguments, and the one before it
		// compared the column against the WORD `builtin` -- which, once the
		// column held an ordinal, matched no row and deleted every built-in,
		// leaving api_tokens.client_id with nothing to point at.
		return fmt.Sprintf("DELETE FROM oauth_clients WHERE registration_source <> %d",
			leapmuxv1.AppRegistrationSource_APP_REGISTRATION_SOURCE_BUILTIN)
	case "initial_setup_lock":
		// The singleton lock row (id = 1) is immutable schema state that
		// serializes initial /setup across replicas; keep it seeded across
		// test truncations.
		return "DELETE FROM initial_setup_lock WHERE id <> 1"
	}
	return "DELETE FROM " + table
}
