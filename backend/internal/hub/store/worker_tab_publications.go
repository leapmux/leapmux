package store

import (
	"context"
	"fmt"
	"time"

	"github.com/leapmux/leapmux/internal/util/userid"
)

// WorkerTabPublicationReceiptKind distinguishes ordinary tab publication
// receipts from failover tab replacement receipts.
type WorkerTabPublicationReceiptKind uint8

const (
	WorkerTabPublicationReceiptKindPublish     WorkerTabPublicationReceiptKind = 0
	WorkerTabPublicationReceiptKindReplacement WorkerTabPublicationReceiptKind = 1
)

// WorkerTabPublicationKey identifies one owner's creation on one Worker.
type WorkerTabPublicationKey struct {
	UserID   userid.UserID
	WorkerID string
	TabID    string
}

// WorkerTabPublication is the durable result, committed with its layout change.
type WorkerTabPublication struct {
	RequestHash     []byte
	ReceiptKind     WorkerTabPublicationReceiptKind
	ResponsePayload []byte
}

type LocatedWorkerTabPublication struct {
	WorkerID string
	WorkerTabPublication
}

type InsertWorkerTabPublicationParams struct {
	WorkerTabPublicationKey
	WorkerTabPublication
}

func (p InsertWorkerTabPublicationParams) Validate() error {
	if p.UserID.IsZero() || p.WorkerID == "" || p.TabID == "" || len(p.RequestHash) != 32 || len(p.ResponsePayload) == 0 {
		return fmt.Errorf("%w: a publication requires an owner, Worker, tab, request hash, and response", ErrInvalidArgument)
	}
	if p.ReceiptKind != WorkerTabPublicationReceiptKindPublish && p.ReceiptKind != WorkerTabPublicationReceiptKindReplacement {
		return fmt.Errorf("%w: unknown publication receipt kind %d", ErrInvalidArgument, p.ReceiptKind)
	}
	return nil
}

type WorkerTabPublicationStore interface {
	Get(context.Context, WorkerTabPublicationKey) (*WorkerTabPublication, error)
	GetByTabID(context.Context, userid.UserID, string) (*LocatedWorkerTabPublication, error)
	ListByTabIDs(context.Context, userid.UserID, []string) (map[string]*LocatedWorkerTabPublication, error)
	Insert(context.Context, InsertWorkerTabPublicationParams) error
	// ListRetiredTabIDs returns the tab ID of each ordinary publication receipt
	// of the owner's Worker that has no live tab: the tab closed, or the Hub
	// refused its creation. Replacement receipts are excluded so failover replay
	// remains available until expired by cleanup.
	ListRetiredTabIDs(ctx context.Context, owner userid.UserID, workerID string) ([]string, error)
	// DeleteRetired deletes the ordinary publication receipts of tabIDs that
	// belong to the owner's Worker. It keeps receipts of live tabs and
	// replacement receipts.
	DeleteRetired(ctx context.Context, owner userid.UserID, workerID string, tabIDs []string) error
	// DeleteExpiredRetiredReplacements deletes up to limit retired replacement
	// receipts created before cutoff across all owners.
	DeleteExpiredRetiredReplacements(ctx context.Context, cutoff time.Time, limit int32) (int64, error)
}
