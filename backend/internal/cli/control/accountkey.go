package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/util/atomicfile"
)

const (
	accountKeysDirName = "account-keys"
	// accountKeyLockTimeout limits the wait for another command that writes the file.
	// Nobody holds the lock during a call to the Hub, so a longer wait means a fault.
	accountKeyLockTimeout = 10 * time.Second
	// accountKeyWorkerTimeout limits the question to one online Worker, so a Worker that
	// hangs cannot stop a listing.
	accountKeyWorkerTimeout = 10 * time.Second
	accountKeyWorkerLimit   = 8
)

// accountKeyFileName accepts the user IDs that can be a file name on every platform. The
// Hub supplies the ID, so a path in it must not reach the file system.
var accountKeyFileName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// maxKeyReplacements limits how often one command replaces the title key. Each further time needs
// another device that removes a Worker at the same moment.
const maxKeyReplacements = 3

// errNoWorkerForKey reports that no Worker can receive a new key. Then no other device could get
// it, so the present key stays.
var errNoWorkerForKey = errors.New("no Worker can receive a new key")

// errKeyNotHere reports that neither this computer nor an online Worker has the current key.
var errKeyNotHere = errors.New("nothing that is reachable holds the current title key")

// keyReason says why createKey creates an epoch.
type keyReason int

const (
	// firstKey gives the account its first key.
	firstKey keyReason = iota + 1
	// startOver replaces a key that nothing reachable holds.
	startOver
	// workerRemoved replaces a key that a removed Worker still knows. This computer holds it.
	workerRemoved
)

// AccountKeys holds the account metadata keys of the signed-in user on this computer.
// They seal and open the workspace titles, and the Hub never sees them. The keyring only
// grows: the epoch and the fingerprint of a key together identify it. The head of the Hub
// alone decides which key is current. Any key of an epoch opens a title, and only the key
// of the head seals one.
type AccountKeys struct {
	client *HubClient
	// dir replaces <StateDir>/account-keys/<hub>. Empty uses that directory.
	dir string
	// openWorker opens a channel to one online Worker.
	openWorker func(ctx context.Context, workerID string) (workerChannel, error)
	// askAgain holds the waits between two questions for a key that another device just created.
	askAgain []time.Duration

	// askMu covers a whole question to the Workers, and the three fields below.
	askMu sync.Mutex
	// asked holds each epoch for which this command already asked the online Workers.
	asked map[uint32]bool
	// keyringRefused reports that the credential of this command cannot read a keyring, so the
	// Workers open the titles for it.
	keyringRefused bool
	// workerTitles holds each title that this command already asked the Workers to open.
	workerTitles map[sealedTitle]workerTitle

	// mu covers the two fields below.
	mu sync.Mutex
	// userID caches the owner of the keys.
	userID string
	// unstored holds the keys that the Workers returned and this computer could not store.
	unstored []*leapmuxv1.AccountMetadataKey
}

// workerChannel is an open channel to one Worker, such as a *tunnel.Channel.
type workerChannel interface {
	// UserID returns the user that the Hub opened the channel for.
	UserID() string
	CallRPC(ctx context.Context, method string, payload []byte) (*leapmuxv1.InnerRpcResponse, error)
	Close()
}

// sealedTitle identifies one title of one workspace. The seal binds the workspace ID, so the
// envelope alone does not identify it.
type sealedTitle struct{ workspaceID, envelope string }

func sealedTitleOf(workspace *leapmuxv1.Workspace) sealedTitle {
	return sealedTitle{workspaceID: workspace.GetId(), envelope: string(workspace.GetSealedMeta())}
}

// workerTitle is the answer of the Workers for one title. opened is false when none of them could
// open it.
type workerTitle struct {
	title  string
	opened bool
}

// workerAnswer is what one or more Workers returned to one question.
type workerAnswer struct {
	keys []*leapmuxv1.AccountMetadataKey
	// refused reports that a Worker does not give its keys to the credential of this command. titles
	// then holds the titles that it opened instead, by workspace ID.
	refused bool
	titles  map[string]string
}

// AccountKeys returns the account metadata keys of the user that c is signed in as.
func (c *HubClient) AccountKeys() *AccountKeys {
	c.accountKeysOnce.Do(func() {
		if c.accountKeys == nil {
			c.accountKeys = newAccountKeys(c, "")
		}
	})
	return c.accountKeys
}

func newAccountKeys(c *HubClient, dir string) *AccountKeys {
	return &AccountKeys{
		client: c, dir: dir, asked: map[uint32]bool{}, workerTitles: map[sealedTitle]workerTitle{},
		askAgain: []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second},
		openWorker: func(ctx context.Context, workerID string) (workerChannel, error) {
			channel, err := c.OpenE2EEChannel(ctx, ctx, workerID)
			if err != nil {
				return nil, err // A nil *tunnel.Channel in the interface would not equal nil.
			}
			return channel, nil
		},
	}
}

// AccountKeyService returns a ConnectRPC client for the head of the account metadata key
// and the sealed keyrings of the Workers.
func (c *HubClient) AccountKeyService() leapmuxv1connect.AccountKeyServiceClient {
	return leapmuxv1connect.NewAccountKeyServiceClient(c.newConnectClient(c.HTTPClient))
}

// DeleteAccountKeys removes the keys of every account of hubURL from this computer. Only a
// sign-out calls it. DeleteCredentials must not, because a refused refresh token also
// deletes the credentials, and the user can then sign in again and needs the keys.
func DeleteAccountKeys(hubURL string) error {
	dir, err := accountKeysDir(hubURL)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

func accountKeysDir(hubURL string) (string, error) {
	state, err := StateDir()
	if err != nil {
		return "", err
	}
	host, err := HubHost(hubURL)
	if err != nil {
		return "", err
	}
	return filepath.Join(state, accountKeysDirName, host), nil
}

// UserID returns the ID of the signed-in user, which every sealed title binds.
func (k *AccountKeys) UserID(ctx context.Context) (string, error) {
	k.mu.Lock()
	cached := k.userID
	k.mu.Unlock()
	if cached != "" {
		return cached, nil
	}
	userID := k.client.UserID
	if userID == "" {
		// The local socket of solo mode signs the user in without a stored credential.
		resp, err := k.client.AuthService().GetCurrentUser(ctx, &leapmuxv1.GetCurrentUserRequest{})
		if err != nil {
			return "", fmt.Errorf("read the signed-in user: %w", err)
		}
		userID = resp.GetSessionReport().GetUser().GetId()
	}
	if !accountKeyFileName.MatchString(userID) {
		return "", cli.Newf(cli.CodeInternal, "the Hub returned an invalid user ID")
	}
	k.mu.Lock()
	k.userID = userID
	k.mu.Unlock()
	return userID, nil
}

type accountKeyFile struct {
	Keys []accountKeyEntry `json:"keys"`
}

type accountKeyEntry struct {
	Epoch    uint32 `json:"epoch"`
	Material []byte `json:"material"` // base64
}

func (k *AccountKeys) path(ctx context.Context) (string, error) {
	userID, err := k.UserID(ctx)
	if err != nil {
		return "", err
	}
	dir := k.dir
	if dir == "" {
		if dir, err = accountKeysDir(k.client.HubURL); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, userID+".json"), nil
}

func readAccountKeys(path string) ([]*leapmuxv1.AccountMetadataKey, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the account keys: %w", err)
	}
	var file accountKeyFile
	if err := json.Unmarshal(data, &file); err != nil {
		// The error of the decoder can quote the content, which is secret.
		return nil, fmt.Errorf("the account key file %s is damaged", path)
	}
	keys := make([]*leapmuxv1.AccountMetadataKey, len(file.Keys))
	for i, entry := range file.Keys {
		keys[i] = &leapmuxv1.AccountMetadataKey{Epoch: entry.Epoch, KeyMaterial: entry.Material}
		if err := seal.CheckMetadataKey(keys[i]); err != nil {
			return nil, fmt.Errorf("the account key file %s is damaged: %w", path, err)
		}
	}
	return keys, nil
}

// known returns every key that this command has: the stored ones, and the ones that this computer
// could not store. Everything that reads a key or passes the keyring on uses it, because a key that
// is missing in the file can still be the current one.
func (k *AccountKeys) known(ctx context.Context) ([]*leapmuxv1.AccountMetadataKey, error) {
	path, err := k.path(ctx)
	if err != nil {
		return nil, err
	}
	keys, err := readAccountKeys(path)
	if err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	keys, _ = seal.MergeKeys(keys, k.unstored)
	return keys, nil
}

// keep stores keys that the Workers returned. When this computer cannot store them, they still
// serve this command.
func (k *AccountKeys) keep(ctx context.Context, keys []*leapmuxv1.AccountMetadataKey) {
	if len(keys) == 0 {
		return
	}
	if err := k.add(ctx, keys...); err != nil {
		slog.Warn("cannot store the account keys on this computer", "error", err)
		k.mu.Lock()
		defer k.mu.Unlock()
		k.unstored, _ = seal.MergeKeys(k.unstored, keys)
	}
}

// add merges keys into the file. It holds a file lock from the read to the write, so two commands
// cannot lose the key of each other.
func (k *AccountKeys) add(ctx context.Context, keys ...*leapmuxv1.AccountMetadataKey) error {
	path, err := k.path(ctx)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create the directory of the account keys: %w", err)
	}
	lock, err := filelock.Open(path+".lock", false)
	if err != nil {
		return fmt.Errorf("open the lock of the account keys: %w", err)
	}
	defer func() { _ = lock.Close() }()
	lockCtx, cancel := context.WithTimeout(ctx, accountKeyLockTimeout)
	defer cancel()
	if err := filelock.Lock(lockCtx, lock); err != nil {
		return fmt.Errorf("lock the account keys: %w", err)
	}
	defer func() { _ = filelock.Unlock(lock) }()

	stored, err := readAccountKeys(path)
	if err != nil {
		return err
	}
	stored, changed := seal.MergeKeys(stored, keys)
	if !changed {
		return nil
	}
	file := accountKeyFile{Keys: make([]accountKeyEntry, len(stored))}
	for i, key := range stored {
		file.Keys[i] = accountKeyEntry{Epoch: key.GetEpoch(), Material: key.GetKeyMaterial()}
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicfile.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("store the account keys: %w", err)
	}
	return nil
}

// OpenTitles opens the titles of workspaces, by workspace ID. The result omits a title that nothing
// reachable opens. When this command lacks a key, it asks the online Workers (see askWorkersFor).
func (k *AccountKeys) OpenTitles(ctx context.Context, workspaces []*leapmuxv1.Workspace) (map[string]string, error) {
	titles := make(map[string]string, len(workspaces))
	if len(workspaces) == 0 {
		return titles, nil
	}
	userID, err := k.UserID(ctx)
	if err != nil {
		return nil, err
	}
	keys, err := k.known(ctx)
	if err != nil {
		return nil, err
	}
	epochs := map[uint32]bool{}
	locked := slices.DeleteFunc(openTitles(titles, keys, userID, workspaces), func(workspace *leapmuxv1.Workspace) bool {
		epoch, err := seal.WorkspaceMetaEpoch(workspace.GetSealedMeta())
		if err != nil {
			return true // No key opens a damaged envelope.
		}
		epochs[epoch] = true
		return false
	})
	if len(locked) == 0 {
		return titles, nil
	}
	opened := k.askWorkersFor(ctx, epochs, locked)
	if keys, err = k.known(ctx); err != nil {
		return nil, err
	}
	openTitles(titles, keys, userID, locked)
	maps.Copy(titles, opened)
	return titles, nil
}

// openTitles adds each title that keys open to titles, and returns the other workspaces.
// ownerID is the signed-in user, and not the owner that the Hub states for a workspace.
func openTitles(titles map[string]string, keys []*leapmuxv1.AccountMetadataKey, ownerID string, workspaces []*leapmuxv1.Workspace) (locked []*leapmuxv1.Workspace) {
	for _, workspace := range workspaces {
		if meta := seal.OpenWorkspaceMetaWithAny(keys, ownerID, workspace.GetId(), workspace.GetSealedMeta()); meta != nil {
			titles[workspace.GetId()] = meta.GetTitle()
		} else {
			locked = append(locked, workspace)
		}
	}
	return locked
}

// SealTitle seals the title of a workspace with the key of the head, and creates the first
// key of the account when it has none.
func (k *AccountKeys) SealTitle(ctx context.Context, workspaceID, title string) ([]byte, error) {
	key, err := k.EnsureKeyring(ctx)
	if err != nil {
		return nil, err
	}
	userID, err := k.UserID(ctx)
	if err != nil {
		return nil, err
	}
	envelope, err := seal.SealWorkspaceMeta(key, userID, workspaceID, &leapmuxv1.WorkspacePrivateMeta{Title: title})
	if err != nil {
		return nil, cli.Wrap(cli.CodeUsage, err, "")
	}
	return envelope, nil
}

// EnsureKeyring returns the key of the head. When the account has no key yet, it creates
// epoch 1. A key that this computer lacks comes from an online Worker. When a removed Worker
// still knows the key, EnsureKeyring replaces it first.
func (k *AccountKeys) EnsureKeyring(ctx context.Context) (*leapmuxv1.AccountMetadataKey, error) {
	head, withoutKey, err := k.head(ctx)
	if err != nil {
		return nil, err
	}
	if head == nil {
		return k.createKey(ctx, nil, firstKey)
	}
	key, err := k.headKey(ctx, head)
	if err != nil {
		return nil, err
	}
	if head.GetRotationRequired() {
		if err := k.replaceKey(ctx); err != nil {
			// The present key still opens and seals, so the command goes on. The next one tries again.
			slog.Debug("the title key that a removed Worker knows stays", "error", err)
		}
		if head, withoutKey, err = k.head(ctx); err != nil {
			return nil, err
		}
		if key, err = k.newHeadKey(ctx, head); err != nil {
			return nil, err
		}
	}
	k.passOn(ctx, head, withoutKey)
	return key, nil
}

// TitleKeyResult says what became of the title key after the removal of a Worker.
type TitleKeyResult struct {
	// Notice says why the key stays, when that is no failure.
	Notice string
	// Err says why the key stays, when that is a failure. The Worker is gone nevertheless.
	Err error
}

// RemoveWorker deregisters a Worker of the signed-in user, and then replaces the title key, because
// the removed Worker still knows it. After an error, the Worker stays, except after CodeNotFound:
// it is gone then, and the key can still need its replacement from an earlier attempt.
func (c *HubClient) RemoveWorker(ctx context.Context, workerID string) (TitleKeyResult, error) {
	keys := c.AccountKeys()
	// Get the key while every Worker can still answer: the one that goes away can be the only one
	// that has it. A missing key does not stop the removal, because the Worker can be unsafe.
	if err := keys.fetchHeadKey(ctx); err != nil {
		slog.Debug("the title key is not on this computer before the removal of a Worker", "error", err)
	}
	_, removeErr := c.WorkerManagementService().DeregisterWorker(ctx, &leapmuxv1.DeregisterWorkerRequest{WorkerId: workerID})
	if removeErr != nil && connect.CodeOf(removeErr) != connect.CodeNotFound {
		return TitleKeyResult{}, removeErr
	}
	return titleKeyResult(keys.replaceKey(ctx)), removeErr
}

func titleKeyResult(err error) TitleKeyResult {
	const removed = "The Worker was removed, but the title key did not change"
	switch {
	case err == nil:
		return TitleKeyResult{}
	case errors.Is(err, errNoWorkerForKey):
		return TitleKeyResult{Notice: "No other Worker can receive a new title key, so the key that the removed Worker knows stays until you add a Worker."}
	case errors.Is(err, errKeyNotHere):
		return TitleKeyResult{Err: cli.Newf(cli.CodeInternal, "%s, because this computer does not have it.", removed).
			WithHint("leapmux workspace recovery-key import <file>").WithCause(err)}
	default:
		return TitleKeyResult{Err: cli.Newf(cli.CodeInternal, "%s.", removed).
			WithHint("LeapMux tries again when the app opens, or when a command writes a title, such as \"leapmux workspace rename\"").WithCause(err)}
	}
}

// fetchHeadKey gets the key of the head from an online Worker when this computer lacks it.
func (k *AccountKeys) fetchHeadKey(ctx context.Context) error {
	head, _, err := k.head(ctx)
	if err == nil && head != nil {
		_, err = k.findHeadKey(ctx, head)
	}
	return err
}

// replaceKey replaces the key that a removed Worker knows. One replacement is a success, whatever
// fails after it: the removed Worker does not know the new key.
func (k *AccountKeys) replaceKey(ctx context.Context) error {
	replaced, err := k.replaceKeyWhileRequired(ctx)
	if replaced && err != nil {
		slog.Debug("the title key changed, and the Hub can still ask for another one", "error", err)
		return nil
	}
	return err
}

// replaceKeyWhileRequired creates a new key while the Hub asks for one, which it does after each
// removal of a Worker. The head decides: when another device was faster, there is nothing left to do.
// replaced reports that the key changed at least once, also when a later step failed.
func (k *AccountKeys) replaceKeyWhileRequired(ctx context.Context) (replaced bool, _ error) {
	// failed is why the last attempt ended without its key, and tried is the key that it replaced.
	var failed error
	var tried string
	for range maxKeyReplacements {
		head, _, err := k.head(ctx)
		if err != nil {
			return replaced, err
		}
		if head == nil || !head.GetRotationRequired() {
			return replaced, nil
		}
		if failed != nil && head.GetKeyFingerprint() == tried {
			return replaced, failed
		}
		key, err := k.findHeadKey(ctx, head)
		if err != nil {
			return replaced, err
		}
		if key == nil {
			return replaced, errKeyNotHere
		}
		if _, err = k.advanceKey(ctx, head, workerRemoved); errors.Is(err, errNoWorkerForKey) {
			return replaced, err
		}
		failed, tried = err, head.GetKeyFingerprint()
		replaced = replaced || failed == nil
	}
	return replaced, failed
}

func (k *AccountKeys) head(ctx context.Context) (*leapmuxv1.AccountKeyHead, []string, error) {
	resp, err := k.client.AccountKeyService().GetAccountKeyHead(ctx, &leapmuxv1.GetAccountKeyHeadRequest{})
	if err != nil {
		return nil, nil, fmt.Errorf("read the state of the account key: %w", err)
	}
	return resp.GetHead(), resp.GetWorkerIdsWithoutKey(), nil
}

// findHeadKey returns the key of head, from this command or from an online Worker, or nil when
// neither has it.
func (k *AccountKeys) findHeadKey(ctx context.Context, head *leapmuxv1.AccountKeyHead) (*leapmuxv1.AccountMetadataKey, error) {
	keys, err := k.known(ctx)
	if err != nil {
		return nil, err
	}
	if key := keyOfHead(keys, head); key != nil {
		return key, nil
	}
	k.askWorkersFor(ctx, map[uint32]bool{head.GetCurrentEpoch(): true}, nil)
	if keys, err = k.known(ctx); err != nil {
		return nil, err
	}
	return keyOfHead(keys, head), nil
}

// headKey is findHeadKey for a caller that cannot continue without the key.
func (k *AccountKeys) headKey(ctx context.Context, head *leapmuxv1.AccountKeyHead) (*leapmuxv1.AccountMetadataKey, error) {
	if key, err := k.findHeadKey(ctx, head); key != nil || err != nil {
		return key, err
	}
	return nil, cli.Newf(cli.CodeConflict, "this computer does not have the current key of your workspace titles, and no online Worker returned it").
		WithHint("start a Worker that has the key, or run \"leapmux workspace recovery-key import <file>\"")
}

// newHeadKey is headKey for a head that can be a moment old. When another device created the key,
// a Worker gets it from the Hub a moment later, so newHeadKey asks again for a few seconds.
func (k *AccountKeys) newHeadKey(ctx context.Context, head *leapmuxv1.AccountKeyHead) (*leapmuxv1.AccountMetadataKey, error) {
	for _, wait := range k.askAgain {
		if key, err := k.findHeadKey(ctx, head); key != nil || err != nil {
			return key, err
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		k.askMu.Lock()
		delete(k.asked, head.GetCurrentEpoch())
		k.askMu.Unlock()
	}
	return k.headKey(ctx, head)
}

func keyOfHead(keys []*leapmuxv1.AccountMetadataKey, head *leapmuxv1.AccountKeyHead) *leapmuxv1.AccountMetadataKey {
	for _, key := range keys {
		if key.GetEpoch() == head.GetCurrentEpoch() && seal.KeyFingerprint(key) == head.GetKeyFingerprint() {
			return key
		}
	}
	return nil
}

// keysUpTo returns the keys that may leave this computer. A key above the head never won,
// so it opens nothing, and nobody else needs it.
func keysUpTo(keys []*leapmuxv1.AccountMetadataKey, epoch uint32) []*leapmuxv1.AccountMetadataKey {
	return slices.DeleteFunc(slices.Clone(keys), func(key *leapmuxv1.AccountMetadataKey) bool { return key.GetEpoch() > epoch })
}

// StartOver creates a new key, although nothing that is reachable holds the current one. The titles
// that older keys sealed stay locked until a Worker with those keys connects again.
func (k *AccountKeys) StartOver(ctx context.Context) error {
	head, _, err := k.head(ctx)
	if err != nil {
		return err
	}
	if head == nil {
		return cli.Newf(cli.CodeNotFound, "your account has no key yet, because it has no workspace")
	}
	key, err := k.findHeadKey(ctx, head)
	if err != nil {
		return err
	}
	if key != nil {
		return cli.Newf(cli.CodeConflict, "this computer has the current key of your workspace titles, so there is no reason to start over").
			WithHint("save the key with \"leapmux workspace recovery-key export\"")
	}
	_, err = k.createKey(ctx, head, startOver)
	return err
}

// createKey creates the epoch after expected, which is nil for an account without a key. When another
// device is faster, it returns the key of that device.
func (k *AccountKeys) createKey(ctx context.Context, expected *leapmuxv1.AccountKeyHead, reason keyReason) (*leapmuxv1.AccountMetadataKey, error) {
	head, err := k.advanceKey(ctx, expected, reason)
	if err != nil {
		return nil, err
	}
	return k.newHeadKey(ctx, head)
}

// advanceKey offers the Hub a new key for the epoch after expected, and returns the head after it.
// The head has the key of this computer, or the one of another device that was faster.
//
// It stores the key before it calls the Hub. So whatever happens to the answer, this computer
// holds the key if the Hub accepted it, and an unused key does no harm. It also stores the older
// keys that an earlier write could not store, because the next command needs them for the old titles.
func (k *AccountKeys) advanceKey(ctx context.Context, expected *leapmuxv1.AccountKeyHead, reason keyReason) (*leapmuxv1.AccountKeyHead, error) {
	epoch := expected.GetCurrentEpoch() + 1
	key, err := seal.NewMetadataKey(epoch)
	if err != nil {
		return nil, err
	}
	workerIDs, err := k.workerIDs(ctx, false)
	if err != nil {
		return nil, err
	}
	// Seal first: a Worker key that differs from its pin must end the command before it
	// changes anything.
	keys, err := k.known(ctx)
	if err != nil {
		return nil, err
	}
	keys, _ = seal.MergeKeys(keys, []*leapmuxv1.AccountMetadataKey{key})
	// After a new installation of a Worker, its key differs from the pin and nothing holds the
	// old key. That is a reason to start over, so such a Worker must not stop it. It must not stop
	// a replacement either, which protects the titles from a Worker that is gone.
	envelopes, err := k.sealToWorkers(ctx, workerIDs, keysUpTo(keys, epoch), reason == firstKey)
	if err != nil {
		return nil, err
	}
	if reason == workerRemoved && len(envelopes) == 0 {
		return nil, errNoWorkerForKey
	}
	if err := k.add(ctx, keys...); err != nil {
		return nil, err
	}
	_, advanceErr := k.client.AccountKeyService().AdvanceAccountKeyEpoch(ctx, &leapmuxv1.AdvanceAccountKeyEpochRequest{
		ExpectedEpoch: expected.GetCurrentEpoch(), ExpectedKeyFingerprint: expected.GetKeyFingerprint(),
		KeyFingerprint: seal.KeyFingerprint(key), WorkerKeys: envelopes, StartOver: reason == startOver,
	})
	if advanceErr == nil {
		return &leapmuxv1.AccountKeyHead{CurrentEpoch: epoch, KeyFingerprint: seal.KeyFingerprint(key)}, nil
	}
	// The Hub can have accepted the key although its answer was lost, or another device
	// was faster. The head decides.
	head, _, err := k.head(ctx)
	if err != nil || head == nil || head.GetKeyFingerprint() == expected.GetKeyFingerprint() {
		return nil, fmt.Errorf("create the key of your workspace titles: %w", advanceErr)
	}
	return head, nil
}

// workerIDs lists the active Workers of the user, or only the online ones.
func (k *AccountKeys) workerIDs(ctx context.Context, onlineOnly bool) ([]string, error) {
	var ids []string
	page := &leapmuxv1.PageRequest{}
	for {
		resp, err := k.client.WorkerManagementService().ListWorkers(ctx, &leapmuxv1.ListWorkersRequest{Page: page})
		if err != nil {
			return nil, fmt.Errorf("list the Workers: %w", err)
		}
		for _, worker := range resp.GetWorkers() {
			if worker.GetOnline() || !onlineOnly {
				ids = append(ids, worker.GetId())
			}
		}
		next := resp.GetPage().GetNextCursor()
		if next == "" || next == page.GetCursor() {
			return ids, nil
		}
		page = &leapmuxv1.PageRequest{Cursor: next}
	}
}

// sealToWorkers seals keys to each Worker. It checks the public keys of a Worker against
// the pins of this computer first, because the Hub supplies them. The first contact stores
// the pin. When strict is true, a Worker that cannot get the keys fails the call. Otherwise the call
// skips it, and fails only when it reached no Worker because the Hub did not answer: passOn serves
// a skipped Worker later.
func (k *AccountKeys) sealToWorkers(ctx context.Context, workerIDs []string, keys []*leapmuxv1.AccountMetadataKey, strict bool) ([]*leapmuxv1.WorkerSealedAccountKey, error) {
	if len(workerIDs) == 0 {
		return nil, nil
	}
	pins, err := k.client.pinStore()
	if err != nil {
		return nil, fmt.Errorf("open the key pins: %w", err)
	}
	plaintext, err := proto.Marshal(&leapmuxv1.AccountMetadataKeyring{Keys: keys})
	if err != nil {
		return nil, err
	}
	envelopes := make([]*leapmuxv1.WorkerSealedAccountKey, 0, len(workerIDs))
	var unanswered error
	for _, workerID := range workerIDs {
		resp, err := k.client.WorkerManagementService().GetWorkerPublicKeys(ctx, &leapmuxv1.GetWorkerPublicKeysRequest{WorkerId: workerID})
		if connect.CodeOf(err) == connect.CodeNotFound {
			continue // Somebody removed the Worker since the listing.
		}
		if err != nil {
			err = fmt.Errorf("read the public keys of the Worker %s: %w", workerID, err)
			if strict {
				return nil, err
			}
			slog.Debug("the account keyring skips a Worker", "worker_id", workerID, "error", err)
			unanswered = err
			continue
		}
		commit, err := pins.Resolve(ctx, workerID, resp.GetPublicKeys())
		if err == nil && commit != nil {
			err = commit(ctx)
		}
		var envelope []byte
		if err == nil {
			envelope, err = seal.SealHybrid(resp.GetPublicKeys(), workerID, seal.PurposeAccountKeyring, plaintext)
		}
		if err != nil {
			if strict {
				return nil, err
			}
			slog.Debug("the account keyring skips a Worker", "worker_id", workerID, "error", err)
			continue
		}
		envelopes = append(envelopes, &leapmuxv1.WorkerSealedAccountKey{WorkerId: workerID, SealedKeyring: envelope})
	}
	if len(envelopes) == 0 {
		return nil, unanswered
	}
	return envelopes, nil
}

// passOn seals the keyring to Workers that lack the current key, so that the agents and the
// other devices of the user can read the titles. The command that called it already has
// what it needs, so a failure here does not fail it.
func (k *AccountKeys) passOn(ctx context.Context, head *leapmuxv1.AccountKeyHead, workerIDs []string) {
	if len(workerIDs) == 0 {
		return
	}
	if err := k.giveKeys(ctx, head, workerIDs); err != nil {
		slog.Debug("the Workers without the account key did not get it", "error", err)
	}
}

// giveKeys seals every key up to the head to the Workers. Without the key of the head it sends
// nothing, because the Hub then lists these Workers as Workers with it.
func (k *AccountKeys) giveKeys(ctx context.Context, head *leapmuxv1.AccountKeyHead, workerIDs []string) error {
	keys, err := k.known(ctx)
	if err != nil {
		return err
	}
	if keyOfHead(keys, head) == nil {
		return errKeyNotHere
	}
	envelopes, err := k.sealToWorkers(ctx, workerIDs, keysUpTo(keys, head.GetCurrentEpoch()), false)
	if err != nil || len(envelopes) == 0 {
		return err
	}
	_, err = k.client.AccountKeyService().PutWorkerSealedAccountKeys(ctx, &leapmuxv1.PutWorkerSealedAccountKeysRequest{
		ExpectedEpoch: head.GetCurrentEpoch(), ExpectedKeyFingerprint: head.GetKeyFingerprint(), WorkerKeys: envelopes,
	})
	return err
}

// askWorkersFor asks each online Worker for its keyring, once for each epoch, and keeps the keys
// that they return (see known). When the credential of this command cannot read a keyring, the
// Workers open the titles of workspaces instead, each title once, and askWorkersFor returns them by
// workspace ID. A second lookup of the same command waits for the answers of the first one, and does
// not ask again.
func (k *AccountKeys) askWorkersFor(ctx context.Context, epochs map[uint32]bool, workspaces []*leapmuxv1.Workspace) map[string]string {
	k.askMu.Lock()
	defer k.askMu.Unlock()
	news := false
	for epoch := range epochs {
		news = news || !k.asked[epoch]
		k.asked[epoch] = true
	}
	unasked := slices.DeleteFunc(slices.Clone(workspaces), func(workspace *leapmuxv1.Workspace) bool {
		_, asked := k.workerTitles[sealedTitleOf(workspace)]
		return asked
	})
	if news || k.keyringRefused && len(unasked) > 0 {
		answer := k.askWorkers(ctx, unasked)
		k.keep(ctx, answer.keys)
		k.keyringRefused = k.keyringRefused || answer.refused
		if k.keyringRefused {
			for _, workspace := range unasked {
				title, opened := answer.titles[workspace.GetId()]
				k.workerTitles[sealedTitleOf(workspace)] = workerTitle{title: title, opened: opened}
			}
		}
	}
	titles := map[string]string{}
	for _, workspace := range workspaces {
		if answer := k.workerTitles[sealedTitleOf(workspace)]; answer.opened {
			titles[workspace.GetId()] = answer.title
		}
	}
	return titles
}

// askWorkers asks each online Worker at the same time, and returns their answers together.
func (k *AccountKeys) askWorkers(ctx context.Context, workspaces []*leapmuxv1.Workspace) workerAnswer {
	workerIDs, err := k.workerIDs(ctx, true)
	if err != nil {
		slog.Debug("cannot ask the Workers for the account keys", "error", err)
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	all := workerAnswer{titles: map[string]string{}}
	var mu sync.Mutex
	var group errgroup.Group
	group.SetLimit(accountKeyWorkerLimit)
	for _, workerID := range workerIDs {
		group.Go(func() error {
			askCtx, cancel := context.WithTimeout(ctx, accountKeyWorkerTimeout)
			defer cancel()
			answer, err := k.askWorker(askCtx, workerID, workspaces)
			if err != nil {
				slog.Debug("a Worker returned no account keys", "worker_id", workerID, "error", err)
			}
			mu.Lock()
			defer mu.Unlock()
			all.keys = append(all.keys, answer.keys...)
			all.refused = all.refused || answer.refused
			maps.Copy(all.titles, answer.titles)
			locked := slices.ContainsFunc(workspaces, func(workspace *leapmuxv1.Workspace) bool {
				_, opened := all.titles[workspace.GetId()]
				return !opened
			})
			if len(answer.titles) > 0 && !locked {
				// One Worker that opens a title is enough. Every Worker refuses its keys to this
				// credential, so the other answers bring nothing new.
				stop()
			}
			return nil
		})
	}
	_ = group.Wait()
	return all
}

// askWorker asks one Worker for its keyring. Only a credential with account:write can read one. For
// another credential, the Worker opens the titles of workspaces itself, which needs workspace:read.
func (k *AccountKeys) askWorker(ctx context.Context, workerID string, workspaces []*leapmuxv1.Workspace) (workerAnswer, error) {
	userID, err := k.UserID(ctx)
	if err != nil {
		return workerAnswer{}, err
	}
	channel, err := k.openWorker(ctx, workerID)
	if err != nil {
		return workerAnswer{}, err
	}
	defer channel.Close()
	// The Worker answers with the keys and the titles of the user of the channel.
	if channel.UserID() != userID {
		return workerAnswer{}, errors.New("the channel to the Worker belongs to another user")
	}
	call := func(method string, in, out proto.Message) error {
		payload, err := proto.Marshal(in)
		if err != nil {
			return err
		}
		reply, err := channel.CallRPC(ctx, method, payload)
		if err != nil {
			return err
		}
		return proto.Unmarshal(reply.GetPayload(), out)
	}
	reply := &leapmuxv1.GetAccountKeyringResponse{}
	err = call(leapmuxv1connect.WorkerPrivateServiceGetAccountKeyringProcedure, &leapmuxv1.GetAccountKeyringRequest{}, reply)
	if err == nil {
		return workerAnswer{keys: slices.DeleteFunc(reply.GetKeyring().GetKeys(), func(key *leapmuxv1.AccountMetadataKey) bool {
			return seal.CheckMetadataKey(key) != nil
		})}, nil
	}
	if refusal, ok := errors.AsType[*channelwire.RPCError](err); !ok || refusal.Code != int32(connect.CodePermissionDenied) {
		return workerAnswer{}, err
	}
	answer := workerAnswer{refused: true}
	if len(workspaces) > 0 {
		answer.titles, err = OpenTitlesAtWorker(workspaces, call)
	}
	return answer, err
}

// ExportRecoveryKey returns the Recovery Key, which holds every key up to the head.
func (k *AccountKeys) ExportRecoveryKey(ctx context.Context) (string, error) {
	head, _, err := k.head(ctx)
	if err != nil {
		return "", err
	}
	if head == nil {
		return "", cli.Newf(cli.CodeNotFound, "your account has no Recovery Key yet, because it has no workspace")
	}
	if _, err := k.headKey(ctx, head); err != nil {
		return "", err
	}
	keys, err := k.known(ctx)
	if err != nil {
		return "", err
	}
	return seal.FormatRecoveryKey(&leapmuxv1.AccountMetadataKeyring{Keys: keysUpTo(keys, head.GetCurrentEpoch())})
}

// ImportRecoveryKey adds the keys of a Recovery Key. older reports that this computer still
// lacks the key of the head, so titles that a newer key sealed stay locked.
func (k *AccountKeys) ImportRecoveryKey(ctx context.Context, text string) (older bool, err error) {
	keyring, err := seal.ParseRecoveryKey(strings.TrimSpace(text))
	if err != nil {
		return false, cli.Wrap(cli.CodeUsage, err, "")
	}
	head, _, err := k.head(ctx)
	if err != nil {
		return false, err
	}
	if err := k.add(ctx, keyring.GetKeys()...); err != nil || head == nil {
		return false, err
	}
	if key, err := k.findHeadKey(ctx, head); key == nil || err != nil {
		return err == nil, err
	}
	if head.GetRotationRequired() {
		if err := k.replaceKey(ctx); err != nil {
			slog.Debug("the title key that a removed Worker knows stays", "error", err)
		}
		if head, _, err = k.head(ctx); err != nil {
			return false, err
		}
		if _, err := k.newHeadKey(ctx, head); err != nil {
			slog.Debug("another device replaced the title key, and no Worker returned it yet", "error", err)
			return true, nil
		}
	}
	// A Worker can have the key of the head without the older ones of this import, and nothing
	// tells which one lacks them. The other devices and the agents get them from the Workers.
	workerIDs, err := k.workerIDs(ctx, false)
	if err == nil {
		err = k.giveKeys(ctx, head, workerIDs)
	}
	if err != nil {
		return false, cli.Wrap(cli.FromError(err).Code, err, "this computer has the Recovery Key now, but your Workers did not get it").
			WithHint("run the command again")
	}
	return false, nil
}
