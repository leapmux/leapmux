package crdt_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func publicationRequest(tabID string) *leapmuxv1.TabPublication {
	return &leapmuxv1.TabPublication{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, Creation: &leapmuxv1.TabCreation{TabId: tabID, Placement: &leapmuxv1.TabPlacement{WorkspaceId: "ws", Destination: &leapmuxv1.TabPlacement_TileId{TileId: "root"}, Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_LAST}}}
}

func TestPublishTab_ReplayDoesNotMoveOrRevive(t *testing.T) {
	manager, _, _ := runManager(t, "user-1", allowAll{}, 1000)
	seedRootInternal(t, manager, "ws", "root")
	request := publicationRequest("tab")
	first, err := manager.PublishTab(t.Context(), "worker", request, nil)
	require.NoError(t, err)
	require.NotNil(t, first.GetPublished())
	results, err := manager.SubmitInternal(t.Context(), crdt.SubmitInput{Batches: []*leapmuxv1.OpBatch{addTabBatch(t, "move", "tab", "root", "worker", "z")}})
	require.NoError(t, err)
	require.NotNil(t, results[0].GetCommitted())
	again, err := manager.PublishTab(t.Context(), "worker", request, nil)
	require.NoError(t, err)
	assert.True(t, proto.Equal(first, again))
	assert.Equal(t, "z", manager.Materialized(crdt.SubscriberFilter{}).GetTabs()["tab"].GetPosition().GetValue())
	changed := proto.CloneOf(request)
	changed.Creation.Placement.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_FIRST
	_, err = manager.PublishTab(t.Context(), "worker", changed, nil)
	require.Error(t, err)
	_, err = manager.SubmitInternal(t.Context(), crdt.SubmitInput{Batches: []*leapmuxv1.OpBatch{{BatchId: "close", Ops: []*leapmuxv1.CrdtOp{{OpId: "close-op", Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: first.GetPublished().GetTab()}}}}}}})
	require.NoError(t, err)
	again, err = manager.PublishTab(t.Context(), "worker", request, nil)
	require.NoError(t, err)
	assert.True(t, proto.Equal(first, again))
	assert.NotContains(t, manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), "tab")
}

func TestPublishTab_CommitAndRejectionFailuresRemainRetryable(t *testing.T) {
	manager, journal, _ := runManager(t, "user-1", allowAll{}, 1000)
	seedRootInternal(t, manager, "ws", "root")
	failure := errors.New("publication storage failed")
	journal.mu.Lock()
	journal.commitErr = failure
	journal.mu.Unlock()
	response, err := manager.PublishTab(t.Context(), "worker", publicationRequest("tab"), nil)
	require.ErrorIs(t, err, failure)
	assert.Nil(t, response)
	assert.NotContains(t, manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), "tab")
	journal.mu.Lock()
	journal.commitErr = nil
	journal.mu.Unlock()
	response, err = manager.PublishTab(t.Context(), "worker", publicationRequest("tab"), nil)
	require.NoError(t, err)
	require.NotNil(t, response.GetPublished())
	invalid := publicationRequest("invalid")
	invalid.Creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: "missing"}
	journal.mu.Lock()
	journal.commitErr = failure
	journal.mu.Unlock()
	response, err = manager.PublishTab(t.Context(), "worker", invalid, nil)
	require.ErrorIs(t, err, failure)
	assert.Nil(t, response)
	journal.mu.Lock()
	journal.commitErr = nil
	journal.mu.Unlock()
	response, err = manager.PublishTab(t.Context(), "worker", invalid, nil)
	require.NoError(t, err)
	require.NotNil(t, response.GetRejected())
	manager.SeedStateForTest(func(state *leapmuxv1.UserCrdtState) {
		state.Nodes["missing"] = &leapmuxv1.NodeRecord{NodeId: "missing", ParentId: "root", Kind: &leapmuxv1.LWWNodeKind{Value: leapmuxv1.NodeKind_NODE_KIND_LEAF}}
	})
	repeated, err := manager.PublishTab(t.Context(), "worker", invalid, nil)
	require.NoError(t, err)
	assert.True(t, proto.Equal(response, repeated))
	assert.NotContains(t, manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), "invalid")
}

func TestPublishTab_ResolvesInsertionAndSerializesConcurrentCalls(t *testing.T) {
	manager, _, _ := runManager(t, "user-1", allowAll{}, 1000)
	seedRootInternal(t, manager, "ws", "root")
	last, err := manager.PublishTab(t.Context(), "worker", publicationRequest("last"), nil)
	require.NoError(t, err)
	require.NotNil(t, last.GetPublished())
	firstRequest := publicationRequest("first")
	firstRequest.Creation.Placement.Destination = &leapmuxv1.TabPlacement_FirstLeaf{FirstLeaf: &emptypb.Empty{}}
	firstRequest.Creation.Placement.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_FIRST
	first, err := manager.PublishTab(t.Context(), "worker", firstRequest, nil)
	require.NoError(t, err)
	require.NotNil(t, first.GetPublished())
	assert.Less(t, first.GetPublished().GetPosition(), last.GetPublished().GetPosition())
	middleRequest := publicationRequest("middle")
	middleRequest.Creation.Placement.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_AFTER
	middleRequest.Creation.Placement.RelativeTabId = "first"
	var wg sync.WaitGroup
	responses := make(chan *leapmuxv1.PublishTabResponse, 8)
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			response, err := manager.PublishTab(t.Context(), "worker", middleRequest, nil)
			responses <- response
			errs <- err
		})
	}
	wg.Wait()
	close(responses)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	var middle *leapmuxv1.PublishTabResponse
	for response := range responses {
		require.NotNil(t, response.GetPublished())
		if middle == nil {
			middle = response
		} else {
			assert.True(t, proto.Equal(middle, response))
		}
	}
	assert.Greater(t, middle.GetPublished().GetPosition(), first.GetPublished().GetPosition())
	assert.Less(t, middle.GetPublished().GetPosition(), last.GetPublished().GetPosition())
	assert.Len(t, manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), 3)
	insert := func(tab, anchor string, where leapmuxv1.TabInsertion) *leapmuxv1.PublishTabResponse {
		req := publicationRequest(tab)
		req.Creation.Placement.RelativeTabId = anchor
		req.Creation.Placement.Insertion = where
		reply, err := manager.PublishTab(t.Context(), "worker", req, nil)
		require.NoError(t, err)
		return reply
	}
	require.NotNil(t, insert("missing", "unknown", leapmuxv1.TabInsertion_TAB_INSERTION_AFTER).GetRejected())
	require.NotNil(t, insert("second", "first", leapmuxv1.TabInsertion_TAB_INSERTION_AFTER).GetPublished())
	require.NotNil(t, insert("third", "middle", leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE).GetPublished())
	tabs := manager.Materialized(crdt.SubscriberFilter{}).GetTabs()
	require.Len(t, tabs, 5)
	for _, pair := range [][2]string{{"first", "second"}, {"second", "third"}, {"third", "middle"}, {"middle", "last"}} {
		assert.Less(t, tabs[pair[0]].GetPosition().GetValue(), tabs[pair[1]].GetPosition().GetValue())
	}
}

type heldPublicationAuth struct {
	allowAll
	reached chan struct{}
	release chan struct{}
}

func (a heldPublicationAuth) CanUseWorker(ctx context.Context, workerID, _ string) (bool, error) {
	if workerID != "second-worker" {
		return true, nil
	}
	select {
	case <-a.reached:
	default:
		close(a.reached)
	}
	select {
	case <-a.release:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func TestPublishTab_CompetingAfterRequestsUseCommitOrder(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		auth := heldPublicationAuth{reached: make(chan struct{}), release: make(chan struct{})}
		releaseSecond := sync.OnceFunc(func() { close(auth.release) })
		defer releaseSecond()
		manager, _, _ := runManager(t, "user-1", auth, 1000)
		seedRootInternal(t, manager, "ws", "root")

		for _, tabID := range []string{"anchor", "last"} {
			response, err := manager.PublishTab(t.Context(), "worker", publicationRequest(tabID), nil)
			require.NoError(t, err)
			require.NotNil(t, response.GetPublished())
		}

		type publicationResult struct {
			response *leapmuxv1.PublishTabResponse
			err      error
		}
		firstLaunchStarted := make(chan struct{})
		firstWorkerReady := make(chan struct{})
		firstResult := make(chan publicationResult, 1)
		secondResult := make(chan publicationResult, 1)
		afterAnchor := func(tabID string) *leapmuxv1.TabPublication {
			request := publicationRequest(tabID)
			request.Creation.Placement.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_AFTER
			request.Creation.Placement.RelativeTabId = "anchor"
			return request
		}
		firstRequest := afterAnchor("first-launched")
		secondRequest := afterAnchor("second-launched")
		go func() {
			// The first Worker receives its launch intent before the second,
			// but prepares its resource more slowly.
			close(firstLaunchStarted)
			select {
			case <-firstWorkerReady:
			case <-t.Context().Done():
				return
			}
			response, err := manager.PublishTab(t.Context(), "worker", firstRequest, nil)
			firstResult <- publicationResult{response: response, err: err}
		}()
		<-firstLaunchStarted
		go func() {
			response, err := manager.PublishTab(t.Context(), "second-worker", secondRequest, nil)
			secondResult <- publicationResult{response: response, err: err}
		}()
		select {
		case <-auth.reached:
		case result := <-secondResult:
			t.Fatalf("second launch returned before validation: %v", result)
		}

		// The second publication has resolved its position and is in validation.
		// Queue the first publication while the second remains uncommitted.
		close(firstWorkerReady)
		synctest.Wait()
		assert.Len(t, manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), 2)
		select {
		case result := <-firstResult:
			t.Fatalf("first launch returned before the second could commit: %v", result)
		default:
		}
		releaseSecond()

		first, second := <-firstResult, <-secondResult
		require.NoError(t, first.err)
		require.NoError(t, second.err)
		tabs := manager.Materialized(crdt.SubscriberFilter{}).GetTabs()
		require.Len(t, tabs, 4)
		previousPosition := ""
		for _, tabID := range []string{"anchor", "first-launched", "second-launched", "last"} {
			require.Contains(t, tabs, tabID)
			position := tabs[tabID].GetPosition().GetValue()
			require.Greater(t, position, previousPosition, "position for %s", tabID)
			previousPosition = position
		}
		for _, launch := range []struct {
			request  *leapmuxv1.TabPublication
			reply    *leapmuxv1.PublishTabResponse
			workerID string
		}{
			{firstRequest, first.response, "worker"},
			{secondRequest, second.response, "second-worker"},
		} {
			published := launch.reply.GetPublished()
			tabID := launch.request.GetCreation().GetTabId()
			require.NotNil(t, published)
			assert.Equal(t, tabID, published.GetTab().GetTabId())
			assert.Equal(t, "root", published.GetTileId())
			assert.Equal(t, tabs[tabID].GetPosition().GetValue(), published.GetPosition())
			replay, err := manager.PublishTab(t.Context(), launch.workerID, launch.request, nil)
			require.NoError(t, err)
			assert.True(t, proto.Equal(launch.reply, replay), "replay for %s", tabID)
		}
	})
}

func TestPublishTab_FirstLeafUsesVisibleGridOrder(t *testing.T) {
	manager, _, _ := runManager(t, "user-1", allowAll{}, 1000)
	seedRootInternal(t, manager, "ws", "root")
	const first = "\U0001F600"
	manager.SeedStateForTest(func(state *leapmuxv1.UserCrdtState) {
		root := state.Nodes["root"]
		root.Kind = &leapmuxv1.LWWNodeKind{Value: leapmuxv1.NodeKind_NODE_KIND_GRID}
		root.Rows = &leapmuxv1.LWWUint32{Value: 1}
		root.Cols = &leapmuxv1.LWWUint32{Value: 11}
		root.RowRatios = &leapmuxv1.LWWDoubles{Value: &leapmuxv1.DoubleList{Values: crdt.EqualRatios(1)}}
		root.ColRatios = &leapmuxv1.LWWDoubles{Value: &leapmuxv1.DoubleList{Values: crdt.EqualRatios(11)}}
		for id, position := range map[string]string{
			"hidden": "-1,0", first: "0,2", "\uE000": "0,2", "later": "0,10",
		} {
			state.Nodes[id] = &leapmuxv1.NodeRecord{
				NodeId: id, ParentId: "root",
				Kind:     &leapmuxv1.LWWNodeKind{Value: leapmuxv1.NodeKind_NODE_KIND_LEAF},
				Position: &leapmuxv1.LWWString{Value: position},
			}
		}
	})
	request := publicationRequest("open-in-grid")
	request.Creation.Placement.Destination = &leapmuxv1.TabPlacement_FirstLeaf{FirstLeaf: &emptypb.Empty{}}
	response, err := manager.PublishTab(t.Context(), "worker", request, nil)
	require.NoError(t, err)
	require.NotNil(t, response.GetPublished(), "publication response: %v", response)
	assert.Equal(t, first, response.GetPublished().GetTileId())
}

type publicationAuth struct{ workspace, worker bool }

func (a publicationAuth) CanAccessWorkspace(context.Context, string, string) (bool, error) {
	return a.workspace, nil
}
func (a publicationAuth) CanUseWorker(context.Context, string, string) (bool, error) {
	return a.worker, nil
}
func TestPublishTab_KeepsCanonicalAuthorization(t *testing.T) {
	for _, auth := range []publicationAuth{{false, true}, {true, false}} {
		t.Run(fmt.Sprintf("workspace_%t_worker_%t", auth.workspace, auth.worker), func(t *testing.T) {
			manager, _, _ := runManager(t, "user-1", auth, 1000)
			seedRootInternal(t, manager, "ws", "root")
			response, err := manager.PublishTab(t.Context(), "worker", publicationRequest("denied"), nil)
			require.NoError(t, err)
			require.NotNil(t, response.GetRejected())
			assert.Empty(t, manager.Materialized(crdt.SubscriberFilter{}).GetTabs())
		})
	}
}

func TestPublishTab_PreservesInsertionWhenRanksNeedRebalancing(t *testing.T) {
	cases := []struct {
		name           string
		ids, positions []string
		insertion      leapmuxv1.TabInsertion
		reference      string
		want           []string
	}{
		{"first before minimum", []string{"a"}, []string{"a"}, leapmuxv1.TabInsertion_TAB_INSERTION_FIRST, "", []string{"new", "a"}},
		{"before minimum", []string{"a"}, []string{"a"}, leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, "a", []string{"new", "a"}},
		{"between prefix ranks", []string{"a", "b"}, []string{"n", "na"}, leapmuxv1.TabInsertion_TAB_INSERTION_AFTER, "a", []string{"a", "new", "b"}},
		{"before second tied rank", []string{"a", "b"}, []string{"n", "n"}, leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, "b", []string{"a", "new", "b"}},
		{"after first tied rank", []string{"a", "b"}, []string{"n", "n"}, leapmuxv1.TabInsertion_TAB_INSERTION_AFTER, "a", []string{"a", "new", "b"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, _, _ := runManager(t, "user-1", allowAll{}, 1000)
			seedRootInternal(t, manager, "ws", "root")
			for i, id := range tc.ids {
				worker := "worker"
				if i == 1 {
					worker = "other-worker"
				}
				results, err := manager.SubmitInternal(t.Context(), crdt.SubmitInput{Batches: []*leapmuxv1.OpBatch{addTabBatch(t, "seed-"+id, id, "root", worker, tc.positions[i])}})
				require.NoError(t, err)
				require.NotNil(t, results[0].GetCommitted())
			}
			request := publicationRequest("new")
			request.Creation.Placement.Insertion = tc.insertion
			request.Creation.Placement.RelativeTabId = tc.reference
			response, err := manager.PublishTab(t.Context(), "worker", request, nil)
			require.NoError(t, err)
			require.NotNil(t, response.GetPublished())
			ordered := func() []string {
				tabs := manager.Materialized(crdt.SubscriberFilter{}).GetTabs()
				ids := make([]string, 0, len(tabs))
				for id := range tabs {
					ids = append(ids, id)
				}
				slices.SortFunc(ids, func(a, b string) int {
					if c := strings.Compare(tabs[a].GetPosition().GetValue(), tabs[b].GetPosition().GetValue()); c != 0 {
						return c
					}
					return strings.Compare(a, b)
				})
				return ids
			}
			assert.Equal(t, tc.want, ordered())
			before := manager.Materialized(crdt.SubscriberFilter{})
			replay, err := manager.PublishTab(t.Context(), "worker", request, nil)
			require.NoError(t, err)
			assert.True(t, proto.Equal(response, replay))
			assert.True(t, proto.Equal(before, manager.Materialized(crdt.SubscriberFilter{})), "replay must not rebalance again")
		})
	}
}

func TestCancelTabPublication_FencesOnlyUnpublishedAttempts(t *testing.T) {
	for _, publishFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("published_%t", publishFirst), func(t *testing.T) {
			manager, _, _ := runManager(t, "user-1", allowAll{}, 1000)
			seedRootInternal(t, manager, "ws", "root")
			request := publicationRequest("canceled")
			if publishFirst {
				response, err := manager.PublishTab(t.Context(), "worker", request, nil)
				require.NoError(t, err)
				require.NotNil(t, response.GetPublished())
			}
			for range 2 {
				outcome, err := manager.CancelTabPublication(t.Context(), "worker", request, leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_UNPUBLISHED_ONLY)
				require.NoError(t, err)
				if publishFirst {
					assert.Equal(t, leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_HOSTED, outcome)
				} else {
					assert.Equal(t, leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, outcome)
				}
			}
			response, err := manager.PublishTab(t.Context(), "worker", request, nil)
			require.NoError(t, err)
			if publishFirst {
				require.NotNil(t, response.GetPublished())
				assert.Contains(t, manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), "canceled")
			} else {
				require.NotNil(t, response.GetRejected())
				assert.NotContains(t, manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), "canceled")
			}
		})
	}
}

func TestCancelTabPublication_PreservesTabOnMismatchAndStorageFailure(t *testing.T) {
	manager, journal, _ := runManager(t, "user-1", allowAll{}, 1000)
	seedRootInternal(t, manager, "ws", "root")
	request := publicationRequest("protected")
	response, err := manager.PublishTab(t.Context(), "worker", request, nil)
	require.NoError(t, err)
	require.NotNil(t, response.GetPublished())
	for _, edge := range [][2]string{{"child", "protected"}, {"grandchild", "child"}} {
		child := publicationRequest(edge[0])
		child.Creation.Placement.ParentTabId = edge[1]
		child.InitiatingAuthority = &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}}
		placed, err := manager.PublishTab(t.Context(), "surviving-worker", child, func(context.Context, ...string) (bool, error) { return true, nil })
		require.NoError(t, err)
		require.Equal(t, edge[1], placed.GetPublished().GetParentTabId())
	}
	changed := proto.CloneOf(request)
	changed.Creation.Placement.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_FIRST
	_, err = manager.CancelTabPublication(t.Context(), "worker", changed, lostResourceMode)
	require.Error(t, err)
	assert.Contains(t, manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), "protected")
	failure := errors.New("cancellation storage failed")
	journal.mu.Lock()
	journal.commitErr = failure
	journal.mu.Unlock()
	_, err = manager.CancelTabPublication(t.Context(), "worker", request, lostResourceMode)
	require.ErrorIs(t, err, failure)
	assert.Contains(t, manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), "protected")
	journal.mu.Lock()
	journal.commitErr = nil
	journal.mu.Unlock()
	response, err = manager.PublishTab(t.Context(), "worker", request, nil)
	require.NoError(t, err)
	require.NotNil(t, response.GetPublished())
	outcome, err := manager.CancelTabPublication(t.Context(), "worker", request, lostResourceMode)
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, outcome)
	remaining := manager.Materialized(crdt.SubscriberFilter{}).GetTabs()
	assert.NotContains(t, remaining, "protected")
	require.NotNil(t, remaining["child"])
	require.NotNil(t, remaining["grandchild"])
	assert.Empty(t, remaining["child"].GetParentTabId().GetValue())
	assert.Equal(t, "child", remaining["grandchild"].GetParentTabId().GetValue())
	journal.mu.Lock()
	defer journal.mu.Unlock()
	assert.NotContains(t, journal.indexRows, "protected")
	assert.Equal(t, "surviving-worker", journal.indexRows["child"].WorkerID)
	assert.Empty(t, journal.indexRows["child"].ParentTabID)
	assert.Equal(t, "child", journal.indexRows["grandchild"].ParentTabID)
}

func TestResolveTabPublication_PreservesReceiptAfterClose(t *testing.T) {
	manager, _, _ := runManager(t, "user-1", allowAll{}, 1000)
	seedRootInternal(t, manager, "ws", "root")
	request := publicationRequest("resolved")
	published, err := manager.PublishTab(t.Context(), "worker", request, nil)
	require.NoError(t, err)
	current, err := manager.ResolveTabPublication(t.Context(), "worker", request)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_HOSTED, current.GetPresence())
	assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, current.GetArchiveState())
	assert.True(t, proto.Equal(published, current.GetReceipt()))
	_, err = manager.SubmitInternal(t.Context(), crdt.SubmitInput{Batches: []*leapmuxv1.OpBatch{{BatchId: "resolve-close", Ops: []*leapmuxv1.CrdtOp{{OpId: "resolve-close-op", Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: published.GetPublished().GetTab()}}}}}}})
	require.NoError(t, err)
	current, err = manager.ResolveTabPublication(t.Context(), "worker", request)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_ABSENT, current.GetPresence())
	assert.True(t, proto.Equal(published, current.GetReceipt()), "a current close does not rewrite creation proof")
	changed := proto.CloneOf(request)
	changed.Creation.Placement.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_FIRST
	_, err = manager.ResolveTabPublication(t.Context(), "worker", changed)
	require.Error(t, err)
}

func TestCancelTabPublication_PreservesReassignedCanonicalTab(t *testing.T) {
	manager, _, _ := runManager(t, "user-1", allowAll{}, 1000)
	seedRootInternal(t, manager, "ws", "root")
	request := publicationRequest("reassigned")
	result, err := manager.PublishTab(t.Context(), "worker", request, nil)
	require.NoError(t, err)
	require.NotNil(t, result.GetPublished())
	results, err := manager.SubmitInternal(t.Context(), crdt.SubmitInput{Batches: []*leapmuxv1.OpBatch{addTabBatch(t, "reassign-worker", "reassigned", "root", "replacement-worker", "n")}})
	require.NoError(t, err)
	require.NotNil(t, results[0].GetCommitted())
	current, err := manager.ResolveTabPublication(t.Context(), "worker", request)
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_REASSIGNED, current.GetPresence())
	_, err = manager.CancelTabPublication(t.Context(), "worker", request, lostResourceMode)
	require.Error(t, err, "another Worker holds the canonical tab")
	tab := manager.Materialized(crdt.SubscriberFilter{}).GetTabs()["reassigned"]
	require.NotNil(t, tab)
	assert.Equal(t, "replacement-worker", tab.GetWorkerId().GetValue())
	replay, err := manager.PublishTab(t.Context(), "worker", request, nil)
	require.NoError(t, err)
	require.NotNil(t, replay.GetPublished())
}

const lostResourceMode = leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE

func TestPublishChildTabAcrossWorkersAndCloseExactSubtree(t *testing.T) {
	t.Parallel()
	manager, journal, _ := runManager(t, "user-1", allowAll{}, 1000)
	seedRootInternal(t, manager, "ws", "root")
	parentRequest := publicationRequest("parent")
	parentRequest.TabType = leapmuxv1.TabType_TAB_TYPE_TERMINAL
	parent, err := manager.PublishTab(t.Context(), "parent-worker", parentRequest, nil)
	require.NoError(t, err)
	require.NotNil(t, parent.GetPublished())

	childRequest := publicationRequest("child")
	childRequest.Creation.Placement.ParentTabId = "parent"
	childRequest.InitiatingAuthority = &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}}
	child, err := manager.PublishTab(t.Context(), "child-worker", childRequest, func(_ context.Context, workers ...string) (bool, error) {
		return slices.Equal(workers, []string{"child-worker", "parent-worker"}), nil
	})
	require.NoError(t, err)
	require.Equal(t, "parent", child.GetPublished().GetParentTabId())
	state := manager.Materialized(crdt.SubscriberFilter{})
	require.NotNil(t, state.GetTabs()["parent"].GetParentTabId())
	require.Empty(t, state.GetTabs()["parent"].GetParentTabId().GetValue())
	require.Equal(t, "parent", state.GetTabs()["child"].GetParentTabId().GetValue())
	journal.mu.Lock()
	childIndex := journal.indexRows["child"]
	journal.mu.Unlock()
	require.Equal(t, "parent", childIndex.ParentTabID)

	epoch := state.GetCurrentEpoch()
	closeOp := func(ident *leapmuxv1.TabIdent) *leapmuxv1.CrdtOp {
		return &leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: ident}}}
	}
	submit := func(batch *leapmuxv1.OpBatch) *leapmuxv1.BatchResult {
		t.Helper()
		batch.Epoch = epoch
		results, err := manager.Submit(t.Context(), crdt.SubmitInput{PrincipalID: "user-1", OriginClient: "client", Batches: []*leapmuxv1.OpBatch{batch}})
		require.NoError(t, err)
		require.Len(t, results, 1)
		return results[0]
	}
	parentID, childID := parent.GetPublished().GetTab(), child.GetPublished().GetTab()
	ops := []*leapmuxv1.CrdtOp{closeOp(parentID), closeOp(childID)}
	refused := submit(&leapmuxv1.OpBatch{BatchId: "unguarded", Ops: ops})
	require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_SUBTREE_CHANGED, refused.GetRejected().GetReason())
	require.Contains(t, manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), "parent")
	target := func(ident *leapmuxv1.TabIdent) *leapmuxv1.TabCloseTarget {
		row := state.GetTabs()[ident.GetTabId()]
		return &leapmuxv1.TabCloseTarget{Tab: ident, WorkspaceId: "ws", WorkerId: row.GetWorkerId().GetValue(), ParentTabId: row.GetParentTabId().GetValue(), ParentHlc: row.GetParentTabId().GetHlc()}
	}
	plan := &leapmuxv1.TabClosePlan{Root: target(parentID), Descendants: []*leapmuxv1.TabCloseTarget{target(childID)}}
	commit := submit(&leapmuxv1.OpBatch{BatchId: "guarded", Ops: ops, TabClosePlans: []*leapmuxv1.TabClosePlan{plan}})
	require.NotNil(t, commit.GetCommitted(), commit)
	retired, err := manager.CheckTabRetirement(t.Context(), "child-worker", []*leapmuxv1.TabIdent{parentID, childID})
	require.NoError(t, err)
	require.Len(t, retired, 1)
	require.Equal(t, "child", retired[0].GetTabId())

	duplicate, err := manager.PublishTab(t.Context(), "another-worker", childRequest, nil)
	require.NoError(t, err)
	require.NotNil(t, duplicate.GetRejected())
	original, err := manager.PublishTab(t.Context(), "child-worker", childRequest, nil)
	require.NoError(t, err)
	require.True(t, proto.Equal(child, original))
}

func TestTabHierarchyRejectsStaleCloseAfterDetachAndAttach(t *testing.T) {
	t.Parallel()
	manager, _, _ := runManager(t, "user-1", allowAll{}, 1000)
	seedRootInternal(t, manager, "ws", "root")
	parent, err := manager.PublishTab(t.Context(), "worker", publicationRequest("parent"), nil)
	require.NoError(t, err)
	request := publicationRequest("child")
	request.Creation.Placement.ParentTabId = "parent"
	request.InitiatingAuthority = &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}}
	child, err := manager.PublishTab(t.Context(), "worker", request, func(context.Context, ...string) (bool, error) { return true, nil })
	require.NoError(t, err)
	require.NotNil(t, child.GetPublished())

	state := manager.Materialized(crdt.SubscriberFilter{})
	parentTab, childTab := parent.GetPublished().GetTab(), child.GetPublished().GetTab()
	toTarget := func(ident *leapmuxv1.TabIdent) *leapmuxv1.TabCloseTarget {
		record := state.GetTabs()[ident.GetTabId()]
		return &leapmuxv1.TabCloseTarget{
			Tab: ident, WorkspaceId: "ws", WorkerId: "worker",
			ParentTabId: record.GetParentTabId().GetValue(), ParentHlc: record.GetParentTabId().GetHlc(),
		}
	}
	plan := &leapmuxv1.TabClosePlan{
		Root: toTarget(parentTab), Descendants: []*leapmuxv1.TabCloseTarget{toTarget(childTab)},
	}
	submit := func(batchID string, ops []*leapmuxv1.CrdtOp, plans ...*leapmuxv1.TabClosePlan) *leapmuxv1.BatchResult {
		t.Helper()
		batch := &leapmuxv1.OpBatch{BatchId: batchID, Epoch: state.GetCurrentEpoch(), Ops: ops, TabClosePlans: plans}
		outcomes, err := manager.Submit(t.Context(), crdt.SubmitInput{PrincipalID: "user-1", OriginClient: "device", Batches: []*leapmuxv1.OpBatch{batch}})
		require.NoError(t, err)
		require.Len(t, outcomes, 1)
		return outcomes[0]
	}
	setParent := func(tab *leapmuxv1.TabIdent, parent string) *leapmuxv1.CrdtOp {
		return &leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_SetTabRegister{
			SetTabRegister: &leapmuxv1.SetTabRegisterOp{Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_ParentTabId{ParentTabId: parent}},
		}}
	}
	require.NotNil(t, submit("detach", []*leapmuxv1.CrdtOp{setParent(childTab, "")}).GetCommitted())
	require.NotNil(t, submit("reattach", []*leapmuxv1.CrdtOp{setParent(childTab, "parent")}).GetCommitted())
	cycle := submit("cycle", []*leapmuxv1.CrdtOp{setParent(parentTab, "child")})
	require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_PARENT_INVALID, cycle.GetRejected().GetReason())

	closeOps := make([]*leapmuxv1.CrdtOp, 0, 2)
	for _, tab := range []*leapmuxv1.TabIdent{parentTab, childTab} {
		closeOps = append(closeOps, &leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: tab}}})
	}
	stale := submit("stale-close", closeOps, plan)
	require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_SUBTREE_CHANGED, stale.GetRejected().GetReason())
	final := manager.Materialized(crdt.SubscriberFilter{})
	require.Contains(t, final.GetTabs(), "parent")
	require.Contains(t, final.GetTabs(), "child")
}

func TestInventoryDetachesSurvivingChildAndClosesNativeTranscript(t *testing.T) {
	t.Parallel()
	manager, _, _ := runManager(t, "user-1", allowAll{}, 1000)
	seedRootInternal(t, manager, "ws", "root")
	published, err := manager.PublishTab(t.Context(), "worker", publicationRequest("native-root"), nil)
	require.NoError(t, err)
	require.NotNil(t, published.GetPublished())
	inventory, err := manager.BeginWorkerTabInventory(t.Context(), "worker")
	require.NoError(t, err)

	allowReach := func(context.Context, ...string) (bool, error) { return true, nil }
	ordinaryChild := publicationRequest("ordinary-child")
	ordinaryChild.Creation.Placement.ParentTabId = "native-root"
	ordinaryChild.InitiatingAuthority = &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}}
	child, err := manager.PublishTab(t.Context(), "other-worker", ordinaryChild, allowReach)
	require.NoError(t, err)
	require.NotNil(t, child.GetPublished())
	viewRequest := &leapmuxv1.PlaceNativeAgentTabRequest{
		Creation: publicationRequest("native-view").GetCreation(), RootAgentId: "native-root",
		InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
	}
	view, err := manager.PlaceNativeAgentTab(t.Context(), "worker", viewRequest, allowReach)
	require.NoError(t, err)
	require.Equal(t, "native-view", view.GetTab().GetTabId())
	require.NoError(t, manager.FinishWorkerTabInventory(t.Context(), inventory))

	state := manager.Materialized(crdt.SubscriberFilter{})
	require.NotContains(t, state.GetTabs(), "native-root")
	require.NotContains(t, state.GetTabs(), "native-view")
	require.NotNil(t, state.GetTabs()["ordinary-child"].GetParentTabId())
	require.Empty(t, state.GetTabs()["ordinary-child"].GetParentTabId().GetValue())
	_, err = manager.PlaceNativeAgentTab(t.Context(), "worker", viewRequest, allowReach)
	require.Error(t, err)
}

func TestStructuralTabCloseRejectsOverlappingEmptyTargets(t *testing.T) {
	t.Parallel()
	for _, outerFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("outer_first_%t", outerFirst), func(t *testing.T) {
			manager, journal, _ := runManager(t, "user-1", allowAll{}, 1000)
			seedRootInternal(t, manager, "ws", "root")
			manager.SeedStateForTest(func(state *leapmuxv1.UserCrdtState) {
				grid := state.Nodes["root"]
				grid.Kind = &leapmuxv1.LWWNodeKind{Value: leapmuxv1.NodeKind_NODE_KIND_GRID}
				grid.Rows = &leapmuxv1.LWWUint32{Value: 1}
				grid.Cols = &leapmuxv1.LWWUint32{Value: 1}
				grid.RowRatios = &leapmuxv1.LWWDoubles{Value: &leapmuxv1.DoubleList{Values: crdt.EqualRatios(1)}}
				grid.ColRatios = &leapmuxv1.LWWDoubles{Value: &leapmuxv1.DoubleList{Values: crdt.EqualRatios(1)}}
				state.Nodes["tile"] = &leapmuxv1.NodeRecord{
					NodeId: "tile", ParentId: "root",
					Kind:     &leapmuxv1.LWWNodeKind{Value: leapmuxv1.NodeKind_NODE_KIND_LEAF},
					Position: &leapmuxv1.LWWString{Value: "0,0"},
				}
			})
			pre := manager.Materialized(crdt.SubscriberFilter{})
			_, before, err := journal.LoadState(t.Context(), "user-1")
			require.NoError(t, err)
			plans := []*leapmuxv1.StructuralTabClosePlan{
				{Target: &leapmuxv1.StructuralTabClosePlan_NodeId{NodeId: "root"}},
				{Target: &leapmuxv1.StructuralTabClosePlan_NodeId{NodeId: "tile"}},
			}
			if !outerFirst {
				slices.Reverse(plans)
			}
			batch := &leapmuxv1.OpBatch{
				BatchId: "overlapping-empty-targets", Epoch: pre.GetCurrentEpoch(), StructuralTabClosePlans: plans,
				Ops: []*leapmuxv1.CrdtOp{
					{Body: &leapmuxv1.CrdtOp_SetNodeRegister{SetNodeRegister: &leapmuxv1.SetNodeRegisterOp{
						NodeId: "tile", Field: &leapmuxv1.SetNodeRegisterOp_Position{Position: "0,0"},
					}}},
				},
			}
			results, err := manager.Submit(t.Context(), crdt.SubmitInput{
				PrincipalID: "user-1", OriginClient: "browser", Batches: []*leapmuxv1.OpBatch{batch},
			})
			require.NoError(t, err)
			require.Len(t, results, 1)
			require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_SUBTREE_CHANGED, results[0].GetRejected().GetReason())
			assert.True(t, proto.Equal(pre, manager.Materialized(crdt.SubscriberFilter{})))
			_, after, err := journal.LoadState(t.Context(), "user-1")
			require.NoError(t, err)
			assert.Len(t, after, len(before))
		})
	}
}

// A structural plan proves the tabs that its own target holds. Two plans in
// one batch cannot satisfy each other's proof, and exact proofs commit in
// either order.
func TestStructuralTabCloseBindsEachProofToItsWindow(t *testing.T) {
	t.Parallel()
	windows := []struct{ window, tile, tab string }{
		{"window-a", "tile-a", "tab-a"},
		{"window-b", "tile-b", "tab-b"},
	}
	const unrelated = "unrelated-tab"
	for _, tc := range []struct {
		name      string
		exchanged bool
		reverse   bool
	}{
		{"exchanged proofs", true, false},
		{"exact proofs with the first window first", false, false},
		{"exact proofs with the second window first", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, journal, _ := runManager(t, "user-1", allowAll{}, 1000)
			seedRootInternal(t, manager, "ws", "root")
			worker := &leapmuxv1.LWWString{Value: "worker"}
			topLevel := &leapmuxv1.LWWString{Hlc: &leapmuxv1.HLC{Physical: 1, ClientId: "hub"}}
			manager.SeedStateForTest(func(state *leapmuxv1.UserCrdtState) {
				for _, w := range windows {
					state.Nodes[w.tile] = &leapmuxv1.NodeRecord{NodeId: w.tile, Kind: &leapmuxv1.LWWNodeKind{Value: leapmuxv1.NodeKind_NODE_KIND_LEAF}}
					state.FloatingWindows[w.window] = &leapmuxv1.FloatingWindowRecord{
						WindowId: w.window, RootNodeId: w.tile, WorkspaceId: &leapmuxv1.LWWString{Value: "ws"},
					}
					state.Tabs[w.tab] = &leapmuxv1.TabRecord{
						TabId: w.tab, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT,
						TileId: &leapmuxv1.LWWString{Value: w.tile}, WorkerId: worker, Position: &leapmuxv1.LWWString{Value: "a"},
						ParentTabId: topLevel,
					}
				}
				state.Tabs[unrelated] = &leapmuxv1.TabRecord{
					TabId: unrelated, TabType: leapmuxv1.TabType_TAB_TYPE_FILE,
					TileId: &leapmuxv1.LWWString{Value: "root"}, WorkerId: worker, Position: &leapmuxv1.LWWString{Value: "a"},
					ParentTabId: topLevel,
				}
			})
			pre := manager.Materialized(crdt.SubscriberFilter{})
			_, before, err := journal.LoadState(t.Context(), "user-1")
			require.NoError(t, err)

			// Each ordinary member also carries its ordinary close proof.
			ordinaryProof := func(w struct{ window, tile, tab string }) *leapmuxv1.TabClosePlan {
				row := pre.GetTabs()[w.tab]
				return &leapmuxv1.TabClosePlan{Root: &leapmuxv1.TabCloseTarget{
					Tab: &leapmuxv1.TabIdent{TabType: row.GetTabType(), TabId: w.tab}, WorkspaceId: "ws",
					WorkerId: row.GetWorkerId().GetValue(), ParentTabId: row.GetParentTabId().GetValue(), ParentHlc: row.GetParentTabId().GetHlc(),
				}}
			}
			proofs := make([]*leapmuxv1.TabIdent, len(windows))
			for i, w := range windows {
				proofs[i] = &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: w.tab}
			}
			if tc.exchanged {
				proofs[0], proofs[1] = proofs[1], proofs[0]
			}
			var plans []*leapmuxv1.StructuralTabClosePlan
			var ops []*leapmuxv1.CrdtOp
			for i, w := range windows {
				// The tombstones and the ordinary proofs stay exact. Only the structural proof moves between the plans.
				ops = append(ops, &leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{
					Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: w.tab},
				}}})
				ops = append(ops,
					&leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_TombstoneNode{TombstoneNode: &leapmuxv1.TombstoneNodeOp{NodeId: w.tile}}},
					&leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_TombstoneFloatingWindow{TombstoneFloatingWindow: &leapmuxv1.TombstoneFloatingWindowOp{WindowId: w.window}}},
				)
				plans = append(plans, &leapmuxv1.StructuralTabClosePlan{
					Target:       &leapmuxv1.StructuralTabClosePlan_FloatingWindowId{FloatingWindowId: w.window},
					PhysicalTabs: []*leapmuxv1.TabIdent{proofs[i]},
				})
			}
			if tc.reverse {
				slices.Reverse(plans)
				slices.Reverse(ops)
			}
			results, err := manager.Submit(t.Context(), crdt.SubmitInput{
				PrincipalID: "user-1", OriginClient: "browser",
				Batches: []*leapmuxv1.OpBatch{{
					BatchId: "two-windows", Epoch: pre.GetCurrentEpoch(), StructuralTabClosePlans: plans, Ops: ops,
					TabClosePlans: []*leapmuxv1.TabClosePlan{ordinaryProof(windows[0]), ordinaryProof(windows[1])},
				}},
			})
			require.NoError(t, err)
			require.Len(t, results, 1)

			after := manager.Materialized(crdt.SubscriberFilter{})
			if tc.exchanged {
				require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_SUBTREE_CHANGED, results[0].GetRejected().GetReason())
				assert.True(t, proto.Equal(pre, after))
				_, entries, err := journal.LoadState(t.Context(), "user-1")
				require.NoError(t, err)
				assert.Len(t, entries, len(before))
				return
			}
			require.NotNil(t, results[0].GetCommitted(), results[0])
			for _, w := range windows {
				assert.NotContains(t, after.GetTabs(), w.tab)
				// The projection drops a closed window and its root, or keeps them as tombstones.
				window, node := after.GetFloatingWindows()[w.window], after.GetNodes()[w.tile]
				assert.False(t, window != nil && crdt.HLCIsZero(window.GetTombstoneAt()), "window %s stays live", w.window)
				assert.False(t, node != nil && crdt.HLCIsZero(node.GetTombstoneAt()), "root %s stays live", w.tile)
			}
			assert.Contains(t, after.GetTabs(), unrelated)
		})
	}
}

func TestNativeTabPlacementPreservesLineageThroughCompaction(t *testing.T) {
	t.Parallel()
	for _, otherWorker := range []bool{false, true} {
		t.Run(fmt.Sprintf("other_worker_%t", otherWorker), func(t *testing.T) {
			manager, journal, _ := runManager(t, "user-1", allowAll{}, 1000)
			seedRootInternal(t, manager, "ws", "root")
			targetWorker := "worker"
			if otherWorker {
				targetWorker = "other-worker"
			}
			root, err := manager.PublishTab(t.Context(), "worker", publicationRequest("native-root"), nil)
			require.NoError(t, err)
			require.NotNil(t, root.GetPublished())
			other, err := manager.PublishTab(t.Context(), targetWorker, publicationRequest("other-root"), nil)
			require.NoError(t, err)
			require.NotNil(t, other.GetPublished())
			request := &leapmuxv1.PlaceNativeAgentTabRequest{
				Creation: publicationRequest("native-view").GetCreation(), RootAgentId: "native-root",
				InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
			}
			reach := func(context.Context, ...string) (bool, error) { return true, nil }
			view, err := manager.PlaceNativeAgentTab(t.Context(), "worker", request, reach)
			require.NoError(t, err)
			closed, err := manager.Submit(t.Context(), crdt.SubmitInput{
				PrincipalID: "user-1", OriginClient: "browser",
				Batches: []*leapmuxv1.OpBatch{{BatchId: "close-native-view", Epoch: 1, Ops: []*leapmuxv1.CrdtOp{
					{Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: view.GetTab()}}},
				}}},
			})
			require.NoError(t, err)
			require.NotNil(t, closed[0].GetCommitted())
			manager.TickHousekeeping(t.Context())
			persisted, _, err := journal.LoadState(t.Context(), "user-1")
			require.NoError(t, err)
			require.Zero(t, crdt.HLCCmp(closed[0].GetCommitted().GetMaxHlc(), persisted.GetCompactionWatermark()))

			conflict := proto.CloneOf(request)
			conflict.RootAgentId = "other-root"
			_, err = manager.PlaceNativeAgentTab(t.Context(), targetWorker, conflict, reach)
			require.Error(t, err, "a different root cannot claim a closed transcript after compaction")

			ordinary := publicationRequest(view.GetTab().GetTabId())
			collision, err := manager.PublishTab(t.Context(), targetWorker, ordinary, nil)
			require.NoError(t, err)
			require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, collision.GetRejected().GetReason())
			retry, err := manager.PublishTab(t.Context(), targetWorker, ordinary, nil)
			require.NoError(t, err)
			assert.True(t, proto.Equal(collision, retry))
			_, err = journal.LookupTabPublicationByTabID(t.Context(), "user-1", ordinary.GetCreation().GetTabId())
			assert.ErrorIs(t, err, crdt.ErrNotFound)

			reopened, err := manager.PlaceNativeAgentTab(t.Context(), "worker", request, reach)
			require.NoError(t, err)
			require.Equal(t, view.GetTab().GetTabId(), reopened.GetTab().GetTabId())
			canonical := manager.Materialized(crdt.SubscriberFilter{}).GetTabs()[view.GetTab().GetTabId()]
			require.Equal(t, "native-root", canonical.GetNativeRootAgentId().GetValue())
			retry, err = manager.PublishTab(t.Context(), targetWorker, ordinary, nil)
			require.NoError(t, err)
			assert.True(t, proto.Equal(collision, retry))
			alreadyHosted, err := manager.PlaceNativeAgentTab(t.Context(), "worker", request, reach)
			require.NoError(t, err)
			assert.True(t, proto.Equal(reopened, alreadyHosted))
		})
	}
}

func TestTabHierarchyRejectsViewerParentsAndAllowsViewerChildren(t *testing.T) {
	t.Parallel()
	manager, _, _ := runManager(t, "user-1", allowAll{}, 1000)
	seedRootInternal(t, manager, "ws", "root")
	allowReach := func(context.Context, ...string) (bool, error) { return true, nil }

	publishType := func(tabID string, tabType leapmuxv1.TabType, parentID string) *leapmuxv1.PublishTabResponse {
		t.Helper()
		req := publicationRequest(tabID)
		req.TabType = tabType
		if parentID != "" {
			req.Creation.Placement.ParentTabId = parentID
			req.InitiatingAuthority = &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}}
		}
		resp, err := manager.PublishTab(t.Context(), "worker", req, allowReach)
		require.NoError(t, err)
		return resp
	}

	require.NotNil(t, publishType("agent-root", leapmuxv1.TabType_TAB_TYPE_AGENT, "").GetPublished())
	require.NotNil(t, publishType("term-root", leapmuxv1.TabType_TAB_TYPE_TERMINAL, "").GetPublished())

	viewerTypes := []struct {
		name    string
		tabType leapmuxv1.TabType
	}{
		{name: "file", tabType: leapmuxv1.TabType_TAB_TYPE_FILE},
		{name: "image", tabType: leapmuxv1.TabType_TAB_TYPE_IMAGE},
		{name: "artifact", tabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT},
	}

	for _, vt := range viewerTypes {
		viewerID := "viewer-" + vt.name
		require.NotNil(t, publishType(viewerID, vt.tabType, "").GetPublished(), "viewer opens at top level")

		// Publishing a child under a viewer tab must be rejected.
		pubRejected := publishType("child-of-"+vt.name, leapmuxv1.TabType_TAB_TYPE_AGENT, viewerID)
		require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_PARENT_INVALID, pubRejected.GetRejected().GetReason(),
			"PublishTab must reject %s as a parent", vt.name)

		// Reparenting an existing tab under a viewer tab must be rejected.
		state := manager.Materialized(crdt.SubscriberFilter{})
		batch := &leapmuxv1.OpBatch{
			BatchId: "reparent-to-" + vt.name,
			Epoch:   state.GetCurrentEpoch(),
			Ops: []*leapmuxv1.CrdtOp{{
				Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{
					Tab:   &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "term-root"},
					Field: &leapmuxv1.SetTabRegisterOp_ParentTabId{ParentTabId: viewerID},
				}},
			}},
		}
		outcomes, err := manager.Submit(t.Context(), crdt.SubmitInput{
			PrincipalID: "user-1", OriginClient: "device", Batches: []*leapmuxv1.OpBatch{batch},
		})
		require.NoError(t, err)
		require.Len(t, outcomes, 1)
		require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_PARENT_INVALID, outcomes[0].GetRejected().GetReason(),
			"Submit must reject reparenting under %s", vt.name)

		// Publishing a viewer as an explicit child of an agent or terminal succeeds.
		require.NotNil(t, publishType("child-viewer-agent-"+vt.name, vt.tabType, "agent-root").GetPublished(),
			"viewer %s can be published as child of agent", vt.name)
		require.NotNil(t, publishType("child-viewer-term-"+vt.name, vt.tabType, "term-root").GetPublished(),
			"viewer %s can be published as child of terminal", vt.name)

		// Reparenting an existing top-level viewer under an agent succeeds.
		state = manager.Materialized(crdt.SubscriberFilter{})
		attachViewer := &leapmuxv1.OpBatch{
			BatchId: "attach-" + vt.name,
			Epoch:   state.GetCurrentEpoch(),
			Ops: []*leapmuxv1.CrdtOp{{
				Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{
					Tab:   &leapmuxv1.TabIdent{TabType: vt.tabType, TabId: viewerID},
					Field: &leapmuxv1.SetTabRegisterOp_ParentTabId{ParentTabId: "agent-root"},
				}},
			}},
		}
		outcomes, err = manager.Submit(t.Context(), crdt.SubmitInput{
			PrincipalID: "user-1", OriginClient: "device", Batches: []*leapmuxv1.OpBatch{attachViewer},
		})
		require.NoError(t, err)
		require.Len(t, outcomes, 1)
		require.NotNil(t, outcomes[0].GetCommitted(), "reparenting %s under agent should commit", vt.name)
	}
}

type toggleWorkerAuth struct {
	allowAll
	deny bool
}

func (a *toggleWorkerAuth) CanUseWorker(context.Context, string, string) (bool, error) {
	return !a.deny, nil
}

func TestValidateTabClose_DeterministicAndDeduplicatesWorkerRetired(t *testing.T) {
	auth := &toggleWorkerAuth{}
	manager, _, _ := runManager(t, "user-1", auth, 1000)
	seedRootInternal(t, manager, "ws", "root")
	for _, tabID := range []string{"tab-a", "tab-b", "tab-c"} {
		resp, err := manager.PublishTab(t.Context(), "retired-worker", publicationRequest(tabID), nil)
		require.NoError(t, err)
		require.NotNil(t, resp.GetPublished())
	}
	auth.deny = true

	// Closing three tabs on the same retired worker must call WorkerRetired once
	// per distinct worker ID and produce a deterministic offending op when rejected.
	var retiredCalls int
	state := manager.Materialized(crdt.SubscriberFilter{})
	batch := &leapmuxv1.OpBatch{
		BatchId: "retired-dedup",
		Epoch:   state.GetCurrentEpoch(),
		Ops: []*leapmuxv1.CrdtOp{
			{OpId: "op-c", Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-c"}}}},
			{OpId: "op-a", Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-a"}}}},
			{OpId: "op-b", Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-b"}}}},
		},
	}
	outcomes, err := manager.Submit(t.Context(), crdt.SubmitInput{
		PrincipalID: "user-1", OriginClient: "device", Batches: []*leapmuxv1.OpBatch{batch},
		TabAuthorization: &crdt.TabSubmitAuthorization{
			Scopes: authscope.UnscopedGrant(),
			WorkerRetired: func(context.Context, string) (bool, error) {
				retiredCalls++
				return true, nil
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, outcomes, 1)
	require.NotNil(t, outcomes[0].GetCommitted())
	assert.Equal(t, 1, retiredCalls, "WorkerRetired must be memoized per worker ID within a batch")

	// Deterministic offending op across repeated rejected multi-tab close batches.
	auth2 := &toggleWorkerAuth{}
	manager2, _, _ := runManager(t, "user-1", auth2, 1000)
	seedRootInternal(t, manager2, "ws", "root")
	for _, tabID := range []string{"tab-1", "tab-2", "tab-3", "tab-4"} {
		resp, err := manager2.PublishTab(t.Context(), "active-worker", publicationRequest(tabID), nil)
		require.NoError(t, err)
		require.NotNil(t, resp.GetPublished())
	}
	auth2.deny = true
	state2 := manager2.Materialized(crdt.SubscriberFilter{})
	var firstOpID string
	for i := range 20 {
		b := &leapmuxv1.OpBatch{
			BatchId: fmt.Sprintf("det-%d", i),
			Epoch:   state2.GetCurrentEpoch(),
			Ops: []*leapmuxv1.CrdtOp{
				{OpId: "op-4", Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-4"}}}},
				{OpId: "op-1", Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-1"}}}},
				{OpId: "op-3", Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-3"}}}},
				{OpId: "op-2", Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-2"}}}},
			},
		}
		res, err := manager2.Submit(t.Context(), crdt.SubmitInput{
			PrincipalID: "user-1", OriginClient: "device", Batches: []*leapmuxv1.OpBatch{b},
			TabAuthorization: &crdt.TabSubmitAuthorization{Scopes: authscope.UnscopedGrant()},
		})
		require.NoError(t, err)
		require.NotNil(t, res[0].GetRejected())
		if i == 0 {
			firstOpID = res[0].GetRejected().GetOffendingOpId()
		}
		assert.Equal(t, firstOpID, res[0].GetRejected().GetOffendingOpId(), "offending op must be deterministic")
	}
	assert.Equal(t, "op-1", firstOpID)
}
