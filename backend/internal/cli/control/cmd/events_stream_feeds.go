package cmd

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/streamevents"
	"github.com/leapmux/leapmux/internal/semanticevents"
)

func filterSelectsFamily(f kindFilter, family string) bool {
	if f.selected == nil {
		return true
	}
	for _, k := range eventKinds {
		if kindFamily(k.name) == family && f.selected[k.name] {
			return true
		}
	}
	return false
}

// workerNeeds says which state of a Worker the selected kinds come from.
type workerNeeds struct {
	agentState, controls, terminals, tabRenamed, tabStatus, notifications, workspaceTitles, automations bool
}

func workerFilterRequirements(f kindFilter) workerNeeds {
	return workerNeeds{
		agentState: f.selects(kindAgentActivity) ||
			f.selects(kindAgentStatus) ||
			f.selects(kindAgentTurnEnd) ||
			f.selects(kindAgentTodos) ||
			f.selects(kindAgentBackgroundTasks) ||
			f.selects(kindAgentGoal) ||
			f.selects(kindAgentQueue),
		controls:        f.selects(kindAgentRequest) || f.selects(kindAgentRequestEnded),
		terminals:       filterSelectsFamily(f, "terminal"),
		tabRenamed:      f.selects(kindTabRenamed),
		tabStatus:       f.selects(kindTabStatus),
		notifications:   f.selects(kindNotificationCreated) || f.selects(kindNotificationCleared),
		workspaceTitles: f.selects(kindWorkspaceRenamed),
		automations:     filterSelectsFamily(f, "automation"),
	}
}

// privateDomainsForFilter returns the narrowest WorkerStateDomain set for f
// that will not cause upfront PermissionDenied on a single-scope token. When f
// is unfiltered or spans multiple independent read scopes (such as both agents
// and terminals, tab.renamed across tab types, or workspace.renamed or a kind of the
// Automations with a kind of a tab), it returns nil so the Worker streams every domain permitted by the
// caller's credential.
func privateDomainsForFilter(f kindFilter) []leapmuxv1.WorkerStateDomain {
	if f.all() {
		return nil
	}
	needs := workerFilterRequirements(f)
	wantAgent := needs.agentState || needs.controls
	if needs.tabRenamed || (wantAgent && needs.terminals) {
		return nil
	}
	if needs.automations {
		if wantAgent || needs.terminals || needs.tabStatus || needs.notifications || needs.workspaceTitles {
			return nil
		}
		return []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AUTOMATIONS}
	}
	if needs.workspaceTitles {
		if wantAgent || needs.terminals || needs.tabStatus || needs.notifications {
			return nil
		}
		return []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ACCOUNT_STORE}
	}
	var domains []leapmuxv1.WorkerStateDomain
	if needs.agentState {
		domains = append(domains, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	}
	if needs.controls {
		domains = append(domains, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
	}
	if needs.terminals {
		domains = append(domains, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS)
	}
	if needs.tabStatus {
		domains = append(domains, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_STATUSES)
	}
	if needs.notifications {
		domains = append(domains, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_NOTIFICATIONS)
	}
	return domains
}

func (s *eventStream) privateStreamFilter() streamevents.PrivateStreamFilter {
	var filter streamevents.PrivateStreamFilter
	if s.printer != nil {
		filter.Domains = privateDomainsForFilter(s.printer.filter)
	}
	if s.tabID != "" {
		if tab, ok := s.tabs[s.tabID]; ok {
			switch tab.Type {
			case leapmuxv1.TabType_TAB_TYPE_AGENT:
				filter.AgentIDs = []string{tab.ID}
			case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
				filter.TerminalIDs = []string{tab.ID}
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
				leapmuxv1.TabType_TAB_TYPE_SEARCH,
				leapmuxv1.TabType_TAB_TYPE_COMPUTER:
			}
		}
	}
	return filter
}

// takeWorkers keeps which Workers are online.
func (s *eventStream) takeWorkers(delta *leapmuxv1.WorkersDelta) {
	if delta == nil {
		return
	}
	s.onlineWorkers, s.knownWorkers = nil, nil
	for _, worker := range delta.GetWorkers() {
		s.knownWorkers = append(s.knownWorkers, worker.GetId())
		if worker.GetOnline() {
			s.onlineWorkers = append(s.onlineWorkers, worker.GetId())
		}
	}
	slices.Sort(s.onlineWorkers)
	maps.DeleteFunc(s.titlelessWorkers, func(id string, _ bool) bool { return !slices.Contains(s.onlineWorkers, id) })
}

// chooseTitleWorker returns the Worker whose stream says that a title changed. Every Worker has
// all titles, so the stream follows only one, and keeps it as long as it can. It prefers a Worker
// of hosted, which holds the Workers with a tab of the scope, because their streams run anyway.
func (s *eventStream) chooseTitleWorker(hosted []string) string {
	if s.readTitles == nil || s.tabID != "" || !s.printer.filter.selects(kindWorkspaceRenamed) {
		return ""
	}
	if s.ownWorkerID != "" {
		return s.ownWorkerID
	}
	online := slices.DeleteFunc(slices.Clone(s.onlineWorkers), func(id string) bool { return s.refusedWorkers[id] })
	// A Worker that waits for its copy hears of no rename. When every one waits, the stream stays
	// with its present one, and hears when that one is ready.
	if able := slices.DeleteFunc(slices.Clone(online), func(id string) bool { return s.titlelessWorkers[id] }); len(able) > 0 {
		online = able
	}
	if slices.Contains(online, s.titleWorkerID) {
		return s.titleWorkerID
	}
	for _, id := range hosted {
		if slices.Contains(online, id) {
			return id
		}
	}
	if len(online) > 0 {
		return online[0]
	}
	// The Hub can report a Worker online later than its stream begins.
	if len(hosted) > 0 && !slices.Contains(hosted, s.titleWorkerID) {
		return hosted[0]
	}
	return s.titleWorkerID
}

// syncFeeds gives each Worker that hosts a tab of the scope one
// WatchWorkerPrivateEvents stream when the selected kinds need it, and the
// Worker that gives the titles also. With a selected kind of the Automations, it
// gives one to every online Worker, because an Automation needs no tab. It stops
// feeds for Workers that no longer need one.
func (s *eventStream) syncFeeds() error {
	if s.printer == nil || s.workerSource == nil {
		return nil
	}
	needs := workerFilterRequirements(s.printer.filter)
	wantAgents := needs.agentState || needs.controls
	wantAnyTab := needs.tabRenamed || needs.tabStatus || needs.notifications

	type workerTabs struct {
		hasAgent    bool
		hasTerminal bool
	}
	hosted := map[string]*workerTabs{}
	for _, tab := range s.tabs {
		if tab.WorkerID == "" {
			continue
		}
		info := hosted[tab.WorkerID]
		if info == nil {
			info = &workerTabs{}
			hosted[tab.WorkerID] = info
		}
		switch tab.Type {
		case leapmuxv1.TabType_TAB_TYPE_AGENT:
			info.hasAgent = true
		case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
			info.hasTerminal = true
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
			leapmuxv1.TabType_TAB_TYPE_SEARCH,
			leapmuxv1.TabType_TAB_TYPE_COMPUTER:
		}
	}
	hostIDs := slices.Sorted(maps.Keys(hosted))
	s.titleWorkerID = s.chooseTitleWorker(hostIDs)
	// Without --kind, a stream for each Worker of the account would be a surprise.
	wantAutomations := needs.automations && !s.printer.filter.all() && s.tabID == ""
	needFor := func(workerID string) bool {
		// A Worker that goes offline keeps its feed, which reports the gap and tries again.
		if workerID == s.titleWorkerID || wantAutomations && (slices.Contains(s.onlineWorkers, workerID) || s.feeds[workerID] != nil && slices.Contains(s.knownWorkers, workerID)) {
			return true
		}
		info := hosted[workerID]
		return info != nil && (wantAnyTab || (wantAgents && info.hasAgent) || (needs.terminals && info.hasTerminal))
	}
	if s.titleWorkerID != "" && hosted[s.titleWorkerID] == nil {
		hostIDs = append(hostIDs, s.titleWorkerID)
	}
	if wantAutomations {
		for _, workerID := range s.knownWorkers {
			if !slices.Contains(hostIDs, workerID) {
				hostIDs = append(hostIDs, workerID)
			}
		}
	}

	for workerID, fs := range s.feeds {
		if !needFor(workerID) {
			s.stopWorkerFeed(fs)
			delete(s.feeds, workerID)
		}
	}
	for _, workerID := range hostIDs {
		if !needFor(workerID) {
			continue
		}
		if fs := s.feeds[workerID]; fs != nil && fs.feed != nil {
			continue
		}
		fs := &feedState{workerID: workerID}
		s.feeds[workerID] = fs
		s.startWorkerFeed(fs)
	}
	// The Worker that gives the titles from now on can have a newer one already.
	if fs := s.feeds[s.titleWorkerID]; fs != nil && fs.accountStore != nil {
		return s.onAccountStoreLevel(fs, false)
	}
	return nil
}

// startWorkerFeed starts the single WatchWorkerPrivateEvents stream for one Worker.
func (s *eventStream) startWorkerFeed(fs *feedState) {
	ctx, cancel := context.WithCancel(s.ctx)
	src := s.workerSource(fs.workerID)
	src.filter = s.privateStreamFilter()
	feed := newWorkerFeed(fs.workerID, src, s.feedOut)
	feed.noReconnect = s.noReconnect
	fs.feed = feed
	fs.watchCancel = cancel
	fs.health = sourceHealth{}
	fs.started = s.now()
	// A feed that starts after stream.ready cannot hold it back.
	fs.settled = s.ready
	fs.refused = false
	fs.bootstrapping = true
	fs.bootstrapUpdates = nil
	feed.start(ctx, s.wg)
}

func (s *eventStream) stopWorkerFeed(fs *feedState) {
	if fs.watchCancel != nil {
		fs.watchCancel()
	}
	fs.feed = nil
	fs.watchCancel = nil
	fs.health = sourceHealth{}
	fs.settled = true
	fs.refused = false
	fs.bootstrapping = false
	fs.bootstrapUpdates = nil
	fs.unscopedAgents = nil
	fs.unscopedControls = nil
	fs.unscopedTerminals = nil
	fs.unscopedTabStatuses = nil
	fs.unscopedPayloads = nil
}

// workerTabIDs lists the sorted tab IDs in scope hosted by workerID.
func (s *eventStream) workerTabIDs(workerID string) []string {
	var ids []string
	for id, tab := range s.tabs {
		if tab.WorkerID == workerID {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (s *eventStream) onFeed(out feedOutput) error {
	workerID := out.workerID
	if workerID == "" && out.feed != nil {
		workerID = out.feed.workerID
	}
	fs := s.feeds[workerID]
	if out.feed != nil && (fs == nil || fs.feed != out.feed) {
		// Output of a feed that the stream already stopped.
		return nil
	}
	if fs == nil {
		return nil
	}
	if out.session != 0 && out.kind != feedSessionStarted && out.session < fs.session {
		// Late item of a session that already ended.
		return nil
	}
	switch out.kind {
	case feedSessionStarted:
		fs.session = out.session
		fs.bootstrapping = true
		fs.bootstrapUpdates = nil
		return nil
	case feedEvent:
		return s.onWorkerPrivateEvent(fs, out.event)
	case feedBootstrapComplete:
		return s.onBootstrapComplete(fs, out.boot)
	case feedDown:
		return s.feedDown(fs, out.err, out.retrying)
	case feedRefused:
		return s.feedRefused(fs, out.err)
	}
	return nil
}

// workerEvent is a stream event about the Worker of fs.
func workerEvent(fs *feedState) streamEvent {
	workerID := fs.workerID
	if workerID == "" && fs.feed != nil {
		workerID = fs.feed.workerID
	}
	return streamEvent{Source: "worker", WorkerID: workerID}
}

// feedDown reports that a Worker's stream cannot deliver now. When retrying is
// true, the feed retries by itself and one stream.unavailable states the
// outage. When retrying is false (for example under --reconnect=false), the
// feed stopped and stream.unavailable reports that it will not try again.
func (s *eventStream) feedDown(fs *feedState, err error, retrying bool) error {
	fs.settled = true
	fs.health.live = false
	if !retrying {
		fs.refused = true
	}
	if fs.health.down && retrying {
		return s.maybeReady()
	}
	// A stream that never delivered lost everything since it started.
	if !fs.health.down {
		fs.health.down, fs.health.since = true, fs.started
		if fs.health.everLive {
			fs.health.since = s.now()
		}
	}
	if err := s.emit(unavailableEvent(workerEvent(fs), err, retrying)); err != nil {
		return err
	}
	return s.maybeReady()
}

// feedRefused reports that a Worker refused the stream permanently. Its tabs
// stay in the scope, without the events of the Worker.
func (s *eventStream) feedRefused(fs *feedState, err error) error {
	fs.settled, fs.refused = true, true
	fs.health.live = false
	fs.bootstrapping = false
	fs.bootstrapUpdates = nil
	if err := s.emit(unavailableEvent(workerEvent(fs), err, false)); err != nil {
		return err
	}
	s.refusedWorkers[fs.workerID] = true
	if fs.workerID == s.titleWorkerID {
		if err := s.syncFeeds(); err != nil {
			return err
		}
	}
	return s.maybeReady()
}

func (s *eventStream) onWorkerPrivateEvent(fs *feedState, evt *leapmuxv1.WorkerPrivateEvent) error {
	if evt == nil {
		return nil
	}
	switch payload := evt.GetPayload().(type) {
	case *leapmuxv1.WorkerPrivateEvent_StateUpdate:
		update := payload.StateUpdate
		if update == nil {
			return nil
		}
		if boot := update.GetBootstrapComplete(); boot != nil {
			return s.onBootstrapComplete(fs, boot)
		}
		if fs.bootstrapping {
			fs.bootstrapUpdates = append(fs.bootstrapUpdates, update)
			return nil
		}
		return s.applyStateUpdate(fs, update, false, false)
	case *leapmuxv1.WorkerPrivateEvent_Command:
		return s.onLiveCommand(fs, payload.Command)
	default:
		return nil
	}
}

// onBootstrapComplete finalizes a session's initial snapshot. If the Worker was
// down, it prints stream.gap first, then applies every buffered state update
// (reconciling status/activity changes when the feed had bootstrapped before)
// and clears tracked controls or tab statuses that vanished during the gap.
func (s *eventStream) onBootstrapComplete(fs *feedState, _ *leapmuxv1.WorkerBootstrapComplete) error {
	wasDown, since := fs.health.down, fs.health.since
	reconcile := fs.everBootstrapped
	updates := fs.bootstrapUpdates
	fs.bootstrapUpdates = nil
	fs.bootstrapping = false
	fs.everBootstrapped = true
	fs.health = sourceHealth{live: true, everLive: true}
	fs.settled = true

	if wasDown {
		if err := s.emit(gapEvent(workerEvent(fs), s.now(), since, lostKinds(sourceWorker, false), s.workerTabIDs(fs.workerID))); err != nil {
			return err
		}
	}

	seenAgents := make(map[string]bool)
	seenTerminals := make(map[string]bool)
	var seenControls map[string]bool
	var seenTabStatuses map[string]bool
	if reconcile {
		seenControls = make(map[string]bool)
		seenTabStatuses = make(map[string]bool)
	}
	for _, u := range updates {
		switch v := u.GetUpdate().(type) {
		case *leapmuxv1.WorkerStateUpdate_AgentState:
			if id := v.AgentState.GetAgentId(); id != "" {
				seenAgents[id] = true
			}
		case *leapmuxv1.WorkerStateUpdate_TerminalState:
			if id := v.TerminalState.GetTerminalId(); id != "" {
				seenTerminals[id] = true
			}
		case *leapmuxv1.WorkerStateUpdate_AgentControls:
			if reconcile {
				if id := v.AgentControls.GetAgentId(); id != "" {
					seenControls[id] = true
				}
			}
		case *leapmuxv1.WorkerStateUpdate_TabStatusChanged:
			if reconcile {
				if id := v.TabStatusChanged.GetTabId(); id != "" {
					seenTabStatuses[id] = true
				}
			}
		}
	}

	for _, u := range updates {
		if err := s.applyStateUpdate(fs, u, true, reconcile); err != nil {
			return err
		}
	}

	// Report any Hub-listed agent or terminal tab on this Worker that did not
	// appear in the Worker's bootstrap snapshot (missing or forbidden), scoped
	// to the domains this stream actually subscribed to.
	subscribedDomains := privateDomainsForFilter(s.printer.filter)
	checkAgents := len(subscribedDomains) == 0 || slices.Contains(subscribedDomains, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	checkTerminals := len(subscribedDomains) == 0 || slices.Contains(subscribedDomains, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS)
	for _, id := range slices.Sorted(maps.Keys(s.tabs)) {
		tab := s.tabs[id]
		if tab.WorkerID != fs.workerID {
			continue
		}
		var present bool
		var noun string
		switch tab.Type {
		case leapmuxv1.TabType_TAB_TYPE_AGENT:
			if !checkAgents {
				continue
			}
			present, noun = seenAgents[id], "agent"
		case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
			if !checkTerminals {
				continue
			}
			present, noun = seenTerminals[id], "terminal"
		default:
			continue
		}
		if present {
			delete(fs.unavailableTabs, id)
			continue
		}
		if fs.unavailableTabs[id] {
			continue
		}
		if fs.unavailableTabs == nil {
			fs.unavailableTabs = make(map[string]bool)
		}
		fs.unavailableTabs[id] = true
		ev := tabStreamEvent(kindStreamUnavailable, tab)
		ev.Source = "worker"
		if err := s.emit(unavailableEvent(ev, cli.Newf(cli.CodeNotFound, "the Worker holds no %s %s", noun, tab.ID), false)); err != nil {
			return err
		}
	}

	if reconcile {
		// The Worker omits empty control lists and cleared tab statuses from the
		// bootstrap snapshot, so clear any previously tracked entries for tabs
		// on this Worker that did not reappear.
		for id, tab := range s.tabs {
			if tab.WorkerID != fs.workerID {
				continue
			}
			if tab.Type == leapmuxv1.TabType_TAB_TYPE_AGENT && !seenControls[id] {
				if track := s.agents[id]; track != nil && len(track.requests) > 0 {
					clear(track.requests)
				}
			}
			if !seenTabStatuses[id] {
				if prev, ok := s.tabStatuses[id]; ok && !prev.cleared {
					s.tabStatuses[id] = tabStatusState{cleared: true}
				}
			}
		}
	}

	return s.maybeReady()
}

func (s *eventStream) applyStateUpdate(fs *feedState, u *leapmuxv1.WorkerStateUpdate, bootstrap, reconcile bool) error {
	if u == nil {
		return nil
	}
	switch v := u.GetUpdate().(type) {
	case *leapmuxv1.WorkerStateUpdate_BootstrapComplete:
		return nil
	case *leapmuxv1.WorkerStateUpdate_AgentState:
		if id := v.AgentState.GetAgentId(); id != "" {
			delete(fs.unavailableTabs, id)
		}
		return s.onAgentStateLevel(fs, v.AgentState, bootstrap, reconcile)
	case *leapmuxv1.WorkerStateUpdate_AgentRemoved:
		s.onAgentRemoved(fs, v.AgentRemoved)
		return nil
	case *leapmuxv1.WorkerStateUpdate_AgentControls:
		return s.onAgentControls(fs, v.AgentControls, bootstrap)
	case *leapmuxv1.WorkerStateUpdate_AgentInputQueueRevision:
		return s.onAgentInputQueueRevision(fs, v.AgentInputQueueRevision, bootstrap)
	case *leapmuxv1.WorkerStateUpdate_TerminalState:
		if id := v.TerminalState.GetTerminalId(); id != "" {
			delete(fs.unavailableTabs, id)
		}
		return s.onTerminalStateLevel(fs, v.TerminalState, bootstrap)
	case *leapmuxv1.WorkerStateUpdate_TerminalRemoved:
		s.onTerminalRemoved(fs, v.TerminalRemoved)
		return nil
	case *leapmuxv1.WorkerStateUpdate_TabStatusChanged:
		return s.onTabStatusChanged(fs, v.TabStatusChanged, bootstrap)
	case *leapmuxv1.WorkerStateUpdate_TabPayloadRegistered:
		return s.onTabPayloadRegistered(fs, v.TabPayloadRegistered, bootstrap)
	case *leapmuxv1.WorkerStateUpdate_TabPayloadRevoked:
		s.onTabPayloadRevoked(fs, v.TabPayloadRevoked)
		return nil
	case *leapmuxv1.WorkerStateUpdate_UserNotificationCleared:
		if bootstrap {
			return nil
		}
		return s.onUserNotificationCleared(fs.workerID, v.UserNotificationCleared)
	case *leapmuxv1.WorkerStateUpdate_AccountStore:
		fs.accountStore = v.AccountStore
		return s.onAccountStoreLevel(fs, reconcile)
	case *leapmuxv1.WorkerStateUpdate_Automation:
		if fs.automations == nil {
			fs.automations = map[string]*leapmuxv1.Automation{}
		}
		fs.automations[v.Automation.GetAutomationId()] = v.Automation
		return nil
	case *leapmuxv1.WorkerStateUpdate_AutomationRemoved:
		delete(fs.automations, v.AutomationRemoved.GetAutomationId())
		return nil
	case *leapmuxv1.WorkerStateUpdate_WorkerIdentity,
		*leapmuxv1.WorkerStateUpdate_TabAttention,
		*leapmuxv1.WorkerStateUpdate_GitRepo,
		*leapmuxv1.WorkerStateUpdate_ReviewChanged,
		*leapmuxv1.WorkerStateUpdate_SideChatChanged,
		*leapmuxv1.WorkerStateUpdate_TabTunnelsChanged,
		*leapmuxv1.WorkerStateUpdate_SshHostsChanged,
		*leapmuxv1.WorkerStateUpdate_TabCloseFinished,
		*leapmuxv1.WorkerStateUpdate_ArtifactRevisionSubscriptionReady,
		*leapmuxv1.WorkerStateUpdate_AutomationRunsChanged:
		// No CLI event kind in eventKinds maps from these state domains.
		return nil
	default:
		return nil
	}
}

// onAccountStoreLevel reads the titles again when the Worker that gives them has a newer one. The
// stream leaves a Worker that waits for a copy, when another one is online.
func (s *eventStream) onAccountStoreLevel(fs *feedState, reconciled bool) error {
	level := fs.accountStore
	if level.GetStatus() != leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY {
		if s.titlelessWorkers == nil {
			s.titlelessWorkers = map[string]bool{}
		}
		s.titlelessWorkers[fs.workerID] = true
		if fs.workerID == s.titleWorkerID && s.chooseTitleWorker(s.hostWorkerIDs()) != fs.workerID {
			return s.syncFeeds()
		}
		return nil
	}
	delete(s.titlelessWorkers, fs.workerID)
	if fs.workerID != s.titleWorkerID {
		return nil
	}
	if level.GetWorkspacePosition() > s.titles.position {
		s.refreshTitles(fs.workerID)
	}
	s.awaitTitles(level.GetWorkspacePosition())
	return s.applyTitles(reconciled)
}

// hostWorkerIDs returns the Workers with a tab of the scope.
func (s *eventStream) hostWorkerIDs() []string {
	ids := map[string]bool{}
	for _, tab := range s.tabs {
		if tab.WorkerID != "" {
			ids[tab.WorkerID] = true
		}
	}
	return slices.Sorted(maps.Keys(ids))
}

func (s *eventStream) onLiveCommand(fs *feedState, cmd *leapmuxv1.WorkerLiveCommand) error {
	if cmd == nil {
		return nil
	}
	switch c := cmd.GetCommand().(type) {
	case *leapmuxv1.WorkerLiveCommand_UserNotification:
		return s.onUserNotification(fs.workerID, c.UserNotification)
	case *leapmuxv1.WorkerLiveCommand_AgentTurnEnd:
		tab, ok := s.tabs[c.AgentTurnEnd.GetAgentId()]
		if !ok || tab.Type != leapmuxv1.TabType_TAB_TYPE_AGENT || tab.WorkerID != fs.workerID {
			return nil
		}
		return s.emit(agentTurnEndEvent(tab))
	case *leapmuxv1.WorkerLiveCommand_TerminalSignal:
		return s.onTerminalSignal(fs, c.TerminalSignal)
	case *leapmuxv1.WorkerLiveCommand_AutomationNotice:
		return s.onAutomationNotice(fs, c.AutomationNotice)
	case *leapmuxv1.WorkerLiveCommand_QuakePanelCommand,
		*leapmuxv1.WorkerLiveCommand_TabRevealCommand,
		*leapmuxv1.WorkerLiveCommand_ArtifactRevisionsChanged,
		*leapmuxv1.WorkerLiveCommand_AgentInputReplyChanged:
		// No CLI event kind in eventKinds maps from these live commands.
		return nil
	default:
		return nil
	}
}

func (s *eventStream) agentTrack(id string) *agentTrack {
	track := s.agents[id]
	if track == nil {
		track = &agentTrack{requests: map[string]trackedControlRequest{}}
		s.agents[id] = track
	}
	return track
}

func (s *eventStream) terminalTrack(id string) *terminalTrack {
	track := s.terminals[id]
	if track == nil {
		track = &terminalTrack{}
		s.terminals[id] = track
	}
	return track
}

func agentGoalStateOf(snap *leapmuxv1.AgentGoalSnapshot) agentGoalState {
	if snap == nil || snap.GetGoal() == nil {
		return agentGoalState{}
	}
	g := snap.GetGoal()
	obj := strings.TrimSpace(g.GetObjective())
	if obj == "" {
		return agentGoalState{}
	}
	return agentGoalState{objective: obj, status: g.GetStatus()}
}

func (s *eventStream) onAgentStateLevel(fs *feedState, level *leapmuxv1.AgentStateLevel, bootstrap, reconcile bool) error {
	if level == nil {
		return nil
	}
	id := level.GetAgentId()
	if id == "" {
		return nil
	}
	tab, ok := s.tabs[id]
	if !ok {
		if fs != nil {
			if fs.unscopedAgents == nil {
				fs.unscopedAgents = map[string]*leapmuxv1.AgentStateLevel{}
			}
			fs.unscopedAgents[id] = level
		}
		return nil
	}
	if tab.Type != leapmuxv1.TabType_TAB_TYPE_AGENT || tab.WorkerID != fs.workerID {
		return nil
	}
	track := s.agentTrack(tab.ID)
	var events []streamEvent

	// 1. Agent process status.
	if status := level.GetStatus(); status != leapmuxv1.AgentStatus_AGENT_STATUS_UNSPECIFIED {
		known := track.status != leapmuxv1.AgentStatus_AGENT_STATUS_UNSPECIFIED
		if bootstrap {
			if (!known && track.announceStatus) || (known && reconcile && status != track.status) {
				ev := agentStatusEvent(tab, status, level.GetStartupError())
				ev.Reconciled = known
				events = append(events, ev)
			}
			if !known || reconcile {
				track.status = status
			}
			track.announceStatus = false
		} else if status != track.status {
			track.status = status
			track.announceStatus = false
			events = append(events, agentStatusEvent(tab, status, level.GetStartupError()))
		}
	}

	// 2. Published activity state and settle tool-call counts.
	if state := level.GetPublishedActivityState(); state != leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_UNSPECIFIED {
		known := track.activity != leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_UNSPECIFIED
		if bootstrap {
			if (!known && track.announceActivity) || (known && reconcile && state != track.activity) {
				ev := agentActivityEvent(tab, state, nil)
				ev.Reconciled = known
				events = append(events, ev)
			}
			if !known || reconcile {
				track.activity = state
			}
			track.settleSeq = level.GetSettleSeq()
			track.announceActivity = false
		} else {
			settledNow := level.GetSettleSeq() > track.settleSeq
			if state != track.activity || settledNow {
				var toolCalls *int32
				if state != leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING && level.LastSettleToolUses != nil {
					if settledNow || (track.settleSeq == 0 && level.GetSettleSeq() == 0 && state != track.activity) {
						n := level.GetLastSettleToolUses()
						toolCalls = &n
					}
				}
				track.activity = state
				if seq := level.GetSettleSeq(); seq > track.settleSeq {
					track.settleSeq = seq
				}
				track.announceActivity = false
				events = append(events, agentActivityEvent(tab, state, toolCalls))
			}
		}
	}

	// 3. Tab title (tab.renamed). Empty titles are ignored because RenameAgent
	// never clears a title to empty and partial fixtures may omit title.
	if title := level.GetTitle(); title != "" {
		if bootstrap {
			track.title = title
			track.titled = true
		} else {
			if track.titled && title != track.title {
				ev := tabStreamEvent(kindTabRenamed, tab)
				ev.Title = title
				ev.Summary = fmt.Sprintf("renamed to %q", title)
				events = append(events, ev)
			}
			track.title = title
			track.titled = true
		}
	}

	// 4. Standing goal (agent.goal).
	nextGoal := agentGoalStateOf(level.GetGoal())
	if bootstrap {
		track.goal = nextGoal
		track.goalKnown = true
	} else if !track.goalKnown {
		track.goal = nextGoal
		track.goalKnown = true
		if nextGoal.objective != "" {
			events = append(events, agentGoalEvent(tab, nextGoal))
		}
	} else if nextGoal != track.goal {
		track.goal = nextGoal
		events = append(events, agentGoalEvent(tab, nextGoal))
	}

	// 5. Todo summary counts (agent.todos).
	nextTodos := todoCountsState{
		total:      level.GetTodoTotal(),
		completed:  level.GetTodoCompleted(),
		inProgress: level.GetTodoInProgress(),
		current:    level.GetTodoCurrent(),
	}
	if bootstrap {
		track.todos = nextTodos
		track.todosKnown = true
	} else if !track.todosKnown {
		track.todos = nextTodos
		track.todosKnown = true
		if nextTodos != (todoCountsState{}) {
			events = append(events, agentTodoEvent(tab, &leapmuxv1.SemanticAgentTodos{
				Total:      nextTodos.total,
				Completed:  nextTodos.completed,
				InProgress: nextTodos.inProgress,
				Current:    nextTodos.current,
			}))
		}
	} else if nextTodos != track.todos {
		track.todos = nextTodos
		events = append(events, agentTodoEvent(tab, &leapmuxv1.SemanticAgentTodos{
			Total:      nextTodos.total,
			Completed:  nextTodos.completed,
			InProgress: nextTodos.inProgress,
			Current:    nextTodos.current,
		}))
	}

	// 6. Background task summary counts (agent.background_tasks).
	nextTasks := bgTaskCountsState{total: level.GetBgTaskTotal(), active: level.GetBgTaskActive()}
	if bootstrap {
		track.tasks = nextTasks
		track.tasksKnown = true
	} else if !track.tasksKnown {
		track.tasks = nextTasks
		track.tasksKnown = true
		if nextTasks.total > 0 || nextTasks.active > 0 {
			events = append(events, agentBackgroundTaskEvent(tab, &leapmuxv1.SemanticAgentBackgroundTasks{
				Total:  nextTasks.total,
				Active: nextTasks.active,
			}))
		}
	} else if nextTasks != track.tasks {
		track.tasks = nextTasks
		events = append(events, agentBackgroundTaskEvent(tab, &leapmuxv1.SemanticAgentBackgroundTasks{
			Total:  nextTasks.total,
			Active: nextTasks.active,
		}))
	}

	return s.emitAll(events)
}

func (s *eventStream) onAgentRemoved(fs *feedState, removed *leapmuxv1.AgentStateRemoved) {
	if removed == nil {
		return
	}
	id := removed.GetAgentId()
	delete(s.agents, id)
	if fs != nil {
		delete(fs.unscopedAgents, id)
		delete(fs.unscopedControls, id)
	}
}

func endedControlResponseState(last leapmuxv1.ControlResponseState) leapmuxv1.ControlResponseState {
	switch last {
	case leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED,
		leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING:
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED
	case leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN:
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN
	default:
		return leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED
	}
}

func (s *eventStream) onAgentControls(fs *feedState, controls *leapmuxv1.AgentControlsState, bootstrap bool) error {
	if controls == nil {
		return nil
	}
	id := controls.GetAgentId()
	if id == "" {
		return nil
	}
	tab, ok := s.tabs[id]
	if !ok {
		if fs != nil {
			if fs.unscopedControls == nil {
				fs.unscopedControls = map[string]*leapmuxv1.AgentControlsState{}
			}
			fs.unscopedControls[id] = controls
		}
		return nil
	}
	if tab.Type != leapmuxv1.TabType_TAB_TYPE_AGENT || tab.WorkerID != fs.workerID {
		return nil
	}
	track := s.agentTrack(tab.ID)
	next := make(map[string]trackedControlRequest, len(controls.GetRequests()))
	if bootstrap {
		for _, req := range controls.GetRequests() {
			handle := req.GetClaimToken()
			if handle == "" {
				continue
			}
			state := req.GetResponseState()
			if state == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED ||
				state == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED {
				continue
			}
			next[handle] = trackedControlRequest{
				requestID:     req.GetRequestId(),
				responseState: state,
				announced:     state == leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY,
			}
		}
		track.requests = next
		return nil
	}

	var events []streamEvent
	handled := make(map[string]bool, len(controls.GetRequests()))
	for _, req := range controls.GetRequests() {
		handle := req.GetClaimToken()
		if handle == "" {
			continue
		}
		handled[handle] = true
		state := req.GetResponseState()
		prev, existed := track.requests[handle]
		switch state {
		case leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY:
			if !existed || !prev.announced {
				events = append(events, agentRequestEvent(tab, req))
			}
			next[handle] = trackedControlRequest{
				requestID:     req.GetRequestId(),
				responseState: state,
				announced:     true,
			}
		case leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED,
			leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED:
			ev := agentRequestEndedEvent(tab, req.GetRequestId(), handle, state)
			ev.Request = handle
			events = append(events, ev)
		default:
			// PENDING, UNCERTAIN, DELIVERED, or UNSPECIFIED: answer is in
			// delivery or awaiting recording; keep tracking without emitting
			// agent.request.
			next[handle] = trackedControlRequest{
				requestID:     req.GetRequestId(),
				responseState: state,
				announced:     existed && prev.announced,
			}
		}
	}

	var removed []string
	for handle := range track.requests {
		if !handled[handle] {
			removed = append(removed, handle)
		}
	}
	slices.Sort(removed)
	for _, handle := range removed {
		prev := track.requests[handle]
		ev := agentRequestEndedEvent(tab, prev.requestID, handle, endedControlResponseState(prev.responseState))
		ev.Request = handle
		events = append(events, ev)
	}
	track.requests = next
	return s.emitAll(events)
}

func (s *eventStream) onAgentInputQueueRevision(fs *feedState, level *leapmuxv1.AgentInputQueueRevisionLevel, bootstrap bool) error {
	if level == nil {
		return nil
	}
	tab, ok := s.tabs[level.GetAgentId()]
	if !ok || tab.Type != leapmuxv1.TabType_TAB_TYPE_AGENT || tab.WorkerID != fs.workerID {
		return nil
	}
	track := s.agentTrack(tab.ID)
	rev := level.GetRevision()
	if bootstrap {
		track.queueRevision = rev
		track.queueRevisionKnown = true
		return nil
	}
	if track.queueRevisionKnown && track.queueRevision == rev {
		return nil
	}
	track.queueRevision = rev
	track.queueRevisionKnown = true
	ev := tabStreamEvent(kindAgentQueue, tab)
	ev.QueueRevision = &rev
	ev.Summary = fmt.Sprintf("queue revision %d", rev)
	return s.emit(ev)
}

func terminalProgressStateOf(p *leapmuxv1.TerminalProgress) terminalProgressState {
	if p == nil || p.GetState() == leapmuxv1.TerminalProgress_STATE_UNSPECIFIED {
		return terminalProgressState{}
	}
	return terminalProgressState{state: p.GetState(), percent: p.GetPercent()}
}

func (s *eventStream) onTerminalStateLevel(fs *feedState, level *leapmuxv1.TerminalStateLevel, bootstrap bool) error {
	if level == nil {
		return nil
	}
	id := level.GetTerminalId()
	if id == "" {
		return nil
	}
	tab, ok := s.tabs[id]
	if !ok {
		if fs != nil {
			if fs.unscopedTerminals == nil {
				fs.unscopedTerminals = map[string]*leapmuxv1.TerminalStateLevel{}
			}
			fs.unscopedTerminals[id] = level
		}
		return nil
	}
	if tab.Type != leapmuxv1.TabType_TAB_TYPE_TERMINAL || tab.WorkerID != fs.workerID {
		return nil
	}
	track := s.terminalTrack(tab.ID)
	var events []streamEvent

	// 1. Terminal lifecycle status or shell exit.
	if status := level.GetStatus(); status != leapmuxv1.TerminalStatus_TERMINAL_STATUS_UNSPECIFIED {
		shellID := level.GetShellInstanceId()
		if bootstrap {
			track.status = status
			track.statusKnown = true
			track.shellInstanceID = shellID
		} else {
			newShellExit := status == leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED &&
				shellID != "" && track.shellInstanceID != "" && shellID != track.shellInstanceID
			if status != track.status || newShellExit {
				var fact *leapmuxv1.SemanticTabFact
				if status == leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED {
					closed := &leapmuxv1.TerminalClosed{}
					if level.ExitCode != nil {
						code := level.GetExitCode()
						closed.ExitCode = &code
					}
					fact = semanticevents.TerminalFact(semanticevents.TerminalFactInput{Exit: closed})
				} else {
					fact = semanticevents.TerminalFact(semanticevents.TerminalFactInput{
						Status: &semanticevents.TerminalStatusFact{
							Status:       status,
							StartupError: level.GetStartupError(),
						},
					})
				}
				if ev, ok := terminalFactEvent(fact, tab); ok {
					events = append(events, ev)
				}
				track.status = status
				track.statusKnown = true
			}
			if shellID != "" {
				track.shellInstanceID = shellID
			}
		}
	}

	// 2. User-facing tab title (tab.renamed).
	if title := level.GetTitle(); title != "" {
		if bootstrap {
			track.tabTitle = title
			track.tabTitleKnown = true
		} else {
			if track.tabTitleKnown && title != track.tabTitle {
				ev := tabStreamEvent(kindTabRenamed, tab)
				ev.Title = title
				ev.Summary = fmt.Sprintf("renamed to %q", title)
				events = append(events, ev)
			}
			track.tabTitle = title
			track.tabTitleKnown = true
		}
	}

	// 3. Program-set PTY title (terminal.title).
	ptyTitle := level.GetPtyTitle()
	if bootstrap {
		track.ptyTitle = ptyTitle
		track.ptyTitleKnown = true
	} else if !track.ptyTitleKnown {
		track.ptyTitle = ptyTitle
		track.ptyTitleKnown = true
		if ptyTitle != "" {
			fact := semanticevents.TerminalFact(semanticevents.TerminalFactInput{
				Title: &leapmuxv1.TerminalTitleChanged{Title: ptyTitle},
			})
			if ev, ok := terminalFactEvent(fact, tab); ok {
				events = append(events, ev)
			}
		}
	} else if ptyTitle != track.ptyTitle {
		track.ptyTitle = ptyTitle
		fact := semanticevents.TerminalFact(semanticevents.TerminalFactInput{
			Title: &leapmuxv1.TerminalTitleChanged{Title: ptyTitle},
		})
		if ev, ok := terminalFactEvent(fact, tab); ok {
			events = append(events, ev)
		}
	}

	// 4. OSC progress report (terminal.progress).
	nextProgress := terminalProgressStateOf(level.GetProgress())
	if bootstrap {
		track.progress = nextProgress
		track.progressKnown = true
	} else if !track.progressKnown {
		track.progress = nextProgress
		track.progressKnown = true
		if nextProgress.state != leapmuxv1.TerminalProgress_STATE_UNSPECIFIED {
			fact := semanticevents.TerminalFact(semanticevents.TerminalFactInput{
				Progress: &leapmuxv1.TerminalProgress{State: nextProgress.state, Percent: nextProgress.percent},
			})
			if ev, ok := terminalFactEvent(fact, tab); ok {
				events = append(events, ev)
			}
		}
	} else if nextProgress != track.progress {
		track.progress = nextProgress
		fact := semanticevents.TerminalFact(semanticevents.TerminalFactInput{
			Progress: &leapmuxv1.TerminalProgress{State: nextProgress.state, Percent: nextProgress.percent},
		})
		if ev, ok := terminalFactEvent(fact, tab); ok {
			events = append(events, ev)
		}
	}

	return s.emitAll(events)
}

func (s *eventStream) onTerminalRemoved(fs *feedState, removed *leapmuxv1.TerminalStateRemoved) {
	if removed == nil {
		return
	}
	id := removed.GetTerminalId()
	delete(s.terminals, id)
	if fs != nil {
		delete(fs.unscopedTerminals, id)
	}
}

func (s *eventStream) onTerminalSignal(fs *feedState, sig *leapmuxv1.TerminalSignalEvent) error {
	if sig == nil {
		return nil
	}
	tab, ok := s.tabs[sig.GetTerminalId()]
	if !ok || tab.Type != leapmuxv1.TabType_TAB_TYPE_TERMINAL || tab.WorkerID != fs.workerID {
		return nil
	}
	var input semanticevents.TerminalFactInput
	switch v := sig.GetSignal().(type) {
	case *leapmuxv1.TerminalSignalEvent_Bell:
		input.Bell = true
	case *leapmuxv1.TerminalSignalEvent_Notification:
		input.Notification = v.Notification
	default:
		return nil
	}
	fact := semanticevents.TerminalFact(input)
	ev, ok := terminalFactEvent(fact, tab)
	if !ok {
		return nil
	}
	return s.emit(ev)
}

// announceCachedTabStates applies any unscoped Worker state that arrived before
// a newly added tab entered s.tabs (for example, when a Worker state frame
// raced ahead of Hub layout tab creation or a tab moved into a watched workspace).
func (s *eventStream) announceCachedTabStates(addedTabs []string) error {
	for _, id := range addedTabs {
		tab, ok := s.tabs[id]
		if !ok || tab.WorkerID == "" {
			continue
		}
		fs := s.feeds[tab.WorkerID]
		if fs == nil {
			continue
		}
		if level, ok := fs.unscopedAgents[id]; ok {
			delete(fs.unscopedAgents, id)
			if err := s.onAgentStateLevel(fs, level, true, false); err != nil {
				return err
			}
		}
		if controls, ok := fs.unscopedControls[id]; ok {
			delete(fs.unscopedControls, id)
			if err := s.onAgentControls(fs, controls, true); err != nil {
				return err
			}
		}
		if level, ok := fs.unscopedTerminals[id]; ok {
			delete(fs.unscopedTerminals, id)
			if err := s.onTerminalStateLevel(fs, level, true); err != nil {
				return err
			}
		}
		if status, ok := fs.unscopedTabStatuses[id]; ok {
			delete(fs.unscopedTabStatuses, id)
			if err := s.onTabStatusChanged(fs, status, true); err != nil {
				return err
			}
		}
		if reg, ok := fs.unscopedPayloads[id]; ok {
			delete(fs.unscopedPayloads, id)
			if err := s.onTabPayloadRegistered(fs, reg, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// --- Readiness ---

// maybeReady prints stream.ready once the hub delivered its first snapshot
// and each Worker that hosted a tab of the scope then completed bootstrap or
// printed stream.unavailable.
func (s *eventStream) maybeReady() error {
	if s.ready || s.layout == nil {
		return nil
	}
	for _, fs := range s.feeds {
		if !fs.settled {
			return nil
		}
	}
	s.ready = true
	scope := s.scopeCounts()
	summary := fmt.Sprintf("watching %s and %s on %s",
		pluralize(scope.Workspaces, "workspace"), pluralize(scope.Tabs, "tab"), pluralize(scope.Workers, "worker"))
	if down := scope.Workers - scope.WorkersLive; down > 0 {
		summary += fmt.Sprintf("; %d of them cannot deliver now", down)
	}
	if err := s.emit(streamEvent{Kind: kindStreamReady, Summary: summary, Scope: scope}); err != nil {
		return err
	}
	if s.snapshot {
		return errStreamDone
	}
	return nil
}

// scopeCounts counts what the stream watches now.
func (s *eventStream) scopeCounts() *scopeCounts {
	counts := &scopeCounts{Workspaces: len(s.workspaces), Tabs: len(s.tabs), Workers: len(s.feeds), HubLive: s.hub.live}
	if s.tabID != "" {
		counts.Workspaces = len(s.tabs)
	}
	for _, fs := range s.feeds {
		if fs.isLive() {
			counts.WorkersLive++
		}
	}
	return counts
}

func (s *eventStream) heartbeatSummary() string {
	scope := s.scopeCounts()
	hub := "the Hub delivers"
	if !scope.HubLive {
		hub = "the Hub cannot deliver now"
	}
	return fmt.Sprintf("%s; %d of %s deliver", hub, scope.WorkersLive, pluralize(scope.Workers, "worker"))
}

// --- Event builders ---

func agentActivityEvent(tab scopedTab, state leapmuxv1.AgentActivityState, toolCalls *int32) streamEvent {
	ev := tabStreamEvent(kindAgentActivity, tab)
	ev.State, ev.ToolCalls = enumToken(state), toolCalls
	ev.Summary = tokenWords(ev.State)
	if toolCalls != nil {
		ev.Summary += fmt.Sprintf(" (%s)", pluralize(int(*toolCalls), "tool call"))
	}
	return ev
}

func agentStatusEvent(tab scopedTab, status leapmuxv1.AgentStatus, startupError string) streamEvent {
	ev := tabStreamEvent(kindAgentStatus, tab)
	ev.Status, ev.Error = enumToken(status), startupError
	ev.Summary = withError(tokenWords(ev.Status), startupError)
	return ev
}

func agentRequestEvent(tab scopedTab, req *leapmuxv1.AgentControlRequest) streamEvent {
	ev := agentRequestEventFields(tab, controlPromptKind(req.GetPrompt()), !req.GetNonBlocking(), semanticevents.PromptDetail(req.GetPrompt()))
	ev.Request, ev.RequestID = req.GetClaimToken(), req.GetRequestId()
	return ev
}

func agentGoalEvent(tab scopedTab, g agentGoalState) streamEvent {
	ev := tabStreamEvent(kindAgentGoal, tab)
	active := g.objective != "" && g.status == leapmuxv1.AgentGoalStatus_AGENT_GOAL_STATUS_ACTIVE
	paused := g.objective != "" && g.status == leapmuxv1.AgentGoalStatus_AGENT_GOAL_STATUS_PAUSED
	ev.GoalActive = &active
	ev.GoalPaused = &paused
	switch {
	case g.objective == "":
		ev.Summary = "goal cleared"
	case g.status == leapmuxv1.AgentGoalStatus_AGENT_GOAL_STATUS_PAUSED:
		ev.Summary = fmt.Sprintf("goal paused: %s", oneLine(g.objective))
	case g.status == leapmuxv1.AgentGoalStatus_AGENT_GOAL_STATUS_ACTIVE:
		ev.Summary = fmt.Sprintf("goal active: %s", oneLine(g.objective))
	default:
		ev.Summary = fmt.Sprintf("goal %s: %s", enumToken(g.status), oneLine(g.objective))
	}
	return ev
}

func progressSummary(report progressReport) string {
	switch report.State {
	case "":
		return "cleared"
	case enumToken(leapmuxv1.TerminalProgress_STATE_INDETERMINATE):
		return "in progress"
	case enumToken(leapmuxv1.TerminalProgress_STATE_NORMAL):
		return fmt.Sprintf("%d%%", report.Percent)
	default:
		return fmt.Sprintf("%s at %d%%", report.State, report.Percent)
	}
}

// gapEvent completes ev as the stream.gap of a source that stopped
// delivering at since and delivers again at until.
func gapEvent(ev streamEvent, until, since time.Time, lost, tabIDs []string) streamEvent {
	ev.Kind = kindStreamGap
	sinceUTC := since.UTC()
	ev.Since = &sinceUTC
	ev.Lost, ev.TabIDs = lost, tabIDs
	ev.Summary = fmt.Sprintf("delivers again after a gap of %s", until.Sub(since).Round(time.Millisecond))
	if len(lost) > 0 {
		ev.Summary += "; these events may be lost: " + strings.Join(lost, ", ")
	}
	return ev
}

// --- Small helpers ---

func withError(text, err string) string {
	if err == "" {
		return text
	}
	return text + ": " + err
}
