package inputqueue

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	gendb "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	blockHolds   = leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_HOLDS
	blockGone    = leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_GONE
	blockUnknown = leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_UNKNOWN
)

type memoryBlockFixture struct {
	t        *testing.T
	database *sql.DB
	store    *Store
}

func newMemoryBlockFixture(t *testing.T) memoryBlockFixture {
	t.Helper()
	database, store := newStoreFixture(t)
	return memoryBlockFixture{t: t, database: database, store: store}
}

// known returns the state of each object that the present session of "agent-1" knows from a block.
func (f memoryBlockFixture) known() map[string]leapmuxv1.MemoryBlockState {
	f.t.Helper()
	rows, err := gendb.New(f.database).ListPresentMemoryObjects(f.t.Context(), "agent-1")
	require.NoError(f.t, err)
	out := map[string]leapmuxv1.MemoryBlockState{}
	for _, row := range rows {
		out[row.ObjectID] = *row.BlockState
	}
	return out
}

func (f memoryBlockFixture) set(inputID string, objects ...*leapmuxv1.MemoryBlockObject) {
	f.t.Helper()
	require.NoError(f.t, f.store.setMemoryBlock(f.t.Context(), "agent-1", inputID, &leapmuxv1.MemoryBlock{Objects: objects}))
}

func (f memoryBlockFixture) drop(inputID string) {
	f.t.Helper()
	tx, err := f.database.BeginTx(f.t.Context(), nil)
	require.NoError(f.t, err)
	require.NoError(f.t, DropMemoryBlock(f.t.Context(), tx, "agent-1", inputID))
	require.NoError(f.t, tx.Commit())
}

// dispatch prepares the delivery of the next input.
func (f memoryBlockFixture) dispatch() PreparedDispatch {
	f.t.Helper()
	prepared, _, err := f.store.PrepareDispatch(f.t.Context(), "agent-1", false)
	require.NoError(f.t, err)
	require.NotNil(f.t, prepared)
	return *prepared
}

func (f memoryBlockFixture) enqueue(id string) {
	f.t.Helper()
	_, err := f.store.Enqueue(f.t.Context(), NewItem{ID: id, AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: id})
	require.NoError(f.t, err)
}

func TestMemoryBlock_TheAcceptanceRecordsIt(t *testing.T) {
	t.Parallel()
	f := newMemoryBlockFixture(t)
	f.enqueue("in")
	prepared := f.dispatch()
	f.set("in", &leapmuxv1.MemoryBlockObject{ObjectId: "memory/a", ChangeId: "c1"}, &leapmuxv1.MemoryBlockObject{ObjectId: "memory/b"})
	assert.Empty(t, f.known(), "the program did not take the input yet")
	_, _, err := f.store.Accept(t.Context(), prepared, DispatchResult{})
	require.NoError(t, err)
	assert.Equal(t, map[string]leapmuxv1.MemoryBlockState{"memory/a": blockHolds, "memory/b": blockGone}, f.known())
}

func TestMemoryBlock_AFailedDeliveryRecordsNothing(t *testing.T) {
	t.Parallel()
	f := newMemoryBlockFixture(t)
	f.enqueue("in")
	f.dispatch()
	f.set("in", &leapmuxv1.MemoryBlockObject{ObjectId: "memory/a", ChangeId: "c1"})
	_, err := f.store.FailDispatch(t.Context(), "agent-1", "in", assert.AnError, false)
	require.NoError(t, err)
	assert.Empty(t, f.known())

	// The second delivery states what is right then, also when nothing differs any more.
	_, err = f.store.Retry(t.Context(), "agent-1", "in", false)
	require.NoError(t, err)
	_, _, err = f.store.Accept(t.Context(), f.dispatch(), DispatchResult{})
	require.NoError(t, err)
	assert.Empty(t, f.known(), "the block of the first delivery never arrived")
}

func TestMemoryBlock_AnEchoedSteerRecordsIt(t *testing.T) {
	t.Parallel()
	f := newMemoryBlockFixture(t)
	prepared := prepareEchoSteer(t, f.store, "steer")
	f.set("steer", &leapmuxv1.MemoryBlockObject{ObjectId: "memory/a", ChangeId: "c1"})
	_, err := f.store.HoldForEcho(t.Context(), prepared)
	require.NoError(t, err)
	assert.Empty(t, f.known(), "the program did not echo the steer yet")
	_, _, _, err = f.store.AcceptEchoedSteers(t.Context(), "agent-1", 1, "")
	require.NoError(t, err)
	assert.Equal(t, map[string]leapmuxv1.MemoryBlockState{"memory/a": blockHolds}, f.known())
}

func TestDropMemoryBlock(t *testing.T) {
	t.Parallel()
	f := newMemoryBlockFixture(t)
	accept := func(prepared PreparedDispatch) {
		t.Helper()
		_, _, err := f.store.Accept(t.Context(), prepared, DispatchResult{})
		require.NoError(t, err)
	}

	f.enqueue("before")
	prepared := f.dispatch()
	f.set("before", &leapmuxv1.MemoryBlockObject{ObjectId: "memory/a", ChangeId: "c1"})
	f.drop("before")
	accept(prepared)
	assert.Empty(t, f.known(), "the drop came before the acceptance")

	f.enqueue("after")
	prepared = f.dispatch()
	f.set("after", &leapmuxv1.MemoryBlockObject{ObjectId: "memory/a", ChangeId: "c1"}, &leapmuxv1.MemoryBlockObject{ObjectId: "memory/b", ChangeId: "c1"})
	accept(prepared)
	f.enqueue("next")
	prepared = f.dispatch()
	f.set("next", &leapmuxv1.MemoryBlockObject{ObjectId: "memory/b", ChangeId: "c2"})
	accept(prepared)
	f.drop("after")
	assert.Equal(t, map[string]leapmuxv1.MemoryBlockState{"memory/a": blockUnknown, "memory/b": blockHolds}, f.known(), "a later input said the same object again")
	f.drop("unknown input")
	f.drop("")
	assert.Len(t, f.known(), 2)
}

func TestSetMemoryBlock_AnUnknownInput(t *testing.T) {
	t.Parallel()
	f := newMemoryBlockFixture(t)
	require.ErrorIs(t, f.store.setMemoryBlock(t.Context(), "agent-1", "absent", &leapmuxv1.MemoryBlock{}), ErrNotFound)
}
