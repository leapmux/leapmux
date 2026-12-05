package crdt

import (
	"context"
	"errors"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
)

var ErrArtifactViewerDenied = errors.New("artifact viewer placement or close is not authorized")

func rejectedArtifactViewerOp(state *leapmuxv1.UserCrdtState, in SubmitInput, batch *leapmuxv1.OpBatch) *leapmuxv1.CrdtOp {
	for _, op := range batch.GetOps() {
		target := OpTarget(op)
		if target.Kind != EntityKindTab {
			continue
		}
		current := state.GetTabs()[target.TabID]
		artifact := current.GetTabType() == leapmuxv1.TabType_TAB_TYPE_ARTIFACT
		switch body := op.GetBody().(type) {
		case *leapmuxv1.CrdtOp_SetTabRegister:
			r := body.SetTabRegister
			if !artifact && r.GetTab().GetTabType() != leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
				continue
			}
			if current == nil {
				receipt := in.publication
				if receipt == nil || receipt.TabID != target.TabID || receipt.Response.GetPublished().GetTab().GetTabType() != leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
					return op
				}
			}
			if worker, ok := r.GetField().(*leapmuxv1.SetTabRegisterOp_WorkerId); ok {
				expected := current.GetWorkerId().GetValue()
				if current == nil {
					expected = in.publication.WorkerID
				}
				if worker.WorkerId == "" || worker.WorkerId != expected {
					return op
				}
			}
		case *leapmuxv1.CrdtOp_ReviveTab:
			if artifact || body.ReviveTab.GetTab().GetTabType() == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
				return op
			}
		case *leapmuxv1.CrdtOp_TombstoneTab:
			if (artifact || body.TombstoneTab.GetTab().GetTabType() == leapmuxv1.TabType_TAB_TYPE_ARTIFACT) &&
				!in.Internal && (!in.CanCloseArtifactViewers || !layoutTabIsLive(current)) {
				return op
			}
		}
	}
	return nil
}

// artifactViewerCloses captures the Worker from canonical state before a
// tombstone strips the placement. Internal inventory tombstones carry no proof.
func artifactViewerCloses(state *leapmuxv1.UserCrdtState, in SubmitInput, batch *leapmuxv1.OpBatch) map[string]string {
	if !in.CanCloseArtifactViewers {
		return nil
	}
	var closes map[string]string
	for _, op := range batch.GetOps() {
		tabID := op.GetTombstoneTab().GetTab().GetTabId()
		tab := state.GetTabs()[tabID]
		if !layoutTabIsLive(tab) || tab.GetTabType() != leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
			continue
		}
		if closes == nil {
			closes = make(map[string]string)
		}
		closes[tabID] = tab.GetWorkerId().GetValue()
	}
	return closes
}

func newTabIDs(state *leapmuxv1.UserCrdtState, batch *leapmuxv1.OpBatch) []string {
	var ids []string
	for tabID := range touchedTabIDs(batch.GetOps()) {
		if state.GetTabs()[tabID] == nil {
			ids = append(ids, tabID)
		}
	}
	slices.Sort(ids)
	return ids
}

// CloseArtifactViewer closes exactly the authenticated owner's viewer on its
// original Worker. A viewer omitted from the derived index can still have a
// live CRDT record and needs a canonical tombstone. A compacted viewer only
// needs its durable close proof.
func (m *Manager) CloseArtifactViewer(ctx context.Context, workerID, tabID string) error {
	if workerID == "" || tabID == "" {
		return ErrArtifactViewerDenied
	}
	var operationErr error
	if err := m.runTask(ctx, func() {
		tab := m.state.GetTabs()[tabID]
		if !layoutTabIsLive(tab) {
			operationErr = m.journal.ConfirmArtifactViewerClose(ctx, m.owner.String(), workerID, tabID)
			if operationErr == nil && m.reconcileNudger != nil {
				m.reconcileNudger.NudgeReconcile(workerID)
			}
			return
		}
		if tab.GetTabType() != leapmuxv1.TabType_TAB_TYPE_ARTIFACT || tab.GetWorkerId().GetValue() != workerID {
			operationErr = ErrArtifactViewerDenied
			return
		}
		batch := &leapmuxv1.OpBatch{
			BatchId: id.Generate(), Epoch: m.state.GetCurrentEpoch(),
			Ops: []*leapmuxv1.CrdtOp{{
				OpId: id.Generate(),
				Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{
					Tab: &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT},
				}},
			}},
		}
		result := m.processSubmit(ctx, submitJob{input: SubmitInput{
			Batches: []*leapmuxv1.OpBatch{batch}, PrincipalID: m.owner.String(), OriginClient: m.hubClientID,
			Internal: true, CanCloseArtifactViewers: true,
		}})
		operationErr = result.err
		if operationErr == nil && (len(result.results) != 1 || result.results[0].GetCommitted() == nil) {
			operationErr = ErrArtifactViewerDenied
		}
	}); err != nil {
		return err
	}
	return operationErr
}
