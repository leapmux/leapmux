package service

import (
	"encoding/pem"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/stretchr/testify/require"
)

func TestReviewedPushKeepsTheInspectedCommitAndHTTPSDestination(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, _, _ := setupTestService(t)
	source := initRepo(t)
	remoteRoot := t.TempDir()
	gitPath, err := exec.LookPath("git")
	require.NoError(t, err)
	for _, repo := range []string{"selected.git", "other.git"} {
		path := filepath.Join(remoteRoot, repo)
		require.NoError(t, gitutil.Run(ctx, source, "clone", "--bare", source, path))
		require.NoError(t, (gitutil.Repository{GitDir: path}).Run(ctx, "config", "http.receivepack", "true"))
	}
	const username, password = "reviewed-test-user", "reviewed-test-password"
	gitHTTP := &cgi.Handler{
		Path: gitPath, Args: []string{"http-backend"}, Dir: remoteRoot,
		Env: []string{"GIT_PROJECT_ROOT=" + remoteRoot, "GIT_HTTP_EXPORT_ALL=1"},
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != username || pass != password {
			w.Header().Set("WWW-Authenticate", `Basic realm="reviewed-test"`)
			w.WriteHeader(http.StatusUnauthorized)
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
	createAgentForPath(t, svc, "reviewed-push-agent", source)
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
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	prepare := func() *leapmuxv1.TabCloseReviewedPush {
		selection, err := svc.prepareReviewedPush(ctx, caller.UserID, source, info)
		require.NoError(t, err)
		require.Equal(t, info.HeadSHA, selection.GetSourceCommit())
		return selection
	}
	push := func(selection *leapmuxv1.TabCloseReviewedPush) *leapmuxv1.PushBranchResponse {
		return svc.pushReviewedCommit(ctx, caller, &leapmuxv1.PushBranchRequest{
			WorkingDir: source, ReviewedPushSelectionId: selection.GetSelectionId(),
		})
	}
	for _, changed := range []struct{ key, value string }{
		{"url." + otherURL + ".pushInsteadOf", selectedURL},
		{"http.proxy", "http://127.0.0.1:1"},
		{"http.curloptResolve", "reviewed-test.invalid:443:127.0.0.1"},
	} {
		selection := prepare()
		require.NoError(t, gitutil.Run(ctx, source, "config", changed.key, changed.value))
		result := push(selection)
		require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED, result.GetReviewedOutcome(), result)
		require.Equal(t, baseline, refAt(selectedRepo))
		require.Equal(t, baseline, refAt(otherRepo))
		require.NoError(t, gitutil.Run(ctx, source, "config", "--unset", changed.key))
	}

	selection := prepare()
	result := push(selection)
	require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_CONFIRMED, result.GetReviewedOutcome(), result)
	require.Equal(t, info.HeadSHA, refAt(selectedRepo))
	require.Equal(t, baseline, refAt(otherRepo))
	require.Equal(t, leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED, push(selection).GetReviewedOutcome())
}
