package service

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/coder/quartz"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// answersIn asks a side chat about a new agent in dir, and returns the helper that answers. The IDs of the chat and of the
// turn are the ID of the agent.
func (f *sideChatFixture) answersIn(agentID, dir string) *sideChatTestHelper {
	f.t.Helper()
	createAgentForPath(f.t, f.svc, agentID, dir)
	seedSideChatAgentCreation(f.t, f.svc, agentID, "user-1", f.svc.WorkerID, v1.TabType_TAB_TYPE_AGENT)
	question := firstQuestion(agentID, agentID, "question")
	question.AgentId = agentID
	f.mustAsk(question)
	helper, _ := f.nextHelper()
	require.Equal(f.t, dir, helper.opts.WorkingDir)
	return helper
}

// closesAgent closes the tab of an agent. LeapMux deletes no folder with an open tab in it.
func (f *sideChatFixture) closesAgent(agentID string) {
	f.t.Helper()
	_, err := f.svc.Queries.CloseAgent(f.t.Context(), agentID)
	require.NoError(f.t, err)
}

// holdHelpersIn delays the exit of each later helper in dir until the returned function runs.
func (f *sideChatFixture) holdHelpersIn(dir string) (release func()) {
	hold := make(chan struct{})
	release = sync.OnceFunc(func() { close(hold) })
	f.t.Cleanup(release)
	f.prepare = func(h *sideChatTestHelper) error {
		if h.opts.WorkingDir == dir {
			h.holdStop = hold
		}
		return nil
	}
	return release
}

// runsInBackground calls remove in the background, and gives its result.
func runsInBackground(remove func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- remove() }()
	return done
}

// awaitDeletion waits for a result of a deletion, which runs Git and can be slow.
func awaitDeletion[T any](t *testing.T, result <-chan T, what string) (got T) {
	t.Helper()
	select {
	case got = <-result:
	case <-testutil.WallClockContext(t).Done():
		require.FailNow(t, what)
	}
	return got
}

const sideChatFolderSentence = "LeapMux started to delete the folder of the agent, so the answer was stopped."

// Windows deletes no folder that a program works in, so each deletion waits for the exit of the helper.
func TestEachFolderDeletionStopsTheSideChatsInIt(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(t *testing.T, f *sideChatFixture) (folder string, remove func() error){
		"a worktree": func(t *testing.T, f *sideChatFixture) (string, func() error) {
			folder := addLinkedWorktree(t, initRepo(t), "old")
			return folder, func() error {
				_, err := f.svc.removeGitWorktree(t.Context(), &v1.RemoveGitWorktreeRequest{Path: folder})
				return err
			}
		},
		"a worktree that moves to its trash": func(t *testing.T, f *sideChatFixture) (string, func() error) {
			folder := addLinkedWorktree(t, initRepo(t), "old")
			return folder, func() error {
				_, err := f.svc.removeLinkedWorktree(t.Context(), worktreeRemoval{path: folder, keepBranch: true, trash: folder + "-trash"})
				return err
			}
		},
		"a worktree that the user reviewed": func(t *testing.T, f *sideChatFixture) (string, func() error) {
			folder := addLinkedWorktree(t, initRepo(t), "old")
			info, err := queryGitPathInfo(t.Context(), folder)
			require.NoError(t, err)
			request := &v1.RemoveReviewedWorktreeRequest{Path: folder, RemovalSelectionId: storeWorktreeRemovalTestSelection(t, f.svc, f.svc.RegisteredBy(), info)}
			return folder, func() error {
				result := f.svc.removeReviewedWorktree(t.Context(), userCaller(), request, folder)
				if result.GetOutcome() != v1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED {
					return errors.New(result.GetErrorHint())
				}
				return nil
			}
		},
		"the worktree of the last tab": func(t *testing.T, f *sideChatFixture) (string, func() error) {
			folder := addLinkedWorktree(t, initRepo(t), "old")
			worktreeID, err := f.svc.ensureTrackedWorktree(t.Context(), folder)
			require.NoError(t, err)
			createTerminalForPath(t, f.svc, "last-tab", folder)
			f.svc.registerTabForWorktree(worktreeID, v1.TabType_TAB_TYPE_TERMINAL, "last-tab")
			t.Cleanup(func() {
				// A failed test leaves side chats that answer, and the drain waits for them.
				f.svc.sideChats.cancelAll(errSideChatStopped)
				drainAllInFlight(f.svc)
			})
			return folder, func() error {
				request := &v1.CloseTabRequest{
					Tab: &v1.TabIdent{TabType: v1.TabType_TAB_TYPE_TERMINAL, TabId: "last-tab"}, CloseId: uuid.NewString(),
					WorktreeAction: v1.WorktreeAction_WORKTREE_ACTION_REMOVE,
				}
				dispatchWithCaller(f.d, userCaller(), rpc.WorkerTabServiceCloseTabProcedure, request, newTestWriter())
				result, err := f.svc.closeOutcomes.wait(t.Context(), request.GetCloseId())
				if err == nil && result.GetWorktreeRemoval() != v1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED {
					err = errors.New(result.GetFailureMessage() + ": " + result.GetFailureDetail())
				}
				return err
			}
		},
		"a scratch folder": func(t *testing.T, f *sideChatFixture) (string, func() error) {
			scratchID, folder := newScratchFolder(t, f.svc)
			require.NoError(t, os.WriteFile(filepath.Join(folder, "notes.md"), []byte("notes"), 0o600))
			return folder, func() error { return f.svc.removeScratch(t.Context(), f.svc.RegisteredBy(), scratchID) }
		},
		"the empty scratch folder of a refused tab": func(t *testing.T, f *sideChatFixture) (string, func() error) {
			scratchID, folder := newScratchFolder(t, f.svc)
			stored, err := f.svc.readScratchFolder(t.Context(), f.svc.RegisteredBy(), scratchID)
			require.NoError(t, err)
			return folder, func() error { return f.svc.removeUnusedScratchWith(t.Context(), stored, removeEmptyScratchFolder) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSideChatFixture(t)
			folder, remove := prepare(t, f)
			release := f.holdHelpersIn(folder)
			helper := f.answersIn("reader", folder)
			other := f.answersIn("other", t.TempDir())
			helper.write("partial")
			f.closesAgent("reader")

			done := runsInBackground(remove)
			awaitDeletion(t, helper.launch.Done(), "the deletion did not stop the side chat")
			turn := f.awaitEnd("reader")
			assert.Equal(t, sideChatFailed, turn.State)
			assert.Equal(t, sideChatFolderSentence, turn.Failure)
			assert.Equal(t, "partial", turn.Answer)
			assert.DirExists(t, folder, "the folder stays until the helper exits")
			assert.Empty(t, done, "the deletion does not wait for the helper")

			release()
			require.NoError(t, awaitDeletion(t, done, "the deletion did not end"))
			assert.True(t, helper.IsStopped())
			assert.NoDirExists(t, folder)
			require.NoError(t, other.launch.Err(), "a side chat in another folder continues")
			other.answer(t, "answer")
			assert.Equal(t, sideChatAnswered, f.awaitEnd("other").State)
		})
	}
}

// A refused deletion deletes nothing, so the answer must continue.
func TestARefusedFolderDeletionStopsNoSideChat(t *testing.T) {
	t.Parallel()
	f := newSideChatFixture(t)
	worktree := addLinkedWorktree(t, initRepo(t), "old")
	require.NoError(t, os.WriteFile(filepath.Join(worktree, "new.txt"), []byte("work"), 0o600))
	scratchID, scratch := newScratchFolder(t, f.svc)
	inWorktree, inScratch := f.answersIn("in-worktree", worktree), f.answersIn("in-scratch", scratch)
	f.closesAgent("in-worktree")

	_, err := f.svc.removeGitWorktree(t.Context(), &v1.RemoveGitWorktreeRequest{Path: worktree})
	_, needsForce := errors.AsType[*worktreeForceRequiredError](err)
	require.True(t, needsForce, "%v", err)
	// The agent in the scratch folder is still open.
	_, inUse := errors.AsType[*folderInUseError](f.svc.removeScratch(t.Context(), f.svc.RegisteredBy(), scratchID))
	require.True(t, inUse)

	for id, helper := range map[string]*sideChatTestHelper{"in-worktree": inWorktree, "in-scratch": inScratch} {
		require.NoError(t, helper.launch.Err())
		helper.answer(t, "answer")
		assert.Equal(t, sideChatAnswered, f.awaitEnd(id).State)
	}
}

// waitsForHelper starts remove, and returns when it waits for the exit of a helper.
func (f *sideChatFixture) waitsForHelper(clock *quartz.Mock, remove func() error) <-chan error {
	f.t.Helper()
	ctx := testutil.WallClockContext(f.t)
	trap := clock.Trap().AfterFunc(sideChatExitTag)
	defer trap.Close()
	done := runsInBackground(remove)
	trap.MustWait(ctx).MustRelease(ctx)
	return done
}

func TestAFolderStaysWhileItsSideChatDoesNotExit(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	f := newSideChatFixture(t, withClock(clock))
	repo := initRepo(t)
	folder := addLinkedWorktree(t, repo, "old")
	release := f.holdHelpersIn(folder)
	f.answersIn("reader", folder)
	f.closesAgent("reader")
	remove := func() error {
		_, err := f.svc.removeGitWorktree(t.Context(), &v1.RemoveGitWorktreeRequest{Path: folder})
		return err
	}

	done := f.waitsForHelper(clock, remove)
	clock.Advance(sideChatExitWait).MustWait(testutil.DeadlineContext(t))
	inUse, ok := errors.AsType[*folderInUseError](awaitDeletion(t, done, "the wait has no limit"))
	require.True(t, ok, "a caller can try again")
	assert.Equal(t, "a side chat in this folder is still stopping", inUse.Error())
	assert.Equal(t, "old", git(t, folder, "branch", "--show-current"), "the worktree still works")

	release()
	require.NoError(t, remove())
	assert.NoDirExists(t, folder)
}

// The wait can take seconds, and somebody can commit in the folder in this time.
func TestAFolderThatChangesWhileItsSideChatExitsStays(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	f := newSideChatFixture(t, withClock(clock))
	folder := addLinkedWorktree(t, initRepo(t), "old")
	release := f.holdHelpersIn(folder)
	f.answersIn("reader", folder)
	f.closesAgent("reader")

	done := f.waitsForHelper(clock, func() error {
		_, err := f.svc.removeGitWorktree(t.Context(), &v1.RemoveGitWorktreeRequest{Path: folder, Force: true})
		return err
	})
	commitIn(t, folder, "late.txt")
	release()
	require.ErrorIs(t, awaitDeletion(t, done, "the deletion did not end"), errSelectedWorktreeChanged)
	assert.FileExists(t, filepath.Join(folder, "late.txt"))
}

// The turn ends before its helper does, and the helper holds the folder until its exit.
func TestAFolderDeletionWaitsForAHelperThatAnswered(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	f := newSideChatFixture(t, withClock(clock))
	scratchID, folder := newScratchFolder(t, f.svc)
	release := f.holdHelpersIn(folder)
	f.answersIn("reader", folder).answer(t, "answer")
	f.awaitEnd("reader")
	f.closesAgent("reader")

	done := f.waitsForHelper(clock, func() error { return f.svc.removeScratch(t.Context(), f.svc.RegisteredBy(), scratchID) })
	assert.DirExists(t, folder)
	release()
	require.NoError(t, awaitDeletion(t, done, "the deletion did not end"))
	assert.NoDirExists(t, folder)
	assert.Equal(t, sideChatAnswered, f.turn("reader").State, "the answer was complete")
}

// The agent can close between its check and the admission, and LeapMux can look for the side chats of its folder in this
// time. A helper that starts later would then stay in the folder, so none may start.
func TestSideChatStartsNoHelperForAnAgentThatClosedMeanwhile(t *testing.T) {
	t.Parallel()
	// This query is the end of the check.
	option, next := justBefore("GetRootAgentID")
	f := newSideChatFixture(t, option)
	closes := func() { f.closesAgent("source") }
	next.Store(&closes)

	f.refused(firstQuestion("chat", "turn", "question"), codes.FailedPrecondition, "the selected agent cannot answer in a side chat")
	require.Nil(t, next.Load(), "the agent closed during the check")
	assert.Zero(t, f.starts.Load())
	assert.Zero(t, f.count("side_chats"))
	assert.Empty(t, f.svc.sideChats.runs)
	assert.Empty(t, f.svc.sideChats.helpers, "nothing is left to wait for")
}

func TestStopSideChatsInComparesTheFolders(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		dir   func(t *testing.T, folder string) string
		stops bool
	}{
		"the folder itself": {stops: true, dir: func(_ *testing.T, folder string) string { return folder }},
		"a folder below": {stops: true, dir: func(t *testing.T, folder string) string {
			below := filepath.Join(folder, "packages", "app")
			require.NoError(t, os.MkdirAll(below, 0o700))
			return below
		}},
		"a link to the folder": {stops: true, dir: func(t *testing.T, folder string) string {
			link := filepath.Join(t.TempDir(), "link")
			require.NoError(t, os.Symlink(folder, link))
			return link
		}},
		"a folder that starts with the same name": {dir: func(t *testing.T, folder string) string {
			require.NoError(t, os.Mkdir(folder+"-2", 0o700))
			return folder + "-2"
		}},
		"the folder above": {dir: func(_ *testing.T, folder string) string { return filepath.Dir(folder) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSideChatFixture(t)
			folder, err := nativeDirectory(t.TempDir())
			require.NoError(t, err)
			folder = filepath.Join(folder, "old")
			require.NoError(t, os.Mkdir(folder, 0o700))
			helper := f.answersIn("reader", tc.dir(t, folder))
			checks := 0
			require.NoError(t, f.svc.stopSideChatsIn(t.Context(), folder, func() error { checks++; return nil }))
			if !tc.stops {
				require.NoError(t, helper.launch.Err())
				assert.Equal(t, 1, checks)
				helper.answer(t, "answer")
				assert.Equal(t, sideChatAnswered, f.awaitEnd("reader").State)
				return
			}
			assert.True(t, helper.IsStopped())
			assert.Equal(t, 2, checks, "the check runs again after the wait")
			assert.Equal(t, sideChatFolderSentence, f.awaitEnd("reader").Failure)
		})
	}
}
