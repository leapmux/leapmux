-- +goose Up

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
    id             TEXT PRIMARY KEY CHECK (id <> ''),
    username       TEXT NOT NULL,
    password_hash  BLOB NOT NULL,
    display_name   TEXT NOT NULL DEFAULT '',
    -- Unicode-casefolded (Go strings.ToLower) copy of display_name, maintained on
    -- every write, so admin SearchUsers matches non-ASCII names case-insensitively
    -- and identically across SQLite/Postgres/MySQL. SQLite's built-in LOWER/LIKE
    -- fold only ASCII, so a bare LIKE on display_name would diverge from Postgres
    -- ILIKE / MySQL LOWER; querying this pre-folded column with a plain LIKE does not.
    display_name_folded      TEXT NOT NULL DEFAULT '',
    email                    TEXT NOT NULL DEFAULT '',
    email_verified           INTEGER NOT NULL DEFAULT 0,
    pending_email            TEXT NOT NULL DEFAULT '',
    -- Keystore-encrypted verification code (6-char form, no hyphen, drawn
    -- from verifycode.Charset). NULL when no verification is pending.
    pending_email_token      BLOB,
    pending_email_expires_at DATETIME,
    -- Counts attempts against the active pending_email_token. Reset to 0
    -- whenever a new token is issued; force-expires the token at >5.
    pending_email_attempts   INTEGER NOT NULL DEFAULT 0,
    -- When the pending-mail gate opens again: the mint arms it one
    -- resend cooldown ahead, a failed-send clear one failure window
    -- ahead, and every other clear NULLs it. The gate reads this, never
    -- the expiry -- ConsumeVerificationAttempt force-expires a burned
    -- code by moving the expiry to now, and a derivation would then read
    -- a brand-new burned code as cooled down and re-mint inside the
    -- cooldown.
    pending_email_unblocked_at    DATETIME,
    -- When pending_email was last written or had its code cleared.
    -- ClearStalePendingEmails compares this column (not users.updated_at) to
    -- reap abandoned codeless addresses, so unrelated user writes such as
    -- UpdatePrefs cannot reset the retention clock.
    pending_email_updated_at      DATETIME,
    -- Account-recovery break-glass: token stored hashed (SHA-256 hex).
    pending_recovery_token      VARCHAR(64) NOT NULL DEFAULT '',
    pending_recovery_expires_at DATETIME,
    pending_recovery_attempts   INTEGER NOT NULL DEFAULT 0,
    -- When the recovery gate opens again; see
    -- pending_email_unblocked_at for the semantics
    -- (ConsumeRecoveryAttemptByToken force-expires the same way).
    pending_recovery_unblocked_at DATETIME,
    -- Whether this account is EXEMPT from the first-credential rule -- not
    -- whether a password works. The solo bootstrap sets it true with an empty
    -- hash, which is exactly what routes solo past a rule no solo account could
    -- satisfy. "Can this account sign in with a password?" is a different
    -- question, answered by store.User.HasUsablePassword() from the stored hash.
    first_credential_exempt             INTEGER NOT NULL DEFAULT 1,
    is_admin                 INTEGER NOT NULL DEFAULT 0,
    prefs          BLOB,
    created_at     DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at     DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    -- Monotonic credential epoch. Sessions and bearer rows copy this
    -- value when issued; user-wide revocation increments it so stale
    -- credentials fail without depending on timestamp precision or
    -- cross-host clock agreement. Each increment also records a durable
    -- user-token revocation event, which closes cookie channels and evicts
    -- bearer caches across hub processes.
    auth_generation          BIGINT NOT NULL DEFAULT 0,
    deleted_at     DATETIME
);
CREATE UNIQUE INDEX idx_users_username ON users(username) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX idx_users_email ON users(email) WHERE email != '' AND deleted_at IS NULL;
CREATE INDEX idx_users_deleted_at ON users(deleted_at) WHERE deleted_at IS NOT NULL;
CREATE INDEX idx_users_created_at ON users(created_at DESC, id DESC) WHERE deleted_at IS NULL;
-- Verification codes are looked up per-user (the session identifies who),
-- so no global token index is needed. Index expiry instead, for cleanup.
CREATE INDEX idx_users_pending_email_expires_at ON users(pending_email_expires_at) WHERE pending_email_expires_at IS NOT NULL;
-- Recovery tokens are looked up by hash on complete; index non-empty
-- values so Completes do not scan the users table.
CREATE INDEX IF NOT EXISTS idx_users_pending_recovery_token ON users(pending_recovery_token) WHERE pending_recovery_token != '';
-- GetFirstAdmin scans for the earliest non-deleted admin (bootstrap path).
-- Partial on (is_admin, deleted_at) keeps the index tiny;
-- created_at lets the ORDER BY + LIMIT 1 hit the first leaf directly.
-- The predicate MUST be spelled `is_admin = 1` -- SQLite's partial-index
-- matcher is syntactic, so a bare `is_admin` predicate never matches
-- GetFirstAdmin's `is_admin = 1` term and the index goes unused.
CREATE INDEX idx_users_is_admin ON users(created_at) WHERE is_admin = 1 AND deleted_at IS NULL;

CREATE TABLE user_sync_heads (
    user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    rev     BIGINT NOT NULL DEFAULT 0 CHECK (rev >= 0),
    last_layout_rev BIGINT NOT NULL DEFAULT 0 CHECK (typeof(last_layout_rev) = 'integer'),
    CHECK (last_layout_rev >= 0 AND last_layout_rev <= rev)
);

CREATE TABLE user_client_acks (
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    client_id       TEXT NOT NULL CHECK (client_id <> ''),
    last_client_seq BIGINT NOT NULL DEFAULT 0 CHECK (last_client_seq >= 0),
    updated_at      DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    PRIMARY KEY (user_id, client_id)
);
CREATE INDEX idx_user_client_acks_updated_at ON user_client_acks(updated_at);

-- Auth sessions
CREATE TABLE user_sessions (
    id              TEXT PRIMARY KEY,
    -- HMAC-SHA256 of the session secret, keyed by the token pepper. The cookie
    -- is "<id>_<secret>"; the id is public and the Hub never stores the secret.
    secret_hash BLOB NOT NULL CHECK (typeof(secret_hash) = 'blob' AND length(secret_hash) = 32),
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at      DATETIME NOT NULL,
    created_at      DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    last_active_at  DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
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
    elevation_proven_at     DATETIME,
    elevation_expires_at  DATETIME,
    user_agent      BLOB NOT NULL,
    ip_address      BLOB NOT NULL,
    -- The built-in app that this session was issued to through the browser
    -- handoff. NULL for a session that signed in on the Hub's own page. No
    -- foreign key: only the token exchange of a built-in app writes it.
    issued_to_client TEXT,
    -- Both or neither: the schema requires the pair, and Go also validates it.
    -- Half a pair is not a state the rest of the hub should have to consider:
    -- a deadline with no anchor is one the slide statement cannot clamp,
    -- because it has nothing to measure the absolute cap from. Same shape as
    -- the (seq, published_at) pair in revocation_events below.
    CHECK ((elevation_proven_at IS NULL) = (elevation_expires_at IS NULL))
);
-- Serves the plain user_id lookups (prefix) AND the per-user keyset listing
-- ListUserSessionsByUserID (user_id =, ORDER BY last_active_at DESC, id DESC),
-- so that query both seeks and rides the index instead of TEMP-sorting.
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
    id            TEXT PRIMARY KEY,
    -- HMAC-SHA256 of the worker's bearer token, keyed by the token pepper.
    auth_token_hash BLOB NOT NULL UNIQUE CHECK (typeof(auth_token_hash) = 'blob' AND length(auth_token_hash) = 32),
    registered_by TEXT NOT NULL REFERENCES users(id),
    -- The public keys the worker registered with. Connect refuses a hello
    -- whose keys differ, so a stolen auth token cannot attach other keys to
    -- this worker. No query updates them: new keys need a new registration,
    -- which creates a new row.
    p521_public_key BLOB NOT NULL,
    mlkem_public_key  BLOB NOT NULL,
    slhdsa_public_key BLOB NOT NULL,
    created_at    DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    last_seen_at  DATETIME,
    -- True for rows created by Server.RegisterWorker, the in-process
    -- bypass the solo launcher uses to bring up the co-located local
    -- worker. The owner's deregistration path refuses these, and the admin
    -- path refuses one while it is connected, so the user can't accidentally
    -- tear down the running bundled desktop worker: the next launch would
    -- just register a fresh worker, and the running worker would stop until
    -- that launch.
    auto_registered INTEGER NOT NULL DEFAULT 0,
    -- Registration recovery metadata. attempt_id is the worker-side
    -- durable attempt identity (32 lowercase hex chars, validated at
    -- the application boundary); key_hash is the SHA-256 digest of the
    -- registration key. Both are NULL together on every row a
    -- registration attempt did not create. Each UNIQUE index admits
    -- multiple NULLs and rejects duplicate non-NULL values.
    registration_attempt_id TEXT DEFAULT NULL UNIQUE,
    registration_key_hash BLOB DEFAULT NULL UNIQUE,
    -- Soft-delete timestamp. The store derives WorkerStatus from this column
    -- alone, and no column stores the status:
    --   ACTIVE:  deleted_at IS NULL
    --   DELETED: deleted_at IS NOT NULL
    -- Deregistering a worker sets deleted_at immediately, revoking its bearer
    -- token on every endpoint at once. The soft-deleted row is retained for
    -- cleanupRetention so an offline worker that reconnects receives
    -- WORKER_DELETED and clears its local state.
    deleted_at    DATETIME,
    CONSTRAINT workers_registration_attempt CHECK (
        (registration_attempt_id IS NULL AND registration_key_hash IS NULL)
        OR (
            registration_attempt_id IS NOT NULL
            AND length(registration_attempt_id) = 32
            AND registration_key_hash IS NOT NULL
            AND typeof(registration_key_hash) = 'blob'
            AND length(registration_key_hash) = 32
        )
    ),
    -- The solo launcher's in-process bypass creates no registration
    -- attempt, so a bundled row can never carry one.
    CONSTRAINT workers_auto_registration_attempt CHECK (
        auto_registered = 0 OR registration_attempt_id IS NULL
    )
);
-- Every row: the HardDeleteUsersBefore NOT EXISTS (workers.registered_by =
-- users.id) point probe must see soft-deleted rows too, and so must the
-- registered_by foreign key.
CREATE INDEX idx_workers_registered_by ON workers(registered_by);
-- The keyset listings (created_at DESC, id DESC), partial on the live/deleted
-- predicate each query spells, so the composite ORDER BY rides the index
-- instead of top-N sorting:
--   ListWorkersByUserID                              -> idx_workers_registered_by_created
--   ListWorkersAdminLiveByUser                       -> idx_workers_registered_by_created
--   ListWorkersAdminLive                             -> idx_workers_created_at
--   ListWorkersAdminDeletedByUser                    -> idx_workers_registered_by_deleted_created
--   ListWorkersAdminDeleted                          -> idx_workers_deleted_created
CREATE INDEX idx_workers_registered_by_created ON workers(registered_by, created_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX idx_workers_created_at ON workers(created_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX idx_workers_registered_by_deleted_created ON workers(registered_by, created_at DESC, id DESC) WHERE deleted_at IS NOT NULL;
CREATE INDEX idx_workers_deleted_created ON workers(created_at DESC, id DESC) WHERE deleted_at IS NOT NULL;
CREATE INDEX idx_workers_deleted_at ON workers(deleted_at) WHERE deleted_at IS NOT NULL;

-- The enrollment revision survives the removal of the Worker's row.
CREATE TABLE worker_enrollment_revisions (
    user_id TEXT NOT NULL PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    revision BIGINT NOT NULL CHECK (typeof(revision) = 'integer' AND revision > 0)
);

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
    id          TEXT PRIMARY KEY, -- public id; the key itself is never stored
    key_hash BLOB NOT NULL UNIQUE CHECK (typeof(key_hash) = 'blob' AND length(key_hash) = 32),
    created_by  TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at  DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    expires_at  DATETIME NOT NULL
);
CREATE INDEX idx_worker_registration_keys_expires_at ON worker_registration_keys(expires_at);
CREATE INDEX idx_worker_registration_keys_created_by ON worker_registration_keys(created_by);
CREATE INDEX idx_worker_registration_keys_created_at ON worker_registration_keys(created_at DESC, id DESC);


-- Sidebar sections (per-user grouping of sidebar panels)
CREATE TABLE workspace_sections (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         BLOB NOT NULL,
    position     TEXT NOT NULL,
    -- SectionType and Sidebar ordinals (proto/leapmux/v1/section.proto).
    -- TestEnumColumnChecksMatchTheirProtoRanges checks both ranges.
    section_type INTEGER NOT NULL CHECK (typeof(section_type) = 'integer') CHECK (section_type BETWEEN 1 AND 8),
    sidebar      INTEGER NOT NULL DEFAULT 1 CHECK (typeof(sidebar) = 'integer') CHECK (sidebar BETWEEN 1 AND 2),
    created_at   DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    -- The parent key of workspace_section_items' composite foreign key.
    UNIQUE (id, user_id)
);
CREATE INDEX idx_workspace_sections_user_id ON workspace_sections(user_id);
-- Concurrent requests to seed a missing panel must create only one row.
CREATE UNIQUE INDEX idx_workspace_sections_user_default_type
    ON workspace_sections(user_id, section_type);

-- Workspaces (hub-owned registry) -- must come before workspace_section_items.
-- No column has the title. Only the Workers of the owner know it.
CREATE TABLE workspaces (
    id            TEXT PRIMARY KEY CHECK (id <> ''),
    owner_user_id TEXT NOT NULL REFERENCES users(id),
    pinned        INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
    -- A Worker of the owner created this workspace for an Automation. A Worker can list and
    -- delete only such a workspace.
    for_automation INTEGER NOT NULL DEFAULT 0 CHECK (for_automation IN (0, 1)),
    root_node_id  TEXT NOT NULL CHECK (root_node_id <> ''),
    locations_arranged INTEGER NOT NULL DEFAULT 0 CHECK (locations_arranged IN (0, 1)),
    created_at    DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    deleted_at    DATETIME,
    -- The parent key of the composite foreign keys that tie a placement and a
    -- tab row to a workspace their own user owns.
    UNIQUE (id, owner_user_id)
);
CREATE INDEX idx_workspaces_owner_live ON workspaces(owner_user_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_workspaces_owner_user_id ON workspaces(owner_user_id);
CREATE INDEX idx_workspaces_deleted_at ON workspaces(deleted_at) WHERE deleted_at IS NOT NULL;

-- The order of the changes of each user. Each Worker holds the data itself, and the Hub
-- cannot read it. history_hash covers every change up to change_position. The dropped_
-- columns belong to the last change that the Hub deleted.
CREATE TABLE account_store_heads (
    user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    change_position INTEGER NOT NULL CHECK (typeof(change_position) = 'integer' AND change_position >= 0),
    history_hash BLOB NOT NULL CHECK (typeof(history_hash) = 'blob' AND length(history_hash) = 32),
    dropped_position INTEGER NOT NULL,
    dropped_hash BLOB NOT NULL CHECK (typeof(dropped_hash) = 'blob' AND length(dropped_hash) = 32),
    CHECK (typeof(dropped_position) = 'integer' AND dropped_position BETWEEN 0 AND change_position)
);

-- The present revision of each object. A deleted one stays for good, so that a machine that
-- returns late cannot bring the object back.
CREATE TABLE account_store_revisions (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    object_id TEXT NOT NULL CHECK (object_id <> ''),
    revision INTEGER NOT NULL CHECK (typeof(revision) = 'integer' AND revision >= 1),
    deleted INTEGER NOT NULL CHECK (deleted IN (0, 1)),
    PRIMARY KEY (user_id, object_id)
);

-- The changes that some Worker does not have yet.
CREATE TABLE account_store_changes (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    change_position INTEGER NOT NULL CHECK (typeof(change_position) = 'integer' AND change_position >= 1),
    change_id TEXT NOT NULL CHECK (change_id <> ''),
    history_hash BLOB NOT NULL CHECK (typeof(history_hash) = 'blob' AND length(history_hash) = 32),
    committed_ms INTEGER NOT NULL CHECK (typeof(committed_ms) = 'integer' AND committed_ms > 0),
    sealed BLOB NOT NULL CHECK (typeof(sealed) = 'blob' AND length(sealed) IN (1024, 2048, 4096, 8192, 16384, 32768, 65536, 131072, 262144, 524288, 1048576, 2097152)),
    PRIMARY KEY (user_id, change_position),
    UNIQUE (user_id, change_id)
);

CREATE INDEX idx_account_store_changes_committed ON account_store_changes(committed_ms);

-- The key of a change, wrapped for each registered Worker (LMXS).
CREATE TABLE account_store_change_keys (
    user_id TEXT NOT NULL,
    change_position INTEGER NOT NULL,
    worker_id TEXT NOT NULL REFERENCES workers(id) ON DELETE CASCADE,
    wrapped_key BLOB NOT NULL CHECK (typeof(wrapped_key) = 'blob' AND length(wrapped_key) = 1754),
    PRIMARY KEY (user_id, change_position, worker_id),
    FOREIGN KEY (user_id, change_position) REFERENCES account_store_changes(user_id, change_position) ON DELETE CASCADE
);

CREATE INDEX idx_account_store_change_keys_worker ON account_store_change_keys(worker_id);

-- How far each Worker is. A Worker without a row never asked. stated_position decides which
-- Worker starts the order again when nobody can send a full copy.
CREATE TABLE account_store_workers (
    worker_id TEXT PRIMARY KEY REFERENCES workers(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    confirmed_position INTEGER NOT NULL CHECK (typeof(confirmed_position) = 'integer' AND confirmed_position >= 0),
    stated_position INTEGER NOT NULL CHECK (typeof(stated_position) = 'integer' AND stated_position >= 0),
    needs_copy INTEGER NOT NULL CHECK (needs_copy IN (0, 1)),
    contact_ms INTEGER NOT NULL CHECK (typeof(contact_ms) = 'integer' AND contact_ms > 0)
);

CREATE INDEX idx_account_store_workers_user ON account_store_workers(user_id);

-- A full copy on its way to one Worker. Only a complete one counts. An unfinished one is a
-- claim of its source for 10 minutes. source_worker_id has no foreign key, because a
-- complete copy outlives the removal of its source.
CREATE TABLE account_store_copies (
    for_worker_id TEXT PRIMARY KEY REFERENCES workers(id) ON DELETE CASCADE,
    source_worker_id TEXT NOT NULL,
    copy_id TEXT NOT NULL CHECK (copy_id <> ''),
    change_position INTEGER NOT NULL CHECK (typeof(change_position) = 'integer' AND change_position >= 0),
    history_hash BLOB NOT NULL CHECK (typeof(history_hash) = 'blob' AND length(history_hash) = 32),
    pages INTEGER NOT NULL CHECK (typeof(pages) = 'integer' AND pages BETWEEN 1 AND 128),
    complete INTEGER NOT NULL CHECK (complete IN (0, 1)),
    started_ms INTEGER NOT NULL CHECK (typeof(started_ms) = 'integer' AND started_ms > 0),
    wrapped_key BLOB NOT NULL CHECK (typeof(wrapped_key) = 'blob' AND length(wrapped_key) = 1754)
);

CREATE INDEX idx_account_store_copies_source ON account_store_copies(source_worker_id);
CREATE INDEX idx_account_store_copies_started ON account_store_copies(started_ms);

CREATE TABLE account_store_copy_pages (
    for_worker_id TEXT NOT NULL,
    page INTEGER NOT NULL CHECK (typeof(page) = 'integer' AND page >= 1),
    sealed BLOB NOT NULL CHECK (typeof(sealed) = 'blob' AND length(sealed) IN (1024, 2048, 4096, 8192, 16384, 32768, 65536, 131072, 262144, 524288, 1048576, 2097152)),
    PRIMARY KEY (for_worker_id, page),
    FOREIGN KEY (for_worker_id) REFERENCES account_store_copies(for_worker_id) ON DELETE CASCADE
);

CREATE TABLE checkout_pin_reservations (
    pin_id TEXT PRIMARY KEY,
    owner_user_id TEXT NOT NULL,
    worker_id TEXT NOT NULL,
    expires_ms BIGINT NOT NULL,
    FOREIGN KEY (owner_user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX idx_pin_expiry ON checkout_pin_reservations(expires_ms);
CREATE INDEX idx_checkout_pin_reservations_owner ON checkout_pin_reservations(owner_user_id);

-- Workspace-to-section placements. Workspace access is owner-only, so a
-- workspace has at most one placement, keyed by workspace_id. The two
-- composite foreign keys make a placement whose user differs from the
-- workspace's owner or from the section's user impossible to store: the
-- placement's user must own both.
CREATE TABLE workspace_section_items (
    -- NOT NULL: SQLite lets a non-INTEGER PRIMARY KEY column hold NULL.
    workspace_id TEXT NOT NULL PRIMARY KEY,
    user_id      TEXT NOT NULL,
    -- A workspace without an explicit section still has a rank.
    section_id   TEXT,
    position     TEXT NOT NULL,
    archived_layout_rev BIGINT NOT NULL DEFAULT 0 CHECK (typeof(archived_layout_rev) = 'integer' AND archived_layout_rev >= 0),
    -- The placement's user must own both the workspace and the section.
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspaces(id, owner_user_id) ON DELETE CASCADE,
    FOREIGN KEY (section_id, user_id) REFERENCES workspace_sections(id, user_id) ON DELETE CASCADE
);
CREATE INDEX idx_workspace_section_items_user ON workspace_section_items(user_id);
CREATE INDEX idx_workspace_section_items_section ON workspace_section_items(section_id, user_id);

-- Normalized Layout and Command Idempotency
CREATE TABLE user_command_receipts (
    user_id          TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    idempotency_key  TEXT NOT NULL CHECK (idempotency_key <> ''),
    principal_id     TEXT NOT NULL CHECK (principal_id <> ''),
    request_hash     BLOB NOT NULL CHECK (length(request_hash) = 32),
    -- Encrypted serialized LayoutCommandResult (44-byte XChaCha20-Poly1305 overhead).
    response_payload BLOB NOT NULL CHECK (length(response_payload) > 44),
    expires_at       DATETIME NOT NULL,
    PRIMARY KEY (user_id, idempotency_key)
);
CREATE INDEX idx_user_command_receipts_expires_at ON user_command_receipts(expires_at);

CREATE TABLE layout_nodes (
    user_id         TEXT NOT NULL,
    node_id         TEXT NOT NULL CHECK (node_id <> ''),
    workspace_id    TEXT NOT NULL CHECK (workspace_id <> ''),
    -- NodeKind ordinal: 1=LEAF, 2=SPLIT, 3=GRID.
    kind            INTEGER NOT NULL CHECK (typeof(kind) = 'integer') CHECK (kind BETWEEN 1 AND 3),
    leaf_rev        BIGINT NOT NULL DEFAULT 0 CHECK (typeof(leaf_rev) = 'integer' AND leaf_rev >= 0),
    parent_id       TEXT NOT NULL DEFAULT '',
    position        TEXT NOT NULL DEFAULT '',
    -- SplitDirection ordinal (SPLIT only): 1=HORIZONTAL, 2=VERTICAL.
    direction       INTEGER CHECK (direction IS NULL OR typeof(direction) = 'integer') CHECK (direction BETWEEN 1 AND 2),
    ratios_json     TEXT CHECK (ratios_json IS NULL OR json_valid(ratios_json)),
    grid_rows       INTEGER CHECK (grid_rows IS NULL OR (typeof(grid_rows) = 'integer' AND grid_rows BETWEEN 1 AND 20)),
    grid_cols       INTEGER CHECK (grid_cols IS NULL OR (typeof(grid_cols) = 'integer' AND grid_cols BETWEEN 1 AND 20)),
    row_ratios_json TEXT CHECK (row_ratios_json IS NULL OR json_valid(row_ratios_json)),
    col_ratios_json TEXT CHECK (col_ratios_json IS NULL OR json_valid(col_ratios_json)),
    PRIMARY KEY (user_id, node_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspaces(id, owner_user_id) ON DELETE CASCADE
);
CREATE INDEX idx_layout_nodes_workspace ON layout_nodes(user_id, workspace_id);

CREATE TABLE layout_floating_windows (
    user_id      TEXT NOT NULL,
    window_id    TEXT NOT NULL CHECK (window_id <> ''),
    workspace_id TEXT NOT NULL CHECK (workspace_id <> ''),
    root_node_id TEXT NOT NULL CHECK (root_node_id <> ''),
    x            REAL NOT NULL,
    y            REAL NOT NULL,
    width        REAL NOT NULL CHECK (width > 0.0),
    height       REAL NOT NULL CHECK (height > 0.0),
    opacity      REAL NOT NULL CHECK (opacity >= 0.0 AND opacity <= 1.0),
    PRIMARY KEY (user_id, window_id),
    UNIQUE (user_id, root_node_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspaces(id, owner_user_id) ON DELETE CASCADE,
    FOREIGN KEY (user_id, root_node_id) REFERENCES layout_nodes(user_id, node_id) ON DELETE CASCADE
);
CREATE INDEX idx_layout_floating_windows_workspace ON layout_floating_windows(user_id, workspace_id);

CREATE TABLE layout_tabs (
    user_id            TEXT NOT NULL,
    tab_id             TEXT NOT NULL CHECK (tab_id <> ''),
    workspace_id       TEXT NOT NULL CHECK (workspace_id <> ''),
    tile_id            TEXT NOT NULL CHECK (tile_id <> ''),
    -- TabType ordinal (1..15).
    tab_type           INTEGER NOT NULL CHECK (typeof(tab_type) = 'integer') CHECK (tab_type BETWEEN 1 AND 15),
    worker_id          TEXT NOT NULL DEFAULT '',
    position           TEXT NOT NULL,
    parent_tab_id      TEXT NOT NULL DEFAULT '',
    parent_rev         BIGINT NOT NULL DEFAULT 0 CHECK (parent_rev >= 0),
    created_rev        BIGINT NOT NULL DEFAULT 0 CHECK (typeof(created_rev) = 'integer' AND created_rev >= 0),
    -- Internal Hub sync rev stamped on every insert/update for Worker inventory admission checks.
    updated_rev        BIGINT NOT NULL DEFAULT 0 CHECK (updated_rev >= 0),
    -- TabDisplayMode ordinal (1..3, FILE only).
    display_mode       INTEGER CHECK (display_mode IS NULL OR typeof(display_mode) = 'integer') CHECK (display_mode BETWEEN 1 AND 3),
    -- TabFileViewMode ordinal (1..6, FILE only).
    file_view_mode     INTEGER CHECK (file_view_mode IS NULL OR typeof(file_view_mode) = 'integer') CHECK (file_view_mode BETWEEN 1 AND 6),
    -- TabFileDiffBase ordinal (1..4, FILE only).
    file_diff_base     INTEGER CHECK (file_diff_base IS NULL OR typeof(file_diff_base) = 'integer') CHECK (file_diff_base BETWEEN 1 AND 4),
    -- TabArtifactViewMode ordinal (1..4, ARTIFACT only).
    artifact_view_mode INTEGER CHECK (artifact_view_mode IS NULL OR typeof(artifact_view_mode) = 'integer') CHECK (artifact_view_mode BETWEEN 1 AND 4),
    -- TabAttentionMode ordinal (1..3); 2 = DELEGATED requires a parent (guarded by enum_column_numbering_test.go).
    attention_mode     INTEGER NOT NULL DEFAULT 1 CHECK (typeof(attention_mode) = 'integer') CHECK (attention_mode BETWEEN 1 AND 3),
    pinned             INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
    CHECK (attention_mode <> 2 OR parent_tab_id <> ''),
    PRIMARY KEY (user_id, tab_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspaces(id, owner_user_id) ON DELETE CASCADE,
    FOREIGN KEY (user_id, tile_id) REFERENCES layout_nodes(user_id, node_id) ON DELETE CASCADE
);
CREATE INDEX idx_layout_tabs_worker ON layout_tabs(user_id, worker_id);
CREATE INDEX idx_layout_tabs_workspace ON layout_tabs(workspace_id, user_id);
CREATE INDEX idx_layout_tabs_tile ON layout_tabs(user_id, tile_id);
CREATE INDEX idx_layout_tabs_parent ON layout_tabs(user_id, parent_tab_id);

CREATE TABLE native_agent_tab_lineages (
    user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    tab_id        TEXT NOT NULL CHECK (tab_id <> ''),
    worker_id     TEXT NOT NULL CHECK (worker_id <> ''),
    root_agent_id TEXT NOT NULL CHECK (root_agent_id <> ''),
    PRIMARY KEY (user_id, tab_id)
);
CREATE INDEX idx_native_agent_tab_lineages_root
    ON native_agent_tab_lineages(user_id, worker_id, root_agent_id);

CREATE TABLE workspace_location_order (
    user_id      TEXT NOT NULL,
    workspace_id TEXT NOT NULL,
    worker_id    TEXT NOT NULL CHECK (worker_id <> ''),
    location_id  BLOB NOT NULL CHECK (typeof(location_id) = 'blob' AND length(location_id) = 32),
    ordinal      INTEGER NOT NULL CHECK (typeof(ordinal) = 'integer' AND ordinal >= 0),
    PRIMARY KEY (user_id, workspace_id, location_id),
    UNIQUE (user_id, workspace_id, ordinal),
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspaces(id, owner_user_id) ON DELETE CASCADE
);

CREATE TABLE workspace_checkout_pins (
    user_id      TEXT NOT NULL,
    workspace_id TEXT NOT NULL,
    pin_id       TEXT NOT NULL CHECK (pin_id <> ''),
    worker_id    TEXT NOT NULL CHECK (worker_id <> ''),
    created_at   DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    PRIMARY KEY (user_id, workspace_id, pin_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspaces(id, owner_user_id) ON DELETE CASCADE
);
CREATE INDEX idx_workspace_checkout_pins_worker ON workspace_checkout_pins(user_id, worker_id);

-- Layout journal
CREATE TABLE layout_event_heads (
    user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    journal_id TEXT NOT NULL CHECK (journal_id <> ''),
    -- Encrypted 32-byte HMAC cursor key carries 44 bytes of XChaCha20-Poly1305
    -- envelope overhead (4-byte version + 24-byte nonce + 16-byte tag) = 76 bytes.
    cursor_key BLOB NOT NULL CHECK (length(cursor_key) = 76),
    high_sequence BIGINT NOT NULL DEFAULT 0 CHECK (high_sequence >= 0),
    floor_sequence BIGINT NOT NULL DEFAULT 0 CHECK (floor_sequence >= 0 AND floor_sequence <= high_sequence)
);

CREATE TABLE layout_event_entries (
    user_id TEXT NOT NULL REFERENCES layout_event_heads(user_id) ON DELETE CASCADE,
    sequence BIGINT NOT NULL CHECK (sequence > 0),
    observed_unix_millis BIGINT NOT NULL,
    -- Encrypted serialized LayoutEventFact carries 44 bytes of envelope overhead,
    -- so > 44 rejects an empty plaintext payload.
    fact BLOB NOT NULL CHECK (length(fact) > 44),
    PRIMARY KEY (user_id, sequence)
);

-- A scoped reader can finish after its deletion fact expires.
CREATE TABLE layout_workspace_ends (
    user_id TEXT NOT NULL REFERENCES layout_event_heads(user_id) ON DELETE CASCADE,
    workspace_id TEXT NOT NULL CHECK (workspace_id <> ''),
    final_sequence BIGINT NOT NULL CHECK (final_sequence > 0),
    PRIMARY KEY (user_id, workspace_id)
);

-- Durable revocation stream. Token/user mutations write pending events
-- in the same transaction as the state transition. Watchers publish those
-- facts into a gapless seq stream before consuming them, so cursors are
-- based on durable sequence numbers rather than wall-clock timestamps.
CREATE TABLE revocation_events (
    id         TEXT PRIMARY KEY,
    -- A RevocationEventKind ordinal. idx_revocation_events_session_revoked
    -- spells SESSION_REVOKED as the literal 2; TestRevocationEventKindNumbering
    -- pins it, because a partial index is frozen history a query parameter
    -- cannot reach.
    kind       INTEGER NOT NULL CHECK (typeof(kind) = 'integer') CHECK (kind BETWEEN 1 AND 9),
    subject_id TEXT NOT NULL,
    user_id    TEXT NOT NULL,
    user_auth_generation BIGINT NOT NULL DEFAULT 0,
    policy_generation BIGINT NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    seq BIGINT UNIQUE CHECK (seq IS NULL OR seq > 0),
    published_at DATETIME,
    CHECK ((seq IS NULL) = (published_at IS NULL))
);
CREATE INDEX idx_revocation_events_pending ON revocation_events(created_at, id) WHERE seq IS NULL;
CREATE INDEX idx_revocation_events_published ON revocation_events(published_at, seq) WHERE seq IS NOT NULL;
CREATE INDEX idx_revocation_events_session_revoked ON revocation_events(subject_id) WHERE kind = 2;

CREATE TABLE revocation_event_sequence (
    id       INTEGER PRIMARY KEY CHECK (id = 1),
    last_seq BIGINT NOT NULL CHECK (last_seq >= 0)
);
INSERT INTO revocation_event_sequence (id, last_seq) VALUES (1, 0);

-- Singleton lock row that serializes concurrent initial-admin /setup writes
-- across Hub replicas when the users table is still empty.
CREATE TABLE initial_setup_lock (
    id  INTEGER PRIMARY KEY CHECK (id = 1),
    seq INTEGER NOT NULL DEFAULT 0
);
INSERT INTO initial_setup_lock (id, seq) VALUES (1, 0);

CREATE TABLE hub_runtime_lease (
    singleton_id     INTEGER PRIMARY KEY CHECK (singleton_id = 1),
    holder_id        TEXT NOT NULL CHECK (holder_id <> ''),
    cursor_seq       BIGINT NOT NULL CHECK (cursor_seq >= 0),
    lease_expires_at DATETIME NOT NULL
);

-- Registered apps: everything that may ask an account for access.
--
-- The control CLI is one row here rather than a special case in the code. So
-- is the administrator-issued service credential, which runs no flow at all
-- and exists so api_tokens.client_id can stay NOT NULL.
CREATE TABLE oauth_clients (
    client_id             TEXT PRIMARY KEY,
    -- NULL = hub-wide (an administrator registered it, or it self-registered);
    -- non-NULL = that user's private app. ONE column carries the whole
    -- visibility rule, so no second flag can disagree with it.
    owner_user_id         TEXT REFERENCES users(id) ON DELETE CASCADE,
    -- NULL is a PUBLIC client and non-NULL is a CONFIDENTIAL one. There is no
    -- second column, so "public client with a secret" is unsayable.
    secret_hash           BLOB,
    client_name           BLOB NOT NULL,
    -- Stored at registration and served from /oauth/apps/<id>/icon, same
    -- origin. A REMOTE logo URL would be a beacon: it tells the app operator
    -- when the consent page rendered and from which IP, and its bytes are
    -- chosen by the registrant, so nothing would stop an unverified app
    -- serving a well-known icon.
    icon_blob             BLOB,
    icon_media_type       BLOB,
    client_uri            BLOB NOT NULL,
    -- Newline-delimited exact-match list. A URI cannot contain a raw newline,
    -- so the delimiter is unambiguous by the grammar of the values.
    redirect_uris         BLOB NOT NULL,
    -- Space-delimited, the RFC 6749 section 3.3 wire format: the ceiling on
    -- what this app may reach.
    --
    -- LIVE, not consent-time. loadBearer narrows every stored grant to it at
    -- validation, so removing a permission here takes it from the credentials
    -- the app already holds -- the same argument elevation_allowed makes just
    -- below, over the same registration. Applied only at the consent it would
    -- make that edit a silent no-op for every credential already issued, whose
    -- owner's only remedy would be to disconnect the app entirely.
    --
    -- It only ever NARROWS: the stored granted_scopes is the other half of the
    -- intersection, so putting a permission back does not hand it to a
    -- credential whose owner never consented to it.
    scopes                BLOB NOT NULL,
    grant_types           BLOB NOT NULL,
    -- Whether this app may run the step-up leg. NOT a trust tier and NOT a
    -- scope: the elevation window is orthogonal to the scope set and
    -- MULTIPLIES it, so no grant field could express it and mean anything.
    -- The owner sets it; ElevateAPIToken carries the same condition, and
    -- loadBearer re-reads it, so turning it off closes every live window on
    -- the next request rather than at the next write.
    elevation_allowed     BOOLEAN NOT NULL DEFAULT FALSE,
    policy_generation     INTEGER NOT NULL DEFAULT 0 CHECK (policy_generation >= 0),
    -- Whether an authorization for this app mints a Hub session rather than
    -- an app credential: the desktop's browser handoff. A CONSTANT OF THE
    -- BUILD, like client_name and grant_types -- only SeedBuiltIns writes it,
    -- and every boot reconciles it -- because minting a session hands out the
    -- account itself and a registration surface that could turn this on would
    -- let any app ask for a full session instead of a scoped credential. The
    -- consent page reads it, and the consent POST writes the fork it decided
    -- onto the code row (oauth_authorization_codes.redemption_kind).
    -- An AppRegistrationSource ordinal: who put this registration in the table.
    registration_source   INTEGER NOT NULL CHECK (typeof(registration_source) = 'integer') CHECK (registration_source BETWEEN 1 AND 4),
    -- An administrator vouched. NULL is the unverified marker the consent page
    -- renders, and it is what keeps a self-registered app out of the hub-wide
    -- catalogue.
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
    verified_at           DATETIME,
    verified_by_user_id   TEXT,
    created_at            DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    updated_at            DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    revoked_at            DATETIME,
    CHECK ((verified_at IS NULL) = (verified_by_user_id IS NULL))
);
-- Serves the per-user app list (a user's own private apps) and the hub-wide
-- one (owner_user_id IS NULL), which is the same seek with a NULL key.
CREATE INDEX idx_oauth_clients_owner ON oauth_clients(owner_user_id, created_at DESC, client_id DESC);
CREATE INDEX idx_oauth_clients_revoked_at ON oauth_clients(revoked_at) WHERE revoked_at IS NOT NULL;

-- The two built-in registrations are NOT seeded here. Their fields are
-- constants of the build (see internal/hub/oauthapp), so every store open
-- seeds and reconciles them through store.SeedBuiltIns -- an upsert whose
-- conflict branch rewrites only the constant columns, leaving the operator's
-- elevation decision, the vouch and the row's own dates as the last writer
-- left them. That is also what makes this migration safe to have shipped
-- with the seed rows inline: a database it seeded before the seed moved is
-- reconciled on the next boot.

-- Durable, low-churn API tokens used by the leapmux control CLI (and any
-- future mobile / IDE / integration). Each row's id appears verbatim in
-- the bearer string ("lmx_<id>_<secret>") so verification is a single
-- primary-key lookup. The secret is HMAC-SHA256(secret, server_pepper)
-- so a leaked snapshot still requires the pepper to verify.
--
-- previous_refresh_hash + previous_refresh_expires_at implement
-- refresh-token rotation with reuse detection: if a presented refresh
-- matches previous_refresh_hash within the grace window, we treat it as
-- a benign client retry and return the same new pair; if it matches
-- after the window, we treat it as compromise and revoke the row.
CREATE TABLE api_tokens (
    id                            TEXT PRIMARY KEY,
    user_id                       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    -- WHICH APP holds this credential. NOT NULL, and RESTRICT rather than
    -- CASCADE: a hard delete of an app with live credentials is refused, and
    -- the surface offers REVOKE instead, which cascades with each row's
    -- lifecycle effects (cache eviction, lease drain, channel close).
    client_id                     TEXT NOT NULL REFERENCES oauth_clients(client_id) ON DELETE RESTRICT,
    -- ONE APP, MANY INSTALLATIONS: the app is client_id, and this is which
    -- copy of it ("trustin's MacBook"). It was client_name, which fused the
    -- two facts into one column that the consent page then had to trust the
    -- caller for.
    installation_name             BLOB NOT NULL,
    -- The canonical RFC 6749 section 3.3 scope string the consent granted.
    -- NO DEFAULT, deliberately: an INSERT that omits it fails at the schema
    -- rather than storing a silent empty grant that nobody notices until an
    -- app stops working. The empty string is a legitimate value (a credential
    -- that reaches nothing) and a caller must state it.
    granted_scopes                BLOB NOT NULL,
    -- WHICH CEREMONY issued this credential: an ApiTokenIssuance ordinal
    -- (proto/leapmux/v1/storage.proto), 1 authorization code, 2 device code,
    -- 3 administrator. No DEFAULT: every mint states it.
    -- TestEnumColumnChecksMatchTheirProtoRanges checks the range.
    issuance                      INTEGER NOT NULL CHECK (typeof(issuance) = 'integer') CHECK (issuance BETWEEN 1 AND 3),
    secret_hash                   BLOB NOT NULL,
    refresh_hash                  BLOB,
    previous_refresh_hash         BLOB,
    previous_refresh_expires_at   DATETIME,
    created_at                    DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    auth_generation               BIGINT NOT NULL DEFAULT 0,
    last_used_at                  DATETIME,
    expires_at                    DATETIME,
    refresh_expires_at            DATETIME,
    revoked_at                    DATETIME,
    -- Elevation ("sudo mode") for an app credential, the same pair
    -- user_sessions carries and enforced by the same rule. The credential
    -- proves a factor through the browser step-up leg (/oauth/step-up), and
    -- every restricted action slides elevation_expires_at forward, clamped to
    -- elevation_proven_at + the maximum total window.
    --
    -- The leg is refused outright unless the app carries
    -- oauth_clients.elevation_allowed, and the WRITE re-reads that column, so
    -- an app without the flag has no window to slide.
    --
    -- Without it a stolen credential file administered the hub outright: the
    -- gate that protects the settings, the user surface and the mint admitted
    -- any bearer, because a bearer had no row to stamp. It has one now, so
    -- possession of the file is no longer sufficient on its own.
    elevation_proven_at           DATETIME,
    elevation_expires_at          DATETIME,
    CHECK ((elevation_proven_at IS NULL) = (elevation_expires_at IS NULL))
);
-- user_id only: the remaining job is the user_id seek for the
-- ByUserIncludingRevoked listing, which the partial
-- idx_api_tokens_user_created cannot serve.
CREATE INDEX idx_api_tokens_user ON api_tokens(user_id);
-- Serves the app-connection listing ("which credentials does this app hold?")
-- and, more importantly, the RESTRICT check on deleting an app: without it
-- every delete scans api_tokens.
CREATE INDEX idx_api_tokens_client ON api_tokens(client_id);
CREATE INDEX idx_api_tokens_revoked_at ON api_tokens(revoked_at) WHERE revoked_at IS NOT NULL;
-- Keyset index for the admin ListAllAPITokens listing: partial on
-- revoked_at IS NULL to match the query's live-token filter, with the trailing
-- id DESC so the composite ORDER BY rides the index instead of top-N sorting.
CREATE INDEX idx_api_tokens_created_at ON api_tokens(created_at DESC, id DESC) WHERE revoked_at IS NULL;
-- Keyset index for the admin ListAllAPITokensByUser listing (the --user-id
-- path): the leading user_id equality seeks, and (created_at DESC, id DESC)
-- rides the composite ORDER BY -- without it the per-user page pays a seek on
-- idx_api_tokens_user plus a TEMP B-TREE sort. Mirrors
-- idx_workers_registered_by_created.
CREATE INDEX idx_api_tokens_user_created ON api_tokens(user_id, created_at DESC, id DESC) WHERE revoked_at IS NULL;
-- Serves the DeleteExpiredAPITokensBefore sweep of live-but-dead rows: seek
-- the tokens whose access expiry passed instead of scanning every live one.
-- expires_at is the driving column because the sweep's refresh term is an OR
-- with IS NULL, which no index can seek. Mirrors
-- idx_delegation_tokens_expires_at, partial on revoked_at IS NULL to match
-- the sweep's own filter.
CREATE INDEX idx_api_tokens_expires_at ON api_tokens(expires_at) WHERE revoked_at IS NULL;

-- Ephemeral, high-churn delegation tokens minted by workers when a
-- spawned agent (or opt-in terminal) calls into the hub or a sibling
-- worker on behalf of the spawning user. Scope is (user_id, worker_id):
-- the user the bearer acts as, restricted to the machines the MINTING worker
-- may reach (see auth.DelegationWorkerScope). The mint checks that the calling
-- worker hosts the tab the request gives, and the row records no tab: the
-- worker caches one token per user, so a stored tab would not identify who
-- uses the token.
--
-- A nightly cleanup hard-deletes revoked rows older than 7d.
CREATE TABLE delegation_tokens (
    id                            TEXT PRIMARY KEY,
    user_id                       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    worker_id                     TEXT NOT NULL REFERENCES workers(id) ON DELETE CASCADE,
    -- What the minting worker delegated, already narrowed to the delegation
    -- ceiling. NO DEFAULT, for the same reason api_tokens.granted_scopes has
    -- none: an unstated grant must fail the INSERT, not authenticate.
    granted_scopes                BLOB NOT NULL,
    secret_hash                   BLOB NOT NULL,
    created_at                    DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    auth_generation               BIGINT NOT NULL DEFAULT 0,
    last_used_at                  DATETIME,
    expires_at                    DATETIME NOT NULL,
    revoked_at                    DATETIME
);
CREATE INDEX idx_delegation_tokens_user ON delegation_tokens(user_id);
-- Serves the worker_id foreign key and its ON DELETE CASCADE.
CREATE INDEX idx_delegation_tokens_worker ON delegation_tokens(worker_id);
CREATE INDEX idx_delegation_tokens_revoked_at ON delegation_tokens(revoked_at) WHERE revoked_at IS NOT NULL;
-- Keyset index for the admin ListAllDelegationTokens listing (see
-- idx_api_tokens_created_at for the rationale).
CREATE INDEX idx_delegation_tokens_created_at ON delegation_tokens(created_at DESC, id DESC) WHERE revoked_at IS NULL;
-- Per-user keyset twin (see idx_api_tokens_user_created).
CREATE INDEX idx_delegation_tokens_user_created ON delegation_tokens(user_id, created_at DESC, id DESC) WHERE revoked_at IS NULL;
-- Serves the hourly DeleteExpiredDelegationTokensBefore sweep of this
-- high-churn table: seek the expired live rows instead of scanning every
-- live token. Partial on revoked_at IS NULL to match the sweep's filter.
CREATE INDEX idx_delegation_tokens_expires_at ON delegation_tokens(expires_at) WHERE revoked_at IS NULL;

-- One-shot RFC 6749 section 4.1 authorization codes. Each row is consumed
-- exactly once during the /oauth/token exchange.
CREATE TABLE oauth_authorization_codes (
    code_hash             BLOB PRIMARY KEY CHECK (typeof(code_hash) = 'blob' AND length(code_hash) = 32),
    user_id               TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    -- The credential epoch that approved the grant. Redemption compares it
    -- under the user-auth lock, so a credential reset spends outstanding codes.
    auth_generation       INTEGER NOT NULL CHECK (typeof(auth_generation) = 'integer'),
    -- WHICH APP the code was issued to. RFC 6749 section 4.1.3 requires the
    -- token leg to refuse a code presented by a different client, and there
    -- was no such check while every code belonged to the CLI.
    client_id             TEXT NOT NULL REFERENCES oauth_clients(client_id) ON DELETE RESTRICT,
    code_challenge        BLOB NOT NULL,
    -- The redirect_uri the authorization used. RFC 6749 section 4.1.3 requires
    -- the token leg to COMPARE it, so a code intercepted at one registered
    -- redirect cannot be redeemed as though it came from another.
    redirect_uri          BLOB NOT NULL,
    -- What the consent granted, canonical RFC 6749 section 3.3 form. It binds
    -- HERE: read from the exchange form instead, any holder of a code could
    -- upgrade what the user consented to.
    granted_scopes        BLOB NOT NULL,
    installation_name     BLOB NOT NULL,
    created_at            DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    expires_at            DATETIME NOT NULL,
    consumed_at           DATETIME,
    -- The credential id the exchange MINTED, stamped at consumption. Its kind
    -- is derived from redemption_kind, the consent decision that produced it.
    --
    -- It is what makes a code REPLAY destructive rather than merely refused:
    -- RFC 6749 section 4.1.2 requires the server to revoke the credential a
    -- replayed code already produced, and without the stamp there was nothing
    -- to name it. An empty id means nothing was minted.
    minted_ref_id         TEXT NOT NULL DEFAULT '',
    -- The credential that this code VERIFIES, when it verifies one rather
    -- than issuing one. Carrying at most one target is structural, since a
    -- reference holds one kind and one id. No foreign key, deliberately: a
    -- revoked or deleted credential must make redemption a no-op rather than
    -- fail the insert, and redemption re-reads the target under the approving
    -- user's own id.
    step_up_kind          INTEGER CHECK (step_up_kind IS NULL OR typeof(step_up_kind) = 'integer') CHECK (step_up_kind BETWEEN 1 AND 2),
    step_up_ref_id        TEXT NOT NULL DEFAULT '',
    -- What this code redeems into, decided at consent and read at redeem. The
    -- fork the page showed binds HERE, so the token stage cannot re-derive it
    -- from a registration that changed hands since. A NULL kind means a
    -- step-up code, which redeems into an elevation and mints nothing.
    redemption_kind       INTEGER CHECK (redemption_kind IS NULL OR typeof(redemption_kind) = 'integer') CHECK (redemption_kind BETWEEN 1 AND 2),
    -- The ties make the states structural: a kind has no effect without its
    -- id, and a code verifies XOR redeems.
    CHECK ((step_up_kind IS NULL) = (step_up_ref_id = '')),
    CHECK ((redemption_kind IS NULL) = (step_up_kind IS NOT NULL)),
    CHECK (minted_ref_id = '' OR (consumed_at IS NOT NULL AND redemption_kind IS NOT NULL))
);
CREATE INDEX idx_oauth_authorization_codes_expires_at ON oauth_authorization_codes(expires_at);

-- OAuth identity providers (admin-configured)
CREATE TABLE oauth_providers (
    id              TEXT PRIMARY KEY,
    -- An IdentityProviderType ordinal: the PROTOCOL this provider speaks, not
    -- the preset an administrator picked. The four presets (github, google,
    -- apple, oidc) map onto these two protocols.
    provider_type   INTEGER NOT NULL CHECK (typeof(provider_type) = 'integer') CHECK (provider_type BETWEEN 1 AND 2),
    name            BLOB NOT NULL,  -- encrypted display name
    issuer_url      BLOB NOT NULL,  -- encrypted OIDC issuer (empty for GitHub)
    client_id       BLOB NOT NULL,
    client_secret   BLOB NOT NULL,  -- keystore-encrypted client secret
    scopes          BLOB NOT NULL,
    trust_email     INTEGER NOT NULL DEFAULT 1,  -- trust provider-reported email as verified
    response_mode   INTEGER NOT NULL DEFAULT 1 CHECK (typeof(response_mode) = 'integer') CHECK (response_mode BETWEEN 1 AND 2),
    enabled         INTEGER NOT NULL DEFAULT 1,
    created_at      DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

-- Links between local users and OAuth provider identities
CREATE TABLE oauth_user_links (
    user_id          TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider_id      TEXT NOT NULL REFERENCES oauth_providers(id) ON DELETE CASCADE,
    provider_subject TEXT NOT NULL,  -- sub claim (OIDC) or user ID (GitHub)
    created_at       DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (user_id, provider_id)
);
CREATE UNIQUE INDEX idx_oauth_user_links_provider_subject ON oauth_user_links(provider_id, provider_subject);

-- Passkey (WebAuthn) credentials for email-local accounts
CREATE TABLE passkey_credentials (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    credential_id   BLOB NOT NULL,   -- plaintext: login lookup + unique index
    public_key      BLOB NOT NULL,   -- keystore-encrypted COSE public key
    sign_count      BIGINT NOT NULL DEFAULT 0,
    aaguid          BLOB,
    backup_eligible INTEGER NOT NULL DEFAULT 0,
    backup_state    INTEGER NOT NULL DEFAULT 0,
    transports      BLOB NOT NULL,
    friendly_name   BLOB NOT NULL,
    created_at      DATETIME NOT NULL,
    last_used_at    DATETIME
);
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
    key        TEXT PRIMARY KEY,
    value      BLOB,    -- keystore-encrypted JSON, public half
    secret     BLOB,    -- keystore-encrypted JSON, secret half
    updated_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    CHECK (value IS NOT NULL OR secret IS NOT NULL)
);

-- Consumed ALTCHA salts: single-use enforcement for solved challenges,
-- shared across hub instances and restarts. A row's presence means the
-- salt's solution was accepted once; the cleanup loop purges rows past
-- their challenge expiry. External providers (reCAPTCHA, Turnstile)
-- enforce single use at their siteverify endpoint and need no table.
CREATE TABLE altcha_used_salts (
    salt       TEXT PRIMARY KEY,
    expires_at DATETIME NOT NULL
);
CREATE INDEX idx_altcha_used_salts_expires_at ON altcha_used_salts(expires_at);

-- A receipt answers a Worker that repeats its publication, and it is the only
-- retirement proof that the Worker accepts. A receipt with no layout_tabs row
-- belongs to a closed tab or to a creation that the Hub refused. The Hub deletes
-- such a receipt when a complete inventory proves that the Worker finished the
-- close, and never by age: the Worker can stay away for longer than any
-- retention.
CREATE TABLE worker_tab_publications (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    worker_id TEXT NOT NULL REFERENCES workers(id) ON DELETE CASCADE,
    tab_id TEXT NOT NULL,
    request_hash BLOB NOT NULL CHECK (length(request_hash) = 32),
    -- 0 = PublishTabResponse, 1 = ReplacePublishedTabResponse.
    receipt_kind INTEGER NOT NULL DEFAULT 0 CHECK (typeof(receipt_kind) = 'integer' AND receipt_kind IN (0, 1)),
    -- Encrypted payload carries 44 bytes of XChaCha20-Poly1305 envelope overhead
    -- (4-byte version + 24-byte nonce + 16-byte tag), so > 44 rejects empty plaintext.
    response_payload BLOB NOT NULL CHECK (length(response_payload) > 44),
    created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (user_id, worker_id, tab_id),
    UNIQUE (user_id, tab_id)
);

-- Serves the worker_id foreign key and its ON DELETE CASCADE.
CREATE INDEX idx_worker_tab_publications_worker ON worker_tab_publications(worker_id);
CREATE INDEX idx_worker_tab_publications_kind_created ON worker_tab_publications(receipt_kind, created_at);

CREATE TABLE artifact_viewer_lifetimes (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    tab_id TEXT NOT NULL,
    worker_id TEXT NOT NULL,
    workspace_id TEXT NOT NULL,
    revoked INTEGER NOT NULL DEFAULT 0 CHECK (revoked IN (0, 1)),
    PRIMARY KEY (user_id, tab_id)
);

CREATE INDEX idx_artifact_viewer_lifetimes_workspace ON artifact_viewer_lifetimes(user_id, workspace_id);

CREATE TABLE tab_replacements (
  old_tab_id TEXT NOT NULL CHECK (old_tab_id <> ''),
  new_tab_id TEXT NOT NULL CHECK (new_tab_id <> ''),
  owner_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  worker_id TEXT NOT NULL REFERENCES workers(id) ON DELETE CASCADE,
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  PRIMARY KEY (owner_user_id, old_tab_id)
);
CREATE INDEX idx_tab_replacements_owner_new ON tab_replacements(owner_user_id, new_tab_id);
CREATE INDEX idx_tab_replacements_created ON tab_replacements(created_at);
CREATE INDEX idx_tab_replacements_worker ON tab_replacements(worker_id);

CREATE TABLE sealed_automation_events (
  id TEXT PRIMARY KEY CHECK (id <> ''),
  owner_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  worker_id TEXT NOT NULL REFERENCES workers(id) ON DELETE CASCADE,
  automation_id TEXT NOT NULL CHECK (automation_id <> ''),
  event_id TEXT NOT NULL CHECK (event_id <> ''),
  sealed_payload BLOB NOT NULL CHECK (length(sealed_payload) BETWEEN 1722 AND 262144),
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  expires_at DATETIME NOT NULL
);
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
