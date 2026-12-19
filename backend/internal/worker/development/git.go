package development

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/procutil"
)

// gitSpace keeps writes, attributes and merge configuration off the source repository.
type gitSpace struct{ dir, objects, format string }

func (g gitSpace) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := gitutil.NewReviewedGitCmd(ctx, g.dir, args...)
	cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_LITERAL_PATHSPECS=1", "GIT_ATTR_NOSYSTEM=1", "GIT_AUTHOR_NAME=LeapMux", "GIT_COMMITTER_NAME=LeapMux", "GIT_AUTHOR_EMAIL=preview@localhost", "GIT_COMMITTER_EMAIL=preview@localhost", "GIT_AUTHOR_DATE=2000-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2000-01-01T00:00:00Z")
	if g.objects != "" {
		cmd.Env = append(cmd.Env, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+g.objects)
	}
	return cmd
}

func (g gitSpace) pipe(ctx context.Context, in io.Reader, out io.Writer, args ...string) error {
	cmd := g.command(ctx, args...)
	cmd.Stdin = in
	cmd.Stdout = out
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	owner := procutil.PrepareProcess(cmd)
	err := owner.Start()
	if err == nil {
		err = owner.Wait()
	}
	if stopErr := owner.Close(); stopErr != nil {
		return fmt.Errorf("release Git process: %w", stopErr)
	}
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.ToValidUTF8(strings.TrimSpace(stderr.String()), "?"))
	}
	return nil
}
func (g gitSpace) git(ctx context.Context, in io.Reader, args ...string) (string, error) {
	var out bytes.Buffer
	err := g.pipe(ctx, in, &out, args...)
	return strings.TrimSuffix(out.String(), "\n"), err
}
func (g gitSpace) init(ctx context.Context) error {
	if g.format != "sha1" && g.format != "sha256" {
		return errors.New("unsupported Git object format")
	}
	if err := os.MkdirAll(g.dir, 0700); err != nil {
		return err
	}
	_, err := g.git(ctx, nil, "init", "-q", "--template=", "--initial-branch=main", "--object-format="+g.format, ".")
	if err != nil {
		return err
	}
	info := filepath.Join(g.dir, ".git", "info")
	if err = os.MkdirAll(info, 0700); err != nil {
		return err
	}
	// Preserve captured bytes even when the repository requests CRLF conversion.
	return os.WriteFile(filepath.Join(info, "attributes"), []byte("* -text -ident -filter -working-tree-encoding -eol -crlf\n"), 0600)
}
func (g gitSpace) treeDiff(ctx context.Context, a, b string) ([]string, error) {
	data, err := g.git(ctx, nil, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", a, b, "--")
	if !utf8.ValidString(data) {
		return nil, errors.New("invalid UTF-8 in Git path")
	}
	return gitutil.SplitNUL([]byte(data)), err
}
func (g gitSpace) commit(ctx context.Context, tree string, parents ...string) (string, error) {
	args := []string{"commit-tree", tree, "-m", "LeapMux integration preview"}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	return g.git(ctx, nil, args...)
}
func (g gitSpace) merge(ctx context.Context, current, next string) (string, *pb.MergeCheck, error) {
	raw, err := g.git(ctx, nil, "merge-tree", "--write-tree", "--name-only", "-z", current, next)
	parts := gitutil.SplitNUL([]byte(raw))
	var exit *exec.ExitError
	if len(parts) == 0 || !utf8.ValidString(raw) {
		return "", nil, errors.Join(err, errors.New("invalid merge result"))
	}
	if err != nil {
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return "", nil, err
		}
		result := &pb.MergeCheck{State: "conflict"}
		for i, f := range parts[1:] {
			if f == "" {
				result.Detail = strings.Join(parts[i+2:], " ")
				break
			}
			result.Paths = append(result.Paths, f)
		}
		return "", result, nil
	}
	nextCommit, err := g.commit(ctx, parts[0], current, next)
	return nextCommit, &pb.MergeCheck{State: "clean"}, err
}

func (g gitSpace) capture(ctx context.Context, entry gitutil.WorktreeEntry, base string, include map[string]int) (*pb.CheckoutChanges, error) {
	path := entry.Path
	read := func(args ...string) (string, error) { return g.git(ctx, nil, append([]string{"-C", path}, args...)...) }
	head, err := read("rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return nil, err
	}
	changes := &pb.CheckoutChanges{Path: path, Head: head, Branch: entry.Branch}
	common, err := g.git(ctx, nil, "merge-base", base, head)
	if err != nil {
		return nil, err
	}
	changes.Committed, err = g.treeDiff(ctx, common, head)
	if err != nil {
		return nil, err
	}
	index, err := read("ls-files", "--stage", "-z")
	if err != nil {
		return nil, err
	}
	if !utf8.ValidString(index) {
		return nil, errors.New("index contains a non-UTF-8 path")
	}
	flags, err := read("ls-files", "-v", "-z")
	if err != nil {
		return nil, err
	}
	for _, row := range gitutil.SplitNUL([]byte(flags)) {
		if !strings.HasPrefix(row, "H ") {
			return nil, errors.New("unresolved, sparse or assume-unchanged index")
		}
	}
	others, err := read("ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	if !utf8.ValidString(others) {
		return nil, errors.New("untracked path is not UTF-8")
	}
	changes.Untracked = gitutil.SplitNUL([]byte(others))
	if _, err = g.git(ctx, nil, "read-tree", "--empty"); err != nil {
		return nil, err
	}
	if _, err = g.git(ctx, strings.NewReader(index), "update-index", "-z", "--index-info"); err != nil {
		return nil, err
	}
	staged, err := g.git(ctx, nil, "write-tree")
	if err != nil {
		return nil, err
	}
	changes.Staged, err = g.treeDiff(ctx, head, staged)
	if err != nil {
		return nil, err
	}
	var add []string
	for _, file := range changes.Untracked {
		if _, ok := include[file]; ok {
			include[file]++
			add = append(add, file)
		}
	}
	gitDir := filepath.Join(g.dir, ".git")
	update := func(args ...string) error {
		_, err := g.git(ctx, nil, append([]string{"-C", path, "--git-dir=" + gitDir, "--work-tree=" + path, "add"}, args...)...)
		return err
	}
	if err = update("-u", "--", "."); err != nil {
		return nil, err
	}
	working, err := g.git(ctx, nil, "write-tree")
	if err != nil {
		return nil, err
	}
	changes.Unstaged, err = g.treeDiff(ctx, staged, working)
	if err != nil {
		return nil, err
	}
	if len(add) > 0 {
		if err = update(append([]string{"--"}, add...)...); err != nil {
			return nil, err
		}
		working, err = g.git(ctx, nil, "write-tree")
		if err != nil {
			return nil, err
		}
	}
	changes.Tree = working
	return changes, nil
}
