package service

import (
	"encoding/pem"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestPushBranchRefusesAnExplicitEmptyReviewedSelection(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	source := initRepo(t)
	remote := filepath.Join(t.TempDir(), "origin.git")
	require.NoError(t, os.MkdirAll(remote, 0o755))
	initBareRepo(t, remote)
	run(t, source, "git", "checkout", "-b", "reviewed")
	run(t, source, "git", "remote", "add", "origin", remote)
	run(t, source, "git", "push", "-u", "origin", "reviewed")
	createAgentForPath(t, svc, "reviewed-push-source", source)
	require.NoError(t, os.WriteFile(filepath.Join(source, "unsigned.txt"), []byte("uncommitted work\n"), 0o600))
	const destination = "refs/heads/reviewed"
	before := run(t, source, "git", "rev-parse", "HEAD")
	status := run(t, source, "git", "status", "--porcelain")
	payload, err := proto.Marshal(&leapmuxv1.PushBranchRequest{WorkingDir: source})
	require.NoError(t, err)
	payload = protowire.AppendTag(payload, 2, protowire.BytesType)
	payload = protowire.AppendString(payload, "")
	writer := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), channel.LocalAgentCaller(svc.RegisteredBy()), &leapmuxv1.InnerRpcRequest{
		Method: leapmuxv1connect.WorkerGitServicePushBranchProcedure, Payload: payload,
	}, writer)
	response := decodeResponse(t, writer, &leapmuxv1.PushBranchResponse{})
	require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED, response.GetReviewedOutcome())
	require.Equal(t, before, run(t, source, "git", "rev-parse", "HEAD"))
	require.Equal(t, status, run(t, source, "git", "status", "--porcelain"))
	require.Equal(t, before, run(t, remote, "git", "rev-parse", destination))
}

func TestReviewedPushDetectsAnAlreadyPublishedDestination(t *testing.T) {
	t.Parallel()
	output := []byte("=\trefs/heads/main:refs/heads/main\t[up to date]\nDone\n")
	require.True(t, reviewedPushAlreadyPublished(output, "refs/heads/main"))
	require.False(t, reviewedPushAlreadyPublished(output, "refs/heads/other"))
}

func TestReviewedPushKeepsTheInspectedCommitAndHTTPSDestination(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, dispatcher, _ := setupTestService(t)
	svc.GitRepos.Stop()
	source := initRepo(t)
	remoteRoot := t.TempDir()
	gitPath, err := exec.LookPath("git")
	require.NoError(t, err)
	for _, repo := range []string{"selected.git", "other.git"} {
		path := filepath.Join(remoteRoot, repo)
		require.NoError(t, gitutil.Run(ctx, source, "clone", "--bare", source, path))
		testutil.PinGitTestConfig(t, path)
		require.NoError(t, (gitutil.Repository{GitDir: path}).Run(ctx, "config", "http.receivepack", "true"))
	}
	const username, password = "reviewed-test-user", "reviewed-test-password"
	gitHTTP := &cgi.Handler{
		Path: gitPath, Args: []string{"http-backend"}, Dir: remoteRoot,
		Env: []string{"GIT_PROJECT_ROOT=" + remoteRoot, "GIT_HTTP_EXPORT_ALL=1"},
	}
	var requests atomic.Int64
	var breakReceivePackReply atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		user, pass, ok := r.BasicAuth()
		if !ok || user != username || pass != password {
			w.Header().Set("WWW-Authenticate", `Basic realm="reviewed-test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if breakReceivePackReply.Load() && r.Method == http.MethodPost {
			gitHTTP.ServeHTTP(httptest.NewRecorder(), r)
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		gitHTTP.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	caFile := filepath.Join(t.TempDir(), "test-ca.pem")
	require.NoError(t, os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{
		Type: "CERTIFICATE", Bytes: server.Certificate().Raw,
	}), 0o600))
	svc.reviewedPushCAFile = caFile
	selectedURL, otherURL := server.URL+"/selected.git", server.URL+"/other.git"
	credentialFile := filepath.Join(t.TempDir(), "credential-store")
	entry := "https://" + username + ":" + password + "@" + strings.TrimPrefix(selectedURL, "https://") + "\n"
	require.NoError(t, os.WriteFile(credentialFile, []byte(entry), 0o600))
	require.NoError(t, gitutil.Run(ctx, source, "config", "credential.helper", ""))
	require.NoError(t, gitutil.Run(ctx, source, "config", "--add", "credential.helper", "store --file="+shellquote.POSIX.Arg(credentialFile)))
	require.NoError(t, gitutil.Run(ctx, source, "remote", "add", "origin", selectedURL))
	const agentID = "reviewed-push-agent"
	subdir := filepath.Join(source, "subdirectory")
	require.NoError(t, os.Mkdir(subdir, 0o700))
	createAgentForPath(t, svc, agentID, subdir)
	dirty := filepath.Join(subdir, "untracked.txt")
	require.NoError(t, os.WriteFile(dirty, []byte("untracked\n"), 0o600))
	indexPath := filepath.Join(source, ".git", "index")
	require.NoError(t, gitutil.Run(ctx, source, "commit", "--allow-empty", "-m", "Reviewed commit"))
	info, err := queryGitPathInfo(ctx, source)
	require.NoError(t, err)
	ref := "refs/heads/" + info.BranchName
	refAt := func(path string) string {
		oid, err := (gitutil.Repository{GitDir: path}).Output(ctx, "rev-parse", "--verify", ref)
		require.NoError(t, err)
		return strings.TrimSpace(oid)
	}
	selectedRepo := filepath.Join(remoteRoot, "selected.git")
	otherRepo := filepath.Join(remoteRoot, "other.git")
	baseline := refAt(selectedRepo)
	require.NotEqual(t, baseline, info.HeadSHA)
	inspect := func() *leapmuxv1.TabCloseCheckoutReview {
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
			Tabs: []*leapmuxv1.TabIdent{agentTabIdent(agentID)}, PrepareCheckoutActions: true,
		}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		var response leapmuxv1.InspectTabsCloseResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
		require.Len(t, response.GetCheckouts(), 1)
		return response.GetCheckouts()[0]
	}
	request := func(row *leapmuxv1.TabCloseCheckoutReview) *leapmuxv1.PrepareReviewedPushRequest {
		return &leapmuxv1.PrepareReviewedPushRequest{
			WorkingDir: row.GetPushWorkingDir(), CheckoutPath: row.GetCheckoutPath(),
			BranchName: row.GetBranchName(), HeadSha: row.GetHeadSha(),
		}
	}
	requestPush := func(in *leapmuxv1.PrepareReviewedPushRequest) *leapmuxv1.PrepareReviewedPushResponse {
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServicePrepareReviewedPushProcedure, in, w)
		return decodeResponse(t, w, &leapmuxv1.PrepareReviewedPushResponse{})
	}
	prepare := func() *leapmuxv1.TabCloseReviewedPush {
		before := requests.Load()
		row := inspect()
		require.Equal(t, before, requests.Load(), "the close review must not contact the remote")
		require.Empty(t, row.GetPushUnavailableReason())
		require.Equal(t, subdir, row.GetPushWorkingDir())
		prepared := requestPush(request(row))
		require.Greater(t, requests.Load(), before)
		require.Empty(t, prepared.GetUnavailableReason())
		selection := prepared.GetPush()
		require.NotNil(t, selection)
		require.Equal(t, subdir, selection.GetWorkingDir())
		require.NotContains(t, selection.GetDestinationLabel(), "/selected.git")
		require.Equal(t, info.HeadSHA, selection.GetSourceCommit())
		return selection
	}
	push := func(selection *leapmuxv1.TabCloseReviewedPush) *leapmuxv1.PushBranchResponse {
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServicePushBranchProcedure, &leapmuxv1.PushBranchRequest{
			WorkingDir: subdir, ReviewedPushSelectionId: new(selection.GetSelectionId()),
		}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		var response leapmuxv1.PushBranchResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
		return &response
	}

	t.Run("refuses a copy at the reviewed path", func(t *testing.T) {
		selection := prepare()
		previous := requests.Load()
		moved := filepath.Join(t.TempDir(), "original")
		require.NoError(t, replaceLaunchDirectory(source, moved, ".git"))
		t.Cleanup(func() {
			require.NoError(t, os.Rename(source, filepath.Join(t.TempDir(), "copy")))
			require.NoError(t, moveGuardedTestDirectory(moved, source, ".git"))
		})
		require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED, push(selection).GetReviewedOutcome())
		require.Equal(t, previous, requests.Load())
		require.Equal(t, baseline, refAt(selectedRepo))
	})
	t.Run("refuses a changed linked administrative directory", func(t *testing.T) {
		linked := addLinkedWorktree(t, source, "linked-review")
		run(t, linked, "git", "config", "push.default", "current")
		t.Cleanup(func() { run(t, source, "git", "config", "--unset", "push.default") })
		createAgentForPath(t, svc, "linked-agent", linked)
		current, err := queryGitPathInfo(ctx, linked)
		require.NoError(t, err)
		selection, err := svc.prepareReviewedPush(ctx, svc.RegisteredBy(), linked, current)
		require.NoError(t, err)
		require.NoDirExists(t, filepath.Join(current.GitDir, "leapmux"))
		previous := requests.Load()
		replaceGitDirectory(t, current.GitDir)
		result := svc.pushReviewedCommit(ctx, channel.LocalAgentCaller(svc.RegisteredBy()), &leapmuxv1.PushBranchRequest{WorkingDir: linked, ReviewedPushSelectionId: new(selection.GetSelectionId())})
		require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED, result.GetReviewedOutcome())
		require.Equal(t, previous, requests.Load())
		require.Equal(t, baseline, refAt(selectedRepo))
	})
	t.Run("rejects multiple mappings for the same source", func(t *testing.T) {
		require.NoError(t, gitutil.Run(ctx, source, "config", "--add", "remote.origin.push", ref+":"+ref))
		require.NoError(t, gitutil.Run(ctx, source, "config", "--add", "remote.origin.push", ref+":refs/heads/other"))
		t.Cleanup(func() { require.NoError(t, gitutil.Run(ctx, source, "config", "--unset-all", "remote.origin.push")) })
		before := requests.Load()
		row := inspect()
		require.Contains(t, row.GetPushUnavailableReason(), "destination")
		require.Empty(t, row.GetPushWorkingDir())
		require.Equal(t, before, requests.Load())
	})
	t.Run("refuses repository TLS policy that cannot be carried", func(t *testing.T) {
		require.NoError(t, gitutil.Run(ctx, source, "config", "http.pinnedPubkey", "sha256//abc"))
		t.Cleanup(func() { require.NoError(t, gitutil.Run(ctx, source, "config", "--unset", "http.pinnedPubkey")) })
		before := requests.Load()
		row := inspect()
		require.Contains(t, row.GetPushUnavailableReason(), "trust")
		require.Empty(t, row.GetPushWorkingDir())
		require.Equal(t, before, requests.Load())
	})

	t.Run("requires credentials for a private destination", func(t *testing.T) {
		require.NoError(t, os.WriteFile(credentialFile, nil, 0o600))
		t.Cleanup(func() { require.NoError(t, os.WriteFile(credentialFile, []byte(entry), 0o600)) })
		prepared := requestPush(request(inspect()))
		require.Contains(t, prepared.GetUnavailableReason(), "authenticate")
		require.Nil(t, prepared.GetPush())
		require.Equal(t, baseline, refAt(selectedRepo))
	})
	t.Run("refuses to prepare a push that differs from the review", func(t *testing.T) {
		row := inspect()
		other := t.TempDir()
		for name, tc := range map[string]struct {
			change func(*leapmuxv1.PrepareReviewedPushRequest)
			reason string
		}{
			"another commit":            {func(r *leapmuxv1.PrepareReviewedPushRequest) { r.HeadSha = baseline }, "changed after the review"},
			"another branch":            {func(r *leapmuxv1.PrepareReviewedPushRequest) { r.BranchName = "other" }, "changed after the review"},
			"another checkout":          {func(r *leapmuxv1.PrepareReviewedPushRequest) { r.CheckoutPath = other }, "changed after the review"},
			"a directory without a tab": {func(r *leapmuxv1.PrepareReviewedPushRequest) { r.WorkingDir = source }, "live tab"},
		} {
			in := request(row)
			tc.change(in)
			before := requests.Load()
			prepared := requestPush(in)
			require.Contains(t, prepared.GetUnavailableReason(), tc.reason, name)
			require.Nil(t, prepared.GetPush(), name)
			require.Equal(t, before, requests.Load(), name)
		}
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServicePrepareReviewedPushProcedure, &leapmuxv1.PrepareReviewedPushRequest{}, w)
		require.Len(t, w.errors, 1)
		require.Contains(t, w.errors[0].message, "working_dir is required")
	})
	for _, hooksDir := range []string{filepath.Join(source, ".git", "hooks"), t.TempDir()} {
		t.Run("rejects an effective pre-push hook", func(t *testing.T) {
			if !strings.HasSuffix(hooksDir, filepath.Join(".git", "hooks")) {
				require.NoError(t, gitutil.Run(ctx, source, "config", "core.hooksPath", hooksDir))
				t.Cleanup(func() { require.NoError(t, gitutil.Run(ctx, source, "config", "--unset", "core.hooksPath")) })
			}
			hook := filepath.Join(hooksDir, "pre-push")
			testutil.WriteExecutable(t, hook, "#!/bin/sh\nexit 3\n")
			t.Cleanup(func() { require.NoError(t, os.Remove(hook)) })
			before := requests.Load()
			row := inspect()
			require.Contains(t, row.GetPushUnavailableReason(), "pre-push hook")
			require.Empty(t, row.GetPushWorkingDir())
			require.Equal(t, before, requests.Load())
		})
	}

	for _, changed := range []struct{ key, value string }{
		{"url." + otherURL + ".pushInsteadOf", selectedURL},
		{"http.proxy", "http://127.0.0.1:1"},
		{"http.curloptResolve", "reviewed-test.invalid:443:127.0.0.1"},
	} {
		selection := prepare()
		require.NoError(t, gitutil.Run(ctx, source, "config", changed.key, changed.value))
		before := requests.Load()
		result := push(selection)
		require.Equal(t, before, requests.Load())
		require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED, result.GetReviewedOutcome(), result)
		require.Equal(t, baseline, refAt(selectedRepo))
		require.Equal(t, baseline, refAt(otherRepo))
		require.NoError(t, gitutil.Run(ctx, source, "config", "--unset", changed.key))
	}

	t.Run("refuses a destination with embedded dummy credentials", func(t *testing.T) {
		selection := prepare()
		const dummyUser, dummyPassword = "dummy-url-user", "dummy-url-password"
		destination := "https://" + dummyUser + ":" + dummyPassword + "@" + strings.TrimPrefix(selectedURL, "https://")
		require.NoError(t, gitutil.Run(ctx, source, "remote", "set-url", "origin", destination))
		t.Cleanup(func() { require.NoError(t, gitutil.Run(ctx, source, "remote", "set-url", "origin", selectedURL)) })
		before := requests.Load()
		row := inspect()
		require.Empty(t, row.GetPushWorkingDir())
		result := push(selection)
		require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED, result.GetReviewedOutcome())
		for _, hint := range []string{row.GetPushUnavailableReason(), result.GetReviewedErrorHint()} {
			require.Contains(t, hint, "without embedded credentials")
			require.NotContains(t, hint, dummyUser)
			require.NotContains(t, hint, dummyPassword)
		}
		require.Equal(t, before, requests.Load())
		require.Equal(t, baseline, refAt(selectedRepo))
		require.Equal(t, baseline, refAt(otherRepo))
	})

	t.Run("refuses a local Push destination after its symlink changes", func(t *testing.T) {
		selection := prepare()
		local := filepath.Join(t.TempDir(), "destination.git")
		if err := os.Symlink(selectedRepo, local); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("the Windows account cannot create symlinks: %v", err)
			}
			require.NoError(t, err)
		}
		require.NoError(t, gitutil.Run(ctx, source, "remote", "set-url", "origin", local))
		t.Cleanup(func() { require.NoError(t, gitutil.Run(ctx, source, "remote", "set-url", "origin", selectedURL)) })
		before := requests.Load()
		row := inspect()
		require.Empty(t, row.GetPushWorkingDir())
		require.Contains(t, row.GetPushUnavailableReason(), "direct HTTPS")
		require.NoError(t, os.Remove(local))
		require.NoError(t, os.Symlink(otherRepo, local))
		launched := false
		svc.beforeReviewedPushLaunch = func() { launched = true }
		t.Cleanup(func() { svc.beforeReviewedPushLaunch = nil })
		result := push(selection)
		require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED, result.GetReviewedOutcome())
		require.Contains(t, result.GetReviewedErrorHint(), "direct HTTPS")
		require.False(t, launched)
		require.Equal(t, before, requests.Load())
		require.Equal(t, baseline, refAt(selectedRepo))
		require.Equal(t, baseline, refAt(otherRepo))
	})

	original := info.HeadSHA
	selection := prepare()
	require.NoError(t, gitutil.Run(ctx, source, "switch", "-c", "other-branch"))
	before := requests.Load()
	require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED, push(selection).GetReviewedOutcome())
	require.Equal(t, before, requests.Load())
	require.NoError(t, gitutil.Run(ctx, source, "switch", info.BranchName))

	selection = prepare()
	require.NoError(t, gitutil.Run(ctx, source, "commit", "--allow-empty", "-m", "Advance before admission"))
	before = requests.Load()
	require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED, push(selection).GetReviewedOutcome())
	require.Equal(t, before, requests.Load())
	require.NoError(t, gitutil.Run(ctx, source, "update-ref", ref, original))

	// Git applies a matching URL rewrite once. The isolated command must send
	// the reviewed destination itself without re-reading or applying either rule.
	alias := server.URL + "/alias.git"
	firstRewrite := "url." + selectedURL + ".insteadOf"
	secondRewrite := "url." + otherURL + ".insteadOf"
	require.NoError(t, gitutil.Run(ctx, source, "remote", "set-url", "origin", alias))
	require.NoError(t, gitutil.Run(ctx, source, "config", firstRewrite, alias))
	require.NoError(t, gitutil.Run(ctx, source, "config", secondRewrite, selectedURL))
	selection = prepare()
	svc.beforeReviewedPushLaunch = func() {
		require.NoError(t, gitutil.Run(ctx, source, "config", secondRewrite, alias))
		require.NoError(t, gitutil.Run(ctx, source, "commit", "--allow-empty", "-m", "Advance after admission"))
	}
	result := push(selection)
	svc.beforeReviewedPushLaunch = nil
	require.NoError(t, gitutil.Run(ctx, source, "config", "--unset", firstRewrite))
	require.NoError(t, gitutil.Run(ctx, source, "config", "--unset", secondRewrite))
	require.NoError(t, gitutil.Run(ctx, source, "remote", "set-url", "origin", selectedURL))
	require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_CONFIRMED, result.GetReviewedOutcome(), result)
	require.Equal(t, original, refAt(selectedRepo))
	require.Equal(t, baseline, refAt(otherRepo))
	require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED, push(selection).GetReviewedOutcome())

	info, err = queryGitPathInfo(ctx, source)
	require.NoError(t, err)
	selection = prepare()
	index, err := os.ReadFile(indexPath)
	require.NoError(t, err)
	breakReceivePackReply.Store(true)
	result = push(selection)
	breakReceivePackReply.Store(false)
	require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_UNKNOWN, result.GetReviewedOutcome(), result)
	require.Equal(t, info.HeadSHA, refAt(selectedRepo), "receive-pack completed before its response broke")
	require.Equal(t, baseline, refAt(otherRepo))
	before = requests.Load()
	require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED, push(selection).GetReviewedOutcome())
	require.Equal(t, before, requests.Load())
	actualDirty, err := os.ReadFile(dirty)
	require.NoError(t, err)
	require.Equal(t, "untracked\n", string(actualDirty))
	actualIndex, err := os.ReadFile(indexPath)
	require.NoError(t, err)
	require.Equal(t, index, actualIndex)
}

func TestParseReviewedCredentialOutputStripsCRLF(t *testing.T) {
	t.Parallel()
	user, pass, err := parseReviewedCredentialOutput([]byte("protocol=https\r\nhost=example.test\r\nusername=alice\r\npassword=s3cr3t\r\n\r\n"))
	require.NoError(t, err)
	require.Equal(t, "alice", user)
	require.Equal(t, "s3cr3t", pass)

	_, _, err = parseReviewedCredentialOutput([]byte("username=alice\r\npassword=bad\x00pass\r\n"))
	require.Error(t, err)
}

// A reviewed push refuses every routing key except the two TLS keys that Git
// for Windows writes into its system configuration by default.
func TestHasNonstandardPushRouting(t *testing.T) {
	for _, tc := range []struct {
		name    string
		routing map[string]string
		want    bool
	}{
		{name: "no routing configuration", routing: nil, want: false},
		{name: "TLS backend", routing: map[string]string{"http.sslbackend": "openssl"}, want: false},
		{name: "CA bundle", routing: map[string]string{"http.sslcainfo": "C:/Program Files/Git/mingw64/etc/ssl/certs/ca-bundle.crt"}, want: false},
		{name: "both Git for Windows defaults", routing: map[string]string{"http.sslbackend": "schannel", "http.sslcainfo": "/ca.pem"}, want: false},
		{name: "proxy", routing: map[string]string{"http.proxy": "http://proxy:3128"}, want: true},
		{name: "URL-scoped proxy", routing: map[string]string{"http.https://example.com/.proxy": "http://proxy:3128"}, want: true},
		{name: "remote proxy", routing: map[string]string{"remote.origin.proxy": "http://proxy:3128"}, want: true},
		{name: "URL-scoped CA bundle", routing: map[string]string{"http.https://example.com/.sslcainfo": "/ca.pem"}, want: true},
		{name: "disabled verification", routing: map[string]string{"http.sslverify": "false"}, want: true},
		{name: "default beside a proxy", routing: map[string]string{"http.sslbackend": "openssl", "http.proxy": "http://proxy:3128"}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, hasNonstandardPushRouting(tc.routing))
		})
	}
}

// Git reports configuration names in lowercase, whatever case the file uses.
// The TLS keys therefore match only through readGitConfigRegexp, so this test
// reads a real repository. It isolates the system and user configuration with
// t.Setenv, so it cannot run in parallel.
func TestReviewedPushRoutingReadsGitsCanonicalKeyNames(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	ctx := t.Context()
	repo := initRepo(t)
	routing := func() map[string]string {
		t.Helper()
		values, err := readGitConfigRegexp(ctx, repo, reviewedPushRoutingPattern)
		require.NoError(t, err)
		return values
	}
	require.False(t, hasNonstandardPushRouting(routing()), "a repository without routing configuration")

	require.NoError(t, gitutil.Run(ctx, repo, "config", "http.sslBackend", "openssl"))
	require.NoError(t, gitutil.Run(ctx, repo, "config", "http.sslCAInfo", filepath.Join(repo, "ca-bundle.crt")))
	values := routing()
	require.Contains(t, values, "http.sslbackend")
	require.Contains(t, values, "http.sslcainfo")
	require.False(t, hasNonstandardPushRouting(values), "the Git for Windows TLS defaults")

	require.NoError(t, gitutil.Run(ctx, repo, "config", "remote.origin.proxy", "http://proxy.invalid:3128"))
	require.True(t, hasNonstandardPushRouting(routing()), "a proxy beside the TLS defaults")
}
