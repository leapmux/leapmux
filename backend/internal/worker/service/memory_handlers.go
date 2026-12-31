package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/search/docindex"
	searchquery "github.com/leapmux/leapmux/internal/worker/search/query"
)

// The calls of WorkerMemoryService. The package memory has the rules, and the account store has
// the objects. A handler only brings the two together and shows the result.

func registerMemoryHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceGetMemoryStateProcedure, dispatchPlain, svc.handleGetMemoryState)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, dispatchPlain, svc.handleListMemory)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, dispatchPlain, svc.handleGetMemoryEntry)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceListMemoryRequestsProcedure, dispatchPlain, svc.handleListMemoryRequests)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, dispatchPlain, svc.handleListMemoryRoles)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure, dispatchPlain, svc.handleListMemoryNotices)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure, dispatchPlain, svc.handleGetMemoryNotice)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure, dispatchPlain, svc.handleListMemoryNoticeVersions)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure, dispatchPlain, svc.handleExportMemory)

	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceGetMemoryIncorporationPromptProcedure, dispatchTracked, svc.handleGetMemoryIncorporationPrompt)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure, dispatchTracked, svc.handleChangeMemoryEntries)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, dispatchTracked, svc.handleSetMemoryInstructions)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, dispatchTracked, svc.handleSetMemorySettings)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, dispatchTracked, svc.handleSaveMemoryRole)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, dispatchTracked, svc.handleDeleteMemoryRole)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, dispatchTracked, svc.handleRestoreMemoryRole)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, dispatchTracked, svc.handleRestoreMemoryNoticeTarget)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceNextMemoryTidyPageProcedure, dispatchTracked, svc.handleNextMemoryTidyPage)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceCheckMemoryEntryProcedure, dispatchPlain, svc.handleCheckMemoryEntry)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerMemoryServiceGetMemoryTidyStatusProcedure, dispatchPlain, svc.handleGetMemoryTidyStatus)

	registerUserOnly(d, leapmuxv1connect.WorkerMemoryServiceMarkMemorySeenProcedure, dispatchTracked, svc.handleMarkMemorySeen)
	registerUserOnly(d, leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure, dispatchTracked, svc.handleDecideMemoryRequest)
	registerUserOnly(d, leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure, dispatchTracked, svc.handleSnoozeMemoryRequest)
	registerUserOnly(d, leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, dispatchTracked, svc.handleSetMemoryNotice)
	registerUserOnly(d, leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure, dispatchTracked, svc.handleLinkMemoryRepositories)
	registerUserOnly(d, leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure, dispatchTracked, svc.handleUnlinkMemoryRepository)
	registerUserOnly(d, leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure, dispatchPlain, svc.handleListMemoryPrograms)
	registerUserOnly(d, leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure, dispatchPlain, svc.handleListImportableMemories)
	registerUserOnly(d, leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure, dispatchTracked, svc.handleImportMemories)
}

// ---------------------------------------------------------------------------
// Reading
// ---------------------------------------------------------------------------

// memoryView is the shared memory of this machine at one moment. It also has what waits for the
// Hub here: a new object, and a change that the Hub confirmed.
type memoryView struct {
	*memory.Model
	store    accountstore.View
	versions *versionsCache
	// waiting has the ID of each new object that did not reach the Hub yet.
	waiting map[string]bool
	// questions has the question that waits for an entry, by the ID of the entry.
	questions map[string]string
	// readers counts the running agents of this Worker that have an object, by its ID. Only a call
	// that shows entries needs it.
	readers map[string]uint32
}

func (svc *Service) memoryOf(ctx context.Context, view accountstore.View) memoryView {
	cache := newVersionsCache(ctx, view)
	m := memoryView{store: view, versions: cache, waiting: map[string]bool{}, questions: map[string]string{}}
	versions := memoryAndDefaultsVersions(view)
	for _, change := range view.Waiting() {
		for _, stored := range change.Versions {
			objectID := stored.Object.GetObjectId()
			isMemory := strings.HasPrefix(objectID, seal.MemoryObjectPrefix)
			if (!isMemory && objectID != seal.LaunchDefaultsObjectID) || (!change.Confirmed && view.IsKnown(objectID)) {
				continue // Nobody knows the result of a change of a present object.
			}
			v := memoryVersion(stored)
			if isMemory {
				m.waiting[v.ID()] = !change.Confirmed
			}
			if i := slices.IndexFunc(versions, func(present memory.Version) bool { return present.Object.GetObjectId() == objectID }); i >= 0 {
				versions[i] = v
			} else {
				versions = append(versions, v)
			}
		}
	}
	now := svc.Clock.Now()
	if hub := view.HubTime(); hub.After(now) {
		now = hub
	}
	m.Model = memory.New(versions, memory.Options{
		Versions: cache.load,
		Workspace: func(workspaceID string) memory.WorkspaceState {
			return svc.memoryWorkspaceState(ctx, view, workspaceID)
		},
		WorkspaceTitle: func(workspaceID string) string { return workspaceTitleIn(view, workspaceID) },
		StartedByUser:  func(taskID, entryID string) bool { return svc.startedByUser(ctx, taskID, entryID) },
		Machines:       svc.memoryMachines,
		NewID:          id.Generate,
		Now:            now,
	})
	for _, v := range m.Requests() {
		request := v.Object.GetMemoryRequest()
		if entryID := request.GetFileMatch().GetEntryId(); entryID != "" {
			m.questions[entryID] = v.ID()
		}
	}
	return m
}

func (svc *Service) memoryWorkspaceState(ctx context.Context, view accountstore.View, workspaceID string) memory.WorkspaceState {
	if view.IsDeleted(seal.WorkspaceObjectPrefix + workspaceID) {
		return memory.WorkspaceDeleted
	}
	// An entry in an archived workspace does no harm, so a failure stops nobody.
	if archived, err := svc.Queries.IsWorkspaceArchivedHere(ctx, workspaceID); err == nil && archived {
		return memory.WorkspaceArchived
	}
	return memory.WorkspacePresent
}

var errFirstCopyForAgent = &memory.Refusal{
	Code: codes.FailedPrecondition,
	Text: "This machine waits for its first copy of the shared memory, so agents cannot use it yet.",
}

// admits refuses an agent while the shared memory is off, and while nobody here knows whether it
// is on. The user can always read it.
func (m memoryView) admits(caller channel.Caller) error {
	if err := m.admitsToRoles(caller); err != nil {
		return err
	}
	if len(caller.Agents) > 0 && !m.Enabled() {
		return memory.ErrOff
	}
	return nil
}

// admitsToRoles refuses an agent while nobody here knows the roles. The switch turns off the memory
// and not the roles, so an agent reads them also while the shared memory is off.
func (m memoryView) admitsToRoles(caller channel.Caller) error {
	if len(caller.Agents) > 0 && m.store.NeverHadCopy() {
		return errFirstCopyForAgent
	}
	return nil
}

// readMemory returns the memory for a call. It is false after it answered a refusal.
func (svc *Service) readMemory(ctx context.Context, caller channel.Caller, sender channel.ResponseWriter) (memoryView, bool) {
	m, err := svc.loadMemory(ctx, caller, memoryView.admits, true)
	if err != nil {
		sendMemoryError(sender, "read the shared memory", err)
		return memoryView{}, false
	}
	return m, true
}

// readMemoryForRoles returns the memory for a role/notice call with reader counts included.
func (svc *Service) readMemoryForRoles(ctx context.Context, caller channel.Caller, sender channel.ResponseWriter) (memoryView, bool) {
	m, err := svc.loadMemory(ctx, caller, memoryView.admitsToRoles, true)
	if err != nil {
		sendMemoryError(sender, "read the shared memory", err)
		return memoryView{}, false
	}
	return m, true
}

// readMemoryForRolesWithoutReaders avoids querying ListMemoryReaders when the caller never renders entry views.
func (svc *Service) readMemoryForRolesWithoutReaders(ctx context.Context, caller channel.Caller, sender channel.ResponseWriter) (memoryView, bool) {
	m, err := svc.loadMemory(ctx, caller, memoryView.admitsToRoles, false)
	if err != nil {
		sendMemoryError(sender, "read the shared memory", err)
		return memoryView{}, false
	}
	return m, true
}

func (svc *Service) loadMemory(ctx context.Context, caller channel.Caller, admit func(memoryView, channel.Caller) error, includeReaders bool) (memoryView, error) {
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		return memoryView{}, err
	}
	m := svc.memoryOf(ctx, view)
	if err := admit(m, caller); err != nil {
		return memoryView{}, err
	}
	if includeReaders {
		if m.readers, err = svc.memoryReaders(ctx); err != nil {
			return memoryView{}, err
		}
	}
	return m, nil
}

// sendMemoryError tells the user or the agent what a failed call means. what belongs to the log,
// for a failure of this machine.
func sendMemoryError(sender channel.ResponseWriter, what string, err error) {
	var refusal *memory.Refusal
	switch {
	case errors.As(err, &refusal):
		_ = sender.SendError(int32(refusal.Code), refusal.Text)
	case errors.Is(err, accountstore.ErrOffline):
		_ = sender.SendError(int32(codes.Unavailable), "This machine does not reach the Hub, so it can only save new entries.")
	case errors.Is(err, accountstore.ErrWaitsForCopy):
		sendFailedPrecondition(sender, "This machine waits for a copy of the shared memory, so it can only save new entries.")
	default:
		sendAccountStoreError(sender, what, err)
	}
}

func (svc *Service) memoryState(m memoryView) *leapmuxv1.MemoryState {
	state := &leapmuxv1.MemoryState{Enabled: m.Enabled()}
	if !m.store.NeverHadCopy() {
		state.AgentsAtNextStart = uint32(svc.Agents.OwnMemoryChanges(m.Enabled()))
	}
	return state
}

func (svc *Service) handleGetMemoryState(ctx context.Context, caller channel.Caller, _ *leapmuxv1.GetMemoryStateRequest, sender channel.ResponseWriter) {
	if m, ok := svc.readMemory(ctx, caller, sender); ok {
		sendProtoResponse(sender, &leapmuxv1.GetMemoryStateResponse{State: svc.memoryState(m)})
	}
}

// entryView shows one version of an entry.
func (m memoryView) entryView(v memory.Version) *leapmuxv1.MemoryEntryView {
	view := &leapmuxv1.MemoryEntryView{
		EntryId: v.ID(), Revision: v.Object.GetRevision(), Entry: v.Entry(), ChangedBy: v.Object.GetChangedBy(), Deleted: v.Object.GetDeleted(),
		WaitingRequestId: m.questions[v.ID()], ChangeId: v.ChangeID, RunningReaders: m.readers[v.ID()], ReplacesChangeId: v.Object.GetReplacesChangeId(),
	}
	if m.waiting[v.ID()] {
		view.Waiting, view.Revision = true, 0
	}
	if !v.ChangedAt.IsZero() {
		view.ChangedAt = timestamppb.New(v.ChangedAt)
	}
	var missingSince time.Time
	if view.OriginState, missingSince = m.BranchOf(v.Entry().GetOrigin()); !missingSince.IsZero() {
		view.OriginMissingSince = timestamppb.New(missingSince)
	}
	return view
}

// presentEntry shows an entry as it is now. It is nil when nobody can read the entry.
func (m memoryView) presentEntry(entryID string) *leapmuxv1.MemoryEntryView {
	v, ok := m.Object(entryID)
	if !ok || v.Entry() == nil {
		return nil
	}
	return m.entryView(v)
}

// findEntries returns the entry with an ID, or each entry whose ID starts with it, also a deleted one.
func (m memoryView) findEntries(idOrPrefix string) []*leapmuxv1.MemoryEntryView {
	if view := m.presentEntry(idOrPrefix); view != nil {
		return []*leapmuxv1.MemoryEntryView{view}
	}
	if len(idOrPrefix) < memory.MinIDPrefix {
		return nil
	}
	var found []*leapmuxv1.MemoryEntryView
	for _, v := range slices.Concat(m.Entries(), m.Deleted()) {
		if v.Entry() != nil && strings.HasPrefix(v.ID(), idOrPrefix) {
			found = append(found, m.entryView(v))
		}
	}
	return found
}

func (m memoryView) instructionsView(level memory.Level) *leapmuxv1.MemoryInstructionsView {
	in := m.InstructionsOf(level)
	return &leapmuxv1.MemoryInstructionsView{
		Instructions: &leapmuxv1.MemoryInstructions{Level: level.Proto(), Text: in.Text}, Revision: in.Revision, ChangeId: in.ChangeID,
	}
}

func (svc *Service) handleListMemory(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListMemoryRequest, sender channel.ResponseWriter) {
	m, ok := svc.readMemory(ctx, caller, sender)
	if !ok {
		return
	}
	requested, err := svc.withOwnWorkspace(ctx, caller, r.GetLevels())
	var found []*leapmuxv1.MemoryLevel
	var stated, lists func(memory.Level) bool
	if err == nil {
		found, stated, err = svc.statedLevels(ctx, m, requested)
	}
	if err == nil {
		lists, err = svc.listedLevels(ctx, m, caller, r, stated)
	}
	if err != nil {
		sendMemoryError(sender, "find the levels of the memory", err)
		return
	}
	rawSearch := strings.TrimSpace(r.GetSearch())
	term := strings.ToLower(rawSearch)
	parsedSearch := searchquery.Parse(rawSearch)
	matches := func(texts ...string) bool {
		if term == "" {
			return true
		}
		if slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(strings.ToLower(text), term) }) {
			return true
		}
		if parsedSearch.Expr != nil {
			return docindex.MatchesExpression(strings.Join(texts, "\n"), parsedSearch.Expr, false)
		}
		return false
	}
	resp := &leapmuxv1.ListMemoryResponse{State: svc.memoryState(m), Position: m.store.Level().GetPosition(), RepositoryGroups: m.RepositoryGroups(), Levels: found}
	if seen := m.SeenUntil(); !seen.IsZero() {
		resp.SeenUntil = timestamppb.New(seen)
	}
	entries := m.Entries()
	if r.GetIncludeDeleted() {
		entries = append(slices.Clone(entries), m.Deleted()...)
	}
	var wantEntryIDs map[string]bool
	if len(r.GetEntryIds()) > 0 {
		wantEntryIDs = make(map[string]bool, len(r.GetEntryIds()))
		for _, id := range r.GetEntryIds() {
			wantEntryIDs[id] = true
		}
	}
	for _, v := range entries {
		if wantEntryIDs != nil && !wantEntryIDs[v.ID()] {
			continue
		}
		level, known := memory.LevelOf(v.Entry().GetLevel())
		if known && lists(level) && matches(v.Entry().GetTitle(), v.Entry().GetText()) {
			resp.Entries = append(resp.Entries, m.entryView(v))
		}
	}
	if len(resp.Entries) > 0 {
		listedIDs := make(map[string]bool, len(resp.Entries))
		for _, entry := range resp.Entries {
			listedIDs[entry.GetEntryId()] = true
		}
		distinct, err := svc.distinctMemoryReaders(ctx, listedIDs)
		if err != nil {
			sendMemoryError(sender, "count the readers of the memory", err)
			return
		}
		resp.RunningReaders = distinct
	}
	if r.GetIncludeDeleted() {
		resp.GoneLevels = m.goneLevels(resp.GetEntries())
	}
	if r.GetAgentId() != "" {
		if err := svc.addHeldVersions(ctx, m, r.GetAgentId(), resp, func(view *leapmuxv1.MemoryEntryView) bool {
			level, _ := memory.LevelOf(view.GetEntry().GetLevel())
			return stated(level) && matches(view.GetEntry().GetTitle(), view.GetEntry().GetText())
		}); err != nil {
			sendMemoryError(sender, "read what an agent knows", err)
			return
		}
	}
	// The newest first, and an entry that waits for the Hub before all of them.
	slices.SortStableFunc(resp.Entries, func(a, b *leapmuxv1.MemoryEntryView) int {
		return cmp.Or(compareBool(b.GetWaiting(), a.GetWaiting()), b.GetChangedAt().AsTime().Compare(a.GetChangedAt().AsTime()))
	})
	for _, level := range m.LevelsWithInstructions() {
		if view := m.instructionsView(level); lists(level) && matches(view.GetInstructions().GetText()) {
			resp.Instructions = append(resp.Instructions, view)
		}
	}
	sendProtoResponse(sender, resp)
}

// goneLevels returns each deleted workspace and each deleted role of some entries, once.
func (m memoryView) goneLevels(entries []*leapmuxv1.MemoryEntryView) []*leapmuxv1.MemoryGoneLevel {
	var gone []*leapmuxv1.MemoryGoneLevel
	seen := map[memory.Level]bool{}
	for _, view := range entries {
		level, _ := memory.LevelOf(view.GetEntry().GetLevel())
		if seen[level] {
			continue
		}
		seen[level] = true
		name, isGone := "", false
		switch level.Kind {
		case memory.LevelWorkspace:
			v, _ := m.store.Object(seal.WorkspaceObjectPrefix + level.ID)
			name, isGone = v.Object.GetWorkspace().GetTitle(), m.store.IsDeleted(seal.WorkspaceObjectPrefix+level.ID)
		case memory.LevelRole:
			v, _ := m.Object(level.ID)
			name, isGone = v.Object.GetMemoryRole().GetName(), m.store.IsDeleted(seal.MemoryObjectPrefix+level.ID)
		default:
		}
		if isGone {
			gone = append(gone, &leapmuxv1.MemoryGoneLevel{Level: level.Proto(), Name: name})
		}
	}
	return gone
}

// memoryReaders counts the running agents of this Worker that have an object of the memory.
func (svc *Service) memoryReaders(ctx context.Context) (map[string]uint32, error) {
	rows, err := svc.Queries.ListMemoryReaders(ctx)
	if err != nil {
		return nil, fmt.Errorf("count the readers of the memory: %w", err)
	}
	readers := map[string]uint32{}
	for _, row := range rows {
		if id, ok := strings.CutPrefix(row.ObjectID, seal.MemoryObjectPrefix); ok && svc.Agents.HasAgent(row.AgentID) {
			readers[id]++
		}
	}
	return readers, nil
}

// distinctMemoryReaders counts distinct running agents of this Worker that have read at least one
// entry in entryIDs.
func (svc *Service) distinctMemoryReaders(ctx context.Context, entryIDs map[string]bool) (uint32, error) {
	if len(entryIDs) == 0 {
		return 0, nil
	}
	rows, err := svc.Queries.ListMemoryReaders(ctx)
	if err != nil {
		return 0, fmt.Errorf("count the readers of the memory: %w", err)
	}
	seen := map[string]bool{}
	for _, row := range rows {
		if id, ok := strings.CutPrefix(row.ObjectID, seal.MemoryObjectPrefix); ok && entryIDs[id] && svc.Agents.HasAgent(row.AgentID) {
			seen[row.AgentID] = true
		}
	}
	return uint32(len(seen)), nil
}

// addHeldVersions says which version of each entry an agent has, and adds the entries that it has
// and does not get any more.
func (svc *Service) addHeldVersions(ctx context.Context, m memoryView, agentID string, resp *leapmuxv1.ListMemoryResponse, asked func(*leapmuxv1.MemoryEntryView) bool) error {
	row, err := svc.memoryAgent(ctx, agentID)
	if err != nil {
		return err
	}
	held, err := svc.sessionKnowledge(ctx, m.Model, row.ID)
	if err != nil {
		return err
	}
	listed := map[string]bool{}
	for _, view := range resp.GetEntries() {
		listed[view.GetEntryId()] = true
		known, knows := held.known.Objects[view.GetEntryId()]
		view.HeldChangeId, view.Lost = known.ChangeID, knows && view.GetDeleted()
	}
	for id, known := range held.known.Objects {
		view := m.presentEntry(id)
		if view == nil || listed[id] || !asked(view) {
			continue
		}
		view.HeldChangeId, view.Lost = known.ChangeID, true
		resp.Entries = append(resp.Entries, view)
	}
	return nil
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	default:
		return 1
	}
}

func (svc *Service) handleGetMemoryEntry(ctx context.Context, caller channel.Caller, r *leapmuxv1.GetMemoryEntryRequest, sender channel.ResponseWriter) {
	m, ok := svc.readMemory(ctx, caller, sender)
	if !ok {
		return
	}
	found := m.findEntries(r.GetEntryId())
	if len(found) == 0 {
		// The caller can know the entry from another machine.
		svc.refreshAccountStore(ctx)
		if m, ok = svc.readMemory(ctx, caller, sender); !ok {
			return
		}
		found = m.findEntries(r.GetEntryId())
	}
	switch len(found) {
	case 0:
		sendNotFoundError(sender, "This entry does not exist.")
		return
	case 1:
	default:
		sendProtoResponse(sender, &leapmuxv1.GetMemoryEntryResponse{Matches: found})
		return
	}
	resp := &leapmuxv1.GetMemoryEntryResponse{Entry: found[0]}
	if r.GetHistory() {
		resp.History = []*leapmuxv1.MemoryEntryView{resp.GetEntry()}
		versions, err := svc.AccountStore.Versions(ctx, seal.MemoryObjectPrefix+resp.GetEntry().GetEntryId())
		if err != nil {
			sendMemoryError(sender, "read the versions of an entry", err)
			return
		}
		for _, v := range memoryVersions(versions) {
			if v.ChangeID != resp.GetEntry().GetChangeId() && v.Entry() != nil {
				resp.History = append(resp.History, m.entryView(v))
			}
		}
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleExportMemory(ctx context.Context, caller channel.Caller, r *leapmuxv1.ExportMemoryRequest, sender channel.ResponseWriter) {
	m, ok := svc.readMemory(ctx, caller, sender)
	if !ok {
		return
	}
	stated, err := svc.withOwnWorkspace(ctx, caller, r.GetLevels())
	if err != nil {
		sendMemoryError(sender, "find a level of the memory", err)
		return
	}
	levels := make([]memory.Level, len(stated))
	for i, requested := range stated {
		if levels[i], err = svc.memoryLevel(ctx, requested); err != nil {
			sendMemoryError(sender, "find a level of the memory", err)
			return
		}
	}
	sendProtoResponse(sender, &leapmuxv1.ExportMemoryResponse{Markdown: memory.Export(m.Model, levels)})
}

func roleEntryCounts(m memoryView) map[string]uint32 {
	counts := map[string]uint32{}
	for _, e := range m.Entries() {
		if level, ok := memory.LevelOf(e.Entry().GetLevel()); ok && level.Kind == memory.LevelRole {
			counts[level.ID]++
		}
	}
	return counts
}

func (svc *Service) roleView(m memoryView, v memory.Version, running, entryCounts map[string]uint32) *leapmuxv1.MemoryRoleView {
	role := v.Object.GetMemoryRole()
	here := svc.roleMachine()
	allowed := make([]bool, len(role.GetAgents()))
	for i, a := range role.GetAgents() {
		allowed[i] = allowedHere(a, here)
	}
	view := &leapmuxv1.MemoryRoleView{
		RoleId:        v.ID(),
		Revision:      v.Object.GetRevision(),
		Role:          role,
		RunningAgents: running[v.ID()],
		ChangeId:      v.ChangeID,
		AllowedHere:   allowed,
		OnlyWorker:    onlyWorker(role),
		Deleted:       v.Object.GetDeleted(),
	}
	if !v.ChangedAt.IsZero() {
		view.ChangedAt = timestamppb.New(v.ChangedAt)
	}
	if entryCounts != nil {
		view.Entries = entryCounts[v.ID()]
	} else if !v.Object.GetDeleted() {
		for _, e := range m.Entries() {
			if level, ok := memory.LevelOf(e.Entry().GetLevel()); ok && level == (memory.Level{Kind: memory.LevelRole, ID: v.ID()}) {
				view.Entries++
			}
		}
	}
	return view
}

// runningAgentsByRole counts the agents of this Worker whose process runs.
func (svc *Service) runningAgentsByRole(ctx context.Context) (map[string]uint32, error) {
	rows, err := svc.Queries.ListOpenAgentsWithRole(ctx)
	if err != nil {
		return nil, err
	}
	running := map[string]uint32{}
	for _, row := range rows {
		if svc.Agents.HasAgent(row.ID) {
			running[row.RoleID]++
		}
	}
	return running, nil
}

func (svc *Service) handleListMemoryRoles(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListMemoryRolesRequest, sender channel.ResponseWriter) {
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		sendMemoryError(sender, "read the roles", err)
		return
	}
	m := svc.memoryOf(ctx, view)
	if err := m.admitsToRoles(caller); err != nil {
		sendMemoryError(sender, "read the roles", err)
		return
	}
	running, err := svc.runningAgentsByRole(ctx)
	if err != nil {
		sendMemoryError(sender, "count the agents of the roles", err)
		return
	}
	roles, file := svc.rolesOf(ctx, m, running, r.GetDirectory())
	if r.GetIncludeDeleted() {
		deletedByRoleBase := map[[2]string]uint32{}
		for _, e := range m.Deleted() {
			if e.Entry() == nil {
				continue
			}
			if lvl, ok := memory.LevelOf(e.Entry().GetLevel()); ok && lvl.Kind == memory.LevelRole {
				deletedByRoleBase[[2]string{lvl.ID, memory.BaseChangeID(e.ChangeID)}]++
			}
		}
		var deletedViews []*leapmuxv1.MemoryRoleView
		for _, v := range m.DeletedRoles() {
			rv := svc.roleView(m, v, running, nil)
			if noticeV, ok := m.NoticeFor(memory.RoleNoticeTarget(v.ID())); ok && noticeV.Object.GetMemoryNotice().GetKind() == leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED {
				rv.Entries = uint32(len(noticeV.Object.GetMemoryNotice().GetDeletedEntryIds()))
			} else {
				rv.Entries = deletedByRoleBase[[2]string{v.ID(), memory.BaseChangeID(v.ChangeID)}]
			}
			deletedViews = append(deletedViews, rv)
		}
		slices.SortStableFunc(deletedViews, func(a, b *leapmuxv1.MemoryRoleView) int {
			return cmp.Or(
				b.GetChangedAt().AsTime().Compare(a.GetChangedAt().AsTime()),
				strings.Compare(strings.ToLower(a.GetRole().GetName()), strings.ToLower(b.GetRole().GetName())),
			)
		})
		roles = append(roles, deletedViews...)
	}
	sendProtoResponse(sender, &leapmuxv1.ListMemoryRolesResponse{Roles: roles, File: file})
}

// ---------------------------------------------------------------------------
// Writing
// ---------------------------------------------------------------------------

// callerChangeID is what a caller can choose. A "." separates the number of a batch (see
// accountstore.Store.ChangeAll).
var callerChangeID = regexp.MustCompile(`^[A-Za-z0-9-]{1,48}$`)

// memoryRules returns the objects of a change. It runs on the goroutine of the account store, and
// again after a conflict. Each question that the change makes hopeless ends with it (memory.WithEnded).
type memoryRules func(memoryView) ([]*leapmuxv1.StoredObject, error)

// memoryBatchRules is memoryRules for a multi-batch changeMemoryAllAlwaysOn call. committed holds
// the outcomes of preceding batches ("<changeID>.1" .. "<changeID>.<n-1>").
type memoryBatchRules func(m memoryView, committed []accountstore.Outcome) ([]*leapmuxv1.StoredObject, error)

func outcomeVersion(outcome accountstore.Outcome, objectID string) (accountstore.Version, bool) {
	for _, v := range outcome.Versions {
		if v.Object.GetObjectId() == objectID {
			return v, true
		}
	}
	return accountstore.Version{}, false
}

func (svc *Service) memoryBuild(ctx context.Context, caller channel.Caller, rules memoryRules) accountstore.Build {
	return svc.memoryBuildWith(ctx, caller, memoryView.admits, rules)
}

func (svc *Service) memoryBuildWith(ctx context.Context, caller channel.Caller, admit func(memoryView, channel.Caller) error, rules memoryRules) accountstore.Build {
	return func(view accountstore.View) ([]*leapmuxv1.StoredObject, error) {
		m := svc.memoryOf(ctx, view)
		if err := admit(m, caller); err != nil {
			return nil, err
		}
		objects, err := rules(m)
		if err != nil {
			return nil, err
		}
		return memory.WithEnded(m.Model, objects), nil
	}
}

// changeMemory makes one change of the memory. A repeated changeID returns the first result.
//
// The caller can have read something that this machine does not have yet, such as an entry that the
// app got from another one. So the rules decide once more after a look at the Hub, before the caller
// reads that somebody changed it or that it does not exist.
func (svc *Service) changeMemory(ctx context.Context, caller channel.Caller, changeID string, rules memoryRules) (accountstore.Outcome, error) {
	return svc.changeMemoryWith(ctx, caller, changeID, memoryView.admits, rules)
}

// changeMemoryAlwaysOn commits an immediate change (no offline waiting) that also admits agent
// callers while Shared Memory is Off.
func (svc *Service) changeMemoryAlwaysOn(ctx context.Context, caller channel.Caller, changeID string, rules memoryRules) (accountstore.Outcome, error) {
	return svc.changeMemoryWith(ctx, caller, changeID, memoryView.admitsToRoles, notWaiting(rules))
}

// changeMemoryAllAlwaysOn commits a multi-batch immediate change (no offline waiting) that also
// admits agent callers while Shared Memory is Off.
func (svc *Service) changeMemoryAllAlwaysOn(ctx context.Context, caller channel.Caller, changeID string, rules memoryBatchRules) ([]accountstore.Outcome, error) {
	if !callerChangeID.MatchString(changeID) {
		return nil, errMemoryChangeID
	}
	ctx = context.WithoutCancel(ctx)
	build := func(view accountstore.View, committed []accountstore.Outcome) ([]*leapmuxv1.StoredObject, error) {
		m := svc.memoryOf(ctx, view)
		if err := m.admitsToRoles(caller); err != nil {
			return nil, err
		}
		if reason := m.store.WaitReason(); reason != nil {
			return nil, reason
		}
		objects, err := rules(m, committed)
		if err != nil {
			return nil, err
		}
		return memory.WithEnded(m.Model, objects), nil
	}
	outcomes, err := svc.AccountStore.ChangeAllBatches(ctx, changeID, build)
	if len(outcomes) == 0 && missesAChange(err) {
		svc.refreshAccountStore(ctx)
		outcomes, err = svc.AccountStore.ChangeAllBatches(ctx, changeID, build)
	}
	return outcomes, err
}

func (svc *Service) changeMemoryWith(ctx context.Context, caller channel.Caller, changeID string, admit func(memoryView, channel.Caller) error, rules memoryRules) (accountstore.Outcome, error) {
	if !callerChangeID.MatchString(changeID) {
		return accountstore.Outcome{}, errMemoryChangeID
	}
	// The app can close directly after the call, and the change must still arrive.
	ctx = context.WithoutCancel(ctx)
	build := svc.memoryBuildWith(ctx, caller, admit, rules)
	outcome, err := svc.AccountStore.Change(ctx, changeID, build)
	if missesAChange(err) {
		svc.refreshAccountStore(ctx)
		outcome, err = svc.AccountStore.Change(ctx, changeID, build)
	}
	return outcome, err
}

func (svc *Service) agentMemoryActor(ctx context.Context, caller channel.Caller) (memory.Actor, db.Agent, bool, error) {
	if len(caller.Agents) == 0 {
		return memory.Actor{}, db.Agent{}, false, nil
	}
	row, err := svc.memoryAgent(ctx, caller.Agents[0].ID)
	if err != nil {
		return memory.Actor{}, db.Agent{}, true, err
	}
	return memory.Actor{Agent: agentActor(row)}, row, true, nil
}

// errMemoryConflict: one change of a batch does not fit the present entry.
var errMemoryConflict = errors.New("an entry changed since the caller read it")

// missesAChange reports whether an error can come from a change that this machine did not read yet.
func missesAChange(err error) bool {
	var refusal *memory.Refusal
	return errors.Is(err, errMemoryConflict) || (errors.As(err, &refusal) && (refusal.Code == codes.Aborted || refusal.Code == codes.NotFound))
}

var (
	errMemoryChangeID    = &memory.Refusal{Code: codes.InvalidArgument, Text: `change_id must have 1 to 48 letters, digits, and "-".`}
	errOtherMemoryChange = &memory.Refusal{Code: codes.InvalidArgument, Text: "This change ID belongs to another change."}
)

// changeMemoryNow is changeMemory for everything except a new entry: it cannot wait for the Hub.
func (svc *Service) changeMemoryNow(ctx context.Context, caller channel.Caller, changeID string, rules memoryRules) error {
	_, err := svc.changeMemory(ctx, caller, changeID, notWaiting(rules))
	return err
}

// notWaiting refuses a change that the Hub cannot decide about now. The account store itself would
// let a new object wait, such as the first settings, and another machine could already have some.
func notWaiting(rules memoryRules) memoryRules {
	return func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		if reason := m.store.WaitReason(); reason != nil {
			return nil, reason
		}
		return rules(m)
	}
}

// addsOnly reports whether a call has only new entries, and changes of them.
func addsOnly(changes []*leapmuxv1.MemoryEntryChange) bool {
	added := map[string]bool{}
	for _, change := range changes {
		if change.GetAdd() != nil {
			added[change.GetEntryId()] = true
		} else if !added[change.GetEntryId()] {
			return false
		}
	}
	return true
}

func (svc *Service) handleChangeMemoryEntries(ctx context.Context, caller channel.Caller, r *leapmuxv1.ChangeMemoryEntriesRequest, sender channel.ResponseWriter) {
	const what = "change the shared memory"
	m, ok := svc.readMemory(ctx, caller, sender)
	if !ok {
		return
	}
	actor, source, changes, err := svc.prepareMemoryChanges(ctx, m, caller, r.GetFolder(), r.GetChanges())
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	var applied memory.Applied
	outcome, err := svc.changeMemory(ctx, caller, r.GetChangeId(), func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		if reason := m.store.WaitReason(); reason != nil && !addsOnly(changes) {
			return nil, reason
		}
		origins := source.origins(context.WithoutCancel(ctx), m, changes)
		if compared := svc.tidyComparedFor(caller); len(compared) > 0 {
			if origins == nil {
				origins = map[string]*leapmuxv1.MemoryOrigin{}
			}
			maps.Copy(origins, compared)
		}
		actor.Origins = origins
		if actor.Agent != nil {
			actor.Tidies = svc.tidyPrintedFor(caller)
		}
		var err error
		applied, err = memory.Apply(m.Model, actor, changes)
		if slices.ContainsFunc(applied.Results, func(r memory.ChangeResult) bool {
			return r.Outcome == leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_CONFLICT
		}) {
			return nil, errMemoryConflict
		}
		return applied.Objects, err
	})
	if actor.Agent != nil && err == nil && len(caller.Agents) > 0 && caller.Agents[0].ID == actor.Agent.GetAgentId() {
		svc.noteOwnMemoryWrites(context.WithoutCancel(ctx), actor.Agent.GetAgentId(), outcome.Versions)
	}
	conflict := errors.Is(err, errMemoryConflict)
	if err != nil && !conflict {
		sendMemoryError(sender, what, err)
		return
	}
	// The change is saved also when the user turned the memory off meanwhile, so this reads for nobody.
	if m, ok = svc.readMemory(ctx, channel.Caller{}, sender); !ok {
		return
	}
	resp := &leapmuxv1.ChangeMemoryEntriesResponse{Results: make([]*leapmuxv1.MemoryChangeResult, len(changes))}
	if conflict {
		for i, result := range applied.Results {
			resp.Results[i] = &leapmuxv1.MemoryChangeResult{Outcome: result.Outcome, Entry: m.presentEntry(changes[i].GetEntryId())}
		}
		sendProtoResponse(sender, resp)
		return
	}
	for i, change := range changes {
		if resp.Results[i], err = svc.memoryChangeResult(ctx, m, outcome, change.GetEntryId()); err != nil {
			sendMemoryError(sender, "read a saved entry", err)
			return
		}
	}
	if slices.ContainsFunc(changes, func(c *leapmuxv1.MemoryEntryChange) bool { return c.GetSetPassage() != nil }) {
		svc.lookForMemoryPassages() // The default branch can hold the passage already.
	}
	if len(outcome.Versions) > 0 && !slices.ContainsFunc(resp.GetResults(), func(r *leapmuxv1.MemoryChangeResult) bool {
		entryID := r.GetEntry().GetEntryId()
		noticeObjID := seal.MemoryObjectPrefix + memory.NoticeObjectID(memory.NoticeID(memory.EntryNoticeTarget(entryID)))
		return slices.ContainsFunc(outcome.Versions, func(v accountstore.Version) bool {
			objID := v.Object.GetObjectId()
			return objID == seal.MemoryObjectPrefix+entryID || objID == noticeObjID
		})
	}) {
		sendMemoryError(sender, what, errOtherMemoryChange)
		return
	}
	sendProtoResponse(sender, resp)
}

// memoryChangeResult reads what a change did to an entry out of the stored objects, so a repeated
// call gets the same answer as the first one.
func (svc *Service) memoryChangeResult(ctx context.Context, m memoryView, outcome accountstore.Outcome, entryID string) (*leapmuxv1.MemoryChangeResult, error) {
	for _, stored := range outcome.Versions {
		v := memoryVersion(stored)
		if v.Entry() == nil || v.ID() != entryID {
			continue
		}
		result := &leapmuxv1.MemoryChangeResult{Outcome: leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_SAVED, Entry: m.entryView(v)}
		if before := v.Object.GetReplacesChangeId(); before != "" {
			versions, err := svc.AccountStore.Versions(ctx, v.Object.GetObjectId())
			if err != nil {
				return nil, err
			}
			if i := slices.IndexFunc(versions, func(v accountstore.Version) bool { return v.ChangeID == before }); i >= 0 {
				result.PreviousText = versions[i].Object.GetMemoryEntry().GetText()
			}
		}
		return result, nil
	}
	present := m.presentEntry(entryID)
	return &leapmuxv1.MemoryChangeResult{
		Outcome: leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_SAVED, Entry: present, PreviousText: present.GetEntry().GetText(),
	}, nil
}

func (svc *Service) handleSetMemoryInstructions(ctx context.Context, caller channel.Caller, r *leapmuxv1.SetMemoryInstructionsRequest, sender channel.ResponseWriter) {
	const what = "save the instructions"
	actor, row, isAgent, err := svc.agentMemoryActor(ctx, caller)
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	var level memory.Level
	if isAgent {
		m, ok := svc.readMemoryForRolesWithoutReaders(ctx, caller, sender)
		if !ok {
			return
		}
		var levels memory.AgentLevels
		level, levels, err = svc.resolveAgentInstructionsLevel(ctx, m, row, r.GetLevel())
		if err != nil {
			sendMemoryError(sender, what, err)
			return
		}
		actor.Levels = levels
	} else {
		level, err = svc.memoryLevelToStore(ctx, r.GetLevel())
		if err != nil {
			sendMemoryError(sender, what, err)
			return
		}
	}
	outcome, err := svc.changeMemoryAlwaysOn(ctx, caller, r.GetChangeId(), func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		return memory.SetInstructions(m.Model, actor, level.Proto(), r.GetExpectedChangeId(), r.GetText())
	})
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	if len(outcome.Versions) > 0 {
		noticeObjID := seal.MemoryObjectPrefix + memory.NoticeObjectID(memory.NoticeID(memory.InstructionsNoticeTarget(level.Proto())))
		if !slices.ContainsFunc(outcome.Versions, func(v accountstore.Version) bool {
			if v.Object.GetObjectId() == noticeObjID {
				return true
			}
			if inst := v.Object.GetMemoryInstructions(); inst != nil {
				if lvl, ok := memory.LevelOf(inst.GetLevel()); ok && lvl == level {
					return true
				}
			}
			return false
		}) {
			sendMemoryError(sender, what, errOtherMemoryChange)
			return
		}
	}
	if m, ok := svc.readMemoryForRolesWithoutReaders(ctx, caller, sender); ok {
		resp := &leapmuxv1.SetMemoryInstructionsResponse{}
		if !isAgent || m.Enabled() {
			resp.Instructions = m.instructionsView(level)
		}
		sendProtoResponse(sender, resp)
	}
}

// handleMarkMemorySeen says that the user saw every change up to a time. No answer depends on it,
// so the call has no change ID.
func (svc *Service) handleMarkMemorySeen(ctx context.Context, caller channel.Caller, r *leapmuxv1.MarkMemorySeenRequest, sender channel.ResponseWriter) {
	err := svc.changeMemoryNow(ctx, caller, id.Generate(), func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		until := r.GetSeenUntil().AsTime()
		if hub := m.store.HubTime(); until.After(hub) {
			until = hub // A later change would never show as new.
		}
		return memory.MarkSeen(m.Model, until), nil
	})
	if err != nil {
		sendMemoryError(sender, "mark the memory as seen", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.MarkMemorySeenResponse{})
}

func (svc *Service) handleSetMemorySettings(ctx context.Context, caller channel.Caller, r *leapmuxv1.SetMemorySettingsRequest, sender channel.ResponseWriter) {
	const what = "change the settings of the memory"
	actor, _, _, err := svc.agentMemoryActor(ctx, caller)
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	outcome, err := svc.changeMemoryAlwaysOn(ctx, caller, r.GetChangeId(), func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		return memory.SetSettings(m.Model, actor, r.Enabled)
	})
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	if len(outcome.Versions) > 0 {
		settingsObjID := seal.MemoryObjectPrefix + memory.SettingsID
		noticeObjID := seal.MemoryObjectPrefix + memory.NoticeObjectID(memory.NoticeIDSettings)
		if !slices.ContainsFunc(outcome.Versions, func(v accountstore.Version) bool {
			oid := v.Object.GetObjectId()
			return oid == settingsObjID || oid == noticeObjID
		}) {
			sendMemoryError(sender, what, errOtherMemoryChange)
			return
		}
	}
	if m, ok := svc.readMemoryForRolesWithoutReaders(ctx, caller, sender); ok {
		sendProtoResponse(sender, &leapmuxv1.SetMemorySettingsResponse{
			State: svc.memoryState(m),
		})
	}
}

func (svc *Service) handleLinkMemoryRepositories(ctx context.Context, caller channel.Caller, r *leapmuxv1.LinkMemoryRepositoriesRequest, sender channel.ResponseWriter) {
	const what = "link repositories"
	keys := make([]string, len(r.GetRepositories()))
	for i, repository := range r.GetRepositories() {
		var err error
		if keys[i], err = svc.memoryRepositoryToStore(ctx, repository); err != nil {
			sendMemoryError(sender, what, err)
			return
		}
	}
	if len(keys) < 2 {
		sendInvalidArgument(sender, "Give two different repositories.")
		return
	}
	err := svc.changeMemoryNow(ctx, caller, r.GetChangeId(), func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		return memory.Link(m.Model, keys)
	})
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	if m, ok := svc.readMemory(ctx, caller, sender); ok {
		sendProtoResponse(sender, &leapmuxv1.LinkMemoryRepositoriesResponse{RepositoryKeys: slices.Sorted(slices.Values(m.LinkedRepositories(keys[0])))})
	}
}

func (svc *Service) handleUnlinkMemoryRepository(ctx context.Context, caller channel.Caller, r *leapmuxv1.UnlinkMemoryRepositoryRequest, sender channel.ResponseWriter) {
	level, err := svc.memoryLevel(ctx, r.GetRepository())
	if err == nil && level.Kind != memory.LevelRepository {
		err = errNoRepository
	}
	if err == nil {
		err = svc.changeMemoryNow(ctx, caller, r.GetChangeId(), func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
			return memory.Unlink(m.Model, level.ID)
		})
	}
	if err != nil {
		sendMemoryError(sender, "separate a repository", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.UnlinkMemoryRepositoryResponse{})
}

func (svc *Service) handleSaveMemoryRole(ctx context.Context, caller channel.Caller, r *leapmuxv1.SaveMemoryRoleRequest, sender channel.ResponseWriter) {
	const what = "save a role"
	actor, _, _, err := svc.agentMemoryActor(ctx, caller)
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	outcome, err := svc.changeMemoryAlwaysOn(ctx, caller, r.GetChangeId(), func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		return memory.SaveRole(m.Model, actor, r.GetRoleId(), r.GetExpectedChangeId(), r.GetRole())
	})
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	if len(outcome.Versions) > 0 {
		roleObjID := seal.MemoryObjectPrefix + r.GetRoleId()
		noticeObjID := seal.MemoryObjectPrefix + memory.NoticeObjectID(memory.NoticeID(memory.RoleNoticeTarget(r.GetRoleId())))
		if !slices.ContainsFunc(outcome.Versions, func(v accountstore.Version) bool {
			oid := v.Object.GetObjectId()
			return oid == roleObjID || oid == noticeObjID
		}) {
			sendMemoryError(sender, what, errOtherMemoryChange)
			return
		}
	}
	m, ok := svc.readMemoryForRolesWithoutReaders(ctx, caller, sender)
	if !ok {
		return
	}
	running, err := svc.runningAgentsByRole(ctx)
	if err != nil {
		sendMemoryError(sender, "count the agents of the roles", err)
		return
	}
	v, ok := m.Object(r.GetRoleId())
	if !ok || v.Object.GetMemoryRole() == nil {
		sendMemoryError(sender, what, errOtherMemoryChange)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.SaveMemoryRoleResponse{
		Role: svc.roleView(m, v, running, nil),
	})
}

func (svc *Service) handleDeleteMemoryRole(ctx context.Context, caller channel.Caller, r *leapmuxv1.DeleteMemoryRoleRequest, sender channel.ResponseWriter) {
	const what = "delete a role"
	actor, _, _, err := svc.agentMemoryActor(ctx, caller)
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	outcomes, err := svc.changeMemoryAllAlwaysOn(ctx, caller, r.GetChangeId(), func(m memoryView, committed []accountstore.Outcome) ([]*leapmuxv1.StoredObject, error) {
		if len(committed) == 0 {
			return memory.DeleteRole(m.Model, actor, r.GetRoleId(), r.GetExpectedChangeId())
		}
		batch1Role, hasRole := outcomeVersion(committed[0], seal.MemoryObjectPrefix+r.GetRoleId())
		if !hasRole || !batch1Role.Object.GetDeleted() {
			return nil, errOtherMemoryChange
		}
		v, ok := m.Object(r.GetRoleId())
		if !ok || !v.Object.GetDeleted() || v.ChangeID != committed[0].ChangeID {
			// Batch 1 already committed, and another caller concurrently restored the role before Batch 2 ran.
			return nil, memory.ErrChanged
		}
		return memory.DeleteRoleEntries(m.Model, actor, r.GetRoleId()), nil
	})
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	resp := &leapmuxv1.DeleteMemoryRoleResponse{}
	for _, outcome := range outcomes {
		for _, v := range outcome.Versions {
			if v.Object.GetMemoryEntry() != nil && v.Object.GetDeleted() {
				resp.DeletedEntries++
			}
		}
	}
	sendProtoResponse(sender, resp)
}

// timeOf returns the zero time for an absent timestamp.
func timeOf(at *timestamppb.Timestamp) time.Time {
	if at == nil {
		return time.Time{}
	}
	return at.AsTime()
}
