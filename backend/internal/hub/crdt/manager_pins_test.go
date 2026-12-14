package crdt_test

import (
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestCheckoutPinLifecycle(t *testing.T) {
	t.Parallel()
	user, ws, worker := id.Generate(), id.Generate(), id.Generate()
	manager, _, _ := runManager(t, user, allowAll{}, 1000)
	seedRootInternal(t, manager, ws, "root")
	before := manager.Materialized(crdt.SubscriberFilter{})
	allowed, hidden := &captureSubscriber{}, &captureSubscriber{}
	excluded := crdt.SubscriberFilter{WorkspaceIDs: map[string]bool{"other": true}}
	_, stop := manager.Subscribe(&crdt.Subscriber{UserID: user, Send: allowed.send})
	defer stop()
	_, stopHidden := manager.Subscribe(&crdt.Subscriber{UserID: user, Filter: excluded, Send: hidden.send})
	defer stopHidden()
	submit := func(batch *pb.OpBatch, edit bool) *pb.BatchResult {
		t.Helper()
		results, err := manager.Submit(t.Context(), crdt.SubmitInput{PrincipalID: user, OriginClient: user, CanEditCheckoutPins: edit, Batches: []*pb.OpBatch{proto.CloneOf(batch)}})
		require.NoError(t, err)
		return results[0]
	}
	add := func(pin string) *pb.OpBatch {
		return &pb.OpBatch{BatchId: id.Generate(), Epoch: before.CurrentEpoch, Ops: []*pb.CrdtOp{{OpId: id.Generate(), Body: &pb.CrdtOp_AddCheckoutPin{AddCheckoutPin: &pb.AddCheckoutPinOp{WorkspaceId: ws, WorkerId: worker, PinId: pin}}}}}
	}
	a, b := id.Generate(), id.Generate()
	first := add(a)
	denied, err := manager.Submit(t.Context(), crdt.SubmitInput{CanEditCheckoutPins: true, Batches: []*pb.OpBatch{proto.CloneOf(first)}})
	require.NoError(t, err)
	require.Equal(t, pb.BatchRejectionReason_BATCH_REJECTION_FORBIDDEN_WORKSPACE, denied[0].GetRejected().GetReason())
	type submission struct {
		batch   *pb.OpBatch
		results []*pb.BatchResult
		err     error
	}
	start := make(chan struct{})
	submissions := make(chan submission, 2)
	for _, candidate := range []*pb.OpBatch{first, add(a)} {
		go func() {
			<-start
			results, err := manager.Submit(t.Context(), crdt.SubmitInput{PrincipalID: user, OriginClient: user, CanEditCheckoutPins: true, Batches: []*pb.OpBatch{proto.CloneOf(candidate)}})
			submissions <- submission{batch: candidate, results: results, err: err}
		}()
	}
	close(start)
	var accepted, rejected int
	for range 2 {
		submitted := <-submissions
		require.NoError(t, submitted.err)
		require.Len(t, submitted.results, 1)
		if submitted.results[0].GetCommitted() != nil {
			first = submitted.batch
			accepted++
		} else {
			require.NotNil(t, submitted.results[0].GetRejected())
			rejected++
		}
	}
	require.Equal(t, 1, accepted)
	require.Equal(t, 1, rejected)
	require.Equal(t, pb.BatchRejectionReason_BATCH_REJECTION_FORBIDDEN_WORKSPACE, submit(first, false).GetRejected().GetReason())
	// Replay the committed body with a different envelope. A receipt alone
	// cannot authorize close plans or unknown payloads.
	for _, mutate := range []func(*pb.OpBatch){
		func(batch *pb.OpBatch) { batch.TabClosePlans = []*pb.TabClosePlan{{}} },
		func(batch *pb.OpBatch) { batch.StructuralTabClosePlans = []*pb.StructuralTabClosePlan{{}} },
		func(batch *pb.OpBatch) { batch.ProtoReflect().SetUnknown([]byte{0x78, 1}) },
		func(batch *pb.OpBatch) { batch.Ops[0].ProtoReflect().SetUnknown([]byte{0x78, 1}) },
	} {
		replay := proto.CloneOf(first)
		mutate(replay)
		require.Equal(t, pb.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, submit(replay, true).GetRejected().GetReason())
	}
	require.Len(t, manager.State().Workspaces[ws].Pins, 1)
	require.NotNil(t, submit(add(b), true).GetCommitted())
	require.Empty(t, before.Workspaces[ws].Pins)
	require.Empty(t, manager.Materialized(excluded).Workspaces)
	both := manager.State()
	require.Len(t, both.Workspaces[ws].Pins, 2)
	remove := &pb.OpBatch{BatchId: id.Generate(), Epoch: before.CurrentEpoch, Ops: []*pb.CrdtOp{{OpId: id.Generate(), Body: &pb.CrdtOp_RemoveCheckoutPin{RemoveCheckoutPin: &pb.RemoveCheckoutPinOp{WorkspaceId: ws, PinId: a}}}}}
	require.NotNil(t, submit(remove, true).GetCommitted())
	require.Nil(t, both.Workspaces[ws].Pins[a].RemovedAt)
	require.NotNil(t, submit(first, true).GetCommitted())
	state := crdt.CloneState(manager.State())
	require.NotNil(t, state.Workspaces[ws].Pins[a].RemovedAt)
	require.Empty(t, state.Tabs)
	require.Len(t, manager.Materialized(crdt.SubscriberFilter{}).Workspaces[ws].Pins, 1)
	require.NotEmpty(t, allowed.snapshot())
	for _, frame := range hidden.snapshot() {
		require.Nil(t, frame.GetBatch())
	}
	delta, err := manager.SubscribeWithACL(t.Context(), &crdt.Subscriber{UserID: user, Send: (&captureSubscriber{}).send}, before.MaxHlc, before.CurrentEpoch, func() (map[string]bool, error) { return map[string]bool{ws: true}, nil })
	require.NoError(t, err)
	defer delta.Unsub()()
	require.Equal(t, crdt.SubscribeDelta, delta.Mode())
	batches := deltaBatchFrames(t, delta.Delta())
	require.Len(t, batches, 3)
	detached := crdt.CloneState(state)
	crdt.Apply(detached, batches[0].Ops[0])
	require.True(t, proto.Equal(state, detached))
	require.Equal(t, 1, crdt.PruneTombstonesAtOrBelow(detached, state.MaxHlc))
	require.NotContains(t, detached.Workspaces[ws].Pins, a)
	require.Contains(t, detached.Workspaces[ws].Pins, b)
	// A peer already removed a. Its absence and an unknown pin must not
	// prevent the same request from removing b.
	absent := id.Generate()
	multi := &pb.OpBatch{BatchId: id.Generate(), Epoch: before.CurrentEpoch}
	for _, pinID := range []string{b, absent, a} {
		op := proto.CloneOf(remove.Ops[0])
		op.OpId = id.Generate()
		op.GetRemoveCheckoutPin().PinId = pinID
		multi.Ops = append(multi.Ops, op)
	}
	for _, mutate := range []func(*pb.CrdtOp){
		func(op *pb.CrdtOp) { op.OpId = multi.Ops[0].OpId },
		func(op *pb.CrdtOp) { op.GetRemoveCheckoutPin().PinId = b },
		func(op *pb.CrdtOp) { op.GetRemoveCheckoutPin().WorkspaceId = id.Generate() },
	} {
		invalid := proto.CloneOf(multi)
		mutate(invalid.Ops[2])
		require.Equal(t, pb.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, submit(invalid, true).GetRejected().GetReason())
		require.True(t, proto.Equal(state, manager.State()))
	}
	require.NotNil(t, submit(multi, true).GetCommitted())
	removed := manager.State().Workspaces[ws].Pins
	require.NotContains(t, removed, absent)
	require.NotNil(t, removed[b].GetRemovedAt())
	require.Empty(t, manager.Materialized(crdt.SubscriberFilter{}).Workspaces[ws].Pins)
	manager.SeedStateForTest(func(s *pb.UserCrdtState) { s.CurrentEpoch += 2 })
	require.Equal(t, pb.BatchRejectionReason_BATCH_REJECTION_STALE_EPOCH, submit(first, true).GetRejected().GetReason())
	crdt.Apply(detached, &pb.CrdtOp{CanonicalHlc: state.MaxHlc, Body: &pb.CrdtOp_TombstoneWorkspace{TombstoneWorkspace: &pb.TombstoneWorkspaceOp{WorkspaceId: ws}}})
	crdt.Apply(detached, batches[1].Ops[0])
	require.NotContains(t, detached.Workspaces, ws)
}
