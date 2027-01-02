package service

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"maps"
	"math"
	"reflect"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/browser"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/sshworker"
)

var errIncompleteImpact = errors.New("cannot verify all activity on this Worker")

type LifecycleInventory struct {
	archived   map[string]bool
	Tabs       []*v1.TabIdent
	AgentRoots map[string]string
	creations  map[string][]byte
}

func (i *LifecycleInventory) Load(ctx context.Context, q *db.Queries, owner userid.UserID, worker string, tabs []*v1.TabIdent, agents []db.ListHostedAgentIDsForTabSyncRow) error {
	user, ok := userid.OwnerFilter(owner)
	if !ok || worker == "" {
		return errIncompleteImpact
	}
	pending, err := q.ListPendingTabCreations(ctx, db.ListPendingTabCreationsParams{UserID: user, WorkerID: worker, PendingState: creationPending, CancelRequestedState: creationCancelRequested, PublishedState: creationPublished, CanceledState: creationCanceled, RejectedState: creationRejected})
	if err != nil {
		return err
	}
	if len(pending) != 0 {
		return errIncompleteImpact
	}
	teardowns, err := q.ListPendingTabTeardowns(ctx, db.ListPendingTabTeardownsParams{UserID: user, WorkerID: worker})
	if err != nil {
		return err
	}
	if len(teardowns) != 0 {
		return errIncompleteImpact
	}
	rows, err := q.ListLifecycleTerminalOwners(ctx, int64(v1.TabType_TAB_TYPE_TERMINAL))
	if err != nil {
		return err
	}
	owned := make(map[string]bool, len(rows))
	for _, row := range rows {
		if _, duplicate := owned[row.TabID]; duplicate || row.TabID == "" || row.UserID == "" || row.WorkerID == "" || row.State != creationCommitted || row.TeardownPending {
			return errIncompleteImpact
		}
		owned[row.TabID] = row.UserID == user && row.WorkerID == worker
	}
	i.AgentRoots = make(map[string]string, len(agents))
	var roots []string
	for _, row := range agents {
		if row.AgentID == "" || row.RootID == "" || i.AgentRoots[row.AgentID] != "" {
			return errIncompleteImpact
		}
		i.AgentRoots[row.AgentID] = row.RootID
		if row.RootID == row.AgentID {
			roots = append(roots, row.RootID)
		}
	}
	i.creations = make(map[string][]byte, len(roots))
	for batch := range slices.Chunk(roots, privateSnapshotBatchSize) {
		creations, err := q.ListLifecycleAgentCreations(ctx, db.ListLifecycleAgentCreationsParams{UserID: user, WorkerID: worker, TabType: int64(v1.TabType_TAB_TYPE_AGENT), Ids: batch})
		if err != nil {
			return err
		}
		for _, row := range creations {
			var publication v1.TabPublication
			if row.State != creationCommitted || row.TeardownPending || proto.Unmarshal(row.PublicationPayload, &publication) != nil || publication.GetCreation().GetTabId() != row.TabID || publication.TabType != v1.TabType_TAB_TYPE_AGENT {
				return errIncompleteImpact
			}
			i.creations[row.TabID] = row.PublicationPayload
		}
	}
	kept := make([]*v1.TabIdent, 0, len(tabs))
	for _, tab := range tabs {
		switch kind := tab.GetTabType(); {
		case isPayloadTabType(kind):
			// BuildTabSync already filtered these payloads by owner.
		case kind == v1.TabType_TAB_TYPE_TERMINAL:
			mine, known := owned[tab.TabId]
			if !known {
				return errIncompleteImpact
			}
			if !mine {
				continue
			}
		case kind == v1.TabType_TAB_TYPE_AGENT:
			root := i.AgentRoots[tab.TabId]
			if root == "" {
				return errIncompleteImpact
			}
			if i.creations[root] == nil {
				delete(i.AgentRoots, tab.TabId)
				continue
			}
		default:
			return errIncompleteImpact
		}
		kept = append(kept, tab)
	}
	i.Tabs = kept
	return nil
}

// VerifyHosting uses one owner-scoped Hub listing for all local creations.
// The caller has already released the database transaction.
func (i *LifecycleInventory) VerifyHosting(owner userid.UserID, owned *v1.ListOwnedTabsForWorkerResponse) error {
	if owned.GetOwnerUserId() != owner.String() {
		return errIncompleteImpact
	}
	hosted := map[string]bool{}
	for _, row := range owned.TabStates {
		if row.GetTab().GetTabType() != v1.TabType_TAB_TYPE_AGENT {
			continue
		}
		id := row.Tab.TabId
		if _, dup := hosted[id]; dup || id == "" {
			return errIncompleteImpact
		}
		hosted[id] = row.ArchiveState == v1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
	}
	i.archived = make(map[string]bool)
	for _, root := range i.AgentRoots {
		if _, ok := hosted[root]; !ok {
			return errIncompleteImpact
		}
		if !hosted[root] {
			i.archived[root] = true
		}
	}
	return nil
}

type workerImpact struct {
	tabs      []*v1.WorkerLifecycleTab
	shells    map[string]terminal.LifecycleShell
	quakes    map[string]uint64
	browsers  map[string]browser.LifecycleSnapshot
	computers map[string]uint64
	bridges   []sshworker.ActiveBridge
	agents    map[string]agentEvidence
	creations map[string][]byte
}

type agentEvidence struct {
	instance string
	sequence uint64
	prompts  map[string]string
	tasks    map[string]lifecycleTaskEvidence
}

func (i *workerImpact) equal(other *workerImpact) bool {
	return other != nil && slices.EqualFunc(i.tabs, other.tabs, func(a, b *v1.WorkerLifecycleTab) bool { return proto.Equal(a, b) }) &&
		maps.Equal(i.browsers, other.browsers) && maps.Equal(i.computers, other.computers) && maps.Equal(i.quakes, other.quakes) && maps.EqualFunc(i.creations, other.creations, bytes.Equal) &&
		slices.Equal(i.bridges, other.bridges) && reflect.DeepEqual(i.shells, other.shells) && reflect.DeepEqual(i.agents, other.agents)
}

type lifecycleTabKey struct {
	kind v1.TabType
	id   string
}

func (svc *Service) inspectWorkerImpact(ctx context.Context) (*workerImpact, error) {
	if svc.LifecycleInventory == nil || svc.AgentStartup.hasPendingStartup() || svc.TerminalStartup.hasPendingStartup() {
		return nil, errIncompleteImpact
	}
	owner := svc.RegisteredBy()
	inv, err := svc.LifecycleInventory(ctx, owner, svc.WorkerID)
	if err != nil || inv == nil {
		return nil, errIncompleteImpact
	}
	i := &workerImpact{browsers: map[string]browser.LifecycleSnapshot{}, computers: map[string]uint64{}, quakes: map[string]uint64{}, agents: map[string]agentEvidence{}, creations: inv.creations}
	tabs := make(map[lifecycleTabKey]*v1.WorkerLifecycleTab, len(inv.Tabs))
	for _, tab := range inv.Tabs {
		key := lifecycleTabKey{tab.GetTabType(), tab.GetTabId()}
		if _, ok := v1.TabType_name[int32(key.kind)]; !ok || key.kind == 0 || key.id == "" || tabs[key] != nil {
			return nil, errIncompleteImpact
		}
		tabs[key] = &v1.WorkerLifecycleTab{Tab: tab}
	}
	if err := i.inspectAgents(ctx, svc, inv, tabs); err != nil {
		return nil, err
	}
	if svc.Terminals != nil {
		scan, cancel := context.WithTimeout(ctx, terminalProcessScanTimeout)
		i.shells, err = svc.Terminals.LifecycleProcesses(scan)
		cancel()
		if err != nil {
			return nil, err
		}
		for id, shell := range i.shells {
			key := lifecycleTabKey{v1.TabType_TAB_TYPE_TERMINAL, id}
			tab := tabs[key]
			q, quake := svc.QuakeTerminals.Get(id)
			if quake {
				if tab != nil || !owner.MatchesUser(q.OwnerID) || q.generation == 0 {
					return nil, errIncompleteImpact
				}
				i.quakes[id] = q.generation
				tab = &v1.WorkerLifecycleTab{Tab: &v1.TabIdent{TabId: id, TabType: key.kind}}
				tabs[key] = tab
			}
			if tab == nil || id == "" || uint64(len(shell.Processes)) > math.MaxUint32 {
				return nil, errIncompleteImpact
			}
			tab.Live = true
			tab.TerminalProcesses = uint32(len(shell.Processes))
		}
	}
	if svc.Browsers != nil {
		sessions, err := svc.Browsers.LifecycleSessions()
		if err != nil {
			return nil, err
		}
		for _, session := range sessions {
			if session == nil || !owner.MatchesUser(session.UserID()) {
				return nil, errIncompleteImpact
			}
			id := session.TabID()
			if _, duplicate := i.browsers[id]; id == "" || duplicate {
				return nil, errIncompleteImpact
			}
			state, err := session.LifecycleSnapshot()
			if err != nil {
				return nil, err
			}
			i.browsers[id] = state
			key := lifecycleTabKey{v1.TabType_TAB_TYPE_BROWSER, id}
			tabs[key] = &v1.WorkerLifecycleTab{Tab: &v1.TabIdent{TabType: key.kind, TabId: id}, Live: state.Live}
		}
	}
	if svc.Computer != nil {
		for _, session := range svc.Computer.ListSessions() {
			id := session.GetTabId()
			if id == "" {
				continue
			}
			i.computers[id] = session.GetSessionGeneration()
			key := lifecycleTabKey{v1.TabType_TAB_TYPE_COMPUTER, id}
			tabs[key] = &v1.WorkerLifecycleTab{
				Tab:  &v1.TabIdent{TabType: key.kind, TabId: id},
				Live: session.GetStatus() == v1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE || session.GetRecording(),
			}
		}
	}
	if svc.sshSupervisor != nil {
		hosts, err := svc.listSshHosts(ctx, owner)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]*v1.SshHost, len(hosts))
		for _, host := range hosts {
			byID[host.Id] = host
		}
		i.bridges = svc.sshSupervisor.ActiveBridges(owner.String(), svc.sshHubScopeURL())
		for _, bridge := range i.bridges {
			status := byID[bridge.HostID].GetStatus()
			if bridge.RuntimeID == "" || bridge.Generation == 0 || status.GetRuntimeId() != bridge.RuntimeID || status.GetGeneration() != bridge.Generation {
				return nil, errIncompleteImpact
			}
		}
	}
	if ctx.Err() != nil || uint64(len(i.bridges)) > math.MaxUint32 || svc.AgentStartup.hasPendingStartup() || svc.TerminalStartup.hasPendingStartup() {
		return nil, errIncompleteImpact
	}
	i.tabs = slices.Collect(maps.Values(tabs))
	slices.SortFunc(i.tabs, func(a, b *v1.WorkerLifecycleTab) int {
		return cmp.Or(cmp.Compare(a.Tab.TabType, b.Tab.TabType), cmp.Compare(a.Tab.TabId, b.Tab.TabId))
	})
	return i, nil
}

type lifecycleTaskEvidence struct {
	sequence, generation, reviveCount int64
	role                              bgtask.Role
	status                            bgtask.Status
	parent, child                     string
}

type lifecycleAgentRegistry struct {
	activeTasks uint32
	rootWorking bool
	childStatus map[string]bgtask.Status
	tasks       map[string]lifecycleTaskEvidence
}

type runningAgent struct {
	target agent.StopTarget
	tasks  lifecycleAgentRegistry
}

// Keep each batch's output generations stable from the database read
// through the last row copy. Never wait for a busy registry under a lock.
func (h *OutputHandler) readLifecycleAgentRegistries(ctx context.Context, batch []string, roots map[string]string, running map[string]*runningAgent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	metadata := make(map[string]*bgTaskEphemeral, len(batch))
	for _, id := range batch {
		meta := h.bgTaskEphemeral(id)
		if !meta.opMu.TryLock() {
			return errIncompleteImpact
		}
		defer meta.opMu.Unlock()
		metadata[id] = meta
	}
	rows, err := h.queries.ListLifecycleAgentActivity(ctx, db.ListLifecycleAgentActivityParams{
		Roots: batch, MinFinalStatus: v1.BackgroundTaskStatus(bgtask.MinFinalStatus),
	})
	if err != nil {
		return err
	}
	for _, row := range rows {
		root := row.OwnerAgentID
		meta := metadata[root]
		snapshot := &running[root].tasks
		if snapshot.tasks == nil {
			snapshot.tasks = make(map[string]lifecycleTaskEvidence)
			snapshot.childStatus = make(map[string]bgtask.Status)
		}
		item := bgtask.Item{RowKey: row.RowKey, Role: bgtask.Role(row.Role), Status: bgtask.Status(row.Status), ChildAgentID: row.ChildAgentID, ParentAgentID: row.ParentAgentID}
		if _, duplicate := snapshot.tasks[item.RowKey]; duplicate || row.Seq <= 0 || bgtask.ValidateRowKey(item.RowKey) != nil {
			return errIncompleteImpact
		}
		canonicalChild := item.Role.IsCanonicalChildActivity()
		if canonicalChild {
			if _, duplicate := snapshot.childStatus[item.ChildAgentID]; duplicate || item.ChildAgentID == root || roots[item.ChildAgentID] != root {
				return errIncompleteImpact
			}
			snapshot.childStatus[item.ChildAgentID] = item.Status
		}
		snapshot.tasks[item.RowKey] = lifecycleTaskEvidence{
			sequence: row.Seq, generation: meta.rowGeneration(item.RowKey), reviveCount: row.ReviveCount,
			role: item.Role, status: item.Status, parent: item.ParentAgentID, child: item.ChildAgentID,
		}
		if item.Status.IsWorking() {
			if item.Role.CountsAsTask() {
				if snapshot.activeTasks == math.MaxUint32 {
					return errIncompleteImpact
				}
				snapshot.activeTasks++
			}
			// The child row reports canonical child activity. The root still
			// carries the task total for the whole registry.
			snapshot.rootWorking = snapshot.rootWorking || !canonicalChild
		}
	}
	return ctx.Err()
}

func (i *workerImpact) inspectAgents(ctx context.Context, svc *Service, inv *LifecycleInventory, tabs map[lifecycleTabKey]*v1.WorkerLifecycleTab) error {
	const agentTab = v1.TabType_TAB_TYPE_AGENT
	ids := svc.Agents.ListAgentIDs()
	running := make(map[string]*runningAgent, len(ids))
	for _, id := range ids {
		if inv.AgentRoots[id] != id || inv.archived[id] || tabs[lifecycleTabKey{agentTab, id}] == nil {
			return errIncompleteImpact
		}
		target, err := svc.Agents.CaptureStopTarget(id)
		if err != nil {
			return err
		}
		running[id] = &runningAgent{target: target}
	}
	for batch := range slices.Chunk(ids, privateSnapshotBatchSize) {
		if err := svc.Output.readLifecycleAgentRegistries(ctx, batch, inv.AgentRoots, running); err != nil {
			return err
		}
	}
	for key, tab := range tabs {
		if key.kind != agentTab {
			continue
		}
		root := inv.AgentRoots[key.id]
		if root == "" || tabs[lifecycleTabKey{agentTab, root}] == nil {
			return errIncompleteImpact
		}
		current, alive := running[root]
		tab.Activity = v1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE
		if !alive {
			continue
		}
		inputs := activityInputs{processAlive: true}
		if key.id == root {
			tab.ActiveTasks = current.tasks.activeTasks
			inputs.registryWorking = current.tasks.rootWorking
		} else {
			inputs.childID = key.id
			inputs.registryWorking = current.tasks.childStatus[key.id].IsWorking()
		}
		st := svc.Output.activityFor(key.id, root)
		st.mu.Lock()
		if key.id == root {
			inputs.hasOpenSpans = svc.Output.hasOpenRootSpans(root)
		}
		e := agentEvidence{instance: current.target.InstanceID(), sequence: st.turnSeq, prompts: make(map[string]string, len(st.pendingControl))}
		for id, prompt := range st.pendingControl {
			e.prompts[id] = prompt.claimToken
		}
		tab.Activity = activityStateLocked(st, inputs)
		if len(e.prompts) != 0 {
			tab.Activity = v1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER
		}
		st.mu.Unlock()
		if key.id == root {
			e.tasks = current.tasks.tasks
		}
		i.agents[key.id] = e
		tab.Live = key.id == root || tab.Activity != v1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE
	}
	for _, current := range running {
		if !current.target.IsCurrent() {
			return errIncompleteImpact
		}
	}
	return ctx.Err()
}
