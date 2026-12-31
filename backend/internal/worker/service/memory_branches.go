package service

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
	"github.com/leapmux/leapmux/util/repopaths"
	"github.com/leapmux/leapmux/util/validate"
)

// An entry of the shared memory has the checkout in which somebody stated its text. This file finds this
// checkout for a change, and it looks what became of the branch later.

// ---------------------------------------------------------------------------
// The origin of a text
// ---------------------------------------------------------------------------

// defaultMemoryOriginTimeout is the longest time that a save waits for Git. The entry matters more than its branch.
const defaultMemoryOriginTimeout = 2 * time.Second

// originSource finds the origin for the changes of one call.
type originSource struct {
	svc *Service
	// folder is the present directory of the command, or empty.
	folder string
	// agent has the folders of the calling agent. It is nil for the user.
	agent *db.Agent
	// found has the origin for each level, because a call can have 100 changes.
	found map[memory.Level]foundOrigin
}

// foundOrigin is what the folders say about a level.
type foundOrigin struct {
	// origin is nil when no folder belongs to the level.
	origin *leapmuxv1.MemoryOrigin
	// failed says that Git did not answer, so nobody knows which checkout belongs to the level.
	failed bool
}

// origins returns the origin of each entry whose text the changes state, by its ID.
//
// The rules can decide twice about one call, and another machine can move an entry between the two. So each decision
// asks for the origins in the memory that it sees. Git runs only for a level without an answer.
func (s *originSource) origins(ctx context.Context, m memoryView, changes []*leapmuxv1.MemoryEntryChange) map[string]*leapmuxv1.MemoryOrigin {
	origins, levels := map[string]*leapmuxv1.MemoryOrigin{}, map[string]memory.Level{}
	for _, change := range changes {
		id := change.GetEntryId()
		present, _ := m.Object(id)
		if _, ok := levels[id]; !ok {
			levels[id], _ = memory.LevelOf(present.Entry().GetLevel())
		}
		switch {
		case change.GetAdd() != nil:
			levels[id], _ = memory.LevelOf(change.GetAdd().GetLevel())
		case change.GetMoveTo() != nil:
			levels[id], _ = memory.LevelOf(change.GetMoveTo())
			continue
		case change.GetUndo() != nil, change.GetRestoreChangeId() != "":
			targetChangeID := change.GetRestoreChangeId()
			if change.GetUndo() != nil {
				targetChangeID = present.Object.GetReplacesChangeId()
			}
			if targetChangeID != "" && s.svc != nil && s.svc.AccountStore != nil {
				if versions, err := s.svc.AccountStore.Versions(ctx, seal.MemoryObjectPrefix+id); err == nil {
					for _, ver := range memoryVersions(versions) {
						if ver.ChangeID == targetChangeID {
							if restoredLevel, ok := memory.LevelOf(ver.Entry().GetLevel()); ok {
								levels[id] = restoredLevel
							}
							break
						}
					}
				}
			}
			continue
		case change.GetEdit() == nil:
			continue
		}
		level := levels[id]
		if _, ok := s.found[level]; !ok {
			s.found[level] = s.on(ctx, m, level)
		}
		origin := s.found[level].origin
		if s.found[level].failed {
			// The new text does not come from the branch of the text before.
			key := level.ID
			if level.Kind == memory.LevelWorkspace {
				key = present.Entry().GetOrigin().GetRepositoryKey()
			}
			if key != "" {
				origin = &leapmuxv1.MemoryOrigin{RepositoryKey: key}
			}
		}
		if origin != nil {
			origins[id] = origin
		}
	}
	return origins
}

// on returns the origin for a level: the present directory of the command, or else the folder of the agent
// that belongs to the repository of the level. The first failure of Git ends the search, because a later folder can
// have another branch.
func (s *originSource) on(ctx context.Context, m memoryView, level memory.Level) foundOrigin {
	if level.Kind != memory.LevelRepository && level.Kind != memory.LevelWorkspace {
		return foundOrigin{} // Such an entry depends on no code of a repository.
	}
	ctx, cancel := context.WithTimeout(ctx, s.svc.memoryOriginTimeout)
	defer cancel()
	var folders []string
	folder, failed := s.usableFolder(ctx)
	if failed {
		slog.Warn("cannot find the repository of the present directory; the entry says nothing about its branch")
		return foundOrigin{failed: true}
	}
	if folder != "" {
		folders = append(folders, folder)
	}
	if s.agent != nil {
		folders = append(folders, memoryFolders(*s.agent)...)
	}
	for _, folder := range folders {
		keys, err := repoidentity.Keys(ctx, gitutil.RepositorySource, folder)
		if err != nil {
			slog.Warn("cannot find the repository of a folder; the entry says nothing about its branch", "error", err)
			return foundOrigin{failed: true}
		}
		if level.Kind == memory.LevelWorkspace && len(keys) == 0 {
			// A repository without a remote gets its ID now, so that the look at its branch finds it.
			if key, err := repoidentity.EnsureKey(ctx, gitutil.RepositorySource, folder); err == nil {
				keys = []string{key}
			} else if !isNoRepository(ctx, folder) {
				slog.Warn("cannot identify the repository of a folder; the entry says nothing about its branch", "error", err)
				return foundOrigin{failed: true}
			}
		}
		i := 0
		if level.Kind == memory.LevelRepository {
			linked := m.LinkedRepositories(level.ID)
			i = slices.IndexFunc(keys, func(key string) bool { return slices.Contains(linked, key) })
		}
		if i >= 0 && i < len(keys) {
			s.svc.rememberClone(ctx, folder, keys[0])
			return foundOrigin{origin: s.svc.readMemoryOrigin(ctx, folder, keys[i])}
		}
	}
	return foundOrigin{}
}

// usableFolder returns the present directory of the command when the caller may use it, or an empty string. An agent
// may use each worktree of its own repositories, also one that it made itself. failed says that Git did not answer.
func (s *originSource) usableFolder(ctx context.Context) (folder string, failed bool) {
	if s.folder == "" {
		return "", false
	}
	folder, err := validate.ResolveLiteralPath(s.folder, s.svc.HomeDir)
	if err != nil {
		return "", false
	}
	if s.agent != nil {
		if err := s.svc.checkAgentPath(ctx, *s.agent, &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_RepositoryPath{RepositoryPath: folder}}); err != nil {
			return "", !errors.Is(err, errNoRepository) && !errors.Is(err, errForeignPath)
		}
	}
	return folder, false
}

// isNoRepository reports whether certainly no repository holds a folder, in contrast to a failure of Git.
func isNoRepository(ctx context.Context, folder string) bool {
	_, err := gitutil.RemoteURLs(ctx, folder)
	return errors.Is(err, repoidentity.ErrNoRepository)
}

// readMemoryOrigin returns the branch and the commit of a folder. It is nil for a repository without a default
// branch, because nobody could ever say that a branch there is merged. When Git fails, the origin has only
// the repository.
func (svc *Service) readMemoryOrigin(ctx context.Context, folder, repositoryKey string) *leapmuxv1.MemoryOrigin {
	origin, err := svc.readCheckout(ctx, folder)
	if errors.Is(err, gitutil.ErrNoDefaultBranch) {
		slog.Debug("the repository of an entry has no default branch")
		return nil
	}
	if err != nil {
		slog.Warn("cannot read the branch of a folder; the entry says nothing about it", "error", err)
		origin = &leapmuxv1.MemoryOrigin{}
	}
	origin.RepositoryKey = repositoryKey
	return origin
}

func (svc *Service) readCheckout(ctx context.Context, folder string) (*leapmuxv1.MemoryOrigin, error) {
	clone, err := gitutil.QueryCommonGitDir(ctx, folder)
	if err != nil {
		return nil, err
	}
	base, err := readDefaultBranch(ctx, clone)
	if err != nil {
		return nil, err
	}
	here, err := gitutil.ReadCheckout(ctx, clone, folder, base.commit)
	if err != nil {
		return nil, err
	}
	if !utf8.ValidString(here.Branch) {
		return nil, errors.New("the name of the branch is not valid UTF-8")
	}
	origin := &leapmuxv1.MemoryOrigin{Branch: here.Branch, Commit: here.Commit, DefaultBranch: here.Branch == base.name}
	switch {
	case origin.GetDefaultBranch():
	case here.Branch == "":
		// A detached HEAD has no branch that somebody could delete, so the commit alone identifies the work.
		origin.DefaultBranch, err = gitutil.IsAncestor(ctx, clone, here.Commit, base.commit)
	default:
		origin.BeforeFirstCommit = !here.OwnWork || svc.hasCachedMergedWork(clone, base.commit, here.Commit)
	}
	return origin, err
}

func (svc *Service) hasCachedMergedWork(clone, base, commit string) bool {
	if svc == nil || clone == "" || base == "" || commit == "" {
		return false
	}
	svc.mergedWorkMu.RLock()
	merged := svc.mergedWork[workQuestion{clone: clone, base: base, tip: commit}]
	svc.mergedWorkMu.RUnlock()
	return merged
}

func (svc *Service) updateCachedMergedWork(work map[workQuestion]gitutil.Answer) {
	if svc == nil {
		return
	}
	merged := make(map[workQuestion]bool)
	for q, ans := range work {
		if ans == gitutil.Yes {
			merged[q] = true
		}
	}
	svc.mergedWorkMu.Lock()
	svc.mergedWork = merged
	svc.mergedWorkMu.Unlock()
}

// ---------------------------------------------------------------------------
// The clones of this machine
// ---------------------------------------------------------------------------

const (
	// defaultMemoryCloneReadTimeout is the longest time for the identity and the branches of one clone, such as one on
	// a disk that does not answer.
	defaultMemoryCloneReadTimeout = 10 * time.Second
	// cloneAskTimeout is the longest time for the questions about all branches in one clone. The next look goes on.
	cloneAskTimeout = 30 * time.Second
	// clonesAtOnce is how many clones a look reads at the same time.
	clonesAtOnce = 4
)

// memoryClone is a clone on this machine.
type memoryClone struct {
	gitDir string
	// keys has the present keys, and the last one that LeapMux knew. The remote can have changed, or nobody can
	// read the clone now.
	keys []string
	// err says why nobody can read the clone now, such as a disk that is away.
	err error
	// base is nil without a default branch. Such a clone still knows whether it has a branch.
	base     *defaultBranch
	branches *gitutil.CloneBranches
}

// isOf reports whether a clone belongs to a repository.
func (c *memoryClone) isOf(m memoryView, repositoryKey string) bool {
	linked := m.LinkedRepositories(repositoryKey)
	return slices.ContainsFunc(c.keys, func(key string) bool { return slices.Contains(linked, key) })
}

// memoryClones reads the clones that this machine has now.
func (svc *Service) memoryClones(ctx context.Context, owner userid.UserID) ([]*memoryClone, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, nil
	}
	rows, err := svc.Queries.ListRepositoryClones(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	clones := make([]*memoryClone, len(rows))
	var wg sync.WaitGroup
	free := make(chan struct{}, clonesAtOnce)
	for i, row := range rows {
		wg.Go(func() {
			free <- struct{}{}
			defer func() { <-free }()
			ctx, cancel := context.WithTimeout(ctx, svc.memoryCloneReadTimeout)
			defer cancel()
			clone := &memoryClone{gitDir: row.GitDir}
			if clone.err = clone.read(ctx); clone.err != nil {
				slog.Debug("cannot read a clone", "error", clone.err)
			}
			if !slices.Contains(clone.keys, row.RepositoryKey) {
				clone.keys = append(clone.keys, row.RepositoryKey)
			}
			clones[i] = clone
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	present := clones[:0]
	for _, clone := range clones {
		if clone.err == nil || !isDeletedClone(clone.gitDir) {
			present = append(present, clone)
			continue
		}
		// Otherwise, nobody could ever say that a branch of this repository is gone.
		if err := svc.Queries.DeleteRepositoryIdentity(ctx, db.DeleteRepositoryIdentityParams{OwnerUserID: ownerID, GitDir: clone.gitDir}); err != nil {
			return nil, err
		}
	}
	return present, nil
}

func (c *memoryClone) read(ctx context.Context) error {
	var err error
	if c.keys, err = repoidentity.KeysOf(ctx, gitutil.RepositorySource, repoidentity.Place{Path: c.gitDir, IsGitDir: true}); err != nil {
		return err
	}
	defaultRef := ""
	if c.base, err = readDefaultBranch(ctx, c.gitDir); err == nil {
		defaultRef = c.base.ref
	} else if !errors.Is(err, gitutil.ErrNoDefaultBranch) {
		return err
	}
	c.branches, err = gitutil.ReadCloneBranches(ctx, c.gitDir, defaultRef)
	return err
}

// isDeletedClone reports whether somebody deleted or moved a clone, in contrast to a disk that is away. The folder
// above a deleted clone still has something else, and a disk leaves nothing or an empty folder.
func isDeletedClone(gitDir string) bool {
	if _, err := os.Lstat(gitDir); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	above := filepath.Dir(gitDir)
	if filepath.Base(gitDir) == ".git" {
		if _, err := os.Lstat(above); errors.Is(err, os.ErrNotExist) {
			above = filepath.Dir(above)
		}
	}
	for _, disks := range []string{"/Volumes", "/mnt", "/media", "/run/media"} {
		if above == disks || (disks != "/Volumes" && filepath.Dir(above) == disks) {
			return false // The clone was the top of a disk.
		}
	}
	entries, err := os.ReadDir(above)
	return err == nil && len(entries) > 0
}

// rememberClone stores the clone of a folder, so that the looks find it. It leaves a clone alone that LeapMux
// knows, because a changed remote needs the answer of the user (settleRepository).
func (svc *Service) rememberClone(ctx context.Context, folder, repositoryKey string) {
	owner, ok := userid.OwnerFilter(svc.RegisteredBy())
	if !ok {
		return
	}
	gitDir, err := gitutil.QueryCommonGitDir(ctx, folder)
	if err == nil {
		err = svc.Queries.AddRepositoryIdentity(ctx, db.AddRepositoryIdentityParams{OwnerUserID: owner, GitDir: gitDir, RepositoryKey: repositoryKey})
	}
	if err != nil {
		slog.Warn("cannot store the clone of a folder; LeapMux does not look there for merged branches", "error", err)
	}
}

// ---------------------------------------------------------------------------
// What became of the branch
// ---------------------------------------------------------------------------

// earlierOriginsAge is how long a look remembers the origins of the earlier versions of an entry. The store
// deletes them after a while without a change of the entry.
const earlierOriginsAge = 24 * time.Hour

// branchLooks looks at the branches of the entries. It remembers what it found, so that a look costs little
// while nothing moved. Each look writes what the object of the account lacks, so an answer that could not be
// stored comes back.
type branchLooks struct {
	svc *Service
	// answers has what a clone said about an origin, and work whether its default branch had the work of a commit.
	answers map[branchQuestion]cloneAnswer
	work    map[workQuestion]gitutil.Answer
	// earlier has the origins of the earlier versions of an entry, by the ID of the entry.
	earlier   map[string]earlierOrigins
	earlierAt time.Time
	// folders has the folders whose clone is stored.
	folders map[string]bool
	// dropped has the rows that this machine removed from the object. See memory.StoreBranchLooks.
	dropped memory.DroppedBranches
}

// branchQuestion is a question whose answer cannot change.
type branchQuestion struct {
	clone string
	// state is the one of the branch in the clone, and base the commit of its default branch.
	state, base string
	storedTip   string
	branch      gitutil.EntryBranch
}

type workQuestion struct{ clone, base, tip string }

type cloneAnswer struct {
	merged, present bool
	// certain says that the default branch lacks the work, and lost that the clone does not have it to compare. Both
	// are false when a question got no answer.
	certain, lost bool
	// tip is the commit to remember for the time after the branch, or empty.
	tip string
	// failed says that a command failed, so the next look asks again.
	failed bool
}

type earlierOrigins struct {
	changeID string
	origins  []*leapmuxv1.MemoryOrigin
}

// rememberFolders stores the clone of each folder in which an agent or a terminal worked. The user can also have
// worked there while the shared memory was off.
func (l *branchLooks) rememberFolders(ctx context.Context) error {
	folders, err := l.svc.Queries.ListKnownFolders(ctx)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, folder := range folders {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		root, ok := repopaths.GitToplevel(folder)
		if !ok {
			continue // It can be gone, or it is in no repository.
		}
		if !l.folders[root] && !known[root] {
			key, err := repoidentity.MainKey(ctx, gitutil.RepositorySource, root)
			if err != nil || key == "" {
				continue
			}
			l.svc.rememberClone(ctx, root, key)
		}
		known[root] = true
	}
	l.folders = known
	return nil
}

// run looks at each open branch, and saves what this machine knows. earlier has the origins of the earlier
// versions. It reports whether it asked everything.
func (l *branchLooks) run(ctx context.Context, m memoryView, owner userid.UserID, clones []*memoryClone, open, earlier []*leapmuxv1.MemoryOrigin) (complete bool, err error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return true, nil
	}
	stored, err := l.svc.Queries.ListMemoryBranchTips(ctx, ownerID)
	if err != nil {
		return false, err
	}
	state := &branchLookState{
		svc: l.svc, owner: owner, before: l, answers: map[branchQuestion]cloneAnswer{}, work: map[workQuestion]gitutil.Answer{},
		tips: map[branchPlace]db.MemoryBranchTip{}, spent: map[string]time.Duration{}, complete: true,
	}
	// What a commit of the default branch has never changes.
	for _, clone := range clones {
		for question, answer := range l.work {
			if clone.base != nil && question.clone == clone.gitDir && question.base == clone.base.commit {
				state.work[question] = answer
			}
		}
	}
	for _, row := range stored {
		state.tips[branchPlace{row.GitDir, row.Branch, row.EntryCommit, row.BeforeFirstCommit}] = row
	}
	looks := make([]memory.BranchLook, 0, len(open))
	for _, origin := range open {
		look, err := state.look(ctx, m, origin, clones)
		if err != nil {
			return false, err
		}
		looks = append(looks, look)
	}
	l.answers, l.work = state.answers, state.work
	l.svc.updateCachedMergedWork(state.work)
	if err := state.forget(ctx, open); err != nil {
		return false, err
	}
	var dropped memory.DroppedBranches
	rules := func(m memoryView) (objects []*leapmuxv1.StoredObject, _ error) {
		objects, dropped = memory.StoreBranchLooks(m.Model, l.svc.WorkerID, looks, earlier, l.dropped)
		return objects, nil
	}
	if objects, _ := rules(m); len(objects) == 0 {
		return state.complete, nil
	}
	if err := l.svc.changeByWorker(ctx, rules); err != nil {
		return false, err
	}
	l.dropped = dropped
	return state.complete, nil
}

// earlierOrigins returns the origins of the earlier versions of all entries. It reads the versions of an entry
// again only after a change of it, and once a day.
func (l *branchLooks) earlierOrigins(ctx context.Context, m memoryView) ([]*leapmuxv1.MemoryOrigin, error) {
	if now := l.svc.Clock.Now(); now.Sub(l.earlierAt) >= earlierOriginsAge {
		l.earlier, l.earlierAt = nil, now
	}
	known := map[string]earlierOrigins{}
	var all []*leapmuxv1.MemoryOrigin
	var allVersions map[string][]accountstore.Version
	for _, v := range slices.Concat(m.Entries(), m.Deleted()) {
		if v.Entry() == nil {
			continue
		}
		have, ok := l.earlier[v.ID()]
		if !ok || have.changeID != v.ChangeID {
			if allVersions == nil {
				var err error
				if allVersions, err = l.svc.AccountStore.AllVersions(ctx); err != nil {
					return nil, err
				}
			}
			have = earlierOrigins{changeID: v.ChangeID}
			for _, version := range memoryVersions(allVersions[seal.MemoryObjectPrefix+v.ID()]) {
				if origin := version.Entry().GetOrigin(); origin != nil {
					have.origins = append(have.origins, origin)
				}
			}
		}
		known[v.ID()] = have
		all = append(all, have.origins...)
	}
	l.earlier = known
	return all, nil
}

// branchPlace is the key of a row of memory_branch_tips: an origin in a clone.
type branchPlace struct {
	gitDir, branch, entryCommit string
	beforeFirstCommit           bool
}

func placeOf(gitDir string, origin *leapmuxv1.MemoryOrigin) branchPlace {
	return branchPlace{gitDir, origin.GetBranch(), origin.GetCommit(), origin.GetBeforeFirstCommit()}
}

// branchLookState is one look at all branches.
type branchLookState struct {
	svc     *Service
	owner   userid.UserID
	before  *branchLooks
	answers map[branchQuestion]cloneAnswer
	work    map[workQuestion]gitutil.Answer
	tips    map[branchPlace]db.MemoryBranchTip
	// spent is the time that each clone needed for its answers.
	spent    map[string]time.Duration
	complete bool
}

// look asks each clone of a repository about a branch. A machine gives one answer for all of its clones.
func (s *branchLookState) look(ctx context.Context, m memoryView, origin *leapmuxv1.MemoryOrigin, clones []*memoryClone) (memory.BranchLook, error) {
	look := memory.BranchLook{Origin: origin}
	readable, lost, anyMoved, hadClone := true, true, false, false
	for _, clone := range clones {
		if !clone.isOf(m, origin.GetRepositoryKey()) {
			continue
		}
		hadClone = true
		if clone.err != nil {
			readable = false // It can have the branch.
			continue
		}
		answer, moved, err := s.ask(ctx, clone, origin)
		if ctx.Err() != nil {
			return look, ctx.Err()
		}
		if err != nil {
			slog.Debug("a clone does not answer what became of a branch", "error", err)
			readable, s.complete = false, false
			continue
		}
		look.Merged = look.Merged || answer.merged
		look.Present = look.Present || answer.present
		// Each clone knows only its own default branch, so a move in another clone says nothing.
		look.Certain = look.Certain || (answer.certain && moved)
		lost = lost && answer.lost && (moved || clone.base == nil)
		anyMoved = anyMoved || moved
		readable = readable && !answer.failed
	}
	look.Missing = readable && !look.Present
	look.Lost = !hadClone || (lost && anyMoved)
	return look, nil
}

// ask asks one clone, or it returns the answer of an earlier look when nothing moved since then. moved says that the
// default branch got a new commit after the clone first missed the branch. A merge at the server often deletes the
// branch before this clone knows about the merge.
func (s *branchLookState) ask(ctx context.Context, clone *memoryClone, origin *leapmuxv1.MemoryOrigin) (answer cloneAnswer, moved bool, err error) {
	start := time.Now()
	left := cloneAskTimeout - s.spent[clone.gitDir]
	if left <= 0 {
		return cloneAnswer{}, false, errors.New("the other branches of the clone needed the whole time")
	}
	ctx, cancel := context.WithTimeout(ctx, left)
	defer cancel()
	defer func() { s.spent[clone.gitDir] += time.Since(start) }()

	base := ""
	if clone.base != nil {
		base = clone.base.commit
	}
	place := placeOf(clone.gitDir, origin)
	row, known := s.tips[place]
	question := branchQuestion{
		clone: clone.gitDir, state: clone.branches.State(origin.GetBranch()), base: base, storedTip: row.Tip,
		branch: gitutil.EntryBranch{Name: origin.GetBranch(), Commit: origin.GetCommit(), BeforeFirstCommit: origin.GetBeforeFirstCommit()},
	}
	answer, asked := s.before.answers[question]
	if !asked {
		if answer, err = s.askClone(ctx, clone.branches, question); err != nil {
			return cloneAnswer{}, false, err
		}
	}
	if answer.failed {
		s.complete = false
	} else {
		s.answers[question] = answer
	}
	if origin.GetBranch() == "" {
		return answer, false, nil
	}
	next := db.PutMemoryBranchTipParams{
		OwnerUserID: s.owner.String(), GitDir: place.gitDir, Branch: place.branch, EntryCommit: place.entryCommit, BeforeFirstCommit: place.beforeFirstCommit,
		Tip: cmp.Or(answer.tip, row.Tip), MissedBase: row.MissedBase,
	}
	switch {
	case answer.merged || answer.present:
		next.MissedBase = "" // The clone can have the branch under another name, or only a worktree with its work.
	case row.MissedBase == "":
		next.MissedBase = base
	}
	moved = next.MissedBase != "" && base != "" && next.MissedBase != base
	if (known && next.Tip == row.Tip && next.MissedBase == row.MissedBase) || (!known && next.Tip == "" && next.MissedBase == "") {
		return answer, moved, nil
	}
	return answer, moved, s.svc.Queries.PutMemoryBranchTip(ctx, next)
}

func (s *branchLookState) askClone(ctx context.Context, branches *gitutil.CloneBranches, q branchQuestion) (cloneAnswer, error) {
	tips, err := branches.Tips(ctx, q.branch, q.storedTip)
	if err != nil {
		return cloneAnswer{}, err
	}
	answer := cloneAnswer{tip: tips.Tip}
	found := gitutil.No // Without a default branch, there is no question.
	if q.base != "" {
		found, err = tips.Ask(ctx, q.clone, q.base, func(commit string) (gitutil.Answer, error) {
			return s.hasWorkOf(ctx, workQuestion{q.clone, q.base, commit})
		})
		if ctx.Err() != nil {
			return cloneAnswer{}, ctx.Err()
		}
		if err != nil {
			slog.Debug("a question about a branch failed; the next look asks again", "error", err)
			answer.failed = true
		}
		if found == gitutil.Yes {
			return cloneAnswer{merged: true, tip: answer.tip}, nil
		}
	}
	places, err := branches.Places(ctx, q.branch, q.storedTip)
	if err != nil {
		return cloneAnswer{}, err
	}
	answer.present = len(places) > 0
	if answer.present || found != gitutil.No {
		return answer, nil
	}
	if answer.lost, err = branches.Lost(ctx, q.branch, q.storedTip); err != nil {
		return cloneAnswer{}, err
	}
	if !tips.Uncertain && q.base != "" {
		answer.certain, err = branches.HasCommit(ctx, q.branch.Commit)
	}
	return answer, err
}

func (s *branchLookState) hasWorkOf(ctx context.Context, q workQuestion) (gitutil.Answer, error) {
	if answer, asked := s.work[q]; asked {
		return answer, nil
	}
	answer, err := gitutil.HasWorkOf(ctx, q.clone, q.base, q.tip)
	if err == nil {
		s.work[q] = answer // After a failure, the next look asks again.
	}
	return answer, err
}

// forget deletes the rows of the branches that no open origin has.
func (s *branchLookState) forget(ctx context.Context, open []*leapmuxv1.MemoryOrigin) error {
	ownerID, ok := userid.OwnerFilter(s.owner)
	if !ok {
		return nil
	}
	for place := range s.tips {
		if slices.ContainsFunc(open, func(origin *leapmuxv1.MemoryOrigin) bool { return placeOf(place.gitDir, origin) == place }) {
			continue // Also for a clone that nobody can read now.
		}
		if err := s.svc.Queries.DeleteMemoryBranchTip(ctx, db.DeleteMemoryBranchTipParams{
			OwnerUserID: ownerID, GitDir: place.gitDir, Branch: place.branch, EntryCommit: place.entryCommit, BeforeFirstCommit: place.beforeFirstCommit,
		}); err != nil {
			return err
		}
	}
	return nil
}

// memoryMachines returns the ID of each registered machine of the user.
func (svc *Service) memoryMachines() []string {
	machines := svc.AccountStore.Machines()
	ids := make([]string, len(machines))
	for i, machine := range machines {
		ids[i] = machine.GetWorkerId()
	}
	return ids
}
