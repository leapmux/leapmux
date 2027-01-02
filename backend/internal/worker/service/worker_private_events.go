package service

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"sync"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const (
	defaultPrivateCommandRingCap = 256
	clientAckLRUCapPerOwner      = 256
)

// privateStateKey identifies one coalescing state slot on PrivateEventsBus.
// Keyed strictly by (domain, entityKey) — never by proto variant — so
// AgentStateRemoved, TerminalStateRemoved, and TabPayloadRevoked overwrite any
// un-flushed level or registration for the same entity in place.
type privateStateKey struct {
	domain    leapmuxv1.WorkerStateDomain
	entityKey string
}

type pendingStateEntry struct {
	update       *leapmuxv1.WorkerStateUpdate
	entityVer    uint64
	rev          uint64
	ackedSeq     uint64
	minClientSeq uint64
}

type clientAckEntry struct {
	clientID string
	seq      uint64
}

type clientAckLRU struct {
	cap   int
	list  *list.List
	index map[string]*list.Element
}

func newClientAckLRU(capacity int) *clientAckLRU {
	return &clientAckLRU{
		cap:   capacity,
		list:  list.New(),
		index: make(map[string]*list.Element),
	}
}

func (l *clientAckLRU) record(clientID string, seq uint64) {
	if clientID == "" || seq == 0 {
		return
	}
	if elem, ok := l.index[clientID]; ok {
		entry := elem.Value.(*clientAckEntry)
		if seq > entry.seq {
			entry.seq = seq
		}
		l.list.MoveToFront(elem)
		return
	}
	elem := l.list.PushFront(&clientAckEntry{clientID: clientID, seq: seq})
	l.index[clientID] = elem
	for l.list.Len() > l.cap {
		oldest := l.list.Back()
		if oldest == nil {
			break
		}
		l.list.Remove(oldest)
		delete(l.index, oldest.Value.(*clientAckEntry).clientID)
	}
}

func (l *clientAckLRU) get(clientID string) uint64 {
	if l == nil || clientID == "" {
		return 0
	}
	if elem, ok := l.index[clientID]; ok {
		return elem.Value.(*clientAckEntry).seq
	}
	return 0
}

// PrivateSubscribeOptions configures one WatchWorkerPrivateEvents subscription.
type PrivateSubscribeOptions struct {
	caller           channel.Caller
	BatchSnapshot    bool
	PriorityTabID    string
	ReadPriority     func(context.Context) *leapmuxv1.WorkerStateUpdate
	MaxPayloadBudget int
	CheckpointID     string
	WorkerBootID     string
	presets          map[leapmuxv1.AgentProvider][]*leapmuxv1.PermissionPreset
	ClientID         string
	Domains          map[leapmuxv1.WorkerStateDomain]bool
	AgentIDs         map[string]bool
	TerminalIDs      map[string]bool
	Visible          func(*leapmuxv1.WorkerPrivateEvent) bool
}

// PrivateSnapshotResult carries the state updates produced by a snapshot pass
// together with the per-entity version map captured immediately before each
// domain's read.
type PrivateSnapshotResult struct {
	activityIncomplete     bool
	payloadsIncomplete     bool
	priorityPayloadPresent bool
	payloadCaptureRev      uint64
	Updates                []*leapmuxv1.WorkerStateUpdate
	Versions               map[privateStateKey]uint64
}

// PrivateEventsBus is the worker-local coalescing pub/sub for E2EE-only
// WorkerPrivateEvent traffic (Option 1b).
//
// State updates coalesce per (domain, entityKey) in each subscriber's
// pendingState map, so slow consumers or snapshot-time bursts never disconnect
// on state updates. Live commands ride a capped 256-slot FIFO ring that sheds
// oldest non-critical notifications first and cancels with
// errPrivateEventOverflow only on extreme critical command floods.
type PrivateEventsBus struct {
	checkpoints    privateCheckpoints
	workerBootID   string
	publishStripes [64]sync.Mutex

	mu             sync.RWMutex
	subscribers    map[string]map[string]*privateEventSubscriber
	entityVersions map[leapmuxv1.WorkerStateDomain]map[string]uint64
	clientAcks     map[string]*clientAckLRU
	rev            uint64
	closed         bool
	cmdBufSize     int
}

type privateEventSubscriber struct {
	owner       userid.UserID
	clientID    string
	domains     map[leapmuxv1.WorkerStateDomain]bool
	agentIDs    map[string]bool
	terminalIDs map[string]bool
	ctx         context.Context
	cancel      context.CancelCauseFunc
	visible     func(*leapmuxv1.WorkerPrivateEvent) bool

	mu           sync.Mutex
	buffering    bool
	pendingState map[privateStateKey]pendingStateEntry
	cmdRing      []*leapmuxv1.WorkerLiveCommand
	notifyCh     chan struct{}
}

var errPrivateEventOverflow = errors.New("the private event subscription fell behind")

// NewPrivateEventsBus returns a ready-to-use coalescing bus with a fresh
// per-boot ID.
func NewPrivateEventsBus() *PrivateEventsBus {
	return &PrivateEventsBus{
		workerBootID:   id.Generate(),
		checkpoints:    privateCheckpoints{clock: quartz.NewReal(), entries: make(map[string]*privateCheckpoint)},
		subscribers:    make(map[string]map[string]*privateEventSubscriber),
		entityVersions: make(map[leapmuxv1.WorkerStateDomain]map[string]uint64),
		clientAcks:     make(map[string]*clientAckLRU),
		cmdBufSize:     defaultPrivateCommandRingCap,
	}
}

// BootID returns this Worker process's unique per-boot identifier.
func (b *PrivateEventsBus) BootID() string {
	return b.workerBootID
}

// LockEntityPublish acquires the 64-stripe mutex for (domain, entityKey)
// outside b.mu so concurrent writers for the same entity serialize their
// SQLite reload + PublishState sequence without holding b.mu across I/O.
func (b *PrivateEventsBus) LockEntityPublish(domain leapmuxv1.WorkerStateDomain, entityKey string) func() {
	h := fnv.New32a()
	var dom [4]byte
	d := uint32(domain)
	dom[0] = byte(d >> 24)
	dom[1] = byte(d >> 16)
	dom[2] = byte(d >> 8)
	dom[3] = byte(d)
	_, _ = h.Write(dom[:])
	_, _ = h.Write([]byte(entityKey))
	stripe := &b.publishStripes[h.Sum32()%uint32(len(b.publishStripes))]
	stripe.Lock()
	return stripe.Unlock
}

// SnapshotDomainVersions copies the current per-entity versions for domain
// under b.mu.RLock(). Call immediately BEFORE reading domain's backing store
// during a bootstrap snapshot.
func (b *PrivateEventsBus) SnapshotDomainVersions(domain leapmuxv1.WorkerStateDomain) map[privateStateKey]uint64 {
	versions, _ := b.captureDomainVersions(domain)
	return versions
}

func (b *PrivateEventsBus) captureDomainVersions(domain leapmuxv1.WorkerStateDomain) (map[privateStateKey]uint64, uint64) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	domMap := b.entityVersions[domain]
	if len(domMap) == 0 {
		return nil, b.rev
	}
	out := make(map[privateStateKey]uint64, len(domMap))
	for entityKey, v := range domMap {
		out[privateStateKey{domain: domain, entityKey: entityKey}] = v
	}
	return out, b.rev
}

// ClientAck returns the highest acknowledged client sequence for (owner, clientID).
func (b *PrivateEventsBus) ClientAck(owner userid.UserID, clientID string) uint64 {
	if owner.IsZero() || clientID == "" {
		return 0
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.clientAckLocked(owner.String(), clientID)
}

func (b *PrivateEventsBus) clientAckLocked(ownerKey, clientID string) uint64 {
	lru := b.clientAcks[ownerKey]
	if lru == nil {
		return 0
	}
	return lru.get(clientID)
}

func (b *PrivateEventsBus) recordClientAckLocked(ownerKey, clientID string, clientSeq uint64) {
	if clientID == "" || clientSeq == 0 {
		return
	}
	lru := b.clientAcks[ownerKey]
	if lru == nil {
		lru = newClientAckLRU(clientAckLRUCapPerOwner)
		b.clientAcks[ownerKey] = lru
	}
	lru.record(clientID, clientSeq)
}

// Stop retires every live subscriber and stops accepting new ones. Idempotent.
func (b *PrivateEventsBus) Stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	b.checkpoints.stop()
	for _, subscribers := range b.subscribers {
		for _, sub := range subscribers {
			sub.cancel(nil)
		}
	}
}

// HasSubscribers reports whether owner currently has at least one active
// subscriber on this bus.
func (b *PrivateEventsBus) HasSubscribers(owner userid.UserID) bool {
	if owner.IsZero() {
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, sub := range b.subscribers[owner.String()] {
		if sub.ctx.Err() == nil {
			return true
		}
	}
	return false
}

// classifyWorkerStateUpdate returns the coalescing (domain, entityKey) for a
// WorkerStateUpdate variant. Returns (_, false) for nil/unknown/bootstrap.
func classifyWorkerStateUpdate(u *leapmuxv1.WorkerStateUpdate) (privateStateKey, bool) {
	if u == nil || u.Update == nil {
		return privateStateKey{}, false
	}
	switch v := u.Update.(type) {
	case *leapmuxv1.WorkerStateUpdate_BootstrapComplete:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_UNSPECIFIED, entityKey: "bootstrap"}, false
	case *leapmuxv1.WorkerStateUpdate_WorkerIdentity:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO, entityKey: "identity"}, true
	case *leapmuxv1.WorkerStateUpdate_AgentState:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS, entityKey: v.AgentState.GetAgentId()}, true
	case *leapmuxv1.WorkerStateUpdate_AgentRemoved:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS, entityKey: v.AgentRemoved.GetAgentId()}, true
	case *leapmuxv1.WorkerStateUpdate_AgentInputQueueRevision:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS, entityKey: "input-queue:" + v.AgentInputQueueRevision.GetAgentId()}, true
	case *leapmuxv1.WorkerStateUpdate_AgentCommandsRevision:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS, entityKey: "commands:" + v.AgentCommandsRevision.GetAgentId()}, true
	case *leapmuxv1.WorkerStateUpdate_TerminalState:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS, entityKey: v.TerminalState.GetTerminalId()}, true
	case *leapmuxv1.WorkerStateUpdate_TerminalRemoved:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS, entityKey: v.TerminalRemoved.GetTerminalId()}, true
	case *leapmuxv1.WorkerStateUpdate_AgentControls:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS, entityKey: v.AgentControls.GetAgentId()}, true
	case *leapmuxv1.WorkerStateUpdate_TabAttention:
		tab := v.TabAttention.GetTab()
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ATTENTION, entityKey: tabAttentionEntityKey(tab.GetTabType(), tab.GetTabId())}, true
	case *leapmuxv1.WorkerStateUpdate_GitRepo:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_GIT_REPOS, entityKey: v.GitRepo.GetToplevel()}, true
	case *leapmuxv1.WorkerStateUpdate_ReviewChanged:
		return privateStateKey{
			domain:    leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_GIT_REPOS,
			entityKey: "review:" + v.ReviewChanged.GetRepoRoot() + "\x00" + v.ReviewChanged.GetBranch() + "\x00" + v.ReviewChanged.GetWorkspaceId(),
		}, true
	case *leapmuxv1.WorkerStateUpdate_SideChatChanged:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS, entityKey: "side-chat:" + v.SideChatChanged.GetChatId()}, true
	case *leapmuxv1.WorkerStateUpdate_TabPayloadRegistered:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS, entityKey: v.TabPayloadRegistered.GetTabId()}, true
	case *leapmuxv1.WorkerStateUpdate_TabPayloadRevoked:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS, entityKey: v.TabPayloadRevoked.GetTabId()}, true
	case *leapmuxv1.WorkerStateUpdate_TabStatusChanged:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_STATUSES, entityKey: fmt.Sprintf("%d:%s", v.TabStatusChanged.GetTabType(), v.TabStatusChanged.GetTabId())}, true
	case *leapmuxv1.WorkerStateUpdate_TabTunnelsChanged:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_TUNNELS, entityKey: "all"}, true
	case *leapmuxv1.WorkerStateUpdate_SshHostsChanged:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS, entityKey: "all"}, true
	case *leapmuxv1.WorkerStateUpdate_UserNotificationCleared:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_NOTIFICATIONS, entityKey: "cleared:" + v.UserNotificationCleared.GetId()}, true
	case *leapmuxv1.WorkerStateUpdate_TabCloseFinished:
		tab := v.TabCloseFinished.GetTab()
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CLOSE_OUTCOMES, entityKey: fmt.Sprintf("%d:%s:%s", tab.GetTabType(), tab.GetTabId(), v.TabCloseFinished.GetCloseId())}, true
	case *leapmuxv1.WorkerStateUpdate_ArtifactRevisionSubscriptionReady:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ARTIFACTS, entityKey: "ready"}, true
	case *leapmuxv1.WorkerStateUpdate_UsageQuota:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_USAGE, entityKey: "quota"}, true
	case *leapmuxv1.WorkerStateUpdate_UsageLiveActivity:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_USAGE, entityKey: "live-activity"}, true
	case *leapmuxv1.WorkerStateUpdate_AccountStore:
		return privateStateKey{domain: leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ACCOUNT_STORE, entityKey: "level"}, true
	case *leapmuxv1.WorkerStateUpdate_Automation:
		return privateStateKey{domain: automationsDomain, entityKey: v.Automation.GetAutomationId()}, true
	case *leapmuxv1.WorkerStateUpdate_AutomationRemoved:
		return privateStateKey{domain: automationsDomain, entityKey: v.AutomationRemoved.GetAutomationId()}, true
	case *leapmuxv1.WorkerStateUpdate_AutomationRunsChanged:
		return privateStateKey{domain: automationsDomain, entityKey: "runs:" + v.AutomationRunsChanged.GetAutomationId()}, true
	case *leapmuxv1.WorkerStateUpdate_BrowserProfilesChanged:
		return privateStateKey{domain: browserProfilesDomain, entityKey: "profiles"}, true
	case *leapmuxv1.WorkerStateUpdate_NotificationChannelsChanged:
		return privateStateKey{domain: notificationChannelsDomain, entityKey: "channels"}, true
	default:
		return privateStateKey{}, false
	}
}

// classifyWorkerLiveCommand returns the WorkerStateDomain for a
// WorkerLiveCommand variant.
func classifyWorkerLiveCommand(c *leapmuxv1.WorkerLiveCommand) (leapmuxv1.WorkerStateDomain, bool) {
	if c == nil || c.Command == nil {
		return leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_UNSPECIFIED, false
	}
	switch v := c.Command.(type) {
	case *leapmuxv1.WorkerLiveCommand_QuakePanelCommand:
		return leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS, true
	case *leapmuxv1.WorkerLiveCommand_UserNotification:
		return leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_NOTIFICATIONS, true
	case *leapmuxv1.WorkerLiveCommand_TabRevealCommand:
		switch v.TabRevealCommand.GetTabType() {
		case leapmuxv1.TabType_TAB_TYPE_AGENT:
			return leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS, true
		case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
			return leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS, true
		case leapmuxv1.TabType_TAB_TYPE_ARTIFACT, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP:
			return leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ARTIFACTS, true
		default:
			return leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS, true
		}
	case *leapmuxv1.WorkerLiveCommand_ArtifactRevisionsChanged:
		return leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ARTIFACTS, true
	case *leapmuxv1.WorkerLiveCommand_AgentTurnEnd:
		return leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS, true
	case *leapmuxv1.WorkerLiveCommand_AgentInputReplyChanged:
		return leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS, true
	case *leapmuxv1.WorkerLiveCommand_TerminalSignal:
		return leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS, true
	case *leapmuxv1.WorkerLiveCommand_AutomationNotice:
		return automationsDomain, true
	default:
		return leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_UNSPECIFIED, false
	}
}

func isSheddableLiveCommand(c *leapmuxv1.WorkerLiveCommand) bool {
	if c == nil {
		return false
	}
	switch c.Command.(type) {
	case *leapmuxv1.WorkerLiveCommand_UserNotification, *leapmuxv1.WorkerLiveCommand_TerminalSignal, *leapmuxv1.WorkerLiveCommand_AutomationNotice:
		return true
	default:
		return false
	}
}

func tabIdentEntityIDs(tabType leapmuxv1.TabType, tabID string) (agentID, terminalID string) {
	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		return tabID, ""
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		return "", tabID
	case leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED,
		leapmuxv1.TabType_TAB_TYPE_FILE,
		leapmuxv1.TabType_TAB_TYPE_IMAGE,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACTS,
		leapmuxv1.TabType_TAB_TYPE_BROWSER,
		leapmuxv1.TabType_TAB_TYPE_USAGE,
		leapmuxv1.TabType_TAB_TYPE_SIDE_CHATS,
		leapmuxv1.TabType_TAB_TYPE_MEMORY,
		leapmuxv1.TabType_TAB_TYPE_AUTOMATION,
		leapmuxv1.TabType_TAB_TYPE_PREVIOUS_ATTEMPT,
		leapmuxv1.TabType_TAB_TYPE_OVERVIEW,
		leapmuxv1.TabType_TAB_TYPE_SEARCH:
	}
	return "", ""
}

func isRemovalOrOneShotStateUpdate(u *leapmuxv1.WorkerStateUpdate) bool {
	if u == nil {
		return false
	}
	switch u.Update.(type) {
	case *leapmuxv1.WorkerStateUpdate_AgentRemoved,
		*leapmuxv1.WorkerStateUpdate_TerminalRemoved,
		*leapmuxv1.WorkerStateUpdate_TabPayloadRevoked,
		*leapmuxv1.WorkerStateUpdate_UserNotificationCleared,
		*leapmuxv1.WorkerStateUpdate_ReviewChanged,
		*leapmuxv1.WorkerStateUpdate_SideChatChanged,
		*leapmuxv1.WorkerStateUpdate_TabCloseFinished,
		*leapmuxv1.WorkerStateUpdate_AutomationRemoved,
		*leapmuxv1.WorkerStateUpdate_AutomationRunsChanged:
		return true
	default:
		return false
	}
}

func stateUpdateEntityFilter(u *leapmuxv1.WorkerStateUpdate) (agentID, terminalID string) {
	if u == nil {
		return "", ""
	}
	switch v := u.Update.(type) {
	case *leapmuxv1.WorkerStateUpdate_AgentState:
		return v.AgentState.GetAgentId(), ""
	case *leapmuxv1.WorkerStateUpdate_AgentRemoved:
		return v.AgentRemoved.GetAgentId(), ""
	case *leapmuxv1.WorkerStateUpdate_AgentInputQueueRevision:
		return v.AgentInputQueueRevision.GetAgentId(), ""
	case *leapmuxv1.WorkerStateUpdate_AgentCommandsRevision:
		return v.AgentCommandsRevision.GetAgentId(), ""
	case *leapmuxv1.WorkerStateUpdate_AgentControls:
		return v.AgentControls.GetAgentId(), ""
	case *leapmuxv1.WorkerStateUpdate_TerminalState:
		return "", v.TerminalState.GetTerminalId()
	case *leapmuxv1.WorkerStateUpdate_TerminalRemoved:
		return "", v.TerminalRemoved.GetTerminalId()
	case *leapmuxv1.WorkerStateUpdate_TabAttention:
		tab := v.TabAttention.GetTab()
		return tabIdentEntityIDs(tab.GetTabType(), tab.GetTabId())
	case *leapmuxv1.WorkerStateUpdate_TabCloseFinished:
		tab := v.TabCloseFinished.GetTab()
		return tabIdentEntityIDs(tab.GetTabType(), tab.GetTabId())
	case *leapmuxv1.WorkerStateUpdate_TabStatusChanged:
		return tabIdentEntityIDs(v.TabStatusChanged.GetTabType(), v.TabStatusChanged.GetTabId())
	}
	return "", ""
}

func liveCommandEntityFilter(c *leapmuxv1.WorkerLiveCommand) (agentID, terminalID string) {
	if c == nil {
		return "", ""
	}
	switch v := c.Command.(type) {
	case *leapmuxv1.WorkerLiveCommand_AgentTurnEnd:
		return v.AgentTurnEnd.GetAgentId(), ""
	case *leapmuxv1.WorkerLiveCommand_AgentInputReplyChanged:
		return v.AgentInputReplyChanged.GetAgentId(), ""
	case *leapmuxv1.WorkerLiveCommand_TerminalSignal:
		return "", v.TerminalSignal.GetTerminalId()
	case *leapmuxv1.WorkerLiveCommand_TabRevealCommand:
		return tabIdentEntityIDs(v.TabRevealCommand.GetTabType(), v.TabRevealCommand.GetTabId())
	}
	return "", ""
}

func (s *privateEventSubscriber) matchesDomain(domain leapmuxv1.WorkerStateDomain) bool {
	if len(s.domains) == 0 {
		return true
	}
	return s.domains[domain]
}

func (s *privateEventSubscriber) matchesEntity(agentID, terminalID string) bool {
	if agentID != "" && len(s.agentIDs) > 0 && !s.agentIDs[agentID] {
		return false
	}
	if terminalID != "" && len(s.terminalIDs) > 0 && !s.terminalIDs[terminalID] {
		return false
	}
	return true
}

func (s *privateEventSubscriber) matchesStateUpdate(domain leapmuxv1.WorkerStateDomain, u *leapmuxv1.WorkerStateUpdate) bool {
	if !s.matchesDomain(domain) {
		return false
	}
	agentID, terminalID := stateUpdateEntityFilter(u)
	if !s.matchesEntity(agentID, terminalID) {
		return false
	}
	if s.visible != nil {
		probe := &leapmuxv1.WorkerPrivateEvent{
			Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{StateUpdate: u},
		}
		if !s.visible(probe) {
			return false
		}
	}
	return true
}

func (s *privateEventSubscriber) matchesLiveCommand(domain leapmuxv1.WorkerStateDomain, c *leapmuxv1.WorkerLiveCommand) bool {
	if !s.matchesDomain(domain) {
		return false
	}
	agentID, terminalID := liveCommandEntityFilter(c)
	if !s.matchesEntity(agentID, terminalID) {
		return false
	}
	if s.visible != nil {
		probe := &leapmuxv1.WorkerPrivateEvent{
			Payload: &leapmuxv1.WorkerPrivateEvent_Command{Command: c},
		}
		if !s.visible(probe) {
			return false
		}
	}
	return true
}

func (s *privateEventSubscriber) signalLocked() {
	if s.buffering {
		return
	}
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

// PublishState coalesces update into every matching subscriber for owner.
func (b *PrivateEventsBus) PublishState(owner userid.UserID, update *leapmuxv1.WorkerStateUpdate) {
	b.PublishStateWithVersion(owner, update, 0, "", 0)
}

// PublishStateWithAck publishes update and atomically records (clientID, clientSeq)
// in clientAcks under b.mu so acked_client_seq never advances ahead of its state update.
func (b *PrivateEventsBus) PublishStateWithAck(owner userid.UserID, update *leapmuxv1.WorkerStateUpdate, clientID string, clientSeq uint64) {
	b.PublishStateWithVersion(owner, update, 0, clientID, clientSeq)
}

// PublishStateWithVersion publishes update with optional explicit entityVer
// (0 auto-increments). An out-of-order publish with 0 < entityVer < latestVer
// is dropped immediately.
func (b *PrivateEventsBus) PublishStateWithVersion(owner userid.UserID, update *leapmuxv1.WorkerStateUpdate, entityVer uint64, clientID string, clientSeq uint64) {
	if owner.IsZero() {
		return
	}
	key, ok := classifyWorkerStateUpdate(update)
	if !ok {
		return
	}
	ownerKey := owner.String()

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	domMap := b.entityVersions[key.domain]
	latestVer := domMap[key.entityKey]
	if entityVer == 0 {
		entityVer = latestVer + 1
	} else if entityVer < latestVer {
		return
	}
	if isRemovalOrOneShotStateUpdate(update) {
		if domMap != nil {
			delete(domMap, key.entityKey)
			if len(domMap) == 0 {
				delete(b.entityVersions, key.domain)
			}
		}
	} else {
		if domMap == nil {
			domMap = make(map[string]uint64)
			b.entityVersions[key.domain] = domMap
		}
		domMap[key.entityKey] = entityVer
	}
	b.rev++
	rev := b.rev
	prevAck := b.clientAckLocked(ownerKey, clientID)
	ackAdvanced := clientID != "" && clientSeq > prevAck
	b.recordClientAckLocked(ownerKey, clientID, clientSeq)

	for _, sub := range b.subscribers[ownerKey] {
		if sub.ctx.Err() != nil {
			continue
		}
		if !sub.matchesStateUpdate(key.domain, update) {
			continue
		}
		ackedSeq := b.clientAckLocked(ownerKey, sub.clientID)
		sub.mu.Lock()
		minClientSeq := sub.pendingState[key].minClientSeq
		if ackAdvanced && clientID == sub.clientID {
			if minClientSeq == 0 || clientSeq < minClientSeq {
				minClientSeq = clientSeq
			}
		}
		sub.pendingState[key] = pendingStateEntry{
			update:       update,
			entityVer:    entityVer,
			rev:          rev,
			ackedSeq:     ackedSeq,
			minClientSeq: minClientSeq,
		}
		sub.signalLocked()
		sub.mu.Unlock()
	}
}

// PublishCommand enqueues a non-coalescing live command onto every matching
// subscriber's capped FIFO ring.
func (b *PrivateEventsBus) PublishCommand(owner userid.UserID, cmd *leapmuxv1.WorkerLiveCommand) {
	if owner.IsZero() {
		return
	}
	domain, ok := classifyWorkerLiveCommand(cmd)
	if !ok {
		return
	}
	ownerKey := owner.String()

	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	capSize := b.cmdBufSize
	if capSize <= 0 {
		capSize = defaultPrivateCommandRingCap
	}
	for _, sub := range b.subscribers[ownerKey] {
		if sub.ctx.Err() != nil {
			continue
		}
		if !sub.matchesLiveCommand(domain, cmd) {
			continue
		}
		sub.mu.Lock()
		if len(sub.cmdRing) >= capSize {
			shedIdx := -1
			for i, existing := range sub.cmdRing {
				if isSheddableLiveCommand(existing) {
					shedIdx = i
					break
				}
			}
			if shedIdx >= 0 {
				copy(sub.cmdRing[shedIdx:], sub.cmdRing[shedIdx+1:])
				sub.cmdRing[len(sub.cmdRing)-1] = cmd
				sub.signalLocked()
				sub.mu.Unlock()
				continue
			}
			if isSheddableLiveCommand(cmd) {
				// Ring is full of critical commands; shed this incoming
				// non-critical notification rather than dropping the stream.
				sub.mu.Unlock()
				continue
			}
			sub.mu.Unlock()
			sub.cancel(errPrivateEventOverflow)
			continue
		}
		sub.cmdRing = append(sub.cmdRing, cmd)
		sub.signalLocked()
		sub.mu.Unlock()
	}
}

// --- Typed State Publishers ---

func (b *PrivateEventsBus) PublishWorkerIdentity(owner userid.UserID, name, icon string, color leapmuxv1.WorkerColor, clientID string, clientSeq uint64) {
	b.PublishStateWithAck(owner, workerIdentityStateUpdate(name, icon, color), clientID, clientSeq)
}

func workerIdentityStateUpdate(name, icon string, color leapmuxv1.WorkerColor) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_WorkerIdentity{
			WorkerIdentity: &leapmuxv1.WorkerIdentityState{
				Name:  name,
				Icon:  icon,
				Color: color,
			},
		},
	}
}

func (b *PrivateEventsBus) PublishAgentState(owner userid.UserID, level *leapmuxv1.AgentStateLevel, clientID string, clientSeq uint64) {
	if level == nil {
		return
	}
	b.PublishStateWithAck(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: level},
	}, clientID, clientSeq)
}

func (b *PrivateEventsBus) PublishAgentRemoved(owner userid.UserID, removal *leapmuxv1.AgentStateRemoved) {
	b.PublishState(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentRemoved{
			AgentRemoved: removal,
		},
	})
}

func (b *PrivateEventsBus) PublishAgentInputQueueRevision(owner userid.UserID, agentID string, revision uint64) {
	b.PublishStateWithVersion(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentInputQueueRevision{
			AgentInputQueueRevision: &leapmuxv1.AgentInputQueueRevisionLevel{
				AgentId:  agentID,
				Revision: revision,
			},
		},
	}, revision, "", 0)
}

// PublishAgentCommandsRevision publishes a command-catalog invalidation pulse
// for one agent, or worker-wide when agentID is empty.
func (b *PrivateEventsBus) PublishAgentCommandsRevision(owner userid.UserID, agentID string, revision uint64) {
	b.PublishStateWithVersion(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentCommandsRevision{
			AgentCommandsRevision: &leapmuxv1.AgentCommandsRevisionLevel{
				AgentId:  agentID,
				Revision: revision,
			},
		},
	}, revision, "", 0)
}

func (b *PrivateEventsBus) PublishTerminalState(owner userid.UserID, level *leapmuxv1.TerminalStateLevel, clientID string, clientSeq uint64) {
	if level == nil {
		return
	}
	b.PublishStateWithAck(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TerminalState{TerminalState: level},
	}, clientID, clientSeq)
}

func (b *PrivateEventsBus) PublishTerminalRemoved(owner userid.UserID, removed *leapmuxv1.TerminalStateRemoved) {
	b.PublishState(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TerminalRemoved{
			TerminalRemoved: removed,
		},
	})
}

func (b *PrivateEventsBus) PublishAgentControls(owner userid.UserID, agentID string, requests []*leapmuxv1.AgentControlRequest) {
	b.PublishState(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentControls{
			AgentControls: &leapmuxv1.AgentControlsState{
				AgentId:  agentID,
				Requests: requests,
			},
		},
	})
}

func (b *PrivateEventsBus) PublishTabAttention(owner userid.UserID, state *leapmuxv1.TabAttentionState) {
	if state == nil {
		return
	}
	b.PublishState(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabAttention{TabAttention: state},
	})
}

func (b *PrivateEventsBus) PublishGitRepoState(owner userid.UserID, toplevel string, status *leapmuxv1.GitRepoStatus) {
	b.PublishState(owner, gitRepoStateUpdate(toplevel, status))
}

func gitRepoStateUpdate(toplevel string, status *leapmuxv1.GitRepoStatus) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_GitRepo{
			GitRepo: &leapmuxv1.GitRepoStateLevel{
				Toplevel: toplevel,
				Status:   status,
			},
		},
	}
}

// PublishReviewChanged tells the apps of the owner to read the review of a branch or workspace again.
func (b *PrivateEventsBus) PublishReviewChanged(owner userid.UserID, repoRoot, branch, workspaceID string) {
	b.PublishState(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_ReviewChanged{
			ReviewChanged: &leapmuxv1.ReviewChanged{RepoRoot: repoRoot, Branch: branch, WorkspaceId: workspaceID},
		},
	})
}

// PublishSideChatChanged tells the apps of the owner that a side chat changed or went away.
func (b *PrivateEventsBus) PublishSideChatChanged(owner userid.UserID, chatID, workspaceID string) {
	b.PublishState(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_SideChatChanged{
			SideChatChanged: &leapmuxv1.SideChatChanged{ChatId: chatID, WorkspaceId: workspaceID},
		},
	})
}

// PublishTabPayloadRegistered publishes the payload of a tab. details describes
// the revision of an ARTIFACT payload, and groupDetails the group of an
// ARTIFACT_GROUP payload. Each one is nil for every other payload.
func (b *PrivateEventsBus) PublishTabPayloadRegistered(owner userid.UserID, tabID string, payload *leapmuxv1.TabPayload, details *leapmuxv1.ArtifactTabDetails, groupDetails *leapmuxv1.ArtifactGroupTabDetails) {
	b.PublishState(owner, tabPayloadRegisteredUpdate(tabID, payload, details, groupDetails))
}

func tabPayloadRegisteredUpdate(tabID string, payload *leapmuxv1.TabPayload, details *leapmuxv1.ArtifactTabDetails, groupDetails *leapmuxv1.ArtifactGroupTabDetails) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{
				TabId:                tabID,
				Payload:              payload,
				ArtifactDetails:      details,
				ArtifactGroupDetails: groupDetails,
			},
		},
	}
}

func (b *PrivateEventsBus) PublishTabPayloadRevoked(owner userid.UserID, tabID string, kind leapmuxv1.TabType) {
	b.PublishState(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRevoked{
			TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{
				TabId:   tabID,
				TabType: kind,
			},
		},
	})
}

func (b *PrivateEventsBus) PublishTabStatusChanged(owner userid.UserID, tabType leapmuxv1.TabType, tabID string, status *leapmuxv1.TabStatus) {
	b.PublishState(owner, tabStatusChangedUpdate(tabType, tabID, status))
}

func tabStatusChangedUpdate(tabType leapmuxv1.TabType, tabID string, status *leapmuxv1.TabStatus) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabStatusChanged{
			TabStatusChanged: &leapmuxv1.TabStatusChanged{
				TabId:   tabID,
				TabType: tabType,
				Status:  status,
			},
		},
	}
}

func (b *PrivateEventsBus) PublishTabTunnelsChanged(owner userid.UserID, sessions []*leapmuxv1.TabTunnelInfo) {
	b.PublishState(owner, tabTunnelsChangedUpdate(sessions))
}

func tabTunnelsChangedUpdate(sessions []*leapmuxv1.TabTunnelInfo) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabTunnelsChanged{
			TabTunnelsChanged: &leapmuxv1.TabTunnelsChanged{Sessions: sessions},
		},
	}
}

func (b *PrivateEventsBus) PublishTabCloseFinished(owner userid.UserID, tab *leapmuxv1.TabIdent, closeID string, outcome *leapmuxv1.TabCloseOutcome) {
	b.PublishState(owner, tabCloseFinishedUpdate(tab, closeID, outcome))
}

func tabCloseFinishedUpdate(tab *leapmuxv1.TabIdent, closeID string, outcome *leapmuxv1.TabCloseOutcome) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabCloseFinished{
			TabCloseFinished: &leapmuxv1.TabCloseFinished{Tab: tab, CloseId: closeID, Outcome: outcome},
		},
	}
}

func (b *PrivateEventsBus) PublishSshHostsChanged(owner userid.UserID, hosts []*leapmuxv1.SshHost) {
	b.PublishState(owner, sshHostsChangedUpdate(hosts))
}

func sshHostsChangedUpdate(hosts []*leapmuxv1.SshHost) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_SshHostsChanged{
			SshHostsChanged: &leapmuxv1.SshHostsChanged{Hosts: hosts},
		},
	}
}

func (b *PrivateEventsBus) PublishUserNotificationCleared(owner userid.UserID, cleared *leapmuxv1.UserNotificationCleared) {
	if cleared == nil {
		return
	}
	b.PublishState(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_UserNotificationCleared{
			UserNotificationCleared: cleared,
		},
	})
}

// --- Typed Live Command Publishers ---

// PublishArtifactRevisionsChanged reports one mutation as one command, however
// many artifacts it changed, so that a large batch takes one slot of the ring.
// groupID specifies the root group of the change and is empty outside a group. A
// call that specifies no group and no artifact publishes nothing, because a
// client reads an empty command as a change of every artifact.
func (b *PrivateEventsBus) PublishArtifactRevisionsChanged(owner userid.UserID, groupID string, artifactIDs ...string) {
	changed := deduplicateNonEmpty(artifactIDs)
	if groupID == "" && len(changed) == 0 {
		return
	}
	b.PublishCommand(owner, &leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_ArtifactRevisionsChanged{
			ArtifactRevisionsChanged: &leapmuxv1.ArtifactRevisionsChanged{ArtifactIds: changed, GroupId: groupID},
		},
	})
}

func (b *PrivateEventsBus) PublishQuakePanelCommand(owner userid.UserID, workingDir string, action leapmuxv1.QuakePanelAction) {
	b.PublishCommand(owner, &leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_QuakePanelCommand{
			QuakePanelCommand: &leapmuxv1.QuakePanelCommand{
				WorkingDir: workingDir,
				Action:     action,
			},
		},
	})
}

func (b *PrivateEventsBus) PublishTabRevealCommand(owner userid.UserID, tabType leapmuxv1.TabType, tabID string) {
	b.PublishCommand(owner, &leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_TabRevealCommand{
			TabRevealCommand: &leapmuxv1.TabRevealCommand{TabId: tabID, TabType: tabType},
		},
	})
}

func (b *PrivateEventsBus) PublishUserNotification(owner userid.UserID, note *leapmuxv1.UserNotification) {
	if note == nil {
		return
	}
	b.PublishCommand(owner, &leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_UserNotification{UserNotification: note},
	})
}

func (b *PrivateEventsBus) PublishAgentTurnEnd(owner userid.UserID, agentID string) {
	b.PublishCommand(owner, &leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_AgentTurnEnd{
			AgentTurnEnd: &leapmuxv1.AgentTurnEndEvent{AgentId: agentID},
		},
	})
}

func (b *PrivateEventsBus) PublishAgentInputReplyChanged(owner userid.UserID, agentID string) {
	b.PublishCommand(owner, &leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_AgentInputReplyChanged{
			AgentInputReplyChanged: &leapmuxv1.AgentInputReplyEvent{AgentId: agentID},
		},
	})
}

func (b *PrivateEventsBus) PublishTerminalSignal(owner userid.UserID, signal *leapmuxv1.TerminalSignalEvent) {
	if signal == nil {
		return
	}
	b.PublishCommand(owner, &leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_TerminalSignal{TerminalSignal: signal},
	})
}

// SnapshotAndSubscribe registers the subscriber in buffering mode under b.mu,
// runs snapshotFn outside b.mu, streams snapshot state updates followed by
// WorkerBootstrapComplete, then switches buffering off and streams coalesced
// state updates and live commands in a single writer loop.
func (b *PrivateEventsBus) SnapshotAndSubscribe(
	ctx context.Context,
	owner userid.UserID,
	opts PrivateSubscribeOptions,
	snapshotFn func(context.Context, userid.UserID) (PrivateSnapshotResult, error),
	sendFn func(context.Context, *leapmuxv1.WorkerPrivateEvent) error,
) error {
	if owner.IsZero() {
		return nil
	}
	ownerKey := owner.String()
	subID := id.Generate()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	sub := &privateEventSubscriber{
		owner:        owner,
		clientID:     opts.ClientID,
		domains:      opts.Domains,
		agentIDs:     opts.AgentIDs,
		terminalIDs:  opts.TerminalIDs,
		ctx:          ctx,
		cancel:       cancel,
		visible:      opts.Visible,
		buffering:    true,
		pendingState: make(map[privateStateKey]pendingStateEntry),
		notifyCh:     make(chan struct{}, 1),
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	byID, ok := b.subscribers[ownerKey]
	if !ok {
		byID = make(map[string]*privateEventSubscriber)
		b.subscribers[ownerKey] = byID
	}
	byID[subID] = sub
	snapshotRev := b.rev
	snapshotAckedSeq := b.clientAckLocked(ownerKey, opts.ClientID)
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		if byID, ok := b.subscribers[ownerKey]; ok {
			delete(byID, subID)
			if len(byID) == 0 {
				delete(b.subscribers, ownerKey)
			}
		}
		b.mu.Unlock()
	}()

	read := func() (PrivateSnapshotResult, error) {
		if snapshotFn == nil {
			return PrivateSnapshotResult{}, nil
		}
		return snapshotFn(ctx, owner)
	}
	var snap PrivateSnapshotResult
	var err error
	var token string
	var completed bool
	defer func() { b.checkpoints.retire(token, completed) }()
	if opts.BatchSnapshot {
		sender := &privateBatchSender{ctx: ctx, send: sendFn, rev: snapshotRev, ack: snapshotAckedSeq, budget: opts.MaxPayloadBudget}
		base := b.checkpoints.claim(owner, b.workerBootID, opts)
		snap, err = sub.sendPrivateSnapshot(sender, opts, read, base)
		if err == nil && ctx.Err() == nil {
			token = b.checkpoints.admit(sender.checkpoint)
		}
	} else {
		snap, err = read()
		if err == nil {
			for _, update := range snap.Updates {
				if ctx.Err() != nil {
					break
				}
				if !sub.authorized(update) {
					continue
				}
				evt := &leapmuxv1.WorkerPrivateEvent{Rev: snapshotRev, AckedClientSeq: snapshotAckedSeq, Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{StateUpdate: update}}
				if err = sendFn(ctx, evt); err != nil {
					break
				}
			}
		}
	}
	if err != nil && ctx.Err() == nil {
		return err
	}

	if ctx.Err() == nil {
		bootEvt := &leapmuxv1.WorkerPrivateEvent{
			Rev:            snapshotRev,
			AckedClientSeq: snapshotAckedSeq,
			Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{
				StateUpdate: &leapmuxv1.WorkerStateUpdate{
					Update: &leapmuxv1.WorkerStateUpdate_BootstrapComplete{
						BootstrapComplete: &leapmuxv1.WorkerBootstrapComplete{
							WorkerBootId:       b.workerBootID,
							CheckpointId:       token,
							PayloadsIncomplete: snap.payloadsIncomplete,
						},
					},
				},
			},
		}
		if err := sendFn(ctx, bootEvt); err != nil {
			if ctx.Err() == nil {
				return err
			}
		} else {
			completed = true
		}
	}

	// Switch buffering off and discard only state updates already reflected in
	// the domain snapshots AND carrying no newer client_seq ack than the
	// bootstrap frame reported.
	sub.mu.Lock()
	for key, entry := range sub.pendingState {
		// Revocation deletes the payload version. A later registration can
		// reuse it, so only a publication before capture can be redundant.
		if key.domain == leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS && entry.rev > snap.payloadCaptureRev {
			continue
		}
		snapVer := snap.Versions[key]
		if entry.entityVer != 0 && entry.entityVer <= snapVer && entry.ackedSeq <= snapshotAckedSeq {
			delete(sub.pendingState, key)
		}
	}
	sub.buffering = false
	if len(sub.pendingState) > 0 || len(sub.cmdRing) > 0 {
		sub.signalLocked()
	}
	sub.mu.Unlock()

	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-sub.notifyCh:
			if ctx.Err() != nil {
				break
			}
			var stateBatch []pendingStateEntry
			var cmdBatch []*leapmuxv1.WorkerLiveCommand
			// Acquire b.mu.RLock before sub.mu.Lock (matching PublishStateWithVersion
			// and PublishCommand lock order) so curRev/curAck are read atomically
			// with the drained batches and never advance ahead of an undrained state
			// update.
			b.mu.RLock()
			sub.mu.Lock()
			if len(sub.pendingState) > 0 {
				stateBatch = make([]pendingStateEntry, 0, len(sub.pendingState))
				for k, entry := range sub.pendingState {
					stateBatch = append(stateBatch, entry)
					delete(sub.pendingState, k)
				}
			}
			if len(sub.cmdRing) > 0 {
				cmdBatch = sub.cmdRing
				sub.cmdRing = nil
			}
			curRev := b.rev
			curAck := b.clientAckLocked(ownerKey, opts.ClientID)
			sub.mu.Unlock()
			b.mu.RUnlock()

			if len(stateBatch) > 1 {
				sort.Slice(stateBatch, func(i, j int) bool {
					return stateBatch[i].rev < stateBatch[j].rev
				})
			}

			// Cap each state frame's acked_client_seq below any unsettled
			// clientSeq belonging to a later frame in stateBatch (which can
			// happen if a coalesced overwrite moved an earlier seq to a higher rev).
			frameAcks := make([]uint64, len(stateBatch))
			var suffixMinSeq uint64
			for i := len(stateBatch) - 1; i >= 0; i-- {
				ack := stateBatch[i].ackedSeq
				if suffixMinSeq > 0 && ack >= suffixMinSeq {
					ack = suffixMinSeq - 1
				}
				frameAcks[i] = ack
				if s := stateBatch[i].minClientSeq; s > 0 && (suffixMinSeq == 0 || s < suffixMinSeq) {
					suffixMinSeq = s
				}
			}

			for i, entry := range stateBatch {
				if ctx.Err() != nil {
					break
				}
				b.checkpoints.markDirty(token, entry.update)
				evt := &leapmuxv1.WorkerPrivateEvent{
					Rev:            entry.rev,
					AckedClientSeq: frameAcks[i],
					Payload:        &leapmuxv1.WorkerPrivateEvent_StateUpdate{StateUpdate: entry.update},
				}
				if err := sendFn(ctx, evt); err != nil && ctx.Err() == nil {
					return err
				}
			}
			for _, cmd := range cmdBatch {
				if ctx.Err() != nil {
					break
				}
				evt := &leapmuxv1.WorkerPrivateEvent{
					Rev:            curRev,
					AckedClientSeq: curAck,
					Payload:        &leapmuxv1.WorkerPrivateEvent_Command{Command: cmd},
				}
				if err := sendFn(ctx, evt); err != nil && ctx.Err() == nil {
					return err
				}
			}
		}
	}
	if errors.Is(context.Cause(ctx), errPrivateEventOverflow) {
		return errPrivateEventOverflow
	}
	return nil
}
