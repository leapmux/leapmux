package db_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
)

// The initial schema cannot bind a query parameter. These tests compare each
// literal ordinal range with the proto enum that supplies its numbering.
// The hub store checks its schema with the same method.
const workerMigration = "migrations/00001_initial.sql"

// agentMessageOrdinal is the AgentInputKind ordinal that the sender tie CHECKs
// of agent_input_queue_items spell as a literal.
const agentMessageOrdinal = int64(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AGENT_MESSAGE)

type integerEnumColumn struct {
	label, update, read string
	minimum, maximum    int64
	// admitted lists the ordinals the column accepts when the set is NOT the
	// plain minimum-to-maximum range. Nil means every ordinal in that range.
	admitted []int64
	// nullable admits SQL NULL as the absence of a selected ordinal.
	nullable bool
}

// accepts reports whether the column takes one ordinal.
func (c integerEnumColumn) accepts(ordinal int64) bool {
	if c.admitted == nil {
		return c.minimum <= ordinal && ordinal <= c.maximum
	}
	return slices.Contains(c.admitted, ordinal)
}

// The Worker accepts exactly the assigned provider numbers, excluding
// UNSPECIFIED. The number of providers is not the largest assigned value.
func providerOrdinals() []int64 {
	var values []int64
	for number := range leapmuxv1.AgentProvider_name {
		if number != 0 {
			values = append(values, int64(number))
		}
	}
	slices.Sort(values)
	return values
}

func integerEnumColumns(t *testing.T) []integerEnumColumn {
	t.Helper()
	providers := providerOrdinals()
	return []integerEnumColumn{
		{"tab_creations.state", "UPDATE tab_creations SET state = ?", "SELECT typeof(state), state FROM tab_creations", 1, 6, nil, false},
		{"tab_creations.tab_type", "UPDATE tab_creations SET tab_type = ?", "SELECT typeof(tab_type), tab_type FROM tab_creations", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.TabType_name)), nil, false},
		{"worker_tab_payloads.tab_type", "UPDATE worker_tab_payloads SET tab_type = ?", "SELECT typeof(tab_type), tab_type FROM worker_tab_payloads", int64(leapmuxv1.TabType_TAB_TYPE_FILE), int64(lastDeclaredOrdinal(t, leapmuxv1.TabType_name)), nil, false},
		{"artifact_snapshots.kind", "UPDATE artifact_snapshots SET kind = ?", "SELECT typeof(kind), kind FROM artifact_snapshots", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.ArtifactKind_name)), nil, false},
		{"artifact_snapshot_provenance.capture_kind", "UPDATE artifact_snapshot_provenance SET capture_kind = ?", "SELECT typeof(capture_kind), capture_kind FROM artifact_snapshot_provenance", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.ArtifactBrowserCaptureKind_name)), nil, false},
		{"artifact_snapshot_computer_provenance.capture_kind", "UPDATE artifact_snapshot_computer_provenance SET capture_kind = ?", "SELECT typeof(capture_kind), capture_kind FROM artifact_snapshot_computer_provenance", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.ArtifactComputerCaptureKind_name)), nil, false},
		{"artifact_snapshots.content_compression", fmt.Sprintf("UPDATE artifact_snapshots SET content_compression = ?1, uncompressed_size = CASE WHEN ?1 = %d THEN 2 ELSE 1 END", leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD), "SELECT typeof(content_compression), content_compression FROM artifact_snapshots", int64(leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE), int64(leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD), nil, false},
		{"artifact_snapshots.markdown_preview_compression", fmt.Sprintf(`UPDATE artifact_snapshots
			SET kind = %d, markdown_preview = X'01', markdown_preview_compression = ?1,
			markdown_preview_size = CASE WHEN ?1 = %d THEN 2 ELSE 1 END`,
			leapmuxv1.ArtifactKind_ARTIFACT_KIND_MERMAID, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD),
			"SELECT typeof(markdown_preview_compression), markdown_preview_compression FROM artifact_snapshots",
			int64(leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE), int64(leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD), nil, false},
		{"tab_creations.cancel_action", "UPDATE tab_creations SET cancel_action = ?1, cancel_mode = CASE WHEN ?1 IS NULL THEN NULL ELSE 1 END", "SELECT typeof(cancel_action), cancel_action FROM tab_creations", 1, 2, nil, true},
		{"tab_creations.cancel_mode", "UPDATE tab_creations SET cancel_mode = ?1, cancel_action = CASE WHEN ?1 IS NULL THEN NULL ELSE 1 END", "SELECT typeof(cancel_mode), cancel_mode FROM tab_creations", 1, 4, nil, true},
		{"agent_failovers.target_provider", "UPDATE agent_failovers SET target_provider = ?", "SELECT typeof(target_provider), target_provider FROM agent_failovers", 1, slices.Max(providers), providers, false},
		{"agent_failovers.state", "UPDATE agent_failovers SET state = ?", "SELECT typeof(state), state FROM agent_failovers", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.AgentFailoverState_name)), nil, false},
		{"agents.agent_provider", "UPDATE agents SET agent_provider = ?", "SELECT typeof(agent_provider), agent_provider FROM agents", 1, slices.Max(providers), providers, false},
		{"provider_option_catalogs.agent_provider", "UPDATE provider_option_catalogs SET agent_provider = ?", "SELECT typeof(agent_provider), agent_provider FROM provider_option_catalogs", 1, slices.Max(providers), providers, false},
		{"agents.goal_status", "UPDATE agents SET goal_status = ?", "SELECT typeof(goal_status), goal_status FROM agents", 0, 5, nil, false},
		{"agents.pending_permission_preset", "UPDATE agents SET pending_permission_preset = ?", "SELECT typeof(pending_permission_preset), pending_permission_preset FROM agents", 1, int64(len(leapmuxv1.PermissionPresetKind_name) - 1), nil, true},
		{"messages.content_compression", "UPDATE messages SET content_compression = ?", "SELECT typeof(content_compression), content_compression FROM messages", 1, 2, nil, false},
		{"messages.supplemental_content_compression", "UPDATE messages SET supplemental_content_compression = ?", "SELECT typeof(supplemental_content_compression), supplemental_content_compression FROM messages", 1, 2, nil, false},
		// The tie CHECKs demand a sender exactly when the kind is an agent
		// message, so the update writes the sender from the same bound
		// parameter (?1 appears three times). A range refusal then cannot hide
		// behind a tie refusal.
		{"agent_input_queue_items.kind", fmt.Sprintf("UPDATE agent_input_queue_items SET kind = ?1, sender_tab_id = CASE WHEN ?1 = %[1]d THEN 'enum-sender' ELSE '' END, sender_provider = CASE WHEN ?1 = %[1]d THEN %[2]d ELSE NULL END", agentMessageOrdinal, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), "SELECT typeof(kind), kind FROM agent_input_queue_items", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.AgentInputKind_name)), nil, false},
		// A provider needs a sender tab and the agent-message kind beside it,
		// and NULL needs neither, so the update writes all three from ?1.
		{"agent_input_queue_items.sender_provider", fmt.Sprintf("UPDATE agent_input_queue_items SET sender_provider = ?1, sender_tab_id = CASE WHEN ?1 IS NULL THEN '' ELSE 'enum-sender' END, kind = CASE WHEN ?1 IS NULL THEN 1 ELSE %d END", agentMessageOrdinal), "SELECT typeof(sender_provider), sender_provider FROM agent_input_queue_items", 1, slices.Max(providers), providers, true},
		{"agent_input_queue_items.state", "UPDATE agent_input_queue_items SET state = ?", "SELECT typeof(state), state FROM agent_input_queue_items", 1, 5, nil, false},
		// The tie CHECK demands a change exactly for HOLDS, so the update writes both from ?1.
		{"agent_memory_objects.block_state", "UPDATE agent_memory_objects SET block_state = ?1, block_change_id = CASE WHEN ?1 = 1 THEN 'change' ELSE NULL END", "SELECT typeof(block_state), block_state FROM agent_memory_objects", 1, 3, nil, true},
		{"control_deliveries.state", "UPDATE control_deliveries SET state = ?", "SELECT typeof(state), state FROM control_deliveries", 1, 4, nil, false},
		{"control_deliveries.kind", "UPDATE control_deliveries SET kind = ? WHERE id = 'enum-unattached'", "SELECT typeof(kind), kind FROM control_deliveries WHERE id = 'enum-unattached'", 1, 2, nil, false},
		// The tie CHECK demands follow_up text exactly when the kind is non-zero,
		// so the update writes both from one bound parameter (?1 appears twice).
		// A range refusal then cannot hide behind a tie refusal.
		{"control_response_payloads.follow_up_kind", "UPDATE control_response_payloads SET follow_up_kind = ?1, follow_up = CASE WHEN ?1 = 0 THEN '' ELSE 'answer' END", "SELECT typeof(follow_up_kind), follow_up_kind FROM control_response_payloads", 0, 7, []int64{0, 6, 7}, false},
		{"agent_todos.status", "UPDATE agent_todos SET status = ?", "SELECT typeof(status), status FROM agent_todos", 1, 7, nil, false},
		{"agent_background_tasks.kind", "UPDATE agent_background_tasks SET kind = ?", "SELECT typeof(kind), kind FROM agent_background_tasks", 1, 3, nil, false},
		{"agent_background_tasks.role", "UPDATE agent_background_tasks SET role = ?", "SELECT typeof(role), role FROM agent_background_tasks", 1, 3, nil, false},
		{"agent_background_tasks.status", "UPDATE agent_background_tasks SET status = ?", "SELECT typeof(status), status FROM agent_background_tasks", 1, 8, nil, false},
		{"semantic_event_feed_heads.tab_type", "UPDATE semantic_event_feed_heads SET tab_type = ?", "SELECT typeof(tab_type), tab_type FROM semantic_event_feed_heads", 1, 2, nil, false},
		{"semantic_event_tails.tab_type", "UPDATE semantic_event_tails SET tab_type = ? WHERE tab_id = 'enum-tail-only'", "SELECT typeof(tab_type), tab_type FROM semantic_event_tails WHERE tab_id = 'enum-tail-only'", 1, 2, nil, false},
		// CHECK ties gap_reason IS NULL to length(fact) > 0, so update both from ?1.
		{"semantic_event_entries.gap_reason", "UPDATE semantic_event_entries SET gap_reason = ?1, fact = CASE WHEN ?1 IS NULL THEN X'01' ELSE X'' END", "SELECT typeof(gap_reason), gap_reason FROM semantic_event_entries", 2, 3, nil, true},
		{"ssh_hosts.binary_source", "UPDATE ssh_hosts SET binary_source = ?", "SELECT typeof(binary_source), binary_source FROM ssh_hosts", 1, 4, nil, false},
		{"ssh_hosts.transport_mode", "UPDATE ssh_hosts SET transport_mode = ?", "SELECT typeof(transport_mode), transport_mode FROM ssh_hosts", 1, 3, nil, false},
		{"worker_settings.color", "UPDATE worker_settings SET color = ?", "SELECT typeof(color), color FROM worker_settings", 1, int64(leapmuxv1.WorkerColor_WORKER_COLOR_ROSE), nil, true},
		{"tab_attention.tab_type", "UPDATE tab_attention SET tab_type = ?", "SELECT typeof(tab_type), tab_type FROM tab_attention", 1, 2, []int64{1, 2}, false},
		{"tab_attention.attention_kind", "UPDATE tab_attention SET attention_kind = ?1, attention_seq = CASE WHEN ?1 IS NULL THEN 0 ELSE 1 END, ack_seq = 0, occurred_at = CASE WHEN ?1 IS NULL THEN NULL ELSE '2026-01-01T00:00:00.000Z' END", "SELECT typeof(attention_kind), attention_kind FROM tab_attention", 1, 5, nil, true},
		{"side_chat_turns.agent_provider", "UPDATE side_chat_turns SET agent_provider = ?", "SELECT typeof(agent_provider), agent_provider FROM side_chat_turns", 1, slices.Max(providers), providers, false},
		{"side_chat_turns.state", "UPDATE side_chat_turns SET state = ?", "SELECT typeof(state), state FROM side_chat_turns", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.SideChatTurnState_name)), nil, false},
		{"review_draft_comments.side", "UPDATE review_draft_comments SET side = ?1, anchor_kind = CASE WHEN ?1 IS NULL THEN 2 ELSE 1 END", "SELECT typeof(side), side FROM review_draft_comments", 1, int64(leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_BOTH), nil, true},
		{"review_draft_comments.anchor_kind", "UPDATE review_draft_comments SET anchor_kind = ?1, side = CASE WHEN ?1 = 1 THEN 1 ELSE NULL END", "SELECT typeof(anchor_kind), anchor_kind FROM review_draft_comments", 1, int64(leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_TERMINAL), nil, false},
		{"usage_accounts.agent_provider", "UPDATE usage_accounts SET agent_provider = ?", "SELECT typeof(agent_provider), agent_provider FROM usage_accounts", 1, slices.Max(providers), providers, false},
		{"usage_events.agent_provider", "UPDATE usage_events SET agent_provider = ?", "SELECT typeof(agent_provider), agent_provider FROM usage_events", 1, slices.Max(providers), providers, false},
		{"usage_events.source_origin", "UPDATE usage_events SET source_origin = ?", "SELECT typeof(source_origin), source_origin FROM usage_events", 1, 2, nil, false},
		{"usage_events.cost_source", "UPDATE usage_events SET cost_source = ?", "SELECT typeof(cost_source), cost_source FROM usage_events", 1, 6, nil, false},
		{"usage_hourly_rollups.agent_provider", "UPDATE usage_hourly_rollups SET agent_provider = ?", "SELECT typeof(agent_provider), agent_provider FROM usage_hourly_rollups", 1, slices.Max(providers), providers, false},
		{"usage_hourly_rollups.source_origin", "UPDATE usage_hourly_rollups SET source_origin = ?", "SELECT typeof(source_origin), source_origin FROM usage_hourly_rollups", 1, 2, nil, false},
		{"usage_hourly_rollups.cost_source", "UPDATE usage_hourly_rollups SET cost_source = ?", "SELECT typeof(cost_source), cost_source FROM usage_hourly_rollups", 1, 6, nil, false},
		{"usage_quota_snapshots.agent_provider", "UPDATE usage_quota_snapshots SET agent_provider = ?", "SELECT typeof(agent_provider), agent_provider FROM usage_quota_snapshots", 1, slices.Max(providers), providers, false},
		{"usage_quota_snapshots.primitive_kind", "UPDATE usage_quota_snapshots SET primitive_kind = ?", "SELECT typeof(primitive_kind), primitive_kind FROM usage_quota_snapshots", 1, 3, nil, false},
		{"usage_quota_snapshots.status", "UPDATE usage_quota_snapshots SET status = ?", "SELECT typeof(status), status FROM usage_quota_snapshots", 1, 4, nil, false},
		{"usage_quota_snapshots.source_provenance", "UPDATE usage_quota_snapshots SET source_provenance = ?", "SELECT typeof(source_provenance), source_provenance FROM usage_quota_snapshots", 1, 5, nil, false},
		{"usage_scan_cursors.agent_provider", "UPDATE usage_scan_cursors SET agent_provider = ?", "SELECT typeof(agent_provider), agent_provider FROM usage_scan_cursors", 1, slices.Max(providers), providers, false},
		{"usage_provider_scan_prefs.agent_provider", "UPDATE usage_provider_scan_prefs SET agent_provider = ?", "SELECT typeof(agent_provider), agent_provider FROM usage_provider_scan_prefs", 1, slices.Max(providers), providers, false},
		{"usage_provider_scan_prefs.consent", "UPDATE usage_provider_scan_prefs SET consent = ?", "SELECT typeof(consent), consent FROM usage_provider_scan_prefs", 1, 3, nil, false},
		{"usage_quota_refresh_state.agent_provider", "UPDATE usage_quota_refresh_state SET agent_provider = ?", "SELECT typeof(agent_provider), agent_provider FROM usage_quota_refresh_state", 1, slices.Max(providers), providers, false},
		{"automations.workspace_state", "UPDATE automations SET workspace_state = ?", "SELECT typeof(workspace_state), workspace_state FROM automations", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.AutomationWorkspaceState_name)), nil, false},
		{"automations.pause_reason", "UPDATE automations SET pause_reason = ?", "SELECT typeof(pause_reason), pause_reason FROM automations", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.AutomationPauseReason_name)), nil, true},
		{"automations.news", "UPDATE automations SET news = ?", "SELECT typeof(news), news FROM automations", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.AutomationNews_name)), nil, true},
		// A tie CHECK demands an end exactly for a run that neither starts nor works, so the update
		// writes both from ?1. A range refusal then cannot hide behind a tie refusal.
		{"automation_runs.status", "UPDATE automation_runs SET status = ?1, ended_at = CASE WHEN ?1 IN (1, 2) THEN NULL ELSE '' END, released_at = CASE WHEN ?1 >= 7 THEN '' END, cleaned_at = CASE WHEN ?1 >= 7 THEN '' END, agent_id = CASE WHEN ?1 >= 7 THEN '' ELSE 'agent' END, input_id = CASE WHEN ?1 >= 7 THEN '' ELSE 'input' END", "SELECT typeof(status), status FROM automation_runs", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.AutomationRunStatus_name)), nil, false},
		{"automation_runs.alert", fmt.Sprintf("UPDATE automation_runs SET alert = ?1, status = %d, ended_at = '2026-01-01T00:00:00.000Z'", leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_FAILED), "SELECT typeof(alert), alert FROM automation_runs", int64(leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_FAILED), int64(leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT), nil, true},
		{"automation_webhook_deliveries.mode", "UPDATE automation_webhook_deliveries SET mode = ?", "SELECT typeof(mode), mode FROM automation_webhook_deliveries", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.AutomationWebhookMode_name)), nil, false},
		{"automation_webhook_deliveries.status", "UPDATE automation_webhook_deliveries SET status = ?", "SELECT typeof(status), status FROM automation_webhook_deliveries", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.AutomationWebhookDeliveryStatus_name)), nil, false},
		{"search_dirty.kind", "UPDATE search_dirty SET kind = ? WHERE source_id = 'enum-search-dirty'", "SELECT typeof(kind), kind FROM search_dirty WHERE source_id = 'enum-search-dirty'", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.SearchDirtyKind_name)), nil, false},
		{"computer_policy.local_opt_in_ceiling", "UPDATE computer_policy SET local_opt_in_ceiling = ?", "SELECT typeof(local_opt_in_ceiling), local_opt_in_ceiling FROM computer_policy", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.ComputerPolicyMode_name)), nil, false},
		{"computer_policy.policy_mode", "UPDATE computer_policy SET policy_mode = ?", "SELECT typeof(policy_mode), policy_mode FROM computer_policy", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.ComputerPolicyMode_name)), nil, false},
		{"computer_audit_log.actor_kind", "UPDATE computer_audit_log SET actor_kind = ?", "SELECT typeof(actor_kind), actor_kind FROM computer_audit_log", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.ComputerAuditActorKind_name)), nil, false},
		{"computer_audit_log.event_kind", "UPDATE computer_audit_log SET event_kind = ?", "SELECT typeof(event_kind), event_kind FROM computer_audit_log", 1, int64(lastDeclaredOrdinal(t, leapmuxv1.ComputerAuditEventKind_name)), nil, false},
	}
}

func integerEnumStore(t *testing.T) *sql.DB {
	t.Helper()
	store, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, store.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), store))
	for _, statement := range []string{
		"INSERT INTO agents (id) VALUES ('enum-owner')",
		"INSERT INTO agent_failovers (id, request_id, owner_user_id, worker_id, hub_authority_id, old_agent_id, new_agent_id, target_provider, state, request_payload) VALUES ('enum-failover', 'enum-request', 'user', 'worker', 'hub', 'enum-owner', 'enum-successor', 1, 1, X'')",
		"INSERT INTO tab_creations(user_id,worker_id,tab_id,tab_type,request_hash,request_payload,publication_payload,runtime_payload,state) VALUES ('user','worker','tab',1,zeroblob(32),X'',X'',X'',1)",
		"INSERT INTO worker_tab_payloads (user_id, tab_id, tab_type, payload) VALUES ('user', 'payload-tab', 3, X'')",
		"INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, source, content_compression, uncompressed_size) VALUES ('snapshot', 1, 1, 'text/plain', X'01', 1, 1)",
		"INSERT INTO artifact_snapshot_provenance (snapshot_id, capture_kind) VALUES ('snapshot', 1)",
		"INSERT INTO artifact_snapshot_computer_provenance (snapshot_id, capture_kind) VALUES ('snapshot', 1)",
		"INSERT INTO messages (id, agent_id, seq, source, content, content_compression) VALUES ('enum-message', 'enum-owner', 1, 1, X'7b7d', 1)",
		"INSERT INTO agent_input_queue_items (id, agent_id, order_index, kind, state, idempotency_key) VALUES ('enum-input', 'enum-owner', 1, 1, 1, 'enum-key')",
		"INSERT INTO control_deliveries (id, agent_id, kind, operation_id, instance_id, state) VALUES ('enum-response', 'enum-owner', 1, 'enum-request', 'enum-claim', 1)",
		"INSERT INTO control_response_payloads (delivery_id) VALUES ('enum-response')",
		"INSERT INTO control_deliveries (id, agent_id, kind, operation_id, instance_id, state) VALUES ('enum-unattached', 'enum-owner', 1, 'unattached', '', 1)",
		"INSERT INTO control_deliveries (id, agent_id, kind, operation_id, instance_id, state) VALUES ('enum-review', 'enum-owner', 2, 'review', 'session', 1)",
		"INSERT INTO auto_review_approval_payloads (delivery_id, message_id) VALUES ('enum-review', 'enum-message')",
		"INSERT INTO agent_todos (agent_id, seq, content, status) VALUES ('enum-owner', 1, 'todo', 1)",
		"INSERT INTO semantic_event_journal (singleton, worker_id, owner_user_id, journal_id, cursor_key, dirty, entry_count, payload_bytes) VALUES (1, 'enum-worker', 'enum-user', 'enum-journal', zeroblob(32), 0, 1, 1)",
		"INSERT INTO semantic_event_feed_heads (tab_type, singleton, high_sequence) VALUES (1, 1, 1)",
		"INSERT INTO semantic_event_tails (tab_type, tab_id, tab_stream_id, high_sequence, floor_sequence, last_observed_unix_millis) VALUES (1, 'enum-tab', 'enum-stream', 1, 0, 1)",
		"INSERT INTO semantic_event_tails (tab_type, tab_id, tab_stream_id, high_sequence, floor_sequence, last_observed_unix_millis) VALUES (1, 'enum-tail-only', 'enum-stream-only', 0, 0, 1)",
		"INSERT INTO semantic_event_entries (tab_type, tab_id, sequence, feed_sequence, observed_unix_millis, fact, gap_reason) VALUES (1, 'enum-tab', 1, 1, 1, X'', 2)",
		"INSERT INTO ssh_hosts (id, owner_user_id, hub_url, target_hash, config_payload) VALUES ('enum-ssh', 'enum-user', 'https://hub.example', 'hash-1', '{}')",
		"INSERT INTO provider_option_catalogs (agent_provider) VALUES (1)",
		"INSERT INTO worker_settings (singleton, display_name, icon, color) VALUES (1, '', 'os:linux', 1)",
		"INSERT INTO tab_attention (tab_id, tab_type, attention_seq, ack_seq, attention_kind, occurred_at) VALUES ('enum-attn', 1, 1, 0, 1, '2026-01-01T00:00:00.000Z')",
		"INSERT INTO agent_memory_objects (agent_id, object_id, start_change_id) VALUES ('enum-owner', 'memory/enum', 'start')",
		"INSERT INTO review_draft_comments (id, user_id, repo_root, branch_name, anchor_kind, file_path, side, new_start_line, new_end_line, body, created_at) VALUES ('enum-draft', 'enum-user', '/repo', 'main', 1, 'a.go', 2, 1, 1, 'body', '2026-01-01T00:00:00.000Z')",
		"INSERT INTO side_chats (id, user_id, workspace_id, source, created_at, last_asked_at) VALUES ('enum-chat', 'enum-user', 'enum-ws', X'01', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z')",
		"INSERT INTO side_chat_turns (id, chat_id, ordinal, agent_id, agent_provider, question, state, asked_at) VALUES ('enum-turn', 'enum-chat', 1, 'enum-owner', 1, 'question', 1, '2026-01-01T00:00:00.000Z')",
		"INSERT INTO usage_accounts (id, agent_provider, identity_key) VALUES ('enum-usage-acct', 1, 'claude:enum')",
		"INSERT INTO usage_events (id, agent_provider, dedup_key, source_origin, occurred_at, cost_source) VALUES ('enum-usage-evt', 1, 'enum-dedup', 1, '2026-01-01T00:00:00.000Z', 5)",
		"INSERT INTO usage_hourly_rollups (utc_hour_bucket, agent_provider, source_origin, cost_source) VALUES ('2026-01-01T00:00:00Z', 1, 1, 5)",
		"INSERT INTO usage_quota_snapshots (agent_provider, account_id, bucket_key, primitive_kind, status, source_provenance, observed_at) VALUES (1, '', 'five_hour', 1, 1, 1, '2026-01-01T00:00:00.000Z')",
		"INSERT INTO usage_scan_cursors (agent_provider, source_path) VALUES (1, '/tmp/enum.jsonl')",
		"INSERT INTO usage_provider_scan_prefs (agent_provider, consent) VALUES (1, 1)",
		"INSERT INTO usage_quota_refresh_state (agent_provider) VALUES (1)",
		"INSERT INTO automations (id, owner_user_id, hub_url, workspace_id, workspace_state, spec, created_at, updated_at) VALUES ('enum-automation', 'enum-user', 'https://hub.example', 'enum-workspace', 1, X'', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z')",
		"INSERT INTO automation_runs (id, automation_id, event_id, status, title, agent_id, input_id, notify_when_done, started_at) VALUES ('enum-run', 'enum-automation', 'enum-event', 1, 'run', 'enum-run-agent', 'enum-run-input', 0, '2026-01-01T00:00:00.000Z')",
		"INSERT INTO automation_webhook_deliveries (id, automation_id, event_id, mode, status) VALUES ('enum-delivery', 'enum-automation', 'enum-event', 1, 1)",
		"INSERT INTO search_dirty (kind, source_id) VALUES (1, 'enum-search-dirty')",
		"INSERT INTO computer_policy (id, local_opt_in_ceiling, policy_mode, updated_at) VALUES (1, 1, 1, '2026-01-01T00:00:00.000Z')",
		"INSERT INTO computer_audit_log (occurred_unix_ms, actor_kind, event_kind) VALUES (1, 1, 1)",
	} {
		_, err := store.ExecContext(t.Context(), statement)
		require.NoError(t, err)
	}
	_, err = store.ExecContext(t.Context(), "INSERT INTO agent_background_tasks (owner_agent_id,row_key,seq,kind,role,child_agent_id,status) VALUES ('enum-owner','enum-task',1,?,?,'enum-child',?)",
		leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SUBAGENT, leapmuxv1.BackgroundTaskRole_BACKGROUND_TASK_ROLE_TASK_OUTCOME, leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_PENDING)
	require.NoError(t, err)

	return store
}

func TestEnumColumnsRejectFractionalOrdinals(t *testing.T) {
	t.Parallel()
	for _, column := range integerEnumColumns(t) {
		t.Run(column.label, func(t *testing.T) {
			store := integerEnumStore(t)
			for ordinal := column.minimum; ordinal <= column.maximum; ordinal++ {
				if !column.accepts(ordinal) {
					continue
				}
				_, err := store.ExecContext(t.Context(), column.update, ordinal)
				assert.NoError(t, err, "every declared stored ordinal must remain valid")
				if err != nil {
					continue
				}
				var storageType string
				var stored int64
				require.NoError(t, store.QueryRowContext(t.Context(), column.read).Scan(&storageType, &stored))
				assert.Equal(t, "integer", storageType)
				assert.Equal(t, ordinal, stored)
			}
			_, err := store.ExecContext(t.Context(), column.update, column.minimum)
			require.NoError(t, err)
			for _, invalid := range []any{float64(max(column.minimum, 1)) + 0.5, int64(1 << 40), nil} {
				_, err := store.ExecContext(t.Context(), column.update, invalid)
				var storageType string
				var stored any
				require.NoError(t, store.QueryRowContext(t.Context(), column.read).Scan(&storageType, &stored))
				if invalid == nil && column.nullable {
					assert.NoError(t, err, "a nullable enum must permit an absent selection")
					assert.Equal(t, "null", storageType)
					assert.Nil(t, stored)
				} else {
					assert.Error(t, err, "a non-ordinal must fail at the actual storage boundary")
					assert.Equal(t, "integer", storageType)
					assert.Equal(t, column.minimum, stored, "a refused value must leave the actual stored ordinal unchanged")
				}
				_, err = store.ExecContext(t.Context(), column.update, column.minimum)
				require.NoError(t, err)
			}
			for ordinal := column.minimum - 1; ordinal <= column.maximum+1; ordinal++ {
				if column.accepts(ordinal) {
					continue
				}
				_, err := store.ExecContext(t.Context(), column.update, ordinal)
				assert.Errorf(t, err, "the ordinal %d lies outside the admitted set and must fail at the actual storage boundary", ordinal)
				var storageType string
				var stored any
				require.NoError(t, store.QueryRowContext(t.Context(), column.read).Scan(&storageType, &stored))
				assert.Equal(t, "integer", storageType)
				assert.Equal(t, column.minimum, stored, "a refused value must leave the actual stored ordinal unchanged")
				_, err = store.ExecContext(t.Context(), column.update, column.minimum)
				require.NoError(t, err)
			}
		})
	}
}

func TestEnumColumnIntegerChecksMatchTheirStorage(t *testing.T) {
	t.Parallel()
	statements := statementsOfMigration(t)
	labels := make([]string, 0, len(integerEnumColumns(t))+6)
	for _, column := range integerEnumColumns(t) {
		labels = append(labels, column.label)
	}
	labels = append(labels, "messages.source", "messages.landmark_kind", "messages.assembled_kind", "messages.completion", "messages.input_turn_outcome", "agent_input_queue_state.pause_reason", "agent_input_queue_state.pause_owner")
	labels = append(labels, "native_agent_inputs.retired_outcome", "native_agent_reply_turns.outcome")
	for _, label := range labels {
		t.Run(label, func(t *testing.T) {
			table, column, found := strings.Cut(label, ".")
			require.True(t, found)
			_, declaration, found := strings.Cut(statements, "CREATE TABLE "+table+" (")
			require.True(t, found)
			declaration, _, found = strings.Cut(declaration, "\n);")
			require.True(t, found)
			var columnDeclaration string
			for line := range strings.SplitSeq(declaration, "\n") {
				fields := strings.Fields(line)
				if len(fields) > 1 && fields[0] == column {
					columnDeclaration = strings.TrimSpace(line)
					continue
				}
				if columnDeclaration == "" {
					continue
				}
				if strings.HasPrefix(strings.TrimSpace(line), "CHECK (") {
					columnDeclaration += " " + strings.TrimSpace(line)
					continue
				}
				break
			}
			require.NotEmpty(t, columnDeclaration)
			assert.Contains(t, columnDeclaration, "typeof("+column+") = 'integer'", "each actual range enum must reject fractions in its own column declaration")
		})
	}
}

// idx_agent_input_queue_one_auto_retry_kind allows one pending retry per kind
// and agent. SQLite forbids a bound parameter in the WHERE clause of a partial
// index, so its predicate spells three ordinals as literals, and this test
// keeps them tied to the proto enums that a renumber would move.
func TestAutoRetryPartialIndexOrdinals(t *testing.T) {
	t.Parallel()

	queued := int64(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED)
	usageLimit := int64(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT)
	serverError := int64(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR)

	sql := statementsOfMigration(t)
	_, index, found := strings.Cut(sql, "CREATE UNIQUE INDEX idx_agent_input_queue_one_auto_retry_kind")
	require.True(t, found, "the schema must keep the one-auto-retry-per-kind index")
	index, _, found = strings.Cut(index, ";")
	require.True(t, found)
	assert.Contains(t, index, fmt.Sprintf("state = %d", queued),
		"the index's state literal is the AGENT_INPUT_STATE_QUEUED ordinal")
	assert.Contains(t, index, fmt.Sprintf("kind IN (%d, %d)", usageLimit, serverError),
		"the index's kind literals are the two AUTO_RETRY ordinals")

	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), connection))
	_, err = connection.ExecContext(t.Context(), `INSERT INTO agents (id) VALUES ('retry-owner')`)
	require.NoError(t, err)
	insert := func(id string, order int64, kind int64, state int64) error {
		_, err := connection.ExecContext(t.Context(),
			`INSERT INTO agent_input_queue_items (id, agent_id, order_index, kind, text, state, idempotency_key) VALUES (?, 'retry-owner', ?, ?, 'Continue.', ?, ?)`,
			id, order, kind, state, "key-"+id)
		return err
	}
	require.NoError(t, insert("retry-usage", 1, usageLimit, queued))
	require.NoError(t, insert("retry-server", 2, serverError, queued),
		"the two retry kinds coexist for one agent")
	assert.ErrorContains(t, insert("retry-usage-2", 3, usageLimit, queued),
		"UNIQUE constraint failed", "a second queued retry of one kind is refused")
	require.NoError(t, insert("retry-failed", 3, usageLimit, int64(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED)))
	_, err = connection.ExecContext(t.Context(), `UPDATE agent_input_queue_items SET state = ? WHERE id = 'retry-failed'`, queued)
	assert.ErrorContains(t, err, "UNIQUE constraint failed",
		"a queued retry conflicts with a FAILED row of the same kind, so cancellation must delete the row")

	_, err = connection.ExecContext(t.Context(), `DELETE FROM agent_input_queue_items WHERE id = 'retry-usage'`)
	require.NoError(t, err)
	require.NoError(t, insert("retry-usage-3", 4, usageLimit, queued),
		"deleting a queued retry leaves room for the next pending retry of its kind")
}

// Two CHECKs of automation_runs spell the status as a literal, because SQLite takes no bound parameter
// there: a run without an end is STARTING or WORKING, and SKIPPED is the first line without a run.
func TestAutomationRunCheckOrdinals(t *testing.T) {
	t.Parallel()
	migration := statementsOfMigration(t)
	for _, check := range []string{
		fmt.Sprintf("CHECK ((ended_at IS NULL) = (status IN (%d, %d)))",
			leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STARTING, leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_WORKING),
		fmt.Sprintf("CHECK ((status >= %d) = (tab_id = ''))", leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_SKIPPED),
		fmt.Sprintf("CHECK (status < %d OR cleaned_at IS NOT NULL)", leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_SKIPPED),
	} {
		assert.Equal(t, 1, strings.Count(migration, check), check)
	}
}

// idx_messages_landmark covers both stored landmark kinds and failed rows.
// SQLite forbids a bound parameter in a partial index predicate, so both the
// index and ListLandmarksByAgentID spell MESSAGE_COMPLETION_ERROR as a literal.
func TestLandmarkIndexOrdinal(t *testing.T) {
	t.Parallel()

	errorOrdinal := int64(leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR)
	wantTerm := fmt.Sprintf("completion = %d", errorOrdinal)

	migrationSQL := statementsOfMigration(t)
	_, index, found := strings.Cut(migrationSQL, "CREATE INDEX idx_messages_landmark")
	require.True(t, found, "the schema must declare idx_messages_landmark")
	index, _, found = strings.Cut(index, ";")
	require.True(t, found)
	assert.Contains(t, index, wantTerm,
		"the landmark partial index literal must match MESSAGE_COMPLETION_ERROR")

	queriesData, err := os.ReadFile(filepath.Join("queries", "messages.sql"))
	require.NoError(t, err)
	_, queryText, found := strings.Cut(string(queriesData), "-- name: ListLandmarksByAgentID :many")
	require.True(t, found, "messages.sql must declare ListLandmarksByAgentID")
	queryText, _, found = strings.Cut(queryText, ";")
	require.True(t, found)
	assert.Contains(t, queryText, wantTerm,
		"ListLandmarksByAgentID must repeat the partial index literal for MESSAGE_COMPLETION_ERROR")
}

// The tie CHECK binds follow_up text to follow_up_kind: a queued kind without
// its text, and a text without its kind, each fails at the storage boundary
// instead of reaching finalization as a value nobody chose.
func TestFollowUpTieCheckTiesTextToKind(t *testing.T) {
	t.Parallel()
	store := integerEnumStore(t)
	_, err := store.ExecContext(t.Context(), "UPDATE control_response_payloads SET follow_up = '', follow_up_kind = 6")
	assert.ErrorContains(t, err, "CHECK constraint failed", "a follow-up kind with no text must fail")
	_, err = store.ExecContext(t.Context(), "UPDATE control_response_payloads SET follow_up = 'answer', follow_up_kind = 0")
	assert.ErrorContains(t, err, "CHECK constraint failed", "a follow-up text with no kind must fail")
	_, err = store.ExecContext(t.Context(), "UPDATE control_response_payloads SET follow_up = 'answer', follow_up_kind = 6")
	assert.NoError(t, err, "control feedback with its text must remain valid")
	_, err = store.ExecContext(t.Context(), "UPDATE control_response_payloads SET follow_up = '', follow_up_kind = 0")
	assert.NoError(t, err, "no follow-up input must remain valid")
}

// The two tie CHECKs bind the sender of a queued input to its kind: an agent
// message must state the tab that sent it, and an input of any other kind must
// state no sender. The first CHECK spells AGENT_INPUT_KIND_AGENT_MESSAGE as a
// literal, so this test also ties the literal to the proto ordinal.
func TestAgentMessageSenderTieCheck(t *testing.T) {
	t.Parallel()
	assert.Equal(t, 1, strings.Count(statementsOfMigration(t), fmt.Sprintf("CHECK ((kind = %d) = (sender_tab_id <> ''))", agentMessageOrdinal)),
		"the tie CHECK's literal is the AGENT_INPUT_KIND_AGENT_MESSAGE ordinal")
	assert.Equal(t, 1, strings.Count(statementsOfMigration(t), "CHECK ((sender_tab_id = '') = (sender_provider IS NULL))"))
	clearOrdinal := int64(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT)
	compactOrdinal := int64(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_COMPACT_CONTEXT)
	assert.Equal(t, 1, strings.Count(statementsOfMigration(t), fmt.Sprintf("CHECK (origin_tab_id = '' OR kind IN (%d, %d))", clearOrdinal, compactOrdinal)),
		"origin_tab_id is allowed only on CLEAR_CONTEXT and COMPACT_CONTEXT")

	store := integerEnumStore(t)
	update := func(kind int64, tabID string, provider any) error {
		_, err := store.ExecContext(t.Context(),
			"UPDATE agent_input_queue_items SET kind = ?, sender_tab_id = ?, sender_provider = ?, origin_tab_id = ''", kind, tabID, provider)
		return err
	}
	claude := int64(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	userMessage := int64(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE)

	assert.ErrorContains(t, update(agentMessageOrdinal, "", nil), "CHECK constraint failed", "an agent message with no sender must fail")
	assert.ErrorContains(t, update(agentMessageOrdinal, "sender-tab", nil), "CHECK constraint failed", "a sender tab with no provider must fail")
	assert.ErrorContains(t, update(agentMessageOrdinal, "", claude), "CHECK constraint failed", "a provider with no sender tab must fail")
	assert.ErrorContains(t, update(userMessage, "sender-tab", claude), "CHECK constraint failed", "a user message must state no sender")
	assert.NoError(t, update(agentMessageOrdinal, "sender-tab", claude), "an agent message with its sender must remain valid")
	assert.NoError(t, update(userMessage, "", nil), "a user message with no sender must remain valid")

	_, err := store.ExecContext(t.Context(),
		"UPDATE agent_input_queue_items SET kind = ?, sender_tab_id = '', sender_provider = NULL, origin_tab_id = 'agent-tab'", userMessage)
	assert.ErrorContains(t, err, "CHECK constraint failed", "origin_tab_id on user message must fail")
	for _, cmdKind := range []int64{clearOrdinal, compactOrdinal} {
		_, err = store.ExecContext(t.Context(),
			"UPDATE agent_input_queue_items SET kind = ?, sender_tab_id = '', sender_provider = NULL, origin_tab_id = 'agent-tab'", cmdKind)
		assert.NoError(t, err, "origin_tab_id on clear/compact must remain valid")
	}
}

func TestGoalUnknownStorageAcceptsFiveAndRejectsDerivedDormantSix(t *testing.T) {
	t.Parallel()
	sqlDB, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, workerdb.Migrate(t.Context(), sqlDB))
	_, err = sqlDB.ExecContext(t.Context(), "INSERT INTO agents (id) VALUES (?)", "unknown-goal-owner")
	require.NoError(t, err)
	for _, status := range []any{int64(0), int64(1), int64(2), int64(3), int64(4), int64(5)} {
		_, writeErr := sqlDB.ExecContext(t.Context(), "UPDATE agents SET goal_status = ? WHERE id = ?", status, "unknown-goal-owner")
		assert.NoError(t, writeErr, "each stored goal ordinal through Unknown must remain valid")
		if writeErr == nil {
			var stored int64
			require.NoError(t, sqlDB.QueryRowContext(t.Context(), "SELECT goal_status FROM agents WHERE id = ?", "unknown-goal-owner").Scan(&stored))
			assert.Equal(t, status, stored)
		}
	}
	for _, status := range []any{int64(-1), int64(6), int64(7), int64(1 << 40), 1.5} {
		_, writeErr := sqlDB.ExecContext(t.Context(), "UPDATE agents SET goal_status = ? WHERE id = ?", status, "unknown-goal-owner")
		assert.Error(t, writeErr, "derived, fractional, negative, and undeclared statuses must not enter storage")
	}
}

// Each enum column's CHECK range, and the proto enum it must match.
//
// The upper limit is the last ordinal the column ACCEPTS, which is not always
// the last the enum declares -- two columns deliberately admit less than the
// whole enum, and each says why.
//
// A lower limit of 1 is the rule, because proto3 fixes UNSPECIFIED at 0 and an
// unset Go field holds 0, so a write that forgot the value fails instead of
// recording a state nobody chose. Only agents.goal_status and
// control_response_payloads.follow_up_kind admit zero. For goal_status, zero
// means no goal. For follow_up_kind, zero means no follow-up input and requires
// empty follow_up text. The optional assembled_kind, completion, pause_reason
// and pause_owner columns use SQL NULL for absence and reject zero. The
// completion range includes zero to show the enum numbering; its separate
// type CHECK rejects zero.
func TestEnumColumnChecksMatchTheirProtoRanges(t *testing.T) {
	t.Parallel()

	sql := statementsOfMigration(t)
	for _, c := range []struct {
		column       string
		check        string
		lastAccepted int32
		lastDeclared int32
		// admitted lists the ordinals the CHECK accepts when the set is not a
		// plain minimum-to-maximum range. Nil means every ordinal from zero to
		// lastAccepted.
		admitted []int32
		// narrower says the column admits LESS than the enum declares, and why.
		narrower string
	}{
		{
			column:       "messages.assembled_kind",
			check:        "CHECK (assembled_kind BETWEEN 1 AND 3)",
			lastAccepted: int32(leapmuxv1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_PLAN),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AssembledMessageKind_name),
		},
		{
			column:       "messages.completion",
			check:        "CHECK (completion BETWEEN 0 AND 4)",
			lastAccepted: int32(leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_FINISHED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.MessageCompletion_name),
		},
		{
			column:       "messages.input_turn_outcome",
			check:        "CHECK (input_turn_outcome BETWEEN 1 AND 4)",
			lastAccepted: int32(leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AgentInputTurnOutcome_name),
		},
		{
			column:       "native_agent_inputs.retired_outcome",
			check:        "CHECK (retired_outcome BETWEEN 1 AND 4)",
			lastAccepted: int32(leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AgentInputTurnOutcome_name),
		},
		{
			column:       "native_agent_reply_turns.outcome",
			check:        "CHECK (outcome BETWEEN 1 AND 3)",
			lastAccepted: int32(leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AgentInputTurnOutcome_name),
			narrower:     "a canonical reply stores an observed native outcome; unproved is a local retirement",
		},
		{
			column:       "agent_input_queue_state.pause_reason",
			check:        "CHECK (pause_reason BETWEEN 1 AND 9)",
			lastAccepted: int32(leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_RUN_ENDED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AgentInputQueuePauseReason_name),
		},
		{
			column:       "agent_input_queue_items.kind",
			check:        "CHECK (kind BETWEEN 1 AND 10)",
			lastAccepted: int32(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AgentInputKind_name),
		},
		{
			column:       "control_response_payloads.follow_up_kind",
			check:        "CHECK (follow_up_kind IN (0, 6, 7))",
			lastAccepted: int32(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AgentInputKind_name),
			admitted:     []int32{0, 6, 7},
			narrower:     "an answer queues only control feedback or a question answer; 0 means no follow-up",
		},
		{
			column:       "control_response_payloads follow_up tie",
			check:        "CHECK ((follow_up_kind = 0) = (follow_up = ''))",
			lastAccepted: int32(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AgentInputKind_name),
			admitted:     []int32{0, 6, 7},
			narrower:     "an answer queues only control feedback or a question answer; 0 means no follow-up",
		},
		{
			column:       "messages.source",
			check:        "CHECK (source BETWEEN 1 AND 3)",
			lastAccepted: int32(leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.MessageSource_name),
		},
		{
			column:       "messages.landmark_kind",
			check:        "CHECK (landmark_kind BETWEEN 1 AND 6)",
			lastAccepted: int32(leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.LandmarkKind_name),
			narrower:     "FAILED_ROW is derived from completion at read time and stored nowhere",
		},
		{
			column:       "agent_input_queue_state.pause_owner",
			check:        "CHECK (pause_owner BETWEEN 1 AND 7)",
			lastAccepted: int32(leapmuxv1.AgentInputQueuePauseOwner_AGENT_INPUT_QUEUE_PAUSE_OWNER_RUN_ENDED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AgentInputQueuePauseOwner_name),
		},
		{
			column:       "agent_input_queue_items.state",
			check:        "CHECK (state BETWEEN 1 AND 5)",
			lastAccepted: int32(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AgentInputState_name),
		},
		{
			column:       "agent_todos.status",
			check:        "CHECK (status BETWEEN 1 AND 7)",
			lastAccepted: int32(leapmuxv1.TodoStatus_TODO_STATUS_SKIPPED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.TodoStatus_name),
		},
		{
			column:       "agent_background_tasks.kind",
			check:        "CHECK (kind BETWEEN 1 AND 3)",
			lastAccepted: int32(leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_WORKFLOW),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.BackgroundTaskKind_name),
		},
		{
			column:       "agent_background_tasks.role",
			check:        "CHECK (role BETWEEN 1 AND 3)",
			lastAccepted: int32(leapmuxv1.BackgroundTaskRole_BACKGROUND_TASK_ROLE_CHILD_ACTIVITY),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.BackgroundTaskRole_name),
		},
		{
			column:       "agent_background_tasks.status",
			check:        "CHECK (status BETWEEN 1 AND 8)",
			lastAccepted: int32(leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_ENDED_WITH_UNKNOWN_OUTCOME),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.BackgroundTaskStatus_name),
		},
		{
			column:       "agents.pending_permission_preset",
			check:        "CHECK (pending_permission_preset BETWEEN 1 AND 2)",
			lastAccepted: int32(leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.PermissionPresetKind_name),
		},
		{
			column:       "agents.goal_status",
			check:        "CHECK (goal_status BETWEEN 0 AND 5)",
			lastAccepted: int32(leapmuxv1.AgentGoalStatus_AGENT_GOAL_STATUS_UNKNOWN),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AgentGoalStatus_name),
			narrower: "DORMANT is derived from the running-agent map at read time and stored nowhere; " +
				"the CHECK is what makes that unrepresentable rather than merely unwritten",
		},
		{
			column: "control_deliveries.state", check: "CHECK (state BETWEEN 1 AND 4)",
			lastAccepted: int32(leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_COMPLETED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.ControlDeliveryState_name),
		},
		{
			column: "control_deliveries.kind", check: "CHECK (kind BETWEEN 1 AND 2)",
			lastAccepted: int32(leapmuxv1.ControlDeliveryKind_CONTROL_DELIVERY_KIND_AUTO_REVIEW_APPROVAL),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.ControlDeliveryKind_name),
		},
		{
			column:       "messages.content_compression",
			check:        "CHECK (content_compression BETWEEN 1 AND 2)",
			lastAccepted: int32(leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.ContentCompression_name),
		},
		{
			column:       "messages.supplemental_content_compression",
			check:        "CHECK (supplemental_content_compression BETWEEN 1 AND 2)",
			lastAccepted: int32(leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.ContentCompression_name),
		},
		{
			column:       "ssh_hosts.binary_source",
			check:        "CHECK (binary_source BETWEEN 1 AND 4)",
			lastAccepted: int32(leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.SshBinarySource_name),
		},
		{
			column:       "ssh_hosts.transport_mode",
			check:        "CHECK (transport_mode BETWEEN 1 AND 3)",
			lastAccepted: int32(leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.SshTransportMode_name),
		},
		{
			column:       "artifact_snapshots.kind",
			check:        "CHECK (kind BETWEEN 1 AND 12)",
			lastAccepted: int32(leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.ArtifactKind_name),
		},
		{
			column:       "artifact_snapshot_provenance.capture_kind",
			check:        "CHECK (capture_kind BETWEEN 1 AND 7)",
			lastAccepted: int32(leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_RECORDING_CLIP),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.ArtifactBrowserCaptureKind_name),
		},
		{
			column:       "artifact_snapshot_computer_provenance.capture_kind",
			check:        "CHECK (capture_kind BETWEEN 1 AND 4)",
			lastAccepted: int32(leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_RECORDING_CLIP),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.ArtifactComputerCaptureKind_name),
		},
		{
			column:       "worker_settings.color",
			check:        "CHECK (color BETWEEN 1 AND 13)",
			lastAccepted: int32(leapmuxv1.WorkerColor_WORKER_COLOR_ROSE),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.WorkerColor_name),
		},
		{
			column:       "tab_attention.tab_type",
			check:        "CHECK (tab_type IN (1, 2))",
			lastAccepted: int32(leapmuxv1.TabType_TAB_TYPE_TERMINAL),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.TabType_name),
			admitted:     []int32{int32(leapmuxv1.TabType_TAB_TYPE_AGENT), int32(leapmuxv1.TabType_TAB_TYPE_TERMINAL)},
			narrower:     "Needs Attention applies only to AGENT and TERMINAL tabs",
		},
		{
			column:       "tab_attention.attention_kind",
			check:        "CHECK (attention_kind BETWEEN 1 AND 5)",
			lastAccepted: int32(leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.TabAttentionKind_name),
		},
		{
			column:       "agent_memory_objects.block_state",
			check:        "CHECK (block_state BETWEEN 1 AND 3)",
			lastAccepted: int32(leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_UNKNOWN),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.MemoryBlockState_name),
		},
		{
			column:       "review_draft_comments.side",
			check:        "CHECK (side BETWEEN 1 AND 3)",
			lastAccepted: int32(leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_BOTH),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.ReviewCommentSide_name),
		},
		{
			column:       "review_draft_comments.anchor_kind",
			check:        "CHECK (anchor_kind BETWEEN 1 AND 6)",
			lastAccepted: int32(leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_TERMINAL),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.ReviewCommentAnchorKind_name),
		},
		{
			column:       "side_chat_turns.state",
			check:        "CHECK (state BETWEEN 1 AND 4)",
			lastAccepted: int32(leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_STOPPED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.SideChatTurnState_name),
		},
		{
			column:       "usage_events.source_origin",
			check:        "CHECK (source_origin BETWEEN 1 AND 2)",
			lastAccepted: int32(leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.UsageSourceOrigin_name),
		},
		{
			column:       "usage_events.cost_source",
			check:        "CHECK (cost_source BETWEEN 1 AND 6)",
			lastAccepted: int32(leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.UsageCostSource_name),
		},
		{
			column:       "usage_hourly_rollups.source_origin",
			check:        "CHECK (source_origin BETWEEN 1 AND 2)",
			lastAccepted: int32(leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.UsageSourceOrigin_name),
		},
		{
			column:       "usage_hourly_rollups.cost_source",
			check:        "CHECK (cost_source BETWEEN 1 AND 6)",
			lastAccepted: int32(leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.UsageCostSource_name),
		},
		{
			column:       "usage_quota_snapshots.primitive_kind",
			check:        "CHECK (primitive_kind BETWEEN 1 AND 3)",
			lastAccepted: int32(leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_PAYG_SPEND),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.UsageQuotaPrimitive_name),
		},
		{
			column:       "usage_quota_snapshots.status",
			check:        "CHECK (status BETWEEN 1 AND 4)",
			lastAccepted: int32(leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNKNOWN),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.UsageQuotaStatus_name),
		},
		{
			column:       "usage_quota_snapshots.source_provenance",
			check:        "CHECK (source_provenance BETWEEN 1 AND 5)",
			lastAccepted: int32(leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_REACTIVE_ERROR),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.UsageQuotaProvenance_name),
		},
		{
			column:       "usage_provider_scan_prefs.consent",
			check:        "CHECK (consent BETWEEN 1 AND 3)",
			lastAccepted: int32(leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_DECLINED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.UsageScanConsent_name),
		},
		{
			column:       "automations.workspace_state",
			check:        "CHECK (workspace_state BETWEEN 1 AND 4)",
			lastAccepted: int32(leapmuxv1.AutomationWorkspaceState_AUTOMATION_WORKSPACE_STATE_DELETED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AutomationWorkspaceState_name),
		},
		{
			column:       "automations.pause_reason",
			check:        "CHECK (pause_reason BETWEEN 1 AND 6)",
			lastAccepted: int32(leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_RUNS_FAILED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AutomationPauseReason_name),
		},
		{
			column:       "automations.news",
			check:        "CHECK (news BETWEEN 1 AND 3)",
			lastAccepted: int32(leapmuxv1.AutomationNews_AUTOMATION_NEWS_DELETED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AutomationNews_name),
		},
		{
			column:       "automation_runs.status",
			check:        "CHECK (status BETWEEN 1 AND 11)",
			lastAccepted: int32(leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_TOO_FEW_CHANGES),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AutomationRunStatus_name),
		},
		{
			column:       "automation_webhook_deliveries.mode",
			check:        "CHECK (mode BETWEEN 1 AND 2)",
			lastAccepted: int32(leapmuxv1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_MAILBOX),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AutomationWebhookMode_name),
		},
		{
			column:       "automation_webhook_deliveries.status",
			check:        "CHECK (status BETWEEN 1 AND 7)",
			lastAccepted: int32(leapmuxv1.AutomationWebhookDeliveryStatus_AUTOMATION_WEBHOOK_DELIVERY_STATUS_SKIPPED),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AutomationWebhookDeliveryStatus_name),
		},
		{
			column:       "automation_runs.alert",
			check:        fmt.Sprintf("CHECK (alert BETWEEN %d AND %d)", leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_FAILED, leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT),
			lastAccepted: int32(leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.AutomationRunAlertKind_name),
			admitted:     []int32{int32(leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_FAILED), int32(leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT)},
			narrower:     "the alerts of a run that waits or blocks follow from its present state and are stored nowhere",
		},
		{
			column:       "search_dirty.kind",
			check:        "CHECK (typeof(kind) = 'integer' AND kind BETWEEN 1 AND 6)",
			lastAccepted: int32(leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_TERMINAL),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.SearchDirtyKind_name),
		},
		{
			column:       "computer_policy.local_opt_in_ceiling",
			check:        "CHECK (local_opt_in_ceiling BETWEEN 1 AND 3)",
			lastAccepted: int32(leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.ComputerPolicyMode_name),
		},
		{
			column:       "computer_policy.policy_mode",
			check:        "CHECK (policy_mode BETWEEN 1 AND 3)",
			lastAccepted: int32(leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.ComputerPolicyMode_name),
		},
		{
			column:       "computer_audit_log.actor_kind",
			check:        "CHECK (actor_kind BETWEEN 1 AND 4)",
			lastAccepted: int32(leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_SYSTEM),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.ComputerAuditActorKind_name),
		},
		{
			column:       "computer_audit_log.event_kind",
			check:        "CHECK (event_kind BETWEEN 1 AND 9)",
			lastAccepted: int32(leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_INTERRUPTION),
			lastDeclared: lastDeclaredOrdinal(t, leapmuxv1.ComputerAuditEventKind_name),
		},
	} {
		t.Run(c.column, func(t *testing.T) {
			// Count rather than Contains: a CHECK that a second column copied
			// would otherwise pass unnoticed.
			declarations := sql
			if c.column == "messages.content_compression" {
				before, snapshot, found := strings.Cut(sql, "CREATE TABLE artifact_snapshots (")
				require.True(t, found)
				snapshot, after, found := strings.Cut(snapshot, "\n);")
				require.True(t, found)
				assert.Equal(t, 1, strings.Count(snapshot, c.check))
				declarations = before + after
			} else if strings.HasPrefix(c.column, "usage_") || strings.HasPrefix(c.column, "automation") ||
				strings.HasPrefix(c.column, "side_chat_turns.") || c.column == "control_deliveries.state" || c.column == "agent_todos.status" ||
				strings.HasPrefix(c.column, "computer_") || strings.HasPrefix(c.column, "artifact_snapshot_") {
				table, _, found := strings.Cut(c.column, ".")
				require.True(t, found)
				_, after, found := strings.Cut(sql, "CREATE TABLE "+table+" (")
				require.True(t, found, table)
				body, _, found := strings.Cut(after, "\n);")
				require.True(t, found, table)
				declarations = body
			}
			assert.Equalf(t, 1, strings.Count(declarations, c.check),
				"exactly one column must carry %q, and it is %s", c.check, c.column)
			if c.narrower != "" {
				admitted := c.admitted
				if admitted == nil {
					for ordinal := int32(0); ordinal <= c.lastAccepted; ordinal++ {
						admitted = append(admitted, ordinal)
					}
				}
				for _, ordinal := range admitted {
					assert.LessOrEqualf(t, ordinal, c.lastDeclared,
						"%s admits %d, which its enum does not declare", c.column, ordinal)
				}
				refusesSomeDeclaredOrdinal := false
				for ordinal := int32(0); ordinal <= c.lastDeclared; ordinal++ {
					if !slices.Contains(admitted, ordinal) {
						refusesSomeDeclaredOrdinal = true
						break
					}
				}
				assert.Truef(t, refusesSomeDeclaredOrdinal,
					"%s no longer admits less than its enum declares; delete the `narrower` note (%s)", c.column, c.narrower)
				return
			}
			assert.Equalf(t, c.lastDeclared, c.lastAccepted,
				"%s: the enum gained a value past the one its CHECK admits -- widen the CHECK, or say here why the column excludes it", c.column)
		})
	}
}

// Check each table separately because two columns share the same name.
// TestEnumColumnsRejectFractionalOrdinals also tries every gap in SQLite.
func TestAgentProviderColumnChecksMatchProto(t *testing.T) {
	t.Parallel()
	var numbers []string
	for _, number := range providerOrdinals() {
		numbers = append(numbers, strconv.FormatInt(number, 10))
	}
	sql := statementsOfMigration(t)
	for table, column := range map[string]string{
		"agents":                    "agent_provider",
		"agent_input_queue_items":   "sender_provider",
		"provider_option_catalogs":  "agent_provider",
		"side_chat_turns":           "agent_provider",
		"usage_accounts":            "agent_provider",
		"usage_events":              "agent_provider",
		"usage_hourly_rollups":      "agent_provider",
		"usage_quota_snapshots":     "agent_provider",
		"usage_scan_cursors":        "agent_provider",
		"usage_provider_scan_prefs": "agent_provider",
		"usage_quota_refresh_state": "agent_provider",
	} {
		_, after, found := strings.Cut(sql, "CREATE TABLE "+table+" (")
		require.True(t, found, table)
		body, _, found := strings.Cut(after, "\n);")
		require.True(t, found, table)
		check := "CHECK (" + column + " IN (" + strings.Join(numbers, ", ") + "))"
		assert.Equal(t, 1, strings.Count(body, check), "%s.%s must match %s", table, column, check)
	}
}

// goal_status uses zero to represent no goal, so ClearAgentGoal spells the
// literal 0. proto3 fixes the first enumerator at 0, so no renumber
// can move it -- this states that rather than guarding against it.
func TestClearAgentGoalWritesTheUnspecifiedOrdinal(t *testing.T) {
	t.Parallel()

	require.Equal(t, leapmuxv1.AgentGoalStatus_AGENT_GOAL_STATUS_UNSPECIFIED, leapmuxv1.AgentGoalStatus(0))
	data, err := os.ReadFile(filepath.Join("queries", "agents.sql"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "goal_status = 0",
		"ClearAgentGoal must return goal_status to AGENT_GOAL_STATUS_UNSPECIFIED")
}

// No worker query may go back to spelling an enum as a WORD. The four-value
// status lists these replaced were the drift this change removed: a renamed Go
// constant left them stale, and nothing reported it.
func TestNoWorkerQueryStoresEnumWords(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob(filepath.Join("queries", "*.sql"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		data, err := os.ReadFile(f)
		require.NoError(t, err)
		for i, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "--") {
				continue
			}
			for _, column := range []string{"status", "state", "kind", "goal_status"} {
				assert.NotContainsf(t, line, column+" IN ('",
					"%s:%d compares %s against words; a database enum is bound by its ordinal", f, i+1, column)
			}
		}
	}
}

// One migration's SQL with every `--` comment line removed, so an assertion
// cannot be satisfied by a comment that merely DISCUSSES the constraint.
func statementsOfMigration(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(workerMigration)
	require.NoError(t, err)
	var b strings.Builder
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.String()
}

// lastDeclaredOrdinal is the highest ordinal a generated `_name` map holds,
// which is the whole enum rather than the values a test remembered to list.
func lastDeclaredOrdinal(t *testing.T, names map[int32]string) int32 {
	t.Helper()
	require.NotEmpty(t, names)
	var highest int32
	for ordinal := range names {
		if ordinal > highest {
			highest = ordinal
		}
	}
	return highest
}

// The two compression columns REFUSE an UNSPECIFIED 0, and the enum-range test
// above reads the migration text alone -- a CHECK the engine never enforced
// (a typo in the column name, a clause the table body never reached) would read
// the same. This runs the writes.
//
// The refusal matters because msgcodec.Decompress rejects an UNSPECIFIED
// compression, and the two columns then fail differently. A reader of `content`
// propagates that error, so the row is permanently unreadable. A reader of the
// supplement only LOGS it, so the supplement disappears and nobody sees why.
// Both failures surface far from the write, which is what the CHECK corrects.
func TestMessageCompressionColumnsRefuseUnspecified(t *testing.T) {
	t.Parallel()

	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), connection))
	_, err = connection.ExecContext(t.Context(), `INSERT INTO agents (id) VALUES ('agent-1')`)
	require.NoError(t, err)

	insert := func(id string, compression, supplementalCompression leapmuxv1.ContentCompression) error {
		_, err := connection.ExecContext(t.Context(), `
			INSERT INTO messages
			(id, agent_id, seq, source, content, content_compression, supplemental_content_compression)
			VALUES (?, 'agent-1', ?, ?, '{}', ?, ?)`,
			id, len(id), leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			compression, supplementalCompression)
		return err
	}
	none := leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE
	zstd := leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD
	unspecified := leapmuxv1.ContentCompression_CONTENT_COMPRESSION_UNSPECIFIED

	require.NoError(t, insert("a", none, none), "NONE is the first accepted ordinal")
	require.NoError(t, insert("bb", zstd, zstd), "ZSTD is the last accepted ordinal")
	assert.ErrorContains(t, insert("ccc", unspecified, none),
		"CHECK constraint failed", "content_compression must refuse UNSPECIFIED")
	assert.ErrorContains(t, insert("dddd", none, unspecified),
		"CHECK constraint failed", "supplemental_content_compression must refuse UNSPECIFIED")
}

// agents.agent_provider refuses an UNSPECIFIED 0.
// Every agent runs ONE provider's process, so a 0 is a field the writer forgot.
// Both writers of the table are covered: CreateAgent for a root agent, and
// CreateChildAgent for a subagent transcript, which copies the parent's value.
func TestAgentProviderColumnRefusesUnspecified(t *testing.T) {
	t.Parallel()

	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), connection))

	createAgent := func(id string, provider leapmuxv1.AgentProvider) error {
		_, err := connection.ExecContext(t.Context(),
			`INSERT INTO agents (id, agent_provider) VALUES (?, ?)`, id, provider)
		return err
	}
	createChild := func(id, parent string, provider leapmuxv1.AgentProvider) error {
		_, err := connection.ExecContext(t.Context(),
			`INSERT INTO agents (id, parent_agent_id, agent_provider) VALUES (?, ?, ?)`, id, parent, provider)
		return err
	}
	claude := leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	unspecified := leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED

	require.NoError(t, createAgent("root", claude))
	require.NoError(t, createChild("child", "root", claude))
	assert.ErrorContains(t, createAgent("no-provider", unspecified),
		"CHECK constraint failed", "a root agent must state its provider")
	assert.ErrorContains(t, createChild("child-no-provider", "root", unspecified),
		"CHECK constraint failed", "a child agent must carry the parent's provider")
	beyondLast := leapmuxv1.AgentProvider(lastDeclaredOrdinal(t, leapmuxv1.AgentProvider_name) + 1)
	assert.ErrorContains(t, createAgent("beyond-last-ordinal", beyondLast),
		"CHECK constraint failed", "an ordinal past the last declared provider is refused")
}

func TestTabCreationEnumColumnsMatchProto(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(workerMigration)
	require.NoError(t, err)
	schema := string(data)
	start := strings.Index(schema, "CREATE TABLE tab_creations (")
	require.NotEqual(t, -1, start)
	declaration, _, found := strings.Cut(schema[start:], "\n);")
	require.True(t, found)
	assert.Contains(t, declaration, "CHECK (state BETWEEN 1 AND 6)")
	assert.Equal(t, int32(6), lastDeclaredOrdinal(t, leapmuxv1.TabCreationState_name))
	assert.Contains(t, declaration, "CHECK (tab_type BETWEEN 1 AND 16)")
	assert.Equal(t, int32(16), lastDeclaredOrdinal(t, leapmuxv1.TabType_name))
	assert.Contains(t, declaration, "CHECK (cancel_action BETWEEN 1 AND 2)")
	assert.Equal(t, int32(2), lastDeclaredOrdinal(t, leapmuxv1.WorktreeAction_name))
	assert.Contains(t, declaration, "CHECK (cancel_mode BETWEEN 1 AND 4)")
	assert.Equal(t, int32(4), lastDeclaredOrdinal(t, leapmuxv1.TabPublicationCancellationMode_name))
	// The pin and force flag of a REMOVE cancellation spell WORKTREE_ACTION_REMOVE as 2.
	assert.Contains(t, declaration, "CHECK (cancel_expected_head_commit IS NULL OR cancel_action = 2)")
	assert.Contains(t, declaration, "CHECK (NOT cancel_force_worktree_removal OR cancel_action IS 2)")
	assert.Contains(t, declaration, "CHECK (cancel_reviewed_force_reasons = '' OR cancel_force_worktree_removal = 1)")
	assert.Equal(t, int32(2), int32(leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE))

	// Verify SQLite rejects cancel_force_worktree_removal=1 when cancel_action is NULL or KEEP,
	// and rejects non-empty cancel_reviewed_force_reasons when cancel_force_worktree_removal=0.
	conn := integerEnumStore(t)
	_, err = conn.ExecContext(t.Context(), `
		INSERT INTO tab_creations (
			user_id, worker_id, tab_id, tab_type, request_hash,
			request_payload, publication_payload, runtime_payload, publication_result,
			state, cancel_action, cancel_mode, cancel_force_worktree_removal
		) VALUES ('u1', 'w1', 't-null', 1, zeroblob(32), X'', X'', X'', X'', 1, NULL, NULL, 1)
	`)
	require.ErrorContains(t, err, "CHECK constraint failed", "CHECK must reject cancel_force_worktree_removal=1 when cancel_action is NULL")
	_, err = conn.ExecContext(t.Context(), `
		INSERT INTO tab_creations (
			user_id, worker_id, tab_id, tab_type, request_hash,
			request_payload, publication_payload, runtime_payload, publication_result,
			state, cancel_action, cancel_mode, cancel_force_worktree_removal
		) VALUES ('u1', 'w1', 't-keep', 1, zeroblob(32), X'', X'', X'', X'', 2, 1, 1, 1)
	`)
	require.ErrorContains(t, err, "CHECK constraint failed", "CHECK must reject cancel_force_worktree_removal=1 when cancel_action is KEEP")
	_, err = conn.ExecContext(t.Context(), `
		INSERT INTO tab_creations (
			user_id, worker_id, tab_id, tab_type, request_hash,
			request_payload, publication_payload, runtime_payload, publication_result,
			state, cancel_action, cancel_mode, cancel_force_worktree_removal, cancel_reviewed_force_reasons
		) VALUES ('u1', 'w1', 't-reasons-no-force', 1, zeroblob(32), X'', X'', X'', X'', 2, 2, 1, 0, '["dirty"]')
	`)
	require.ErrorContains(t, err, "CHECK constraint failed", "CHECK must reject non-empty cancel_reviewed_force_reasons when cancel_force_worktree_removal=0")
}

func TestArtifactSnapshotSizeChecks(t *testing.T) {
	t.Parallel()
	connection := integerEnumStore(t)
	update := func(compression leapmuxv1.ContentCompression, stored, decoded int) error {
		_, err := connection.ExecContext(t.Context(),
			`UPDATE artifact_snapshots SET source = zeroblob(?), uncompressed_size = ?, content_compression = ?`,
			stored, decoded, compression)
		return err
	}
	raw := leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE
	zstd := leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD
	limit := contracts.MaxArtifactSourceBytes
	require.NoError(t, update(raw, limit, limit))
	require.NoError(t, update(zstd, 1, limit))
	for _, check := range []struct {
		compression     leapmuxv1.ContentCompression
		stored, decoded int
	}{
		{raw, 0, 0},
		{raw, limit + 1, limit + 1},
		{raw, 1, 2},
		{zstd, 1, limit + 1},
		{zstd, 1, 1},
		{zstd, 2, 1},
	} {
		assert.ErrorContains(t, update(check.compression, check.stored, check.decoded), "CHECK constraint failed", "%+v", check)
	}
}

// TestWorkerTabPayloadTypesMatchThePayloadKinds pins the tab types that
// worker_tab_payloads admits to the kinds of TabPayload's oneof: a payload
// kind that the CHECK refuses could never be stored, and a type that the CHECK
// admits with no payload kind would be a row that nothing can decode.
func TestWorkerTabPayloadTypesMatchThePayloadKinds(t *testing.T) {
	t.Parallel()
	var kinds []int64
	fields := (&leapmuxv1.TabPayload{}).ProtoReflect().Descriptor().Oneofs().ByName("kind").Fields()
	for i := range fields.Len() {
		fieldName := string(fields.Get(i).Name())
		name := "TAB_TYPE_" + strings.ToUpper(fieldName)
		if fieldName == "artifact_library" {
			name = "TAB_TYPE_ARTIFACTS"
		}
		ordinal, ok := leapmuxv1.TabType_value[name]
		require.Truef(t, ok, "the payload kind %s identifies no TabType", fieldName)
		kinds = append(kinds, int64(ordinal))
	}
	slices.Sort(kinds)
	assert.Equal(t, []int64{
		int64(leapmuxv1.TabType_TAB_TYPE_FILE),
		int64(leapmuxv1.TabType_TAB_TYPE_IMAGE),
		int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACT),
		int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACTS),
		int64(leapmuxv1.TabType_TAB_TYPE_BROWSER),
		int64(leapmuxv1.TabType_TAB_TYPE_USAGE),
		int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP),
		int64(leapmuxv1.TabType_TAB_TYPE_SIDE_CHATS),
		int64(leapmuxv1.TabType_TAB_TYPE_MEMORY),
		int64(leapmuxv1.TabType_TAB_TYPE_AUTOMATION),
		int64(leapmuxv1.TabType_TAB_TYPE_PREVIOUS_ATTEMPT),
		int64(leapmuxv1.TabType_TAB_TYPE_OVERVIEW),
		int64(leapmuxv1.TabType_TAB_TYPE_SEARCH),
		int64(leapmuxv1.TabType_TAB_TYPE_COMPUTER),
	}, kinds)

	data, err := os.ReadFile(workerMigration)
	require.NoError(t, err)
	_, suffix, found := strings.Cut(string(data), "CREATE TABLE worker_tab_payloads (")
	require.True(t, found)
	declaration, _, found := strings.Cut(suffix, "\n);")
	require.True(t, found)
	assert.Contains(t, declaration, "CHECK (tab_type BETWEEN 3 AND 16)")

	store := integerEnumStore(t)
	var admitted []int64
	for ordinal := int64(0); ordinal <= int64(lastDeclaredOrdinal(t, leapmuxv1.TabType_name))+1; ordinal++ {
		_, err := store.ExecContext(t.Context(),
			"INSERT INTO worker_tab_payloads (user_id, tab_id, tab_type, payload, working_dir) VALUES ('enum-user', ?, ?, X'', '')",
			fmt.Sprintf("enum-payload-%d", ordinal), ordinal)
		if err == nil {
			admitted = append(admitted, ordinal)
		} else {
			assert.ErrorContains(t, err, "CHECK constraint failed")
		}
	}
	assert.Equal(t, kinds, admitted, "the CHECK admits exactly the payload kinds")
}
func TestPayloadTabIDIndexesUseTheirTabTypeOrdinals(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(workerMigration)
	require.NoError(t, err)
	for _, table := range []string{"worker_tab_payloads", "tab_creations"} {
		assert.Contains(t, string(data), fmt.Sprintf(
			"CREATE UNIQUE INDEX idx_%s_browser_id ON %s(CASE WHEN tab_type = %d THEN lower(tab_id) END);",
			table, table, leapmuxv1.TabType_TAB_TYPE_BROWSER))
		assert.Contains(t, string(data), fmt.Sprintf(
			"CREATE UNIQUE INDEX idx_%s_computer_id ON %s(CASE WHEN tab_type = %d THEN lower(tab_id) END);",
			table, table, leapmuxv1.TabType_TAB_TYPE_COMPUTER))
	}
}
func TestSemanticEventEnumColumnsMatchProto(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(workerMigration)
	require.NoError(t, err)
	schema := string(data)
	table := func(name string) string {
		_, suffix, found := strings.Cut(schema, "CREATE TABLE "+name+" (")
		require.True(t, found)
		declaration, _, found := strings.Cut(suffix, "\n);")
		require.True(t, found)
		return declaration
	}
	assert.Contains(t, table("semantic_event_tails"), fmt.Sprintf(
		"CHECK (tab_type BETWEEN %d AND %d)",
		leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL))
	assert.Contains(t, table("semantic_event_feed_heads"), fmt.Sprintf(
		"CHECK (tab_type BETWEEN %d AND %d)",
		leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL))
	_, terminalRetirement, found := strings.Cut(schema, "CREATE TRIGGER semantic_event_terminal_closed")
	require.True(t, found)
	terminalRetirement, _, found = strings.Cut(terminalRetirement, "\nEND;")
	require.True(t, found)
	assert.Contains(t, terminalRetirement, fmt.Sprintf("WHERE tab_type = %d AND tab_id = NEW.id", leapmuxv1.TabType_TAB_TYPE_TERMINAL))
	_, agentRetirement, found := strings.Cut(schema, "CREATE TRIGGER semantic_event_agent_closed")
	require.True(t, found)
	agentRetirement, _, found = strings.Cut(agentRetirement, "\nEND;")
	require.True(t, found)
	assert.Contains(t, agentRetirement, fmt.Sprintf("WHERE tab_type = %d AND tab_id = NEW.id", leapmuxv1.TabType_TAB_TYPE_AGENT))
	assert.Contains(t, table("semantic_event_entries"), fmt.Sprintf(
		"CHECK (gap_reason BETWEEN %d AND %d)",
		leapmuxv1.SemanticWatchGapReason_SEMANTIC_WATCH_GAP_REASON_UNCLEAN_STOP,
		leapmuxv1.SemanticWatchGapReason_SEMANTIC_WATCH_GAP_REASON_SOURCE_LIMIT))
	// Pin the full enum extent so adding a new SemanticWatchGapReason ordinal
	// forces an explicit decision on whether it is stored or reader-derived.
	assert.Equal(t, int32(leapmuxv1.SemanticWatchGapReason_SEMANTIC_WATCH_GAP_REASON_HISTORY_UNAVAILABLE),
		lastDeclaredOrdinal(t, leapmuxv1.SemanticWatchGapReason_name))
	assert.Equal(t, int32(1), int32(leapmuxv1.SemanticWatchGapReason_SEMANTIC_WATCH_GAP_REASON_RETENTION))
	assert.Equal(t, int32(4), int32(leapmuxv1.SemanticWatchGapReason_SEMANTIC_WATCH_GAP_REASON_HISTORY_UNAVAILABLE))
}

func TestBackgroundTaskCanonicalRolePredicatesMatchProtoOrdinals(t *testing.T) {
	t.Parallel()
	var ordinals []int
	for value := range leapmuxv1.BackgroundTaskRole_name {
		info, valid := contracts.BackgroundTaskRoleCapabilitiesFor(leapmuxv1.BackgroundTaskRole(value))
		if valid && info.CanonicalChildActivity {
			ordinals = append(ordinals, int(value))
		}
	}
	slices.Sort(ordinals)
	require.Len(t, ordinals, 2)
	predicate := fmt.Sprintf("role IN (%d, %d)", ordinals[0], ordinals[1])
	queries, err := os.ReadFile(filepath.Join("queries", "agent_background_tasks.sql"))
	require.NoError(t, err)
	for _, query := range []string{"GetAgentBackgroundTaskByChildAgentID", "ListPrivateCanonicalActivitiesByChildIDs"} {
		_, after, ok := strings.Cut(string(queries), "-- name: "+query+" ")
		require.True(t, ok, query)
		body, _, _ := strings.Cut(after, ";")
		assert.Contains(t, body, predicate, query)
	}
	content, err := os.ReadFile(workerMigration)
	require.NoError(t, err)
	assert.Contains(t, string(content), predicate)
	assert.Contains(t, string(content), "CREATE UNIQUE INDEX idx_agent_background_tasks_canonical_child")
	assert.Contains(t, string(content), fmt.Sprintf("CHECK (child_agent_id <> '' OR role = %d)", leapmuxv1.BackgroundTaskRole_BACKGROUND_TASK_ROLE_TASK_OUTCOME))
}

func TestArtifactSnapshotMarkdownPreviewChecks(t *testing.T) {
	t.Parallel()
	connection := integerEnumStore(t)
	const raw = leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE
	const compressed = leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD
	setPreview := func(kind leapmuxv1.ArtifactKind, value []byte, size int, compression leapmuxv1.ContentCompression) error {
		_, err := connection.ExecContext(t.Context(), `UPDATE artifact_snapshots SET kind = ?, markdown_preview = ?,
			markdown_preview_size = ?, markdown_preview_compression = ?`,
			kind, value, size, compression)
		return err
	}
	limit := []byte(strings.Repeat("é", contracts.MaxArtifactMarkupBytes/2))
	for ordinal := int32(1); ordinal <= lastDeclaredOrdinal(t, leapmuxv1.ArtifactKind_name); ordinal++ {
		kind := leapmuxv1.ArtifactKind(ordinal)
		require.NoError(t, setPreview(kind, nil, 0, raw))
		switch kind {
		case leapmuxv1.ArtifactKind_ARTIFACT_KIND_MERMAID, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CAROUSEL,
			leapmuxv1.ArtifactKind_ARTIFACT_KIND_TABLE:
			require.NoError(t, setPreview(kind, limit, len(limit), raw))
			require.Error(t, setPreview(kind, append(limit, 'a'), len(limit)+1, raw))
			require.NoError(t, setPreview(kind, []byte{1}, len(limit), compressed))
			require.Error(t, setPreview(kind, []byte{1}, len(limit)+1, compressed))
			require.Error(t, setPreview(kind, []byte{1}, 1, compressed))
			require.Error(t, setPreview(kind, []byte{1}, 2, raw))
		default:
			require.Error(t, setPreview(kind, []byte{1}, 1, raw))
		}
	}
}

func TestTabLocationsPayloadFilterMatchesProtoOrdinals(t *testing.T) {
	t.Parallel()
	content, err := os.ReadFile(workerMigration)
	require.NoError(t, err)
	expected := fmt.Sprintf(
		"FROM worker_tab_payloads WHERE tab_type IN (%d, %d);",
		leapmuxv1.TabType_TAB_TYPE_FILE,
		leapmuxv1.TabType_TAB_TYPE_BROWSER,
	)
	assert.Contains(t, string(content), expected)

	store := integerEnumStore(t)
	for kind := leapmuxv1.TabType_TAB_TYPE_FILE; kind <= leapmuxv1.TabType_TAB_TYPE_COMPUTER; kind++ {
		_, err := store.ExecContext(t.Context(),
			"INSERT INTO worker_tab_payloads (user_id, tab_id, tab_type, working_dir, payload) VALUES ('user', ?, ?, '/repo', X'')",
			kind.String(), kind)
		require.NoError(t, err)
		var visible bool
		require.NoError(t, store.QueryRowContext(t.Context(),
			"SELECT EXISTS(SELECT 1 FROM tab_locations WHERE tab_id = ?)", kind.String()).Scan(&visible))
		assert.Equal(t, kind == leapmuxv1.TabType_TAB_TYPE_FILE || kind == leapmuxv1.TabType_TAB_TYPE_BROWSER, visible, kind)
	}
}

func TestReviewDraftCommentsSchemaConstraints(t *testing.T) {
	t.Parallel()

	store := integerEnumStore(t)

	// Invalid scope: empty workspace_id and empty repo_root/branch_name.
	_, err := store.ExecContext(t.Context(), `
		INSERT INTO review_draft_comments (id, user_id, workspace_id, repo_root, branch_name, anchor_kind, body, created_at)
		VALUES ('bad-scope', 'u1', '', '', '', 2, 'body', '2026-01-01T00:00:00.000Z')
	`)
	assert.ErrorContains(t, err, "CHECK constraint failed")

	// FILE_DIFF requires non-null side.
	_, err = store.ExecContext(t.Context(), `
		INSERT INTO review_draft_comments (id, user_id, workspace_id, anchor_kind, side, body, created_at)
		VALUES ('diff-null-side', 'u1', 'ws-1', 1, NULL, 'body', '2026-01-01T00:00:00.000Z')
	`)
	assert.ErrorContains(t, err, "CHECK constraint failed")

	// Non-FILE_DIFF requires NULL side.
	_, err = store.ExecContext(t.Context(), `
		INSERT INTO review_draft_comments (id, user_id, workspace_id, anchor_kind, side, body, created_at)
		VALUES ('lines-with-side', 'u1', 'ws-1', 2, 1, 'body', '2026-01-01T00:00:00.000Z')
	`)
	assert.ErrorContains(t, err, "CHECK constraint failed")

	// Invalid paired line ranges: end < start or start = 0 with end > 0.
	_, err = store.ExecContext(t.Context(), `
		INSERT INTO review_draft_comments (id, user_id, workspace_id, anchor_kind, old_start_line, old_end_line, body, created_at)
		VALUES ('bad-old-range', 'u1', 'ws-1', 2, 5, 3, 'body', '2026-01-01T00:00:00.000Z')
	`)
	assert.ErrorContains(t, err, "CHECK constraint failed")

	_, err = store.ExecContext(t.Context(), `
		INSERT INTO review_draft_comments (id, user_id, workspace_id, anchor_kind, new_start_line, new_end_line, body, created_at)
		VALUES ('bad-new-zero', 'u1', 'ws-1', 2, 0, 2, 'body', '2026-01-01T00:00:00.000Z')
	`)
	assert.ErrorContains(t, err, "CHECK constraint failed")

	// Valid workspace-scoped artifact comment + attachment cascade delete + empty filename rejection.
	_, err = store.ExecContext(t.Context(), `
		INSERT INTO review_draft_comments (id, user_id, workspace_id, anchor_kind, artifact_id, artifact_revision_id, artifact_ordinal, artifact_title, body, created_at)
		VALUES ('art-1', 'u1', 'ws-1', 4, 'a1', 'r1', 1, 'Plan', 'Looks good', '2026-01-01T00:00:00.000Z')
	`)
	require.NoError(t, err)

	_, err = store.ExecContext(t.Context(), `
		INSERT INTO review_draft_comment_attachments (id, comment_id, ordinal, filename, mime_type, data, size_bytes)
		VALUES ('att-bad', 'art-1', 0, '', 'image/png', X'01', 1)
	`)
	assert.ErrorContains(t, err, "CHECK constraint failed")

	_, err = store.ExecContext(t.Context(), `
		INSERT INTO review_draft_comment_attachments (id, comment_id, ordinal, filename, mime_type, data, size_bytes)
		VALUES ('att-1', 'art-1', 0, 'shot.png', 'image/png', X'89504E47', 4)
	`)
	require.NoError(t, err)

	_, err = store.ExecContext(t.Context(), `DELETE FROM review_draft_comments WHERE id = 'art-1'`)
	require.NoError(t, err)
	var attCount int
	require.NoError(t, store.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM review_draft_comment_attachments WHERE comment_id = 'art-1'`).Scan(&attCount))
	assert.Equal(t, 0, attCount, "deleting a draft comment must cascade-delete its attachments")
}

func TestDigestLandmarkIndexOrdinal(t *testing.T) {
	t.Parallel()

	wantTerm := fmt.Sprintf("landmark_kind IS NOT NULL OR completion = %d", leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR)
	_, declaration, found := strings.Cut(statementsOfMigration(t), "CREATE INDEX idx_messages_landmark_time")
	require.True(t, found)
	declaration, _, found = strings.Cut(declaration, ";")
	require.True(t, found)
	assert.Contains(t, declaration, wantTerm)

	queries, err := os.ReadFile(filepath.Join("queries", "digest.sql"))
	require.NoError(t, err)
	assert.Contains(t, string(queries), fmt.Sprintf("m.landmark_kind IS NOT NULL OR m.completion = %d",
		leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR))
}

func TestOpenAgentFailoverIndexOrdinals(t *testing.T) {
	t.Parallel()

	wantRange := fmt.Sprintf("state BETWEEN %d AND %d",
		leapmuxv1.AgentFailoverState_AGENT_FAILOVER_STATE_PENDING,
		leapmuxv1.AgentFailoverState_AGENT_FAILOVER_STATE_HUB_REPLACED)
	_, declaration, found := strings.Cut(statementsOfMigration(t), "CREATE UNIQUE INDEX idx_agent_failovers_open_source")
	require.True(t, found)
	declaration, _, found = strings.Cut(declaration, ";")
	require.True(t, found)
	assert.Contains(t, declaration, wantRange)

	queries, err := os.ReadFile(filepath.Join("queries", "agent_failovers.sql"))
	require.NoError(t, err)
	for _, name := range []string{"ListActiveAgentFailovers", "FindActiveAgentFailoverForAttempt"} {
		_, query, found := strings.Cut(string(queries), "-- name: "+name+" ")
		require.True(t, found, name)
		query, _, found = strings.Cut(query, ";")
		require.True(t, found, name)
		assert.Contains(t, query, wantRange, name)
	}
}

// The partial index that keeps one running turn for each side chat holds the ordinal of RUNNING.
func TestSideChatRunningIndexMatchesItsEnum(t *testing.T) {
	t.Parallel()
	want := fmt.Sprintf("CREATE UNIQUE INDEX idx_side_chat_turns_running ON side_chat_turns(chat_id) WHERE state = %d;",
		leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING)
	assert.Contains(t, statementsOfMigration(t), want)
}
