package service

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	gendb "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

// TestAllDatetimeColumnsStoreCanonicalLayout drives every worker-DB write path
// that binds a Go-side time into a DATETIME column and asserts -- via the
// schema-discovered sqlitedb.FindNonCanonicalDatetimes walk -- that every
// stored value is the canonical 24-char strftime('%Y-%m-%dT%H:%M:%fZ') layout.
// Binds use a deliberately non-UTC fixed zone: a raw time.Time bind would
// store modernc's driver layout with the zone's offset (space at byte 11,
// '+09:00' suffix), splitting a column into two layouts whose raw-string
// compares (the closed_at/deleted_at cleanup sweeps) silently diverge.
//
// The test also asserts non-vacuity: every discovered DATETIME column --
// NOT NULL and nullable alike -- must hold at least one non-null value by the
// end of the fixtures, so no column's layout contract passes merely because
// nothing was ever stored in it. A new DATETIME column therefore fails this
// test until a fixture write for it is added here.
func TestAllDatetimeColumnsStoreCanonicalLayout(t *testing.T) {
	t.Parallel()

	sqlDB, queries := setupTestDB(t)
	ctx := context.Background()

	// Non-UTC on purpose; see the doc comment.
	zone := time.FixedZone("UTC+9", 9*60*60)
	now := time.Now().In(zone)

	require.NoError(t, queries.UpsertComputerWaylandRestoreToken(ctx, gendb.UpsertComputerWaylandRestoreTokenParams{
		WaylandRestoreToken: "fixture",
		UpdatedAt:           sqltime.NewSQLiteTime(now),
	}))

	require.NoError(t, queries.InsertScratchFolder(ctx, gendb.InsertScratchFolderParams{OwnerUserID: "owner", ScratchID: "folder", IdentityJson: `{"directory":{"Volume":1,"FileIndex":7}}`}))
	// agents: created_at DEFAULT + closed_at via CloseAgent's strftime.
	require.NoError(t, queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    "/tmp",
		Title:         "agent",
		Options:       "{}",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	// agent_input_queue_items.scheduled_at is Go-bound on every scheduled
	// enqueue, through the sqltime wrapper.
	scheduled := now.Add(time.Hour)
	queueClock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	queueClock.Set(now).MustWait(ctx)
	queue := inputqueue.NewStore(sqlDB, queueClock)
	_, err := queue.Enqueue(ctx, inputqueue.NewItem{
		ID: "queue-1", AgentID: "agent-1",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "queued",
		ScheduledAt: &scheduled,
	})
	require.NoError(t, err)
	// agent_input_queue_removed.removed_at is Go-bound on every removal, from
	// the queue's clock, which reads the non-UTC instant above.
	_, err = queue.Enqueue(ctx, inputqueue.NewItem{
		ID: "queue-removed", AgentID: "agent-1",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "removed",
	})
	require.NoError(t, err)
	_, err = queue.Delete(ctx, "agent-1", "queue-removed")
	require.NoError(t, err)
	require.NoError(t, closeErr(queries.CloseAgent(ctx, "agent-1")))

	// messages.created_at is Go-bound on every persisted chat message.
	_, err = queries.CreateMessage(ctx, gendb.CreateMessageParams{
		ID:                             "msg-1",
		AgentID:                        "agent-1",
		Source:                         leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		Content:                        []byte("hello"),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SpanLines:                      "[]",
		CreatedAt:                      sqltime.NewSQLiteTime(now),
	})
	require.NoError(t, err)

	// terminals: UpsertTerminal binds closed_at directly -- the title-update
	// path re-binds a roundtripped non-NULL value, so exercise that shape on
	// term-1 and leave it untouched (a subsequent CloseTerminal would
	// overwrite the bound value and hide the layout it stored). term-2 covers
	// the CloseTerminal strftime path.
	require.NoError(t, queries.UpsertTerminal(ctx, gendb.UpsertTerminalParams{
		ID:         "term-1",
		WorkingDir: "/tmp",
		Shell:      "/bin/zsh",
		Title:      "terminal",
		Cols:       80,
		Rows:       24,
		Screen:     []byte{},
		ClosedAt:   sqltime.SQLiteNullTimeOf(now),
	}))
	require.NoError(t, queries.UpsertTerminal(ctx, gendb.UpsertTerminalParams{
		ID:         "term-2",
		WorkingDir: "/tmp",
		Shell:      "/bin/zsh",
		Title:      "terminal-2",
		Cols:       80,
		Rows:       24,
		Screen:     []byte{},
	}))
	require.NoError(t, closeErr(queries.CloseTerminal(ctx, "term-2")))

	// worktrees: deleted_at via DeleteWorktree's strftime.
	_, cwErr := queries.CreateWorktree(ctx, gendb.CreateWorktreeParams{
		ID:           "wt-1",
		WorktreePath: "/tmp/wt1",
		RepoRoot:     "/repo",
		RepoGitDir:   regularRepositoryGitDirForTest(t, "/repo"),
		BranchName:   "main",
	})
	require.NoError(t, cwErr)
	require.NoError(t, queries.DeleteWorktree(ctx, "wt-1"))

	// agent_todos.updated_at via the column DEFAULT on InsertAgentTodo, then via
	// UpdateAgentTodo's strftime.
	require.NoError(t, queries.InsertAgentTodo(ctx, gendb.InsertAgentTodoParams{
		AgentID: "agent-1",
		Seq:     1,
		TaskID:  "task-1",
		Content: "do the thing",
		Status:  leapmuxv1.TodoStatus(todoevents.StatusPending),
	}))
	updatedTodos, updateTodoErr := queries.UpdateAgentTodo(ctx, gendb.UpdateAgentTodoParams{
		AgentID: "agent-1",
		Seq:     1,
		Content: "do the thing again",
		Status:  leapmuxv1.TodoStatus(todoevents.StatusInProgress),
	})
	require.NoError(t, updateTodoErr)
	require.Equal(t, int64(1), updatedTodos)

	// agent_background_tasks: created_at/updated_at are Go-bound on the Upsert;
	// ended_at/updated_at are Go-bound on the Close. Agent agent-1 (root) already
	// exists; insert a running row then close it so ended_at is non-null.
	writeBackgroundTaskFixture(t, queries, gendb.UpsertAgentBackgroundTaskParams{
		Role: leapmuxv1.BackgroundTaskRole_BACKGROUND_TASK_ROLE_TASK_OUTCOME,

		OwnerAgentID: "agent-1",
		RowKey:       "bg-1",
		Seq:          1,
		Kind:         leapmuxv1.BackgroundTaskKind(bgtask.KindSubagent),
		Status:       leapmuxv1.BackgroundTaskStatus(bgtask.StatusRunning),
		CreatedAt:    sqltime.NewSQLiteTime(now),
		UpdatedAt:    sqltime.NewSQLiteTime(now),
	})
	closeBackgroundTaskFixture(t, queries, gendb.CloseAgentBackgroundTaskParams{
		Status:         leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded),
		MinFinalStatus: leapmuxv1.BackgroundTaskStatus(bgtask.MinFinalStatus),
		EndedAt:        sqltime.SQLiteNullTimeOf(now),
		UpdatedAt:      sqltime.NewSQLiteTime(now),
		OwnerAgentID:   "agent-1",
		RowKey:         "bg-1",
	})

	// agents.goal_created_at / goal_updated_at are Go-bound on UpdateAgentGoal.
	require.NoError(t, queries.UpdateAgentGoal(ctx, gendb.UpdateAgentGoalParams{
		GoalObjective:    "make the tests pass",
		GoalStatus:       leapmuxv1.AgentGoalStatus(agent.GoalStatusActive),
		GoalStatusDetail: "active",
		GoalCreatedAt:    sqltime.SQLiteNullTimeOf(now),
		GoalUpdatedAt:    sqltime.SQLiteNullTimeOf(now),
		ID:               "agent-1",
	}))
	// agents.read_at is Go-bound on AdvanceAgentReadPosition.
	_, err = queries.AdvanceAgentReadPosition(ctx, gendb.AdvanceAgentReadPositionParams{
		Seq:    1,
		ReadAt: sqltime.SQLiteNullTimeOf(now),
		ID:     "agent-1",
	})
	require.NoError(t, err)
	// control_requests.created_at via the column DEFAULT on StoreControlRequest.
	_, err = queries.StoreControlRequest(ctx, gendb.StoreControlRequestParams{
		AgentID:    "agent-1",
		RequestID:  "req-1",
		Payload:    []byte("{}"),
		ClaimToken: "claim-1",
	})
	require.NoError(t, err)

	// worker_tab_payloads.created_at via the column DEFAULT on UpsertWorkerTabPayload.
	require.NoError(t, queries.UpsertWorkerTabPayload(ctx, gendb.UpsertWorkerTabPayloadParams{
		UserID:     "user-1",
		TabID:      "tab-1",
		TabType:    int64(leapmuxv1.TabType_TAB_TYPE_FILE),
		Payload:    mustMarshalFilePayload("/tmp/file.txt", ""),
		WorkingDir: "",
	}))

	// Snapshot families and revisions bind the Worker clock as canonical UTC.
	require.NoError(t, queries.CreateArtifactFamily(ctx, gendb.CreateArtifactFamilyParams{
		ID: "family-1", OwnerUserID: "user-1", AuthorAgentID: "agent-1", CreatedAt: sqltime.NewSQLiteTime(now),
	}))
	hiddenRows, err := queries.HideArtifactFamily(ctx, gendb.HideArtifactFamilyParams{
		HiddenFromLibraryAt: sqltime.SQLiteNullTimeOf(now),
		OwnerUserID:         "user-1",
		ID:                  "family-1",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), hiddenRows)
	require.NoError(t, queries.CreateArtifactSnapshot(ctx, gendb.CreateArtifactSnapshotParams{
		ID: "snapshot-1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
		SchemaVersion: 1, MediaType: "application/octet-stream",
		Source: []byte{4}, UncompressedSize: 1,
		ContentCompression:         leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		MarkdownPreviewCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
	}))
	_, err = queries.AppendArtifactRevision(ctx, gendb.AppendArtifactRevisionParams{
		ID: "revision-1", ArtifactID: "family-1", SnapshotID: "snapshot-1",
		Title: "Result", CreatedAt: sqltime.NewSQLiteTime(now),
	})
	require.NoError(t, err)

	// Groups bind the Worker clock for their creation, their change, and the hide.
	require.NoError(t, queries.CreateArtifactGroup(ctx, gendb.CreateArtifactGroupParams{
		ID: "group-1", OwnerUserID: "user-1", RootGroupID: "group-1", Title: "Results",
		CreatedAt: sqltime.NewSQLiteTime(now),
	}))
	hiddenRows, err = queries.HideArtifactGroup(ctx, gendb.HideArtifactGroupParams{
		HiddenFromLibraryAt: sqltime.SQLiteNullTimeOf(now), OwnerUserID: "user-1", ID: "group-1",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), hiddenRows)

	// tab_creations.created_at uses the table default during atomic creation.
	require.NoError(t, queries.InsertTabCreation(ctx, gendb.InsertTabCreationParams{
		UserID: "user-1", WorkerID: "worker-1", TabID: "creation-1",
		TabType: int64(leapmuxv1.TabType_TAB_TYPE_FILE), RequestHash: make([]byte, 32),
		RequestPayload: []byte{}, PublicationPayload: []byte{}, RuntimePayload: []byte{}, PublicationResult: []byte{},
		State: int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_PENDING),
	}))

	// ssh_hosts: created_at/updated_at use column DEFAULT / strftime, and
	// last_connected_at is Go-bound via sqltime.SQLiteNullTimeOf on worker link update.
	_, err = queries.CreateSshHost(ctx, gendb.CreateSshHostParams{
		ID:            "ssh-1",
		OwnerUserID:   "user-1",
		HubUrl:        "https://hub.example.test",
		TargetHash:    "hash-1",
		ConfigPayload: `{"target":"devbox"}`,
		BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		AutoConnect:   false,
	})
	require.NoError(t, err)
	updatedSshRows, err := queries.UpdateSshHostWorkerLink(ctx, gendb.UpdateSshHostWorkerLinkParams{
		WorkerID:        "wrk-ssh-1",
		LastConnectedAt: sqltime.SQLiteNullTimeOf(now),
		ID:              "ssh-1",
		OwnerUserID:     "user-1",
		HubUrl:          "https://hub.example.test",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), updatedSshRows)

	// provider_option_catalogs.updated_at via strftime on UpsertProviderOptionCatalog.
	require.NoError(t, queries.UpsertProviderOptionCatalog(ctx, gendb.UpsertProviderOptionCatalogParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		OptionGroups:  "[]",
	}))

	// worker_settings.updated_at via strftime on SetWorkerDisplayName (insert and conflict update).
	require.NoError(t, queries.SetWorkerDisplayName(ctx, "worker-initial"))
	require.NoError(t, queries.SetWorkerDisplayName(ctx, "worker-renamed"))

	// tab_attention.occurred_at / updated_at are Go-bound via sqltime on UpsertTabAttention and AckTabAttention.
	attentionKind := leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED
	_, err = queries.UpsertTabAttention(ctx, gendb.UpsertTabAttentionParams{
		TabID:         "agent-1",
		TabType:       leapmuxv1.TabType_TAB_TYPE_AGENT,
		AttentionKind: &attentionKind,
		OccurredAt:    sqltime.SQLiteNullTimeOf(now),
		UpdatedAt:     sqltime.NewSQLiteTime(now),
	})
	require.NoError(t, err)
	_, err = queries.AckTabAttention(ctx, gendb.AckTabAttentionParams{
		ThroughSeq: 1,
		UpdatedAt:  sqltime.NewSQLiteTime(now),
		TabID:      "agent-1",
		TabType:    leapmuxv1.TabType_TAB_TYPE_AGENT,
	})
	require.NoError(t, err)
	// snoozed_until is Go-bound also. An acknowledgement clears it, so the snooze comes last.
	_, err = queries.SnoozeTabAttention(ctx, gendb.SnoozeTabAttentionParams{
		SnoozedUntil: sqltime.SQLiteNullTimeOf(now.Add(time.Hour)),
		UpdatedAt:    sqltime.NewSQLiteTime(now),
		TabID:        "agent-1",
		TabType:      leapmuxv1.TabType_TAB_TYPE_AGENT,
		ThroughSeq:   1,
	})
	require.NoError(t, err)

	// review_marks.reviewed_at and review_draft_comments.created_at are Go-bound.
	require.NoError(t, queries.PutReviewMark(ctx, gendb.PutReviewMarkParams{
		UserID: "user", RepoRoot: "/repo", BranchName: "main", FilePath: "a.go", ReviewedAt: sqltime.NewSQLiteTime(now),
	}))
	newSide := leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW
	_, err = queries.CreateReviewDraftComment(ctx, gendb.CreateReviewDraftCommentParams{
		ID:           "draft",
		UserID:       "user",
		RepoRoot:     "/repo",
		BranchName:   "main",
		AnchorKind:   leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_DIFF,
		FilePath:     "a.go",
		Side:         &newSide,
		NewStartLine: 1,
		NewEndLine:   1,
		Body:         "comment",
		CreatedAt:    sqltime.NewSQLiteTime(now),
	})
	require.NoError(t, err)

	// side_chats and side_chat_turns bind the time of the question.
	require.NoError(t, queries.CreateSideChat(ctx, gendb.CreateSideChatParams{
		ID: "chat", UserID: "user", WorkspaceID: "ws", Source: []byte{1},
		CreatedAt: sqltime.NewSQLiteTime(now), LastAskedAt: sqltime.NewSQLiteTime(now),
	}))
	require.NoError(t, queries.SetSideChatLastAskedAt(ctx, gendb.SetSideChatLastAskedAtParams{ID: "chat", LastAskedAt: sqltime.NewSQLiteTime(now)}))
	require.NoError(t, queries.CreateSideChatTurn(ctx, gendb.CreateSideChatTurnParams{
		ID: "turn", ChatID: "chat", Ordinal: 1, AgentID: "agent-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Options: "{}", RequestedOptions: "{}", Question: "question", State: leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING, AskedAt: sqltime.NewSQLiteTime(now),
	}))

	require.NoError(t, queries.AddMemoryIncorporation(ctx, gendb.AddMemoryIncorporationParams{
		TaskID: "task", OwnerUserID: "user", EntryID: "entry", CreatedAt: sqltime.NewSQLiteTime(now),
	}))

	// Usage tables: exercise every DATETIME column via sqlc queries so canonical UTC layout is verified.
	require.NoError(t, queries.SetUsageRetentionDays(ctx, gendb.SetUsageRetentionDaysParams{
		RetentionDays: 92,
		UpdatedAt:     sqltime.NewSQLiteTime(now),
	}))
	_, err = queries.UpsertUsageAccount(ctx, gendb.UpsertUsageAccountParams{
		ID:            "acct-1",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		IdentityKey:   "claude:acct:1",
		UpdatedAt:     sqltime.NewSQLiteTime(now),
	})
	require.NoError(t, err)
	_, err = queries.InsertUsageEvent(ctx, gendb.InsertUsageEventParams{
		ID:            "evt-1",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		DedupKey:      "dedup-1",
		SourceOrigin:  leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		OccurredAt:    sqltime.NewSQLiteTime(now),
		CostSource:    leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
	})
	require.NoError(t, err)
	require.NoError(t, queries.UpsertUsageQuotaSnapshot(ctx, gendb.UpsertUsageQuotaSnapshotParams{
		AgentProvider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		AccountID:        "acct-1",
		BucketKey:        "five_hour",
		PrimitiveKind:    leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
		Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
		ResetsAt:         sqltime.SQLiteNullTimeOf(now.Add(time.Hour)),
		SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM,
		ObservedAt:       sqltime.NewSQLiteTime(now),
	}))
	require.NoError(t, queries.UpsertUsageScanCursor(ctx, gendb.UpsertUsageScanCursorParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		SourcePath:    "/tmp/claude.jsonl",
		UpdatedAt:     sqltime.NewSQLiteTime(now),
	}))
	require.NoError(t, queries.UpsertUsageProviderScanConsent(ctx, gendb.UpsertUsageProviderScanConsentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Consent:       leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_OPTED_IN,
		UpdatedAt:     sqltime.NewSQLiteTime(now),
	}))
	require.NoError(t, queries.UpdateUsageProviderScanResult(ctx, gendb.UpdateUsageProviderScanResultParams{
		LastScannedAt: sqltime.SQLiteNullTimeOf(now),
		LastError:     "",
		UpdatedAt:     sqltime.NewSQLiteTime(now),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	require.NoError(t, queries.UpsertUsagePriceOverride(ctx, gendb.UpsertUsagePriceOverrideParams{
		ModelPattern: "custom-model",
		UpdatedAt:    sqltime.NewSQLiteTime(now),
	}))
	require.NoError(t, queries.UpsertUsageQuotaRefreshState(ctx, gendb.UpsertUsageQuotaRefreshStateParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		LastFetchedAt: sqltime.SQLiteNullTimeOf(now),
		RetryAfter:    sqltime.SQLiteNullTimeOf(now.Add(time.Minute)),
		UpdatedAt:     sqltime.NewSQLiteTime(now),
	}))

	// The tables of the Automations bind the clock of the Worker in each column.
	at := sqltime.NewSQLiteTime(now)
	require.NoError(t, queries.InsertAutomation(ctx, gendb.InsertAutomationParams{
		ID: "automation", OwnerUserID: "user", HubUrl: "https://hub.example.test", WorkspaceID: "workspace",
		WorkspaceState: leapmuxv1.AutomationWorkspaceState_AUTOMATION_WORKSPACE_STATE_CREATING,
		Spec:           []byte{}, CreatedAt: at,
	}))
	require.NoError(t, queries.KeepReplacedAutomationSpec(ctx, gendb.KeepReplacedAutomationSpecParams{
		AutomationID: "automation", Spec: []byte{}, NextSpec: []byte{}, ReplacedBy: []byte{}, ReplacedAt: at,
	}))
	require.NoError(t, queries.SnoozeAutomationEntry(ctx, gendb.SnoozeAutomationEntryParams{
		AutomationID: "automation", Entry: "paused", SnoozedUntil: at,
	}))
	require.NoError(t, queries.UpsertAutomationEvent(ctx, gendb.UpsertAutomationEventParams{
		AutomationID: "automation", EventID: "time", NextDueAt: at, PlannedAt: sqltime.SQLiteNullTimeOf(now),
	}))
	require.NoError(t, queries.UpsertAutomationEvent(ctx, gendb.UpsertAutomationEventParams{
		AutomationID: "automation", EventID: "check", NextDueAt: at, SolvedAfterRun: sql.NullInt64{Valid: true}, Failures: 1, FailingSince: sqltime.SQLiteNullTimeOf(now),
	}))
	require.NoError(t, queries.SetAutomationKeepRuns(ctx, gendb.SetAutomationKeepRunsParams{KeepRuns: 10, UpdatedAt: at}))
	for _, runID := range []string{"run-of-user", "run-cleaned"} {
		require.NoError(t, queries.InsertAutomationRun(ctx, gendb.InsertAutomationRunParams{
			ID: runID, AutomationID: "automation", EventID: "time", PlannedAt: sqltime.SQLiteNullTimeOf(now), Status: leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STARTING,
			Title: "run", AgentID: runID + "-agent", InputID: runID + "-input", StartedAt: at,
		}))
	}
	// These columns state the end of a run and the last Resume. The cleanup never claims a run with an
	// input of the user, so one run cannot hold a value in each column.
	finished := leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_FINISHED
	for statement, args := range map[string][]any{
		`UPDATE automations SET condition_failure = 'x', condition_failing_since = ?`:                                      {at},
		`UPDATE automation_runs SET status = ?, ended_at = ?, released_at = ?, user_input_at = ? WHERE id = 'run-of-user'`: {finished, at, at, at},
		`UPDATE automation_runs SET status = ?, ended_at = ?, released_at = ?, cleaned_at = ? WHERE id = 'run-cleaned'`:    {finished, at, at, at},
	} {
		_, err = sqlDB.ExecContext(ctx, statement, args...)
		require.NoError(t, err)
	}

	// Agent failover, webhook, browser profile, and notification tables.
	require.NoError(t, queries.CreateAgentFailover(ctx, gendb.CreateAgentFailoverParams{
		ID: "failover-1", RequestID: "req-failover-1", OwnerUserID: "user", WorkerID: "worker-1",
		HubAuthorityID: "hub-auth-1", OldAgentID: "agent-1", NewAgentID: "agent-2",
		TargetProvider: int64(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), State: failoverPending, RequestPayload: []byte{},
	}))
	_, err = queries.UpdateAgentFailoverState(ctx, gendb.UpdateAgentFailoverStateParams{
		NextState: failoverStarted, ErrorText: "", ID: "failover-1", PreviousState: failoverPending,
	})
	require.NoError(t, err)
	require.NoError(t, queries.UpsertAutomationWebhookSecret(ctx, gendb.UpsertAutomationWebhookSecretParams{
		AutomationID: "automation", EventID: "webhook", SecretBytes: []byte("0123456789abcdef"),
	}))
	require.NoError(t, queries.UpsertAutomationWebhookSecret(ctx, gendb.UpsertAutomationWebhookSecretParams{
		AutomationID: "automation", EventID: "webhook", SecretBytes: []byte("fedcba9876543210"),
	}))
	require.NoError(t, queries.InsertAutomationWebhookDelivery(ctx, gendb.InsertAutomationWebhookDeliveryParams{
		ID: "deliv-1", AutomationID: "automation", EventID: "webhook", DeliveryKey: "key-1",
		Mode:   leapmuxv1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_DOORBELL,
		Status: leapmuxv1.AutomationWebhookDeliveryStatus_AUTOMATION_WEBHOOK_DELIVERY_STATUS_STARTED,
		Detail: "", RunID: "run-of-user", ReceivedAt: at,
	}))
	_, err = queries.InsertAutomationMailboxReceipt(ctx, gendb.InsertAutomationMailboxReceiptParams{
		MailboxID: "mbx-1", ExpiresAt: at,
	})
	require.NoError(t, err)
	profile, err := queries.InsertBrowserProfile(ctx, gendb.InsertBrowserProfileParams{
		ID: "profile-1", OwnerUserID: "user", Name: "Work",
	})
	require.NoError(t, err)
	_, err = queries.RenameBrowserProfile(ctx, gendb.RenameBrowserProfileParams{
		Name: "Work Renamed", OwnerUserID: "user", ID: profile.ID,
	})
	require.NoError(t, err)
	require.NoError(t, queries.InsertWebPushVapidKey(ctx, gendb.InsertWebPushVapidKeyParams{
		PublicKey: make([]byte, 65), PrivateKey: make([]byte, 32), Subject: "mailto:test@example.com",
	}))
	sub, err := queries.UpsertWebPushSubscription(ctx, gendb.UpsertWebPushSubscriptionParams{
		ID: "sub-1", OwnerUserID: "user", Endpoint: "https://push.example.test/1",
		P256dh: make([]byte, 65), Auth: make([]byte, 16), Label: "Laptop", UserAgent: "Test",
	})
	require.NoError(t, err)
	_, err = queries.UpdateWebPushSubscriptionDelivery(ctx, gendb.UpdateWebPushSubscriptionDeliveryParams{
		LastSentAt: sqltime.SQLiteNullTimeOf(now), LastError: "",
		OwnerUserID: "user", ID: sub.ID, P256dh: sub.P256dh, Auth: sub.Auth,
	})
	require.NoError(t, err)
	require.NoError(t, queries.InsertMessagingActionToken(ctx, gendb.InsertMessagingActionTokenParams{
		Token: "tok-1", ChannelID: "chan-1", AgentID: "agent-1", RequestID: "req-1",
		ClaimToken: "claim-1", Action: "approve", OptionValue: "", ExpiresAt: at,
	}))
	_, err = queries.InsertMessagingSentCard(ctx, gendb.InsertMessagingSentCardParams{
		ChannelID: "chan-1", AgentID: "agent-1", RequestID: "req-1",
		ClaimToken: "claim-1", ExternalChannelID: "ext-chan", ExternalMessageID: "ext-msg",
	})
	require.NoError(t, err)

	offenders, columns, err := sqlitedb.FindNonCanonicalDatetimes(ctx, sqlDB, "goose_db_version")
	require.NoError(t, err)
	require.NotEmpty(t, columns, "walk discovered no DATETIME columns; the discovery query is broken")
	assert.Empty(t, offenders,
		"non-canonical timestamp value(s) on disk -- a write path is missing its strftime('%%Y-%%m-%%dT%%H:%%M:%%fZ', ...) wrap:\n  %s",
		strings.Join(offenders, "\n  "))
	// Non-vacuity: a column with zero non-null rows passes the layout probe
	// without ever being exercised, so a raw time.Time bind on that write path
	// would ship unnoticed. Every discovered column must hold at least one
	// value by the end of the fixture writes above.
	assert.Empty(t, sqlitedb.UncoveredColumns(columns),
		"DATETIME column(s) with zero non-null rows -- their canonical-layout check passed vacuously; add a fixture write for each so the contract is actually exercised")
}
