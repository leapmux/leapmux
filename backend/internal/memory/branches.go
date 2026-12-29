package memory

import (
	"cmp"
	"maps"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// An entry has the checkout in which somebody stated its text: the repository, the branch, and the commit. One
// object of the account says what became of each branch since then, so every machine shows the same.

// BranchesID is the ID of this object.
const BranchesID = "branches"

// originKey identifies an origin. A new branch with an old name has other commits, so it is another origin. When a
// branch goes on after its merge, its last commit is work of the branch for the entries from before the merge, and only
// the start of the later work for the next ones. So beforeFirstCommit keeps the two apart.
//
// Two branches with one name that start at one commit share the origin of the entries from before their first commit.
// Such an entry describes the code of this commit.
type originKey struct {
	repository, branch, commit string
	beforeFirstCommit          bool
}

func keyOfOrigin(origin *leapmuxv1.MemoryOrigin) originKey {
	return originKey{origin.GetRepositoryKey(), origin.GetBranch(), origin.GetCommit(), origin.GetBeforeFirstCommit()}
}

func keyOfBranch(row *leapmuxv1.MemoryBranch) originKey {
	return originKey{row.GetRepositoryKey(), row.GetBranch(), row.GetCommit(), row.GetBeforeFirstCommit()}
}

// newRow returns the row of an origin without a state.
func (k originKey) newRow() *leapmuxv1.MemoryBranch {
	return &leapmuxv1.MemoryBranch{RepositoryKey: k.repository, Branch: k.branch, Commit: k.commit, BeforeFirstCommit: k.beforeFirstCommit}
}

// hasBranchState reports whether an origin has a branch that can be merged later. The default branch has none,
// and nobody knows the branch when Git failed.
func hasBranchState(origin *leapmuxv1.MemoryOrigin) bool {
	return origin.GetCommit() != "" && !origin.GetDefaultBranch()
}

func (m *Model) branchRows() []*leapmuxv1.MemoryBranch {
	return m.objects[BranchesID].Object.GetMemoryBranches().GetBranches()
}

// BranchOf returns what became of the branch of an origin. An origin of the default branch counts as merged.
// A branch is gone when each machine of the user looked and none has it. missingSince is the time of the first
// of these looks.
func (m *Model) BranchOf(origin *leapmuxv1.MemoryOrigin) (state leapmuxv1.MemoryBranchState, missingSince time.Time) {
	const (
		open   = leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_UNSPECIFIED
		merged = leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_MERGED
		gone   = leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_GONE
	)
	if origin.GetDefaultBranch() {
		return merged, time.Time{}
	}
	if !hasBranchState(origin) {
		return open, time.Time{}
	}
	row := m.branchByKey[keyOfOrigin(origin)]
	switch {
	case row == nil:
		return open, time.Time{}
	case row.GetMerged():
		return merged, time.Time{}
	}
	m.machinesOnce.Do(func() {
		if m.opts.Machines != nil {
			m.machines = m.opts.Machines()
		}
	})
	machines := m.machines
	// Until the Hub gave the list, nobody knows which machines did not answer.
	if len(machines) == 0 || slices.ContainsFunc(machines, func(machine string) bool {
		return !slices.Contains(row.GetMissingOn(), machine) || slices.Contains(row.GetPresentOn(), machine)
	}) {
		return open, time.Time{}
	}
	return gone, row.GetMissingSince().AsTime()
}

// originOn returns the origin that a text keeps on a level. On the level of the user, of a role, or of another
// repository, the entry depends on no code of the repository that it came from.
func (m *Model) originOn(level Level, origin *leapmuxv1.MemoryOrigin) *leapmuxv1.MemoryOrigin {
	switch level.Kind {
	case LevelWorkspace:
		return origin
	case LevelRepository:
		if slices.Contains(m.LinkedRepositories(level.ID), origin.GetRepositoryKey()) {
			return origin
		}
	case LevelUser, LevelRole:
	}
	return nil
}

// markOf returns what the text of an entry says about its branch, such as "from feat/token-store". It is empty
// for a branch that is merged, and for one that nobody knows. Two entries of one workspace can come from
// different repositories, so an entry of another one than the ones of the agent also has its repository.
func (m *Model) markOf(origin *leapmuxv1.MemoryOrigin, repositories []string, repositoriesUnknown bool) string {
	if !hasBranchState(origin) {
		return ""
	}
	if state, _ := m.BranchOf(origin); state == leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_MERGED {
		return ""
	}
	mark := "from " + inline(origin.GetBranch())
	if origin.GetBranch() == "" {
		mark = "from commit " + inline(ShortCommit(origin.GetCommit()))
	}
	if !repositoriesUnknown && !slices.Contains(repositories, origin.GetRepositoryKey()) {
		mark += " in " + inline(path.Base(origin.GetRepositoryKey()))
	}
	return mark
}

// ShortCommit returns the start of a commit ID that a person reads.
func ShortCommit(commit string) string { return commit[:min(7, len(commit))] }

// BranchLook is what one machine found about the branch of an origin, in all of its clones.
type BranchLook struct {
	Origin *leapmuxv1.MemoryOrigin
	// Merged: the default branch of a clone has the work of the branch.
	Merged bool
	// Present: a clone still has the branch. Missing: the machine could read each of its clones, and none has
	// the branch. Neither one is true when a clone could not be read, or when a question about it failed.
	Present, Missing bool
	// Certain: one clone has the commit of the entry, and its default branch certainly lacks the work, also after a
	// new commit since this clone first missed the branch. A merge at the server can delete a branch before a clone
	// knows about the merge. Only such a machine can be the first one that misses the branch.
	Certain bool
	// Lost: no clone has the commit of the entry, so the machine can never be certain. Each default branch got a new
	// commit since its clone first missed the branch.
	Lost bool
}

// DroppedBranches has the rows that a machine removed from the object of the account.
type DroppedBranches map[originKey]bool

// OpenOrigins returns each origin whose branch is not merged, once: the ones of the entries, also of the
// deleted ones, the ones of the waiting questions, and earlier, which has the ones of the earlier versions.
func (m *Model) OpenOrigins(earlier []*leapmuxv1.MemoryOrigin) []*leapmuxv1.MemoryOrigin {
	var out []*leapmuxv1.MemoryOrigin
	for _, origin := range m.originsInUse(earlier) {
		if state, _ := m.BranchOf(origin); state != leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_MERGED {
			out = append(out, origin)
		}
	}
	return out
}

// originsInUse returns each origin with a branch, once, in a fixed order.
func (m *Model) originsInUse(earlier []*leapmuxv1.MemoryOrigin) []*leapmuxv1.MemoryOrigin {
	byKey := map[originKey]*leapmuxv1.MemoryOrigin{}
	add := func(origin *leapmuxv1.MemoryOrigin) {
		if hasBranchState(origin) {
			byKey[keyOfOrigin(origin)] = origin
		}
	}
	for _, origin := range earlier {
		add(origin)
	}
	for _, v := range slices.Concat(m.deleted, m.entries) {
		add(v.Entry().GetOrigin())
	}
	keys := slices.SortedFunc(maps.Keys(byKey), compareOriginKeys)
	out := make([]*leapmuxv1.MemoryOrigin, len(keys))
	for i, key := range keys {
		out[i] = byKey[key]
	}
	return out
}

func compareOriginKeys(a, b originKey) int {
	return cmp.Or(
		cmp.Compare(a.repository, b.repository), cmp.Compare(a.branch, b.branch), cmp.Compare(a.commit, b.commit),
		compareBool(a.beforeFirstCommit, b.beforeFirstCommit),
	)
}

// StoreBranchLooks returns the object with the state of each branch after a machine looked. It is nothing when
// the object says all of it already. earlier has the origins of the earlier versions, as for OpenOrigins.
//
// A row that nobody uses any more goes away together with the next news. Two machines can know different earlier
// versions, and one can need a row that the other one does not. So a row that only goes away is no news, and a
// machine removes each row at most once: dropped has the ones that it removed before, and the result has the new
// ones also. Without this, two machines could write in turns forever.
func StoreBranchLooks(m *Model, machineID string, looks []BranchLook, earlier []*leapmuxv1.MemoryOrigin, dropped DroppedBranches) ([]*leapmuxv1.StoredObject, DroppedBranches) {
	rows := map[originKey]*leapmuxv1.MemoryBranch{}
	for _, row := range m.branchRows() {
		rows[keyOfBranch(row)] = row
	}
	news := false
	for _, look := range looks {
		key := keyOfOrigin(look.Origin)
		if row := m.afterLook(proto.CloneOf(rows[key]), machineID, look); row != nil && !proto.Equal(row, rows[key]) {
			rows[key], news = row, true
		}
	}
	if !news {
		return nil, dropped
	}
	used, all := map[originKey]bool{}, DroppedBranches{}
	for _, origin := range m.originsInUse(earlier) {
		used[keyOfOrigin(origin)] = true
	}
	maps.Copy(all, dropped)
	next := &leapmuxv1.MemoryBranches{}
	for _, key := range slices.SortedFunc(maps.Keys(rows), compareOriginKeys) {
		if used[key] || dropped[key] {
			next.Branches = append(next.Branches, rows[key])
		} else {
			all[key] = true
		}
	}
	return []*leapmuxv1.StoredObject{userObject(BranchesID, &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemoryBranches{MemoryBranches: next}})}, all
}

// afterLook returns the row of an origin after a machine looked. row is nil for an open branch without a row.
func (m *Model) afterLook(row *leapmuxv1.MemoryBranch, machineID string, look BranchLook) *leapmuxv1.MemoryBranch {
	fresh := keyOfOrigin(look.Origin).newRow()
	other := func(machine string) bool { return machine == machineID }
	switch {
	case row.GetMerged():
	case look.Merged:
		fresh.Merged = true
		return fresh
	case look.Present && row != nil && !slices.Contains(row.GetPresentOn(), machineID):
		row.MissingOn = slices.DeleteFunc(row.GetMissingOn(), other)
		row.PresentOn = insertSorted(row.GetPresentOn(), machineID)
	case !look.Missing || slices.Contains(row.GetMissingOn(), machineID):
	case row == nil || slices.Contains(row.GetPresentOn(), machineID):
		// This machine is the first one, or it lost the branch later. Then each other machine must look again,
		// because its answer is older than the loss. The first machine of a row was certain, so a later one can also
		// have lost the commit of the entry together with the branch.
		if look.Certain || (look.Lost && row != nil) {
			fresh.MissingSince, fresh.MissingOn = timestamppb.New(m.opts.Now), []string{machineID}
			return fresh
		}
	default:
		row.MissingOn = insertSorted(row.GetMissingOn(), machineID)
	}
	return row
}

func insertSorted(list []string, value string) []string {
	i, _ := slices.BinarySearch(list, value)
	return slices.Insert(list, i, value)
}

// validOrigin reports whether an origin of a file can be one that LeapMux wrote.
func validOrigin(origin *leapmuxv1.MemoryOrigin) bool {
	valid := func(text string, limit int) bool {
		return len(text) <= limit && !strings.ContainsFunc(text, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' })
	}
	return valid(origin.GetBranch(), contracts.MemoryLimitsPathMaxBytes) && valid(origin.GetCommit(), contracts.MemoryLimitsPathMaxBytes) &&
		valid(origin.GetRepositoryKey(), contracts.MemoryLimitsRepositoryKeyMaxBytes)
}
