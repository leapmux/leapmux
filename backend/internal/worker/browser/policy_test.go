package browser

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	policyOff = leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_OFF
	policyAsk = leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK
	policyOn  = leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ON
)

func writePolicyFile(t *testing.T, dir, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, policyFileName), []byte(content), 0o600))
}

func TestPolicyLoadReadsTheFile(t *testing.T) {
	t.Parallel()
	assert.Equal(t, policyOn, LoadPolicyStore(t.TempDir()).Get(), "an absent file means ON")
	assert.Equal(t, policyOn, LoadPolicyStore("").Get(), "a Worker with no data directory means ON")
	for raw, want := range map[string]leapmuxv1.WorkerBrowserAgentPolicy{
		`{"agent_policy": 1}`: policyOff,
		`{"agent_policy": 2}`: policyAsk,
		`{"agent_policy": 3}`: policyOn,
	} {
		dir := t.TempDir()
		writePolicyFile(t, dir, raw)
		assert.Equal(t, want, LoadPolicyStore(dir).Get(), raw)
	}
}

// An invalid file never gives agents more than the user chose.
func TestPolicyLoadReadsAnInvalidFileAsAsk(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`not json`,
		`{"agent_policy": 0}`,
		`{"agent_policy": 4}`,
		`{"agent_policy": -1}`,
		`{"agent_policy": "ON"}`,
		`{}`,
	} {
		dir := t.TempDir()
		writePolicyFile(t, dir, raw)
		assert.Equal(t, policyAsk, LoadPolicyStore(dir).Get(), raw)
	}
	unreadable := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(unreadable, policyFileName), 0o700))
	assert.Equal(t, policyAsk, LoadPolicyStore(unreadable).Get(), "a file that cannot be read")
}

func TestPolicySetWritesTheFileThatTheNextLoadReads(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "data")
	store := LoadPolicyStore(dir)
	require.NoError(t, store.Set(policyOff))
	assert.Equal(t, policyOff, store.Get())
	assert.Equal(t, policyOff, LoadPolicyStore(dir).Get(), "the policy survives a restart")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, policyFileName))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	var argErr *ArgumentError
	require.ErrorAs(t, store.Set(leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_UNSPECIFIED), &argErr)
	require.ErrorAs(t, store.Set(leapmuxv1.WorkerBrowserAgentPolicy(4)), &argErr)
	assert.Equal(t, policyOff, store.Get(), "a refused value changes nothing")

	require.Error(t, LoadPolicyStore("").Set(policyAsk), "a Worker with no data directory cannot keep a policy")
}

// A data directory of whitespace is no directory: the policy reads as ON,
// and Set keeps nothing, not even in the working directory.
func TestPolicyOfAWhitespaceDataDirectory(t *testing.T) {
	t.Parallel()
	store := LoadPolicyStore(" \t")
	assert.Equal(t, policyOn, store.Get())
	require.Error(t, store.Set(policyOff))
	assert.Equal(t, policyOn, store.Get(), "a refused write changes nothing")
	assert.NoFileExists(t, filepath.Join(" \t", policyFileName))
}

// A write that fails changes the policy in force neither in memory nor on
// disk.
func TestPolicySetReportsAWriteThatFailed(t *testing.T) {
	t.Parallel()
	// The data directory is a file, so its policy file cannot be read
	// either: agents must ask.
	file := filepath.Join(t.TempDir(), "data")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
	store := LoadPolicyStore(file)
	assert.Equal(t, policyAsk, store.Get())
	require.ErrorContains(t, store.Set(policyOn), "create the Worker's data directory")
	assert.Equal(t, policyAsk, store.Get())

	// The policy file's path is a directory that no rename replaces.
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, policyFileName, "child"), 0o700))
	store = LoadPolicyStore(dir)
	assert.Equal(t, policyAsk, store.Get())
	require.ErrorContains(t, store.Set(policyOn), "write the agent policy")
	assert.Equal(t, policyAsk, store.Get())
	assert.DirExists(t, filepath.Join(dir, policyFileName, "child"))
}

// Set writes the file and applies the policy under one lock, so after
// concurrent calls the file holds the policy that Get returns.
func TestPolicyConcurrentSetsLeaveTheFileAndTheStoreInStep(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := LoadPolicyStore(dir)
	policies := []leapmuxv1.WorkerBrowserAgentPolicy{policyOff, policyAsk, policyOn}
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			assert.NoError(t, store.Set(policies[i%len(policies)]))
			assert.True(t, validPolicy(store.Get()))
		})
	}
	wg.Wait()
	assert.Equal(t, store.Get(), LoadPolicyStore(dir).Get())
}

func TestPolicyAdmitAgentAsksOnceForEachAgentInASession(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	admit := func(ctx context.Context, actor Actor) <-chan error {
		done := make(chan error, 1)
		go func() { done <- f.s.AdmitAgent(ctx, actor, "snapshot", 0) }()
		return done
	}

	require.NoError(t, f.s.AdmitAgent(t.Context(), Actor{User: true}, "snapshot", 0), "a user is never asked")
	assert.Empty(t, f.announced)

	// DENY refuses the call, and the next call asks again.
	done := admit(t.Context(), f.agent)
	approval := f.nextApproval()
	assert.Equal(t, leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_OPEN, approval.GetKind())
	assert.Equal(t, "agent-tab", approval.GetAgentId())
	assert.Empty(t, approval.GetOrigin(), "an OPEN approval has no site")
	assert.Equal(t, "snapshot", approval.GetSummary(), "the summary is the waiting command")
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY)
	requireActionRefused(t, f.result(done), msgApprovalDenied)

	// Two calls wait at once; ALLOW_ORIGIN, which takes no site for OPEN,
	// admits the agent and answers both.
	first := admit(t.Context(), f.agent)
	firstApproval := f.nextApproval()
	second := admit(t.Context(), f.agent)
	f.nextApproval()
	f.answer(firstApproval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ORIGIN)
	require.NoError(t, f.result(first))
	require.NoError(t, f.result(second))
	assert.Empty(t, f.s.State().GetApprovals())

	// The admitted agent asks no more in this session; another agent does.
	require.NoError(t, f.s.AdmitAgent(t.Context(), f.agent, "snapshot", 0))
	assert.Empty(t, f.announced)
	other := admit(t.Context(), Actor{AgentTabID: "other-agent"})
	otherApproval := f.nextApproval()
	assert.Equal(t, "other-agent", otherApproval.GetAgentId())
	f.answer(otherApproval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE)
	require.NoError(t, f.result(other))
}

func TestPolicyAdmitAgentRefusesAnInvalidTimeout(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	var argErr *ArgumentError
	require.ErrorAs(t, f.s.AdmitAgent(t.Context(), f.agent, "snapshot", -1), &argErr)
	require.ErrorAs(t, f.s.AdmitAgent(t.Context(), f.agent, "snapshot", 600_001), &argErr)
	require.Error(t, f.s.AdmitAgent(t.Context(), f.agent, " ", 0), "an admission states the call that waits")
	assert.Empty(t, f.announced, "an invalid call asks nobody")
}
