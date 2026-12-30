package accountstore

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// retention is how long the content of a deleted object and an earlier version stay. It
// counts by the clock of the Hub, so each machine forgets at the same change.
const retention = contracts.MemoryLimitsRecoverDays * 24 * time.Hour

// Version is one version of an object. Never change the object: every reader shares it.
type Version struct {
	Object *leapmuxv1.StoredObject
	// ChangeID and ChangedAt are the change that first made this version, and the time of
	// its commit. A version that went out again keeps both.
	ChangeID  string
	ChangedAt time.Time
	// SupersededAt is zero for the present version.
	SupersededAt time.Time
}

// forgotten reports whether only the mark of a deletion is left. An unknown body counts as
// one, because a newer machine can write a kind that this one does not know.
func (v Version) forgotten() bool {
	return v.Object.GetDeleted() && v.Object.GetBody() == nil && len(v.Object.ProtoReflect().GetUnknown()) == 0
}

// historyPosition is a position in the order of the Hub with the hash of its history.
type historyPosition struct {
	position uint64
	hash     seal.HistoryHash
}

func (p historyPosition) proto() *leapmuxv1.AccountStorePosition {
	return &leapmuxv1.AccountStorePosition{Position: p.position, HistoryHash: p.hash[:]}
}

// earlierVersion is what the memory holds of an earlier version. Its object stays in the
// database.
type earlierVersion struct {
	changeID     string
	supersededAt time.Time
}

// outboxRow is one change of this Worker that did not come back in the order yet.
type outboxRow struct {
	sequence int64
	changeID string
	objects  []*leapmuxv1.StoredObject
	// committedAt is the time that the Hub confirmed. Zero: nobody confirmed the change.
	committedAt time.Time
}

// version returns the change that first made the version of an object of this row. at is
// zero for a change without a confirmation.
func (r outboxRow) version(o *leapmuxv1.StoredObject) (changeID string, at time.Time) {
	return versionOf(o, r.changeID, r.committedAt)
}

// goesOutAgain reports whether the Hub confirmed this version of an object before.
func (r outboxRow) goesOutAgain(o *leapmuxv1.StoredObject) bool {
	return o.GetFirstChangeId() != "" || !r.committedAt.IsZero()
}

// wire returns the objects of the row as they go out. Each machine must keep the time of the
// first commit, and not the one of a repetition.
func (r outboxRow) wire() []*leapmuxv1.StoredObject {
	objects := slices.Clone(r.objects)
	if r.committedAt.IsZero() {
		return objects
	}
	for i, o := range objects {
		if o.GetFirstChangeId() == "" {
			objects[i] = proto.CloneOf(o)
			objects[i].FirstChangeId, objects[i].FirstCommittedAt = r.changeID, timestamppb.New(r.committedAt)
		}
	}
	return objects
}

// versionOf returns the change that first made a version, and the time of its commit.
func versionOf(o *leapmuxv1.StoredObject, changeID string, committedAt time.Time) (string, time.Time) {
	if first := o.GetFirstChangeId(); first != "" {
		return first, o.GetFirstCommittedAt().AsTime()
	}
	return changeID, committedAt
}

// isLater compares two versions of one object of which nobody knows the other one: by the
// time of the first commit, and then by the change.
func isLater(at time.Time, changeID string, thanAt time.Time, thanChangeID string) bool {
	return cmp.Or(at.Compare(thanAt), strings.Compare(changeID, thanChangeID)) > 0
}

// state is what the database holds for one owner, without the objects of the earlier
// versions. A published state never changes. Each transaction works on a copy.
type state struct {
	owner userid.UserID
	historyPosition
	needsCopy bool
	// proposed is a rebuild whose answer did not arrive.
	proposed *historyPosition
	hubTime  time.Time

	workspacePosition, memoryPosition uint64

	objects map[string]Version
	history map[string][]earlierVersion
	outbox  []outboxRow // In the order of the sending.

	// forgetFrom is the earliest time at which something is older than retention. Zero:
	// nothing can get older.
	forgetFrom time.Time
}

func (st *state) clone() *state {
	next := *st
	next.objects, next.history, next.outbox = maps.Clone(st.objects), maps.Clone(st.history), slices.Clone(st.outbox)
	return &next
}

// hadVersion reports whether a change is the present version of an object, or an earlier one.
func (st *state) hadVersion(objectID, changeID string) bool {
	return st.objects[objectID].ChangeID == changeID || st.hasEarlier(objectID, changeID)
}

func (st *state) hasEarlier(objectID, changeID string) bool {
	return slices.ContainsFunc(st.history[objectID], func(v earlierVersion) bool { return v.changeID == changeID })
}

// inOutbox reports whether a change that waits holds the object.
func (st *state) inOutbox(objectID string) bool {
	return slices.ContainsFunc(st.outbox, func(r outboxRow) bool {
		return slices.ContainsFunc(r.objects, func(o *leapmuxv1.StoredObject) bool { return o.GetObjectId() == objectID })
	})
}

// ages states a time from which the retention counts.
func (st *state) ages(since time.Time) {
	if from := since.Add(retention); st.forgetFrom.IsZero() || from.Before(st.forgetFrom) {
		st.forgetFrom = from
	}
}

// loadState reads the state of an owner. Without a row, it is the state at position 0.
func loadState(ctx context.Context, q *db.Queries, of userid.UserID) (*state, error) {
	owner, ok := userid.OwnerFilter(of)
	if !ok {
		return nil, ErrNoOwner
	}
	st := &state{owner: of, objects: map[string]Version{}, history: map[string][]earlierVersion{}}
	head, err := q.GetAccountStore(ctx, owner)
	switch {
	case err == nil:
		if err := st.setHead(head); err != nil {
			return nil, err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("read the position of the account store: %w", err)
	}
	objects, err := q.ListAccountObjects(ctx, owner)
	if err != nil {
		return nil, fmt.Errorf("read the objects of the account store: %w", err)
	}
	for _, row := range objects {
		object, err := decodeObject(row.ObjectID, row.Object)
		if err != nil {
			return nil, err
		}
		v := Version{Object: object, ChangeID: row.ChangeID, ChangedAt: time.UnixMilli(row.ChangedMs).UTC()}
		st.objects[row.ObjectID] = v
		if object.GetDeleted() && !v.forgotten() {
			st.ages(v.ChangedAt)
		}
	}
	versions, err := q.ListAccountObjectVersionKeys(ctx, owner)
	if err != nil {
		return nil, fmt.Errorf("read the earlier versions of the account store: %w", err)
	}
	for _, row := range versions {
		at := time.UnixMilli(row.SupersededMs).UTC()
		st.history[row.ObjectID] = append(st.history[row.ObjectID], earlierVersion{changeID: row.ChangeID, supersededAt: at})
		st.ages(at)
	}
	outbox, err := q.ListAccountOutbox(ctx, owner)
	if err != nil {
		return nil, fmt.Errorf("read the outbox of the account store: %w", err)
	}
	for _, row := range outbox {
		change := &leapmuxv1.AccountChange{}
		if err := proto.Unmarshal(row.Change, change); err != nil {
			return nil, fmt.Errorf("the waiting change %s in the database is damaged", row.ChangeID)
		}
		r := outboxRow{sequence: row.Sequence, changeID: row.ChangeID, objects: change.GetObjects()}
		if row.CommittedMs.Valid {
			r.committedAt = time.UnixMilli(row.CommittedMs.Int64).UTC()
		}
		st.outbox = append(st.outbox, r)
	}
	return st, nil
}

func (st *state) setHead(row db.AccountStore) error {
	hash, err := seal.ParseHistoryHash(row.HistoryHash)
	if err != nil {
		return fmt.Errorf("the position in the database: %w", err)
	}
	st.historyPosition = historyPosition{position: uint64(row.ChangePosition), hash: hash}
	st.needsCopy, st.hubTime = row.NeedsCopy, time.UnixMilli(row.HubMs).UTC()
	st.workspacePosition, st.memoryPosition = uint64(row.WorkspacePosition), uint64(row.MemoryPosition)
	if row.ProposedPosition.Valid {
		proposed, err := seal.ParseHistoryHash(row.ProposedHash)
		if err != nil {
			return fmt.Errorf("the proposed position in the database: %w", err)
		}
		st.proposed = &historyPosition{position: uint64(row.ProposedPosition.Int64), hash: proposed}
	}
	return nil
}

func decodeObject(objectID string, data []byte) (*leapmuxv1.StoredObject, error) {
	object := &leapmuxv1.StoredObject{}
	if err := proto.Unmarshal(data, object); err != nil {
		// The error text of the decoder can quote the content.
		return nil, fmt.Errorf("the object %s in the database is damaged", objectID)
	}
	return object, nil
}

// versionFromRow reads one earlier version.
func versionFromRow(row db.AccountObjectVersion) (Version, error) {
	object, err := decodeObject(row.ObjectID, row.Object)
	if err != nil {
		return Version{}, err
	}
	return Version{
		Object: object, ChangeID: row.ChangeID, ChangedAt: time.UnixMilli(row.ChangedMs).UTC(), SupersededAt: time.UnixMilli(row.SupersededMs).UTC(),
	}, nil
}

// txn is one transaction. Each method changes the rows and the copy of the state together,
// so the memory cannot differ from the database.
type txn struct {
	ctx   context.Context
	q     *db.Queries
	newID func() string
	*state
}

// putHead writes the position. inTx calls it once at the end of each transaction.
func (t *txn) putHead() error {
	row := db.PutAccountStoreParams{
		OwnerUserID: t.owner.String(), ChangePosition: int64(t.position), HistoryHash: t.hash[:], NeedsCopy: t.needsCopy,
		HubMs: max(t.hubTime.UnixMilli(), 0), WorkspacePosition: int64(t.workspacePosition), MemoryPosition: int64(t.memoryPosition),
	}
	if t.proposed != nil {
		row.ProposedPosition = sql.NullInt64{Int64: int64(t.proposed.position), Valid: true}
		row.ProposedHash = t.proposed.hash[:]
	}
	if err := t.q.PutAccountStore(t.ctx, row); err != nil {
		return fmt.Errorf("store the position of the account store: %w", err)
	}
	return nil
}

// moveTo continues at another history. Nothing of the order before it counts any more, so
// both positions of the last change move also.
func (t *txn) moveTo(p historyPosition) {
	t.historyPosition, t.needsCopy, t.proposed = p, false, nil
	t.workspacePosition, t.memoryPosition = p.position, p.position
}

// setPresent writes the present version of an object, whatever stood there.
func (t *txn) setPresent(v Version) error {
	v.Object, v.SupersededAt = withoutFirst(v.Object), time.Time{}
	id := v.Object.GetObjectId()
	data, err := proto.Marshal(v.Object)
	if err != nil {
		return fmt.Errorf("encode the object %s: %w", id, err)
	}
	if err := t.q.PutAccountObject(t.ctx, db.PutAccountObjectParams{
		OwnerUserID: t.owner.String(), ObjectID: id, Revision: int64(v.Object.GetRevision()), Deleted: v.Object.GetDeleted(),
		ChangeID: v.ChangeID, ChangedMs: v.ChangedAt.UnixMilli(), Object: data,
	}); err != nil {
		return fmt.Errorf("store the object %s: %w", id, err)
	}
	t.objects[id] = v
	if v.Object.GetDeleted() && !v.forgotten() {
		t.ages(v.ChangedAt)
	}
	return nil
}

// withoutFirst returns an object as the database holds it. The first change stands in the
// columns of the row. What the object replaced stays, because a full copy compares it.
func withoutFirst(o *leapmuxv1.StoredObject) *leapmuxv1.StoredObject {
	if o.GetFirstChangeId() == "" && o.GetFirstCommittedAt() == nil {
		return o
	}
	o = proto.CloneOf(o)
	o.FirstChangeId, o.FirstCommittedAt = "", nil
	return o
}

// replace makes v the present version, and it keeps the one before as an earlier version.
func (t *txn) replace(v Version, supersededAt time.Time) error {
	id := v.Object.GetObjectId()
	if old, ok := t.objects[id]; ok && !old.forgotten() {
		if err := t.addEarlier(old, supersededAt); err != nil {
			return err
		}
	}
	// A version that lost against another one can come back as the present one.
	if err := t.dropEarlier(id, v.ChangeID); err != nil {
		return err
	}
	return t.setPresent(v)
}

func (t *txn) addEarlier(v Version, supersededAt time.Time) error {
	id := v.Object.GetObjectId()
	data, err := proto.Marshal(v.Object)
	if err != nil {
		return fmt.Errorf("encode an earlier version of %s: %w", id, err)
	}
	if err := t.q.PutAccountObjectVersion(t.ctx, db.PutAccountObjectVersionParams{
		OwnerUserID: t.owner.String(), ObjectID: id, ChangeID: v.ChangeID, Revision: int64(v.Object.GetRevision()),
		ChangedMs: v.ChangedAt.UnixMilli(), SupersededMs: supersededAt.UnixMilli(), Object: data,
	}); err != nil {
		return fmt.Errorf("store an earlier version of %s: %w", id, err)
	}
	kept := withoutVersion(t.history[id], v.ChangeID)
	t.history[id] = append(kept, earlierVersion{changeID: v.ChangeID, supersededAt: supersededAt})
	t.ages(supersededAt)
	return nil
}

func (t *txn) dropEarlier(objectID, changeID string) error {
	if !t.hasEarlier(objectID, changeID) {
		return nil
	}
	owner, ok := userid.OwnerFilter(t.owner)
	if !ok {
		return ErrNoOwner
	}
	if err := t.q.DeleteAccountObjectVersion(t.ctx, db.DeleteAccountObjectVersionParams{OwnerUserID: owner, ObjectID: objectID, ChangeID: changeID}); err != nil {
		return fmt.Errorf("delete an earlier version of %s: %w", objectID, err)
	}
	t.setHistory(objectID, withoutVersion(t.history[objectID], changeID))
	return nil
}

// withoutVersion returns a new list, because the published state shares the present one.
func withoutVersion(versions []earlierVersion, changeID string) []earlierVersion {
	kept := make([]earlierVersion, 0, len(versions)+1)
	for _, v := range versions {
		if v.changeID != changeID {
			kept = append(kept, v)
		}
	}
	return kept
}

func (t *txn) setHistory(objectID string, versions []earlierVersion) {
	if len(versions) == 0 {
		delete(t.history, objectID)
		return
	}
	t.history[objectID] = versions
}

// forget deletes what is older than the retention at a time of the Hub: the earlier
// versions, and the content of each deleted object. The mark of a deletion stays for good.
func (t *txn) forget(now time.Time) error {
	if t.forgetFrom.IsZero() || !now.After(t.forgetFrom) {
		return nil
	}
	owner, ok := userid.OwnerFilter(t.owner)
	if !ok {
		return ErrNoOwner
	}
	cutoff := now.Add(-retention)
	if err := t.q.DeleteAccountObjectVersionsBefore(t.ctx, db.DeleteAccountObjectVersionsBeforeParams{OwnerUserID: owner, SupersededMs: cutoff.UnixMilli()}); err != nil {
		return fmt.Errorf("delete the versions that are too old: %w", err)
	}
	t.forgetFrom = time.Time{}
	for id, versions := range t.history {
		kept := slices.DeleteFunc(slices.Clone(versions), func(v earlierVersion) bool { return v.supersededAt.Before(cutoff) })
		t.setHistory(id, kept)
	}
	for id, v := range t.objects {
		if !v.Object.GetDeleted() || v.forgotten() || !v.ChangedAt.Before(cutoff) {
			continue
		}
		v.Object = markOnly(v.Object)
		if err := t.setPresent(v); err != nil {
			return err
		}
		if err := t.q.DeleteAccountObjectVersionsOf(t.ctx, db.DeleteAccountObjectVersionsOfParams{OwnerUserID: owner, ObjectID: id}); err != nil {
			return fmt.Errorf("delete the versions of %s: %w", id, err)
		}
		delete(t.history, id)
	}
	for _, versions := range t.history {
		for _, v := range versions {
			t.ages(v.supersededAt)
		}
	}
	for _, v := range t.objects {
		if v.Object.GetDeleted() && !v.forgotten() {
			t.ages(v.ChangedAt)
		}
	}
	return nil
}

// markOnly returns what stays of a deleted object for good. It has no title of the agent that
// deleted it, because this is content also.
func markOnly(o *leapmuxv1.StoredObject) *leapmuxv1.StoredObject {
	return &leapmuxv1.StoredObject{ObjectId: o.GetObjectId(), Revision: o.GetRevision(), Deleted: true, ReplacesChangeId: o.GetReplacesChangeId()}
}

func encodeChange(changeID string, objects []*leapmuxv1.StoredObject) ([]byte, error) {
	data, err := proto.Marshal(&leapmuxv1.AccountChange{Objects: objects})
	if err != nil {
		return nil, fmt.Errorf("encode the change %s: %w", changeID, err)
	}
	return data, nil
}

// appendOutbox adds a change behind every other one that waits.
func (t *txn) appendOutbox(changeID string, objects []*leapmuxv1.StoredObject) error {
	data, err := encodeChange(changeID, objects)
	if err != nil {
		return err
	}
	sequence, err := t.q.AppendAccountOutbox(t.ctx, db.AppendAccountOutboxParams{OwnerUserID: t.owner.String(), ChangeID: changeID, Change: data})
	if err != nil {
		return fmt.Errorf("store the change %s for the sending: %w", changeID, err)
	}
	t.outbox = append(t.outbox, outboxRow{sequence: sequence, changeID: changeID, objects: objects})
	return nil
}

// prependOutbox adds changes before every other one that waits, in their order.
func (t *txn) prependOutbox(rows []outboxRow) error {
	if len(rows) == 0 {
		return nil
	}
	first, err := t.q.GetFirstAccountOutboxSequence(t.ctx)
	if err != nil {
		return fmt.Errorf("find the place of the changes that go out again: %w", err)
	}
	// The normal sequence starts at 1, so these rows never take one of its values.
	first = min(first, 1) - int64(len(rows))
	for i := range rows {
		rows[i].sequence = first + int64(i)
		if err := t.insertOutbox(rows[i]); err != nil {
			return err
		}
	}
	t.outbox = append(rows, t.outbox...)
	return nil
}

// updateOutbox writes the objects and the confirmation of a row that waits.
func (t *txn) updateOutbox(row outboxRow) error {
	i := slices.IndexFunc(t.outbox, func(r outboxRow) bool { return r.sequence == row.sequence })
	if i < 0 {
		return fmt.Errorf("the change %s does not wait any more", row.changeID)
	}
	data, err := encodeChange(row.changeID, row.objects)
	if err != nil {
		return err
	}
	params := db.UpdateAccountOutboxParams{Sequence: row.sequence, Change: data}
	if !row.committedAt.IsZero() {
		params.CommittedMs = sql.NullInt64{Int64: row.committedAt.UnixMilli(), Valid: true}
	}
	if err := t.q.UpdateAccountOutbox(t.ctx, params); err != nil {
		return fmt.Errorf("store the waiting change %s: %w", row.changeID, err)
	}
	t.outbox[i] = row
	return nil
}

// endSent ends the row of a change that came back.
//
// The change can have fewer objects than the row: an object leaves a row before the sending
// when somebody else created it first, and a backup of this database can still have the
// complete row. Such an object stays, with a new change ID, because the Hub answers a
// repeated ID without a look at the objects.
func (t *txn) endSent(changeID string, sent []*leapmuxv1.StoredObject) error {
	i := slices.IndexFunc(t.outbox, func(r outboxRow) bool { return r.changeID == changeID })
	if i < 0 {
		return nil
	}
	row := t.outbox[i]
	if err := t.endOutbox(changeID); err != nil {
		return err
	}
	left := row.wire()
	left = slices.DeleteFunc(left, func(o *leapmuxv1.StoredObject) bool {
		return slices.ContainsFunc(sent, func(s *leapmuxv1.StoredObject) bool { return s.GetObjectId() == o.GetObjectId() })
	})
	if len(left) == 0 {
		return nil
	}
	rest := outboxRow{sequence: row.sequence, changeID: t.newID(), objects: left}
	if err := t.insertOutbox(rest); err != nil {
		return err
	}
	t.outbox = slices.Insert(t.outbox, i, rest)
	return nil
}

// insertOutbox writes a row at its own place in the database.
func (t *txn) insertOutbox(row outboxRow) error {
	data, err := encodeChange(row.changeID, row.objects)
	if err != nil {
		return err
	}
	if err := t.q.InsertAccountOutboxAt(t.ctx, db.InsertAccountOutboxAtParams{Sequence: row.sequence, OwnerUserID: t.owner.String(), ChangeID: row.changeID, Change: data}); err != nil {
		return fmt.Errorf("store the change %s for the sending: %w", row.changeID, err)
	}
	return nil
}

// endOutbox deletes the row of a change, when there is one.
func (t *txn) endOutbox(changeID string) error {
	i := slices.IndexFunc(t.outbox, func(r outboxRow) bool { return r.changeID == changeID })
	if i < 0 {
		return nil
	}
	if err := t.q.DeleteAccountOutbox(t.ctx, t.outbox[i].sequence); err != nil {
		return fmt.Errorf("delete the waiting change %s: %w", changeID, err)
	}
	t.outbox = slices.Delete(t.outbox, i, i+1)
	return nil
}
