package service

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
)

// An agent reported which passage of AGENTS.md holds the fact of an entry. This Worker looks for it in
// the default branch of each clone that it has. It never fetches: a clone learns about a merge when
// the user or an agent pulls.

const (
	// passageLookPause is the shortest time between two looks. A working agent changes the state of
	// Git many times a minute.
	passageLookPause = 5 * time.Second
	// passageLookInterval is the time after which the Worker looks without a sign, because a fetch in
	// a terminal gives none.
	passageLookInterval = time.Hour
	passageLookTag      = "memory-passages"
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

// StartMemoryPassageLoop starts the background goroutine that looks for passages. The returned channel
// closes after the goroutine stopped.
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
	go func() {
		defer close(done)
		look := passageLook{svc: svc}
		for wait(passageLookInterval, svc.passageLooks) {
			look.run(ctx)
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
	commits map[passagePlace]string
}

type passagePlace struct{ clone, changeID string }

func (l *passageLook) run(ctx context.Context) {
	svc := l.svc
	owner, ok := userid.OwnerFilter(svc.RegisteredBy())
	if !ok {
		return
	}
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		slog.Warn("cannot read the shared memory to look for passages", "error", err)
		return
	}
	if view.WaitReason() != nil {
		return // Nothing can be written now.
	}
	m := svc.memoryOf(ctx, view)
	entries := slices.DeleteFunc(slices.Clone(m.Entries()), func(v memory.Version) bool { return v.Entry().GetPassage() == nil })
	if !m.Enabled() || len(entries) == 0 {
		l.commits = nil
		return
	}
	clones, err := svc.Queries.ListRepositoryClones(ctx, owner)
	if err != nil {
		slog.Warn("cannot list the clones to look for passages", "error", err)
		return
	}
	commits := map[passagePlace]string{}
	for _, clone := range clones {
		keys, err := repoidentity.Keys(ctx, gitutil.RepositorySource, clone)
		if err != nil {
			slog.Debug("cannot read the identity of a clone", "error", err)
			continue
		}
		here := slices.DeleteFunc(slices.Clone(entries), func(v memory.Version) bool {
			return !slices.Contains(keys, v.Entry().GetPassage().GetRepositoryKey())
		})
		if len(here) == 0 {
			continue
		}
		branch, err := readDefaultBranch(ctx, clone)
		if err != nil {
			slog.Debug("a clone has no default branch to look for passages", "error", err)
			continue
		}
		for _, v := range here {
			place := passagePlace{clone, v.ChangeID}
			if l.commits[place] != branch.commit {
				if err := branch.look(ctx, svc, v); err != nil {
					slog.Warn("cannot look for a passage in the default branch", "entry", v.ID(), "error", err)
					continue
				}
			}
			commits[place] = branch.commit
		}
	}
	l.commits = commits
}

// defaultBranch is the default branch of a clone at one commit.
type defaultBranch struct {
	clone, name, commit string
	files               map[string]*branchFile
}

// branchFile is a file of the default branch.
type branchFile struct {
	exists bool
	text   string
	// changedAt is the time of the last commit on the branch that changed the file.
	changedAt time.Time
}

const upstreamHead = "refs/remotes/upstream/HEAD"

// readDefaultBranch finds the default branch. For a fork, it is the one of the repository that the fork
// comes from, because the work arrives there.
func readDefaultBranch(ctx context.Context, clone string) (*defaultBranch, error) {
	found, err := gitutil.HasRefs(ctx, clone, upstreamHead)
	if err != nil {
		return nil, err
	}
	name, revision := "", upstreamHead
	if found[upstreamHead] {
		if name, err = gitutil.Output(ctx, clone, "symbolic-ref", "--quiet", "--short", upstreamHead); err != nil {
			return nil, err
		}
		name = gitutil.TrimRefPadding(name)
	} else if name, revision, err = resolveBaseRef(ctx, clone, ""); err != nil {
		return nil, err
	}
	if strings.HasPrefix(revision, "refs/remotes/") {
		_, name, _ = strings.Cut(name, "/") // Without the name of the remote.
	}
	commit, err := resolveCommit(ctx, clone, revision)
	if err != nil {
		return nil, err
	}
	if commit == "" {
		return nil, errors.New("the default branch has no commit")
	}
	return &defaultBranch{clone: clone, name: name, commit: commit, files: map[string]*branchFile{}}, nil
}

func (b *defaultBranch) file(ctx context.Context, path string) (*branchFile, error) {
	if file, ok := b.files[path]; ok {
		return file, nil
	}
	file := &branchFile{}
	blob, err := readGitBlobRange(ctx, b.clone, b.commit+":"+path, gitBlobRange{limit: passageFileLimit})
	switch {
	case errors.Is(err, errGitBlobNotFound):
	case err != nil:
		return nil, err
	default:
		file.exists, file.text = true, string(blob.content)
		// The first parent of a merge is the branch itself, so this is the time when the change arrived.
		seconds, err := gitutil.Output(ctx, b.clone, "log", "-1", "--first-parent", "--format=%ct", b.commit, "--", path)
		if err != nil {
			return nil, err
		}
		if at, err := strconv.ParseInt(strings.TrimSpace(seconds), 10, 64); err == nil {
			file.changedAt = time.Unix(at, 0)
		}
	}
	b.files[path] = file
	return file, nil
}

// look compares the passage of an entry with the branch, and saves what follows.
func (b *defaultBranch) look(ctx context.Context, svc *Service, v memory.Version) error {
	passage := v.Entry().GetPassage()
	file, err := b.file(ctx, passage.GetPath())
	if err != nil {
		return err
	}
	arrived := file.exists && memory.HoldsPassage(file.text, passage.GetPassage())
	changed := file.exists && file.changedAt.After(passage.GetReportedAt().AsTime())
	return svc.changeByWorker(ctx, func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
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
		if branch, err := readDefaultBranch(ctx, folder); err == nil {
			return branch.name
		}
	}
	return ""
}

// sameForAgents gives each row of a session the present version of an entry when the agent reads the
// version that it has in the same way. Otherwise, the report of a passage would send the same text to
// every running agent again.
func (svc *Service) sameForAgents(ctx context.Context, model *memory.Model, rows []db.AgentMemoryObject) error {
	for i := range rows {
		row := &rows[i]
		present, ok := model.Object(strings.TrimPrefix(row.ObjectID, seal.MemoryObjectPrefix))
		held := cmp.Or(row.BlockChangeID.String, row.StartChangeID.String)
		if !ok || present.Entry() == nil || held == "" || held == present.ChangeID {
			continue
		}
		stored, err := svc.AccountStore.Versions(ctx, row.ObjectID)
		if err != nil {
			return err
		}
		for _, v := range memoryVersions(stored) {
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
