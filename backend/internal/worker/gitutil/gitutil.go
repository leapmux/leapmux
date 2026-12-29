package gitutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/procutil"
)

// batchGetGitStatusMaxConcurrent caps the number of concurrent `git status`
// shell-outs BatchGetGitStatus launches. A WatchEvents replay across many
// unique repos would otherwise fork one git subprocess per repo in parallel.
const batchGetGitStatusMaxConcurrent = 8

// BatchGetGitStatus returns statuses in input order, sharing one probe for
// duplicate nonempty paths. Cancellation returns only results already merged.
// Active probes retain shared capacity until they actually finish.
func BatchGetGitStatus(ctx context.Context, dirs []string) []*leapmuxv1.GitRepoStatus {
	return statusBatchExecutor.get(ctx, dirs)
}

type gitStatusBatchExecutor struct {
	slots chan struct{}
	probe func(context.Context, string) *leapmuxv1.GitRepoStatus
}

var statusBatchExecutor = &gitStatusBatchExecutor{
	slots: make(chan struct{}, batchGetGitStatusMaxConcurrent), probe: GetGitStatus,
}

type gitStatusCompletion struct {
	directory string
	status    *leapmuxv1.GitRepoStatus
}

func (executor *gitStatusBatchExecutor) get(ctx context.Context, dirs []string) []*leapmuxv1.GitRepoStatus {
	results := make([]*leapmuxv1.GitRepoStatus, len(dirs))
	indexes := make(map[string][]int)
	var unique []string
	for index, directory := range dirs {
		if directory == "" {
			continue
		}
		if _, exists := indexes[directory]; !exists {
			unique = append(unique, directory)
		}
		indexes[directory] = append(indexes[directory], index)
	}
	completed := make(chan gitStatusCompletion, cap(executor.slots))
	admitted, merged := 0, 0
	for merged < len(unique) {
		if ctx.Err() != nil {
			return results
		}
		var admission chan struct{}
		if admitted < len(unique) {
			admission = executor.slots
		}
		select {
		case <-ctx.Done():
			return results
		case completion := <-completed:
			for _, index := range indexes[completion.directory] {
				results[index] = completion.status
			}
			merged++
		case admission <- struct{}{}:
			directory := unique[admitted]
			admitted++
			go executor.run(ctx, directory, completed)
		}
	}
	return results
}

func (executor *gitStatusBatchExecutor) run(ctx context.Context, directory string, completed chan<- gitStatusCompletion) {
	defer func() { <-executor.slots }()
	if ctx.Err() != nil {
		return
	}
	status := executor.probe(ctx, directory)
	select {
	case completed <- gitStatusCompletion{directory: directory, status: status}:
	case <-ctx.Done():
	}
}

// ResolveGitDir returns the directory whose git status represents a
// terminal/agent tab's repo state: shellStartDir when set, otherwise
// workingDir. The frontend `effectiveGitDir` helper in tab.store.ts
// mirrors this rule, and the two must stay in sync — the optimistic-
// seed guard (`resolveOptimisticGitInfo`) compares the active tab's
// resolved dir against the new tab's resolved dir to decide whether
// it's safe to reuse git info, which only works if both sides resolve
// the same way.
func ResolveGitDir(shellStartDir, workingDir string) string {
	if shellStartDir != "" {
		return shellStartDir
	}
	return workingDir
}

// NewGitCmd creates an exec.Cmd for git with terminal interaction disabled
// and no console window on Windows.
//
// `LC_ALL=C` pins git's messages to the C locale so the worker's
// regex/string parsers (diff --shortstat's `(\d+) insertion`/`deletion`,
// status header text, error-message substrings) stay byte-for-byte
// identical across hosts. Without it, a worker on a system with a
// localized locale (ja_JP.UTF-8, fr_FR.UTF-8, …) emits translated
// strings — `parseDiffShortstat` silently returns (0, 0) and the
// close-tab / delete-branch dialogs render "no changes" on a dirty
// repo. The user-facing trade-off is that bubbled git error messages
// (stderr surfaced via wrapGitErr) are English-only; we accept that
// over silent wrong-answer correctness bugs.
// GitOptionalLocksOff declines git's OPTIONAL index lock. Exported so the
// processes LeapMux spawns into a repo it is also driving -- the agent and the
// user's terminal shell -- can be given the same setting; see NewGitCmd for the
// full rationale.
const GitOptionalLocksOff = "GIT_OPTIONAL_LOCKS=0"

// GIT_OPTIONAL_LOCKS=0 is what stops this worker's own read-only probes from
// fighting its mutations. `git status` refreshes the on-disk index as a side
// effect, and taking `.git/index.lock` to do it -- so a status poll (the file
// tree's git decorations, the diff-stat refresh, the close-tab dialog's dirty
// check) landing on the same repo as a `git checkout` makes ONE of them die
// with:
//
//	fatal: Unable to create '<repo>/.git/index.lock': File exists.
//	Another git process seems to be running in this repository, or the lock
//	file may be stale
//
// Observed as an agent that "failed to start" mid-checkout under load, which
// then rolled the checkout back and left the user on their original branch.
// svc.withGitIndexLock cannot prevent it: the probes are reads, they are issued
// from everywhere, and serializing them behind every mutation would stall the
// UI. Declining the OPTIONAL lock is the targeted fix -- status still reports
// correctly, it just skips writing the refreshed index back. Commands that
// genuinely need the index lock (checkout, worktree add, branch -D) still take
// it, so nothing that must be serialized stops being.
//
// This env var alone reaches only the worker's OWN commands, which is one of
// three contenders in a repo LeapMux is driving. NewGitCmd sets it per-command
// and never on the worker's own process environment, so the agent subprocess
// and the user's shell cannot rely on inheriting it -- a worker that happens to
// have been launched from a LeapMux terminal or agent does pass it down, but
// nothing guarantees the parent is LeapMux. Both are therefore given it
// explicitly at spawn -- see agent.FinalizeAgentEnv and the terminal spawn env.
//
// envutil.PinEnv, not a bare append: a worker launched FROM a LeapMux terminal
// or agent inherits the very values gitEnvPins sets, and layering a second
// entry over the inherited one makes the environment we hand out disagree with
// the environment we can assert on. See PinEnv for why the filter list is
// derived from the assignments rather than spelled out beside them.
func NewGitCmd(ctx context.Context, args ...string) *exec.Cmd {
	pinnedArgs := make([]string, 0, 2*len(gitConfigPins)+len(args))
	for _, pin := range gitConfigPins {
		pinnedArgs = append(pinnedArgs, "-c", pin)
	}
	pinnedArgs = append(pinnedArgs, args...)
	cmd := exec.CommandContext(ctx, "git", pinnedArgs...)
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = envutil.PinEnv(os.Environ(), gitEnvPins...)
	cmd.Stdin = nil
	procutil.HideConsoleWindow(cmd)
	return cmd
}

// gitConfigPins disables repository fsmonitor and implicit bare discovery.
var gitConfigPins = []string{"core.fsmonitor=false", "safe.bareRepository=explicit"}

// gitEnvPins is every environment assignment NewGitCmd forces onto a git
// command, each replacing whatever the worker inherited. One list so the
// tests assert against the same set production pins instead of re-spelling it
// -- a second spelling is how a pin and its filter drift apart.
var gitEnvPins = []string{"GIT_TERMINAL_PROMPT=0", "LC_ALL=C", GitOptionalLocksOff}

// GetGitStatus returns the git status for the given directory.
// Best-effort: returns nil if git is not available or the path is not a git repo.
// Failures are logged at debug level so operators can diagnose unexpected misses
// (e.g. permission errors) without the nil return silently losing context.
// The supplied context is threaded into every shell-out so a caller that
// cancels mid-call (e.g. CloseTab landing during the async startup
// "Checking Git status…" phase) terminates the in-flight `git status`
// subprocess instead of waiting for it to finish.
func GetGitStatus(ctx context.Context, dir string) *leapmuxv1.GitRepoStatus {
	probe, err := ProbeRepository(ctx, dir)
	if err != nil {
		slog.Debug("failed to inspect Git repository markers", "dir", dir, "error", err)
		return nil
	}
	if probe.Absent {
		return nil
	}
	status := readGitStatus(ctx, dir)
	if status != nil {
		fanoutGitStatusProbes(ctx, dir, status)
	}
	return status
}

// GetWorktreeStatusSummary reads status and stash for a verified checkout.
// The caller already has its checkout identity and origin.
func GetWorktreeStatusSummary(ctx context.Context, dir string) *leapmuxv1.GitRepoStatus {
	status := readGitStatus(ctx, dir)
	if status != nil {
		status.Stashed = hasStash(ctx, dir)
	}
	return status
}

func readGitStatus(ctx context.Context, dir string) *leapmuxv1.GitRepoStatus {
	status := &leapmuxv1.GitRepoStatus{}

	// Try porcelain v2 first (git 2.13.2+).
	output, err := Output(ctx, dir, "status", "--porcelain=v2", "--branch")
	if err != nil {
		slog.Debug("git status --porcelain=v2 failed, falling back to v1", "dir", dir, "error", err)
		return getGitStatusV1(ctx, dir)
	}
	parseStatusV2(output, status)
	return status
}

// fanoutGitStatusProbes runs the trailing per-status probes
// (detached-HEAD SHA, stash, origin URL, toplevel) in parallel. Each
// probe is a `git` subprocess that doesn't depend on any of the others,
// so doing them sequentially turned a single `GetGitStatus` into N
// blocking fork/exec round-trips.
//
// Each goroutine writes to a local variable and the merge into `status`
// happens after wg.Wait() — concurrent writes to disjoint fields of a
// proto struct are race-free per Go's memory model TODAY, but the
// protobuf-go contract doesn't promise that future generated accessors
// won't lazily mutate internal state, and any future probe that touched
// an already-claimed field would be a silent data race. The
// goroutine-local + serial-merge pattern keeps this code race-clean
// regardless of how the goroutine bodies evolve.
func fanoutGitStatusProbes(ctx context.Context, dir string, status *leapmuxv1.GitRepoStatus) {
	var (
		wg          sync.WaitGroup
		branch      string
		stashed     bool
		remote      RemoteIdentity
		toplevel    string
		repoRoot    string
		isWorktree  bool
		needsBranch = status.Branch == ""
	)
	if needsBranch {
		wg.Go(func() {
			branch = getShortHEAD(ctx, dir)
		})
	}
	wg.Add(3)
	go func() {
		defer wg.Done()
		stashed = hasStash(ctx, dir)
	}()
	go func() {
		defer wg.Done()
		remote = ReadRemoteIdentity(ctx, dir)
	}()
	go func() {
		defer wg.Done()
		// Working-tree root so the frontend can distinguish local repos
		// that share the same (missing) origin URL; worktree disposition
		// so the sidebar's BranchGroup.isWorktree (consumed by
		// ChangeBranchDialog for path-info seeding) can be derived
		// without a separate probe.
		info := readToplevelInfo(ctx, dir)
		toplevel = info.Toplevel
		repoRoot = info.RepoRoot
		isWorktree = info.IsWorktree
	}()
	wg.Wait()

	if needsBranch {
		status.Branch = branch
	}
	status.Stashed = stashed
	status.OriginUrl = remote.OriginURL
	status.RepositoryKey = remote.RepositoryKey
	status.Toplevel = toplevel
	status.RepoRoot = repoRoot
	status.IsWorktree = isWorktree
}

// parseStatusV2 parses the output of `git status --porcelain=v2 --branch`.
func parseStatusV2(output string, status *leapmuxv1.GitRepoStatus) {
	for line := range strings.SplitSeq(output, "\n") {
		if line == "" {
			continue
		}

		switch {
		case strings.HasPrefix(line, "# branch.head "):
			status.Branch = strings.TrimPrefix(line, "# branch.head ")
			if status.Branch == "(detached)" {
				status.Branch = ""
			}

		case strings.HasPrefix(line, "# branch.ab "):
			// Format: "# branch.ab +N -M"
			parts := strings.Fields(line)
			if len(parts) >= 4 {
				_, _ = fmt.Sscanf(parts[2], "+%d", &status.Ahead)
				_, _ = fmt.Sscanf(parts[3], "-%d", &status.Behind)
			}

		case strings.HasPrefix(line, "1 "):
			// Ordinary changed entry: "1 XY ..."
			if len(line) >= 4 {
				parseXY(line[2], line[3], status)
			}

		case strings.HasPrefix(line, "2 "):
			// Renamed/copied entry: "2 XY ..."
			status.Renamed = true
			if len(line) >= 4 {
				parseXY(line[2], line[3], status)
			}

		case strings.HasPrefix(line, "u "):
			// Unmerged entry
			status.Conflicted = true

		case strings.HasPrefix(line, "? "):
			// Untracked file
			status.Untracked = true
		}
	}
}

// parseXY parses the X (staging) and Y (worktree) status codes.
func parseXY(x, y byte, status *leapmuxv1.GitRepoStatus) {
	for _, c := range []byte{x, y} {
		switch c {
		case 'M':
			status.Modified = true
		case 'A':
			status.Added = true
		case 'D':
			status.Deleted = true
		case 'T':
			status.TypeChanged = true
		case 'R':
			status.Renamed = true
		}
	}
}

// getGitStatusV1 is the fallback for git versions that don't support --porcelain=v2.
func getGitStatusV1(ctx context.Context, dir string) *leapmuxv1.GitRepoStatus {
	output, err := Output(ctx, dir, "status", "--porcelain", "--branch")
	if err != nil {
		slog.Debug("git status --porcelain failed", "dir", dir, "error", err)
		return nil
	}

	status := &leapmuxv1.GitRepoStatus{}
	for line := range strings.SplitSeq(output, "\n") {
		if line == "" {
			continue
		}

		if after, ok := strings.CutPrefix(line, "## "); ok {
			// Branch header: "## branch...tracking [ahead N, behind M]"
			header := after
			// Extract branch name (before "..." or end of line).
			if before, after, ok := strings.Cut(header, "..."); ok {
				status.Branch = before
				// Parse ahead/behind from the rest.
				rest := after
				if _, after, ok := strings.Cut(rest, " ["); ok {
					info := after
					info = strings.TrimSuffix(info, "]")
					for part := range strings.SplitSeq(info, ", ") {
						_, _ = fmt.Sscanf(part, "ahead %d", &status.Ahead)
						_, _ = fmt.Sscanf(part, "behind %d", &status.Behind)
					}
				}
			} else {
				// No tracking branch, just branch name.
				// Could include markers like " [ahead N]" at the end.
				status.Branch = TrimRefPadding(header)
			}
			continue
		}

		// File entry: "XY path" (at least 2 status chars + space).
		if len(line) < 3 {
			continue
		}
		x, y := line[0], line[1]

		// Untracked.
		if x == '?' && y == '?' {
			status.Untracked = true
			continue
		}

		// Unmerged (conflict) codes.
		if x == 'U' || y == 'U' || (x == 'D' && y == 'D') || (x == 'A' && y == 'A') {
			status.Conflicted = true
		}

		parseXY(x, y, status)

		if x == 'R' {
			status.Renamed = true
		}
	}

	if status.Branch == "HEAD (no branch)" {
		status.Branch = ""
	}
	return status
}

// hasStash reports whether the repository has any stashed changes.
// Pure read with no shared-state mutation so it's safe to call from a
// fanout goroutine — the caller writes the result back into the proto
// after wg.Wait().
func hasStash(ctx context.Context, dir string) bool {
	return Run(ctx, dir, "rev-parse", "--verify", "refs/stash") == nil
}

// getShortHEAD returns the short commit SHA for HEAD, or empty string on failure.
func getShortHEAD(ctx context.Context, dir string) string {
	output, err := Output(ctx, dir, "rev-parse", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(output)
}

// RemoteURLs returns the remotes of the repository that holds a directory, with the URL that Git
// fetches from. Git applies each insteadOf to it. It returns nothing outside of a repository.
func RemoteURLs(ctx context.Context, dir string) ([]repoidentity.Remote, error) {
	output, err := Output(ctx, dir, "remote", "-v")
	if err != nil && ctx.Err() == nil && filepath.IsAbs(dir) {
		// Git refuses to find a bare repository by itself. See QueryCommonGitDir.
		if _, statErr := os.Stat(filepath.Join(dir, "HEAD")); statErr == nil {
			output, err = Repository{GitDir: dir}.Output(ctx, "remote", "-v")
		}
	}
	if err != nil {
		probe, probeErr := ProbeRepository(ctx, dir)
		if probeErr == nil && probe.Absent || errors.Is(probeErr, fs.ErrNotExist) {
			return nil, repoidentity.ErrNoRepository
		}
		return nil, err
	}
	return parseRemotes(output), nil
}

// parseRemotes reads the lines "<name>\t<URL> (fetch)". A partial clone adds its filter to them.
func parseRemotes(output string) []repoidentity.Remote {
	var remotes []repoidentity.Remote
	for line := range strings.SplitSeq(output, "\n") {
		name, rest, _ := strings.Cut(line, "\t")
		if end := strings.LastIndex(rest, " (fetch)"); end > 0 {
			remotes = append(remotes, repoidentity.Remote{Name: name, URL: rest[:end]})
		}
	}
	return remotes
}

// RepositorySource reads from Git what the key of a repository needs.
var RepositorySource = repoidentity.Source{
	Remotes: func(ctx context.Context, place repoidentity.Place) ([]repoidentity.Remote, error) {
		if !place.IsGitDir {
			return RemoteURLs(ctx, place.Path)
		}
		output, err := Repository{GitDir: place.Path}.Output(ctx, "remote", "-v")
		if err != nil {
			if _, statErr := os.Stat(filepath.Join(place.Path, "HEAD")); errors.Is(statErr, fs.ErrNotExist) {
				return nil, repoidentity.ErrNoRepository
			}
			return nil, err
		}
		return parseRemotes(output), nil
	},
	CommonGitDir: func(ctx context.Context, place repoidentity.Place) (string, error) {
		if !place.IsGitDir {
			return QueryCommonGitDir(ctx, place.Path)
		}
		const option = "--git-common-dir"
		output, err := Repository{GitDir: place.Path}.Output(ctx, "rev-parse", "--path-format=absolute", option)
		if err != nil {
			if _, statErr := os.Stat(filepath.Join(place.Path, "HEAD")); errors.Is(statErr, fs.ErrNotExist) {
				return "", repoidentity.ErrNoRepository
			}
			return "", err
		}
		return parseReportedGitPath(output, option)
	},
	FindGitDir: func(ctx context.Context, path string) (string, error) {
		return inspectRepositoryFilesystem(ctx, func(context.Context) (string, error) { return repoidentity.FindGitDir(path) })
	},
}

// RemoteIdentity says where a checkout comes from.
type RemoteIdentity struct {
	// OriginURL is the URL of the remote "origin" without its password (repoidentity.WithoutCredentials).
	OriginURL string
	// RepositoryKey is the main key of the repository. See GitRepoStatus.repository_key.
	RepositoryKey string
}

// ReadRemoteIdentity reads both values with one Git command for a repository with a remote.
// After a failure of Git, it returns what it could read.
func ReadRemoteIdentity(ctx context.Context, dir string) RemoteIdentity {
	remotes, err := RemoteURLs(ctx, dir)
	source := RepositorySource
	source.Remotes = func(ctx context.Context, place repoidentity.Place) ([]repoidentity.Remote, error) {
		if place == (repoidentity.Place{Path: dir}) {
			return remotes, err
		}
		return RepositorySource.Remotes(ctx, place)
	}
	var identity RemoteIdentity
	identity.RepositoryKey, _ = repoidentity.MainKey(ctx, source, dir)
	if i := slices.IndexFunc(remotes, func(r repoidentity.Remote) bool { return r.Name == "origin" }); i >= 0 {
		identity.OriginURL = repoidentity.WithoutCredentials(remotes[i].URL)
	}
	return identity
}

// GetToplevel returns the absolute path of the git working-tree root for the
// given directory. Returns an empty string when the path is not inside a git
// repository. Used by the sidebar grouping to distinguish origin-less local
// repos that would otherwise collapse under a single "(local repo)" bucket.
func GetToplevel(ctx context.Context, dir string) string {
	return GetToplevelInfo(ctx, dir).Toplevel
}

// ToplevelInfo contains the selected checkout root, shared repository root, and linked disposition.
type ToplevelInfo struct {
	Toplevel   string
	RepoRoot   string
	IsWorktree bool
}

// GetToplevelInfo is best effort. Operational failures return its zero value.
func GetToplevelInfo(ctx context.Context, dir string) ToplevelInfo {
	probe, err := ProbeRepository(ctx, dir)
	if err != nil || probe.Absent {
		return ToplevelInfo{}
	}
	return readToplevelInfo(ctx, dir)
}

func repoRootFromWorktreePaths(paths WorktreePaths) string {
	if paths.CommonDir == "" {
		return paths.TopLevel
	}
	if filepath.Base(paths.CommonDir) == ".git" {
		parent := filepath.Dir(paths.CommonDir)
		if !pathutil.SamePath(paths.GitDir, paths.CommonDir) || pathutil.SamePath(parent, paths.TopLevel) {
			return parent
		}
	}
	return paths.CommonDir
}

func resolveRepoRoot(ctx context.Context, paths WorktreePaths) string {
	if paths.CommonDir == "" {
		return paths.TopLevel
	}
	// Fast path: standard .git layout avoids spawning `git worktree list` on
	// the BatchGetGitStatus hot path.
	if filepath.Base(paths.CommonDir) == ".git" {
		parent := filepath.Dir(paths.CommonDir)
		if !pathutil.SamePath(paths.GitDir, paths.CommonDir) || pathutil.SamePath(parent, paths.TopLevel) {
			return parent
		}
	}
	entries, err := (Repository{GitDir: paths.CommonDir}).Worktrees(ctx)
	if err != nil {
		return repoRootFromWorktreePaths(paths)
	}
	mainRoot, err := VerifiedMainWorktreeRoot(ctx, paths, entries, func(ctx context.Context, candidate string) (WorktreePaths, bool, error) {
		probe, err := ProbeRepository(ctx, candidate)
		if err != nil {
			return WorktreePaths{}, false, err
		}
		if probe.Absent {
			return WorktreePaths{}, false, nil
		}
		verified, err := QueryWorktreePaths(ctx, candidate)
		if err != nil {
			return WorktreePaths{}, false, err
		}
		return verified, true, nil
	})
	if err == nil && mainRoot != "" {
		return mainRoot
	}
	return paths.CommonDir
}

func readToplevelInfo(ctx context.Context, dir string) ToplevelInfo {
	paths, err := QueryWorktreePaths(ctx, dir)
	if err != nil {
		return ToplevelInfo{}
	}
	return ToplevelInfo{
		Toplevel:   paths.TopLevel,
		RepoRoot:   resolveRepoRoot(ctx, paths),
		IsWorktree: !pathutil.SamePath(paths.GitDir, paths.CommonDir),
	}
}

// WorktreePaths separates checkout and administrative paths.
type WorktreePaths struct{ TopLevel, GitDir, CommonDir string }

// WorktreePathsAndHead pairs a checkout's administrative paths with HEAD
// metadata when a single rev-parse resolved both.
type WorktreePathsAndHead struct {
	WorktreePaths
	HeadSHA      string
	HeadRef      string
	HeadResolved bool
	HeadUnborn   bool
}

func queryGitPath(ctx context.Context, dir, option string) (string, error) {
	output, err := Output(ctx, dir, "rev-parse", "--path-format=absolute", option)
	if err != nil {
		return "", err
	}
	return parseReportedGitPath(output, option)
}

func parseReportedGitPath(output, option string) (string, error) {
	path, framed := strings.CutSuffix(output, "\n")
	if !framed || path == "" || !filepath.IsAbs(path) {
		return "", fmt.Errorf("git %s returned an invalid path response", option)
	}
	return pathutil.Canonicalize(path), nil
}

// parseReportedGitPaths splits a combined `rev-parse --path-format=absolute`
// response into count canonicalized absolute paths. Because each requested flag
// produces at least one line, receiving exactly count lines proves none of the
// paths contained an embedded newline; any other line count signals a newline
// path or unexpected framing so the caller falls back to separate queries.
func parseReportedGitPaths(output string, count int) ([]string, bool) {
	body, framed := strings.CutSuffix(output, "\n")
	if !framed {
		return nil, false
	}
	lines := strings.Split(body, "\n")
	if len(lines) != count {
		return nil, false
	}
	paths := make([]string, count)
	for i, line := range lines {
		if line == "" || !filepath.IsAbs(line) {
			return nil, false
		}
		paths[i] = pathutil.Canonicalize(line)
	}
	return paths, true
}

// QueryToplevel removes one framing LF, then canonicalizes the complete path.
func QueryToplevel(ctx context.Context, dir string) (string, error) {
	return queryGitPath(ctx, dir, "--show-toplevel")
}

// QueryCommonGitDir resolves the common Git directory from a checkout or bare repository.
func QueryCommonGitDir(ctx context.Context, dir string) (string, error) {
	const option = "--git-common-dir"
	commonDir, err := queryGitPath(ctx, dir, option)
	if err == nil || ctx.Err() != nil || !filepath.IsAbs(dir) {
		return commonDir, err
	}
	// Avoid spawning a fallback git subprocess on plain non-git directories.
	if _, statErr := os.Stat(filepath.Join(dir, "HEAD")); statErr != nil {
		return "", err
	}
	// Git refuses implicit discovery of a bare repository. Check the exact
	// supplied directory with --git-dir and keep the policy enabled.
	repository := Repository{GitDir: dir}
	output, bareErr := repository.Output(ctx, "rev-parse", "--is-bare-repository", "--path-format=absolute", option)
	if bareErr != nil {
		return "", err
	}
	reportedPath, isBare := strings.CutPrefix(output, "true\n")
	if !isBare {
		return "", err
	}
	return parseReportedGitPath(reportedPath, option)
}

// QueryWorktreePaths resolves toplevel, git-dir, and common-dir in a single
// rev-parse when none of the paths contain a newline, falling back to separate
// output streams so unrestricted Unix paths with embedded newlines stay unambiguous.
func QueryWorktreePaths(ctx context.Context, dir string) (WorktreePaths, error) {
	output, err := Output(ctx, dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--absolute-git-dir", "--git-common-dir")
	if err != nil {
		return WorktreePaths{}, err
	}
	if paths, ok := parseReportedGitPaths(output, 3); ok {
		return WorktreePaths{
			TopLevel:  paths[0],
			GitDir:    paths[1],
			CommonDir: paths[2],
		}, nil
	}
	topLevel, err := QueryToplevel(ctx, dir)
	if err != nil {
		return WorktreePaths{}, err
	}
	return queryWorktreePathsIndividually(ctx, dir, topLevel)
}

// missingHeadDiagnostic is Git's exact stderr when HEAD is unborn and no
// revision resolves it. Only this diagnostic allows unborn-HEAD fallback.
const missingHeadDiagnostic = "fatal: ambiguous argument 'HEAD': unknown revision or path not in the working tree.\nUse '--' to separate paths from revisions, like this:\n'git <command> [<revision>...] -- [<file>...]'\n"

// QueryWorktreePathsAndHead resolves toplevel, git-dir, common-dir, HEAD SHA,
// and HEAD symbolic full name in a single rev-parse call when none of the
// paths contain a newline. When a path holds a newline or framing is
// unexpected, it falls back to QueryWorktreePaths and leaves HeadResolved
// false so the caller queries HEAD separately.
func QueryWorktreePathsAndHead(ctx context.Context, dir string) (WorktreePathsAndHead, error) {
	output, diagnostic, err := Capture(ctx, dir,
		"rev-parse", "--path-format=absolute",
		"--show-toplevel", "--absolute-git-dir", "--git-common-dir",
		"HEAD", "--symbolic-full-name", "HEAD",
	)
	if err == nil {
		if result, ok := parseReportedGitPathsAndHead(string(output)); ok {
			return result, nil
		}
		paths, pathErr := QueryWorktreePaths(ctx, dir)
		if pathErr != nil {
			return WorktreePathsAndHead{}, pathErr
		}
		return WorktreePathsAndHead{WorktreePaths: paths}, nil
	}
	if ctx.Err() != nil {
		return WorktreePathsAndHead{}, err
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 128 && string(diagnostic) == missingHeadDiagnostic {
		if paths, ok := parseUnbornPathsOutput(string(output)); ok {
			return WorktreePathsAndHead{WorktreePaths: paths, HeadUnborn: true}, nil
		}
		paths, pathErr := QueryWorktreePaths(ctx, dir)
		if pathErr != nil {
			return WorktreePathsAndHead{}, pathErr
		}
		return WorktreePathsAndHead{WorktreePaths: paths, HeadUnborn: true}, nil
	}
	return WorktreePathsAndHead{}, err
}

func parseReportedGitPathsAndHead(output string) (WorktreePathsAndHead, bool) {
	body, framed := strings.CutSuffix(output, "\n")
	if !framed {
		return WorktreePathsAndHead{}, false
	}
	lines := strings.Split(body, "\n")
	if len(lines) != 5 || !isGitObjectID(lines[3]) || !isSymbolicFullNameResult(lines[4]) {
		return WorktreePathsAndHead{}, false
	}
	paths, ok := parseReportedGitPaths(strings.Join(lines[:3], "\n")+"\n", 3)
	if !ok {
		return WorktreePathsAndHead{}, false
	}
	return WorktreePathsAndHead{
		TopLevel:     paths[0],
		GitDir:       paths[1],
		CommonDir:    paths[2],
		HeadSHA:      lines[3],
		HeadRef:      lines[4],
		HeadResolved: true,
	}, true
}

func parseUnbornPathsOutput(output string) (WorktreePaths, bool) {
	body, framed := strings.CutSuffix(output, "\n")
	if !framed {
		return WorktreePaths{}, false
	}
	lines := strings.Split(body, "\n")
	if len(lines) != 4 || lines[3] != "HEAD" {
		return WorktreePaths{}, false
	}
	paths, ok := parseReportedGitPaths(strings.Join(lines[:3], "\n")+"\n", 3)
	if !ok {
		return WorktreePaths{}, false
	}
	return WorktreePaths{
		TopLevel:  paths[0],
		GitDir:    paths[1],
		CommonDir: paths[2],
	}, true
}

func isGitObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func isSymbolicFullNameResult(s string) bool {
	return s == "HEAD" || strings.HasPrefix(s, "refs/")
}

// QueryWorktreePathsFromTopLevel reads administrative paths after Git has
// resolved the checkout's top level.
func QueryWorktreePathsFromTopLevel(ctx context.Context, dir, topLevel string) (WorktreePaths, error) {
	output, err := Output(ctx, dir, "rev-parse", "--path-format=absolute", "--absolute-git-dir", "--git-common-dir")
	if err != nil {
		return WorktreePaths{}, err
	}
	if paths, ok := parseReportedGitPaths(output, 2); ok {
		return WorktreePaths{
			TopLevel:  topLevel,
			GitDir:    paths[0],
			CommonDir: paths[1],
		}, nil
	}
	return queryWorktreePathsIndividually(ctx, dir, topLevel)
}

func queryWorktreePathsIndividually(ctx context.Context, dir, topLevel string) (WorktreePaths, error) {
	paths := WorktreePaths{TopLevel: topLevel}
	var err error
	paths.GitDir, err = queryGitPath(ctx, dir, "--absolute-git-dir")
	if err != nil {
		return WorktreePaths{}, err
	}
	paths.CommonDir, err = QueryCommonGitDir(ctx, dir)
	if err != nil {
		return WorktreePaths{}, err
	}
	return paths, nil
}

// HasRefs probes each of the given fully-qualified refs in a single
// `git show-ref` invocation and returns a map keyed by the input ref
// strings with `true` values for refs that exist. A non-nil error is
// returned only when git itself fails to run; a `show-ref` exit code of
// 1 (no requested ref exists) yields a non-nil empty map.
func HasRefs(ctx context.Context, dir string, refs ...string) (map[string]bool, error) {
	found := make(map[string]bool, len(refs))
	if len(refs) == 0 {
		return found, nil
	}
	args := append([]string{"show-ref"}, refs...)
	out, runErr := Output(ctx, dir, args...)
	if runErr != nil {
		// `git show-ref` exits 1 when none of the requested refs exist;
		// that's a successful "not found" probe, not a git failure.
		var commandError *CommandError
		var exitErr *exec.ExitError
		if errors.As(runErr, &commandError) && commandError.CleanupError == nil {
			_ = errors.As(commandError.RunError, &exitErr)
		}
		if exitErr != nil && exitErr.ExitCode() == 1 && len(exitErr.Stderr) == 0 {
			return found, nil
		}
		return nil, runErr
	}
	for line := range strings.SplitSeq(out, "\n") {
		// show-ref uses a single ASCII space. Git ref names can contain
		// non-ASCII whitespace.
		if _, ref, ok := strings.Cut(line, " "); ok {
			found[strings.TrimSuffix(ref, "\r")] = true
		}
	}
	return found, nil
}

// LookupRef probes whether `name` resolves as a local branch
// (`refs/heads/<name>`) and/or as a remote-tracking ref
// (`refs/remotes/<name>`) in a single `git show-ref` invocation.
// Returns (false, false, nil) when neither ref exists; only returns a
// non-nil error if git itself fails to run.
//
// Used by the worktree validators to halve the subprocess count
// compared to firing two separate `git rev-parse --verify` probes.
func LookupRef(ctx context.Context, dir, name string) (local, remote bool, err error) {
	headRef := "refs/heads/" + name
	remoteRef := "refs/remotes/" + name
	found, err := HasRefs(ctx, dir, headRef, remoteRef)
	if err != nil {
		return false, false, err
	}
	return found[headRef], found[remoteRef], nil
}

// ErrInvalidArgument is the umbrella sentinel callers wrap their input-
// validation errors with so RPC handlers can route them to a single
// "invalid argument" response category via errors.Is. BranchNameError
// chains to it through Unwrap.
var ErrInvalidArgument = errors.New("invalid argument")

// BranchNameError is the typed error returned by ValidateBranchName for
// every check-ref-format violation. Unwrap chains to ErrInvalidArgument
// so callers that only need the routing decision can use errors.Is;
// callers that need the Reason string can still use
// errors.As(err, &gitutil.BranchNameError{}).
type BranchNameError struct {
	Reason string
}

func (e *BranchNameError) Error() string {
	return "invalid branch name: " + e.Reason
}

func (e *BranchNameError) Unwrap() error {
	return ErrInvalidArgument
}

// IsBranchNameError reports whether err (or any wrapped error in its chain)
// is a *BranchNameError.
func IsBranchNameError(err error) bool {
	var target *BranchNameError
	return errors.As(err, &target)
}

func branchNameErrorf(format string, args ...any) *BranchNameError {
	return &BranchNameError{Reason: fmt.Sprintf(format, args...)}
}

// BranchNameByteLimit is the maximum size of a git branch name, in UTF-8
// bytes. The browser copy states the same number and counts the same unit.
const BranchNameByteLimit = contracts.BranchByteLimit

// TrimRefPadding removes ASCII padding, which Git forbids in ref names.
// Unicode whitespace can distinguish two refs and must survive unchanged.
func TrimRefPadding(ref string) string {
	return strings.Trim(ref, " \t\n\v\f\r")
}

// ValidateBranchName validates a git branch name according to
// git-check-ref-format rules.
//
// The browser copy is `validateBranchName` in `frontend/src/lib/validate.ts`,
// and the two must refuse the same names: the panel offers a branch that this
// function then refuses, or the reverse, and the user reads two answers for
// one name. Both count UTF-8 BYTES, because `len` counts bytes and a
// character count would let an 86-character CJK name past the panel and into
// a refusal here.
//
// The set holds what GIT itself refuses, plus exactly ONE deliberate extra: a
// leading `-`, because the name reaches git as a positional argument and git's
// option parser would read it as a flag. Every other divergence is a defect --
// refusing more than git makes an EXISTING branch that `for-each-ref` lists
// impossible to act on, and refusing less pushes the error down into git, where
// the user gets a raw message instead of a validation one. A branch name never
// reaches a shell: `NewGitCmd` builds an `exec.CommandContext(ctx, "git", args...)`
// argv with no interpreter between, so there is no syntax for a character to
// escape into. Refusing more than git does makes an EXISTING branch unusable --
// `listGitBranches` reads every ref straight from `for-each-ref`, so a repository
// that already holds `release-100%` or `env-$STAGE` offers it in the picker and
// then refuses every checkout, push and delete of it, with no way to act on that
// branch from inside LeapMux at all. This is the rule `util/validate/name.go`
// states for titles, applied here: a guard belongs at the emitter, and a
// character ban only removes the user's text.
func ValidateBranchName(name string) error {
	if name == "" {
		return branchNameErrorf("must not be empty")
	}
	if len(name) > BranchNameByteLimit {
		return branchNameErrorf("must be at most %d bytes", BranchNameByteLimit)
	}
	for _, r := range name {
		// git refuses the ASCII controls and DEL. The C1 block U+0080-U+009F is
		// NOT a git rule -- `unicode.IsControl` reports the whole Cc category,
		// which made this refuse names git creates and `for-each-ref` lists.
		// Both the control ranges and the refused printable set come from
		// contracts/validate.json (the browser's validateBranchName reads the
		// same tables); `]` is absent on purpose: git forbids `[` and not `]`.
		if unicode.Is(contracts.BranchRefusedControl, r) || slices.Contains(contracts.BranchForbiddenASCII, r) {
			if unicode.Is(contracts.BranchRefusedControl, r) {
				return branchNameErrorf("must not contain control characters")
			}
			return branchNameErrorf("must not contain '%c'", r)
		}
	}
	// `@` alone is the one refname git refuses; a LEADING `@` is legal.
	if name == "@" {
		return branchNameErrorf("must not be the single character '@'")
	}
	// The leading `-` is the one refusal that goes BEYOND git, and it is
	// deliberate: `DeleteBranch` and `checkoutBranchInDir` hand the name to git
	// as a positional argument, and git's own option parser reads a leading `-`
	// as a flag. `service/git.go` documents the same hazard for a fetched
	// `refs/heads/--help`.
	if name[0] == '/' || name[0] == '.' || name[0] == '-' {
		return branchNameErrorf("must not start with '%c'", name[0])
	}
	if strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") {
		return branchNameErrorf("must not end with / or .")
	}
	// git refuses `.lock` on EVERY slash-separated component, not on the last
	// one alone: `a.lock/b` is not a valid ref.
	for comp := range strings.SplitSeq(name, "/") {
		if strings.HasSuffix(comp, ".lock") {
			return branchNameErrorf("must not have a path component that ends with .lock")
		}
	}
	// `@{` is git's reflog syntax and is refused anywhere in a ref name.
	if strings.Contains(name, "@{") {
		return branchNameErrorf("must not contain '@{'")
	}
	if strings.Contains(name, "..") {
		return branchNameErrorf("must not contain '..'")
	}
	if strings.Contains(name, "//") {
		return branchNameErrorf("must not contain '//'")
	}
	if strings.Contains(name, "/.") {
		return branchNameErrorf("must not contain '/.'")
	}
	return nil
}

// IsBranchInUse checks if a branch is currently checked out by any worktree
// (including the main working copy). Uses `git worktree list --porcelain`.
func IsBranchInUse(ctx context.Context, dir, branchName string) (bool, error) {
	if err := ValidateBranchName(branchName); err != nil {
		return false, err
	}
	paths, err := QueryWorktreePaths(ctx, dir)
	if err != nil {
		return false, err
	}
	return (Repository{GitDir: paths.CommonDir}).IsBranchInUse(ctx, branchName)
}

// DeleteBranch force-deletes a local git branch. dir may be any path inside
// the repository; git resolves the repo root itself.
func DeleteBranch(ctx context.Context, dir, branchName string) error {
	if err := ValidateBranchName(branchName); err != nil {
		return err
	}
	cmd := NewGitCmd(ctx, "-C", dir, "branch", "-D", branchName)
	return deleteBranchCommand(ctx, cmd, branchName)
}

func deleteBranchCommand(ctx context.Context, cmd *exec.Cmd, branchName string) error {
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	runErr, cleanupErr := runGitCommand(cmd)
	if ctxErr := ctx.Err(); ctxErr != nil {
		runErr = errors.Join(ctxErr, runErr)
	}
	if runErr != nil || cleanupErr != nil {
		return fmt.Errorf("git branch -D %s: %s: %w", branchName, strings.TrimSpace(output.String()), &CommandError{RunError: runErr, CleanupError: cleanupErr})
	}
	return nil
}

// ParseLines splits Git output by newlines, trimming ASCII padding and
// dropping empty lines. Use for newline-terminated `for-each-ref` /
// `branch --list` / similar text output.
func ParseLines(output string) []string {
	lines := strings.Split(output, "\n")
	var result []string
	for _, l := range lines {
		l = TrimRefPadding(l)
		if l != "" {
			result = append(result, l)
		}
	}
	return result
}

// SplitNUL splits NUL-delimited (`-z`) git output into records, discarding
// the trailing empty element git emits after the final NUL.
func SplitNUL(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	parts := strings.Split(string(data), "\x00")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

// NewReviewedGitCmd builds a command for an isolated reviewed push. Its process
// environment excludes Git overrides, trace settings and routing overrides, and
// its working directory is pinned to configHome so commands with --git-dir do
// not inherit a deleted worker process CWD.
func NewReviewedGitCmd(ctx context.Context, configHome string, args ...string) *exec.Cmd {
	cmd := NewGitCmd(ctx, args...)
	cmd.Dir = configHome
	env := append([]string(nil), gitEnvPins...)
	for _, name := range []string{"PATH", "SYSTEMROOT", "WINDIR", "TMPDIR", "TMP", "TEMP"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	env = append(env,
		"HOME="+configHome, "USERPROFILE="+configHome, "XDG_CONFIG_HOME="+configHome,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_ALLOW_PROTOCOL=https",
	)
	cmd.Env = env
	return cmd
}
