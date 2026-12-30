package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
)

func TestAgentDirectories(t *testing.T) {
	t.Parallel()
	root := pathutil.Canonicalize(t.TempDir())
	file := filepath.Join(root, "file")
	require.NoError(t, os.WriteFile(file, []byte("test"), 0600))
	var dirs []string
	for i := range 33 {
		dir := filepath.Join(root, fmt.Sprintf("자료 %d", i))
		require.NoError(t, os.Mkdir(dir, 0700))
		dirs = append(dirs, dir)
	}
	primary, err := captureLaunchDirectory(root)
	require.NoError(t, err)
	got, err := validateAdditionalDirs(primary, dirs[:32])
	require.NoError(t, err)
	require.Len(t, got, 32)
	for i, selected := range got {
		require.Equal(t, dirs[i], selected.Path)
	}
	for _, bad := range [][]string{{""}, {"relative"}, {"a\x00b"}, {file}, {root}, {dirs[0], dirs[0]}, dirs, {filepath.Join(root, "absent")}, {strings.Repeat("x", 65536)}} {
		_, err := validateAdditionalDirs(primary, bad)
		require.Error(t, err)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(root, "alias")
		require.NoError(t, os.Symlink(dirs[0], link))
		_, err := validateAdditionalDirs(primary, []string{link, dirs[0]})
		require.Error(t, err)
	}
}

func TestStoredAgentDirectories(t *testing.T) {
	t.Parallel()
	root := pathutil.Canonicalize(t.TempDir())
	row := db.Agent{WorkingDir: root, AdditionalDirs: "[]"}
	empty, err := storedAgentDirectories(row)
	require.NoError(t, err)
	require.Equal(t, root, empty.WorkingDir)
	require.Equal(t, []string{}, empty.AdditionalDirs)

	encode := func(paths []string) string {
		t.Helper()
		raw, err := json.Marshal(paths)
		require.NoError(t, err)
		return string(raw)
	}
	paths := make([]string, 33)
	for i := range paths {
		paths[i] = filepath.Join(root, fmt.Sprintf("docs %d", i))
	}
	row.AdditionalDirs = encode(paths[:32])
	full, err := storedAgentDirectories(row)
	require.NoError(t, err)
	require.Equal(t, paths[:32], full.AdditionalDirs)

	for _, raw := range []string{
		"", "null", "[", "{}", "[null]", `["relative"]`, encode(paths),
		encode([]string{paths[0], paths[1] + string(filepath.Separator) + "."}),
		encode([]string{paths[0], paths[1] + "\x00suffix"}),
	} {
		row.AdditionalDirs = raw
		invalid, err := storedAgentDirectories(row)
		require.Error(t, err, "stored input %q", raw)
		require.Zero(t, invalid, "invalid data must not yield a partial grant")
	}
}

func TestOpenAgentRejectsSamePathDirectoryReplacement(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"admission", "publication"} {
		for _, role := range []string{"primary", "additional"} {
			t.Run(phase+"/"+role, func(t *testing.T) {
				t.Parallel()
				svc, dispatcher, writer := setupTestService(t)
				defer drainAllInFlight(svc)
				primary, additional := pathutil.Canonicalize(t.TempDir()), pathutil.Canonicalize(t.TempDir())
				path := primary
				if role == "additional" {
					path = additional
				}
				// Keep both directory objects alive to rule out file index reuse.
				replace := func() error {
					if err := os.Rename(path, path+"-old"); err != nil {
						return err
					}
					return os.Mkdir(path, 0o700)
				}
				t.Cleanup(func() { require.NoError(t, os.RemoveAll(path+"-old")) })
				if phase == "admission" {
					svc.worktreeLifecycle.beforeAdmissionFn = func() {
						if err := replace(); err != nil {
							panic(err)
						}
					}
				} else {
					svc.PublishTab = func(ctx context.Context, publication *pb.TabPublication) (*pb.PublishTabResponse, error) {
						if err := replace(); err != nil {
							return nil, err
						}
						return fixturePublishTab(ctx, publication)
					}
				}
				var starts atomic.Int32
				svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
					starts.Add(1)
					return nil, errors.New("the provider was dispatched")
				}
				dispatch(dispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{
					Creation: creationIntent("directory-replacement"),
					Launch:   &pb.AgentLaunch{WorkingDir: primary, AdditionalDirs: []string{additional}},
				}, writer)
				svc.AgentStartup.WaitForInFlight()
				if phase == "admission" {
					require.Equal(t, pb.RpcErrorReason_RPC_ERROR_REASON_TAB_CREATION_REFUSED, requireRejection(t, writer, codes.FailedPrecondition).reason)
					require.Zero(t, countAgentRows(t, svc))
				} else {
					requireNoRejection(t, writer)
					row, err := svc.Queries.GetAgentByID(t.Context(), "directory-replacement")
					require.NoError(t, err)
					require.Contains(t, row.StartupError, "directory changed")
				}
				require.Zero(t, starts.Load())
			})
		}
	}
}

func TestOpenAgentRejectsUnrepresentableCanonicalDirectory(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"control\ncharacter", string([]byte{0xff})} {
		t.Run(fmt.Sprintf("%q", name), func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "windows" || (name == string([]byte{0xff}) && runtime.GOOS != "linux") {
				t.Skip("the host filesystem may reject the test filename")
			}
			svc, dispatcher, writer := setupTestService(t)
			defer drainAllInFlight(svc)
			svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
				return nil, errors.New("unexpected provider dispatch")
			}
			root := t.TempDir()
			target := filepath.Join(root, name)
			require.NoError(t, os.Mkdir(target, 0o700))
			alias := filepath.Join(root, "representable")
			require.NoError(t, os.Symlink(target, alias))
			dispatch(dispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{
				Creation: creationIntent("invalid-canonical"),
				Launch:   &pb.AgentLaunch{WorkingDir: t.TempDir(), AdditionalDirs: []string{alias}},
			}, writer)
			requireRejection(t, writer, codes.InvalidArgument)
			require.Zero(t, countAgentRows(t, svc))
		})
	}
}

func TestAgentAdditionalDirectoriesAcrossLaunchLifecycle(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"service restart", "settings restart", "crash recovery", "missing during recovery"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			ctx := creationOutcomeContext(t)
			hub := newRecoveryPublicationHub(t)
			dir := t.TempDir()
			databasePath := filepath.Join(dir, "worker.db")
			database := openRecoveryDatabase(t, databasePath)
			old, dispatcher := newRecoveryService(t, hub.config(database, dir))
			primary := pathutil.Canonicalize(t.TempDir())
			extraBase := pathutil.Canonicalize(t.TempDir())
			extras := []string{filepath.Join(extraBase, "2 docs"), filepath.Join(extraBase, "1 examples")}
			for _, extra := range extras {
				require.NoError(t, os.Mkdir(extra, 0o700))
			}
			const agentID = "ordered-directories"
			req := &pb.OpenAgentRequest{Creation: hub.intent(agentID), Launch: &pb.AgentLaunch{WorkingDir: primary, AdditionalDirs: extras}}
			starts := make(chan agent.Options, 4)
			launch := func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
				starts <- opts
				return old.Agents.StartAgentWith(ctx, opts, sink, func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
					return newNativeRestartProbeAgent(opts.AgentID), nil
				})
			}
			open := func() *testResponseWriter {
				w := newTestWriter()
				dispatchRecoveryRequest(ctx, old, dispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, req, w)
				return w
			}
			assertOptions := func() {
				t.Helper()
				select {
				case opts := <-starts:
					require.Equal(t, primary, opts.WorkingDir)
					require.Equal(t, extras, opts.AdditionalDirs)
				case <-ctx.Done():
					t.Fatal("the expected launch did not reach the provider")
				}
			}
			if scenario == "service restart" || scenario == "settings restart" {
				old.startAgentFn = launch
				requireNoRejection(t, open())
				old.AgentStartup.WaitForInFlight()
				assertOptions()
				require.NoError(t, old.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: agentID, AgentSessionID: "previous-native-session"}))
				if scenario == "settings restart" {
					row, err := old.Queries.GetAgentByID(ctx, agentID)
					require.NoError(t, err)
					prior := parseOptions(row.Options)
					next := prior.Clone()
					next[agent.OptionIDModel] = "sonnet"
					old.applySettingsViaRestart(row, next, prior, nil)
					assertOptions()
					require.Empty(t, starts)
					return
				}
			} else {
				old.commitCreationFn = func(tx *sql.Tx) error {
					if err := tx.Commit(); err != nil {
						return err
					}
					return errors.New("the Worker stopped before acknowledging its commit")
				}
				req.InitialMessage = new("Keep this queued until the directories are available")
				req.InitialMessageId = new("queued-directory-prompt")
				w := open()
				require.Len(t, w.rejections(), 1)
				require.Empty(t, starts)
				if scenario == "missing during recovery" {
					require.NoError(t, os.Remove(extras[1]))
				}
			}

			old.Shutdown()
			require.NoError(t, database.Close())
			fresh, _ := newRecoveryService(t, hub.config(openRecoveryDatabase(t, databasePath), dir))
			provider := newNativeRestartProbeAgent(agentID)
			start := func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
				starts <- opts
				return fresh.Agents.StartAgentWith(ctx, opts, sink, func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
					return provider, nil
				})
			}
			fresh.startAgentFn = start
			fresh.startBackgroundAgentFn = start
			var failedInput <-chan *pb.QueuedAgentInput
			if scenario == "missing during recovery" {
				failedInput = watchFailedQueuedInput(fresh, agentID)
			}
			if scenario == "service restart" {
				require.NoError(t, fresh.ensureAgentRunning(agentID, resumeStoredSession, backgroundStart))
			} else {
				require.NoError(t, fresh.ResolvePendingTabCreations(ctx))
			}
			fresh.AgentStartup.WaitForInFlight()
			if scenario == "missing during recovery" {
				row, err := fresh.Queries.GetAgentByID(ctx, agentID)
				require.NoError(t, err)
				require.NotEmpty(t, row.StartupError)
				require.Empty(t, starts)
				require.Empty(t, provider.sent)
				select {
				case item := <-failedInput:
					require.Equal(t, req.GetInitialMessageId(), item.GetId())
					require.Equal(t, req.GetInitialMessage(), item.GetText())
					require.Equal(t, pb.AgentInputState_AGENT_INPUT_STATE_FAILED, item.GetState())
				case <-ctx.Done():
					t.Fatal("the queued prompt did not report the refused startup")
				}
			} else {
				assertOptions()
			}
		})
	}
}

func TestOpenAgentScratchEnforcesMaxMessageSize(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	svc.MaxMessageSize = 64
	dispatch(dispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{
		Creation: creationIntent("oversized-scratch"),
		Launch: &pb.AgentLaunch{
			Scratch: true,
		},
		Title: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}, writer)
	requireRejection(t, writer, codes.InvalidArgument)
	require.Zero(t, countAgentRows(t, svc))
}

func TestLaunchDirectoryRecoveryPaths(t *testing.T) {
	t.Parallel()
	first, second, third := t.TempDir(), t.TempDir(), t.TempDir()
	primary, err := captureLaunchDirectory(first)
	require.NoError(t, err)
	extras := []string{second, third}
	selected, err := validateAdditionalDirs(primary, extras)
	require.NoError(t, err)
	raw, err := json.Marshal(agentDirectorySelection{Primary: &primary, Additional: selected})
	require.NoError(t, err)
	var saved agentDirectorySelection
	require.NoError(t, json.Unmarshal(raw, &saved))
	require.Error(t, saved.verify(first, []string{third, second}))
	require.Error(t, saved.verify(first, extras[:1]))
	t.Run("missing list", func(t *testing.T) { require.Error(t, (agentDirectorySelection{}).verify(first, extras[:1])) })
	replaceGitDirectory(t, second)
	require.NoError(t, saved.verify(first, extras))
	require.NoError(t, os.Remove(second))
	require.Error(t, saved.verify(first, extras))
	require.NoError(t, os.WriteFile(second, nil, 0600))
	require.Error(t, saved.verify(first, extras))
	require.NoError(t, os.Remove(second))
	if err := os.Symlink(third, second); err != nil {
		t.Skip(err)
	}
	require.Error(t, saved.verify(first, extras))
}

func TestSourceGuardBeforeGitMutation(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"checkout", "create", "worktree", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			svc, d, w := setupTestService(t)
			svc.GitRepos.Stop()
			repo := canonicalRepoDir(t)
			// Observe the mutation checkpoint before automatic rollback can hide a branch creation.
			_, err := svc.DB.ExecContext(t.Context(), `CREATE TABLE mutations (tab TEXT);
 CREATE TRIGGER observe_mutation AFTER UPDATE OF runtime_payload ON tab_creations
 WHEN length(NEW.runtime_payload)>0 AND json_type(CAST(NEW.runtime_payload AS TEXT),'$.Runtime.Startup.Result')='object'
 BEGIN INSERT INTO mutations VALUES(NEW.tab_id); END`)
			require.NoError(t, err)
			original := filepath.Join(t.TempDir(), "original")
			swap := func() {
				// Returning a fixture error from PublishTab would make the
				// creation coordinator retry publication indefinitely.
				if err := replaceLaunchDirectory(repo, original, ".git"); err != nil {
					t.Errorf("replace the guarded repository: %v", err)
				}
			}
			setup := createBranchSetup("topic", "")
			if mode == "checkout" {
				run(t, repo, "git", "branch", "topic")
				setup = checkoutBranchSetup("topic")
			}
			if mode == "worktree" {
				setup = createWorktreeSetup("topic", "")
			}
			var starts atomic.Int32
			svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
				starts.Add(1)
				if mode == "rollback" {
					swap()
				}
				return nil, errors.New("controlled failure")
			}
			svc.PublishTab = func(ctx context.Context, req *pb.TabPublication) (*pb.PublishTabResponse, error) {
				if mode != "rollback" {
					swap()
				}
				return fixturePublishTab(ctx, req)
			}
			dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Creation: creationIntent("guard"), Launch: &pb.AgentLaunch{WorkingDir: repo, GitSetup: setup}}, w)
			requireNoRejection(t, w)
			svc.AgentStartup.WaitForInFlight()
			require.DirExists(t, original)
			var checkpoints int
			require.NoError(t, svc.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM mutations WHERE tab=?", "guard").Scan(&checkpoints))
			if mode == "rollback" {
				require.Positive(t, checkpoints)
				require.EqualValues(t, 1, starts.Load())
				require.True(t, localBranchExists(t, repo, "topic"))
				return
			}
			require.Zero(t, checkpoints)
			require.Zero(t, starts.Load())
			require.Equal(t, "main", currentBranchName(t, repo))
			require.Equal(t, mode == "checkout", localBranchExists(t, repo, "topic"))
			require.NoDirExists(t, expectedWorktreePath(t, repo, "topic"))
		})
	}
}

func TestSourceGuardRejectsRetargetedWorkingDirectory(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	svc.GitRepos.Stop()
	repo := initRepo(t)
	sibling := addLinkedWorktree(t, repo, "sibling")
	run(t, repo, "git", "branch", "target")
	alias := filepath.Join(t.TempDir(), "source")
	if err := os.Symlink(repo, alias); err != nil {
		t.Skip(err)
	}
	svc.PublishTab = func(ctx context.Context, req *pb.TabPublication) (*pb.PublishTabResponse, error) {
		if err := os.Remove(alias); err != nil {
			return nil, err
		}
		if err := os.Symlink(sibling, alias); err != nil {
			return nil, err
		}
		return fixturePublishTab(ctx, req)
	}
	var starts atomic.Int32
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		starts.Add(1)
		return nil, errors.New("unexpected dispatch")
	}
	dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Creation: creationIntent("redirect"), Launch: &pb.AgentLaunch{WorkingDir: alias, GitSetup: checkoutBranchSetup("target")}}, w)
	requireNoRejection(t, w)
	svc.AgentStartup.WaitForInFlight()
	require.Zero(t, starts.Load())
	require.Equal(t, "sibling", currentBranchName(t, sibling))
	require.Equal(t, "main", currentBranchName(t, repo))
}

func TestBranchMutationRejectsSibling(t *testing.T) {
	t.Parallel()
	for _, create := range []bool{true, false} {
		t.Run(fmt.Sprint(create), func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			repo := canonicalRepoDir(t)
			first := addLinkedWorktree(t, repo, "first")
			other := addLinkedWorktree(t, repo, "other")
			setup := createBranchSetup("new-topic", "")
			if !create {
				run(t, repo, "git", "branch", "new-topic")
				setup = checkoutBranchSetup("new-topic")
			}
			guards := &directoryGuards{}
			defer guards.close()
			plan, err := svc.validateLaunchGitMode(t.Context(), first, setup, guards, nil)
			require.NoError(t, err)
			plan.sourceGuards = guards
			require.NoError(t, guards.guardSource(t.Context(), plan))
			pointer, err := os.ReadFile(filepath.Join(other, ".git"))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(first, ".git"), pointer, 0600))
			_, err = svc.executeGitMode(t.Context(), plan)
			require.Error(t, err)
			require.Equal(t, "other", currentBranchName(t, other))
		})
	}
}
