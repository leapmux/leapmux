package developertools

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"google.golang.org/protobuf/proto"
)

const (
	historyPageDefault       = 50
	historyPageMaximum       = 200
	historySnapshotCapacity  = 16
	historySnapshotLifetime  = 5 * time.Minute
	historyCursorPayloadSize = 16 + 8
)

var errInvalidHistoryCursor = errors.New("the history cursor is invalid or expired. Reload earlier results")

type historyPageScope struct {
	destination, recoveryScope string
	caller                     Principal
}

type historyPageSnapshot struct {
	id      uuid.UUID
	scope   historyPageScope
	expires time.Time
	results []*pb.SetupResultSummary
}

// A Host and its authenticated bindings share these immutable summaries. The
// history lock only protects the slice of snapshots. Journal reads and
// filesystem checks run under the account lock before the first page returns.
type historyPages struct {
	mu        sync.Mutex
	snapshots []*historyPageSnapshot
}

func (p *historyPages) retain(snapshot *historyPageSnapshot, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.snapshots = slices.DeleteFunc(p.snapshots, func(previous *historyPageSnapshot) bool {
		return !now.Before(previous.expires)
	})
	if len(p.snapshots) == historySnapshotCapacity {
		p.snapshots = slices.Delete(p.snapshots, 0, 1)
	}
	p.snapshots = append(p.snapshots, snapshot)
}

func (p *historyPages) lookup(id uuid.UUID, scope historyPageScope, now time.Time) *historyPageSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, snapshot := range p.snapshots {
		if snapshot.id == id && snapshot.scope == scope && now.Before(snapshot.expires) {
			return snapshot
		}
	}
	return nil
}

func (h *Host) historyCursor(id uuid.UUID, offset uint64) string {
	var payload [historyCursorPayloadSize]byte
	copy(payload[:], id[:])
	binary.BigEndian.PutUint64(payload[len(id):], offset)
	signature := hmac.New(sha256.New, h.signingKey[:])
	signature.Write([]byte("setup-history-page-v1"))
	signature.Write(payload[:])
	return base64.RawURLEncoding.EncodeToString(signature.Sum(payload[:]))
}

func (h *Host) parseHistoryCursor(cursor string) (uuid.UUID, uint64, error) {
	var id uuid.UUID
	const size = historyCursorPayloadSize + sha256.Size
	if len(cursor) != base64.RawURLEncoding.EncodedLen(size) {
		return id, 0, errInvalidHistoryCursor
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	if err != nil || len(data) != size {
		return id, 0, errInvalidHistoryCursor
	}
	copy(id[:], data)
	offset := binary.BigEndian.Uint64(data[len(id):historyCursorPayloadSize])
	if id == uuid.Nil || offset == 0 || !hmac.Equal([]byte(h.historyCursor(id, offset)), []byte(cursor)) {
		return uuid.Nil, 0, errInvalidHistoryCursor
	}
	return id, offset, nil
}

func (h *Host) ListResults(ctx context.Context, req *pb.ListSetupResultsRequest) (*pb.ListSetupResultsResponse, error) {
	store, err := h.journalStore(ctx, req.GetDestinationId())
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	limit := req.GetLimit()
	if limit == 0 {
		limit = historyPageDefault
	}
	if limit > historyPageMaximum {
		return nil, errors.New("a history page may contain at most 200 operations")
	}
	scope := historyPageScope{
		destination:   store.account.destinationID(),
		recoveryScope: req.GetRecoveryScopeId(),
		caller:        store.principal,
	}
	if scope.recoveryScope == "" {
		scope.recoveryScope = store.recoveryScope()
	}
	if cursor := req.GetCursor(); cursor != "" {
		id, offset, err := h.parseHistoryCursor(cursor)
		if err != nil {
			return nil, err
		}
		snapshot := h.historyPages.lookup(id, scope, h.config.Now())
		if snapshot == nil || offset >= uint64(len(snapshot.results)) {
			return nil, errInvalidHistoryCursor
		}
		return h.historyPage(snapshot, int(offset), int(limit)), nil
	}

	results, err := h.historySummaries(ctx, store, scope.recoveryScope)
	if err != nil {
		return nil, err
	}
	if len(results) <= int(limit) {
		return &pb.ListSetupResultsResponse{Results: results}, nil
	}
	now := h.config.Now()
	snapshot := &historyPageSnapshot{id: uuid.New(), scope: scope, expires: now.Add(historySnapshotLifetime), results: results}
	h.historyPages.retain(snapshot, now)
	return h.historyPage(snapshot, 0, int(limit)), nil
}

func (h *Host) historyPage(snapshot *historyPageSnapshot, start, limit int) *pb.ListSetupResultsResponse {
	page := new(pb.ListSetupResultsResponse)
	end := start + min(limit, len(snapshot.results)-start)
	for _, summary := range snapshot.results[start:end] {
		page.Results = append(page.Results, proto.CloneOf(summary))
	}
	if end < len(snapshot.results) {
		page.NextCursor = h.historyCursor(snapshot.id, uint64(end))
	}
	return page
}

func (h *Host) historySummaries(ctx context.Context, current journalStore, recoveryScope string) ([]*pb.SetupResultSummary, error) {
	historical := recoveryScope != current.recoveryScope()
	if historical && current.principal.Kind != "desktop" {
		return nil, errSetupRecoveryScopeUnavailable
	}
	var results []*pb.SetupResultSummary
	project := func(store journalStore, owned []*pb.SetupJournal, reservations *reservations) error {
		slices.SortFunc(owned, func(a, b *pb.SetupJournal) int {
			if byDate := cmp.Compare(b.Receipt.CreatedUnixMillis, a.Receipt.CreatedUnixMillis); byDate != 0 {
				return byDate
			}
			return strings.Compare(a.Receipt.OperationId, b.Receipt.OperationId)
		})
		if reservations == nil {
			for _, journal := range owned {
				results = append(results, receiptSummary(receiptForDisplay(journal)))
			}
			return nil
		}
		links := indexLinkedOutcomes(owned)
		for _, journal := range owned {
			if err := ctx.Err(); err != nil {
				return err
			}
			receipt, err := store.projectReceipt(ctx, journal, links, reservations)
			if err != nil {
				return err
			}
			results = append(results, receiptSummary(receipt))
		}
		return nil
	}
	projectAccount := func(journals []*pb.SetupJournal, reservations *reservations) error {
		store := current
		if historical {
			var err error
			store, err = current.historicalReceiptStore(recoveryScope, "", journals)
			if err != nil {
				return err
			}
		}
		return project(store, store.ownedJournals(journals), reservations)
	}
	err := current.withReceiptSnapshot(ctx, h.loadHistoryJournals, projectAccount)
	if errors.Is(err, errAccountLockBusy) {
		if historical {
			journals, err := h.loadHistoryJournals(ctx, current.account)
			if err != nil {
				return nil, err
			}
			err = projectAccount(journals, nil)
			return results, err
		}
		owned, err := current.all(ctx)
		if err != nil {
			return nil, err
		}
		err = project(current, owned, nil)
		return results, err
	}
	if errors.Is(err, errAccountStateMissing) {
		if historical {
			return nil, errSetupRecoveryScopeUnavailable
		}
		return nil, nil
	}
	return results, err
}
