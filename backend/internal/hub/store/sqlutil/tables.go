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
	"oauth_authorization_codes",
	"oauth_user_links", "oauth_providers",
	"altcha_used_salts", "hub_settings",
	"hub_runtime_lease", "revocation_events", "revocation_event_sequence",
	"initial_setup_lock",
	"workspace_checkout_pins", "native_agent_tab_lineages", "layout_tabs",
	"layout_floating_windows", "layout_nodes", "user_command_receipts",
	"layout_event_entries", "layout_workspace_ends", "layout_event_heads",
	"workspace_section_items", "workspace_sections",
	"delegation_tokens", "api_tokens",
	// oauth_clients comes after every table whose foreign key points at it --
	// api_tokens and oauth_authorization_codes -- and
	// before users, which its own owner and vouch columns point at.
	"oauth_clients",
	"workspace_creation_requests", "workspace_creation_keys", "checkout_pin_reservations",
	"workspaces", "worker_registration_keys", "workers", "worker_enrollment_revisions",
	"passkey_credentials",
	"user_client_acks", "user_sync_heads",
	"user_sessions", "users",
}

// TruncateStatement is the DELETE one table needs to be emptied between tests.
//
// It exists for the ONE table whose rows are not all test data. Every store
// open seeds oauth_clients with the three registrations this build ships
// (store.SeedBuiltIns) -- their fields are constants of the build, and
// api_tokens.client_id is a NOT NULL foreign key onto them -- so a plain
// DELETE leaves every later insert failing the constraint. It is the same
// reason the helpers re-seed revocation_event_sequence, expressed as a
// predicate rather than as a re-insert so no second copy of the seeded VALUES
// exists.
//
// A statement rather than a second list, because a caller that iterated one
// list for the plain tables and another for the predicated ones could drop a
// table from both.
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
