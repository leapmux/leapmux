package crdt

import (
	"context"
	"errors"
	"fmt"
	"sort"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"google.golang.org/protobuf/proto"
)

// WorkerTabInventorySnapshot contains immutable admission-time candidates.
// Only its connection's receive loop calls RecordHostedTabs or Finish.
type WorkerTabInventorySnapshot struct {
	owner      userid.UserID
	workerID   string
	candidates map[string]*leapmuxv1.TabRecord
	finished   bool
}

// BeginWorkerTabInventory captures candidates before publishing a connection.
// A tab added after admission cannot become a deletion candidate.
func (m *Manager) BeginWorkerTabInventory(ctx context.Context, workerID string) (*WorkerTabInventorySnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if workerID == "" {
		return nil, errors.New("worker inventory requires a worker id")
	}
	state := m.capturedState()
	snapshot := &WorkerTabInventorySnapshot{owner: m.owner, workerID: workerID, candidates: make(map[string]*leapmuxv1.TabRecord)}
	for _, tab := range Project(state).OwnedTabs {
		if tab.WorkerID == workerID {
			snapshot.candidates[tab.TabID] = state.GetTabs()[tab.TabID]
		}
	}
	return snapshot, nil
}

// RecordHostedTabs excludes reported identities from deletion. The caller
// validates each segment before changing the snapshot.
func (s *WorkerTabInventorySnapshot) RecordHostedTabs(tabs []*leapmuxv1.TabIdent) {
	for _, tab := range tabs {
		if candidate := s.candidates[tab.GetTabId()]; candidate != nil && candidate.GetTabType() == tab.GetTabType() {
			delete(s.candidates, tab.GetTabId())
		}
	}
}

// FinishWorkerTabInventory rechecks candidates and commits on the sole writer.
// A changed, revived, reassigned, or newly created tab survives reconciliation.
func (m *Manager) FinishWorkerTabInventory(ctx context.Context, snapshot *WorkerTabInventorySnapshot) error {
	if snapshot == nil || snapshot.owner.IsZero() || !snapshot.owner.Matches(m.owner.String()) {
		return errors.New("worker inventory belongs to another owner")
	}
	if snapshot.finished {
		return errors.New("worker inventory already finished")
	}
	select {
	case <-m.startedChan:
	default:
		return errors.New("worker inventory manager has not started")
	}
	snapshot.finished = true
	var result error
	done := make(chan struct{})
	task := managerTask{done: done, run: func() {
		if err := ctx.Err(); err != nil {
			result = err
			return
		}
		current := Project(m.state)
		stale := make(map[string]*leapmuxv1.TabRecord)
		for _, tab := range current.OwnedTabs {
			candidate := snapshot.candidates[tab.TabID]
			if candidate != nil && tab.WorkerID == snapshot.workerID && proto.Equal(candidate, m.state.GetTabs()[tab.TabID]) {
				stale[tab.TabID] = candidate
			}
		}
		result = m.retireInventoryTabs(ctx, stale)
	}}
	m.touchActivity()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.done:
		return errors.New("worker inventory manager stopped")
	case m.taskCh <- task:
	}
	// Once admitted, join the task even when ctx ends. Its database work uses
	// ctx, and the caller must not race a still-running completion operation.
	<-done
	return result
}

// retireInventoryTabs detaches surviving ordinary children and includes native
// views that appeared after inventory admission. The candidates are verified by
// the caller against current canonical state.
func (m *Manager) retireInventoryTabs(ctx context.Context, stale map[string]*leapmuxv1.TabRecord) error {
	return m.retireTabs(ctx, stale, false)
}

func (m *Manager) retireTabs(ctx context.Context, stale map[string]*leapmuxv1.TabRecord, canCloseArtifactViewers bool) error {
	if len(stale) == 0 {
		return nil
	}
	var detach []*leapmuxv1.TabRecord
	for tabID, tab := range m.state.GetTabs() {
		if nativeLiveTab(tab) {
			root := stale[tab.GetNativeRootAgentId().GetValue()]
			if ordinaryLiveTab(root) && root.GetWorkerId().GetValue() == tab.GetWorkerId().GetValue() {
				stale[tabID] = tab
			}
			continue
		}
		if ordinaryLiveTab(tab) && stale[tab.GetParentTabId().GetValue()] != nil && stale[tabID] == nil {
			detach = append(detach, tab)
		}
	}
	ops := make([]*leapmuxv1.CrdtOp, 0, len(stale)+len(detach))
	sort.Slice(detach, func(i, j int) bool { return detach[i].GetTabId() < detach[j].GetTabId() })
	for _, tab := range detach {
		ops = append(ops, setOrdinaryParent(tabIdentity(tab), ""))
	}
	tabIDs := make([]string, 0, len(stale))
	for tabID := range stale {
		tabIDs = append(tabIDs, tabID)
	}
	sort.Strings(tabIDs)
	for _, tabID := range tabIDs {
		ops = append(ops, makeTabTombstone(stale[tabID]))
	}
	return m.commitInventoryRepair(ctx, ops, canCloseArtifactViewers)
}

func (m *Manager) commitInventoryRepair(ctx context.Context, ops []*leapmuxv1.CrdtOp, canCloseArtifactViewers bool) error {
	if len(ops) == 0 {
		return nil
	}
	batch := &leapmuxv1.OpBatch{BatchId: "worker-sync-" + id.Generate(), Ops: ops}
	response := m.processSubmit(ctx, submitJob{internal: true, input: SubmitInput{
		Internal: true, CanCloseArtifactViewers: canCloseArtifactViewers, PrincipalID: HubReservedPrincipal, OriginClient: m.hubClientID, Batches: []*leapmuxv1.OpBatch{batch},
	}})
	if response.err != nil {
		return response.err
	}
	if len(response.results) != 1 || response.results[0].GetCommitted() == nil {
		return fmt.Errorf("the worker inventory repair did not commit: %v", response.results)
	}
	return nil
}

// PlaceNativeAgentTab admits a verified transcript under its current ordinary
// root. The Worker verifies lineage before requesting layout placement.
func (m *Manager) PlaceNativeAgentTab(ctx context.Context, workerID string, request *leapmuxv1.PlaceNativeAgentTabRequest, reach PublicationReach) (*leapmuxv1.PublishedTab, error) {
	creation := request.GetCreation()
	agentType := leapmuxv1.TabType_TAB_TYPE_AGENT
	if err := tabcreation.Validate(creation, agentType); err != nil {
		return nil, err
	}
	if workerID == "" || m.owner.IsZero() || request.GetRootAgentId() == "" || request.GetRootAgentId() == creation.GetTabId() ||
		creation.GetPlacement().GetParentTabId() != "" || reach == nil || request.GetInitiatingAuthority() == nil {
		return nil, errors.New("the native transcript placement is invalid")
	}
	var result *leapmuxv1.PublishedTab
	var operationErr error
	err := m.runTask(ctx, func() {
		result, operationErr = m.placeNativeAgentTab(ctx, workerID, creation, request.GetRootAgentId(), reach)
	})
	if err != nil {
		return nil, err
	}
	return result, operationErr
}

func (m *Manager) placeNativeAgentTab(ctx context.Context, workerID string, creation *leapmuxv1.TabCreation, rootID string, reach PublicationReach) (*leapmuxv1.PublishedTab, error) {
	root := m.state.GetTabs()[rootID]
	agentType := leapmuxv1.TabType_TAB_TYPE_AGENT
	if !ordinaryLiveTab(root) || root.GetTabType() != agentType || root.GetWorkerId().GetValue() != workerID {
		return nil, errors.New("the transcript's root agent is unavailable")
	}
	hosted, err := m.journal.LookupHostedTabState(ctx, m.owner.String(), workerID, rootID)
	if err != nil {
		return nil, err
	}
	if !sameTabIdentity(root, hosted.GetTab()) {
		return nil, errors.New("the hosted root index disagrees with canonical state")
	}
	allowed, err := reach(ctx, workerID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errors.New("the transcript's root agent is unavailable")
	}
	tabID := creation.GetTabId()
	_, err = m.journal.LookupTabPublicationByTabID(ctx, m.owner.String(), tabID)
	if err == nil {
		return nil, errors.New("the transcript ID is already in use")
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	tab := &leapmuxv1.TabIdent{TabId: tabID, TabType: agentType}
	existing := m.state.GetTabs()[tabID]
	if existing != nil {
		if !sameTabIdentity(existing, tab) || existing.GetNativeRootAgentId().GetValue() != rootID || existing.GetWorkerId().GetValue() != workerID {
			return nil, errors.New("the transcript ID is already in use")
		}
		if nativeLiveTab(existing) {
			workspace := tabWorkspace(m.state, registeredRoots(m.state), existing)
			if workspace == "" {
				return nil, errors.New("the transcript has no current workspace")
			}
			return &leapmuxv1.PublishedTab{Tab: tab, WorkspaceId: workspace, TileId: existing.GetTileId().GetValue(), Position: existing.GetPosition().GetValue()}, nil
		}
	}
	placement := creation.GetPlacement()
	resolved, err := resolveCreationPlacement(m.state, placement)
	if err != nil {
		return nil, err
	}
	ops := initialTabOps(tab, workerID, resolved, nil)
	if existing != nil {
		revive := &leapmuxv1.CrdtOp{OpId: id.Generate(), Body: &leapmuxv1.CrdtOp_ReviveTab{
			ReviveTab: &leapmuxv1.ReviveTabOp{Tab: tab},
		}}
		ops = append([]*leapmuxv1.CrdtOp{revive}, ops...)
	} else {
		ops = append(ops, &leapmuxv1.CrdtOp{OpId: id.Generate(), Body: &leapmuxv1.CrdtOp_SetTabRegister{
			SetTabRegister: &leapmuxv1.SetTabRegisterOp{Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_NativeRootAgentId{NativeRootAgentId: rootID}},
		}})
	}
	batch := &leapmuxv1.OpBatch{BatchId: id.Generate(), Epoch: m.state.GetCurrentEpoch(), Ops: ops}
	response := m.processSubmit(ctx, submitJob{input: SubmitInput{
		PrincipalID: m.owner.String(), OriginClient: m.hubClientID, Batches: []*leapmuxv1.OpBatch{batch},
		WorkerScope: func(target string) bool { return target == workerID }, nativeTabID: tabID,
	}})
	if response.err != nil {
		return nil, response.err
	}
	if len(response.results) != 1 || response.results[0].GetCommitted() == nil {
		return nil, errors.New("the Hub rejected the transcript placement")
	}
	return &leapmuxv1.PublishedTab{Tab: tab, WorkspaceId: placement.GetWorkspaceId(), TileId: resolved.tileID, Position: resolved.position}, nil
}

// RetireNativeAgentTabs removes transcript layout for an exact retired ordinary
// root. It can run again after a lost reply or a Worker restart.
func (m *Manager) RetireNativeAgentTabs(ctx context.Context, workerID string, root *leapmuxv1.TabIdent) error {
	if m.owner.IsZero() || workerID == "" || root.GetTabType() != leapmuxv1.TabType_TAB_TYPE_AGENT || root.GetTabId() == "" {
		return errors.New("native tab retirement requires an ordinary root identity")
	}
	var operationErr error
	err := m.runTask(ctx, func() {
		receipt, err := m.journal.LookupTabPublicationByTabID(ctx, m.owner.String(), root.GetTabId())
		if err != nil {
			operationErr = err
			return
		}
		retired, err := m.confirmTabRetirement(ctx, workerID, root, receipt)
		if err != nil {
			operationErr = err
			return
		}
		if !retired {
			operationErr = errors.New("the ordinary root has no retirement proof")
			return
		}
		var ops []*leapmuxv1.CrdtOp
		for _, tab := range m.state.GetTabs() {
			if nativeLiveTab(tab) && tab.GetNativeRootAgentId().GetValue() == root.GetTabId() && tab.GetWorkerId().GetValue() == workerID {
				ops = append(ops, makeTabTombstone(tab))
			}
		}
		operationErr = m.commitInventoryRepair(ctx, ops, false)
	})
	if err != nil {
		return err
	}
	return operationErr
}
