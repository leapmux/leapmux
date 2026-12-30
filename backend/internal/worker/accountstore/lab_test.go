package accountstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	hubstore "github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/accountstore/accountstoretest"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/internal/workerkeys"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

func TestMessagingChannelVersionSyncAndCopy(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	l.realSeal = true
	machines := l.readyMachines(2)
	writer, reader := machines[0], machines[1]
	objectID := seal.MessagingChannelObjectPrefix + "channel-1"
	config := &leapmuxv1.MessagingChannelConfig{
		Id: "channel-1", Kind: leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_SLACK,
		DisplayName: "Alerts", BotToken: "fixture-bot-token", AppToken: "fixture-app-token",
	}
	channel := &leapmuxv1.StoredObject{
		ObjectId: objectID, Body: &leapmuxv1.StoredObject_MessagingChannel{MessagingChannel: config},
	}
	changeID := writer.mustWrite(channel)
	check := func(m *labMachine) {
		t.Helper()
		view, err := m.View(t.Context())
		require.NoError(t, err)
		version, ok := view.Object(objectID)
		require.True(t, ok)
		require.Equal(t, changeID, version.ChangeID)
		require.EqualValues(t, 1, version.Object.GetRevision())
		require.True(t, proto.Equal(config, version.Object.GetMessagingChannel()))
	}
	reader.mustPass()
	check(reader)
	copyReceiver := l.machine()
	l.passAll()
	check(copyReceiver)

	for _, id := range []string{
		seal.MessagingChannelObjectPrefix,
		seal.MessagingChannelObjectPrefix + "nested/channel-1",
		seal.MessagingChannelObjectPrefix + strings.Repeat("x", 65),
		seal.MessagingChannelObjectPrefix + "different-channel",
		seal.MemoryObjectPrefix + "channel-1",
	} {
		invalid := proto.CloneOf(channel)
		invalid.ObjectId = id
		_, err := writer.writeNow(l.id("invalid"), invalid)
		require.Error(t, err)
	}
}

// bench holds the databases of one group of tests: one of the Hub, and one for each machine.
// Every lab takes a new user, so the labs of one group use the databases one after another.
type bench struct {
	hub     hubstore.TestableStore
	hubDB   *sql.DB
	workers []*sql.DB
	labs    int
}

func newBench(t *testing.T) *bench {
	t.Helper()
	hub, database := accountstoretest.OpenStore(t)
	return &bench{hub: hub, hubDB: database}
}

func newWorkerDB(t *testing.T) *sql.DB {
	t.Helper()
	database, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	require.NoError(t, workerdb.Migrate(context.Background(), database))
	return database
}

// lab is one user with machines, on the real store functions of the Hub.
type lab struct {
	*accountstoretest.Hub
	t     *testing.T
	b     *bench
	name  string
	clock *quartz.Mock
	ids   int
	dbs   int
	// nextID is the ID of the next machine, or "" for one that rises.
	nextID string
	// copyPageBytes is the size of a page of a full copy, or 0 for the real one.
	copyPageBytes int
	// realSeal uses the real encryption with a key pair for each machine.
	realSeal bool
	machines []*labMachine // The registered ones.
}

// labMachine is one machine: a database that stays, and a Store that a stop drops.
type labMachine struct {
	*Store
	lab    *lab
	id     string
	db     *sql.DB
	keys   *noise.CompositeKeypair
	pins   *accountstoretest.Pins
	calls  *accountstoretest.Calls
	sealer *accountstoretest.Sealer // Without realSeal.

	offline bool
	// hook runs at each step of the store. An error stops the work there.
	hook func(step string) error
}

func newLab(t *testing.T, b *bench) *lab {
	t.Helper()
	b.labs++
	// The name stands in each ID, and the IDs decide how many pages a copy has. So each name has the
	// same length. Otherwise the same seed gives another history in another lab.
	name := fmt.Sprintf("r%04d", b.labs)
	return &lab{Hub: accountstoretest.NewHub(t, b.hub, b.hubDB, "account-store-"+name), t: t, b: b, name: name, clock: quartz.NewMock(t)}
}

func (l *lab) id(prefix string) string {
	l.ids++
	return fmt.Sprintf("%s-%s-%04d", l.name, prefix, l.ids)
}

// machine registers a new machine with an empty database.
func (l *lab) machine() *labMachine {
	l.t.Helper()
	if l.dbs == len(l.b.workers) {
		l.b.workers = append(l.b.workers, newWorkerDB(l.t))
	}
	database := l.b.workers[l.dbs]
	l.dbs++
	for _, table := range workerTables {
		_, err := database.Exec("DELETE FROM " + table)
		require.NoError(l.t, err)
	}
	m := &labMachine{lab: l, db: database, pins: accountstoretest.NewPins()}
	l.register(m)
	return m
}

// machineBefore registers a new machine whose ID is smaller than the one of another machine. The
// IDs are random, and the smaller one counts when two machines are equal.
func (l *lab) machineBefore(other *labMachine) *labMachine {
	l.t.Helper()
	l.nextID = other.id[:len(other.id)-1] + "!"
	return l.machine()
}

// register gives a machine a new Worker ID. Its database stays, as after a removal.
func (l *lab) register(m *labMachine) {
	l.t.Helper()
	m.id = l.nextID
	if l.nextID = ""; m.id == "" {
		m.id = l.id("worker")
	}
	if l.realSeal && m.keys == nil {
		keys, err := noise.GenerateCompositeKeypair()
		require.NoError(l.t, err)
		m.keys = keys
	}
	l.Register(m.id, m.publicKeys())
	l.machines = append(l.machines, m)
	m.calls = &accountstoretest.Calls{Hub: l.Hub, WorkerID: m.id}
	m.restart()
}

func (m *labMachine) publicKeys() *leapmuxv1.WorkerPublicKeys {
	if m.keys == nil {
		return workerkeystest.Keys(workerkeystest.SeededWorkerFill)
	}
	keys, err := workerkeys.Of(m.keys)
	require.NoError(m.lab.t, err)
	return keys
}

// remove ends the registration of a machine at the Hub. Its database stays.
func (l *lab) remove(m *labMachine) {
	l.t.Helper()
	l.Remove(m.id)
	l.machines = slices.DeleteFunc(l.machines, func(o *labMachine) bool { return o == m })
}

// clean runs the hourly cleanup of the Hub.
func (l *lab) clean() {
	l.t.Helper()
	_, err := hubstore.CleanAccountStores(context.Background(), l.b.hub, l.Now)
	require.NoError(l.t, err)
}

// restart opens a new Store on the same database, as after a stop.
func (m *labMachine) restart() {
	l := m.lab
	m.sealer = &accountstoretest.Sealer{Hub: l.Hub, WorkerID: m.id}
	var sealer Sealer = m.sealer
	if l.realSeal {
		sealer = &recordingSealer{Sealer: NewSealer(m.keys), hub: l.Hub}
	}
	m.Store = New(Options{
		DB: m.db, WorkerID: m.id, Keys: m.publicKeys(), Hub: m.calls, Sealer: sealer, Pins: m.pins, Kinds: labKinds{}, Clock: l.clock,
		Owner:     func() userid.UserID { return l.Owner },
		Connected: func() bool { return !m.offline },
		newID:     func() string { return l.id("id") }, copyPageBytes: l.copyPageBytes,
		fault: func(step string) error {
			if m.hook != nil {
				return m.hook(step)
			}
			return nil
		},
	})
}

// ---------------------------------------------------------------------------
// The kinds
// ---------------------------------------------------------------------------

// The objects of the tests have a text in the title of a workspace, because the package knows
// no kind. An entry has the level of a workspace: "entry@<workspace ID> <text>".
func text(objectID, value string) *leapmuxv1.StoredObject {
	return &leapmuxv1.StoredObject{ObjectId: objectID, ChangedBy: byUser(), Body: &leapmuxv1.StoredObject_Workspace{Workspace: &leapmuxv1.WorkspaceInfo{Title: value}}}
}

func deletion(objectID string) *leapmuxv1.StoredObject {
	return &leapmuxv1.StoredObject{ObjectId: objectID, ChangedBy: byUser(), Deleted: true}
}

func byUser() *leapmuxv1.ChangeActor {
	return &leapmuxv1.ChangeActor{Actor: &leapmuxv1.ChangeActor_User{User: &emptypb.Empty{}}}
}

func entryOf(workspaceID, value string) string { return "entry@" + workspaceID + " " + value }

func levelOf(o *leapmuxv1.StoredObject) (workspaceID string, ok bool) {
	rest, ok := strings.CutPrefix(o.GetWorkspace().GetTitle(), "entry@")
	if !ok {
		return "", false
	}
	workspaceID, _, _ = strings.Cut(rest, " ")
	return workspaceID, true
}

type labKinds struct{}

func (labKinds) UntitledWorkspaces(_ context.Context, view View) []string {
	var ids []string
	for _, v := range view.Objects(seal.MemoryObjectPrefix) {
		if workspaceID, ok := levelOf(v.Object); ok && !v.Object.GetDeleted() && !view.IsKnown(seal.WorkspaceObjectPrefix+workspaceID) {
			ids = append(ids, workspaceID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func (labKinds) DeletionsFor(_ context.Context, view View, workspaceIDs []string) []*leapmuxv1.StoredObject {
	var out []*leapmuxv1.StoredObject
	for _, workspaceID := range workspaceIDs {
		if v, ok := view.Object(seal.WorkspaceObjectPrefix + workspaceID); ok && !v.Object.GetDeleted() {
			out = append(out, deletion(v.Object.GetObjectId()))
		}
	}
	for _, v := range view.Objects(seal.MemoryObjectPrefix) {
		workspaceID, ok := levelOf(v.Object)
		if ok && !v.Object.GetDeleted() && (slices.Contains(workspaceIDs, workspaceID) || view.IsDeleted(seal.WorkspaceObjectPrefix+workspaceID)) {
			out = append(out, deletion(v.Object.GetObjectId()))
		}
	}
	return out
}

func (labKinds) ProjectLevel(View, *leapmuxv1.AccountStoreLevel) {}

// recordingSealer is the real seal, and it remembers the readable objects for the checks.
type recordingSealer struct {
	Sealer
	hub *accountstoretest.Hub
}

func (r *recordingSealer) SealChange(userID, changeID string, message []byte) ([]byte, []byte, error) {
	r.hub.Remember(changeID, message)
	return r.Sealer.SealChange(userID, changeID, message)
}

// ---------------------------------------------------------------------------
// Steps
// ---------------------------------------------------------------------------

// writeNow makes one change on the goroutine of the test.
func (m *labMachine) writeNow(changeID string, objects ...*leapmuxv1.StoredObject) (Outcome, error) {
	return m.build(changeID, func(View) ([]*leapmuxv1.StoredObject, error) { return objects, nil })
}

func (m *labMachine) build(changeID string, build Build) (Outcome, error) {
	return m.write(context.Background(), &request{changeID: changeID, build: build, reply: make(chan result, 1)})
}

// mustWrite makes one change that the Hub must accept, and returns its ID.
func (m *labMachine) mustWrite(objects ...*leapmuxv1.StoredObject) string {
	m.lab.t.Helper()
	changeID := m.lab.id("change")
	outcome, err := m.writeNow(changeID, objects...)
	require.NoError(m.lab.t, err)
	require.False(m.lab.t, outcome.Waiting)
	return changeID
}

// failsAt lets the work stop at the n-th occurrence of a step, once.
func (m *labMachine) failsAt(step string, n int) {
	m.hook = func(at string) error {
		if at != step {
			return nil
		}
		if n--; n == 0 {
			m.hook = nil
			return errLost
		}
		return nil
	}
}

// store puts versions into the database as if a pass had applied them.
func (m *labMachine) store(change func(t *txn) error) {
	m.lab.t.Helper()
	require.NoError(m.lab.t, m.begin(context.Background()))
	require.NoError(m.lab.t, m.inTx(context.Background(), change))
}

func (m *labMachine) mustPass() {
	m.lab.t.Helper()
	require.NoError(m.lab.t, m.pass(context.Background()))
}

// passAll lets each machine work until all of them are ready.
func (l *lab) passAll() {
	l.t.Helper()
	for range 4 {
		for _, m := range l.machines {
			if err := m.pass(context.Background()); !errors.Is(err, ErrWaitsForCopy) {
				require.NoError(l.t, err)
			}
		}
	}
}

func (m *labMachine) st() *state {
	m.lab.t.Helper()
	st, err := m.state(context.Background())
	require.NoError(m.lab.t, err)
	return st
}

// value is the text of the present version, "(deleted)", or "(absent)".
func (m *labMachine) value(objectID string) string {
	m.lab.t.Helper()
	v, ok := m.st().objects[objectID]
	switch {
	case !ok:
		return "(absent)"
	case v.Object.GetDeleted():
		return "(deleted)"
	}
	return v.Object.GetWorkspace().GetTitle()
}

// earlier returns the texts of the earlier versions, the newest first.
func (m *labMachine) earlier(objectID string) []string {
	m.lab.t.Helper()
	versions, err := m.Versions(context.Background(), objectID)
	require.NoError(m.lab.t, err)
	texts := []string{}
	for _, v := range versions {
		if !v.SupersededAt.IsZero() {
			texts = append(texts, v.Object.GetWorkspace().GetTitle())
		}
	}
	return texts
}

// ---------------------------------------------------------------------------
// Backups
// ---------------------------------------------------------------------------

var workerTables = []string{"account_store", "account_objects", "account_object_versions", "account_outbox"}

type tableRows struct {
	table, where string
	args         []any
	columns      []string
	rows         [][]any
}

func dumpRows(t *testing.T, database *sql.DB, table, where string, args ...any) tableRows {
	t.Helper()
	rows, err := database.Query("SELECT * FROM "+table+" WHERE "+where, args...)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	require.NoError(t, err)
	out := tableRows{table: table, where: where, args: args, columns: columns}
	for rows.Next() {
		values, targets := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		require.NoError(t, rows.Scan(targets...))
		out.rows = append(out.rows, values)
	}
	require.NoError(t, rows.Err())
	return out
}

func restoreRows(t *testing.T, database *sql.DB, dumps []tableRows) {
	t.Helper()
	for _, d := range slices.Backward(dumps) {
		_, err := database.Exec("DELETE FROM "+d.table+" WHERE "+d.where, d.args...)
		require.NoError(t, err)
	}
	for _, d := range dumps {
		for _, row := range d.rows {
			_, err := database.Exec("INSERT INTO "+d.table+" ("+strings.Join(d.columns, ",")+") VALUES (?"+strings.Repeat(",?", len(d.columns)-1)+")", row...)
			require.NoError(t, err)
		}
	}
}

func (m *labMachine) backup() []tableRows {
	var dumps []tableRows
	for _, table := range workerTables {
		dumps = append(dumps, dumpRows(m.lab.t, m.db, table, "owner_user_id = ?", m.lab.Owner.String()))
	}
	return dumps
}

func (m *labMachine) restore(dumps []tableRows) {
	restoreRows(m.lab.t, m.db, dumps)
	m.restart()
}

func (l *lab) backupHub() []tableRows {
	user := l.Owner.String()
	const ofUser = "for_worker_id IN (SELECT id FROM workers WHERE registered_by = ?)"
	return []tableRows{
		dumpRows(l.t, l.b.hubDB, "account_store_heads", "user_id = ?", user),
		dumpRows(l.t, l.b.hubDB, "account_store_revisions", "user_id = ?", user),
		dumpRows(l.t, l.b.hubDB, "account_store_changes", "user_id = ?", user),
		dumpRows(l.t, l.b.hubDB, "account_store_change_keys", "user_id = ?", user),
		dumpRows(l.t, l.b.hubDB, "account_store_workers", "user_id = ?", user),
		dumpRows(l.t, l.b.hubDB, "account_store_copies", ofUser, user),
		dumpRows(l.t, l.b.hubDB, "account_store_copy_pages", ofUser, user),
		dumpRows(l.t, l.b.hubDB, "workspaces", "owner_user_id = ?", user),
	}
}

// restoreHub puts the account store and the workspaces of the user back. The registered
// machines stay as they are now.
func (l *lab) restoreHub(dumps []tableRows) {
	l.t.Helper()
	restoreRows(l.t, l.b.hubDB, dumps)
	ctx := context.Background()
	progress, err := l.b.hub.AccountStore().ListProgress(ctx, l.Owner)
	require.NoError(l.t, err)
	for _, p := range progress {
		if slices.ContainsFunc(l.machines, func(m *labMachine) bool { return m.id == p.WorkerID }) {
			continue
		}
		require.NoError(l.t, l.b.hub.RunInTransaction(ctx, func(tx hubstore.Store) error {
			return hubstore.ForgetAccountStoreWorker(ctx, tx, l.Owner, p.WorkerID, l.Now)
		}))
	}
}
