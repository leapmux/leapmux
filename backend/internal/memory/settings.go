package memory

import (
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
)

// Only the user calls the functions of this file. Each one returns the objects to write, and none
// when nothing changes.

// ErrChanged: another device changed the same thing since the caller read it.
var ErrChanged = &Refusal{Code: codes.Aborted, Text: "Somebody changed this meanwhile. Look at it again."}

// SetSettings changes the switch and the mode. A nil value stays.
func SetSettings(m *Model, enabled *bool, mode *leapmuxv1.MemoryMode) ([]*leapmuxv1.StoredObject, error) {
	next := &leapmuxv1.MemorySettings{Enabled: m.Enabled(), Mode: m.Mode()}
	if enabled != nil {
		next.Enabled = *enabled
	}
	if mode != nil {
		if *mode != leapmuxv1.MemoryMode_MEMORY_MODE_SMART && *mode != leapmuxv1.MemoryMode_MEMORY_MODE_BYPASS {
			return nil, refuse(codes.InvalidArgument, "The mode is Smart or Bypass.")
		}
		next.Mode = *mode
	}
	if next.GetEnabled() == m.Enabled() && next.GetMode() == m.Mode() {
		return nil, nil
	}
	return []*leapmuxv1.StoredObject{userObject(SettingsID, &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemorySettings{MemorySettings: next}})}, nil
}

// userObject completes an object that the user changes.
func userObject(id string, o *leapmuxv1.StoredObject) *leapmuxv1.StoredObject {
	o.ObjectId, o.ChangedBy = seal.MemoryObjectPrefix+id, Actor{}.Proto()
	return o
}

// SetInstructions changes the instructions of the user, of a repository, or of a workspace.
// expected is the change that the caller saw, and empty for a level without instructions. An
// empty text removes them.
func SetInstructions(m *Model, target *leapmuxv1.MemoryLevel, expected, text string) ([]*leapmuxv1.StoredObject, error) {
	level, ok := LevelOf(target)
	if !ok || level.Kind == LevelRole {
		return nil, refuse(codes.InvalidArgument, "Give the user, a repository, or a workspace. A role holds its own instructions.")
	}
	present := m.InstructionsOf(level)
	if present.ChangeID != expected {
		return nil, ErrChanged
	}
	text = cleanText(text)
	if err := checkFreeText("The instructions", text, contracts.MemoryLimitsInstructionsMaxBytes); err != nil {
		return nil, err
	}
	var (
		id   string
		rest = present.Objects
		out  []*leapmuxv1.StoredObject
	)
	if text != "" {
		if len(rest) == 0 {
			if err := m.checkTarget(level); err != nil {
				return nil, err
			}
			id = m.opts.NewID()
		} else {
			id, rest = rest[0].ID(), rest[1:]
		}
		if text != present.Text || len(rest) > 0 {
			out = append(out, userObject(id, &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemoryInstructions{
				MemoryInstructions: &leapmuxv1.MemoryInstructions{Level: level.Proto(), Text: text},
			}}))
		}
	}
	for _, v := range rest {
		out = append(out, deletion(v.ID(), Actor{}.Proto()))
	}
	return out, nil
}

// SaveRole creates or changes a role. expected is the change that the caller saw, and empty for
// a new role.
func SaveRole(m *Model, id, expected string, role *leapmuxv1.MemoryRole) ([]*leapmuxv1.StoredObject, error) {
	if err := checkObjectID(id); err != nil {
		return nil, err
	}
	present, exists := m.objects[id]
	if exists && present.Object.GetMemoryRole() == nil {
		return nil, refuse(codes.InvalidArgument, "This ID belongs to something else.")
	}
	if exists && present.Object.GetDeleted() {
		return nil, refuse(codes.NotFound, "This role does not exist.")
	}
	if present.ChangeID != expected {
		return nil, ErrChanged
	}
	next, err := m.checkRole(id, role)
	if err != nil {
		return nil, err
	}
	if exists && proto.Equal(next, present.Object.GetMemoryRole()) {
		return nil, nil
	}
	return []*leapmuxv1.StoredObject{roleObject(id, next)}, nil
}

func roleObject(id string, role *leapmuxv1.MemoryRole) *leapmuxv1.StoredObject {
	return userObject(id, &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemoryRole{MemoryRole: role}})
}

// cleanRole returns a role without the white space that nobody means.
func cleanRole(role *leapmuxv1.MemoryRole) *leapmuxv1.MemoryRole {
	out := &leapmuxv1.MemoryRole{}
	if role != nil {
		out = proto.CloneOf(role)
	}
	out.Name, out.Instructions = strings.TrimSpace(out.GetName()), cleanText(out.GetInstructions())
	out.Model, out.Effort = strings.TrimSpace(out.GetModel()), strings.TrimSpace(out.GetEffort())
	return out
}

// checkRole returns a role as the account store keeps it, or why nobody may store it.
func (m *Model) checkRole(id string, role *leapmuxv1.MemoryRole) (*leapmuxv1.MemoryRole, error) {
	next := cleanRole(role)
	switch {
	case next.GetName() == "":
		return nil, refuse(codes.InvalidArgument, "A role needs a name.")
	case strings.ContainsFunc(next.GetName(), unicode.IsControl):
		return nil, refuse(codes.InvalidArgument, "The name of a role is one line.")
	case next.GetPermissionMode() != "" && next.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED:
		return nil, refuse(codes.InvalidArgument, "A permission mode belongs to a program. Choose the program also.")
	case slices.ContainsFunc(m.roles, func(v Version) bool {
		return v.ID() != id && strings.EqualFold(v.Object.GetMemoryRole().GetName(), next.GetName())
	}):
		return nil, refuse(codes.AlreadyExists, "Another role has this name.")
	}
	if err := checkFreeText("The name", next.GetName(), contracts.MemoryLimitsRoleNameMaxBytes); err != nil {
		return nil, err
	}
	if err := checkFreeText("The instructions", next.GetInstructions(), contracts.MemoryLimitsInstructionsMaxBytes); err != nil {
		return nil, err
	}
	return next, nil
}

// DeleteRole returns the deletion of a role with its entries. The role is the last one, so after
// an interruption it has fewer entries, and a repeated call continues. expected can be empty in a
// repeated call.
func DeleteRole(m *Model, id, expected string) ([]*leapmuxv1.StoredObject, error) {
	role, ok := m.role(id)
	if !ok {
		return nil, refuse(codes.NotFound, "This role does not exist.")
	}
	if expected != "" && role.ChangeID != expected {
		return nil, ErrChanged
	}
	return append(m.deleteLevel(Level{Kind: LevelRole, ID: id}), deletion(id, Actor{}.Proto())), nil
}

// deleteLevel returns the deletion of everything on a level.
func (m *Model) deleteLevel(level Level) []*leapmuxv1.StoredObject {
	var out []*leapmuxv1.StoredObject
	for _, v := range m.entries {
		if l, ok := LevelOf(v.Entry().GetLevel()); ok && l == level {
			out = append(out, deletion(v.ID(), Actor{}.Proto()))
		}
	}
	for _, v := range m.InstructionsOf(level).Objects {
		out = append(out, deletion(v.ID(), Actor{}.Proto()))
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

// cleanTitle removes the white space around a title. checkTitle refuses the rest.
func cleanTitle(title string) string { return strings.TrimSpace(title) }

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

// cleanText gives a text plain line ends, and it removes the white space at its end and the empty
// lines at its start.
func cleanText(text string) string {
	return strings.TrimRightFunc(strings.TrimLeft(lineEnds.Replace(text), "\n"), unicode.IsSpace)
}

// checkFreeText refuses a text that is too long or that holds a secret.
func checkFreeText(what, text string, limit int) error {
	if len(text) > limit {
		return refuse(codes.InvalidArgument, "%s is longer than %d bytes.", what, limit)
	}
	if name := FindSecret(text); name != "" {
		return refuse(codes.InvalidArgument, "This text contains a %s. LeapMux does not save secrets in the memory. Remove it, and save again.", name)
	}
	return nil
}
