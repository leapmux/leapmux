package memory

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
)

// NoticePrefix is the reserved AccountStore object-ID prefix under "memory/" for MemoryNotice objects.
const NoticePrefix = "notice-"

// External notice IDs and prefixes for notice targets.
const (
	NoticeIDSettings       = "settings"
	NoticeIDLaunchDefaults = "launch-defaults"
	roleNoticeIDPrefix     = "r-"
	entryNoticeIDPrefix    = "e-"
	instrNoticeIDPrefix    = "i-"
)

// EntryNoticeTarget constructs a MemoryNoticeTarget for an entry.
func EntryNoticeTarget(entryID string) *leapmuxv1.MemoryNoticeTarget {
	return &leapmuxv1.MemoryNoticeTarget{Target: &leapmuxv1.MemoryNoticeTarget_EntryId{EntryId: entryID}}
}

// RoleNoticeTarget constructs a MemoryNoticeTarget for a role.
func RoleNoticeTarget(roleID string) *leapmuxv1.MemoryNoticeTarget {
	return &leapmuxv1.MemoryNoticeTarget{Target: &leapmuxv1.MemoryNoticeTarget_RoleId{RoleId: roleID}}
}

// InstructionsNoticeTarget constructs a MemoryNoticeTarget for level instructions.
func InstructionsNoticeTarget(level *leapmuxv1.MemoryLevel) *leapmuxv1.MemoryNoticeTarget {
	l, ok := LevelOf(level)
	if !ok {
		return &leapmuxv1.MemoryNoticeTarget{Target: &leapmuxv1.MemoryNoticeTarget_InstructionsLevel{InstructionsLevel: proto.CloneOf(level)}}
	}
	return &leapmuxv1.MemoryNoticeTarget{Target: &leapmuxv1.MemoryNoticeTarget_InstructionsLevel{InstructionsLevel: l.Proto()}}
}

// SettingsNoticeTarget constructs a MemoryNoticeTarget for shared memory settings.
func SettingsNoticeTarget() *leapmuxv1.MemoryNoticeTarget {
	return &leapmuxv1.MemoryNoticeTarget{Target: &leapmuxv1.MemoryNoticeTarget_Settings{Settings: &emptypb.Empty{}}}
}

// LaunchDefaultsNoticeTarget constructs a MemoryNoticeTarget for launch defaults.
func LaunchDefaultsNoticeTarget() *leapmuxv1.MemoryNoticeTarget {
	return &leapmuxv1.MemoryNoticeTarget{Target: &leapmuxv1.MemoryNoticeTarget_LaunchDefaults{LaunchDefaults: &emptypb.Empty{}}}
}

func canonicalLevelKey(level *leapmuxv1.MemoryLevel) string {
	l, ok := LevelOf(level)
	if !ok {
		return ""
	}
	return tidyLevelKey(l)
}

// NoticeID returns the deterministic external notice_id (without the "notice-" object prefix)
// for a MemoryNoticeTarget: "settings", "launch-defaults", "r-<32hex>", "e-<32hex>", or "i-<32hex>".
func NoticeID(target *leapmuxv1.MemoryNoticeTarget) string {
	hashHex := func(kind, key string) string {
		sum := sha256.Sum256([]byte(kind + "\x00" + key))
		return hex.EncodeToString(sum[:16])
	}
	switch t := target.GetTarget().(type) {
	case *leapmuxv1.MemoryNoticeTarget_Settings:
		return NoticeIDSettings
	case *leapmuxv1.MemoryNoticeTarget_LaunchDefaults:
		return NoticeIDLaunchDefaults
	case *leapmuxv1.MemoryNoticeTarget_RoleId:
		return roleNoticeIDPrefix + hashHex("role", t.RoleId)
	case *leapmuxv1.MemoryNoticeTarget_EntryId:
		return entryNoticeIDPrefix + hashHex("entry", t.EntryId)
	case *leapmuxv1.MemoryNoticeTarget_InstructionsLevel:
		return instrNoticeIDPrefix + hashHex("instructions", canonicalLevelKey(t.InstructionsLevel))
	default:
		return ""
	}
}

// IsRoleNoticeID reports whether an external notice ID refers to a Role notice.
func IsRoleNoticeID(noticeID string) bool {
	return strings.HasPrefix(noticeID, roleNoticeIDPrefix)
}

// NormalizeNoticeID trims whitespace and strips any leading "notice-" prefix from a notice ID.
func NormalizeNoticeID(raw string) string {
	return strings.TrimPrefix(strings.TrimSpace(raw), NoticePrefix)
}

// NoticeObjectID returns the memory-relative AccountStore object ID ("notice-<noticeID>").
func NoticeObjectID(noticeID string) string {
	return NoticePrefix + noticeID
}

// ExternalNoticeID strips both "memory/" and "notice-" prefixes from a stored notice object ID.
func ExternalNoticeID(objectID string) string {
	return strings.TrimPrefix(strings.TrimPrefix(objectID, seal.MemoryObjectPrefix), NoticePrefix)
}

// BaseChangeID strips a trailing ".<digits>" AccountStore ChangeAll batch suffix from a change ID.
func BaseChangeID(changeID string) string {
	dot := strings.LastIndexByte(changeID, '.')
	if dot <= 0 || dot == len(changeID)-1 {
		return changeID
	}
	for i := dot + 1; i < len(changeID); i++ {
		if changeID[i] < '0' || changeID[i] > '9' {
			return changeID
		}
	}
	return changeID[:dot]
}

// NoticeUpdateOptions supplies optional metadata when creating or updating a MemoryNotice.
type NoticeUpdateOptions struct {
	TargetLabel           string
	EntryLevel            *leapmuxv1.MemoryLevel
	BaselineRefs          []*leapmuxv1.MemoryObjectRef
	InstructionsObjectIDs []string
	DeletedEntryIDs       []string
}

func cloneObjectRefs(refs []*leapmuxv1.MemoryObjectRef) []*leapmuxv1.MemoryObjectRef {
	if len(refs) == 0 {
		return nil
	}
	out := make([]*leapmuxv1.MemoryObjectRef, len(refs))
	for i, r := range refs {
		out[i] = proto.CloneOf(r)
	}
	return out
}

func dedupeAppendStrings(base, extra []string) []string {
	out := slices.Clone(base)
	for _, s := range extra {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func canonicalNoticeTarget(target *leapmuxv1.MemoryNoticeTarget) *leapmuxv1.MemoryNoticeTarget {
	if il := target.GetInstructionsLevel(); il != nil {
		return InstructionsNoticeTarget(il)
	}
	return proto.CloneOf(target)
}

// UpsertNotice creates or updates the live MemoryNotice for target following the post-change state machine.
// It preserves baseline_change_id and baseline_refs on subsequent agent writes, clears snoozed_until,
// and never deletes a notice on an agent write (even for net-zero reverts).
func UpsertNotice(m *Model, target *leapmuxv1.MemoryNoticeTarget, actor Actor, kind leapmuxv1.MemoryNoticeKind, baselineChangeID string, opts NoticeUpdateOptions) *leapmuxv1.StoredObject {
	noticeID := NoticeID(target)
	if noticeID == "" {
		panic("memory: UpsertNotice called with empty notice target")
	}
	objID := NoticeObjectID(noticeID)
	existing, hasExisting := m.Notice(noticeID)
	var notice *leapmuxv1.MemoryNotice
	if !hasExisting {
		notice = &leapmuxv1.MemoryNotice{
			Target:                canonicalNoticeTarget(target),
			Kind:                  kind,
			BaselineChangeId:      baselineChangeID,
			BaselineRefs:          cloneObjectRefs(opts.BaselineRefs),
			InstructionsObjectIds: dedupeAppendStrings(nil, opts.InstructionsObjectIDs),
			ChangedBy:             actor.Proto(),
			ChangedAt:             timestamppb.New(m.opts.Now),
			DeletedEntryIds:       slices.Clone(opts.DeletedEntryIDs),
			TargetLabel:           opts.TargetLabel,
			EntryLevel:            proto.CloneOf(opts.EntryLevel),
		}
	} else {
		notice = proto.CloneOf(existing.Object.GetMemoryNotice())
		notice.InstructionsObjectIds = dedupeAppendStrings(notice.GetInstructionsObjectIds(), opts.InstructionsObjectIDs)
		notice.ChangedBy = actor.Proto()
		notice.ChangedAt = timestamppb.New(m.opts.Now)
		notice.SnoozedUntil = nil
		if opts.TargetLabel != "" {
			notice.TargetLabel = opts.TargetLabel
		}
		if opts.EntryLevel != nil {
			notice.EntryLevel = proto.CloneOf(opts.EntryLevel)
		}
		createdWithoutBaseline := notice.GetBaselineChangeId() == "" &&
			(notice.GetTarget().GetRoleId() != "" || notice.GetTarget().GetEntryId() != "")
		switch {
		case kind == leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED:
			notice.Kind = leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED
			notice.DeletedEntryIds = slices.Clone(opts.DeletedEntryIDs)
		case createdWithoutBaseline:
			notice.Kind = leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CREATED
			notice.DeletedEntryIds = nil
		default:
			notice.Kind = leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED
			notice.DeletedEntryIds = nil
		}
	}
	return &leapmuxv1.StoredObject{
		ObjectId:  seal.MemoryObjectPrefix + objID,
		ChangedBy: actor.Proto(),
		Body:      &leapmuxv1.StoredObject_MemoryNotice{MemoryNotice: notice},
	}
}

// clearNoticeOnNoop returns a ClearNotice deletion on a user no-op write when a live notice exists.
func clearNoticeOnNoop(m *Model, actor Actor, target *leapmuxv1.MemoryNoticeTarget) []*leapmuxv1.StoredObject {
	if actor.Agent == nil {
		if clr := ClearNotice(m, target); clr != nil {
			return []*leapmuxv1.StoredObject{clr}
		}
	}
	return nil
}

// finishActorNotice appends an UpsertNotice for agent writes or a ClearNotice (if live) for user writes.
func finishActorNotice(m *Model, out []*leapmuxv1.StoredObject, target *leapmuxv1.MemoryNoticeTarget, actor Actor, kind leapmuxv1.MemoryNoticeKind, baselineChangeID string, opts NoticeUpdateOptions) []*leapmuxv1.StoredObject {
	if actor.Agent != nil {
		return append(out, UpsertNotice(m, target, actor, kind, baselineChangeID, opts))
	}
	if clr := ClearNotice(m, target); clr != nil {
		return append(out, clr)
	}
	return out
}

// DeletedRoleEntryIDs resolves the deleted entry IDs associated with a deleted role: preferring
// deleted_entry_ids recorded on a live DELETED notice, otherwise scanning deleted entries that share
// the role's deletion base change ID.
func DeletedRoleEntryIDs(m *Model, roleID, deleteBase string) []string {
	if existing, ok := m.NoticeFor(RoleNoticeTarget(roleID)); ok {
		n := existing.Object.GetMemoryNotice()
		if n.GetKind() == leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED && len(n.GetDeletedEntryIds()) > 0 {
			return slices.Clone(n.GetDeletedEntryIds())
		}
	}
	return DeletedRoleEntryIDsByBase(m, roleID, deleteBase)
}

// DeletedRoleEntryIDsByBase returns sorted IDs of deleted entries on roleID whose ChangeID shares deleteBase.
func DeletedRoleEntryIDsByBase(m *Model, roleID, deleteBase string) []string {
	var ids []string
	for _, e := range m.Deleted() {
		if e.Entry() == nil {
			continue
		}
		lvl, ok := LevelOf(e.Entry().GetLevel())
		if ok && lvl.Kind == LevelRole && lvl.ID == roleID && BaseChangeID(e.ChangeID) == deleteBase {
			ids = append(ids, e.ID())
		}
	}
	slices.Sort(ids)
	return ids
}

// ClearNotice returns a deletion StoredObject for the live MemoryNotice of target, or nil if none exists.
func ClearNotice(m *Model, target *leapmuxv1.MemoryNoticeTarget) *leapmuxv1.StoredObject {
	existing, ok := m.Notice(NoticeID(target))
	if !ok {
		return nil
	}
	return deletion(existing.ID(), Actor{}.Proto())
}

// DeleteRoleEntryNotices returns deletions for up to limit live per-entry MemoryNotice objects
// whose entry_level matches LevelRole{roleID}.
func DeleteRoleEntryNotices(m *Model, roleID string, limit int) []*leapmuxv1.StoredObject {
	if limit <= 0 {
		return nil
	}
	var out []*leapmuxv1.StoredObject
	for _, v := range m.notices {
		if len(out) >= limit {
			break
		}
		n := v.Object.GetMemoryNotice()
		if n.GetTarget().GetEntryId() == "" {
			continue
		}
		if l, ok := LevelOf(n.GetEntryLevel()); ok && l.Kind == LevelRole && l.ID == roleID {
			out = append(out, deletion(v.ID(), Actor{}.Proto()))
		}
	}
	return out
}

// SetNoticeAction dismisses or snoozes (or unsnoozes when snooze.Until is nil) a live MemoryNotice.
// When dismissing a DELETED Role notice, it also returns deletions for live per-entry MemoryNotices
// belonging to that deleted role (capped to fit in one AccountStore batch).
func SetNoticeAction(m *Model, noticeID, expectedChangeID string, dismiss bool, snooze *leapmuxv1.MemoryNoticeSnooze) ([]*leapmuxv1.StoredObject, error) {
	v, ok := m.Notice(noticeID)
	if !ok {
		return nil, refuse(codes.NotFound, "This notice does not exist.")
	}
	if expectedChangeID != "" && v.ChangeID != expectedChangeID {
		return nil, ErrChanged
	}
	switch {
	case dismiss:
		out := []*leapmuxv1.StoredObject{deletion(v.ID(), Actor{}.Proto())}
		n := v.Object.GetMemoryNotice()
		if n.GetKind() == leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED {
			if roleID := n.GetTarget().GetRoleId(); roleID != "" {
				if rv, hasRole := m.objects[roleID]; !hasRole || rv.Object.GetDeleted() {
					out = append(out, DeleteRoleEntryNotices(m, roleID, contracts.MemoryLimitsObjectsPerChange-len(out))...)
				}
			}
		}
		return out, nil
	case snooze != nil:
		notice := proto.CloneOf(v.Object.GetMemoryNotice())
		if snooze.GetUntil() != nil && !snooze.GetUntil().AsTime().IsZero() {
			notice.SnoozedUntil = proto.CloneOf(snooze.GetUntil())
		} else {
			notice.SnoozedUntil = nil
		}
		if proto.Equal(notice, v.Object.GetMemoryNotice()) {
			return nil, nil
		}
		return []*leapmuxv1.StoredObject{userObject(v.ID(), &leapmuxv1.StoredObject{
			Body: &leapmuxv1.StoredObject_MemoryNotice{MemoryNotice: notice},
		})}, nil
	default:
		return nil, refuse(codes.InvalidArgument, "Choose whether to dismiss or snooze this notice.")
	}
}

// ---------------------------------------------------------------------------
// Formatting, Permission Warnings, and Differences
// ---------------------------------------------------------------------------

// RoleAgentHasPermissionWarning reports whether a RoleAgent selects Bypass, a never-asks provider,
// a raw permission mode, or custom provider options.
func RoleAgentHasPermissionWarning(a *leapmuxv1.RoleAgent) bool {
	if a == nil {
		return false
	}
	if a.GetPermissionPreset() == leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS {
		return true
	}
	if contracts.ProviderNeverAsksForPermission[a.GetProvider()] {
		return true
	}
	if a.GetPermissionMode() != "" {
		return true
	}
	return len(a.GetOptions()) > 0
}

// RolePermissionWarning reports whether a Role has Bypass, a never-asks provider, a custom permission mode,
// or extra options, and returns the warning sentence shown in the Review dialog.
func RolePermissionWarning(role *leapmuxv1.MemoryRole) (bool, string) {
	if role == nil {
		return false, ""
	}
	var bypassProviders []string
	var neverAsksProviders []string
	hasCustom := false
	for _, a := range role.GetAgents() {
		isBypass := a.GetPermissionPreset() == leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS
		isNeverAsks := contracts.ProviderNeverAsksForPermission[a.GetProvider()]
		name := "an agent"
		if a.GetProvider() != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
			name = agentlabels.DisplayName(a.GetProvider())
		}
		switch {
		case isBypass:
			if !slices.Contains(bypassProviders, name) {
				bypassProviders = append(bypassProviders, name)
			}
		case isNeverAsks:
			if !slices.Contains(neverAsksProviders, name) {
				neverAsksProviders = append(neverAsksProviders, name)
			}
		case a.GetPermissionMode() != "" || len(a.GetOptions()) > 0:
			hasCustom = true
		}
	}
	switch {
	case len(bypassProviders) > 0 && len(neverAsksProviders) > 0:
		return true, fmt.Sprintf("Starts with selects %s with Bypass and %s (which never asks for permission). New agents opened with this role run commands without asking.", strings.Join(bypassProviders, ", "), strings.Join(neverAsksProviders, ", "))
	case len(bypassProviders) > 0:
		return true, fmt.Sprintf("Starts with selects %s with Bypass. New agents opened with this role run commands without asking.", strings.Join(bypassProviders, ", "))
	case len(neverAsksProviders) > 0:
		return true, fmt.Sprintf("Starts with selects %s, which never asks for permission. New agents opened with this role run commands without asking.", strings.Join(neverAsksProviders, ", "))
	case hasCustom:
		return true, "Starts with sets custom permission modes or agent options. Review them carefully."
	default:
		return false, ""
	}
}

// LaunchDefaultHasPermissionWarning reports whether one launch default context selects Bypass
// or a provider that never asks for permission.
func LaunchDefaultHasPermissionWarning(d *leapmuxv1.LaunchDefault) bool {
	if d == nil {
		return false
	}
	return d.GetPermission() == leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS ||
		contracts.ProviderNeverAsksForPermission[d.GetProvider()]
}

func joinEnglishList(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + " and " + items[1]
	default:
		return strings.Join(items[:len(items)-1], ", ") + ", and " + items[len(items)-1]
	}
}

// LaunchDefaultsPermissionWarning reports whether any context in LaunchDefaults selects Bypass
// or a never-asks provider, returning the warning sentence shown in the Review dialog.
func LaunchDefaultsPermissionWarning(d *leapmuxv1.LaunchDefaults) (bool, string) {
	norm := NormalizeLaunchDefaults(d)
	var bypassLabels []string
	var neverAsksLabels []string
	for _, slot := range launchDefaultSlots {
		ctx := slot.get(norm)
		switch {
		case ctx.GetPermission() == leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS:
			bypassLabels = append(bypassLabels, slot.label)
		case contracts.ProviderNeverAsksForPermission[ctx.GetProvider()]:
			neverAsksLabels = append(neverAsksLabels, slot.label)
		}
	}
	switch {
	case len(bypassLabels) > 0 && len(neverAsksLabels) > 0:
		return true, fmt.Sprintf("%s now default to Bypass, and %s now use an agent that never asks for permission. Agents started with these defaults run commands without asking.", joinEnglishList(bypassLabels), joinEnglishList(neverAsksLabels))
	case len(bypassLabels) > 0:
		return true, fmt.Sprintf("%s now default to Bypass. Agents started with these defaults run commands without asking.", joinEnglishList(bypassLabels))
	case len(neverAsksLabels) > 0:
		return true, fmt.Sprintf("%s now use an agent that never asks for permission. Agents started with these defaults run commands without asking.", joinEnglishList(neverAsksLabels))
	default:
		return false, ""
	}
}

// FormatRoleAgent formats one RoleAgent into a concise human-readable line.
func FormatRoleAgent(a *leapmuxv1.RoleAgent) string {
	if a == nil {
		return ""
	}
	var parts []string
	if a.GetProvider() != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		parts = append(parts, agentlabels.DisplayName(a.GetProvider()))
	} else {
		parts = append(parts, "Default agent")
	}
	if a.GetModel() != "" {
		parts = append(parts, a.GetModel())
	}
	if a.GetEffort() != "" {
		parts = append(parts, a.GetEffort())
	}
	switch p := a.GetPermissions().(type) {
	case *leapmuxv1.RoleAgent_PermissionPreset:
		if p.PermissionPreset != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
			parts = append(parts, optionids.PermissionPresetTitle(p.PermissionPreset))
		}
	case *leapmuxv1.RoleAgent_PermissionMode:
		if p.PermissionMode != "" {
			parts = append(parts, p.PermissionMode)
		}
	}
	if len(a.GetOptions()) > 0 {
		for _, k := range slices.Sorted(maps.Keys(a.GetOptions())) {
			parts = append(parts, k+"="+a.GetOptions()[k])
		}
	}
	if len(a.GetWorkers()) > 0 {
		parts = append(parts, "workers: "+strings.Join(a.GetWorkers(), ", "))
	}
	if len(a.GetSystems()) > 0 {
		parts = append(parts, "systems: "+strings.Join(a.GetSystems(), ", "))
	}
	return strings.Join(parts, " · ")
}

// FormatRoleAgents formats a role's Starts with list into multi-line text.
func FormatRoleAgents(agents []*leapmuxv1.RoleAgent) string {
	if len(agents) == 0 {
		return ""
	}
	lines := make([]string, len(agents))
	for i, a := range agents {
		lines[i] = FormatRoleAgent(a)
	}
	return strings.Join(lines, "\n")
}

// FormatDefaultPermission formats a DefaultPermission value for display.
func FormatDefaultPermission(p leapmuxv1.DefaultPermission) string {
	switch NormalizeDefaultPermission(p) {
	case leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS:
		return "Bypass"
	case leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT:
		return "Agent's Default"
	default:
		return "Smart"
	}
}

// FormatLaunchDefault formats one context of LaunchDefaults into a concise line.
func FormatLaunchDefault(d *leapmuxv1.LaunchDefault) string {
	clean := CleanLaunchDefault(d)
	var parts []string
	if clean.GetProvider() != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		parts = append(parts, agentlabels.DisplayName(clean.GetProvider()))
	} else {
		parts = append(parts, "Not set")
	}
	if clean.GetModel() != "" {
		parts = append(parts, clean.GetModel())
	}
	if clean.GetEffort() != "" {
		parts = append(parts, clean.GetEffort())
	}
	parts = append(parts, FormatDefaultPermission(clean.GetPermission()))
	return strings.Join(parts, " · ")
}

func formatOnOff(on bool) string {
	if on {
		return "On"
	}
	return "Off"
}

// RoleDifferences computes structured differences between two versions of a MemoryRole.
func RoleDifferences(before *leapmuxv1.MemoryRole, beforeDeleted bool, after *leapmuxv1.MemoryRole, afterDeleted bool) []*leapmuxv1.MemoryNoticeDifference {
	if beforeDeleted && afterDeleted {
		return nil
	}
	if !beforeDeleted && afterDeleted {
		return []*leapmuxv1.MemoryNoticeDifference{{Label: "State", OldValue: "Active", NewValue: "Deleted"}}
	}
	var diffs []*leapmuxv1.MemoryNoticeDifference
	if beforeDeleted && !afterDeleted {
		diffs = append(diffs, &leapmuxv1.MemoryNoticeDifference{Label: "State", OldValue: "Deleted", NewValue: "Active"})
		if before == nil {
			return diffs
		}
	}
	if before.GetName() != after.GetName() {
		diffs = append(diffs, &leapmuxv1.MemoryNoticeDifference{Label: "Name", OldValue: before.GetName(), NewValue: after.GetName()})
	}
	if before.GetWhenToUse() != after.GetWhenToUse() {
		diffs = append(diffs, &leapmuxv1.MemoryNoticeDifference{Label: "When to use it", OldValue: before.GetWhenToUse(), NewValue: after.GetWhenToUse()})
	}
	oldStarts, newStarts := FormatRoleAgents(before.GetAgents()), FormatRoleAgents(after.GetAgents())
	if oldStarts != newStarts {
		warn := slices.ContainsFunc(after.GetAgents(), RoleAgentHasPermissionWarning)
		diffs = append(diffs, &leapmuxv1.MemoryNoticeDifference{Label: "Starts with", OldValue: oldStarts, NewValue: newStarts, IsWarning: warn})
	}
	if before.GetInstructions() != after.GetInstructions() {
		diffs = append(diffs, &leapmuxv1.MemoryNoticeDifference{Label: "Instructions", OldValue: before.GetInstructions(), NewValue: after.GetInstructions()})
	}
	return diffs
}

// InstructionsDifferences computes structured differences between two versions of level instructions.
func InstructionsDifferences(before string, beforeDeleted bool, after string, afterDeleted bool) []*leapmuxv1.MemoryNoticeDifference {
	if beforeDeleted {
		before = ""
	}
	if afterDeleted {
		after = ""
	}
	if before == after {
		return nil
	}
	return []*leapmuxv1.MemoryNoticeDifference{{Label: "Instructions", OldValue: before, NewValue: after}}
}

// SettingsDifferences computes structured differences between two versions of MemorySettings.
func SettingsDifferences(before *leapmuxv1.MemorySettings, beforeDeleted bool, after *leapmuxv1.MemorySettings, afterDeleted bool) []*leapmuxv1.MemoryNoticeDifference {
	oldEnabled := !beforeDeleted && before.GetEnabled()
	newEnabled := !afterDeleted && after.GetEnabled()
	if oldEnabled == newEnabled {
		return nil
	}
	return []*leapmuxv1.MemoryNoticeDifference{{Label: "Shared memory", OldValue: formatOnOff(oldEnabled), NewValue: formatOnOff(newEnabled)}}
}

// LaunchDefaultsDifferences computes structured differences between two versions of LaunchDefaults.
func LaunchDefaultsDifferences(before *leapmuxv1.LaunchDefaults, beforeDeleted bool, after *leapmuxv1.LaunchDefaults, afterDeleted bool) []*leapmuxv1.MemoryNoticeDifference {
	var oldNorm, newNorm *leapmuxv1.LaunchDefaults
	if beforeDeleted {
		oldNorm = NormalizeLaunchDefaults(nil)
	} else {
		oldNorm = NormalizeLaunchDefaults(before)
	}
	if afterDeleted {
		newNorm = NormalizeLaunchDefaults(nil)
	} else {
		newNorm = NormalizeLaunchDefaults(after)
	}
	var diffs []*leapmuxv1.MemoryNoticeDifference
	for _, slot := range launchDefaultSlots {
		oldCtx, newCtx := slot.get(oldNorm), slot.get(newNorm)
		if proto.Equal(oldCtx, newCtx) {
			continue
		}
		diffs = append(diffs, &leapmuxv1.MemoryNoticeDifference{
			Label:     slot.label,
			OldValue:  FormatLaunchDefault(oldCtx),
			NewValue:  FormatLaunchDefault(newCtx),
			IsWarning: LaunchDefaultHasPermissionWarning(newCtx),
		})
	}
	return diffs
}

// EntryDifferences computes structured differences between two versions of a MemoryEntry.
func EntryDifferences(before *leapmuxv1.MemoryEntry, beforeDeleted bool, after *leapmuxv1.MemoryEntry, afterDeleted bool, levelLabel func(Level) string) []*leapmuxv1.MemoryNoticeDifference {
	if beforeDeleted && afterDeleted {
		return nil
	}
	if !beforeDeleted && afterDeleted {
		return []*leapmuxv1.MemoryNoticeDifference{{Label: "State", OldValue: "Active", NewValue: "Deleted"}}
	}
	var diffs []*leapmuxv1.MemoryNoticeDifference
	if beforeDeleted && !afterDeleted {
		diffs = append(diffs, &leapmuxv1.MemoryNoticeDifference{Label: "State", OldValue: "Deleted", NewValue: "Active"})
		if before == nil {
			return diffs
		}
	}
	if before.GetTitle() != after.GetTitle() {
		diffs = append(diffs, &leapmuxv1.MemoryNoticeDifference{Label: "Title", OldValue: before.GetTitle(), NewValue: after.GetTitle()})
	}
	oldLevel, oldOK := LevelOf(before.GetLevel())
	newLevel, newOK := LevelOf(after.GetLevel())
	if oldOK && newOK && oldLevel != newLevel {
		format := func(l Level) string {
			if levelLabel != nil {
				return levelLabel(l)
			}
			return tidyLevelKey(l)
		}
		diffs = append(diffs, &leapmuxv1.MemoryNoticeDifference{Label: "Level", OldValue: format(oldLevel), NewValue: format(newLevel)})
	}
	if before.GetText() != after.GetText() {
		diffs = append(diffs, &leapmuxv1.MemoryNoticeDifference{Label: "Text", OldValue: before.GetText(), NewValue: after.GetText()})
	}
	if len(diffs) == 0 && before.GetConfirmed() != after.GetConfirmed() {
		confirmLabel := func(c bool) string {
			if c {
				return "Confirmed"
			}
			return "Unconfirmed"
		}
		diffs = append(diffs, &leapmuxv1.MemoryNoticeDifference{
			Label:    "Confirmation",
			OldValue: confirmLabel(before.GetConfirmed()),
			NewValue: confirmLabel(after.GetConfirmed()),
		})
	}
	return diffs
}

// ---------------------------------------------------------------------------
// Multi-Version History Reconstruction
// ---------------------------------------------------------------------------

// NoticeHistoryEntry holds one earlier version alongside the underlying data needed to restore it.
type NoticeHistoryEntry struct {
	Version          *leapmuxv1.MemoryNoticeEarlierVersion
	InstructionsText string
	TargetVersion    Version
	VirtualBaseline  bool
}

// NoticeHistory is the reconstructed version history for a MemoryNotice.
type NoticeHistory struct {
	// EarlierVersions is ordered ascending by Version.Number (1..N).
	EarlierVersions  []NoticeHistoryEntry
	TotalDifferences []*leapmuxv1.MemoryNoticeDifference
	BaselineExpired  bool
}

// NetDifferences returns the cumulative differences since Version 1 across both single-step
// and multi-step notices (TotalDifferences is only populated for >1 earlier versions).
func (h NoticeHistory) NetDifferences() []*leapmuxv1.MemoryNoticeDifference {
	if len(h.TotalDifferences) > 0 {
		return h.TotalDifferences
	}
	if len(h.EarlierVersions) == 1 {
		return h.EarlierVersions[0].Version.GetDifferences()
	}
	return nil
}

// SortVersionsAsc returns a copy of versions ordered ascending by (Revision, ChangedAt, ChangeID).
func SortVersionsAsc(versions []Version) []Version {
	out := slices.Clone(versions)
	slices.SortFunc(out, func(a, b Version) int {
		return cmp.Or(
			cmp.Compare(a.Object.GetRevision(), b.Object.GetRevision()),
			a.ChangedAt.Compare(b.ChangedAt),
			cmp.Compare(a.ChangeID, b.ChangeID),
		)
	})
	return out
}

func (m *Model) loadSortedVersions(objectID string) ([]Version, error) {
	raw, err := m.versions(objectID)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		// Offline outbox fallback (e.g. addsOnly You/Role entry still in outbox).
		if objectID == seal.LaunchDefaultsObjectID {
			if present, ok := m.LaunchDefaultsVersion(); ok {
				return []Version{present}, nil
			}
		} else if present, ok := m.Object(strings.TrimPrefix(objectID, seal.MemoryObjectPrefix)); ok {
			return []Version{present}, nil
		}
		return nil, nil
	}
	return SortVersionsAsc(raw), nil
}

func defaultLevelLabel(m *Model) func(Level) string {
	return func(l Level) string {
		switch l.Kind {
		case LevelUser:
			return "You"
		case LevelRole:
			if r, ok := m.Object(l.ID); ok && r.Object.GetMemoryRole().GetName() != "" {
				return "Role: " + r.Object.GetMemoryRole().GetName()
			}
			return "Role: " + l.ID
		case LevelRepository:
			return l.ID
		case LevelWorkspace:
			if m.opts.WorkspaceTitle != nil {
				if title := m.opts.WorkspaceTitle(l.ID); title != "" {
					return title
				}
			}
			return "Workspace " + l.ID[:min(minShortID, len(l.ID))]
		default:
			return ""
		}
	}
}

// BuildNoticeHistory reconstructs earlier_versions, total_differences, and baseline_expired for a MemoryNotice.
func BuildNoticeHistory(m *Model, noticeV Version) (NoticeHistory, error) {
	notice := noticeV.Object.GetMemoryNotice()
	if notice == nil {
		return NoticeHistory{}, nil
	}
	target := notice.GetTarget()
	if il := target.GetInstructionsLevel(); il != nil {
		return buildInstructionsNoticeHistory(m, notice, il)
	}
	return buildSingleObjectNoticeHistory(m, notice)
}

func buildSingleObjectNoticeHistory(m *Model, notice *leapmuxv1.MemoryNotice) (NoticeHistory, error) {
	var (
		objectID       string
		virtualDefault bool
	)
	switch t := notice.GetTarget().GetTarget().(type) {
	case *leapmuxv1.MemoryNoticeTarget_RoleId:
		objectID = seal.MemoryObjectPrefix + t.RoleId
	case *leapmuxv1.MemoryNoticeTarget_EntryId:
		objectID = seal.MemoryObjectPrefix + t.EntryId
	case *leapmuxv1.MemoryNoticeTarget_Settings:
		objectID = seal.MemoryObjectPrefix + SettingsID
		virtualDefault = true
	case *leapmuxv1.MemoryNoticeTarget_LaunchDefaults:
		objectID = seal.LaunchDefaultsObjectID
		virtualDefault = true
	default:
		return NoticeHistory{}, nil
	}

	history, err := m.loadSortedVersions(objectID)
	if err != nil {
		return NoticeHistory{}, err
	}
	if len(history) == 0 {
		return NoticeHistory{BaselineExpired: true}, nil
	}

	levelLabel := defaultLevelLabel(m)
	diffVersions := func(before Version, beforeVirtual bool, after Version) []*leapmuxv1.MemoryNoticeDifference {
		beforeDel := beforeVirtual || before.Object.GetDeleted()
		afterDel := after.Object.GetDeleted()
		switch notice.GetTarget().GetTarget().(type) {
		case *leapmuxv1.MemoryNoticeTarget_RoleId:
			return RoleDifferences(before.Object.GetMemoryRole(), beforeDel, after.Object.GetMemoryRole(), afterDel)
		case *leapmuxv1.MemoryNoticeTarget_EntryId:
			return EntryDifferences(before.Entry(), beforeDel, after.Entry(), afterDel, levelLabel)
		case *leapmuxv1.MemoryNoticeTarget_Settings:
			return SettingsDifferences(before.Object.GetMemorySettings(), beforeDel, after.Object.GetMemorySettings(), afterDel)
		case *leapmuxv1.MemoryNoticeTarget_LaunchDefaults:
			return LaunchDefaultsDifferences(before.Object.GetLaunchDefaults(), beforeDel, after.Object.GetLaunchDefaults(), afterDel)
		default:
			return nil
		}
	}

	type step struct {
		v       Version
		virtual bool
	}

	var (
		out   NoticeHistory
		steps []step
	)
	baselineID := notice.GetBaselineChangeId()
	if baselineID != "" {
		baseIdx := slices.IndexFunc(history, func(v Version) bool { return v.ChangeID == baselineID })
		if baseIdx < 0 {
			out.BaselineExpired = true
			baseIdx = 0
		}
		for _, v := range history[baseIdx:] {
			steps = append(steps, step{v: v})
		}
	} else {
		if history[0].Object.GetRevision() > 1 {
			out.BaselineExpired = true
		} else if virtualDefault {
			steps = append(steps, step{virtual: true})
		}
		for _, v := range history {
			steps = append(steps, step{v: v})
		}
	}

	for i := 0; i+1 < len(steps); i++ {
		before, after := steps[i], steps[i+1]
		diffs := diffVersions(before.v, before.virtual, after.v)
		if len(diffs) == 0 {
			continue
		}
		restoreID := before.v.ChangeID
		if before.virtual {
			restoreID = ""
		}
		var replacedAt *timestamppb.Timestamp
		if !after.v.ChangedAt.IsZero() {
			replacedAt = timestamppb.New(after.v.ChangedAt)
		}
		out.EarlierVersions = append(out.EarlierVersions, NoticeHistoryEntry{
			Version: &leapmuxv1.MemoryNoticeEarlierVersion{
				Number:          uint32(len(out.EarlierVersions) + 1),
				RestoreChangeId: restoreID,
				ReplacedBy:      proto.CloneOf(after.v.Object.GetChangedBy()),
				ReplacedAt:      replacedAt,
				Differences:     diffs,
			},
			TargetVersion:   before.v,
			VirtualBaseline: before.virtual,
		})
	}

	if len(out.EarlierVersions) > 1 {
		first := out.EarlierVersions[0]
		targetStep := steps[len(steps)-1]
		if notice.GetKind() == leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED &&
			!first.VirtualBaseline && !first.TargetVersion.Object.GetDeleted() {
			// Compare live Version 1 to the last non-deleted version before deletion.
			for _, step := range slices.Backward(steps) {
				if !step.virtual && !step.v.Object.GetDeleted() {
					targetStep = step
					break
				}
			}
		}
		out.TotalDifferences = diffVersions(first.TargetVersion, first.VirtualBaseline, targetStep.v)
	}
	return out, nil
}

func buildInstructionsNoticeHistory(m *Model, notice *leapmuxv1.MemoryNotice, targetLevel *leapmuxv1.MemoryLevel) (NoticeHistory, error) {
	level, ok := LevelOf(targetLevel)
	if !ok {
		return NoticeHistory{}, nil
	}

	// Collect all relevant instruction object IDs (full "memory/..." IDs).
	var objectIDs []string
	addObjID := func(id string) {
		if id == "" {
			return
		}
		if !strings.HasPrefix(id, seal.MemoryObjectPrefix) {
			id = seal.MemoryObjectPrefix + id
		}
		if !slices.Contains(objectIDs, id) {
			objectIDs = append(objectIDs, id)
		}
	}
	for _, ref := range notice.GetBaselineRefs() {
		addObjID(ref.GetObjectId())
	}
	for _, id := range notice.GetInstructionsObjectIds() {
		addObjID(id)
	}
	for _, v := range m.InstructionsOf(level).Objects {
		addObjID(v.Object.GetObjectId())
	}

	histories := make(map[string][]Version, len(objectIDs))
	for _, oid := range objectIDs {
		h, err := m.loadSortedVersions(oid)
		if err != nil {
			return NoticeHistory{}, err
		}
		histories[oid] = h
	}

	var out NoticeHistory
	cutoffRev := make(map[string]uint64, len(objectIDs))
	liveVersions := make(map[string]Version, len(objectIDs))
	cmpInstructionVer := func(a, b Version) int {
		return cmp.Or(a.ChangedAt.Compare(b.ChangedAt), cmp.Compare(a.ChangeID, b.ChangeID))
	}
	var (
		latestBaseline Version
		hasBaseline    bool
	)
	recordBaseline := func(oid string, v Version) {
		cutoffRev[oid] = v.Object.GetRevision()
		if !hasBaseline || cmpInstructionVer(v, latestBaseline) > 0 {
			latestBaseline = v
			hasBaseline = true
		}
		if !v.Object.GetDeleted() && v.Object.GetMemoryInstructions().GetText() != "" {
			liveVersions[oid] = v
		}
	}

	baselineObjIDs := make(map[string]bool, len(notice.GetBaselineRefs()))
	for _, ref := range notice.GetBaselineRefs() {
		oid := ref.GetObjectId()
		if !strings.HasPrefix(oid, seal.MemoryObjectPrefix) {
			oid = seal.MemoryObjectPrefix + oid
		}
		baselineObjIDs[oid] = true
		h := histories[oid]
		idx := slices.IndexFunc(h, func(v Version) bool { return v.ChangeID == ref.GetChangeId() })
		if idx >= 0 {
			recordBaseline(oid, h[idx])
			continue
		}
		out.BaselineExpired = true
		if len(h) > 0 {
			recordBaseline(oid, h[0])
		}
	}
	// Check objects without a baseline ref (including created-from-empty instructions and post-baseline objects)
	// for 30-day pruning of Revision 1.
	if len(notice.GetBaselineRefs()) == 0 {
		if len(objectIDs) == 0 {
			out.BaselineExpired = true
		} else {
			anyHistory := false
			for _, oid := range objectIDs {
				h := histories[oid]
				if len(h) > 0 {
					anyHistory = true
					if h[0].Object.GetRevision() > 1 {
						out.BaselineExpired = true
						recordBaseline(oid, h[0])
					}
				} else {
					out.BaselineExpired = true
				}
			}
			if !anyHistory {
				out.BaselineExpired = true
			}
		}
	} else {
		for _, oid := range objectIDs {
			if baselineObjIDs[oid] {
				continue
			}
			if h := histories[oid]; len(h) > 0 && h[0].Object.GetRevision() > 1 {
				out.BaselineExpired = true
			}
		}
	}
	baselineChangeID := ""
	if hasBaseline {
		baselineChangeID = latestBaseline.ChangeID
	}

	joinEffective := func() string {
		if len(liveVersions) == 0 {
			return ""
		}
		ordered := make([]Version, 0, len(liveVersions))
		for _, v := range liveVersions {
			ordered = append(ordered, v)
		}
		slices.SortFunc(ordered, cmpInstructionVer)
		parts := make([]string, len(ordered))
		for i, v := range ordered {
			parts[i] = v.Object.GetMemoryInstructions().GetText()
		}
		return strings.Join(parts, "\n\n")
	}

	// Group post-cutoff versions by ChangeID into atomic commits.
	type commit struct {
		changeID  string
		changedAt time.Time
		changedBy *leapmuxv1.ChangeActor
		versions  []Version
	}
	commitByID := map[string]*commit{}
	// Track causal dependencies between commits via per-object Revision ordering.
	deps := map[string]map[string]bool{}
	dependents := map[string][]string{}
	addDep := func(afterID, beforeID string) {
		if afterID == beforeID || afterID == "" || beforeID == "" {
			return
		}
		if deps[afterID] == nil {
			deps[afterID] = map[string]bool{}
		}
		if !deps[afterID][beforeID] {
			deps[afterID][beforeID] = true
			dependents[beforeID] = append(dependents[beforeID], afterID)
		}
	}

	for _, oid := range objectIDs {
		cut := cutoffRev[oid]
		var prevCommitID string
		for _, v := range histories[oid] {
			if v.Object.GetRevision() <= cut {
				continue
			}
			c, ok := commitByID[v.ChangeID]
			if !ok {
				c = &commit{changeID: v.ChangeID, changedAt: v.ChangedAt, changedBy: v.Object.GetChangedBy()}
				commitByID[v.ChangeID] = c
			}
			c.versions = append(c.versions, v)
			if prevCommitID != "" {
				addDep(v.ChangeID, prevCommitID)
			}
			prevCommitID = v.ChangeID
		}
	}

	// Topological sort respecting per-object Revision chains, breaking ties by (ChangedAt, ChangeID).
	inDegree := make(map[string]int, len(commitByID))
	var ready []*commit
	for cid, c := range commitByID {
		deg := len(deps[cid])
		inDegree[cid] = deg
		if deg == 0 {
			ready = append(ready, c)
		}
	}
	cmpCommit := func(a, b *commit) int {
		return cmp.Or(a.changedAt.Compare(b.changedAt), cmp.Compare(a.changeID, b.changeID))
	}
	slices.SortFunc(ready, cmpCommit)

	orderedCommits := make([]*commit, 0, len(commitByID))
	for len(ready) > 0 {
		c := ready[0]
		ready = ready[1:]
		orderedCommits = append(orderedCommits, c)
		added := false
		for _, depID := range dependents[c.changeID] {
			inDegree[depID]--
			if inDegree[depID] == 0 {
				ready = append(ready, commitByID[depID])
				added = true
			}
		}
		if added {
			slices.SortFunc(ready, cmpCommit)
		}
	}
	// Safety fallback if any cycle existed in synthetic test data: append remaining deterministically.
	if len(orderedCommits) < len(commitByID) {
		var rest []*commit
		for cid, c := range commitByID {
			if inDegree[cid] > 0 {
				rest = append(rest, c)
			}
		}
		slices.SortFunc(rest, cmpCommit)
		orderedCommits = append(orderedCommits, rest...)
	}

	prevText := joinEffective()
	prevChangeID := baselineChangeID
	for _, c := range orderedCommits {
		for _, v := range c.versions {
			oid := v.Object.GetObjectId()
			if v.Object.GetDeleted() || v.Object.GetMemoryInstructions().GetText() == "" {
				delete(liveVersions, oid)
			} else {
				liveVersions[oid] = v
			}
		}
		nextText := joinEffective()
		diffs := InstructionsDifferences(prevText, prevText == "", nextText, nextText == "")
		if len(diffs) > 0 {
			var replacedAt *timestamppb.Timestamp
			if !c.changedAt.IsZero() {
				replacedAt = timestamppb.New(c.changedAt)
			}
			out.EarlierVersions = append(out.EarlierVersions, NoticeHistoryEntry{
				Version: &leapmuxv1.MemoryNoticeEarlierVersion{
					Number:          uint32(len(out.EarlierVersions) + 1),
					RestoreChangeId: prevChangeID,
					ReplacedBy:      proto.CloneOf(c.changedBy),
					ReplacedAt:      replacedAt,
					Differences:     diffs,
				},
				InstructionsText: prevText,
			})
		}
		prevText = nextText
		prevChangeID = c.changeID
	}

	if len(out.EarlierVersions) > 1 {
		firstText := out.EarlierVersions[0].InstructionsText
		presentText := m.InstructionsOf(level).Text
		out.TotalDifferences = InstructionsDifferences(firstText, firstText == "", presentText, presentText == "")
	}
	return out, nil
}

// RestoreEntryVersion restores a single MemoryEntry to targetVersion (which may be a live or
// deleted version), enforcing actor level scoping, target validity, and level room limits, and
// atomically clearing (user) or updating (agent) the entry's MemoryNotice.
func RestoreEntryVersion(m *Model, actor Actor, entryID string, targetVersion Version) ([]*leapmuxv1.StoredObject, error) {
	present, hasPresent := m.Object(entryID)
	if !hasPresent || present.Entry() == nil {
		return nil, &Refusal{Code: codes.NotFound, Text: "This entry does not exist."}
	}
	_, hasNotice := m.NoticeFor(EntryNoticeTarget(entryID))
	if actor.Agent != nil {
		if !m.Enabled() {
			return nil, ErrOff
		}
		if prevLvl, ok := LevelOf(present.Entry().GetLevel()); ok && !m.Gets(actor.Levels, prevLvl) {
			return nil, errOtherLevel
		}
		if !targetVersion.Object.GetDeleted() {
			if nextLvl, ok := LevelOf(targetVersion.Entry().GetLevel()); ok && !m.Gets(actor.Levels, nextLvl) {
				return nil, errOtherLevel
			}
		}
	}

	target := EntryNoticeTarget(entryID)
	var objects []*leapmuxv1.StoredObject
	if targetVersion.Object.GetDeleted() {
		if !present.Object.GetDeleted() {
			objects = append(objects, deletion(entryID, actor.Proto()))
		} else if actor.Agent != nil && !hasNotice {
			return nil, nil
		}
		return finishActorNotice(m, objects, target, actor, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, present.ChangeID, NoticeUpdateOptions{
			TargetLabel: present.Entry().GetTitle(),
			EntryLevel:  present.Entry().GetLevel(),
		}), nil
	}

	if targetVersion.Entry() == nil {
		return nil, &Refusal{Code: codes.NotFound, Text: "This version of the entry can no longer be restored."}
	}
	nextEntry := proto.CloneOf(targetVersion.Entry())
	nextEntry.Passage = nil
	nextLevel, ok := LevelOf(nextEntry.GetLevel())
	if !ok {
		return nil, &Refusal{Code: codes.InvalidArgument, Text: "Choose a level."}
	}
	if err := m.checkTarget(nextLevel); err != nil {
		return nil, err
	}
	d := &draft{
		id:      entryID,
		present: present,
		next:    nextEntry,
		level:   nextLevel,
		deleted: false,
	}
	if err := m.checkRoom([]*draft{d}); err != nil {
		return nil, err
	}
	unchanged := !present.Object.GetDeleted() &&
		sameContent(present.Entry(), nextEntry) &&
		present.Entry().GetConfirmed() == nextEntry.GetConfirmed()
	if !unchanged {
		objects = append(objects, &leapmuxv1.StoredObject{
			ObjectId:  seal.MemoryObjectPrefix + entryID,
			ChangedBy: actor.Proto(),
			Body:      &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: nextEntry},
		})
	} else if actor.Agent != nil && !hasNotice {
		return nil, nil
	}
	return finishActorNotice(m, objects, target, actor, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, present.ChangeID, NoticeUpdateOptions{
		TargetLabel: nextEntry.GetTitle(),
		EntryLevel:  nextEntry.GetLevel(),
	}), nil
}

// RestoreNoticeTarget restores a non-role MemoryNotice target (Entry, Instructions, Settings, or
// Launch Defaults) to chosen and atomically updates (agent) or clears (user) the target's notice,
// even when the restored state matches the current state (net-zero restore).
func RestoreNoticeTarget(m *Model, actor Actor, noticeV Version, chosen NoticeHistoryEntry) ([]*leapmuxv1.StoredObject, error) {
	notice := noticeV.Object.GetMemoryNotice()
	target := notice.GetTarget()
	if actor.Agent != nil && !m.Enabled() && (target.GetEntryId() != "" || target.GetInstructionsLevel() != nil) {
		return nil, ErrOff
	}
	ensureNotice := func(objs []*leapmuxv1.StoredObject) []*leapmuxv1.StoredObject {
		noticeObjID := seal.MemoryObjectPrefix + NoticeObjectID(NoticeID(target))
		for _, o := range objs {
			if o.GetObjectId() == noticeObjID {
				return objs
			}
		}
		return finishActorNotice(m, objs, target, actor, notice.GetKind(), notice.GetBaselineChangeId(), NoticeUpdateOptions{})
	}

	switch t := target.GetTarget().(type) {
	case *leapmuxv1.MemoryNoticeTarget_EntryId:
		return RestoreEntryVersion(m, actor, t.EntryId, chosen.TargetVersion)

	case *leapmuxv1.MemoryNoticeTarget_InstructionsLevel:
		lvl, ok := LevelOf(t.InstructionsLevel)
		if !ok {
			return nil, refuse(codes.InvalidArgument, "Invalid instructions level.")
		}
		if actor.Agent != nil && !m.Gets(actor.Levels, lvl) {
			return nil, refuse(codes.PermissionDenied, "An agent can only change its own levels.")
		}
		present := m.InstructionsOf(lvl)
		objs, err := SetInstructions(m, actor, lvl.Proto(), present.ChangeID, chosen.InstructionsText)
		if err != nil {
			return nil, err
		}
		return ensureNotice(objs), nil

	case *leapmuxv1.MemoryNoticeTarget_Settings:
		enabled := false
		if !chosen.VirtualBaseline && !chosen.TargetVersion.Object.GetDeleted() {
			enabled = chosen.TargetVersion.Object.GetMemorySettings().GetEnabled()
		}
		objs, err := SetSettings(m, actor, &enabled)
		if err != nil {
			return nil, err
		}
		return ensureNotice(objs), nil

	case *leapmuxv1.MemoryNoticeTarget_LaunchDefaults:
		var desired *leapmuxv1.LaunchDefaults
		if chosen.VirtualBaseline || chosen.TargetVersion.Object.GetDeleted() {
			desired = NormalizeLaunchDefaults(nil)
		} else {
			desired = NormalizeLaunchDefaults(proto.CloneOf(chosen.TargetVersion.Object.GetLaunchDefaults()))
		}
		ver, _ := m.LaunchDefaultsVersion()
		expected := ver.ChangeID
		objs, err := SetLaunchDefaults(m, actor, desired, &expected)
		if err != nil {
			return nil, err
		}
		return ensureNotice(objs), nil

	default:
		return nil, refuse(codes.NotFound, "This memory notice does not exist.")
	}
}
