package db_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestComputerPolicyColumnScopedUpsertsAndChecks(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	require.NoError(t, workerdb.Migrate(ctx, conn))
	q := db.New(conn)

	// Fresh Worker local enable --mode control sets BOTH local_opt_in_ceiling and policy_mode immediately.
	policy, err := q.UpsertComputerLocalOptIn(ctx, db.UpsertComputerLocalOptInParams{
		LocalOptInCeiling: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
		PolicyMode:        leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
		UpdatedAt:         sqltime.NewSQLiteTime(time.UnixMilli(1000)),
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), policy.ID)
	assert.Equal(t, int64(1000), policy.UpdatedAt.UnixMilli())
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, policy.LocalOptInCeiling)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, policy.PolicyMode)
	assert.True(t, policy.AllowOpenh264Download)
	assert.Equal(t, "Ctrl+Alt+Escape", policy.PanicHotkey)
	assert.Equal(t, "", policy.WaylandRestoreToken)

	// Wayland restore token rotation preserves local_opt_in_ceiling, policy_mode, and other settings.
	require.NoError(t, q.UpsertComputerWaylandRestoreToken(ctx, db.UpsertComputerWaylandRestoreTokenParams{
		WaylandRestoreToken: "tok-v1",
		UpdatedAt:           sqltime.NewSQLiteTime(time.UnixMilli(2000)),
	}))
	policy, err = q.GetComputerPolicy(ctx)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, policy.LocalOptInCeiling)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, policy.PolicyMode)
	assert.Equal(t, "tok-v1", policy.WaylandRestoreToken)

	// Remote SetComputerPolicy updates policy_mode, panic_hotkey, and allow_openh264_download
	// without touching local_opt_in_ceiling or wayland_restore_token.
	require.NoError(t, q.UpsertComputerRemotePolicy(ctx, db.UpsertComputerRemotePolicyParams{
		PolicyMode:            leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE,
		PanicHotkey:           "Ctrl+Shift+Escape",
		AllowOpenh264Download: false,
		UpdatedAt:             sqltime.NewSQLiteTime(time.UnixMilli(3000)),
	}))
	policy, err = q.GetComputerPolicy(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(3000), policy.UpdatedAt.UnixMilli())
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, policy.LocalOptInCeiling)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE, policy.PolicyMode)
	assert.Equal(t, "Ctrl+Shift+Escape", policy.PanicHotkey)
	assert.False(t, policy.AllowOpenh264Download)
	assert.Equal(t, "tok-v1", policy.WaylandRestoreToken)

	// Subsequent local enable preserves custom panic_hotkey, allow_openh264_download, and wayland_restore_token.
	policy, err = q.UpsertComputerLocalOptIn(ctx, db.UpsertComputerLocalOptInParams{
		LocalOptInCeiling: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF,
		PolicyMode:        leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF,
		UpdatedAt:         sqltime.NewSQLiteTime(time.UnixMilli(4000)),
	})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF, policy.LocalOptInCeiling)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF, policy.PolicyMode)
	assert.Equal(t, "Ctrl+Shift+Escape", policy.PanicHotkey)
	assert.False(t, policy.AllowOpenh264Download)
	assert.Equal(t, "tok-v1", policy.WaylandRestoreToken)

	// Singleton id != 1, invalid ordinals, fractional floats, and invalid allow_openh264_download are rejected.
	for name, sqlStmt := range map[string]string{
		"non-singleton id":          "INSERT INTO computer_policy (id, updated_at) VALUES (2, '2026-01-01T00:00:00.000Z')",
		"zero ceiling":              "UPDATE computer_policy SET local_opt_in_ceiling = 0 WHERE id = 1",
		"out-of-range ceiling":      "UPDATE computer_policy SET local_opt_in_ceiling = 4 WHERE id = 1",
		"fractional ceiling":        "UPDATE computer_policy SET local_opt_in_ceiling = 1.5 WHERE id = 1",
		"zero policy_mode":          "UPDATE computer_policy SET policy_mode = 0 WHERE id = 1",
		"out-of-range policy_mode":  "UPDATE computer_policy SET policy_mode = 4 WHERE id = 1",
		"fractional policy_mode":    "UPDATE computer_policy SET policy_mode = 2.5 WHERE id = 1",
		"invalid openh264 boolean":  "UPDATE computer_policy SET allow_openh264_download = 2 WHERE id = 1",
		"fractional openh264 float": "UPDATE computer_policy SET allow_openh264_download = 0.5 WHERE id = 1",
	} {
		_, err := conn.ExecContext(ctx, sqlStmt)
		assert.ErrorContains(t, err, "CHECK constraint failed", name)
	}
}

func TestComputerAuditLogAndCaseInsensitiveTabIDUniqueness(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	require.NoError(t, workerdb.Migrate(ctx, conn))
	q := db.New(conn)

	// Audit log insertion and keyset pagination.
	seq1, err := q.InsertComputerAuditLog(ctx, db.InsertComputerAuditLogParams{
		OccurredUnixMs:    1000,
		TabID:             "tab-1",
		ActorKind:         leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT,
		ActorID:           "agent-1",
		EventKind:         leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_SESSION_OPEN,
		SurfaceApp:        "Notes",
		Detail:            "session started",
		SessionGeneration: 1,
	})
	require.NoError(t, err)
	seq2, err := q.InsertComputerAuditLog(ctx, db.InsertComputerAuditLogParams{
		OccurredUnixMs:    2000,
		ActorKind:         leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_LOCAL,
		ActorID:           "local",
		EventKind:         leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_PAUSE,
		Detail:            "screen locked",
		SessionGeneration: 2,
	})
	require.NoError(t, err)
	assert.Greater(t, seq2, seq1)

	page1, err := q.ListComputerAuditLog(ctx, db.ListComputerAuditLogParams{BeforeSeq: 0, PageSize: 1})
	require.NoError(t, err)
	require.Len(t, page1, 1)
	assert.Equal(t, db.ComputerAuditLog{
		Seq:               seq2,
		OccurredUnixMs:    2000,
		ActorKind:         leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_LOCAL,
		ActorID:           "local",
		EventKind:         leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_PAUSE,
		Detail:            "screen locked",
		SessionGeneration: 2,
	}, page1[0])

	page2, err := q.ListComputerAuditLog(ctx, db.ListComputerAuditLogParams{BeforeSeq: seq2, PageSize: 10})
	require.NoError(t, err)
	require.Len(t, page2, 1)
	assert.Equal(t, seq1, page2[0].Seq)
	assert.Equal(t, "Notes", page2[0].SurfaceApp)
	assert.Equal(t, "tab-1", page2[0].TabID)

	// Case-colliding TAB_TYPE_COMPUTER tab IDs must be rejected in both worker_tab_payloads and tab_creations.
	_, err = conn.ExecContext(ctx,
		`INSERT INTO worker_tab_payloads (user_id, tab_id, tab_type, payload) VALUES ('u1', 'CompTab', ?, X'')`, leapmuxv1.TabType_TAB_TYPE_COMPUTER)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx,
		`INSERT INTO worker_tab_payloads (user_id, tab_id, tab_type, payload) VALUES ('u2', 'comptab', ?, X'')`, leapmuxv1.TabType_TAB_TYPE_COMPUTER)
	assert.ErrorContains(t, err, "UNIQUE constraint failed")

	_, err = conn.ExecContext(ctx,
		`INSERT INTO tab_creations (user_id, worker_id, tab_id, tab_type, request_hash, request_payload, publication_payload, runtime_payload, state)
		 VALUES ('u1', 'w1', 'CompTab', ?, zeroblob(32), X'', X'', X'', 1)`, leapmuxv1.TabType_TAB_TYPE_COMPUTER)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx,
		`INSERT INTO tab_creations (user_id, worker_id, tab_id, tab_type, request_hash, request_payload, publication_payload, runtime_payload, state)
		 VALUES ('u2', 'w1', 'comptab', ?, zeroblob(32), X'', X'', X'', 1)`, leapmuxv1.TabType_TAB_TYPE_COMPUTER)
	assert.ErrorContains(t, err, "UNIQUE constraint failed")
}
