-- +goose Up

-- Binary collation is declared per-table (COLLATE=utf8mb4_bin) so every string
-- column -- ids and FK columns alike -- collates byte-wise (case-sensitive),
-- keeping cross-table FK collations consistent. SET NAMES alone cannot do this:
-- it sets the *session* collation, not the column collation the tables inherit.
-- Every CREATE TABLE here and in future migrations MUST carry
-- COLLATE=utf8mb4_bin: a table without it silently inherits the server or
-- database default (typically case-INsensitive), breaking the byte-wise id
-- tiebreak ordering and FK collation consistency. Enforced by
-- TestEveryCreateTableDeclaresBinaryCollation (schema_internal_test.go), which
-- scans every migration file in this directory, and by its live twin
-- TestMySQLBinaryCollationLive (needs Docker). See
-- https://github.com/leapmux/leapmux/issues/300. The database-level default
-- is intentionally left to the operator (the app connects to a pre-created
-- database and owns only its tables).
-- Username/email/display-name case-insensitivity is handled at the application
-- layer (NormalizeUsername/NormalizeEmail lowercases on write and lookup).
--
-- TEXT/BLOB columns intentionally carry NO DEFAULT, unlike their sqlite/
-- postgres twins: MySQL only allows the expression form -- DEFAULT ('') --
-- on TEXT/BLOB, and TiDB (which runs this same migration) rejects that
-- form outright. Every INSERT must therefore supply these columns
-- explicitly.
SET NAMES utf8mb4 COLLATE utf8mb4_bin;

-- Users
-- users.id carries CHECK (id <> '') because it is the parent key every
-- owner-keyed row hangs off. store.CreateUserParams.Validate refuses a blank id
-- at the Go API, but that closes only the store as a route to the shape; raw SQL
-- (an operator repair script, a restored file, a seed) could still land one, and
-- from there every REFERENCES users(id) below would point at it without
-- complaint. The CHECK is what makes the blank-owner family unrepresentable
-- rather than merely unreachable through one API.
--
-- NOTE: enforced on SQLite, PostgreSQL, CockroachDB and YugabyteDB. TiDB parses
-- and IGNORES CHECK constraints unless tidb_enable_check_constraint is ON --
-- see mysql.go, which sets it alongside tidb_enable_foreign_key.
CREATE TABLE users (
    id             VARCHAR(255) PRIMARY KEY CHECK (id <> ''),
    username       VARCHAR(255) NOT NULL,
    password_hash  BLOB NOT NULL,
    display_name   TEXT NOT NULL,
    -- Unicode-casefolded (Go strings.ToLower) copy of display_name, maintained on
    -- every write, so admin SearchUsers matches non-ASCII names case-insensitively
    -- and identically across SQLite/Postgres/MySQL (SQLite folds only ASCII, so a
    -- plain LIKE on this pre-folded column keeps the three dialects in agreement).
    display_name_folded      VARCHAR(255) NOT NULL DEFAULT '',
    email                    VARCHAR(255) NOT NULL DEFAULT '',
    email_verified           BOOLEAN NOT NULL DEFAULT FALSE,
    pending_email            VARCHAR(255) NOT NULL DEFAULT '',
    -- Keystore-encrypted verification code (6-char form, no hyphen, drawn from
    -- verifycode.Charset). NULL when no verification is pending.
    pending_email_token      BLOB,
    pending_email_expires_at DATETIME(3),
    -- Counts attempts against the active pending_email_token. Reset to 0
    -- whenever a new token is issued; force-expires the token at >5.
    pending_email_attempts   INT NOT NULL DEFAULT 0,
    -- When the pending-mail gate opens again: the mint arms it one
    -- resend cooldown ahead, a failed-send clear one failure window
    -- ahead, and every other clear NULLs it. The gate reads this, never
    -- the expiry -- ConsumeVerificationAttempt force-expires a burned
    -- code by moving the expiry to now, and a derivation would then read
    -- a brand-new burned code as cooled down and re-mint inside the
    -- cooldown.
    pending_email_unblocked_at    DATETIME(3),
    -- When pending_email was last written or had its code cleared.
    -- ClearStalePendingEmails compares this column (not users.updated_at) to
    -- reap abandoned codeless addresses, so unrelated user writes such as
    -- UpdatePrefs cannot reset the retention clock.
    pending_email_updated_at      DATETIME(3),
    -- Account-recovery break-glass: token stored hashed (SHA-256 hex).
    pending_recovery_token      VARCHAR(64) NOT NULL DEFAULT '',
    pending_recovery_expires_at DATETIME(3),
    pending_recovery_attempts   INT NOT NULL DEFAULT 0,
    -- When the recovery gate opens again; see
    -- pending_email_unblocked_at for the semantics
    -- (ConsumeRecoveryAttemptByToken force-expires the same way).
    pending_recovery_unblocked_at DATETIME(3),
    -- Whether this account is EXEMPT from the first-credential rule -- not
    -- whether a password works. The solo bootstrap sets it true with an empty
    -- hash, which is exactly what routes solo past a rule no solo account could
    -- satisfy. "Can this account sign in with a password?" is a different
    -- question, answered by store.User.HasUsablePassword() from the stored hash.
    first_credential_exempt             BOOLEAN NOT NULL DEFAULT TRUE,
    is_admin                 BOOLEAN NOT NULL DEFAULT FALSE,
    prefs          MEDIUMBLOB,
    created_at     DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at     DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    -- Monotonic credential epoch. Sessions and bearer rows copy this
    -- value when issued; user-wide revocation increments it so stale
    -- credentials fail without depending on timestamp precision or
    -- cross-host clock agreement. Each increment also records a durable
    -- user-token revocation event, which closes cookie channels and evicts
    -- bearer caches across hub processes.
    auth_generation          BIGINT NOT NULL DEFAULT 0,
    deleted_at     DATETIME(3),
    -- Generated columns for partial unique index emulation
    active_username VARCHAR(255) GENERATED ALWAYS AS (CASE WHEN deleted_at IS NULL THEN username ELSE NULL END) STORED,
    active_email    VARCHAR(255) GENERATED ALWAYS AS (CASE WHEN deleted_at IS NULL AND email != '' THEN email ELSE NULL END) STORED
) COLLATE=utf8mb4_bin;
CREATE UNIQUE INDEX idx_users_active_username ON users(active_username);
CREATE UNIQUE INDEX idx_users_active_email ON users(active_email);
CREATE INDEX idx_users_deleted_at ON users(deleted_at);
CREATE INDEX idx_users_created_at ON users(created_at DESC, id DESC);
-- Verification codes are looked up per-user (the session identifies who),
-- so no global token index is needed. Index expiry instead, for cleanup.
CREATE INDEX idx_users_pending_email_expires_at ON users(pending_email_expires_at);
-- Recovery tokens are looked up by hash on complete. MySQL has no
-- partial indexes, so this covers every row (empty token is the common case).
CREATE INDEX idx_users_pending_recovery_token ON users(pending_recovery_token);
-- GetFirstAdmin scans for the earliest non-deleted admin (bootstrap path).
-- MySQL has no partial indexes; the composite indexes deleted_at as a key
-- part (IS NULL is a ref-able key part in MySQL), so the ORDER BY created_at
-- + LIMIT 1 lands on the first live admin directly instead of walking past
-- soft-deleted admins as a residual filter.
CREATE INDEX idx_users_is_admin ON users(is_admin, deleted_at, created_at);

CREATE TABLE user_sync_heads (
    user_id VARCHAR(255) PRIMARY KEY,
    rev     BIGINT NOT NULL DEFAULT 0 CHECK (rev >= 0),
    last_layout_rev BIGINT NOT NULL DEFAULT 0,
    CHECK (last_layout_rev >= 0 AND last_layout_rev <= rev),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

CREATE TABLE user_client_acks (
    user_id         VARCHAR(255) NOT NULL,
    client_id       VARCHAR(255) NOT NULL CHECK (client_id <> ''),
    last_client_seq BIGINT NOT NULL DEFAULT 0 CHECK (last_client_seq >= 0),
    updated_at      DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    PRIMARY KEY (user_id, client_id),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_user_client_acks_updated_at ON user_client_acks(updated_at);

-- Auth sessions
CREATE TABLE user_sessions (
    id              VARCHAR(255) PRIMARY KEY,
    -- HMAC-SHA256 of the session secret, keyed by the token pepper. The cookie
    -- is "<id>_<secret>"; the id is public and the Hub never stores the secret.
    secret_hash VARBINARY(32) NOT NULL CHECK (OCTET_LENGTH(secret_hash) = 32),
    user_id         VARCHAR(255) NOT NULL,
    expires_at      DATETIME(3) NOT NULL,
    created_at      DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    last_active_at  DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    auth_generation BIGINT NOT NULL DEFAULT 0,
    -- Sudo-mode elevation, written only by the elevate RPCs and the OAuth
    -- re-authentication leg. elevation_proven_at is the instant the step-up factor
    -- was proven and never moves; elevation_expires_at is the sliding deadline. A
    -- NULL in either column means the session was never elevated.
    --
    -- Two columns, not one. A single sliding column cannot carry an absolute
    -- cap, so a user who acts every two hours would hold the privilege for
    -- ever. elevation_proven_at anchors that cap, and the slide statement clamps
    -- elevation_expires_at to elevation_proven_at + the maximum total window.
    elevation_proven_at     DATETIME(3),
    elevation_expires_at  DATETIME(3),
    user_agent      BLOB NOT NULL,
    ip_address      BLOB NOT NULL,
    -- The built-in app that this session was issued to through the browser
    -- handoff. NULL for a session that signed in on the Hub's own page. No
    -- foreign key: only the token exchange of a built-in app writes it.
    issued_to_client VARCHAR(255),
    -- Both or neither: the schema requires the pair, and Go also validates it.
    -- Half a pair is not a state the rest of the hub should have to consider:
    -- a deadline with no anchor is one the slide statement cannot clamp,
    -- because it has nothing to measure the absolute cap from. Same shape as
    -- the (seq, published_at) pair in revocation_events below.
    CHECK ((elevation_proven_at IS NULL) = (elevation_expires_at IS NULL)),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
-- Serves the plain user_id lookups (prefix) AND the per-user keyset listing
-- ListUserSessionsByUserID (user_id =, ORDER BY last_active_at DESC, id DESC),
-- so that query both seeks and rides the index instead of sorting.
CREATE INDEX idx_user_sessions_user_last_active ON user_sessions(user_id, last_active_at DESC, id DESC);
CREATE INDEX idx_user_sessions_expires_at_last_active ON user_sessions(expires_at, last_active_at);
-- The active-session listing orders by (last_active_at DESC, id DESC) while
-- filtering expires_at with a range predicate. A range on the leading
-- expires_at column means the index above can never provide that order (the
-- engine would top-N sort every page), so the ORDER BY gets its own index and
-- the expiry check runs as a residual filter during the ordered scan.
CREATE INDEX idx_user_sessions_last_active ON user_sessions(last_active_at DESC, id DESC);

-- Registered workers
CREATE TABLE workers (
    id            VARCHAR(255) PRIMARY KEY,
    -- HMAC-SHA256 of the worker's bearer token, keyed by the token pepper.
    auth_token_hash VARBINARY(32) NOT NULL UNIQUE CHECK (OCTET_LENGTH(auth_token_hash) = 32),
    registered_by VARCHAR(255) NOT NULL,
    -- The public keys the worker registered with. Connect refuses a hello
    -- whose keys differ, so a stolen auth token cannot attach other keys to
    -- this worker. No query updates them: new keys need a new registration,
    -- which creates a new row.
    p521_public_key BLOB NOT NULL,
    mlkem_public_key  BLOB NOT NULL,
    slhdsa_public_key BLOB NOT NULL,
    created_at    DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    last_seen_at  DATETIME(3),
    -- True for rows created by Server.RegisterWorker, the in-process
    -- bypass the solo launcher uses to bring up the co-located local
    -- worker. The owner's deregistration path refuses these, and the admin
    -- path refuses one while it is connected, so the user can't accidentally
    -- tear down the running bundled desktop worker: the next launch would
    -- just register a fresh worker, and the running worker would stop until
    -- that launch.
    auto_registered BOOLEAN NOT NULL DEFAULT FALSE,
    -- Registration recovery metadata. attempt_id is the worker-side
    -- durable attempt identity (32 lowercase hex chars, validated at
    -- the application boundary); key_hash is the SHA-256 digest of the
    -- registration key. Both are NULL together on every row a
    -- registration attempt did not create. Each UNIQUE index admits
    -- multiple NULLs and rejects duplicate non-NULL values.
    registration_attempt_id VARCHAR(32) COLLATE utf8mb4_bin DEFAULT NULL UNIQUE,
    registration_key_hash VARBINARY(32) DEFAULT NULL UNIQUE,
    -- Soft-delete timestamp. See the sqlite migration for the lifecycle
    -- state mapping (ACTIVE vs DELETED).
    deleted_at    DATETIME(3),
    FOREIGN KEY (registered_by) REFERENCES users(id),
    CONSTRAINT workers_registration_attempt CHECK (
        (registration_attempt_id IS NULL AND registration_key_hash IS NULL)
        OR (
            registration_attempt_id IS NOT NULL
            AND CHAR_LENGTH(registration_attempt_id) = 32
            AND registration_key_hash IS NOT NULL
            AND OCTET_LENGTH(registration_key_hash) = 32
        )
    ),
    -- The solo launcher's in-process bypass creates no registration
    -- attempt, so a bundled row can never carry one.
    CONSTRAINT workers_auto_registration_attempt CHECK (
        auto_registered = FALSE OR registration_attempt_id IS NULL
    )
) COLLATE=utf8mb4_bin;
-- The ordinary owner index serves foreign-key checks and the hard-delete probe.
CREATE INDEX idx_workers_registered_by ON workers(registered_by);
-- MySQL has no partial indexes. Functional equality prefixes select active
-- (`= FALSE`) and deleted (`= TRUE`) workers in creation order without adding
-- visible columns.
CREATE INDEX idx_workers_live_created ON workers((deleted_at IS NOT NULL), created_at DESC, id DESC);
CREATE INDEX idx_workers_registered_by_live_created ON workers(registered_by, (deleted_at IS NOT NULL), created_at DESC, id DESC);
CREATE INDEX idx_workers_deleted_at ON workers(deleted_at);

-- The enrollment revision survives the removal of the Worker's row.
CREATE TABLE worker_enrollment_revisions (
    user_id VARCHAR(255) NOT NULL PRIMARY KEY,
    revision BIGINT NOT NULL CHECK (revision > 0),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

-- Active worker registration keys.
--
-- A user creates one, or approves one that the machine generated. The worker
-- presents the registration key as a bearer credential (Authorization: Bearer <key>)
-- on the WorkerConnectorService.Register RPC. The public row id is generated
-- independently. key_hash stores HMAC-SHA256 of the key, keyed by the token
-- pepper. The hub finds the row by key_hash, then atomically consumes the row
-- and creates a workers row in one transaction.
--
-- The store implements soft-delete by setting expires_at to a past instant.
-- The cleanup loop hard-deletes rows whose expires_at is older than the
-- retention cutoff.
CREATE TABLE worker_registration_keys (
    id          VARCHAR(255) PRIMARY KEY, -- public id; the key itself is never stored
    key_hash VARBINARY(32) NOT NULL UNIQUE CHECK (OCTET_LENGTH(key_hash) = 32),
    created_by  VARCHAR(255) NOT NULL,
    created_at  DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    expires_at  DATETIME(3) NOT NULL,
    FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_worker_registration_keys_expires_at ON worker_registration_keys(expires_at);
CREATE INDEX idx_worker_registration_keys_created_by ON worker_registration_keys(created_by);
CREATE INDEX idx_worker_registration_keys_created_at ON worker_registration_keys(created_at DESC, id DESC);

-- Sidebar sections (per-user grouping of sidebar panels)
CREATE TABLE workspace_sections (
    id           VARCHAR(255) PRIMARY KEY,
    user_id      VARCHAR(255) NOT NULL,
    name         BLOB NOT NULL,
    position     TEXT NOT NULL,
    -- SectionType and Sidebar ordinals (proto/leapmux/v1/section.proto).
    -- TestEnumColumnChecksMatchTheirProtoRanges checks both ranges.
    section_type INT NOT NULL CHECK (section_type BETWEEN 1 AND 8),
    sidebar      INT NOT NULL DEFAULT 1 CHECK (sidebar BETWEEN 1 AND 2),
    created_at   DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    -- The parent key of workspace_section_items' composite foreign key.
    UNIQUE KEY uq_workspace_sections_id_user (id, user_id),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_workspace_sections_user_id ON workspace_sections(user_id);
-- Concurrent requests to seed a missing panel must create only one row.
CREATE UNIQUE INDEX idx_workspace_sections_user_default_type
    ON workspace_sections(user_id, section_type);

-- Workspaces (hub-owned registry) -- must come before workspace_section_items.
-- No column has the title. Only the Workers of the owner know it.
CREATE TABLE workspaces (
    id            VARCHAR(255) PRIMARY KEY CHECK (id <> ''),
    owner_user_id VARCHAR(255) NOT NULL,
    pinned        BOOLEAN NOT NULL DEFAULT FALSE,
    -- A Worker of the owner created this workspace for an Automation. A Worker can list and
    -- delete only such a workspace.
    for_automation BOOLEAN NOT NULL DEFAULT FALSE,
    root_node_id  VARCHAR(255) NOT NULL CHECK (root_node_id <> ''),
    locations_arranged BOOLEAN NOT NULL DEFAULT FALSE,
    created_at    DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    deleted_at    DATETIME(3),
    -- The parent key of the composite foreign keys that tie a placement and a
    -- tab row to a workspace their own user owns.
    UNIQUE KEY uq_workspaces_id_owner (id, owner_user_id),
    FOREIGN KEY (owner_user_id) REFERENCES users(id)
) COLLATE=utf8mb4_bin;
-- MySQL has no partial indexes; (owner_user_id, deleted_at) covers the
-- live-owner ListAccessible seek, whose live filter is deleted_at IS NULL (an
-- IS NULL term is a ref-able key part in MySQL). SQLite/Postgres express the
-- same seek as idx_workspaces_owner_live WHERE deleted_at IS NULL.
--
-- There is deliberately no separate idx_workspaces_owner_user_id here, unlike
-- SQLite/Postgres. Because this index is a plain composite rather than a
-- partial one, its leftmost prefix is owner_user_id, so it also serves the
-- un-filtered owner probes: HardDeleteUsersBefore's NOT EXISTS gate and the
-- owner_user_id foreign key (InnoDB adds no auto-index when an existing index
-- has the FK column as its leftmost prefix). SQLite/Postgres still need the
-- plain index because their live-owner index is partial and cannot answer a
-- query that must see soft-deleted rows.
CREATE INDEX idx_workspaces_owner_live ON workspaces(owner_user_id, deleted_at);
CREATE INDEX idx_workspaces_deleted_at ON workspaces(deleted_at);

-- The order of the changes of each user. Each Worker holds the data itself, and the Hub
-- cannot read it. history_hash covers every change up to change_position. The dropped_
-- columns belong to the last change that the Hub deleted.
CREATE TABLE account_store_heads (
    user_id VARCHAR(255) PRIMARY KEY,
    change_position BIGINT NOT NULL CHECK (change_position >= 0),
    history_hash VARBINARY(4096) NOT NULL CHECK (octet_length(history_hash) = 32),
    dropped_position BIGINT NOT NULL,
    dropped_hash VARBINARY(4096) NOT NULL CHECK (octet_length(dropped_hash) = 32),
    CHECK (dropped_position BETWEEN 0 AND change_position),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

-- The present revision of each object. A deleted one stays for good, so that a machine that
-- returns late cannot bring the object back.
CREATE TABLE account_store_revisions (
    user_id VARCHAR(255) NOT NULL,
    object_id VARCHAR(255) NOT NULL CHECK (object_id <> ''),
    revision BIGINT NOT NULL CHECK (revision >= 1),
    deleted BOOLEAN NOT NULL,
    PRIMARY KEY (user_id, object_id),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

-- The changes that some Worker does not have yet.
CREATE TABLE account_store_changes (
    user_id VARCHAR(255) NOT NULL,
    change_position BIGINT NOT NULL CHECK (change_position >= 1),
    change_id VARCHAR(255) NOT NULL CHECK (change_id <> ''),
    history_hash VARBINARY(4096) NOT NULL CHECK (octet_length(history_hash) = 32),
    committed_ms BIGINT NOT NULL CHECK (committed_ms > 0),
    sealed MEDIUMBLOB NOT NULL CHECK (octet_length(sealed) IN (1024, 2048, 4096, 8192, 16384, 32768, 65536, 131072, 262144, 524288, 1048576, 2097152)),
    PRIMARY KEY (user_id, change_position),
    UNIQUE (user_id, change_id),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

CREATE INDEX idx_account_store_changes_committed ON account_store_changes(committed_ms);

-- The key of a change, wrapped for each registered Worker (LMXS).
CREATE TABLE account_store_change_keys (
    user_id VARCHAR(255) NOT NULL,
    change_position BIGINT NOT NULL,
    worker_id VARCHAR(255) NOT NULL,
    wrapped_key VARBINARY(4096) NOT NULL CHECK (octet_length(wrapped_key) = 1754),
    PRIMARY KEY (user_id, change_position, worker_id),
    FOREIGN KEY (user_id, change_position) REFERENCES account_store_changes(user_id, change_position) ON DELETE CASCADE,
    FOREIGN KEY (worker_id) REFERENCES workers(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

CREATE INDEX idx_account_store_change_keys_worker ON account_store_change_keys(worker_id);

-- How far each Worker is. A Worker without a row never asked. stated_position decides which
-- Worker starts the order again when nobody can send a full copy.
CREATE TABLE account_store_workers (
    worker_id VARCHAR(255) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL,
    confirmed_position BIGINT NOT NULL CHECK (confirmed_position >= 0),
    stated_position BIGINT NOT NULL CHECK (stated_position >= 0),
    needs_copy BOOLEAN NOT NULL,
    contact_ms BIGINT NOT NULL CHECK (contact_ms > 0),
    FOREIGN KEY (worker_id) REFERENCES workers(id) ON DELETE CASCADE,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

CREATE INDEX idx_account_store_workers_user ON account_store_workers(user_id);

-- A full copy on its way to one Worker. Only a complete one counts. An unfinished one is a
-- claim of its source for 10 minutes. source_worker_id has no foreign key, because a
-- complete copy outlives the removal of its source.
CREATE TABLE account_store_copies (
    for_worker_id VARCHAR(255) PRIMARY KEY,
    source_worker_id VARCHAR(255) NOT NULL,
    copy_id VARCHAR(255) NOT NULL CHECK (copy_id <> ''),
    change_position BIGINT NOT NULL CHECK (change_position >= 0),
    history_hash VARBINARY(4096) NOT NULL CHECK (octet_length(history_hash) = 32),
    pages BIGINT NOT NULL CHECK (pages BETWEEN 1 AND 128),
    complete BOOLEAN NOT NULL,
    started_ms BIGINT NOT NULL CHECK (started_ms > 0),
    wrapped_key VARBINARY(4096) NOT NULL CHECK (octet_length(wrapped_key) = 1754),
    FOREIGN KEY (for_worker_id) REFERENCES workers(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

CREATE INDEX idx_account_store_copies_source ON account_store_copies(source_worker_id);
CREATE INDEX idx_account_store_copies_started ON account_store_copies(started_ms);

CREATE TABLE account_store_copy_pages (
    for_worker_id VARCHAR(255) NOT NULL,
    page BIGINT NOT NULL CHECK (page >= 1),
    sealed MEDIUMBLOB NOT NULL CHECK (octet_length(sealed) IN (1024, 2048, 4096, 8192, 16384, 32768, 65536, 131072, 262144, 524288, 1048576, 2097152)),
    PRIMARY KEY (for_worker_id, page),
    FOREIGN KEY (for_worker_id) REFERENCES account_store_copies(for_worker_id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

CREATE TABLE checkout_pin_reservations (
    pin_id VARCHAR(255) PRIMARY KEY,
    owner_user_id VARCHAR(255) NOT NULL,
    worker_id VARCHAR(255) NOT NULL,
    expires_ms BIGINT NOT NULL,
    FOREIGN KEY (owner_user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_pin_expiry ON checkout_pin_reservations(expires_ms);

-- Workspace-to-section placements. Workspace access is owner-only, so a
-- workspace has at most one placement, keyed by workspace_id. The two
-- composite foreign keys make a placement whose user differs from the
-- workspace's owner or from the section's user impossible to store: the
-- placement's user must own both.
CREATE TABLE workspace_section_items (
    workspace_id VARCHAR(255) NOT NULL PRIMARY KEY,
    user_id      VARCHAR(255) NOT NULL,
    -- A workspace without an explicit section still has a rank.
    section_id   VARCHAR(255),
    position     TEXT NOT NULL,
    archived_layout_rev BIGINT NOT NULL DEFAULT 0 CHECK (archived_layout_rev >= 0),
    -- The placement's user must own both the workspace and the section.
    -- InnoDB creates the child index for (workspace_id, user_id) itself, because
    -- no explicit index leads with those two columns;
    -- idx_workspace_section_items_section serves the second key.
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspaces(id, owner_user_id) ON DELETE CASCADE,
    FOREIGN KEY (section_id, user_id) REFERENCES workspace_sections(id, user_id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_workspace_section_items_user ON workspace_section_items(user_id);
CREATE INDEX idx_workspace_section_items_section ON workspace_section_items(section_id, user_id);

-- Normalized Layout and Command Idempotency
CREATE TABLE user_command_receipts (
    user_id          VARCHAR(255) NOT NULL,
    idempotency_key  VARCHAR(255) NOT NULL CHECK (idempotency_key <> ''),
    principal_id     VARCHAR(255) NOT NULL CHECK (principal_id <> ''),
    request_hash     VARBINARY(32) NOT NULL CHECK (octet_length(request_hash) = 32),
    response_payload LONGBLOB NOT NULL CHECK (octet_length(response_payload) > 44),
    expires_at       DATETIME(6) NOT NULL,
    PRIMARY KEY (user_id, idempotency_key),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_user_command_receipts_expires_at ON user_command_receipts(expires_at);

-- TiDB (Error 3823) forbids CHECK constraints on child foreign-key columns
-- that carry ON DELETE CASCADE. Parent table CHECK constraints (workspaces.id
-- and layout_nodes.node_id) and the Go store layer enforce non-empty
-- workspace_id, root_node_id, and tile_id values.
CREATE TABLE layout_nodes (
    user_id         VARCHAR(255) NOT NULL,
    node_id         VARCHAR(255) NOT NULL CHECK (node_id <> ''),
    workspace_id    VARCHAR(255) NOT NULL,
    kind            SMALLINT NOT NULL CHECK (kind BETWEEN 1 AND 3),
    leaf_rev        BIGINT NOT NULL DEFAULT 0 CHECK (leaf_rev >= 0),
    parent_id       VARCHAR(255) NOT NULL DEFAULT '',
    position        VARCHAR(255) NOT NULL DEFAULT '',
    direction       SMALLINT CHECK (direction BETWEEN 1 AND 2),
    ratios_json     TEXT CHECK (ratios_json IS NULL OR JSON_VALID(ratios_json)),
    grid_rows       INT CHECK (grid_rows IS NULL OR grid_rows BETWEEN 1 AND 20),
    grid_cols       INT CHECK (grid_cols IS NULL OR grid_cols BETWEEN 1 AND 20),
    row_ratios_json TEXT CHECK (row_ratios_json IS NULL OR JSON_VALID(row_ratios_json)),
    col_ratios_json TEXT CHECK (col_ratios_json IS NULL OR JSON_VALID(col_ratios_json)),
    PRIMARY KEY (user_id, node_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspaces(id, owner_user_id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_layout_nodes_workspace ON layout_nodes(user_id, workspace_id);

CREATE TABLE layout_floating_windows (
    user_id      VARCHAR(255) NOT NULL,
    window_id    VARCHAR(255) NOT NULL CHECK (window_id <> ''),
    workspace_id VARCHAR(255) NOT NULL,
    root_node_id VARCHAR(255) NOT NULL,
    x            DOUBLE NOT NULL,
    y            DOUBLE NOT NULL,
    width        DOUBLE NOT NULL CHECK (width > 0.0),
    height       DOUBLE NOT NULL CHECK (height > 0.0),
    opacity      DOUBLE NOT NULL CHECK (opacity >= 0.0 AND opacity <= 1.0),
    PRIMARY KEY (user_id, window_id),
    UNIQUE KEY uq_layout_fw_user_root (user_id, root_node_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspaces(id, owner_user_id) ON DELETE CASCADE,
    FOREIGN KEY (user_id, root_node_id) REFERENCES layout_nodes(user_id, node_id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_layout_floating_windows_workspace ON layout_floating_windows(user_id, workspace_id);

CREATE TABLE layout_tabs (
    user_id            VARCHAR(255) NOT NULL,
    tab_id             VARCHAR(255) NOT NULL CHECK (tab_id <> ''),
    workspace_id       VARCHAR(255) NOT NULL,
    tile_id            VARCHAR(255) NOT NULL,
    tab_type           INT NOT NULL CHECK (tab_type BETWEEN 1 AND 15),
    worker_id          VARCHAR(255) NOT NULL DEFAULT '',
    position           TEXT NOT NULL,
    parent_tab_id      VARCHAR(255) NOT NULL DEFAULT '',
    parent_rev         BIGINT NOT NULL DEFAULT 0 CHECK (parent_rev >= 0),
    created_rev        BIGINT NOT NULL DEFAULT 0 CHECK (created_rev >= 0),
    updated_rev        BIGINT NOT NULL DEFAULT 0 CHECK (updated_rev >= 0),
    display_mode       SMALLINT CHECK (display_mode BETWEEN 1 AND 3),
    file_view_mode     SMALLINT CHECK (file_view_mode BETWEEN 1 AND 6),
    file_diff_base     SMALLINT CHECK (file_diff_base BETWEEN 1 AND 4),
    artifact_view_mode SMALLINT CHECK (artifact_view_mode BETWEEN 1 AND 4),
    -- TabAttentionMode ordinal (1..3); 2 = DELEGATED requires a parent (guarded by enum_column_numbering_test.go).
    attention_mode     SMALLINT NOT NULL DEFAULT 1 CHECK (attention_mode BETWEEN 1 AND 3),
    pinned             BOOLEAN NOT NULL DEFAULT FALSE,
    CHECK (attention_mode <> 2 OR parent_tab_id <> ''),
    PRIMARY KEY (user_id, tab_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspaces(id, owner_user_id) ON DELETE CASCADE,
    FOREIGN KEY (user_id, tile_id) REFERENCES layout_nodes(user_id, node_id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_layout_tabs_worker ON layout_tabs(user_id, worker_id);
CREATE INDEX idx_layout_tabs_workspace ON layout_tabs(workspace_id, user_id);
CREATE INDEX idx_layout_tabs_tile ON layout_tabs(user_id, tile_id);
CREATE INDEX idx_layout_tabs_parent ON layout_tabs(user_id, parent_tab_id);

CREATE TABLE native_agent_tab_lineages (
    user_id       VARCHAR(255) NOT NULL,
    tab_id        VARCHAR(255) NOT NULL CHECK (tab_id <> ''),
    worker_id     VARCHAR(255) NOT NULL CHECK (worker_id <> ''),
    root_agent_id VARCHAR(255) NOT NULL CHECK (root_agent_id <> ''),
    PRIMARY KEY (user_id, tab_id),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_native_agent_tab_lineages_root
    ON native_agent_tab_lineages(user_id, worker_id, root_agent_id);

CREATE TABLE workspace_location_order (
    user_id      VARCHAR(255) NOT NULL,
    workspace_id VARCHAR(255) NOT NULL,
    worker_id    VARCHAR(255) NOT NULL CHECK (worker_id <> ''),
    location_id  VARBINARY(32) NOT NULL CHECK (length(location_id) = 32),
    ordinal      INTEGER NOT NULL CHECK (ordinal >= 0),
    PRIMARY KEY (user_id, workspace_id, location_id),
    UNIQUE (user_id, workspace_id, ordinal),
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspaces(id, owner_user_id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

CREATE TABLE workspace_checkout_pins (
    user_id      VARCHAR(255) NOT NULL,
    workspace_id VARCHAR(255) NOT NULL,
    pin_id       VARCHAR(255) NOT NULL CHECK (pin_id <> ''),
    worker_id    VARCHAR(255) NOT NULL CHECK (worker_id <> ''),
    created_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    PRIMARY KEY (user_id, workspace_id, pin_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspaces(id, owner_user_id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_workspace_checkout_pins_worker ON workspace_checkout_pins(user_id, worker_id);

-- Layout journal
CREATE TABLE layout_event_heads (
    user_id VARCHAR(255) PRIMARY KEY,
    journal_id VARCHAR(255) NOT NULL CHECK (journal_id <> ''),
    -- Encrypted 32-byte HMAC cursor key carries 44 bytes of XChaCha20-Poly1305
    -- envelope overhead (4-byte version + 24-byte nonce + 16-byte tag) = 76 bytes.
    cursor_key VARBINARY(76) NOT NULL CHECK (octet_length(cursor_key) = 76),
    high_sequence BIGINT NOT NULL DEFAULT 0 CHECK (high_sequence >= 0),
    floor_sequence BIGINT NOT NULL DEFAULT 0,
    CHECK (floor_sequence >= 0 AND floor_sequence <= high_sequence),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

CREATE TABLE layout_event_entries (
    user_id VARCHAR(255) NOT NULL,
    sequence BIGINT NOT NULL CHECK (sequence > 0),
    observed_unix_millis BIGINT NOT NULL,
    -- Encrypted serialized LayoutEventFact carries 44 bytes of envelope overhead,
    -- so > 44 rejects an empty plaintext payload.
    fact LONGBLOB NOT NULL CHECK (octet_length(fact) > 44),
    PRIMARY KEY (user_id, sequence),
    FOREIGN KEY (user_id) REFERENCES layout_event_heads(user_id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

-- A scoped reader can finish after its deletion fact expires.
CREATE TABLE layout_workspace_ends (
    user_id VARCHAR(255) NOT NULL,
    workspace_id VARCHAR(255) NOT NULL CHECK (workspace_id <> ''),
    final_sequence BIGINT NOT NULL CHECK (final_sequence > 0),
    PRIMARY KEY (user_id, workspace_id),
    FOREIGN KEY (user_id) REFERENCES layout_event_heads(user_id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

CREATE TABLE revocation_events (
    id         VARCHAR(255) PRIMARY KEY,
    -- A RevocationEventKind ordinal. MySQL has no partial index, so
    -- idx_revocation_events_session_revoked leads with kind instead and spells
    -- no literal of its own. SessionRevokedEventExists still spells the 2, and
    -- TestRevocationEventKindNumbering pins it.
    kind       SMALLINT NOT NULL CHECK (kind BETWEEN 1 AND 9),
    subject_id VARCHAR(255) NOT NULL,
    user_id    VARCHAR(255) NOT NULL,
    user_auth_generation BIGINT NOT NULL DEFAULT 0,
    policy_generation BIGINT NOT NULL DEFAULT 0,
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    seq BIGINT UNIQUE CHECK (seq IS NULL OR seq > 0),
    published_at DATETIME(6),
    CHECK ((seq IS NULL) = (published_at IS NULL))
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_revocation_events_pending ON revocation_events(seq, created_at, id);
CREATE INDEX idx_revocation_events_published ON revocation_events(published_at, seq);
CREATE INDEX idx_revocation_events_session_revoked ON revocation_events(kind, subject_id);

CREATE TABLE revocation_event_sequence (
    id       INT PRIMARY KEY CHECK (id = 1),
    last_seq BIGINT NOT NULL CHECK (last_seq >= 0)
) COLLATE=utf8mb4_bin;
INSERT INTO revocation_event_sequence (id, last_seq) VALUES (1, 0);

-- Singleton lock row that serializes concurrent initial-admin /setup writes
-- across Hub replicas when the users table is still empty.
CREATE TABLE initial_setup_lock (
    id  INT PRIMARY KEY CHECK (id = 1),
    seq BIGINT NOT NULL DEFAULT 0
) COLLATE=utf8mb4_bin;
INSERT INTO initial_setup_lock (id, seq) VALUES (1, 0);

CREATE TABLE hub_runtime_lease (
    singleton_id     TINYINT PRIMARY KEY CHECK (singleton_id = 1),
    holder_id        VARCHAR(64) NOT NULL CHECK (holder_id <> ''),
    cursor_seq       BIGINT NOT NULL CHECK (cursor_seq >= 0),
    lease_expires_at DATETIME(6) NOT NULL
) COLLATE=utf8mb4_bin;

-- See sqlite migration for full rationale on api_tokens.
-- Registered apps. See the sqlite migration for the full rationale on each
-- column; the shape is identical.
CREATE TABLE oauth_clients (
    client_id             VARCHAR(255) PRIMARY KEY,
    -- NULL = hub-wide; non-NULL = that user's private app. One column carries
    -- the whole visibility rule.
    owner_user_id         VARCHAR(255),
    -- NULL is a PUBLIC client and non-NULL is a CONFIDENTIAL one.
    secret_hash           VARBINARY(64),
    client_name           BLOB NOT NULL,
    icon_blob             MEDIUMBLOB,
    icon_media_type       BLOB,
    client_uri            BLOB NOT NULL,
    -- Newline-delimited exact-match list.
    redirect_uris         BLOB NOT NULL,
    -- Space-delimited RFC 6749 section 3.3: the ceiling on what this app may
    -- reach. LIVE rather than consent-time, and narrowing only; see the sqlite
    -- twin.
    scopes                BLOB NOT NULL,
    grant_types           BLOB NOT NULL,
    elevation_allowed     BOOLEAN NOT NULL DEFAULT FALSE,
    policy_generation     BIGINT NOT NULL DEFAULT 0 CHECK (policy_generation >= 0),
    -- Whether an authorization for this app mints a Hub session rather than
    -- an app credential. A constant of the build; see the sqlite twin.
    -- An AppRegistrationSource ordinal: who put this registration in the table.
    registration_source   SMALLINT NOT NULL CHECK (registration_source BETWEEN 1 AND 4),
    -- WHO vouched, and WHEN. The two move together, which the CHECK below
    -- enforces: a row with one and not the other describes a vouch nobody can
    -- read.
    --
    -- verified_by_user_id carries NO foreign key, and that is what makes the
    -- CHECK possible. ON DELETE SET NULL would clear this column while
    -- verified_at stayed set, which violates the CHECK -- so deleting a
    -- vouching administrator would fail, and TiDB refuses the schema outright
    -- rather than at that moment. The column is an ATTRIBUTION rather than a
    -- live reference: an administrator vouched for this app on this date, and
    -- deleting their account does not unmake that. The surface renders a name
    -- it cannot resolve as no name, which is the honest reading.
    verified_at           DATETIME(3),
    verified_by_user_id   VARCHAR(255),
    created_at            DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at            DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    revoked_at            DATETIME(3),
    CHECK ((verified_at IS NULL) = (verified_by_user_id IS NULL)),
    FOREIGN KEY (owner_user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_oauth_clients_owner ON oauth_clients(owner_user_id, created_at DESC, client_id DESC);
CREATE INDEX idx_oauth_clients_revoked_at ON oauth_clients(revoked_at);

-- The two built-in registrations are NOT seeded here; see the sqlite
-- migration's note. store.SeedBuiltIns seeds and reconciles them on every
-- store open, rewriting only the columns that are constants of the build.

CREATE TABLE api_tokens (
    id                            VARCHAR(255) PRIMARY KEY,
    user_id                       VARCHAR(255) NOT NULL,
    -- RESTRICT, not CASCADE: deleting an app with live credentials is refused;
    -- the surface offers revoke, which cascades with lifecycle effects.
    client_id                     VARCHAR(255) NOT NULL,
    installation_name             BLOB NOT NULL,
    -- No DEFAULT: an INSERT that omits the grant must fail at the schema.
    granted_scopes                BLOB NOT NULL,
    -- WHICH CEREMONY issued this credential: an ApiTokenIssuance ordinal
    -- (proto/leapmux/v1/storage.proto), 1 authorization code, 2 device code,
    -- 3 administrator. No DEFAULT: every mint states it.
    -- TestEnumColumnChecksMatchTheirProtoRanges checks the range.
    issuance                      INT NOT NULL CHECK (issuance BETWEEN 1 AND 3),
    secret_hash                   VARBINARY(64) NOT NULL,
    refresh_hash                  VARBINARY(64),
    previous_refresh_hash         VARBINARY(64),
    previous_refresh_expires_at   DATETIME(3),
    created_at                    DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    auth_generation               BIGINT NOT NULL DEFAULT 0,
    last_used_at                  DATETIME(3),
    expires_at                    DATETIME(3),
    refresh_expires_at            DATETIME(3),
    revoked_at                    DATETIME(3),
    -- Elevation ("sudo mode") for an app credential, the same pair
    -- user_sessions carries and enforced by the same rule. The credential
    -- proves a factor through the browser step-up leg (/oauth/step-up), and
    -- every restricted action slides elevation_expires_at forward, clamped to
    -- elevation_proven_at + the maximum total window. The leg and the write
    -- both require oauth_clients.elevation_allowed.
    --
    -- Without it a stolen credential file administered the hub outright: the
    -- gate that protects the settings, the user surface and the mint admitted
    -- any bearer, because a bearer had no row to stamp. It has one now, so
    -- possession of the file is no longer sufficient on its own.
    elevation_proven_at           DATETIME(3),
    elevation_expires_at          DATETIME(3),
    CHECK ((elevation_proven_at IS NULL) = (elevation_expires_at IS NULL)),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    FOREIGN KEY (client_id) REFERENCES oauth_clients(client_id) ON DELETE RESTRICT
) COLLATE=utf8mb4_bin;
-- Serves the app-connection statements ("which credentials does this app
-- hold?"), the disconnect cascade and the RESTRICT check on deleting an app:
-- without it every one of them scans api_tokens. The sqlite and postgres
-- twins carry the same index; MySQL's InnoDB would derive one from the
-- foreign key, but TiDB does not index an unenforced FK clause.
CREATE INDEX idx_api_tokens_client ON api_tokens(client_id);
CREATE INDEX idx_api_tokens_revoked_at ON api_tokens(revoked_at);
-- Serves the DeleteExpiredAPITokensBefore sweep of live-but-dead rows: seek
-- the tokens whose access expiry passed instead of scanning every live one.
-- expires_at is the driving column because the sweep's refresh term is an OR
-- with IS NULL, which no index can seek. Mirrors
-- idx_delegation_tokens_expires_at. MySQL has no partial indexes, so
-- revoked_at IS NULL stays a residual filter.
CREATE INDEX idx_api_tokens_expires_at ON api_tokens(expires_at);
-- Keyset index for the admin ListAllAPITokens listing. MySQL has no partial
-- indexes, so revoked_at IS NULL stays a residual filter; the (created_at DESC,
-- id DESC) shape still lets the composite ORDER BY ride the index.
CREATE INDEX idx_api_tokens_created_at ON api_tokens(created_at DESC, id DESC);
-- Keyset index for the admin ListAllAPITokensByUser listing (the --user-id
-- path): the leading user_id equality seeks, and (created_at DESC, id DESC)
-- rides the composite ORDER BY. Plain (no partial indexes in MySQL);
-- revoked_at IS NULL stays a residual filter. Its leftmost user_id prefix also
-- enforces the user_id FK (no separate user_id index).
CREATE INDEX idx_api_tokens_user_created ON api_tokens(user_id, created_at DESC, id DESC);

CREATE TABLE delegation_tokens (
    id                            VARCHAR(255) PRIMARY KEY,
    user_id                       VARCHAR(255) NOT NULL,
    worker_id                     VARCHAR(255) NOT NULL,
    -- What the minting worker delegated, already narrowed to the delegation
    -- ceiling. No DEFAULT, as on api_tokens.
    granted_scopes                BLOB NOT NULL,
    secret_hash                   VARBINARY(64) NOT NULL,
    created_at                    DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    auth_generation               BIGINT NOT NULL DEFAULT 0,
    last_used_at                  DATETIME(3),
    expires_at                    DATETIME(3) NOT NULL,
    revoked_at                    DATETIME(3),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    FOREIGN KEY (worker_id) REFERENCES workers(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
-- Serves the worker_id foreign key, which MySQL requires an index for, and its
-- ON DELETE CASCADE.
CREATE INDEX idx_delegation_tokens_worker ON delegation_tokens(worker_id);
CREATE INDEX idx_delegation_tokens_revoked_at ON delegation_tokens(revoked_at);
-- Keyset index for the admin ListAllDelegationTokens listing (see
-- idx_api_tokens_created_at for the rationale).
CREATE INDEX idx_delegation_tokens_created_at ON delegation_tokens(created_at DESC, id DESC);
-- Per-user keyset twin (see idx_api_tokens_user_created). Its leftmost
-- user_id prefix also enforces the user_id FK (no separate user_id index).
CREATE INDEX idx_delegation_tokens_user_created ON delegation_tokens(user_id, created_at DESC, id DESC);
-- Serves the hourly DeleteExpiredDelegationTokensBefore sweep of this
-- high-churn table: seek the expired live rows instead of scanning every
-- live token. Plain (no partial indexes in MySQL); revoked_at IS NULL is a
-- residual filter.
CREATE INDEX idx_delegation_tokens_expires_at ON delegation_tokens(expires_at);

-- One-shot RFC 6749 section 4.1 authorization codes; see the sqlite migration.
CREATE TABLE oauth_authorization_codes (
    code_hash             VARBINARY(32) PRIMARY KEY CHECK (OCTET_LENGTH(code_hash) = 32),
    user_id               VARCHAR(255) NOT NULL,
    auth_generation       BIGINT NOT NULL,
    client_id             VARCHAR(255) NOT NULL,
    code_challenge        BLOB NOT NULL,
    redirect_uri          BLOB NOT NULL,
    granted_scopes        BLOB NOT NULL,
    installation_name     BLOB NOT NULL,
    created_at            DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    expires_at            DATETIME(3) NOT NULL,
    consumed_at           DATETIME(3),
    -- The credential id the exchange MINTED, stamped at consumption. Its kind
    -- comes from redemption_kind. See the sqlite twin for the replay remedy.
    minted_ref_id         VARCHAR(255) NOT NULL DEFAULT '',
    -- The credential that this code VERIFIES, when it verifies one rather
    -- than issuing one. One reference carries at most one target. No foreign
    -- key, deliberately: see the sqlite twin.
    step_up_kind          SMALLINT CHECK (step_up_kind BETWEEN 1 AND 2),
    step_up_ref_id        VARCHAR(255) NOT NULL DEFAULT '',
    -- What this code redeems into, decided at consent and read at redeem. See
    -- the sqlite twin. A NULL kind means a step-up code.
    redemption_kind       SMALLINT CHECK (redemption_kind BETWEEN 1 AND 2),
    -- The ties make the states structural: a kind has no effect without its
    -- id, and a code verifies XOR redeems.
    CHECK ((step_up_kind IS NULL) = (OCTET_LENGTH(step_up_ref_id) = 0)),
    CHECK ((redemption_kind IS NULL) = (step_up_kind IS NOT NULL)),
    CHECK (OCTET_LENGTH(minted_ref_id) = 0 OR (consumed_at IS NOT NULL AND redemption_kind IS NOT NULL)),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    FOREIGN KEY (client_id) REFERENCES oauth_clients(client_id) ON DELETE RESTRICT
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_oauth_authorization_codes_expires_at ON oauth_authorization_codes(expires_at);

-- OAuth identity providers (admin-configured)
CREATE TABLE oauth_providers (
    id              VARCHAR(255) PRIMARY KEY,
    -- An IdentityProviderType ordinal: the PROTOCOL this provider speaks, not
    -- the preset an administrator picked. The four presets (github, google,
    -- apple, oidc) map onto these two protocols.
    provider_type   SMALLINT NOT NULL CHECK (provider_type BETWEEN 1 AND 2),
    name            BLOB NOT NULL,
    issuer_url      BLOB NOT NULL,
    client_id       BLOB NOT NULL,
    client_secret   BLOB NOT NULL,
    scopes          BLOB NOT NULL,
    trust_email     BOOLEAN NOT NULL DEFAULT TRUE,
    response_mode   SMALLINT NOT NULL DEFAULT 1 CHECK (response_mode BETWEEN 1 AND 2),
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    created_at      DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3)
) COLLATE=utf8mb4_bin;

-- Links between local users and OAuth provider identities
CREATE TABLE oauth_user_links (
    user_id          VARCHAR(255) NOT NULL,
    provider_id      VARCHAR(255) NOT NULL,
    provider_subject VARCHAR(255) NOT NULL,
    created_at       DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (user_id, provider_id),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    FOREIGN KEY (provider_id) REFERENCES oauth_providers(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE UNIQUE INDEX idx_oauth_user_links_provider_subject ON oauth_user_links(provider_id, provider_subject);

-- Passkey (WebAuthn) credentials for email-local accounts
CREATE TABLE passkey_credentials (
    id              VARCHAR(255) PRIMARY KEY,
    user_id         VARCHAR(255) NOT NULL,
    credential_id   VARBINARY(1023) NOT NULL,   -- plaintext: login lookup + unique index (WebAuthn max 1023 bytes; not BLOB -- MySQL/TiDB reject unique indexes on TEXT/BLOB)
    public_key      BLOB NOT NULL,   -- keystore-encrypted COSE public key
    sign_count      BIGINT NOT NULL DEFAULT 0,
    aaguid          BLOB,
    backup_eligible BOOLEAN NOT NULL DEFAULT FALSE,
    backup_state    BOOLEAN NOT NULL DEFAULT FALSE,
    transports      BLOB NOT NULL,
    friendly_name   BLOB NOT NULL,
    created_at      DATETIME(3) NOT NULL,
    last_used_at    DATETIME(3),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;
CREATE UNIQUE INDEX idx_passkey_credentials_credential_id ON passkey_credentials(credential_id);
CREATE INDEX idx_passkey_credentials_user_id ON passkey_credentials(user_id);

-- Instance-level hub settings: one row per setting key. `value` is a
-- keystore-encrypted JSON document whose shape is defined by the owning
-- package's typed key handle (internal/hub/settings); secret-bearing keys
-- keep the secret half in the keystore-encrypted `secret` column (both AAD-bound
-- to the key name). An absent row means the code default, so adding, removing,
-- or reshaping a setting is a Go change only -- never a migration. This table
-- is the single home for all runtime-changeable configuration (auth policy,
-- SMTP, timeouts, limits, captcha providers, rate-limit overrides).
CREATE TABLE hub_settings (
    `key`      VARCHAR(255) PRIMARY KEY,
    value      MEDIUMBLOB,    -- keystore-encrypted JSON, public half
    secret     MEDIUMBLOB,    -- keystore-encrypted JSON, secret half
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    CHECK (value IS NOT NULL OR secret IS NOT NULL)
) COLLATE=utf8mb4_bin;

-- Consumed ALTCHA salts: single-use enforcement for solved challenges,
-- shared across hub instances and restarts. A row's presence means the
-- salt's solution was accepted once; the cleanup loop purges rows past
-- their challenge expiry. External providers (reCAPTCHA, Turnstile)
-- enforce single use at their siteverify endpoint and need no table.
CREATE TABLE altcha_used_salts (
    salt       VARCHAR(255) PRIMARY KEY,
    expires_at DATETIME(3) NOT NULL
) COLLATE=utf8mb4_bin;
CREATE INDEX idx_altcha_used_salts_expires_at ON altcha_used_salts(expires_at);

-- A receipt answers a Worker that repeats its publication, and it is the only
-- retirement proof that the Worker accepts. A receipt with no layout_tabs row
-- belongs to a closed tab or to a creation that the Hub refused. The Hub deletes
-- such a receipt when a complete inventory proves that the Worker finished the
-- close, and never by age: the Worker can stay away for longer than any
-- retention.
CREATE TABLE worker_tab_publications (
    user_id VARCHAR(48) NOT NULL,
    worker_id VARCHAR(48) NOT NULL,
    tab_id VARCHAR(128) NOT NULL,
    request_hash VARBINARY(32) NOT NULL CHECK (length(request_hash) = 32),
    -- 0 = PublishTabResponse, 1 = ReplacePublishedTabResponse.
    receipt_kind TINYINT NOT NULL DEFAULT 0 CHECK (receipt_kind IN (0, 1)),
    response_payload LONGBLOB NOT NULL,
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    PRIMARY KEY (user_id, worker_id, tab_id),
    UNIQUE (user_id, tab_id),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    FOREIGN KEY (worker_id) REFERENCES workers(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

-- Serves the worker_id foreign key, which MySQL requires an index for, and its
-- ON DELETE CASCADE.
CREATE INDEX idx_worker_tab_publications_worker ON worker_tab_publications(worker_id);
CREATE INDEX idx_worker_tab_publications_kind_created ON worker_tab_publications(receipt_kind, created_at);

CREATE TABLE artifact_viewer_lifetimes (
    user_id VARCHAR(255) COLLATE utf8mb4_bin NOT NULL,
    tab_id VARCHAR(255) COLLATE utf8mb4_bin NOT NULL,
    worker_id VARCHAR(255) COLLATE utf8mb4_bin NOT NULL,
    workspace_id VARCHAR(255) COLLATE utf8mb4_bin NOT NULL,
    revoked BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (user_id, tab_id),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) COLLATE=utf8mb4_bin;

CREATE INDEX idx_artifact_viewer_lifetimes_workspace ON artifact_viewer_lifetimes(user_id, workspace_id);

CREATE TABLE tab_replacements (
  old_tab_id VARCHAR(255) NOT NULL CHECK (old_tab_id <> ''),
  new_tab_id VARCHAR(255) NOT NULL CHECK (new_tab_id <> ''),
  owner_user_id VARCHAR(255) NOT NULL,
  worker_id VARCHAR(255) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (owner_user_id, old_tab_id),
  FOREIGN KEY (owner_user_id) REFERENCES users(id) ON DELETE CASCADE,
  FOREIGN KEY (worker_id) REFERENCES workers(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE INDEX idx_tab_replacements_owner_new ON tab_replacements(owner_user_id, new_tab_id);
CREATE INDEX idx_tab_replacements_created ON tab_replacements(created_at);
CREATE INDEX idx_tab_replacements_worker ON tab_replacements(worker_id);

CREATE TABLE sealed_automation_events (
  id VARCHAR(255) PRIMARY KEY CHECK (id <> ''),
  owner_user_id VARCHAR(255) NOT NULL,
  worker_id VARCHAR(255) NOT NULL,
  automation_id VARCHAR(255) NOT NULL CHECK (automation_id <> ''),
  event_id VARCHAR(255) NOT NULL CHECK (event_id <> ''),
  sealed_payload MEDIUMBLOB NOT NULL CHECK (OCTET_LENGTH(sealed_payload) BETWEEN 1722 AND 262144),
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  expires_at DATETIME(3) NOT NULL,
  FOREIGN KEY (owner_user_id) REFERENCES users(id) ON DELETE CASCADE,
  FOREIGN KEY (worker_id) REFERENCES workers(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE INDEX idx_sealed_automation_events_worker_fifo ON sealed_automation_events(worker_id, created_at ASC, id ASC);
CREATE INDEX idx_sealed_automation_events_expires ON sealed_automation_events(expires_at);

-- +goose Down
DROP TABLE IF EXISTS sealed_automation_events;
DROP TABLE IF EXISTS tab_replacements;
DROP TABLE IF EXISTS artifact_viewer_lifetimes;
DROP TABLE IF EXISTS worker_tab_publications;
DROP TABLE IF EXISTS oauth_authorization_codes;
DROP TABLE IF EXISTS delegation_tokens;
DROP TABLE IF EXISTS api_tokens;
DROP TABLE IF EXISTS oauth_clients;
DROP TABLE IF EXISTS hub_runtime_lease;
DROP TABLE IF EXISTS revocation_events;
DROP TABLE IF EXISTS revocation_event_sequence;
DROP TABLE IF EXISTS initial_setup_lock;
DROP TABLE IF EXISTS altcha_used_salts;
DROP TABLE IF EXISTS passkey_credentials;
DROP TABLE IF EXISTS hub_settings;
DROP TABLE IF EXISTS oauth_user_links;
DROP TABLE IF EXISTS oauth_providers;
DROP TABLE IF EXISTS layout_workspace_ends;
DROP TABLE IF EXISTS layout_event_entries;
DROP TABLE IF EXISTS layout_event_heads;
DROP TABLE IF EXISTS workspace_location_order;
DROP TABLE IF EXISTS workspace_checkout_pins;
DROP TABLE IF EXISTS native_agent_tab_lineages;
DROP TABLE IF EXISTS layout_tabs;
DROP TABLE IF EXISTS layout_floating_windows;
DROP TABLE IF EXISTS layout_nodes;
DROP TABLE IF EXISTS user_command_receipts;
DROP TABLE IF EXISTS workspace_section_items;
DROP TABLE IF EXISTS workspace_sections;
DROP TABLE IF EXISTS checkout_pin_reservations;
DROP TABLE IF EXISTS account_store_copy_pages;
DROP TABLE IF EXISTS account_store_copies;
DROP TABLE IF EXISTS account_store_workers;
DROP TABLE IF EXISTS account_store_change_keys;
DROP TABLE IF EXISTS account_store_changes;
DROP TABLE IF EXISTS account_store_revisions;
DROP TABLE IF EXISTS account_store_heads;
DROP TABLE IF EXISTS workspaces;
DROP TABLE IF EXISTS worker_registration_keys;
DROP TABLE IF EXISTS workers;
DROP TABLE IF EXISTS worker_enrollment_revisions;
DROP TABLE IF EXISTS user_sessions;
DROP TABLE IF EXISTS user_client_acks;
DROP TABLE IF EXISTS user_sync_heads;
DROP TABLE IF EXISTS users;
