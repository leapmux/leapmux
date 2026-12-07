package crdt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"google.golang.org/protobuf/proto"
)

// runTask joins caller-driven work on the canonical state writer. Once admitted,
// the task must finish before its caller can release captured state.
func (m *Manager) runTask(ctx context.Context, run func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-m.startedChan:
	default:
		return errors.New("the CRDT manager has not started")
	}
	m.touchActivity()
	done := make(chan struct{})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.done:
		return errors.New("the CRDT manager stopped")
	case m.taskCh <- managerTask{run: run, done: done}:
	}
	<-done
	return nil
}

func captureTabPublication(request *leapmuxv1.TabPublication) (*leapmuxv1.TabPublication, []byte, error) {
	if err := tabcreation.Validate(request.GetCreation(), request.GetTabType()); err != nil {
		return nil, nil, err
	}
	captured := proto.CloneOf(request)
	hash, err := tabcreation.Fingerprint(captured)
	if err != nil {
		return nil, nil, err
	}
	return captured, hash, nil
}

// PublicationReach checks the trusted origin of a Worker publication.
type PublicationReach func(context.Context, ...string) (bool, error)

// PublishTab commits a Worker's already-persisted resource and durable result.
// The caller authenticates workerID; this method never accepts another owner.
func (m *Manager) PublishTab(ctx context.Context, workerID string, request *leapmuxv1.TabPublication, reach PublicationReach) (*leapmuxv1.PublishTabResponse, error) {
	if workerID == "" || m.owner.IsZero() {
		return nil, errors.New("tab publication requires an owner and Worker")
	}
	captured, hash, err := captureTabPublication(request)
	if err != nil {
		return nil, err
	}
	var result *leapmuxv1.PublishTabResponse
	var operationErr error
	err = m.runTask(ctx, func() { result, operationErr = m.publishTab(ctx, workerID, captured, hash, reach) })
	if err != nil {
		return nil, err
	}
	return result, operationErr
}

func (m *Manager) publishTab(ctx context.Context, workerID string, request *leapmuxv1.TabPublication, hash []byte, reach PublicationReach) (*leapmuxv1.PublishTabResponse, error) {
	const duplicateIDMessage = "A tab with this ID already exists."
	tabID := request.GetCreation().GetTabId()
	if m.state.GetTabs()[tabID].GetNativeRootAgentId().GetValue() != "" {
		// Native lineage survives a layout close. It permanently prevents an
		// ordinary publication with this ID, even after the view is tombstoned.
		return tabPublicationRejection(leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, duplicateIDMessage), nil
	}
	previous, err := m.journal.LookupTabPublicationByTabID(ctx, m.owner.String(), tabID)
	if err == nil {
		if previous == nil {
			return nil, errors.New("tab publication lookup returned no result")
		}
		if previous.WorkerID != workerID {
			return tabPublicationRejection(leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, duplicateIDMessage), nil
		}
		if !bytes.Equal(hash, previous.RequestHash) {
			return nil, errors.New("the tab ID was already used by a different creation request")
		}
		return proto.CloneOf(previous.Response), nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	receipt := PublicationReceipt{WorkerID: workerID, TabID: tabID, RequestHash: hash}
	reject := func(reason leapmuxv1.BatchRejectionReason, message string) (*leapmuxv1.PublishTabResponse, error) {
		receipt.Response = tabPublicationRejection(reason, message)
		if err := m.journal.CommitRejectedTabPublication(ctx, m.owner.String(), receipt); err != nil {
			return nil, err
		}
		return receipt.Response, nil
	}
	if _, exists := m.state.GetTabs()[tabID]; exists {
		return reject(leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, duplicateIDMessage)
	}
	placement := request.GetCreation().GetPlacement()
	parentID := placement.GetParentTabId()
	if parentID != "" {
		allowed, err := m.canPublishChild(ctx, workerID, placement, reach)
		if err != nil {
			return nil, err
		}
		if request.GetInitiatingAuthority() == nil || !allowed {
			return reject(tabParentInvalid, "The parent tab is unavailable. Choose another parent or open at the top level.")
		}
	}
	resolved, err := resolveCreationPlacement(m.state, placement)
	if err != nil {
		return reject(leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, err.Error())
	}
	tab := &leapmuxv1.TabIdent{TabType: request.GetTabType(), TabId: tabID}
	publication := &leapmuxv1.PublishedTab{Tab: tab, WorkspaceId: placement.GetWorkspaceId(), TileId: resolved.tileID, Position: resolved.position, ParentTabId: parentID}
	receipt.Response = &leapmuxv1.PublishTabResponse{Outcome: &leapmuxv1.PublishTabResponse_Published{Published: publication}}
	ops := initialTabOps(tab, workerID, resolved, request.GetCreation().GetPresentation())
	ops = append(ops, setOrdinaryParent(tab, parentID))
	// Submit would enqueue back onto this goroutine. Run the normal validator and
	// commit directly, with user authorization and a single-Worker restriction.
	batch := &leapmuxv1.OpBatch{BatchId: id.Generate(), Epoch: m.state.GetCurrentEpoch(), Ops: ops}
	response := m.processSubmit(ctx, submitJob{input: SubmitInput{Batches: []*leapmuxv1.OpBatch{batch}, PrincipalID: m.owner.String(), OriginClient: m.hubClientID, WorkerScope: func(target string) bool { return target == workerID }, publication: &receipt}})
	if response.err != nil {
		return nil, response.err
	}
	if len(response.results) != 1 {
		return nil, errors.New("tab publication returned no batch result")
	}
	if rejected := response.results[0].GetRejected(); rejected != nil {
		return reject(rejected.GetReason(), "The Hub rejected the tab placement.")
	}
	if response.results[0].GetCommitted() == nil {
		return nil, errors.New("tab publication did not commit")
	}
	return receipt.Response, nil
}

func initialTabOps(tab *leapmuxv1.TabIdent, workerID string, resolved resolvedCreationPlacement, presentation *leapmuxv1.TabPresentation) []*leapmuxv1.CrdtOp {
	ops := []*leapmuxv1.CrdtOp{
		{OpId: id.Generate(), Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_TileId{TileId: resolved.tileID}}}},
		{OpId: id.Generate(), Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_Position{Position: resolved.position}}}},
		{OpId: id.Generate(), Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_WorkerId{WorkerId: workerID}}}},
	}
	ops = append(resolved.positionUpdates, ops...)
	if presentation != nil {
		if presentation.DisplayMode != nil {
			ops = append(ops, &leapmuxv1.CrdtOp{OpId: id.Generate(), Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_DisplayMode{DisplayMode: int32(presentation.GetDisplayMode())}}}})
		}
		if presentation.FileViewMode != nil {
			ops = append(ops, &leapmuxv1.CrdtOp{OpId: id.Generate(), Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_FileViewMode{FileViewMode: int32(presentation.GetFileViewMode())}}}})
		}
		if presentation.FileDiffBase != nil {
			ops = append(ops, &leapmuxv1.CrdtOp{OpId: id.Generate(), Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_FileDiffBase{FileDiffBase: presentation.GetFileDiffBase()}}}})
		}
	}
	return ops
}

func tabPublicationRejection(reason leapmuxv1.BatchRejectionReason, message string) *leapmuxv1.PublishTabResponse {
	return &leapmuxv1.PublishTabResponse{Outcome: &leapmuxv1.PublishTabResponse_Rejected{
		Rejected: &leapmuxv1.RejectedTabPublication{Reason: reason, Message: message},
	}}
}

func (m *Manager) canPublishChild(ctx context.Context, workerID string, placement *leapmuxv1.TabPlacement, reach PublicationReach) (bool, error) {
	parent := m.state.GetTabs()[placement.GetParentTabId()]
	if !canParentTab(parent) || reach == nil ||
		tabWorkspace(m.state, registeredRoots(m.state), parent) != placement.GetWorkspaceId() {
		return false, nil
	}
	parentWorker := parent.GetWorkerId().GetValue()
	if parentWorker == "" {
		return false, nil
	}
	allowed, err := reach(ctx, workerID, parentWorker)
	if err != nil || !allowed {
		return allowed, err
	}
	return m.auth.CanUseWorker(ctx, parentWorker, m.owner.String())
}

type resolvedCreationPlacement struct {
	tileID          string
	position        string
	positionUpdates []*leapmuxv1.CrdtOp
}

func resolveCreationDestination(state *leapmuxv1.UserCrdtState, placement *leapmuxv1.TabPlacement) (string, error) {
	workspace := state.GetWorkspaces()[placement.GetWorkspaceId()]
	if workspace == nil {
		return "", errors.New("the destination workspace no longer exists")
	}
	tile := placement.GetTileId()
	if placement.GetFirstLeaf() != nil {
		tile = FirstLiveLayoutLeaf(state.GetNodes(), BuildLiveChildrenIndex(state), workspace.GetRootNodeId())
	}
	resolved, alive := resolveTileWorkspace(state, tile, registeredRoots(state))
	if tile == "" || !alive || resolved != placement.GetWorkspaceId() || !tileIsLeaf(state, tile) {
		return "", errors.New("the destination tile is no longer available in this workspace")
	}
	return tile, nil
}

func resolveCreationPlacement(state *leapmuxv1.UserCrdtState, placement *leapmuxv1.TabPlacement) (resolvedCreationPlacement, error) {
	result := resolvedCreationPlacement{}
	tile, err := resolveCreationDestination(state, placement)
	if err != nil {
		return result, err
	}
	result.tileID = tile
	// The destination is a live leaf on this workspace. Every live tab anchored
	// to it therefore survives projection; unrelated tiles need no projection.
	var siblings []*leapmuxv1.TabRecord
	for _, tab := range state.GetTabs() {
		if HLCIsZero(tab.GetTombstoneAt()) && tab.GetTileId().GetValue() == tile {
			siblings = append(siblings, tab)
		}
	}
	slices.SortFunc(siblings, func(a, b *leapmuxv1.TabRecord) int {
		if c := strings.Compare(a.GetPosition().GetValue(), b.GetPosition().GetValue()); c != 0 {
			return c
		}
		return strings.Compare(a.GetTabId(), b.GetTabId())
	})
	index := 0
	switch placement.GetInsertion() {
	case leapmuxv1.TabInsertion_TAB_INSERTION_FIRST:
	case leapmuxv1.TabInsertion_TAB_INSERTION_LAST:
		index = len(siblings)
	case leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, leapmuxv1.TabInsertion_TAB_INSERTION_AFTER:
		index = -1
		for i, tab := range siblings {
			if tab.GetTabId() == placement.GetRelativeTabId() {
				index = i
				break
			}
		}
		if index < 0 {
			return result, errors.New("the reference tab is no longer on the destination tile")
		}
		if placement.GetInsertion() == leapmuxv1.TabInsertion_TAB_INSERTION_AFTER {
			index++
		}
	default:
		return result, fmt.Errorf("unsupported tab insertion %s", placement.GetInsertion())
	}
	lower, upper := "", ""
	if index > 0 {
		lower = siblings[index-1].GetPosition().GetValue()
	}
	if index < len(siblings) {
		upper = siblings[index].GetPosition().GetValue()
	}
	candidate := lexorank.Mid(lower, upper)
	if (index == 0 || candidate > lower) && (index == len(siblings) || candidate < upper) && validCreationRank(candidate) {
		result.position = candidate
		return result, nil
	}
	// Ties and prefix-adjacent ranks may have no representable midpoint.
	// Normalize the complete visible order in the same batch as the new tab.
	ranks, err := spacedCreationRanks(len(siblings) + 1)
	if err != nil {
		return result, err
	}
	result.position = ranks[index]
	for i, tab := range siblings {
		rankIndex := i
		if i >= index {
			rankIndex++
		}
		rank := ranks[rankIndex]
		if rank == tab.GetPosition().GetValue() {
			continue
		}
		result.positionUpdates = append(result.positionUpdates, &leapmuxv1.CrdtOp{OpId: id.Generate(), Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{Tab: &leapmuxv1.TabIdent{TabType: tab.GetTabType(), TabId: tab.GetTabId()}, Field: &leapmuxv1.SetTabRegisterOp_Position{Position: rank}}}})
	}
	return result, nil
}

func validCreationRank(rank string) bool {
	if rank == "" {
		return false
	}
	for _, character := range []byte(rank) {
		if character < 'a' || character > 'z' {
			return false
		}
	}
	return true
}

// spacedCreationRanks uses fixed-width base-26 values with room between them.
// A trailing midpoint character leaves a representable predecessor for the
// first rank and avoids a minimum-character suffix after normalization.
func spacedCreationRanks(count int) ([]string, error) {
	if count <= 0 {
		return nil, errors.New("a positive tab count is required")
	}
	width, capacity := 1, uint64(26)
	denominator := uint64(count) + 1
	for capacity/denominator < 2 {
		if capacity > math.MaxUint64/26 {
			return nil, errors.New("too many tabs to normalize their positions")
		}
		capacity *= 26
		width++
	}
	step := capacity / denominator
	ranks := make([]string, count)
	for i := range ranks {
		value := uint64(i+1) * step
		rank := make([]byte, width+1)
		rank[width] = 'n'
		for digit := width - 1; digit >= 0; digit-- {
			rank[digit] = 'a' + byte(value%26)
			value /= 26
		}
		ranks[i] = string(rank)
	}
	return ranks, nil
}

// CancelTabPublication serializes a fence or recovery against the original
// descriptor. A successful publication receipt remains immutable.
func (m *Manager) CancelTabPublication(ctx context.Context, workerID string, request *leapmuxv1.TabPublication, mode leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
	if workerID == "" || m.owner.IsZero() {
		return 0, errors.New("tab cancellation requires an owner and Worker")
	}
	captured, hash, err := captureTabPublication(request)
	if err != nil {
		return 0, err
	}
	var outcome leapmuxv1.TabPublicationCancellationOutcome
	var operationErr error
	err = m.runTask(ctx, func() {
		outcome, operationErr = m.cancelTabPublication(ctx, workerID, captured, hash, mode)
	})
	if err != nil {
		return 0, err
	}
	return outcome, operationErr
}

// ErrTabPublicationConflict reports that the exact creation cannot be canceled
// because a different tab identity or request already owns the ID.
var ErrTabPublicationConflict = errors.New("the tab ID belongs to a different creation")

const (
	cancelAdmitted = leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED
	cancelHosted   = leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_HOSTED
)

func (m *Manager) cancelTabPublication(ctx context.Context, workerID string, request *leapmuxv1.TabPublication, hash []byte, mode leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
	switch mode {
	case leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_UNPUBLISHED_ONLY,
		leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_RETIRED_BY_LAYOUT,
		leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE:
	default:
		return 0, errors.New("tab cancellation requires a valid mode")
	}
	tabID := request.GetCreation().GetTabId()
	owner := m.owner.String()
	previous, err := m.journal.LookupTabPublicationByTabID(ctx, owner, tabID)
	if errors.Is(err, ErrNotFound) {
		if mode == leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_RETIRED_BY_LAYOUT {
			return 0, ErrNotFound
		}
		if _, occupied := m.state.GetTabs()[tabID]; occupied {
			return 0, ErrTabPublicationConflict
		}
		receipt := PublicationReceipt{
			WorkerID: workerID, TabID: tabID, RequestHash: hash,
			Response: tabPublicationRejection(leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, "Tab creation was canceled."),
		}
		if err := m.journal.CommitRejectedTabPublication(ctx, owner, receipt); err != nil {
			return 0, err
		}
		return cancelAdmitted, nil
	}
	if err != nil {
		return 0, err
	}
	if previous == nil {
		return 0, errors.New("the publication lookup returned no receipt")
	}
	if previous.WorkerID != workerID || !bytes.Equal(previous.RequestHash, hash) {
		return 0, ErrTabPublicationConflict
	}
	if previous.Response.GetRejected() != nil {
		if mode == leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_RETIRED_BY_LAYOUT {
			return 0, ErrNotFound
		}
		return cancelAdmitted, nil
	}
	published := previous.Response.GetPublished().GetTab()
	if published.GetTabId() != tabID || published.GetTabType() != request.GetTabType() {
		return 0, errors.New("the stored publication does not match its creation")
	}
	artifact := request.GetTabType() == leapmuxv1.TabType_TAB_TYPE_ARTIFACT
	retired, err := m.confirmTabRetirement(ctx, workerID, published, previous)
	if err != nil {
		return 0, err
	}
	if retired {
		if artifact {
			if err := m.journal.ConfirmArtifactViewerClose(ctx, owner, workerID, tabID); err != nil {
				return 0, err
			}
		}
		return cancelAdmitted, nil
	}
	current := m.state.GetTabs()[tabID]
	if !ordinaryLiveTab(current) || !sameTabIdentity(current, published) || current.GetWorkerId().GetValue() != workerID {
		if artifact {
			return 0, ErrArtifactViewerDenied
		}
		return 0, errors.New("the publication no longer owns this tab")
	}
	if mode != leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE {
		return cancelHosted, nil
	}
	if err := m.retireTabs(ctx, map[string]*leapmuxv1.TabRecord{tabID: current}, artifact); err != nil {
		return 0, err
	}
	return cancelAdmitted, nil
}

// CheckTabRetirement returns only published identities that the canonical
// layout and owned index both show as retired on their original Worker.
func (m *Manager) CheckTabRetirement(ctx context.Context, workerID string, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
	if workerID == "" || m.owner.IsZero() {
		return nil, errors.New("tab retirement requires an owner and Worker")
	}
	if len(tabs) == 0 {
		return nil, nil
	}
	// Deduplicate input tabs while preserving caller order so one SQL query
	// per table covers the whole batch and duplicate requests emit one proof.
	type tabKey struct {
		tabType leapmuxv1.TabType
		tabID   string
	}
	uniqueTabs := make([]*leapmuxv1.TabIdent, 0, len(tabs))
	seenTab := make(map[tabKey]struct{}, len(tabs))
	uniqueIDs := make([]string, 0, len(tabs))
	seenID := make(map[string]struct{}, len(tabs))
	for _, tab := range tabs {
		tabID := tab.GetTabId()
		if tabID == "" {
			continue
		}
		k := tabKey{tabType: tab.GetTabType(), tabID: tabID}
		if _, dup := seenTab[k]; dup {
			continue
		}
		seenTab[k] = struct{}{}
		uniqueTabs = append(uniqueTabs, tab)
		if _, dup := seenID[tabID]; !dup {
			seenID[tabID] = struct{}{}
			uniqueIDs = append(uniqueIDs, tabID)
		}
	}
	if len(uniqueIDs) == 0 {
		return nil, nil
	}
	var retired []*leapmuxv1.TabIdent
	var operationErr error
	if err := m.runTask(ctx, func() {
		receipts, err := m.journal.LookupTabPublicationsByTabIDs(ctx, m.owner.String(), uniqueIDs)
		if err != nil {
			operationErr = err
			return
		}
		matchedIDs := make([]string, 0, len(uniqueTabs))
		matchedSeen := make(map[string]struct{}, len(uniqueTabs))
		matchedTabs := make([]*leapmuxv1.TabIdent, 0, len(uniqueTabs))
		for _, tab := range uniqueTabs {
			receipt := receipts[tab.GetTabId()]
			if receipt == nil || receipt.WorkerID != workerID || receipt.TabID != tab.GetTabId() || !proto.Equal(tab, receipt.Response.GetPublished().GetTab()) {
				continue
			}
			matchedTabs = append(matchedTabs, tab)
			if _, dup := matchedSeen[tab.GetTabId()]; !dup {
				matchedSeen[tab.GetTabId()] = struct{}{}
				matchedIDs = append(matchedIDs, tab.GetTabId())
			}
		}
		if len(matchedIDs) == 0 {
			return
		}
		ownedByID, err := m.journal.LookupOwnedTabIdentities(ctx, m.owner.String(), matchedIDs)
		if err != nil {
			operationErr = err
			return
		}
		for _, tab := range matchedTabs {
			indexedRow, indexed := ownedByID[tab.GetTabId()]
			confirmed, err := m.confirmTabRetirementWithOwned(tab, indexedRow, indexed)
			if err != nil {
				operationErr = err
				return
			}
			if confirmed {
				retired = append(retired, proto.CloneOf(tab))
			}
		}
	}); err != nil {
		return nil, err
	}
	if operationErr != nil {
		return nil, operationErr
	}
	return retired, nil
}

func (m *Manager) confirmTabRetirement(ctx context.Context, workerID string, tab *leapmuxv1.TabIdent, receipt *PublicationReceipt) (bool, error) {
	if receipt == nil || receipt.WorkerID != workerID || receipt.TabID != tab.GetTabId() || !proto.Equal(tab, receipt.Response.GetPublished().GetTab()) {
		return false, nil
	}
	indexedTab, indexedWorker, err := m.journal.LookupOwnedTabIdentity(ctx, m.owner.String(), tab.GetTabId())
	indexed := err == nil
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, err
	}
	return m.confirmTabRetirementWithOwned(tab, OwnedTabIdentity{Tab: indexedTab, WorkerID: indexedWorker}, indexed)
}

func (m *Manager) confirmTabRetirementWithOwned(tab *leapmuxv1.TabIdent, indexedRow OwnedTabIdentity, indexed bool) (bool, error) {
	current := m.state.GetTabs()[tab.GetTabId()]
	if current != nil && HLCIsZero(current.GetTombstoneAt()) {
		if !indexed || current.GetWorkerId().GetValue() != indexedRow.WorkerID ||
			current.GetTabId() != indexedRow.Tab.TabID || current.GetTabType() != indexedRow.Tab.TabType {
			return false, errors.New("the hosted tab index disagrees with canonical state")
		}
		return false, nil
	}
	if indexed {
		return false, errors.New("the owned tab index still contains a retired tab")
	}
	return true, nil
}

// ResolveTabPublication separates creation proof from current canonical liveness.
func (m *Manager) ResolveTabPublication(ctx context.Context, workerID string, request *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
	if workerID == "" || m.owner.IsZero() {
		return nil, errors.New("tab resolution requires an owner and Worker")
	}
	captured, hash, err := captureTabPublication(request)
	if err != nil {
		return nil, err
	}
	var response *leapmuxv1.ResolveTabPublicationResponse
	var operationErr error
	err = m.runTask(ctx, func() {
		receipt, err := m.journal.LookupTabPublication(ctx, m.owner.String(), workerID, captured.GetCreation().GetTabId())
		if err != nil {
			operationErr = err
			return
		}
		if receipt == nil || !bytes.Equal(receipt.RequestHash, hash) {
			operationErr = errors.New("the tab ID belongs to a different creation request")
			return
		}
		response = &leapmuxv1.ResolveTabPublicationResponse{Receipt: proto.CloneOf(receipt.Response), Presence: leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_ABSENT}
		if receipt.Response.GetPublished() == nil {
			return
		}
		tab := m.state.GetTabs()[captured.GetCreation().GetTabId()]
		if tab == nil || !HLCIsZero(tab.GetTombstoneAt()) {
			return
		}
		if tab.GetWorkerId().GetValue() != workerID || tab.GetTabType() != captured.GetTabType() {
			response.Presence = leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_REASSIGNED
			return
		}
		if _, alive := resolveTileWorkspace(m.state, tab.GetTileId().GetValue(), registeredRoots(m.state)); !alive {
			return
		}
		hosted, err := m.journal.LookupHostedTabState(ctx, m.owner.String(), workerID, tab.GetTabId())
		if errors.Is(err, ErrNotFound) {
			operationErr = errors.New("the hosted tab index is missing the canonical tab")
			return
		}
		if err != nil {
			operationErr = err
			return
		}
		if hosted.GetTab().GetTabType() != tab.GetTabType() || hosted.GetTab().GetTabId() != tab.GetTabId() {
			operationErr = errors.New("the hosted tab index disagrees with canonical state")
			return
		}
		switch hosted.GetArchiveState() {
		case leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED:
		default:
			operationErr = errors.New("the hosted tab has no valid archive state")
			return
		}
		response.Presence = leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_HOSTED
		response.ArchiveState = hosted.GetArchiveState()
	})
	if err != nil {
		return nil, err
	}
	return response, operationErr
}
