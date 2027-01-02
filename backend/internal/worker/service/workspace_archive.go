package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// archiveTabSet holds the tab ids one archive request touches, split by the
// table that stores them. It is a named record rather than two `[]string`
// results, because two same-typed slices can be swapped at a call site and the
// compiler cannot tell.
type archiveTabSet struct {
	agents    []string
	terminals []string
	// payloads holds tabs with Worker payloads as (owner, id) pairs.
	//
	// worker_tab_payloads uses (user_id, tab_id) as its primary key, so both
	// fields identify the row to exclude. An ID alone could match another
	// account's payload. Agent and terminal tables use global ID primary keys.
	//
	// Archiving suspends Browser and Computer sessions, excludes file, image, and browser
	// tabs from quake reference counts, and disallows creating new artifact
	// viewers from archived sources.
	payloads []payloadTabRef
}

func (tabs archiveTabSet) empty() bool {
	return len(tabs.agents) == 0 && len(tabs.terminals) == 0 && len(tabs.payloads) == 0
}

// payloadTabRef addresses one payload-backed tab. See archiveTabSet.payloads.
type payloadTabRef struct {
	owner userid.UserID
	tabID string
}

// ApplyTabArchiveState applies the Hub's authoritative archive state to this
// Worker's local rows. It returns the agents whose state changed to active, so
// the caller can schedule their resume. The owner owns every tab in tabs; it
// addresses the payload-backed ones, whose ids are unique only within one
// account.
//
// applyObservedTabArchiveState applies the Hub read owned by observation.
// The observation must begin before the RPC so a newer application invalidates it.
func (svc *Service) applyObservedTabArchiveState(
	ctx context.Context,
	state leapmuxv1.WorkspaceArchiveState,
	owner userid.UserID,
	tabs []*leapmuxv1.TabIdent,
	observation *archiveObservation,
) ([]string, error) {
	flag, err := workspaceArchiveFlag(state)
	if err != nil {
		return nil, err
	}
	requested, err := archiveTabIDs(owner, tabs)
	if err != nil {
		return nil, err
	}

	changed, err := svc.writeArchiveFlagsAndTearDown(ctx, state, flag, requested, observation)
	if err != nil && changed.empty() {
		return nil, err
	}
	for _, agentID := range changed.agents {
		for _, id := range svc.agentSubtreeIDs(agentID) {
			// On ARCHIVED, stopArchivedTabs already broadcast the root agent's
			// settled INACTIVE + archived state via broadcastAgentInactive.
			if state == leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED && id == agentID {
				continue
			}
			svc.publishAgentState(bgCtx(), id, "", 0)
		}
	}
	for _, termID := range changed.terminals {
		svc.publishTerminalState(bgCtx(), termID, "", 0)
	}

	// A QUAKE terminal takes no archive flag of its own, and this is where that
	// decision pays for itself.
	//
	// It is not a tab: the Hub never lists one, so it could only ever reach the
	// archive path by being expanded onto the request from the tabs around it.
	// That expansion has to answer "is this shell's workspace being archived?",
	// and a shell keyed on (worker, directory) can belong to tabs in SEVERAL
	// workspaces -- so the honest version of it was a conditional that included
	// the row only when every tab in its directory was already archived or in
	// this very request.
	//
	// The reference count answers the same question without knowing about
	// workspaces at all: a directory with no open, non-archived tab has nobody
	// who can reach its panel, so its shell ends. A directory that still has one
	// -- in ANY workspace -- keeps it, which is exactly what stops archiving one
	// workspace from stopping a shell another one is typing into.
	//
	// It CLOSES rather than archives, and that is not a shortcut: a quake
	// terminal has no restart contract, so there is no state an unarchive could
	// restore. The next open in that directory spawns a fresh shell, which is
	// what an unarchived workspace wants anyway.
	//
	// Scoped to the tabs whose flag actually MOVED, and skipped entirely when
	// none did. This pass runs on every reconcile that reports any archived or
	// any active tab, which is nearly every pass of a busy worker -- and an
	// unscoped sweep there closed a shell in a directory this request never
	// named, immediately, ahead of the grace window that reconcileQuakeTerminals
	// exists to give it.
	//
	// Released the locks first: the rows this sweep closes are OTHER tabs than
	// the ones the request names, so holding their locks through a PTY teardown
	// buys nothing.
	svc.closeUnusedQuakeTerminals(ctx, changed)

	if state == leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED {
		return nil, err
	}
	return changed.agents, err
}

// writeArchiveFlagsAndTearDown writes the flags and runs the per-tab teardown
// with this request's locks held, then releases them.
//
// One function because the pair must be atomic per tab: see archiveTabLocks. It
// exists so the quake sweep its caller runs next is OUTSIDE the locks, which it
// can be because that sweep acts on rows this request does not name.
func (svc *Service) writeArchiveFlagsAndTearDown(
	ctx context.Context,
	state leapmuxv1.WorkspaceArchiveState,
	flag bool,
	requested archiveTabSet,
	observation *archiveObservation,
) (archiveTabSet, error) {
	unlock := svc.lockArchiveTabs(requested)
	defer unlock()

	if err := observation.accept(requested.lockKeys()); err != nil {
		return archiveTabSet{}, err
	}
	for _, id := range requested.agents {
		rootID, err := svc.Queries.GetRootAgentID(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return archiveTabSet{}, fmt.Errorf("read agent %s archive root: %w", id, err)
		}
		finish := svc.semanticEvents.agentMutations.begin(rootID)
		defer finish()
	}
	changed, err := svc.persistArchiveFlagsAndSuspendPayloads(ctx, flag, requested)
	if err != nil && changed.empty() {
		return archiveTabSet{}, err
	}
	if state == leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED {
		// The Hub lists root tabs only. A subagent owns no tab, so the pause
		// must walk the subtree, exactly as the process-exit path does.
		for _, agentID := range requested.agents {
			for _, queueAgentID := range svc.agentSubtreeIDs(agentID) {
				if _, queueErr := svc.InputQueue.PauseForArchive(bgCtx(), queueAgentID); queueErr != nil {
					slog.Warn("archive: pause agent input queue", "agent_id", queueAgentID, "error", queueErr)
				}
			}
		}
		svc.stopArchivedTabs(changed)
		return changed, err
	}
	for _, agentID := range requested.agents {
		for _, queueAgentID := range svc.agentSubtreeIDs(agentID) {
			if _, queueErr := svc.InputQueue.ResumeAfterArchive(bgCtx(), queueAgentID); queueErr != nil {
				slog.Warn("unarchive: resume agent input queue", "agent_id", queueAgentID, "error", queueErr)
			}
		}
	}
	return changed, nil
}

// lockArchiveTabs takes every lock this request needs and returns their
// release. It locks in SORTED order, which is what makes two overlapping
// requests over intersecting tab sets unable to deadlock: both walk the same
// global order, so neither can hold a lock the other wants next.
func (svc *Service) lockArchiveTabs(tabs archiveTabSet) func() {
	keys := tabs.lockKeys()
	locks := make([]*sync.Mutex, 0, len(keys))
	for _, key := range keys {
		v, _ := svc.archiveTabLocks.LoadOrStore(key, &sync.Mutex{})
		mu := v.(*sync.Mutex)
		mu.Lock()
		locks = append(locks, mu)
	}
	return func() {
		for _, lock := range slices.Backward(locks) {
			lock.Unlock()
		}
	}
}

// persistArchiveFlagsAndSuspendPayloads excludes first registration from
// the archive write and teardown. An admitted write is canceled before the
// session suspends, so it cannot start a new open afterward.
func (svc *Service) persistArchiveFlagsAndSuspendPayloads(ctx context.Context, flag bool, requested archiveTabSet) (archiveTabSet, error) {
	tabIDs := make([]string, 0, len(requested.payloads))
	for _, ref := range requested.payloads {
		tabIDs = append(tabIDs, ref.tabID)
	}
	// The request does not state the kind of each row, so it takes both locks of a tab.
	defer svc.lockTabLifetimes(tabIDs, tabIDs)()
	changed, err := svc.persistArchiveFlags(ctx, flag, requested)
	if err != nil {
		return changed, err
	}
	var suspendErr error
	for _, ref := range changed.payloads {
		svc.browserTabs.forgetInput(ref.tabID)
		if !flag {
			continue
		}
		svc.browserTabs.cancelRewrite(ref.tabID)
		svc.browserTabs.cancelUses(ref.owner, ref.tabID, errBrowserArchived, func(use *tabUse) bool {
			return use.cancelOnArchive
		})
		svc.browserTabs.waitMutations(ref.tabID)
		if svc.Browsers != nil && svc.registeredBrowserSession(ref.owner, ref.tabID) != nil {
			svc.Browsers.SuspendSession(ref.tabID)
		}
		svc.computerTabs.cancelUses(ref.owner, ref.tabID, errComputerArchived, func(use *tabUse) bool {
			return use.cancelOnArchive
		})
		if svc.Computer != nil {
			if err := svc.Computer.SuspendSession(ctx, ref.tabID); err != nil {
				suspendErr = errors.Join(suspendErr, fmt.Errorf("suspend Computer tab %s: %w", ref.tabID, err))
			}
		}
	}
	return changed, suspendErr
}

// persistArchiveFlags writes the flag for every requested tab in one
// transaction, and reports the tabs whose stored value actually changed.
//
// The caller holds this request's per-tab locks, so no other archive operation
// can write these rows between the read and the write.
func (svc *Service) persistArchiveFlags(ctx context.Context, flag bool, requested archiveTabSet) (archiveTabSet, error) {
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return archiveTabSet{}, fmt.Errorf("start archive-state transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	queries := svc.Queries.WithTx(tx)

	changedAgents, err := applyArchiveFlag(ctx, requested.agents, "agent", func(ctx context.Context, id string) (int64, error) {
		return queries.SetAgentWorkspaceArchived(ctx, db.SetAgentWorkspaceArchivedParams{
			WorkspaceArchived: flag,
			ID:                id,
		})
	})
	if err != nil {
		return archiveTabSet{}, err
	}
	changedTerminals, err := applyArchiveFlag(ctx, requested.terminals, "terminal", func(ctx context.Context, id string) (int64, error) {
		return queries.SetTerminalWorkspaceArchived(ctx, db.SetTerminalWorkspaceArchivedParams{
			WorkspaceArchived: flag,
			ID:                id,
		})
	})
	if err != nil {
		return archiveTabSet{}, err
	}
	changedPayloads := make([]payloadTabRef, 0, len(requested.payloads))
	for _, ref := range requested.payloads {
		owner, ok := userid.OwnerFilter(ref.owner)
		if !ok {
			return archiveTabSet{}, fmt.Errorf("payload tab %s needs an owner", ref.tabID)
		}
		rows, setErr := queries.SetPayloadTabWorkspaceArchived(ctx, db.SetPayloadTabWorkspaceArchivedParams{
			WorkspaceArchived: flag,
			UserID:            owner,
			TabID:             ref.tabID,
		})
		if setErr != nil {
			return archiveTabSet{}, fmt.Errorf("set payload tab %s archive state: %w", ref.tabID, setErr)
		}
		if rows > 0 {
			changedPayloads = append(changedPayloads, ref)
		}
	}
	if err := tx.Commit(); err != nil {
		return archiveTabSet{}, fmt.Errorf("commit archive state: %w", err)
	}
	committed = true
	return archiveTabSet{agents: changedAgents, terminals: changedTerminals, payloads: changedPayloads}, nil
}

// applyArchiveFlag runs one table's update loop and returns the ids whose row
// changed. The statements skip a closed row, so an id that names one is absent
// from the result and takes no teardown.
func applyArchiveFlag(ctx context.Context, ids []string, kind string, set func(context.Context, string) (int64, error)) ([]string, error) {
	changed := make([]string, 0, len(ids))
	for _, id := range ids {
		rows, err := set(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("set %s %s archive state: %w", kind, id, err)
		}
		if rows > 0 {
			changed = append(changed, id)
		}
	}
	return changed, nil
}

func workspaceArchiveFlag(state leapmuxv1.WorkspaceArchiveState) (bool, error) {
	switch state {
	case leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE:
		return false, nil
	case leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED:
		return true, nil
	default:
		return false, fmt.Errorf("archive_state must be ACTIVE or ARCHIVED")
	}
}

// archiveTabIDs sorts the requested tabs by the table that stores them, and
// REFUSES a tab whose type it cannot classify.
//
// The refusal is correct here and belongs to the RPC alone. A caller that
// reads the Hub's tab list instead — the orphan reconciler — must drop such a
// row and converge over the rest, because one row it cannot classify would
// otherwise stop every reap and every resume on this worker. The reconciler
// therefore filters before it calls, and this function stays strict.
func archiveTabIDs(owner userid.UserID, tabs []*leapmuxv1.TabIdent) (archiveTabSet, error) {
	agentSeen := make(map[string]struct{})
	terminalSeen := make(map[string]struct{})
	payloadSeen := make(map[string]struct{})
	var set archiveTabSet
	for _, tab := range tabs {
		if tab.GetTabId() == "" {
			continue
		}
		tabType := tab.GetTabType()
		switch {
		case tabType == leapmuxv1.TabType_TAB_TYPE_AGENT:
			if _, exists := agentSeen[tab.GetTabId()]; !exists {
				agentSeen[tab.GetTabId()] = struct{}{}
				set.agents = append(set.agents, tab.GetTabId())
			}
		case tabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL:
			if _, exists := terminalSeen[tab.GetTabId()]; !exists {
				terminalSeen[tab.GetTabId()] = struct{}{}
				set.terminals = append(set.terminals, tab.GetTabId())
			}
		case isPayloadTabType(tabType):
			// Payload-backed tabs take the archive flag. The payload row's
			// composite key requires the owner on both reads and writes; a
			// blank owner can match a blank-owner row, so refuse before writing.
			if owner.IsZero() {
				return archiveTabSet{}, fmt.Errorf("tab %q is payload-backed and needs an owner", tab.GetTabId())
			}
			id := tab.GetTabId()
			if _, exists := payloadSeen[id]; !exists {
				payloadSeen[id] = struct{}{}
				set.payloads = append(set.payloads, payloadTabRef{owner: owner, tabID: id})
			}
		case tabType == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED:
			return archiveTabSet{}, fmt.Errorf("tab %q has an unspecified type", tab.GetTabId())
		default:
			return archiveTabSet{}, fmt.Errorf("tab %q has unsupported type %s", tab.GetTabId(), tabType)
		}
	}
	return set, nil
}

// archivableTabType reports whether archiveTabIDs accepts this type. The
// orphan reconciler asks before it buckets a tab, so a row the Hub sends
// with a type this Worker does not know drops out of one pass instead of
// failing it.
func archivableTabType(tabType leapmuxv1.TabType) bool {
	return tabType == leapmuxv1.TabType_TAB_TYPE_AGENT ||
		tabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL ||
		isPayloadTabType(tabType)
}

func (svc *Service) stopArchivedTabs(changed archiveTabSet) {
	starts := cancelTabStarts(changed, svc.AgentStartup.cancelForArchive, svc.TerminalStartup.cancelForArchive)
	svc.stopTabPrograms(changed, starts)
}

// tabStarts holds the canceled start of each agent and each terminal, which can be nil.
type tabStarts struct{ agents, terminals map[string]*startupEntry }

// cancelTabStarts cancels the start of each program that is not finished yet. Each cancel function also says why, so
// the start records no failure.
func cancelTabStarts(tabs archiveTabSet, cancelAgent, cancelTerminal func(id string) *startupEntry) tabStarts {
	starts := tabStarts{agents: make(map[string]*startupEntry, len(tabs.agents)), terminals: make(map[string]*startupEntry, len(tabs.terminals))}
	for _, agentID := range tabs.agents {
		starts.agents[agentID] = cancelAgent(agentID)
	}
	for _, terminalID := range tabs.terminals {
		starts.terminals[terminalID] = cancelTerminal(terminalID)
	}
	return starts
}

// stopTabPrograms stops the programs of tabs that stay open, and it returns when each one is gone. Then the clients
// know that no program runs. The caller stored before that these programs may not start again, and it canceled their
// starts.
func (svc *Service) stopTabPrograms(changed archiveTabSet, starts tabStarts) {
	// Signal every process before any one drain can block. StopAgent waits for
	// the subprocess to answer its stop signal, so these run concurrently:
	// serially, N agents that ignore the signal cost N times that wait before
	// the first drain even starts.
	var signalled sync.WaitGroup
	for _, agentID := range changed.agents {
		signalled.Go(func() {
			svc.Agents.StopAgent(agentID)
		})
	}
	for _, terminalID := range changed.terminals {
		signalled.Go(func() {
			svc.Terminals.StopTerminal(terminalID)
		})
	}
	signalled.Wait()

	// Iterate the SLICE, not the map: the broadcasts below reach every watcher
	// in the order the caller listed the tabs, rather than in Go's randomized
	// map order.
	for _, agentID := range changed.agents {
		svc.AgentStartup.waitForFinished(starts.agents[agentID])
		unlock := svc.Agents.LockAgent(agentID)
		svc.Agents.StopAndWaitAgent(agentID)
		unlock()
		svc.Output.ClearAgentRuntimeState(agentID)
		svc.agentCleanups.retire(agentID)
		row, err := svc.Queries.GetAgentForInactiveBroadcast(bgCtx(), agentID)
		if err == nil {
			svc.broadcastAgentInactive(&db.Agent{
				ID:             row.ID,
				AgentSessionID: row.AgentSessionID,
				ResumeHandle:   row.ResumeHandle,
				AgentProvider:  row.AgentProvider,
			})
		} else if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("read a stopped agent for its state failed", "agent_id", agentID, "error", err)
		}
	}

	for _, terminalID := range changed.terminals {
		svc.TerminalStartup.waitForFinished(starts.terminals[terminalID])
	}
	for _, terminalID := range changed.terminals {
		svc.Terminals.WaitForExit(terminalID)
		svc.terminalCleanups.retire(terminalID)
		svc.clearTerminalBellCoalesce(terminalID)
		if _, err := svc.Queries.GetTerminalID(bgCtx(), terminalID); err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				slog.Warn("read a stopped terminal for its state failed", "terminal_id", terminalID, "error", err)
			}
			continue
		}
		shell := svc.Terminals.ShellStatus(terminalID)
		// Broadcast even though a PTY that was RUNNING already broadcast the
		// same event from makeTerminalExitFn: a terminal that never spawned, or
		// that exited before this stop, fires no exit handler, and the client
		// has to learn that its shell is gone from something. WaitForExit above
		// returns only after the exit handler finished, so ShellStatus reads the
		// final code and ID of a held shell together. Leave the code absent
		// when the Worker has no exit record.
		closed := &leapmuxv1.TerminalClosed{}
		var exitedShellID string
		if shell.Held && !shell.Running {
			exitedShellID = shell.InstanceID
			closed.ExitCode = new(int32(shell.ExitCode))
		}
		svc.Watchers.PublishTerminalStatusSnapshot(terminalID, &leapmuxv1.TerminalEvent{
			TerminalId:      terminalID,
			ShellInstanceId: exitedShellID,
			Event:           &leapmuxv1.TerminalEvent_Closed{Closed: closed},
		})
	}
}
