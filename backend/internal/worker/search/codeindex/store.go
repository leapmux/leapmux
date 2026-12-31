package codeindex

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
	"github.com/fsnotify/fsnotify"
	_ "modernc.org/sqlite"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/pathutil"
)

const CodeSchemaVersion = "1"

const codeDBSchema = `
CREATE TABLE IF NOT EXISTS code_index_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS code_repos (
    repo_id         INTEGER PRIMARY KEY,
    common_git_dir  TEXT    NOT NULL UNIQUE,
    is_git          INTEGER NOT NULL DEFAULT 1,
    last_used_ms    INTEGER NOT NULL,
    approx_bytes    INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS code_blobs (
    blob_id      INTEGER PRIMARY KEY,
    repo_id      INTEGER NOT NULL REFERENCES code_repos(repo_id) ON DELETE CASCADE,
    content_key  TEXT    NOT NULL,
    byte_len     INTEGER NOT NULL,
    has_cjk      INTEGER NOT NULL DEFAULT 0,
    ref_count    INTEGER NOT NULL DEFAULT 0,
    UNIQUE (repo_id, content_key)
);

CREATE TABLE IF NOT EXISTS code_entries (
    entry_id     INTEGER PRIMARY KEY,
    repo_id      INTEGER NOT NULL REFERENCES code_repos(repo_id) ON DELETE CASCADE,
    worktree     TEXT    NOT NULL,
    rel_path     TEXT    NOT NULL,
    blob_id      INTEGER NOT NULL REFERENCES code_blobs(blob_id),
    mtime_ns     INTEGER NOT NULL,
    size_bytes   INTEGER NOT NULL,
    is_dirty     INTEGER NOT NULL DEFAULT 0,
    UNIQUE (worktree, rel_path)
);

CREATE INDEX IF NOT EXISTS idx_code_entries_wt   ON code_entries(worktree);
CREATE INDEX IF NOT EXISTS idx_code_entries_blob ON code_entries(blob_id);

CREATE VIRTUAL TABLE IF NOT EXISTS file_trigrams USING fts5(
    text,
    tokenize = 'trigram case_sensitive 0',
    content = '',
    contentless_delete = 1,
    detail = 'none'
);

CREATE VIRTUAL TABLE IF NOT EXISTS file_cjk_bigrams USING fts5(
    bigrams,
    tokenize = 'ascii',
    content = '',
    contentless_delete = 1,
    detail = 'none'
);

CREATE VIRTUAL TABLE IF NOT EXISTS code_paths USING fts5(
    rel_path,
    tokenize = 'trigram case_sensitive 0',
    content = 'code_entries',
    content_rowid = 'entry_id'
);

CREATE TRIGGER IF NOT EXISTS trg_code_entries_ai AFTER INSERT ON code_entries BEGIN
    INSERT INTO code_paths(rowid, rel_path) VALUES (NEW.entry_id, NEW.rel_path);
END;

CREATE TRIGGER IF NOT EXISTS trg_code_entries_ad AFTER DELETE ON code_entries BEGIN
    INSERT INTO code_paths(code_paths, rowid, rel_path)
    VALUES ('delete', OLD.entry_id, OLD.rel_path);
END;

CREATE TRIGGER IF NOT EXISTS trg_code_entries_au AFTER UPDATE OF rel_path ON code_entries BEGIN
    INSERT INTO code_paths(code_paths, rowid, rel_path)
    VALUES ('delete', OLD.entry_id, OLD.rel_path);
    INSERT INTO code_paths(rowid, rel_path) VALUES (NEW.entry_id, NEW.rel_path);
END;
`

// StatusSnapshot reports current search-code.db health and indexed roots.
type StatusSnapshot struct {
	State            leapmuxv1.SearchIndexState
	DocCount         uint64
	DiskBytes        uint64
	ProgressPercent  uint32
	Paused           bool
	IndexedRoots     []string
	CodeQuotaBytes   uint64
	LastReconciledMs int64
	LastError        string
}

// Store owns the adaptive <dataDir>/search/search-code.db trigram+CJK-bigram
// database and 3-fd Git metadata watcher.
type Store struct {
	dataDir string
	dbPath  string

	mu          sync.RWMutex
	writeMu     sync.Mutex
	writer      *sql.DB
	reader      *sql.DB
	ownerUserID string
	paused      bool
	rebuilding  bool
	codeQuota   uint64
	lastError   string
	closed      bool

	// 3-fd Git metadata watcher (HEAD, index, refs/heads per watched worktree).
	watchMu         sync.Mutex
	watcher         *fsnotify.Watcher
	watchedPaths    map[string]map[string]struct{} // watched git meta path -> set of canonical worktrees
	worktreeWatched map[string]bool
	dirtyWorktree   map[string]bool
	watchStop       chan struct{}
	watchDone       chan struct{}

	// Serializes background adaptive promotions.
	promoteSem     chan struct{}
	promoteMu      sync.Mutex
	promoteCancels map[string]context.CancelFunc
	promoteDone    map[string]chan struct{}
	promoteWG      sync.WaitGroup
	clock          quartz.Clock
}

// NewStore constructs a codeindex Store rooted at <dataDir>/search/search-code.db.
// It remains idle until ApplyOwner receives a non-empty ownerUserID.
func NewStore(dataDir string) *Store {
	return &Store{
		dataDir:         dataDir,
		dbPath:          filepath.Join(dataDir, "search", "search-code.db"),
		codeQuota:       contracts.SearchDefaultCodeQuotaBytes,
		watchedPaths:    make(map[string]map[string]struct{}),
		worktreeWatched: make(map[string]bool),
		dirtyWorktree:   make(map[string]bool),
		promoteSem:      make(chan struct{}, 1),
		promoteCancels:  make(map[string]context.CancelFunc),
		promoteDone:     make(map[string]chan struct{}),
		clock:           quartz.NewReal(),
	}
}

// SetClock overrides the clock used for LRU timestamps (primarily for tests).
func (s *Store) SetClock(c quartz.Clock) {
	if c == nil {
		return
	}
	s.mu.Lock()
	s.clock = c
	s.mu.Unlock()
}

func (s *Store) now() time.Time {
	s.mu.RLock()
	c := s.clock
	s.mu.RUnlock()
	if c != nil {
		return c.Now()
	}
	return time.Now()
}

// DBPath returns the path to search-code.db on disk.
func (s *Store) DBPath() string { return s.dbPath }

// OwnerUserID returns the active owner user ID, or "" if idle.
func (s *Store) OwnerUserID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ownerUserID
}

// ApplyOwner activates or switches the code index owner.
// Stays idle while ownerUserID is empty; preserves DB + quotas on equal owner;
// unlinks and rebuilds only on different persisted owner, corruption, or schema mismatch.
func (s *Store) ApplyOwner(ctx context.Context, ownerUserID string) error {
	if ownerUserID == "" {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("search code store is closed")
	}
	if s.writer != nil && s.ownerUserID == ownerUserID {
		s.mu.Unlock()
		return nil
	}
	s.closeHandlesLocked()
	s.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(s.dbPath), 0o700); err != nil {
		return fmt.Errorf("create search directory: %w", err)
	}

	needRebuild := false
	if _, statErr := os.Stat(s.dbPath); statErr == nil {
		w, r, err := openCodeSQLite(ctx, s.dbPath)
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
				s.lastError = ""
				s.mu.Unlock()
				s.reattachIndexedWatches(ctx, w)
				return nil
			}
		}
	} else {
		needRebuild = true
	}

	if needRebuild {
		_ = removeCodeSQLiteFiles(s.dbPath)
	}
	w, r, err := openCodeSQLite(ctx, s.dbPath)
	if err != nil {
		return err
	}
	if err := initFreshCodeDB(ctx, w, ownerUserID, s.codeQuota); err != nil {
		_ = r.Close()
		_ = w.Close()
		return err
	}
	s.mu.Lock()
	s.writer = w
	s.reader = r
	s.ownerUserID = ownerUserID
	s.paused = false
	s.lastError = ""
	s.mu.Unlock()
	return nil
}

func (s *Store) verifyAndAdoptMeta(ctx context.Context, w *sql.DB, ownerUserID string) (bool, error) {
	var check string
	if err := w.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&check); err != nil || check != "ok" {
		return false, err
	}
	if _, err := w.ExecContext(ctx, codeDBSchema); err != nil {
		return false, err
	}
	if readCodeMeta(ctx, w, "schema_version") != CodeSchemaVersion {
		return false, nil
	}
	persisted := readCodeMeta(ctx, w, "owner_user_id")
	if persisted != "" && persisted != ownerUserID {
		return false, nil
	}
	if persisted == "" {
		if err := writeCodeMeta(ctx, w, "owner_user_id", ownerUserID); err != nil {
			return false, err
		}
	}
	paused := readCodeMeta(ctx, w, "paused") == "1"
	quota := uint64(contracts.SearchDefaultCodeQuotaBytes)
	if qStr := readCodeMeta(ctx, w, "code_quota_bytes"); qStr != "" {
		if parsed, err := strconv.ParseUint(qStr, 10, 64); err == nil && parsed >= 1048576 {
			quota = parsed
		}
	}
	s.mu.Lock()
	s.paused = paused
	s.codeQuota = quota
	s.mu.Unlock()
	return true, nil
}

func initFreshCodeDB(ctx context.Context, w *sql.DB, ownerUserID string, quota uint64) error {
	if _, err := w.ExecContext(ctx, `PRAGMA auto_vacuum = INCREMENTAL`); err != nil {
		return fmt.Errorf("enable incremental auto_vacuum on search-code.db: %w", err)
	}
	var autoVac int
	if err := w.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&autoVac); err == nil && autoVac != 2 {
		_, _ = w.ExecContext(ctx, `VACUUM`)
	}
	if _, err := w.ExecContext(ctx, codeDBSchema); err != nil {
		return fmt.Errorf("init search-code.db schema: %w", err)
	}
	if quota < 1048576 {
		quota = contracts.SearchDefaultCodeQuotaBytes
	}
	meta := map[string]string{
		"schema_version":     CodeSchemaVersion,
		"owner_user_id":      ownerUserID,
		"paused":             "0",
		"code_quota_bytes":   strconv.FormatUint(quota, 10),
		"last_reconciled_ms": strconv.FormatInt(time.Now().UnixMilli(), 10),
	}
	for k, v := range meta {
		if err := writeCodeMeta(ctx, w, k, v); err != nil {
			return err
		}
	}
	return nil
}

func openCodeSQLite(ctx context.Context, dbPath string) (*sql.DB, *sql.DB, error) {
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
		return nil, nil, fmt.Errorf("open search-code.db writer: %w", err)
	}
	writer.SetMaxOpenConns(1)
	if err := writer.PingContext(ctx); err != nil {
		_ = writer.Close()
		return nil, nil, fmt.Errorf("ping search-code.db writer: %w", err)
	}
	reader, err := sql.Open("sqlite", readerDSN)
	if err != nil {
		_ = writer.Close()
		return nil, nil, fmt.Errorf("open search-code.db reader: %w", err)
	}
	reader.SetMaxOpenConns(4)
	if err := reader.PingContext(ctx); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return nil, nil, fmt.Errorf("ping search-code.db reader: %w", err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Chmod(dbPath+suffix, 0o600)
	}
	return writer, reader, nil
}

func removeCodeSQLiteFiles(dbPath string) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(dbPath + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func readCodeMeta(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, key string) string {
	var v string
	if err := q.QueryRowContext(ctx, `SELECT value FROM code_index_meta WHERE key = ?`, key).Scan(&v); err != nil {
		return ""
	}
	return v
}

func writeCodeMeta(ctx context.Context, execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, key, value string) error {
	_, err := execer.ExecContext(ctx, `INSERT INTO code_index_meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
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

// Close stops the Git metadata watcher and closes search-code.db handles.
func (s *Store) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancelAndWaitAllPromotions()
	s.stopWatcher()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeHandlesLocked()
	return nil
}

// Pause disables new adaptive promotions and background indexing while keeping
// live disk search available.
func (s *Store) Pause(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	s.paused = true
	w := s.writer
	s.mu.Unlock()
	if w != nil {
		return writeCodeMeta(ctx, w, "paused", "1")
	}
	return nil
}

// Resume re-enables adaptive code indexing.
func (s *Store) Resume(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	s.paused = false
	w := s.writer
	s.mu.Unlock()
	if w != nil {
		return writeCodeMeta(ctx, w, "paused", "0")
	}
	return nil
}

// SetQuotaBytes updates the persisted code index disk quota and enforces LRU eviction.
func (s *Store) SetQuotaBytes(ctx context.Context, quotaBytes uint64) error {
	if quotaBytes < 1048576 {
		return fmt.Errorf("code search quota must be at least 1 MiB")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	s.codeQuota = quotaBytes
	w := s.writer
	s.mu.Unlock()
	if w != nil {
		if err := writeCodeMeta(ctx, w, "code_quota_bytes", strconv.FormatUint(quotaBytes, 10)); err != nil {
			return err
		}
		return s.evictToQuotaLocked(ctx, w, quotaBytes)
	}
	return nil
}

// Clear removes all indexed code roots and pauses until resumed or rebuilt.
func (s *Store) Clear(ctx context.Context) error {
	return s.resetCodeDB(ctx, true)
}

// Rebuild unlinks and recreates search-code.db from scratch.
func (s *Store) Rebuild(ctx context.Context) error {
	return s.resetCodeDB(ctx, false)
}

func (s *Store) resetCodeDB(ctx context.Context, pauseAfter bool) error {
	s.cancelAndWaitAllPromotions()
	s.stopWatcher()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	owner := s.ownerUserID
	quota := s.codeQuota
	if s.closed {
		s.mu.Unlock()
		return errors.New("search code store is closed")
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

	if err := removeCodeSQLiteFiles(s.dbPath); err != nil {
		return failReset(err)
	}

	if owner == "" {
		s.mu.Lock()
		s.rebuilding = false
		s.paused = pauseAfter
		s.mu.Unlock()
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.dbPath), 0o700); err != nil {
		return failReset(err)
	}
	w, r, err := openCodeSQLite(ctx, s.dbPath)
	if err != nil {
		return failReset(err)
	}
	if err := initFreshCodeDB(ctx, w, owner, quota); err != nil {
		_ = r.Close()
		_ = w.Close()
		return failReset(err)
	}
	if pauseAfter {
		_ = writeCodeMeta(ctx, w, "paused", "1")
	}
	s.mu.Lock()
	s.writer = w
	s.reader = r
	s.paused = pauseAfter
	s.rebuilding = false
	s.lastError = ""
	s.mu.Unlock()
	return nil
}

// ForgetRoot removes one canonical worktree/root from search-code.db,
// decrementing blob ref_counts and explicitly deleting zero-ref file_trigrams
// and file_cjk_bigrams rows BEFORE deleting code_blobs/code_repos.
func (s *Store) ForgetRoot(ctx context.Context, rootPath string) error {
	canonRoot := pathutil.CanonicalizeAbsent(rootPath)
	s.cancelAndWaitPromotion(canonRoot)
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.RLock()
	w := s.writer
	s.mu.RUnlock()
	if w == nil {
		return nil
	}

	tx, err := w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := forgetWorktreeTx(ctx, tx, canonRoot); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.unwatchWorktree(canonRoot)
	// Optimize FTS5 tables, reclaim freed pages, and checkpoint WAL.
	s.reclaimCodeDBSpace(ctx, w, 0)
	return nil
}

func forgetWorktreeTx(ctx context.Context, tx *sql.Tx, canonRoot string) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT blob_id, COUNT(*) FROM code_entries WHERE worktree = ? GROUP BY blob_id`, canonRoot)
	if err != nil {
		return err
	}
	type blobDec struct {
		blobID int64
		count  int64
	}
	var decs []blobDec
	for rows.Next() {
		var d blobDec
		if err := rows.Scan(&d.blobID, &d.count); err != nil {
			_ = rows.Close()
			return err
		}
		decs = append(decs, d)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	// Find repo_ids touched by this worktree before deleting entries.
	repoRows, err := tx.QueryContext(ctx, `SELECT DISTINCT repo_id FROM code_entries WHERE worktree = ?`, canonRoot)
	if err != nil {
		return err
	}
	var repoIDs []int64
	for repoRows.Next() {
		var rid int64
		if repoRows.Scan(&rid) == nil {
			repoIDs = append(repoIDs, rid)
		}
	}
	if err := repoRows.Err(); err != nil {
		_ = repoRows.Close()
		return err
	}
	_ = repoRows.Close()

	if _, err := tx.ExecContext(ctx, `DELETE FROM code_entries WHERE worktree = ?`, canonRoot); err != nil {
		return err
	}
	for _, d := range decs {
		if _, err := tx.ExecContext(ctx, `UPDATE code_blobs SET ref_count = ref_count - ? WHERE blob_id = ?`, d.count, d.blobID); err != nil {
			return err
		}
	}
	if err := gcUnreferencedBlobsTx(ctx, tx); err != nil {
		return err
	}
	// Drop any repo with zero remaining entries.
	for _, rid := range repoIDs {
		var rem int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM code_entries WHERE repo_id = ?`, rid).Scan(&rem); err == nil && rem == 0 {
			if err := deleteRepoWithFTSTx(ctx, tx, rid); err != nil {
				return err
			}
		}
	}
	return nil
}

type blobFTSRef struct {
	id     int64
	hasCJK int
}

func deleteBlobFTSTx(ctx context.Context, tx *sql.Tx, blobs []blobFTSRef) error {
	if len(blobs) == 0 {
		return nil
	}
	allIDs := make([]int64, 0, len(blobs))
	var cjkIDs []int64
	for _, b := range blobs {
		allIDs = append(allIDs, b.id)
		if b.hasCJK != 0 {
			cjkIDs = append(cjkIDs, b.id)
		}
	}
	deleteByRowIDs := func(table string, ids []int64) error {
		for start := 0; start < len(ids); start += 500 {
			end := min(start+500, len(ids))
			chunk := ids[start:end]
			ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
			args := make([]any, len(chunk))
			for i, id := range chunk {
				args[i] = id
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE rowid IN (`+ph+`)`, args...); err != nil {
				return err
			}
		}
		return nil
	}
	if err := deleteByRowIDs("file_trigrams", allIDs); err != nil {
		return err
	}
	return deleteByRowIDs("file_cjk_bigrams", cjkIDs)
}

// gcUnreferencedBlobsTx explicitly deletes FTS5 postings in file_trigrams and
// file_cjk_bigrams BEFORE deleting zero-ref rows from code_blobs.
func gcUnreferencedBlobsTx(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT blob_id, has_cjk FROM code_blobs WHERE ref_count <= 0`)
	if err != nil {
		return err
	}
	var dead []blobFTSRef
	for rows.Next() {
		var b blobFTSRef
		if err := rows.Scan(&b.id, &b.hasCJK); err != nil {
			_ = rows.Close()
			return err
		}
		dead = append(dead, b)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	if len(dead) == 0 {
		return nil
	}
	if err := deleteBlobFTSTx(ctx, tx, dead); err != nil {
		return err
	}
	for start := 0; start < len(dead); start += 500 {
		end := min(start+500, len(dead))
		chunk := dead[start:end]
		ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, b := range chunk {
			args[i] = b.id
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM code_blobs WHERE blob_id IN (`+ph+`)`, args...); err != nil {
			return err
		}
	}
	return nil
}

// deleteRepoWithFTSTx explicitly deletes file_trigrams and file_cjk_bigrams for
// every blob belonging to repoID BEFORE deleting code_repos (cascading code_blobs
// and code_entries, with trg_code_entries_ad keeping code_paths synchronized).
func deleteRepoWithFTSTx(ctx context.Context, tx *sql.Tx, repoID int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT blob_id, has_cjk FROM code_blobs WHERE repo_id = ?`, repoID)
	if err != nil {
		return err
	}
	var blobs []blobFTSRef
	for rows.Next() {
		var b blobFTSRef
		if err := rows.Scan(&b.id, &b.hasCJK); err != nil {
			_ = rows.Close()
			return err
		}
		blobs = append(blobs, b)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	if err := deleteBlobFTSTx(ctx, tx, blobs); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM code_entries WHERE repo_id = ?`, repoID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM code_blobs WHERE repo_id = ?`, repoID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM code_repos WHERE repo_id = ?`, repoID)
	return err
}

func (s *Store) evictToQuotaLocked(ctx context.Context, w *sql.DB, quotaBytes uint64) error {
	if s.diskBytes() <= quotaBytes {
		return nil
	}
	type evictCandidate struct {
		repoID      int64
		approxBytes uint64
	}
	rows, err := w.QueryContext(ctx, `SELECT repo_id, MAX(0, approx_bytes) FROM code_repos ORDER BY last_used_ms ASC`)
	if err != nil {
		return err
	}
	var candidates []evictCandidate
	for rows.Next() {
		var c evictCandidate
		if rows.Scan(&c.repoID, &c.approxBytes) == nil {
			candidates = append(candidates, c)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	idx := 0
	for idx < len(candidates) && s.diskBytes() > quotaBytes {
		excess := s.diskBytes() - quotaBytes
		var batch []evictCandidate
		var estReclaimed uint64
		for idx < len(candidates) {
			c := candidates[idx]
			idx++
			batch = append(batch, c)
			estReclaimed += c.approxBytes
			// Stop batching once estimated reclaimed raw bytes cover the excess
			// (always evict at least one repo per reclaim pass).
			if estReclaimed >= excess {
				break
			}
		}

		tx, err := w.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		var evictedWorktrees []string
		for _, c := range batch {
			wtRows, wtErr := tx.QueryContext(ctx, `SELECT DISTINCT worktree FROM code_entries WHERE repo_id = ?`, c.repoID)
			if wtErr != nil {
				_ = tx.Rollback()
				return wtErr
			}
			for wtRows.Next() {
				var wt string
				if wtRows.Scan(&wt) == nil && wt != "" {
					evictedWorktrees = append(evictedWorktrees, wt)
				}
			}
			_ = wtRows.Err()
			_ = wtRows.Close()

			if err := deleteRepoWithFTSTx(ctx, tx, c.repoID); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		for _, wt := range evictedWorktrees {
			s.unwatchWorktree(wt)
		}
		s.reclaimCodeDBSpace(ctx, w, quotaBytes)
	}
	return nil
}

// PruneMissingRoots removes any indexed worktrees whose directories no longer
// exist on disk so deleted worktrees release both SQLite storage and watches.
func (s *Store) PruneMissingRoots(ctx context.Context) error {
	for _, root := range s.ListIndexedWorktrees(ctx) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
			if err := s.ForgetRoot(ctx, root); err != nil {
				return err
			}
		}
	}
	return nil
}

// reclaimCodeDBSpace optimizes FTS5 posting tables, reclaims freed SQLite pages
// via incremental_vacuum (falling back to VACUUM if freelist pages remain or
// disk size still exceeds quotaBytes), and truncates the WAL file.
func (s *Store) reclaimCodeDBSpace(ctx context.Context, w *sql.DB, quotaBytes uint64) {
	_, _ = w.ExecContext(ctx, `INSERT INTO file_trigrams(file_trigrams) VALUES('optimize')`)
	_, _ = w.ExecContext(ctx, `INSERT INTO file_cjk_bigrams(file_cjk_bigrams) VALUES('optimize')`)
	_, _ = w.ExecContext(ctx, `PRAGMA incremental_vacuum`)
	_, _ = w.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)

	needFullVacuum := quotaBytes > 0 && s.diskBytes() > quotaBytes
	if !needFullVacuum {
		var freePages int
		if err := w.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&freePages); err == nil && freePages > 0 {
			needFullVacuum = true
		}
	}
	if needFullVacuum {
		_, _ = w.ExecContext(ctx, `VACUUM`)
		_, _ = w.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	}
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

// ListIndexedWorktrees returns all distinct canonical worktree roots stored in search-code.db.
func (s *Store) ListIndexedWorktrees(ctx context.Context) []string {
	s.mu.RLock()
	r := s.reader
	s.mu.RUnlock()
	if r == nil {
		return nil
	}
	rows, err := r.QueryContext(ctx, `SELECT DISTINCT worktree FROM code_entries ORDER BY worktree ASC`)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	var roots []string
	for rows.Next() {
		var wt string
		if rows.Scan(&wt) == nil && wt != "" {
			roots = append(roots, wt)
		}
	}
	if rows.Err() != nil {
		return roots
	}
	return roots
}

// Status returns a snapshot of search-code.db metrics for GetSearchIndexStatus.
func (s *Store) Status(ctx context.Context) StatusSnapshot {
	s.mu.RLock()
	r := s.reader
	paused := s.paused
	rebuilding := s.rebuilding
	quota := s.codeQuota
	lastErr := s.lastError
	s.mu.RUnlock()

	snap := StatusSnapshot{
		State:           leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_READY,
		Paused:          paused,
		CodeQuotaBytes:  quota,
		LastError:       lastErr,
		ProgressPercent: 100,
		DiskBytes:       s.diskBytes(),
	}
	if lastErr != "" {
		snap.State = leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_ERROR
	} else if rebuilding {
		snap.State = leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_REBUILDING
		snap.ProgressPercent = 0
	} else if paused {
		snap.State = leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_PAUSED
	}
	if r == nil {
		return snap
	}
	_ = r.QueryRowContext(ctx, `SELECT COUNT(*) FROM code_entries`).Scan(&snap.DocCount)
	snap.IndexedRoots = s.ListIndexedWorktrees(ctx)
	if msStr := readCodeMeta(ctx, r, "last_reconciled_ms"); msStr != "" {
		if ms, err := strconv.ParseInt(msStr, 10, 64); err == nil {
			snap.LastReconciledMs = ms
		}
	}
	return snap
}
