package service

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// accountKeyFingerprintBytes is the size of the SHA-256 digest that identifies a key.
const accountKeyFingerprintBytes = 32

type accountKeyNudger interface {
	NudgeAccountKey(workerID string)
}

// AccountKeyService stores the head of the account metadata key and the sealed
// keyrings of the Workers. The clients create every key. The Hub sees a fingerprint
// and envelopes that it cannot open.
type AccountKeyService struct {
	store       store.Store
	nudger      accountKeyNudger
	broadcaster syncbus.SyncBroadcaster
}

// NewAccountKeyService creates an AccountKeyService.
func NewAccountKeyService(st store.Store, nudger accountKeyNudger, broadcaster syncbus.SyncBroadcaster) *AccountKeyService {
	return &AccountKeyService{store: st, nudger: nudger, broadcaster: broadcaster}
}

// GetAccountKeyHead returns the head and the active Workers that lack the key of it.
// Both come from one transaction, so the list belongs to the returned epoch.
func (s *AccountKeyService) GetAccountKeyHead(ctx context.Context, _ *leapmuxv1.GetAccountKeyHeadRequest) (*leapmuxv1.GetAccountKeyHeadResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	resp := &leapmuxv1.GetAccountKeyHeadResponse{}
	err = s.store.RunInTransaction(ctx, func(tx store.Store) error {
		head, err := tx.AccountKeys().GetHead(ctx, user.ID)
		if errors.Is(err, store.ErrNotFound) {
			resp = &leapmuxv1.GetAccountKeyHeadResponse{}
			return nil
		}
		if err != nil {
			return err
		}
		withoutKey, err := tx.AccountKeys().ListWorkerIDsWithoutKey(ctx, user.ID, head.CurrentEpoch)
		if err != nil {
			return err
		}
		resp = &leapmuxv1.GetAccountKeyHeadResponse{Head: accountKeyHeadToProto(head), WorkerIdsWithoutKey: withoutKey}
		return nil
	})
	if err != nil {
		return nil, storeConnectError(err, "read the account key head")
	}
	return resp, nil
}

// AdvanceAccountKeyEpoch makes the key of a client the current one. Aborted means that
// another client moved the head first.
func (s *AccountKeyService) AdvanceAccountKeyEpoch(ctx context.Context, req *leapmuxv1.AdvanceAccountKeyEpochRequest) (*leapmuxv1.AdvanceAccountKeyEpochResponse, error) {
	user, envelopes, err := accountKeyWriter(ctx, req.GetWorkerKeys())
	if err != nil {
		return nil, err
	}
	fingerprint := req.GetKeyFingerprint()
	if decoded, err := hex.DecodeString(fingerprint); err != nil || len(decoded) != accountKeyFingerprintBytes || strings.ToLower(fingerprint) != fingerprint {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "key_fingerprint must be a lowercase hexadecimal SHA-256 digest")
	}
	var head *store.AccountKeyHead
	err = s.store.RunInTransaction(ctx, func(tx store.Store) error {
		var err error
		head, err = store.AdvanceAccountKey(ctx, tx, store.AccountKeyAdvance{
			UserID:                 user.ID,
			ExpectedEpoch:          req.GetExpectedEpoch(),
			ExpectedKeyFingerprint: req.GetExpectedKeyFingerprint(),
			KeyFingerprint:         fingerprint,
			Envelopes:              envelopes,
			StartOver:              req.GetStartOver(),
		})
		return err
	})
	if err != nil {
		return nil, accountKeyError(err)
	}
	s.announce(user.ID, envelopes)
	return &leapmuxv1.AdvanceAccountKeyEpochResponse{Head: accountKeyHeadToProto(head)}, nil
}

// PutWorkerSealedAccountKeys passes the current keyring on to more Workers, or replaces
// the envelope of a Worker by one with more keys.
func (s *AccountKeyService) PutWorkerSealedAccountKeys(ctx context.Context, req *leapmuxv1.PutWorkerSealedAccountKeysRequest) (*leapmuxv1.PutWorkerSealedAccountKeysResponse, error) {
	user, envelopes, err := accountKeyWriter(ctx, req.GetWorkerKeys())
	if err != nil {
		return nil, err
	}
	err = s.store.RunInTransaction(ctx, func(tx store.Store) error {
		return store.PutWorkerAccountKeys(ctx, tx, store.AccountKeyDelivery{
			UserID:                 user.ID,
			ExpectedEpoch:          req.GetExpectedEpoch(),
			ExpectedKeyFingerprint: req.GetExpectedKeyFingerprint(),
			Envelopes:              envelopes,
		})
	})
	if err != nil {
		return nil, accountKeyError(err)
	}
	s.announce(user.ID, envelopes)
	return &leapmuxv1.PutWorkerSealedAccountKeysResponse{}, nil
}

// announce runs after the commit: the Workers fetch their envelopes, and the clients of
// the user read the head again.
func (s *AccountKeyService) announce(userID userid.UserID, envelopes []store.WorkerEnvelope) {
	if s.nudger != nil {
		for _, envelope := range envelopes {
			s.nudger.NudgeAccountKey(envelope.WorkerID)
		}
	}
	publishSync(s.broadcaster, userID, syncbus.Notification{AccountDomains: syncbus.AccountDomainKeyring})
}

// accountKeyWriter returns the caller of a write and its validated envelopes. A process
// in a tab must not write a key, because it could lock the user out of the titles.
func accountKeyWriter(ctx context.Context, keys []*leapmuxv1.WorkerSealedAccountKey) (*auth.UserInfo, []store.WorkerEnvelope, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := rejectDelegationBearer(user, "account key mutation"); err != nil {
		return nil, nil, err
	}
	envelopes := make([]store.WorkerEnvelope, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		workerID := key.GetWorkerId()
		if workerID == "" || seen[workerID] {
			return nil, nil, connect.Errorf(connect.CodeInvalidArgument, "each worker key must state a different worker_id")
		}
		seen[workerID] = true
		if err := seal.ValidateHybridHeader(key.GetSealedKeyring()); err != nil {
			return nil, nil, wrappedConnectError(connect.CodeInvalidArgument, fmt.Errorf("the key of Worker %s: %w", workerID, err))
		}
		envelopes = append(envelopes, store.WorkerEnvelope{WorkerID: workerID, SealedKeyring: key.GetSealedKeyring()})
	}
	return user, envelopes, nil
}

func accountKeyError(err error) error {
	switch {
	case errors.Is(err, store.ErrConflict):
		return connect.Errorf(connect.CodeAborted, "the account key changed on another device")
	case errors.Is(err, store.ErrAccountKeyNeedsWorker):
		return connect.Errorf(connect.CodeFailedPrecondition, "the next account key needs at least one Worker")
	case errors.Is(err, store.ErrNotFound):
		return connect.Errorf(connect.CodeNotFound, "a Worker of the request is not registered any more")
	default:
		return storeConnectError(err, "write the account key")
	}
}

func accountKeyHeadToProto(head *store.AccountKeyHead) *leapmuxv1.AccountKeyHead {
	return &leapmuxv1.AccountKeyHead{
		CurrentEpoch:     head.CurrentEpoch,
		KeyFingerprint:   head.KeyFingerprint,
		RotationRequired: head.RotationRequired,
	}
}
