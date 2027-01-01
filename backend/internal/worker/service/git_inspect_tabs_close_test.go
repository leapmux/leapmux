package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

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

func inspectTabsCloseViaRPC(t *testing.T, dispatcher testRPCDispatcher, tabs []*leapmuxv1.TabIdent) *leapmuxv1.InspectTabsCloseResponse {
	t.Helper()
	w := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{Tabs: tabs}, w)
	return decodeResponse(t, w, &leapmuxv1.InspectTabsCloseResponse{})
}

func TestInspectTabsCloseRespectsOwnerAndFileReferencesInPrimaryCheckout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		otherOwner      bool
		wantDisposition leapmuxv1.TabCloseCheckoutDisposition
	}{
		{"previous owner's working directory", true, checkoutReview},
		{"current owner's file link", false, checkoutInUse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, dispatcher, _ := setupTestService(t)
			primary, other := initRepo(t), initRepo(t)
			closing := agentTabIdent("closing-agent")
			createAgentForPath(t, svc, closing.GetTabId(), primary)
			require.NoError(t, os.WriteFile(filepath.Join(primary, "local.txt"), []byte("work\n"), 0o600))
			owner, working, linked := svc.RegisteredBy().String(), other, primary
			if tc.otherOwner {
				owner, working, linked = "previous-owner", primary, other
			}
			require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
				UserID: owner, TabID: "surviving-file", Payload: fileTabPayload(filepath.Join(linked, "tracked.txt"), working),
			}))

			response := inspectTabsCloseViaRPC(t, dispatcher, []*leapmuxv1.TabIdent{closing})
			require.Len(t, response.GetCheckouts(), 1)
			row := response.GetCheckouts()[0]
			assert.Equal(t, pathutil.Canonicalize(primary), row.GetCheckoutPath())
			assert.Equal(t, tc.wantDisposition, row.GetDisposition())
			assert.True(t, proto.Equal(closing, row.GetTabs()[0]))
			if tc.otherOwner {
				// The previous owner's directory no longer holds the checkout open, so the
				// close reviews the dirty state of the closing agent.
				assert.True(t, row.GetGitState().GetHasUncommittedChanges())
			}
		})
	}
}

// A regular checkout stays in use while any tab outside the close still
// refers to it, whichever owner holds that tab and whichever of its two
// directories lies in the checkout.
func TestInspectTabsCloseCountsEverySurvivingPhysicalReference(t *testing.T) {
	t.Parallel()
	// Each case gets its own Worker and its own checkouts, so the tabs of one
	// case never keep a checkout of another case in use.
	newFixture := func(t *testing.T) struct {
		svc        *Service
		dispatcher testRPCDispatcher
		primary    string
		linked     string
		other      string
	} {
		svc, dispatcher, _ := setupTestService(t)
		primary := initRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(primary, "uncommitted.txt"), []byte("work\n"), 0o600))
		return struct {
			svc        *Service
			dispatcher testRPCDispatcher
			primary    string
			linked     string
			other      string
		}{
			svc, dispatcher, primary,
			createWorktreeForTest(t, svc, primary, "foreign-reference").WorkingDir,
			createWorktreeForTest(t, svc, primary, "file-working-directory").WorkingDir,
		}
	}
	register := func(t *testing.T, svc *Service, user, id, file, working string) *leapmuxv1.TabIdent {
		require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
			UserID: user, TabID: id, Payload: fileTabPayload(file, working),
		}))
		return &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: id}
	}
	rows := func(t *testing.T, dispatcher testRPCDispatcher, tabs ...*leapmuxv1.TabIdent) map[string]*leapmuxv1.TabCloseCheckoutReview {
		byPath := map[string]*leapmuxv1.TabCloseCheckoutReview{}
		for _, row := range inspectTabsCloseViaRPC(t, dispatcher, tabs).GetCheckouts() {
			byPath[row.GetCheckoutPath()] = row
		}
		return byPath
	}
	members := func(row *leapmuxv1.TabCloseCheckoutReview) []string {
		ids := make([]string, 0, len(row.GetTabs()))
		for _, tab := range row.GetTabs() {
			ids = append(ids, tab.GetTabId())
		}
		return ids
	}

	t.Run("an ownerless terminal keeps the checkout in use", func(t *testing.T) {
		f := newFixture(t)
		closing := agentTabIdent("closing-with-terminal")
		createAgentForPath(t, f.svc, closing.GetTabId(), f.primary)
		createTerminalForPath(t, f.svc, "ownerless-terminal", f.primary)

		row := rows(t, f.dispatcher, closing)[pathutil.Canonicalize(f.primary)]

		require.NotNil(t, row)
		assert.Equal(t, checkoutInUse, row.GetDisposition())
	})

	t.Run("a foreign File is the last reference to a linked checkout", func(t *testing.T) {
		f := newFixture(t)
		closing := agentTabIdent("closing-with-foreign-file")
		createAgentForPath(t, f.svc, closing.GetTabId(), f.linked)
		register(t, f.svc, "previous-owner", "foreign-file", filepath.Join(f.linked, "tracked.txt"), f.linked)

		row := rows(t, f.dispatcher, closing)[pathutil.Canonicalize(f.linked)]

		require.NotNil(t, row)
		assert.Equal(t, checkoutInUse, row.GetDisposition())
		assert.Empty(t, row.GetRemovalSelectionId())
	})

	t.Run("a File that works in one checkout and reads another keeps both in use", func(t *testing.T) {
		f := newFixture(t)
		closing := agentTabIdent("closing-with-split-file")
		createAgentForPath(t, f.svc, closing.GetTabId(), f.primary)
		file := register(t, f.svc, f.svc.RegisteredBy().String(), "split-file", filepath.Join(f.primary, "tracked.txt"), f.other)

		primaryRow := rows(t, f.dispatcher, closing)[pathutil.Canonicalize(f.primary)]

		require.NotNil(t, primaryRow)
		assert.Equal(t, checkoutInUse, primaryRow.GetDisposition())

		// The File joins the close. Its link is the primary checkout's last reference.
		response := inspectTabsCloseViaRPC(t, f.dispatcher, []*leapmuxv1.TabIdent{closing, file})
		closedRows := map[string]*leapmuxv1.TabCloseCheckoutReview{}
		for _, row := range response.GetCheckouts() {
			closedRows[row.GetCheckoutPath()] = row
		}
		reviewed := closedRows[pathutil.Canonicalize(f.primary)]
		require.NotNil(t, reviewed)
		assert.Equal(t, checkoutReview, reviewed.GetDisposition())
		assert.Equal(t, []string{closing.GetTabId(), file.GetTabId()}, members(reviewed))
		var item *leapmuxv1.TabCloseInspection
		for _, candidate := range response.GetItems() {
			if candidate.GetTab().GetTabId() == file.GetTabId() {
				item = candidate
			}
		}
		require.NotNil(t, item)
		// The per-tab fields describe the File's own working checkout.
		assert.Equal(t, f.other, item.GetWorkingDir())
		assert.Equal(t, pathutil.Canonicalize(f.other), item.GetWorktreePath())
		assert.True(t, item.GetIsWorktree())
	})
}

func TestInspectTabsCloseListsEachTabIdentityOnce(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	ctx := t.Context()
	repo := initRepo(t)
	linked := createWorktreeForTest(t, svc, repo, "membership-linked")
	for _, name := range []string{"notes", "src"} {
		require.NoError(t, os.Mkdir(filepath.Join(linked.WorkingDir, name), 0o700))
	}
	notes := filepath.Join(linked.WorkingDir, "notes", "tracked.txt")
	require.NoError(t, os.WriteFile(notes, []byte("notes\n"), 0o600))
	createAgentForPath(t, svc, "shared", linked.WorkingDir)
	createAgentForPath(t, svc, "z-agent", linked.WorkingDir)
	createTerminalForPath(t, svc, "a-terminal", linked.WorkingDir)
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
		UserID: svc.RegisteredBy().String(), TabID: "shared",
		// Both directories of this File lie in the linked checkout.
		Payload: fileTabPayload(notes, filepath.Join(linked.WorkingDir, "src")),
	}))
	sharedAgent := agentTabIdent("shared")
	zAgent := agentTabIdent("z-agent")
	terminal := terminalTabIdent("a-terminal")
	sharedFile := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "shared"}

	// The request repeats two identifiers, and an Agent and a File share one ID.
	response := inspectTabsCloseViaRPC(t, dispatcher, []*leapmuxv1.TabIdent{
		sharedFile, terminal, zAgent, sharedFile, sharedAgent, terminal,
	})
	require.Len(t, response.GetCheckouts(), 1)
	members := make([]string, 0, 4)
	for _, tab := range response.GetCheckouts()[0].GetTabs() {
		members = append(members, fmt.Sprintf("%d %s", tab.GetTabType(), tab.GetTabId()))
	}
	// A linked checkout that completes its review lists each identity once, by type and then by ID.
	assert.Equal(t, []string{"1 shared", "1 z-agent", "2 a-terminal", "3 shared"}, members)
}

// BenchmarkCloseCheckoutGroupAddTab measures the membership insert of one
// checkout at increasing sizes. The cost must grow with the member count, not
// with its square, because a close request lists every tab of a Worker.
func BenchmarkCloseCheckoutGroupAddTab(b *testing.B) {
	for _, size := range []int{16, 256, 4096} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			idents := make([]*leapmuxv1.TabIdent, size)
			for i := range idents {
				idents[i] = agentTabIdent(strconv.Itoa(i))
			}
			b.ResetTimer()
			for range b.N {
				group := &closeCheckoutGroup{
					row:      &leapmuxv1.TabCloseCheckoutReview{},
					seenTabs: make(map[tabTypeIDKey]struct{}, size),
				}
				for _, ident := range idents {
					group.addTab(ident)
				}
			}
		})
	}
}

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
	item := resp.GetItems()[0]
	assert.False(t, item.GetShouldPrompt())
	// The hint carries Git's own diagnostic, so a caller can tell a damaged
	// checkout from a tab that has no checkout at all. The wording depends on the
	// Git version: 2.53 prints the second form, and 2.56 prints the first.
	assert.Regexp(t, `fatal: (gitfile does not point to a valid repository|not a git repository: /nonexistent/leapmux/gitdir)`,
		item.GetErrorHint())
	assert.Nil(t, item.GetGitState())
	assert.Empty(t, resp.GetCheckouts())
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

	unauthorized := newTestWriter()
	dispatchScoped(dispatcher, authscope.MustNew(leapmuxv1.Scope_SCOPE_GIT_READ, leapmuxv1.Scope_SCOPE_GIT_WRITE),
		leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
			Tabs: []*leapmuxv1.TabIdent{tab}, PrepareCheckoutActions: true,
		}, unauthorized)
	require.Empty(t, unauthorized.responses)
	require.Len(t, unauthorized.errors, 1)
	require.Equal(t, int32(codes.PermissionDenied), unauthorized.errors[0].code)
	assert.Contains(t, unauthorized.errors[0].message, "file:read")

	w := newTestWriter()
	dispatchScoped(dispatcher, authscope.MustNew(leapmuxv1.Scope_SCOPE_GIT_READ, leapmuxv1.Scope_SCOPE_FILE_READ),
		leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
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
		// A read-only caller prepares no removal.
		assert.Empty(t, checkout.GetRemovalSelectionId())
	}
	require.Len(t, response.GetItems(), 1)
	item := response.GetItems()[0]
	require.Equal(t, workingDir, item.GetWorkingDir())
	require.Equal(t, "clean-working-checkout", item.GetBranchName())
	require.Equal(t, pathutil.Canonicalize(working.WorkingDir), item.GetWorktreePath())
	require.NotNil(t, item.GetGitState())
	require.False(t, item.GetGitState().GetHasUncommittedChanges())
	require.False(t, item.GetShouldPrompt())

	// A caller without File access may still review an Agent. The File that uses
	// the Agent's checkout keeps that checkout in use, and the reply lists no File.
	createAgentForPath(t, svc, "agent-in-linked", linked.WorkingDir)
	agentOnly := newTestWriter()
	dispatchScoped(dispatcher, authscope.MustNew(leapmuxv1.Scope_SCOPE_GIT_READ, leapmuxv1.Scope_SCOPE_AGENT_WRITE),
		leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
			Tabs: []*leapmuxv1.TabIdent{agentTabIdent("agent-in-linked")},
		}, agentOnly)
	require.Empty(t, agentOnly.errors)
	require.Len(t, agentOnly.responses, 1)
	var agentResponse leapmuxv1.InspectTabsCloseResponse
	require.NoError(t, proto.Unmarshal(agentOnly.responses[0].GetPayload(), &agentResponse))
	require.Len(t, agentResponse.GetCheckouts(), 1)
	inUse := agentResponse.GetCheckouts()[0]
	assert.Equal(t, pathutil.Canonicalize(linked.WorkingDir), inUse.GetCheckoutPath())
	assert.Equal(t, checkoutInUse, inUse.GetDisposition())
	assert.Equal(t, []string{"agent-in-linked"}, tabIDsOf(inUse.GetTabs()))
}

// Git's stderr can end in a multi-byte character or hold an invalid byte. A
// diagnostic that reaches a protobuf string must be valid UTF-8 inside the
// detail cap, or the whole response fails to serialize.
func TestInspectTabsCloseKeepsGitDiagnosticsValidUTF8(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The Git launcher is a POSIX script")
	}
	// The error wrapper adds 30 bytes, so the first byte of `é` sits at index 158
	// and the last byte at the cap.
	ascii := strings.Repeat("m", 128)
	for _, tc := range []struct {
		name     string
		launcher string
		blocking bool
	}{
		{
			name:     "a comparison failure that ends in a multi-byte rune",
			launcher: `*" rev-list --count "*) printf '` + ascii + `é!' >&2; exit 23 ;;`,
		},
		{
			name:     "a blocking failure that holds an invalid byte",
			launcher: `*" ls-files --stage "*) printf 'fatal: bad \377 object\n' >&2; exit 128 ;;`,
			blocking: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, dispatcher, _ := setupTestService(t)
			dir := initRepo(t)
			remote := t.TempDir()
			initBareRepo(t, remote)
			run(t, dir, "git", "remote", "add", "origin", remote)
			run(t, dir, "git", "push", "-u", "origin", "main")
			require.NoError(t, os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("dirty\n"), 0o644))
			tab := agentTabIdent("diagnostic-agent")
			createAgentForPath(t, svc, tab.GetTabId(), dir)
			t.Setenv("LEAPMUX_TEST_ORIGINAL_GIT_PATH", os.Getenv("PATH"))
			putGitLauncherOnPath(t, "#!/bin/sh\nexport PATH=\"$LEAPMUX_TEST_ORIGINAL_GIT_PATH\"\ncase \" $* \" in\n  "+
				tc.launcher+"\n  *) exec \"$REAL_GIT\" \"$@\" ;;\nesac\n")

			response := inspectTabsCloseViaRPC(t, dispatcher, []*leapmuxv1.TabIdent{tab})

			_, err := proto.Marshal(response)
			require.NoError(t, err, "the response must serialize")
			require.Len(t, response.GetCheckouts(), 1)
			require.Len(t, response.GetItems(), 1)
			row, item := response.GetCheckouts()[0], response.GetItems()[0]
			texts := map[string]string{
				"checkout error hint":  row.GetErrorHint(),
				"checkout push reason": row.GetPushUnavailableReason(),
				"item error hint":      item.GetErrorHint(),
				"item advisory":        item.GetAdvisoryHint(),
			}
			for name, text := range texts {
				assert.True(t, utf8.ValidString(text), "%s must be valid UTF-8: %q", name, text)
			}
			if tc.blocking {
				assert.Equal(t, checkoutUnverified, row.GetDisposition())
				assert.Contains(t, row.GetErrorHint(), "bad \uFFFD object")
				assert.Contains(t, item.GetErrorHint(), "bad \uFFFD object")
				return
			}
			// The checkout and its tab report the same failed comparison.
			assert.NotEqual(t, leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_UNSPECIFIED,
				row.GetGitState().GetComparison().GetUnavailable())
			assert.Equal(t, row.GetGitState().GetComparison(), item.GetGitState().GetComparison())
			const advisory = "could not check for unpushed commits before closing: "
			require.True(t, strings.HasPrefix(item.GetAdvisoryHint(), advisory), item.GetAdvisoryHint())
			detail := strings.TrimPrefix(item.GetAdvisoryHint(), advisory)
			// The detail keeps whole runes only and stays within the cap.
			assert.Len(t, detail, maxDegradedHintDetail)
			assert.True(t, strings.HasSuffix(detail, strings.Repeat("m", 127)+"…"), detail)
		})
	}
}

// One slow checkout must not delay the review of the others. Each review waits
// here for a second one, so a sequential review times out.
func TestInspectTabsCloseReviewsCheckoutsConcurrently(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	repo := initRepo(t)
	var tabs []*leapmuxv1.TabIdent
	var want []string
	for _, name := range []string{"review-a", "review-b"} {
		worktree := createWorktreeForTest(t, svc, repo, name)
		createAgentForPath(t, svc, name, worktree.WorkingDir)
		tabs = append(tabs, agentTabIdent(name))
		want = append(want, pathutil.Canonicalize(worktree.WorkingDir))
	}
	slices.Sort(want)
	var arrived sync.WaitGroup
	arrived.Add(len(tabs))
	both := make(chan struct{})
	go func() { arrived.Wait(); close(both) }()
	var mu sync.Mutex
	seen := map[string]bool{}
	svc.worktreeLifecycle.mounts = func(top string) (checkoutMounts, error) {
		mu.Lock()
		first := !seen[top]
		seen[top] = true
		mu.Unlock()
		if first {
			arrived.Done()
		}
		select {
		case <-both:
			return readCheckoutMounts(top)
		case <-time.After(20 * time.Second):
			return checkoutMounts{}, errors.New("the other checkout review did not start")
		}
	}

	response := inspectTabsCloseViaRPC(t, dispatcher, tabs)

	var paths []string
	for _, row := range response.GetCheckouts() {
		paths = append(paths, row.GetCheckoutPath())
		assert.Equal(t, checkoutReview, row.GetDisposition(), row.GetErrorHint())
		assert.Len(t, row.GetTabs(), 1)
	}
	assert.Equal(t, want, paths, "the reply keeps the order of the paths")
}

func TestInspectTabsCloseSkipTreeWalk(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "skip-walk")
	outer := createWorktreeForTest(t, svc, repo, "skip-walk-outer")
	createAgentForPath(t, svc, "skip-walk-agent", worktree.WorkingDir)
	createAgentForPath(t, svc, "skip-walk-outer-agent", outer.WorkingDir)
	nested := filepath.Join(worktree.WorkingDir, "nested")
	require.NoError(t, os.Mkdir(nested, 0o700))
	run(t, nested, "git", "init")
	run(t, repo, "git", "worktree", "add", "-b", "skip-walk-inner", filepath.Join(outer.WorkingDir, "inner"))
	require.NoError(t, os.WriteFile(filepath.Join(worktree.WorkingDir, "tracked.txt"), []byte("changed\n"), 0o600))

	review := func(tab string, skip bool) *leapmuxv1.TabCloseCheckoutReview {
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
			Tabs: []*leapmuxv1.TabIdent{agentTabIdent(tab)}, SkipTreeWalk: skip,
		}, w)
		response := decodeResponse(t, w, &leapmuxv1.InspectTabsCloseResponse{})
		require.Len(t, response.GetCheckouts(), 1)
		return response.GetCheckouts()[0]
	}
	reasons := func(row *leapmuxv1.TabCloseCheckoutReview) string {
		return strings.Join(row.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons(), "; ")
	}

	full, quick := review("skip-walk-agent", false), review("skip-walk-agent", true)
	assert.Contains(t, reasons(full), "nested")
	assert.NotContains(t, reasons(quick), "nested", "only the walk finds the nested repository")
	full.WorktreeRemovalVerdict, quick.WorktreeRemovalVerdict = nil, nil
	assert.True(t, proto.Equal(full, quick), "everything outside the removal verdict is the same:\n%v\n%v", full, quick)
	assert.True(t, quick.GetGitState().GetHasUncommittedChanges())

	// Git lists a linked worktree, so this block needs no walk.
	assert.Contains(t, review("skip-walk-outer-agent", true).GetWorktreeRemovalVerdict().GetBlockedReason(), "contains another worktree")

	w := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
		Tabs: []*leapmuxv1.TabIdent{agentTabIdent("skip-walk-agent")}, SkipTreeWalk: true, PrepareCheckoutActions: true,
	}, w)
	require.Empty(t, w.responses)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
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
	require.Contains(t, rows[secondPath].GetWorktreeRemovalVerdict().GetBlockedReason(), "locked")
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
		require.Contains(t, rows[path].GetWorktreeRemovalVerdict().GetBlockedReason(), "still stopping")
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

func tabIDsOf(tabs []*leapmuxv1.TabIdent) []string {
	ids := make([]string, 0, len(tabs))
	for _, tab := range tabs {
		ids = append(ids, tab.GetTabId())
	}
	return ids
}
