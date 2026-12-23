package store

import (
	"context"
	"fmt"

	"github.com/leapmux/leapmux/internal/util/userid"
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
	return nil
}

type WorkerTabPublicationStore interface {
	Get(context.Context, WorkerTabPublicationKey) (*WorkerTabPublication, error)
	GetByTabID(context.Context, userid.UserID, string) (*LocatedWorkerTabPublication, error)
	ListByTabIDs(context.Context, userid.UserID, []string) (map[string]*LocatedWorkerTabPublication, error)
	Insert(context.Context, InsertWorkerTabPublicationParams) error
	// ListRetiredTabIDs returns the tab ID of each receipt of the owner's Worker
	// that has no live tab: the tab closed, or the Hub refused its creation.
	ListRetiredTabIDs(ctx context.Context, owner userid.UserID, workerID string) ([]string, error)
	// DeleteRetired deletes the receipts of tabIDs that belong to the owner's
	// Worker. It keeps the receipt of a live tab.
	DeleteRetired(ctx context.Context, owner userid.UserID, workerID string, tabIDs []string) error
}
