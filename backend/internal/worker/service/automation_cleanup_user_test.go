package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

// oldRunWithFolder returns a finished run with a worktree or a scratch folder. The next cleanup deletes it.
func oldRunWithFolder(t *testing.T, scratch bool) (f *cleanupFixture, run db.AutomationRun, folder string) {
	t.Helper()
	spec := scratchSpec()
	if !scratch {
		spec = worktreeSpec(pathutil.Canonicalize(initRepo(t)), "")
	}
	f = newCleanupFixture(t, spec)
	f.keeps(t, 1)
	run = f.runs(t, "r001")
	f.finished(t, "newer")
	return f, run, requireAgentRow(t, f.svc, run.AgentID).WorkingDir
}

func nameOfFolder(scratch bool) string {
	if scratch {
		return "scratch"
	}
	return "worktree"
}

// pinsFolder pins a folder in the sidebar. The Hub forgets the pin with the returned function.
func (f *cleanupFixture) pinsFolder(t *testing.T, folder string) (unpin func()) {
	t.Helper()
	pinID := id.Generate()
	f.svc.ReserveCheckoutPin = func(context.Context) (*leapmuxv1.ReserveCheckoutPinResponse, error) {
		return &leapmuxv1.ReserveCheckoutPinResponse{PinId: pinID, OwnerUserId: "user-1"}, nil
	}
	w := newTestWriter()
	dispatch(f.d, leapmuxv1connect.WorkerPrivateServicePrepareCheckoutPinProcedure, &leapmuxv1.PrepareCheckoutPinRequest{Path: folder}, w)
	requireNoRejection(t, w)
	return func() {
		f.svc.CheckPinRetirement = func(context.Context, []string) (*leapmuxv1.CheckPinRetirementResponse, error) {
			return &leapmuxv1.CheckPinRetirementResponse{OwnerUserId: "user-1", RetiredPinIds: []string{pinID}}, nil
		}
		require.NoError(t, f.svc.ReconcileCheckoutPins(t.Context()))
	}
}

const (
	noAnswer      = leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED
	keepsAnswer   = leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP
	removesAnswer = leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE
)

// closesTab closes a tab as the app does. answer is what the user said about the worktree.
func (f *cleanupFixture) closesTab(t *testing.T, caller channel.Caller, tab *leapmuxv1.TabIdent, answer leapmuxv1.WorktreeAction) {
	t.Helper()
	f.hub.closes(tab)
	request := &leapmuxv1.CloseTabRequest{Tab: tab, WorktreeAction: answer}
	result := startCloseAs(t, f.d, t.Context(), caller, request).wait(t, f.svc)
	require.Equal(t, teardownConfirmed, result.GetTeardownState())
}

func (f *cleanupFixture) opensFile(t *testing.T, tabID, folder, name string) {
	t.Helper()
	require.NoError(t, f.svc.Queries.InsertWorkerTabPayload(t.Context(), db.InsertWorkerTabPayloadParams{
		UserID: "user-1", TabID: tabID, TabType: int64(leapmuxv1.TabType_TAB_TYPE_FILE),
		Payload: mustMarshalFilePayload(filepath.Join(folder, name), folder), WorkingDir: folder,
	}))
	f.hub.has(fileTabIdent(tabID))
}

// The user pins the folder of a run, or a folder in it, in the sidebar. The run stays as one with a pinned tab does, and
// after the unpin, the next cleanup takes it.
func TestAutomationCleanup_APinnedFolder(t *testing.T) {
	t.Parallel()
	for _, scratch := range []bool{false, true} {
		for _, inside := range []string{"", "sub"} {
			t.Run(nameOfFolder(scratch)+"/"+inside, func(t *testing.T) {
				t.Parallel()
				f, run, folder := oldRunWithFolder(t, scratch)
				require.NoError(t, os.MkdirAll(filepath.Join(folder, inside), 0o755))
				pinned := folder
				if inside != "" && scratch {
					pinned = filepath.Join(folder, inside) // The app pins a checkout as a whole.
				}
				unpin := f.pinsFolder(t, pinned)
				f.cleansUp(t)
				assert.DirExists(t, folder)
				assert.Equal(t, run, f.byID(t, run.ID), "the run counts as kept")
				assert.True(t, f.agentIsOpen(t, run.AgentID))

				// With the kept run, 2 runs are left. So a newer one goes and not this one.
				f.finished(t, "newest")
				f.cleansUp(t)
				assert.Equal(t, []string{"newer"}, f.cleaned(t))

				unpin()
				f.cleansUp(t)
				assert.NoDirExists(t, folder)
				assert.Equal(t, []string{run.ID, "newer"}, f.cleaned(t))
			})
		}
	}
}

// A pinned scratch folder also stays when its Automation goes, and the answer says why. The same holds for a folder in which
// another Automation works.
func TestAutomationCleanup_AFolderThatSomebodyUses(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		use  func(t *testing.T, f *cleanupFixture, folder string)
		want string
	}{
		"nobody": {use: func(*testing.T, *cleanupFixture, string) {}},
		"a pin":  {use: func(t *testing.T, f *cleanupFixture, folder string) { f.pinsFolder(t, folder) }, want: keptPinned},
		"a pin of a folder beside it": {use: func(t *testing.T, f *cleanupFixture, folder string) {
			require.NoError(t, os.Mkdir(folder+"-2", 0o755))
			f.pinsFolder(t, folder+"-2")
		}},
		"a Quake terminal in a subfolder": {want: keptForShell, use: func(t *testing.T, f *cleanupFixture, folder string) {
			require.NoError(t, os.Mkdir(filepath.Join(folder, "sub"), 0o755))
			_, added := f.svc.QuakeTerminals.RegisterOrAdopt(QuakeTerminal{ID: "shell", WorkingDir: filepath.Join(folder, "sub")})
			require.True(t, added)
		}},
		"a tab in a worktree of a repository in it": {want: scratchRepositoryInUseBlock, use: func(t *testing.T, f *cleanupFixture, folder string) {
			clone := filepath.Join(folder, "clone")
			git(t, initRepo(t), "clone", ".", clone)
			outside := filepath.Join(t.TempDir(), "outside")
			git(t, clone, "worktree", "add", "-b", "outside", outside)
			createTerminalForPath(t, f.svc, "of-the-user", outside)
		}},
		"a Quake terminal that ends now": {want: keptForShell, use: func(t *testing.T, f *cleanupFixture, folder string) {
			_, added := f.svc.QuakeTerminals.RegisterOrAdopt(QuakeTerminal{ID: "shell", WorkingDir: folder})
			require.True(t, added && f.svc.QuakeTerminals.beginRetirement("shell"))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, run, folder := oldRunWithFolder(t, true)
			f.exec(t, `UPDATE agents SET closed_at = created_at WHERE id = ?`, run.AgentID)
			tc.use(t, f, folder)
			fate := f.engine().deleteScratch(t.Context(), f.svc.RegisteredBy(), run.Folders[0].ScratchID)
			assert.Equal(t, folderFate{reason: tc.want}, fate)
			if tc.want == "" {
				assert.NoDirExists(t, folder)
			} else {
				assert.DirExists(t, folder)
			}
		})
	}
}

// An agent of a run writes an Automation that works in the folder of this run, or in a folder in it.
func TestAutomationCleanup_TheFolderOfAnotherAutomation(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		set    func(launch *leapmuxv1.AgentLaunch, folder string)
		state  leapmuxv1.AutomationWorkspaceState
		unused bool
	}{
		"its folder":      {set: func(launch *leapmuxv1.AgentLaunch, folder string) { launch.WorkingDir = folder }, state: workspaceReady},
		"a subfolder":     {set: func(launch *leapmuxv1.AgentLaunch, folder string) { launch.WorkingDir = folder + "/sub/" }, state: workspaceReady},
		"one more folder": {set: func(launch *leapmuxv1.AgentLaunch, folder string) { launch.AdditionalDirs = []string{folder} }, state: workspaceReady},
		"an Automation that goes": {set: func(launch *leapmuxv1.AgentLaunch, folder string) { launch.WorkingDir = folder },
			state: workspaceDeleting, unused: true},
		"a folder beside it": {set: func(launch *leapmuxv1.AgentLaunch, folder string) { launch.WorkingDir = folder + "-2" }, state: workspaceReady, unused: true},
	} {
		for _, scratch := range []bool{false, true} {
			t.Run(name+"/"+nameOfFolder(scratch), func(t *testing.T) {
				t.Parallel()
				f, run, folder := oldRunWithFolder(t, scratch)
				f.engine().changed = func(string) {}
				other := sharedSpec(t)
				other.Name = "Nightly report"
				tc.set(other.Launch, folder)
				f.create(t, "second", "user-1", testHub, other)
				f.exec(t, `UPDATE automations SET workspace_state = ? WHERE id = 'second'`, tc.state)
				f.cleansUp(t)
				after := f.byID(t, run.ID)
				assert.Equal(t, tc.unused, after.CleanedAt.Valid)
				if tc.unused {
					assert.NoDirExists(t, folder)
					return
				}
				assert.DirExists(t, folder, "each run of the second Automation starts here")
				require.Len(t, after.Folders, 1)
				assert.Equal(t, "the Automation “Nightly report” uses this folder", after.Folders[0].Kept)
				assert.False(t, after.Folders[0].StaysForGood)

				f.exec(t, `DELETE FROM automations WHERE id = 'second'`)
				f.cleansUp(t)
				assert.NoDirExists(t, folder)
				assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
			})
		}
	}
}

// The user closes the last tab of a worktree and answers that its worktree stays. Then no cleanup deletes it, also much
// later. Keep at an earlier tab, Remove at the last tab, a close by an agent, and a close without a question do not protect it.
func TestAutomationCleanup_AKeepAtTheCloseOfATab(t *testing.T) {
	t.Parallel()
	const expectedKeptText = "you kept it when you closed the last tab in it"
	own := func(f *cleanupFixture, t *testing.T) *leapmuxv1.TabIdent {
		return agentTabIdent(f.byID(t, "r001").AgentID)
	}
	openTerminalIn := func(t *testing.T, f *cleanupFixture, id, dir string) *leapmuxv1.TabIdent {
		t.Helper()
		createTerminalForPath(t, f.svc, id, dir)
		tab := terminalTabIdent(id)
		f.hub.has(tab)
		return tab
	}
	closeWithRefusedRemove := func(t *testing.T, f *cleanupFixture, tab *leapmuxv1.TabIdent, worktree string) {
		t.Helper()
		writeIn(t, worktree, "transient.txt", "dirty")
		f.hub.closes(tab)
		result := startCloseAs(t, f.d, t.Context(), userCaller(), &leapmuxv1.CloseTabRequest{Tab: tab, WorktreeAction: removesAnswer}).wait(t, f.svc)
		require.Equal(t, teardownConfirmed, result.GetTeardownState())
		require.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, result.GetWorktreeRemoval())
		require.NoError(t, os.Remove(filepath.Join(worktree, "transient.txt")))
	}
	for name, tc := range map[string]struct {
		close func(t *testing.T, f *cleanupFixture, worktree string)
		stays bool
	}{
		"the only tab": {stays: true, close: func(t *testing.T, f *cleanupFixture, _ string) { f.closesTab(t, userCaller(), own(f, t), keepsAnswer) }},
		"a tab that the user opened": {stays: true, close: func(t *testing.T, f *cleanupFixture, worktree string) {
			f.opensFile(t, "view", worktree, "README.md")
			f.closesTab(t, userCaller(), own(f, t), noAnswer)
			f.closesTab(t, userCaller(), fileTabIdent("view"), keepsAnswer)
		}},
		"a tab in a subfolder": {stays: true, close: func(t *testing.T, f *cleanupFixture, worktree string) {
			require.NoError(t, os.Mkdir(filepath.Join(worktree, "sub"), 0o755))
			f.exec(t, `UPDATE agents SET working_dir = working_dir || '/sub' WHERE id = ?`, own(f, t).GetTabId())
			f.closesTab(t, userCaller(), own(f, t), keepsAnswer)
		}},
		"two tabs closed together with Keep": {stays: true, close: func(t *testing.T, f *cleanupFixture, worktree string) {
			second := openTerminalIn(t, f, "second", worktree)
			first := own(f, t)
			f.hub.closes(first)
			f.hub.closes(second)
			c1 := startCloseAs(t, f.d, t.Context(), userCaller(), &leapmuxv1.CloseTabRequest{Tab: first, WorktreeAction: keepsAnswer})
			c2 := startCloseAs(t, f.d, t.Context(), userCaller(), &leapmuxv1.CloseTabRequest{Tab: second, WorktreeAction: keepsAnswer})
			require.Equal(t, teardownConfirmed, c1.wait(t, f.svc).GetTeardownState())
			require.Equal(t, teardownConfirmed, c2.wait(t, f.svc).GetTeardownState())
		}},
		"Keep at the last tab, then a file view closed without a question": {stays: true, close: func(t *testing.T, f *cleanupFixture, worktree string) {
			f.closesTab(t, userCaller(), own(f, t), keepsAnswer)
			f.opensFile(t, "later-view", worktree, "README.md")
			f.closesTab(t, userCaller(), fileTabIdent("later-view"), noAnswer)
		}},
		"Keep at one tab, while the other tab stays for the cleanup": {close: func(t *testing.T, f *cleanupFixture, worktree string) {
			second := openTerminalIn(t, f, "second", worktree)
			f.closesTab(t, userCaller(), second, keepsAnswer)
		}},
		"Keep at one tab, and no answer at the last one": {close: func(t *testing.T, f *cleanupFixture, worktree string) {
			second := openTerminalIn(t, f, "second", worktree)
			f.closesTab(t, userCaller(), second, keepsAnswer)
			f.closesTab(t, userCaller(), own(f, t), noAnswer)
		}},
		"Keep at one tab, and Remove at the last one": {close: func(t *testing.T, f *cleanupFixture, worktree string) {
			second := openTerminalIn(t, f, "second", worktree)
			f.closesTab(t, userCaller(), second, keepsAnswer)
			closeWithRefusedRemove(t, f, own(f, t), worktree)
		}},
		"Keep at the last tab, then a new tab closed with Remove": {close: func(t *testing.T, f *cleanupFixture, worktree string) {
			f.closesTab(t, userCaller(), own(f, t), keepsAnswer)
			later := openTerminalIn(t, f, "later", worktree)
			closeWithRefusedRemove(t, f, later, worktree)
		}},
		"Keep at the last tab, then a new tab closed with Delete Worktree": {close: func(t *testing.T, f *cleanupFixture, worktree string) {
			f.closesTab(t, userCaller(), own(f, t), keepsAnswer)
			later := openTerminalIn(t, f, "later", worktree)
			inspection, err := f.svc.inspectReviewedBranchDeletion(t.Context(), userCaller(), worktree, nil)
			require.NoError(t, err)
			require.NotEmpty(t, inspection.GetRemovalSelectionId())
			f.closesTab(t, userCaller(), later, noAnswer)
			writeIn(t, worktree, "new.txt", "new")
			answer := f.svc.removeReviewedWorktree(t.Context(), userCaller(), &leapmuxv1.RemoveReviewedWorktreeRequest{Path: worktree, RemovalSelectionId: inspection.GetRemovalSelectionId()}, worktree)
			require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, answer.GetOutcome())
			require.NoError(t, os.Remove(filepath.Join(worktree, "new.txt")))
		}},
		"no answer": {close: func(t *testing.T, f *cleanupFixture, _ string) { f.closesTab(t, userCaller(), own(f, t), noAnswer) }},
		"an agent closes it": {close: func(t *testing.T, f *cleanupFixture, _ string) {
			seedAgentOpenedBy(t, f.svc, "ordinary")
			f.closesTab(t, agentTabCaller("ordinary"), own(f, t), keepsAnswer)
		}},
		"a tab in another worktree": {close: func(t *testing.T, f *cleanupFixture, worktree string) {
			other := filepath.Join(t.TempDir(), "other")
			git(t, worktree, "worktree", "add", "--detach", other)
			createTerminalForPath(t, f.svc, "of-the-user", other)
			f.hub.has(terminalTabIdent("of-the-user"))
			f.closesTab(t, userCaller(), terminalTabIdent("of-the-user"), keepsAnswer)
		}},
		"a tab in no repository": {close: func(t *testing.T, f *cleanupFixture, _ string) {
			createTerminalForPath(t, f.svc, "of-the-user", t.TempDir())
			f.hub.has(terminalTabIdent("of-the-user"))
			f.closesTab(t, userCaller(), terminalTabIdent("of-the-user"), keepsAnswer)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := pathutil.Canonicalize(initRepo(t))
			f, run := oldRunInWorktree(t, repo, nil)
			worktree := run.Folders[0].Worktree
			tc.close(t, f, worktree)
			for range 2 {
				f.cleansUp(t)
			}
			after := f.byID(t, run.ID)
			assert.True(t, after.CleanedAt.Valid)
			assert.Equal(t, tc.stays, hasBranch(t, repo, run.Branch))
			if !tc.stays {
				assert.NoDirExists(t, worktree)
				return
			}
			assert.DirExists(t, worktree)
			require.Len(t, after.Folders, 1)
			assert.Equal(t, expectedKeptText, after.Folders[0].Kept)
			assert.True(t, after.Folders[0].StaysForGood)
		})
	}
}

// The Worker stores the answer before the tab closes. Otherwise a cleanup could look at the worktree between both.
func TestAutomationCleanup_AKeepComesBeforeTheClose(t *testing.T) {
	t.Parallel()
	f, run, _ := oldRunWithFolder(t, false)
	f.exec(t, `CREATE TRIGGER too_early BEFORE UPDATE OF closed_at ON agents WHEN NOT EXISTS (SELECT 1 FROM automation_runs WHERE folders LIKE '%stays_for_good%')
		BEGIN SELECT RAISE(ABORT, 'the answer is not stored'); END`)
	f.closesTab(t, userCaller(), agentTabIdent(run.AgentID), keepsAnswer)
	assert.False(t, f.agentIsOpen(t, run.AgentID))
}

// The user wants to delete the worktree. The app and the command line close the tabs first, and the Worker then refuses the
// deletion, because a file changed after the review. That is no Keep, so the cleanup deletes the worktree later.
func TestAutomationCleanup_ADeletionThatIsRefused(t *testing.T) {
	t.Parallel()
	f, run, worktree := oldRunWithFolder(t, false)
	inspection, err := f.svc.inspectReviewedBranchDeletion(t.Context(), userCaller(), worktree, nil)
	require.NoError(t, err)
	require.NotEmpty(t, inspection.GetRemovalSelectionId())
	f.closesTab(t, userCaller(), agentTabIdent(run.AgentID), noAnswer)
	writeIn(t, worktree, "new.txt", "new")
	answer := f.svc.removeReviewedWorktree(t.Context(), userCaller(), &leapmuxv1.RemoveReviewedWorktreeRequest{Path: worktree, RemovalSelectionId: inspection.GetRemovalSelectionId()}, worktree)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, answer.GetOutcome())
	require.NoError(t, os.Remove(filepath.Join(worktree, "new.txt")))
	f.cleansUp(t)
	assert.NoDirExists(t, worktree)
}

// The path has a new worktree of the user, who keeps it. That says nothing about the old run.
func TestAutomationCleanup_AKeepForAWorktreeOfTheUser(t *testing.T) {
	t.Parallel()
	repo := pathutil.Canonicalize(initRepo(t))
	f, run := oldRunInWorktree(t, repo, nil)
	worktree := run.Folders[0].Worktree
	git(t, repo, "worktree", "remove", "--force", worktree)
	git(t, repo, "worktree", "add", "-b", "of-the-user", worktree)
	f.closesTab(t, userCaller(), agentTabIdent(run.AgentID), keepsAnswer)
	assert.Empty(t, f.byID(t, run.ID).Folders[0].Kept)
	f.cleansUp(t)
	assert.Empty(t, f.byID(t, run.ID).Folders)
	assert.DirExists(t, worktree)
}

// The list says why a folder of an old run is still there. When the user decides that the run stays, the reason goes. A
// decision about the folder itself does not.
func TestAutomationCleanup_AReasonThatNoLongerHolds(t *testing.T) {
	t.Parallel()
	for name, decide := range map[string]func(t *testing.T, f *cleanupFixture, run db.AutomationRun){
		"a larger number": func(t *testing.T, f *cleanupFixture, _ db.AutomationRun) { f.keeps(t, 100) },
		"a pin":           func(t *testing.T, f *cleanupFixture, run db.AutomationRun) { f.pinsFolder(t, run.Folders[0].Worktree) },
		"the user goes on with it": func(t *testing.T, f *cleanupFixture, run db.AutomationRun) {
			f.exec(t, `UPDATE automation_runs SET user_input_at = started_at, released_at = NULL WHERE id = ?`, run.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, run, folder := oldRunWithFolder(t, false)
			createTerminalForPath(t, f.svc, "of-the-user", folder)
			for range 2 {
				f.cleansUp(t)
				require.Equal(t, keptInUse, f.byID(t, run.ID).Folders[0].Kept)
			}
			decide(t, f, run)
			changes := f.changes.Load()
			for range 2 {
				f.cleansUp(t)
				assert.Equal(t, run.Folders, f.byID(t, run.ID).Folders)
			}
			assert.Equal(t, changes+1, f.changes.Load(), "the app reads the list again, once")

			f.exec(t, `UPDATE automation_runs SET folders = json_set(folders, '$[0].kept', ?, '$[0].stays_for_good', json('true')) WHERE id = ?`, keptByAnswer, run.ID)
			f.cleansUp(t)
			assert.Equal(t, keptByAnswer, f.byID(t, run.ID).Folders[0].Kept)
		})
	}
}

// The user decides about a folder while a cleanup takes back the reasons that no longer hold.
func TestAutomationCleanup_AKeepWhileAReasonGoes(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.keeps(t, 1)
	runs := []db.AutomationRun{}
	for _, id := range numbered("r", 2) {
		run := f.runs(t, id)
		createTerminalForPath(t, f.svc, "in-"+id, requireAgentRow(t, f.svc, run.AgentID).WorkingDir)
		runs = append(runs, run)
	}
	f.finished(t, "newer")
	f.cleansUp(t)
	reasons := func() (kept []string) {
		for _, run := range runs {
			kept = append(kept, f.byID(t, run.ID).Folders[0].Kept)
		}
		return kept
	}
	require.Equal(t, []string{keptInUse, keptInUse}, reasons())
	f.keeps(t, 100)
	decided := false
	f.engine().changed = func(string) {
		if !decided {
			decided = true // The list of the runs is read, and the reason of the first run is gone.
			_, err := f.engine().storeFate(t.Context(), runs[1].ID, runs[1].AgentID, folderFate{reason: keptByAnswer, forGood: true})
			require.NoError(t, err)
		}
	}
	f.cleansUp(t)
	assert.Equal(t, []string{"", keptByAnswer}, reasons())
}

// Two runs had a worktree at the same path, one after the other. The answer means the later one. No later result of a
// cleanup takes the answer back.
func TestAutomationCleanup_AKeepAtAPathOfTwoRuns(t *testing.T) {
	t.Parallel()
	repo := pathutil.Canonicalize(initRepo(t))
	f := newCleanupFixture(t, sharedSpec(t))
	for _, id := range []string{"r001", "r002"} {
		run := f.starts(t, id)
		f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper-"+id, repo, createWorktreeSetup("fix-login", ""))
		f.ends(t, id)
		if id == "r001" {
			f.exec(t, `UPDATE agents SET closed_at = created_at WHERE id = 'helper-r001'`)
			git(t, repo, "worktree", "remove", "--force", f.byID(t, id).Folders[0].Worktree)
			git(t, repo, "branch", "-D", "fix-login")
		}
	}
	f.closesTab(t, userCaller(), agentTabIdent("helper-r002"), keepsAnswer)
	assert.Empty(t, f.byID(t, "r001").Folders[0].Kept)
	kept := f.byID(t, "r002").Folders[0]
	assert.Equal(t, keptByAnswer, kept.Kept)

	changed, err := f.engine().storeFate(t.Context(), "r002", "helper-r002", folderFate{reason: keptInUse})
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, kept, f.byID(t, "r002").Folders[0])
}

func keepWorktreeAtForTest(ctx context.Context, e *AutomationEngine, path string) error {
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	info, err := queryGitPathInfo(ctx, path)
	if errors.Is(err, errNotGitRepo) {
		return nil
	}
	if err != nil {
		return err
	}
	return e.keepWorktreeInfo(ctx, info)
}

// The answer comes while the cleanup works on the run. It counts for each folder that the cleanup did not reach.
func TestAutomationCleanup_AKeepDuringTheCleanup(t *testing.T) {
	t.Parallel()
	repo := pathutil.Canonicalize(initRepo(t))
	f := newCleanupFixture(t, worktreeSpec(repo, ""))
	f.keeps(t, 1)
	run := f.starts(t, "r001")
	f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", repo, createWorktreeSetup("helper", ""))
	run = f.ends(t, "r001")
	f.finished(t, "newer")
	f.hub.beforeClose = func(tabID string) error {
		if tabID == run.AgentID { // The tab of the helper is closed.
			require.NoError(t, keepWorktreeAtForTest(t.Context(), f.engine(), run.Folders[1].Worktree))
		}
		return nil
	}
	f.cleansUp(t)
	assert.NoDirExists(t, run.Folders[0].Worktree)
	assert.DirExists(t, run.Folders[1].Worktree)
	after := f.byID(t, run.ID)
	require.Len(t, after.Folders, 1)
	assert.Equal(t, keptByAnswer, after.Folders[0].Kept)
	assert.True(t, after.CleanedAt.Valid)
}

// The user moves a tab of a finished run into a workspace of their own. The run counts as kept, also with a tab that an
// agent of the run opened.
func TestAutomationCleanup_ATabInAnotherWorkspace(t *testing.T) {
	t.Parallel()
	for _, moved := range []string{"own", "helper"} {
		t.Run(moved, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			f.keeps(t, 1)
			run := f.starts(t, "r001")
			f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", t.TempDir(), nil)
			run = f.ends(t, "r001")
			f.finished(t, "newer")
			tabID := "helper"
			if moved == "own" {
				tabID = run.AgentID
			}
			f.hub.moveTo(t, tabID, "of-the-user")
			f.cleansUp(t)
			assert.Equal(t, run, f.byID(t, run.ID))
			assert.True(t, f.agentIsOpen(t, run.AgentID) && f.agentIsOpen(t, "helper"))
			assert.DirExists(t, requireAgentRow(t, f.svc, run.AgentID).WorkingDir)

			f.hub.moveTo(t, tabID, workspaceOfRuns)
			f.cleansUp(t)
			assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
			assert.False(t, f.agentIsOpen(t, run.AgentID) || f.agentIsOpen(t, "helper"))
		})
	}
}

// The agent of each run opens its helper in another workspace. The user moved nothing, so the runs go.
func TestAutomationCleanup_AHelperInAnotherWorkspace(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.keeps(t, 1)
	folders := []string{}
	for _, id := range numbered("r", 3) {
		run := f.starts(t, id)
		method, request := withGitSetup(tabOfAgent, "helper-"+id, t.TempDir(), nil)
		creationOfRequest(request).Placement.WorkspaceId = "reviews"
		f.opensElsewhere(t, agentTabCaller(run.AgentID), method, request)
		folders = append(folders, requireAgentRow(t, f.svc, f.ends(t, id).AgentID).WorkingDir)
	}
	f.cleansUp(t)
	assert.Equal(t, []string{"r01", "r02"}, f.cleaned(t))
	assert.False(t, f.agentIsOpen(t, "helper-r01"))
	assert.NoDirExists(t, folders[0])

	f.finished(t, "newer")
	f.hub.moveTo(t, "helper-r03", workspaceOfRuns)
	f.cleansUp(t)
	assert.DirExists(t, folders[2], "the user moved this helper")
}

// The user moves the own tab into another workspace while the tab of the helper closes.
func TestAutomationCleanup_AMoveBetweenTheCloses(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.keeps(t, 1)
	run := f.starts(t, "r001")
	f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", t.TempDir(), nil)
	f.ends(t, "r001")
	f.finished(t, "newer")
	f.hub.beforeClose = func(tabID string) error {
		if tabID == "helper" {
			f.hub.moveTo(t, run.AgentID, "of-the-user")
		}
		return nil
	}
	f.cleansUp(t)
	assert.True(t, f.agentIsOpen(t, run.AgentID))
	assert.False(t, f.byID(t, run.ID).CleanedAt.Valid)
	assert.DirExists(t, requireAgentRow(t, f.svc, run.AgentID).WorkingDir)
}

// The user has a Quake terminal open in the folder of an old run. The close of the last tab there would end it with
// everything that runs in it, so the run counts as kept. One in another folder holds nothing.
func TestAutomationCleanup_AQuakeTerminalOfTheUser(t *testing.T) {
	t.Parallel()
	for _, scratch := range []bool{false, true} {
		t.Run(nameOfFolder(scratch), func(t *testing.T) {
			t.Parallel()
			f, run, folder := oldRunWithFolder(t, scratch)
			for id, dir := range map[string]string{"shell": folder, "elsewhere": t.TempDir()} {
				_, added := f.svc.QuakeTerminals.RegisterOrAdopt(QuakeTerminal{ID: id, WorkingDir: dir})
				require.True(t, added)
			}
			f.cleansUp(t)
			assert.True(t, f.svc.QuakeTerminals.Has("shell"))
			assert.Equal(t, run, f.byID(t, run.ID))
			assert.True(t, f.agentIsOpen(t, run.AgentID))
			assert.DirExists(t, folder)

			f.svc.closeQuakeTerminal("shell")
			f.svc.QuakeTerminals.finishRetirement("shell")
			f.cleansUp(t)
			assert.NoDirExists(t, folder)
			assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
			assert.True(t, f.svc.QuakeTerminals.Has("elsewhere"))
		})
	}
}

// Somebody begins to use the folder after the first look of the cleanup, and before the move of the worktree. The cleanup
// asks the programs about their lists of trusted folders in this time.
func TestAutomationCleanup_SomebodyComesBeforeTheMove(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		comes func(t *testing.T, f *cleanupFixture, folder string)
		want  folderFate
	}{
		"a pin": {func(t *testing.T, f *cleanupFixture, folder string) { f.pinsFolder(t, folder) }, folderFate{reason: keptPinned}},
		"a Quake terminal": {func(t *testing.T, f *cleanupFixture, folder string) {
			_, added := f.svc.QuakeTerminals.RegisterOrAdopt(QuakeTerminal{ID: "shell", WorkingDir: folder})
			require.True(t, added)
		}, folderFate{reason: keptForShell}},
		"a terminal": {func(t *testing.T, f *cleanupFixture, folder string) {
			createTerminalForPath(t, f.svc, "of-the-user", folder)
		}, folderFate{reason: keptInUse}},
		"an Automation": {func(t *testing.T, f *cleanupFixture, folder string) {
			f.engine().changed = func(string) {}
			other := sharedSpec(t)
			other.Name, other.Launch.WorkingDir = "Nightly report", folder
			f.create(t, "second", "user-1", testHub, other)
		}, folderFate{reason: "the Automation “Nightly report” uses this folder"}},
		"a Keep": {func(t *testing.T, f *cleanupFixture, folder string) {
			require.NoError(t, keepWorktreeAtForTest(t.Context(), f.engine(), folder))
		}, folderFate{reason: keptByAnswer, forGood: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var f *cleanupFixture
			came := 0
			registry := registryWithUntrust(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, func(_ agent.Options, folder string) error {
				if came++; came == 1 {
					tc.comes(t, f, folder)
				}
				return nil
			})
			f, run := oldRunInWorktree(t, pathutil.Canonicalize(initRepo(t)), nil, withRegistry(registry))
			f.cleansUp(t)
			require.Equal(t, 1, came)
			assert.DirExists(t, run.Folders[0].Worktree)
			after := f.byID(t, run.ID).Folders
			require.Len(t, after, 1)
			assert.Equal(t, tc.want, folderFate{reason: after[0].Kept, forGood: after[0].StaysForGood})
		})
	}
}

// One answer of the Hub does not come. The reasons in the list still hold.
func TestAutomationCleanup_AFaultOfTheHubKeepsTheReasons(t *testing.T) {
	t.Parallel()
	f, run, folder := oldRunWithFolder(t, false)
	createTerminalForPath(t, f.svc, "of-the-user", folder)
	f.cleansUp(t)
	require.Equal(t, keptInUse, f.byID(t, run.ID).Folders[0].Kept)
	f.hub.fails = errors.New("the Hub is busy")
	f.cleansUp(t)
	assert.Equal(t, keptInUse, f.byID(t, run.ID).Folders[0].Kept)
}

// The user changes something while the cleanup works through a long list. Each run is a new choice, so at most the run that
// the cleanup works on now goes.
func TestAutomationCleanup_AChangeOfTheUserInTheMiddle(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(t *testing.T, f *cleanupFixture){
		"a larger number": func(t *testing.T, f *cleanupFixture) { f.keeps(t, 100) },
		"0":               func(t *testing.T, f *cleanupFixture) { f.keeps(t, 0) },
		"the Automation goes, and its folders stay": func(t *testing.T, f *cleanupFixture) {
			f.exec(t, `UPDATE automations SET workspace_state = ?`, workspaceDeleting)
		},
		"the connection goes": func(t *testing.T, f *cleanupFixture) { f.connects(false) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			f.keeps(t, 1)
			folders := []string{}
			for _, id := range numbered("r", 5) {
				folders = append(folders, requireAgentRow(t, f.svc, f.runs(t, id).AgentID).WorkingDir)
			}
			closes := 0
			f.hub.beforeClose = func(string) error {
				if closes++; closes == 1 {
					change(t, f)
				}
				return nil
			}
			f.cleansUp(t)
			left := slices.DeleteFunc(folders, func(folder string) bool { return !isThere(folder) })
			assert.Len(t, left, 4)
			assert.Len(t, f.cleaned(t), 1)
			assert.Equal(t, 1, closes)
		})
	}
}

// The deletion of the Automation begins after the choice of a run and before its claim.
func TestAutomationCleanup_ADeletionBeforeTheClaim(t *testing.T) {
	t.Parallel()
	f, run, folder := oldRunWithFolder(t, true)
	f.hub.afterList = func() { f.exec(t, `UPDATE automations SET workspace_state = ?`, workspaceDeleting) }
	f.cleansUp(t)
	assert.Equal(t, run, f.byID(t, run.ID))
	assert.True(t, f.agentIsOpen(t, run.AgentID))
	assert.DirExists(t, folder)
}

// The user pins the own tab of an old run while the cleanup deletes the run before it. No tab of this run closes, also not
// the one of its helper.
func TestAutomationCleanup_APinWhileAnotherRunGoes(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.keeps(t, 1)
	run := f.starts(t, "r001")
	f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", t.TempDir(), nil)
	f.ends(t, "r001")
	before := f.runs(t, "r002").AgentID // The cleanup deletes r002 before r001.
	f.finished(t, "newer")
	f.hub.beforeClose = func(tabID string) error {
		if tabID == before {
			f.hub.pin(t, run.AgentID, true)
		}
		return nil
	}
	f.cleansUp(t)
	assert.True(t, f.agentIsOpen(t, run.AgentID))
	assert.True(t, f.agentIsOpen(t, "helper"))
	assert.Equal(t, []string{"r002"}, f.cleaned(t))
}

// A run in a shared folder has no folder of its own. Its tab closes, so an open list must read it again.
func TestAutomationCleanup_ARunWithoutAFolder(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, sharedSpec(t))
	f.keeps(t, 1)
	run := f.runs(t, "r001")
	f.finished(t, "newer")
	changes := f.changes.Load()
	f.cleansUp(t)
	assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
	assert.False(t, f.agentIsOpen(t, run.AgentID))
	assert.DirExists(t, requireAgentRow(t, f.svc, run.AgentID).WorkingDir)
	assert.Equal(t, changes+1, f.changes.Load())
}

// The old programs of one run do not end. The cleanup leaves this run out, and the end of the stop asks for the next one.
func TestAutomationCleanup_AStopThatDoesNotEnd(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.keeps(t, 1)
	f.finished(t, "r1", "r2", "newer")
	f.engine().stops.begin("r2")
	f.cleansUp(t)
	assert.Equal(t, []string{"r1"}, f.cleaned(t))
	assert.False(t, f.engine().claims.isClaimed("r2"))
	f.engine().stops.end("r2")
	f.cleansUp(t)
	assert.Equal(t, []string{"r1", "r2"}, f.cleaned(t))
}

// The user has a file of a folder open that does not go, or a file of a worktree that belongs to the user. It stays open.
func TestAutomationCleanup_TheFileOfAFolderThatStays(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		scratch bool
		stays   func(t *testing.T, f *cleanupFixture, repo, folder string)
	}{
		"changed files": {stays: func(t *testing.T, _ *cleanupFixture, _, worktree string) {
			writeIn(t, worktree, "result.txt", "only here")
		}},
		"a rebase": {stays: func(t *testing.T, _ *cleanupFixture, _, worktree string) {
			require.NoError(t, os.Mkdir(git(t, worktree, "rev-parse", "--path-format=absolute", "--git-path", "rebase-merge"), 0o755))
		}},
		"a new worktree of the user at the path": {stays: func(t *testing.T, _ *cleanupFixture, repo, worktree string) {
			git(t, repo, "worktree", "remove", "--force", worktree)
			git(t, repo, "worktree", "add", "-b", "of-the-user", worktree)
		}},
		"a terminal of the user": {scratch: true, stays: func(t *testing.T, f *cleanupFixture, _, folder string) {
			createTerminalForPath(t, f.svc, "of-the-user", folder)
		}},
		"a pinned file": {scratch: true, stays: func(t *testing.T, f *cleanupFixture, _, folder string) {
			f.opensFile(t, "pinned", folder, "notes.md")
			f.hub.pin(t, "pinned", true)
		}},
		"a worktree of a repository in it": {scratch: true, stays: func(t *testing.T, f *cleanupFixture, _, folder string) {
			clone := filepath.Join(folder, "clone")
			git(t, initRepo(t), "clone", ".", clone)
			outside := filepath.Join(t.TempDir(), "outside")
			git(t, clone, "worktree", "add", "-b", "outside", outside)
			createTerminalForPath(t, f.svc, "of-the-user", outside)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, run, folder := oldRunWithFolder(t, tc.scratch)
			repo := f.spec(t).GetLaunch().GetWorkingDir()
			f.opensFile(t, "a-view", folder, "result.txt")
			tc.stays(t, f, repo, folder)
			f.opensFile(t, "z-view", folder, "result.txt")
			f.cleansUp(t)
			assert.DirExists(t, folder)
			assert.Subset(t, f.hub.open(), []string{"a-view", "z-view"})
			assert.False(t, f.agentIsOpen(t, run.AgentID))
		})
	}
}
