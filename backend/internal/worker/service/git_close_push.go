package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
)

type reviewedPushSelection struct {
	owner      userid.UserID
	workingDir string
	commonDir  string
	commonID   worktreeDirectoryID
	checkout   string
	checkoutID worktreeDirectoryID
	sourceRef  string
	commit     string
	remote     string
	destRef    string
	expiresAt  time.Time
}

type reviewedPushSelections struct {
	mu      sync.Mutex
	entries map[string]reviewedPushSelection
}

func (s *reviewedPushSelections) put(selection reviewedPushSelection, now time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[string]reviewedPushSelection)
	}
	for key, entry := range s.entries {
		if !now.Before(entry.expiresAt) {
			delete(s.entries, key)
		}
	}
	key := id.Generate()
	s.entries[key] = selection
	return key
}

func (s *reviewedPushSelections) read(selectionID string, owner userid.UserID, dir string, now time.Time, consume bool) (reviewedPushSelection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	selection, exists := s.entries[selectionID]
	if !exists || !owner.MatchesUser(selection.owner) || dir != selection.workingDir || !now.Before(selection.expiresAt) {
		return reviewedPushSelection{}, errors.New("review the commit and destination again before pushing")
	}
	if consume {
		delete(s.entries, selectionID)
	}
	return selection, nil
}

func (svc *Service) prepareReviewedPush(ctx context.Context, owner userid.UserID, workingDir string, info *gitPathInfo) (*leapmuxv1.TabCloseReviewedPush, error) {
	actual, err := queryGitPathInfo(ctx, workingDir)
	if err != nil || !pathutil.SamePath(actual.TopLevel, info.TopLevel) ||
		!pathutil.SamePath(actual.CommonDir, info.CommonDir) || actual.BranchName != info.BranchName || actual.HeadSHA != info.HeadSHA {
		return nil, errors.New("the live tab no longer uses the reviewed checkout")
	}
	selection, err := svc.reviewPushTarget(ctx, owner, workingDir, actual)
	if err != nil {
		return nil, err
	}
	runPath, _, _, err := svc.prepareVerifiedPushTransport(ctx, selection)
	if runPath != "" {
		defer func() { _ = os.RemoveAll(runPath) }()
	}
	if err != nil {
		return nil, err
	}
	endpoint, err := url.Parse(selection.remote)
	if err != nil {
		return nil, errors.New("the Worker could not verify the destination label")
	}
	now := svc.Clock.Now()
	selection.expiresAt = now.Add(checkoutSelectionLifetime)
	token := svc.reviewedPushSelections.put(selection, now)
	return &leapmuxv1.TabCloseReviewedPush{
		SelectionId: token, WorkingDir: workingDir, SourceRef: selection.sourceRef,
		SourceCommit: selection.commit, DestinationRef: selection.destRef, DestinationLabel: "origin (" + endpoint.Host + ")",
	}, nil
}

func (svc *Service) reviewPushTarget(ctx context.Context, owner userid.UserID, workingDir string, info *gitPathInfo) (reviewedPushSelection, error) {
	if owner.IsZero() || info.BranchName == "" || info.HeadSHA == "" {
		return reviewedPushSelection{}, errors.New("reviewed push requires an attached local branch")
	}
	if err := reviewedPushHookAbsent(ctx, info.TopLevel); err != nil {
		return reviewedPushSelection{}, err
	}
	routing, err := readGitConfigRegexp(ctx, info.TopLevel, `^(http\.|remote\.origin\.proxy)`)
	if err != nil || len(routing) != 0 {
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
	commonID, err := worktreeDirectoryIdentity(info.CommonDir)
	if err != nil || !commonID.known() {
		return reviewedPushSelection{}, errors.New("the Worker could not verify the repository")
	}
	checkoutID, err := worktreeDirectoryIdentity(info.TopLevel)
	if err != nil || !checkoutID.known() {
		return reviewedPushSelection{}, errors.New("the Worker could not verify the checkout")
	}
	return reviewedPushSelection{
		owner: owner, workingDir: workingDir, commonDir: info.CommonDir, commonID: commonID,
		checkout: info.TopLevel, checkoutID: checkoutID, sourceRef: "refs/heads/" + info.BranchName,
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
		if !pathutil.SamePath(current.commonDir, selection.commonDir) || !pathutil.SamePath(current.checkout, selection.checkout) ||
			!selection.commonID.matches(current.commonID) || !selection.checkoutID.matches(current.checkoutID) ||
			current.sourceRef != selection.sourceRef || current.commit != selection.commit ||
			current.remote != selection.remote || current.destRef != selection.destRef {
			return errors.New("the checkout, commit, or push destination changed. Review it again")
		}
		runPath, args, credentialEnv, err = svc.prepareVerifiedPushTransport(ctx, selection)
		if err != nil {
			return err
		}
		_, err = svc.reviewedPushSelections.read(request.GetReviewedPushSelectionId(), caller.UserID, request.GetWorkingDir(), svc.Clock.Now(), true)
		return err
	})
	if runPath != "" {
		defer func() { _ = os.RemoveAll(runPath) }()
	}
	if err != nil {
		return result(refused, err.Error())
	}
	if svc.beforeReviewedPushLaunch != nil {
		svc.beforeReviewedPushLaunch()
	}
	command := gitutil.NewReviewedGitCmd(ctx, runPath, args...)
	command.Env = append(command.Env, credentialEnv...)
	out, _, runErr := gitutil.CaptureReviewed(command)
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) < 3 {
			continue
		}
		_, destination, ok := strings.Cut(fields[1], ":")
		if !ok || destination != selection.destRef {
			continue
		}
		if runErr == nil && (fields[0] == " " || fields[0] == "*" || fields[0] == "=") {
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
func (svc *Service) prepareVerifiedPushTransport(ctx context.Context, selection reviewedPushSelection) (string, []string, []string, error) {
	path, args, err := svc.prepareReviewedPushTransport(ctx, selection)
	if err != nil {
		return path, nil, nil, err
	}
	credentials, credentialErr := svc.prepareReviewedAskPass(ctx, path, selection)
	probeArgs := make([]string, 0, len(args)+1)
	probeArgs = append(probeArgs, args[:len(args)-2]...)
	probeArgs = append(probeArgs, "--dry-run")
	probeArgs = append(probeArgs, args[len(args)-2:]...)
	probe := gitutil.NewReviewedGitCmd(ctx, path, probeArgs...)
	probe.Env = append(probe.Env, credentials...)
	if _, _, err := gitutil.CaptureReviewed(probe); err != nil {
		if credentialErr != nil {
			return path, nil, nil, errors.New("the Worker could not authenticate to the reviewed HTTPS destination")
		}
		return path, nil, nil, errors.New("the Worker could not verify Push access to the reviewed HTTPS destination")
	}
	return path, args, credentials, nil
}

func (svc *Service) prepareReviewedPushTransport(ctx context.Context, selection reviewedPushSelection) (string, []string, error) {
	repoDir, err := os.MkdirTemp(svc.DataDir, "reviewed-push-")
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
	lookup.Env = removeReviewedEnv(lookup.Env, "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM", "XDG_CONFIG_HOME")
	lookup.Stdin = strings.NewReader(fmt.Sprintf("protocol=https\nhost=%s\npath=%s\n\n", remote.Host, strings.TrimPrefix(remote.Path, "/")))
	credentials, _, err := gitutil.CaptureReviewed(lookup)
	if err != nil {
		return nil, errors.New("the local credential helper could not provide HTTPS credentials")
	}
	var username, password string
	for _, line := range strings.Split(string(credentials), "\n") {
		switch key, value, _ := strings.Cut(line, "="); key {
		case "username":
			username = value
		case "password":
			password = value
		}
	}
	if username == "" || password == "" || strings.ContainsAny(username+password, "\r\n\x00") {
		return nil, errors.New("the local credential helper returned incomplete HTTPS credentials")
	}
	// Only the isolated Git process and its AskPass program receive these values.
	const script = `#!/bin/sh
case "$1" in
  Username*) printf '%s\n' "$LEAPMUX_REVIEWED_GIT_USER" ;;
  Password*) printf '%s\n' "$LEAPMUX_REVIEWED_GIT_PASSWORD" ;;
  *) exit 1 ;;
esac
`
	askpass := filepath.Join(path, "askpass.sh")
	if err := os.WriteFile(askpass, []byte(script), 0o700); err != nil {
		return nil, errors.New("the Worker could not prepare the private AskPass program")
	}
	return []string{"GIT_ASKPASS=" + askpass, "LEAPMUX_REVIEWED_GIT_USER=" + username, "LEAPMUX_REVIEWED_GIT_PASSWORD=" + password}, nil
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
