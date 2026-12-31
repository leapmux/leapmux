package docindex

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	gendb "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/search/analyze"
	"github.com/leapmux/leapmux/util/pathutil"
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
	RootGroupID   string
	ArtifactKind  leapmuxv1.ArtifactKind
	AuthorAgentID string
	WorkingDir    string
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
			// Delay the next backfill step by 3x elapsed time (~25% duty cycle)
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
	return s.upsertDocumentsLocked(ctx, w, []DocInput{doc}, nil)
}

func (s *Store) upsertDocumentsBatch(ctx context.Context, docs []DocInput) error {
	if len(docs) == 0 {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.RLock()
	w := s.writer
	s.mu.RUnlock()
	if w == nil {
		return nil
	}
	return s.upsertDocumentsLocked(ctx, w, docs, nil)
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
	if err := s.upsertDocumentsLocked(ctx, w, docs, metaUpdates); err != nil {
		return err
	}
	if len(docs) > 0 {
		return s.enforceDocQuotaLocked(ctx, w, s.quotaBytes())
	}
	return nil
}

func (s *Store) upsertDocumentsLocked(ctx context.Context, w *sql.DB, docs []DocInput, metaUpdates map[string]string) error {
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
		INSERT INTO search_docs (domain, source_id, parent_id, workspace_id, provider, flags, source_version, created_at_ms, updated_at_ms, token_len, artifact_kind, author_agent_id, working_dir)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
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
	upsertDomVocabFreq, err := tx.PrepareContext(ctx, `
		INSERT INTO search_vocab_domain_freq (term_id, domain, doc_freq)
		VALUES (?, ?, ?)
		ON CONFLICT(term_id, domain) DO UPDATE SET doc_freq = doc_freq + excluded.doc_freq`)
	if err != nil {
		return err
	}
	defer func() { _ = upsertDomVocabFreq.Close() }()
	insDocTerm, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO search_doc_terms (doc_id, term_id) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = insDocTerm.Close() }()
	upsertFamilyGrp, err := tx.PrepareContext(ctx, `
		INSERT INTO search_artifact_family_groups (family_id, root_group_id) VALUES (?, ?)
		ON CONFLICT(family_id) DO UPDATE SET root_group_id = excluded.root_group_id`)
	if err != nil {
		return err
	}
	defer func() { _ = upsertFamilyGrp.Close() }()
	delFamilyGrp, err := tx.PrepareContext(ctx, `DELETE FROM search_artifact_family_groups WHERE family_id = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = delFamilyGrp.Close() }()

	type domainDelta struct {
		docs   int64
		tokens int64
	}
	type domainTermKey struct {
		domain int
		termID int64
	}
	domainDeltas := make(map[int]domainDelta, 4)
	vocabIDs := make(map[string]int64, 256)
	freqDeltas := make(map[int64]int, 256)
	domFreqDeltas := make(map[domainTermKey]int, 256)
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
		for key, delta := range domFreqDeltas {
			if delta == 0 {
				continue
			}
			if _, err := upsertDomVocabFreq.ExecContext(ctx, key.termID, key.domain, delta); err != nil {
				return err
			}
		}
		clear(domFreqDeltas)
		return nil
	}

	for _, doc := range docs {
		titleToks := analyze.Tokenize(doc.Title)
		pathToks := analyze.Tokenize(doc.Path)
		identToks := analyze.Tokenize(doc.Identifier)
		bodyToks := analyze.Tokenize(doc.Body)
		auxToks := analyze.Tokenize(doc.Auxiliary)

		titleTok := strings.Join(titleToks, " ")
		pathTok := strings.Join(pathToks, " ")
		identTok := strings.Join(identToks, " ")
		bodyTok := strings.Join(bodyToks, " ")
		auxTok := strings.Join(auxToks, " ")
		tokenLen := len(titleToks) + len(pathToks) + len(identToks) + len(bodyToks) + len(auxToks)

		seenTok := make(map[string]struct{}, tokenLen)
		allToks := make([]string, 0, tokenLen)
		for _, fieldToks := range [][]string{titleToks, pathToks, identToks, bodyToks, auxToks} {
			for _, tok := range fieldToks {
				if len(tok) == 0 || len(tok) > 128 {
					continue
				}
				if _, dup := seenTok[tok]; dup {
					continue
				}
				seenTok[tok] = struct{}{}
				allToks = append(allToks, tok)
			}
		}
		slices.Sort(allToks)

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

		canonWD := doc.WorkingDir
		if canonWD != "" {
			canonWD = pathutil.Canonicalize(canonWD)
		}
		res, err := insDoc.ExecContext(ctx,
			int(doc.Domain), doc.SourceID, doc.ParentID, doc.WorkspaceID, int(doc.Provider),
			doc.Flags, doc.SourceVersion, doc.CreatedAtMs, doc.UpdatedAtMs, tokenLen,
			int(doc.ArtifactKind), doc.AuthorAgentID, canonWD)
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
		d := domainDeltas[int(doc.Domain)]
		d.docs++
		d.tokens += int64(tokenLen)
		domainDeltas[int(doc.Domain)] = d

		if doc.Domain == leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT && doc.ParentID != "" {
			if doc.RootGroupID != "" {
				if _, err := upsertFamilyGrp.ExecContext(ctx, doc.ParentID, doc.RootGroupID); err != nil {
					return err
				}
			} else {
				if _, err := delFamilyGrp.ExecContext(ctx, doc.ParentID); err != nil {
					return err
				}
			}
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
			domFreqDeltas[domainTermKey{domain: int(doc.Domain), termID: termID}]++
			if _, err := insDocTerm.ExecContext(ctx, docID, termID); err != nil {
				return err
			}
		}
	}
	if err := flushFreqDeltas(); err != nil {
		return err
	}
	for dom, delta := range domainDeltas {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO search_domain_stats(domain, doc_count, total_token_len)
			VALUES (?, ?, ?)
			ON CONFLICT(domain) DO UPDATE SET
				doc_count = doc_count + excluded.doc_count,
				total_token_len = total_token_len + excluded.total_token_len`,
			dom, delta.docs, delta.tokens); err != nil {
			return err
		}
	}
	return nil
}

// DeleteDocumentBySourceID deletes one indexed document, decrements vocab
// doc_freq (deleting 0-freq terms from search_vocab and search_vocab_tri), and
// durably marks physical_scrub_pending="1".
func (s *Store) DeleteDocumentBySourceID(ctx context.Context, sourceID string) error {
	return s.deleteDocumentsBySourceIDs(ctx, []string{sourceID})
}

func (s *Store) deleteDocumentsBySourceIDs(ctx context.Context, sourceIDs []string) error {
	if len(sourceIDs) == 0 {
		return nil
	}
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

	var docIDs []int64
	for start := 0; start < len(sourceIDs); start += 500 {
		end := min(start+500, len(sourceIDs))
		chunk := sourceIDs[start:end]
		ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, sid := range chunk {
			args[i] = sid
		}
		rows, err := tx.QueryContext(ctx, `SELECT doc_id FROM search_docs WHERE source_id IN (`+ph+`)`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			docIDs = append(docIDs, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
	}
	if len(docIDs) == 0 {
		return nil
	}
	if err := deleteDocsByIDsTx(ctx, tx, docIDs); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.vocabCache.Clear()
	return nil
}

func deleteDocByIDTx(ctx context.Context, tx *sql.Tx, docID int64) error {
	return deleteDocsByIDsTx(ctx, tx, []int64{docID})
}

func deleteDocsByIDsTx(ctx context.Context, tx *sql.Tx, docIDs []int64) error {
	if len(docIDs) == 0 {
		return nil
	}
	type domainDelta struct {
		docs   int64
		tokens int64
	}
	type domainTermKey struct {
		domain int
		termID int64
	}
	domainDeltas := make(map[int]domainDelta, 4)
	termDecs := make(map[int64]int, 64)
	domTermDecs := make(map[domainTermKey]int, 64)

	for start := 0; start < len(docIDs); start += 500 {
		end := min(start+500, len(docIDs))
		chunk := docIDs[start:end]
		ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}

		dRows, err := tx.QueryContext(ctx, `SELECT domain, token_len FROM search_docs WHERE doc_id IN (`+ph+`)`, args...)
		if err != nil {
			return err
		}
		for dRows.Next() {
			var dom int
			var tokLen int64
			if err := dRows.Scan(&dom, &tokLen); err != nil {
				_ = dRows.Close()
				return err
			}
			d := domainDeltas[dom]
			d.docs++
			d.tokens += tokLen
			domainDeltas[dom] = d
		}
		if err := dRows.Err(); err != nil {
			_ = dRows.Close()
			return err
		}
		_ = dRows.Close()

		tRows, err := tx.QueryContext(ctx, `
			SELECT d.domain, dt.term_id, COUNT(*)
			FROM search_doc_terms dt
			JOIN search_docs d ON d.doc_id = dt.doc_id
			WHERE dt.doc_id IN (`+ph+`)
			GROUP BY d.domain, dt.term_id`, args...)
		if err != nil {
			return err
		}
		for tRows.Next() {
			var dom int
			var termID int64
			var cnt int
			if err := tRows.Scan(&dom, &termID, &cnt); err != nil {
				_ = tRows.Close()
				return err
			}
			termDecs[termID] += cnt
			domTermDecs[domainTermKey{domain: dom, termID: termID}] += cnt
		}
		if err := tRows.Err(); err != nil {
			_ = tRows.Close()
			return err
		}
		_ = tRows.Close()

		if _, err := tx.ExecContext(ctx, `DELETE FROM search_fts WHERE rowid IN (`+ph+`)`, args...); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM search_docs WHERE doc_id IN (`+ph+`)`, args...); err != nil {
			return err
		}
	}

	if len(domTermDecs) > 0 {
		type domDecGroup struct {
			domain int
			dec    int
		}
		byDomDec := make(map[domDecGroup][]int64)
		byDom := make(map[int][]int64)
		for key, dec := range domTermDecs {
			g := domDecGroup{domain: key.domain, dec: dec}
			byDomDec[g] = append(byDomDec[g], key.termID)
			byDom[key.domain] = append(byDom[key.domain], key.termID)
		}
		for g, tids := range byDomDec {
			for start := 0; start < len(tids); start += 500 {
				end := min(start+500, len(tids))
				chunk := tids[start:end]
				ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
				args := make([]any, 0, len(chunk)+2)
				args = append(args, g.dec, g.domain)
				for _, tid := range chunk {
					args = append(args, tid)
				}
				if _, err := tx.ExecContext(ctx, `UPDATE search_vocab_domain_freq SET doc_freq = doc_freq - ? WHERE domain = ? AND term_id IN (`+ph+`)`, args...); err != nil {
					return err
				}
			}
		}
		for dom, tids := range byDom {
			for start := 0; start < len(tids); start += 500 {
				end := min(start+500, len(tids))
				chunk := tids[start:end]
				ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
				args := make([]any, 0, len(chunk)+1)
				args = append(args, dom)
				for _, tid := range chunk {
					args = append(args, tid)
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM search_vocab_domain_freq WHERE doc_freq <= 0 AND domain = ? AND term_id IN (`+ph+`)`, args...); err != nil {
					return err
				}
			}
		}
	}

	if len(termDecs) > 0 {
		byDec := make(map[int][]int64)
		allTermIDs := make([]int64, 0, len(termDecs))
		for tid, dec := range termDecs {
			byDec[dec] = append(byDec[dec], tid)
			allTermIDs = append(allTermIDs, tid)
		}
		for dec, tids := range byDec {
			for start := 0; start < len(tids); start += 500 {
				end := min(start+500, len(tids))
				chunk := tids[start:end]
				ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
				args := make([]any, 0, len(chunk)+1)
				args = append(args, dec)
				for _, tid := range chunk {
					args = append(args, tid)
				}
				if _, err := tx.ExecContext(ctx, `UPDATE search_vocab SET doc_freq = doc_freq - ? WHERE term_id IN (`+ph+`)`, args...); err != nil {
					return err
				}
			}
		}
		for start := 0; start < len(allTermIDs); start += 500 {
			end := min(start+500, len(allTermIDs))
			chunk := allTermIDs[start:end]
			ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
			args := make([]any, len(chunk))
			for i, tid := range chunk {
				args[i] = tid
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM search_vocab WHERE doc_freq <= 0 AND term_id IN (`+ph+`)`, args...); err != nil {
				return err
			}
		}
	}

	for dom, delta := range domainDeltas {
		if _, err := tx.ExecContext(ctx, `
			UPDATE search_domain_stats
			SET doc_count = MAX(0, doc_count - ?),
			    total_token_len = MAX(0, total_token_len - ?)
			WHERE domain = ?`, delta.docs, delta.tokens, dom); err != nil {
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
	pausedCursor := s.pausedScannedUpToTicket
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
		n, err := s.drainDirtyBatch(ctx, q, owner, false, batch)
		if err == nil && n > 0 {
			err = s.enforceDocQuotaIfNeeded(ctx)
		}
		return n, err
	}

	processed := 0
	lastTicket := pausedCursor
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
		s.mu.Lock()
		if s.paused && lastTicket > s.pausedScannedUpToTicket {
			s.pausedScannedUpToTicket = lastTicket
		}
		s.mu.Unlock()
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

func (s *Store) rowExistsInWorkerDB(ctx context.Context, querySQL string, args ...any) (bool, error) {
	var exists int
	if err := s.workerDB.QueryRowContext(ctx, querySQL, args...).Scan(&exists); err != nil {
		return false, err
	}
	return exists != 0, nil
}

func (s *Store) deleteHandledDirtyTickets(ctx context.Context, handled []gendb.DeleteSearchDirtyIfTicketMatchesParams) error {
	if len(handled) == 0 {
		return nil
	}
	tx, err := s.workerDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	txq := gendb.New(tx)
	for _, p := range handled {
		if err := txq.DeleteSearchDirtyIfTicketMatches(ctx, p); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) drainDirtyBatch(ctx context.Context, q *gendb.Queries, owner string, paused bool, batch []gendb.SearchDirty) (int, error) {
	if len(batch) == 0 {
		return 0, nil
	}

	var (
		pendingUpserts []DocInput
		pendingDeletes []string
		pendingGroups  = make(map[string]struct{})
		handledTickets []gendb.DeleteSearchDirtyIfTicketMatchesParams
		agentCache     = make(map[string]cachedAgentMeta)
		artCache       = newArtifactLoadCache()
	)

	flushAccumulated := func() error {
		if len(pendingDeletes) > 0 {
			if err := s.deleteDocumentsBySourceIDs(ctx, pendingDeletes); err != nil {
				return err
			}
			pendingDeletes = pendingDeletes[:0]
		}
		if len(pendingUpserts) > 0 {
			if err := s.upsertDocumentsBatch(ctx, pendingUpserts); err != nil {
				return err
			}
			pendingUpserts = pendingUpserts[:0]
		}
		if !paused && len(pendingGroups) > 0 {
			for rgid := range pendingGroups {
				if err := s.recomputeArtifactGroupTreeFlags(ctx, q, owner, rgid); err != nil {
					return err
				}
			}
			clear(pendingGroups)
		}
		return nil
	}

	for _, item := range batch {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		markHandled := func() {
			handledTickets = append(handledTickets, gendb.DeleteSearchDirtyIfTicketMatchesParams{
				Kind:     item.Kind,
				SourceID: item.SourceID,
				Ticket:   item.Ticket,
			})
		}

		switch item.Kind {
		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_MESSAGE:
			if paused {
				exists, err := s.rowExistsInWorkerDB(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id = ?)`, item.SourceID)
				if err != nil {
					return 0, err
				}
				if !exists {
					pendingDeletes = append(pendingDeletes, item.SourceID)
					markHandled()
				}
				continue
			}
			doc, exists, err := s.loadMessageDocWithCache(ctx, item.SourceID, agentCache)
			if err != nil {
				return 0, err
			}
			if !exists {
				pendingDeletes = append(pendingDeletes, item.SourceID)
			} else {
				pendingUpserts = append(pendingUpserts, doc)
			}
			markHandled()

		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_REVISION:
			if paused {
				exists, err := s.rowExistsInWorkerDB(ctx, `
					SELECT EXISTS(
						SELECT 1 FROM artifact_revisions r
						JOIN artifact_families f ON f.id = r.artifact_id
						WHERE r.id = ? AND f.owner_user_id = ?
					)`, item.SourceID, owner)
				if err != nil {
					return 0, err
				}
				if !exists {
					pendingDeletes = append(pendingDeletes, item.SourceID)
					markHandled()
				}
				continue
			}
			doc, rootGroupID, exists, err := s.loadArtifactRevisionDocWithCache(ctx, owner, item.SourceID, artCache)
			if err != nil {
				return 0, err
			}
			if !exists {
				if rootGroupID == "" {
					if familyID := s.lookupSearchDocParentID(ctx, leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT, item.SourceID); familyID != "" {
						_ = s.workerDB.QueryRowContext(ctx,
							`SELECT root_group_id FROM artifact_families WHERE owner_user_id = ? AND id = ?`,
							owner, familyID).Scan(&rootGroupID)
						if rootGroupID == "" {
							rootGroupID = s.lookupArtifactFamilyRootGroup(ctx, familyID)
						}
					}
				}
				pendingDeletes = append(pendingDeletes, item.SourceID)
				if rootGroupID != "" {
					pendingGroups[rootGroupID] = struct{}{}
				}
			} else {
				pendingUpserts = append(pendingUpserts, doc)
				if rootGroupID != "" {
					pendingGroups[rootGroupID] = struct{}{}
				}
			}
			markHandled()

		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_FAMILY:
			if paused {
				exists, err := s.rowExistsInWorkerDB(ctx, `SELECT EXISTS(SELECT 1 FROM artifact_families WHERE id = ?)`, item.SourceID)
				if err != nil {
					return 0, err
				}
				if exists {
					continue
				}
				if err := flushAccumulated(); err != nil {
					return 0, err
				}
				if err := s.deleteDocsByParent(ctx, leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT, item.SourceID); err != nil {
					return 0, err
				}
				s.deleteArtifactFamilyRootGroup(ctx, item.SourceID)
				markHandled()
				continue
			}
			if err := flushAccumulated(); err != nil {
				return 0, err
			}
			if err := s.syncArtifactFamily(ctx, q, owner, item.SourceID); err != nil {
				return 0, err
			}
			markHandled()

		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_ARTIFACT_GROUP:
			if paused {
				exists, err := s.rowExistsInWorkerDB(ctx, `SELECT EXISTS(SELECT 1 FROM artifact_groups WHERE id = ?)`, item.SourceID)
				if err != nil {
					return 0, err
				}
				if exists {
					continue
				}
				pendingDeletes = append(pendingDeletes, item.SourceID)
				markHandled()
				continue
			}
			if err := flushAccumulated(); err != nil {
				return 0, err
			}
			if err := s.syncArtifactGroup(ctx, q, owner, item.SourceID); err != nil {
				return 0, err
			}
			markHandled()

		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_AGENT:
			if paused {
				exists, err := s.rowExistsInWorkerDB(ctx, `SELECT EXISTS(SELECT 1 FROM agents WHERE id = ?)`, item.SourceID)
				if err != nil {
					return 0, err
				}
				if exists {
					continue
				}
				if err := flushAccumulated(); err != nil {
					return 0, err
				}
				if err := s.deleteDocsByParent(ctx, leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT, item.SourceID); err != nil {
					return 0, err
				}
				markHandled()
				continue
			}
			if err := flushAccumulated(); err != nil {
				return 0, err
			}
			if err := s.syncAgentMetadata(ctx, q, owner, item.SourceID); err != nil {
				return 0, err
			}
			markHandled()

		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_TERMINAL:
			if paused {
				exists, err := s.rowExistsInWorkerDB(ctx, `SELECT EXISTS(SELECT 1 FROM terminals WHERE id = ?)`, item.SourceID)
				if err != nil {
					return 0, err
				}
				if exists {
					continue
				}
				markHandled()
				continue
			}
			if err := flushAccumulated(); err != nil {
				return 0, err
			}
			if err := s.syncTerminalMetadata(ctx, q, owner, item.SourceID); err != nil {
				return 0, err
			}
			markHandled()

		case leapmuxv1.SearchDirtyKind_SEARCH_DIRTY_KIND_UNSPECIFIED:
			markHandled()
		default:
			markHandled()
		}
	}

	if err := flushAccumulated(); err != nil {
		return 0, err
	}
	if err := s.deleteHandledDirtyTickets(ctx, handledTickets); err != nil {
		return 0, err
	}
	return len(handledTickets), nil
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

type artifactLoadCache struct {
	authorArchived map[string]bool
	ancestorHidden map[string]bool
}

func newArtifactLoadCache() *artifactLoadCache {
	return &artifactLoadCache{
		authorArchived: make(map[string]bool),
		ancestorHidden: make(map[string]bool),
	}
}

func runBackfillStage[Row any, Cursor any](
	ctx context.Context,
	s *Store,
	r *sql.DB,
	doneKey, cursorKey string,
	isValidCursor func(Cursor) bool,
	queryBatch func(hasCursor bool, cur Cursor) ([]Row, error),
	rowID func(Row) string,
	rowCursor func(Row) Cursor,
	buildDocs func(scanned []Row, existing map[string]struct{}) ([]DocInput, error),
	extraDoneMeta map[string]string,
) (moreWork bool, err error) {
	if readMeta(ctx, r, doneKey) == "1" {
		return false, nil
	}
	var cur Cursor
	hasCursor := false
	if raw := readMeta(ctx, r, cursorKey); raw != "" {
		if json.Unmarshal([]byte(raw), &cur) == nil && isValidCursor(cur) {
			hasCursor = true
		}
	}
	scanned, err := queryBatch(hasCursor, cur)
	if err != nil {
		return false, err
	}
	scannedIDs := make([]string, len(scanned))
	for i, row := range scanned {
		scannedIDs[i] = rowID(row)
	}
	existing, err := s.existingSourceIDs(ctx, r, scannedIDs)
	if err != nil {
		return false, err
	}
	batchDocs, err := buildDocs(scanned, existing)
	if err != nil {
		return false, err
	}
	metaUpdates := map[string]string{}
	if len(scanned) > 0 {
		if encoded, err := json.Marshal(rowCursor(scanned[len(scanned)-1])); err == nil {
			metaUpdates[cursorKey] = string(encoded)
		}
	}
	if len(scanned) < backfillBatchSize {
		metaUpdates[doneKey] = "1"
		maps.Copy(metaUpdates, extraDoneMeta)
	}
	if err := s.upsertBackfillBatch(ctx, batchDocs, metaUpdates); err != nil {
		return false, err
	}
	return len(scanned) >= backfillBatchSize, nil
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
	more, err := runBackfillStage(
		ctx, s, r,
		"backfill_msg_done", "backfill_msg_cursor",
		func(c msgBackfillCursor) bool { return c.ID != "" },
		func(hasCursor bool, cur msgBackfillCursor) ([]rawMessageRow, error) {
			var (
				msgRows *sql.Rows
				qErr    error
			)
			if !hasCursor {
				msgRows, qErr = s.workerDB.QueryContext(ctx, `
					SELECT id, CAST(created_at AS TEXT), seq,
					       agent_id, agent_session_id, source, content, content_compression,
					       supplemental_content, supplemental_content_compression, supplemental_revision,
					       completion
					FROM messages
					ORDER BY created_at DESC, seq DESC, id DESC
					LIMIT ?`, backfillBatchSize)
			} else {
				msgRows, qErr = s.workerDB.QueryContext(ctx, `
					SELECT id, CAST(created_at AS TEXT), seq,
					       agent_id, agent_session_id, source, content, content_compression,
					       supplemental_content, supplemental_content_compression, supplemental_revision,
					       completion
					FROM messages
					WHERE (created_at < ?)
					   OR (created_at = ? AND seq < ?)
					   OR (created_at = ? AND seq = ? AND id < ?)
					ORDER BY created_at DESC, seq DESC, id DESC
					LIMIT ?`, cur.CreatedAt, cur.CreatedAt, cur.Seq, cur.CreatedAt, cur.Seq, cur.ID, backfillBatchSize)
			}
			if qErr != nil {
				return nil, qErr
			}
			defer func() { _ = msgRows.Close() }()
			var scanned []rawMessageRow
			for msgRows.Next() {
				var row rawMessageRow
				if err := msgRows.Scan(
					&row.id, &row.createdAt, &row.seq,
					&row.agentID, &row.sessionID, &row.source, &row.rawContent, &row.contentComp,
					&row.rawSupp, &row.suppComp, &row.suppRev, &row.completionNull,
				); err != nil {
					return nil, err
				}
				scanned = append(scanned, row)
			}
			return scanned, msgRows.Err()
		},
		func(row rawMessageRow) string { return row.id },
		func(row rawMessageRow) msgBackfillCursor {
			return msgBackfillCursor{CreatedAt: row.createdAt, Seq: row.seq, ID: row.id}
		},
		func(scanned []rawMessageRow, existing map[string]struct{}) ([]DocInput, error) {
			agentCache := make(map[string]cachedAgentMeta)
			var batchDocs []DocInput
			for _, row := range scanned {
				if _, ok := existing[row.id]; ok {
					continue
				}
				doc, exists, err := s.buildMessageDoc(ctx, row, agentCache)
				if err != nil {
					return nil, err
				}
				if exists {
					batchDocs = append(batchDocs, doc)
				}
			}
			return batchDocs, nil
		},
		nil,
	)
	if err != nil || more {
		return false, err
	}

	// 2. Artifact revisions newest-first using keyset cursor (created_at, id).
	more, err = runBackfillStage(
		ctx, s, r,
		"backfill_rev_done", "backfill_rev_cursor",
		func(c timeIDBackfillCursor) bool { return c.ID != "" },
		func(hasCursor bool, cur timeIDBackfillCursor) ([]timeIDBackfillCursor, error) {
			var (
				revRows *sql.Rows
				qErr    error
			)
			if !hasCursor {
				revRows, qErr = s.workerDB.QueryContext(ctx, `
					SELECT r.id, CAST(r.created_at AS TEXT) FROM artifact_revisions r
					JOIN artifact_families f ON f.id = r.artifact_id
					WHERE f.owner_user_id = ?
					ORDER BY r.created_at DESC, r.id DESC
					LIMIT ?`, owner, backfillBatchSize)
			} else {
				revRows, qErr = s.workerDB.QueryContext(ctx, `
					SELECT r.id, CAST(r.created_at AS TEXT) FROM artifact_revisions r
					JOIN artifact_families f ON f.id = r.artifact_id
					WHERE f.owner_user_id = ?
					  AND ((r.created_at < ?) OR (r.created_at = ? AND r.id < ?))
					ORDER BY r.created_at DESC, r.id DESC
					LIMIT ?`, owner, cur.Timestamp, cur.Timestamp, cur.ID, backfillBatchSize)
			}
			if qErr != nil {
				return nil, qErr
			}
			defer func() { _ = revRows.Close() }()
			var scanned []timeIDBackfillCursor
			for revRows.Next() {
				var row timeIDBackfillCursor
				if err := revRows.Scan(&row.ID, &row.Timestamp); err != nil {
					return nil, err
				}
				scanned = append(scanned, row)
			}
			return scanned, revRows.Err()
		},
		func(row timeIDBackfillCursor) string { return row.ID },
		func(row timeIDBackfillCursor) timeIDBackfillCursor { return row },
		func(scanned []timeIDBackfillCursor, existing map[string]struct{}) ([]DocInput, error) {
			artCache := newArtifactLoadCache()
			var batchDocs []DocInput
			for _, row := range scanned {
				if _, ok := existing[row.ID]; ok {
					continue
				}
				doc, _, exists, err := s.loadArtifactRevisionDocWithCache(ctx, owner, row.ID, artCache)
				if err != nil {
					return nil, err
				}
				if exists {
					batchDocs = append(batchDocs, doc)
				}
			}
			return batchDocs, nil
		},
		nil,
	)
	if err != nil || more {
		return false, err
	}

	// 3. Artifact groups newest-first using keyset cursor (updated_at, id).
	grpAlreadyDone := readMeta(ctx, r, "backfill_grp_done") == "1"
	if !grpAlreadyDone {
		more, err = runBackfillStage(
			ctx, s, r,
			"backfill_grp_done", "backfill_grp_cursor",
			func(c timeIDBackfillCursor) bool { return c.ID != "" },
			func(hasCursor bool, cur timeIDBackfillCursor) ([]timeIDBackfillCursor, error) {
				var (
					grpRows *sql.Rows
					qErr    error
				)
				if !hasCursor {
					grpRows, qErr = s.workerDB.QueryContext(ctx, `
						SELECT id, CAST(updated_at AS TEXT) FROM artifact_groups
						WHERE owner_user_id = ?
						ORDER BY updated_at DESC, id DESC
						LIMIT ?`, owner, backfillBatchSize)
				} else {
					grpRows, qErr = s.workerDB.QueryContext(ctx, `
						SELECT id, CAST(updated_at AS TEXT) FROM artifact_groups
						WHERE owner_user_id = ?
						  AND ((updated_at < ?) OR (updated_at = ? AND id < ?))
						ORDER BY updated_at DESC, id DESC
						LIMIT ?`, owner, cur.Timestamp, cur.Timestamp, cur.ID, backfillBatchSize)
				}
				if qErr != nil {
					return nil, qErr
				}
				defer func() { _ = grpRows.Close() }()
				var scanned []timeIDBackfillCursor
				for grpRows.Next() {
					var row timeIDBackfillCursor
					if err := grpRows.Scan(&row.ID, &row.Timestamp); err != nil {
						return nil, err
					}
					scanned = append(scanned, row)
				}
				return scanned, grpRows.Err()
			},
			func(row timeIDBackfillCursor) string { return row.ID },
			func(row timeIDBackfillCursor) timeIDBackfillCursor { return row },
			func(scanned []timeIDBackfillCursor, existing map[string]struct{}) ([]DocInput, error) {
				q := gendb.New(s.workerDB)
				artCache := newArtifactLoadCache()
				var batchDocs []DocInput
				for _, row := range scanned {
					if _, ok := existing[row.ID]; ok {
						continue
					}
					doc, exists, err := s.loadArtifactGroupDocWithCache(ctx, q, owner, row.ID, artCache)
					if err != nil {
						return nil, err
					}
					if exists {
						batchDocs = append(batchDocs, doc)
					}
				}
				return batchDocs, nil
			},
			map[string]string{"backfill_complete": "1"},
		)
		if err != nil || more {
			return false, err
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

// RootAgentMeta holds the canonical root-agent and failover-chain metadata
// shared by document indexing and search verification.
type RootAgentMeta struct {
	RootID              string
	WorkspaceID         string
	Title               string
	Provider            leapmuxv1.AgentProvider
	Archived            bool
	Closed              bool
	IsHistoricalAttempt bool
	LiveAgentID         string
	AgentCreatedAt      string
}

type rootAgentMeta = RootAgentMeta

// AgentMetaCache caches resolved RootAgentMeta entries within one request or batch.
type AgentMetaCache map[string]cachedAgentMeta

// NewAgentMetaCache returns an empty per-request cache for ResolveRootAgentMeta.
func NewAgentMetaCache() AgentMetaCache {
	return make(AgentMetaCache)
}

// ResolveRootAgentMeta resolves parent-child and failover-replacement chains for
// agentID using workerDB, optionally caching results in cache.
func ResolveRootAgentMeta(ctx context.Context, workerDB *sql.DB, agentID string, cache AgentMetaCache) (RootAgentMeta, bool, error) {
	if cache != nil {
		if cached, hit := cache[agentID]; hit {
			return cached.meta, cached.exists, nil
		}
	}
	meta, ok, err := resolveRootAgentMetaFromDB(ctx, workerDB, agentID)
	if err != nil {
		return RootAgentMeta{}, false, err
	}
	if cache != nil {
		cache[agentID] = cachedAgentMeta{meta: meta, exists: ok}
	}
	return meta, ok, nil
}

func (s *Store) resolveRootAgentMeta(ctx context.Context, agentID string) (rootAgentMeta, bool, error) {
	return resolveRootAgentMetaFromDB(ctx, s.workerDB, agentID)
}

func resolveRootAgentMetaFromDB(ctx context.Context, workerDB *sql.DB, agentID string) (RootAgentMeta, bool, error) {
	if workerDB == nil {
		return RootAgentMeta{}, false, nil
	}
	curr := agentID
	var firstTitle string
	var firstProvider leapmuxv1.AgentProvider
	var firstCreatedAt string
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
			createdAt    string
		)
		err := workerDB.QueryRowContext(ctx, `
			SELECT parent_agent_id, workspace_id, title, plan_title, agent_provider, workspace_archived, closed_at, replaced_by_agent_id, created_at
			FROM agents WHERE id = ?`, curr).Scan(&parentID, &wsID, &title, &planTitle, &provider, &archived, &closedAt, &replacedByID, &createdAt)
		if errors.Is(err, sql.ErrNoRows) {
			return RootAgentMeta{}, false, nil
		}
		if err != nil {
			return RootAgentMeta{}, false, err
		}
		if depth == 0 {
			firstTitle = strings.TrimSpace(title)
			if planTitle != "" && firstTitle == "" {
				firstTitle = strings.TrimSpace(planTitle)
			}
			firstProvider = leapmuxv1.AgentProvider(provider)
			firstCreatedAt = createdAt
		}
		if !parentID.Valid || parentID.String == "" {
			effectiveTitle := firstTitle
			trimmedRootTitle := strings.TrimSpace(title)
			trimmedPlanTitle := strings.TrimSpace(planTitle)
			if effectiveTitle == "" {
				effectiveTitle = trimmedRootTitle
			} else if depth > 0 && trimmedRootTitle != "" && !strings.Contains(effectiveTitle, trimmedRootTitle) {
				effectiveTitle = strings.TrimSpace(trimmedRootTitle + " " + effectiveTitle)
			}
			if trimmedPlanTitle != "" && !strings.Contains(effectiveTitle, trimmedPlanTitle) {
				effectiveTitle = strings.TrimSpace(effectiveTitle + " " + trimmedPlanTitle)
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
					succErr := workerDB.QueryRowContext(ctx, `
						SELECT workspace_id, workspace_archived, closed_at, replaced_by_agent_id
						FROM agents WHERE id = ?`, nextID).Scan(&succWS, &succArch, &succClosedAt, &succReplacedBy)
					if errors.Is(succErr, sql.ErrNoRows) {
						effClosed = true
						liveID = ""
						break
					}
					if succErr != nil {
						return RootAgentMeta{}, false, succErr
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

			return RootAgentMeta{
				RootID:              curr,
				WorkspaceID:         effWS,
				Title:               effectiveTitle,
				Provider:            firstProvider,
				Archived:            effArchived,
				Closed:              effClosed,
				IsHistoricalAttempt: isHistorical,
				LiveAgentID:         liveID,
				AgentCreatedAt:      firstCreatedAt,
			}, true, nil
		}
		curr = parentID.String
	}
	return RootAgentMeta{}, false, nil
}

// DecodeMessageSearchParts decompresses a message row and runs Provider.SearchText.
func DecodeMessageSearchParts(
	registry *agent.Registry,
	rawContent []byte,
	contentComp leapmuxv1.ContentCompression,
	rawSupp []byte,
	suppComp leapmuxv1.ContentCompression,
	sessionID string,
	completion *leapmuxv1.MessageCompletion,
	prov leapmuxv1.AgentProvider,
	source leapmuxv1.MessageSource,
) ([]agent.SearchPart, bool) {
	decompressed, err := msgcodec.Decompress(rawContent, contentComp)
	if err != nil {
		return nil, false
	}
	var decompSupp []byte
	if len(rawSupp) > 0 {
		decompSupp, err = msgcodec.Decompress(rawSupp, suppComp)
		if err != nil {
			return nil, false
		}
	}
	msgContent, err := agent.DecodeMessageForSearch(decompressed, decompSupp, sessionID, completion)
	if err != nil {
		return nil, false
	}
	var plugin agent.Provider = agent.ProviderDefaults{}
	if registry != nil {
		if p := registry.Plugin(prov); p != nil {
			plugin = p
		}
	}
	parts := agent.SearchText(plugin, msgContent, source)
	if len(parts) == 0 {
		return nil, false
	}
	return parts, true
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

func (s *Store) loadMessageDocWithCache(ctx context.Context, messageID string, agentCache map[string]cachedAgentMeta) (DocInput, bool, error) {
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
	return s.buildMessageDoc(ctx, row, agentCache)
}

func (s *Store) resolveRootAgentMetaCached(ctx context.Context, agentID string, agentCache map[string]cachedAgentMeta) (rootAgentMeta, bool, error) {
	if agentCache != nil {
		if cached, hit := agentCache[agentID]; hit {
			return cached.meta, cached.exists, nil
		}
	}
	meta, ok, err := s.resolveRootAgentMeta(ctx, agentID)
	if err != nil {
		return rootAgentMeta{}, false, err
	}
	if agentCache != nil {
		agentCache[agentID] = cachedAgentMeta{meta: meta, exists: ok}
	}
	return meta, ok, nil
}

func (s *Store) buildMessageDoc(ctx context.Context, row rawMessageRow, agentCache map[string]cachedAgentMeta) (DocInput, bool, error) {
	meta, ok, err := s.resolveRootAgentMetaCached(ctx, row.agentID, agentCache)
	if err != nil {
		return DocInput{}, false, err
	}
	if !ok {
		return DocInput{}, false, nil
	}
	var completionPtr *leapmuxv1.MessageCompletion
	if row.completionNull.Valid {
		c := leapmuxv1.MessageCompletion(row.completionNull.Int32)
		completionPtr = &c
	}
	parts, ok := DecodeMessageSearchParts(
		s.registry,
		row.rawContent, leapmuxv1.ContentCompression(row.contentComp),
		row.rawSupp, leapmuxv1.ContentCompression(row.suppComp),
		row.sessionID, completionPtr,
		meta.Provider, leapmuxv1.MessageSource(row.source),
	)
	if !ok {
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
	if meta.Archived {
		flags |= FlagArchived
	}
	if meta.Closed {
		flags |= FlagClosed
	}
	if truncated {
		flags |= FlagTruncatedToolOutput
	}
	if meta.IsHistoricalAttempt {
		flags |= FlagHistoricalAttempt
	}
	tsMs := parseSQLiteTimeMs(row.createdAt)
	return DocInput{
		Domain:        leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
		SourceID:      row.id,
		ParentID:      row.agentID,
		WorkspaceID:   meta.WorkspaceID,
		Provider:      meta.Provider,
		Flags:         flags,
		SourceVersion: strconv.FormatInt(row.suppRev, 10),
		CreatedAtMs:   tsMs,
		UpdatedAtMs:   tsMs,
		Title:         meta.Title,
		Body:          strings.Join(bodyParts, "\n"),
		Auxiliary:     strings.Join(auxParts, "\n"),
	}, true, nil
}

func (s *Store) loadArtifactRevisionDocWithCache(ctx context.Context, owner, revisionID string, cache *artifactLoadCache) (DocInput, string, bool, error) {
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
		familyWorkingDir string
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
		       f.owner_user_id, f.latest_revision_id, f.hidden_from_library_at, f.root_group_id, f.group_relative_path, f.working_dir,
		       s.kind, s.file_name, s.source, s.content_compression, s.uncompressed_size,
		       s.markdown_preview, s.markdown_preview_compression, s.markdown_preview_size
		FROM artifact_revisions r
		JOIN artifact_families f ON f.id = r.artifact_id
		JOIN artifact_snapshots s ON s.id = r.snapshot_id
		WHERE r.id = ?`, revisionID).Scan(
		&artifactID, &snapshotID, &title, &summary, &authorAgentID, &authorTerminalID,
		&sourcePath, &workingDir, &createdAtStr,
		&familyOwner, &familyLatestID, &familyHiddenAt, &familyRootGrpID, &familyGrpPath, &familyWorkingDir,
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

	archived := s.isAuthorArchivedCached(ctx, authorAgentID, authorTerminalID, cache)
	hidden := familyHiddenAt.Valid && familyHiddenAt.String != ""
	if !hidden && familyRootGrpID != "" {
		hidden = s.isAnyAncestorGroupHiddenCached(ctx, owner, familyRootGrpID, familyGrpPath, cache)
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
	effectiveWD := workingDir
	if effectiveWD == "" {
		effectiveWD = familyWorkingDir
	}
	if effectiveWD != "" {
		effectiveWD = pathutil.Canonicalize(effectiveWD)
	}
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
		RootGroupID:   familyRootGrpID,
		ArtifactKind:  leapmuxv1.ArtifactKind(snapKind),
		AuthorAgentID: authorAgentID,
		WorkingDir:    effectiveWD,
	}, familyRootGrpID, true, nil
}

func (s *Store) loadArtifactGroupDocWithCache(ctx context.Context, q *gendb.Queries, owner, groupID string, cache *artifactLoadCache) (DocInput, bool, error) {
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
	ownerUID, ok := userid.New(owner)
	if !ok {
		return DocInput{}, false, nil
	}
	active, err := q.CountActiveArtifactGroupContributors(ctx, gendb.CountActiveArtifactGroupContributorsParams{
		OwnerUserID: ownerUID.String(),
		GroupID:     groupID,
	})
	if err != nil {
		return DocInput{}, false, err
	}
	hidden := (hiddenAt.Valid && hiddenAt.String != "") || s.isAnyAncestorGroupHiddenCached(ctx, owner, rootGroupID, relativePath, cache)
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

func (s *Store) isAuthorArchivedCached(ctx context.Context, agentID, terminalID string, cache *artifactLoadCache) bool {
	if agentID != "" {
		key := "a:" + agentID
		if cache != nil {
			if v, ok := cache.authorArchived[key]; ok {
				return v
			}
		}
		var archived int
		res := false
		if err := s.workerDB.QueryRowContext(ctx, `SELECT workspace_archived FROM agents WHERE id = ?`, agentID).Scan(&archived); err == nil {
			res = archived != 0
		}
		if cache != nil {
			cache.authorArchived[key] = res
		}
		return res
	}
	if terminalID != "" {
		key := "t:" + terminalID
		if cache != nil {
			if v, ok := cache.authorArchived[key]; ok {
				return v
			}
		}
		var archived int
		res := false
		if err := s.workerDB.QueryRowContext(ctx, `SELECT workspace_archived FROM terminals WHERE id = ?`, terminalID).Scan(&archived); err == nil {
			res = archived != 0
		}
		if cache != nil {
			cache.authorArchived[key] = res
		}
		return res
	}
	return false
}

func (s *Store) isAnyAncestorGroupHiddenCached(ctx context.Context, owner, rootGroupID, relPath string, cache *artifactLoadCache) bool {
	key := owner + "\x00" + rootGroupID + "\x00" + relPath
	if cache != nil {
		if v, ok := cache.ancestorHidden[key]; ok {
			return v
		}
	}
	var count int
	err := s.workerDB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM artifact_groups
		WHERE owner_user_id = ? AND root_group_id = ? AND hidden_from_library_at IS NOT NULL
		  AND (relative_path = '' OR relative_path = ? OR substr(?, 1, length(relative_path) + 1) = relative_path || '/')`,
		owner, rootGroupID, relPath, relPath).Scan(&count)
	res := err == nil && count > 0
	if cache != nil {
		cache.ancestorHidden[key] = res
	}
	return res
}

func (s *Store) lookupArtifactFamilyRootGroup(ctx context.Context, familyID string) string {
	s.mu.RLock()
	r := s.reader
	s.mu.RUnlock()
	if r == nil {
		return ""
	}
	var rootGroupID string
	_ = r.QueryRowContext(ctx, `SELECT root_group_id FROM search_artifact_family_groups WHERE family_id = ?`, familyID).Scan(&rootGroupID)
	return rootGroupID
}

func (s *Store) deleteArtifactFamilyRootGroup(ctx context.Context, familyID string) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.RLock()
	w := s.writer
	s.mu.RUnlock()
	if w == nil {
		return
	}
	_, _ = w.ExecContext(ctx, `DELETE FROM search_artifact_family_groups WHERE family_id = ?`, familyID)
}

func (s *Store) syncArtifactFamily(ctx context.Context, q *gendb.Queries, owner, familyID string) error {
	prevRootGroupID := s.lookupArtifactFamilyRootGroup(ctx, familyID)
	var rootGroupID string
	err := s.workerDB.QueryRowContext(ctx, `SELECT root_group_id FROM artifact_families WHERE id = ?`, familyID).Scan(&rootGroupID)
	if errors.Is(err, sql.ErrNoRows) {
		// Delete any search_docs under this family and recompute its former root group's archived state.
		if err := s.deleteDocsByParent(ctx, leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT, familyID); err != nil {
			return err
		}
		s.deleteArtifactFamilyRootGroup(ctx, familyID)
		if prevRootGroupID != "" {
			return s.recomputeArtifactGroupTreeFlags(ctx, q, owner, prevRootGroupID)
		}
		return nil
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

	artCache := newArtifactLoadCache()
	batchDocs := make([]DocInput, 0, len(revIDs))
	for _, revID := range revIDs {
		doc, _, exists, err := s.loadArtifactRevisionDocWithCache(ctx, owner, revID, artCache)
		if err != nil {
			return err
		}
		if exists {
			batchDocs = append(batchDocs, doc)
		}
	}
	if err := s.upsertDocumentsBatch(ctx, batchDocs); err != nil {
		return err
	}
	if rootGroupID == "" {
		s.deleteArtifactFamilyRootGroup(ctx, familyID)
	}
	if prevRootGroupID != "" && prevRootGroupID != rootGroupID {
		if err := s.recomputeArtifactGroupTreeFlags(ctx, q, owner, prevRootGroupID); err != nil {
			return err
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

	artCache := newArtifactLoadCache()
	batchDocs := make([]DocInput, 0, len(grpIDs)+len(revIDs))
	for _, gid := range grpIDs {
		doc, exists, err := s.loadArtifactGroupDocWithCache(ctx, q, owner, gid, artCache)
		if err != nil {
			return err
		}
		if exists {
			batchDocs = append(batchDocs, doc)
		}
	}
	for _, revID := range revIDs {
		doc, _, exists, err := s.loadArtifactRevisionDocWithCache(ctx, owner, revID, artCache)
		if err != nil {
			return err
		}
		if exists {
			batchDocs = append(batchDocs, doc)
		}
	}
	return s.upsertDocumentsBatch(ctx, batchDocs)
}

func (s *Store) collectAffectedAgentIDs(ctx context.Context, agentID string) []string {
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
	return agentIDs
}

func (s *Store) syncAgentMetadata(ctx context.Context, q *gendb.Queries, owner, agentID string) error {
	agentIDs := s.collectAffectedAgentIDs(ctx, agentID)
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
	return s.syncAuthorArtifacts(ctx, q, owner, "author_agent_id", agentID)
}

func (s *Store) syncTerminalMetadata(ctx context.Context, q *gendb.Queries, owner, terminalID string) error {
	return s.syncAuthorArtifacts(ctx, q, owner, "author_terminal_id", terminalID)
}

func (s *Store) syncAuthorArtifacts(ctx context.Context, q *gendb.Queries, owner, authorColumn, authorID string) error {
	rootGroups := make(map[string]struct{})
	revRows, err := s.workerDB.QueryContext(ctx, `
		SELECT r.id, f.root_group_id
		FROM artifact_revisions r
		JOIN artifact_families f ON f.id = r.artifact_id
		WHERE f.owner_user_id = ? AND r.`+authorColumn+` = ?`, owner, authorID)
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
		if len(revIDs) > 0 {
			artCache := newArtifactLoadCache()
			batchDocs := make([]DocInput, 0, len(revIDs))
			for _, rid := range revIDs {
				if doc, _, ok, loadErr := s.loadArtifactRevisionDocWithCache(ctx, owner, rid, artCache); loadErr == nil && ok {
					batchDocs = append(batchDocs, doc)
				}
			}
			if err := s.upsertDocumentsBatch(ctx, batchDocs); err != nil {
				return err
			}
		}
	}

	grpRows, err := s.workerDB.QueryContext(ctx, `
		SELECT DISTINCT root_group_id FROM artifact_groups
		WHERE owner_user_id = ? AND `+authorColumn+` = ?`, owner, authorID)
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
	if len(msgIDs) == 0 {
		return nil
	}

	agentCache := map[string]cachedAgentMeta{
		agentID: {meta: meta, exists: true},
	}
	batchDocs := make([]DocInput, 0, len(msgIDs))
	var deleteIDs []string
	// Re-upsert so title tokens in search_fts, workspace_id, and archived/closed flags all stay exact.
	for _, msgID := range msgIDs {
		doc, exists, err := s.loadMessageDocWithCache(ctx, msgID, agentCache)
		if err != nil {
			return err
		}
		if exists {
			batchDocs = append(batchDocs, doc)
		} else {
			deleteIDs = append(deleteIDs, msgID)
		}
	}
	if err := s.deleteDocumentsBySourceIDs(ctx, deleteIDs); err != nil {
		return err
	}
	return s.upsertDocumentsBatch(ctx, batchDocs)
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
	return s.deleteDocumentsBySourceIDs(ctx, ids)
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
