package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// System questions (FileMatch and RemoteChange) that become hopeless end automatically.

const (
	memoryRequestWaiting   = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING
	memoryRequestWithdrawn = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WITHDRAWN
)

// stored returns the present version of an object of the memory.
func (f *memoryFixture) stored(id string) memory.Version {
	f.t.Helper()
	v, ok := f.model().Object(id)
	require.True(f.t, ok)
	return v
}

func (f *memoryFixture) answers(requestID string, allow bool) testError {
	f.t.Helper()
	return f.callAs(f.t, direct(), leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure,
		&leapmuxv1.DecideMemoryRequestRequest{RequestId: requestID, Allow: allow, ChangeId: f.nextChange()}, &leapmuxv1.DecideMemoryRequestResponse{})
}

func noLongerWaits(reason string) testError {
	return testError{code: codeAborted, message: "This question does not wait any more. " + reason}
}

func TestMemoryRequests_FileMatchEndsWithEntry(t *testing.T) {
	t.Parallel()
	f := newPassageFixture(t, true)
	f.report("e", "")
	f.commit("main", testPassage)
	f.run()

	questions := f.requests(false)
	require.Len(t, questions, 1)
	reqID := questions[0].GetRequestId()

	// Deleting the entry withdraws the FileMatch question in the same atomic commit.
	f.apply(direct(), deleteEntry("e"))
	const reason = "The entry was deleted."
	all := map[string]*leapmuxv1.MemoryRequestView{}
	for _, view := range f.requests(true) {
		all[view.GetRequestId()] = view
	}
	assert.Equal(t, memoryRequestWithdrawn, all[reqID].GetRequest().GetState())
	assert.Equal(t, reason, all[reqID].GetRequest().GetEndedReason())
	assert.Equal(t, "This question does not wait any more. "+reason, all[reqID].GetRefusal())
	assert.Equal(t, f.stored("e").ChangeID, f.stored(reqID).ChangeID, "both are one change")
	for _, allow := range []bool{true, false} {
		assert.Equal(t, noLongerWaits(reason), f.answers(reqID, allow))
	}
	assert.Empty(t, f.requests(false))
}

func TestMemoryRequests_DecidePersistsNote(t *testing.T) {
	t.Parallel()
	f := newPassageFixture(t, true)
	f.report("e", "")
	f.commit("main", testPassage)
	f.run()

	questions := f.requests(false)
	require.Len(t, questions, 1)
	reqID := questions[0].GetRequestId()

	resp := &leapmuxv1.DecideMemoryRequestResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure, &leapmuxv1.DecideMemoryRequestRequest{
		RequestId:        reqID,
		ExpectedChangeId: questions[0].GetChangeId(),
		Allow:            false,
		Note:             "Keep the memory entry alongside AGENTS.md.",
		ChangeId:         f.nextChange(),
	}, resp)
	assert.Equal(t, "Keep the memory entry alongside AGENTS.md.", resp.GetRequest().GetRequest().GetDecisionNote())
}

// When another machine deletes an entry without ending its FileMatch question, a syncing machine ends it once.
func TestMemoryRequests_FileMatchEndsAfterAnotherMachine(t *testing.T) {
	t.Parallel()
	first := newPassageFixture(t, true)
	first.report("e", "")
	first.commit("main", testPassage)
	first.run()

	questions := first.requests(false)
	require.Len(t, questions, 1)
	reqID := questions[0].GetRequestId()

	second := branchFixtureOf(first.memoryFixture).secondMachine()
	// Delete the entry raw without calling WithEnded (simulating an older/partial writer).
	outcome := first.change(t, "old-machine", &leapmuxv1.StoredObject{
		ObjectId: seal.MemoryObjectPrefix + "e", ChangedBy: changedByUser(), Deleted: true,
	})
	require.Len(t, outcome.Versions, 1, "raw deletion ends nothing itself")

	for _, machine := range []*memoryFixture{second.memoryFixture, first.memoryFixture} {
		testutil.RequireEventually(t, func() bool {
			machine.svc.AccountStore.Refresh(t.Context())
			return machine.stored(reqID).Object.GetDeleted()
		}, "the FileMatch question ends automatically after sync")
		assert.Equal(t, "The entry was deleted.", machine.stored(reqID).Object.GetMemoryRequest().GetEndedReason())
	}
	assert.Equal(t, first.stored(reqID).ChangeID, second.stored(reqID).ChangeID, "it ends once")
	assert.Equal(t, noLongerWaits("The entry was deleted."), second.answers(reqID, true))
}
