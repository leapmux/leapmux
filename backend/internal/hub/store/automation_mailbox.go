package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/userid"
)

var ErrAutomationMailboxFull = errors.New("the automation mailbox is full")

type SealedAutomationEvent struct {
	ID           string
	Owner        userid.UserID
	WorkerID     string
	AutomationID string
	EventID      string
	Payload      []byte
	CreatedAt    time.Time
	ExpiresAt    time.Time
}

type AutomationMailboxStore interface {
	// Lock serializes deposits and checks that the Worker still belongs to the owner.
	// It runs first in a write transaction.
	Lock(context.Context, userid.UserID, string) error
	Size(context.Context, userid.UserID, string) (events int64, bytes int64, err error)
	Insert(context.Context, SealedAutomationEvent) error
	Claim(context.Context, userid.UserID, string, time.Time, int32) ([]SealedAutomationEvent, error)
	Ack(context.Context, userid.UserID, string, []string) (int64, error)
	DeleteExpired(context.Context, time.Time, int32) (int64, error)
}

func DepositAutomationEvent(ctx context.Context, st Store, event SealedAutomationEvent) error {
	if event.Owner.IsZero() || event.WorkerID == "" || event.ID == "" || event.AutomationID == "" || event.EventID == "" {
		return ErrInvalidArgument
	}
	if err := seal.ValidateAutomationWebhookEnvelope(event.Payload); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidArgument, err)
	}
	event.ExpiresAt = event.CreatedAt.Add(seal.AutomationMailboxTTL)
	return st.RunInTransaction(ctx, func(tx Store) error {
		mailbox := tx.AutomationMailbox()
		if err := mailbox.Lock(ctx, event.Owner, event.WorkerID); err != nil {
			return err
		}
		count, bytes, err := mailbox.Size(ctx, event.Owner, event.WorkerID)
		if err != nil {
			return err
		}
		if count >= seal.AutomationMailboxMaxEvents || bytes+int64(len(event.Payload)) > seal.AutomationMailboxMaxBytes {
			return ErrAutomationMailboxFull
		}
		return mailbox.Insert(ctx, event)
	})
}
