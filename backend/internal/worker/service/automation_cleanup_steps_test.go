package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

// A run without an input of the user goes, although its transcript and its state look like one: an agent answers itself
// with the source USER, and an answer to a prompt is no input. The same run with one input stays.
func TestAutomationCleanup_ARunThatTheUserNeverTouched(t *testing.T) {
	t.Parallel()
	for name, touch := range map[string]func(t *testing.T, f *cleanupFixture, own string){
		"a tool result with the source USER": func(t *testing.T, f *cleanupFixture, own string) {
			require.NoError(t, f.svc.Output.persistAndEnqueue(own, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
				agent.MessageContent{Original: []byte(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"ok"}]}}`)}, agent.SpanInfo{}, nil))
		},
		"a prompt that somebody answered": func(t *testing.T, f *cleanupFixture, own string) {
			f.ask(t, f.sink(t, own), "prompt")
			f.answer(t, own)
		},
		"a message of another agent": func(t *testing.T, f *cleanupFixture, own string) {
			seedAgentOpenedBy(t, f.svc, "ordinary")
			require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo(own, "of-an-agent", "Look again.")))
		},
		"a planned retry": func(t *testing.T, f *cleanupFixture, own string) { f.plansRetry(t, own) },
	} {
		for wrote, suffix := range map[string]string{"": "", "own": ", and the user wrote", "helper": ", and the user wrote to an opened agent"} {
			t.Run(name+suffix, func(t *testing.T) {
				t.Parallel()
				f := newCleanupFixture(t, scratchSpec())
				f.keeps(t, 1)
				run := f.starts(t, "r001")
				f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", t.TempDir(), nil)
				touch(t, f, run.AgentID)
				if wrote != "" {
					to := map[string]string{"own": run.AgentID, "helper": "helper"}[wrote]
					require.Empty(t, f.send(t, userCaller(), messageTo(to, "of-the-user", "Thanks.")))
				}
				require.NoError(t, f.engine().endRun(t.Context(), run.ID, runEnd{status: runFinished}))
				require.NoError(t, f.engine().stops.wait(testutil.DeadlineContext(t), run.ID))
				require.Equal(t, wrote != "", f.byID(t, run.ID).UserInputAt.Valid)
				f.finished(t, "newer", "newest")
				folder := requireAgentRow(t, f.svc, run.AgentID).WorkingDir
				f.cleansUp(t)
				assert.Equal(t, wrote == "", f.byID(t, run.ID).CleanedAt.Valid)
				assert.Equal(t, wrote != "", f.agentIsOpen(t, run.AgentID))
				if wrote == "" {
					assert.NoDirExists(t, folder)
				} else {
					assert.DirExists(t, folder)
				}
			})
		}
	}
}

// The Worker stops, or the Hub, Git, or the database fails, after each step of the cleanup. The next cleanup does the
// rest, whether the same Worker or the next one does it.
func TestAutomationCleanup_AStopAfterEachStep(t *testing.T) {
	t.Parallel()
	lost := errors.New("the connection is gone")
	for name, tc := range map[string]struct {
		// stop lets the first cleanup end at one step.
		stop func(t *testing.T, f *cleanupFixture, run db.AutomationRun)
		// The first cleanup leaves this many of the tabs, the worktrees, and the branches of the own agent and of its
		// helper.
		tabs, worktrees, branches int
	}{
		"before the list of the pins": {tabs: 2, worktrees: 2, branches: 2, stop: func(_ *testing.T, f *cleanupFixture, _ db.AutomationRun) { f.hub.fails = lost }},
		"before the first close": {tabs: 2, worktrees: 2, branches: 2, stop: func(_ *testing.T, f *cleanupFixture, _ db.AutomationRun) {
			f.hub.beforeClose = func(string) error { return lost }
		}},
		"the answer of the Hub to the first close got lost": {tabs: 2, worktrees: 2, branches: 2, stop: func(_ *testing.T, f *cleanupFixture, _ db.AutomationRun) {
			f.hub.beforeClose = func(tabID string) error {
				f.hub.closes(agentTabIdent(tabID))
				return lost
			}
		}},
		"between the closes": {tabs: 1, worktrees: 2, branches: 2, stop: func(_ *testing.T, f *cleanupFixture, run db.AutomationRun) {
			f.hub.beforeClose = func(tabID string) error {
				if tabID == run.AgentID {
					return lost
				}
				return nil
			}
		}},
		"between a worktree and its branch": {branches: 2, stop: func(t *testing.T, f *cleanupFixture, run db.AutomationRun) {
			for _, folder := range run.Folders { // Git cannot change a branch while this file exists.
				writeIn(t, f.spec(t).GetLaunch().GetWorkingDir(), ".git/refs/heads/"+folder.Branch+".lock", "")
			}
		}},
		"a full disk at the local close, after the one of the Hub": {tabs: 2, worktrees: 2, branches: 2, stop: func(t *testing.T, f *cleanupFixture, _ db.AutomationRun) {
			f.exec(t, `CREATE TRIGGER stops BEFORE UPDATE OF closed_at ON agents BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
		}},
		"a full disk after the first worktree and its branch": {worktrees: 1, branches: 1, stop: func(t *testing.T, f *cleanupFixture, _ db.AutomationRun) {
			f.exec(t, `CREATE TRIGGER stops BEFORE UPDATE OF folders ON automation_runs WHEN json_array_length(NEW.folders) < json_array_length(OLD.folders)
				BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
			f.exec(t, `CREATE TRIGGER stops_rows BEFORE UPDATE OF deleted_at ON worktrees BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
		}},
		"before the run is done": {stop: func(t *testing.T, f *cleanupFixture, _ db.AutomationRun) {
			f.exec(t, `CREATE TRIGGER stops BEFORE UPDATE OF cleaned_at ON automation_runs BEGIN SELECT RAISE(ABORT, 'the Worker stops'); END`)
		}},
	} {
		for restarts, suffix := range map[bool]string{true: ", and another Worker starts", false: ""} {
			t.Run(name+suffix, func(t *testing.T) {
				t.Parallel()
				path := filepath.Join(t.TempDir(), "worker.db")
				repo := pathutil.Canonicalize(initRepo(t))
				f := newCleanupFixture(t, worktreeSpec(repo, ""), withDatabasePath(path))
				f.keeps(t, 1)
				run := f.starts(t, "r001")
				f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", repo, createWorktreeSetup("helper", ""))
				run = f.ends(t, "r001")
				f.finished(t, "newer")
				count := func() []int {
					left := make([]int, 3)
					for i, id := range []string{run.AgentID, "helper"} {
						if f.agentIsOpen(t, id) {
							left[0]++
						}
						if _, err := os.Stat(run.Folders[i].Worktree); err == nil {
							left[1]++
						}
						if hasBranch(t, repo, run.Folders[i].Branch) {
							left[2]++
						}
					}
					return left
				}
				tc.stop(t, f, run)
				f.cleansUp(t)
				assert.Equal(t, []int{tc.tabs, tc.worktrees, tc.branches}, count())
				stopped := f.byID(t, run.ID)
				assert.False(t, stopped.CleanedAt.Valid)
				for i, folder := range stopped.Folders {
					assert.Equal(t, run.Folders[i].Worktree, folder.Worktree, "the run still knows each folder that the cleanup did not finish")
				}
				assert.False(t, f.engine().claims.isClaimed(run.ID))

				f.hub.fails, f.hub.beforeClose = nil, nil
				f.exec(t, `DROP TRIGGER IF EXISTS stops`)
				f.exec(t, `DROP TRIGGER IF EXISTS stops_rows`)
				for _, folder := range run.Folders {
					_ = os.Remove(filepath.Join(repo, ".git", "refs", "heads", folder.Branch+".lock"))
				}
				if restarts {
					f.svc.Shutdown()
					f = withTabsHub(t, f.restartWorker(t, path), f.hub)
				}
				f.cleansUp(t)
				assert.Equal(t, []int{0, 0, 0}, count())
				after := f.byID(t, run.ID)
				assert.Empty(t, after.Folders)
				assert.True(t, after.CleanedAt.Valid)
			})
		}
	}
}

// A full disk can stop the deletion of a scratch folder between its files and its row. The run keeps the folder until the
// row is gone also.
func TestAutomationCleanup_AFullDiskAfterTheFilesOfAScratchFolder(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.keeps(t, 1)
	run := f.runs(t, "r001")
	f.finished(t, "newer")
	folder := requireAgentRow(t, f.svc, run.AgentID).WorkingDir
	f.exec(t, `CREATE TRIGGER stops BEFORE DELETE ON scratch_folders BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
	for range 2 {
		f.cleansUp(t)
		after := f.byID(t, run.ID)
		require.Len(t, after.Folders, 1)
		assert.Equal(t, run.Folders[0].ScratchID, after.Folders[0].ScratchID)
		assert.Contains(t, after.Folders[0].Kept, "the disk is full")
		assert.False(t, after.Folders[0].StaysForGood)
		assert.False(t, after.CleanedAt.Valid)
		assert.NoDirExists(t, folder)
	}
	f.exec(t, `DROP TRIGGER stops`)
	f.cleansUp(t)
	assert.Empty(t, f.byID(t, run.ID).Folders)
	assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
	_, err := f.svc.Queries.GetScratchFolder(t.Context(), db.GetScratchFolderParams{OwnerUserID: "user-1", ScratchID: run.Folders[0].ScratchID})
	require.ErrorIs(t, err, sql.ErrNoRows)
}

// Without a connection to the Hub, nothing is deleted, and the connection starts the cleanup.
func TestAutomationCleanup_Offline(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.keeps(t, 1)
	run := f.runs(t, "r001")
	f.finished(t, "newer")
	f.connects(false)
	f.hub.takeAsked()
	f.cleansUp(t)
	assert.Empty(t, f.hub.takeAsked())
	assert.False(t, f.byID(t, run.ID).CleanedAt.Valid)
	assert.True(t, f.agentIsOpen(t, run.AgentID))

	select {
	case <-f.engine().cleanupDue:
	default:
	}
	f.connects(true)
	testutil.Receive(t, f.engine().cleanupDue, "the connection asks for a cleanup")
	f.cleansUp(t)
	assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
}

// The loop deletes at its start, after a finish, after the programs of a run closed, and once an hour, with a delay of up
// to 5 minutes.
func TestAutomationCleanupLoop(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.keeps(t, 1)
	f.finished(t, "r1", "r2")
	trap := f.clock.Trap().NewTimer(cleanedRunsTimerTag)
	defer trap.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.svc.StartAutomationCleanupLoop(ctx)
	sleeps := func(want ...string) {
		t.Helper()
		call := trap.MustWait(testutil.DeadlineContext(t))
		assert.GreaterOrEqual(t, call.Duration, time.Hour)
		assert.Less(t, call.Duration, 65*time.Minute)
		assert.Equal(t, want, f.cleaned(t))
		call.MustRelease(testutil.DeadlineContext(t))
	}
	sleeps("r1")
	f.finished(t, "r3")
	f.clock.advanceInSteps(t, 59*time.Minute)
	assert.Equal(t, []string{"r1"}, f.cleaned(t))
	f.clock.advanceInSteps(t, 6*time.Minute)
	sleeps("r1", "r2")

	run := f.starts(t, "r004")
	f.turn(t, run.AgentID, false)
	f.pass(t, 11*time.Second)
	sleeps("r1", "r2", "r3") // The program of the new run is still open, but the run counts.
	f.closes(t, run.ID)
	sleeps("r1", "r2", "r3")
	run = f.starts(t, "r005")
	f.turn(t, run.AgentID, false)
	f.pass(t, 11*time.Second)
	sleeps("r1", "r2", "r3", "r004")

	cancel()
	testutil.Receive(t, done, "the loop ends")
}

// The list of an Automation keeps its newest 1,000 runs, and each one with an open tab. A line without a run stays for 90
// days. The number of a deleted line never comes again, because the engine compares with such numbers.
func TestAutomationCleanup_TheLengthOfTheList(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.keeps(t, 0)
	f.exec(t, `INSERT INTO automation_runs (id, automation_id, event_id, status, title, agent_id, input_id, notify_when_done, started_at, ended_at, released_at)
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1006)
		SELECT printf('run-%04d', i), 'automation', 'event', 5, 'run', printf('agent-%04d', i), 'input', 0, '2020-01-01T00:00:00.000Z', '2020-01-01T00:00:00.000Z', '2020-01-01T00:00:00.000Z' FROM n`)
	seedAgentOpenedBy(t, f.svc, "agent-0001")                      // Its own tab is open.
	seedAgentOpenedBy(t, f.svc, "opened-by-0002", "agent-0002")    // A tab that it opened is open.
	seedTerminalOpenedBy(t, f.svc, "opened-by-0003", "agent-0003") // The same with a terminal.
	seedAgentOpenedBy(t, f.svc, "agent-0004")
	f.exec(t, `UPDATE agents SET closed_at = created_at WHERE id = 'agent-0004'`)
	f.exec(t, `UPDATE automation_runs SET released_at = NULL WHERE id = 'run-0005'`) // Its program is open.
	for _, days := range []int{91, 89} {
		require.NoError(t, f.svc.Queries.InsertAutomationLine(t.Context(), db.InsertAutomationLineParams{
			ID: fmt.Sprintf("line-%d", days), AutomationID: "automation", EventID: "event", Status: lineSkipped, Title: "line",
			At: sqltime.NewSQLiteTime(f.clock.Now().Add(-time.Duration(days) * 24 * time.Hour)),
		}))
	}
	f.cleansUp(t)
	left := map[string]bool{}
	for _, line := range f.lines(t) {
		left[line.ID] = true
	}
	assert.Len(t, left, 1000+4+1)
	for id, stays := range map[string]bool{
		"run-0001": true, "run-0002": true, "run-0003": true, "run-0004": false, "run-0005": true, "run-0006": false, "run-0007": true,
		"run-1006": true, "line-91": false, "line-89": true,
	} {
		assert.Equal(t, stays, left[id], id)
	}

	f.exec(t, `DELETE FROM automation_runs WHERE agent_id <> ''`)
	last := f.byID(t, "line-89").Sequence
	f.clock.jump(2 * 24 * time.Hour)
	f.cleansUp(t)
	require.Empty(t, f.lines(t), "the newest line of the table is gone also")
	f.finished(t, "next")
	assert.Greater(t, f.byID(t, "next").Sequence, last)
}

// Hermes keeps an entry for each worktree that it trusts. The cleanup takes it out before the folder goes, because Hermes
// changes nothing for a folder that does not exist. It asks no program that never worked in the folder, and a failure
// stops nothing.
func TestAutomationCleanup_TheListOfTrustedFolders(t *testing.T) {
	t.Parallel()
	const hermes = leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES
	for name, tc := range map[string]struct {
		provider leapmuxv1.AgentProvider
		fails    error
		subdir   bool
		changed  bool
		asked    bool
	}{
		"an agent of this program":             {provider: hermes, asked: true},
		"one in a subfolder":                   {provider: hermes, subdir: true, asked: true},
		"the command fails":                    {provider: hermes, fails: errors.New("exit status 1"), asked: true},
		"another program":                      {provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
		"the worktree stays, and so its entry": {provider: hermes, changed: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var asked []string
			registry := registryWithUntrust(t, hermes, func(opts agent.Options, folder string) error {
				asked = append(asked, folder)
				assert.DirExists(t, folder)
				assert.Equal(t, folder, opts.WorkingDir)
				assert.Equal(t, hermes, opts.AgentProvider)
				return tc.fails
			})
			repo := pathutil.Canonicalize(initRepo(t))
			f, run := oldRunInWorktree(t, repo, func(worktree string) {
				if tc.changed {
					writeIn(t, worktree, "new.txt", "new")
				}
			}, withRegistry(registry))
			worktree := run.Folders[0].Worktree
			dir := worktree
			if tc.subdir {
				dir = filepath.Join(worktree, "sub")
			}
			f.exec(t, `UPDATE agents SET agent_provider = ?, working_dir = ? WHERE id = ?`, tc.provider, dir, run.AgentID)
			f.cleansUp(t)
			if tc.asked {
				assert.Equal(t, []string{worktree}, asked)
			} else {
				assert.Empty(t, asked)
			}
			if tc.changed {
				assert.DirExists(t, worktree)
			} else {
				assert.NoDirExists(t, worktree)
			}
		})
	}
}

// registryWithUntrust returns the programs of the tests, of which only one has a list of trusted folders.
func registryWithUntrust(t *testing.T, provider leapmuxv1.AgentProvider, untrust func(opts agent.Options, folder string) error) *agent.Registry {
	t.Helper()
	registrations := []agent.Registration{}
	for _, other := range testRegistry.Providers() {
		registration, _ := testRegistry.Registration(other)
		registration.UntrustFolder = nil
		if other == provider {
			registration.UntrustFolder = func(_ context.Context, opts agent.Options, folder string) error { return untrust(opts, folder) }
		}
		registrations = append(registrations, registration)
	}
	registry, err := agent.NewRegistry(registrations...)
	require.NoError(t, err)
	return registry
}

// The close of a tab against the layout of a real Hub, for each kind of tab that a run can leave.
func TestCloseTabAsWorker(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL, leapmuxv1.TabType_TAB_TYPE_FILE} {
		for _, published := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s published=%t", kind, published), func(t *testing.T) {
				t.Parallel()
				hub := newRecoveryPublicationHub(t)
				directory := t.TempDir()
				cfg := hub.config(openRecoveryDatabase(t, filepath.Join(directory, "worker.db")), directory)
				reached := make(chan struct{}, 100)
				if !published {
					cfg.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
						reached <- struct{}{}
						return nil, errors.New("the Hub is away")
					}
				}
				svc, dispatcher := newRecoveryService(t, cfg)
				svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
					return nil, nil
				}
				withoutTerminalProcess(svc)
				method, request := recoveryCreationRequest(t, kind, hub.intent("tab"), t.TempDir())
				created := make(chan struct{})
				go func() {
					defer close(created)
					dispatchRecoveryRequest(creationOutcomeContext(t), svc, dispatcher, method, request, newTestWriter())
				}()
				tab := &leapmuxv1.TabIdent{TabType: kind, TabId: "tab"}
				key := db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: svc.WorkerID, TabID: "tab"}
				isOpen := func() bool {
					open, err := tabResourcePresent(t.Context(), svc.Queries, hub.owner, kind, "tab")
					require.NoError(t, err)
					return open
				}
				if published {
					testutil.Receive(t, created, "the tab is there")
					_, err := hub.store.Layout().GetTab(t.Context(), hub.owner, "tab")
					require.NoError(t, err)
					hub.pin(t, "tab", true)
					pinned, err := svc.closeTabAsWorker(t.Context(), hub.owner, tab)
					require.NoError(t, err)
					assert.True(t, pinned)
					assert.True(t, isOpen())
					assert.Contains(t, hub.tabs(t), "tab")
					hub.pin(t, "tab", false)
				} else {
					testutil.Receive(t, reached, "the creation waits for the Hub")
					require.True(t, isOpen())
				}
				for range 2 {
					pinned, err := svc.closeTabAsWorker(creationOutcomeContext(t), hub.owner, tab)
					require.NoError(t, err, "a second call finds nothing to do")
					assert.False(t, pinned)
					assert.False(t, isOpen())
					assert.NotContains(t, hub.tabs(t), "tab")
				}
				testutil.Receive(t, created, "nothing waits for the creation")
				row, err := svc.Queries.GetTabCreation(t.Context(), key)
				require.NoError(t, err)
				assert.False(t, row.TeardownPending)
				assert.NotEqual(t, int64(closedByWorker), row.CancelMode.Int64, "no row has this mode")
				require.NoError(t, svc.ResolvePendingTabCreations(t.Context()))

				late := &leapmuxv1.TabPublication{}
				require.NoError(t, proto.Unmarshal(row.PublicationPayload, late))
				answer, err := hub.engine.PublishTab(t.Context(), hub.owner, hub.workerID, late, nil)
				require.NoError(t, err)
				assert.NotContains(t, hub.tabs(t), "tab", "a late publication opens nothing: %v", answer)
			})
		}
	}
}

func (h *recoveryPublicationHub) pin(t *testing.T, tabID string, pinned bool) {
	t.Helper()
	require.NoError(t, h.store.Layout().UpdateTabPinned(t.Context(), store.UpdateTabPinnedParams{
		UserID: h.owner, TabID: tabID, Pinned: pinned, Position: "b", UpdatedRev: 1,
	}))
}

// A fault of Git passes, so the folder stays with a reason, and the next cleanup deletes it.
func TestAutomationCleanup_AFaultOfGit(t *testing.T) {
	t.Parallel()
	assert.Equal(t, folderFate{reason: "Git took too long"}, failedFor("it", fmt.Errorf("git status: %w", context.DeadlineExceeded)))
	assert.Equal(t, folderFate{reason: "LeapMux could not delete its branch: fatal: no", deletionFailed: true}, failedFor("its branch", errors.New("fatal: no.\nhint: more")))

	f, run := oldRunInWorktree(t, initRepo(t), nil)
	worktree := run.Folders[0].Worktree
	index := git(t, worktree, "rev-parse", "--path-format=absolute", "--git-path", "index")
	good, err := os.ReadFile(index)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(index, []byte("broken"), 0o600))
	f.cleansUp(t)
	after := f.byID(t, run.ID)
	require.Len(t, after.Folders, 1)
	assert.Contains(t, after.Folders[0].Kept, "LeapMux could not delete it: ")
	assert.False(t, after.Folders[0].StaysForGood)
	assert.DirExists(t, worktree)

	require.NoError(t, os.WriteFile(index, good, 0o600))
	f.cleansUp(t)
	assert.NoDirExists(t, worktree)
	assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
}
