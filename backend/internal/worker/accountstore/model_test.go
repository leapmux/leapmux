package accountstore

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	hubstore "github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/seal"
)

// The kinds of the random histories. A returned backup can undo what a machine already saw,
// so the earlier versions can then differ.
const (
	noBackup = iota
	anyBackup
	hubBackup
)

// errLost is a stop of the process or a lost answer at some step.
var errLost = errors.New("the work stopped here")

// seenVersion is a version that the database of a machine held.
type seenVersion struct{ objectID, changeID string }

// history is one random run: one Hub, one to five machines, and random faults. It follows
// account_store_model.py of the plan, with the real code in place of the model.
type history struct {
	*lab
	r    *rand.Rand
	kind int

	away    []*labMachine
	backups []func()
	// returned: a removed machine came back with its database.
	returned bool
	// ready is what the last work of a machine ended with.
	ready map[*labMachine]bool
	dead  map[string]bool // The titles of deleted workspaces.
	// workspaces has the workspaces that the Hub knows, and whether they live.
	workspaces map[string]bool
	seen       map[*labMachine]map[seenVersion]time.Time
	// nested: a machine works while another one makes a copy, or it writes during its own copy.
	nested bool
	// calls counts the calls to the Hub, so that a pass without an end fails its history.
	calls int

	// promised is each version that the Hub confirmed. The removal of the only machine with
	// everything ends the promise, because the user accepts the loss then.
	promised map[seenVersion]time.Time

	// first is the first commit of each version, last its last commit without a proof of an
	// earlier one, and base the version that it replaced. present is the version that the Hub
	// has. A returned backup changes only present.
	first, last map[string]time.Time
	base        map[seenVersion]string
	present     map[string]string
	broken      []string
}

func newHistory(t *testing.T, b *bench, seed uint64, kind int, realSeal bool) *history {
	h := &history{
		lab: newLab(t, b), r: rand.New(rand.NewPCG(seed, uint64(kind))), kind: kind, ready: map[*labMachine]bool{}, dead: map[string]bool{}, workspaces: map[string]bool{},
		seen: map[*labMachine]map[seenVersion]time.Time{}, first: map[string]time.Time{}, last: map[string]time.Time{},
		base: map[seenVersion]string{}, present: map[string]string{}, promised: map[seenVersion]time.Time{},
	}
	h.realSeal, h.copyPageBytes = realSeal, 1500
	h.OnCommit = h.committed
	h.OnRebuild = func(workerID string) {
		m := h.machines[slices.IndexFunc(h.machines, func(m *labMachine) bool { return m.id == workerID })]
		h.present = map[string]string{}
		for objectID, v := range m.present0().objects {
			h.present[objectID] = v.ChangeID
		}
	}
	for i := range 3 {
		h.createWorkspace(h.ws(i))
	}
	h.join()
	h.join()
	return h
}

func (h *history) createWorkspace(workspaceID string) {
	h.CreateWorkspace(workspaceID)
	h.workspaces[workspaceID] = true
}

func (h *history) ws(i int) string    { return fmt.Sprintf("%s-ws%d", h.name, i) }
func (h *history) title(i int) string { return seal.WorkspaceObjectPrefix + h.ws(i) }
func (h *history) object(i int) string {
	return fmt.Sprintf("%s%s-o%d", seal.MemoryObjectPrefix, h.name, i)
}
func (h *history) fresh() string           { return seal.MemoryObjectPrefix + h.id("n") }
func (h *history) chance(p float64) bool   { return h.r.Float64() < p }
func (h *history) days(d float64)          { h.Now = h.Now.Add(time.Duration(d * 24 * float64(time.Hour))) }
func (h *history) anyMachine() *labMachine { return h.machines[h.r.IntN(len(h.machines))] }
func (h *history) fail(format string, a ...any) {
	h.broken = append(h.broken, fmt.Sprintf(format, a...))
}

// join registers a new machine, or one that the user removed before.
func (h *history) join() {
	// The IDs are random, and the smaller one counts when two machines are equal.
	h.ids++
	h.nextID = fmt.Sprintf("%s-worker-%03d-%04d", h.name, h.r.IntN(1000), h.ids)
	if len(h.away) > 0 && h.chance(.6) {
		i := h.r.IntN(len(h.away))
		m := h.away[i]
		h.away = slices.Delete(h.away, i, i+1)
		h.register(m)
		h.returned = true
	} else {
		h.seen[h.machine()] = map[seenVersion]time.Time{}
	}
	h.ready[h.machines[len(h.machines)-1]] = false
}

// committed checks and records a change that the Hub accepted.
func (h *history) committed(_, changeID string, objects []*leapmuxv1.StoredObject, at time.Time) {
	for _, o := range objects {
		objectID := o.GetObjectId()
		version, _ := versionOf(o, changeID, at)
		if o.GetFirstChangeId() == "" {
			if h.present[objectID] != o.GetReplacesChangeId() {
				h.fail("a change without a confirmation replaced another version of %s: it saw %q, and the Hub has %q", objectID, o.GetReplacesChangeId(), h.present[objectID])
			}
			h.last[changeID] = at
		}
		if o.GetFirstChangeId() != "" && o.GetFirstChangeId() != changeID && o.GetFirstCommittedAt() == nil {
			h.fail("%s goes out again without the time of its first commit", objectID)
		}
		h.base[seenVersion{objectID, version}] = o.GetReplacesChangeId()
		if _, ok := h.first[version]; !ok {
			h.first[version] = at
		}
		h.present[objectID] = version
		h.promised[seenVersion{objectID, version}] = h.first[version]
	}
}

// observe records what the database of a machine holds now.
func (h *history) observe(m *labMachine) {
	st := m.present0()
	if st == nil {
		return
	}
	for objectID, v := range st.objects {
		h.seen[m][seenVersion{objectID, v.ChangeID}] = v.ChangedAt
	}
}

// present0 returns the published state without a read of the database.
func (m *labMachine) present0() *state { return m.present.Load() }

// faults stops the work at a random step.
func (h *history) faults(m *labMachine, rate float64) func(string) error {
	return func(step string) error {
		h.observe(m)
		if step == "copy-page" {
			h.meanwhile()
			h.writeDuringOwnCopy(m)
		}
		if h.chance(rate) {
			return errLost
		}
		return nil
	}
}

// meanwhile lets another machine write while a copy is on its way.
func (h *history) meanwhile() {
	if h.nested || h.chance(.5) {
		return
	}
	h.nested = true
	defer func() { h.nested = false }()
	if m := h.anyMachine(); h.ready[m] && m.hook == nil {
		h.writeSome(m, text(h.object(h.r.IntN(8)), h.id("v")))
	}
}

// writeDuringOwnCopy is a caller that a machine serves between two pages of the copy that it
// sends. The machine can lack the last changes then, so a new object can wait.
func (h *history) writeDuringOwnCopy(m *labMachine) {
	if h.nested || h.chance(.6) {
		return
	}
	h.nested = true
	defer func() { h.nested = false }()
	object, changeID := text(h.object(h.r.IntN(8)), h.id("v")), h.id("change")
	outcome, err := m.writeNow(changeID, object)
	h.observe(m)
	if err != nil {
		return
	}
	if outcome.Waiting {
		changeID = ""
	}
	for _, v := range outcome.Versions {
		h.seen[m][seenVersion{v.Object.GetObjectId(), changeID}] = v.ChangedAt
	}
}

// writeDuringReading is a caller that a machine serves between two pages of the copy that it
// reads. Its new entry waits.
func (h *history) writeDuringReading(m *labMachine) {
	if h.nested || h.chance(.6) {
		return
	}
	h.nested = true
	defer func() { h.nested = false }()
	entry := text(h.fresh(), h.id("reading"))
	outcome, err := m.writeNow(h.id("change"), entry)
	switch {
	case errors.Is(err, errLost):
	case err != nil || !outcome.Waiting:
		h.fail("a new entry while the machine reads a copy: %+v, %v", outcome, err)
	default:
		h.seen[m][seenVersion{entry.GetObjectId(), ""}] = time.Time{}
	}
}

// maxCalls is far above what one history needs.
const maxCalls = 100_000

// beforeCall runs before each call of a machine to the Hub.
func (h *history) beforeCall(m *labMachine) func(string, proto.Message) error {
	return func(name string, req proto.Message) error {
		if h.calls++; h.calls > maxCalls {
			return errors.New("the history does not end")
		}
		if page, ok := req.(*leapmuxv1.GetAccountCopyPageRequest); ok && page.GetPage() > 1 {
			h.writeDuringReading(m)
		}
		return nil
	}
}

func (h *history) writeSome(m *labMachine, objects ...*leapmuxv1.StoredObject) {
	changeID := h.id("change")
	outcome, err := m.writeNow(changeID, objects...)
	h.observe(m)
	switch {
	case errors.Is(err, ErrUnknownResult), err != nil:
		h.ready[m] = m.upToDate
	case outcome.Waiting:
		h.fail("a machine that was ready stored a change for later")
	default:
		for _, v := range outcome.Versions {
			h.seen[m][seenVersion{v.Object.GetObjectId(), changeID}] = v.ChangedAt
		}
		h.ready[m] = m.upToDate
	}
}

// someObjects returns one to five objects: titles, new entries of a workspace, and new,
// present, and deleted ones.
func (h *history) someObjects() []*leapmuxv1.StoredObject {
	chosen := map[string]*leapmuxv1.StoredObject{}
	for range []int{1, 1, 1, 2, 3, 5}[h.r.IntN(6)] {
		x := h.r.Float64()
		switch {
		case x < .2:
			o := text(h.title(h.r.IntN(4)), h.id("title"))
			chosen[o.GetObjectId()] = o
		case x < .4:
			o := text(h.fresh(), entryOf(h.ws(h.r.IntN(4)), h.id("v")))
			chosen[o.GetObjectId()] = o
		default:
			objectID := h.object(h.r.IntN(8))
			if h.chance(1. / 9) {
				objectID = h.fresh()
			}
			if h.chance(.2) {
				chosen[objectID] = deletion(objectID)
			} else {
				chosen[objectID] = text(objectID, h.id("v"))
			}
		}
	}
	var objects []*leapmuxv1.StoredObject
	for _, objectID := range slices.Sorted(maps.Keys(chosen)) {
		objects = append(objects, chosen[objectID])
	}
	return objects
}

// writeOffline stores a new entry without the Hub, and sometimes the first title of a
// workspace.
func (h *history) writeOffline(m *labMachine) {
	m.offline = true
	defer func() { m.offline = false }()
	value := h.id("offline")
	if h.chance(.5) {
		value = entryOf(h.ws(h.r.IntN(4)), value)
	}
	entry := text(h.fresh(), value)
	objects := []*leapmuxv1.StoredObject{entry}
	title := h.title(h.r.IntN(4))
	st, err := m.state(context.Background())
	if err != nil {
		h.fail("read a machine: %v", err)
		return
	}
	if _, ok := st.objects[title]; !ok && !st.inOutbox(title) && h.chance(.3) {
		objects = append(objects, text(title, h.id("title")))
	}
	outcome, err := m.writeNow(h.id("change"), objects...)
	if err != nil || !outcome.Waiting {
		h.fail("a new entry without the Hub: %+v, %v", outcome, err)
		return
	}
	h.seen[m][seenVersion{entry.GetObjectId(), ""}] = time.Time{}
	h.ready[m] = false
}

// step does one random thing.
func (h *history) step() {
	if h.chance(.97) {
		h.days([]float64{0, 0, 0, .01, .3, 1, 3}[h.r.IntN(7)])
	} else {
		h.days([]float64{20, 31, 45}[h.r.IntN(3)])
	}
	x := h.r.Float64()
	switch {
	case x < .03 && len(h.machines) < 5:
		h.join()
	case x < .055 && len(h.machines) > 1:
		m := h.anyMachine() // Also the only one that is up to date.
		if h.IsOnlyCopy(m.id) || h.brokenCopyWaits() {
			clear(h.promised)
		}
		h.remove(m)
		h.away = append(h.away, m)
	case x < .065:
		if _, ok := h.workspaces[h.ws(3)]; !ok && len(h.dead) == 0 {
			h.createWorkspace(h.ws(3))
			return
		}
		i := h.r.IntN(len(h.workspaces))
		h.DeleteWorkspace(h.ws(i))
		h.workspaces[h.ws(i)] = false
		h.dead[h.title(i)] = true
	case x < .10 && h.kind != noBackup:
		h.makeBackup()
	case x < .13 && h.kind != noBackup && len(h.backups) > 0:
		h.backups[h.r.IntN(len(h.backups))]()
	case x < .16:
		h.clean()
	case x < .18:
		h.changeAPin()
	default:
		h.work(h.anyMachine())
	}
}

// changeAPin makes the keys of one machine differ from the pin of another one, or it repairs the
// pin. A machine with a wrong pin withholds the key of each change.
func (h *history) changeAPin() {
	m, o := h.anyMachine(), h.anyMachine()
	if m == o {
		return
	}
	if h.chance(.5) {
		m.pins.Keys[o.id] = &leapmuxv1.WorkerPublicKeys{P521: []byte("other")}
	} else {
		delete(m.pins.Keys, o.id)
	}
	m.restart()
	h.ready[m] = false
}

func (h *history) makeBackup() {
	if h.kind == hubBackup || h.chance(.5) {
		rows, present, workspaces := h.backupHub(), maps.Clone(h.present), maps.Clone(h.workspaces)
		h.backups = append(h.backups, func() {
			h.restoreHub(rows)
			h.present, h.workspaces = maps.Clone(present), maps.Clone(workspaces)
		})
		return
	}
	m := h.anyMachine()
	rows, seen := m.backup(), maps.Clone(h.seen[m])
	h.backups = append(h.backups, func() {
		if !slices.Contains(h.machines, m) {
			return
		}
		m.restore(rows)
		h.seen[m] = maps.Clone(seen)
		h.ready[m] = false
	})
}

// work lets one machine write or synchronize, and it can stop at any step.
func (h *history) work(m *labMachine) {
	st, err := m.state(context.Background())
	if err != nil {
		h.fail("read a machine: %v", err)
		return
	}
	m.hook = h.faults(m, .12)
	m.calls.SetBefore(h.beforeCall(m))
	defer func() {
		m.hook, m.sealer.BreakCopy = nil, false
		h.observe(m)
	}()
	switch {
	case h.chance(.55) && !st.needsCopy:
		if h.ready[m] {
			h.writeSome(m, h.someObjects()...)
		}
	case h.chance(.2):
		h.writeOffline(m)
	default:
		m.sealer.BreakCopy = h.chance(.05) && !h.realSeal
		err := m.pass(context.Background())
		h.ready[m] = err == nil
		if errors.Is(err, errLost) && h.chance(.5) {
			m.restart() // The process stopped. Otherwise only an answer got lost.
		}
	}
}

// isReplacedByLater reports whether the version that is present now follows a version whose
// second commit has a later time than its first one. The Hub lost that change, and its writer
// never got an answer to the first commit.
func (h *history) isReplacedByLater(objectID, changeID string, since time.Time) bool {
	path := map[string]bool{}
	for changeID != "" && !path[changeID] {
		path[changeID] = true
		if last, ok := h.last[changeID]; ok && !last.Before(since) {
			return true
		}
		changeID = h.base[seenVersion{objectID, changeID}]
	}
	return false
}

// finish lets every machine work without a fault, and then it checks the promises.
func (h *history) finish() []string {
	ctx := context.Background()
	for _, m := range h.machines {
		clear(m.pins.Keys)
		m.restart()
	}
	var last []error
	for range 14 {
		h.Now = h.Now.Add(hubstore.AccountCopyClaim)
		last = last[:0]
		for _, m := range h.machines {
			last = append(last, m.pass(ctx))
		}
	}
	for i, err := range last {
		if err != nil {
			h.fail("machine %d is not ready: %v", i, err)
		}
	}
	states := make([]*state, len(h.machines))
	for i, m := range h.machines {
		if err := m.inTx(ctx, func(t *txn) error { return t.forget(h.Now) }); err != nil {
			h.fail("forget: %v", err)
		}
		// What the database holds, and not only what the memory has.
		m.restart()
		states[i] = m.st()
	}
	h.checkEqual(states)
	h.checkHub(states[0])
	h.checkNothingLost(states[0])
	h.checkPromises(states[0])
	h.checkDeletedWorkspaces(states[0])
	return h.broken
}

func (h *history) checkEqual(states []*state) {
	first := states[0]
	for i, st := range states[1:] {
		if len(st.objects) != len(first.objects) {
			h.fail("machine %d has %d objects, and machine 0 has %d", i+1, len(st.objects), len(first.objects))
		}
		for objectID, v := range first.objects {
			other, ok := st.objects[objectID]
			if !ok || other.ChangeID != v.ChangeID || !other.ChangedAt.Equal(v.ChangedAt) || !proto.Equal(other.Object, v.Object) {
				h.fail("machine %d has another version of %s: %v and %v", i+1, objectID, other, v)
			}
		}
		if st.workspacePosition > st.position || st.memoryPosition > st.position {
			h.fail("machine %d states a last change after its position", i+1)
		}
		if h.kind != noBackup || h.returned {
			continue
		}
		if a, b := changesOf(first.history), changesOf(st.history); !maps.EqualFunc(a, b, slices.Equal[[]string]) {
			h.fail("machine %d has other earlier versions: %v and %v", i+1, a, b)
		}
	}
}

func changesOf(history map[string][]earlierVersion) map[string][]string {
	out := map[string][]string{}
	for objectID, versions := range history {
		for _, v := range versions {
			out[objectID] = append(out[objectID], v.changeID)
		}
		slices.Sort(out[objectID])
	}
	return out
}

func (h *history) checkHub(st *state) {
	revisions, err := h.b.hub.AccountStore().ListRevisions(context.Background(), h.Owner, slices.Sorted(maps.Keys(st.objects)))
	if err != nil {
		h.fail("read the revisions: %v", err)
	}
	if len(revisions) != len(st.objects) || len(h.present) != len(st.objects) {
		h.fail("the Hub knows %d of %d objects", len(revisions), len(st.objects))
	}
	for _, r := range revisions {
		if v := st.objects[r.ObjectID]; r.Revision != v.Object.GetRevision() || r.Deleted != v.Object.GetDeleted() {
			h.fail("the Hub has the revision %d of %s, and the machines have %d", r.Revision, r.ObjectID, v.Object.GetRevision())
		}
	}
	if n := h.WaitingChanges(); n > 0 {
		h.fail("%d changes stay at the Hub", n)
	}
	if n := len(h.Copies()); n > 0 {
		h.fail("%d copies stay at the Hub", n)
	}
	for i, m := range h.machines {
		if n := len(m.st().outbox); n > 0 {
			h.fail("machine %d has %d changes that wait", i, n)
		}
	}
}

// checkNothingLost checks every version that the database of a registered machine ever held:
// it is there, or a later version of the same object. Its age does not matter.
func (h *history) checkNothingLost(st *state) {
	for i, m := range h.machines {
		for version, at := range h.seen[m] {
			if h.dead[version.objectID] {
				continue // The Hub refuses the title of a deleted workspace.
			}
			present, ok := st.objects[version.objectID]
			if !ok {
				h.fail("%s of machine %d is gone", version.objectID, i)
				continue
			}
			if version.changeID == "" || present.ChangeID == version.changeID {
				continue
			}
			since := at
			if first, ok := h.first[version.changeID]; ok {
				since = first
			}
			if present.ChangedAt.Before(since) && !h.isReplacedByLater(version.objectID, present.ChangeID, since) {
				h.fail("machine %d had %s of %v, and the older %s of %v replaced it", i, version, since, present.ChangeID, present.ChangedAt)
			}
		}
	}
}

// checkPromises checks every version that the Hub confirmed, also of a writer that is gone.
// A backup that returns can undo a confirmed change.
func (h *history) checkPromises(st *state) {
	if h.kind != noBackup {
		return
	}
	for version, at := range h.promised {
		present, ok := st.objects[version.objectID]
		if !h.dead[version.objectID] && (!ok || (present.ChangeID != version.changeID && present.ChangedAt.Before(at))) {
			h.fail("the Hub confirmed %s at %v, and no machine has it", version, at)
		}
	}
}

// brokenCopyWaits reports whether the Hub counts a damaged copy as the one of a machine. Only
// a defect of its source makes such a copy, and the Hub cannot open it.
func (h *history) brokenCopyWaits() bool {
	return slices.ContainsFunc(h.Copies(), func(c hubstore.AccountStoreCopy) bool { return h.BrokenCopies[c.CopyID] })
}

func (h *history) checkDeletedWorkspaces(st *state) {
	for workspaceID, live := range h.workspaces {
		if v, ok := st.objects[seal.WorkspaceObjectPrefix+workspaceID]; !live && ok && !v.Object.GetDeleted() {
			h.fail("the title of the deleted workspace %s stays", workspaceID)
		}
	}
	for objectID, v := range st.objects {
		workspaceID, ok := levelOf(v.Object)
		if live, exists := h.workspaces[workspaceID]; ok && !v.Object.GetDeleted() && exists && !live && strings.HasPrefix(objectID, seal.MemoryObjectPrefix) {
			h.fail("the entry %s of the deleted workspace %s stays", objectID, workspaceID)
		}
	}
}

// modelSteps is how many random things one history does. Some defects need a machine that lacks a
// key and a break of 30 days, and only a long history finds them. The odd seeds are short, because
// all histories together must stay far below the ten minutes that go test gives a package.
func modelSteps(seed uint64) int {
	if seed%2 == 0 {
		return 200
	}
	return 100
}

func runHistory(t *testing.T, b *bench, seed uint64, kind int, realSeal bool) {
	t.Helper()
	h := newHistory(t, b, seed, kind, realSeal)
	for range modelSteps(seed) {
		h.step()
	}
	if broken := h.finish(); len(broken) > 0 {
		t.Errorf("seed %d: %s", seed, strings.Join(broken[:min(len(broken), 6)], "\n"))
	}
}

var modelKinds = []string{noBackup: "no backup returns", anyBackup: "a Hub or a machine returns", hubBackup: "only the Hub returns"}

// TestModel runs random histories against the real store functions of the Hub on SQLite.
// Section 8 of the plan says what each kind promises. A failure states its seed.
// Set LEAPMUX_ACCOUNTSTORE_MODEL_RUNS to run a deeper sweep (for example 2000).
func TestModel(t *testing.T) {
	t.Parallel()
	runs, realRuns, groups := 400, 15, 8
	if testing.Short() {
		runs, realRuns = 100, 5
	} else if raw := os.Getenv("LEAPMUX_ACCOUNTSTORE_MODEL_RUNS"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			runs = n
			realRuns = max(5, n/40)
		}
	}
	for kind, name := range modelKinds {
		for _, realSeal := range []bool{false, true} {
			n, name := runs, name
			if realSeal {
				n, name = realRuns, name+", with the real seal"
			}
			for group := range groups {
				t.Run(fmt.Sprintf("%s/%d", name, group), func(t *testing.T) {
					t.Parallel()
					b := newBench(t)
					for seed := group; seed < n; seed += groups {
						runHistory(t, b, uint64(seed), kind, realSeal)
					}
				})
			}
		}
	}
}

// Each of these histories failed once. In 51892, a change was lost. The other two ended with
// machines that wait for each other.
func TestModel_TheSeedsThatFailedBefore(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind int
		seed uint64
	}{
		{noBackup, 50156},
		{noBackup, 51892},
		{anyBackup, 51302},
	} {
		t.Run(fmt.Sprintf("%s/%d", modelKinds[tc.kind], tc.seed), func(t *testing.T) {
			t.Parallel()
			runHistory(t, newBench(t), tc.seed, tc.kind, false)
		})
	}
}
