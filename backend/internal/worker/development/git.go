package development

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/procutil"
)

// gitSpace keeps writes, attributes and merge configuration off the source repository.
type gitSpace struct {
	dir, objects, format string
	normalizeText        bool
	sourceAttributes     []byte
	mergePolicy          mergePolicy
}

type mergePolicy struct {
	options         []string
	defaultDriver   string
	externalDrivers []string
	renormalize     bool
}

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
func (g *gitSpace) init(ctx context.Context) error {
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
	var attributes []byte
	if g.objects != "" {
		attributes, err = regularfile.Read(filepath.Join(filepath.Dir(g.objects), "info", "attributes"), regularfile.ConfigLimit)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	g.sourceAttributes = attributes
	if g.normalizeText {
		// Compare with Git's built-in eol rules but never run an external filter.
		attributes = append(attributes, "\n* -filter -working-tree-encoding\n"...)
	} else {
		attributes = append(attributes, "\n* -text -ident -filter -working-tree-encoding -eol -crlf\n"...)
	}
	return os.WriteFile(filepath.Join(info, "attributes"), attributes, 0600)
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

// readMergePolicy copies the settings that the isolated merge can apply.
// It records driver names without copying their commands.
func (g gitSpace) readMergePolicy(ctx context.Context, source string) (mergePolicy, error) {
	const keys = `^(diff\.(renames|renamelimit)|merge\.(default|renormalize|renames|renamelimit|directoryrenames|.+\.(driver|name|recursive)))$`
	data, err := g.git(ctx, nil, "-C", source, "config", "--null", "--get-regexp", keys)
	var policy mergePolicy
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 && data == "" {
			return policy, nil
		}
		return policy, errors.New("cannot read the repository merge configuration")
	}
	options := map[string]string{}
	drivers := map[string]struct{}{}
	for _, record := range gitutil.SplitNUL([]byte(data)) {
		key, value, hasValue := strings.Cut(record, "\n")
		switch key {
		case "merge.default":
			if !hasValue {
				return policy, errors.New("repository merge.default requires a value")
			}
			policy.defaultDriver = value
		case "merge.renormalize":
			switch strings.ToLower(value) {
			case "", "false", "no", "off", "0":
				policy.renormalize = !hasValue
			default:
				policy.renormalize = true
			}
		case "merge.renames", "merge.renamelimit", "merge.directoryrenames", "diff.renames", "diff.renamelimit":
			if !hasValue {
				value = "true"
			}
			options[key] = value
		default:
			name := strings.TrimPrefix(key, "merge.")
			name = name[:strings.LastIndexByte(name, '.')]
			drivers[name] = struct{}{}
		}
	}
	policy.externalDrivers = slices.Sorted(maps.Keys(drivers))
	if builtinMergeDriver(policy.defaultDriver) && !slices.Contains(policy.externalDrivers, policy.defaultDriver) {
		options["merge.default"] = policy.defaultDriver
	}
	for _, key := range slices.Sorted(maps.Keys(options)) {
		policy.options = append(policy.options, "-c", key+"="+options[key])
	}
	return policy, nil
}

func builtinMergeDriver(name string) bool {
	return name == "text" || name == "binary" || name == "union"
}

func (g gitSpace) merge(ctx context.Context, current, next string) (string, *pb.MergeCheck, error) {
	bases, err := g.git(ctx, nil, "merge-base", "--all", current, next)
	if err != nil {
		return "", nil, err
	}
	// Git's merge-tree messages omit content merges used to make virtual
	// ancestors. Their driver requirements cannot be checked from the result.
	if strings.ContainsRune(bases, '\n') {
		return "", &pb.MergeCheck{State: "unknown", Detail: "merge has multiple merge bases"}, nil
	}
	if g.mergePolicy.renormalize && bases != current && bases != next {
		return "", &pb.MergeCheck{State: "unknown", Detail: "merge requires unsupported normalization"}, nil
	}
	// Use Git's own content merge destinations, including rename targets.
	// The isolated repository contains no external merge driver definitions.
	args := append(slices.Clone(g.mergePolicy.options), "--attr-source="+current,
		"merge-tree", "--write-tree", "--name-only", "--messages", "-z", current, next)
	raw, err := g.git(ctx, nil, args...)
	var exit *exec.ExitError
	conflicted := errors.As(err, &exit) && exit.ExitCode() == 1
	if err != nil && !conflicted {
		return "", nil, err
	}
	result, err := parseMergeResult(raw, conflicted)
	if err != nil {
		return "", nil, err
	}
	unsupported, err := g.unsupportedMergePaths(ctx, current, result.candidates)
	if err != nil {
		return "", nil, err
	}
	if len(unsupported) > 0 {
		return "", &pb.MergeCheck{
			State: "unknown", Paths: unsupported, Detail: "merge requires an unsupported driver",
		}, nil
	}
	if conflicted {
		return "", &pb.MergeCheck{State: "conflict", Paths: result.conflicts, Detail: result.detail}, nil
	}
	nextCommit, err := g.commit(ctx, result.tree, current, next)
	return nextCommit, &pb.MergeCheck{State: "clean"}, err
}

type mergeResult struct {
	tree, detail          string
	candidates, conflicts []string
}

func parseMergeResult(raw string, conflicted bool) (mergeResult, error) {
	parts := gitutil.SplitNUL([]byte(raw))
	if len(parts) < 2 || !utf8.ValidString(raw) {
		return mergeResult{}, errors.New("invalid merge result from Git")
	}
	stageEnd := slices.Index(parts[1:], "") + 1
	if stageEnd == 0 {
		return mergeResult{}, errors.New("invalid merge paths from Git")
	}
	var candidates, reasons []string
	for i := stageEnd + 1; i < len(parts); {
		count, parseErr := strconv.Atoi(parts[i])
		if parseErr != nil || count < 0 || count > len(parts)-i-3 {
			return mergeResult{}, errors.New("invalid merge message from Git")
		}
		kind, message := parts[i+count+1], parts[i+count+2]
		if kind == "Auto-merging" {
			if count != 1 {
				return mergeResult{}, errors.New("invalid content merge path from Git")
			}
			candidates = append(candidates, parts[i+1])
		}
		if conflicted {
			reasons = append(reasons, strings.TrimSpace(message))
		}
		i += count + 3
	}
	slices.Sort(candidates)
	return mergeResult{tree: parts[0], candidates: slices.Compact(candidates), conflicts: parts[1:stageEnd], detail: strings.Join(reasons, "\n")}, nil
}

func (g gitSpace) unsupportedMergePaths(ctx context.Context, current string, candidates []string) ([]string, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	data, err := g.git(ctx, strings.NewReader(strings.Join(candidates, "\x00")+"\x00"),
		"check-attr", "--source="+current, "--stdin", "-z", "merge")
	if err != nil {
		return nil, err
	}
	tokens := gitutil.SplitNUL([]byte(data))
	if len(tokens) != len(candidates)*3 {
		return nil, errors.New("invalid merge attributes from Git")
	}
	var unsupported []string
	for i, path := range candidates {
		if tokens[3*i] != path || tokens[3*i+1] != "merge" {
			return nil, errors.New("invalid merge attributes from Git")
		}
		driver := tokens[3*i+2]
		// check-attr prints the same tokens for special attribute states and
		// string values with these spellings. Refuse a configured driver that
		// uses one of those names when we cannot distinguish the two.
		unknown := slices.Contains(g.mergePolicy.externalDrivers, driver)
		switch driver {
		case "unspecified":
			driver = g.mergePolicy.defaultDriver
			unknown = unknown || driver != "" && (!builtinMergeDriver(driver) || slices.Contains(g.mergePolicy.externalDrivers, driver))
		case "set", "unset":
		default:
			unknown = unknown || !builtinMergeDriver(driver)
		}
		if unknown {
			unsupported = append(unsupported, path)
		}
	}
	return unsupported, nil
}

type capturedCheckout struct {
	gitDir, head, staged, trackedWorking, working string
	untracked                                     []string
}

func (c capturedCheckout) equal(other capturedCheckout) bool {
	return pathutil.SamePath(c.gitDir, other.gitDir) &&
		c.head == other.head && c.staged == other.staged && c.trackedWorking == other.trackedWorking && c.working == other.working &&
		slices.Equal(c.untracked, other.untracked)
}

// parseStagedIndexDelta converts a raw cached diff into update-index records.
func parseStagedIndexDelta(data string) (string, error) {
	records := gitutil.SplitNUL([]byte(data))
	if len(records)%2 != 0 {
		return "", errors.New("invalid staged diff from Git")
	}
	var delta strings.Builder
	for i := 0; i < len(records); i += 2 {
		header := strings.Fields(records[i])
		path := records[i+1]
		if len(header) != 5 || !strings.HasPrefix(header[0], ":") || path == "" || !utf8.ValidString(path) {
			return "", errors.New("invalid staged path from Git")
		}
		fmt.Fprintf(&delta, "%s %s\t%s\x00", header[1], header[3], path)
	}
	return delta.String(), nil
}

// Read the Worker's Git settings only for queries that cannot run filters.
// The isolated index must never load commands from the Worker's configuration.
func (g gitSpace) sourceQuery(ctx context.Context, path string, args ...string) ([]byte, error) {
	cmd := g.command(ctx, append([]string{"-C", path}, args...)...)
	keys := []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM"}
	cmd.Env = envutil.FilterEnv(cmd.Env, keys...)
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	return cmd.Output()
}

func (g gitSpace) capture(ctx context.Context, entry gitutil.WorktreeEntry, common string, include map[string]int, committed bool) (capturedCheckout, error) {
	path := entry.Path
	var captured capturedCheckout
	read := func(args ...string) (string, error) { return g.git(ctx, nil, append([]string{"-C", path}, args...)...) }
	native, err := gitutil.QueryWorktreePathsAndHead(ctx, path)
	if err != nil || !pathutil.SamePath(native.TopLevel, path) || !pathutil.SamePath(native.CommonDir, common) {
		return captured, errors.New("checkout is missing or changed repository")
	}
	head, ref := native.HeadSHA, native.HeadRef
	if !native.HeadResolved {
		head, err = read("rev-parse", "--verify", "HEAD^{commit}")
		if err != nil {
			return captured, err
		}
		ref, err = read("rev-parse", "--symbolic-full-name", "HEAD")
		if err != nil {
			return captured, err
		}
	}
	want := "HEAD"
	if entry.Branch != "" {
		want = "refs/heads/" + entry.Branch
	}
	if ref != want {
		return captured, errors.New("checkout branch changed during capture")
	}
	captured.gitDir, captured.head = native.GitDir, head
	if committed {
		tree, err := read("rev-parse", "HEAD^{tree}")
		if err != nil {
			return captured, err
		}
		captured.staged, captured.trackedWorking, captured.working = tree, tree, tree
		return captured, nil
	}
	index, err := read("ls-files", "--stage", "-z")
	if err != nil {
		return captured, err
	}
	if !utf8.ValidString(index) {
		return captured, errors.New("index contains a non-UTF-8 path")
	}
	flags, err := read("ls-files", "-v", "-z")
	if err != nil {
		return captured, err
	}
	for _, row := range gitutil.SplitNUL([]byte(flags)) {
		if !strings.HasPrefix(row, "H ") {
			return captured, errors.New("unresolved, sparse or assume-unchanged index")
		}
	}
	raw, err := g.sourceQuery(ctx, path, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return captured, err
	}
	if !utf8.Valid(raw) {
		return captured, errors.New("untracked path is not UTF-8")
	}
	untracked := gitutil.SplitNUL(raw)
	stagedDiff, err := read("diff", "--cached", "--ita-invisible-in-index", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=none", "--raw", "--no-abbrev", "-z", head, "--")
	if err != nil {
		return captured, err
	}
	staged := head + "^{tree}"
	if stagedDiff != "" {
		delta, err := parseStagedIndexDelta(stagedDiff)
		if err != nil {
			return captured, err
		}
		if _, err = g.git(ctx, nil, "read-tree", head); err != nil {
			return captured, err
		}
		if _, err = g.git(ctx, strings.NewReader(delta), "update-index", "-z", "--index-info"); err != nil {
			return captured, err
		}
		staged, err = g.git(ctx, nil, "write-tree")
		if err != nil {
			return captured, err
		}
	}
	// Include intent-to-add paths when reading working bytes. Git lists them
	// in the index, so they do not also appear in the untracked result.
	if _, err = g.git(ctx, nil, "read-tree", "--empty"); err != nil {
		return captured, err
	}
	if _, err = g.git(ctx, strings.NewReader(index), "update-index", "-z", "--index-info"); err != nil {
		return captured, err
	}
	fileMode, err := read("config", "--type=bool", "--default=true", "core.fileMode")
	if err != nil {
		return captured, err
	}
	// A clean CRLF checkout can differ from the index by every line.
	// Apply Git's conversion for comparison, but capture --working bytes as is.
	autoCRLF := "false"
	if g.normalizeText {
		value, err := g.sourceQuery(ctx, path, "config", "--type=bool-or-str", "--default=false", "--get", "core.autocrlf")
		if err != nil {
			return captured, fmt.Errorf("read core.autocrlf: %w", err)
		}
		autoCRLF = strings.TrimSuffix(string(value), "\n")
	}
	update := func(args ...string) error {
		command := []string{
			"-C", path,
			"-c", "core.fileMode=" + fileMode,
			"-c", "core.autocrlf=" + autoCRLF,
			"--git-dir=" + filepath.Join(g.dir, ".git"), "--work-tree=" + path, "add",
		}
		_, err := g.git(ctx, nil, append(command, args...)...)
		return err
	}
	if err = update("-u"); err != nil {
		return captured, err
	}
	var add []string
	for _, file := range untracked {
		if _, ok := include[file]; ok {
			add = append(add, file)
		}
	}
	working, err := g.git(ctx, nil, "write-tree")
	if err != nil {
		return captured, err
	}
	captured.working = working
	if len(add) > 0 {
		if err = update(append([]string{"--"}, add...)...); err != nil {
			return captured, err
		}
		captured.working, err = g.git(ctx, nil, "write-tree")
		if err != nil {
			return captured, err
		}
	}
	captured.staged, captured.untracked = staged, untracked
	captured.trackedWorking = working
	return captured, nil
}

func (g gitSpace) checkoutChanges(ctx context.Context, entry gitutil.WorktreeEntry, base string, capture capturedCheckout, include map[string]int) (*pb.CheckoutChanges, error) {
	common, err := g.git(ctx, nil, "merge-base", base, capture.head)
	if err != nil {
		return nil, err
	}
	committed, err := g.treeDiff(ctx, common, capture.head)
	if err != nil {
		return nil, err
	}
	staged, err := g.treeDiff(ctx, capture.head, capture.staged)
	if err != nil {
		return nil, err
	}
	unstaged, err := g.treeDiff(ctx, capture.staged, capture.trackedWorking)
	if err != nil {
		return nil, err
	}
	excluded := int64(len(capture.untracked))
	for _, path := range capture.untracked {
		if count, ok := include[path]; ok {
			include[path] = count + 1
			excluded--
		}
	}
	return &pb.CheckoutChanges{
		Path: entry.Path, Branch: entry.Branch, Head: capture.head, Tree: capture.working,
		Committed: committed, Staged: staged, Unstaged: unstaged, Untracked: capture.untracked, ExcludedUntracked: excluded,
	}, nil
}
