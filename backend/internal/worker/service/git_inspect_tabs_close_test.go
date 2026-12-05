package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
)

func TestInspectTabsClose_DirtyWorktreeAllSiblingsClosingPrompts(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "origin.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")

	wtDir := filepath.Join(t.TempDir(), "dirty-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "feature-bulk", wtDir)
	run(t, wtDir, "git", "commit", "--allow-empty", "-m", "unpushed")
	run(t, wtDir, "git", "push", "-u", "origin", "feature-bulk")
	run(t, wtDir, "git", "push", "origin", "--delete", "feature-bulk")
	require.NoError(t, os.WriteFile(filepath.Join(wtDir, "dirty.txt"), []byte("dirty\n"), 0o644))

	wtID, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)
	createAgentForPath(t, svc, "agent-wt-1", wtDir)
	createAgentForPath(t, svc, "agent-wt-2", wtDir)
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-wt-1")
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-wt-2")

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
		Tabs: []*leapmuxv1.TabIdent{
			agentTabIdent("agent-wt-1"),
			agentTabIdent("agent-wt-2"),
		},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	var resp leapmuxv1.InspectTabsCloseResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	require.Len(t, resp.GetItems(), 2)
	require.Len(t, resp.GetCheckouts(), 1)
	require.Len(t, resp.GetCheckouts()[0].GetTabs(), 2)
	require.True(t, proto.Equal(resp.GetItems()[0].GetGitState(), resp.GetCheckouts()[0].GetGitState()))

	expectedWtPath, err := filepath.EvalSymlinks(wtDir)
	require.NoError(t, err)

	for i, wantID := range []string{"agent-wt-1", "agent-wt-2"} {
		item := resp.GetItems()[i]
		assert.Equal(t, wantID, item.GetTab().GetTabId())
		assert.True(t, item.GetShouldPrompt(), "closing all siblings on a dirty worktree must prompt")
		assert.True(t, item.GetIsWorktree())
		assert.True(t, pathutil.SamePath(expectedWtPath, item.GetWorktreePath()))
		assert.Equal(t, "feature-bulk", item.GetBranchName())
		assert.Empty(t, item.GetErrorHint())
		gs := item.GetGitState()
		require.NotNil(t, gs)
		assert.True(t, gs.GetHasUncommittedChanges())
		assert.Equal(t, int32(1), gs.GetComparison().GetAheadCount())
		assert.True(t, gs.GetRemoteBranchMissing(), "deleted remote tracking branch must report RemoteBranchMissing")
		assert.True(t, gs.GetCanPush())
	}
}

func TestInspectTabsClose_SurvivingSiblingOutsideClosingSetSkipsPrompt(t *testing.T) {
	t.Parallel()

	t.Run("worktree with surviving sibling", func(t *testing.T) {
		t.Parallel()

		svc, d, _ := setupTestService(t)
		repoDir := initRepo(t)
		wtDir := filepath.Join(t.TempDir(), "surviving-wt")
		run(t, repoDir, "git", "worktree", "add", "-b", "feature-survive", wtDir)
		require.NoError(t, os.WriteFile(filepath.Join(wtDir, "dirty.txt"), []byte("dirty\n"), 0o644))

		wtID, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
		require.NoError(t, err)
		for _, id := range []string{"agent-close-1", "agent-close-2", "agent-stay-3"} {
			createAgentForPath(t, svc, id, wtDir)
			svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, id)
		}

		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
			Tabs: []*leapmuxv1.TabIdent{
				agentTabIdent("agent-close-1"),
				agentTabIdent("agent-close-2"),
			},
		}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)

		var resp leapmuxv1.InspectTabsCloseResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
		require.Len(t, resp.GetItems(), 2)
		for _, item := range resp.GetItems() {
			assert.False(t, item.GetShouldPrompt(), "a surviving sibling outside closingSet must skip prompting")
			assert.True(t, item.GetIsWorktree())
			assert.Nil(t, item.GetGitState(), "surviving sibling fast path skips diff/push snapshot")
			assert.Empty(t, item.GetErrorHint())
		}
	})

	t.Run("non-worktree branch with surviving sibling", func(t *testing.T) {
		t.Parallel()

		svc, d, _ := setupTestService(t)
		repoDir := initRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
		for _, id := range []string{"branch-close-1", "branch-close-2", "branch-stay-3"} {
			createAgentForPath(t, svc, id, repoDir)
		}

		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
			Tabs: []*leapmuxv1.TabIdent{
				agentTabIdent("branch-close-1"),
				agentTabIdent("branch-close-2"),
			},
		}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)

		var resp leapmuxv1.InspectTabsCloseResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
		require.Len(t, resp.GetItems(), 2)
		for _, item := range resp.GetItems() {
			assert.False(t, item.GetShouldPrompt())
			assert.False(t, item.GetIsWorktree())
			assert.Nil(t, item.GetGitState())
			assert.Empty(t, item.GetErrorHint())
		}
	})
}

func TestInspectTabsClose_CleanCheckoutDoesNotPrompt(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "clean-origin.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")

	wtDir := filepath.Join(t.TempDir(), "clean-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "feature-clean", wtDir)
	run(t, wtDir, "git", "push", "-u", "origin", "feature-clean")

	wtID, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)
	createAgentForPath(t, svc, "agent-clean-main", repoDir)
	createAgentForPath(t, svc, "agent-clean-wt", wtDir)
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-clean-wt")

	// Also verify a plain non-git directory returns no prompt and no error_hint.
	plainDir := t.TempDir()
	createAgentForPath(t, svc, "agent-non-git", plainDir)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
		Tabs: []*leapmuxv1.TabIdent{
			agentTabIdent("agent-clean-main"),
			agentTabIdent("agent-clean-wt"),
			agentTabIdent("agent-non-git"),
		},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	var resp leapmuxv1.InspectTabsCloseResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	require.Len(t, resp.GetItems(), 3)

	mainItem := resp.GetItems()[0]
	assert.False(t, mainItem.GetShouldPrompt())
	assert.False(t, mainItem.GetIsWorktree())
	assert.Empty(t, mainItem.GetErrorHint())
	require.NotNil(t, mainItem.GetGitState())
	assert.False(t, mainItem.GetGitState().GetHasUncommittedChanges())
	assert.Zero(t, mainItem.GetGitState().GetComparison().GetAheadCount())
	assert.False(t, mainItem.GetGitState().GetRemoteBranchMissing())

	wtItem := resp.GetItems()[1]
	assert.False(t, wtItem.GetShouldPrompt())
	assert.True(t, wtItem.GetIsWorktree())
	assert.Empty(t, wtItem.GetErrorHint())
	require.NotNil(t, wtItem.GetGitState())
	assert.False(t, wtItem.GetGitState().GetHasUncommittedChanges())
	assert.Zero(t, wtItem.GetGitState().GetComparison().GetAheadCount())
	assert.False(t, wtItem.GetGitState().GetRemoteBranchMissing())

	nonGitItem := resp.GetItems()[2]
	assert.False(t, nonGitItem.GetShouldPrompt())
	assert.Empty(t, nonGitItem.GetErrorHint(), "a verified non-git directory must not fail closed")
}

func TestInspectTabsClose_NonWorktreeAllSiblingsClosingPrompts(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "branch-origin.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")
	run(t, repoDir, "git", "checkout", "-b", "local-only-branch")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "local branch commit")
	run(t, repoDir, "git", "push", "-u", "origin", "local-only-branch")
	run(t, repoDir, "git", "push", "origin", "--delete", "local-only-branch")

	createAgentForPath(t, svc, "branch-1", repoDir)
	createAgentForPath(t, svc, "branch-2", repoDir)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
		Tabs: []*leapmuxv1.TabIdent{
			agentTabIdent("branch-1"),
			agentTabIdent("branch-2"),
		},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	var resp leapmuxv1.InspectTabsCloseResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	require.Len(t, resp.GetItems(), 2)
	for _, item := range resp.GetItems() {
		assert.True(t, item.GetShouldPrompt())
		assert.False(t, item.GetIsWorktree())
		assert.Equal(t, "local-only-branch", item.GetBranchName())
		assert.True(t, item.GetGitState().GetRemoteBranchMissing())
		assert.Empty(t, item.GetErrorHint())
	}
}

func TestInspectTabsClose_CorruptRepoSurfacesErrorHint(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	brokenDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(brokenDir, ".git"), []byte("gitdir: /nonexistent/leapmux/gitdir\n"), 0o644))
	createAgentForPath(t, svc, "agent-broken", brokenDir)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
		Tabs: []*leapmuxv1.TabIdent{agentTabIdent("agent-broken")},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	var resp leapmuxv1.InspectTabsCloseResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	require.Len(t, resp.GetItems(), 1)
	assert.False(t, resp.GetItems()[0].GetShouldPrompt())
	assert.NotEmpty(t, resp.GetItems()[0].GetErrorHint(), "a corrupt git checkout must surface an error_hint so callers fail closed")
}

func TestInspectTabsCloseRefusesCheckoutSelectionForAnUnmatchedTab(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "unmatched-checkout-review")
	createAgentForPath(t, svc, "known-agent", worktree.WorkingDir)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
		Tabs: []*leapmuxv1.TabIdent{agentTabIdent("known-agent"), {
			TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "missing-file",
		}},
		PrepareCheckoutActions: true,
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var result leapmuxv1.InspectTabsCloseResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &result))
	require.Len(t, result.GetCheckouts(), 1)
	require.Equal(t, leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_UNVERIFIED, result.GetCheckouts()[0].GetDisposition())
	require.Empty(t, result.GetCheckouts()[0].GetRemovalSelectionId())
	require.Len(t, result.GetItems(), 2)
	require.NotEmpty(t, result.GetItems()[1].GetErrorHint())
}

func TestInspectWorktreeRemovalListsOnlyTheSelectedCheckoutLiveTabs(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	ctx := t.Context()
	repo := initRepo(t)
	working := createWorktreeForTest(t, svc, repo, "membership-working")
	linked := createWorktreeForTest(t, svc, repo, "membership-linked")
	createAgentForPath(t, svc, "working-agent", working.WorkingDir)
	createTerminalForPath(t, svc, "linked-terminal", linked.WorkingDir)
	createAgentForPath(t, svc, "outside-agent", repo)
	payload := fileTabPayload(filepath.Join(linked.WorkingDir, "tracked.txt"), working.WorkingDir)
	for _, user := range []string{svc.RegisteredBy().String(), "unrelated-owner"} {
		require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
			UserID: user, TabID: "file-" + user, Payload: payload,
		}))
	}
	file := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "file-" + svc.RegisteredBy().String()}
	for _, scopes := range [][]leapmuxv1.Scope{
		{leapmuxv1.Scope_SCOPE_GIT_READ},
		{leapmuxv1.Scope_SCOPE_GIT_READ, leapmuxv1.Scope_SCOPE_WORKSPACE_READ, leapmuxv1.Scope_SCOPE_AGENT_READ, leapmuxv1.Scope_SCOPE_FILE_READ},
	} {
		w := newTestWriter()
		dispatchScoped(dispatcher, authscope.MustNew(scopes...), leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, &leapmuxv1.InspectWorktreeRemovalRequest{
			Path: linked.WorkingDir, IncludeLiveTabs: true,
		}, w)
		assert.Empty(t, w.responses)
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.PermissionDenied), w.errors[0].code)
	}

	for _, checkout := range []struct {
		path string
		tab  *leapmuxv1.TabIdent
	}{
		{working.WorkingDir, agentTabIdent("working-agent")},
		{linked.WorkingDir, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "linked-terminal"}},
	} {
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, &leapmuxv1.InspectWorktreeRemovalRequest{
			Path: checkout.path, IncludeLiveTabs: true,
		}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		var response leapmuxv1.InspectWorktreeRemovalResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
		require.Len(t, response.GetLiveTabs(), 2)
		require.True(t, slices.ContainsFunc(response.GetLiveTabs(), func(tab *leapmuxv1.TabIdent) bool { return proto.Equal(tab, checkout.tab) }))
		require.True(t, slices.ContainsFunc(response.GetLiveTabs(), func(tab *leapmuxv1.TabIdent) bool { return proto.Equal(tab, file) }))
	}
}

func TestInspectTabsCloseUsesTheFileWorkingCheckoutForPerTabGitFields(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	ctx := t.Context()
	repo := initRepo(t)
	working := createWorktreeForTest(t, svc, repo, "clean-working-checkout")
	linked := createWorktreeForTest(t, svc, repo, "dirty-linked-checkout")
	workingDir := filepath.Join(working.WorkingDir, "subdir")
	require.NoError(t, os.Mkdir(workingDir, 0o700))
	linkedFile := filepath.Join(linked.WorkingDir, "tracked.txt")
	require.NoError(t, os.WriteFile(linkedFile, []byte("local changes\n"), 0o600))
	const fileID = "file-with-separate-checkouts"
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
		UserID: svc.RegisteredBy().String(), TabID: fileID, Payload: fileTabPayload(linkedFile, workingDir),
	}))
	tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: fileID}

	w := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
		Tabs: []*leapmuxv1.TabIdent{tab}, PrepareCheckoutActions: true,
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var response leapmuxv1.InspectTabsCloseResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
	require.Len(t, response.GetCheckouts(), 2)
	for _, checkout := range response.GetCheckouts() {
		require.Len(t, checkout.GetTabs(), 1)
		require.True(t, proto.Equal(tab, checkout.GetTabs()[0]))
		require.NotNil(t, checkout.GetGitState())
		require.Equal(t, checkout.GetBranchName() == "dirty-linked-checkout", checkout.GetGitState().GetHasUncommittedChanges())
	}
	require.Len(t, response.GetItems(), 1)
	item := response.GetItems()[0]
	require.Equal(t, workingDir, item.GetWorkingDir())
	require.Equal(t, "clean-working-checkout", item.GetBranchName())
	require.Equal(t, pathutil.Canonicalize(working.WorkingDir), item.GetWorktreePath())
	require.NotNil(t, item.GetGitState())
	require.False(t, item.GetGitState().GetHasUncommittedChanges())
	require.False(t, item.GetShouldPrompt())
}

func TestInspectTabsCloseRetainsBothCheckoutDependenciesForARetiringFile(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	ctx := t.Context()
	repo := initRepo(t)
	first := createWorktreeForTest(t, svc, repo, "file-working-dir")
	second := createWorktreeForTest(t, svc, repo, "file-content-dir")
	createAgentForPath(t, svc, "agent-in-first", first.WorkingDir)
	subdir := filepath.Join(second.WorkingDir, "subdir")
	require.NoError(t, os.Mkdir(subdir, 0o700))
	createTerminalForPath(t, svc, "terminal-in-second", subdir)
	owner := svc.RegisteredBy().String()
	payload := fileTabPayload(filepath.Join(second.WorkingDir, "tracked.txt"), first.WorkingDir)
	const fileID = "file-on-both-checkouts"
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{UserID: owner, TabID: fileID, Payload: payload}))
	file := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: fileID}
	endpoint := func(tabs ...*leapmuxv1.TabIdent) map[string]*leapmuxv1.TabCloseCheckoutReview {
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
			Tabs: tabs, PrepareCheckoutActions: true,
		}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		var response leapmuxv1.InspectTabsCloseResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
		require.Len(t, response.GetCheckouts(), 2)
		rows := make(map[string]*leapmuxv1.TabCloseCheckoutReview)
		for _, row := range response.GetCheckouts() {
			rows[row.GetCheckoutPath()] = row
		}
		return rows
	}
	tabs := []*leapmuxv1.TabIdent{agentTabIdent("agent-in-first"), {
		TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "terminal-in-second",
	}, file}
	firstPath, secondPath := pathutil.Canonicalize(first.WorkingDir), pathutil.Canonicalize(second.WorkingDir)
	rows := endpoint(tabs...)
	for _, path := range []string{firstPath, secondPath} {
		require.Len(t, rows[path].GetTabs(), 2)
		require.True(t, proto.Equal(file, rows[path].GetTabs()[1]))
		require.NotEmpty(t, rows[path].GetRemovalSelectionId())
	}
	firstSelection := rows[firstPath].GetRemovalSelectionId()

	require.NoError(t, gitutil.Run(ctx, repo, "worktree", "lock", secondPath))
	rows = endpoint(tabs...)
	require.Contains(t, rows[secondPath].GetWorktreeRemovalBlockedReason(), "locked")
	require.Empty(t, rows[secondPath].GetRemovalSelectionId())
	require.NotEmpty(t, rows[firstPath].GetRemovalSelectionId())
	require.NoError(t, gitutil.Run(ctx, repo, "worktree", "unlock", secondPath))

	createAgentForPath(t, svc, "another-workspace-agent", subdir)
	rows = endpoint(tabs...)
	require.Equal(t, checkoutInUse, rows[secondPath].GetDisposition())
	require.NotEmpty(t, rows[firstPath].GetRemovalSelectionId())
	_, err := svc.Queries.CloseAgent(ctx, "another-workspace-agent")
	require.NoError(t, err)

	encoded, err := proto.Marshal(payload)
	require.NoError(t, err)
	// The retirement lifecycle persists this value before removing the payload.
	require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
		UserID: owner, WorkerID: svc.WorkerID, TabID: fileID, TabType: int64(file.GetTabType()),
		RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{},
		RuntimePayload: []byte{}, PublicationResult: []byte{}, State: creationCommitted,
	}))
	_, err = svc.DB.ExecContext(ctx, "UPDATE tab_creations SET teardown_pending = 1, teardown_payload = ? WHERE tab_id = ?", encoded, fileID)
	require.NoError(t, err)
	require.NoError(t, svc.TabPayloads.RevokeRow(ctx, owner, fileID))
	rows = endpoint(tabs...)
	for _, path := range []string{firstPath, secondPath} {
		require.Len(t, rows[path].GetTabs(), 2)
		require.True(t, proto.Equal(file, rows[path].GetTabs()[1]))
		require.Equal(t, checkoutUnverified, rows[path].GetDisposition())
		require.Contains(t, rows[path].GetWorktreeRemovalBlockedReason(), "still stopping")
		require.Empty(t, rows[path].GetRemovalSelectionId())
	}
	w := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, &leapmuxv1.InspectWorktreeRemovalRequest{
		Path: firstPath, RemovalSelectionId: firstSelection,
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var confirm leapmuxv1.InspectWorktreeRemovalResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &confirm))
	require.Contains(t, confirm.GetBlockedReason(), "still stopping")
}

func TestInspectTabsCloseGroupsCaseAliasesWhenTheFilesystemSupportsThem(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	repo := initRepo(t)
	checkout := filepath.Join(t.TempDir(), "CaseAliasCheckout")
	require.NoError(t, gitutil.Run(t.Context(), repo, "worktree", "add", "-b", "case-alias", checkout))
	alias := filepath.Join(filepath.Dir(checkout), "casealiascheckout")
	if _, err := os.Stat(alias); os.IsNotExist(err) {
		t.Skip("the test filesystem distinguishes case")
	} else {
		require.NoError(t, err)
	}
	createAgentForPath(t, svc, "case-original", checkout)
	createTerminalForPath(t, svc, "case-alias", alias)
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
		Tabs: []*leapmuxv1.TabIdent{agentTabIdent("case-original"), {
			TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "case-alias",
		}}, PrepareCheckoutActions: true,
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var response leapmuxv1.InspectTabsCloseResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
	require.Len(t, response.GetCheckouts(), 1)
	require.Len(t, response.GetCheckouts()[0].GetTabs(), 2)
	require.NotEmpty(t, response.GetCheckouts()[0].GetRemovalSelectionId())
}
