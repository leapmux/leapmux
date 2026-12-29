package memory

import (
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/hiddenchars"
	"github.com/leapmux/leapmux/internal/util/optionids"
)

// Package memory rules for settings, roles, instructions, launch defaults, and repository links.

// ErrChanged: another device changed the same thing since the caller read it.
var ErrChanged = &Refusal{Code: codes.Aborted, Text: "Somebody changed this meanwhile. Look at it again."}

// ErrRepositoryRoleReadOnly refuses editing or deleting a role defined in .leapmux/conf/roles.yaml.
var ErrRepositoryRoleReadOnly = &Refusal{Code: codes.InvalidArgument, Text: "This role comes from .leapmux/conf/roles.yaml. Edit the file."}

// SetSettings changes whether shared memory is on or off. A nil enabled leaves it unchanged for users
// and returns InvalidArgument for agents. Agent writes upsert a MemoryNotice; user writes clear any live
// notice (including on net-zero saves).
func SetSettings(m *Model, actor Actor, enabled *bool) ([]*leapmuxv1.StoredObject, error) {
	if enabled == nil && actor.Agent != nil {
		return nil, refuse(codes.InvalidArgument, "Choose whether shared memory is on or off.")
	}
	next := &leapmuxv1.MemorySettings{Enabled: m.Enabled()}
	if enabled != nil {
		next.Enabled = *enabled
	}
	target := SettingsNoticeTarget()
	if next.GetEnabled() == m.Enabled() {
		return clearNoticeOnNoop(m, actor, target), nil
	}
	obj := actorObject(SettingsID, actor, &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemorySettings{MemorySettings: next}})
	present, _ := m.SettingsVersion()
	return finishActorNotice(m, []*leapmuxv1.StoredObject{obj}, target, actor, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, present.ChangeID, NoticeUpdateOptions{}), nil
}

// ValidDefaultPermission reports whether v is a known DefaultPermission enum value.
func ValidDefaultPermission(v leapmuxv1.DefaultPermission) bool {
	switch v {
	case leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_UNSPECIFIED,
		leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
		leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
		leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT:
		return true
	default:
		return false
	}
}

// NormalizeDefaultPermission maps UNSPECIFIED to SMART.
func NormalizeDefaultPermission(v leapmuxv1.DefaultPermission) leapmuxv1.DefaultPermission {
	if v == leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_UNSPECIFIED {
		return leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART
	}
	return v
}

// CleanLaunchDefault returns a normalized copy of d with trimmed model/effort and SMART for UNSPECIFIED permission.
func CleanLaunchDefault(d *leapmuxv1.LaunchDefault) *leapmuxv1.LaunchDefault {
	return &leapmuxv1.LaunchDefault{
		Provider:   d.GetProvider(),
		Model:      strings.TrimSpace(d.GetModel()),
		Effort:     strings.TrimSpace(d.GetEffort()),
		Permission: NormalizeDefaultPermission(d.GetPermission()),
	}
}

type launchDefaultSlot struct {
	label string
	get   func(*leapmuxv1.LaunchDefaults) *leapmuxv1.LaunchDefault
	set   func(*leapmuxv1.LaunchDefaults, *leapmuxv1.LaunchDefault)
}

var launchDefaultSlots = [...]launchDefaultSlot{
	{
		label: "New agent tabs",
		get:   func(d *leapmuxv1.LaunchDefaults) *leapmuxv1.LaunchDefault { return d.GetNewTabs() },
		set:   func(d *leapmuxv1.LaunchDefaults, v *leapmuxv1.LaunchDefault) { d.NewTabs = v },
	},
	{
		label: "Agents that an agent opens",
		get:   func(d *leapmuxv1.LaunchDefaults) *leapmuxv1.LaunchDefault { return d.GetOpenedByAgents() },
		set:   func(d *leapmuxv1.LaunchDefaults, v *leapmuxv1.LaunchDefault) { d.OpenedByAgents = v },
	},
	{
		label: "New automations",
		get:   func(d *leapmuxv1.LaunchDefaults) *leapmuxv1.LaunchDefault { return d.GetNewAutomations() },
		set:   func(d *leapmuxv1.LaunchDefaults, v *leapmuxv1.LaunchDefault) { d.NewAutomations = v },
	},
}

// NormalizeLaunchDefaults returns a copy with all three contexts non-nil and normalized.
func NormalizeLaunchDefaults(d *leapmuxv1.LaunchDefaults) *leapmuxv1.LaunchDefaults {
	out := &leapmuxv1.LaunchDefaults{}
	for _, slot := range launchDefaultSlots {
		slot.set(out, CleanLaunchDefault(slot.get(d)))
	}
	return out
}

// CheckLaunchDefault validates and normalizes one launch context's default settings.
func CheckLaunchDefault(d *leapmuxv1.LaunchDefault) (*leapmuxv1.LaunchDefault, error) {
	if !ValidDefaultPermission(d.GetPermission()) {
		return nil, refuse(codes.InvalidArgument, "Unknown default permission.")
	}
	if err := checkLaunchDefaultRawChars("The model", d.GetModel()); err != nil {
		return nil, err
	}
	if err := checkLaunchDefaultRawChars("The effort", d.GetEffort()); err != nil {
		return nil, err
	}
	clean := CleanLaunchDefault(d)
	provider := clean.GetProvider()
	if provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		if _, ok := leapmuxv1.AgentProvider_name[int32(provider)]; !ok {
			return nil, refuse(codes.InvalidArgument, "Unknown agent %d.", provider)
		}
	}
	if clean.GetModel() != "" && provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return nil, refuse(codes.InvalidArgument, "A model belongs to an agent. Choose the agent also.")
	}
	if clean.GetEffort() != "" && provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return nil, refuse(codes.InvalidArgument, "An effort belongs to an agent. Choose the agent also.")
	}
	if err := checkLaunchDefaultField("The model", clean.GetModel()); err != nil {
		return nil, err
	}
	if err := checkLaunchDefaultField("The effort", clean.GetEffort()); err != nil {
		return nil, err
	}
	return clean, nil
}

func checkLaunchDefaultRawChars(label, value string) error {
	if strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) || hiddenchars.IsHidden(r) }) {
		return refuse(codes.InvalidArgument, "%s cannot contain control or hidden characters.", label)
	}
	return nil
}

func checkLaunchDefaultField(label, value string) error {
	if value == "" {
		return nil
	}
	if len(value) > contracts.MemoryLimitsEntryTitleMaxBytes {
		return refuse(codes.InvalidArgument, "%s is longer than %d bytes.", label, contracts.MemoryLimitsEntryTitleMaxBytes)
	}
	return checkSecret(value)
}

type launchDefaultsPlan struct {
	next    *leapmuxv1.LaunchDefaults
	changed bool
}

func (m *Model) planLaunchDefaults(requested *leapmuxv1.LaunchDefaults, expectedChangeID *string) (launchDefaultsPlan, error) {
	if expectedChangeID != nil {
		if present, _ := m.LaunchDefaultsVersion(); present.ChangeID != *expectedChangeID {
			return launchDefaultsPlan{}, ErrChanged
		}
	}
	hasAny := false
	if requested != nil {
		for _, slot := range launchDefaultSlots {
			if slot.get(requested) != nil {
				hasAny = true
				break
			}
		}
	}
	if !hasAny {
		return launchDefaultsPlan{}, refuse(codes.InvalidArgument, "Choose at least one launch context to update.")
	}
	current := m.LaunchDefaults()
	next := proto.CloneOf(current)
	changed := false
	for _, slot := range launchDefaultSlots {
		reqSlot := slot.get(requested)
		if reqSlot == nil {
			continue
		}
		clean, err := CheckLaunchDefault(reqSlot)
		if err != nil {
			return launchDefaultsPlan{}, err
		}
		slot.set(next, clean)
		if !proto.Equal(clean, slot.get(current)) {
			changed = true
		}
	}
	return launchDefaultsPlan{next: next, changed: changed}, nil
}

// SetLaunchDefaults updates the account's launch defaults. Nil contexts stay unchanged; non-nil contexts replace stored values.
// When expectedChangeID is non-nil (including "" to assert absence) and differs from the stored change ID, it returns ErrChanged.
func SetLaunchDefaults(m *Model, actor Actor, requested *leapmuxv1.LaunchDefaults, expectedChangeID *string) ([]*leapmuxv1.StoredObject, error) {
	plan, err := m.planLaunchDefaults(requested, expectedChangeID)
	if err != nil {
		return nil, err
	}
	target := LaunchDefaultsNoticeTarget()
	if !plan.changed {
		return clearNoticeOnNoop(m, actor, target), nil
	}
	obj := &leapmuxv1.StoredObject{
		ObjectId:  seal.LaunchDefaultsObjectID,
		ChangedBy: actor.Proto(),
		Body:      &leapmuxv1.StoredObject_LaunchDefaults{LaunchDefaults: plan.next},
	}
	present, _ := m.LaunchDefaultsVersion()
	return finishActorNotice(m, []*leapmuxv1.StoredObject{obj}, target, actor, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, present.ChangeID, NoticeUpdateOptions{}), nil
}

// userObject completes an object that the user changes.
func userObject(id string, o *leapmuxv1.StoredObject) *leapmuxv1.StoredObject {
	return actorObject(id, Actor{}, o)
}

// actorObject completes an object under "memory/" with the given actor.
func actorObject(id string, actor Actor, o *leapmuxv1.StoredObject) *leapmuxv1.StoredObject {
	o.ObjectId, o.ChangedBy = seal.MemoryObjectPrefix+id, actor.Proto()
	return o
}

// latestDeletedInstructions returns the most recent non-forgotten deleted MemoryInstructions object
// for level, so re-creating instructions after a clear reuses its object ID for continuous history.
func (m *Model) latestDeletedInstructions(level Level) (Version, bool) {
	var best Version
	found := false
	for _, v := range m.deleted {
		inst := v.Object.GetMemoryInstructions()
		if inst == nil {
			continue
		}
		l, ok := LevelOf(inst.GetLevel())
		if !ok || l != level {
			continue
		}
		if !found ||
			v.ChangedAt.After(best.ChangedAt) ||
			(v.ChangedAt.Equal(best.ChangedAt) && v.Object.GetRevision() > best.Object.GetRevision()) ||
			(v.ChangedAt.Equal(best.ChangedAt) && v.Object.GetRevision() == best.Object.GetRevision() && v.ChangeID > best.ChangeID) {
			best, found = v, true
		}
	}
	return best, found
}

// SetInstructions changes the instructions of the user, of a repository, or of a workspace.
// expected is the change that the caller saw, and empty for a level without instructions. An
// empty text removes them.
func SetInstructions(m *Model, actor Actor, target *leapmuxv1.MemoryLevel, expected, text string) ([]*leapmuxv1.StoredObject, error) {
	level, ok := LevelOf(target)
	if !ok || level.Kind == LevelRole {
		return nil, refuse(codes.InvalidArgument, "Give the user, a repository, or a workspace. A role holds its own instructions.")
	}
	if actor.Agent != nil && !m.Gets(actor.Levels, level) {
		return nil, errOtherLevel
	}
	present := m.InstructionsOf(level)
	if present.ChangeID != expected {
		return nil, ErrChanged
	}
	text = cleanText(text)
	if err := checkFreeText("The instructions", text, contracts.MemoryLimitsInstructionsMaxBytes); err != nil {
		return nil, err
	}
	noticeTarget := InstructionsNoticeTarget(level.Proto())
	var (
		id        string
		reused    Version
		hasReused bool
		rest      = present.Objects
		out       []*leapmuxv1.StoredObject
	)
	if text != "" {
		if len(rest) == 0 {
			if err := m.checkTarget(level); err != nil {
				return nil, err
			}
			if prev, found := m.latestDeletedInstructions(level); found {
				id, reused, hasReused = prev.ID(), prev, true
			} else {
				id = m.opts.NewID()
			}
		} else {
			id, rest = rest[0].ID(), rest[1:]
		}
		if text != present.Text || len(rest) > 0 {
			out = append(out, actorObject(id, actor, &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemoryInstructions{
				MemoryInstructions: &leapmuxv1.MemoryInstructions{Level: level.Proto(), Text: text},
			}}))
		}
	}
	for _, v := range rest {
		out = append(out, deletion(v.ID(), actor.Proto()))
	}
	if len(out) == 0 {
		return clearNoticeOnNoop(m, actor, noticeTarget), nil
	}
	if actor.Agent != nil {
		var baselineRefs []*leapmuxv1.MemoryObjectRef
		if len(present.Objects) > 0 {
			baselineRefs = make([]*leapmuxv1.MemoryObjectRef, len(present.Objects))
			for i, v := range present.Objects {
				baselineRefs[i] = &leapmuxv1.MemoryObjectRef{ObjectId: v.Object.GetObjectId(), ChangeId: v.ChangeID}
			}
		} else if hasReused {
			baselineRefs = []*leapmuxv1.MemoryObjectRef{{ObjectId: reused.Object.GetObjectId(), ChangeId: reused.ChangeID}}
		}
		writtenIDs := make([]string, len(out))
		for i, o := range out {
			writtenIDs[i] = o.GetObjectId()
		}
		out = append(out, UpsertNotice(m, noticeTarget, actor, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, "", NoticeUpdateOptions{
			BaselineRefs:          baselineRefs,
			InstructionsObjectIDs: writtenIDs,
		}))
	} else if clr := ClearNotice(m, noticeTarget); clr != nil {
		out = append(out, clr)
	}
	return out, nil
}

type roleSavePlan struct {
	present Version
	exists  bool
	next    *leapmuxv1.MemoryRole
	changed bool
}

func (m *Model) planRoleSave(id, expected string, role *leapmuxv1.MemoryRole) (roleSavePlan, error) {
	if RepositoryRoleName(id) != "" {
		return roleSavePlan{}, ErrRepositoryRoleReadOnly
	}
	if err := checkObjectID(id); err != nil {
		return roleSavePlan{}, err
	}
	present, exists := m.objects[id]
	if exists && present.Object.GetMemoryRole() == nil {
		return roleSavePlan{}, refuse(codes.InvalidArgument, "This ID belongs to something else.")
	}
	if exists && present.Object.GetDeleted() {
		return roleSavePlan{}, refuse(codes.NotFound, "This role does not exist.")
	}
	if present.ChangeID != expected {
		return roleSavePlan{}, ErrChanged
	}
	next, err := m.checkRole(id, role)
	if err != nil {
		return roleSavePlan{}, err
	}
	changed := !exists || !proto.Equal(next, present.Object.GetMemoryRole())
	return roleSavePlan{present: present, exists: exists, next: next, changed: changed}, nil
}

// SaveRole creates or changes a role. expected is the change that the caller saw, and empty for
// a new role.
func SaveRole(m *Model, actor Actor, id, expected string, role *leapmuxv1.MemoryRole) ([]*leapmuxv1.StoredObject, error) {
	plan, err := m.planRoleSave(id, expected, role)
	if err != nil {
		return nil, err
	}
	target := RoleNoticeTarget(id)
	if !plan.changed {
		return clearNoticeOnNoop(m, actor, target), nil
	}
	kind := leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED
	baseline := plan.present.ChangeID
	if !plan.exists {
		kind = leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CREATED
		baseline = ""
	}
	return finishActorNotice(m, []*leapmuxv1.StoredObject{roleObjectBy(actor, id, plan.next)}, target, actor, kind, baseline, NoticeUpdateOptions{TargetLabel: plan.next.GetName()}), nil
}

func roleObjectBy(actor Actor, id string, role *leapmuxv1.MemoryRole) *leapmuxv1.StoredObject {
	return actorObject(id, actor, &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemoryRole{MemoryRole: role}})
}

// ValidRoleSystems are the operating system names accepted in RoleAgent.systems.
var ValidRoleSystems = []string{"macos", "linux", "windows"}

// CleanRole returns a role without the white space that nobody means, dropping any empty agent.
func CleanRole(role *leapmuxv1.MemoryRole) *leapmuxv1.MemoryRole {
	out := &leapmuxv1.MemoryRole{}
	if role != nil {
		out = proto.CloneOf(role)
	}
	out.Name = cleanTitle(out.GetName())
	out.Instructions = cleanText(out.GetInstructions())
	out.WhenToUse = cleanText(out.GetWhenToUse())
	var agents []*leapmuxv1.RoleAgent
	for _, a := range out.GetAgents() {
		cleaned := cleanRoleAgent(a)
		if cleaned != nil {
			agents = append(agents, cleaned)
		}
	}
	out.Agents = agents
	return out
}

func cleanRoleAgent(a *leapmuxv1.RoleAgent) *leapmuxv1.RoleAgent {
	if a == nil {
		return nil
	}
	out := proto.CloneOf(a)
	out.Model = strings.TrimSpace(out.GetModel())
	out.Effort = strings.TrimSpace(out.GetEffort())
	switch p := out.GetPermissions().(type) {
	case *leapmuxv1.RoleAgent_PermissionMode:
		mode := strings.TrimSpace(p.PermissionMode)
		if mode == "" {
			out.Permissions = nil
		} else {
			p.PermissionMode = mode
		}
	case *leapmuxv1.RoleAgent_PermissionPreset:
		if p.PermissionPreset == leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
			out.Permissions = nil
		}
	}
	if len(out.Options) > 0 {
		cleaned := make(map[string]string, len(out.Options))
		for k, v := range out.Options {
			ck, cv := strings.TrimSpace(k), strings.TrimSpace(v)
			if cv == "" {
				continue
			}
			cleaned[ck] = cv
		}
		if len(cleaned) > 0 {
			out.Options = cleaned
		} else {
			out.Options = nil
		}
	} else {
		out.Options = nil
	}
	out.Workers = cleanStringSlice(out.Workers)
	out.Systems = cleanStringSlice(out.Systems)
	if out.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED &&
		out.GetModel() == "" &&
		out.GetEffort() == "" &&
		out.GetPermissions() == nil &&
		len(out.Options) == 0 &&
		len(out.Workers) == 0 &&
		len(out.Systems) == 0 {
		return nil
	}
	return out
}

func cleanStringSlice(in []string) []string {
	var out []string
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// CheckRole validates a role's fields, limits, and agent list without checking uniqueness against a store.
func CheckRole(role *leapmuxv1.MemoryRole) (*leapmuxv1.MemoryRole, error) {
	next := CleanRole(role)
	switch {
	case next.GetName() == "":
		return nil, refuse(codes.InvalidArgument, "A role needs a name.")
	case strings.ContainsFunc(next.GetName(), unicode.IsControl):
		return nil, refuse(codes.InvalidArgument, "The name of a role is one line.")
	}
	if err := checkFreeText("The name", next.GetName(), contracts.MemoryLimitsRoleNameMaxBytes); err != nil {
		return nil, err
	}
	if err := checkFreeText("The instructions", next.GetInstructions(), contracts.MemoryLimitsInstructionsMaxBytes); err != nil {
		return nil, err
	}
	if err := checkFreeText("When to use it", next.GetWhenToUse(), contracts.MemoryLimitsRoleWhenToUseMaxBytes); err != nil {
		return nil, err
	}
	if len(next.GetAgents()) > contracts.MemoryLimitsRoleAgentsMax {
		return nil, refuse(codes.InvalidArgument, "A role can have at most %d agents.", contracts.MemoryLimitsRoleAgentsMax)
	}
	several := len(next.GetAgents()) > 1
	for _, a := range next.GetAgents() {
		if err := checkRoleAgent(a, several); err != nil {
			return nil, err
		}
	}
	return next, nil
}

func checkRoleAgent(a *leapmuxv1.RoleAgent, requireProvider bool) error {
	provider := a.GetProvider()
	if provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		if _, ok := leapmuxv1.AgentProvider_name[int32(provider)]; !ok {
			return refuse(codes.InvalidArgument, "Unknown program %d.", provider)
		}
	}
	switch {
	case requireProvider && provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED:
		return refuse(codes.InvalidArgument, "Choose a program for each agent.")
	case a.GetPermissionMode() != "" && provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED:
		return refuse(codes.InvalidArgument, "A permission mode belongs to a program. Choose the program also.")
	case len(a.GetOptions()) > 0 && provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED:
		return refuse(codes.InvalidArgument, "An option belongs to a program. Choose the program also.")
	}
	if preset := a.GetPermissionPreset(); preset != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
		if preset != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART && preset != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS {
			return refuse(codes.InvalidArgument, "Unknown permission preset %d.", preset)
		}
	}
	for _, field := range []string{a.GetModel(), a.GetEffort(), a.GetPermissionMode()} {
		if err := checkSecret(field); err != nil {
			return err
		}
	}
	for _, k := range slices.Sorted(maps.Keys(a.GetOptions())) {
		switch k {
		case "":
			return refuse(codes.InvalidArgument, "An option needs an ID.")
		case optionids.Model, optionids.Effort, optionids.PermissionMode:
			return refuse(codes.InvalidArgument, "Set %s in its own field, not in options.", k)
		}
		if err := checkSecret(k); err != nil {
			return err
		}
		if err := checkSecret(a.GetOptions()[k]); err != nil {
			return err
		}
	}
	if len(a.GetWorkers()) > contracts.MemoryLimitsRoleLimitsMax {
		return refuse(codes.InvalidArgument, "An agent can list at most %d machines.", contracts.MemoryLimitsRoleLimitsMax)
	}
	for _, w := range a.GetWorkers() {
		if err := checkSecret(w); err != nil {
			return err
		}
	}
	for _, sys := range a.GetSystems() {
		if !slices.Contains(ValidRoleSystems, sys) {
			return refuse(codes.InvalidArgument, "Unknown system %q. Use macos, linux, or windows.", sys)
		}
	}
	return nil
}

func checkSecret(text string) error {
	if name := FindSecret(text); name != "" {
		return refuse(codes.InvalidArgument, "This text contains %s. LeapMux does not save secrets in the memory. Remove it, and save again.", SecretPhrase(name))
	}
	return nil
}

// checkRole returns a role as the account store keeps it, or why nobody may store it.
func (m *Model) checkRole(id string, role *leapmuxv1.MemoryRole) (*leapmuxv1.MemoryRole, error) {
	next, err := CheckRole(role)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(m.roles, func(v Version) bool {
		return v.ID() != id && strings.EqualFold(v.Object.GetMemoryRole().GetName(), next.GetName())
	}) {
		return nil, refuse(codes.AlreadyExists, "Another role has this name.")
	}
	return next, nil
}

func (m *Model) planRoleDelete(id, expected string) (Version, error) {
	if RepositoryRoleName(id) != "" {
		return Version{}, ErrRepositoryRoleReadOnly
	}
	role, ok := m.role(id)
	if !ok {
		return Version{}, refuse(codes.NotFound, "This role does not exist.")
	}
	if expected != "" && role.ChangeID != expected {
		return Version{}, ErrChanged
	}
	return role, nil
}

// DeleteRole returns Batch 1 of deleting a role: [role_deletion, role_notice_upsert_or_clear, ...entry_deletions]
// capped to contracts.MemoryLimitsObjectsPerChange so the role and its notice always commit atomically in Batch 1.
// Agent deletions keep per-entry notices intact (suppressed while the role stays deleted); user deletions remove them.
func DeleteRole(m *Model, actor Actor, id, expected string) ([]*leapmuxv1.StoredObject, error) {
	roleV, err := m.planRoleDelete(id, expected)
	if err != nil {
		return nil, err
	}
	level := Level{Kind: LevelRole, ID: id}
	var deletedEntryIDs []string
	for _, v := range m.entries {
		if l, ok := LevelOf(v.Entry().GetLevel()); ok && l == level {
			deletedEntryIDs = append(deletedEntryIDs, v.ID())
		}
	}
	out := finishActorNotice(m, []*leapmuxv1.StoredObject{deletion(id, actor.Proto())}, RoleNoticeTarget(id), actor, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, roleV.ChangeID, NoticeUpdateOptions{
		TargetLabel:     roleV.Object.GetMemoryRole().GetName(),
		DeletedEntryIDs: deletedEntryIDs,
	})
	remaining := contracts.MemoryLimitsObjectsPerChange - len(out)
	out = append(out, m.deleteRoleLevelLimited(actor, id, remaining)...)
	return out, nil
}

// DeleteRoleEntries returns deletions for any remaining entries, instructions, or (for user callers)
// per-entry notices on a role level, capped to contracts.MemoryLimitsObjectsPerChange.
func DeleteRoleEntries(m *Model, actor Actor, id string) []*leapmuxv1.StoredObject {
	return m.deleteRoleLevelLimited(actor, id, contracts.MemoryLimitsObjectsPerChange)
}

func (m *Model) deleteRoleLevelLimited(actor Actor, roleID string, limit int) []*leapmuxv1.StoredObject {
	if limit <= 0 {
		return nil
	}
	level := Level{Kind: LevelRole, ID: roleID}
	var out []*leapmuxv1.StoredObject
	for _, v := range m.entries {
		if len(out) >= limit {
			return out
		}
		if l, ok := LevelOf(v.Entry().GetLevel()); ok && l == level {
			out = append(out, deletion(v.ID(), actor.Proto()))
		}
	}
	for _, v := range m.InstructionsOf(level).Objects {
		if len(out) >= limit {
			return out
		}
		out = append(out, deletion(v.ID(), actor.Proto()))
	}
	if actor.Agent == nil && len(out) < limit {
		out = append(out, DeleteRoleEntryNotices(m, roleID, limit-len(out))...)
	}
	return out
}

// RestoreRole restores a live or deleted role to targetVersion (and restores candidateEntryIDs
// when bringing back a deleted role, capped to fit in Batch 1).
func RestoreRole(m *Model, actor Actor, roleID, expectedChangeID string, targetVersion Version, candidateEntryIDs []string) ([]*leapmuxv1.StoredObject, error) {
	if RepositoryRoleName(roleID) != "" {
		return nil, ErrRepositoryRoleReadOnly
	}
	present, hasPresent := m.Object(roleID)
	if !hasPresent || present.Object.GetMemoryRole() == nil {
		return nil, refuse(codes.NotFound, "This role does not exist.")
	}
	if expectedChangeID != "" && present.ChangeID != expectedChangeID {
		return nil, ErrChanged
	}
	target := RoleNoticeTarget(roleID)
	if targetVersion.Object.GetDeleted() {
		if present.Object.GetDeleted() {
			if actor.Agent != nil {
				if _, hasNotice := m.NoticeFor(target); !hasNotice {
					return nil, nil
				}
				deletedEntryIDs := slices.Clone(candidateEntryIDs)
				if len(deletedEntryIDs) == 0 {
					deletedEntryIDs = DeletedRoleEntryIDs(m, roleID, BaseChangeID(present.ChangeID))
				}
				return []*leapmuxv1.StoredObject{UpsertNotice(m, target, actor, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, present.ChangeID, NoticeUpdateOptions{
					TargetLabel:     present.Object.GetMemoryRole().GetName(),
					DeletedEntryIDs: deletedEntryIDs,
				})}, nil
			}
			return clearNoticeOnNoop(m, actor, target), nil
		}
		return DeleteRole(m, actor, roleID, present.ChangeID)
	}
	cleanTarget, err := CheckRole(targetVersion.Object.GetMemoryRole())
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(m.roles, func(v Version) bool {
		return v.ID() != roleID && strings.EqualFold(v.Object.GetMemoryRole().GetName(), cleanTarget.GetName())
	}) {
		return nil, refuse(codes.AlreadyExists, "Another role already has the name “%s”. Rename or delete it first.", cleanTarget.GetName())
	}
	if !present.Object.GetDeleted() && proto.Equal(cleanTarget, present.Object.GetMemoryRole()) {
		if actor.Agent != nil {
			if _, hasNotice := m.NoticeFor(target); !hasNotice {
				return nil, nil
			}
			return []*leapmuxv1.StoredObject{UpsertNotice(m, target, actor, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, present.ChangeID, NoticeUpdateOptions{
				TargetLabel: cleanTarget.GetName(),
			})}, nil
		}
		return clearNoticeOnNoop(m, actor, target), nil
	}
	out := finishActorNotice(m, []*leapmuxv1.StoredObject{roleObjectBy(actor, roleID, cleanTarget)}, target, actor, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, present.ChangeID, NoticeUpdateOptions{
		TargetLabel: cleanTarget.GetName(),
	})
	if present.Object.GetDeleted() && len(candidateEntryIDs) > 0 {
		out = append(out, restoreRoleEntriesLimited(m, actor, roleID, candidateEntryIDs, contracts.MemoryLimitsObjectsPerChange-len(out))...)
	}
	return out, nil
}

// RestoreRoleEntries restores remaining deleted candidate entries for a role in Batch 2+ of RestoreMemoryRole.
func RestoreRoleEntries(m *Model, actor Actor, roleID string, candidateEntryIDs []string) []*leapmuxv1.StoredObject {
	return restoreRoleEntriesLimited(m, actor, roleID, candidateEntryIDs, contracts.MemoryLimitsObjectsPerChange)
}

func restoreRoleEntriesLimited(m *Model, actor Actor, roleID string, candidateEntryIDs []string, maxObjects int) []*leapmuxv1.StoredObject {
	if maxObjects <= 0 || len(candidateEntryIDs) == 0 {
		return nil
	}
	level := Level{Kind: LevelRole, ID: roleID}
	liveCount := 0
	for _, v := range m.entries {
		if l, ok := LevelOf(v.Entry().GetLevel()); ok && l == level {
			liveCount++
		}
	}
	limit := min(maxObjects, max(0, contracts.MemoryLimitsEntriesPerLevel-liveCount))
	if limit <= 0 {
		return nil
	}
	seen := make(map[string]bool, len(candidateEntryIDs))
	var out []*leapmuxv1.StoredObject
	for _, entryID := range candidateEntryIDs {
		if len(out) >= limit {
			break
		}
		if entryID == "" || seen[entryID] {
			continue
		}
		seen[entryID] = true
		ev, ok := m.Object(entryID)
		if !ok || !ev.Object.GetDeleted() || ev.Entry() == nil {
			continue
		}
		l, ok := LevelOf(ev.Entry().GetLevel())
		if !ok || l != level {
			continue
		}
		entry := proto.CloneOf(ev.Entry())
		entry.Passage = nil
		out = append(out, actorObject(entryID, actor, &leapmuxv1.StoredObject{
			Body: &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: entry},
		}))
	}
	return out
}

// Link declares that keys belong to one repository. Everything that one of them was linked to
// before joins them.
func Link(m *Model, keys []string) ([]*leapmuxv1.StoredObject, error) {
	var joined []string
	for _, key := range keys {
		if key == "" || len(key) > contracts.MemoryLimitsRepositoryKeyMaxBytes {
			return nil, refuse(codes.InvalidArgument, "Give the key of each repository, with at most %d bytes.", contracts.MemoryLimitsRepositoryKeyMaxBytes)
		}
		for _, linked := range m.LinkedRepositories(key) {
			if !slices.Contains(joined, linked) {
				joined = append(joined, linked)
			}
		}
	}
	switch {
	case len(joined) < 2:
		return nil, refuse(codes.InvalidArgument, "Give two different repositories.")
	case len(joined) > contracts.MemoryLimitsRepositoriesPerGroup:
		return nil, refuse(codes.FailedPrecondition, "At most %d repositories can be one repository.", contracts.MemoryLimitsRepositoriesPerGroup)
	}
	slices.Sort(joined)
	groups := m.groupsWith(joined)
	if len(groups) == 1 && len(groupKeys(groups[0])) == len(joined) {
		return nil, nil
	}
	id := ""
	var out []*leapmuxv1.StoredObject
	for _, v := range groups {
		if id == "" {
			id = v.ID()
		} else {
			out = append(out, deletion(v.ID(), Actor{}.Proto()))
		}
	}
	if id == "" {
		id = m.opts.NewID()
	}
	return append(out, groupObject(id, joined)), nil
}

// Unlink separates one repository from the others.
func Unlink(m *Model, key string) ([]*leapmuxv1.StoredObject, error) {
	groups := m.groupsWith([]string{key})
	if len(groups) == 0 {
		return nil, refuse(codes.NotFound, "This repository is not linked to another one.")
	}
	var out []*leapmuxv1.StoredObject
	for _, v := range groups {
		left := slices.DeleteFunc(slices.Clone(groupKeys(v)), func(k string) bool { return k == key })
		if len(left) < 2 {
			out = append(out, deletion(v.ID(), Actor{}.Proto()))
		} else {
			out = append(out, groupObject(v.ID(), left))
		}
	}
	return out, nil
}

func (m *Model) groupsWith(keys []string) []Version {
	return slices.DeleteFunc(slices.Clone(m.groups), func(v Version) bool {
		return !slices.ContainsFunc(groupKeys(v), func(key string) bool { return slices.Contains(keys, key) })
	})
}

func groupKeys(v Version) []string { return v.Object.GetMemoryRepositoryGroup().GetRepositoryKeys() }

func groupObject(id string, keys []string) *leapmuxv1.StoredObject {
	return userObject(id, &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemoryRepositoryGroup{
		MemoryRepositoryGroup: &leapmuxv1.MemoryRepositoryGroup{RepositoryKeys: keys},
	}})
}

// SeenUntil returns the latest change that the memory view of any device showed.
func (m *Model) SeenUntil() time.Time {
	state := m.objects[ReadStateID].Object.GetMemoryReadState()
	if state.GetSeenUntil() == nil {
		return time.Time{}
	}
	return state.GetSeenUntil().AsTime()
}

// MarkSeen says that the memory view showed every change up to a time. It never goes back.
func MarkSeen(m *Model, until time.Time) []*leapmuxv1.StoredObject {
	if !until.After(m.SeenUntil()) {
		return nil
	}
	return []*leapmuxv1.StoredObject{userObject(ReadStateID, &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemoryReadState{
		MemoryReadState: &leapmuxv1.MemoryReadState{SeenUntil: timestamppb.New(until)},
	}})}
}

// withoutHidden removes each character that the app would show as a sign. The control characters and the separators of
// lines stay: checkTitle refuses them, and cleanText gives them a form.
func withoutHidden(text string) string {
	return hiddenchars.Replace(text, func(r rune) string {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return string(r)
		}
		return ""
	})
}

// cleanTitle removes the hidden characters, and the white space around a title. checkTitle refuses the rest.
func cleanTitle(title string) string { return strings.TrimSpace(withoutHidden(title)) }

func checkTitle(title string) error {
	switch {
	case title == "":
		return refuse(codes.InvalidArgument, "An entry needs a title.")
	case strings.ContainsFunc(title, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }):
		return refuse(codes.InvalidArgument, "The title of an entry is one line.")
	}
	return checkFreeText("The title", title, contracts.MemoryLimitsEntryTitleMaxBytes)
}

var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// cleanText gives a text plain line ends, and it removes the hidden characters, the control characters except a
// line end and a tab, the white space at its end, and the empty lines at its start.
func cleanText(text string) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case r == '\u2028' || r == '\u2029': // The separators of lines and of paragraphs.
			return '\n'
		case unicode.IsControl(r) && r != '\n' && r != '\t':
			return -1
		}
		return r
	}, lineEnds.Replace(withoutHidden(text)))
	return strings.TrimRightFunc(strings.TrimLeft(text, "\n"), unicode.IsSpace)
}

// checkFreeText refuses a text that is too long or that holds a secret.
func checkFreeText(what, text string, limit int) error {
	if len(text) > limit {
		return refuse(codes.InvalidArgument, "%s is longer than %d bytes.", what, limit)
	}
	if name := FindSecret(text); name != "" {
		return refuse(codes.InvalidArgument, "This text contains %s. LeapMux does not save secrets in the memory. Remove it, and save again.", SecretPhrase(name))
	}
	return nil
}
