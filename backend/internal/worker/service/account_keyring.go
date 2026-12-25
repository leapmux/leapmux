package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/backoffutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	accountKeyringTimerTag = "account-keyring-retry"
	// accountKeyringFetchTimeout limits one read of the sealed keyrings from the Hub.
	accountKeyringFetchTimeout = 15 * time.Second
)

// accountKeyringSync counts the events that ask for a pass, and the newest event that
// a successful pass covers. A pass is outstanding while the two differ.
type accountKeyringSync struct {
	mu        sync.Mutex
	requested uint64
	completed uint64
}

func (s *accountKeyringSync) request() {
	s.mu.Lock()
	s.requested++
	s.mu.Unlock()
}

func (s *accountKeyringSync) newest() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requested
}

func (s *accountKeyringSync) complete(event uint64) {
	s.mu.Lock()
	s.completed = max(s.completed, event)
	s.mu.Unlock()
}

func (s *accountKeyringSync) outstanding() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requested != s.completed
}

// StartAccountKeyringLoop keeps the account metadata keys of this Worker current. The
// returned function asks for a pass and never blocks: a new connection to the Hub and an
// AccountKeyNudge call it. The passes run one at a time, and an event during a pass
// starts one more. A failed pass repeats with the backoff of the Hub connection until it
// succeeds. The channel closes when the loop ended, after ctx.
func (svc *Service) StartAccountKeyringLoop(ctx context.Context, key *noise.CompositeKeypair, fetch func(context.Context) ([][]byte, error)) (func(), <-chan struct{}) {
	trigger, done := make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(done)
		retry := backoffutil.NewBackoff(time.Second, 3*time.Minute, 0.2)
		for {
			select {
			case <-ctx.Done():
				return
			case <-trigger:
			}
			for svc.accountKeyring.outstanding() {
				event := svc.accountKeyring.newest()
				err := svc.syncAccountKeyring(ctx, key, fetch)
				if err == nil {
					svc.accountKeyring.complete(event)
					retry.Reset()
					continue
				}
				if ctx.Err() != nil {
					return
				}
				slog.Warn("cannot read the account keys from the hub; trying again", "error", err)
				if !svc.waitAccountKeyringRetry(ctx, trigger, retry) {
					return
				}
			}
		}
	}()
	return func() {
		svc.accountKeyring.request()
		select {
		case trigger <- struct{}{}:
		default:
		}
	}, done
}

// waitAccountKeyringRetry waits for the next delay of retry, or for a new event. An event
// can mean that the Hub is back, so it also starts the delays again. It reports false when
// ctx ended.
func (svc *Service) waitAccountKeyringRetry(ctx context.Context, trigger <-chan struct{}, retry *backoffutil.Backoff) bool {
	timer := svc.Clock.NewTimer(retry.Next(), accountKeyringTimerTag)
	defer timer.Stop(accountKeyringTimerTag)
	select {
	case <-ctx.Done():
		return false
	case <-trigger:
		retry.Reset()
		return true
	case <-timer.C:
		return true
	}
}

// syncAccountKeyring fetches the sealed keyrings of this Worker, and adds every key that
// they hold to the stored ones. It never deletes or changes a key, so an empty answer
// changes nothing. After a restore of the Hub, two keys can have one epoch, and both stay.
func (svc *Service) syncAccountKeyring(ctx context.Context, key *noise.CompositeKeypair, fetch func(context.Context) ([][]byte, error)) error {
	owner := svc.owner.Load()
	if owner == nil {
		return errors.New("the worker has no owner yet")
	}
	ownerID, ok := userid.OwnerFilter(owner.id)
	if !ok {
		return errors.New("the worker has no owner yet")
	}
	fetchCtx, cancel := context.WithTimeout(ctx, accountKeyringFetchTimeout)
	defer cancel()
	envelopes, err := fetch(fetchCtx)
	if err != nil {
		return err
	}
	var keys []*leapmuxv1.AccountMetadataKey
	for i, envelope := range envelopes {
		opened, err := svc.openAccountKeyring(key, envelope)
		if err != nil {
			// One bad envelope must not hide the keys of the others. A repetition
			// cannot help, because the Hub returns the same bytes again.
			slog.Warn("skipping a sealed account keyring that this worker cannot open", "index", i, "error", err)
			continue
		}
		keys = append(keys, opened...)
	}
	if len(keys) == 0 {
		return nil
	}

	svc.ownerChangeMu.Lock()
	defer svc.ownerChangeMu.Unlock()
	if current := svc.owner.Load(); current == nil || !current.id.MatchesUser(owner.id) {
		return errors.New("the owner of the worker changed while it read its account keys")
	}
	for _, k := range keys {
		if err := svc.Queries.PutAccountMetadataKey(ctx, db.PutAccountMetadataKeyParams{
			OwnerUserID: ownerID, Epoch: int64(k.GetEpoch()), KeyFingerprint: seal.KeyFingerprint(k), KeyMaterial: k.GetKeyMaterial(),
		}); err != nil {
			return fmt.Errorf("store the account keys: %w", err)
		}
	}
	return nil
}

func (svc *Service) openAccountKeyring(key *noise.CompositeKeypair, envelope []byte) ([]*leapmuxv1.AccountMetadataKey, error) {
	plaintext, err := seal.OpenHybrid(key, svc.WorkerID, seal.PurposeAccountKeyring, envelope)
	if err != nil {
		return nil, err
	}
	keyring := &leapmuxv1.AccountMetadataKeyring{}
	if err := proto.Unmarshal(plaintext, keyring); err != nil {
		// The error text of the decoder can quote the plaintext.
		return nil, errors.New("the sealed payload is no account keyring")
	}
	for _, k := range keyring.GetKeys() {
		if err := seal.CheckMetadataKey(k); err != nil {
			return nil, err
		}
	}
	return keyring.GetKeys(), nil
}

// accountMetadataKeys returns every stored key of the owner, in the order of the epochs.
func (svc *Service) accountMetadataKeys(ctx context.Context, owner userid.UserID) ([]*leapmuxv1.AccountMetadataKey, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errors.New("the request has no owner")
	}
	rows, err := svc.Queries.ListAccountMetadataKeys(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	keys := make([]*leapmuxv1.AccountMetadataKey, len(rows))
	for i, row := range rows {
		keys[i] = &leapmuxv1.AccountMetadataKey{Epoch: uint32(row.Epoch), KeyMaterial: row.KeyMaterial}
	}
	return keys, nil
}

func registerAccountKeyringHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceGetAccountKeyringProcedure, dispatchPlain, svc.handleGetAccountKeyring)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceOpenWorkspaceMetaProcedure, dispatchPlain, svc.handleOpenWorkspaceMeta)
}

// handleGetAccountKeyring returns the raw keys. Only a client with account:write reaches
// it, and the delegation ceiling excludes that scope, so no process in a tab can read a key.
func (svc *Service) handleGetAccountKeyring(ctx context.Context, caller channel.Caller, _ *leapmuxv1.GetAccountKeyringRequest, sender channel.ResponseWriter) {
	// Read the state before the keys. A pass that ends between the two reads then
	// makes the client ask once more, and never hides its keys.
	reply := &leapmuxv1.GetAccountKeyringResponse{Syncing: svc.accountKeyring.outstanding()}
	keys, err := svc.accountMetadataKeys(ctx, caller.UserID)
	if err != nil {
		slog.Error("failed to read the account keys", "error", err)
		sendInternalError(sender, "failed to read the account keys")
		return
	}
	if len(keys) > 0 {
		reply.Keyring = &leapmuxv1.AccountMetadataKeyring{Keys: keys}
	}
	sendProtoResponse(sender, reply)
}

// handleOpenWorkspaceMeta opens each given envelope with each key of its epoch. The answer
// lists every requested workspace, and it omits the metadata that no key opens.
func (svc *Service) handleOpenWorkspaceMeta(ctx context.Context, caller channel.Caller, r *leapmuxv1.OpenWorkspaceMetaRequest, sender channel.ResponseWriter) {
	keys, err := svc.accountMetadataKeys(ctx, caller.UserID)
	if err != nil {
		slog.Error("failed to read the account keys", "error", err)
		sendInternalError(sender, "failed to read the account keys")
		return
	}
	reply := &leapmuxv1.OpenWorkspaceMetaResponse{Workspaces: make([]*leapmuxv1.OpenedWorkspaceMeta, 0, len(r.GetWorkspaces()))}
	for _, sealed := range r.GetWorkspaces() {
		reply.Workspaces = append(reply.Workspaces, &leapmuxv1.OpenedWorkspaceMeta{
			WorkspaceId: sealed.GetWorkspaceId(),
			Meta:        seal.OpenWorkspaceMetaWithAny(keys, caller.UserID.String(), sealed.GetWorkspaceId(), sealed.GetSealedMeta()),
		})
	}
	sendProtoResponse(sender, reply)
}
