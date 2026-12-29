package cmd

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// ciTokenScope is the scope of the token in site/content/docs/guides/run-in-ci.md.
const ciTokenScope = "workspace:write agent:write worker:exec git:read"

// ciWorker is the Worker build-box of that guide.
type ciWorker struct{ creationPublicationDispatcher }

func (d *ciWorker) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure:
		writeProtoResponse(w, &leapmuxv1.GetWorkerSystemInfoResponse{Name: "build-box"})
	case leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure:
		writeProtoResponse(w, &leapmuxv1.ListAvailableProvidersResponse{Providers: []*leapmuxv1.AvailableAgentProvider{{
			Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, PermissionPresets: []*leapmuxv1.PermissionPreset{{Kind: smartPreset}},
		}}})
	default:
		d.creationPublicationDispatcher.DispatchWith(ctx, caller, req, w)
	}
}

// ciEnv is a runner that is signed in with the token of the guide. The account has the workspaces
// CI, Old, which is archived, and one without a title.
type ciEnv struct {
	worker  *ciWorker
	hub     *recordingHub
	harness *hubChannelHarness
	created []*leapmuxv1.CreateWorkspaceRequest
}

var ciWorkspace, ciArchived, ciUntitled = fullTestID("ci"), fullTestID("old"), fullTestID("untitled")

func startCI(t *testing.T, workers ...*leapmuxv1.Worker) *ciEnv {
	t.Helper()
	e := &ciEnv{worker: &ciWorker{}}
	e.hub = &recordingHub{
		workers: workers,
		layout: newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").
			tabOnWorker(fullTestID("agent"), "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).st,
		workspaces: []*leapmuxv1.Workspace{
			{Id: ciWorkspace, CreatedBy: hubChannelUser},
			{Id: ciArchived, CreatedBy: hubChannelUser, ArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED},
			{Id: ciUntitled, CreatedBy: hubChannelUser},
		},
		titles: map[string]string{ciWorkspace: "CI", ciArchived: "Old"},
		sections: &leapmuxv1.ListSectionsResponse{
			Sections: []*leapmuxv1.Section{{Id: "archive", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED}},
			Items:    []*leapmuxv1.SectionItem{{WorkspaceId: ciArchived, SectionId: "archive"}},
		},
		createWorkspace: func(req *leapmuxv1.CreateWorkspaceRequest) (*leapmuxv1.CreateWorkspaceResponse, error) {
			e.created = append(e.created, req)
			return &leapmuxv1.CreateWorkspaceResponse{Workspace: &leapmuxv1.Workspace{Id: req.GetWorkspaceId()}}, nil
		},
	}
	e.harness = startHubChannelHarness(t, e.hub, e.worker)
	grant, err := authscope.Parse(ciTokenScope)
	require.NoError(t, err)
	e.harness.granted = grant.Close()
	t.Setenv("LEAPMUX_HUB", e.harness.url)
	return e
}

func listedTitles(t *testing.T) map[string]string {
	t.Helper()
	titles := map[string]string{}
	for _, row := range runControl(t, "workspace", "list", "--archived").Data(t)["workspaces"].([]any) {
		row := row.(map[string]any)
		titles[row["id"].(string)] = row["title"].(string)
		if row["title"] == unavailableTitle {
			assert.Equal(t, false, row["title_available"])
		} else {
			assert.NotContains(t, row, "title_available")
		}
	}
	return titles
}

func TestWorkspaceTitles_TheTokenOfTheCIGuideSelectsAWorkspaceByItsTitle(t *testing.T) {
	e := startCI(t, onlineWorkers("worker-A")...)

	runControl(t, "agent", "open", "--provider", "claude", "--permissions", "smart", "--worker", "name:build-box",
		"--workspace", "title:CI", "--dir", "/srv/ci/1-1", "--title", "Review 1", "--request-id", "open-1-1").ok(t)
	calls := e.worker.recorded()
	require.Len(t, calls, 1)
	assert.Equal(t, ciWorkspace, calls[0].in.(*leapmuxv1.OpenAgentRequest).GetCreation().GetPlacement().GetWorkspaceId())

	// The machine answered, so the third workspace has no title. Nobody has to guess about it.
	assert.Equal(t, map[string]string{ciWorkspace: "CI", ciArchived: "Old", ciUntitled: noTitle}, listedTitles(t))
	assert.Equal(t, "CI", runControl(t, "workspace", "get", "title:CI").Data(t)["title"])
	assert.Equal(t, ciArchived, runControl(t, "workspace", "get", "title:Old").Data(t)["id"], "a title also selects an archived workspace")
	assert.Len(t, runControl(t, "tab", "list", "--workspace", "title:CI").Data(t)["tabs"], 1)
	assert.Contains(t, runControl(t, "tree").Stdout, `"CI"`)
	runControl(t, "workspace", "get", "title:CI 2").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, runControl(t, "tree").Stdout, noTitle)
}

func TestWorkspaceTitles_TheTokenOfTheCIGuideWritesATitle(t *testing.T) {
	e := startCI(t, onlineWorkers("worker-A")...)
	created := runControl(t, "workspace", "create", " New ").Data(t)
	require.Len(t, e.created, 1)
	assert.Equal(t, map[string]any{"id": e.created[0].GetWorkspaceId(), "title": "New"}, created)

	opens := e.harness.channelOpens()
	assert.Equal(t, map[string]any{"id": ciWorkspace, "title": "CI 2"}, runControl(t, "workspace", "rename", "title:CI", "CI 2").Data(t))
	assert.Equal(t, 1, e.harness.channelOpens()-opens, "the machine that gave the titles also saves the new one")
	assert.Equal(t, "CI 2", e.harness.titles.title(ciWorkspace))
	sets := e.harness.titles.sets
	require.Len(t, sets, 2)
	assert.NotEmpty(t, sets[0].GetChangeId())
	assert.NotEqual(t, sets[0].GetChangeId(), sets[1].GetChangeId())
	assert.Empty(t, sets[1].GetExpectedChangeId(), "the last writer wins")
	assert.True(t, sets[0].GetNewWorkspace())
	assert.False(t, sets[1].GetNewWorkspace())

	f := runControl(t, "workspace", "rename", "id:"+ciArchived, "Newer").requireFailure(t, cli.CodeConflict)
	assert.Equal(t, "cannot rename an archived workspace", f.Message)
	assert.Equal(t, []string{"restore it first: leapmux workspace unarchive " + ciArchived}, f.Hints)
	for _, invalid := range []string{" ", "\u0000", strings.Repeat("x", 2000)} {
		runControl(t, "workspace", "rename", "id:"+ciWorkspace, invalid).requireFailure(t, cli.CodeUsage)
		runControl(t, "workspace", "create", invalid).requireFailure(t, cli.CodeUsage)
	}
	assert.Len(t, e.created, 1)
	assert.Len(t, e.harness.titles.sets, 2)
}

func TestWorkspaceTitles_WithoutAMachineThatGivesThem(t *testing.T) {
	for name, tc := range map[string]struct {
		workers []*leapmuxv1.Worker
		prepare func(e *ciEnv)
		opens   int
	}{
		"no machine is online": {workers: []*leapmuxv1.Worker{{Id: "worker-A"}}},
		"every machine fails": {workers: onlineWorkers("worker-A", "worker-B"), opens: 2, prepare: func(e *ciEnv) {
			e.harness.titles.failWith(leapmuxv1connect.WorkerPrivateServiceListWorkspaceInfoProcedure, codes.Internal, "the disk is broken")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			e := startCI(t, tc.workers...)
			if tc.prepare != nil {
				tc.prepare(e)
			}
			assert.Equal(t, map[string]string{ciWorkspace: unavailableTitle, ciArchived: unavailableTitle, ciUntitled: unavailableTitle}, listedTitles(t))
			assert.Equal(t, tc.opens, e.harness.channelOpens())
			f := runControl(t, "workspace", "get", "title:CI").requireFailure(t, cli.CodeUnavailable)
			assert.Equal(t, `cannot resolve title "CI" because metadata is unavailable for 3 of the listed objects`, f.Message)
			for _, bare := range []string{"CI", "Fix the login"} {
				runControl(t, "workspace", "get", bare).requireFailure(t, cli.CodeUnavailable)
			}
			assert.Equal(t, unavailableTitle, runControl(t, "workspace", "get", "id:"+ciWorkspace).Data(t)["title"])

			runControl(t, "workspace", "create", "New").requireFailure(t, cli.CodeWorkerOffline)
			runControl(t, "workspace", "rename", "id:"+ciWorkspace, "New").requireFailure(t, cli.CodeWorkerOffline)
			assert.Empty(t, e.created, "without a machine for the title, the command creates nothing")
			assert.Empty(t, e.harness.titles.sets)
		})
	}
}

// A machine without the present copy gives no titles and renames nothing, but it can keep the title
// of a new workspace.
func TestWorkspaceTitles_WhenEveryMachineWaits(t *testing.T) {
	for name, tc := range map[string]struct {
		status leapmuxv1.AccountStoreStatus
		reason string
	}{
		"for its first copy":    {storeWaitsForFirst, "the machine waits for its first copy of the titles"},
		"with an old copy":      {storeWaitsForCopy, "the machine has an old copy of the titles and waits for the last changes"},
		"for the Hub to answer": {leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_CONNECTING, "the machine did not get the last changes of the titles from the Hub yet"},
	} {
		t.Run(name, func(t *testing.T) {
			e := startCI(t, onlineWorkers("worker-A")...)
			e.harness.titles.status = tc.status
			assert.Equal(t, map[string]string{ciWorkspace: unavailableTitle, ciArchived: unavailableTitle, ciUntitled: unavailableTitle}, listedTitles(t))
			assert.Equal(t, 1, e.harness.channelOpens())
			runControl(t, "workspace", "get", "title:CI").requireFailure(t, cli.CodeUnavailable)
			f := runControl(t, "workspace", "rename", "id:"+ciWorkspace, "New").requireFailure(t, cli.CodeWorkerOffline)
			assert.Equal(t, "none of your online machines can give or change the title of a workspace now: "+tc.reason, f.Message)
			assert.Empty(t, e.harness.titles.sets)

			created := runControl(t, "workspace", "create", "New").Data(t)
			require.Len(t, e.created, 1)
			assert.Equal(t, map[string]any{"id": e.created[0].GetWorkspaceId(), "title": "New"}, created)
			require.Len(t, e.harness.titles.sets, 1)
			assert.True(t, e.harness.titles.sets[0].GetNewWorkspace())
			assert.Equal(t, "New", e.harness.titles.title(e.created[0].GetWorkspaceId()))
		})
	}
}

func TestWorkspaceCreate_ReportsAWorkspaceWhoseTitleFailed(t *testing.T) {
	e := startCI(t, onlineWorkers("worker-A")...)
	e.harness.titles.failWith(leapmuxv1connect.WorkerPrivateServiceSetWorkspaceTitleProcedure, codes.Unavailable, "the machine is offline")
	out := runControlText(t, "workspace", "create", "New")
	assert.Equal(t, cli.ExitUnavailable, out.Code)
	require.Len(t, e.created, 1)
	id := e.created[0].GetWorkspaceId()
	assert.Contains(t, out.Stdout, cli.ShortID(id))
	assert.Contains(t, out.Stdout, unavailableTitle)
	assert.Contains(t, out.Stderr, "workspace "+id+" exists now, but its title is not saved: the machine is offline")
	assert.Contains(t, out.Stderr, "set the title: leapmux workspace rename "+id+" <title>")
	quiet := runControlText(t, "workspace", "create", "New", "-q")
	require.Len(t, e.created, 2)
	assert.Equal(t, e.created[1].GetWorkspaceId()+"\n", quiet.Stdout, "a script still gets the ID")
	assert.Equal(t, cli.ExitUnavailable, quiet.Code)
}

// The command prefers the machine that it uses anyway.
func TestWorkspaceTitles_TheSelectedMachineGivesThem(t *testing.T) {
	// Opening a post-quantum channel on a loaded runner can exceed nextTitleMachineDelay (1s)
	// and trigger hedging onto fallback Workers; freeze the hedging clock here.
	previousClock := titleMachineClock
	titleMachineClock = testutil.NewQuartzMock(t)
	defer func() { titleMachineClock = previousClock }()

	e := startCI(t, onlineWorkers("worker-A", "worker-B", "worker-C")...)
	runControl(t, "workspace", "list").ok(t)
	assert.Equal(t, []string{"worker-A"}, e.harness.openedWorkers())
	require.NoError(t, control.SaveContext(control.ContextConfig{Hub: e.harness.url, Worker: "worker-C"}))
	runControl(t, "workspace", "list").ok(t)
	assert.Equal(t, []string{"worker-A", "worker-C"}, e.harness.openedWorkers())
}

func TestContextUse_StoresTheIDOfAWorkspace(t *testing.T) {
	e := startCI(t, onlineWorkers("worker-A")...)
	assert.Equal(t, ciWorkspace, runControl(t, "context", "use", "--workspace", "title:CI").Data(t)["workspace"])
	assert.Equal(t, ciArchived, runControl(t, "context", "use", "--workspace", "Old", "--ssh", "gpu-box").Data(t)["workspace"], "the command only saves the SSH host")
	opens := e.harness.channelOpens()
	assert.Equal(t, ciWorkspace, runControl(t, "context", "use", "--workspace", "id:"+ciWorkspace).Data(t)["workspace"])
	assert.Equal(t, opens, e.harness.channelOpens(), "an ID needs no title")
	runControl(t, "context", "use", "--workspace", "title:CI 3").requireFailure(t, cli.CodeNotFound)
	cfg, err := control.LoadContext()
	require.NoError(t, err)
	assert.Equal(t, ciWorkspace, cfg.Workspace, "a failure changes nothing")
}

// askedMachines answers the question of firstMachine for each Worker.
type askedMachines struct {
	asked  chan string
	answer map[string]chan error
}

func newAskedMachines(ids ...string) *askedMachines {
	a := &askedMachines{asked: make(chan string, len(ids)), answer: map[string]chan error{}}
	for _, id := range ids {
		a.answer[id] = make(chan error, 1)
	}
	return a
}

func (a *askedMachines) ask(ctx context.Context, id string) (*titleMachine, error) {
	a.asked <- id
	select {
	case err := <-a.answer[id]:
		if err != nil {
			return nil, err
		}
		return &titleMachine{channel: newPersistentWorkerChannel(nil, id)}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestFirstMachine(t *testing.T) {
	type result struct {
		machine *titleMachine
		err     error
	}
	start := func(t *testing.T, a *askedMachines, ids ...string) (context.Context, func(), chan result) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)
		done := make(chan result, 1)
		go func() {
			machine, failures := firstMachine(ctx, clock, ids, a.ask, func(*titleMachine) {})
			if len(failures) > 0 {
				done <- result{err: noTitleMachineError(failures)}
				return
			}
			done <- result{machine: machine}
		}()
		return ctx, func() { clock.Advance(nextTitleMachineDelay).MustWait(ctx) }, done
	}
	t.Run("a machine that hangs gives the turn to the next one after a second", func(t *testing.T) {
		t.Parallel()
		a := newAskedMachines("a", "b", "c")
		ctx, wait, done := start(t, a, "a", "b", "c")
		assert.Equal(t, "a", receive(t, ctx, a.asked))
		wait()
		assert.Equal(t, "b", receive(t, ctx, a.asked))
		a.answer["b"] <- nil
		got := receive(t, ctx, done)
		require.NoError(t, got.err)
		assert.Equal(t, "b", got.machine.channel.workerID)
		assert.Empty(t, a.asked, "the third machine needs no question")
	})
	t.Run("a machine that fails gives the turn at once", func(t *testing.T) {
		t.Parallel()
		a := newAskedMachines("a", "b")
		ctx, _, done := start(t, a, "a", "b")
		a.answer["a"] <- errors.New("no such file")
		a.answer["b"] <- cli.Newf(cli.CodePermissionDenied, "not granted")
		got := receive(t, ctx, done)
		assert.Equal(t, cli.CodeWorkerOffline, cli.FromError(got.err).Code)
		assert.ErrorContains(t, got.err, "no such file")
	})
	t.Run("a machine that fails gives the next one a full delay before hedging", func(t *testing.T) {
		t.Parallel()
		a := newAskedMachines("a", "b", "c")
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)
		done := make(chan result, 1)
		go func() {
			machine, failures := firstMachine(ctx, clock, []string{"a", "b", "c"}, a.ask, func(*titleMachine) {})
			if len(failures) > 0 {
				done <- result{err: noTitleMachineError(failures)}
				return
			}
			done <- result{machine: machine}
		}()
		assert.Equal(t, "a", receive(t, ctx, a.asked))
		clock.Advance(nextTitleMachineDelay - 100*time.Millisecond).MustWait(ctx)
		a.answer["a"] <- errors.New("broken")
		assert.Equal(t, "b", receive(t, ctx, a.asked))
		// Advancing past the original 1s mark must not start "c" early.
		clock.Advance(200 * time.Millisecond).MustWait(ctx)
		assert.Empty(t, a.asked, "b should still have its own delay window")
		// Advancing the rest of b's full delay starts "c".
		clock.Advance(nextTitleMachineDelay - 200*time.Millisecond).MustWait(ctx)
		assert.Equal(t, "c", receive(t, ctx, a.asked))
		a.answer["c"] <- nil
		got := receive(t, ctx, done)
		require.NoError(t, got.err)
		assert.Equal(t, "c", got.machine.channel.workerID)
	})
	t.Run("a refused credential is no offline machine", func(t *testing.T) {
		t.Parallel()
		a := newAskedMachines("a")
		ctx, _, done := start(t, a, "a")
		a.answer["a"] <- cli.Newf(cli.CodePermissionDenied, "not granted")
		assert.Equal(t, cli.CodePermissionDenied, cli.FromError(receive(t, ctx, done).err).Code)
	})
}

// storeMachineAt is a machine at one place of its copy.
type storeMachineAt struct {
	at     leapmuxv1.AccountStoreStatus
	closed bool
}

func (m *storeMachineAt) status() leapmuxv1.AccountStoreStatus { return m.at }

func (m *storeMachineAt) close() { m.closed = true }

func TestFirstReadyMachine(t *testing.T) {
	t.Parallel()
	const connecting = leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_CONNECTING
	for name, tc := range map[string]struct {
		// machines holds the place of each machine, and 0 for one that fails.
		machines       []leapmuxv1.AccountStoreStatus
		ready, waiting int
		failures       int
	}{
		"the first ready one":                      {machines: []leapmuxv1.AccountStoreStatus{storeWaitsForCopy, 0, storeReady}, ready: 2, waiting: -1},
		"an old copy is better than none":          {machines: []leapmuxv1.AccountStoreStatus{storeWaitsForFirst, 0, storeWaitsForCopy}, ready: -1, waiting: 2, failures: 3},
		"a machine that did not reach the Hub yet": {machines: []leapmuxv1.AccountStoreStatus{storeWaitsForFirst, connecting}, ready: -1, waiting: 1, failures: 2},
		"no copy at all":                           {machines: []leapmuxv1.AccountStoreStatus{storeWaitsForFirst, storeWaitsForFirst}, ready: -1, waiting: 0, failures: 2},
		"every machine fails":                      {machines: []leapmuxv1.AccountStoreStatus{0, 0}, ready: -1, waiting: -1, failures: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			machines, ids := map[string]*storeMachineAt{}, []string{}
			for i, at := range tc.machines {
				id := strconv.Itoa(i)
				machines[id], ids = &storeMachineAt{at: at}, append(ids, id)
			}
			ready, waiting, failures := firstReadyMachine(testutil.DeadlineContext(t), testutil.NewQuartzMock(t), ids, func(_ context.Context, id string) (*storeMachineAt, error) {
				if machines[id].at == 0 {
					return nil, errors.New("no answer")
				}
				return machines[id], nil
			})
			assert.Same(t, machines[strconv.Itoa(tc.ready)], ready)
			assert.Same(t, machines[strconv.Itoa(tc.waiting)], waiting)
			assert.Len(t, failures, tc.failures)
			for id, machine := range machines {
				if machine.at != 0 {
					assert.Equal(t, machine != ready && machine != waiting, machine.closed, "machine %s", id)
				}
			}
		})
	}
}

// The search ends after titleMachineLimit, also when every machine hangs.
func TestFindTitleMachine_EndsWhenEveryMachineHangs(t *testing.T) {
	e := startCI(t, onlineWorkers("worker-A")...)
	entered := make(chan struct{}, 1)
	e.harness.titles.before = func(ctx context.Context, _ string) *titleFailure {
		entered <- struct{}{}
		<-ctx.Done()
		return &titleFailure{code: codes.Canceled}
	}
	ctx, clock := testutil.DeadlineContext(t), testutil.NewQuartzMock(t)
	client, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := findTitleMachine(ctx, clock, client, func(context.Context) ([]*leapmuxv1.Worker, error) { return onlineWorkers("worker-A"), nil }, "")
		done <- err
	}()
	receive(t, ctx, entered)
	for range 5 {
		clock.Advance(nextTitleMachineDelay).MustWait(ctx)
	}
	assert.Equal(t, cli.CodeWorkerOffline, cli.FromError(receive(t, ctx, done)).Code)
}

// The Hub stores the workspaces, and a machine their titles.
func TestWorkspaceCommands_ShowSelectAndChangeTheTitles(t *testing.T) {
	startAccountHub(t)
	created := runControl(t, "workspace", "create", " Alpha ").Data(t)
	alpha := created["id"].(string)
	assert.Equal(t, "Alpha", created["title"])
	beta := runControl(t, "workspace", "create", "Beta").Data(t)["id"].(string)

	rows := func(args ...string) map[string]map[string]any {
		t.Helper()
		byID := map[string]map[string]any{}
		for _, row := range runControl(t, append([]string{"workspace", "list"}, args...)...).Data(t)["workspaces"].([]any) {
			byID[row.(map[string]any)["id"].(string)] = row.(map[string]any)
		}
		return byID
	}

	renamed := runControl(t, "workspace", "rename", "title:Alpha", "Gamma").Data(t)
	assert.Equal(t, map[string]any{"id": alpha, "title": "Gamma"}, renamed)
	runControl(t, "workspace", "rename", "title:Alpha", "Delta").requireFailure(t, cli.CodeNotFound)
	runControl(t, "workspace", "rename", "id:"+alpha, "Gamma 2").ok(t)
	runControl(t, "workspace", "rename", "title:Gamma 2", "Gamma").ok(t)

	assert.Equal(t, map[string]any{"id": beta, "pinned": true}, runControl(t, "workspace", "pin", "title:Beta").Data(t))
	assert.Equal(t, true, rows()[beta]["pinned"])
	runControl(t, "workspace", "unpin", "Beta").ok(t)
	assert.NotContains(t, rows()[beta], "pinned")

	runControl(t, "workspace", "archive", "title:Gamma").ok(t)
	runControl(t, "workspace", "rename", "title:Gamma", "Delta").requireFailure(t, cli.CodeConflict)
	assert.NotContains(t, rows(), alpha)
	all := rows("--archived")
	require.Len(t, all, 2)
	assert.Equal(t, "Gamma", all[alpha]["title"])
	assert.Equal(t, true, all[alpha]["archived"])
	assert.NotContains(t, all[beta], "archived")

	assert.Equal(t, alpha, runControl(t, "workspace", "unarchive", "title:Gamma").Data(t)["id"], "a title also selects an archived workspace")
	assert.Equal(t, "Gamma", rows()[alpha]["title"])
	runControl(t, "workspace", "rename", "id:"+fullTestID("gone"), "Delta").requireFailure(t, cli.CodeNotFound)
}
