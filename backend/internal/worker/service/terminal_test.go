package service

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

func TestInspectTerminalProcessesReportsAScanFailure(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	var scanned []string
	svc.scanTerminalProcesses = func(_ context.Context, ids []string) ([]terminal.TerminalProcesses, error) {
		scanned = append(scanned, ids...)
		return nil, errors.New("process table is unavailable")
	}
	dispatch(dispatcher, leapmuxv1connect.WorkerTerminalServiceInspectTerminalProcessesProcedure,
		&leapmuxv1.InspectTerminalProcessesRequest{TerminalIds: []string{"", "terminal-1"}}, writer)
	assert.Equal(t, []string{"terminal-1"}, scanned)
	require.Len(t, writer.errors, 1)
	assert.EqualValues(t, codes.Unavailable, writer.errors[0].code)
	assert.Empty(t, writer.responses)
}

// TestSucceedTerminalStartup_ListTerminalsReportsTheReadyThatTheClientReceived
// pins the order of succeedTerminalStartup: when a client receives READY,
// ListTerminals already reports it.
//
// The order used to be persist, broadcast, registry, which is the defect that
// failStartup had. ListTerminals lets the registry override the READY of a
// live terminal, so a client that reloads between the broadcast and the
// registry write shows a startup that never ends.
func TestSucceedTerminalStartup_ListTerminalsReportsTheReadyThatTheClientReceived(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	ctx := testutil.WallClockContext(t)
	workingDir := t.TempDir()
	release := make(chan struct{})
	svc.startTerminalFn = func(startCtx context.Context, opts terminal.Options, outFn terminal.OutputHandler, exitFn terminal.ExitHandler) error {
		<-release
		return svc.Terminals.StartTerminal(startCtx, opts, outFn, exitFn)
	}

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		WorkingDir: workingDir,
		Shell:      testutil.TestShell(),
	}, w)
	ids := collectTerminalIDs(w)
	require.Len(t, ids, 1)
	terminalID := ids[0]
	// After the t.TempDir above, so the LIFO cleanup stops the shell before it
	// removes the shell's working directory.
	testutil.RegisterTerminalCleanup(t, svc.Terminals, terminalID)

	listed := make(chan *testResponseWriter, 1)
	subCtx, cancelSub := context.WithCancel(context.Background())
	subDone := make(chan struct{})
	bootstrapped := make(chan struct{})
	var bootOnce, readOnce sync.Once
	go func() {
		defer close(subDone)
		_ = svc.PrivateEvents.SnapshotAndSubscribe(subCtx, svc.RegisteredBy(),
			PrivateSubscribeOptions{Domains: map[leapmuxv1.WorkerStateDomain]bool{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS: true,
			}},
			func(_ context.Context, _ userid.UserID) (PrivateSnapshotResult, error) {
				return PrivateSnapshotResult{}, nil
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				if evt.GetStateUpdate().GetBootstrapComplete() != nil {
					bootOnce.Do(func() { close(bootstrapped) })
					return nil
				}
				if st := evt.GetStateUpdate().GetTerminalState(); st != nil &&
					st.GetTerminalId() == terminalID &&
					st.GetStatus() == leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY {
					readOnce.Do(func() {
						lw := newTestWriter()
						dispatch(d, leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure, &leapmuxv1.ListTerminalsRequest{TabIds: []string{terminalID}}, lw)
						listed <- lw
					})
				}
				return nil
			},
		)
	}()
	t.Cleanup(func() {
		cancelSub()
		<-subDone
	})
	<-bootstrapped
	close(release)

	lw := awaitListed(t, ctx, listed)
	var resp leapmuxv1.ListTerminalsResponse
	require.NoError(t, proto.Unmarshal(lw.responses[0].GetPayload(), &resp))
	require.Len(t, resp.GetTerminals(), 1)
	// Compared as names, so a failure states STARTING rather than a number.
	assert.Equal(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY.String(), resp.GetTerminals()[0].GetStatus().String(),
		"the client received READY, and ListTerminals still reported the startup in progress")
}
