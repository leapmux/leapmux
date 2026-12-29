package service

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const (
	defaultNoticeVersionsPageSize = 20
	maxNoticeVersionsPageSize     = 100
	getNoticeNewestVersionsLimit  = 19
)

func isAgentHiddenNoticeWhileOff(target *leapmuxv1.MemoryNoticeTarget) bool {
	return target.GetEntryId() != "" || target.GetInstructionsLevel() != nil
}

// isSuppressedDeletedRoleEntryNotice reports whether a live per-entry notice belongs to a role that
// is currently deleted; such notices stay hidden while the role is deleted and resurface if restored.
func isSuppressedDeletedRoleEntryNotice(m memoryView, n *leapmuxv1.MemoryNotice) bool {
	if n.GetTarget().GetEntryId() == "" {
		return false
	}
	if lvl, ok := memory.LevelOf(n.GetEntryLevel()); ok && lvl.Kind == memory.LevelRole {
		return m.store.IsDeleted(seal.MemoryObjectPrefix + lvl.ID)
	}
	return false
}

func (svc *Service) roleCountsForNotices(ctx context.Context, m memoryView, needed bool, sender channel.ResponseWriter) (map[string]uint32, map[string]uint32, bool) {
	if !needed {
		return nil, nil, true
	}
	running, err := svc.runningAgentsByRole(ctx)
	if err != nil {
		sendMemoryError(sender, "count the agents of the roles", err)
		return nil, nil, false
	}
	return running, roleEntryCounts(m), true
}

func (svc *Service) noticeSummary(m memoryView, n *leapmuxv1.MemoryNotice, hist memory.NoticeHistory) string {
	switch t := n.GetTarget().GetTarget().(type) {
	case *leapmuxv1.MemoryNoticeTarget_RoleId:
		name := n.GetTargetLabel()
		if rv, ok := m.Object(t.RoleId); ok && rv.Object.GetMemoryRole().GetName() != "" {
			name = rv.Object.GetMemoryRole().GetName()
		}
		if name == "" {
			name = t.RoleId
		}
		switch n.GetKind() {
		case leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CREATED:
			return fmt.Sprintf("Created role “%s”", name)
		case leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED:
			if count := len(n.GetDeletedEntryIds()); count > 0 {
				noun := "entries"
				if count == 1 {
					noun = "entry"
				}
				return fmt.Sprintf("Deleted role “%s” and %d %s", name, count, noun)
			}
			return fmt.Sprintf("Deleted role “%s”", name)
		default:
			if diffs := hist.NetDifferences(); len(diffs) > 0 {
				labels := make([]string, 0, len(diffs))
				for _, d := range diffs {
					labels = append(labels, d.GetLabel())
				}
				return fmt.Sprintf("Changed %s on “%s”", strings.Join(labels, ", "), name)
			}
			return fmt.Sprintf("Changed role “%s”", name)
		}
	case *leapmuxv1.MemoryNoticeTarget_EntryId:
		title := n.GetTargetLabel()
		if ev, ok := m.Object(t.EntryId); ok && ev.Entry().GetTitle() != "" {
			title = ev.Entry().GetTitle()
		}
		if title == "" {
			title = t.EntryId
		}
		switch n.GetKind() {
		case leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CREATED:
			return fmt.Sprintf("Saved “%s”", title)
		case leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED:
			return fmt.Sprintf("Deleted “%s”", title)
		default:
			return fmt.Sprintf("Changed “%s”", title)
		}
	case *leapmuxv1.MemoryNoticeTarget_InstructionsLevel:
		lvl, _ := memory.LevelOf(t.InstructionsLevel)
		label := "instructions"
		switch lvl.Kind {
		case memory.LevelUser:
			label = "instructions for every agent"
		case memory.LevelRepository:
			label = "instructions for " + lvl.ID
		case memory.LevelWorkspace:
			if title := workspaceTitleIn(m.store, lvl.ID); title != "" {
				label = "instructions for " + title
			} else {
				label = "workspace instructions"
			}
		default:
		}
		presentText := m.InstructionsOf(lvl).Text
		switch {
		case presentText == "":
			return "Cleared " + label
		case len(hist.EarlierVersions) > 0 && hist.EarlierVersions[0].InstructionsText == "":
			return "Added " + label
		default:
			return "Changed " + label
		}
	case *leapmuxv1.MemoryNoticeTarget_Settings:
		if diffs := hist.NetDifferences(); len(diffs) > 0 {
			return fmt.Sprintf("Shared memory: %s → %s", diffs[0].GetOldValue(), diffs[0].GetNewValue())
		}
		if m.Enabled() {
			return "Shared memory: On"
		}
		return "Shared memory: Off"
	case *leapmuxv1.MemoryNoticeTarget_LaunchDefaults:
		if diffs := hist.NetDifferences(); len(diffs) > 0 {
			labels := make([]string, 0, len(diffs))
			for _, d := range diffs {
				labels = append(labels, d.GetLabel())
			}
			return "Changed " + strings.Join(labels, ", ")
		}
		return "Changed launch defaults"
	default:
		return "Changed shared memory"
	}
}

func (svc *Service) buildNoticeView(
	m memoryView,
	noticeV memory.Version,
	running, entryCounts map[string]uint32,
) (*leapmuxv1.MemoryNoticeView, memory.NoticeHistory, error) {
	notice := noticeV.Object.GetMemoryNotice()
	hist, err := memory.BuildNoticeHistory(m.Model, noticeV)
	if err != nil {
		return nil, memory.NoticeHistory{}, err
	}
	view := &leapmuxv1.MemoryNoticeView{
		NoticeId:        memory.ExternalNoticeID(noticeV.ID()),
		Revision:        noticeV.Object.GetRevision(),
		ChangeId:        noticeV.ChangeID,
		Notice:          notice,
		EarlierVersions: uint32(len(hist.EarlierVersions)),
		BaselineExpired: hist.BaselineExpired,
		DeletedEntries:  uint32(len(notice.GetDeletedEntryIds())),
		Summary:         svc.noticeSummary(m, notice, hist),
	}
	switch t := notice.GetTarget().GetTarget().(type) {
	case *leapmuxv1.MemoryNoticeTarget_EntryId:
		if p := m.presentEntry(t.EntryId); p != nil {
			view.PresentTarget = &leapmuxv1.MemoryNoticeView_PresentEntry{PresentEntry: p}
		}
	case *leapmuxv1.MemoryNoticeTarget_RoleId:
		if rv, ok := m.Object(t.RoleId); ok && rv.Object.GetMemoryRole() != nil {
			roleView := svc.roleView(m, rv, running, entryCounts)
			if rv.Object.GetDeleted() {
				roleView.Entries = uint32(len(notice.GetDeletedEntryIds()))
			}
			view.PresentTarget = &leapmuxv1.MemoryNoticeView_PresentRole{PresentRole: roleView}
			if !rv.Object.GetDeleted() {
				view.HasPermissionWarning, view.PermissionWarning = memory.RolePermissionWarning(rv.Object.GetMemoryRole())
			}
		}
	case *leapmuxv1.MemoryNoticeTarget_InstructionsLevel:
		if lvl, ok := memory.LevelOf(t.InstructionsLevel); ok {
			view.PresentTarget = &leapmuxv1.MemoryNoticeView_PresentInstructions{
				PresentInstructions: m.instructionsView(lvl),
			}
		}
	case *leapmuxv1.MemoryNoticeTarget_Settings:
		sv, _ := m.SettingsVersion()
		view.PresentTarget = &leapmuxv1.MemoryNoticeView_PresentSettings{
			PresentSettings: &leapmuxv1.MemorySettingsView{
				Settings: &leapmuxv1.MemorySettings{Enabled: m.Enabled()},
				Revision: sv.Object.GetRevision(),
				ChangeId: sv.ChangeID,
			},
		}
	case *leapmuxv1.MemoryNoticeTarget_LaunchDefaults:
		dv, _ := m.LaunchDefaultsVersion()
		defaults := m.LaunchDefaults()
		view.PresentTarget = &leapmuxv1.MemoryNoticeView_PresentLaunchDefaults{
			PresentLaunchDefaults: &leapmuxv1.LaunchDefaultsView{
				Defaults: defaults,
				Revision: dv.Object.GetRevision(),
				ChangeId: dv.ChangeID,
			},
		}
		view.HasPermissionWarning, view.PermissionWarning = memory.LaunchDefaultsPermissionWarning(defaults)
	}
	return view, hist, nil
}

func (svc *Service) handleListMemoryNotices(ctx context.Context, caller channel.Caller, _ *leapmuxv1.ListMemoryNoticesRequest, sender channel.ResponseWriter) {
	m, ok := svc.readMemoryForRoles(ctx, caller, sender)
	if !ok {
		return
	}
	isAgent := len(caller.Agents) > 0
	rawNotices := m.Notices()
	if len(rawNotices) > 0 {
		if err := m.versions.preloadAll(ctx); err != nil {
			sendMemoryError(sender, "read memory notices", err)
			return
		}
	}
	hasRoleNotice := slices.ContainsFunc(rawNotices, func(v memory.Version) bool {
		return v.Object.GetMemoryNotice().GetTarget().GetRoleId() != ""
	})
	running, entryCounts, ok := svc.roleCountsForNotices(ctx, m, hasRoleNotice, sender)
	if !ok {
		return
	}
	resp := &leapmuxv1.ListMemoryNoticesResponse{}
	for _, v := range rawNotices {
		n := v.Object.GetMemoryNotice()
		if isAgent && !m.Enabled() && isAgentHiddenNoticeWhileOff(n.GetTarget()) {
			continue
		}
		if isSuppressedDeletedRoleEntryNotice(m, n) {
			continue
		}
		view, _, err := svc.buildNoticeView(m, v, running, entryCounts)
		if err != nil {
			sendMemoryError(sender, "read a memory notice", err)
			return
		}
		resp.Notices = append(resp.Notices, view)
	}
	slices.SortStableFunc(resp.Notices, func(a, b *leapmuxv1.MemoryNoticeView) int {
		return cmp.Or(
			b.GetNotice().GetChangedAt().AsTime().Compare(a.GetNotice().GetChangedAt().AsTime()),
			cmp.Compare(a.GetNoticeId(), b.GetNoticeId()),
		)
	})
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleGetMemoryNotice(ctx context.Context, caller channel.Caller, r *leapmuxv1.GetMemoryNoticeRequest, sender channel.ResponseWriter) {
	m, ok := svc.readMemoryForRoles(ctx, caller, sender)
	if !ok {
		return
	}
	noticeID := memory.NormalizeNoticeID(r.GetNoticeId())
	v, found := m.Notice(noticeID)
	if !found {
		svc.refreshAccountStore(ctx)
		if m, ok = svc.readMemoryForRoles(ctx, caller, sender); !ok {
			return
		}
		v, found = m.Notice(noticeID)
	}
	if !found {
		sendNotFoundError(sender, "This memory notice does not exist.")
		return
	}
	n := v.Object.GetMemoryNotice()
	if isSuppressedDeletedRoleEntryNotice(m, n) {
		sendNotFoundError(sender, "This memory notice does not exist.")
		return
	}
	if len(caller.Agents) > 0 && !m.Enabled() && isAgentHiddenNoticeWhileOff(n.GetTarget()) {
		sendMemoryError(sender, "read a memory notice", memory.ErrOff)
		return
	}
	running, entryCounts, ok := svc.roleCountsForNotices(ctx, m, n.GetTarget().GetRoleId() != "", sender)
	if !ok {
		return
	}
	view, hist, err := svc.buildNoticeView(m, v, running, entryCounts)
	if err != nil {
		sendMemoryError(sender, "read a memory notice", err)
		return
	}
	// Return up to the 19 newest earlier versions + Version 1 (descending by number).
	all := hist.EarlierVersions
	var selected []*leapmuxv1.MemoryNoticeEarlierVersion
	if len(all) <= getNoticeNewestVersionsLimit+1 {
		selected = make([]*leapmuxv1.MemoryNoticeEarlierVersion, 0, len(all))
		for _, item := range slices.Backward(all) {
			selected = append(selected, item.Version)
		}
	} else {
		selected = make([]*leapmuxv1.MemoryNoticeEarlierVersion, 0, getNoticeNewestVersionsLimit+1)
		for i := len(all) - 1; i >= len(all)-getNoticeNewestVersionsLimit; i-- {
			selected = append(selected, all[i].Version)
		}
		selected = append(selected, all[0].Version)
	}
	sendProtoResponse(sender, &leapmuxv1.GetMemoryNoticeResponse{
		Notice:           view,
		EarlierVersions:  selected,
		TotalDifferences: hist.TotalDifferences,
	})
}

func (svc *Service) handleListMemoryNoticeVersions(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListMemoryNoticeVersionsRequest, sender channel.ResponseWriter) {
	m, ok := svc.readMemoryForRolesWithoutReaders(ctx, caller, sender)
	if !ok {
		return
	}
	noticeID := memory.NormalizeNoticeID(r.GetNoticeId())
	v, found := m.Notice(noticeID)
	if !found {
		sendNotFoundError(sender, "This memory notice does not exist.")
		return
	}
	n := v.Object.GetMemoryNotice()
	if isSuppressedDeletedRoleEntryNotice(m, n) {
		sendNotFoundError(sender, "This memory notice does not exist.")
		return
	}
	if len(caller.Agents) > 0 && !m.Enabled() && isAgentHiddenNoticeWhileOff(n.GetTarget()) {
		sendMemoryError(sender, "read versions of a memory notice", memory.ErrOff)
		return
	}
	hist, err := memory.BuildNoticeHistory(m.Model, v)
	if err != nil {
		sendMemoryError(sender, "read versions of a memory notice", err)
		return
	}
	pageSize := int(r.GetPageSize())
	if pageSize <= 0 {
		pageSize = defaultNoticeVersionsPageSize
	}
	if pageSize > maxNoticeVersionsPageSize {
		pageSize = maxNoticeVersionsPageSize
	}
	before := r.GetBeforeVersion()
	var filtered []*leapmuxv1.MemoryNoticeEarlierVersion
	for _, item := range slices.Backward(hist.EarlierVersions) {
		ev := item.Version
		if before > 0 && ev.GetNumber() >= before {
			continue
		}
		filtered = append(filtered, ev)
	}
	hasMore := len(filtered) > pageSize
	if hasMore {
		filtered = filtered[:pageSize]
	}
	sendProtoResponse(sender, &leapmuxv1.ListMemoryNoticeVersionsResponse{
		Versions: filtered,
		HasMore:  hasMore,
	})
}

func (svc *Service) handleSetMemoryNotice(ctx context.Context, caller channel.Caller, r *leapmuxv1.SetMemoryNoticeRequest, sender channel.ResponseWriter) {
	const what = "update a memory notice"
	noticeID := memory.NormalizeNoticeID(r.GetNoticeId())
	var dismiss bool
	var snooze *leapmuxv1.MemoryNoticeSnooze
	switch a := r.GetAction().(type) {
	case *leapmuxv1.SetMemoryNoticeRequest_Dismiss:
		dismiss = true
	case *leapmuxv1.SetMemoryNoticeRequest_Snooze:
		snooze = a.Snooze
	default:
		sendInvalidArgument(sender, "Choose dismiss or snooze.")
		return
	}

	if dismiss && memory.IsRoleNoticeID(noticeID) {
		_, err := svc.changeMemoryAllAlwaysOn(ctx, caller, r.GetChangeId(), func(m memoryView, committed []accountstore.Outcome) ([]*leapmuxv1.StoredObject, error) {
			if len(committed) == 0 {
				return memory.SetNoticeAction(m.Model, noticeID, r.GetExpectedChangeId(), true, nil)
			}
			noticeObjID := memory.NoticeObjectID(noticeID)
			batch1Notice, hasNotice := outcomeVersion(committed[0], seal.MemoryObjectPrefix+noticeObjID)
			if !hasNotice || !batch1Notice.Object.GetDeleted() {
				return nil, errOtherMemoryChange
			}
			noticeV, ok := m.Object(noticeObjID)
			// Stop if another caller modified the notice after Batch 1 or restored the role.
			if !ok || !noticeV.Object.GetDeleted() || noticeV.ChangeID != committed[0].ChangeID {
				return nil, nil
			}
			n := noticeV.Object.GetMemoryNotice()
			roleID := n.GetTarget().GetRoleId()
			if n.GetKind() == leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED && roleID != "" && m.store.IsDeleted(seal.MemoryObjectPrefix+roleID) {
				return memory.DeleteRoleEntryNotices(m.Model, roleID, contracts.MemoryLimitsObjectsPerChange), nil
			}
			return nil, nil
		})
		if err != nil {
			sendMemoryError(sender, what, err)
			return
		}
		sendProtoResponse(sender, &leapmuxv1.SetMemoryNoticeResponse{})
		return
	}

	outcome, err := svc.changeMemoryAlwaysOn(ctx, caller, r.GetChangeId(), func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		return memory.SetNoticeAction(m.Model, noticeID, r.GetExpectedChangeId(), dismiss, snooze)
	})
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	resp := &leapmuxv1.SetMemoryNoticeResponse{}
	if !dismiss && len(outcome.Versions) > 0 {
		resp.ChangeId = outcome.Versions[0].ChangeID
	}
	sendProtoResponse(sender, resp)
}

type roleRestoreParams struct {
	roleID           string
	noticeID         string // non-empty when invoked via RestoreMemoryNoticeTarget
	expectedChangeID string
	restoreChangeID  string
	version          uint32
	changeID         string
}

// runRoleRestore executes Plan §4.3 / §4.4 Step 3 multi-batch role restoration (or re-deletion when
// restoring a deleted baseline) via changeMemoryAllAlwaysOn.
func (svc *Service) runRoleRestore(ctx context.Context, caller channel.Caller, actor memory.Actor, p roleRestoreParams) (string, uint32, uint32, error) {
	var (
		resolvedRoleID     = p.roleID
		capturedCandidates []string
	)
	outcomes, err := svc.changeMemoryAllAlwaysOn(ctx, caller, p.changeID, func(m memoryView, committed []accountstore.Outcome) ([]*leapmuxv1.StoredObject, error) {
		roleID := p.roleID
		var noticeObjID string
		var noticeV memory.Version
		var hasNoticeObj bool
		if p.noticeID != "" {
			noticeObjID = memory.NoticeObjectID(p.noticeID)
			noticeV, hasNoticeObj = m.Object(noticeObjID)
			if !hasNoticeObj || noticeV.Object.GetMemoryNotice() == nil {
				return nil, &memory.Refusal{Code: codes.NotFound, Text: "This memory notice does not exist."}
			}
			roleID = noticeV.Object.GetMemoryNotice().GetTarget().GetRoleId()
			if roleID == "" {
				return nil, &memory.Refusal{Code: codes.NotFound, Text: "This memory notice does not exist."}
			}
		} else {
			noticeObjID = memory.NoticeObjectID(memory.NoticeID(memory.RoleNoticeTarget(roleID)))
			noticeV, hasNoticeObj = m.Object(noticeObjID)
		}
		resolvedRoleID = roleID
		present, hasPresent := m.Object(roleID)

		if len(committed) > 0 {
			batch1ChangeID := committed[0].ChangeID
			_, wroteRole := outcomeVersion(committed[0], seal.MemoryObjectPrefix+roleID)
			_, wroteNotice := outcomeVersion(committed[0], seal.MemoryObjectPrefix+noticeObjID)
			if !wroteRole && !wroteNotice {
				return nil, errOtherMemoryChange
			}
			// Notice-only Batch 1 completion (e.g. net-zero X -> Y -> X or already-deleted baseline).
			if !wroteRole {
				return nil, nil
			}
			// Concurrent modification guard between Batch 1 and Batch 2.
			if !hasPresent || present.ChangeID != batch1ChangeID {
				return nil, memory.ErrChanged
			}
			// Batch 2+ re-delete continuation (restoring a deleted baseline on a role with >200 entries).
			if present.Object.GetDeleted() {
				return memory.DeleteRoleEntries(m.Model, actor, roleID), nil
			}
			// Batch 2+ normal restore continuation.
			roleHistoryRaw, err := m.versions.load(seal.MemoryObjectPrefix + roleID)
			if err != nil {
				return nil, err
			}
			replaces := present.Object.GetReplacesChangeId()
			idx := slices.IndexFunc(roleHistoryRaw, func(v memory.Version) bool { return v.ChangeID == replaces })
			if idx < 0 || !roleHistoryRaw[idx].Object.GetDeleted() {
				return nil, nil
			}
			noticeHistoryRaw, err := m.versions.load(seal.MemoryObjectPrefix + noticeObjID)
			if err != nil {
				return nil, err
			}
			// Recover candidateEntryIDs deterministically from synced history.
			candidates := candidateRoleEntriesFromHistory(m, roleID, roleHistoryRaw[idx].ChangeID, noticeHistoryRaw, batch1ChangeID)
			if len(capturedCandidates) == 0 {
				capturedCandidates = candidates
			}
			return memory.RestoreRoleEntries(m.Model, actor, roleID, candidates), nil
		}

		// Batch 1 validation.
		if p.noticeID != "" {
			if !hasNoticeObj || noticeV.Object.GetDeleted() {
				return nil, &memory.Refusal{Code: codes.NotFound, Text: "This memory notice does not exist."}
			}
			if p.expectedChangeID != "" && noticeV.ChangeID != p.expectedChangeID {
				return nil, memory.ErrChanged
			}
		} else {
			if !hasPresent || present.Object.GetMemoryRole() == nil {
				return nil, &memory.Refusal{Code: codes.NotFound, Text: "This role does not exist."}
			}
			if p.expectedChangeID != "" && present.ChangeID != p.expectedChangeID {
				return nil, memory.ErrChanged
			}
		}
		if !hasPresent || present.Object.GetMemoryRole() == nil {
			return nil, &memory.Refusal{Code: codes.NotFound, Text: "This role does not exist."}
		}

		roleHistoryRaw, err := m.versions.load(seal.MemoryObjectPrefix + roleID)
		if err != nil {
			return nil, err
		}
		roleHistory := memory.SortVersionsAsc(roleHistoryRaw)
		var liveNotice memory.Version
		hasLiveNotice := hasNoticeObj && !noticeV.Object.GetDeleted() && noticeV.Object.GetMemoryNotice() != nil
		if hasLiveNotice {
			liveNotice = noticeV
		}

		targetVersion, err := resolveRoleTargetVersion(m, present, liveNotice, hasLiveNotice, roleHistory, p.restoreChangeID, p.version, p.noticeID != "")
		if err != nil {
			return nil, err
		}

		var candidates []string
		if !targetVersion.Object.GetDeleted() && present.Object.GetDeleted() {
			candidates = memory.DeletedRoleEntryIDs(m.Model, roleID, memory.BaseChangeID(present.ChangeID))
		}
		capturedCandidates = candidates
		return memory.RestoreRole(m.Model, actor, roleID, "", targetVersion, candidates)
	})
	if err != nil {
		return resolvedRoleID, 0, 0, err
	}

	var restored uint32
	for _, outcome := range outcomes {
		for _, v := range outcome.Versions {
			if v.Object.GetMemoryEntry() != nil && !v.Object.GetDeleted() {
				restored++
			}
		}
	}
	var skipped uint32
	if len(capturedCandidates) > 0 && int(restored) < len(capturedCandidates) {
		skipped = uint32(len(capturedCandidates) - int(restored))
	}
	return resolvedRoleID, restored, skipped, nil
}

func candidateRoleEntriesFromHistory(m memoryView, roleID, deletedRoleChangeID string, noticeHistory []memory.Version, batch1ChangeID string) []string {
	if idx := slices.IndexFunc(noticeHistory, func(v memory.Version) bool { return v.ChangeID == batch1ChangeID }); idx >= 0 {
		prevID := noticeHistory[idx].Object.GetReplacesChangeId()
		if prevIdx := slices.IndexFunc(noticeHistory, func(v memory.Version) bool { return v.ChangeID == prevID }); prevIdx >= 0 {
			prevNotice := noticeHistory[prevIdx].Object.GetMemoryNotice()
			if prevNotice != nil && prevNotice.GetKind() == leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED && len(prevNotice.GetDeletedEntryIds()) > 0 {
				return slices.Clone(prevNotice.GetDeletedEntryIds())
			}
		}
	}
	return memory.DeletedRoleEntryIDsByBase(m.Model, roleID, memory.BaseChangeID(deletedRoleChangeID))
}

func loadNonEmptyNoticeHistory(m *memory.Model, noticeV memory.Version, targetNoun string) (memory.NoticeHistory, error) {
	hist, err := memory.BuildNoticeHistory(m, noticeV)
	if err != nil {
		return memory.NoticeHistory{}, err
	}
	if len(hist.EarlierVersions) == 0 {
		if hist.BaselineExpired {
			return memory.NoticeHistory{}, &memory.Refusal{Code: codes.NotFound, Text: fmt.Sprintf("This version of the %s is older than 30 days and can no longer be restored.", targetNoun)}
		}
		return memory.NoticeHistory{}, &memory.Refusal{Code: codes.FailedPrecondition, Text: fmt.Sprintf("This %s has no earlier version to restore. Delete it instead.", targetNoun)}
	}
	return hist, nil
}

func resolveRoleTargetVersion(
	m memoryView,
	present memory.Version,
	liveNotice memory.Version,
	hasLiveNotice bool,
	roleHistory []memory.Version,
	restoreChangeID string,
	version uint32,
	fromNotice bool,
) (memory.Version, error) {
	if fromNotice {
		hist, err := loadNonEmptyNoticeHistory(m.Model, liveNotice, "role")
		if err != nil {
			return memory.Version{}, err
		}
		chosen, err := selectNoticeHistoryEntry(hist.EarlierVersions, version, restoreChangeID)
		if err != nil {
			return memory.Version{}, err
		}
		return chosen.TargetVersion, nil
	}
	if restoreChangeID != "" {
		for _, v := range roleHistory {
			if v.ChangeID == restoreChangeID {
				return v, nil
			}
		}
		return memory.Version{}, &memory.Refusal{Code: codes.NotFound, Text: "This version of the role is older than 30 days and can no longer be restored."}
	}
	if version > 0 {
		if !hasLiveNotice {
			return memory.Version{}, &memory.Refusal{Code: codes.NotFound, Text: "This version of the role does not exist."}
		}
		hist, err := loadNonEmptyNoticeHistory(m.Model, liveNotice, "role")
		if err != nil {
			return memory.Version{}, err
		}
		chosen, err := selectNoticeHistoryEntry(hist.EarlierVersions, version, "")
		if err != nil {
			return memory.Version{}, err
		}
		return chosen.TargetVersion, nil
	}
	if !present.Object.GetDeleted() {
		if hasLiveNotice {
			hist, err := loadNonEmptyNoticeHistory(m.Model, liveNotice, "role")
			if err != nil {
				return memory.Version{}, err
			}
			return hist.EarlierVersions[0].TargetVersion, nil
		}
		return memory.Version{}, &memory.Refusal{Code: codes.FailedPrecondition, Text: "This role is already active. Give a version to restore an earlier state."}
	}
	if hasLiveNotice {
		if baseline := liveNotice.Object.GetMemoryNotice().GetBaselineChangeId(); baseline != "" {
			for _, v := range roleHistory {
				if v.ChangeID == baseline {
					return v, nil
				}
			}
			return memory.Version{}, &memory.Refusal{Code: codes.NotFound, Text: "This version of the role is older than 30 days and can no longer be restored."}
		}
	}
	for _, v := range slices.Backward(roleHistory) {
		if !v.Object.GetDeleted() && v.Object.GetMemoryRole() != nil {
			return v, nil
		}
	}
	return memory.Version{}, &memory.Refusal{Code: codes.NotFound, Text: "This version of the role is older than 30 days and can no longer be restored."}
}

func (svc *Service) handleRestoreMemoryRole(ctx context.Context, caller channel.Caller, r *leapmuxv1.RestoreMemoryRoleRequest, sender channel.ResponseWriter) {
	const what = "restore a role"
	actor, _, _, err := svc.agentMemoryActor(ctx, caller)
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	roleID := strings.TrimSpace(r.GetRoleId())
	if roleID == "" {
		sendInvalidArgument(sender, "Give a role ID.")
		return
	}
	resolvedID, restored, skipped, err := svc.runRoleRestore(ctx, caller, actor, roleRestoreParams{
		roleID:           roleID,
		expectedChangeID: r.GetExpectedChangeId(),
		restoreChangeID:  r.GetRestoreChangeId(),
		version:          r.GetVersion(),
		changeID:         r.GetChangeId(),
	})
	if err != nil {
		sendMemoryError(sender, what, err)
		return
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
	resp := &leapmuxv1.RestoreMemoryRoleResponse{
		RestoredEntries: restored,
		SkippedEntries:  skipped,
	}
	if v, found := m.Object(resolvedID); found && v.Object.GetMemoryRole() != nil {
		rv := svc.roleView(m, v, running, nil)
		if v.Object.GetDeleted() {
			rv.Entries = uint32(len(memory.DeletedRoleEntryIDs(m.Model, resolvedID, memory.BaseChangeID(v.ChangeID))))
		}
		resp.Role = rv
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleRestoreMemoryNoticeTarget(ctx context.Context, caller channel.Caller, r *leapmuxv1.RestoreMemoryNoticeTargetRequest, sender channel.ResponseWriter) {
	const what = "restore a memory notice target"
	noticeID := memory.NormalizeNoticeID(r.GetNoticeId())
	if noticeID == "" {
		sendInvalidArgument(sender, "Give a notice ID.")
		return
	}
	actor, row, isAgent, err := svc.agentMemoryActor(ctx, caller)
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	// Resolve agent levels outside the AccountStore goroutine so Git I/O stays off the store loop.
	if isAgent {
		m, ok := svc.readMemoryForRolesWithoutReaders(ctx, caller, sender)
		if !ok {
			return
		}
		actor.Levels = svc.agentMemoryLevels(ctx, m, row)
	}

	if memory.IsRoleNoticeID(noticeID) {
		_, restored, skipped, err := svc.runRoleRestore(ctx, caller, actor, roleRestoreParams{
			noticeID:         noticeID,
			expectedChangeID: r.GetExpectedChangeId(),
			restoreChangeID:  r.GetRestoreChangeId(),
			version:          r.GetVersion(),
			changeID:         r.GetChangeId(),
		})
		if err != nil {
			sendMemoryError(sender, what, err)
			return
		}
		svc.sendRestoredNoticeResponse(ctx, caller, noticeID, restored, skipped, sender)
		return
	}

	// Non-role targets: single-batch changeMemoryAlwaysOn.
	_, err = svc.changeMemoryAlwaysOn(ctx, caller, r.GetChangeId(), func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		noticeV, ok := m.Notice(noticeID)
		if !ok {
			return nil, &memory.Refusal{Code: codes.NotFound, Text: "This memory notice does not exist."}
		}
		if r.GetExpectedChangeId() != "" && noticeV.ChangeID != r.GetExpectedChangeId() {
			return nil, memory.ErrChanged
		}
		notice := noticeV.Object.GetMemoryNotice()
		target := notice.GetTarget()
		if isAgent && !m.Enabled() && isAgentHiddenNoticeWhileOff(target) {
			return nil, memory.ErrOff
		}
		hist, err := loadNonEmptyNoticeHistory(m.Model, noticeV, "item")
		if err != nil {
			return nil, err
		}
		chosen, err := selectNoticeHistoryEntry(hist.EarlierVersions, r.GetVersion(), r.GetRestoreChangeId())
		if err != nil {
			return nil, err
		}
		return memory.RestoreNoticeTarget(m.Model, actor, noticeV, chosen)
	})
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	svc.sendRestoredNoticeResponse(ctx, caller, noticeID, 0, 0, sender)
}

func selectNoticeHistoryEntry(entries []memory.NoticeHistoryEntry, version uint32, restoreChangeID string) (memory.NoticeHistoryEntry, error) {
	if restoreChangeID != "" {
		for _, e := range entries {
			if e.Version.GetRestoreChangeId() == restoreChangeID {
				return e, nil
			}
		}
		return memory.NoticeHistoryEntry{}, &memory.Refusal{Code: codes.NotFound, Text: "This version is older than 30 days and can no longer be restored."}
	}
	if version == 0 {
		return entries[0], nil
	}
	idx := int(version) - 1
	if idx < 0 || idx >= len(entries) {
		return memory.NoticeHistoryEntry{}, &memory.Refusal{Code: codes.NotFound, Text: "This version does not exist."}
	}
	return entries[idx], nil
}

func (svc *Service) sendRestoredNoticeResponse(ctx context.Context, caller channel.Caller, noticeID string, restored, skipped uint32, sender channel.ResponseWriter) {
	m, ok := svc.readMemoryForRoles(ctx, caller, sender)
	if !ok {
		return
	}
	resp := &leapmuxv1.RestoreMemoryNoticeTargetResponse{
		RestoredEntries: restored,
		SkippedEntries:  skipped,
	}
	if v, found := m.Notice(noticeID); found {
		running, entryCounts, ok := svc.roleCountsForNotices(ctx, m, v.Object.GetMemoryNotice().GetTarget().GetRoleId() != "", sender)
		if !ok {
			return
		}
		view, _, err := svc.buildNoticeView(m, v, running, entryCounts)
		if err != nil {
			sendMemoryError(sender, "read a memory notice", err)
			return
		}
		resp.Notice = view
	}
	sendProtoResponse(sender, resp)
}
