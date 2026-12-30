package service

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
)

// An agent reported which passage of AGENTS.md holds the fact of an entry. This Worker looks for it in
// the default branch of each clone that it has. The same loop looks what became of the branches of the
// entries (memory_branches.go). It never fetches: a clone learns about a merge when the user or an agent
// pulls.

const (
	// passageLookPause is the shortest time between two looks. A working agent changes the state of
	// Git many times a minute.
	passageLookPause = 5 * time.Second
	// passageLookInterval is the time after which the Worker looks without a sign, because a fetch in
	// a terminal gives none.
	passageLookInterval = time.Hour
	// passageLookRetry is the time after which the Worker looks again when it could not finish, such as while
	// it does not reach the Hub.
	passageLookRetry = time.Minute
	passageLookTag   = "memory-passages"
	// passageFileLimit is more than any program reads of an AGENTS.md.
	passageFileLimit = 1 << 20
)

// lookForMemoryPassages asks the loop for a look soon.
func (svc *Service) lookForMemoryPassages() {
	select {
	case svc.passageLooks <- struct{}{}:
	default:
	}
}

// StartMemoryPassageLoop starts the background goroutine that looks for passages and at the branches. It
// also looks after each change of the memory: a new entry can come from a new branch, and another machine can
// ask which machines still have a branch. The returned channel closes after the goroutine stopped.
func (svc *Service) StartMemoryPassageLoop(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	wait := func(limit time.Duration, sign <-chan struct{}) bool {
		timer := svc.Clock.NewTimer(limit, passageLookTag)
		defer timer.Stop(passageLookTag)
		select {
		case <-ctx.Done():
			return false
		case <-sign:
		case <-timer.C:
		}
		return true
	}
	var position atomic.Uint64
	unsubscribe := svc.AccountStore.Subscribe(func(level *leapmuxv1.AccountStoreLevel) {
		if position.Swap(level.GetMemoryPosition()) != level.GetMemoryPosition() {
			svc.lookForMemoryPassages()
		}
	})
	go func() {
		defer close(done)
		defer unsubscribe()
		look := newPassageLook(svc)
		next := passageLookInterval
		for wait(next, svc.passageLooks) {
			if next = passageLookInterval; !look.run(ctx) {
				next = passageLookRetry
			}
			if !wait(passageLookPause, nil) {
				return
			}
		}
	}()
	return done
}

// passageLook remembers where it looked, so that an unchanged branch costs no read.
type passageLook struct {
	svc *Service
	// commits has the commit of the default branch at the last look, by the clone and the version of
	// the entry.
	commits  map[passagePlace]string
	branches branchLooks
}

type passagePlace struct{ clone, changeID string }

func newPassageLook(svc *Service) passageLook {
	return passageLook{svc: svc, branches: branchLooks{svc: svc}}
}

// run reports whether it finished. Otherwise, the next look must come soon.
func (l *passageLook) run(ctx context.Context) bool {
	svc := l.svc
	owner := svc.RegisteredBy()
	if owner.IsZero() {
		return true
	}
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		slog.Warn("cannot read the shared memory to look for passages", "error", err)
		return false
	}
	m := svc.memoryOf(ctx, view)
	if !m.Enabled() {
		l.commits = nil
		return true
	}
	passages := slices.DeleteFunc(slices.Clone(m.Entries()), func(v memory.Version) bool { return v.Entry().GetPassage() == nil })
	earlier, err := l.branches.earlierOrigins(ctx, m)
	if err != nil {
		slog.Warn("cannot read the earlier versions of the shared memory", "error", err)
		return false
	}
	open := m.OpenOrigins(earlier)
	var clones []*memoryClone
	if len(passages)+len(open) > 0 {
		if err = l.branches.rememberFolders(ctx); err == nil {
			clones, err = svc.memoryClones(ctx, owner)
		}
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("cannot list the clones to look for passages and branches", "error", err)
			}
			return false
		}
	}
	found := l.lookForPassages(ctx, m, passages, clones)
	complete, err := l.branches.run(ctx, m, owner, clones, open, earlier)
	if err != nil && ctx.Err() == nil {
		logMemoryLook(ctx, "cannot look at the branches of the shared memory", err)
	}
	return found && complete && err == nil
}

// logMemoryLook logs why a look did not finish. While the Worker does not reach the Hub, each look fails.
func logMemoryLook(ctx context.Context, what string, err error) {
	level := slog.LevelWarn
	if errors.Is(err, accountstore.ErrOffline) || errors.Is(err, accountstore.ErrWaitsForCopy) {
		level = slog.LevelDebug
	}
	slog.Log(ctx, level, what, "error", err)
}

// lookForPassages reports whether it finished.
func (l *passageLook) lookForPassages(ctx context.Context, m memoryView, entries []memory.Version, clones []*memoryClone) bool {
	svc, finished := l.svc, true
	commits := map[passagePlace]string{}
	for _, clone := range clones {
		here := slices.DeleteFunc(slices.Clone(entries), func(v memory.Version) bool {
			return clone.err != nil || clone.base == nil || !clone.isOf(m, v.Entry().GetPassage().GetRepositoryKey())
		})
		if len(here) == 0 {
			continue
		}
		branch := clone.base
		for _, v := range here {
			place := passagePlace{clone.gitDir, v.ChangeID}
			if l.commits[place] != branch.commit {
				known, err := branch.look(ctx, svc, v)
				if err != nil {
					logMemoryLook(ctx, "cannot look for a passage in the default branch of a clone", err)
					finished = false
				}
				if err != nil || !known {
					continue
				}
			}
			commits[place] = branch.commit
		}
	}
	l.commits = commits
	return finished
}

// defaultBranch is the default branch of a clone at one commit.
type defaultBranch struct {
	clone, ref, name, commit string
	files                    map[string]*branchFile
}

// branchFile is a file of the default branch.
type branchFile struct {
	// unknown says that a partial clone does not have the file. LeapMux does not fetch it.
	unknown bool
	exists  bool
	text    string
	// changedAt is the time of the last commit on the branch that changed the file.
	changedAt time.Time
}

// readDefaultBranch finds the default branch of a clone, which is a Git directory.
func readDefaultBranch(ctx context.Context, clone string) (*defaultBranch, error) {
	ref, name, commit, err := gitutil.DefaultBranchRef(ctx, clone)
	if err != nil {
		return nil, err
	}
	return &defaultBranch{clone: clone, ref: ref, name: name, commit: commit, files: map[string]*branchFile{}}, nil
}

func (b *defaultBranch) file(ctx context.Context, path string) (*branchFile, error) {
	if file, ok := b.files[path]; ok {
		return file, nil
	}
	file := &branchFile{}
	content, exists, err := gitutil.ReadFileAt(ctx, b.clone, b.commit, path, passageFileLimit)
	if err == nil && exists {
		file.exists, file.text = true, string(content)
		file.changedAt, err = gitutil.FileChangedAt(ctx, b.clone, b.commit, path)
	}
	switch {
	case errors.Is(err, gitutil.ErrNotFetched):
		file = &branchFile{unknown: true}
	case err != nil:
		return nil, err
	}
	b.files[path] = file
	return file, nil
}

// look compares the passage of an entry with the branch, and saves what follows. known is false when nobody can read
// the file now. The clone can get it at any time, so the next look asks again.
func (b *defaultBranch) look(ctx context.Context, svc *Service, v memory.Version) (known bool, err error) {
	passage := v.Entry().GetPassage()
	file, err := b.file(ctx, passage.GetPath())
	if err != nil || file.unknown {
		return false, err
	}
	arrived := file.exists && memory.HoldsPassage(file.text, passage.GetPassage())
	changed := file.exists && file.changedAt.After(passage.GetReportedAt().AsTime())
	return true, svc.changeByWorker(ctx, func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		if arrived {
			return memory.PassageArrived(m.Model, v.ID(), passage, b.name)
		}
		return memory.PassageMissing(m.Model, v.ID(), passage, b.name, changed)
	})
}

// changeByWorker makes a change that no caller asked for.
func (svc *Service) changeByWorker(ctx context.Context, rules memoryRules) error {
	_, err := svc.AccountStore.Change(ctx, id.Generate(), svc.memoryBuild(ctx, channel.Caller{}, notWaiting(rules)))
	return err
}

// defaultBranchForReport returns the name of the default branch of the clone where an agent wrote a
// passage. It is empty when the agent works in no clone of this repository.
func (svc *Service) defaultBranchForReport(ctx context.Context, row db.Agent, repositoryKey string) string {
	for _, folder := range memoryFolders(row) {
		keys, err := repoidentity.Keys(ctx, gitutil.RepositorySource, folder)
		if err != nil || !slices.Contains(keys, repositoryKey) {
			continue
		}
		clone, err := gitutil.QueryCommonGitDir(ctx, folder)
		if err != nil {
			continue
		}
		if branch, err := readDefaultBranch(ctx, clone); err == nil {
			return branch.name
		}
	}
	return ""
}

// sameForAgents gives each row of a session the present version of an entry when the agent reads the
// version that it has in the same way. Otherwise, the report of a passage would send the same text to
// every running agent again.
func (svc *Service) sameForAgents(ctx context.Context, model *memory.Model, rows []db.AgentMemoryObject) error {
	var allVersions map[string][]accountstore.Version
	for i := range rows {
		row := &rows[i]
		present, ok := model.Object(strings.TrimPrefix(row.ObjectID, seal.MemoryObjectPrefix))
		held := cmp.Or(row.BlockChangeID.String, row.StartChangeID.String)
		if !ok || (present.Entry() == nil && present.Object.GetMemoryRole() == nil) || held == "" || held == present.ChangeID {
			continue
		}
		if allVersions == nil {
			var err error
			if allVersions, err = svc.AccountStore.AllVersions(ctx); err != nil {
				return err
			}
		}
		for _, v := range memoryVersions(allVersions[row.ObjectID]) {
			if !memory.ReadsTheSame(v, present) {
				continue
			}
			if row.BlockChangeID.String == v.ChangeID {
				row.BlockChangeID.String = present.ChangeID
			}
			if row.StartChangeID.String == v.ChangeID {
				row.StartChangeID.String = present.ChangeID
			}
		}
	}
	return nil
}
