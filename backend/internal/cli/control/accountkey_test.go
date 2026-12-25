package control

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/controltest"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/workerkeys"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

const (
	advanceProcedure = leapmuxv1connect.AccountKeyServiceAdvanceAccountKeyEpochProcedure
	headProcedure    = leapmuxv1connect.AccountKeyServiceGetAccountKeyHeadProcedure
)

// accountKeyEnv is one computer that is signed in to a Hub.
type accountKeyEnv struct {
	hub    *controltest.AccountHub
	userID string
	keys   *AccountKeys

	mu sync.Mutex
	// held is the keyring of each Worker. asked counts the questions for it.
	held  map[string][]*leapmuxv1.AccountMetadataKey
	asked map[string]int
	// denied holds the procedures that each Worker refuses, because the credential lacks the scope.
	denied map[string][]string
	// opened holds the IDs of the workspaces whose titles each Worker had to open.
	opened map[string][]string
	// hangs makes a Worker answer nothing, and gets the reason why the command gave up on it.
	hangs map[string]chan error
	// arrives runs before each answer. It can give a Worker a key that is still on its way.
	arrives func(workerID string)
}

func newAccountKeyEnv(t *testing.T) *accountKeyEnv {
	t.Helper()
	controltest.IsolateLocalDataRoot(t)
	e := &accountKeyEnv{
		hub: controltest.NewAccountHub(t), held: map[string][]*leapmuxv1.AccountMetadataKey{}, asked: map[string]int{},
		denied: map[string][]string{}, opened: map[string][]string{}, hangs: map[string]chan error{},
	}
	e.userID = e.hub.AddUser(t, "alice")
	e.keys = e.nextCommand(t, e.userID)
	return e
}

// nextCommand returns the keys as another command of the same computer sees them, for the
// account userID.
func (e *accountKeyEnv) nextCommand(t *testing.T, userID string) *AccountKeys {
	t.Helper()
	require.NoError(t, SaveCredentials(e.hub.URL, CredentialFile{HubURL: e.hub.URL, AccessToken: controltest.Token(userID), UserID: userID}))
	client, err := NewClientOrAnonymous(e.hub.URL)
	require.NoError(t, err)
	keys := client.AccountKeys()
	keys.askAgain = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	keys.openWorker = func(_ context.Context, workerID string) (workerChannel, error) {
		return &fakeWorker{env: e, id: workerID, userID: userID}, nil
	}
	return keys
}

// fakeWorker is an open channel to a Worker of the environment.
type fakeWorker struct {
	env        *accountKeyEnv
	id, userID string
}

func (w *fakeWorker) UserID() string { return w.userID }

func (w *fakeWorker) Close() {}

func (w *fakeWorker) CallRPC(ctx context.Context, method string, payload []byte) (*leapmuxv1.InnerRpcResponse, error) {
	if gaveUp := w.env.hangs[w.id]; gaveUp != nil {
		<-ctx.Done()
		gaveUp <- ctx.Err()
		return nil, ctx.Err()
	}
	reply, err := w.answer(method, payload)
	if err != nil {
		return nil, err
	}
	body, err := proto.Marshal(reply)
	return channelwire.NewPayloadResponse(body), err
}

func (w *fakeWorker) answer(method string, payload []byte) (proto.Message, error) {
	e := w.env
	e.mu.Lock()
	defer e.mu.Unlock()
	if method == leapmuxv1connect.WorkerPrivateServiceGetAccountKeyringProcedure {
		e.asked[w.id]++
	}
	if slices.Contains(e.denied[w.id], method) {
		return nil, &channelwire.RPCError{Code: int32(connect.CodePermissionDenied), Message: "this app was not granted the permission"}
	}
	switch method {
	case leapmuxv1connect.WorkerPrivateServiceGetAccountKeyringProcedure:
		if e.arrives != nil {
			e.arrives(w.id)
		}
		held, ok := e.held[w.id]
		if !ok {
			return nil, errors.New("the Worker does not answer")
		}
		return &leapmuxv1.GetAccountKeyringResponse{Keyring: &leapmuxv1.AccountMetadataKeyring{Keys: held}}, nil
	case leapmuxv1connect.WorkerPrivateServiceOpenWorkspaceMetaProcedure:
		var in leapmuxv1.OpenWorkspaceMetaRequest
		if err := proto.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		reply := &leapmuxv1.OpenWorkspaceMetaResponse{}
		for _, sealed := range in.GetWorkspaces() {
			e.opened[w.id] = append(e.opened[w.id], sealed.GetWorkspaceId())
			reply.Workspaces = append(reply.Workspaces, &leapmuxv1.OpenedWorkspaceMeta{
				WorkspaceId: sealed.GetWorkspaceId(), Meta: seal.OpenWorkspaceMetaWithAny(e.held[w.id], w.userID, sealed.GetWorkspaceId(), sealed.GetSealedMeta()),
			})
		}
		return reply, nil
	default:
		return nil, errors.New("unexpected call: " + method)
	}
}

func (e *accountKeyEnv) addWorker(t *testing.T, online bool, held ...*leapmuxv1.AccountMetadataKey) (string, *noise.CompositeKeypair) {
	t.Helper()
	pair, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	public, err := workerkeys.Of(pair)
	require.NoError(t, err)
	workerID := e.hub.AddWorker(t, e.userID, public, online)
	if online {
		e.held[workerID] = held
	}
	return workerID, pair
}

// advance makes key the current key of the account, as another device of the user does.
func (e *accountKeyEnv) advance(t *testing.T, key *leapmuxv1.AccountMetadataKey, startOver bool) {
	t.Helper()
	service := e.keys.client.AccountKeyService()
	resp, err := service.GetAccountKeyHead(t.Context(), &leapmuxv1.GetAccountKeyHeadRequest{})
	require.NoError(t, err)
	require.Equal(t, key.GetEpoch(), resp.GetHead().GetCurrentEpoch()+1)
	_, err = service.AdvanceAccountKeyEpoch(t.Context(), &leapmuxv1.AdvanceAccountKeyEpochRequest{
		ExpectedEpoch: resp.GetHead().GetCurrentEpoch(), ExpectedKeyFingerprint: resp.GetHead().GetKeyFingerprint(),
		KeyFingerprint: seal.KeyFingerprint(key), StartOver: startOver,
	})
	require.NoError(t, err)
}

func (e *accountKeyEnv) head(t *testing.T) *leapmuxv1.AccountKeyHead {
	t.Helper()
	resp, err := e.keys.client.AccountKeyService().GetAccountKeyHead(t.Context(), &leapmuxv1.GetAccountKeyHeadRequest{})
	require.NoError(t, err)
	return resp.GetHead()
}

// keyringOf opens the newest envelope that the Hub holds for a Worker.
func (e *accountKeyEnv) keyringOf(t *testing.T, workerID string, pair *noise.CompositeKeypair) []string {
	t.Helper()
	rows, err := e.hub.Store.AccountKeys().ListEnvelopes(t.Context(), userid.MustNew(e.userID), workerID)
	require.NoError(t, err)
	if len(rows) == 0 {
		return nil
	}
	plaintext, err := seal.OpenHybrid(pair, workerID, seal.PurposeAccountKeyring, rows[len(rows)-1].SealedKeyring)
	require.NoError(t, err)
	var keyring leapmuxv1.AccountMetadataKeyring
	require.NoError(t, proto.Unmarshal(plaintext, &keyring))
	return fingerprints(keyring.GetKeys()...)
}

func (e *accountKeyEnv) stored(t *testing.T, keys *AccountKeys) []string {
	t.Helper()
	path, err := keys.path(t.Context())
	require.NoError(t, err)
	stored, err := readAccountKeys(path)
	require.NoError(t, err)
	return fingerprints(stored...)
}

func fingerprints(keys ...*leapmuxv1.AccountMetadataKey) []string {
	return store.MapSlice(keys, seal.KeyFingerprint)
}

func newKey(t *testing.T, epoch uint32) *leapmuxv1.AccountMetadataKey {
	t.Helper()
	key, err := seal.NewMetadataKey(epoch)
	require.NoError(t, err)
	return key
}

func sealedWorkspace(t *testing.T, key *leapmuxv1.AccountMetadataKey, userID, workspaceID, title string) *leapmuxv1.Workspace {
	t.Helper()
	envelope, err := seal.SealWorkspaceMeta(key, userID, workspaceID, &leapmuxv1.WorkspacePrivateMeta{Title: title})
	require.NoError(t, err)
	return &leapmuxv1.Workspace{Id: workspaceID, CreatedBy: userID, SealedMeta: envelope}
}

func requireImportHint(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	failure := cli.FromError(err)
	assert.Equal(t, cli.CodeConflict, failure.Code)
	require.Len(t, failure.Hints, 1)
	assert.Contains(t, failure.Hints[0], "leapmux workspace recovery-key import")
}

func TestAccountKeys_AStoredKeyAsksNoWorker(t *testing.T) {
	e := newAccountKeyEnv(t)
	key := newKey(t, 1)
	e.advance(t, key, false)
	workerID, _ := e.addWorker(t, true, key)
	err := e.keys.add(t.Context(), key)
	require.NoError(t, err)

	got, err := e.nextCommand(t, e.userID).EnsureKeyring(t.Context())
	require.NoError(t, err)
	assert.True(t, proto.Equal(key, got))
	assert.Zero(t, e.asked[workerID])
}

func TestAccountKeys_AMissingKeyComesFromAnOnlineWorker(t *testing.T) {
	e := newAccountKeyEnv(t)
	key := newKey(t, 1)
	e.advance(t, key, false)
	silent, _ := e.addWorker(t, true)
	delete(e.held, silent)
	holder, _ := e.addWorker(t, true, key)
	offline, _ := e.addWorker(t, false)

	got, err := e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err, "a Worker that does not answer cannot stop the others")
	assert.True(t, proto.Equal(key, got))
	assert.Equal(t, map[string]int{silent: 1, holder: 1}, e.asked, "an offline Worker cannot answer, so nobody asks it")
	assert.Zero(t, e.asked[offline])

	path, err := e.keys.path(t.Context())
	require.NoError(t, err)
	state, err := StateDir()
	require.NoError(t, err)
	host, err := HubHost(e.hub.URL)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(state, "account-keys", host, e.userID+".json"), path)
	info, err := os.Stat(path)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	_, err = e.nextCommand(t, e.userID).EnsureKeyring(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, e.asked[holder], "the next command reads the file")
}

func TestAccountKeys_TheFirstCommandCreatesTheKeyForEveryWorker(t *testing.T) {
	e := newAccountKeyEnv(t)
	online, onlinePair := e.addWorker(t, true)
	offline, offlinePair := e.addWorker(t, false)

	key, err := e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, 1, key.GetEpoch())
	head := e.head(t)
	assert.EqualValues(t, 1, head.GetCurrentEpoch())
	assert.Equal(t, seal.KeyFingerprint(key), head.GetKeyFingerprint())
	assert.Equal(t, fingerprints(key), e.stored(t, e.keys))
	assert.Equal(t, fingerprints(key), e.keyringOf(t, online, onlinePair))
	assert.Equal(t, fingerprints(key), e.keyringOf(t, offline, offlinePair), "an offline Worker gets its envelope when it connects")

	again, err := e.nextCommand(t, e.userID).EnsureKeyring(t.Context())
	require.NoError(t, err)
	assert.True(t, proto.Equal(key, again))
	assert.Equal(t, 1, e.hub.Calls(advanceProcedure))
}

func TestAccountKeys_WithoutAnOnlineWorkerACommandThatSealsPointsAtTheRecoveryKey(t *testing.T) {
	e := newAccountKeyEnv(t)
	e.advance(t, newKey(t, 1), false)
	offline, _ := e.addWorker(t, false)

	_, err := e.keys.SealTitle(t.Context(), "ws-1", "Title")
	requireImportHint(t, err)
	assert.Zero(t, e.asked[offline])
	assert.Equal(t, 1, e.hub.Calls(advanceProcedure), "the command must not replace a key that it cannot read")
}

func TestAccountKeys_EachAccountHasItsOwnFile(t *testing.T) {
	e := newAccountKeyEnv(t)
	alice, err := e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err)
	bobID := e.hub.AddUser(t, "bob")
	bobKeys := e.nextCommand(t, bobID)
	bob, err := bobKeys.EnsureKeyring(t.Context())
	require.NoError(t, err)

	assert.NotEqual(t, seal.KeyFingerprint(alice), seal.KeyFingerprint(bob))
	assert.Equal(t, fingerprints(alice), e.stored(t, e.keys))
	assert.Equal(t, fingerprints(bob), e.stored(t, bobKeys))

	require.NoError(t, DeleteAccountKeys(e.hub.URL))
	assert.Empty(t, e.stored(t, e.keys))
	assert.Empty(t, e.stored(t, bobKeys))
	require.NoError(t, DeleteAccountKeys(e.hub.URL), "a second sign-out finds nothing to delete")
}

// After a restore of the Hub, another device can have created the same epoch again.
func TestAccountKeys_AnotherKeyOfTheSameEpochDoesNotCount(t *testing.T) {
	e := newAccountKeyEnv(t)
	lost, current := newKey(t, 1), newKey(t, 1)
	e.advance(t, current, false)
	err := e.keys.add(t.Context(), lost)
	require.NoError(t, err)
	e.addWorker(t, true, current)

	got, err := e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err)
	assert.True(t, proto.Equal(current, got))
	assert.ElementsMatch(t, fingerprints(lost, current), e.stored(t, e.keys), "the other key can still open a title")

	titles, err := e.nextCommand(t, e.userID).OpenTitles(t.Context(), []*leapmuxv1.Workspace{
		sealedWorkspace(t, lost, e.userID, "ws-lost", "Before the restore"), sealedWorkspace(t, current, e.userID, "ws-current", "After it"),
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"ws-lost": "Before the restore", "ws-current": "After it"}, titles)
}

func TestAccountKeys_AnOlderKeyOpensOnlyTheOldTitles(t *testing.T) {
	e := newAccountKeyEnv(t)
	first, second := newKey(t, 1), newKey(t, 2)
	e.advance(t, first, false)
	e.advance(t, second, true)
	workerID, _ := e.addWorker(t, true, first)
	recoveryKey, err := seal.FormatRecoveryKey(&leapmuxv1.AccountMetadataKeyring{Keys: []*leapmuxv1.AccountMetadataKey{first}})
	require.NoError(t, err)

	older, err := e.keys.ImportRecoveryKey(t.Context(), " "+recoveryKey+"\n")
	require.NoError(t, err)
	assert.True(t, older)
	assert.Equal(t, fingerprints(first), e.stored(t, e.keys), "the older key still opens the old titles")
	assert.Equal(t, 1, e.asked[workerID], "a Worker can have the current key")

	command := e.nextCommand(t, e.userID)
	workspaces := []*leapmuxv1.Workspace{
		sealedWorkspace(t, first, e.userID, "ws-old", "Old"), sealedWorkspace(t, second, e.userID, "ws-new", "New"),
		sealedWorkspace(t, first, "another-owner", "ws-foreign", "Foreign"), {Id: "ws-damaged", CreatedBy: e.userID, SealedMeta: []byte("no envelope")},
	}
	for range 2 {
		titles, err := command.OpenTitles(t.Context(), workspaces)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"ws-old": "Old"}, titles)
	}
	_, err = command.SealTitle(t.Context(), "ws-old", "Renamed")
	requireImportHint(t, err)
	assert.Equal(t, 2, e.asked[workerID], "one command asks a Worker once for an epoch")
	assert.Empty(t, e.opened, "a credential that can read the keyring opens the titles itself")
}

// One command looks two titles up at the same time, and both need the key that a Worker returns.
func TestAccountKeys_TwoLookupsOfOneCommandShareTheAnswerOfTheWorker(t *testing.T) {
	e := newAccountKeyEnv(t)
	key := newKey(t, 1)
	e.advance(t, key, false)
	workerID, _ := e.addWorker(t, true, key)
	command := e.nextCommand(t, e.userID)
	asking, answer := make(chan struct{}), make(chan struct{})
	open := command.openWorker
	command.openWorker = func(ctx context.Context, id string) (workerChannel, error) {
		close(asking)
		<-answer
		return open(ctx, id)
	}
	lookup := func(id string) <-chan map[string]string {
		found := make(chan map[string]string, 1)
		workspaces := []*leapmuxv1.Workspace{sealedWorkspace(t, key, e.userID, id, "Title of "+id)}
		go func() {
			titles, err := command.OpenTitles(context.Background(), workspaces)
			assert.NoError(t, err)
			found <- titles
		}()
		return found
	}
	first := lookup("ws-1")
	<-asking
	second := lookup("ws-2")
	select {
	case titles := <-second:
		assert.Failf(t, "the second lookup did not wait", "it answered %v", titles)
	case <-time.After(50 * time.Millisecond):
	}
	close(answer)
	assert.Equal(t, map[string]string{"ws-1": "Title of ws-1"}, <-first)
	if !t.Failed() {
		assert.Equal(t, map[string]string{"ws-2": "Title of ws-2"}, <-second)
	}
	assert.Equal(t, 1, e.asked[workerID])
}

func TestAccountKeys_ALostAnswerWithACommitKeepsTheNewKey(t *testing.T) {
	e := newAccountKeyEnv(t)
	restore := e.hub.LoseAnswer(advanceProcedure, true)
	key, err := e.keys.EnsureKeyring(t.Context())
	restore()
	require.NoError(t, err, "the head of the Hub states that this key won")
	assert.Equal(t, seal.KeyFingerprint(key), e.head(t).GetKeyFingerprint())
	assert.Equal(t, fingerprints(key), e.stored(t, e.keys))
}

func TestAccountKeys_ALostRequestEndsTheCommandAndTheNextOneCreatesTheKey(t *testing.T) {
	e := newAccountKeyEnv(t)
	restore := e.hub.LoseAnswer(advanceProcedure, false)
	_, err := e.keys.EnsureKeyring(t.Context())
	restore()
	require.Error(t, err)
	assert.Nil(t, e.head(t))
	unused := e.stored(t, e.keys)
	require.Len(t, unused, 1, "the key is on disk before the Hub hears of it")

	workerID, pair := e.addWorker(t, true)
	next := e.nextCommand(t, e.userID)
	key, err := next.EnsureKeyring(t.Context())
	require.NoError(t, err)
	assert.Equal(t, seal.KeyFingerprint(key), e.head(t).GetKeyFingerprint())
	assert.NotContains(t, unused, seal.KeyFingerprint(key))
	assert.Contains(t, e.keyringOf(t, workerID, pair), seal.KeyFingerprint(key))
}

// Nobody holds the file lock during a call to the Hub.
func TestAccountKeys_AHubThatHangsBlocksNoOtherCommand(t *testing.T) {
	e := newAccountKeyEnv(t)
	arrived, release := make(chan struct{}), make(chan struct{})
	restore := e.hub.Intercept(advanceProcedure, func(w http.ResponseWriter, _ *http.Request, _ http.Handler) {
		close(arrived)
		<-release
		http.Error(w, "no answer", http.StatusServiceUnavailable)
	})
	defer restore()
	done := make(chan error, 1)
	go func() {
		_, err := e.keys.EnsureKeyring(context.Background())
		done <- err
	}()
	ctx := testutil.DeadlineContext(t)
	testutil.Receive(t, arrived, "the call that hangs")

	other := newKey(t, 1)
	next := e.nextCommand(t, e.userID)
	require.NoError(t, next.add(ctx, other))
	assert.Len(t, e.stored(t, next), 2)
	close(release)
	require.Error(t, testutil.Receive(t, done, "the end of the first command"))
}

func TestAccountKeys_TwoCommandsLoseNoKeyOfEachOther(t *testing.T) {
	e := newAccountKeyEnv(t)
	const count = 8
	want := make([]string, count)
	var group sync.WaitGroup
	for i := range count {
		key := newKey(t, uint32(i+1))
		want[i] = seal.KeyFingerprint(key)
		command := e.nextCommand(t, e.userID)
		group.Go(func() {
			err := command.add(context.Background(), key)
			assert.NoError(t, err)
		})
	}
	group.Wait()
	assert.Equal(t, want, e.stored(t, e.keys), "the file holds every key in the order of the epochs")
}

func TestAccountKeys_AChangedWorkerKeyGetsNoEnvelope(t *testing.T) {
	e := newAccountKeyEnv(t)
	workerID, _ := e.addWorker(t, true)
	pins, err := NewPinStore(e.hub.URL)
	require.NoError(t, err)
	commit, err := pins.Resolve(t.Context(), workerID, workerkeystest.Keys(workerkeystest.SeededWorkerFill))
	require.NoError(t, err)
	require.NoError(t, commit(t.Context()))

	_, err = e.keys.EnsureKeyring(t.Context())
	require.Error(t, err)
	assert.Zero(t, e.hub.Calls(advanceProcedure))
	assert.Empty(t, e.stored(t, e.keys), "the command changed nothing")

	// The account has a key now. The command still works, and the changed Worker gets no key.
	key := newKey(t, 1)
	e.advance(t, key, false)
	err = e.keys.add(t.Context(), key)
	require.NoError(t, err)
	_, err = e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err)
	assert.Zero(t, e.hub.Calls(leapmuxv1connect.AccountKeyServicePutWorkerSealedAccountKeysProcedure))
}

func TestAccountKeys_AWorkerWithoutTheKeyGetsItFromTheNextCommand(t *testing.T) {
	e := newAccountKeyEnv(t)
	key, err := e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err)
	above := newKey(t, 2)
	err = e.keys.add(t.Context(), above)
	require.NoError(t, err)
	workerID, pair := e.addWorker(t, true)

	restore := e.hub.LoseAnswer(leapmuxv1connect.AccountKeyServicePutWorkerSealedAccountKeysProcedure, false)
	_, err = e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err, "the command has its own key, so a failure here does not fail it")
	restore()
	assert.Empty(t, e.keyringOf(t, workerID, pair))

	_, err = e.nextCommand(t, e.userID).EnsureKeyring(t.Context())
	require.NoError(t, err)
	assert.Equal(t, fingerprints(key), e.keyringOf(t, workerID, pair), "a key above the head never leaves this computer")
}

func TestAccountKeys_AnImportPassesTheOlderKeysOnToEveryWorker(t *testing.T) {
	e := newAccountKeyEnv(t)
	first, second := newKey(t, 1), newKey(t, 2)
	e.advance(t, first, false)
	e.advance(t, second, true)
	err := e.keys.add(t.Context(), second)
	require.NoError(t, err)
	online, onlinePair := e.addWorker(t, true)
	offline, offlinePair := e.addWorker(t, false)
	_, err = e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err)
	require.Equal(t, fingerprints(second), e.keyringOf(t, online, onlinePair))

	recoveryKey, err := seal.FormatRecoveryKey(&leapmuxv1.AccountMetadataKeyring{Keys: []*leapmuxv1.AccountMetadataKey{first}})
	require.NoError(t, err)
	older, err := e.keys.ImportRecoveryKey(t.Context(), recoveryKey)
	require.NoError(t, err)
	assert.False(t, older, "this computer has the current key")
	assert.Equal(t, fingerprints(first, second), e.keyringOf(t, online, onlinePair))
	assert.Equal(t, fingerprints(first, second), e.keyringOf(t, offline, offlinePair))

	_, err = e.keys.ImportRecoveryKey(t.Context(), recoveryKey)
	require.NoError(t, err)
	assert.Equal(t, fingerprints(first, second), e.keyringOf(t, online, onlinePair), "a repeated import changes nothing")
}

// Nothing else gives the older keys to a Worker that has the current one, so the command must say
// that they did not arrive, and a second run must send them.
func TestAccountKeys_AnImportThatNoWorkerGotCanRunAgain(t *testing.T) {
	e := newAccountKeyEnv(t)
	first, second := newKey(t, 1), newKey(t, 2)
	e.advance(t, first, false)
	e.advance(t, second, true)
	err := e.keys.add(t.Context(), second)
	require.NoError(t, err)
	worker, pair := e.addWorker(t, true)
	_, err = e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err)
	recoveryKey, err := seal.FormatRecoveryKey(&leapmuxv1.AccountMetadataKeyring{Keys: []*leapmuxv1.AccountMetadataKey{first}})
	require.NoError(t, err)

	restore := e.hub.LoseAnswer(leapmuxv1connect.AccountKeyServicePutWorkerSealedAccountKeysProcedure, false)
	_, err = e.nextCommand(t, e.userID).ImportRecoveryKey(t.Context(), recoveryKey)
	restore()
	require.ErrorContains(t, err, "this computer has the Recovery Key now, but your Workers did not get it")
	assert.Equal(t, fingerprints(first, second), e.stored(t, e.keys))

	_, err = e.nextCommand(t, e.userID).ImportRecoveryKey(t.Context(), recoveryKey)
	require.NoError(t, err)
	assert.Equal(t, fingerprints(first, second), e.keyringOf(t, worker, pair))
}

// The computer has neither key of the account, and the Recovery Key holds only the older one.
func TestAccountKeys_AnImportGetsTheCurrentKeyFromAWorker(t *testing.T) {
	e := newAccountKeyEnv(t)
	first, second := newKey(t, 1), newKey(t, 2)
	e.advance(t, first, false)
	e.advance(t, second, true)
	worker, pair := e.addWorker(t, true, second)
	recoveryKey, err := seal.FormatRecoveryKey(&leapmuxv1.AccountMetadataKeyring{Keys: []*leapmuxv1.AccountMetadataKey{first}})
	require.NoError(t, err)
	older, err := e.keys.ImportRecoveryKey(t.Context(), recoveryKey)
	require.NoError(t, err)
	assert.False(t, older)
	assert.Equal(t, fingerprints(first, second), e.stored(t, e.keys))
	assert.Equal(t, fingerprints(first, second), e.keyringOf(t, worker, pair))
}

func TestAccountKeys_RecoveryKeyExport(t *testing.T) {
	e := newAccountKeyEnv(t)
	_, err := e.keys.ExportRecoveryKey(t.Context())
	require.Error(t, err)
	assert.Equal(t, cli.CodeNotFound, cli.FromError(err).Code)

	key, err := e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err)
	err = e.keys.add(t.Context(), newKey(t, 2))
	require.NoError(t, err)
	text, err := e.keys.ExportRecoveryKey(t.Context())
	require.NoError(t, err)
	keyring, err := seal.ParseRecoveryKey(text)
	require.NoError(t, err)
	assert.Equal(t, fingerprints(key), fingerprints(keyring.GetKeys()...), "a key that never won opens nothing")

	require.NoError(t, DeleteAccountKeys(e.hub.URL))
	_, err = e.nextCommand(t, e.userID).ExportRecoveryKey(t.Context())
	requireImportHint(t, err)

	changed := []byte(text)
	changed[len(changed)-1] ^= 1
	for _, invalid := range []string{"", "LMXR1-", string(changed)} {
		_, err = e.keys.ImportRecoveryKey(t.Context(), invalid)
		require.Error(t, err, invalid)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
	}
}

func TestAccountKeys_AnImportBeforeTheFirstWorkspaceStoresTheKey(t *testing.T) {
	e := newAccountKeyEnv(t)
	key := newKey(t, 1)
	recoveryKey, err := seal.FormatRecoveryKey(&leapmuxv1.AccountMetadataKeyring{Keys: []*leapmuxv1.AccountMetadataKey{key}})
	require.NoError(t, err)
	older, err := e.keys.ImportRecoveryKey(t.Context(), recoveryKey)
	require.NoError(t, err)
	assert.False(t, older, "the account has no current key that could be newer")
	assert.Equal(t, fingerprints(key), e.stored(t, e.keys))
}

func TestAccountKeys_ADamagedFileFailsWithoutItsContent(t *testing.T) {
	e := newAccountKeyEnv(t)
	path, err := e.keys.path(t.Context())
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	for _, content := range []string{`{"keys":[{"epoch":1,"material":"c2VjcmV0"}]}`, `{"keys":[{"epoch":"c2VjcmV0"`, ""} {
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		_, err := e.keys.known(t.Context())
		require.ErrorContains(t, err, "damaged")
		assert.NotContains(t, err.Error(), "c2VjcmV0")
		err = e.keys.add(t.Context(), newKey(t, 1))
		require.ErrorContains(t, err, "damaged")
		after, readErr := os.ReadFile(path)
		require.NoError(t, readErr)
		assert.Equal(t, content, string(after), "the command must not overwrite a file that it cannot read")
	}
}

func TestAccountKeys_AUserIDFromTheHubCannotLeaveTheDirectory(t *testing.T) {
	controltest.IsolateLocalDataRoot(t)
	for _, userID := range []string{"../other", `a\b`, ".", "a/b", "a.json"} {
		client := &HubClient{HubURL: "https://hub.example", UserID: userID}
		_, err := client.AccountKeys().path(t.Context())
		require.Error(t, err, userID)
		assert.Equal(t, cli.CodeInternal, cli.FromError(err).Code)
	}
}

func TestAccountKeys_StartOverCreatesTheNextEpochForEveryWorker(t *testing.T) {
	e := newAccountKeyEnv(t)
	oldest, lost := newKey(t, 1), newKey(t, 2)
	e.advance(t, oldest, false)
	e.advance(t, lost, true)
	err := e.keys.add(t.Context(), oldest)
	require.NoError(t, err)
	online, onlinePair := e.addWorker(t, true, oldest)
	offline, offlinePair := e.addWorker(t, false)

	require.NoError(t, e.keys.StartOver(t.Context()))
	head := e.head(t)
	assert.EqualValues(t, 3, head.GetCurrentEpoch())
	assert.Equal(t, 1, e.asked[online], "a Worker can still hold the key")
	stored := e.stored(t, e.keys)
	assert.Equal(t, []string{seal.KeyFingerprint(oldest), head.GetKeyFingerprint()}, stored, "the keys of this computer stay")
	assert.Equal(t, stored, e.keyringOf(t, online, onlinePair))
	assert.Equal(t, stored, e.keyringOf(t, offline, offlinePair))

	key, err := e.nextCommand(t, e.userID).EnsureKeyring(t.Context())
	require.NoError(t, err)
	assert.Equal(t, head.GetKeyFingerprint(), seal.KeyFingerprint(key))
}

func TestAccountKeys_StartOverRefusesAReachableKey(t *testing.T) {
	e := newAccountKeyEnv(t)
	err := e.keys.StartOver(t.Context())
	require.Error(t, err)
	assert.Equal(t, cli.CodeNotFound, cli.FromError(err).Code, "an account without a key has nothing to give up")

	key := newKey(t, 1)
	e.advance(t, key, false)
	e.addWorker(t, true, key)
	for _, place := range []string{"an online Worker", "this computer"} {
		err := e.nextCommand(t, e.userID).StartOver(t.Context())
		require.Error(t, err, place)
		assert.Equal(t, cli.CodeConflict, cli.FromError(err).Code, place)
	}
	assert.EqualValues(t, 1, e.head(t).GetCurrentEpoch())
}

// A Worker that was installed again has another key than its pin, and the old key of the titles went
// with its data. It must not stop the way out.
func TestAccountKeys_StartOverSkipsAWorkerWhoseKeyChanged(t *testing.T) {
	e := newAccountKeyEnv(t)
	changed, _ := e.addWorker(t, true)
	kept, keptPair := e.addWorker(t, true)
	pins, err := e.keys.client.pinStore()
	require.NoError(t, err)
	other, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	public, err := workerkeys.Of(other)
	require.NoError(t, err)
	commit, err := pins.Resolve(t.Context(), changed, public)
	require.NoError(t, err)
	require.NoError(t, commit(t.Context()))
	e.advance(t, newKey(t, 1), false)

	require.NoError(t, e.keys.StartOver(t.Context()))
	assert.Equal(t, []string{e.head(t).GetKeyFingerprint()}, e.keyringOf(t, kept, keptPair))
	rows, err := e.hub.Store.AccountKeys().ListEnvelopes(t.Context(), userid.MustNew(e.userID), changed)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestAccountKeys_StartOverReadsTheHeadAfterALostAnswer(t *testing.T) {
	for _, committed := range []bool{true, false} {
		e := newAccountKeyEnv(t)
		e.advance(t, newKey(t, 1), false)
		restore := e.hub.LoseAnswer(advanceProcedure, committed)
		err := e.keys.StartOver(t.Context())
		restore()
		if committed {
			require.NoError(t, err)
			assert.EqualValues(t, 2, e.head(t).GetCurrentEpoch())
			continue
		}
		require.ErrorContains(t, err, "create the key of your workspace titles")
		assert.EqualValues(t, 1, e.head(t).GetCurrentEpoch())
		require.NoError(t, e.nextCommand(t, e.userID).StartOver(t.Context()), "a second run begins again")
	}
}

// removalEnv is an account with a key, a Worker that goes away, and one that stays.
func removalEnv(t *testing.T) (e *accountKeyEnv, key *leapmuxv1.AccountMetadataKey, gone, kept string, keptPair *noise.CompositeKeypair) {
	t.Helper()
	e = newAccountKeyEnv(t)
	gone, _ = e.addWorker(t, true)
	kept, keptPair = e.addWorker(t, false)
	key, err := e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err)
	e.keys = e.nextCommand(t, e.userID)
	return e, key, gone, kept, keptPair
}

func (e *accountKeyEnv) envelopes(t *testing.T, workerID string) int {
	t.Helper()
	rows, err := e.hub.Store.AccountKeys().ListEnvelopes(t.Context(), userid.MustNew(e.userID), workerID)
	require.NoError(t, err)
	return len(rows)
}

// deregister removes a Worker without a replacement of the title key, as a device without the key does.
func (e *accountKeyEnv) deregister(t *testing.T, workerID string) {
	t.Helper()
	rows, err := e.hub.Store.Workers().Deregister(t.Context(), store.DeregisterWorkerParams{ID: workerID, RegisteredBy: userid.MustNew(e.userID)})
	assert.NoError(t, err)
	assert.EqualValues(t, 1, rows)
}

func TestRemoveWorker_ReplacesTheKeyThatTheWorkerKnows(t *testing.T) {
	e, key, gone, kept, keptPair := removalEnv(t)
	result, err := e.keys.client.RemoveWorker(t.Context(), gone)
	require.NoError(t, err)
	assert.Equal(t, TitleKeyResult{}, result)

	head := e.head(t)
	assert.EqualValues(t, 2, head.GetCurrentEpoch())
	assert.False(t, head.GetRotationRequired())
	assert.Equal(t, []string{seal.KeyFingerprint(key), head.GetKeyFingerprint()}, e.stored(t, e.keys), "the keyring only grows")
	assert.Equal(t, []string{seal.KeyFingerprint(key), head.GetKeyFingerprint()}, e.keyringOf(t, kept, keptPair))
	assert.Zero(t, e.envelopes(t, gone), "the removed Worker gets nothing")
	assert.Equal(t, 2, e.hub.Calls(advanceProcedure))
}

// The Worker that goes away can be the only one that is online and has the key.
func TestRemoveWorker_GetsTheKeyFromTheWorkerThatGoesAway(t *testing.T) {
	e := newAccountKeyEnv(t)
	key := newKey(t, 1)
	e.advance(t, key, false)
	gone, _ := e.addWorker(t, true, key)
	kept, keptPair := e.addWorker(t, false)

	result, err := e.keys.client.RemoveWorker(t.Context(), gone)
	require.NoError(t, err)
	assert.Equal(t, TitleKeyResult{}, result)
	assert.Equal(t, 1, e.asked[gone])
	assert.Equal(t, []string{seal.KeyFingerprint(key), e.head(t).GetKeyFingerprint()}, e.keyringOf(t, kept, keptPair))
}

func TestRemoveWorker_WithoutAnyKeyThereIsNothingToReplace(t *testing.T) {
	e := newAccountKeyEnv(t)
	gone, _ := e.addWorker(t, true)
	result, err := e.keys.client.RemoveWorker(t.Context(), gone)
	require.NoError(t, err)
	assert.Equal(t, TitleKeyResult{}, result)
	assert.Nil(t, e.head(t))
	assert.Zero(t, e.asked[gone])
}

func TestRemoveWorker_WithoutTheKeyTheWorkerIsGoneNevertheless(t *testing.T) {
	e := newAccountKeyEnv(t)
	e.advance(t, newKey(t, 1), false)
	gone, _ := e.addWorker(t, false)
	e.addWorker(t, true)

	result, err := e.keys.client.RemoveWorker(t.Context(), gone)
	require.NoError(t, err)
	failure := cli.FromError(result.Err)
	assert.Equal(t, "The Worker was removed, but the title key did not change, because this computer does not have it.", failure.Message)
	assert.Equal(t, []string{"leapmux workspace recovery-key import <file>"}, failure.Hints)
	assert.Equal(t, cli.ExitFailure, cli.ExitCode(failure.Code))
	assert.True(t, e.head(t).GetRotationRequired(), "the next client that has the key replaces it")
	_, err = e.keys.client.RemoveWorker(t.Context(), gone)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

func TestRemoveWorker_WithoutAnotherWorkerTheKeyStays(t *testing.T) {
	for name, changed := range map[string]bool{"no other Worker": false, "a Worker whose key differs from its pin": true} {
		t.Run(name, func(t *testing.T) {
			e := newAccountKeyEnv(t)
			gone, _ := e.addWorker(t, true)
			key, err := e.keys.EnsureKeyring(t.Context())
			require.NoError(t, err)
			if changed {
				other, _ := e.addWorker(t, true)
				pins, err := e.keys.client.pinStore()
				require.NoError(t, err)
				commit, err := pins.Resolve(t.Context(), other, workerkeystest.Keys(workerkeystest.SeededWorkerFill))
				require.NoError(t, err)
				require.NoError(t, commit(t.Context()))
			}
			result, err := e.keys.client.RemoveWorker(t.Context(), gone)
			require.NoError(t, err)
			require.NoError(t, result.Err)
			assert.Contains(t, result.Notice, "stays until you add a Worker")
			assert.Equal(t, fingerprints(key), e.stored(t, e.keys), "no useless key stays on this computer")
			assert.EqualValues(t, 1, e.head(t).GetCurrentEpoch())
		})
	}
}

// anotherDeviceWins makes winner the key of the head just before the next advance of this computer.
// The Worker kept gets it from the Hub, and it returns it after the given number of questions.
func (e *accountKeyEnv) anotherDeviceWins(t *testing.T, kept string, pair *noise.CompositeKeypair, replaced, winner *leapmuxv1.AccountMetadataKey, questions int) {
	t.Helper()
	public, err := workerkeys.Of(pair)
	require.NoError(t, err)
	keyring, err := proto.Marshal(&leapmuxv1.AccountMetadataKeyring{Keys: []*leapmuxv1.AccountMetadataKey{replaced, winner}})
	require.NoError(t, err)
	envelope, err := seal.SealHybrid(public, kept, seal.PurposeAccountKeyring, keyring)
	require.NoError(t, err)
	var once sync.Once
	t.Cleanup(e.hub.Intercept(advanceProcedure, func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		once.Do(func() {
			assert.NoError(t, e.hub.Store.RunInTransaction(t.Context(), func(tx store.Store) error {
				_, err := store.AdvanceAccountKey(t.Context(), tx, store.AccountKeyAdvance{
					UserID: userid.MustNew(e.userID), ExpectedEpoch: replaced.GetEpoch(), ExpectedKeyFingerprint: seal.KeyFingerprint(replaced),
					KeyFingerprint: seal.KeyFingerprint(winner), Envelopes: []store.WorkerEnvelope{{WorkerID: kept, SealedKeyring: envelope}},
				})
				return err
			}))
			e.mu.Lock()
			defer e.mu.Unlock()
			e.arrives = func(workerID string) {
				if workerID == kept && e.asked[kept] > questions {
					e.held[kept] = []*leapmuxv1.AccountMetadataKey{replaced, winner}
				}
			}
		})
		next.ServeHTTP(w, r)
	}))
}

func TestRemoveWorker_AnotherDeviceWasFaster(t *testing.T) {
	e, key, gone, kept, keptPair := removalEnv(t)
	winner := newKey(t, 2)
	e.anotherDeviceWins(t, kept, keptPair, key, winner, 0)
	result, err := e.keys.client.RemoveWorker(t.Context(), gone)
	require.NoError(t, err)
	assert.Equal(t, TitleKeyResult{}, result, "the head of the Hub decides")
	assert.Equal(t, seal.KeyFingerprint(winner), e.head(t).GetKeyFingerprint())
}

// The open app of the user reacts to the same removal. Its new key reaches the Worker a moment later.
func TestAccountKeys_ATitleWriteWaitsForTheKeyOfAnotherDevice(t *testing.T) {
	e := newAccountKeyEnv(t)
	key, winner := newKey(t, 1), newKey(t, 2)
	e.advance(t, key, false)
	gone, _ := e.addWorker(t, false)
	kept, keptPair := e.addWorker(t, true, key)
	_, err := e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err)
	_, err = e.keys.client.WorkerManagementService().DeregisterWorker(t.Context(), &leapmuxv1.DeregisterWorkerRequest{WorkerId: gone})
	require.NoError(t, err)

	e.anotherDeviceWins(t, kept, keptPair, key, winner, e.asked[kept]+2)
	sealed, err := e.nextCommand(t, e.userID).SealTitle(t.Context(), "ws-1", "Title")
	require.NoError(t, err)
	assert.NotNil(t, seal.OpenWorkspaceMetaWithAny([]*leapmuxv1.AccountMetadataKey{winner}, e.userID, "ws-1", sealed))
}

func TestAccountKeys_AnImportDuringTheReplacementOfAnotherDevice(t *testing.T) {
	e := newAccountKeyEnv(t)
	old, current, winner := newKey(t, 1), newKey(t, 2), newKey(t, 3)
	e.advance(t, old, false)
	e.advance(t, current, true)
	gone, _ := e.addWorker(t, false)
	kept, keptPair := e.addWorker(t, true, current)
	_, err := e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err)
	_, err = e.keys.client.WorkerManagementService().DeregisterWorker(t.Context(), &leapmuxv1.DeregisterWorkerRequest{WorkerId: gone})
	require.NoError(t, err)

	e.anotherDeviceWins(t, kept, keptPair, current, winner, e.asked[kept]+1)
	recoveryKey, err := seal.FormatRecoveryKey(&leapmuxv1.AccountMetadataKeyring{Keys: []*leapmuxv1.AccountMetadataKey{old}})
	require.NoError(t, err)
	older, err := e.nextCommand(t, e.userID).ImportRecoveryKey(t.Context(), recoveryKey)
	require.NoError(t, err)
	assert.False(t, older)
	assert.Subset(t, e.keyringOf(t, kept, keptPair), fingerprints(old, current, winner), "the Worker gets the older key also")
}

// One Worker without an answer must not leave the title key with the removed Worker.
func TestRemoveWorker_SkipsAWorkerWhoseKeyTheHubDoesNotReturn(t *testing.T) {
	for name, all := range map[string]bool{"one of two": false, "every Worker": true} {
		t.Run(name, func(t *testing.T) {
			e, key, gone, kept, keptPair := removalEnv(t)
			silent, silentPair := e.addWorker(t, false)
			restore := e.hub.Intercept(leapmuxv1connect.WorkerManagementServiceGetWorkerPublicKeysProcedure, func(w http.ResponseWriter, r *http.Request, next http.Handler) {
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				if all || bytes.Contains(body, []byte(silent)) {
					http.Error(w, "no answer", http.StatusServiceUnavailable)
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(body))
				next.ServeHTTP(w, r)
			})
			result, err := e.keys.client.RemoveWorker(t.Context(), gone)
			restore()
			require.NoError(t, err)
			if all {
				require.Error(t, result.Err, "no answer is a failure, and not the notice about a missing Worker")
				assert.Empty(t, result.Notice)
				assert.Equal(t, fingerprints(key), e.stored(t, e.keys))
				return
			}
			assert.Equal(t, TitleKeyResult{}, result)
			assert.Len(t, e.keyringOf(t, kept, keptPair), 2)
			assert.Empty(t, e.keyringOf(t, silent, silentPair))
			_, err = e.nextCommand(t, e.userID).EnsureKeyring(t.Context())
			require.NoError(t, err)
			assert.Len(t, e.keyringOf(t, silent, silentPair), 2, "the next command that writes a title gives it the keys")
		})
	}
}

func TestRemoveWorker_AFailedReplacementKeepsTheRemoval(t *testing.T) {
	e, key, gone, _, _ := removalEnv(t)
	restore := e.hub.LoseAnswer(advanceProcedure, false)
	result, err := e.keys.client.RemoveWorker(t.Context(), gone)
	require.NoError(t, err)
	failure := cli.FromError(result.Err)
	assert.Equal(t, "The Worker was removed, but the title key did not change.", failure.Message)
	require.Len(t, failure.Hints, 1)
	assert.Contains(t, failure.Hints[0], "when a command writes a title")
	assert.Equal(t, 2, e.hub.Calls(advanceProcedure), "one attempt for the same key")

	// The next command that writes a title still works while the Hub refuses the new key.
	sealed, err := e.nextCommand(t, e.userID).SealTitle(t.Context(), "ws-1", "Title")
	require.NoError(t, err)
	assert.NotNil(t, seal.OpenWorkspaceMetaWithAny([]*leapmuxv1.AccountMetadataKey{key}, e.userID, "ws-1", sealed))
	restore()

	// Without the fault, it replaces the key first.
	sealed, err = e.nextCommand(t, e.userID).SealTitle(t.Context(), "ws-1", "Title")
	require.NoError(t, err)
	assert.Nil(t, seal.OpenWorkspaceMetaWithAny([]*leapmuxv1.AccountMetadataKey{key}, e.userID, "ws-1", sealed), "the removed Worker cannot read it")
	epoch, err := seal.WorkspaceMetaEpoch(sealed)
	require.NoError(t, err)
	assert.EqualValues(t, 2, epoch)
	assert.False(t, e.head(t).GetRotationRequired())
}

func TestRemoveWorker_ALostAnswerThatTheHubCommittedCounts(t *testing.T) {
	e, _, gone, _, _ := removalEnv(t)
	restore := e.hub.LoseAnswer(advanceProcedure, true)
	defer restore()
	result, err := e.keys.client.RemoveWorker(t.Context(), gone)
	require.NoError(t, err)
	assert.Equal(t, TitleKeyResult{}, result)
	assert.EqualValues(t, 2, e.head(t).GetCurrentEpoch())
	assert.Contains(t, e.stored(t, e.keys), e.head(t).GetKeyFingerprint())
}

// After the Hub accepted the new key, the removed Worker does not know the current key. No later
// failure of the command changes that.
func TestRemoveWorker_NoFailureAfterTheReplacementCounts(t *testing.T) {
	unavailable := func(w http.ResponseWriter, _ *http.Request, _ http.Handler) {
		http.Error(w, "no answer", http.StatusServiceUnavailable)
	}
	for name, tc := range map[string]struct {
		// after runs when the Hub has the new key. other is a second Worker that goes away then.
		after         func(t *testing.T, e *accountKeyEnv, other string)
		wantRotation  bool
		keepNoWorkers bool
	}{
		"the Hub does not return the head": {after: func(_ *testing.T, e *accountKeyEnv, _ string) {
			e.hub.Intercept(headProcedure, unavailable)
		}},
		"the replacement for a second removal fails": {after: func(t *testing.T, e *accountKeyEnv, other string) {
			e.deregister(t, other)
			e.hub.Intercept(advanceProcedure, unavailable)
		}, wantRotation: true},
		"a second removal leaves no Worker": {after: func(t *testing.T, e *accountKeyEnv, other string) {
			e.deregister(t, other)
		}, wantRotation: true, keepNoWorkers: true},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, gone, kept, _ := removalEnv(t)
			other, _ := e.addWorker(t, false)
			if tc.keepNoWorkers {
				e.deregister(t, kept)
			}
			e.hub.Intercept(advanceProcedure, func(w http.ResponseWriter, r *http.Request, next http.Handler) {
				next.ServeHTTP(w, r)
				tc.after(t, e, other)
			})
			result, err := e.keys.client.RemoveWorker(t.Context(), gone)
			require.NoError(t, err)
			assert.Equal(t, TitleKeyResult{}, result)
			row, err := e.hub.Store.AccountKeys().GetHead(t.Context(), userid.MustNew(e.userID))
			require.NoError(t, err)
			assert.EqualValues(t, 2, row.CurrentEpoch)
			assert.Equal(t, tc.wantRotation, row.RotationRequired, "the next client replaces the key for the second removal")
		})
	}
}

func TestAccountKeys_AnImportReplacesAKeyThatARemovedWorkerKnows(t *testing.T) {
	e := newAccountKeyEnv(t)
	key := newKey(t, 1)
	e.advance(t, key, false)
	gone, _ := e.addWorker(t, false)
	kept, keptPair := e.addWorker(t, false)
	result, err := e.keys.client.RemoveWorker(t.Context(), gone)
	require.NoError(t, err)
	require.Error(t, result.Err)

	recoveryKey, err := seal.FormatRecoveryKey(&leapmuxv1.AccountMetadataKeyring{Keys: []*leapmuxv1.AccountMetadataKey{key}})
	require.NoError(t, err)
	older, err := e.nextCommand(t, e.userID).ImportRecoveryKey(t.Context(), recoveryKey)
	require.NoError(t, err)
	assert.False(t, older)
	assert.EqualValues(t, 2, e.head(t).GetCurrentEpoch())
	assert.Equal(t, []string{seal.KeyFingerprint(key), e.head(t).GetKeyFingerprint()}, e.keyringOf(t, kept, keptPair))
}

// `leapmux ssh remove` removes the Worker of a host that this computer manages itself.
func TestLocalSshManager_RemoveReplacesTheTitleKey(t *testing.T) {
	e, key, gone, kept, keptPair := removalEnv(t)
	hosts := NewLocalSshHostStore(filepath.Join(t.TempDir(), "ssh-hosts.json"))
	host, err := hosts.Upsert(e.hub.URL, e.userID, &leapmuxv1.SshHostConfig{Target: "gpu-box"})
	require.NoError(t, err)
	require.NoError(t, hosts.SetWorkerID(e.hub.URL, e.userID, host.GetId(), gone))
	host.WorkerId = gone
	manager, err := NewLocalSshManager(e.keys.client, hosts)
	require.NoError(t, err)

	result, err := manager.Remove(t.Context(), host, true, false)
	require.NoError(t, err)
	assert.Equal(t, TitleKeyResult{}, result)
	assert.EqualValues(t, 2, e.head(t).GetCurrentEpoch())
	assert.Equal(t, []string{seal.KeyFingerprint(key), e.head(t).GetKeyFingerprint()}, e.keyringOf(t, kept, keptPair))
	left, err := hosts.List(e.hub.URL, e.userID)
	require.NoError(t, err)
	assert.Empty(t, left)
}

// refuseWrites makes each write of the key file fail until the returned function runs.
func (e *accountKeyEnv) refuseWrites(t *testing.T) (allow func()) {
	t.Helper()
	path, err := e.keys.path(t.Context())
	require.NoError(t, err)
	// A directory in the place of the lock file makes each write fail on every platform.
	if err := os.Remove(path + ".lock"); !errors.Is(err, os.ErrNotExist) {
		require.NoError(t, err)
	}
	require.NoError(t, os.MkdirAll(path+".lock", 0o700))
	return func() { assert.NoError(t, os.Remove(path+".lock")) }
}

// unstorableEnv is an account whose current key only the Worker holder has. This computer has the
// older key, and it cannot store another one.
func unstorableEnv(t *testing.T) (e *accountKeyEnv, keys []*leapmuxv1.AccountMetadataKey, holder string, allow func()) {
	t.Helper()
	e = newAccountKeyEnv(t)
	first, second := newKey(t, 1), newKey(t, 2)
	e.advance(t, first, false)
	e.advance(t, second, true)
	err := e.keys.add(t.Context(), first)
	require.NoError(t, err)
	holder, _ = e.addWorker(t, true, first, second)
	return e, []*leapmuxv1.AccountMetadataKey{first, second}, holder, e.refuseWrites(t)
}

// The Hub then lists the Worker as one with the key, so no other client seals to it again.
func TestAccountKeys_AWorkerAlsoGetsAKeyThatThisComputerCannotStore(t *testing.T) {
	e, keys, _, _ := unstorableEnv(t)
	offline, pair := e.addWorker(t, false)
	_, err := e.keys.SealTitle(t.Context(), "ws-1", "Title")
	require.NoError(t, err)
	assert.Equal(t, fingerprints(keys...), e.keyringOf(t, offline, pair))
	assert.Equal(t, fingerprints(keys[0]), e.stored(t, e.keys))
}

func TestAccountKeys_ARecoveryKeyHoldsAKeyThatThisComputerCannotStore(t *testing.T) {
	e, keys, _, _ := unstorableEnv(t)
	text, err := e.keys.ExportRecoveryKey(t.Context())
	require.NoError(t, err)
	keyring, err := seal.ParseRecoveryKey(text)
	require.NoError(t, err)
	assert.Equal(t, fingerprints(keys...), fingerprints(keyring.GetKeys()...))
}

// The Hub deletes the older envelopes of a Worker when it gets a new one, so the new one must hold
// every key. Here the first write fails and the second one succeeds.
func TestRemoveWorker_TheNewKeyringHoldsAKeyThatAnEarlierWriteCouldNotStore(t *testing.T) {
	e, keys, holder, allow := unstorableEnv(t)
	kept, keptPair := e.addWorker(t, false)
	defer e.hub.Intercept(leapmuxv1connect.WorkerManagementServiceDeregisterWorkerProcedure, func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		allow()
		next.ServeHTTP(w, r)
	})()
	result, err := e.keys.client.RemoveWorker(t.Context(), holder)
	require.NoError(t, err)
	require.Equal(t, TitleKeyResult{}, result)
	want := append(fingerprints(keys...), e.head(t).GetKeyFingerprint())
	assert.Equal(t, want, e.keyringOf(t, kept, keptPair))
	assert.Equal(t, want, e.stored(t, e.keys), "the next command also needs the older keys")
}

func TestAccountKeys_AKeyringWithoutTheCurrentKeyGoesToNoWorker(t *testing.T) {
	e := newAccountKeyEnv(t)
	first := newKey(t, 1)
	e.advance(t, first, false)
	e.advance(t, newKey(t, 2), true)
	err := e.keys.add(t.Context(), first)
	require.NoError(t, err)
	worker, _ := e.addWorker(t, false)
	require.ErrorIs(t, e.keys.giveKeys(t.Context(), e.head(t), []string{worker}), errKeyNotHere)
	assert.Zero(t, e.envelopes(t, worker))
}

func TestAccountKeys_AComputerThatCannotStoreTheKeyStillShowsTheTitles(t *testing.T) {
	e := newAccountKeyEnv(t)
	key := newKey(t, 1)
	e.advance(t, key, false)
	holder, _ := e.addWorker(t, true, key)
	path, err := e.keys.path(t.Context())
	require.NoError(t, err)
	e.refuseWrites(t)

	workspaces := []*leapmuxv1.Workspace{sealedWorkspace(t, key, e.userID, "ws-1", "Alpha")}
	for range 2 {
		titles, err := e.keys.OpenTitles(t.Context(), workspaces)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"ws-1": "Alpha"}, titles)
	}
	assert.Equal(t, 1, e.asked[holder], "the command keeps the key for itself")
	assert.NoFileExists(t, path)
}

const (
	keyringProcedure    = leapmuxv1connect.WorkerPrivateServiceGetAccountKeyringProcedure
	openTitlesProcedure = leapmuxv1connect.WorkerPrivateServiceOpenWorkspaceMetaProcedure
)

// requireNoKeyFile checks that the command left nothing where the key file of the account belongs.
func (e *accountKeyEnv) requireNoKeyFile(t *testing.T) {
	t.Helper()
	path, err := e.keys.path(t.Context())
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Dir(path))
}

// A credential without account:write cannot read a keyring, but a Worker opens the titles for it.
func TestAccountKeys_WithoutTheScopeForTheKeyAWorkerOpensTheTitles(t *testing.T) {
	e := newAccountKeyEnv(t)
	key, lost := newKey(t, 1), newKey(t, 1)
	e.advance(t, key, false)
	refusing, _ := e.addWorker(t, true, key)
	willing, _ := e.addWorker(t, true, key)
	offline, _ := e.addWorker(t, false)
	e.denied[refusing] = []string{keyringProcedure, openTitlesProcedure}
	e.denied[willing] = []string{keyringProcedure}

	workspaces := []*leapmuxv1.Workspace{
		sealedWorkspace(t, key, e.userID, "ws-1", "Alpha"), sealedWorkspace(t, lost, e.userID, "ws-lost", "Lost"),
		{Id: "ws-damaged", CreatedBy: e.userID, SealedMeta: []byte("no envelope")},
	}
	// The Hub states the owner of a workspace, and it can lie. The Worker opens only what its own user sealed.
	foreign := sealedWorkspace(t, key, "another-owner", "ws-foreign", "Foreign")
	foreign.CreatedBy = e.userID
	// The seal binds the ID, so the Hub cannot show the title of one workspace for another one.
	swapped := &leapmuxv1.Workspace{Id: "ws-swapped", CreatedBy: e.userID, SealedMeta: workspaces[0].GetSealedMeta()}
	workspaces = append(workspaces, foreign, swapped)
	for range 2 {
		titles, err := e.keys.OpenTitles(t.Context(), workspaces)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"ws-1": "Alpha"}, titles)
	}
	assert.Equal(t, map[string]int{refusing: 1, willing: 1}, e.asked, "one command asks a Worker once for a title")
	assert.Equal(t, map[string][]string{willing: {"ws-1", "ws-lost", "ws-foreign", "ws-swapped"}}, e.opened)
	assert.Zero(t, e.asked[offline])

	// Another title of the same epoch, as `leapmux events` gets it after a rename.
	titles, err := e.keys.OpenTitles(t.Context(), []*leapmuxv1.Workspace{sealedWorkspace(t, key, e.userID, "ws-1", "Beta"), workspaces[1]})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"ws-1": "Beta"}, titles)
	assert.Equal(t, "ws-1", e.opened[willing][4], "the command asks only for the new title")
	assert.Len(t, e.opened[willing], 5)

	_, err = e.keys.SealTitle(t.Context(), "ws-1", "Gamma")
	requireImportHint(t, err)
	e.requireNoKeyFile(t)
}

func TestAccountKeys_AWorkerThatHangsDoesNotDelayATitleThatAnotherOneOpens(t *testing.T) {
	e := newAccountKeyEnv(t)
	key := newKey(t, 1)
	e.advance(t, key, false)
	hanging, _ := e.addWorker(t, true)
	willing, _ := e.addWorker(t, true, key)
	e.denied[willing] = []string{keyringProcedure}
	gaveUp := make(chan error, 1)
	e.hangs[hanging] = gaveUp
	titles, err := e.keys.OpenTitles(t.Context(), []*leapmuxv1.Workspace{sealedWorkspace(t, key, e.userID, "ws-1", "Alpha")})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"ws-1": "Alpha"}, titles)
	assert.ErrorIs(t, <-gaveUp, context.Canceled, "the command gives up before the time limit of the Worker")
}

// Each Worker holds one key of the account, so no Worker alone opens both titles.
func TestAccountKeys_TheWorkersOpenTheTitlesTogether(t *testing.T) {
	for name, denied := range map[string][]bool{"both refuse their keys": {true, true}, "one refuses its keys": {true, false}} {
		t.Run(name, func(t *testing.T) {
			e := newAccountKeyEnv(t)
			keys := []*leapmuxv1.AccountMetadataKey{newKey(t, 1), newKey(t, 2)}
			e.advance(t, keys[0], false)
			e.advance(t, keys[1], true)
			for i, key := range keys {
				worker, _ := e.addWorker(t, true, key)
				if denied[i] {
					e.denied[worker] = []string{keyringProcedure}
				}
			}
			titles, err := e.keys.OpenTitles(t.Context(), []*leapmuxv1.Workspace{
				sealedWorkspace(t, keys[0], e.userID, "ws-1", "Old"), sealedWorkspace(t, keys[1], e.userID, "ws-2", "New"),
			})
			require.NoError(t, err)
			assert.Equal(t, map[string]string{"ws-1": "Old", "ws-2": "New"}, titles)
		})
	}
}

// A Worker answers with the keys and the titles of the user of the channel. The Hub opens the
// channel, so the command checks that this is the signed-in user.
func TestAccountKeys_AnAnswerForAnotherUserDoesNotCount(t *testing.T) {
	for name, denied := range map[string][]string{"titles": {keyringProcedure}, "keys": nil} {
		t.Run(name, func(t *testing.T) {
			e := newAccountKeyEnv(t)
			key := newKey(t, 1)
			e.advance(t, key, false)
			worker, _ := e.addWorker(t, true, key)
			e.denied[worker] = denied
			e.keys.openWorker = func(_ context.Context, workerID string) (workerChannel, error) {
				return &fakeWorker{env: e, id: workerID, userID: "another-user"}, nil
			}
			workspace := sealedWorkspace(t, key, "another-user", "ws-1", "Theirs")
			workspace.CreatedBy = e.userID
			titles, err := e.keys.OpenTitles(t.Context(), []*leapmuxv1.Workspace{workspace})
			require.NoError(t, err)
			assert.Empty(t, titles)
			assert.Empty(t, e.asked)
			e.requireNoKeyFile(t)
		})
	}
}

func TestAccountKeys_TheFirstKeyReachesTheWorkersOfEachPage(t *testing.T) {
	e := newAccountKeyEnv(t)
	pair, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	public, err := workerkeys.Of(pair)
	require.NoError(t, err)
	workerIDs := make([]string, contracts.DefaultPageLimit+1)
	for i := range workerIDs {
		workerIDs[i] = e.hub.AddWorker(t, e.userID, public, false)
	}
	key, err := e.keys.EnsureKeyring(t.Context())
	require.NoError(t, err)
	for _, workerID := range workerIDs {
		assert.Equal(t, fingerprints(key), e.keyringOf(t, workerID, pair), workerID)
	}
}
