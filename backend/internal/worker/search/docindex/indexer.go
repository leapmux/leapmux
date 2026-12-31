package docindex

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	gendb "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/search/analyze"
)

const (
	dirtyBatchSize    = 256
	backfillBatchSize = 128
	drainInterval     = 250 * time.Millisecond
)

// DocInput is one normalized document written into search.db.
type DocInput struct {
	Domain        leapmuxv1.SearchDocDomain
	SourceID      string
	ParentID      string
	WorkspaceID   string
	Provider      leapmuxv1.AgentProvider
	Flags         int
	SourceVersion string
	CreatedAtMs   int64
	UpdatedAtMs   int64
	Title         string
	Path          string
	Identifier    string
	Body          string
	Auxiliary     string
}

// Nudge wakes the background drainer promptly after new writes or owner apply.
func (s *Store) Nudge() {
	select {
	case s.nudgeCh <- struct{}{}:
	default:
	}
}

// RequestPhysicalScrub marks physical_scrub_pending="1" and wakes the scrubber.
func (s *Store) RequestPhysicalScrub(ctx context.Context) {
	s.writeMu.Lock()
	w := s.writer
	if w != nil {
		_ = writeMeta(ctx, w, "physical_scrub_pending", "1")
	}
	s.writeMu.Unlock()
	select {
	case s.scrubCh <- struct{}{}:
	default:
	}
}

// Start launches the background indexing/draining/scrubbing goroutine.
func (s *Store) Start(ctx context.Context) {
	if !s.started.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer close(s.doneCh)
		ticker := time.NewTicker(drainInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stopCh:
				return
			case <-s.scrubCh:
				_, _ = s.PhysicalScrub(ctx)
			case <-s.nudgeCh:
				s.runBackgroundCycle(ctx)
			case <-ticker.C:
				s.runBackgroundCycle(ctx)
			}
		}
	}()
}

func (s *Store) runBackgroundCycle(ctx context.Context) {
	s.mu.RLock()
	active := s.writer != nil && s.ownerUserID != ""
	paused := s.paused
	backfillDone := s.backfillDone
	nextBackfill := s.nextBackfillAt
	s.mu.RUnlock()
	if !active {
		return
	}
	if _, err := s.DrainDirtyOnce(ctx); err != nil {
		s.setLastError(err)
	}
	if !paused && !backfillDone && !s.now().Before(nextBackfill) {
		start := s.now()
		done, err := s.BackfillStep(ctx)
		elapsed := s.now().Sub(start)
		if err != nil {
			s.setLastError(err)
		} else if done {
			s.mu.Lock()
			s.backfillDone = true
			s.mu.Unlock()
		}
		if elapsed > 0 {
			// Gate the next backfill step by 3x elapsed time (~25% duty cycle)
			// while keeping DrainDirtyOnce responsive on every tick and nudge.
			s.mu.Lock()
			s.nextBackfillAt = s.now().Add(3 * elapsed)
			s.mu.Unlock()
		}
	}
	if s.isScrubPending(ctx) {
		_, _ = s.PhysicalScrub(ctx)
	}
}

func (s *Store) setLastError(err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	s.mu.Lock()
	s.lastError = err.Error()
	s.mu.Unlock()
}

func (s *Store) isScrubPending(ctx context.Context) bool {
	s.mu.RLock()
	r := s.reader
	s.mu.RUnlock()
	if r == nil {
		return false
	}
	return readMeta(ctx, r, "physical_scrub_pending") == "1"
}

// UpsertDocument inserts or replaces one document across search_docs,
// search_fts, search_vocab, search_vocab_stems, and search_doc_terms.
func (s *Store) UpsertDocument(ctx context.Context, doc DocInput) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.RLock()
	w := s.writer
	s.mu.RUnlock()
	if w == nil {
		return nil
	}
	return s.upsertDocumentLocked(ctx, w, doc)
}

func (s *Store) upsertDocumentLocked(ctx context.Context, w *sql.DB, doc DocInput) error {
	tx, err := w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := upsertDocTx(ctx, tx, doc); err != nil {
		return err
	}
	if err := writeMeta(ctx, tx, "last_reconciled_ms", strconv.FormatInt(time.Now().UnixMilli(), 10)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.vocabCache.Clear()
	return nil
}

func (s *Store) upsertBackfillBatch(ctx context.Context, docs []DocInput, metaUpdates map[string]string) error {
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

	if len(docs) > 0 {
		if err := upsertDocsBatchTx(ctx, tx, docs); err != nil {
			return err
		}
	}
	for k, v := range metaUpdates {
		if err := writeMeta(ctx, tx, k, v); err != nil {
			return err
		}
	}
	if len(docs) > 0 {
		if err := writeMeta(ctx, tx, "last_reconciled_ms", strconv.FormatInt(time.Now().UnixMilli(), 10)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if len(docs) > 0 {
		s.vocabCache.Clear()
	}
	return nil
}

func upsertDocsBatchTx(ctx context.Context, tx *sql.Tx, docs []DocInput) error {
	selExisting, err := tx.PrepareContext(ctx, `SELECT doc_id FROM search_docs WHERE source_id = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = selExisting.Close() }()
	insDoc, err := tx.PrepareContext(ctx, `
		INSERT INTO search_docs (domain, source_id, parent_id, workspace_id, provider, flags, source_version, created_at_ms, updated_at_ms, token_len)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = insDoc.Close() }()
	insFTS, err := tx.PrepareContext(ctx, `
		INSERT INTO search_fts (rowid, title, path, identifier, body, auxiliary)
		VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = insFTS.Close() }()
	selVocab, err := tx.PrepareContext(ctx, `SELECT term_id FROM search_vocab WHERE term = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = selVocab.Close() }()
	insVocab, err := tx.PrepareContext(ctx, `INSERT INTO search_vocab (term, doc_freq) VALUES (?, 0)`)
	if err != nil {
		return err
	}
	defer func() { _ = insVocab.Close() }()
	insStem, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO search_vocab_stems (lang, stem, term_id) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = insStem.Close() }()
	updVocabFreq, err := tx.PrepareContext(ctx, `UPDATE search_vocab SET doc_freq = doc_freq + ? WHERE term_id = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = updVocabFreq.Close() }()
	insDocTerm, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO search_doc_terms (doc_id, term_id) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = insDocTerm.Close() }()

	vocabIDs := make(map[string]int64, 256)
	freqDeltas := make(map[int64]int, 256)
	flushFreqDeltas := func() error {
		for termID, delta := range freqDeltas {
			if delta == 0 {
				continue
			}
			if _, err := updVocabFreq.ExecContext(ctx, delta, termID); err != nil {
				return err
			}
		}
		clear(freqDeltas)
		return nil
	}

	for _, doc := range docs {
		titleTok := analyze.AnalyzeText(doc.Title)
		pathTok := analyze.AnalyzeText(doc.Path)
		identTok := analyze.AnalyzeText(doc.Identifier)
		bodyTok := analyze.AnalyzeText(doc.Body)
		auxTok := analyze.AnalyzeText(doc.Auxiliary)

		allToks := analyze.DistinctVocabTerms(strings.Join([]string{doc.Title, doc.Path, doc.Identifier, doc.Body, doc.Auxiliary}, " "))
		tokenLen := len(strings.Fields(titleTok)) + len(strings.Fields(pathTok)) + len(strings.Fields(identTok)) + len(strings.Fields(bodyTok)) + len(strings.Fields(auxTok))

		var existingDocID int64
		err := selExisting.QueryRowContext(ctx, doc.SourceID).Scan(&existingDocID)
		if err == nil {
			if err := flushFreqDeltas(); err != nil {
				return err
			}
			clear(vocabIDs)
			if err := deleteDocByIDTx(ctx, tx, existingDocID); err != nil {
				return err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		res, err := insDoc.ExecContext(ctx,
			int(doc.Domain), doc.SourceID, doc.ParentID, doc.WorkspaceID, int(doc.Provider),
			doc.Flags, doc.SourceVersion, doc.CreatedAtMs, doc.UpdatedAtMs, tokenLen)
		if err != nil {
			return err
		}
		docID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := insFTS.ExecContext(ctx, docID, titleTok, pathTok, identTok, bodyTok, auxTok); err != nil {
			return err
		}

		for _, term := range allToks {
			termID, cached := vocabIDs[term]
			if !cached {
				err := selVocab.QueryRowContext(ctx, term).Scan(&termID)
				if errors.Is(err, sql.ErrNoRows) {
					ins, err := insVocab.ExecContext(ctx, term)
					if err != nil {
						return err
					}
					termID, err = ins.LastInsertId()
					if err != nil {
						return err
					}
					for _, st := range analyze.StemAll(term) {
						if _, err := insStem.ExecContext(ctx, st.Lang, st.Stem, termID); err != nil {
							return err
						}
					}
				} else if err != nil {
					return err
				}
				vocabIDs[term] = termID
			}
			freqDeltas[termID]++
			if _, err := insDocTerm.ExecContext(ctx, docID, termID); err != nil {
				return err
			}
		}
	}
	return flushFreqDeltas()
}

func upsertDocTx(ctx context.Context, tx *sql.Tx, doc DocInput) error {
	titleTok := analyze.AnalyzeText(doc.Title)
	pathTok := analyze.AnalyzeText(doc.Path)
	identTok := analyze.AnalyzeText(doc.Identifier)
	bodyTok := analyze.AnalyzeText(doc.Body)
	auxTok := analyze.AnalyzeText(doc.Auxiliary)

	allToks := analyze.DistinctVocabTerms(strings.Join([]string{doc.Title, doc.Path, doc.Identifier, doc.Body, doc.Auxiliary}, " "))
	tokenLen := len(strings.Fields(titleTok)) + len(strings.Fields(pathTok)) + len(strings.Fields(identTok)) + len(strings.Fields(bodyTok)) + len(strings.Fields(auxTok))

	// If an existing doc with the same source_id exists, remove its old FTS & vocab counts first.
	var existingDocID int64
	err := tx.QueryRowContext(ctx, `SELECT doc_id FROM search_docs WHERE source_id = ?`, doc.SourceID).Scan(&existingDocID)
	if err == nil {
		if err := deleteDocByIDTx(ctx, tx, existingDocID); err != nil {
			return err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO search_docs (domain, source_id, parent_id, workspace_id, provider, flags, source_version, created_at_ms, updated_at_ms, token_len)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		int(doc.Domain), doc.SourceID, doc.ParentID, doc.WorkspaceID, int(doc.Provider),
		doc.Flags, doc.SourceVersion, doc.CreatedAtMs, doc.UpdatedAtMs, tokenLen)
	if err != nil {
		return err
	}
	docID, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO search_fts (rowid, title, path, identifier, body, auxiliary)
		VALUES (?, ?, ?, ?, ?, ?)`,
		docID, titleTok, pathTok, identTok, bodyTok, auxTok); err != nil {
		return err
	}

	for _, term := range allToks {
		var termID int64
		err := tx.QueryRowContext(ctx, `SELECT term_id FROM search_vocab WHERE term = ?`, term).Scan(&termID)
		if errors.Is(err, sql.ErrNoRows) {
			ins, err := tx.ExecContext(ctx, `INSERT INTO search_vocab (term, doc_freq) VALUES (?, 1)`, term)
			if err != nil {
				return err
			}
			termID, err = ins.LastInsertId()
			if err != nil {
				return err
			}
			for _, st := range analyze.StemAll(term) {
				if _, err := tx.ExecContext(ctx,
					`INSERT OR IGNORE INTO search_vocab_stems (lang, stem, term_id) VALUES (?, ?, ?)`,
					st.Lang, st.Stem, termID); err != nil {
					return err
				}
			}
		} else if err != nil {
			return err
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE search_vocab SET doc_freq = doc_freq + 1 WHERE term_id = ?`, termID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO search_doc_terms (doc_id, term_id) VALUES (?, ?)`, docID, termID); err != nil {
			return err
		}
	}
	return nil
}

// DeleteDocumentBySourceID deletes one indexed document, decrements vocab
// doc_freq (deleting 0-freq terms from search_vocab and search_vocab_tri), and
// durably marks physical_scrub_pending="1".
func (s *Store) DeleteDocumentBySourceID(ctx context.Context, sourceID string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.RLock()
	w := s.writer
	s.mu.RUnlock()
	if w == nil {
		return nil
	}
	return s.deleteDocumentBySourceIDLocked(ctx, w, sourceID)
}

func (s *Store) deleteDocumentBySourceIDLocked(ctx context.Context, w *sql.DB, sourceID string) error {
	tx, err := w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var docID int64
	err = tx.QueryRowContext(ctx, `SELECT doc_id FROM search_docs WHERE source_id = ?`, sourceID).Scan(&docID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := deleteDocByIDTx(ctx, tx, docID); err != nil {
		return err
	}
	if err := writeMeta(ctx, tx, "physical_scrub_pending", "1"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.vocabCache.Clear()
	return nil
}

func deleteDocByIDTx(ctx context.Context, tx *sql.Tx, docID int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT term_id FROM search_doc_terms WHERE doc_id = ?`, docID)
	if err != nil {
		return err
	}
	var termIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		termIDs = append(termIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	if _, err := tx.ExecContext(ctx, `DELETE FROM search_fts WHERE rowid = ?`, docID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM search_docs WHERE doc_id = ?`, docID); err != nil {
		return err
	}
	for _, termID := range termIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE search_vocab SET doc_freq = doc_freq - 1 WHERE term_id = ?`, termID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM search_vocab WHERE term_id = ? AND doc_freq <= 0`, termID); err != nil {
			return err
		}
	}
	return writeMeta(ctx, tx, "physical_scrub_pending", "1")
}

// PhysicalScrub runs full FTS5 'optimize' on BOTH search_fts and
// search_vocab_tri, then PRAGMA wal_checkpoint(TRUNCATE). It clears
// physical_scrub_pending ONLY when busy == 0.
func (s *Store) PhysicalScrub(ctx context.Context) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.RLock()
	w := s.writer
	s.mu.RUnlock()
	if w == nil {
		return false, nil
	}
	if _, err := w.ExecContext(ctx, `INSERT INTO search_fts(search_fts) VALUES('optimize')`); err != nil {
		return false, fmt.Errorf("optimize search_fts: %w", err)
	}
	if _, err := w.ExecContext(ctx, `INSERT INTO search_vocab_tri(search_vocab_tri) VALUES('optimize')`); err != nil {
		return false, fmt.Errorf("optimize search_vocab_tri: %w", err)
	}
	var busy, logFrames, checkpointed int
	if err := w.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		return false, fmt.Errorf("wal_checkpoint(TRUNCATE): %w", err)
	}
	if busy != 0 {
		// Active reader prevented full WAL truncation; keep pending flag set for next idle window.
		_ = writeMeta(ctx, w, "physical_scrub_pending", "1")
		return false, nil
	}
	if err := writeMeta(ctx, w, "physical_scrub_pending", "0"); err != nil {
		return false, err
	}
	// Checkpoint again so the metadata update itself doesn't leave stray WAL pages.
	_ = w.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed)
	return busy == 0, nil
}

// DrainDirtyOnce drains up to dirtyBatchSize tickets from worker.db's
// search_dirty queue. When paused, non-delete items are left queued while
// pagination walks all remaining tickets so deletions are always drained and
// physically scrubbed regardless of the paused non-delete backlog.
func (s *Store) DrainDirtyOnce(ctx context.Context) (int, error) {
	s.mu.RLock()
	w := s.writer
	owner := s.ownerUserID
	paused := s.paused
	s.mu.RUnlock()
	if w == nil || owner == "" || s.workerDB == nil {
		return 0, nil
	}

	q := gendb.New(s.workerDB)
	if !paused {
		batch, err := q.ListSearchDirtyBatch(ctx, dirtyBatchSize)
		if err != nil {
			return 0, err
		}
		return s.drainDirtyBatch(ctx, q, owner, false, batch)
	}

	processed := 0
	var lastTicket int64
	for {
		if ctx.Err() != nil {
			return processed, ctx.Err()
		}
		batch, err := s.listSearchDirtyAfter(ctx, lastTicket, dirtyBatchSize)
		if err != nil {
			return processed, err
		}
		if len(batch) == 0 {
			break
		}
		lastTicket = batch[len(batch)-1].Ticket
		n, err := s.drainDirtyBatch(ctx, q, owner, true, batch)
		processed += n
		if err != nil {
			return processed, err
		}
		if len(batch) < dirtyBatchSize {
			break
		}
	}
	return processed, nil
}

func (s *Store) listSearchDirtyAfter(ctx context.Context, afterTicket int64, limit int) ([]gendb.SearchDirty, error) {
	rows, err := s.workerDB.QueryContext(ctx,
		`SELECT ticket, kind, source_id FROM search_dirty WHERE ticket > ? ORDER BY ticket ASC LIMIT ?`,
		afterTicket, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var batch []gendb.SearchDirty
	for rows.Next() {
		var (
			item gendb.SearchDirty
			kind int32
		)
		if err := rows.Scan(&item.Ticket, &kind, &item.SourceID); err != nil {
			return nil, err
		}
		item.Kind = leapmuxv1.SearchDirtyKind(kind)
		batch = append(batch, item)
	}
	return batch, rows.Err()
}

func (s *Store) drainDirtyBatch(ctx context.Context, q *gendb.Queries, owner string, paused bool, batch []gendb.SearchDirty) (int, error) {
	if len(batch) == 0 {
		return 0, nil
	}
	processed := 0
	for _, item := range batch {
		if ctx.Err() != nil {
			return processed, ctx.Err()
		}
		handled, err := s.processDirtyItem(ctx, q, owner, paused, item)
		if err != nil {
			return processed, err
		}
		if handled {
			if err := q.DeleteSearchDirtyIfTicketMatches(ctx, gendb.DeleteSearchDirtyIfTicketMatchesParams{
				Kind:     item.Kind,
				SourceID: item.SourceID,
				Ticket:   item.Ticket,
			}); err != nil {
				return processed, err
			}
			processed++
		}
	}
	return processed, nil
}

func (s *Store) processDirtyItem(ctx context.Context, q *gendb.Queries, owner string, paused bool, item gendb.SearchDirty) (bool, error) {
	switch item.Kind {
	case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE:
		doc, exists, err := s.loadMessageDoc(ctx, item.SourceID)
		if err != nil {
			return false, err
		}
		if !exists {
			return true, s.DeleteDocumentBySourceID(ctx, item.SourceID)
		}
		if paused {
			return false, nil
		}
		return true, s.UpsertDocument(ctx, doc)

	case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_REVISION:
		doc, rootGroupID, exists, err := s.loadArtifactRevisionDoc(ctx, owner, item.SourceID)
		if err != nil {
			return false, err
		}
		if !exists {
			if rootGroupID == "" {
				if familyID := s.lookupSearchDocParentID(ctx, leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT, item.SourceID); familyID != "" {
					_ = s.workerDB.QueryRowContext(ctx,
						`SELECT root_group_id FROM artifact_families WHERE owner_user_id = ? AND id = ?`,
						owner, familyID).Scan(&rootGroupID)
				}
			}
			if err := s.DeleteDocumentBySourceID(ctx, item.SourceID); err != nil {
				return false, err
			}
			if rootGroupID != "" {
				if err := s.recomputeArtifactGroupTreeFlags(ctx, q, owner, rootGroupID); err != nil {
					return false, err
				}
			}
			return true, nil
		}
		if paused {
			return false, nil
		}
		if err := s.UpsertDocument(ctx, doc); err != nil {
			return false, err
		}
		if rootGroupID != "" {
			if err := s.recomputeArtifactGroupTreeFlags(ctx, q, owner, rootGroupID); err != nil {
				return false, err
			}
		}
		return true, nil

	case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_FAMILY:
		if paused {
			// Check if family was deleted.
			var count int
			if err := s.workerDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM artifact_families WHERE id = ?`, item.SourceID).Scan(&count); err != nil {
				return false, err
			}
			if count > 0 {
				return false, nil
			}
		}
		return true, s.syncArtifactFamily(ctx, q, owner, item.SourceID)

	case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_GROUP:
		if paused {
			var count int
			if err := s.workerDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM artifact_groups WHERE id = ?`, item.SourceID).Scan(&count); err != nil {
				return false, err
			}
			if count > 0 {
				return false, nil
			}
		}
		return true, s.syncArtifactGroup(ctx, q, owner, item.SourceID)

	case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_AGENT:
		if paused {
			var count int
			if err := s.workerDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM agents WHERE id = ?`, item.SourceID).Scan(&count); err != nil {
				return false, err
			}
			if count > 0 {
				return false, nil
			}
		}
		return true, s.syncAgentMetadata(ctx, q, owner, item.SourceID)

	case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_TERMINAL:
		if paused {
			var count int
			if err := s.workerDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM terminals WHERE id = ?`, item.SourceID).Scan(&count); err != nil {
				return false, err
			}
			if count > 0 {
				return false, nil
			}
		}
		return true, s.syncTerminalMetadata(ctx, q, owner, item.SourceID)

	case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_UNSPECIFIED:
		return true, nil
	}
	return true, nil
}

type msgBackfillCursor struct {
	CreatedAt string `json:"created_at"`
	Seq       int64  `json:"seq"`
	ID        string `json:"id"`
}

type timeIDBackfillCursor struct {
	Timestamp string `json:"timestamp"`
	ID        string `json:"id"`
}

func (s *Store) existingSourceIDs(ctx context.Context, r *sql.DB, ids []string) (map[string]struct{}, error) {
	out := make(map[string]struct{}, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := r.QueryContext(ctx, `SELECT source_id FROM search_docs WHERE source_id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = struct{}{}
	}
	return out, rows.Err()
}

type cachedAgentMeta struct {
	meta   rootAgentMeta
	exists bool
}

// BackfillStep indexes up to backfillBatchSize unindexed messages, artifact
// revisions, and artifact groups newest-first using persisted per-domain keyset
// cursors so skipped/empty-text rows are advanced past without starvation.
// Returns done=true once every domain cursor reaches its end.
func (s *Store) BackfillStep(ctx context.Context) (bool, error) {
	s.mu.RLock()
	w := s.writer
	r := s.reader
	owner := s.ownerUserID
	paused := s.paused
	s.mu.RUnlock()
	if w == nil || r == nil || owner == "" || paused || s.workerDB == nil {
		return false, nil
	}

	// 1. Messages newest-first using keyset cursor (created_at, seq, id).
	if readMeta(ctx, r, "backfill_msg_done") != "1" {
		var cur msgBackfillCursor
		hasCursor := false
		if raw := readMeta(ctx, r, "backfill_msg_cursor"); raw != "" {
			if json.Unmarshal([]byte(raw), &cur) == nil && cur.ID != "" {
				hasCursor = true
			}
		}
		var (
			msgRows *sql.Rows
			err     error
		)
		if !hasCursor {
			msgRows, err = s.workerDB.QueryContext(ctx, `
				SELECT id, CAST(created_at AS TEXT), seq,
				       agent_id, agent_session_id, source, content, content_compression,
				       supplemental_content, supplemental_content_compression, supplemental_revision,
				       completion
				FROM messages
				ORDER BY CAST(created_at AS TEXT) DESC, seq DESC, id DESC
				LIMIT ?`, backfillBatchSize)
		} else {
			msgRows, err = s.workerDB.QueryContext(ctx, `
				SELECT id, CAST(created_at AS TEXT), seq,
				       agent_id, agent_session_id, source, content, content_compression,
				       supplemental_content, supplemental_content_compression, supplemental_revision,
				       completion
				FROM messages
				WHERE (CAST(created_at AS TEXT) < ?)
				   OR (CAST(created_at AS TEXT) = ? AND seq < ?)
				   OR (CAST(created_at AS TEXT) = ? AND seq = ? AND id < ?)
				ORDER BY CAST(created_at AS TEXT) DESC, seq DESC, id DESC
				LIMIT ?`, cur.CreatedAt, cur.CreatedAt, cur.Seq, cur.CreatedAt, cur.Seq, cur.ID, backfillBatchSize)
		}
		if err != nil {
			return false, err
		}
		var scanned []rawMessageRow
		for msgRows.Next() {
			var row rawMessageRow
			if err := msgRows.Scan(
				&row.id, &row.createdAt, &row.seq,
				&row.agentID, &row.sessionID, &row.source, &row.rawContent, &row.contentComp,
				&row.rawSupp, &row.suppComp, &row.suppRev, &row.completionNull,
			); err != nil {
				_ = msgRows.Close()
				return false, err
			}
			scanned = append(scanned, row)
		}
		if err := msgRows.Err(); err != nil {
			_ = msgRows.Close()
			return false, err
		}
		_ = msgRows.Close()

		scannedIDs := make([]string, len(scanned))
		for i, row := range scanned {
			scannedIDs[i] = row.id
		}
		existing, err := s.existingSourceIDs(ctx, r, scannedIDs)
		if err != nil {
			return false, err
		}
		agentCache := make(map[string]cachedAgentMeta)
		var batchDocs []DocInput
		for _, row := range scanned {
			if _, ok := existing[row.id]; ok {
				continue
			}
			doc, exists, err := s.buildMessageDoc(ctx, row, agentCache)
			if err != nil {
				return false, err
			}
			if exists {
				batchDocs = append(batchDocs, doc)
			}
		}
		metaUpdates := map[string]string{}
		if len(scanned) > 0 {
			last := scanned[len(scanned)-1]
			if encoded, err := json.Marshal(msgBackfillCursor{CreatedAt: last.createdAt, Seq: last.seq, ID: last.id}); err == nil {
				metaUpdates["backfill_msg_cursor"] = string(encoded)
			}
		}
		if len(scanned) < backfillBatchSize {
			metaUpdates["backfill_msg_done"] = "1"
		}
		if err := s.upsertBackfillBatch(ctx, batchDocs, metaUpdates); err != nil {
			return false, err
		}
		if len(scanned) >= backfillBatchSize {
			return false, nil
		}
	}

	// 2. Artifact revisions newest-first using keyset cursor (created_at, id).
	if readMeta(ctx, r, "backfill_rev_done") != "1" {
		var cur timeIDBackfillCursor
		hasCursor := false
		if raw := readMeta(ctx, r, "backfill_rev_cursor"); raw != "" {
			if json.Unmarshal([]byte(raw), &cur) == nil && cur.ID != "" {
				hasCursor = true
			}
		}
		var (
			revRows *sql.Rows
			err     error
		)
		if !hasCursor {
			revRows, err = s.workerDB.QueryContext(ctx, `
				SELECT r.id, CAST(r.created_at AS TEXT) FROM artifact_revisions r
				JOIN artifact_families f ON f.id = r.artifact_id
				WHERE f.owner_user_id = ?
				ORDER BY CAST(r.created_at AS TEXT) DESC, r.id DESC
				LIMIT ?`, owner, backfillBatchSize)
		} else {
			revRows, err = s.workerDB.QueryContext(ctx, `
				SELECT r.id, CAST(r.created_at AS TEXT) FROM artifact_revisions r
				JOIN artifact_families f ON f.id = r.artifact_id
				WHERE f.owner_user_id = ?
				  AND ((CAST(r.created_at AS TEXT) < ?) OR (CAST(r.created_at AS TEXT) = ? AND r.id < ?))
				ORDER BY CAST(r.created_at AS TEXT) DESC, r.id DESC
				LIMIT ?`, owner, cur.Timestamp, cur.Timestamp, cur.ID, backfillBatchSize)
		}
		if err != nil {
			return false, err
		}
		var scanned []timeIDBackfillCursor
		for revRows.Next() {
			var row timeIDBackfillCursor
			if err := revRows.Scan(&row.ID, &row.Timestamp); err != nil {
				_ = revRows.Close()
				return false, err
			}
			scanned = append(scanned, row)
		}
		if err := revRows.Err(); err != nil {
			_ = revRows.Close()
			return false, err
		}
		_ = revRows.Close()

		scannedIDs := make([]string, len(scanned))
		for i, row := range scanned {
			scannedIDs[i] = row.ID
		}
		existing, err := s.existingSourceIDs(ctx, r, scannedIDs)
		if err != nil {
			return false, err
		}
		var batchDocs []DocInput
		for _, row := range scanned {
			if _, ok := existing[row.ID]; ok {
				continue
			}
			doc, _, exists, err := s.loadArtifactRevisionDoc(ctx, owner, row.ID)
			if err != nil {
				return false, err
			}
			if exists {
				batchDocs = append(batchDocs, doc)
			}
		}
		metaUpdates := map[string]string{}
		if len(scanned) > 0 {
			if encoded, err := json.Marshal(scanned[len(scanned)-1]); err == nil {
				metaUpdates["backfill_rev_cursor"] = string(encoded)
			}
		}
		if len(scanned) < backfillBatchSize {
			metaUpdates["backfill_rev_done"] = "1"
		}
		if err := s.upsertBackfillBatch(ctx, batchDocs, metaUpdates); err != nil {
			return false, err
		}
		if len(scanned) >= backfillBatchSize {
			return false, nil
		}
	}

	// 3. Artifact groups newest-first using keyset cursor (updated_at, id).
	if readMeta(ctx, r, "backfill_grp_done") != "1" {
		var cur timeIDBackfillCursor
		hasCursor := false
		if raw := readMeta(ctx, r, "backfill_grp_cursor"); raw != "" {
			if json.Unmarshal([]byte(raw), &cur) == nil && cur.ID != "" {
				hasCursor = true
			}
		}
		var (
			grpRows *sql.Rows
			err     error
		)
		if !hasCursor {
			grpRows, err = s.workerDB.QueryContext(ctx, `
				SELECT id, CAST(updated_at AS TEXT) FROM artifact_groups
				WHERE owner_user_id = ?
				ORDER BY CAST(updated_at AS TEXT) DESC, id DESC
				LIMIT ?`, owner, backfillBatchSize)
		} else {
			grpRows, err = s.workerDB.QueryContext(ctx, `
				SELECT id, CAST(updated_at AS TEXT) FROM artifact_groups
				WHERE owner_user_id = ?
				  AND ((CAST(updated_at AS TEXT) < ?) OR (CAST(updated_at AS TEXT) = ? AND id < ?))
				ORDER BY CAST(updated_at AS TEXT) DESC, id DESC
				LIMIT ?`, owner, cur.Timestamp, cur.Timestamp, cur.ID, backfillBatchSize)
		}
		if err != nil {
			return false, err
		}
		var scanned []timeIDBackfillCursor
		for grpRows.Next() {
			var row timeIDBackfillCursor
			if err := grpRows.Scan(&row.ID, &row.Timestamp); err != nil {
				_ = grpRows.Close()
				return false, err
			}
			scanned = append(scanned, row)
		}
		if err := grpRows.Err(); err != nil {
			_ = grpRows.Close()
			return false, err
		}
		_ = grpRows.Close()

		scannedIDs := make([]string, len(scanned))
		for i, row := range scanned {
			scannedIDs[i] = row.ID
		}
		existing, err := s.existingSourceIDs(ctx, r, scannedIDs)
		if err != nil {
			return false, err
		}
		q := gendb.New(s.workerDB)
		var batchDocs []DocInput
		for _, row := range scanned {
			if _, ok := existing[row.ID]; ok {
				continue
			}
			doc, exists, err := s.loadArtifactGroupDoc(ctx, q, owner, row.ID)
			if err != nil {
				return false, err
			}
			if exists {
				batchDocs = append(batchDocs, doc)
			}
		}
		metaUpdates := map[string]string{}
		if len(scanned) > 0 {
			if encoded, err := json.Marshal(scanned[len(scanned)-1]); err == nil {
				metaUpdates["backfill_grp_cursor"] = string(encoded)
			}
		}
		if len(scanned) < backfillBatchSize {
			metaUpdates["backfill_grp_done"] = "1"
			metaUpdates["backfill_complete"] = "1"
		}
		if err := s.upsertBackfillBatch(ctx, batchDocs, metaUpdates); err != nil {
			return false, err
		}
		if len(scanned) >= backfillBatchSize {
			return false, nil
		}
	} else {
		if err := s.upsertBackfillBatch(ctx, nil, map[string]string{"backfill_complete": "1"}); err != nil {
			return false, err
		}
	}

	s.mu.Lock()
	s.backfillDone = true
	s.mu.Unlock()
	return true, nil
}

type rootAgentMeta struct {
	workspaceID         string
	title               string
	provider            leapmuxv1.AgentProvider
	archived            bool
	closed              bool
	isHistoricalAttempt bool
	liveAgentID         string
}

func (s *Store) resolveRootAgentMeta(ctx context.Context, agentID string) (rootAgentMeta, bool, error) {
	curr := agentID
	var firstTitle string
	var firstProvider leapmuxv1.AgentProvider
	for depth := range 16 {
		var (
			parentID     sql.NullString
			wsID         string
			title        string
			planTitle    string
			provider     int32
			archived     int
			closedAt     sql.NullString
			replacedByID sql.NullString
		)
		err := s.workerDB.QueryRowContext(ctx, `
			SELECT parent_agent_id, workspace_id, title, plan_title, agent_provider, workspace_archived, closed_at, replaced_by_agent_id
			FROM agents WHERE id = ?`, curr).Scan(&parentID, &wsID, &title, &planTitle, &provider, &archived, &closedAt, &replacedByID)
		if errors.Is(err, sql.ErrNoRows) {
			return rootAgentMeta{}, false, nil
		}
		if err != nil {
			return rootAgentMeta{}, false, err
		}
		if depth == 0 {
			firstTitle = strings.TrimSpace(title)
			if planTitle != "" && firstTitle == "" {
				firstTitle = planTitle
			}
			firstProvider = leapmuxv1.AgentProvider(provider)
		}
		if !parentID.Valid || parentID.String == "" {
			effectiveTitle := firstTitle
			trimmedRootTitle := strings.TrimSpace(title)
			if effectiveTitle == "" {
				effectiveTitle = trimmedRootTitle
			} else if depth > 0 && trimmedRootTitle != "" && !strings.Contains(effectiveTitle, trimmedRootTitle) {
				effectiveTitle = strings.TrimSpace(trimmedRootTitle + " " + effectiveTitle)
			}
			if planTitle != "" && !strings.Contains(effectiveTitle, planTitle) {
				effectiveTitle = strings.TrimSpace(effectiveTitle + " " + planTitle)
			}
			effWS := wsID
			effArchived := archived != 0
			effClosed := closedAt.Valid && closedAt.String != ""
			isHistorical := false
			liveID := ""

			// Walk replaced_by_agent_id forward up to 16 hops to the final failover
			// successor. If that final successor is still open, keep this predecessor
			// searchable by default (FlagHistoricalAttempt without FlagClosed) and
			// inherit the successor's workspace and archived state.
			if replacedByID.Valid && replacedByID.String != "" {
				isHistorical = true
				visited := map[string]struct{}{curr: {}}
				nextID := replacedByID.String
				for range 16 {
					if nextID == "" {
						break
					}
					if _, seen := visited[nextID]; seen {
						break
					}
					visited[nextID] = struct{}{}
					var (
						succWS         string
						succArch       int
						succClosedAt   sql.NullString
						succReplacedBy sql.NullString
					)
					succErr := s.workerDB.QueryRowContext(ctx, `
						SELECT workspace_id, workspace_archived, closed_at, replaced_by_agent_id
						FROM agents WHERE id = ?`, nextID).Scan(&succWS, &succArch, &succClosedAt, &succReplacedBy)
					if errors.Is(succErr, sql.ErrNoRows) {
						effClosed = true
						liveID = ""
						break
					}
					if succErr != nil {
						return rootAgentMeta{}, false, succErr
					}
					effWS = succWS
					effArchived = succArch != 0
					if !succReplacedBy.Valid || succReplacedBy.String == "" {
						succClosed := succClosedAt.Valid && succClosedAt.String != ""
						if !succClosed {
							effClosed = false
							liveID = nextID
						} else {
							effClosed = true
							liveID = ""
						}
						break
					}
					nextID = succReplacedBy.String
				}
			}

			return rootAgentMeta{
				workspaceID:         effWS,
				title:               effectiveTitle,
				provider:            firstProvider,
				archived:            effArchived,
				closed:              effClosed,
				isHistoricalAttempt: isHistorical,
				liveAgentID:         liveID,
			}, true, nil
		}
		curr = parentID.String
	}
	return rootAgentMeta{}, false, nil
}

type rawMessageRow struct {
	id             string
	agentID        string
	seq            int64
	sessionID      string
	source         int32
	rawContent     []byte
	contentComp    int32
	rawSupp        []byte
	suppComp       int32
	suppRev        int64
	completionNull sql.NullInt32
	createdAt      string
}

func (s *Store) loadMessageDoc(ctx context.Context, messageID string) (DocInput, bool, error) {
	row := rawMessageRow{id: messageID}
	err := s.workerDB.QueryRowContext(ctx, `
		SELECT agent_id, seq, agent_session_id, source, content, content_compression,
		       supplemental_content, supplemental_content_compression, supplemental_revision,
		       completion, CAST(created_at AS TEXT)
		FROM messages WHERE id = ?`, messageID).Scan(
		&row.agentID, &row.seq, &row.sessionID, &row.source, &row.rawContent, &row.contentComp,
		&row.rawSupp, &row.suppComp, &row.suppRev, &row.completionNull, &row.createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return DocInput{}, false, nil
	}
	if err != nil {
		return DocInput{}, false, err
	}
	return s.buildMessageDoc(ctx, row, nil)
}

func (s *Store) buildMessageDoc(ctx context.Context, row rawMessageRow, agentCache map[string]cachedAgentMeta) (DocInput, bool, error) {
	var (
		meta rootAgentMeta
		ok   bool
		err  error
	)
	if agentCache != nil {
		if cached, hit := agentCache[row.agentID]; hit {
			meta, ok = cached.meta, cached.exists
		} else {
			meta, ok, err = s.resolveRootAgentMeta(ctx, row.agentID)
			if err != nil {
				return DocInput{}, false, err
			}
			agentCache[row.agentID] = cachedAgentMeta{meta: meta, exists: ok}
		}
	} else {
		meta, ok, err = s.resolveRootAgentMeta(ctx, row.agentID)
		if err != nil {
			return DocInput{}, false, err
		}
	}
	if !ok {
		return DocInput{}, false, nil
	}
	decompressed, err := msgcodec.Decompress(row.rawContent, leapmuxv1.ContentCompression(row.contentComp))
	if err != nil {
		return DocInput{}, false, nil
	}
	var decompSupp []byte
	if len(row.rawSupp) > 0 {
		decompSupp, err = msgcodec.Decompress(row.rawSupp, leapmuxv1.ContentCompression(row.suppComp))
		if err != nil {
			return DocInput{}, false, nil
		}
	}
	var completionPtr *leapmuxv1.MessageCompletion
	if row.completionNull.Valid {
		c := leapmuxv1.MessageCompletion(row.completionNull.Int32)
		completionPtr = &c
	}
	msgContent, err := agent.DecodeMessageForSearch(decompressed, decompSupp, row.sessionID, completionPtr)
	if err != nil {
		return DocInput{}, false, nil
	}
	var plugin agent.Provider = agent.ProviderDefaults{}
	if s.registry != nil {
		if p := s.registry.Plugin(meta.provider); p != nil {
			plugin = p
		}
	}
	parts := agent.SearchText(plugin, msgContent, leapmuxv1.MessageSource(row.source))
	if len(parts) == 0 {
		return DocInput{}, false, nil
	}

	var bodyParts, auxParts []string
	truncated := false
	for _, p := range parts {
		if p.Truncated {
			truncated = true
		}
		switch p.Field {
		case agent.SearchFieldPrompt, agent.SearchFieldReply, agent.SearchFieldPlan, agent.SearchFieldError:
			bodyParts = append(bodyParts, p.Text)
		default:
			auxParts = append(auxParts, p.Text)
		}
	}

	flags := 0
	if meta.archived {
		flags |= FlagArchived
	}
	if meta.closed {
		flags |= FlagClosed
	}
	if truncated {
		flags |= FlagTruncatedToolOutput
	}
	if meta.isHistoricalAttempt {
		flags |= FlagHistoricalAttempt
	}
	tsMs := parseSQLiteTimeMs(row.createdAt)
	return DocInput{
		Domain:        leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
		SourceID:      row.id,
		ParentID:      row.agentID,
		WorkspaceID:   meta.workspaceID,
		Provider:      meta.provider,
		Flags:         flags,
		SourceVersion: strconv.FormatInt(row.suppRev, 10),
		CreatedAtMs:   tsMs,
		UpdatedAtMs:   tsMs,
		Title:         meta.title,
		Body:          strings.Join(bodyParts, "\n"),
		Auxiliary:     strings.Join(auxParts, "\n"),
	}, true, nil
}

func (s *Store) loadArtifactRevisionDoc(ctx context.Context, owner, revisionID string) (DocInput, string, bool, error) {
	var (
		artifactID       string
		snapshotID       string
		title            string
		summary          string
		authorAgentID    string
		authorTerminalID string
		sourcePath       string
		workingDir       string
		createdAtStr     string
		familyOwner      string
		familyLatestID   string
		familyHiddenAt   sql.NullString
		familyRootGrpID  string
		familyGrpPath    string
		snapKind         int32
		snapFileName     string
		snapSource       []byte
		snapComp         int32
		snapSize         int
		snapPreview      []byte
		snapPreviewComp  int32
		snapPreviewSize  int
	)
	err := s.workerDB.QueryRowContext(ctx, `
		SELECT r.artifact_id, r.snapshot_id, r.title, r.summary, r.author_agent_id, r.author_terminal_id,
		       r.source_path, r.working_dir, r.created_at,
		       f.owner_user_id, f.latest_revision_id, f.hidden_from_library_at, f.root_group_id, f.group_relative_path,
		       s.kind, s.file_name, s.source, s.content_compression, s.uncompressed_size,
		       s.markdown_preview, s.markdown_preview_compression, s.markdown_preview_size
		FROM artifact_revisions r
		JOIN artifact_families f ON f.id = r.artifact_id
		JOIN artifact_snapshots s ON s.id = r.snapshot_id
		WHERE r.id = ?`, revisionID).Scan(
		&artifactID, &snapshotID, &title, &summary, &authorAgentID, &authorTerminalID,
		&sourcePath, &workingDir, &createdAtStr,
		&familyOwner, &familyLatestID, &familyHiddenAt, &familyRootGrpID, &familyGrpPath,
		&snapKind, &snapFileName, &snapSource, &snapComp, &snapSize,
		&snapPreview, &snapPreviewComp, &snapPreviewSize)
	if errors.Is(err, sql.ErrNoRows) {
		return DocInput{}, "", false, nil
	}
	if err != nil {
		return DocInput{}, "", false, err
	}
	if familyOwner != owner {
		return DocInput{}, "", false, nil
	}

	rawBytes, err := artifact.DecodeSnapshot(artifact.Snapshot{
		Source:           snapSource,
		Compression:      leapmuxv1.ContentCompression(snapComp),
		UncompressedSize: snapSize,
	})
	if err != nil {
		return DocInput{}, familyRootGrpID, false, nil
	}
	var previewBytes []byte
	if len(snapPreview) > 0 && snapPreviewSize > 0 {
		previewBytes, _ = msgcodec.DecompressExact(snapPreview, leapmuxv1.ContentCompression(snapPreviewComp), snapPreviewSize, contracts.MaxArtifactSourceBytes)
	}
	extracted := ExtractArtifactText(leapmuxv1.ArtifactKind(snapKind), rawBytes, previewBytes)

	archived := s.isAuthorArchived(ctx, authorAgentID, authorTerminalID)
	hidden := familyHiddenAt.Valid && familyHiddenAt.String != ""
	if !hidden && familyRootGrpID != "" {
		hidden = s.isAnyAncestorGroupHidden(ctx, owner, familyRootGrpID, familyGrpPath)
	}
	flags := 0
	if archived {
		flags |= FlagArchived
	}
	if hidden {
		flags |= FlagHidden
	}
	if familyLatestID == revisionID {
		flags |= FlagLatestVersion
	}

	tsMs := parseSQLiteTimeMs(createdAtStr)
	pathText := strings.TrimSpace(strings.Join([]string{sourcePath, snapFileName, familyGrpPath}, " "))
	return DocInput{
		Domain:        leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
		SourceID:      revisionID,
		ParentID:      artifactID,
		Flags:         flags,
		SourceVersion: snapshotID,
		CreatedAtMs:   tsMs,
		UpdatedAtMs:   tsMs,
		Title:         title,
		Path:          pathText,
		Body:          strings.TrimSpace(summary + "\n" + extracted.Body),
		Auxiliary:     extracted.SourceText,
	}, familyRootGrpID, true, nil
}

func (s *Store) loadArtifactGroupDoc(ctx context.Context, q *gendb.Queries, owner, groupID string) (DocInput, bool, error) {
	var (
		rootGroupID  string
		relativePath string
		title        string
		summary      string
		hiddenAt     sql.NullString
		createdAtStr string
		updatedAtStr string
	)
	err := s.workerDB.QueryRowContext(ctx, `
		SELECT root_group_id, relative_path, title, summary, hidden_from_library_at, created_at, updated_at
		FROM artifact_groups WHERE owner_user_id = ? AND id = ?`, owner, groupID).Scan(
		&rootGroupID, &relativePath, &title, &summary, &hiddenAt, &createdAtStr, &updatedAtStr)
	if errors.Is(err, sql.ErrNoRows) {
		return DocInput{}, false, nil
	}
	if err != nil {
		return DocInput{}, false, err
	}
	active, err := q.CountActiveArtifactGroupContributors(ctx, gendb.CountActiveArtifactGroupContributorsParams{
		OwnerUserID: owner,
		GroupID:     groupID,
	})
	if err != nil {
		return DocInput{}, false, err
	}
	hidden := (hiddenAt.Valid && hiddenAt.String != "") || s.isAnyAncestorGroupHidden(ctx, owner, rootGroupID, relativePath)
	flags := FlagLatestVersion
	if active == 0 {
		flags |= FlagArchived
	}
	if hidden {
		flags |= FlagHidden
	}
	return DocInput{
		Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP,
		SourceID:    groupID,
		ParentID:    rootGroupID,
		Flags:       flags,
		CreatedAtMs: parseSQLiteTimeMs(createdAtStr),
		UpdatedAtMs: parseSQLiteTimeMs(updatedAtStr),
		Title:       title,
		Path:        relativePath,
		Body:        summary,
	}, true, nil
}

func (s *Store) isAuthorArchived(ctx context.Context, agentID, terminalID string) bool {
	if agentID != "" {
		var archived int
		if err := s.workerDB.QueryRowContext(ctx, `SELECT workspace_archived FROM agents WHERE id = ?`, agentID).Scan(&archived); err == nil {
			return archived != 0
		}
		// Missing/deleted author is treated as unarchived.
		return false
	}
	if terminalID != "" {
		var archived int
		if err := s.workerDB.QueryRowContext(ctx, `SELECT workspace_archived FROM terminals WHERE id = ?`, terminalID).Scan(&archived); err == nil {
			return archived != 0
		}
		return false
	}
	return false
}

func (s *Store) isAnyAncestorGroupHidden(ctx context.Context, owner, rootGroupID, relPath string) bool {
	var count int
	err := s.workerDB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM artifact_groups
		WHERE owner_user_id = ? AND root_group_id = ? AND hidden_from_library_at IS NOT NULL
		  AND (relative_path = '' OR relative_path = ? OR substr(?, 1, length(relative_path) + 1) = relative_path || '/')`,
		owner, rootGroupID, relPath, relPath).Scan(&count)
	return err == nil && count > 0
}

func (s *Store) syncArtifactFamily(ctx context.Context, q *gendb.Queries, owner, familyID string) error {
	var rootGroupID string
	err := s.workerDB.QueryRowContext(ctx, `SELECT root_group_id FROM artifact_families WHERE id = ?`, familyID).Scan(&rootGroupID)
	if errors.Is(err, sql.ErrNoRows) {
		// Delete any search_docs under this family.
		return s.deleteDocsByParent(ctx, leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT, familyID)
	}
	if err != nil {
		return err
	}
	rows, err := s.workerDB.QueryContext(ctx, `SELECT id FROM artifact_revisions WHERE artifact_id = ?`, familyID)
	if err != nil {
		return err
	}
	var revIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		revIDs = append(revIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	for _, revID := range revIDs {
		doc, _, exists, err := s.loadArtifactRevisionDoc(ctx, owner, revID)
		if err != nil {
			return err
		}
		if exists {
			if err := s.UpsertDocument(ctx, doc); err != nil {
				return err
			}
		}
	}
	if rootGroupID != "" {
		return s.recomputeArtifactGroupTreeFlags(ctx, q, owner, rootGroupID)
	}
	return nil
}

func (s *Store) lookupSearchDocParentID(ctx context.Context, domain leapmuxv1.SearchDocDomain, sourceID string) string {
	s.mu.RLock()
	r := s.reader
	s.mu.RUnlock()
	if r == nil {
		return ""
	}
	var parentID string
	_ = r.QueryRowContext(ctx, `SELECT parent_id FROM search_docs WHERE source_id = ? AND domain = ?`, sourceID, int(domain)).Scan(&parentID)
	return parentID
}

func (s *Store) syncArtifactGroup(ctx context.Context, q *gendb.Queries, owner, groupID string) error {
	var rootGroupID string
	err := s.workerDB.QueryRowContext(ctx, `SELECT root_group_id FROM artifact_groups WHERE owner_user_id = ? AND id = ?`, owner, groupID).Scan(&rootGroupID)
	if errors.Is(err, sql.ErrNoRows) {
		prevRootGroupID := s.lookupSearchDocParentID(ctx, leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP, groupID)
		if err := s.DeleteDocumentBySourceID(ctx, groupID); err != nil {
			return err
		}
		if prevRootGroupID != "" && prevRootGroupID != groupID {
			return s.recomputeArtifactGroupTreeFlags(ctx, q, owner, prevRootGroupID)
		}
		return nil
	}
	if err != nil {
		return err
	}
	return s.recomputeArtifactGroupTreeFlags(ctx, q, owner, rootGroupID)
}

func (s *Store) recomputeArtifactGroupTreeFlags(ctx context.Context, q *gendb.Queries, owner, rootGroupID string) error {
	// Re-index every group in the root group tree (covers ancestors + descendants).
	rows, err := s.workerDB.QueryContext(ctx, `
		SELECT id FROM artifact_groups WHERE owner_user_id = ? AND root_group_id = ?`, owner, rootGroupID)
	if err != nil {
		return err
	}
	var grpIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		grpIDs = append(grpIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	for _, gid := range grpIDs {
		doc, exists, err := s.loadArtifactGroupDoc(ctx, q, owner, gid)
		if err != nil {
			return err
		}
		if exists {
			if err := s.UpsertDocument(ctx, doc); err != nil {
				return err
			}
		}
	}
	// Also refresh member families' revisions (their hidden flag depends on ancestor groups).
	revRows, err := s.workerDB.QueryContext(ctx, `
		SELECT r.id FROM artifact_revisions r
		JOIN artifact_families f ON f.id = r.artifact_id
		WHERE f.owner_user_id = ? AND f.root_group_id = ?`, owner, rootGroupID)
	if err != nil {
		return err
	}
	var revIDs []string
	for revRows.Next() {
		var id string
		if err := revRows.Scan(&id); err != nil {
			_ = revRows.Close()
			return err
		}
		revIDs = append(revIDs, id)
	}
	if err := revRows.Err(); err != nil {
		_ = revRows.Close()
		return err
	}
	_ = revRows.Close()
	for _, revID := range revIDs {
		doc, _, exists, err := s.loadArtifactRevisionDoc(ctx, owner, revID)
		if err != nil {
			return err
		}
		if exists {
			if err := s.UpsertDocument(ctx, doc); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) syncAgentMetadata(ctx context.Context, q *gendb.Queries, owner, agentID string) error {
	// Collect this agent, its failover predecessor chain (walking replaces_agent_id
	// backward and replaced_by_agent_id reverse-links when a successor was deleted,
	// up to 16 hops), and all virtual descendant agents under each root.
	seenAgents := map[string]struct{}{agentID: {}}
	rootChain := []string{agentID}
	queue := []string{agentID}
	for hops := 0; hops < 16 && len(queue) > 0; hops++ {
		var nextQueue []string
		for _, curr := range queue {
			var replacesID sql.NullString
			err := s.workerDB.QueryRowContext(ctx, `SELECT replaces_agent_id FROM agents WHERE id = ?`, curr).Scan(&replacesID)
			if err == nil && replacesID.Valid && replacesID.String != "" {
				prevID := replacesID.String
				if _, dup := seenAgents[prevID]; !dup {
					seenAgents[prevID] = struct{}{}
					rootChain = append(rootChain, prevID)
					nextQueue = append(nextQueue, prevID)
				}
			}
			// When curr was deleted (sql.ErrNoRows) or when predecessors link to curr via
			// replaced_by_agent_id, discover those predecessors so their FlagClosed updates.
			if errors.Is(err, sql.ErrNoRows) || (err == nil && (!replacesID.Valid || replacesID.String == "")) {
				prevRows, prevErr := s.workerDB.QueryContext(ctx, `SELECT id FROM agents WHERE replaced_by_agent_id = ?`, curr)
				if prevErr == nil {
					for prevRows.Next() {
						var prevID string
						if prevRows.Scan(&prevID) == nil && prevID != "" {
							if _, dup := seenAgents[prevID]; !dup {
								seenAgents[prevID] = struct{}{}
								rootChain = append(rootChain, prevID)
								nextQueue = append(nextQueue, prevID)
							}
						}
					}
					_ = prevRows.Err()
					_ = prevRows.Close()
				}
			}
		}
		queue = nextQueue
	}

	agentIDs := make([]string, 0, len(rootChain))
	agentIDs = append(agentIDs, rootChain...)
	for _, rootID := range rootChain {
		descRows, err := s.workerDB.QueryContext(ctx, `
			WITH RECURSIVE tree(id) AS (
				SELECT id FROM agents WHERE parent_agent_id = ?
				UNION ALL
				SELECT a.id FROM agents a JOIN tree t ON a.parent_agent_id = t.id
			)
			SELECT id FROM tree`, rootID)
		if err == nil {
			for descRows.Next() {
				var id string
				if descRows.Scan(&id) == nil {
					if _, dup := seenAgents[id]; !dup {
						seenAgents[id] = struct{}{}
						agentIDs = append(agentIDs, id)
					}
				}
			}
			_ = descRows.Err()
			_ = descRows.Close()
		}
	}

	for _, aid := range agentIDs {
		meta, exists, err := s.resolveRootAgentMeta(ctx, aid)
		if err != nil {
			return err
		}
		if !exists {
			_ = s.deleteDocsByParent(ctx, leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT, aid)
			continue
		}
		if err := s.updateAgentMessageDocs(ctx, aid, meta); err != nil {
			return err
		}
	}

	// Update archived flags on artifact_revisions authored by this agent and collect affected root groups.
	rootGroups := make(map[string]struct{})
	revRows, err := s.workerDB.QueryContext(ctx, `
		SELECT r.id, f.root_group_id
		FROM artifact_revisions r
		JOIN artifact_families f ON f.id = r.artifact_id
		WHERE f.owner_user_id = ? AND r.author_agent_id = ?`, owner, agentID)
	if err == nil {
		var revIDs []string
		for revRows.Next() {
			var rid, rgid string
			if revRows.Scan(&rid, &rgid) == nil {
				revIDs = append(revIDs, rid)
				if rgid != "" {
					rootGroups[rgid] = struct{}{}
				}
			}
		}
		_ = revRows.Err()
		_ = revRows.Close()
		for _, rid := range revIDs {
			if doc, _, ok, loadErr := s.loadArtifactRevisionDoc(ctx, owner, rid); loadErr == nil && ok {
				_ = s.UpsertDocument(ctx, doc)
			}
		}
	}

	grpRows, err := s.workerDB.QueryContext(ctx, `
		SELECT DISTINCT root_group_id FROM artifact_groups
		WHERE owner_user_id = ? AND author_agent_id = ?`, owner, agentID)
	if err == nil {
		for grpRows.Next() {
			var rgid string
			if grpRows.Scan(&rgid) == nil && rgid != "" {
				rootGroups[rgid] = struct{}{}
			}
		}
		_ = grpRows.Err()
		_ = grpRows.Close()
	}
	for rgid := range rootGroups {
		if err := s.recomputeArtifactGroupTreeFlags(ctx, q, owner, rgid); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) syncTerminalMetadata(ctx context.Context, q *gendb.Queries, owner, terminalID string) error {
	rootGroups := make(map[string]struct{})
	revRows, err := s.workerDB.QueryContext(ctx, `
		SELECT r.id, f.root_group_id
		FROM artifact_revisions r
		JOIN artifact_families f ON f.id = r.artifact_id
		WHERE f.owner_user_id = ? AND r.author_terminal_id = ?`, owner, terminalID)
	if err == nil {
		var revIDs []string
		for revRows.Next() {
			var rid, rgid string
			if revRows.Scan(&rid, &rgid) == nil {
				revIDs = append(revIDs, rid)
				if rgid != "" {
					rootGroups[rgid] = struct{}{}
				}
			}
		}
		_ = revRows.Err()
		_ = revRows.Close()
		for _, rid := range revIDs {
			if doc, _, ok, loadErr := s.loadArtifactRevisionDoc(ctx, owner, rid); loadErr == nil && ok {
				_ = s.UpsertDocument(ctx, doc)
			}
		}
	}
	grpRows, err := s.workerDB.QueryContext(ctx, `
		SELECT DISTINCT root_group_id FROM artifact_groups
		WHERE owner_user_id = ? AND author_terminal_id = ?`, owner, terminalID)
	if err == nil {
		for grpRows.Next() {
			var rgid string
			if grpRows.Scan(&rgid) == nil && rgid != "" {
				rootGroups[rgid] = struct{}{}
			}
		}
		_ = grpRows.Err()
		_ = grpRows.Close()
	}
	for rgid := range rootGroups {
		if err := s.recomputeArtifactGroupTreeFlags(ctx, q, owner, rgid); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) updateAgentMessageDocs(ctx context.Context, agentID string, meta rootAgentMeta) error {
	s.mu.RLock()
	r := s.reader
	s.mu.RUnlock()
	if r == nil {
		return nil
	}
	rows, err := r.QueryContext(ctx, `SELECT source_id FROM search_docs WHERE parent_id = ? AND domain = ?`,
		agentID, int(leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT))
	if err != nil {
		return err
	}
	var msgIDs []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			msgIDs = append(msgIDs, id)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	// Re-upsert so title tokens in search_fts, workspace_id, and archived/closed flags all stay exact.
	for _, msgID := range msgIDs {
		doc, exists, err := s.loadMessageDoc(ctx, msgID)
		if err != nil {
			return err
		}
		if exists {
			if err := s.UpsertDocument(ctx, doc); err != nil {
				return err
			}
		} else {
			_ = s.DeleteDocumentBySourceID(ctx, msgID)
		}
	}
	_ = meta
	return nil
}

func (s *Store) deleteDocsByParent(ctx context.Context, domain leapmuxv1.SearchDocDomain, parentID string) error {
	s.mu.RLock()
	r := s.reader
	s.mu.RUnlock()
	if r == nil {
		return nil
	}
	rows, err := r.QueryContext(ctx, `SELECT source_id FROM search_docs WHERE parent_id = ? AND domain = ?`, parentID, int(domain))
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	for _, id := range ids {
		if err := s.DeleteDocumentBySourceID(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func parseSQLiteTimeMs(raw string) int64 {
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.000Z",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}
