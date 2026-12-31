package docindex

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/search/analyze"
)

const (
	SchemaVersion = "1"

	// Bitmask flags stored in search_docs.flags.
	FlagArchived            = 1 << 0
	FlagHidden              = 1 << 1
	FlagClosed              = 1 << 2
	FlagLatestVersion       = 1 << 3
	FlagTruncatedToolOutput = 1 << 4
	FlagHistoricalAttempt   = 1 << 5
)

const searchDBSchema = `
CREATE TABLE IF NOT EXISTS index_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS search_docs (
    doc_id         INTEGER PRIMARY KEY,
    domain         INTEGER NOT NULL,
    source_id      TEXT    NOT NULL UNIQUE,
    parent_id      TEXT    NOT NULL DEFAULT '',
    workspace_id   TEXT    NOT NULL DEFAULT '',
    provider       INTEGER NOT NULL DEFAULT 0,
    flags          INTEGER NOT NULL DEFAULT 0,
    source_version TEXT    NOT NULL DEFAULT '',
    created_at_ms  INTEGER NOT NULL,
    updated_at_ms  INTEGER NOT NULL,
    token_len      INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_search_docs_domain_time ON search_docs(domain, flags, updated_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_search_docs_parent      ON search_docs(parent_id, domain);
CREATE INDEX IF NOT EXISTS idx_search_docs_workspace   ON search_docs(workspace_id, domain);

CREATE VIRTUAL TABLE IF NOT EXISTS search_fts USING fts5(
    title,
    path,
    identifier,
    body,
    auxiliary,
    content = '',
    contentless_delete = 1,
    detail = 'full',
    tokenize = 'ascii'
);

CREATE TABLE IF NOT EXISTS search_vocab (
    term_id  INTEGER PRIMARY KEY,
    term     TEXT    NOT NULL UNIQUE,
    doc_freq INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS search_vocab_stems (
    lang    INTEGER NOT NULL,
    stem    TEXT    NOT NULL,
    term_id INTEGER NOT NULL REFERENCES search_vocab(term_id) ON DELETE CASCADE,
    PRIMARY KEY (lang, stem, term_id)
) WITHOUT ROWID;

CREATE VIRTUAL TABLE IF NOT EXISTS search_vocab_tri USING fts5(
    term,
    content = 'search_vocab',
    content_rowid = 'term_id',
    tokenize = 'trigram case_sensitive 0'
);

CREATE TRIGGER IF NOT EXISTS trg_search_vocab_ai AFTER INSERT ON search_vocab BEGIN
    INSERT INTO search_vocab_tri(rowid, term) VALUES (NEW.term_id, NEW.term);
END;

CREATE TRIGGER IF NOT EXISTS trg_search_vocab_ad AFTER DELETE ON search_vocab BEGIN
    INSERT INTO search_vocab_tri(search_vocab_tri, rowid, term)
    VALUES ('delete', OLD.term_id, OLD.term);
END;

CREATE TRIGGER IF NOT EXISTS trg_search_vocab_au AFTER UPDATE OF term ON search_vocab BEGIN
    INSERT INTO search_vocab_tri(search_vocab_tri, rowid, term)
    VALUES ('delete', OLD.term_id, OLD.term);
    INSERT INTO search_vocab_tri(rowid, term) VALUES (NEW.term_id, NEW.term);
END;

CREATE TABLE IF NOT EXISTS search_doc_terms (
    doc_id  INTEGER NOT NULL REFERENCES search_docs(doc_id) ON DELETE CASCADE,
    term_id INTEGER NOT NULL REFERENCES search_vocab(term_id) ON DELETE CASCADE,
    PRIMARY KEY (doc_id, term_id)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS search_domain_stats (
    domain          INTEGER PRIMARY KEY,
    doc_count       INTEGER NOT NULL DEFAULT 0,
    total_token_len INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS search_artifact_family_groups (
    family_id     TEXT PRIMARY KEY,
    root_group_id TEXT NOT NULL
);
`

// StatusSnapshot reports current search.db health and quota state.
type StatusSnapshot struct {
	State            leapmuxv1.SearchIndexState
	DocCount         uint64
	ChatDocCount     uint64
	ArtifactDocCount uint64
	DiskBytes        uint64
	ProgressPercent  uint32
	Paused           bool
	DocQuotaBytes    uint64
	LastReconciledMs int64
	LastError        string
	BackfillComplete bool
}

// Store owns the disposable <dataDir>/search/search.db database and background
// dirty-queue drainer. While no owner has been applied via ApplyOwner, the
// store stays idle and does not open search.db or drain search_dirty.
type Store struct {
	dataDir  string
	dbPath   string
	workerDB *sql.DB
	registry *agent.Registry

	mu                      sync.RWMutex
	writeMu                 sync.Mutex
	writer                  *sql.DB
	reader                  *sql.DB
	ownerUserID             string
	paused                  bool
	rebuilding              bool
	docQuota                uint64
	lastError               string
	backfillDone            bool
	nextBackfillAt          time.Time
	pausedScannedUpToTicket int64
	closed                  bool

	vocabCache *termLRU
	nowFunc    func() time.Time

	nudgeCh  chan struct{}
	scrubCh  chan struct{}
	stopCh   chan struct{}
	stopOnce sync.Once
	doneCh   chan struct{}
	started  atomic.Bool
}

// NewStore creates a Store rooted at <dataDir>/search/search.db. It remains
// idle until ApplyOwner receives a non-empty ownerUserID.
func NewStore(dataDir string, workerDB *sql.DB, registry *agent.Registry) *Store {
	return &Store{
		dataDir:    dataDir,
		dbPath:     filepath.Join(dataDir, "search", "search.db"),
		workerDB:   workerDB,
		registry:   registry,
		docQuota:   contracts.SearchDefaultDocQuotaBytes,
		vocabCache: newTermLRU(1024),
		nowFunc:    time.Now,
		nudgeCh:    make(chan struct{}, 1),
		scrubCh:    make(chan struct{}, 1),
		stopCh:     make(chan struct{}),
		doneCh:     make(chan struct{}),
	}
}

func (s *Store) now() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now()
}

// DBPath returns the path to search.db on disk.
func (s *Store) DBPath() string { return s.dbPath }

// OwnerUserID returns the currently active owner user ID, or "" if idle.
func (s *Store) OwnerUserID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ownerUserID
}

// ApplyOwner activates or switches the search index owner.
//   - If ownerUserID is empty, the store stays idle and does not touch search.db.
//   - If search.db already exists with matching owner_user_id (or empty), it is
//     preserved (stamping owner_user_id if empty) along with persisted quotas.
//   - If persisted owner_user_id != "" && persisted != ownerUserID, or the DB
//     is corrupt or has a mismatched schema/analyzer version, search.db is
//     unlinked and rebuilt cleanly without touching worker.db.
func (s *Store) ApplyOwner(ctx context.Context, ownerUserID string) error {
	if ownerUserID == "" {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("search document store is closed")
	}
	if s.writer != nil && s.ownerUserID == ownerUserID {
		s.mu.Unlock()
		s.Nudge()
		return nil
	}
	// Close any existing handles before switching/checking files.
	s.closeHandlesLocked()
	s.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(s.dbPath), 0o700); err != nil {
		return fmt.Errorf("create search directory: %w", err)
	}

	needRebuild := false
	if _, statErr := os.Stat(s.dbPath); statErr == nil {
		w, r, err := openSearchSQLite(ctx, s.dbPath)
		if err != nil {
			needRebuild = true
		} else {
			if ok, metaErr := s.verifyAndAdoptMeta(ctx, w, ownerUserID); metaErr != nil || !ok {
				_ = r.Close()
				_ = w.Close()
				needRebuild = true
			} else {
				s.mu.Lock()
				s.writer = w
				s.reader = r
				s.ownerUserID = ownerUserID
				s.pausedScannedUpToTicket = 0
				s.lastError = ""
				s.mu.Unlock()
				s.vocabCache.Clear()
				s.Nudge()
				return nil
			}
		}
	} else {
		needRebuild = true
	}

	if needRebuild {
		_ = removeSQLiteFiles(s.dbPath)
	}
	w, r, err := openSearchSQLite(ctx, s.dbPath)
	if err != nil {
		return err
	}
	if err := initFreshSearchDB(ctx, w, ownerUserID, s.docQuota); err != nil {
		_ = r.Close()
		_ = w.Close()
		return err
	}
	s.mu.Lock()
	s.writer = w
	s.reader = r
	s.ownerUserID = ownerUserID
	s.paused = false
	s.backfillDone = false
	s.nextBackfillAt = time.Time{}
	s.pausedScannedUpToTicket = 0
	s.lastError = ""
	s.mu.Unlock()
	s.vocabCache.Clear()
	s.Nudge()
	return nil
}

func (s *Store) verifyAndAdoptMeta(ctx context.Context, w *sql.DB, ownerUserID string) (bool, error) {
	var check string
	if err := w.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&check); err != nil || check != "ok" {
		return false, err
	}
	// Ensure tables exist.
	if _, err := w.ExecContext(ctx, searchDBSchema); err != nil {
		return false, err
	}
	var statsRows, docsExist int
	_ = w.QueryRowContext(ctx, `SELECT COUNT(*) FROM search_domain_stats`).Scan(&statsRows)
	if statsRows == 0 {
		_ = w.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM search_docs)`).Scan(&docsExist)
		if docsExist != 0 {
			if _, err := w.ExecContext(ctx, `
				INSERT INTO search_domain_stats(domain, doc_count, total_token_len)
				SELECT domain, COUNT(*), COALESCE(SUM(token_len), 0)
				FROM search_docs
				GROUP BY domain`); err != nil {
				return false, err
			}
		}
	}
	schemaVer := readMeta(ctx, w, "schema_version")
	analyzerVer := readMeta(ctx, w, "analyzer_version")
	if schemaVer != SchemaVersion || analyzerVer != analyze.AnalyzerVersion {
		return false, nil
	}
	persistedOwner := readMeta(ctx, w, "owner_user_id")
	if persistedOwner != "" && persistedOwner != ownerUserID {
		return false, nil
	}
	if persistedOwner == "" {
		if err := writeMeta(ctx, w, "owner_user_id", ownerUserID); err != nil {
			return false, err
		}
	}
	paused := readMeta(ctx, w, "paused") == "1"
	backfillDone := readMeta(ctx, w, "backfill_complete") == "1"
	quota := uint64(contracts.SearchDefaultDocQuotaBytes)
	if qStr := readMeta(ctx, w, "doc_quota_bytes"); qStr != "" {
		if parsed, err := strconv.ParseUint(qStr, 10, 64); err == nil && parsed >= 1048576 {
			quota = parsed
		}
	}
	s.mu.Lock()
	s.paused = paused
	s.backfillDone = backfillDone
	s.docQuota = quota
	s.mu.Unlock()
	return true, nil
}

func initFreshSearchDB(ctx context.Context, w *sql.DB, ownerUserID string, quota uint64) error {
	if _, err := w.ExecContext(ctx, `PRAGMA auto_vacuum = INCREMENTAL`); err != nil {
		return fmt.Errorf("enable incremental auto_vacuum: %w", err)
	}
	if _, err := w.ExecContext(ctx, searchDBSchema); err != nil {
		return fmt.Errorf("init search.db schema: %w", err)
	}
	if quota < 1048576 {
		quota = contracts.SearchDefaultDocQuotaBytes
	}
	meta := map[string]string{
		"schema_version":         SchemaVersion,
		"analyzer_version":       analyze.AnalyzerVersion,
		"owner_user_id":          ownerUserID,
		"physical_scrub_pending": "0",
		"paused":                 "0",
		"doc_quota_bytes":        strconv.FormatUint(quota, 10),
		"last_reconciled_ms":     strconv.FormatInt(time.Now().UnixMilli(), 10),
		"backfill_complete":      "0",
	}
	for k, v := range meta {
		if err := writeMeta(ctx, w, k, v); err != nil {
			return err
		}
	}
	return nil
}

func openSearchSQLite(ctx context.Context, dbPath string) (*sql.DB, *sql.DB, error) {
	// Ensure 0600 file permissions if creating fresh.
	if f, err := os.OpenFile(dbPath, os.O_RDWR|os.O_CREATE, 0o600); err == nil {
		_ = f.Close()
		_ = os.Chmod(dbPath, 0o600)
	}
	basePragmas := "_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=secure_delete(1)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-32000)&_pragma=busy_timeout(5000)"
	writerDSN := (&url.URL{
		Scheme:   "file",
		OmitHost: true,
		Path:     filepath.ToSlash(dbPath),
		RawQuery: basePragmas + "&_txlock=immediate",
	}).String()
	readerDSN := (&url.URL{
		Scheme:   "file",
		OmitHost: true,
		Path:     filepath.ToSlash(dbPath),
		RawQuery: basePragmas,
	}).String()
	writer, err := sql.Open("sqlite", writerDSN)
	if err != nil {
		return nil, nil, fmt.Errorf("open search.db writer: %w", err)
	}
	writer.SetMaxOpenConns(1)
	if err := writer.PingContext(ctx); err != nil {
		_ = writer.Close()
		return nil, nil, fmt.Errorf("ping search.db writer: %w", err)
	}
	reader, err := sql.Open("sqlite", readerDSN)
	if err != nil {
		_ = writer.Close()
		return nil, nil, fmt.Errorf("open search.db reader: %w", err)
	}
	reader.SetMaxOpenConns(4)
	if err := reader.PingContext(ctx); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return nil, nil, fmt.Errorf("ping search.db reader: %w", err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Chmod(dbPath+suffix, 0o600)
	}
	return writer, reader, nil
}

func removeSQLiteFiles(dbPath string) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(dbPath + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func readMeta(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, key string) string {
	var v string
	if err := q.QueryRowContext(ctx, `SELECT value FROM index_meta WHERE key = ?`, key).Scan(&v); err != nil {
		return ""
	}
	return v
}

func writeMeta(ctx context.Context, execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, key, value string) error {
	_, err := execer.ExecContext(ctx, `INSERT INTO index_meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *Store) closeHandlesLocked() {
	if s.reader != nil {
		_ = s.reader.Close()
		s.reader = nil
	}
	if s.writer != nil {
		_ = s.writer.Close()
		s.writer = nil
	}
}

// Stop cancels the background indexer loop and waits for it to finish.
func (s *Store) Stop() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	if s.started.Load() {
		<-s.doneCh
	}
}

// Close stops background work (if running) and closes all search.db handles.
func (s *Store) Close() error {
	s.Stop()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.closeHandlesLocked()
	return nil
}

// Pause stops backfill and non-delete indexing while continuing to drain
// deletions and execute physical scrubs.
func (s *Store) Pause(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	s.paused = true
	w := s.writer
	s.mu.Unlock()
	if w != nil {
		return writeMeta(ctx, w, "paused", "1")
	}
	return nil
}

// Resume restarts normal dirty-queue indexing and backfill.
func (s *Store) Resume(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	s.paused = false
	s.pausedScannedUpToTicket = 0
	w := s.writer
	s.mu.Unlock()
	if w != nil {
		if err := writeMeta(ctx, w, "paused", "0"); err != nil {
			return err
		}
	}
	s.Nudge()
	return nil
}

// SetQuotaBytes updates the persisted document index disk quota and enforces it
// immediately if current disk usage exceeds the new limit.
func (s *Store) SetQuotaBytes(ctx context.Context, quotaBytes uint64) error {
	if quotaBytes < 1048576 {
		return fmt.Errorf("document search quota must be at least 1 MiB")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	s.docQuota = quotaBytes
	w := s.writer
	s.mu.Unlock()
	if w != nil {
		if err := writeMeta(ctx, w, "doc_quota_bytes", strconv.FormatUint(quotaBytes, 10)); err != nil {
			return err
		}
		return s.enforceDocQuotaLocked(ctx, w, quotaBytes)
	}
	return nil
}

func (s *Store) diskBytes() uint64 {
	var total uint64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if info, err := os.Stat(s.dbPath + suffix); err == nil {
			total += uint64(info.Size())
		}
	}
	return total
}

func (s *Store) quotaBytes() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.docQuota
}

func (s *Store) enforceDocQuotaIfNeeded(ctx context.Context) error {
	quota := s.quotaBytes()
	if quota == 0 || s.diskBytes() <= quota {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.RLock()
	w := s.writer
	quota = s.docQuota
	s.mu.RUnlock()
	if w == nil {
		return nil
	}
	return s.enforceDocQuotaLocked(ctx, w, quota)
}

func (s *Store) enforceDocQuotaLocked(ctx context.Context, w *sql.DB, quota uint64) error {
	if w == nil || quota == 0 || s.diskBytes() <= quota {
		return nil
	}
	for round := 0; round < 32 && s.diskBytes() > quota; round++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rows, err := w.QueryContext(ctx, `SELECT doc_id FROM search_docs ORDER BY updated_at_ms ASC, doc_id ASC LIMIT 128`)
		if err != nil {
			return err
		}
		var evictIDs []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			evictIDs = append(evictIDs, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()

		if len(evictIDs) > 0 {
			tx, err := w.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			if err := deleteDocsByIDsTx(ctx, tx, evictIDs); err != nil {
				_ = tx.Rollback()
				return err
			}
			if err := tx.Commit(); err != nil {
				return err
			}
			s.vocabCache.Clear()
		}

		_, _ = w.ExecContext(ctx, `INSERT INTO search_fts(search_fts) VALUES('optimize')`)
		_, _ = w.ExecContext(ctx, `INSERT INTO search_vocab_tri(search_vocab_tri) VALUES('optimize')`)
		_, _ = w.ExecContext(ctx, `PRAGMA incremental_vacuum`)
		var busy, logFrames, checkpointed int
		_ = w.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed)
		if s.diskBytes() > quota {
			_, _ = w.ExecContext(ctx, `VACUUM`)
			_ = w.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed)
		}
		if len(evictIDs) == 0 {
			break
		}
	}
	return nil
}

// Clear removes all indexed data in search.db and pauses until resumed or rebuilt.
func (s *Store) Clear(ctx context.Context) error {
	return s.resetDB(ctx, true)
}

// Rebuild unlinks and recreates search.db from scratch and schedules full backfill.
func (s *Store) Rebuild(ctx context.Context) error {
	return s.resetDB(ctx, false)
}

func (s *Store) resetDB(ctx context.Context, pauseAfter bool) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	owner := s.ownerUserID
	quota := s.docQuota
	if s.closed {
		s.mu.Unlock()
		return errors.New("search document store is closed")
	}
	s.rebuilding = !pauseAfter
	s.closeHandlesLocked()
	s.mu.Unlock()

	failReset := func(err error) error {
		s.mu.Lock()
		s.rebuilding = false
		s.lastError = err.Error()
		s.mu.Unlock()
		return err
	}

	if err := removeSQLiteFiles(s.dbPath); err != nil {
		return failReset(err)
	}
	s.vocabCache.Clear()

	if owner == "" {
		s.mu.Lock()
		s.rebuilding = false
		s.paused = pauseAfter
		s.backfillDone = false
		s.nextBackfillAt = time.Time{}
		s.mu.Unlock()
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(s.dbPath), 0o700); err != nil {
		return failReset(err)
	}
	w, r, err := openSearchSQLite(ctx, s.dbPath)
	if err != nil {
		return failReset(err)
	}
	if err := initFreshSearchDB(ctx, w, owner, quota); err != nil {
		_ = r.Close()
		_ = w.Close()
		return failReset(err)
	}
	if pauseAfter {
		_ = writeMeta(ctx, w, "paused", "1")
	}
	s.mu.Lock()
	s.writer = w
	s.reader = r
	s.paused = pauseAfter
	s.rebuilding = false
	s.backfillDone = false
	s.nextBackfillAt = time.Time{}
	s.pausedScannedUpToTicket = 0
	s.lastError = ""
	s.mu.Unlock()
	if !pauseAfter {
		s.Nudge()
	}
	return nil
}

// Status returns a snapshot of search.db metrics for GetSearchIndexStatus.
func (s *Store) Status(ctx context.Context) StatusSnapshot {
	s.mu.RLock()
	r := s.reader
	paused := s.paused
	rebuilding := s.rebuilding
	quota := s.docQuota
	lastErr := s.lastError
	backfillDone := s.backfillDone
	s.mu.RUnlock()

	snap := StatusSnapshot{
		State:            leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_READY,
		Paused:           paused,
		DocQuotaBytes:    quota,
		LastError:        lastErr,
		BackfillComplete: backfillDone,
		ProgressPercent:  100,
	}
	if lastErr != "" {
		snap.State = leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_ERROR
	} else if rebuilding {
		snap.State = leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_REBUILDING
		snap.ProgressPercent = 0
	} else if paused {
		snap.State = leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_PAUSED
	} else if !backfillDone {
		snap.State = leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_INDEXING
		snap.ProgressPercent = 50
	}

	snap.DiskBytes = s.diskBytes()

	if r == nil {
		return snap
	}
	if rows, err := r.QueryContext(ctx, `SELECT domain, doc_count FROM search_domain_stats`); err == nil {
		var total, chatCount, artCount uint64
		for rows.Next() {
			var dom int32
			var count uint64
			if rows.Scan(&dom, &count) == nil {
				total += count
				switch leapmuxv1.SearchDocDomain(dom) {
				case leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT:
					chatCount += count
				case leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
					leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP:
					artCount += count
				default:
				}
			}
		}
		_ = rows.Err()
		_ = rows.Close()
		snap.DocCount = total
		snap.ChatDocCount = chatCount
		snap.ArtifactDocCount = artCount
	}
	if msStr := readMeta(ctx, r, "last_reconciled_ms"); msStr != "" {
		if ms, err := strconv.ParseInt(msStr, 10, 64); err == nil {
			snap.LastReconciledMs = ms
		}
	}
	return snap
}
