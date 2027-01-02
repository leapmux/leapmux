-- +goose Up

CREATE TABLE sidebar_location_key (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    key_bytes BLOB NOT NULL CHECK (length(key_bytes) = 32)
);
INSERT INTO sidebar_location_key (singleton, key_bytes) VALUES (1, randomblob(32));

CREATE TABLE checkout_pin_payloads (
    owner_user_id TEXT NOT NULL,
    pin_id TEXT NOT NULL,
    path TEXT NOT NULL,
    identity_json TEXT NOT NULL CHECK (json_valid(identity_json)),
    PRIMARY KEY (owner_user_id, pin_id)
);

CREATE TABLE scratch_folders (
    scratch_id TEXT PRIMARY KEY,
    owner_user_id TEXT NOT NULL,
    identity_json TEXT NOT NULL CHECK (json_valid(identity_json)),
    created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
CREATE INDEX idx_scratch_owner ON scratch_folders(owner_user_id, scratch_id);

-- How far this Worker follows the account store of its owner (see account_store.proto).
-- proposed_ is a rebuild whose answer did not arrive yet. hub_ms is the clock of the Hub at
-- the last contact, and only this clock decides what is older than 30 days.
CREATE TABLE account_store (
    owner_user_id     TEXT PRIMARY KEY CHECK (owner_user_id <> ''),
    change_position   INTEGER NOT NULL CHECK (typeof(change_position) = 'integer' AND change_position >= 0),
    history_hash      BLOB NOT NULL CHECK (typeof(history_hash) = 'blob' AND length(history_hash) = 32),
    needs_copy        BOOLEAN NOT NULL CHECK (needs_copy IN (0, 1)),
    proposed_position INTEGER CHECK (proposed_position IS NULL OR (typeof(proposed_position) = 'integer' AND proposed_position >= 1)),
    proposed_hash     BLOB CHECK (proposed_hash IS NULL OR (typeof(proposed_hash) = 'blob' AND length(proposed_hash) = 32)),
    hub_ms            INTEGER NOT NULL CHECK (typeof(hub_ms) = 'integer' AND hub_ms >= 0),
    -- The position of the last change of a title, and of the shared memory. A full copy and a
    -- rebuild set both to the new position.
    workspace_position INTEGER NOT NULL CHECK (typeof(workspace_position) = 'integer' AND workspace_position >= 0),
    memory_position   INTEGER NOT NULL CHECK (typeof(memory_position) = 'integer' AND memory_position >= 0),
    CHECK ((proposed_position IS NULL) = (proposed_hash IS NULL))
);

-- The present version of each object, as readable text. object is a StoredObject. A deleted
-- one stays for good, because an absent object means "never had it". After 30 days, its body
-- goes, and only the mark stays. change_id is the change that first made this version.
CREATE TABLE account_objects (
    owner_user_id TEXT NOT NULL CHECK (owner_user_id <> ''),
    object_id     TEXT NOT NULL CHECK (object_id <> ''),
    revision      INTEGER NOT NULL CHECK (typeof(revision) = 'integer' AND revision >= 1),
    deleted       BOOLEAN NOT NULL CHECK (deleted IN (0, 1)),
    change_id     TEXT NOT NULL CHECK (change_id <> ''),
    changed_ms    INTEGER NOT NULL CHECK (typeof(changed_ms) = 'integer' AND changed_ms > 0),
    object        BLOB NOT NULL CHECK (typeof(object) = 'blob'),
    PRIMARY KEY (owner_user_id, object_id)
) WITHOUT ROWID;

-- The earlier versions, for the history and for an undo. After a full copy, two versions of
-- one object can have the same revision, so the change identifies a version.
CREATE TABLE account_object_versions (
    owner_user_id TEXT NOT NULL CHECK (owner_user_id <> ''),
    object_id     TEXT NOT NULL CHECK (object_id <> ''),
    change_id     TEXT NOT NULL CHECK (change_id <> ''),
    revision      INTEGER NOT NULL CHECK (typeof(revision) = 'integer' AND revision >= 1),
    changed_ms    INTEGER NOT NULL CHECK (typeof(changed_ms) = 'integer' AND changed_ms > 0),
    superseded_ms INTEGER NOT NULL CHECK (typeof(superseded_ms) = 'integer' AND superseded_ms > 0),
    object        BLOB NOT NULL CHECK (typeof(object) = 'blob'),
    PRIMARY KEY (owner_user_id, object_id, change_id)
) WITHOUT ROWID;
CREATE INDEX idx_account_object_versions_superseded ON account_object_versions(superseded_ms);

-- Every change of this Worker, from before its first call to the Hub until it came back in
-- the order. change is an AccountChange. committed_ms is the time that the Hub confirmed.
-- sequence is the order of the sending. A change that goes out again after a full copy stands
-- before the ones that wait already, so its sequence can be negative.
CREATE TABLE account_outbox (
    sequence      INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_user_id TEXT NOT NULL CHECK (owner_user_id <> ''),
    change_id     TEXT NOT NULL CHECK (change_id <> ''),
    change        BLOB NOT NULL CHECK (typeof(change) = 'blob'),
    committed_ms  INTEGER CHECK (committed_ms IS NULL OR (typeof(committed_ms) = 'integer' AND committed_ms > 0)),
    UNIQUE (owner_user_id, change_id)
);

-- The last known identity of each clone, so that a changed remote is noticed.
CREATE TABLE repository_identities (
    owner_user_id  TEXT NOT NULL CHECK (owner_user_id <> ''),
    git_dir        TEXT NOT NULL CHECK (git_dir <> ''), -- The shared Git directory.
    repository_key TEXT NOT NULL CHECK (repository_key <> ''),
    PRIMARY KEY (owner_user_id, git_dir)
);

-- The tasks "Incorporate into AGENTS.md" that the user started on this worker. Only an entry
-- of such a task leaves the memory without a question. The cleanup deletes a row after 30 days.
CREATE TABLE memory_incorporations (
    task_id       TEXT NOT NULL CHECK (task_id <> ''),
    owner_user_id TEXT NOT NULL CHECK (owner_user_id <> ''),
    entry_id      TEXT NOT NULL CHECK (entry_id <> ''),
    created_at    DATETIME NOT NULL,
    PRIMARY KEY (task_id, entry_id)
) WITHOUT ROWID;

-- What a clone knew last about the branch of an entry of the shared memory. A later branch can have the same
-- name, so the commit of the entry belongs to the key. For one entry, this commit can be work of the branch, and
-- for another one only the start of later work, so before_first_commit also belongs to the key.
CREATE TABLE memory_branch_tips (
    owner_user_id TEXT NOT NULL CHECK (owner_user_id <> ''),
    git_dir       TEXT NOT NULL CHECK (git_dir <> ''), -- The shared Git directory.
    branch        TEXT NOT NULL CHECK (branch <> ''),
    entry_commit  TEXT NOT NULL CHECK (entry_commit <> ''),
    before_first_commit BOOLEAN NOT NULL CHECK (before_first_commit IN (0, 1)),
    -- The last commit that certainly was work of the branch. Empty when the clone never had one.
    tip           TEXT NOT NULL DEFAULT '',
    -- The commit of the default branch when the loop first missed the branch. Empty while the clone has the branch,
    -- also under another name or in a worktree.
    missed_base   TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (owner_user_id, git_dir, branch, entry_commit, before_first_commit)
) WITHOUT ROWID;

-- Agents. The Hub decides which workspace a tab is in. workspace_id is a copy
-- for the shared memory, and each reconciliation with the Hub writes it again.
-- Every row here belongs to the Worker's single registrant.
CREATE TABLE agents (
    id               TEXT PRIMARY KEY,
    working_dir      TEXT NOT NULL DEFAULT '',
    scratch_id TEXT NOT NULL DEFAULT '',
    additional_dirs TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(additional_dirs) AND json_type(additional_dirs) = 'array')
        CHECK (scratch_id = '' OR additional_dirs = '[]'),
    -- The workspace of the tab, as the last reconciliation with the Hub stated it. Empty for a
    -- virtual child, which uses the one of its root agent.
    workspace_id TEXT NOT NULL DEFAULT '',
    role_id      TEXT NOT NULL DEFAULT '',
    -- The instructions of a role from a repository, as they were when the agent got it.
    -- NULL for every other role, and for no role.
    repository_role_instructions TEXT
        CHECK ((repository_role_instructions IS NOT NULL) = (role_id LIKE 'repository:%')),
    without_workspace_memory BOOLEAN NOT NULL DEFAULT FALSE CHECK (without_workspace_memory IN (0, 1)),
    plan_file_path           TEXT    NOT NULL DEFAULT '',
    plan_title               TEXT    NOT NULL DEFAULT '',
    title            TEXT NOT NULL DEFAULT '',
    -- 1 when nobody CHOSE `title`: the worker picked it from the shared pool,
    -- the model supplied it, or the client sent back the pre-filled suggestion
    -- untouched. Plan-mode auto-rename overwrites a title only while this is 1.
    --
    -- Recorded rather than re-derived. The answer used to come from a regex
    -- over the rendered string (`^Agent [A-Z][A-Za-z]+$`), which cannot tell a
    -- pooled name from one a user typed -- so a user who typed `Agent Bob`, or
    -- who edited the pre-filled `Agent Gabe` to another single word, was
    -- silently overwritten. It also forced every pooled name to keep that
    -- shape, a constraint the tab-names schema had to carry for a regex three
    -- layers away.
    title_auto_generated INTEGER NOT NULL DEFAULT 1,
    agent_session_id TEXT NOT NULL DEFAULT '',
    -- Mutable resume handle for providers whose resumable handle can move
    -- within one immutable native session (for example, Pi and Oh My Pi
    -- session file paths). Empty means resume uses agent_session_id directly.
    resume_handle    TEXT NOT NULL DEFAULT '',
    -- A selected native handle stays here during startup. It is not a
    -- confirmed session ID, so the picker uses it only to exclude an open
    -- handle. The provider's session update clears it atomically.
    pending_resume_session_id TEXT NOT NULL DEFAULT '',
    selected_file_session_id TEXT NOT NULL DEFAULT '',
    failed_resume_handle TEXT NOT NULL DEFAULT '',
    restart_resume BOOLEAN NOT NULL DEFAULT FALSE CHECK (restart_resume IN (0, 1)),
    -- A provider can mint its fork only on the first prompt.
    pending_fork_handle TEXT NOT NULL DEFAULT '',
    pending_fork_seq INTEGER NOT NULL DEFAULT 0,
    resumed          INTEGER NOT NULL DEFAULT 0,
    -- options: chosen option values keyed by option-group id (model, effort,
    -- permissionMode, and provider-specific axes), as a JSON object.
    options          TEXT NOT NULL DEFAULT '{}',
    -- PermissionPresetKind ordinal for a selection awaiting startup confirmation.
    -- NULL means there is no pending selection. Confirmed values live in options.
    pending_permission_preset INTEGER
        CHECK (pending_permission_preset IS NULL OR typeof(pending_permission_preset) = 'integer')
        CHECK (pending_permission_preset BETWEEN 1 AND 2),
    -- option_groups: cached catalog of every configuration axis reported by the
    -- agent process (model/effort/permission/etc.), as a JSON array.
    option_groups    TEXT NOT NULL DEFAULT '[]',
    -- An AgentProvider ordinal. agents stores the provider of each agent.
    -- messages identifies its agent through agent_id; control_response_answers
    -- reads the provider from agents. The one copy elsewhere is
    -- agent_input_queue_items.sender_provider, which records the provider of
    -- an agent that sent a message. A virtual child stores its parent's provider.
    -- TestAgentProviderColumnChecksMatchProto checks the list of assigned
    -- numbers. The CHECK rejects 0 and every unassigned number.
    -- CreateAgent binds the column rather than relying on the default.
    agent_provider   INTEGER NOT NULL DEFAULT 1
        CHECK (typeof(agent_provider) = 'integer') CHECK (agent_provider IN (1, 2, 4, 6, 8, 10, 13, 14, 15, 16, 24, 27, 28, 30, 31)),
    -- Subagent linkage. parent_agent_id is set ONLY for virtual child agents
    -- (subagent transcripts fed by the parent provider's process; they never
    -- own a process). spawn_span_id is the tool_use span in the PARENT
    -- transcript that spawned this child.
    parent_agent_id  TEXT REFERENCES agents(id) ON DELETE CASCADE,
    spawn_span_id    TEXT NOT NULL DEFAULT '',
    provider_child_key TEXT NOT NULL DEFAULT '',
    -- Cross-agent provenance for independent root agents opened or forked by
    -- another agent tab. Deliberately carries no foreign key and no ON DELETE
    -- CASCADE so cross-Worker spawns work and purging the origin never deletes
    -- the spawned or forked agent.
    -- spawned_by_agent_id is the first agent of opened_by_agents, or '' for an agent
    -- that the user opened. It serves the index below.
    spawned_by_agent_id  TEXT NOT NULL GENERATED ALWAYS AS (coalesce(json_extract(opened_by_agents, '$[0].id'), '')) VIRTUAL,
    forked_from_agent_id TEXT NOT NULL DEFAULT '',
    replaces_agent_id TEXT NOT NULL DEFAULT '',
    replaced_by_agent_id TEXT NOT NULL DEFAULT '',
    attempt_number INTEGER NOT NULL DEFAULT 1
        CHECK (typeof(attempt_number) = 'integer') CHECK (attempt_number >= 1),
    -- The agents that opened this one, as a JSON array of {id, provider}, the
    -- nearest first, then the agent that opened that one, and so on. The list never
    -- changes. It is stored whole, because an agent of another Worker has no row
    -- here. See channel.Caller.Agents.
    opened_by_agents TEXT NOT NULL DEFAULT '[]'
        CHECK (json_valid(opened_by_agents) AND json_type(opened_by_agents) = 'array'),
    -- CallingRun of the Automation run that opened this tab, resolved at creation time
    -- and refreshed by keepRunOfTab before an Automation is deleted. While the local run row
    -- exists, runOfCaller prefers automation_runs so a renamed Automation reports its latest name.
    opened_by_run BLOB,
    session_start_seq INTEGER NOT NULL DEFAULT 0,
    -- Per-agent monotonic message-seq high-water mark. Message seqs are allocated as
    -- (message_seq_hwm + 1) rather than (MAX(live seq) + 1), so a deleted tail seq is
    -- NEVER reused. That keeps the AFTER_CURSOR reconnect/replay cursor unambiguous: a
    -- reused seq would let a freshly-created message masquerade as the deleted row that
    -- previously held the seq, so an AFTER_CURSOR(cursor) resume (seq > cursor) would
    -- silently skip the new message. Maintained by the triggers on `messages` below.
    message_seq_hwm  INTEGER NOT NULL DEFAULT 0,
    -- Reader's read position for this agent: highest sequence reported as on
    -- screen at an input of the reader, and the time of the last report.
    -- AdvanceAgentReadPosition is the one writer; read_seq never decreases and
    -- never exceeds message_seq_hwm.
    read_seq         INTEGER NOT NULL DEFAULT 0
        CHECK (typeof(read_seq) = 'integer' AND read_seq >= 0),
    read_at          DATETIME,
    startup_error    TEXT NOT NULL DEFAULT '',
    goal_native_id   TEXT NOT NULL DEFAULT '',
    -- Session goal. Every agent CLI that has this feature (Codex, ZCode, Claude
    -- Code, Copilot) allows AT MOST ONE goal per session, so the goal
    -- is 1:1 with the agent and lives here rather than in a table whose primary
    -- key would equal this one.
    --
    -- These columns hold only the DURABLE half. The progress counters
    -- (tokens used, seconds spent, iterations) change after every tool call and
    -- ride the ephemeral agent_session_info broadcast instead, so a long turn
    -- costs no writes here. What is stored is what a transition changes.
    --
    -- goal_created_at is part of the row's IDENTITY, not decoration. Codex puts
    -- no goal id on the wire: a replacement goal arrives as another
    -- thread/goal/updated with a fresh createdAt, so a user who restarts the
    -- same objective is invisible without it.
    --
    -- goal_status holds an AgentGoalStatus ordinal: 0 (UNSPECIFIED) when no
    -- goal exists, and otherwise the last status the PROVIDER reported.
    -- Nothing else writes it.
    --
    -- DORMANT (6) is deliberately outside the CHECK. It means "the objective is
    -- stored and no live process pursues it", which the projection derives from
    -- the running-agent map at read time (see GoalSnapshotFrom). Storing it
    -- would put the same fact in two places, and the copy went stale the moment
    -- a process exited without the sweep that wrote it. The CHECK is what makes
    -- that unrepresentable rather than merely unwritten.
    goal_objective     TEXT NOT NULL DEFAULT '',
    goal_status        INTEGER NOT NULL DEFAULT 0 CHECK (typeof(goal_status) = 'integer') CHECK (goal_status BETWEEN 0 AND 5),
    -- The provider's OWN word for the status ('usageLimited', 'notSatisfied',
    -- 'verifying'). The neutral ordinal above branches the UI; this preserves
    -- the precision that mapping five vocabularies onto four values loses.
    goal_status_detail TEXT NOT NULL DEFAULT '',
    goal_created_at    DATETIME,
    goal_updated_at    DATETIME,
    workspace_archived INTEGER NOT NULL DEFAULT 0,
    created_at       DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    closed_at        DATETIME
);
CREATE INDEX idx_agents_closed_at ON agents(closed_at) WHERE closed_at IS NOT NULL;
CREATE INDEX idx_agents_parent ON agents(parent_agent_id) WHERE parent_agent_id IS NOT NULL;
CREATE INDEX idx_agents_spawned_by ON agents(spawned_by_agent_id, created_at, id) WHERE spawned_by_agent_id <> '' AND closed_at IS NULL;
-- Serves ListSessionsForResume, the resume picker's read. It filters an exact
-- (provider, working directory) pair, which no other index covers, and it runs
-- on the path of a dialog that opens on every "New agent" click.
CREATE INDEX idx_agents_provider_working_dir ON agents(agent_provider, working_dir);
-- An open native session belongs to one tab. A pending claim uses a separate
-- column so the unconfirmed handle never looks like provider history.
CREATE UNIQUE INDEX idx_agents_open_native_owner
    ON agents(agent_provider,
      COALESCE(NULLIF(agent_session_id,''), NULLIF(selected_file_session_id,''), NULLIF(pending_resume_session_id,'')))
    WHERE closed_at IS NULL AND parent_agent_id IS NULL
      AND (agent_session_id <> '' OR pending_resume_session_id <> '');
CREATE UNIQUE INDEX idx_agents_open_resume_handle
    ON agents(agent_provider, COALESCE(NULLIF(resume_handle,''), NULLIF(pending_resume_session_id,'')))
    WHERE closed_at IS NULL AND parent_agent_id IS NULL
      AND (resume_handle <> '' OR pending_resume_session_id <> '');
-- Finds the newest closed Worker tree with retained messages for a native
-- session before OpenAgent copies its transcripts into the new tree.
CREATE INDEX idx_agents_closed_native_session
    ON agents(agent_provider, working_dir, agent_session_id, closed_at DESC)
    WHERE closed_at IS NOT NULL AND agent_session_id <> '' AND parent_agent_id IS NULL;
CREATE INDEX idx_agents_closed_resume_handle
    ON agents(agent_provider, working_dir, resume_handle, closed_at DESC)
    WHERE closed_at IS NOT NULL AND resume_handle <> '' AND parent_agent_id IS NULL;
-- Serves the agents branch of tab_locations, which the quake reference count
-- reads on every agent close and every reconcile pass. The pair index above
-- cannot serve that lookup because working_dir is not its first column in the index. It scanned the
-- whole table. The partial index covers open rows because the view's agents branch
-- selects only those and closed rows stay for the retention window.
CREATE INDEX idx_agents_open_working_dir ON agents(working_dir) WHERE closed_at IS NULL;
-- One native call can create several children. Its span records their shared
-- origin; an exact provider child key identifies each member.
CREATE INDEX idx_agents_spawn_span ON agents(parent_agent_id, spawn_span_id)
    WHERE parent_agent_id IS NOT NULL AND spawn_span_id <> '';
-- A span-only child is provisional until the provider supplies its native key.
-- Keep at most one provisional identity for an origin across concurrent replay.
CREATE UNIQUE INDEX idx_agents_provisional_spawn ON agents(parent_agent_id, spawn_span_id)
    WHERE parent_agent_id IS NOT NULL AND spawn_span_id <> '' AND provider_child_key = '';
-- Native keys preserve child identity when the provider omits a spawn span.
CREATE UNIQUE INDEX idx_agents_provider_child_key ON agents(parent_agent_id, provider_child_key)
    WHERE parent_agent_id IS NOT NULL AND provider_child_key <> '';

-- Messages (verbatim storage, per agent)
CREATE TABLE messages (
    id                  TEXT PRIMARY KEY,
    agent_id            TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    artifact_original_message_id TEXT NOT NULL DEFAULT '',
    artifact_original_agent_id TEXT NOT NULL DEFAULT ''
        CHECK ((artifact_original_message_id = '') = (artifact_original_agent_id = '')),
    -- Sequences start at 1. Each writer stores 1 or more:
    -- - CreateMessage and UpdateNotificationThread allocate
    --   message_seq_hwm + 1.
    -- - The input queue reserves its sequence the same way.
    -- - The high-water starts at 0 and only rises.
    -- - The resume clone copies stored sequences.
    -- A reader treats 0 as "before the first message" (the cursor of
    -- ListMessagesByAgentID) or "no message" (GetMaxSeqByAgentID). A stored
    -- 0 or a negative sequence therefore hides its row from each cursor read,
    -- and a reader cannot tell a stored 0 from "no message". The CHECK moves
    -- that failure to the write.
    seq                 INTEGER NOT NULL CHECK (seq >= 1),
    agent_session_id    TEXT NOT NULL DEFAULT '',
    native_input_id     TEXT NOT NULL DEFAULT '' CHECK (native_input_id = '' OR agent_session_id <> ''),
    native_turn_id      TEXT NOT NULL DEFAULT '' CHECK (native_turn_id = '' OR agent_session_id <> ''),
    -- AgentInputTurnOutcome is present only on a verified turn's final row.
    -- TestEnumColumnChecksMatchTheirProtoRanges pins the range.
    input_turn_outcome  INTEGER CHECK (input_turn_outcome IS NULL OR typeof(input_turn_outcome) = 'integer')
        CHECK (input_turn_outcome BETWEEN 1 AND 4)
        CHECK (input_turn_outcome IS NULL OR native_turn_id <> ''),
    source              INTEGER NOT NULL CHECK (typeof(source) = 'integer') CHECK (source BETWEEN 1 AND 3),
    content             BLOB NOT NULL,
    -- A ContentCompression ordinal, under the same CHECK as the supplemental
    -- sibling below. msgcodec.Decompress refuses an UNSPECIFIED 0, and every
    -- reader of THIS column propagates that refusal -- so a stored 0 makes the
    -- message permanently unreadable, and the failure surfaces at a read far
    -- from the write that caused it. msgcodec.Compress is the one producer and
    -- it answers ZSTD for every message, so only a writer that forgot the field
    -- reaches 0. The CHECK moves that failure to the write.
    content_compression INTEGER NOT NULL
        CHECK (typeof(content_compression) = 'integer') CHECK (content_compression BETWEEN 1 AND 2),
    -- Supplemental rendering data never changes the original provider payload.
    --
    -- The compression is a ContentCompression ordinal. UNSPECIFIED (0) is
    -- outside the CHECK, because msgcodec.Decompress refuses it and the reader
    -- only logs that refusal -- so a stored 0 dropped the supplement silently
    -- instead of failing its write. DEFAULT 1 (NONE) describes the empty
    -- supplement above, which is what a writer that sets neither column stores.
    supplemental_content BLOB NOT NULL DEFAULT X'',
    supplemental_content_compression INTEGER NOT NULL DEFAULT 1
        CHECK (typeof(supplemental_content_compression) = 'integer') CHECK (supplemental_content_compression BETWEEN 1 AND 2),
    -- Stored notification journal length, computed by the deterministic
    -- leapmux_notification_entry_count function the Worker database package
    -- registers before any Worker connection opens. 0 means no journal (the
    -- ordinary message), -1 means the stored supplement fails decompression
    -- or holds invalid private storage, and a positive count is the journal
    -- length. idx_messages_notification_entries and the duplicate lookup read
    -- this count so they never decompress the session's ordinary supplements.
    -- The count is private to Worker storage: it reaches no protobuf field.
    -- External writes require the same deterministic function to be registered.
    -- NOT NULL stands before GENERATED, because sqlc otherwise reads INTEGER
    -- GENERATED ALWAYS as the type name and generates an untyped Go field.
    notification_entry_count INTEGER NOT NULL GENERATED ALWAYS AS (
        leapmux_notification_entry_count(supplemental_content, supplemental_content_compression)
    ) STORED
        CHECK (typeof(notification_entry_count) = 'integer')
        CHECK (notification_entry_count >= -1),
    -- An update that changes a message on the wire must advance its revision
    -- or move it to a new sequence. Reconnect compares the stored revisions.
    supplemental_revision INTEGER NOT NULL DEFAULT 0
        CHECK (typeof(supplemental_revision) = 'integer' AND supplemental_revision >= 0),
    -- A non-empty key identifies a message-producing operation that must stay
    -- idempotent after a replay or restart. Its prefix identifies the producer.
    idempotency_key     TEXT NOT NULL DEFAULT '',
    depth               INTEGER NOT NULL DEFAULT 0,
    span_id             TEXT NOT NULL DEFAULT '',
    parent_span_id      TEXT NOT NULL DEFAULT '',
    span_type           TEXT NOT NULL DEFAULT '',
    span_lines          TEXT NOT NULL DEFAULT '[]',
    span_color          INTEGER NOT NULL DEFAULT 0,
    -- Optional LandmarkKind ordinal stored at write time:
    -- 1 = USER_MESSAGE, 2 = CONTROL_RESPONSE, 3 = TURN_END,
    -- 4 = SUBAGENT_REPORT, 5 = COMPACTION, 6 = AGENT_ERROR.
    -- NULL means no stored kind. LANDMARK_KIND_FAILED_ROW (7) is derived from
    -- completion at read time and is outside the CHECK for that reason.
    -- TestEnumColumnChecksMatchTheirProtoRanges pins the range.
    landmark_kind       INTEGER
        CHECK (landmark_kind IS NULL OR typeof(landmark_kind) = 'integer')
        CHECK (landmark_kind BETWEEN 1 AND 6),
    -- Optional AssembledMessageKind and MessageCompletion ordinals. NULL means
    -- this message is not an assembled one and reports no completion, and the
    -- unspecified 0 is unstorable for the same reason.
    -- completion's range CHECK keeps the enum's contiguous 0..4 numbering
    -- visible while the typeof clause refuses the 0 itself: the zero documents
    -- the numbering, not an admissible stored value.
    -- TestEnumColumnChecksMatchTheirProtoRanges pins both ranges.
    assembled_kind      INTEGER
        CHECK (assembled_kind IS NULL OR typeof(assembled_kind) = 'integer')
        CHECK (assembled_kind BETWEEN 1 AND 3),
    completion          INTEGER
        CHECK (completion IS NULL OR (typeof(completion) = 'integer' AND completion <> 0))
        CHECK (completion BETWEEN 0 AND 4),
    -- A historical write without live effects: the row persists in its
    -- original transcript (its capture owner retired), but no current live
    -- state follows it. The browser receives the same fact through
    -- AgentChatMessage.transcript_only.
    transcript_only     INTEGER NOT NULL DEFAULT 0
        CHECK (typeof(transcript_only) = 'integer'),
    -- 1 for a user message accepted from the input queue; 0 for every other
    -- transcript row. Input-reply queries filter on this column instead of
    -- matching an idempotency_key prefix.
    from_input_queue    INTEGER NOT NULL DEFAULT 0
        CHECK (typeof(from_input_queue) = 'integer' AND from_input_queue IN (0, 1)),
    created_at          DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    UNIQUE(agent_id, seq)
);
-- ListMessageRevisions reads this index without visiting the message BLOBs.
CREATE INDEX idx_messages_revisions ON messages(agent_id, seq, supplemental_revision);
-- Serves related-message lookups in sequence order, with an optional source filter.
-- Keep seq before source so a lookup across sources does not scan the agent's full history.
CREATE INDEX idx_messages_span_id ON messages(agent_id, agent_session_id, span_id, seq, source) WHERE span_id <> '';
-- Covering index for ListLandmarksByAgentID: SQLite serves the
-- (agent_id, ORDER BY seq ASC) scan of landmarks from the index alone.
-- The literal 3 is MESSAGE_COMPLETION_ERROR; TestLandmarkIndexOrdinal pins it.
CREATE INDEX idx_messages_landmark ON messages(agent_id, seq, landmark_kind, completion, created_at)
    WHERE landmark_kind IS NOT NULL OR completion = 3;
-- Serves time-window queries across all agents. TestDigestLandmarkIndexOrdinal pins the predicate.
CREATE INDEX idx_messages_landmark_time
    ON messages(created_at, agent_id, seq, landmark_kind, completion)
    WHERE landmark_kind IS NOT NULL OR completion = 3;
CREATE UNIQUE INDEX idx_messages_idempotency_key
    ON messages(agent_id, agent_session_id, idempotency_key) WHERE idempotency_key <> '';
CREATE INDEX idx_messages_native_turn
    ON messages(agent_id, agent_session_id, native_turn_id, seq) WHERE native_turn_id <> '';
CREATE INDEX idx_messages_native_input
    ON messages(agent_id, agent_session_id, native_input_id, seq) WHERE native_input_id <> '';

-- A native start can follow a prompt and precede acceptance of the input row.
-- Keep the binding independent of either row. A retirement records the local
-- result when no native completion row exists.
CREATE TABLE native_agent_inputs (
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    agent_session_id TEXT NOT NULL CHECK (agent_session_id <> ''),
    native_input_id TEXT NOT NULL CHECK (native_input_id <> ''),
    native_turn_id TEXT NOT NULL DEFAULT '',
    -- The consuming item's ordinal in an authoritative native snapshot.
    reply_after_ordinal INTEGER CHECK (reply_after_ordinal IS NULL OR (reply_after_ordinal > 0 AND native_turn_id <> '')),
    -- AgentInputTurnOutcome ordinal. TestEnumColumnChecksMatchTheirProtoRanges pins the range.
    retired_outcome INTEGER CHECK (retired_outcome IS NULL OR typeof(retired_outcome) = 'integer')
        CHECK (retired_outcome BETWEEN 1 AND 4),
    PRIMARY KEY (agent_id, agent_session_id, native_input_id)
) WITHOUT ROWID;
-- An authoritative native snapshot can order replies differently from the
-- sequence in which their transcript rows reached the Worker.
CREATE TABLE native_agent_reply_turns (
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    agent_session_id TEXT NOT NULL CHECK (agent_session_id <> ''),
    native_turn_id TEXT NOT NULL CHECK (native_turn_id <> ''),
    -- AgentInputTurnOutcome ordinal. Only a native end can finalize this row.
    -- TestEnumColumnChecksMatchTheirProtoRanges pins the range.
    outcome INTEGER NOT NULL CHECK (typeof(outcome) = 'integer') CHECK (outcome BETWEEN 1 AND 3),
    reply_count INTEGER NOT NULL CHECK (reply_count >= 0),
    PRIMARY KEY (agent_id, agent_session_id, native_turn_id)
) WITHOUT ROWID;

CREATE TABLE native_agent_reply_items (
    agent_id TEXT NOT NULL,
    agent_session_id TEXT NOT NULL,
    native_turn_id TEXT NOT NULL,
    ordinal INTEGER NOT NULL CHECK (ordinal > 0),
    -- Preserve the missing ordinal if the native record is later withdrawn.
    message_id TEXT REFERENCES messages(id) ON DELETE SET NULL,
    PRIMARY KEY (agent_id, agent_session_id, native_turn_id, ordinal),
    FOREIGN KEY (agent_id, agent_session_id, native_turn_id)
        REFERENCES native_agent_reply_turns(agent_id, agent_session_id, native_turn_id) ON DELETE CASCADE
) WITHOUT ROWID;
-- One transcript row can belong to several receipt projections. Prevent a
-- duplicate within one projection and index the foreign key for retractions.
CREATE UNIQUE INDEX idx_native_reply_items_message_by_turn
    ON native_agent_reply_items(message_id, agent_id, agent_session_id, native_turn_id);
-- Serves the notification duplicate lookup, which reads only messages whose
-- generated count identifies a journal or corrupt private storage. Partial
-- (only counted rows) so the far-more-numerous ordinary inserts skip it, and
-- a lookup's read cost does not depend on the session's ordinary message
-- count. The aggregate rows this index lists can hold an empty row-level
-- idempotency key on purpose, so idx_messages_idempotency_key cannot find
-- them; this index is the one accessor that may.
CREATE INDEX idx_messages_notification_entries
    ON messages (agent_id, agent_session_id, seq)
    WHERE notification_entry_count <> 0;
CREATE INDEX idx_messages_search_backfill
    ON messages (created_at DESC, seq DESC, id DESC);

-- Record processed native message retractions separately from stored messages.
-- A provider evicting a native message (Claude Code's retracted_message_uuids
-- and supersedes) deletes its stored row, and this receipt keeps the eviction
-- idempotent across a replay or restart: a redelivered frame whose key is
-- retained never reinserts. The receipt lives with the owning agent's stored
-- transcript; reopening copies it under the cloned agent ID in the same
-- transaction as the transcript.
CREATE TABLE agent_message_retractions (
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    agent_session_id TEXT NOT NULL,
    idempotency_key TEXT NOT NULL CHECK (idempotency_key <> ''),
    PRIMARY KEY (agent_id, agent_session_id, idempotency_key)
) WITHOUT ROWID;

-- Record processed native completions separately from stored messages.
-- A failed completion claim can leave its message stored without its effects.
-- Replay then publishes those effects once, after it claims this receipt.
CREATE TABLE agent_turn_ends (
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    agent_session_id TEXT NOT NULL DEFAULT '',
    idempotency_key TEXT NOT NULL CHECK (idempotency_key <> ''),
    PRIMARY KEY (agent_id, agent_session_id, idempotency_key)
) WITHOUT ROWID;

-- The start text of each native session, byte for byte. A resume and a fork send it again.
-- agent_session_id is '' until the provider reports the ID. The row with '' stands for the session
-- that starts now, also when it has no text: then this session knows nothing yet.
CREATE TABLE agent_memory_sessions (
    agent_id         TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    agent_session_id TEXT NOT NULL DEFAULT '',
    start_text       TEXT NOT NULL,
    PRIMARY KEY (agent_id, agent_session_id)
) WITHOUT ROWID;

-- What each native session knows of each memory object: the version of the last block, or the
-- one of the start text when no block had the object. A change ID identifies a version. The
-- object 'memory/settings' stands for the general part of the start text: what the shared
-- memory is, and how to save a fact.
CREATE TABLE agent_memory_objects (
    agent_id         TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    agent_session_id TEXT NOT NULL DEFAULT '',
    object_id        TEXT NOT NULL CHECK (object_id <> ''),
    start_change_id  TEXT CHECK (start_change_id <> ''),
    -- MemoryBlockState ordinal. NULL means that no block had the object.
    block_state      INTEGER CHECK (block_state IS NULL OR typeof(block_state) = 'integer') CHECK (block_state BETWEEN 1 AND 3),
    block_change_id  TEXT CHECK (block_change_id <> ''),
    -- The input that brought the block.
    block_input_id   TEXT NOT NULL DEFAULT '',
    CHECK (start_change_id IS NOT NULL OR block_state IS NOT NULL),
    CHECK ((block_change_id IS NOT NULL) = (block_state IS NOT NULL AND block_state = 1)),
    PRIMARY KEY (agent_id, agent_session_id, object_id)
) WITHOUT ROWID;

-- The session that an agent is in, as the two tables above know it. A session that starts now
-- counts before the stored ID, which still belongs to the one before.
CREATE VIEW agent_memory_present AS
SELECT a.id AS agent_id,
       CAST(CASE
           WHEN EXISTS (SELECT 1 FROM agent_memory_sessions AS s WHERE s.agent_id = a.id AND s.agent_session_id = '') THEN ''
           ELSE COALESCE(NULLIF(a.agent_session_id, ''), NULLIF(a.selected_file_session_id, ''), a.pending_resume_session_id)
       END AS TEXT) AS agent_session_id
FROM agents AS a;

-- A provider reports the ID of a session after its start, and four places store it. What the new
-- session knows then moves to its ID. Without a session that starts now, the program changed the
-- ID by itself, and nobody can say whether the conversation is the same: an extension of Pi can
-- begin an empty one. The process keeps its system prompt, so the new ID gets the start text, and
-- the next input states the rest again.
-- +goose StatementBegin
CREATE TRIGGER trg_agents_memory_session AFTER UPDATE OF agent_session_id ON agents
WHEN NEW.agent_session_id <> '' AND NEW.parent_agent_id IS NULL
BEGIN
    DELETE FROM agent_memory_objects
    WHERE agent_id = NEW.id AND agent_session_id = NEW.agent_session_id
      AND EXISTS (SELECT 1 FROM agent_memory_sessions AS s WHERE s.agent_id = NEW.id AND s.agent_session_id = '');
    DELETE FROM agent_memory_sessions
    WHERE agent_id = NEW.id AND agent_session_id = NEW.agent_session_id
      AND EXISTS (SELECT 1 FROM agent_memory_sessions AS s WHERE s.agent_id = NEW.id AND s.agent_session_id = '');
    UPDATE agent_memory_objects SET agent_session_id = NEW.agent_session_id
    WHERE agent_id = NEW.id AND agent_session_id = '';
    INSERT INTO agent_memory_objects (agent_id, agent_session_id, object_id, start_change_id, block_state, block_change_id, block_input_id)
    SELECT o.agent_id, NEW.agent_session_id, o.object_id, o.start_change_id, NULL, NULL, ''
    FROM agent_memory_objects AS o
    WHERE o.agent_id = NEW.id AND o.agent_session_id <> '' AND o.start_change_id IS NOT NULL
      AND o.agent_session_id = COALESCE(NULLIF(OLD.agent_session_id, ''), NULLIF(OLD.selected_file_session_id, ''), OLD.pending_resume_session_id)
      AND NOT EXISTS (SELECT 1 FROM agent_memory_sessions AS s WHERE s.agent_id = NEW.id AND s.agent_session_id IN ('', NEW.agent_session_id));
    INSERT INTO agent_memory_sessions (agent_id, agent_session_id, start_text)
    SELECT s.agent_id, NEW.agent_session_id, s.start_text
    FROM agent_memory_sessions AS s
    WHERE s.agent_id = NEW.id AND s.agent_session_id <> ''
      AND s.agent_session_id = COALESCE(NULLIF(OLD.agent_session_id, ''), NULLIF(OLD.selected_file_session_id, ''), OLD.pending_resume_session_id)
      AND NOT EXISTS (SELECT 1 FROM agent_memory_sessions AS n WHERE n.agent_id = NEW.id AND n.agent_session_id IN ('', NEW.agent_session_id));
    UPDATE agent_memory_sessions SET agent_session_id = NEW.agent_session_id
    WHERE agent_id = NEW.id AND agent_session_id = '';
END;
-- +goose StatementEnd

-- Durable conversational input. The state row exists even when the queue is
-- empty, which keeps a manual pause until the user resumes the queue.
CREATE TABLE agent_input_queue_state (
    agent_id        TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    revision        INTEGER NOT NULL DEFAULT 0 CHECK (revision >= 0),
    -- Optional AgentInputQueuePauseReason ordinal. NULL means no pause reason.
    -- TestEnumColumnChecksMatchTheirProtoRanges checks the positive range.
    pause_reason    INTEGER CHECK (pause_reason IS NULL OR typeof(pause_reason) = 'integer') CHECK (pause_reason BETWEEN 1 AND 9),
    -- Which cause created the pause that still holds. Only that cause may lift
    -- it: an archive resume, or the end of a planned restart, matches its own
    -- owner and leaves a pause that a later crash or the user created. A new
    -- pause records its cause as the owner. pauseAndEndTurn keeps an existing
    -- pause's owner, except that it takes over a pause a planned restart owns.
    -- See pauseOwner* in inputqueue/model.go for the values.
    -- Optional AgentInputQueuePauseOwner ordinal. NULL means no pause owner.
    -- TestEnumColumnChecksMatchTheirProtoRanges checks the positive range.
    pause_owner     INTEGER CHECK (pause_owner IS NULL OR typeof(pause_owner) = 'integer') CHECK (pause_owner BETWEEN 1 AND 7),
    -- Backoff for the next AUTO_RETRY_SERVER_ERROR schedule. Durable state,
    -- not item state: an accepted retry leaves the queue, so item-local
    -- backoff would reset after every attempt. Doubles per consecutive
    -- server-error retry and resets on success, cancellation, deletion, or
    -- runtime cleanup.
    auto_retry_server_error_delay_ms INTEGER NOT NULL DEFAULT 10000
        CHECK (auto_retry_server_error_delay_ms BETWEEN 10000 AND 180000),
    active_turn     INTEGER NOT NULL DEFAULT 0 CHECK (active_turn IN (0, 1)),
    updated_at      DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    -- The queue is paused exactly when pause_reason is not NULL, and a pause
    -- always has an owner.
    CHECK ((pause_reason IS NULL) = (pause_owner IS NULL))
);

CREATE TABLE agent_input_queue_items (
    id              TEXT PRIMARY KEY,
    agent_id        TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    order_index     INTEGER NOT NULL CHECK (order_index > 0),
    -- AgentInputKind ordinal. TestEnumColumnChecksMatchTheirProtoRanges pins the range.
    kind            INTEGER NOT NULL CHECK (typeof(kind) = 'integer') CHECK (kind BETWEEN 1 AND 10),
    -- The agent tab that sent an AGENT_MESSAGE, which the Worker stamps from
    -- the caller's control token, or from the sender that a sibling Worker
    -- states for a call that it relays. Empty for every other kind. The
    -- provider is an AgentProvider ordinal, NULL exactly when the tab id is
    -- empty. The provider is a copy, kept because the sender's row can be
    -- purged while the message waits, and the row of a sender on a sibling
    -- Worker is never here. TestAgentProviderColumnChecksMatchProto checks the
    -- sender_provider list.
    sender_tab_id   TEXT NOT NULL DEFAULT '',
    sender_provider INTEGER
        CHECK (sender_provider IS NULL OR typeof(sender_provider) = 'integer')
        CHECK (sender_provider IN (1, 2, 4, 6, 8, 10, 13, 14, 15, 16, 24, 27, 28, 30, 31)),
    text            TEXT NOT NULL DEFAULT '',
    -- The MemoryBlock of the last delivery, or NULL when it sent none. The acceptance records it.
    memory_block    BLOB CHECK (memory_block IS NULL OR typeof(memory_block) = 'blob'),
    target_mode     TEXT NOT NULL DEFAULT '',
    prepare_context INTEGER NOT NULL DEFAULT 0 CHECK (prepare_context IN (0, 1)),
    reclassify_on_edit INTEGER NOT NULL DEFAULT 0 CHECK (reclassify_on_edit IN (0, 1)),
    -- Canonical send-not-before instant. NULL means immediate; a past value is
    -- immediate at read time. The Worker derives priority from this column and
    -- its own clock, never from order_index.
    scheduled_at    DATETIME,
    -- The provider source bytes an automatic retry carries into the accepted
    -- transcript's supplemental content. Empty for ordinary input.
    source_payload  BLOB NOT NULL DEFAULT X'',
    -- The idempotency key of the request that queued the input, which the
    -- Worker computes once, when it inserts the row (inputIdempotencyKey in
    -- inputqueue). An edit keeps
    -- it, so a retry of that request still matches the input after someone
    -- edited it, and the transcript row of the accepted input takes it over.
    -- It has no default, so an insert that forgets it fails.
    idempotency_key TEXT NOT NULL CHECK (idempotency_key <> ''),
    -- AgentInputState ordinal. TestEnumColumnChecksMatchTheirProtoRanges pins the range.
    state           INTEGER NOT NULL DEFAULT 1 CHECK (typeof(state) = 'integer') CHECK (state BETWEEN 1 AND 5),
    error           TEXT NOT NULL DEFAULT '',
    version         INTEGER NOT NULL DEFAULT 1 CHECK (version > 0),
    -- A steer that waits for an echo records the identity of its dispatch.
    steer_attempt_id TEXT NOT NULL DEFAULT '',
    -- The calling agent tab that queued a CLEAR_CONTEXT (2) or COMPACT_CONTEXT (3)
    -- command, so Automation run cleanup removes only the ended run's own commands
    -- without exposing a sender on non-message items.
    origin_tab_id   TEXT NOT NULL DEFAULT '',
    created_at      DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at      DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    -- An item has a sender exactly when it is an agent message, so no writer
    -- can store an agent message that identifies nobody, or a sender on an input
    -- that the user wrote. The literal 9 is AGENT_INPUT_KIND_AGENT_MESSAGE;
    -- a CHECK cannot bind a parameter, and TestAgentMessageSenderTieCheck pins
    -- the ordinal.
    CHECK ((kind = 9) = (sender_tab_id <> '')),
    CHECK ((sender_tab_id = '') = (sender_provider IS NULL)),
    CHECK (origin_tab_id = '' OR kind IN (2, 3))
);
-- The order of the inputs that the queue holds.
CREATE UNIQUE INDEX idx_agent_input_queue_order
    ON agent_input_queue_items(agent_id, order_index);
-- One pending automatic retry per kind and agent. The literals are ordinals:
-- 1 is AGENT_INPUT_STATE_QUEUED, 5 is AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT
-- and 8 is AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR. SQLite forbids a bound
-- parameter in the WHERE clause of a partial index, so the ordinals are
-- spelled here and pinned by TestAutoRetryPartialIndexOrdinals. A row that
-- returns to QUEUED first removes the newer pending row of its kind
-- (absorbQueuedAutoRetry and dropQueuedAutoRetry in inputqueue/store.go).
CREATE UNIQUE INDEX idx_agent_input_queue_one_auto_retry_kind
    ON agent_input_queue_items(agent_id, kind)
    WHERE state = 1 AND kind IN (5, 8);
CREATE INDEX idx_agent_input_queue_pending
    ON agent_input_queue_items(agent_id, order_index, state);

-- Tombstones for inputs removed from the queue before delivery (Store.Delete).
-- Keeping removed request receipts in a dedicated table lets live queue reads
-- and writes operate on agent_input_queue_items without filtering tombstones,
-- while a retry of EnqueueAgentInput with the same input id still finds the
-- receipt until PurgeRemoved deletes it after RemovedInputRetention.
CREATE TABLE agent_input_queue_removed (
    id              TEXT PRIMARY KEY,
    agent_id        TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    idempotency_key TEXT NOT NULL CHECK (idempotency_key <> ''),
    removed_at      DATETIME NOT NULL
);
-- Serves Store.PurgeRemoved in inputqueue/removal.go.
CREATE INDEX idx_agent_input_queue_removed
    ON agent_input_queue_removed(removed_at);

CREATE TABLE agent_input_queue_attachments (
    item_id     TEXT NOT NULL REFERENCES agent_input_queue_items(id) ON DELETE CASCADE,
    position    INTEGER NOT NULL CHECK (position >= 0),
    filename    TEXT NOT NULL,
    mime_type   TEXT NOT NULL,
    data        BLOB NOT NULL,
    -- Derived from data, so no writer can supply a size that disagrees with it.
    -- NOT NULL stands before GENERATED for the reason that
    -- messages.notification_entry_count gives.
    size        INTEGER NOT NULL GENERATED ALWAYS AS (length(data)) STORED,
    PRIMARY KEY (item_id, position)
);
CREATE INDEX idx_agent_input_queue_attachment_sizes
    ON agent_input_queue_attachments(item_id, size);

-- Advance agents.message_seq_hwm whenever a message is assigned a seq -- a fresh
-- insert (CreateMessage) or a notification reseq that moves a row to the tail
-- (UpdateNotificationThread). Guarded (message_seq_hwm < NEW.seq) so it can only
-- ever raise the mark, never lower it, and so a no-op write is cheap.
-- +goose StatementBegin
CREATE TRIGGER trg_messages_seq_hwm_insert AFTER INSERT ON messages
BEGIN
    UPDATE agents SET message_seq_hwm = NEW.seq
    WHERE id = NEW.agent_id AND message_seq_hwm < NEW.seq;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER trg_messages_seq_hwm_update AFTER UPDATE OF seq ON messages
BEGIN
    UPDATE agents SET message_seq_hwm = NEW.seq
    WHERE id = NEW.agent_id AND message_seq_hwm < NEW.seq;
END;
-- +goose StatementEnd

-- Pending non-blocking control requests (blocking requests live in memory).
CREATE TABLE control_requests (
    agent_id    TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    agent_session_id TEXT NOT NULL DEFAULT '',
    request_id  TEXT NOT NULL,
    payload     BLOB NOT NULL,
    source_seq  INTEGER NOT NULL DEFAULT 0 CHECK (source_seq >= 0),
    span_id     TEXT NOT NULL DEFAULT '',
    -- Each request instance has a claim token. Identical pending announcements keep the token.
    -- A changed payload or a new request after deletion gets a fresh token.
    -- The frontend echoes the token so the worker can deduplicate answers per instance.
    claim_token TEXT NOT NULL DEFAULT '',
    created_at  DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (agent_id, request_id)
);

-- One ledger owns delivery state for every durable control operation.
-- ControlDeliveryKind and ControlDeliveryState supply the ordinals below.
-- enum_column_numbering_test.go checks both ranges and the payload kind constants.
CREATE TABLE control_deliveries (
    id TEXT PRIMARY KEY NOT NULL CHECK (id <> ''),
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    kind INTEGER NOT NULL CHECK (typeof(kind) = 'integer') CHECK (kind BETWEEN 1 AND 2),
    operation_id TEXT NOT NULL CHECK (operation_id <> ''),
    instance_id TEXT NOT NULL,
    state INTEGER NOT NULL CHECK (typeof(state) = 'integer') CHECK (state BETWEEN 1 AND 4),
    UNIQUE (agent_id, kind, operation_id, instance_id),
    UNIQUE (id, kind)
);

-- Retained request and answer data supports recovery after the native request disappears.
CREATE TABLE control_response_payloads (
    delivery_id TEXT PRIMARY KEY NOT NULL,
    -- Only CONTROL_RESPONSE payloads belong here. The composite foreign key enforces that relation.
    kind INTEGER NOT NULL DEFAULT 1 CHECK (kind = 1),
    request_payload BLOB NOT NULL DEFAULT X'',
    response_content BLOB NOT NULL DEFAULT X'',
    resolved_content BLOB NOT NULL DEFAULT X'',
    plan_approval_settings BLOB NOT NULL DEFAULT X'',
    execution_session_id TEXT NOT NULL DEFAULT '',
    source_seq INTEGER NOT NULL DEFAULT 0 CHECK (source_seq >= 0),
    -- Reserved transcript sequence and snapshotted span_lines captured atomically
    -- before provider delivery when the answer writes a transcript row.
    -- reserved_seq = 0 means no transcript row was pre-reserved.
    reserved_seq INTEGER NOT NULL DEFAULT 0 CHECK (reserved_seq >= 0),
    span_lines TEXT NOT NULL DEFAULT '[]' CHECK (span_lines <> ''),
    -- The input that finalization queues after the answer: its text, and its
    -- AgentInputKind ordinal. 0 means "no follow-up input" -- a real state, like
    -- agents.goal_status -- and the tie CHECK makes it hold exactly when the text is
    -- empty, so a forgotten kind write still fails. Only the two kinds that an
    -- answer queues are admitted. enum_column_numbering_test.go pins both CHECKs.
    follow_up TEXT NOT NULL DEFAULT '',
    follow_up_kind INTEGER NOT NULL DEFAULT 0
        CHECK (typeof(follow_up_kind) = 'integer') CHECK (follow_up_kind IN (0, 6, 7)),
    -- Position of this answer when multiple non-blocking question responses share one input_id.
    follow_up_order INTEGER NOT NULL DEFAULT 0 CHECK (follow_up_order >= 0),
    -- The non_blocking value of the request that this answer is for, kept so a
    -- response replayed after its request row is gone keeps its presentation.
    non_blocking INTEGER NOT NULL DEFAULT 0 CHECK (non_blocking IN (0, 1)),
    agent_session_id TEXT NOT NULL DEFAULT '',
    input_id TEXT NOT NULL DEFAULT '',
    -- The neutral decision that the answer carried, a ControlDecision in its
    -- protobuf binary form, or empty for an answer that the Worker recorded
    -- without one. The answer's transcript row states it, so one display reads
    -- the decision instead of the provider's answer bytes.
    decision BLOB NOT NULL DEFAULT X'',
    -- 1 when LeapMux answered in place of the user (automatic_answer.go). The answer's
    -- transcript row states it, and no list shows such an answer as one of the user.
    by_leapmux INTEGER NOT NULL DEFAULT 0 CHECK (by_leapmux IN (0, 1)),
    -- The neutral prompt that the user saw when answering, a ControlPrompt in its
    -- protobuf binary form, snapshotted at claim time so in-flight message enrichment
    -- cannot alter the archived transcript prompt.
    prompt BLOB NOT NULL DEFAULT X'',
    -- The client that gave the answer, or empty for a client that states no ID. Only a client
    -- with an ID can find its own answer again (AnswerControlResponse.answered_before).
    client_id TEXT NOT NULL DEFAULT '',
    FOREIGN KEY (delivery_id, kind) REFERENCES control_deliveries(id, kind) ON DELETE CASCADE,
    CHECK ((follow_up_kind = 0) = (follow_up = '')),
    CHECK (reserved_seq > 0 OR span_lines = '[]')
);
CREATE INDEX idx_control_response_input ON control_response_payloads(input_id)
WHERE input_id <> '';

-- A review can outlive its transcript row. Only the delivery owns this payload.
CREATE TABLE auto_review_approval_payloads (
    delivery_id TEXT PRIMARY KEY NOT NULL,
    -- Only AUTO_REVIEW_APPROVAL payloads belong here.
    kind INTEGER NOT NULL DEFAULT 2 CHECK (kind = 2),
    message_id TEXT NOT NULL CHECK (message_id <> ''),
    FOREIGN KEY (delivery_id, kind) REFERENCES control_deliveries(id, kind) ON DELETE CASCADE
);

-- Read models join operation data to its single delivery state.
-- agent_provider is the answering agent's: an agent never changes provider, so
-- the payload stores no copy of it.
CREATE VIEW control_response_answers AS
SELECT d.id AS delivery_id, d.agent_id, d.operation_id AS request_id,
    d.instance_id AS claim_token, d.state, p.request_payload, p.response_content,
    p.resolved_content, p.plan_approval_settings, p.execution_session_id,
    p.source_seq, p.reserved_seq, p.span_lines, p.follow_up, p.follow_up_kind,
    p.follow_up_order, p.agent_session_id, a.agent_provider, p.input_id, p.non_blocking, p.decision, p.by_leapmux, p.client_id, p.prompt
FROM control_deliveries d
JOIN control_response_payloads p ON p.delivery_id = d.id
JOIN agents a ON a.id = d.agent_id;

CREATE VIEW auto_review_approvals AS
SELECT d.id AS delivery_id, d.agent_id, d.instance_id AS agent_session_id,
    d.operation_id AS review_id, p.message_id, d.state
FROM control_deliveries d JOIN auto_review_approval_payloads p ON p.delivery_id = d.id;

-- Worktrees created by LeapMux (for lifecycle tracking)
CREATE TABLE worktrees (
    id              TEXT PRIMARY KEY,
    worktree_path   TEXT NOT NULL,
    repo_root       TEXT NOT NULL,
    repo_git_dir    TEXT NOT NULL CHECK (repo_git_dir <> ''),
    branch_name     TEXT NOT NULL,
    created_at      DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    deleted_at      DATETIME
);
CREATE UNIQUE INDEX idx_worktrees_path ON worktrees(worktree_path) WHERE deleted_at IS NULL;
CREATE INDEX idx_worktrees_deleted_at ON worktrees(deleted_at) WHERE deleted_at IS NOT NULL;

-- Terminals. No workspace_id, for the same reason as agents above.
CREATE TABLE terminals (
    id            TEXT PRIMARY KEY,
    working_dir   TEXT NOT NULL DEFAULT '',
    shell_start_dir TEXT NOT NULL DEFAULT '',
    shell         TEXT NOT NULL DEFAULT '',
    title         TEXT NOT NULL DEFAULT '',
    cols          INTEGER NOT NULL DEFAULT 80,
    rows          INTEGER NOT NULL DEFAULT 25,
    screen        BLOB NOT NULL DEFAULT x'',
    startup_error TEXT NOT NULL DEFAULT '',
    workspace_archived INTEGER NOT NULL DEFAULT 0,
    -- The scratch folder that the terminal started in; '' for every other folder.
    scratch_id    TEXT NOT NULL DEFAULT '',
    -- The agents that opened this terminal; see agents.opened_by_agents.
    opened_by_agents TEXT NOT NULL DEFAULT '[]'
        CHECK (json_valid(opened_by_agents) AND json_type(opened_by_agents) = 'array'),
    opened_by_run BLOB, -- See agents.opened_by_run.
    created_at    DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    closed_at     DATETIME
);
CREATE INDEX idx_terminals_closed_at ON terminals(closed_at) WHERE closed_at IS NOT NULL;
-- Serves the terminals branch of tab_locations, which the quake reference count
-- reads on every terminal close and every reconcile pass. Without this partial
-- index, the query scanned every closed row's 100KB screen blob.
CREATE INDEX idx_terminals_open_working_dir ON terminals(working_dir) WHERE closed_at IS NULL;

-- Links associate tabs with tracked worktrees.
-- FILE and IMAGE tab IDs are unique only within an owner. The key must include user_id.
-- Otherwise, a second owner's link can collide with the first owner's link and remain absent.
-- Process tabs use an empty owner because agents and terminals use ID-only primary keys.
-- Every tab-keyed lookup and deletion matches the complete stored identity.
CREATE TABLE worktree_tabs (
    worktree_id  TEXT NOT NULL REFERENCES worktrees(id) ON DELETE CASCADE,
    tab_type     INTEGER NOT NULL,
    tab_id       TEXT NOT NULL,
    user_id      TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (worktree_id, tab_type, tab_id, user_id)
);
-- Covers the by-tab lookups, which all bind (tab_type, tab_id, user_id).
CREATE INDEX idx_worktree_tabs_tab ON worktree_tabs(tab_type, tab_id, user_id);

-- Derive link liveness from the shared live-tab view.
-- Match the tab kind and owner as well as its ID. Payload IDs can equal process IDs.
-- Closed process rows and absent payload rows produce dead links.
-- Cleanup removes only dead links and preserves every Git directory and branch.
CREATE VIEW worktree_tab_liveness AS
SELECT
    t.worktree_id AS worktree_id,
    t.tab_type AS tab_type,
    t.tab_id AS tab_id,
    t.user_id AS user_id,
    CASE WHEN
        EXISTS (SELECT 1 FROM tab_locations l
                WHERE l.tab_type = t.tab_type AND l.tab_id = t.tab_id AND l.user_id = t.user_id)
    THEN 1 ELSE 0 END AS is_live
FROM worktree_tabs t;

-- Tab payloads kept E2EE on the worker: everything a FILE, IMAGE, ARTIFACT,
-- ARTIFACTS, or BROWSER tab needs to resolve WHAT IT SHOWS. The hub never sees these
-- rows; clients fetch them over WatchWorkerPrivateEvents and GetTabPayload.
-- tab_id is unique within a user but not across users, so the primary key
-- includes user_id.
--
-- user_id therefore stays while workspace_id goes: it is an ID-UNIQUENESS
-- requirement, not a tenancy one (see worktree_tab_liveness above).
--
-- One table for all payload tab kinds. A FILE tab's path, an IMAGE tab's
-- message reference, an ARTIFACT viewer's revision pin, an ARTIFACTS library
-- tab, and a BROWSER tab's URL are the same class of secret, they are written,
-- replayed, read and deleted at the same points in a tab's life, and shared
-- payload readers treat their storage lifecycle uniformly. A separate table per
-- kind would have to restate each of those and could then disagree with this one.
CREATE TABLE worker_tab_payloads (
    -- CHECK (user_id <> ''): the worker's database has no users table, so the
    -- hub's REFERENCES users(id) floor cannot reach here. TabPayloadStore
    -- refuses a blank owner in Go, but a blank row that got in any other way
    -- would be permanently unclearable -- Get/RevokeRow both refuse an
    -- unminted owner, and the reconciler's scope check skips it -- while
    -- worktree_tab_liveness's payload branch (which matches p.user_id = t.user_id
    -- and relies on '' never matching a real payload row) would start reading
    -- agent/terminal links as live and leak their worktrees.
    user_id      TEXT NOT NULL CHECK (user_id <> ''),
    tab_id       TEXT NOT NULL,
    -- TabType of the tab this payload belongs to: 3 = FILE, 4 = IMAGE,
    -- 5 = ARTIFACT, 6 = ARTIFACTS, 7 = BROWSER, 8 = USAGE, 9 = ARTIFACT_GROUP,
    -- 10 = SIDE_CHATS, 11 = MEMORY, 12 = AUTOMATION, 13 = PREVIOUS_ATTEMPT,
    -- 14 = OVERVIEW, 15 = SEARCH, 16 = COMPUTER.
    -- TestWorkerTabPayloadTypesMatchThePayloadKinds pins the set to the kinds
    -- of TabPayload's oneof. Stored rather than derived from the payload so
    -- tab_locations can project it without decoding a blob, and so a row whose
    -- payload the running binary cannot parse still reports which kind of tab
    -- it is.
    --
    -- The CHECK is the floor the Go enum cannot supply, and it is the same
    -- defence the user_id CHECK above states. Readers cast this column straight
    -- to leapmuxv1.TabType, and two of them -- orphan_reconciler's
    -- newOwnedTabKey and bootstrap's payload-tab filter -- have no default
    -- case, so an out-of-range row would be keyed against nothing in the hub's
    -- tab list and reaped as an orphan.
    tab_type     INTEGER NOT NULL CHECK (typeof(tab_type) = 'integer') CHECK (tab_type BETWEEN 3 AND 16),
    -- The serialized leapmux.v1.TabPayload. Opaque here on purpose: the shared
    -- columns beside it are exactly what shared code reads, and the kind-
    -- specific half belongs to the kind. Adding a payload kind is a proto
    -- change plus the tab_type CHECK above, and no other schema change.
    payload      BLOB NOT NULL,
    -- Only FILE and BROWSER tabs store their Git working directory here so
    -- tab_locations can read it without decoding the payload. A FILE tab uses
    -- the originating directory or defaults to the directory of the file.
    working_dir  TEXT NOT NULL DEFAULT '',
    -- Archived tabs do not count toward the lifetime of a quake terminal.
    workspace_archived INTEGER NOT NULL DEFAULT 0,
    created_at   DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    PRIMARY KEY (user_id, tab_id)
);

-- A strict single-parent tree. A root group has depth 0, an empty relative_path,
-- and its own ID in root_group_id. Only a root group owns the library retention
-- of its tree, so a grouped row always stores retained_in_library = 0.
CREATE TABLE artifact_groups (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    owner_user_id TEXT NOT NULL CHECK (owner_user_id <> ''),
    parent_group_id TEXT REFERENCES artifact_groups(id) ON DELETE CASCADE,
    root_group_id TEXT NOT NULL CHECK (root_group_id <> ''),
    depth INTEGER NOT NULL DEFAULT 0 CHECK (typeof(depth) = 'integer') CHECK (depth BETWEEN 0 AND 8),
    relative_path TEXT NOT NULL DEFAULT '' CHECK (length(relative_path) <= 512),
    sort_order INTEGER NOT NULL DEFAULT 0 CHECK (typeof(sort_order) = 'integer') CHECK (sort_order >= 0),
    author_agent_id TEXT NOT NULL DEFAULT '',
    author_terminal_id TEXT NOT NULL DEFAULT '',
    working_dir TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 160),
    summary TEXT NOT NULL DEFAULT '' CHECK (length(summary) <= 2000),
    retained_in_library INTEGER NOT NULL DEFAULT 0 CHECK (typeof(retained_in_library) = 'integer') CHECK (retained_in_library IN (0, 1)),
    hidden_from_library_at DATETIME,
    updated_at DATETIME NOT NULL,
    created_at DATETIME NOT NULL,
    CHECK ((parent_group_id IS NULL AND depth = 0 AND root_group_id = id AND relative_path = '')
        OR (parent_group_id IS NOT NULL AND depth >= 1 AND root_group_id <> id AND relative_path <> '')),
    CHECK (parent_group_id IS NULL OR retained_in_library = 0),
    UNIQUE (root_group_id, relative_path)
);
CREATE INDEX idx_artifact_groups_owner_root_hidden
    ON artifact_groups(owner_user_id, hidden_from_library_at, updated_at DESC, id DESC)
    WHERE parent_group_id IS NULL;
CREATE INDEX idx_artifact_groups_owner_root_updated
    ON artifact_groups(owner_user_id, updated_at DESC, id DESC)
    WHERE parent_group_id IS NULL;
CREATE INDEX idx_artifact_groups_owner_updated_id
    ON artifact_groups(owner_user_id, updated_at DESC, id DESC);
CREATE INDEX idx_artifact_groups_parent
    ON artifact_groups(parent_group_id, sort_order, title, id);
CREATE INDEX idx_artifact_groups_root
    ON artifact_groups(root_group_id, depth, sort_order, id);
CREATE INDEX idx_artifact_groups_root_hidden
    ON artifact_groups(root_group_id, depth)
    WHERE hidden_from_library_at IS NOT NULL;

CREATE TABLE artifact_families (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    owner_user_id TEXT NOT NULL CHECK (owner_user_id <> ''),
    author_agent_id TEXT NOT NULL DEFAULT '',
    author_terminal_id TEXT NOT NULL DEFAULT '',
    source_path TEXT NOT NULL DEFAULT '',
    working_dir TEXT NOT NULL DEFAULT '',
    retained_in_library INTEGER NOT NULL DEFAULT 0 CHECK (typeof(retained_in_library) = 'integer') CHECK (retained_in_library IN (0, 1)),
    derived_from_revision_id TEXT NOT NULL DEFAULT '',
    hidden_from_library_at DATETIME,
    latest_revision_id TEXT NOT NULL DEFAULT '',
    latest_revision_created_at DATETIME NOT NULL,
    revision_count INTEGER NOT NULL DEFAULT 0 CHECK (typeof(revision_count) = 'integer') CHECK (revision_count >= 0),
    parent_group_id TEXT REFERENCES artifact_groups(id) ON DELETE CASCADE,
    root_group_id TEXT NOT NULL DEFAULT '',
    group_relative_path TEXT NOT NULL DEFAULT '' CHECK (length(group_relative_path) <= 512),
    group_sort_order INTEGER NOT NULL DEFAULT 0 CHECK (typeof(group_sort_order) = 'integer') CHECK (group_sort_order >= 0),
    created_at DATETIME NOT NULL,
    CHECK ((parent_group_id IS NULL AND root_group_id = '' AND group_relative_path = '')
        OR (parent_group_id IS NOT NULL AND root_group_id <> '' AND group_relative_path <> '')),
    CHECK (parent_group_id IS NULL OR retained_in_library = 0)
);
CREATE INDEX idx_artifact_families_parent_group
    ON artifact_families(parent_group_id, group_sort_order, id)
    WHERE parent_group_id IS NOT NULL;
CREATE UNIQUE INDEX idx_artifact_families_root_group_path
    ON artifact_families(root_group_id, group_relative_path)
    WHERE parent_group_id IS NOT NULL;
CREATE INDEX idx_artifact_families_owner_hidden
    ON artifact_families(owner_user_id, hidden_from_library_at, latest_revision_created_at DESC, id DESC);
CREATE INDEX idx_artifact_families_owner_latest
    ON artifact_families(owner_user_id, latest_revision_created_at DESC, id DESC);
CREATE INDEX idx_artifact_families_owner_top_latest
    ON artifact_families(owner_user_id, latest_revision_created_at DESC, id DESC)
    WHERE parent_group_id IS NULL;
CREATE INDEX idx_artifact_families_owner_source_path
    ON artifact_families(owner_user_id, source_path) WHERE source_path <> '';

CREATE TABLE artifact_snapshots (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    kind INTEGER NOT NULL CHECK (typeof(kind) = 'integer') CHECK (kind BETWEEN 1 AND 12),
    schema_version INTEGER NOT NULL CHECK (typeof(schema_version) = 'integer') CHECK (schema_version = 1),
    media_type TEXT NOT NULL CHECK (length(media_type) BETWEEN 1 AND 127),
    file_name TEXT NOT NULL DEFAULT '' CHECK (length(file_name) <= 255),
    source BLOB NOT NULL CHECK (length(source) BETWEEN 1 AND 10485760),
    -- ArtifactKind MERMAID through TABLE may hold a separately encoded Markdown preview.
    markdown_preview BLOB,
    markdown_preview_compression INTEGER NOT NULL DEFAULT 1
        CHECK (typeof(markdown_preview_compression) = 'integer') CHECK (markdown_preview_compression BETWEEN 1 AND 2),
    markdown_preview_size INTEGER NOT NULL DEFAULT 0
        CHECK (typeof(markdown_preview_size) = 'integer') CHECK (markdown_preview_size BETWEEN 0 AND 10485760),
    content_compression INTEGER NOT NULL CHECK (typeof(content_compression) = 'integer') CHECK (content_compression BETWEEN 1 AND 2),
    uncompressed_size INTEGER NOT NULL CHECK (typeof(uncompressed_size) = 'integer') CHECK (uncompressed_size BETWEEN 1 AND 10485760),
    CHECK ((content_compression = 1 AND length(source) = uncompressed_size)
        OR (content_compression = 2 AND length(source) < uncompressed_size)),
    CHECK ((markdown_preview IS NULL AND markdown_preview_compression = 1 AND markdown_preview_size = 0)
        OR (kind BETWEEN 2 AND 4 AND typeof(markdown_preview) = 'blob' AND length(markdown_preview) > 0
            AND ((markdown_preview_compression = 1 AND length(markdown_preview) = markdown_preview_size)
                OR (markdown_preview_compression = 2 AND length(markdown_preview) < markdown_preview_size))))
);

CREATE TABLE artifact_snapshot_provenance (
    snapshot_id TEXT PRIMARY KEY REFERENCES artifact_snapshots(id) ON DELETE CASCADE,
    -- ArtifactBrowserCaptureKind ordinal; guarded by enum_column_numbering_test.go.
    capture_kind INTEGER NOT NULL CHECK (typeof(capture_kind) = 'integer') CHECK (capture_kind BETWEEN 1 AND 7),
    browser_tab_id TEXT NOT NULL DEFAULT '' CHECK (length(browser_tab_id) <= 128),
    page_id TEXT NOT NULL DEFAULT '' CHECK (length(page_id) <= 64),
    sanitized_url TEXT NOT NULL DEFAULT '' CHECK (length(sanitized_url) <= 2048),
    page_title TEXT NOT NULL DEFAULT '' CHECK (length(page_title) <= 256),
    viewport_width INTEGER NOT NULL DEFAULT 0 CHECK (typeof(viewport_width) = 'integer') CHECK (viewport_width >= 0),
    viewport_height INTEGER NOT NULL DEFAULT 0 CHECK (typeof(viewport_height) = 'integer') CHECK (viewport_height >= 0),
    element_label TEXT NOT NULL DEFAULT '' CHECK (length(element_label) <= 256),
    captured_at_unix_ms INTEGER NOT NULL DEFAULT 0 CHECK (typeof(captured_at_unix_ms) = 'integer') CHECK (captured_at_unix_ms >= 0),
    image_width INTEGER NOT NULL DEFAULT 0 CHECK (typeof(image_width) = 'integer') CHECK (image_width >= 0),
    image_height INTEGER NOT NULL DEFAULT 0 CHECK (typeof(image_height) = 'integer') CHECK (image_height >= 0)
);

CREATE TABLE artifact_snapshot_computer_provenance (
    snapshot_id TEXT PRIMARY KEY REFERENCES artifact_snapshots(id) ON DELETE CASCADE,
    -- ArtifactComputerCaptureKind ordinal; guarded by enum_column_numbering_test.go.
    capture_kind INTEGER NOT NULL CHECK (typeof(capture_kind) = 'integer') CHECK (capture_kind BETWEEN 1 AND 4),
    computer_tab_id TEXT NOT NULL DEFAULT '' CHECK (length(computer_tab_id) <= 128),
    display_id TEXT NOT NULL DEFAULT '' CHECK (length(display_id) <= 64),
    app_name TEXT NOT NULL DEFAULT '' CHECK (length(app_name) <= 128),
    window_title TEXT NOT NULL DEFAULT '' CHECK (length(window_title) <= 256),
    element_label TEXT NOT NULL DEFAULT '' CHECK (length(element_label) <= 256),
    captured_at_unix_ms INTEGER NOT NULL DEFAULT 0 CHECK (typeof(captured_at_unix_ms) = 'integer') CHECK (captured_at_unix_ms >= 0),
    image_width INTEGER NOT NULL DEFAULT 0 CHECK (typeof(image_width) = 'integer') CHECK (image_width >= 0),
    image_height INTEGER NOT NULL DEFAULT 0 CHECK (typeof(image_height) = 'integer') CHECK (image_height >= 0)
);

CREATE TABLE artifact_revisions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    artifact_id TEXT NOT NULL REFERENCES artifact_families(id) ON DELETE CASCADE,
    ordinal INTEGER NOT NULL CHECK (typeof(ordinal) = 'integer') CHECK (ordinal >= 1),
    snapshot_id TEXT NOT NULL REFERENCES artifact_snapshots(id),
    title TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 160),
    summary TEXT NOT NULL DEFAULT '' CHECK (length(summary) <= 2000),
    -- The origin of this revision. Any tab of the owner can revise an artifact,
    -- so the origin can differ from the one of artifact_families. Two empty
    -- author columns mean that the owner wrote the revision directly.
    author_agent_id TEXT NOT NULL DEFAULT '',
    author_terminal_id TEXT NOT NULL DEFAULT '',
    working_dir TEXT NOT NULL DEFAULT '',
    source_path TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL,
    UNIQUE (artifact_id, ordinal)
);
CREATE INDEX idx_artifact_revision_snapshot ON artifact_revisions(snapshot_id);
CREATE INDEX idx_artifact_revisions_search_backfill
    ON artifact_revisions(created_at DESC, id DESC);

-- Keep artifact_families' denormalized head summary synchronized with revisions
-- so ListArtifactFamilies uses index-backed keyset pagination with no temp sort.
-- A new revision also moves updated_at of every group that contains the artifact.
-- +goose StatementBegin
CREATE TRIGGER trg_artifact_revisions_after_insert
AFTER INSERT ON artifact_revisions
BEGIN
    UPDATE artifact_families
    SET latest_revision_id = CASE
            WHEN latest_revision_id = ''
                 OR NEW.ordinal >= COALESCE((SELECT r.ordinal FROM artifact_revisions AS r WHERE r.id = artifact_families.latest_revision_id), 0)
            THEN NEW.id
            ELSE latest_revision_id
        END,
        latest_revision_created_at = CASE
            WHEN latest_revision_id = ''
                 OR NEW.ordinal >= COALESCE((SELECT r.ordinal FROM artifact_revisions AS r WHERE r.id = artifact_families.latest_revision_id), 0)
            THEN NEW.created_at
            ELSE latest_revision_created_at
        END,
        revision_count = revision_count + 1
    WHERE id = NEW.artifact_id;

    UPDATE artifact_groups
    SET updated_at = CASE
            WHEN NEW.created_at > updated_at THEN NEW.created_at
            ELSE updated_at
        END
    WHERE root_group_id = (
        SELECT f.root_group_id FROM artifact_families AS f
        WHERE f.id = NEW.artifact_id AND f.parent_group_id IS NOT NULL
    )
      AND EXISTS (
        SELECT 1 FROM artifact_families AS f
        WHERE f.id = NEW.artifact_id
          AND f.parent_group_id IS NOT NULL
          AND (
              artifact_groups.relative_path = ''
              OR artifact_groups.id = f.parent_group_id
              OR substr(f.group_relative_path, 1, length(artifact_groups.relative_path) + 1) = artifact_groups.relative_path || '/'
          )
    );
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_artifact_revisions_after_update_created_at
AFTER UPDATE OF created_at ON artifact_revisions
WHEN NEW.id = (SELECT latest_revision_id FROM artifact_families WHERE id = NEW.artifact_id)
BEGIN
    UPDATE artifact_families
    SET latest_revision_created_at = NEW.created_at
    WHERE id = NEW.artifact_id;
END;
-- +goose StatementEnd

CREATE TABLE artifact_revision_links (
    base_revision_id TEXT PRIMARY KEY CHECK (base_revision_id <> ''),
    candidate_revision_id TEXT NOT NULL CHECK (candidate_revision_id <> ''),
    candidate_message_id TEXT NOT NULL CHECK (candidate_message_id <> ''),
    promoted_revision_id TEXT NOT NULL UNIQUE REFERENCES artifact_revisions(id) ON DELETE CASCADE
);

CREATE TABLE artifact_message_refs (
    message_id TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    block_locator TEXT NOT NULL CHECK (length(block_locator) BETWEEN 1 AND 180),
    revision_id TEXT NOT NULL REFERENCES artifact_revisions(id) ON DELETE CASCADE,
    observed_message_sha256 BLOB CHECK (observed_message_sha256 IS NULL OR length(observed_message_sha256) = 32),
    PRIMARY KEY (message_id, block_locator)
);
CREATE INDEX idx_artifact_message_revision ON artifact_message_refs(revision_id, message_id);
CREATE INDEX idx_message_artifact_origin ON messages(artifact_original_message_id)
    WHERE artifact_original_message_id <> '';

CREATE TABLE artifact_discovery_identities (
    original_message_id TEXT NOT NULL CHECK (original_message_id <> ''),
    block_locator TEXT NOT NULL CHECK (length(block_locator) BETWEEN 1 AND 180),
    revision_id TEXT NOT NULL REFERENCES artifact_revisions(id) ON DELETE CASCADE,
    PRIMARY KEY (original_message_id, block_locator)
);
CREATE INDEX idx_artifact_discovery_identities_revision ON artifact_discovery_identities(revision_id);

CREATE TABLE artifact_tab_refs (
    user_id TEXT NOT NULL,
    tab_id TEXT NOT NULL,
    revision_id TEXT NOT NULL REFERENCES artifact_revisions(id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, tab_id),
    FOREIGN KEY (user_id, tab_id) REFERENCES worker_tab_payloads(user_id, tab_id) ON DELETE CASCADE
);
CREATE INDEX idx_artifact_tab_revision ON artifact_tab_refs(revision_id);

CREATE TABLE artifact_publication_receipts (
    caller_scope TEXT NOT NULL CHECK (caller_scope <> ''),
    request_id TEXT NOT NULL CHECK (length(request_id) BETWEEN 1 AND 80),
    agent_id TEXT REFERENCES agents(id) ON DELETE CASCADE,
    request_sha256 BLOB NOT NULL CHECK (length(request_sha256) = 32),
    revision_id TEXT NOT NULL REFERENCES artifact_revisions(id) ON DELETE CASCADE,
    message_id TEXT REFERENCES messages(id) ON DELETE CASCADE,
    PRIMARY KEY (caller_scope, request_id)
);
CREATE TABLE artifact_group_message_refs (
    message_id TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    block_locator TEXT NOT NULL CHECK (length(block_locator) BETWEEN 1 AND 180),
    group_id TEXT NOT NULL REFERENCES artifact_groups(id) ON DELETE CASCADE,
    PRIMARY KEY (message_id, block_locator)
);
CREATE INDEX idx_artifact_group_message_group ON artifact_group_message_refs(group_id, message_id);

CREATE TABLE artifact_group_tab_refs (
    user_id TEXT NOT NULL,
    tab_id TEXT NOT NULL,
    group_id TEXT NOT NULL REFERENCES artifact_groups(id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, tab_id),
    FOREIGN KEY (user_id, tab_id) REFERENCES worker_tab_payloads(user_id, tab_id) ON DELETE CASCADE
);
CREATE INDEX idx_artifact_group_tab_group ON artifact_group_tab_refs(group_id);

CREATE TABLE artifact_group_publication_receipts (
    caller_scope TEXT NOT NULL CHECK (caller_scope <> ''),
    request_id TEXT NOT NULL CHECK (length(request_id) BETWEEN 1 AND 80),
    agent_id TEXT REFERENCES agents(id) ON DELETE CASCADE,
    request_sha256 BLOB NOT NULL CHECK (length(request_sha256) = 32),
    group_id TEXT NOT NULL REFERENCES artifact_groups(id) ON DELETE CASCADE,
    message_id TEXT REFERENCES messages(id) ON DELETE CASCADE,
    response_proto BLOB NOT NULL CHECK (length(response_proto) > 0),
    PRIMARY KEY (caller_scope, request_id)
);

-- The quake reference count reads every payload tab of a set of directories,
-- through the tab_locations view. Same shape as the agents and terminals
-- lookups it is unioned with there.
CREATE INDEX idx_worker_tab_payloads_working_dir ON worker_tab_payloads(working_dir);
-- Covers ListWorkerTabPayloadsByUserAndType (WHERE user_id = ? AND tab_type = ?
-- ORDER BY created_at DESC, rowid DESC) via a backward index scan with no temp sort.
CREATE INDEX idx_worker_tab_payloads_user_type_created_at ON worker_tab_payloads(user_id, tab_type, created_at);
-- Browser and Computer sessions and their directories use the tab ID across Worker owners.
-- Distinct IDs that share a directory on a case-insensitive volume must fail.
-- Other payload kinds use NULL, which a unique index allows in multiple rows.
-- TestPayloadTabIDIndexesUseTheirTabTypeOrdinals pins the literals below.
CREATE UNIQUE INDEX idx_worker_tab_payloads_browser_id ON worker_tab_payloads(CASE WHEN tab_type = 7 THEN lower(tab_id) END);
CREATE UNIQUE INDEX idx_worker_tab_payloads_computer_id ON worker_tab_payloads(CASE WHEN tab_type = 16 THEN lower(tab_id) END);

-- Provider-neutral to-do rows. Populated incrementally by the worker
-- output handler in response to Claude TodoWrite/Task*, Codex
-- turn/plan/updated, and ACP sessionUpdate=plan events so the sidebar
-- survives page reloads and cross-machine opens. A row is keyed by its seq;
-- task_id is the provider's own id when it has one (Claude Task* addresses
-- rows by it) and '' for snapshot-only providers. The registry cache mirrors
-- the table and resolves a task id to its seq. Snapshot replacements
-- delete-all-then-insert-all in a single transaction.
CREATE TABLE agent_todos (
    agent_id    TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    seq         INTEGER NOT NULL,
    task_id     TEXT NOT NULL DEFAULT '',
    content     TEXT NOT NULL,
    active_form TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    -- A TodoStatus ordinal (PENDING..SKIPPED). UNSPECIFIED (0) is outside the
    -- CHECK: every row a provider reports carries a real status, so a 0 here is
    -- an unset field rather than a state, and the CHECK refuses the write.
    status      INTEGER NOT NULL CHECK (typeof(status) = 'integer') CHECK (status BETWEEN 1 AND 7),
    updated_at  DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    -- Matches messages.UNIQUE(agent_id, seq) so a `nextSeq` collision
    -- after restart-on-sparse-seqs (eviction creates holes) fails loudly
    -- instead of producing duplicate orderings. Also serves as the
    -- ORDER BY seq index for ListAgentTodosNewestFirst, so no separate index
    -- is needed.
    PRIMARY KEY (agent_id, seq)
);
-- A provider id identifies at most one row per agent. Snapshot rows without an id
-- carry '' and may repeat. No query reads through this index, because the
-- cache resolves a task id to its seq; partial_index_test.go lists it in
-- unpinned.
CREATE UNIQUE INDEX idx_agent_todos_task_id ON agent_todos(agent_id, task_id) WHERE task_id <> '';

-- Background-task registry rows. Populated incrementally by the worker output
-- handler from provider-neutral ProviderServices methods so the sidebar survives
-- page reloads and cross-machine opens. One registry per ROOT main agent
-- (owner_agent_id); rows for descendants at any depth live under the root.
-- row_key is the provider linkage key (Claude task_id, Codex thread id, ACP
-- toolCallId, etc.). child_agent_id links an openable transcript. The role
-- identifies its canonical activity row. This is deliberately NOT an FK so the registry row
-- survives its child row, and whole-tree deletion cascades through the owner.
-- Same security posture as agent_todos: content lives only in worker SQLite
-- and travels only over the E2EE WatchEvents channel.
CREATE TABLE agent_background_tasks (
    owner_agent_id  TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE, -- ROOT main agent
    row_key         TEXT NOT NULL,  -- provider linkage key (tool_use id / thread id / session id / task id)
    seq             INTEGER NOT NULL,
    kind            INTEGER NOT NULL CHECK (typeof(kind) = 'integer') CHECK (kind BETWEEN 1 AND 3), -- BackgroundTaskKind ordinal (SUBAGENT | SHELL | WORKFLOW)
    -- BackgroundTaskRole ordinal. The role separates transcript activity from task outcomes.
    role            INTEGER NOT NULL CHECK (typeof(role) = 'integer') CHECK (role BETWEEN 1 AND 3),
    child_agent_id  TEXT NOT NULL DEFAULT '', -- transcript link; several outcomes can share a child
    parent_agent_id TEXT NOT NULL DEFAULT '', -- immediate parent agent id ('' == the owner itself)
    group_key       TEXT NOT NULL DEFAULT '', -- workflow/phase grouping key
    group_label     TEXT NOT NULL DEFAULT '', -- human label for the group
    title           TEXT NOT NULL DEFAULT '',
    -- 1 when `title` is a verbatim shell command rather than prose. Only the
    -- provider that hands the command over itself can say so; see the
    -- title_is_command field on the BackgroundTaskItem proto.
    title_is_command INTEGER NOT NULL DEFAULT 0,
    description     TEXT NOT NULL DEFAULT '',
    -- A BackgroundTaskStatus ordinal. UNSPECIFIED (0) is outside the CHECK, so
    -- an upsert that forgot to set the status fails the write rather than
    -- storing a row no reader can classify.
    --
    -- The ordinals are ordered: PENDING (1) and RUNNING (2) are working.
    -- PAUSED (3) is open but idle. SUCCEEDED (4) through
    -- ENDED_WITH_UNKNOWN_OUTCOME (8) are final.
    -- Queries bind the lowest final ordinal rather than listing five values.
    -- TestBackgroundTaskFinalStatusesAreTheTopOfTheRange verifies that this
    -- split agrees with bgtask.Status.IsFinished for every declared status.
    status          INTEGER NOT NULL CHECK (typeof(status) = 'integer') CHECK (status BETWEEN 1 AND 8),
    -- Counts how many times ReviveAgentBackgroundTask reopened this row from a
    -- final status. Report persistence uses this durable epoch to scope report
    -- IDs across resumed runs and Worker restarts.
    revive_count    INTEGER NOT NULL DEFAULT 0 CHECK (revive_count >= 0),
    created_at      DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    updated_at      DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    ended_at        DATETIME,
    -- Role TASK_OUTCOME is 1; the enum numbering test checks this constraint.
    CHECK (child_agent_id <> '' OR role = 1),
    PRIMARY KEY (owner_agent_id, row_key),
    UNIQUE (owner_agent_id, seq)
);
-- ChildTask=2 and ChildActivity=3 own canonical activity. The enum numbering test checks these ordinals.
CREATE UNIQUE INDEX idx_agent_background_tasks_canonical_child ON agent_background_tasks(child_agent_id)
    WHERE child_agent_id <> '' AND role IN (2, 3);
-- Covering indexes for active background-work queries: root lookup by owner_agent_id
-- and recursive descendant traversal by parent_agent_id. Non-partial so queries that
-- bind proto enum ordinals as SQL parameters seek them directly.
CREATE INDEX idx_agent_background_tasks_owner_status ON agent_background_tasks(owner_agent_id, status);
CREATE INDEX idx_agent_background_tasks_parent_child_status ON agent_background_tasks(parent_agent_id, child_agent_id, status);

-- Every OPEN tab and the directory its git questions are answered from, as one
-- relation.
--
-- "Where does a tab live" is asked by the branch-sibling scan, and it used to be
-- asked as three hand-written SELECTs fanned out across three goroutines --
-- three places to remember the liveness rule, three to remember the owner rule,
-- and a fourth tab type would have needed a fourth of each. Same reasoning as
-- worktree_tab_liveness above: one definition of the per-type predicate, not N
-- that must agree.
--
-- user_id is '' for agents and terminals. File and browser tabs carry the
-- owner's user_id.
-- It mirrors worktree_tabs.user_id exactly (see worktree_tab_liveness).
-- Agents and terminals use ID-only primary keys, so their stored identity
-- needs no owner. Payload rows use (user_id, tab_id), so their stored identity
-- includes the owner even when the client generates a UUID.
-- A reader scopes with `(user_id = '' OR user_id = ?)`, and
-- worker_tab_payloads' own `CHECK (user_id <> '')` is what makes the '' case
-- provably unable to match a payload-backed row.
--
-- Openness differs by type and is encoded here so no reader restates it: agents
-- and terminals are closed by stamping closed_at, while a payload-backed tab is
-- HARD DELETED on close, so its presence IS its openness.
--
-- The projection covers Git-participating payload-backed kinds only (FILE = 3
-- and BROWSER = 7). Other payloads never count toward worktrees or quake terminals.
-- TestTabLocationsPayloadFilterMatchesProtoOrdinals pins the literals below.
--
-- workspace_archived rides along so the QUAKE REFERENCE COUNT can read this
-- one relation too, rather than restating the per-type rule. Quake terminals
-- live in memory only, so every row in tab_locations is a real tab.
CREATE VIEW tab_locations AS
SELECT 1 AS tab_type, id AS tab_id, '' AS user_id, working_dir AS working_dir,
       workspace_archived AS workspace_archived
FROM agents WHERE closed_at IS NULL AND parent_agent_id IS NULL
UNION ALL
SELECT 2, id, '', working_dir, workspace_archived
FROM terminals WHERE closed_at IS NULL
UNION ALL
SELECT tab_type, tab_id, user_id, working_dir, workspace_archived
FROM worker_tab_payloads WHERE tab_type IN (3, 7);

-- Pending operations protect resources until Hub publication has a known result.
CREATE TABLE tab_creations (
    user_id TEXT NOT NULL CHECK (user_id <> ''),
    worker_id TEXT NOT NULL CHECK (worker_id <> ''),
    tab_id TEXT NOT NULL,
    -- TabType ordinal. TestTabCreationEnumColumnsMatchProto pins the range.
    tab_type INTEGER NOT NULL CHECK (typeof(tab_type) = 'integer') CHECK (tab_type BETWEEN 1 AND 16),
    request_hash BLOB NOT NULL CHECK (length(request_hash) = 32),
    request_payload BLOB NOT NULL,
    publication_payload BLOB NOT NULL,
    runtime_payload BLOB NOT NULL,
    -- A restored terminal must never release a possibly delivered command again.
    initial_command_claimed BOOLEAN NOT NULL DEFAULT FALSE CHECK (initial_command_claimed IN (0, 1)),
    -- The checkout selected at creation, retained after the runtime payload is cleared.
    selected_worktree_identity BLOB,
    -- The scratch folder that this creation made, or '' for none. A folder that an earlier tab
    -- left does not stand here. After a refusal of the Hub, the Worker removes the folder while
    -- it is empty, and then it clears this column.
    created_scratch_id TEXT NOT NULL DEFAULT '',
    publication_result BLOB NOT NULL DEFAULT X'',
    -- TabCreationState ordinal. TestTabCreationEnumColumnsMatchProto pins the range.
    state INTEGER NOT NULL CHECK (typeof(state) = 'integer') CHECK (state BETWEEN 1 AND 6),
    -- WorktreeAction ordinal. NULL means no cancellation.
    -- TestTabCreationEnumColumnsMatchProto pins the range.
    cancel_action INTEGER CHECK (cancel_action IS NULL OR typeof(cancel_action) = 'integer') CHECK (cancel_action BETWEEN 1 AND 2),
    -- TabPublicationCancellationMode ordinal. NULL means no cancellation. No row has
    -- CLOSED_BY_WORKER (4), because the Worker asks the Hub before it closes such a tab.
    -- TestTabCreationEnumColumnsMatchProto pins the range.
    cancel_mode INTEGER CHECK (cancel_mode IS NULL OR typeof(cancel_mode) = 'integer') CHECK (cancel_mode BETWEEN 1 AND 4),
    -- A local cancellation intent can exist before the Hub confirms the fence.
    cancel_admitted BOOLEAN NOT NULL DEFAULT FALSE CHECK (cancel_admitted IN (0, 1)),
    -- The HEAD commit that a REMOVE cancellation was reviewed at. NULL means no
    -- pin, and '' pins an unborn HEAD. The literal 2 is WORKTREE_ACTION_REMOVE;
    -- TestTabCreationEnumColumnsMatchProto pins it.
    cancel_expected_head_commit TEXT,
    -- Whether a REMOVE cancellation authorized forced worktree removal.
    -- The literal 2 is WORKTREE_ACTION_REMOVE; TestTabCreationEnumColumnsMatchProto pins it.
    cancel_force_worktree_removal BOOLEAN NOT NULL DEFAULT FALSE CHECK (cancel_force_worktree_removal IN (0, 1)),
    -- JSON-encoded list of reviewed force-removal reasons pinned by the user
    -- when cancel_force_worktree_removal is TRUE. Empty string when unset.
    cancel_reviewed_force_reasons TEXT NOT NULL DEFAULT '',
    -- NULL means no checkpoint/result. X'' is a recorded empty close response.
    cancel_progress_payload BLOB,
    close_response_payload BLOB,
    teardown_pending BOOLEAN NOT NULL DEFAULT FALSE CHECK (teardown_pending IN (0, 1)),
    -- Retain File and Image checkout references until local cleanup confirms.
    teardown_payload BLOB,
    failure_message TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    CHECK ((cancel_action IS NULL) = (cancel_mode IS NULL)),
    CHECK (NOT cancel_admitted OR cancel_mode IS NOT NULL),
    CHECK (cancel_expected_head_commit IS NULL OR cancel_action = 2),
    CHECK (NOT cancel_force_worktree_removal OR cancel_action IS 2),
    CHECK (cancel_reviewed_force_reasons = '' OR cancel_force_worktree_removal = 1),
    PRIMARY KEY (user_id, worker_id, tab_id)
);
CREATE INDEX idx_tab_creations_pending ON tab_creations(worker_id, state);
CREATE INDEX idx_tab_creations_resource ON tab_creations(tab_id, tab_type);
CREATE INDEX idx_tab_creations_teardown_pending ON tab_creations(worker_id, user_id, created_at, tab_id) WHERE teardown_pending = 1;
-- Keep the claim of a Browser or Computer ID after the payload is retired.
-- TestPayloadTabIDIndexesUseTheirTabTypeOrdinals pins the literals below.
CREATE UNIQUE INDEX idx_tab_creations_browser_id ON tab_creations(CASE WHEN tab_type = 7 THEN lower(tab_id) END);
CREATE UNIQUE INDEX idx_tab_creations_computer_id ON tab_creations(CASE WHEN tab_type = 16 THEN lower(tab_id) END);

-- One journal per Worker database. The append transaction maintains the counters.
CREATE TABLE semantic_event_journal (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    worker_id TEXT NOT NULL CHECK (worker_id <> ''),
    owner_user_id TEXT NOT NULL CHECK (owner_user_id <> ''),
    journal_id TEXT NOT NULL CHECK (journal_id <> ''),
    cursor_key BLOB NOT NULL CHECK (length(cursor_key) = 32),
    dirty INTEGER NOT NULL CHECK (dirty IN (0, 1)),
    entry_count INTEGER NOT NULL CHECK (entry_count >= 0),
    payload_bytes INTEGER NOT NULL CHECK (payload_bytes >= 0)
);

-- A Worker feed keeps its committed position after every entry expires.
CREATE TABLE semantic_event_feed_heads (
    -- TabType ordinal. Only Worker-owned agent (1) and terminal (2) tabs
    -- publish semantic events; file and diff tabs are client-only views.
    -- TestSemanticEventEnumColumnsMatchProto pins the range.
    tab_type INTEGER PRIMARY KEY CHECK (typeof(tab_type) = 'integer') CHECK (tab_type BETWEEN 1 AND 2),
    singleton INTEGER NOT NULL DEFAULT 1 CHECK (singleton = 1) REFERENCES semantic_event_journal(singleton) ON DELETE CASCADE,
    high_sequence INTEGER NOT NULL CHECK (high_sequence > 0)
) WITHOUT ROWID;

CREATE TABLE semantic_event_tails (
    -- TabType ordinal. Worker-owned agent (1) and terminal (2) tabs publish facts.
    -- TestSemanticEventEnumColumnsMatchProto pins the range.
    tab_type INTEGER NOT NULL CHECK (typeof(tab_type) = 'integer') CHECK (tab_type BETWEEN 1 AND 2),
    tab_id TEXT NOT NULL CHECK (tab_id <> ''),
    tab_stream_id TEXT NOT NULL CHECK (tab_stream_id <> ''),
    high_sequence INTEGER NOT NULL CHECK (high_sequence >= 0),
    floor_sequence INTEGER NOT NULL CHECK (floor_sequence >= 0 AND floor_sequence <= high_sequence),
    last_observed_unix_millis INTEGER NOT NULL,
    resource_closed BOOLEAN NOT NULL DEFAULT FALSE CHECK (resource_closed IN (0, 1)),
    final_sequence INTEGER CHECK (final_sequence IS NULL OR (resource_closed AND final_sequence = high_sequence)),
    PRIMARY KEY (tab_type, tab_id)
) WITHOUT ROWID;
CREATE INDEX semantic_event_tail_age_idx ON semantic_event_tails (last_observed_unix_millis, tab_type, tab_id);

-- Mark only an existing history stream. A prior cursor already created its tail.
-- TestSemanticEventEnumColumnsMatchProto pins the tab_type literals below.
-- +goose StatementBegin
CREATE TRIGGER semantic_event_terminal_closed
AFTER UPDATE OF closed_at ON terminals
WHEN OLD.closed_at IS NULL AND NEW.closed_at IS NOT NULL
BEGIN
    UPDATE semantic_event_tails SET resource_closed = TRUE
    WHERE tab_type = 2 AND tab_id = NEW.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER semantic_event_agent_closed
AFTER UPDATE OF closed_at ON agents
WHEN OLD.closed_at IS NULL AND NEW.closed_at IS NOT NULL
BEGIN
    UPDATE semantic_event_tails SET resource_closed = TRUE
    WHERE tab_type = 1 AND tab_id = NEW.id;
END;
-- +goose StatementEnd

CREATE TABLE semantic_event_entries (
    ingest_order INTEGER PRIMARY KEY AUTOINCREMENT,
    -- TabType ordinal checked by the parent tail.
    tab_type INTEGER NOT NULL,
    tab_id TEXT NOT NULL,
    sequence INTEGER NOT NULL CHECK (sequence > 0),
    feed_sequence INTEGER NOT NULL CHECK (feed_sequence > 0),
    observed_unix_millis INTEGER NOT NULL,
    fact BLOB NOT NULL,
    -- SemanticWatchGapReason ordinal. Only UNCLEAN_STOP (2) and SOURCE_LIMIT (3)
    -- are stored as rows; RETENTION (1) and HISTORY_UNAVAILABLE (4) are derived
    -- by readers from missing entries. TestSemanticEventEnumColumnsMatchProto pins the range.
    gap_reason INTEGER CHECK (gap_reason IS NULL OR typeof(gap_reason) = 'integer') CHECK (gap_reason BETWEEN 2 AND 3),
    CHECK ((gap_reason IS NULL AND length(fact) > 0) OR (gap_reason IS NOT NULL AND length(fact) = 0)),
    UNIQUE (tab_type, tab_id, sequence),
    UNIQUE (tab_type, feed_sequence),
    FOREIGN KEY (tab_type, tab_id) REFERENCES semantic_event_tails(tab_type, tab_id) ON DELETE CASCADE
);
CREATE INDEX semantic_event_age_idx ON semantic_event_entries (observed_unix_millis, tab_type, tab_id, sequence);

-- Saved SSH hosts supervised by this Worker. Scoped by (owner_user_id, hub_url)
-- so re-registering the same Worker data directory under another user or Hub
-- never exposes or reconnects a previous owner's SSH hosts.
-- binary_source (1..4) and transport_mode (1..3) store SshBinarySource and
-- SshTransportMode proto ordinals; enum_column_numbering_test.go pins both ranges.
CREATE TABLE ssh_hosts (
    id                TEXT PRIMARY KEY NOT NULL CHECK (id <> ''),
    owner_user_id     TEXT NOT NULL CHECK (owner_user_id <> ''),
    hub_url           TEXT NOT NULL CHECK (hub_url <> ''),
    target_hash       TEXT NOT NULL CHECK (target_hash <> ''),
    config_payload    TEXT NOT NULL CHECK (config_payload <> ''),
    binary_source     INTEGER NOT NULL DEFAULT 1
                      CHECK (typeof(binary_source) = 'integer')
                      CHECK (binary_source BETWEEN 1 AND 4),
    transport_mode    INTEGER NOT NULL DEFAULT 1
                      CHECK (typeof(transport_mode) = 'integer')
                      CHECK (transport_mode BETWEEN 1 AND 3),
    auto_connect      INTEGER NOT NULL DEFAULT 0 CHECK (auto_connect IN (0, 1)),
    worker_id         TEXT NOT NULL DEFAULT '',
    created_at        DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at        DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    last_connected_at DATETIME,
    UNIQUE (owner_user_id, hub_url, target_hash)
);
CREATE INDEX idx_ssh_hosts_owner_hub
    ON ssh_hosts(owner_user_id, hub_url, created_at);
-- Partial index enforces unique non-empty worker_id per (owner_user_id, hub_url);
-- queries filtering by worker_id repeat `AND worker_id <> ''` (pinned by partial_index_test.go).
CREATE UNIQUE INDEX idx_ssh_hosts_worker
    ON ssh_hosts(owner_user_id, hub_url, worker_id)
    WHERE worker_id <> '';

-- Latest observed live option-group catalog per AgentProvider, used to populate
-- pre-launch Model, Effort, and Mode controls in ListAvailableProviders before
-- an agent starts.
-- TestAgentProviderColumnChecksMatchProto checks the agent_provider list.
CREATE TABLE provider_option_catalogs (
    agent_provider INTEGER PRIMARY KEY NOT NULL
        CHECK (typeof(agent_provider) = 'integer')
        CHECK (agent_provider IN (1, 2, 4, 6, 8, 10, 13, 14, 15, 16, 24, 27, 28, 30, 31)),
    option_groups  TEXT NOT NULL DEFAULT '[]'
        CHECK (json_valid(option_groups) AND json_type(option_groups) = 'array'),
    updated_at     DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

-- Singleton table for Worker-local persisted identity settings.
-- color stores WorkerColor proto enum ordinals (1=RED .. 13=ROSE; pinned in enum_column_numbering_test.go).
CREATE TABLE worker_settings (
    singleton    INTEGER PRIMARY KEY CHECK (singleton = 1),
    display_name TEXT NOT NULL DEFAULT '',
    icon         TEXT NOT NULL DEFAULT '',
    color        INTEGER
        CHECK (color IS NULL OR typeof(color) = 'integer')
        CHECK (color BETWEEN 1 AND 13),
    updated_at   DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

-- Cross-device Needs Attention state per agent or terminal tab.
-- tab_type stores TabType ordinals restricted to AGENT (1) and TERMINAL (2).
-- attention_kind stores TabAttentionKind ordinals (1=ERROR, 2=EXIT, 3=COMPLETED, 4=ACTIVITY, 5=INPUT).
-- Monotonic attention_seq increases on every unacknowledged attention event;
-- ack_seq increases via MAX(ack_seq, MIN(through_seq, attention_seq)) when any client views or dismisses the tab.
CREATE TABLE tab_attention (
    tab_id         TEXT PRIMARY KEY NOT NULL CHECK (tab_id <> ''),
    tab_type       INTEGER NOT NULL CHECK (typeof(tab_type) = 'integer') CHECK (tab_type IN (1, 2)),
    attention_seq  INTEGER NOT NULL DEFAULT 0 CHECK (typeof(attention_seq) = 'integer' AND attention_seq >= 0),
    ack_seq        INTEGER NOT NULL DEFAULT 0 CHECK (typeof(ack_seq) = 'integer' AND ack_seq >= 0),
    attention_kind INTEGER CHECK (attention_kind IS NULL OR typeof(attention_kind) = 'integer') CHECK (attention_kind BETWEEN 1 AND 5),
    exit_code      INTEGER CHECK (exit_code IS NULL OR typeof(exit_code) = 'integer'),
    occurred_at    DATETIME,
    snoozed_until  DATETIME, -- The entry is hidden until then. A new event and an acknowledgement clear it.
    -- An agent set the snooze, and not the user.
    snoozed_by_agent BOOLEAN NOT NULL DEFAULT FALSE CHECK (snoozed_by_agent IN (0, 1)) CHECK (snoozed_until IS NOT NULL OR NOT snoozed_by_agent),
    updated_at     DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    CHECK (ack_seq <= attention_seq),
    CHECK (attention_seq > 0 OR snoozed_until IS NULL),
    CHECK ((attention_seq = 0 AND attention_kind IS NULL AND occurred_at IS NULL)
        OR (attention_seq > 0 AND attention_kind IS NOT NULL AND occurred_at IS NOT NULL))
);
CREATE INDEX idx_tab_attention_unacked
    ON tab_attention(tab_type, tab_id)
    WHERE attention_seq > ack_seq;
CREATE INDEX idx_tab_attention_snoozed ON tab_attention(snoozed_until) WHERE snoozed_until IS NOT NULL;

-- What a user reviewed on a branch. repo_root is the shared repository root, so
-- a mark survives a move of the worktree. file_path is relative to the checkout root.
CREATE TABLE review_marks (
    user_id           TEXT NOT NULL CHECK (user_id <> ''),
    repo_root         TEXT NOT NULL CHECK (repo_root <> ''),
    branch_name       TEXT NOT NULL CHECK (branch_name <> ''),
    file_path         TEXT NOT NULL CHECK (file_path <> ''),
    reviewed_blob_oid TEXT NOT NULL, -- '' marks a deleted file.
    reviewed_at       DATETIME NOT NULL,
    PRIMARY KEY (user_id, repo_root, branch_name, file_path)
);

-- Review comments that the user did not send to an agent yet.
CREATE TABLE review_draft_comments (
    id                     TEXT PRIMARY KEY CHECK (id <> ''),
    user_id                TEXT NOT NULL CHECK (user_id <> ''),
    workspace_id           TEXT NOT NULL DEFAULT '',
    repo_root              TEXT NOT NULL DEFAULT '',
    branch_name            TEXT NOT NULL DEFAULT '',
    -- ReviewCommentAnchorKind ordinal (1..6); pinned in enum_column_numbering_test.go.
    anchor_kind            INTEGER NOT NULL CHECK (typeof(anchor_kind) = 'integer') CHECK (anchor_kind BETWEEN 1 AND 6),
    file_path              TEXT NOT NULL DEFAULT '',
    working_dir            TEXT NOT NULL DEFAULT '',
    diff_base              TEXT NOT NULL DEFAULT '',
    -- ReviewCommentSide ordinal (1..3 when anchor_kind = 1 FILE_DIFF, NULL otherwise); pinned in enum_column_numbering_test.go.
    side                   INTEGER CHECK (side IS NULL OR typeof(side) = 'integer') CHECK (side BETWEEN 1 AND 3),
    old_start_line         INTEGER NOT NULL DEFAULT 0 CHECK (typeof(old_start_line) = 'integer' AND old_start_line >= 0),
    old_end_line           INTEGER NOT NULL DEFAULT 0 CHECK (typeof(old_end_line) = 'integer' AND ((old_start_line = 0 AND old_end_line = 0) OR (old_start_line >= 1 AND old_end_line >= old_start_line))),
    new_start_line         INTEGER NOT NULL DEFAULT 0 CHECK (typeof(new_start_line) = 'integer' AND new_start_line >= 0),
    new_end_line           INTEGER NOT NULL DEFAULT 0 CHECK (typeof(new_end_line) = 'integer' AND ((new_start_line = 0 AND new_end_line = 0) OR (new_start_line >= 1 AND new_end_line >= new_start_line))),
    quote_exact            TEXT NOT NULL DEFAULT '',
    quote_prefix           TEXT NOT NULL DEFAULT '',
    quote_suffix           TEXT NOT NULL DEFAULT '',
    artifact_id            TEXT NOT NULL DEFAULT '',
    artifact_revision_id   TEXT NOT NULL DEFAULT '',
    artifact_ordinal       INTEGER NOT NULL DEFAULT 0 CHECK (typeof(artifact_ordinal) = 'integer' AND artifact_ordinal >= 0),
    artifact_title         TEXT NOT NULL DEFAULT '',
    artifact_element_id    TEXT NOT NULL DEFAULT '',
    artifact_element_label TEXT NOT NULL DEFAULT '',
    chat_agent_id          TEXT NOT NULL DEFAULT '',
    chat_agent_title       TEXT NOT NULL DEFAULT '',
    chat_message_seq       INTEGER NOT NULL DEFAULT 0 CHECK (typeof(chat_message_seq) = 'integer' AND chat_message_seq >= 0),
    chat_message_id        TEXT NOT NULL DEFAULT '',
    terminal_id            TEXT NOT NULL DEFAULT '',
    terminal_title         TEXT NOT NULL DEFAULT '',
    terminal_line_count    INTEGER NOT NULL DEFAULT 0 CHECK (typeof(terminal_line_count) = 'integer' AND terminal_line_count >= 0),
    quoted_hunk            TEXT NOT NULL DEFAULT '',
    body                   TEXT NOT NULL CHECK (body <> ''),
    revision               INTEGER NOT NULL DEFAULT 1 CHECK (typeof(revision) = 'integer' AND revision >= 1),
    created_at             DATETIME NOT NULL,
    CHECK ((anchor_kind = 1 AND side IS NOT NULL) OR (anchor_kind <> 1 AND side IS NULL)),
    CHECK (workspace_id <> '' OR (repo_root <> '' AND branch_name <> ''))
);
CREATE INDEX idx_review_draft_comments_branch ON review_draft_comments(user_id, repo_root, branch_name, created_at);
CREATE INDEX idx_review_draft_comments_workspace ON review_draft_comments(user_id, workspace_id, created_at);

CREATE TABLE review_draft_comment_attachments (
    id          TEXT PRIMARY KEY CHECK (id <> ''),
    comment_id  TEXT NOT NULL REFERENCES review_draft_comments(id) ON DELETE CASCADE,
    ordinal     INTEGER NOT NULL CHECK (typeof(ordinal) = 'integer' AND ordinal >= 0),
    filename    TEXT NOT NULL CHECK (filename <> ''),
    mime_type   TEXT NOT NULL CHECK (mime_type <> ''),
    data        BLOB NOT NULL,
    size_bytes  INTEGER NOT NULL CHECK (typeof(size_bytes) = 'integer' AND size_bytes >= 0)
);
CREATE INDEX idx_review_draft_comment_attachments_comment ON review_draft_comment_attachments(comment_id, ordinal);

-- Side chats: questions that the user asks beside an agent. They are never part of a transcript.
-- No foreign key to agents, because a side chat outlives the agent that answered it.
CREATE TABLE side_chats (
    id             TEXT PRIMARY KEY CHECK (id <> ''),
    user_id        TEXT NOT NULL CHECK (user_id <> ''),
    workspace_id   TEXT NOT NULL CHECK (workspace_id <> ''),
    -- SideChatSource.
    source         BLOB NOT NULL CHECK (typeof(source) = 'blob'),
    created_at     DATETIME NOT NULL,
    last_asked_at  DATETIME NOT NULL
);
CREATE INDEX idx_side_chats_user ON side_chats(user_id, last_asked_at, id);
CREATE INDEX idx_side_chats_workspace ON side_chats(user_id, workspace_id, last_asked_at, id);
CREATE INDEX idx_side_chats_last_asked ON side_chats(last_asked_at);

CREATE TABLE side_chat_turns (
    id             TEXT PRIMARY KEY CHECK (id <> ''),
    chat_id        TEXT NOT NULL REFERENCES side_chats(id) ON DELETE CASCADE,
    ordinal        INTEGER NOT NULL CHECK (typeof(ordinal) = 'integer' AND ordinal >= 1),
    agent_id       TEXT NOT NULL CHECK (agent_id <> ''),
    agent_title    TEXT NOT NULL DEFAULT '',
    -- TestAgentProviderColumnChecksMatchProto checks the agent_provider list.
    agent_provider INTEGER NOT NULL
        CHECK (typeof(agent_provider) = 'integer') CHECK (agent_provider IN (1, 2, 4, 6, 8, 10, 13, 14, 15, 16, 24, 27, 28, 30, 31)),
    -- The directory of the agent. The turn keeps it, because it outlives the agent.
    working_dir    TEXT NOT NULL DEFAULT '',
    -- The model and effort options that the helper started with.
    options        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(options) AND json_type(options) = 'object'),
    -- The options of the request. A repeated request with other options is another question.
    requested_options TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(requested_options) AND json_type(requested_options) = 'object'),
    question       TEXT NOT NULL CHECK (question <> ''),
    answer         TEXT NOT NULL DEFAULT '',
    -- SideChatTurnState ordinal (1..4); pinned in enum_column_numbering_test.go.
    state          INTEGER NOT NULL CHECK (typeof(state) = 'integer') CHECK (state BETWEEN 1 AND 4),
    failure        TEXT NOT NULL DEFAULT '',
    asked_at       DATETIME NOT NULL,
    duration_ms    INTEGER NOT NULL DEFAULT 0 CHECK (typeof(duration_ms) = 'integer' AND duration_ms >= 0),
    steps_truncated INTEGER NOT NULL DEFAULT 0 CHECK (typeof(steps_truncated) = 'integer' AND steps_truncated IN (0, 1)),
    UNIQUE (chat_id, ordinal)
);
CREATE UNIQUE INDEX idx_side_chat_turns_running ON side_chat_turns(chat_id) WHERE state = 1;

-- The messages of the helper behind one answer, in their provider form, for the Steps row.
CREATE TABLE side_chat_steps (
    turn_id             TEXT NOT NULL REFERENCES side_chat_turns(id) ON DELETE CASCADE,
    ordinal             INTEGER NOT NULL CHECK (typeof(ordinal) = 'integer' AND ordinal >= 1),
    -- The tool call of the message. Its request and its result have one span. Empty for other messages.
    span_id             TEXT NOT NULL DEFAULT '',
    -- AgentChatMessage, as ListAgentMessages returns it. Its seq is the ordinal.
    message             BLOB NOT NULL CHECK (typeof(message) = 'blob'),
    PRIMARY KEY (turn_id, ordinal)
) WITHOUT ROWID;

-- The Automations that this worker stores and runs. A registration for another user keeps
-- the rows, so every reader filters by owner_user_id and hub_url.
CREATE TABLE automations (
    id             TEXT PRIMARY KEY CHECK (id <> ''),
    owner_user_id  TEXT NOT NULL CHECK (owner_user_id <> ''),
    hub_url        TEXT NOT NULL CHECK (hub_url <> ''),
    workspace_id   TEXT NOT NULL UNIQUE CHECK (workspace_id <> ''),
    -- AutomationWorkspaceState ordinal. CREATING and DELETING mean that a call to the Hub did
    -- not finish, and the next contact with the Hub repeats it. DELETED means that only the
    -- entry in Needs Attention is left.
    workspace_state INTEGER NOT NULL CHECK (typeof(workspace_state) = 'integer') CHECK (workspace_state BETWEEN 1 AND 4),
    revision       INTEGER NOT NULL DEFAULT 1 CHECK (typeof(revision) = 'integer' AND revision >= 1),
    -- AutomationSpec. It has the name, the launch, the instruction, and the events.
    spec           BLOB NOT NULL CHECK (typeof(spec) = 'blob'),
    -- AgentActor. NULL means the user.
    created_by     BLOB,
    -- The Automations whose runs created this one, as a JSON list of {id, name}. The nearest
    -- one is the last one. Each machine can so find its part of a family alone.
    ancestors      TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(ancestors) AND json_type(ancestors) = 'array'),
    -- The agents behind this Automation, as a JSON list of IDs: for each creation and each save by an
    -- agent, this agent, the agents that opened it, and the agents behind the run that it belongs to.
    -- See automation_runs.agents.
    agents         TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(agents) AND json_type(agents) = 'array'),
    -- AutomationPauseReason ordinal. NULL means active.
    pause_reason   INTEGER CHECK (pause_reason IS NULL OR typeof(pause_reason) = 'integer') CHECK (pause_reason BETWEEN 1 AND 6),
    -- AutomationNews ordinal. NULL means that there is no news for the user.
    news           INTEGER CHECK (news IS NULL OR typeof(news) = 'integer') CHECK (news BETWEEN 1 AND 3),
    news_by        BLOB, -- AgentActor.
    -- The condition fails since then, and the user did not dismiss it. The text is never empty then.
    condition_failing_since DATETIME,
    condition_failure TEXT NOT NULL DEFAULT '',
    -- automation_runs.sequence of the newest run at the last Resume. Only later runs count for "3 failed
    -- runs in a row".
    resumed_after_run INTEGER NOT NULL DEFAULT 0,
    -- With DELETING: the deletion also removes the scratch folders of the runs.
    delete_scratch BOOLEAN NOT NULL DEFAULT FALSE CHECK (delete_scratch IN (0, 1)),
    -- With DELETED: how many runs it had. Their rows are gone.
    deleted_runs   INTEGER NOT NULL DEFAULT 0 CHECK (typeof(deleted_runs) = 'integer' AND deleted_runs >= 0),
    created_at     DATETIME NOT NULL,
    updated_at     DATETIME NOT NULL,
    CHECK ((condition_failing_since IS NULL) = (condition_failure = ''))
);
CREATE INDEX idx_automations_owner ON automations(owner_user_id, hub_url);

-- The version before each change by an agent since the user last dismissed the news, also the one before a
-- deletion. A version is the values together with the state. Dismiss and a restore by the user delete the
-- rows.
CREATE TABLE automation_replaced_specs (
    sequence      INTEGER PRIMARY KEY,
    automation_id TEXT NOT NULL REFERENCES automations(id) ON DELETE CASCADE,
    spec          BLOB NOT NULL CHECK (typeof(spec) = 'blob'), -- AutomationSpec before the change.
    was_paused    BOOLEAN NOT NULL CHECK (was_paused IN (0, 1)), -- Before the change.
    was_deleted   BOOLEAN NOT NULL CHECK (was_deleted IN (0, 1)), -- An agent restored a deleted Automation.
    -- The version after the change. The user can change the Automation before the next change by an agent, so
    -- neither the next row nor the present version says what this change did.
    next_spec     BLOB NOT NULL CHECK (typeof(next_spec) = 'blob'),
    next_paused   BOOLEAN NOT NULL CHECK (next_paused IN (0, 1)),
    next_deleted  BOOLEAN NOT NULL CHECK (next_deleted IN (0, 1)),
    replaced_by   BLOB NOT NULL, -- AgentActor.
    replaced_at   DATETIME NOT NULL
);
CREATE INDEX idx_automation_replaced_specs ON automation_replaced_specs(automation_id, sequence DESC);

-- The entries of Needs Attention that the user hides. See AutomationSnooze.entry.
CREATE TABLE automation_snoozes (
    automation_id TEXT NOT NULL REFERENCES automations(id) ON DELETE CASCADE,
    entry         TEXT NOT NULL CHECK (entry <> ''),
    snoozed_until DATETIME NOT NULL,
    PRIMARY KEY (automation_id, entry)
) WITHOUT ROWID;

-- What LeapMux remembers about each event of the present spec. An event stays due until the transaction
-- that decides about it stores the next moment.
CREATE TABLE automation_events (
    automation_id TEXT NOT NULL REFERENCES automations(id) ON DELETE CASCADE,
    event_id      TEXT NOT NULL CHECK (event_id <> ''),
    -- For a time, this is the drawn moment of its start. For a check, it is its next look.
    next_due_at   DATETIME NOT NULL,
    -- Only for a time: the planned time of next_due_at.
    planned_at    DATETIME,
    -- Only for a check: automation_runs.sequence of the newest run at its last look without a problem, at
    -- the last Resume, or at the creation of this row. After 3 later runs that ended, the event pauses.
    solved_after_run INTEGER,
    -- Failures of the check itself in a row.
    failures      INTEGER NOT NULL DEFAULT 0 CHECK (typeof(failures) = 'integer' AND failures >= 0),
    failing_since DATETIME,
    failure       TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (automation_id, event_id),
    CHECK ((planned_at IS NULL) = (solved_after_run IS NOT NULL)),
    CHECK (planned_at IS NULL OR next_due_at >= planned_at),
    CHECK ((failing_since IS NULL) = (failures = 0))
) WITHOUT ROWID;

-- The list of an Automation: its runs, and a line for each event that started none.
CREATE TABLE automation_runs (
    -- The order of the starts. No time decides which run is the newest one. AUTOINCREMENT, because
    -- automations.resumed_after_run and automation_events.solved_after_run keep numbers whose line can be
    -- gone, and a later run must never get such a number again.
    sequence      INTEGER PRIMARY KEY AUTOINCREMENT,
    id            TEXT NOT NULL UNIQUE CHECK (id <> ''),
    automation_id TEXT NOT NULL REFERENCES automations(id) ON DELETE CASCADE,
    -- Its event. '' means Run Now.
    event_id      TEXT NOT NULL,
    -- AutomationRunStatus ordinal. From 7 on, it is a line without a run.
    status        INTEGER NOT NULL CHECK (typeof(status) = 'integer') CHECK (status BETWEEN 1 AND 11),
    title         TEXT NOT NULL CHECK (title <> ''),
    -- What started it: the planned time, the exit code and the output of a check, or the text of Run Now.
    planned_at    DATETIME,
    exit_code     INTEGER CHECK (exit_code IS NULL OR typeof(exit_code) = 'integer'),
    cause_text    TEXT NOT NULL DEFAULT '',
    -- A run owns one main tab. A line without a run owns none.
    agent_id      TEXT NOT NULL DEFAULT '',
    terminal_id   TEXT NOT NULL DEFAULT '',
    tab_id        TEXT NOT NULL GENERATED ALWAYS AS (agent_id || terminal_id) VIRTUAL,
    terminal_command TEXT NOT NULL DEFAULT '',
    terminal_shell TEXT NOT NULL DEFAULT '',
    command_exit_code INTEGER CHECK (command_exit_code IS NULL OR typeof(command_exit_code) = 'integer'),
    -- The first input. Its outcome tells a finished run from a failed one.
    input_id      TEXT NOT NULL DEFAULT '',
    -- Only a branch that the run created.
    branch        TEXT NOT NULL DEFAULT '',
    -- The common Git directory of the repository of branch, for a run that created the branch in a folder that
    -- existed before. Otherwise empty, because "folders" has the branch of a new worktree.
    branch_repository TEXT NOT NULL DEFAULT '',
    -- AutomationSpec.notify_when_done at the start of the run. A later change counts for the next run.
    notify_when_done BOOLEAN NOT NULL CHECK (notify_when_done IN (0, 1)),
    -- AutomationSpec.tidies_memory at the start of the run. A later change counts for the next run.
    tidies_memory BOOLEAN NOT NULL DEFAULT 0 CHECK (tidies_memory IN (0, 1)),
    -- Each worktree and each scratch folder that the run and the agents that it opened created, as a
    -- JSON list. Each element has "tab", the agent or the terminal that created it, and either
    -- "worktree": path with "repository": common Git directory and "branch": name, or "scratch": id. The
    -- element of an opened one also gets its "title" before the close of its tab. The cleanup removes an
    -- element with its folder. It adds "kept": reason to one that is still there, and also
    -- "stays_for_good" when no later cleanup tries again. The link between a tab and its folder is gone
    -- after the close.
    folders       TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(folders) AND json_type(folders) = 'array'),
    -- The Automations whose runs led to this one, as a JSON list of IDs.
    caused_by     TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(caused_by) AND json_type(caused_by) = 'array'),
    -- automations.agents of the version that the run started with. A call of the run cannot decide about one
    -- of these agents. A later change of the Automation changes nothing in this run.
    agents        TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(agents) AND json_type(agents) = 'array'),
    last_reply    TEXT NOT NULL DEFAULT '',
    failure       TEXT NOT NULL DEFAULT '', -- AutomationRun.failure.
    notice        TEXT NOT NULL DEFAULT '', -- AutomationRun.notice.
    -- AutomationRunAlertKind ordinal, FAILED or TIME_LIMIT. NULL means that nothing is left to show:
    -- the user opened it from its entry, dismissed it, continued the run, or closed its tab.
    alert         INTEGER CHECK (alert IS NULL OR typeof(alert) = 'integer') CHECK (alert BETWEEN 2 AND 3),
    added_lines   INTEGER NOT NULL DEFAULT 0,
    deleted_lines INTEGER NOT NULL DEFAULT 0,
    started_at    DATETIME NOT NULL,
    -- A finished run that works again loses this value. In a line without a run, it is the time of the last
    -- question or decision.
    ended_at      DATETIME,
    -- LeapMux closed the programs of the run, or they ended. An ended run without this value
    -- has an open program, in every state.
    released_at   DATETIME,
    -- The first input of the user to an agent of the run. Then the run has no time limit, and
    -- the cleanup leaves it alone.
    user_input_at DATETIME,
    cleaned_at    DATETIME, -- The cleanup is finished. Its tab is gone.
    CHECK ((ended_at IS NULL) = (status IN (1, 2))),
    CHECK (released_at IS NULL OR ended_at IS NOT NULL),
    CHECK (cleaned_at IS NULL OR released_at IS NOT NULL),
    CHECK ((status >= 7) = (tab_id = '')),
    CHECK (agent_id = '' OR terminal_id = ''),
    CHECK ((terminal_id = '') = (terminal_command = '')),
    CHECK (terminal_id <> '' OR (terminal_shell = '' AND command_exit_code IS NULL)),
    CHECK ((agent_id = '') = (input_id = '')),
    CHECK (status < 7 OR cleaned_at IS NOT NULL)
);
CREATE INDEX idx_automation_runs_open ON automation_runs(automation_id, sequence) WHERE released_at IS NULL;
CREATE INDEX idx_automation_runs_alert ON automation_runs(automation_id) WHERE alert IS NOT NULL;
CREATE INDEX idx_automation_runs_event ON automation_runs(automation_id, event_id, sequence DESC);
CREATE INDEX idx_automation_runs_newest ON automation_runs(automation_id, sequence DESC);
CREATE UNIQUE INDEX idx_automation_runs_tab ON automation_runs(tab_id) WHERE tab_id <> '';
CREATE UNIQUE INDEX idx_automation_runs_agent ON automation_runs(agent_id) WHERE agent_id <> '';

-- How many finished runs of each Automation stay. 0 keeps every run.
CREATE TABLE automation_settings (
    singleton  INTEGER PRIMARY KEY CHECK (singleton = 1),
    keep_runs  INTEGER NOT NULL DEFAULT 10 CHECK (typeof(keep_runs) = 'integer' AND keep_runs BETWEEN 0 AND 1000),
    updated_at DATETIME NOT NULL
);

-- Dedicated singleton for Worker usage configuration (isolated from worker_settings
-- so ClearDisplayName never wipes retention_days).
CREATE TABLE usage_settings (
    singleton      INTEGER PRIMARY KEY CHECK (singleton = 1),
    retention_days INTEGER NOT NULL DEFAULT 92
        CHECK (typeof(retention_days) = 'integer' AND retention_days >= 0),
    updated_at     DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

-- Canonical non-secret account/plan identities per AgentProvider.
-- TestAgentProviderColumnChecksMatchProto checks the agent_provider list.
CREATE TABLE usage_accounts (
    id             TEXT PRIMARY KEY NOT NULL CHECK (id <> ''),
    agent_provider INTEGER NOT NULL
        CHECK (typeof(agent_provider) = 'integer')
        CHECK (agent_provider IN (1, 2, 4, 6, 8, 10, 13, 14, 15, 16, 24, 27, 28, 30, 31)),
    identity_key   TEXT NOT NULL CHECK (identity_key <> ''),
    display_label  TEXT NOT NULL DEFAULT '',
    email_redacted TEXT NOT NULL DEFAULT '',
    plan_tier      TEXT NOT NULL DEFAULT '',
    auth_mode      TEXT NOT NULL DEFAULT '',
    org_name       TEXT NOT NULL DEFAULT '',
    updated_at     DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    UNIQUE (agent_provider, identity_key)
);

-- Deduplicated turn/request usage events with 5 mutually exclusive token buckets.
-- source_origin stores UsageSourceOrigin (1..2); cost_source stores UsageCostSource (1..6).
-- Only authoritative costs (PROVIDER_REPORTED, SERVER_ESTIMATE, CREDITS_ONLY) persist in
-- cost_usd_micros; non-authoritative rows store cost_source = 5 (UNPRICED) and resolve
-- catalog/override estimates dynamically at query time.
-- enum_column_numbering_test.go pins all enum ranges.
CREATE TABLE usage_events (
    id                          TEXT PRIMARY KEY NOT NULL CHECK (id <> ''),
    agent_provider              INTEGER NOT NULL
        CHECK (typeof(agent_provider) = 'integer')
        CHECK (agent_provider IN (1, 2, 4, 6, 8, 10, 13, 14, 15, 16, 24, 27, 28, 30, 31)),
    dedup_key                   TEXT NOT NULL CHECK (dedup_key <> ''),
    source_origin               INTEGER NOT NULL
        CHECK (typeof(source_origin) = 'integer')
        CHECK (source_origin BETWEEN 1 AND 2),
    agent_id                    TEXT NOT NULL DEFAULT '',
    agent_session_id            TEXT NOT NULL DEFAULT '',
    parent_session_id           TEXT NOT NULL DEFAULT '',
    subagent_role               TEXT NOT NULL DEFAULT '',
    account_id                  TEXT REFERENCES usage_accounts(id) ON DELETE SET NULL,
    model_id                    TEXT NOT NULL DEFAULT '',
    serving_model_id            TEXT NOT NULL DEFAULT '',
    working_dir                 TEXT NOT NULL DEFAULT '',
    workspace_hint              TEXT NOT NULL DEFAULT '',
    occurred_at                 DATETIME NOT NULL,
    uncached_input_tokens       INTEGER NOT NULL DEFAULT 0 CHECK (typeof(uncached_input_tokens) = 'integer' AND uncached_input_tokens >= 0),
    cache_read_tokens           INTEGER NOT NULL DEFAULT 0 CHECK (typeof(cache_read_tokens) = 'integer' AND cache_read_tokens >= 0),
    cache_write_tokens          INTEGER NOT NULL DEFAULT 0 CHECK (typeof(cache_write_tokens) = 'integer' AND cache_write_tokens >= 0),
    non_reasoning_output_tokens INTEGER NOT NULL DEFAULT 0 CHECK (typeof(non_reasoning_output_tokens) = 'integer' AND non_reasoning_output_tokens >= 0),
    reasoning_tokens            INTEGER NOT NULL DEFAULT 0 CHECK (typeof(reasoning_tokens) = 'integer' AND reasoning_tokens >= 0),
    cost_usd_micros             INTEGER NOT NULL DEFAULT 0 CHECK (typeof(cost_usd_micros) = 'integer' AND cost_usd_micros >= 0),
    cost_source                 INTEGER NOT NULL
        CHECK (typeof(cost_source) = 'integer')
        CHECK (cost_source BETWEEN 1 AND 6),
    credits_amount_micros       INTEGER NOT NULL DEFAULT 0 CHECK (typeof(credits_amount_micros) = 'integer' AND credits_amount_micros >= 0),
    credits_unit                TEXT NOT NULL DEFAULT '',
    latency_ms                  INTEGER NOT NULL DEFAULT 0 CHECK (typeof(latency_ms) = 'integer' AND latency_ms >= 0),
    ttft_ms                     INTEGER NOT NULL DEFAULT 0 CHECK (typeof(ttft_ms) = 'integer' AND ttft_ms >= 0),
    is_overage                  INTEGER NOT NULL DEFAULT 0 CHECK (is_overage IN (0, 1)),
    UNIQUE (agent_provider, dedup_key)
);
CREATE INDEX idx_usage_events_occurred ON usage_events(occurred_at, agent_provider);
CREATE INDEX idx_usage_events_session ON usage_events(agent_provider, agent_session_id, occurred_at);
CREATE INDEX idx_usage_events_parent_session ON usage_events(agent_provider, parent_session_id)
    WHERE parent_session_id <> '';

-- Pre-aggregated UTC-hour rollups for sub-50ms 30d/90d/custom queries across any client timezone.
-- Keyed by cost_source so authoritative costs stay separate from UNPRICED rows resolved at query time.
CREATE TABLE usage_hourly_rollups (
    utc_hour_bucket             TEXT NOT NULL CHECK (utc_hour_bucket <> ''),
    agent_provider              INTEGER NOT NULL
        CHECK (typeof(agent_provider) = 'integer')
        CHECK (agent_provider IN (1, 2, 4, 6, 8, 10, 13, 14, 15, 16, 24, 27, 28, 30, 31)),
    account_id                  TEXT NOT NULL DEFAULT '',
    model_id                    TEXT NOT NULL DEFAULT '',
    serving_model_id            TEXT NOT NULL DEFAULT '',
    working_dir                 TEXT NOT NULL DEFAULT '',
    workspace_hint              TEXT NOT NULL DEFAULT '',
    source_origin               INTEGER NOT NULL
        CHECK (typeof(source_origin) = 'integer')
        CHECK (source_origin BETWEEN 1 AND 2),
    cost_source                 INTEGER NOT NULL
        CHECK (typeof(cost_source) = 'integer')
        CHECK (cost_source BETWEEN 1 AND 6),
    uncached_input_tokens       INTEGER NOT NULL DEFAULT 0 CHECK (typeof(uncached_input_tokens) = 'integer' AND uncached_input_tokens >= 0),
    cache_read_tokens           INTEGER NOT NULL DEFAULT 0 CHECK (typeof(cache_read_tokens) = 'integer' AND cache_read_tokens >= 0),
    cache_write_tokens          INTEGER NOT NULL DEFAULT 0 CHECK (typeof(cache_write_tokens) = 'integer' AND cache_write_tokens >= 0),
    non_reasoning_output_tokens INTEGER NOT NULL DEFAULT 0 CHECK (typeof(non_reasoning_output_tokens) = 'integer' AND non_reasoning_output_tokens >= 0),
    reasoning_tokens            INTEGER NOT NULL DEFAULT 0 CHECK (typeof(reasoning_tokens) = 'integer' AND reasoning_tokens >= 0),
    cost_usd_micros             INTEGER NOT NULL DEFAULT 0 CHECK (typeof(cost_usd_micros) = 'integer' AND cost_usd_micros >= 0),
    turn_count                  INTEGER NOT NULL DEFAULT 0 CHECK (typeof(turn_count) = 'integer' AND turn_count >= 0),
    subagent_tokens             INTEGER NOT NULL DEFAULT 0 CHECK (typeof(subagent_tokens) = 'integer' AND subagent_tokens >= 0),
    overage_tokens              INTEGER NOT NULL DEFAULT 0 CHECK (typeof(overage_tokens) = 'integer' AND overage_tokens >= 0),
    zero_cache_turns            INTEGER NOT NULL DEFAULT 0 CHECK (typeof(zero_cache_turns) = 'integer' AND zero_cache_turns >= 0),
    credits_amount_micros       INTEGER NOT NULL DEFAULT 0 CHECK (typeof(credits_amount_micros) = 'integer' AND credits_amount_micros >= 0),
    credits_unit                TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (utc_hour_bucket, agent_provider, account_id, model_id, serving_model_id, working_dir, source_origin, cost_source)
);
CREATE INDEX idx_usage_hourly_rollups_provider_hour
    ON usage_hourly_rollups(agent_provider, utc_hour_bucket);

-- Latest quota / rate-limit / balance snapshot per (agent_provider, account_id, bucket_key).
-- primitive_kind (1..3), status (1..4), source_provenance (1..5) store proto ordinals.
CREATE TABLE usage_quota_snapshots (
    agent_provider       INTEGER NOT NULL
        CHECK (typeof(agent_provider) = 'integer')
        CHECK (agent_provider IN (1, 2, 4, 6, 8, 10, 13, 14, 15, 16, 24, 27, 28, 30, 31)),
    account_id           TEXT NOT NULL DEFAULT '',
    bucket_key           TEXT NOT NULL CHECK (bucket_key <> ''),
    primitive_kind       INTEGER NOT NULL
        CHECK (typeof(primitive_kind) = 'integer')
        CHECK (primitive_kind BETWEEN 1 AND 3),
    label                TEXT NOT NULL DEFAULT '',
    rate_limit_type      TEXT NOT NULL DEFAULT '',
    utilization          REAL,
    amount_used_micros   INTEGER NOT NULL DEFAULT 0 CHECK (typeof(amount_used_micros) = 'integer' AND amount_used_micros >= 0),
    amount_limit_micros  INTEGER NOT NULL DEFAULT 0 CHECK (typeof(amount_limit_micros) = 'integer' AND amount_limit_micros >= 0),
    amount_remaining_micros INTEGER CHECK (amount_remaining_micros IS NULL OR (typeof(amount_remaining_micros) = 'integer' AND amount_remaining_micros >= 0)),
    amount_currency      TEXT NOT NULL DEFAULT '',
    status               INTEGER NOT NULL
        CHECK (typeof(status) = 'integer')
        CHECK (status BETWEEN 1 AND 4),
    resets_at            DATETIME,
    resets_on            TEXT NOT NULL DEFAULT '',
    is_using_overage     INTEGER NOT NULL DEFAULT 0 CHECK (is_using_overage IN (0, 1)),
    is_unlimited         INTEGER NOT NULL DEFAULT 0 CHECK (is_unlimited IN (0, 1)),
    source_provenance    INTEGER NOT NULL
        CHECK (typeof(source_provenance) = 'integer')
        CHECK (source_provenance BETWEEN 1 AND 5),
    window_duration_secs INTEGER NOT NULL DEFAULT 0 CHECK (typeof(window_duration_secs) = 'integer' AND window_duration_secs >= 0),
    banked_resets        INTEGER NOT NULL DEFAULT 0 CHECK (typeof(banked_resets) = 'integer' AND banked_resets >= 0),
    observed_at          DATETIME NOT NULL,
    PRIMARY KEY (agent_provider, account_id, bucket_key)
);

-- Incremental resumable scanner cursors per provider and source path.
CREATE TABLE usage_scan_cursors (
    agent_provider INTEGER NOT NULL
        CHECK (typeof(agent_provider) = 'integer')
        CHECK (agent_provider IN (1, 2, 4, 6, 8, 10, 13, 14, 15, 16, 24, 27, 28, 30, 31)),
    source_path    TEXT NOT NULL CHECK (source_path <> ''),
    byte_offset    INTEGER NOT NULL DEFAULT 0 CHECK (typeof(byte_offset) = 'integer' AND byte_offset >= 0),
    file_mtime_ns  INTEGER NOT NULL DEFAULT 0 CHECK (typeof(file_mtime_ns) = 'integer' AND file_mtime_ns >= 0),
    guard_hash     TEXT NOT NULL DEFAULT '',
    last_rowid     INTEGER NOT NULL DEFAULT 0 CHECK (typeof(last_rowid) = 'integer' AND last_rowid >= 0),
    updated_at     DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (agent_provider, source_path)
);

-- Per-provider local history scan opt-in state. consent stores UsageScanConsent (1..3).
CREATE TABLE usage_provider_scan_prefs (
    agent_provider  INTEGER PRIMARY KEY NOT NULL
        CHECK (typeof(agent_provider) = 'integer')
        CHECK (agent_provider IN (1, 2, 4, 6, 8, 10, 13, 14, 15, 16, 24, 27, 28, 30, 31)),
    consent         INTEGER NOT NULL DEFAULT 1
        CHECK (typeof(consent) = 'integer')
        CHECK (consent BETWEEN 1 AND 3),
    last_scanned_at DATETIME,
    last_error      TEXT NOT NULL DEFAULT '',
    updated_at      DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

-- User-configured per-model pricing overrides and model alias mappings.
CREATE TABLE usage_price_overrides (
    model_pattern                  TEXT PRIMARY KEY NOT NULL CHECK (model_pattern <> ''),
    alias_target                   TEXT NOT NULL DEFAULT '',
    input_usd_per_mtok_micros      INTEGER NOT NULL DEFAULT 0 CHECK (typeof(input_usd_per_mtok_micros) = 'integer' AND input_usd_per_mtok_micros >= 0),
    cache_read_usd_per_mtok_micros INTEGER NOT NULL DEFAULT 0 CHECK (typeof(cache_read_usd_per_mtok_micros) = 'integer' AND cache_read_usd_per_mtok_micros >= 0),
    cache_write_usd_per_mtok_micros INTEGER NOT NULL DEFAULT 0 CHECK (typeof(cache_write_usd_per_mtok_micros) = 'integer' AND cache_write_usd_per_mtok_micros >= 0),
    output_usd_per_mtok_micros     INTEGER NOT NULL DEFAULT 0 CHECK (typeof(output_usd_per_mtok_micros) = 'integer' AND output_usd_per_mtok_micros >= 0),
    reasoning_usd_per_mtok_micros  INTEGER NOT NULL DEFAULT 0 CHECK (typeof(reasoning_usd_per_mtok_micros) = 'integer' AND reasoning_usd_per_mtok_micros >= 0),
    updated_at                     DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

-- Per-provider quota refresh cache and rate-limit backoff state persisted across Worker restarts.
CREATE TABLE usage_quota_refresh_state (
    agent_provider       INTEGER PRIMARY KEY NOT NULL
        CHECK (typeof(agent_provider) = 'integer')
        CHECK (agent_provider IN (1, 2, 4, 6, 8, 10, 13, 14, 15, 16, 24, 27, 28, 30, 31)),
    last_fetched_at      DATETIME,
    retry_after          DATETIME,
    consecutive_failures INTEGER NOT NULL DEFAULT 0
        CHECK (typeof(consecutive_failures) = 'integer' AND consecutive_failures >= 0),
    last_error           TEXT NOT NULL DEFAULT '',
    updated_at           DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

CREATE TABLE agent_failovers (
  id TEXT PRIMARY KEY CHECK (id <> ''),
  request_id TEXT NOT NULL CHECK (request_id <> ''),
  owner_user_id TEXT NOT NULL CHECK (owner_user_id <> ''),
  worker_id TEXT NOT NULL CHECK (worker_id <> ''),
  hub_authority_id TEXT NOT NULL CHECK (hub_authority_id <> ''),
  old_agent_id TEXT NOT NULL CHECK (old_agent_id <> ''),
  new_agent_id TEXT NOT NULL UNIQUE CHECK (new_agent_id <> ''),
  -- AgentProvider and AgentFailoverState ordinals. TestEnumColumnsRejectFractionalOrdinals verifies the columns.
  target_provider INTEGER NOT NULL CHECK (typeof(target_provider) = 'integer') CHECK (target_provider IN (1, 2, 4, 6, 8, 10, 13, 14, 15, 16, 24, 27, 28, 30, 31)),
  state INTEGER NOT NULL CHECK (typeof(state) = 'integer') CHECK (state BETWEEN 1 AND 6),
  request_payload BLOB NOT NULL,
  publication_request BLOB,
  response_payload BLOB,
  error_text TEXT NOT NULL DEFAULT '',
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  updated_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  UNIQUE (owner_user_id, worker_id, hub_authority_id, request_id)
);
CREATE UNIQUE INDEX idx_agent_failovers_open_source
  ON agent_failovers(owner_user_id, worker_id, hub_authority_id, old_agent_id) WHERE state BETWEEN 1 AND 4;

CREATE TABLE browser_profiles (
  id TEXT PRIMARY KEY CHECK (id <> ''),
  owner_user_id TEXT NOT NULL CHECK (owner_user_id <> ''),
  name TEXT NOT NULL CHECK (name <> ''),
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  updated_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  deleting BOOLEAN NOT NULL DEFAULT FALSE CHECK (deleting IN (0, 1)),
  UNIQUE (owner_user_id, name)
);
CREATE TABLE browser_profile_reservations (
  profile_id TEXT PRIMARY KEY REFERENCES browser_profiles(id) ON DELETE RESTRICT,
  tab_id TEXT NOT NULL UNIQUE CHECK (tab_id <> ''),
  releasing BOOLEAN NOT NULL DEFAULT FALSE CHECK (releasing IN (0, 1))
);

CREATE TABLE automation_webhook_secrets (
  automation_id TEXT NOT NULL REFERENCES automations(id) ON DELETE CASCADE,
  event_id TEXT NOT NULL CHECK (event_id <> ''),
  secret_bytes BLOB NOT NULL CHECK (length(secret_bytes) >= 16),
  updated_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  PRIMARY KEY (automation_id, event_id)
);

CREATE TABLE automation_webhook_deliveries (
  id TEXT PRIMARY KEY CHECK (id <> ''),
  automation_id TEXT NOT NULL REFERENCES automations(id) ON DELETE CASCADE,
  event_id TEXT NOT NULL CHECK (event_id <> ''),
  delivery_key TEXT NOT NULL DEFAULT '',
  -- Protobuf ordinals. The enum column tests pin both ranges.
  mode INTEGER NOT NULL CHECK (typeof(mode) = 'integer') CHECK (mode BETWEEN 1 AND 2),
  status INTEGER NOT NULL CHECK (typeof(status) = 'integer') CHECK (status BETWEEN 1 AND 7),
  detail TEXT NOT NULL DEFAULT '',
  run_id TEXT NOT NULL DEFAULT '',
  received_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE TABLE automation_mailbox_receipts (
  mailbox_id TEXT PRIMARY KEY CHECK (mailbox_id <> ''),
  expires_at DATETIME NOT NULL
);
CREATE INDEX idx_automation_mailbox_receipts_expires ON automation_mailbox_receipts(expires_at);
CREATE INDEX idx_automation_webhook_deliveries_lookup
  ON automation_webhook_deliveries(automation_id, event_id, received_at DESC);
CREATE INDEX idx_automation_webhook_deliveries_dedup
  ON automation_webhook_deliveries(automation_id, event_id, delivery_key)
  WHERE delivery_key <> '';
CREATE INDEX idx_automation_webhook_deliveries_received
  ON automation_webhook_deliveries(received_at);

CREATE TABLE web_push_vapid_keys (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  public_key BLOB NOT NULL CHECK (length(public_key) = 65),
  private_key BLOB NOT NULL CHECK (length(private_key) = 32),
  subject TEXT NOT NULL CHECK (subject <> ''),
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

CREATE TABLE web_push_subscriptions (
  id TEXT PRIMARY KEY CHECK (id <> ''),
  owner_user_id TEXT NOT NULL CHECK (owner_user_id <> ''),
  endpoint TEXT NOT NULL UNIQUE CHECK (endpoint <> ''),
  p256dh BLOB NOT NULL CHECK (length(p256dh) = 65),
  auth BLOB NOT NULL CHECK (length(auth) = 16),
  label TEXT NOT NULL DEFAULT '',
  user_agent TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  last_sent_at DATETIME,
  last_error TEXT NOT NULL DEFAULT ''
);

CREATE TABLE messaging_action_tokens (
  token TEXT PRIMARY KEY CHECK (token <> ''),
  channel_id TEXT NOT NULL CHECK (channel_id <> ''),
  agent_id TEXT NOT NULL CHECK (agent_id <> ''),
  request_id TEXT NOT NULL CHECK (request_id <> ''),
  claim_token TEXT NOT NULL CHECK (claim_token <> ''),
  action TEXT NOT NULL CHECK (action <> ''),
  option_value TEXT NOT NULL DEFAULT '',
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  expires_at DATETIME NOT NULL
);
CREATE INDEX idx_messaging_action_tokens_expires ON messaging_action_tokens(expires_at);

CREATE TABLE messaging_sent_cards (
  channel_id TEXT NOT NULL CHECK (channel_id <> ''),
  agent_id TEXT NOT NULL CHECK (agent_id <> ''),
  request_id TEXT NOT NULL CHECK (request_id <> ''),
  claim_token TEXT NOT NULL CHECK (claim_token <> ''),
  external_channel_id TEXT NOT NULL CHECK (external_channel_id <> ''),
  external_message_id TEXT NOT NULL CHECK (external_message_id <> ''),
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  PRIMARY KEY (channel_id, agent_id, request_id, claim_token)
);
CREATE INDEX idx_messaging_sent_cards_created ON messaging_sent_cards(created_at);

-- Transactional dirty queue for the disposable search index (<dataDir>/search/search.db).
-- Guarded by enum_column_numbering_test.go against leapmux.v1.SearchDirtyKind (1..6).
CREATE TABLE search_dirty (
    ticket INTEGER PRIMARY KEY AUTOINCREMENT,
    kind INTEGER NOT NULL
        CHECK (typeof(kind) = 'integer' AND kind BETWEEN 1 AND 6),
    source_id TEXT NOT NULL CHECK (source_id <> ''),
    UNIQUE (kind, source_id)
);
CREATE INDEX idx_search_dirty_kind_ticket
    ON search_dirty(kind, ticket DESC);

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_messages_insert
AFTER INSERT ON messages
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (1, NEW.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_messages_update
AFTER UPDATE OF seq, content, content_compression, supplemental_content,
    supplemental_content_compression, supplemental_revision, assembled_kind,
    completion, landmark_kind, transcript_only ON messages
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (1, NEW.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_messages_delete
AFTER DELETE ON messages
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (1, OLD.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_artifact_revisions_insert
AFTER INSERT ON artifact_revisions
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (2, NEW.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_artifact_revisions_update
AFTER UPDATE OF title, summary, source_path, working_dir, snapshot_id ON artifact_revisions
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (2, NEW.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_artifact_revisions_delete
AFTER DELETE ON artifact_revisions
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (2, OLD.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_artifact_families_insert
AFTER INSERT ON artifact_families
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (3, NEW.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_artifact_families_update
AFTER UPDATE OF hidden_from_library_at, latest_revision_id, parent_group_id,
    group_relative_path, source_path, working_dir ON artifact_families
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (3, NEW.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_artifact_families_delete
AFTER DELETE ON artifact_families
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (3, OLD.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_artifact_groups_insert
AFTER INSERT ON artifact_groups
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (4, NEW.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_artifact_groups_update
AFTER UPDATE OF title, summary, relative_path, parent_group_id, hidden_from_library_at ON artifact_groups
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (4, NEW.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_artifact_groups_delete
AFTER DELETE ON artifact_groups
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (4, OLD.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_agents_update
AFTER UPDATE OF closed_at, workspace_archived, workspace_id, title, plan_title, replaces_agent_id, replaced_by_agent_id ON agents
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (5, NEW.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_agents_delete
AFTER DELETE ON agents
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (5, OLD.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_terminals_update
AFTER UPDATE OF workspace_archived ON terminals
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (6, NEW.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_search_dirty_terminals_delete
AFTER DELETE ON terminals
BEGIN
    INSERT INTO search_dirty (kind, source_id) VALUES (6, OLD.id)
    ON CONFLICT (kind, source_id) DO UPDATE SET ticket = excluded.ticket;
END;
-- +goose StatementEnd

-- Singleton Computer Use policy and local opt-in ceiling for this Worker.
-- local_opt_in_ceiling and policy_mode store ComputerPolicyMode ordinals (1..3; pinned in enum_column_numbering_test.go).
CREATE TABLE computer_policy (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    local_opt_in_ceiling INTEGER NOT NULL CHECK (typeof(local_opt_in_ceiling) = 'integer') CHECK (local_opt_in_ceiling BETWEEN 1 AND 3) DEFAULT 1,
    policy_mode INTEGER NOT NULL CHECK (typeof(policy_mode) = 'integer') CHECK (policy_mode BETWEEN 1 AND 3) DEFAULT 1,
    panic_hotkey TEXT NOT NULL DEFAULT 'Ctrl+Alt+Escape',
    allow_openh264_download INTEGER NOT NULL CHECK (typeof(allow_openh264_download) = 'integer') CHECK (allow_openh264_download IN (0, 1)) DEFAULT 1,
    wayland_restore_token TEXT NOT NULL DEFAULT '',
    updated_at DATETIME NOT NULL
);

-- Redacted Computer Use audit trail. Never stores raw typed text, secrets, or clipboard contents.
-- actor_kind stores ComputerAuditActorKind (1..4); event_kind stores ComputerAuditEventKind (1..9). enum_column_numbering_test.go pins both ranges.
-- tab_id is empty for an event that concerns no tab, such as a change of the policy.
CREATE TABLE computer_audit_log (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    occurred_unix_ms INTEGER NOT NULL,
    tab_id TEXT NOT NULL DEFAULT '' CHECK (length(tab_id) <= 128),
    actor_kind INTEGER NOT NULL CHECK (typeof(actor_kind) = 'integer') CHECK (actor_kind BETWEEN 1 AND 4),
    actor_id TEXT NOT NULL DEFAULT '',
    event_kind INTEGER NOT NULL CHECK (typeof(event_kind) = 'integer') CHECK (event_kind BETWEEN 1 AND 9),
    surface_app TEXT NOT NULL DEFAULT '',
    detail TEXT NOT NULL DEFAULT '',
    session_generation INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_computer_audit_log_occurred ON computer_audit_log(occurred_unix_ms);

-- +goose Down
DROP TRIGGER IF EXISTS trg_search_dirty_terminals_delete;
DROP TRIGGER IF EXISTS trg_search_dirty_terminals_update;
DROP TRIGGER IF EXISTS trg_search_dirty_agents_delete;
DROP TRIGGER IF EXISTS trg_search_dirty_agents_update;
DROP TRIGGER IF EXISTS trg_search_dirty_artifact_groups_delete;
DROP TRIGGER IF EXISTS trg_search_dirty_artifact_groups_update;
DROP TRIGGER IF EXISTS trg_search_dirty_artifact_groups_insert;
DROP TRIGGER IF EXISTS trg_search_dirty_artifact_families_delete;
DROP TRIGGER IF EXISTS trg_search_dirty_artifact_families_update;
DROP TRIGGER IF EXISTS trg_search_dirty_artifact_families_insert;
DROP TRIGGER IF EXISTS trg_search_dirty_artifact_revisions_delete;
DROP TRIGGER IF EXISTS trg_search_dirty_artifact_revisions_update;
DROP TRIGGER IF EXISTS trg_search_dirty_artifact_revisions_insert;
DROP TRIGGER IF EXISTS trg_search_dirty_messages_delete;
DROP TRIGGER IF EXISTS trg_search_dirty_messages_update;
DROP TRIGGER IF EXISTS trg_search_dirty_messages_insert;
DROP TABLE IF EXISTS search_dirty;
DROP TABLE IF EXISTS computer_audit_log;
DROP TABLE IF EXISTS computer_policy;
DROP TABLE IF EXISTS messaging_sent_cards;
DROP TABLE IF EXISTS messaging_action_tokens;
DROP TABLE IF EXISTS web_push_subscriptions;
DROP TABLE IF EXISTS web_push_vapid_keys;
DROP TABLE IF EXISTS automation_mailbox_receipts;
DROP TABLE IF EXISTS automation_webhook_deliveries;
DROP TABLE IF EXISTS automation_webhook_secrets;
DROP TABLE IF EXISTS browser_profile_reservations;
DROP TABLE IF EXISTS browser_profiles;
DROP TABLE IF EXISTS agent_failovers;
DROP TABLE IF EXISTS usage_quota_refresh_state;
DROP TABLE IF EXISTS usage_price_overrides;
DROP TABLE IF EXISTS usage_provider_scan_prefs;
DROP TABLE IF EXISTS usage_scan_cursors;
DROP TABLE IF EXISTS usage_quota_snapshots;
DROP TABLE IF EXISTS usage_hourly_rollups;
DROP TABLE IF EXISTS usage_events;
DROP TABLE IF EXISTS usage_accounts;
DROP TABLE IF EXISTS usage_settings;
DROP TABLE IF EXISTS automation_runs;
DROP TABLE IF EXISTS automation_events;
DROP TABLE IF EXISTS automation_snoozes;
DROP TABLE IF EXISTS automation_replaced_specs;
DROP TABLE IF EXISTS automation_settings;
DROP TABLE IF EXISTS automations;
DROP TABLE IF EXISTS side_chat_steps;
DROP TABLE IF EXISTS side_chat_turns;
DROP TABLE IF EXISTS side_chats;
DROP TABLE IF EXISTS review_draft_comment_attachments;
DROP TABLE IF EXISTS review_draft_comments;
DROP TABLE IF EXISTS review_marks;
DROP TABLE IF EXISTS tab_attention;
DROP TABLE IF EXISTS worker_settings;
DROP TABLE IF EXISTS provider_option_catalogs;
DROP TABLE IF EXISTS artifact_group_publication_receipts;
DROP TABLE IF EXISTS artifact_group_tab_refs;
DROP TABLE IF EXISTS artifact_group_message_refs;
DROP TABLE IF EXISTS artifact_publication_receipts;
DROP TABLE IF EXISTS artifact_tab_refs;
DROP TABLE IF EXISTS artifact_discovery_identities;
DROP TABLE IF EXISTS artifact_message_refs;
DROP TABLE IF EXISTS artifact_revision_links;
DROP TRIGGER IF EXISTS trg_artifact_revisions_after_update_created_at;
DROP TRIGGER IF EXISTS trg_artifact_revisions_after_insert;
DROP TABLE IF EXISTS artifact_revisions;
DROP TABLE IF EXISTS artifact_snapshot_computer_provenance;
DROP TABLE IF EXISTS artifact_snapshot_provenance;
DROP TABLE IF EXISTS artifact_snapshots;
DROP TABLE IF EXISTS artifact_families;
DROP TABLE IF EXISTS artifact_groups;
DROP TABLE IF EXISTS ssh_hosts;
DROP TRIGGER IF EXISTS semantic_event_agent_closed;
DROP TRIGGER IF EXISTS semantic_event_terminal_closed;
DROP TABLE IF EXISTS semantic_event_entries;
DROP TABLE IF EXISTS semantic_event_feed_heads;
DROP TABLE IF EXISTS semantic_event_tails;
DROP TABLE IF EXISTS semantic_event_journal;
DROP TABLE IF EXISTS tab_creations;
DROP VIEW IF EXISTS tab_locations;
DROP TABLE IF EXISTS agent_background_tasks;
DROP INDEX IF EXISTS idx_agents_closed_resume_handle;
DROP INDEX IF EXISTS idx_agents_open_resume_handle;
DROP INDEX IF EXISTS idx_agents_spawn_span;
DROP INDEX IF EXISTS idx_agents_provisional_spawn;
DROP INDEX IF EXISTS idx_agents_spawned_by;
DROP INDEX IF EXISTS idx_agents_parent;
DROP TABLE IF EXISTS agent_todos;
DROP TABLE IF EXISTS worker_tab_payloads;
DROP TABLE IF EXISTS terminals;
DROP VIEW IF EXISTS worktree_tab_liveness;
DROP TABLE IF EXISTS worktree_tabs;
DROP TABLE IF EXISTS worktrees;
DROP VIEW IF EXISTS auto_review_approvals;
DROP TABLE IF EXISTS auto_review_approval_payloads;
DROP TABLE IF EXISTS agent_input_queue_attachments;
DROP TABLE IF EXISTS agent_input_queue_removed;
DROP TABLE IF EXISTS agent_input_queue_items;
DROP TABLE IF EXISTS agent_input_queue_state;
DROP TRIGGER IF EXISTS trg_agents_memory_session;
DROP VIEW IF EXISTS agent_memory_present;
DROP TABLE IF EXISTS agent_memory_objects;
DROP TABLE IF EXISTS agent_memory_sessions;
DROP TABLE IF EXISTS agent_turn_ends;
DROP TABLE IF EXISTS native_agent_reply_items;
DROP TABLE IF EXISTS native_agent_reply_turns;
DROP TABLE IF EXISTS native_agent_inputs;
DROP TABLE IF EXISTS agent_message_retractions;
DROP VIEW IF EXISTS control_response_answers;
DROP TABLE IF EXISTS control_response_payloads;
DROP TABLE IF EXISTS control_deliveries;
DROP TABLE IF EXISTS control_requests;
DROP TRIGGER IF EXISTS trg_messages_seq_hwm_update;
DROP TRIGGER IF EXISTS trg_messages_seq_hwm_insert;
DROP TABLE IF EXISTS messages;
DROP TABLE IF EXISTS agents;
DROP TABLE IF EXISTS memory_branch_tips;
DROP TABLE IF EXISTS memory_incorporations;
DROP TABLE IF EXISTS repository_identities;
DROP TABLE IF EXISTS account_outbox;
DROP TABLE IF EXISTS account_object_versions;
DROP TABLE IF EXISTS account_objects;
DROP TABLE IF EXISTS account_store;
DROP TABLE IF EXISTS scratch_folders;
DROP TABLE IF EXISTS checkout_pin_payloads;
DROP TABLE IF EXISTS sidebar_location_key;
