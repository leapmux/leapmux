package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/util/huburl"
	"github.com/leapmux/leapmux/worker"
	"github.com/leapmux/leapmux/worker/busywork"
)

// refuseCallsFixture is a Distributed app that is signed in as "usr", with a local Worker
// that is off.
type refuseCallsFixture struct {
	app    *App
	m      *DesktopLocalWorkerManager
	proxy  *HubProxy
	origin string
	dir    string
	epoch  uint64
	// configs and handles hold one item for each start, in order.
	configs []worker.ManagedConfig
	handles []*fakeManagedWorker
}

func newRefuseCallsFixture(t *testing.T) *refuseCallsFixture {
	t.Helper()
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	f := &refuseCallsFixture{app: app, m: app.localWorker}
	workersDir := t.TempDir()
	f.m.workersDir = func() (string, error) { return workersDir, nil }
	f.proxy, _ = newInMemoryDistributedProxy(t, app, "http://hub.example.test", "usr", "cookie")
	f.m.startManaged = func(_ context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
		cfg.OnConnectionState(worker.ConnectionState{Connected: true})
		handle := newFakeManagedWorker("wrk", busywork.Snapshot{})
		f.configs = append(f.configs, cfg)
		f.handles = append(f.handles, handle)
		return handle, nil
	}
	var err error
	f.origin, err = huburl.Origin(f.proxy.base)
	require.NoError(t, err)
	f.dir, err = f.m.dataDirFor(f.origin, "usr")
	require.NoError(t, err)
	f.epoch = f.status(t).GetResetEpoch()
	return f
}

func (f *refuseCallsFixture) status(t *testing.T) *desktoppb.LocalWorkerStatus {
	t.Helper()
	resp, err := f.app.GetLocalWorkerStatus(&desktoppb.GetLocalWorkerStatusRequest{ExpectedUserId: "usr"})
	require.NoError(t, err)
	return resp.GetStatus()
}

func (f *refuseCallsFixture) setRefuse(ctx context.Context, refuse bool) (*desktoppb.LocalWorkerStatus, error) {
	resp, err := f.app.SetLocalWorkerRefuseCalls(ctx, &desktoppb.SetLocalWorkerRefuseCallsRequest{
		ExpectedUserId: "usr", ResetEpoch: f.epoch, RefuseWorkerCalls: refuse,
	})
	return resp.GetStatus(), err
}

func (f *refuseCallsFixture) setEnabled(ctx context.Context, enabled bool) (*desktoppb.LocalWorkerStatus, error) {
	resp, err := f.app.SetLocalWorkerEnabled(ctx, &desktoppb.SetLocalWorkerEnabledRequest{
		ExpectedUserId: "usr", ResetEpoch: f.epoch, Enabled: enabled,
	})
	return resp.GetStatus(), err
}

func (f *refuseCallsFixture) stored(t *testing.T) localWorkerPreference {
	t.Helper()
	pref, found, err := readLocalWorkerPreference(f.dir, f.origin, "usr")
	require.NoError(t, err)
	require.True(t, found)
	return pref
}

func TestSetRefuseWorkerCalls_OnlyStoresTheChoiceWhileTheLocalWorkerIsOff(t *testing.T) {
	t.Parallel()
	f := newRefuseCallsFixture(t)
	assert.False(t, f.status(t).GetRefuseWorkerCalls(), "a new account accepts the other Workers")

	status, err := f.setRefuse(t.Context(), true)
	require.NoError(t, err)
	assert.True(t, status.GetRefuseWorkerCalls())
	assert.False(t, status.GetEnabled())
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_DISABLED, status.GetState())
	assert.Empty(t, f.configs, "the switch must not start the local Worker")
	assert.Equal(t, localWorkerPreference{HubURL: f.origin, UserID: "usr", RefuseWorkerCalls: true}, f.stored(t))
	assert.True(t, f.status(t).GetRefuseWorkerCalls())

	// A start of the app finds the choice, and the local Worker stays off.
	resp, err := f.app.ReconcileLocalWorker(t.Context(), &desktoppb.ReconcileLocalWorkerRequest{ExpectedUserId: "usr", ResetEpoch: f.epoch})
	require.NoError(t, err)
	assert.True(t, resp.GetStatus().GetRefuseWorkerCalls())
	assert.Empty(t, f.configs)

	status, err = f.setEnabled(t.Context(), true)
	require.NoError(t, err)
	assert.True(t, status.GetRefuseWorkerCalls())
	require.Len(t, f.configs, 1)
	assert.True(t, f.configs[0].RefuseWorkerCalls, "the local Worker must start with the stored choice")
}

// A restart would end every agent and terminal on this computer.
func TestSetRefuseWorkerCalls_ChangesTheRunningLocalWorkerWithoutARestart(t *testing.T) {
	t.Parallel()
	f := newRefuseCallsFixture(t)
	running, err := f.setEnabled(t.Context(), true)
	require.NoError(t, err)
	require.False(t, running.GetRefuseWorkerCalls())
	var events []*desktoppb.LocalWorkerStatus
	f.m.onStatus = func(status *desktoppb.LocalWorkerStatus) { events = append(events, status) }

	for i, refuse := range []bool{true, false} {
		status, err := f.setRefuse(t.Context(), refuse)
		require.NoError(t, err)
		assert.Equal(t, refuse, status.GetRefuseWorkerCalls())
		assert.Equal(t, running.GetInstanceId(), status.GetInstanceId())
		assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, status.GetState())
		assert.Equal(t, refuse, f.stored(t).RefuseWorkerCalls)
		require.Len(t, events, i+1)
		assert.Equal(t, refuse, events[i].GetRefuseWorkerCalls())
	}
	require.Len(t, f.handles, 1)
	assert.Equal(t, []bool{true, false}, f.handles[0].appliedRefusals())
	assert.Zero(t, f.handles[0].stopCalled.Load())
}

// Each of these writers sets only the field that turns the local Worker on or off.
func TestLocalWorkerPreference_EveryWriterKeepsTheRefusal(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		write   func(t *testing.T, f *refuseCallsFixture)
		enabled bool
	}{
		"turn on": {enabled: true, write: func(t *testing.T, f *refuseCallsFixture) {}},
		"turn off": {write: func(t *testing.T, f *refuseCallsFixture) {
			status, err := f.setEnabled(t.Context(), false)
			require.NoError(t, err)
			assert.True(t, status.GetRefuseWorkerCalls())
		}},
		"the Hub removes the Worker": {write: func(t *testing.T, f *refuseCallsFixture) {
			require.NoError(t, f.configs[0].OnDeregister())
			f.handles[0].exitWith(nil)
			f.m.joinActiveWatchers()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRefuseCallsFixture(t)
			_, err := f.setRefuse(t.Context(), true)
			require.NoError(t, err)
			_, err = f.setEnabled(t.Context(), true)
			require.NoError(t, err)
			tc.write(t, f)
			assert.Equal(t, localWorkerPreference{HubURL: f.origin, UserID: "usr", Enabled: tc.enabled, RefuseWorkerCalls: true}, f.stored(t))
			assert.True(t, f.status(t).GetRefuseWorkerCalls())
		})
	}
}

// The watcher of a Worker that the Hub removed writes the file without the lock of the
// operations. Neither write may undo the other one: the local Worker would start again, or
// it would accept the other Workers again.
func TestLocalWorkerPreference_ConcurrentWritersKeepBothChanges(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newRefuseCallsFixture(t)
		_, err := f.setEnabled(t.Context(), true)
		require.NoError(t, err)
		var first atomic.Bool
		var refusal sync.WaitGroup
		f.m.savePreference = func(dir string, pref localWorkerPreference) error {
			if first.CompareAndSwap(false, true) {
				refusal.Go(func() {
					_, err := f.setRefuse(t.Context(), true)
					assert.NoError(t, err)
				})
				synctest.Wait()
			}
			return writeLocalWorkerPreference(dir, pref)
		}
		require.NoError(t, f.configs[0].OnDeregister())
		f.handles[0].exitWith(nil)
		f.m.joinActiveWatchers()
		refusal.Wait()
		assert.Equal(t, localWorkerPreference{HubURL: f.origin, UserID: "usr", RefuseWorkerCalls: true}, f.stored(t))
		assert.True(t, f.status(t).GetRefuseWorkerCalls())
	})
}

func TestSetRefuseWorkerCalls_ChangesNothingWhenTheFileCannotBeWritten(t *testing.T) {
	t.Parallel()
	f := newRefuseCallsFixture(t)
	_, err := f.setEnabled(t.Context(), true)
	require.NoError(t, err)
	f.m.savePreference = func(string, localWorkerPreference) error { return assert.AnError }
	_, err = f.setRefuse(t.Context(), true)
	require.ErrorIs(t, err, assert.AnError)
	assert.Empty(t, f.handles[0].appliedRefusals(), "the next start would not know the rule")
	assert.False(t, f.status(t).GetRefuseWorkerCalls())
	assert.False(t, f.stored(t).RefuseWorkerCalls)
}

// A new file would accept the other Workers, although the user can have refused them.
func TestLocalWorkerPreference_AFileThatCannotBeReadIsNotReplaced(t *testing.T) {
	t.Parallel()
	f := newRefuseCallsFixture(t)
	path := filepath.Join(f.dir, localWorkerPrefFileName)
	require.NoError(t, os.MkdirAll(f.dir, 0o700))
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	_, err := f.setRefuse(t.Context(), false)
	require.ErrorContains(t, err, path)
	_, err = f.setEnabled(t.Context(), true)
	require.ErrorContains(t, err, path)
	assert.Empty(t, f.configs)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "{", string(data))
}

func TestSetRefuseWorkerCalls_LeavesTheWorkerOfAnotherAccountAlone(t *testing.T) {
	t.Parallel()
	f := newRefuseCallsFixture(t)
	running, err := f.setEnabled(t.Context(), true)
	require.NoError(t, err)
	var events atomic.Int32
	f.m.onStatus = func(*desktoppb.LocalWorkerStatus) { events.Add(1) }
	resp, err := f.app.SetLocalWorkerRefuseCalls(t.Context(), &desktoppb.SetLocalWorkerRefuseCallsRequest{
		ExpectedUserId: "other", ResetEpoch: f.epoch, RefuseWorkerCalls: true,
	})
	require.NoError(t, err)
	assert.True(t, resp.GetStatus().GetRefuseWorkerCalls())
	assert.Empty(t, resp.GetStatus().GetWorkerId())
	assert.Empty(t, f.handles[0].appliedRefusals())
	assert.Zero(t, events.Load())
	current := f.status(t)
	assert.False(t, current.GetRefuseWorkerCalls())
	assert.Equal(t, running.GetInstanceId(), current.GetInstanceId())
}

func TestSetRefuseWorkerCalls_RefusesARequestOfAnEarlierSession(t *testing.T) {
	t.Parallel()
	f := newRefuseCallsFixture(t)
	_, err := f.m.ResetLocalWorker(f.epoch)
	require.NoError(t, err)
	_, err = f.setRefuse(t.Context(), true)
	require.ErrorContains(t, err, "stale reset_epoch")
	assert.False(t, f.status(t).GetRefuseWorkerCalls())
}

// The Hub can want a proven factor before it registers this computer. A change of the
// switch between the refusal and the second request must reach the local Worker that the
// second request starts.
func TestSetRefuseWorkerCalls_KeepsTheStepUpOfTheStart(t *testing.T) {
	t.Parallel()
	app, fakeHub, req := refusedDesktopFixture(t)
	m := app.localWorker
	start := m.startManaged
	var started worker.ManagedConfig
	m.startManaged = func(ctx context.Context, cfg worker.ManagedConfig) (managedWorkerHandle, error) {
		started = cfg
		return start(ctx, cfg)
	}
	refused, err := app.SetLocalWorkerEnabled(t.Context(), req)
	require.NoError(t, err)
	require.True(t, refused.GetElevationRequired())

	var events atomic.Int32
	m.onStatus = func(*desktoppb.LocalWorkerStatus) { events.Add(1) }
	resp, err := app.SetLocalWorkerRefuseCalls(t.Context(), &desktoppb.SetLocalWorkerRefuseCallsRequest{
		ExpectedUserId: req.ExpectedUserId, ResetEpoch: req.ResetEpoch, RefuseWorkerCalls: true,
	})
	require.NoError(t, err)
	assert.True(t, resp.GetStatus().GetRefuseWorkerCalls())
	assert.True(t, resp.GetStatus().GetEnabled())
	assert.Equal(t, desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR, resp.GetStatus().GetState())
	assert.Equal(t, elevationRequiredText, resp.GetStatus().GetErrorMessage())
	assert.Zero(t, events.Load(), "an error event writes the same failure to the log file again")

	fakeHub.onCreateKey = nil
	enabled, err := app.SetLocalWorkerEnabled(t.Context(), req)
	require.NoError(t, err)
	assert.False(t, enabled.GetElevationRequired())
	assert.True(t, enabled.GetStatus().GetRefuseWorkerCalls())
	assert.True(t, started.RefuseWorkerCalls)
}
