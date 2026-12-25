package store

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/leapmux/leapmux/internal/util/userid"
)

// ErrAccountKeyNeedsWorker refuses the next epoch of an existing head without one
// envelope. Only a Worker passes a key on, so no other client of the user could get
// the new key.
var ErrAccountKeyNeedsWorker = errors.New("the next account key needs at least one Worker")

// WorkerEnvelope is a sealed keyring in a request. The epoch follows from the head.
type WorkerEnvelope struct {
	WorkerID      string
	SealedKeyring []byte
}

// AccountKeyAdvance is one step to the next epoch of the account metadata key.
type AccountKeyAdvance struct {
	UserID userid.UserID
	// The head that the client saw: 0 and "" when it saw none.
	ExpectedEpoch          uint32
	ExpectedKeyFingerprint string
	// KeyFingerprint identifies the key of the epoch ExpectedEpoch + 1.
	KeyFingerprint string
	Envelopes      []WorkerEnvelope
	// StartOver begins a new line of keys. The older envelopes stay, because the new
	// ones do not contain their keys.
	StartOver bool
}

// AdvanceAccountKey moves the head to the next epoch and stores the envelopes. It
// requires a transaction. It returns ErrConflict when the stored head differs from the
// expected one, and ErrNotFound when a Worker is not an active Worker of the user.
//
// The lock of the user comes first, as in every deregistration. So an advance never
// stores an envelope for a Worker that a concurrent deregistration removes: either it
// finishes first and the deregistration requires the next rotation, or it sees the
// Worker gone.
func AdvanceAccountKey(ctx context.Context, tx Store, p AccountKeyAdvance) (*AccountKeyHead, error) {
	stored, err := lockAccountKeyHead(ctx, tx, p.UserID, p.ExpectedEpoch, p.ExpectedKeyFingerprint)
	if err != nil {
		return nil, err
	}
	if p.ExpectedEpoch >= math.MaxInt32 {
		return nil, fmt.Errorf("%w: no account key epoch follows %d", ErrInvalidArgument, p.ExpectedEpoch)
	}
	if stored != nil && !p.StartOver && len(p.Envelopes) == 0 {
		return nil, ErrAccountKeyNeedsWorker
	}
	if err := requireActiveWorkers(ctx, tx, p.UserID, p.Envelopes); err != nil {
		return nil, err
	}

	head := AccountKeyHead{UserID: p.UserID, CurrentEpoch: p.ExpectedEpoch + 1, KeyFingerprint: p.KeyFingerprint}
	head.FirstEpoch = head.CurrentEpoch
	if stored == nil {
		if err := tx.AccountKeys().CreateHead(ctx, head); err != nil {
			return nil, fmt.Errorf("create the account key head: %w", err)
		}
	} else {
		if !p.StartOver {
			head.FirstEpoch = stored.FirstEpoch
		}
		moved, err := tx.AccountKeys().AdvanceHead(ctx, AdvanceAccountKeyHeadParams{
			Head: head, ExpectedEpoch: p.ExpectedEpoch, ExpectedKeyFingerprint: p.ExpectedKeyFingerprint,
		})
		if err != nil {
			return nil, fmt.Errorf("advance the account key head: %w", err)
		}
		if moved == 0 {
			return nil, ErrConflict
		}
	}
	for _, envelope := range p.Envelopes {
		// The new envelope contains every key of this line. An envelope of an earlier
		// line stays, because an offline Worker can still need it.
		if err := tx.AccountKeys().DeleteEnvelopesFrom(ctx, p.UserID, envelope.WorkerID, head.FirstEpoch); err != nil {
			return nil, fmt.Errorf("delete the older envelopes: %w", err)
		}
		if err := putAccountKeyEnvelope(ctx, tx, head, envelope); err != nil {
			return nil, err
		}
	}
	return &head, nil
}

// AccountKeyDelivery passes the current keyring on to Workers.
type AccountKeyDelivery struct {
	UserID                 userid.UserID
	ExpectedEpoch          uint32
	ExpectedKeyFingerprint string
	Envelopes              []WorkerEnvelope
}

// PutWorkerAccountKeys stores envelopes of the current epoch. It requires a
// transaction, and it returns the errors of AdvanceAccountKey.
func PutWorkerAccountKeys(ctx context.Context, tx Store, p AccountKeyDelivery) error {
	head, err := lockAccountKeyHead(ctx, tx, p.UserID, p.ExpectedEpoch, p.ExpectedKeyFingerprint)
	if err != nil {
		return err
	}
	if head == nil {
		// An envelope without a head has no epoch.
		return ErrConflict
	}
	if err := requireActiveWorkers(ctx, tx, p.UserID, p.Envelopes); err != nil {
		return err
	}
	for _, envelope := range p.Envelopes {
		if err := putAccountKeyEnvelope(ctx, tx, *head, envelope); err != nil {
			return err
		}
	}
	return nil
}

// lockAccountKeyHead takes the lock of the user and returns the stored head, or nil
// when the user has none. It returns ErrConflict when the caller expects another head.
func lockAccountKeyHead(ctx context.Context, tx Store, userID userid.UserID, epoch uint32, fingerprint string) (*AccountKeyHead, error) {
	if _, err := tx.UserSync().EnsureAndLockRev(ctx, userID); err != nil {
		return nil, fmt.Errorf("lock the account of the key: %w", err)
	}
	head, err := tx.AccountKeys().GetHead(ctx, userID)
	if errors.Is(err, ErrNotFound) {
		if epoch != 0 || fingerprint != "" {
			return nil, ErrConflict
		}
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the account key head: %w", err)
	}
	if head.CurrentEpoch != epoch || head.KeyFingerprint != fingerprint {
		return nil, ErrConflict
	}
	return head, nil
}

func requireActiveWorkers(ctx context.Context, tx Store, userID userid.UserID, envelopes []WorkerEnvelope) error {
	for _, envelope := range envelopes {
		if _, err := tx.Workers().GetOwned(ctx, GetOwnedWorkerParams{UserID: userID, WorkerID: envelope.WorkerID}); err != nil {
			return fmt.Errorf("the Worker %s of an envelope: %w", envelope.WorkerID, err)
		}
	}
	return nil
}

func putAccountKeyEnvelope(ctx context.Context, tx Store, head AccountKeyHead, envelope WorkerEnvelope) error {
	if err := tx.AccountKeys().PutEnvelope(ctx, head.UserID, WorkerSealedAccountKey{
		WorkerID: envelope.WorkerID, Epoch: head.CurrentEpoch, SealedKeyring: envelope.SealedKeyring,
	}); err != nil {
		return fmt.Errorf("store the envelope of Worker %s: %w", envelope.WorkerID, err)
	}
	return nil
}
