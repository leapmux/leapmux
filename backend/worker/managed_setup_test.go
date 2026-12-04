package worker

import (
	"testing"
	"time"

	"github.com/leapmux/leapmux/developertools/developertoolstest"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/drain"
	"github.com/stretchr/testify/require"
)

func TestManagedStopStopsWaitingForAdmittedSetupAtDeadline(t *testing.T) {
	association, assertJournal := developertoolstest.HoldVerificationLock(t)
	exited := make(chan struct{})
	instance := &ManagedInstance{
		shutdownDeadline: drain.NewDeadline(testutil.NewQuartzMock(t), 0),
		runDone:          exited,
		cancelRun:        func() { close(exited) },
	}
	instance.association.Store(association)

	stopped := make(chan error, 1)
	go func() { stopped <- instance.Stop() }()
	select {
	case err := <-stopped:
		require.NoError(t, err)
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("the admitted verification held managed Worker shutdown past its deadline")
	}
	_, online := association.Current()
	require.False(t, online)
	assertJournal()
}

func TestManagedStopCancelsTheWorkerBeforeAnAdmittedSetupDrains(t *testing.T) {
	association, assertJournal := developertoolstest.HoldVerificationLock(t)
	clock := testutil.NewQuartzMock(t)
	exited := make(chan struct{})
	cancelled := make(chan struct{})
	instance := &ManagedInstance{
		shutdownDeadline: drain.NewDeadline(clock, time.Minute),
		runDone:          exited,
		cancelRun:        func() { close(cancelled); close(exited) },
	}
	instance.association.Store(association)
	stopped := make(chan error, 1)
	go func() { stopped <- instance.Stop() }()
	select {
	case <-cancelled:
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("managed stop waited for setup before cancelling the Worker")
	}
	require.NoError(t, <-stopped)
	_, online := association.Current()
	require.False(t, online)
	assertJournal()
}
