package gitutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/util/envutil"
)

// An entry of the shared memory can come from a branch. This file answers whether the default branch of a clone
// has the work of a commit. clone_branches.go finds the commits that stand for the branch.
//
// clone is always the Git directory of a clone, so that a bare repository answers also, and so that Git never
// finds another repository around a damaged one. No command writes into the clone, and none uses the network. In a
// partial clone, Git would fetch a missing object by itself. The commands are the ones for scripts, because
// `git diff` and `git log` follow the settings of the user, such as another algorithm.
var offlineGitEnv = []string{"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_LITERAL_PATHSPECS=1"}

// OfflineGitEnv returns a copy of the environment pins that keep read-only Git commands offline
// and prevent pathspec glob interpretation.
func OfflineGitEnv() []string { return slices.Clone(offlineGitEnv) }

func offlineGit(ctx context.Context, clone string, args ...string) ([]byte, error) {
	stdout, _, err := CaptureWithEnv(ctx, clone, offlineGitEnv, append([]string{"--git-dir=" + clone}, args...)...)
	return stdout, err
}

// offlineGitCmd is offlineGit for a caller that reads or writes a stream.
func offlineGitCmd(ctx context.Context, clone string, args ...string) *exec.Cmd {
	cmd := NewGitCmd(ctx, append([]string{"-C", clone, "--git-dir=" + clone}, args...)...)
	cmd.Env = envutil.PinEnv(cmd.Env, offlineGitEnv...)
	return cmd
}

// ErrNotFetched says that a partial clone does not have an object. Git would fetch it, and LeapMux does not.
var ErrNotFetched = errors.New("the partial clone does not have an object")

// withoutFetch adds ErrNotFetched to the error of a command that failed in a partial clone.
func withoutFetch(ctx context.Context, clone string, err error) error {
	if exitCode(err) != 128 {
		return err
	}
	if _, partialErr := offlineGit(ctx, clone, "config", "--get-regexp", `^(remote\..*\.promisor|extensions\.partialclone)$`); partialErr != nil {
		return err
	}
	return fmt.Errorf("%w: %w", ErrNotFetched, err)
}

// exitCode returns the exit code of a command that ran and failed, and -1 for every other failure.
func exitCode(err error) int {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode()
	}
	return -1
}

// isAncestor reports whether b has a. It fails when the clone lacks one of the two commits.
func isAncestor(ctx context.Context, clone, a, b string) (bool, error) {
	_, err := offlineGit(ctx, clone, "merge-base", "--is-ancestor", a, b)
	if exitCode(err) == 1 {
		return false, nil
	}
	return err == nil, err
}

// hasCommit reports whether the clone has a commit. An entry from a file can state something that is no ID of a
// commit, and no clone has that.
func hasCommit(ctx context.Context, clone, commit string) (bool, error) {
	if !isGitObjectID(commit) {
		return false, nil
	}
	_, err := offlineGit(ctx, clone, "cat-file", "-e", commit+"^{commit}")
	if code := exitCode(err); code == 1 || code == 128 {
		return false, nil
	}
	return err == nil, err
}

// Answer is what a look at a clone gives.
type Answer int

const (
	// Uncertain: nobody can say.
	Uncertain Answer = iota
	No
	// NoChange: the commit has nothing that the default branch lacks, and nobody can find its work there. It has only
	// empty commits, or somebody merged the default branch into it.
	NoChange
	Yes
)

// The limits of one look.
const (
	branchLookTimeout    = 10 * time.Second
	branchLookMaxCommits = 2000
	// branchLookMaxPathBytes keeps a command line short enough for every operating system.
	branchLookMaxPathBytes = 16 << 10
	// branchLookMaxTrials is the greatest number of commits of the default branch that a look compares.
	branchLookMaxTrials = 10
)

// errNoAnswer says that a question about two commits never gets an answer in a clone as it is.
var errNoAnswer = errors.New("nobody can say whether the default branch has the work of a commit")

// HasWorkOf reports whether the default branch has the work of a commit: after a merge, a fast forward, a rebase,
// or a squash. base is the commit of the default branch, and tip has work of its own. Yes means that a merge of
// tip into the default branch, or into a commit of it, changes nothing. A squash that somebody changed gives No.
//
// Uncertain without an error stays until one of the two commits is another one: the clone does not have what the
// answer needs, or the question takes too long. An error can go away, such as a damaged object or a caller without
// time, so a caller asks again.
func HasWorkOf(ctx context.Context, clone, base, tip string) (Answer, error) {
	return hasWorkWithin(ctx, branchLookTimeout, clone, base, tip)
}

func hasWorkWithin(ctx context.Context, limit time.Duration, clone, base, tip string) (Answer, error) {
	question, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	answer, err := askForWork(question, clone, base, tip)
	if err == nil || ctx.Err() != nil {
		return answer, err
	}
	if err = withoutFetch(ctx, clone, err); question.Err() != nil || errors.Is(err, errNoAnswer) || errors.Is(err, ErrNotFetched) {
		slog.Debug("nobody can say whether a branch is merged until one of its commits is another one", "error", err)
		return Uncertain, nil
	}
	return Uncertain, err
}

func askForWork(ctx context.Context, clone, base, tip string) (Answer, error) {
	for _, commit := range []string{base, tip} {
		if !isGitObjectID(commit) {
			return Uncertain, fmt.Errorf("%q is not a commit ID", commit)
		}
	}
	if merged, err := isAncestor(ctx, clone, tip, base); err != nil {
		return Uncertain, err
	} else if merged {
		return Yes, nil
	}
	raw, err := offlineGit(ctx, clone, "merge-base", tip, base)
	if exitCode(err) == 1 {
		// A shallow clone can lack the commit where the branch started. A branch such as gh-pages has none.
		return Uncertain, fmt.Errorf("%w: they have no common commit", errNoAnswer)
	}
	if err != nil {
		return Uncertain, fmt.Errorf("find where the branch left the default branch: %w", err)
	}
	start := strings.TrimSpace(string(raw))
	raw, err = offlineGit(ctx, clone, "diff-tree", "-r", "-z", "--name-only", "--no-renames", start, tip)
	if err != nil {
		return Uncertain, err
	}
	files := SplitNUL(raw)
	if len(files) == 0 {
		return NoChange, nil
	}
	trials, err := newTrialMerges(ctx, clone)
	if err != nil {
		return Uncertain, err
	}
	defer trials.close()
	if same, err := trials.addsNothing(ctx, base, tip); err != nil {
		return Uncertain, err
	} else if same {
		return Yes, nil
	}

	// Somebody changed these files again later. So look for the commit of the default branch that got the work.
	for _, line := range [][2]string{{base, tip}, {tip, base}} {
		raw, err := offlineGit(ctx, clone, "rev-list", "--count", "--max-count="+strconv.Itoa(branchLookMaxCommits+1), line[0]+".."+line[1])
		if err != nil {
			return Uncertain, err
		}
		if n, err := strconv.Atoi(strings.TrimSpace(string(raw))); err != nil || n > branchLookMaxCommits {
			return Uncertain, err
		}
	}
	candidates, err := commitsWithSamePatch(ctx, clone, start, base, tip, files)
	if err != nil {
		return Uncertain, err
	}
	for _, commit := range candidates[:min(len(candidates), branchLookMaxTrials)] {
		if same, err := trials.addsNothing(ctx, commit, tip); err != nil {
			return Uncertain, err
		} else if same {
			return Yes, nil
		}
	}
	return No, nil
}

// commitsWithSamePatch returns the commits of the default branch that make the same change as the whole branch, as
// a squash does, or as one of its commits, as a rebase does. The newest one comes first. The same change can stand
// at another place of a file, so a caller must compare the content also.
func commitsWithSamePatch(ctx context.Context, clone, start, base, tip string, files []string) ([]string, error) {
	paths := []string{"--"}
	if size := len(strings.Join(files, " ")); size <= branchLookMaxPathBytes {
		// A squash can hold a change of another file also, such as a changelog.
		paths = append(paths, files...)
	}
	patch := []string{"diff-tree", "-r", "-p", "--full-index", "--no-renames", "--no-ext-diff", "--no-textconv"}
	ofCommits := func(from, to string) ([]patchID, error) {
		commits, err := offlineGit(ctx, clone, slices.Concat([]string{"rev-list", "--no-merges", from + ".." + to}, paths)...)
		if err != nil {
			return nil, err
		}
		return patchIDs(ctx, clone, bytes.NewReader(commits), slices.Concat(patch, []string{"--stdin"}, paths)...)
	}
	whole, err := patchIDs(ctx, clone, nil, append(slices.Clone(patch), start, tip)...)
	if err != nil {
		return nil, err
	}
	own, err := ofCommits(base, tip)
	if err != nil {
		return nil, err
	}
	there, err := ofCommits(start, base)
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, p := range slices.Concat(whole, own) {
		wanted[p.id] = true
	}
	var commits []string
	for _, p := range there {
		if wanted[p.id] {
			commits = append(commits, p.commit)
		}
	}
	return commits, nil
}

// patchID is the ID of a change. Two equal changes have one ID, also when they stand at other lines of a file. A
// change without a line, such as a new mode of a file, has none.
type patchID struct{ id, commit string }

// patchIDs runs a command that prints patches, and it returns their IDs.
func patchIDs(ctx context.Context, clone string, stdin io.Reader, args ...string) ([]patchID, error) {
	command := func(stdin io.Reader, stdout io.Writer, args ...string) error {
		var diagnostic bytes.Buffer
		cmd := offlineGitCmd(ctx, clone, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, &diagnostic
		runErr, cleanupErr := runGitCommand(cmd)
		if err := finishGitCommand(ctx, runErr, cleanupErr, diagnostic.Bytes()); err != nil {
			return wrapWithStderr(err, diagnostic)
		}
		return nil
	}
	// The patches can be large, so they never stand in memory together.
	patches, output := io.Pipe()
	printed := make(chan error, 1)
	go func() {
		err := command(stdin, output, args...)
		_ = output.CloseWithError(err)
		printed <- err
	}()
	var out bytes.Buffer
	err := command(patches, &out, "patch-id", "--stable")
	_ = patches.CloseWithError(io.ErrClosedPipe) // The first command must not wait for a reader that is gone.
	if err := errors.Join(<-printed, err); err != nil {
		return nil, err
	}
	var ids []patchID
	for _, line := range ParseLines(out.String()) {
		id, commit, _ := strings.Cut(line, " ")
		ids = append(ids, patchID{id, commit})
	}
	return ids, nil
}

// trialMerges merges commits of a clone without a trace: Git writes the new objects into a folder that goes away.
type trialMerges struct {
	clone, objects string
	env, config    []string
}

func newTrialMerges(ctx context.Context, clone string) (*trialMerges, error) {
	present, err := offlineGit(ctx, clone, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return nil, err
	}
	// A merge driver is a program of the user, and one of them installs packages. A look in the background must
	// not start it. A driver that fails counts as a conflict.
	drivers, err := offlineGit(ctx, clone, "config", "--null", "--name-only", "--get-regexp", `^merge\..*\.driver$`)
	if err != nil && exitCode(err) != 1 {
		return nil, err
	}
	config := []string{"-c", "merge.renormalize=false"}
	for _, name := range SplitNUL(drivers) {
		if strings.Contains(name, "=") {
			return nil, fmt.Errorf("%w: cannot turn off the merge driver %q", errNoAnswer, name)
		}
		config = append(config, "-c", name+"=false")
	}
	objects, err := os.MkdirTemp("", "leapmux-trial-merge-")
	if err != nil {
		return nil, err
	}
	alternate := strings.TrimSuffix(string(present), "\n")
	if strings.ContainsRune(alternate, os.PathListSeparator) || strings.HasPrefix(alternate, `"`) {
		alternate = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(alternate) + `"`
	}
	env := append(slices.Clone(offlineGitEnv), "GIT_OBJECT_DIRECTORY="+objects, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+alternate)
	return &trialMerges{clone: clone, objects: objects, env: env, config: config}, nil
}

func (m *trialMerges) close() { _ = os.RemoveAll(m.objects) }

// addsNothing reports whether a merge of tip into commit has the content of commit.
func (m *trialMerges) addsNothing(ctx context.Context, commit, tip string) (bool, error) {
	have, err := offlineGit(ctx, m.clone, "rev-parse", "--verify", commit+"^{tree}")
	if err != nil {
		return false, err
	}
	args := slices.Concat([]string{"--git-dir=" + m.clone}, m.config, []string{"merge-tree", "--write-tree", "--no-messages", commit, tip})
	merged, _, err := CaptureWithEnv(ctx, m.clone, m.env, args...)
	switch exitCode(err) {
	case 1:
		return false, nil // A conflict.
	case 129:
		return false, fmt.Errorf("%w: this Git is too old: %w", errNoAnswer, err)
	}
	return err == nil && bytes.Equal(merged, have), err
}
