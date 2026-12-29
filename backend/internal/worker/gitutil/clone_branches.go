package gitutil

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
)

// This file reads the branches of a clone for the entries of the shared memory: the default branch, the commits
// that stand for the branch of an entry, and whether the clone still has this branch. See merged_branch.go for
// clone, and for how the commands run.

const (
	localBranchPrefix  = "refs/heads/"
	remoteBranchPrefix = "refs/remotes/"
)

// ---------------------------------------------------------------------------
// The default branch
// ---------------------------------------------------------------------------

// IsAncestor reports whether a commit has another one in its history.
func IsAncestor(ctx context.Context, clone, ancestor, commit string) (bool, error) {
	return isAncestor(ctx, clone, ancestor, commit)
}

// ErrNoDefaultBranch says that nobody can tell the default branch of a clone.
var ErrNoDefaultBranch = errors.New("the clone has no default branch")

// maxSourceSteps ends the way through remotes that are paths and that point at each other.
const maxSourceSteps = 5

// DefaultBranch returns the name of the default branch without a remote, and its commit in this clone. For a fork,
// it is the one of the repository that the fork comes from, because the work arrives there.
func DefaultBranch(ctx context.Context, clone string) (name, commit string, err error) {
	_, name, commit, err = defaultBranch(ctx, clone, maxSourceSteps)
	return name, commit, err
}

// DefaultBranchRef returns the full Git ref (such as refs/remotes/origin/main or refs/heads/main),
// the short branch name without a remote, and the commit of the default branch in this clone.
func DefaultBranchRef(ctx context.Context, clone string) (ref, name, commit string, err error) {
	return defaultBranch(ctx, clone, maxSourceSteps)
}

func defaultBranch(ctx context.Context, clone string, steps int) (refName, name, commit string, err error) {
	raw, err := offlineGit(ctx, clone, "for-each-ref", "--format=%(refname)%00%(symref)%00%(objectname)",
		remoteBranchPrefix+"upstream/HEAD", remoteBranchPrefix+"origin/HEAD", localBranchPrefix+"main", localBranchPrefix+"master")
	if err != nil {
		return "", "", "", err
	}
	refs := map[string][2]string{}
	for _, line := range ParseLines(string(raw)) {
		if fields := strings.Split(line, "\x00"); len(fields) == 3 {
			refs[fields[0]] = [2]string{fields[1], fields[2]}
		}
	}
	for _, remote := range []string{"upstream", "origin"} {
		prefix := remoteBranchPrefix + remote + "/"
		target, ok := strings.CutPrefix(refs[prefix+"HEAD"][0], prefix)
		if !ok {
			continue
		}
		// Git takes the present branch of a repository at a path for its default branch, and somebody works there.
		source, isPath, err := sourceOfRemote(ctx, clone, remote)
		if err != nil {
			return "", "", "", err
		}
		if isPath {
			if steps == 0 {
				return "", "", "", ErrNoDefaultBranch
			}
			if _, target, _, err = defaultBranch(ctx, source, steps-1); err != nil {
				return "", "", "", err
			}
		}
		if commit, err := commitOf(ctx, clone, prefix+target); err != nil || commit != "" {
			return prefix + target, target, commit, err
		}
	}
	for _, name := range []string{"main", "master"} {
		if ref, ok := refs[localBranchPrefix+name]; ok {
			return localBranchPrefix + name, name, ref[1], nil
		}
	}
	return "", "", "", ErrNoDefaultBranch
}

// sourceOfRemote returns the Git directory behind a remote that is a path.
func sourceOfRemote(ctx context.Context, clone, name string) (source string, isPath bool, err error) {
	place := repoidentity.Place{Path: clone, IsGitDir: true}
	remotes, err := RepositorySource.Remotes(ctx, place)
	if err != nil {
		return "", false, err
	}
	i := slices.IndexFunc(remotes, func(r repoidentity.Remote) bool { return r.Name == name })
	if i < 0 {
		return "", false, nil
	}
	found, isPath, err := RepositorySource.Follow(ctx, place, remotes[i].URL)
	if errors.Is(err, repoidentity.ErrNoRepository) {
		err = ErrNoDefaultBranch // The source is gone, and its last present branch says nothing.
	}
	return found.Path, isPath, err
}

// commitOf returns the commit of a ref, or an empty string without the ref.
func commitOf(ctx context.Context, clone, ref string) (string, error) {
	raw, err := offlineGit(ctx, clone, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if exitCode(err) == 1 {
		return "", nil
	}
	return strings.TrimSpace(string(raw)), err
}

// ReadFileAt returns at most limit bytes of a file of a commit. exists is false when the commit has no such file.
// The error is ErrNotFetched when a partial clone lacks the file.
func ReadFileAt(ctx context.Context, clone, commit, path string, limit int64) (content []byte, exists bool, err error) {
	content, exists, err = readFileAt(ctx, clone, commit, path, limit)
	return content, exists, withoutFetch(ctx, clone, err)
}

func readFileAt(ctx context.Context, clone, commit, path string, limit int64) (content []byte, exists bool, err error) {
	raw, err := offlineGit(ctx, clone, "ls-tree", "-z", "--full-tree", commit, "--", path)
	if err != nil {
		return nil, false, err
	}
	// "<mode> <type> <object>\t<path>". A path of a folder gives a tree.
	entry, _, _ := strings.Cut(string(raw), "\t")
	fields := strings.Fields(entry)
	if len(fields) != 3 || fields[1] != "blob" {
		return nil, false, nil
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop() // Ends a command that still writes the rest of a large file.
	cmd := offlineGitCmd(ctx, clone, "cat-file", "blob", fields[2])
	output, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	content, err = io.ReadAll(io.LimitReader(output, limit))
	if err == nil && int64(len(content)) < limit {
		return content, true, cmd.Wait()
	}
	stop()
	_ = cmd.Wait()
	return content, true, err
}

// FileChangedAt returns when a file changed for the last time on the branch that ends at a commit. The first parent
// of a merge is the branch itself, so this is the time when the change arrived. It is the zero time for a file that
// the branch never had. The error is as for ReadFileAt.
func FileChangedAt(ctx context.Context, clone, commit, path string) (time.Time, error) {
	raw, err := offlineGit(ctx, clone, "rev-list", "--max-count=1", "--first-parent", "--timestamp", commit, "--", path)
	if err != nil {
		return time.Time{}, withoutFetch(ctx, clone, err)
	}
	seconds, _, found := strings.Cut(string(raw), " ")
	if !found {
		return time.Time{}, nil
	}
	at, err := strconv.ParseInt(seconds, 10, 64)
	return time.Unix(at, 0), err
}

// ---------------------------------------------------------------------------
// The checkout of an entry
// ---------------------------------------------------------------------------

// Checkout is where an agent works.
type Checkout struct {
	// Branch is empty for a detached HEAD.
	Branch, Commit string
	// OwnWork says that Commit is work of the branch, and that the default branch lacks it. A branch can also only
	// start at a commit, and it can go on after its merge.
	OwnWork bool
}

// ReadCheckout reads the branch and the commit of a folder. During a rebase, HEAD has no branch and stands at a
// commit of another one. The branch is then the one that somebody rebases, and it did not move yet. base is the
// commit of the default branch.
func ReadCheckout(ctx context.Context, clone, folder, base string) (Checkout, error) {
	var out Checkout
	raw, err := Output(ctx, folder, "symbolic-ref", "--quiet", "HEAD")
	if exitCode(err) == 1 {
		raw, err = rebasedBranch(ctx, folder)
	}
	if err != nil {
		return Checkout{}, err
	}
	head := "HEAD"
	if name, ok := strings.CutPrefix(strings.TrimSuffix(raw, "\n"), localBranchPrefix); ok {
		out.Branch, head = name, localBranchPrefix+name
	}
	if raw, err = Output(ctx, folder, "rev-parse", "--verify", "--end-of-options", head+"^{commit}"); err != nil {
		return Checkout{}, err
	}
	out.Commit = strings.TrimSpace(raw)
	if out.Branch == "" {
		return out, nil
	}
	if merged, err := isAncestor(ctx, clone, out.Commit, base); err != nil || merged {
		return out, err
	}
	log, err := readReflog(ctx, clone, out.Branch)
	if err != nil {
		return out, err
	}
	out.OwnWork, err = isOwnWork(ctx, clone, out.Branch, out.Commit, log)
	return out, err
}

// rebasedBranch returns the full name of the branch that somebody rebases in a folder, or an empty string.
func rebasedBranch(ctx context.Context, folder string) (string, error) {
	for _, state := range []string{"rebase-merge/head-name", "rebase-apply/head-name"} {
		path, err := Output(ctx, folder, "rev-parse", "--path-format=absolute", "--git-path", state)
		if err != nil {
			return "", err
		}
		if raw, err := regularfile.Read(strings.TrimSuffix(path, "\n"), regularfile.ConfigLimit); err == nil {
			return string(raw), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return "", nil
}

// isOwnWork reports whether somebody made the present commit of a local branch on this branch, as its moves (log)
// say. Another branch can have the commit also, such as one that starts there. Without such a move, the commit
// counts as own work when no other branch has it.
func isOwnWork(ctx context.Context, clone, branch, commit string, log []refMove) (bool, error) {
	arrival := moveTo(log, commit)
	if strings.HasPrefix(arrival.reason, "commit") {
		return true, nil
	}
	raw, err := offlineGit(ctx, clone, "remote")
	if err != nil {
		return false, err
	}
	remotes := ParseLines(string(raw))
	if arrival.takesOver() && !slices.ContainsFunc(log, func(move refMove) bool { return move.commit == commit && move.makes() }) {
		// The commit can come from a branch that this clone does not know, such as after a pull from a URL. The
		// remote copy of the branch proves that it is work of this branch.
		if own, err := remoteCopyHas(ctx, clone, remotes, branch, commit); err != nil || !own {
			return false, err
		}
	}
	// An exclusion holds only for the next option. A name of a ref has no character of a pattern.
	args := []string{"rev-list", "--max-count=1", commit, "--not", "--exclude=" + branch, "--branches"}
	for _, remote := range remotes {
		args = append(args, "--exclude="+remote+"/"+branch)
	}
	raw, err = offlineGit(ctx, clone, append(args, "--remotes")...)
	return strings.TrimSpace(string(raw)) == commit, err
}

// remoteCopyHas reports whether a remote copy of a branch has a commit.
func remoteCopyHas(ctx context.Context, clone string, remotes []string, branch, commit string) (bool, error) {
	if len(remotes) == 0 {
		return false, nil // Without a name, Git would list every ref.
	}
	args := []string{"for-each-ref", "--count=1", "--format=%(refname)", "--contains", commit}
	for _, remote := range remotes {
		args = append(args, remoteBranchPrefix+remote+"/"+branch)
	}
	raw, err := offlineGit(ctx, clone, args...)
	return len(raw) > 0, err
}

// refMove is one move of a branch.
type refMove struct{ commit, reason string }

// branchRenamed starts the reason when a branch gets another name.
const branchRenamed = "Branch: renamed "

// takesOver reports whether the branch only took over a commit that existed already: a fast forward, a fetch into the
// branch, a reset, creating the branch at an existing commit, or a rebase of a branch without a commit of its own. Git
// writes "Fast-forward" for a merge and "fast-forward" for a fetch.
func (m refMove) takesOver() bool {
	reason := strings.ToLower(m.reason)
	if strings.HasPrefix(reason, "commit") {
		return false // Its subject can end with the same words.
	}
	return strings.HasSuffix(reason, ": fast-forward") || strings.HasSuffix(reason, ": forced-update") || strings.HasPrefix(reason, "reset: ") ||
		strings.HasPrefix(reason, "branch: reset to ") || strings.HasPrefix(reason, "branch: created from ") || strings.HasSuffix(reason, " onto "+m.commit)
}

// makes reports whether the move made its commit, such as a merge or a rebase.
func (m refMove) makes() bool {
	return !m.takesOver() && !strings.HasPrefix(strings.ToLower(m.reason), "branch: ")
}

// moveTo returns the move that brought a branch to its present commit. A new name is no move. The result is empty
// when the log says nothing about the commit.
func moveTo(log []refMove, commit string) (arrival refMove) {
	for _, move := range log {
		if move.commit != commit {
			break
		}
		arrival = move
	}
	return arrival
}

// readReflog returns the moves of a local branch, the newest one first. Git deletes them with the branch, so a new
// branch with an old name does not have the ones of the old branch. No command for scripts prints the reason, and
// this format prints the same with every setting of the user.
func readReflog(ctx context.Context, clone, branch string) ([]refMove, error) {
	raw, err := offlineGit(ctx, clone, "log", "--walk-reflogs", "--no-show-signature", "--format=%H%x00%gs", localBranchPrefix+branch, "--")
	if err != nil {
		return nil, err
	}
	var moves []refMove
	for _, line := range ParseLines(string(raw)) {
		commit, reason, _ := strings.Cut(line, "\x00")
		moves = append(moves, refMove{commit, reason})
	}
	return moves, nil
}

// ---------------------------------------------------------------------------
// The branches of a clone
// ---------------------------------------------------------------------------

// EntryBranch is the branch from which an entry comes.
type EntryBranch struct {
	// Name is empty for a detached HEAD.
	Name, Commit string
	// BeforeFirstCommit says that Commit is no work of the branch, because the branch only started there.
	BeforeFirstCommit bool
}

// CloneBranches has the branches and the worktrees of a clone at one moment.
type CloneBranches struct {
	clone, defaultName, defaultRef string
	local                          map[string]string
	// remote has the copies of a branch, by its name and the remote.
	remote    map[string]map[string]string
	worktrees []WorktreeEntry
	// signature is equal for two moments without a difference.
	signature string
}

// ReadCloneBranches reads the branches of a clone. defaultBranch is either the full ref of its
// default branch (such as "refs/remotes/origin/main" or "refs/heads/main"), its short name without
// a remote (such as "main"), or empty. Passing the full ref lets Places distinguish an unpushed
// local default branch from the remote default ref.
func ReadCloneBranches(ctx context.Context, clone, defaultBranch string) (*CloneBranches, error) {
	refs, warning, err := CaptureWithEnv(ctx, clone, offlineGitEnv, "--git-dir="+clone, "for-each-ref", "--format=%(refname) %(objectname) %(symref)", localBranchPrefix, remoteBranchPrefix)
	if err != nil {
		return nil, err
	}
	if bytes.Contains(warning, []byte("ignoring")) {
		// Git leaves a damaged ref out and succeeds. The branch would count as deleted.
		return nil, fmt.Errorf("the clone has a damaged branch: %s", bytes.TrimSpace(warning))
	}
	remotes, err := offlineGit(ctx, clone, "remote")
	if err != nil {
		return nil, err
	}
	listed, err := offlineGit(ctx, clone, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	names := ParseLines(string(remotes))
	defaultName, defaultRef := defaultBranch, ""
	if strings.HasPrefix(defaultBranch, localBranchPrefix) || strings.HasPrefix(defaultBranch, remoteBranchPrefix) {
		defaultRef = defaultBranch
		_, defaultName = splitBranchRef(defaultBranch, names)
	}
	b := &CloneBranches{clone: clone, defaultName: defaultName, defaultRef: defaultRef, local: map[string]string{}, remote: map[string]map[string]string{}}
	if b.worktrees, err = parseWorktrees(listed); err != nil {
		return nil, err
	}
	for _, line := range ParseLines(string(refs)) {
		fields := strings.Fields(line) // The name of a ref has no space.
		if len(fields) != 2 {
			continue // A symbolic ref, such as origin/HEAD, is no branch of its own.
		}
		remote, name := splitBranchRef(fields[0], names)
		if name == "" {
			continue
		}
		if remote == "" {
			b.local[name] = fields[1]
			continue
		}
		if b.remote[name] == nil {
			b.remote[name] = map[string]string{}
		}
		b.remote[name][remote] = fields[1]
	}
	b.signature = signatureOf(string(refs), string(remotes), string(listed), defaultName, defaultRef)
	return b, nil
}

func signatureOf(parts ...string) string {
	sum := sha256.New()
	for _, part := range parts {
		_, _ = fmt.Fprintf(sum, "%d\n%s", len(part), part)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// splitBranchRef returns the remote and the name of a branch. A local branch has no remote. The name of a
// remote can have a slash, as the one of a branch can.
func splitBranchRef(ref string, remotes []string) (remote, name string) {
	if name, ok := strings.CutPrefix(ref, localBranchPrefix); ok {
		return "", name
	}
	short := strings.TrimPrefix(ref, remoteBranchPrefix)
	for _, candidate := range remotes {
		if rest, ok := strings.CutPrefix(short, candidate+"/"); ok && len(candidate) > len(remote) {
			remote, name = candidate, rest
		}
	}
	if remote == "" {
		var ok bool
		remote, name, ok = strings.Cut(short, "/") // Somebody removed the remote, and its copies stay.
		if !ok {
			return "", ""
		}
	}
	return remote, name
}

// Has reports whether the clone has a branch with this name, or a remote copy of one.
func (b *CloneBranches) Has(name string) bool { return b.local[name] != "" || len(b.remote[name]) > 0 }

// Tip returns one commit for a branch: the local branch first, then origin, then the first remote
// in lexical order. It returns "" when the clone has no such branch.
func (b *CloneBranches) Tip(name string) string {
	if b == nil || name == "" {
		return ""
	}
	if tip := b.local[name]; tip != "" {
		return tip
	}
	if tip := b.remote[name]["origin"]; tip != "" {
		return tip
	}
	for _, remote := range slices.Sorted(maps.Keys(b.remote[name])) {
		if tip := b.remote[name][remote]; tip != "" {
			return tip
		}
	}
	return ""
}

// HasCommit reports whether the clone has a commit, on any branch or on none.
func (b *CloneBranches) HasCommit(ctx context.Context, commit string) (bool, error) {
	return hasCommit(ctx, b.clone, commit)
}

// State is equal for two moments at which Tips and Places give the same for a branch. While the clone has a branch
// with the name, no other branch counts, so a commit on another one costs nothing.
func (b *CloneBranches) State(name string) string {
	if name == "" || !b.Has(name) {
		return b.signature
	}
	parts := []string{b.local[name]}
	for _, remote := range slices.Sorted(maps.Keys(b.remote[name])) {
		parts = append(parts, remote, b.remote[name][remote])
	}
	return signatureOf(parts...)
}

// ---------------------------------------------------------------------------
// The commits that stand for a branch
// ---------------------------------------------------------------------------

// BranchTips are the commits with work of a branch.
type BranchTips struct {
	// Commits are the ones for which somebody asks HasWorkOf. One Yes is enough.
	Commits []string
	// Part is the commit of the entry when it is only a part of the work, or empty. The default branch can have this
	// commit itself (IsAncestor), and then it has the work of the entry. The same change in another commit proves
	// nothing, because the rest of the branch can be open.
	Part string
	// Earlier are the other known commits of the branch. They count only while each one of Commits gives NoChange,
	// because no other work of the branch is open then.
	Earlier []string
	// Unproven are the commits of the branches with the name while none of them certainly is the branch of the entry.
	// One can be this branch after a rebase on another machine, so a Yes counts only when none of them has open work.
	Unproven []string
	// Tip is the newest one on a branch of this clone, to remember for the time after the branch. It is empty when
	// no branch here certainly is the one of the entry.
	Tip string
	// Uncertain says that a No for each commit does not mean that the default branch lacks the work, because the
	// branch can have had later commits.
	Uncertain bool
}

// Tips returns the commits that stand for a branch in this clone. storedTip is the last Tip for this entry, or
// empty. Only proven work of the branch counts: a branch with the name can be another one, and a branch can stand
// at a commit of somebody else. So each commit has the commit of the entry or storedTip in its history, or the
// reflog shows that the branch stood at the commit of the entry.
//
// While a branch here certainly is the one of the entry, only its tips count. An earlier commit can stand in the
// default branch alone, such as after a cherry-pick.
func (b *CloneBranches) Tips(ctx context.Context, branch EntryBranch, storedTip string) (BranchTips, error) {
	work, err := b.knownWork(ctx, branch, storedTip)
	if err != nil {
		return BranchTips{}, err
	}
	present := branch
	if !b.Has(branch.Name) {
		if renamed, err := b.renamedTo(ctx, branch.Name, work); err != nil {
			return BranchTips{}, err
		} else if renamed != "" {
			present.Name = renamed
		}
	}
	refs, err := b.ownTips(ctx, present, work)
	if err != nil {
		return BranchTips{}, err
	}
	// The only other branch with the work can stand on the branch, or it is the branch, and nobody knows its moves.
	var above []string
	if !b.Has(present.Name) {
		others, err := b.othersWith(ctx, branch.Name, work, true)
		if err != nil {
			return BranchTips{}, err
		}
		if len(others) == 1 {
			for _, tips := range others {
				above = tips
			}
		}
	}
	entry := branch.Commit
	if branch.BeforeFirstCommit || !slices.Contains(work, entry) {
		entry = ""
	}
	hasStored := slices.Contains(work, storedTip)
	out := BranchTips{Commits: refs, Uncertain: len(refs) == 0 && !hasStored}
	if len(refs) == 0 {
		// The last tip had the whole work of the branch, and the commit of the entry can be only a part of it.
		last := ""
		switch {
		case hasStored:
			last = storedTip
		case len(above) == 0 || branch.Name == "": // A detached HEAD has no work besides its commit.
			last = entry
		}
		out.Commits = above
		if last != "" && !slices.Contains(above, last) {
			out.Commits = append(out.Commits, last)
		}
		out.Unproven = b.tipsOf(present.Name)
	}
	if !slices.Contains(out.Commits, entry) || len(out.Unproven) > 0 {
		out.Part = entry
	}
	out.Earlier = slices.DeleteFunc(work, func(commit string) bool { return slices.Contains(out.Commits, commit) })
	for i, tip := range refs {
		newer := i == 0
		if !newer {
			if newer, err = isAncestor(ctx, b.clone, out.Tip, tip); err != nil {
				return BranchTips{}, err
			}
		}
		if newer {
			out.Tip = tip
		}
	}
	return out, nil
}

// Ask reports whether the default branch has the work of the branch. base is the commit of the default branch, and ask
// is HasWorkOf for one commit, so that a caller can remember the answers. After an error, another commit can still
// give Yes.
func (t BranchTips) Ask(ctx context.Context, clone, base string, ask func(commit string) (Answer, error)) (Answer, error) {
	if t.Part != "" {
		if merged, err := isAncestor(ctx, clone, t.Part, base); err != nil {
			return Uncertain, err
		} else if merged {
			return Yes, nil
		}
	}
	answer, noChange, failure := No, true, error(nil)
	for _, commits := range [][]string{t.Commits, t.Earlier} {
		if !noChange {
			break
		}
		for _, commit := range commits {
			one, err := ask(commit)
			if one == Yes {
				return t.askUnproven(ask)
			}
			if one == Uncertain {
				answer, failure = Uncertain, errors.Join(failure, err)
			}
			noChange = noChange && one == NoChange
		}
	}
	return answer, failure
}

// askUnproven returns Yes, or Uncertain while one of the unproven commits has open work.
func (t BranchTips) askUnproven(ask func(commit string) (Answer, error)) (Answer, error) {
	for _, commit := range t.Unproven {
		if one, err := ask(commit); one == No || one == Uncertain {
			return Uncertain, err
		}
	}
	return Yes, nil
}

// knownWork returns the commits of this clone that certainly are work of the branch: the last tip, and the commit
// of the entry. Every later branch has the commit of an entry from before the first commit, so this one proves
// nothing. The commit of the entry stands on no branch any more after a rebase, and the last tip does.
func (b *CloneBranches) knownWork(ctx context.Context, branch EntryBranch, storedTip string) ([]string, error) {
	candidates := []string{storedTip}
	if !branch.BeforeFirstCommit {
		candidates = append(candidates, branch.Commit)
	}
	var work []string
	for _, commit := range slices.Compact(candidates) {
		if commit == "" {
			continue
		}
		if there, err := hasCommit(ctx, b.clone, commit); err != nil {
			return nil, err
		} else if there {
			work = append(work, commit)
		}
	}
	return work, nil
}

// Lost reports whether the clone does not have the work of the branch any more, or never had it, so that nobody can
// ask about it here.
func (b *CloneBranches) Lost(ctx context.Context, branch EntryBranch, storedTip string) (bool, error) {
	commit := branch.Commit
	if branch.BeforeFirstCommit {
		commit = storedTip // The commit of the entry is no work of the branch.
	}
	if commit == "" {
		return false, nil
	}
	there, err := hasCommit(ctx, b.clone, commit)
	return !there && err == nil, err
}

// renamedTo returns the local branch that had the name of the branch before, or an empty string. Git keeps the moves
// of a branch under its new name, so they identify it also after a rebase. An older branch with the name can have a
// new one also, so the moves must have work of this branch.
func (b *CloneBranches) renamedTo(ctx context.Context, name string, work []string) (string, error) {
	if name == "" || len(work) == 0 {
		return "", nil
	}
	raw, err := offlineGit(ctx, b.clone, "log", "--walk-reflogs", "--branches", "--no-show-signature", "--fixed-strings",
		"--grep-reflog="+branchRenamed+localBranchPrefix+name+" to ", "--format=%gD", "--")
	if err != nil {
		return "", err
	}
	for _, line := range ParseLines(string(raw)) {
		other, _, _ := strings.Cut(strings.TrimPrefix(line, localBranchPrefix), "@{") // "better@{2}"
		if b.local[other] == "" {
			continue
		}
		log, err := readReflog(ctx, b.clone, other)
		if err != nil {
			return "", err
		}
		if slices.ContainsFunc(log, func(move refMove) bool { return slices.Contains(work, move.commit) }) {
			return other, nil
		}
	}
	return "", nil
}

// ownTips returns the commits of a branch and of its remote copies that certainly are work of the branch of the
// entry. A local tip strictly behind an ahead remote copy is omitted so a cherry-picked stale local tip does not
// mark an open remote branch merged.
func (b *CloneBranches) ownTips(ctx context.Context, branch EntryBranch, work []string) ([]string, error) {
	var tips []string
	var localTip string
	if local := b.local[branch.Name]; branch.Name != "" && local != "" {
		if own, err := b.isOwnTip(ctx, branch, local, work); err != nil {
			return nil, err
		} else if own {
			localTip = local
			tips = append(tips, local)
		}
	}
	var remoteTips []string
	for _, tip := range slices.Compact(slices.Sorted(maps.Values(b.remote[branch.Name]))) {
		if own, err := b.descends(ctx, tip, slices.Concat(work, tips)); err != nil {
			return nil, err
		} else if own {
			remoteTips = append(remoteTips, tip)
			if !slices.Contains(tips, tip) {
				tips = append(tips, tip)
			}
		}
	}
	if localTip != "" && len(remoteTips) > 0 {
		for _, remoteTip := range remoteTips {
			if remoteTip == localTip {
				continue
			}
			if behind, err := isAncestor(ctx, b.clone, localTip, remoteTip); err != nil {
				return nil, err
			} else if behind {
				tips = slices.DeleteFunc(tips, func(c string) bool { return c == localTip })
				break
			}
		}
	}
	return tips, nil
}

// tipsOf returns the commits of each branch with a name, the local one and its remote copies.
func (b *CloneBranches) tipsOf(name string) []string {
	if name == "" {
		return nil
	}
	tips := slices.Collect(maps.Values(b.remote[name]))
	if local := b.local[name]; local != "" {
		tips = append(tips, local)
	}
	slices.Sort(tips)
	return slices.Compact(tips)
}

// isOwnTip reports whether the commit of a local branch is work of the branch of the entry.
func (b *CloneBranches) isOwnTip(ctx context.Context, branch EntryBranch, tip string, proven []string) (bool, error) {
	if own, err := b.descends(ctx, tip, proven); err != nil || own {
		return own, err
	}
	// Somebody rebased the branch, or this is its first commit.
	log, err := readReflog(ctx, b.clone, branch.Name)
	if err != nil || !slices.ContainsFunc(log, func(move refMove) bool { return move.commit == branch.Commit }) {
		return false, err
	}
	for _, commit := range append(slices.Clone(proven), branch.Commit) {
		if there, err := hasCommit(ctx, b.clone, commit); err != nil || !there {
			return false, err
		}
		if back, err := isAncestor(ctx, b.clone, tip, commit); err != nil || back {
			return false, err // Somebody took commits back.
		}
	}
	return isOwnWork(ctx, b.clone, branch.Name, tip, log)
}

// descends reports whether a commit has one of the others in its history.
func (b *CloneBranches) descends(ctx context.Context, tip string, from []string) (bool, error) {
	for _, commit := range from {
		if has, err := isAncestor(ctx, b.clone, commit, tip); err != nil || has {
			return has, err
		}
	}
	return false, nil
}

// defaultCommit returns the commit of b.defaultRef when b.defaultRef is set.
func (b *CloneBranches) defaultCommit() string {
	if b.defaultRef == "" {
		return ""
	}
	if name, ok := strings.CutPrefix(b.defaultRef, localBranchPrefix); ok {
		return b.local[name]
	}
	if short, ok := strings.CutPrefix(b.defaultRef, remoteBranchPrefix); ok {
		if remote, ok := strings.CutSuffix(short, "/"+b.defaultName); ok {
			return b.remote[b.defaultName][remote]
		}
	}
	return ""
}

// othersWith returns each other branch that has one of some commits, by its name.
// When excludeDefaultName is true (Tips), every ref named b.defaultName is excluded.
// When false (Places) and b.defaultRef is known, only b.defaultRef (and copies pointing at the same
// commit) is excluded, so an unpushed local default branch still counts as a live place.
func (b *CloneBranches) othersWith(ctx context.Context, name string, commits []string, excludeDefaultName bool) (map[string][]string, error) {
	if len(commits) == 0 {
		return nil, nil // Without a commit, Git would list every branch.
	}
	args := []string{"for-each-ref", "--format=%(objectname)"}
	for _, commit := range commits {
		args = append(args, "--contains", commit)
	}
	raw, err := offlineGit(ctx, b.clone, append(args, localBranchPrefix, remoteBranchPrefix)...)
	if err != nil {
		return nil, err
	}
	have := ParseLines(string(raw))
	defaultTip := b.defaultCommit()
	out := map[string][]string{}
	add := func(ref, other, tip string) {
		if other == name {
			return
		}
		if excludeDefaultName || b.defaultRef == "" {
			if other == b.defaultName {
				return
			}
		} else if ref == b.defaultRef || (other == b.defaultName && defaultTip != "" && tip == defaultTip) {
			return
		}
		if slices.Contains(have, tip) && !slices.Contains(out[other], tip) {
			out[other] = append(out[other], tip)
		}
	}
	for other, tip := range b.local {
		add(localBranchPrefix+other, other, tip)
	}
	for other, copies := range b.remote {
		for remote, tip := range copies {
			add(remoteBranchPrefix+remote+"/"+other, other, tip)
		}
	}
	for _, tips := range out {
		slices.Sort(tips)
	}
	return out, nil
}

// Places returns where the clone still has a branch or its work: the refs with its name, or else each other branch
// with its work, and each worktree that stands on it. The default branch is no place.
func (b *CloneBranches) Places(ctx context.Context, branch EntryBranch, storedTip string) ([]string, error) {
	var places []string
	if branch.Name != "" {
		if b.local[branch.Name] != "" {
			places = append(places, localBranchPrefix+branch.Name)
		}
		for _, remote := range slices.Sorted(maps.Keys(b.remote[branch.Name])) {
			places = append(places, remoteBranchPrefix+remote+"/"+branch.Name)
		}
	}
	if len(places) > 0 {
		return places, nil
	}
	work, err := b.knownWork(ctx, branch, storedTip)
	if err != nil {
		return nil, err
	}
	if renamed, err := b.renamedTo(ctx, branch.Name, work); err != nil {
		return nil, err
	} else if renamed != "" {
		return []string{"branch " + renamed}, nil
	}
	others, err := b.othersWith(ctx, branch.Name, work, false)
	if err != nil {
		return nil, err
	}
	for _, other := range slices.Sorted(maps.Keys(others)) {
		places = append(places, "branch "+other)
	}
	for _, worktree := range b.worktrees {
		if worktree.Head == "" || worktree.Branch != "" || strings.Trim(worktree.Head, "0") == "" {
			continue // The branch of a worktree stands above.
		}
		if has, err := b.descends(ctx, worktree.Head, work); err != nil {
			return nil, err
		} else if has {
			places = append(places, "worktree "+worktree.Path)
		}
	}
	return places, nil
}
