package db_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	gendb "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func openSearchDirtyTestDB(t *testing.T) (*sql.DB, *gendb.Queries) {
	t.Helper()
	conn, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), conn))
	return conn, gendb.New(conn)
}

func TestSearchDirtyMessageTriggersAndRollback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, q := openSearchDirtyTestDB(t)

	_, err := conn.ExecContext(ctx, `INSERT INTO agents (id) VALUES ('agent-1')`)
	require.NoError(t, err)
	require.NoError(t, q.ClearSearchDirty(ctx))

	// Rollback leaves no dirty ticket.
	tx, err := conn.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, source, content, content_compression)
		VALUES ('msg-rollback', 'agent-1', 1, 1, X'7b7d', 1)`)
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())

	count, err := q.CountSearchDirty(ctx)
	require.NoError(t, err)
	assert.Zero(t, count)

	// Insert message creates ticket for kind=MESSAGE.
	now := sqltime.NewSQLiteTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	_, err = q.CreateMessage(ctx, gendb.CreateMessageParams{
		ID:                             "msg-1",
		AgentID:                        "agent-1",
		Seq:                            1,
		AgentSessionID:                 "sess-1",
		Source:                         leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		Content:                        []byte(`{"text":"hello"}`),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContent:            []byte{},
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		IdempotencyKey:                 "key-1",
		SpanLines:                      "[]",
		CreatedAt:                      now,
	})
	require.NoError(t, err)

	batch, err := q.ListSearchDirtyBatch(ctx, 10)
	require.NoError(t, err)
	require.Len(t, batch, 1)
	assert.Equal(t, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE, batch[0].Kind)
	assert.Equal(t, "msg-1", batch[0].SourceID)
	firstTicket := batch[0].Ticket

	// Update supplemental_content / enrichment advances the ticket on the same coalesced row.
	_, err = q.EnrichMessageContent(ctx, gendb.EnrichMessageContentParams{
		SupplementalContent:                    []byte(`{"provider":{"extra":"enriched"}}`),
		SupplementalContentCompression:         leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		ID:                                     "msg-1",
		AgentID:                                "agent-1",
		OriginalContent:                        []byte(`{"text":"hello"}`),
		OriginalCompression:                    leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		PreviousRevision:                       0,
		PreviousSupplementalContent:            []byte{},
		PreviousSupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
	})
	require.NoError(t, err)

	batch, err = q.ListSearchDirtyBatch(ctx, 10)
	require.NoError(t, err)
	require.Len(t, batch, 1)
	assert.Greater(t, batch[0].Ticket, firstTicket, "co-located update must advance ticket so stale ack cannot drop it")
	secondTicket := batch[0].Ticket

	// Stale ticket ack does not delete newer ticket.
	require.NoError(t, q.DeleteSearchDirtyIfTicketMatches(ctx, gendb.DeleteSearchDirtyIfTicketMatchesParams{
		Kind:     leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE,
		SourceID: "msg-1",
		Ticket:   firstTicket,
	}))
	count, err = q.CountSearchDirty(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)

	// Matching ticket ack deletes the row.
	require.NoError(t, q.DeleteSearchDirtyIfTicketMatches(ctx, gendb.DeleteSearchDirtyIfTicketMatchesParams{
		Kind:     leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE,
		SourceID: "msg-1",
		Ticket:   secondTicket,
	}))
	count, err = q.CountSearchDirty(ctx)
	require.NoError(t, err)
	assert.Zero(t, count)

	// UpdateNotificationThread and UpdateNotificationJournal trigger message dirty entry.
	_, err = q.UpdateNotificationThread(ctx, gendb.UpdateNotificationThreadParams{
		AgentID:                        "agent-1",
		Content:                        []byte(`{"type":"notification_thread"}`),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SpanLines:                      "[]",
		SupplementalContent:            []byte{},
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		ID:                             "msg-1",
	})
	require.NoError(t, err)
	ids, err := q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE)
	require.NoError(t, err)
	assert.Equal(t, []string{"msg-1"}, ids)

	require.NoError(t, q.ClearSearchDirty(ctx))
	_, err = q.UpdateNotificationJournal(ctx, gendb.UpdateNotificationJournalParams{
		AgentID:                        "agent-1",
		SupplementalContent:            []byte(`{"provider":{"v":2}}`),
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		TranscriptOnly:                 true,
		ID:                             "msg-1",
	})
	require.NoError(t, err)
	ids, err = q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE)
	require.NoError(t, err)
	assert.Equal(t, []string{"msg-1"}, ids)

	// DeleteMessageByAgentSessionAndKey emits a message delete ticket.
	require.NoError(t, q.ClearSearchDirty(ctx))
	_, err = q.DeleteMessageByAgentSessionAndKey(ctx, gendb.DeleteMessageByAgentSessionAndKeyParams{
		AgentID:        "agent-1",
		AgentSessionID: "sess-1",
		IdempotencyKey: "key-1",
	})
	require.NoError(t, err)
	ids, err = q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE)
	require.NoError(t, err)
	assert.Equal(t, []string{"msg-1"}, ids)

	// DeleteMessageByAgentAndID emits a message delete ticket.
	_, err = conn.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, source, content, content_compression)
		VALUES ('msg-2', 'agent-1', 20, 1, X'7b7d', 1)`)
	require.NoError(t, err)
	require.NoError(t, q.ClearSearchDirty(ctx))
	_, err = q.DeleteMessageByAgentAndID(ctx, gendb.DeleteMessageByAgentAndIDParams{
		AgentID: "agent-1",
		ID:      "msg-2",
	})
	require.NoError(t, err)
	ids, err = q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE)
	require.NoError(t, err)
	assert.Equal(t, []string{"msg-2"}, ids)
}

func TestSearchDirtyAgentTerminalAndCascadeTriggers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, q := openSearchDirtyTestDB(t)

	_, err := conn.ExecContext(ctx, `INSERT INTO agents (id) VALUES ('agent-1')`)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, source, content, content_compression)
		VALUES ('msg-cascade', 'agent-1', 1, 1, X'7b7d', 1)`)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, `INSERT INTO terminals (id) VALUES ('term-1')`)
	require.NoError(t, err)
	require.NoError(t, q.ClearSearchDirty(ctx))

	// Updating unrelated column on agents (e.g. startup_error) does not churn search_dirty.
	_, err = conn.ExecContext(ctx, `UPDATE agents SET startup_error = 'oops' WHERE id = 'agent-1'`)
	require.NoError(t, err)
	count, err := q.CountSearchDirty(ctx)
	require.NoError(t, err)
	assert.Zero(t, count)

	// Each search-relevant column on agents enqueues kind=AGENT.
	for _, stmt := range []string{
		`UPDATE agents SET title = 'New Title' WHERE id = 'agent-1'`,
		`UPDATE agents SET plan_title = 'Plan A' WHERE id = 'agent-1'`,
		`UPDATE agents SET workspace_id = 'ws-1' WHERE id = 'agent-1'`,
		`UPDATE agents SET workspace_archived = 1 WHERE id = 'agent-1'`,
		`UPDATE agents SET closed_at = '2026-01-02T00:00:00.000Z' WHERE id = 'agent-1'`,
	} {
		require.NoError(t, q.ClearSearchDirty(ctx))
		_, err = conn.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
		ids, listErr := q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_AGENT)
		require.NoError(t, listErr)
		assert.Equal(t, []string{"agent-1"}, ids, stmt)
	}

	// Updating terminals.workspace_archived enqueues kind=TERMINAL.
	require.NoError(t, q.ClearSearchDirty(ctx))
	_, err = conn.ExecContext(ctx, `UPDATE terminals SET workspace_archived = 1 WHERE id = 'term-1'`)
	require.NoError(t, err)
	termIDs, err := q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_TERMINAL)
	require.NoError(t, err)
	assert.Equal(t, []string{"term-1"}, termIDs)

	// Deleting terminal enqueues kind=TERMINAL.
	require.NoError(t, q.ClearSearchDirty(ctx))
	_, err = conn.ExecContext(ctx, `DELETE FROM terminals WHERE id = 'term-1'`)
	require.NoError(t, err)
	termIDs, err = q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_TERMINAL)
	require.NoError(t, err)
	assert.Equal(t, []string{"term-1"}, termIDs)

	// Deleting agent cascades to messages and enqueues both kind=MESSAGE and kind=AGENT.
	require.NoError(t, q.ClearSearchDirty(ctx))
	_, err = conn.ExecContext(ctx, `DELETE FROM agents WHERE id = 'agent-1'`)
	require.NoError(t, err)
	msgIDs, err := q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE)
	require.NoError(t, err)
	assert.Equal(t, []string{"msg-cascade"}, msgIDs)
	agentIDs, err := q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_AGENT)
	require.NoError(t, err)
	assert.Equal(t, []string{"agent-1"}, agentIDs)
}

func TestSearchDirtyArtifactTriggers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, q := openSearchDirtyTestDB(t)

	now := "2026-01-01T00:00:00.000Z"
	_, err := conn.ExecContext(ctx, `
		INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, source, content_compression, uncompressed_size)
		VALUES ('snap-1', 1, 1, 'text/markdown', X'6869', 1, 2)`)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, `
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, depth, relative_path, title, updated_at, created_at)
		VALUES ('grp-1', 'user-1', 'grp-1', 0, '', 'Group One', ?, ?)`, now, now)
	require.NoError(t, err)
	grpIDs, err := q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_GROUP)
	require.NoError(t, err)
	assert.Equal(t, []string{"grp-1"}, grpIDs)

	require.NoError(t, q.ClearSearchDirty(ctx))
	_, err = conn.ExecContext(ctx, `
		INSERT INTO artifact_families (id, owner_user_id, latest_revision_created_at, parent_group_id, root_group_id, group_relative_path, created_at)
		VALUES ('fam-1', 'user-1', ?, 'grp-1', 'grp-1', 'doc.md', ?)`, now, now)
	require.NoError(t, err)
	famIDs, err := q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_FAMILY)
	require.NoError(t, err)
	assert.Equal(t, []string{"fam-1"}, famIDs)

	require.NoError(t, q.ClearSearchDirty(ctx))
	_, err = conn.ExecContext(ctx, `
		INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, created_at)
		VALUES ('rev-1', 'fam-1', 1, 'snap-1', 'Rev One', ?)`, now)
	require.NoError(t, err)
	revIDs, err := q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_REVISION)
	require.NoError(t, err)
	assert.Equal(t, []string{"rev-1"}, revIDs)
	// Trigger on artifact_revisions updates artifact_families.latest_revision_id, which also marks family dirty.
	famIDs, err = q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_FAMILY)
	require.NoError(t, err)
	assert.Equal(t, []string{"fam-1"}, famIDs)

	// Updating group hidden_from_library_at marks group dirty.
	require.NoError(t, q.ClearSearchDirty(ctx))
	_, err = conn.ExecContext(ctx, `UPDATE artifact_groups SET hidden_from_library_at = ? WHERE id = 'grp-1'`, now)
	require.NoError(t, err)
	grpIDs, err = q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_GROUP)
	require.NoError(t, err)
	assert.Equal(t, []string{"grp-1"}, grpIDs)

	// Deleting root group cascades to family and revision, marking all three kinds dirty.
	require.NoError(t, q.ClearSearchDirty(ctx))
	_, err = conn.ExecContext(ctx, `DELETE FROM artifact_groups WHERE id = 'grp-1'`)
	require.NoError(t, err)
	grpIDs, err = q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_GROUP)
	require.NoError(t, err)
	assert.Equal(t, []string{"grp-1"}, grpIDs)
	famIDs, err = q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_FAMILY)
	require.NoError(t, err)
	assert.Equal(t, []string{"fam-1"}, famIDs)
	revIDs, err = q.ListAllSearchDirtyIDsByKind(ctx, leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_REVISION)
	require.NoError(t, err)
	assert.Equal(t, []string{"rev-1"}, revIDs)
}
