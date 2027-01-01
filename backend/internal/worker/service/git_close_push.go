package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/execfile"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
)

type reviewedPushSelection struct {
	owner      userid.UserID
	workingDir string
	commonDir  string
	gitDir     string
	isWorktree bool
	checkout   string
	guards     *directoryGuards
	sourceRef  string
	commit     string
	remote     string
	destRef    string
}

type reviewedPushSelections struct {
	reviewedGitSelections[reviewedPushSelection]
}

func (s *reviewedPushSelections) read(selectionID string, owner userid.UserID, dir string, now time.Time, consume bool) (reviewedPushSelection, error) {
	selection, ok := s.reviewedGitSelections.read(selectionID, owner, dir, now, consume)
	if !ok {
		return reviewedPushSelection{}, errors.New("review the commit and destination again before pushing")
	}
	return selection, nil
}

func (selection reviewedPushSelection) releaseReview() { selection.guards.close() }

func (selection reviewedPushSelection) consumeReview() error {
	return selection.guards.verifyAndClose()
}

func (selection reviewedPushSelection) reviewOwner() userid.UserID { return selection.owner }

// matchesReviewPath accepts only the exact working directory string that the
// review bound. The push authorizes the tab that asked for it, byte for byte.
func (selection reviewedPushSelection) matchesReviewPath(dir string) bool {
	return dir == selection.workingDir
}

// prepareRequestedPush prepares the push that the user opened in a close
// review. It refuses a checkout that changed after that review.
func (svc *Service) prepareRequestedPush(ctx context.Context, owner userid.UserID, request *leapmuxv1.PrepareReviewedPushRequest) (*leapmuxv1.TabCloseReviewedPush, error) {
	workingDir := request.GetWorkingDir()
	allowed, err := svc.userOwnsLiveTabInDir(ctx, owner, workingDir)
	if err != nil || !allowed {
		return nil, errors.New("a live tab in the exact working directory is required to push")
	}
	info, err := queryGitPathInfo(ctx, workingDir)
	if err != nil {
		return nil, errors.New("the Worker could not read the checkout. Review it again")
	}
	if info.TopLevel != request.GetCheckoutPath() || info.BranchName != request.GetBranchName() || info.HeadSHA != request.GetHeadSha() {
		return nil, errors.New("the checkout changed after the review. Review it again")
	}
	return svc.prepareReviewedPush(ctx, owner, workingDir, info)
}

func (svc *Service) prepareReviewedPush(ctx context.Context, owner userid.UserID, workingDir string, info *gitPathInfo) (*leapmuxv1.TabCloseReviewedPush, error) {
	guards, err := guardDirectories(info.TopLevel, info.GitDir, info.CommonDir)
	if err != nil {
		return nil, err
	}
	defer func() { guards.close() }()
	actual, err := queryGitPathInfo(ctx, workingDir)
	if err != nil || actual.TopLevel != info.TopLevel || actual.GitDir != info.GitDir || actual.IsWorktree != info.IsWorktree ||
		actual.CommonDir != info.CommonDir || actual.BranchName != info.BranchName || actual.HeadSHA != info.HeadSHA {
		return nil, errors.New("the live tab no longer uses the reviewed checkout")
	}
	selection, err := svc.reviewPushTarget(ctx, owner, workingDir, actual)
	if err != nil {
		return nil, err
	}
	selection.guards = guards
	if err := guards.verify(); err != nil {
		return nil, err
	}
	runPath, _, _, alreadyPublished, err := svc.prepareVerifiedPushTransport(ctx, selection)
	if runPath != "" {
		defer func() { _ = os.RemoveAll(runPath) }()
	}
	if err != nil {
		return nil, err
	}
	if alreadyPublished {
		return nil, errors.New("the reviewed commit is already at the destination")
	}
	endpoint, err := url.Parse(selection.remote)
	if err != nil {
		return nil, errors.New("the Worker could not verify the destination label")
	}
	now := svc.Clock.Now()
	if err := guards.verify(); err != nil {
		return nil, err
	}
	token := svc.reviewedPushSelections.put(selection, now)
	guards = nil
	if token == "" {
		return nil, errors.New("review the commit and destination again before pushing")
	}
	return &leapmuxv1.TabCloseReviewedPush{
		SelectionId: token, WorkingDir: workingDir, SourceRef: selection.sourceRef,
		SourceCommit: selection.commit, DestinationRef: selection.destRef, DestinationLabel: "origin (" + endpoint.Host + ")",
	}, nil
}

// reviewedPushRoutingPattern selects the Git configuration that can send a push
// through a proxy or another trust setup, at every configuration scope.
const reviewedPushRoutingPattern = `^(http\.|remote\.origin\.proxy)`

// reviewedPushTLSKeys are the only routing keys that a reviewed push accepts.
// They choose how Git verifies TLS, not where it sends traffic, and Git for
// Windows writes both into its system configuration by default. The isolated
// push reads no system or user configuration and verifies TLS against the
// default trust, so a custom CA here makes the push fail closed instead of
// reaching another destination. Git reports configuration names in lowercase.
var reviewedPushTLSKeys = map[string]bool{"http.sslbackend": true, "http.sslcainfo": true}

// hasNonstandardPushRouting reports whether routing holds a key other than the
// accepted TLS keys. The isolated push would not honor such a key, so a
// reviewed push must not start.
func hasNonstandardPushRouting(routing map[string]string) bool {
	for key := range routing {
		if !reviewedPushTLSKeys[key] {
			return true
		}
	}
	return false
}

func (svc *Service) reviewPushTarget(ctx context.Context, owner userid.UserID, workingDir string, info *gitPathInfo) (reviewedPushSelection, error) {
	if owner.IsZero() || info.BranchName == "" || info.HeadSHA == "" {
		return reviewedPushSelection{}, errors.New("reviewed push requires an attached local branch")
	}
	if info.IsWorktree {
		if _, err := verifiedWorktreePaths(info); err != nil {
			return reviewedPushSelection{}, err
		}
	}
	if err := reviewedPushHookAbsent(ctx, info.TopLevel); err != nil {
		return reviewedPushSelection{}, err
	}
	routing, err := readGitConfigRegexp(ctx, info.TopLevel, reviewedPushRoutingPattern)
	if err != nil || hasNonstandardPushRouting(routing) {
		return reviewedPushSelection{}, errors.New("reviewed push requires standard HTTPS routing and trust")
	}
	remote, err := directOriginPushURL(ctx, info.TopLevel)
	if err != nil {
		return reviewedPushSelection{}, err
	}
	destination, err := reviewedOriginDestination(ctx, info)
	if err != nil {
		return reviewedPushSelection{}, err
	}
	return reviewedPushSelection{
		owner: owner, workingDir: workingDir, commonDir: info.CommonDir, gitDir: info.GitDir, isWorktree: info.IsWorktree,
		checkout: info.TopLevel, sourceRef: "refs/heads/" + info.BranchName,
		commit: info.HeadSHA, remote: remote, destRef: destination,
	}, nil
}

// Git's push atom reports the first applicable mapping. Verify the full
// configured set before accepting the destination reported by Git.
func reviewedOriginDestination(ctx context.Context, info *gitPathInfo) (string, error) {
	refusal := errors.New("the Worker could not resolve a single destination branch")
	config, err := readGitConfigValues(ctx, info.TopLevel, `^remote\.origin\.push$`)
	if err != nil {
		return "", refusal
	}
	source := "refs/heads/" + info.BranchName
	nativeDestination := inspectGitPublication(ctx, info.TopLevel, info.BranchName).GetDestinationRef()
	if !strings.HasPrefix(nativeDestination, "refs/heads/") ||
		gitutil.Run(ctx, info.TopLevel, "check-ref-format", nativeDestination) != nil {
		return "", refusal
	}
	for _, mapping := range config["remote.origin.push"] {
		from, to, _ := strings.Cut(strings.TrimPrefix(mapping, "+"), ":")
		if from == "" {
			// The matching-branches refspec maps each branch to its own ref.
			if to == "" && nativeDestination != source {
				return "", refusal
			}
			continue
		}
		if !strings.HasPrefix(from, "refs/") {
			resolved, err := gitutil.Output(ctx, info.TopLevel, "rev-parse", "--symbolic-full-name", "--verify", "--end-of-options", from)
			if err != nil || strings.TrimSpace(resolved) == "" {
				return "", refusal
			}
			from = strings.TrimSpace(resolved)
		}
		wildcard, match := matchFetchSource(source, from)
		if !match {
			continue
		}
		if to == "" {
			to = source
		}
		if strings.Replace(to, "*", wildcard, 1) != nativeDestination {
			return "", refusal
		}
	}
	return nativeDestination, nil
}

func reviewedPushHookAbsent(ctx context.Context, checkout string) error {
	path, err := gitutil.Output(ctx, checkout, "rev-parse", "--path-format=absolute", "--git-path", "hooks/pre-push")
	path = strings.TrimSpace(path)
	if err != nil || !filepath.IsAbs(path) {
		return errors.New("the Worker could not verify the pre-push hook")
	}
	hook, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("the Worker could not verify the pre-push hook")
	}
	if !hook.Mode().IsRegular() || hook.Mode().Perm()&0o111 != 0 || runtime.GOOS == "windows" {
		return errors.New("this repository uses a pre-push hook. Use its normal Push action")
	}
	return nil
}

func directOriginPushURL(ctx context.Context, checkout string) (string, error) {
	endpoints, err := gitutil.Output(ctx, checkout, "remote", "get-url", "--push", "--all", "origin")
	endpoints = strings.TrimSuffix(strings.TrimSuffix(endpoints, "\n"), "\r")
	if err != nil || strings.ContainsAny(endpoints, "\r\n") {
		return "", errors.New("reviewed push requires a single origin push URL")
	}
	endpoint, err := url.Parse(endpoints)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.Path == "" ||
		endpoint.User != nil || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" ||
		endpoint.Opaque != "" {
		return "", errors.New("reviewed push requires a direct HTTPS remote URL without embedded credentials")
	}
	return endpoints, nil
}

func (svc *Service) pushReviewedCommit(ctx context.Context, caller channel.Caller, request *leapmuxv1.PushBranchRequest) *leapmuxv1.PushBranchResponse {
	const confirmed = leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_CONFIRMED
	const refused = leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED
	const unknown = leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_UNKNOWN
	result := func(status leapmuxv1.ReviewedPushOutcome, hint string) *leapmuxv1.PushBranchResponse {
		return &leapmuxv1.PushBranchResponse{ReviewedOutcome: status, ReviewedErrorHint: hint}
	}
	selection, err := svc.reviewedPushSelections.read(request.GetReviewedPushSelectionId(), caller.UserID, request.GetWorkingDir(), svc.Clock.Now(), false)
	if err != nil {
		return result(refused, err.Error())
	}
	var runPath string
	var args []string
	var credentialEnv []string
	var alreadyPublished bool
	err = svc.withGitIndexLock(selection.commonDir, func() error {
		allowed, err := svc.userOwnsLiveTabInDir(ctx, caller.UserID, selection.workingDir)
		if err != nil || !allowed {
			return errors.New("a live tab in the exact working directory is required to push")
		}
		info, err := queryGitPathInfo(ctx, selection.workingDir)
		if err != nil {
			return errors.New("review the checkout again before pushing")
		}
		current, err := svc.reviewPushTarget(ctx, caller.UserID, selection.workingDir, info)
		if err != nil {
			return err
		}
		if current.commonDir != selection.commonDir || current.checkout != selection.checkout || current.gitDir != selection.gitDir || current.isWorktree != selection.isWorktree || selection.guards.verify() != nil ||
			current.sourceRef != selection.sourceRef || current.commit != selection.commit ||
			current.remote != selection.remote || current.destRef != selection.destRef {
			return errors.New("the checkout, commit, or push destination changed. Review it again")
		}
		runPath, args, err = svc.prepareReviewedPushTransport(ctx, selection)
		return err
	})
	if runPath != "" {
		defer func() { _ = os.RemoveAll(runPath) }()
	}
	if err != nil {
		return result(refused, err.Error())
	}
	// Run credential lookup and remote dry-run outside withGitIndexLock so a
	// slow network round-trip does not block git operations across the repo.
	credentialEnv, alreadyPublished, err = svc.verifyPreparedPushTransport(ctx, runPath, args, selection)
	if err != nil {
		return result(refused, err.Error())
	}
	if err := selection.guards.verify(); err != nil {
		return result(refused, err.Error())
	}
	if _, err := svc.reviewedPushSelections.read(request.GetReviewedPushSelectionId(), caller.UserID, request.GetWorkingDir(), svc.Clock.Now(), true); err != nil {
		return result(refused, err.Error())
	}
	if alreadyPublished {
		return result(confirmed, "")
	}
	if svc.beforeReviewedPushLaunch != nil {
		svc.beforeReviewedPushLaunch()
	}
	command := gitutil.NewReviewedGitCmd(ctx, runPath, args...)
	command.Env = append(command.Env, credentialEnv...)
	out, _, runErr := gitutil.CaptureReviewed(command)
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) < 3 {
			continue
		}
		_, destination, ok := strings.Cut(fields[1], ":")
		if !ok || destination != selection.destRef {
			continue
		}
		if runErr == nil && (fields[0] == " " || fields[0] == "*" || fields[0] == "=") {
			if svc.GitRepos != nil {
				svc.GitRepos.TriggerRefresh(selection.workingDir)
			}
			return result(confirmed, "")
		}
		if fields[0] == "!" && strings.HasPrefix(fields[2], "[remote rejected]") {
			return result(refused, "The remote refused the reviewed update")
		}
	}
	return result(unknown, "The Worker could not confirm the remote update. Review the branch before retrying")
}

// A dry run asks the actual receive-pack endpoint to verify transport,
// trust and credentials without updating the destination ref.
func (svc *Service) prepareVerifiedPushTransport(ctx context.Context, selection reviewedPushSelection) (string, []string, []string, bool, error) {
	path, args, err := svc.prepareReviewedPushTransport(ctx, selection)
	if err != nil {
		return path, nil, nil, false, err
	}
	credentials, alreadyPublished, err := svc.verifyPreparedPushTransport(ctx, path, args, selection)
	if err != nil {
		return path, nil, nil, false, err
	}
	return path, args, credentials, alreadyPublished, nil
}

func (svc *Service) verifyPreparedPushTransport(ctx context.Context, path string, args []string, selection reviewedPushSelection) ([]string, bool, error) {
	credentials, credentialErr := svc.prepareReviewedAskPass(ctx, path, selection)
	probeArgs := make([]string, 0, len(args)+1)
	probeArgs = append(probeArgs, args[:len(args)-2]...)
	probeArgs = append(probeArgs, "--dry-run")
	probeArgs = append(probeArgs, args[len(args)-2:]...)
	probe := gitutil.NewReviewedGitCmd(ctx, path, probeArgs...)
	probe.Env = append(probe.Env, credentials...)
	out, _, err := gitutil.CaptureReviewed(probe)
	if err != nil {
		// The caller sees only a general reason. Log the errors, but never the
		// output of Git, because it can hold credentials.
		slog.WarnContext(ctx, "reviewed push verification failed", "credential_error", credentialErr, "error", err)
		if credentialErr != nil {
			return nil, false, errors.New("the Worker could not authenticate to the reviewed HTTPS destination")
		}
		return nil, false, errors.New("the Worker could not verify Push access to the reviewed HTTPS destination")
	}
	return credentials, reviewedPushAlreadyPublished(out, selection.destRef), nil
}

func reviewedPushAlreadyPublished(output []byte, destinationRef string) bool {
	for line := range strings.SplitSeq(string(output), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) < 2 || fields[0] != "=" {
			continue
		}
		_, destination, ok := strings.Cut(fields[1], ":")
		if ok && destination == destinationRef {
			return true
		}
	}
	return false
}

func (svc *Service) prepareReviewedPushTransport(ctx context.Context, selection reviewedPushSelection) (string, []string, error) {
	parentDir := ""
	if svc.DataDir != "" {
		parentDir = accountpaths.RuntimeDirForDataDir(svc.DataDir)
		if err := atomicfile.MkdirAllPrivate(parentDir); err != nil {
			return "", nil, errors.New("the Worker could not prepare an isolated Git directory")
		}
	}
	repoDir, err := os.MkdirTemp(parentDir, "reviewed-push-")
	if err != nil {
		return "", nil, errors.New("the Worker could not prepare an isolated Git directory")
	}
	objectFormat, err := gitutil.Output(ctx, selection.checkout, "rev-parse", "--show-object-format")
	objectFormat = strings.TrimSpace(objectFormat)
	if err != nil || (objectFormat != "sha1" && objectFormat != "sha256") {
		return repoDir, nil, errors.New("the repository uses an unsupported object format")
	}
	gitDir := filepath.Join(repoDir, "git")
	setup := gitutil.NewReviewedGitCmd(ctx, repoDir, "init", "--bare", "--template=", "--object-format="+objectFormat, gitDir)
	if _, _, err := gitutil.CaptureReviewed(setup); err != nil {
		return repoDir, nil, errors.New("the Worker could not initialize the temporary repository")
	}
	objectPath := filepath.Join(selection.commonDir, "objects")
	if strings.ContainsAny(objectPath, "\r\n") {
		return repoDir, nil, errors.New("the repository object directory cannot be used as a Git alternate")
	}
	if err := os.WriteFile(filepath.Join(gitDir, "objects", "info", "alternates"), []byte(objectPath+"\n"), 0o600); err != nil {
		return repoDir, nil, errors.New("the Worker could not open the repository's objects in the temporary repository")
	}
	verify := gitutil.NewReviewedGitCmd(ctx, repoDir, "--git-dir="+gitDir, "cat-file", "-e", selection.commit+"^{commit}")
	if _, _, err := gitutil.CaptureReviewed(verify); err != nil {
		return repoDir, nil, errors.New("the Worker could not verify the selected commit in the temporary repository")
	}
	args := []string{"--git-dir=" + gitDir, "-c", "http.sslVerify=true", "-c", "http.followRedirects=false"}
	if svc.reviewedPushCAFile != "" {
		args = append(args, "-c", "http.sslCAInfo="+svc.reviewedPushCAFile, "-c", "http.schannelUseSSLCAInfo=true")
	}
	return repoDir, append(args, "push", "--porcelain", "--no-follow-tags", "--recurse-submodules=no",
		selection.remote, selection.commit+":"+selection.destRef), nil
}

func (svc *Service) prepareReviewedAskPass(ctx context.Context, path string, selection reviewedPushSelection) ([]string, error) {
	remote, err := url.Parse(selection.remote)
	if err != nil {
		return nil, errors.New("the verified HTTPS endpoint is invalid")
	}
	// Git's credential protocol separates host and path. Values containing a
	// line separator cannot be represented without changing the request.
	if strings.ContainsAny(remote.Path, "\r\n") {
		return nil, errors.New("the verified HTTPS path cannot be used with a credential helper")
	}
	lookup := gitutil.NewReviewedGitCmd(ctx, path, "-C", selection.checkout, "-c", "credential.useHttpPath=true", "credential", "fill")
	// This command is only the credential lookup. The push transport uses
	// its isolated configuration and never sees the helper configuration.
	lookup.Env = append(lookup.Env, "HOME="+svc.HomeDir, "USERPROFILE="+svc.HomeDir)
	for _, name := range []string{"APPDATA", "LOCALAPPDATA", "COMSPEC", "PATHEXT"} {
		if value, ok := os.LookupEnv(name); ok {
			lookup.Env = append(lookup.Env, name+"="+value)
		}
	}
	lookup.Env = removeReviewedEnv(lookup.Env, "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM", "XDG_CONFIG_HOME")
	lookup.Stdin = strings.NewReader(fmt.Sprintf("protocol=https\nhost=%s\npath=%s\n\n", remote.Host, strings.TrimPrefix(remote.Path, "/")))
	credentials, _, err := gitutil.CaptureReviewed(lookup)
	if err != nil {
		return nil, fmt.Errorf("the local credential helper could not provide HTTPS credentials: %w", err)
	}
	username, password, err := parseReviewedCredentialOutput(credentials)
	if err != nil {
		return nil, err
	}
	// Only the isolated Git process and its AskPass program receive these values.
	askpass, err := writeReviewedAskPassProgram(path)
	if err != nil {
		return nil, fmt.Errorf("the Worker could not prepare the private AskPass program: %w", err)
	}
	return []string{"GIT_ASKPASS=" + askpass, "LEAPMUX_REVIEWED_GIT_USER=" + username, "LEAPMUX_REVIEWED_GIT_PASSWORD=" + password}, nil
}

func parseReviewedCredentialOutput(credentials []byte) (username, password string, err error) {
	for line := range strings.SplitSeq(string(credentials), "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch key, value, _ := strings.Cut(line, "="); key {
		case "username":
			username = value
		case "password":
			password = value
		}
	}
	if username == "" || password == "" || strings.ContainsAny(username+password, "\r\n\x00") {
		return "", "", errors.New("the local credential helper returned incomplete HTTPS credentials")
	}
	return username, password, nil
}

func writeReviewedAskPassProgram(dir string) (string, error) {
	if runtime.GOOS == "windows" {
		const cmdScript = "@echo off\r\n" +
			"setlocal enabledelayedexpansion\r\n" +
			"set \"prompt=%~1\"\r\n" +
			"if /I \"!prompt:~0,8!\"==\"Username\" (echo(!LEAPMUX_REVIEWED_GIT_USER!& exit /b 0)\r\n" +
			"if /I \"!prompt:~0,8!\"==\"Password\" (echo(!LEAPMUX_REVIEWED_GIT_PASSWORD!& exit /b 0)\r\n" +
			"exit /b 1\r\n"
		askpass := filepath.Join(dir, "askpass.cmd")
		if err := execfile.CreateExclusive(askpass, 0o700, func(w io.Writer) error {
			_, err := io.WriteString(w, cmdScript)
			return err
		}); err != nil {
			return "", err
		}
		return askpass, nil
	}
	const shScript = `#!/bin/sh
case "$1" in
  Username*) printf '%s\n' "$LEAPMUX_REVIEWED_GIT_USER" ;;
  Password*) printf '%s\n' "$LEAPMUX_REVIEWED_GIT_PASSWORD" ;;
  *) exit 1 ;;
esac
`
	askpass := filepath.Join(dir, "askpass.sh")
	if err := execfile.CreateExclusive(askpass, 0o700, func(w io.Writer) error {
		_, err := io.WriteString(w, shScript)
		return err
	}); err != nil {
		return "", err
	}
	return askpass, nil
}

func removeReviewedEnv(env []string, names ...string) []string {
	out := env[:0]
	for _, assignment := range env {
		key, _, _ := strings.Cut(assignment, "=")
		keep := true
		for _, name := range names {
			if strings.EqualFold(key, name) {
				keep = false
				break
			}
		}
		if keep {
			out = append(out, assignment)
		}
	}
	return out
}
