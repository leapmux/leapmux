package terminal

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/procutil"
)

func TestLifecycleProcesses(t *testing.T) {
	t.Parallel()
	m := NewManager()
	nothing, err := m.lifecycleProcesses(t.Context(), func(context.Context) (*procutil.ProcessTable, error) {
		t.Fatal("scanned an empty manager")
		return nil, nil
	})
	require.NoError(t, err)
	require.Empty(t, nothing)
	const pid = 7000000
	m.current["test"] = &terminalRegistration{shellID: "one", terminal: &Terminal{shellPID: pid}}
	rows := []procutil.ProcessRecord{{PID: pid, StartTime: 1}}
	for n := 1; n <= 33; n++ {
		rows = append(rows, procutil.ProcessRecord{PID: pid + n, PPID: pid, StartTime: 2})
	}
	scan := func(context.Context) (*procutil.ProcessTable, error) { return procutil.NewProcessTable(rows), nil }
	first, err := m.lifecycleProcesses(t.Context(), scan)
	require.NoError(t, err)
	require.Len(t, first["test"].Processes, 33)
	rows[33].StartTime++
	next, err := m.lifecycleProcesses(t.Context(), scan)
	require.NoError(t, err)
	require.NotEqual(t, first, next)
	display, total := descendantPIDs(procutil.NewProcessTable(rows), pid, maxReportedProcesses, nil)
	require.Len(t, display, 32)
	require.Equal(t, 33, total)
	rows[33].StartTime = 0
	_, err = m.lifecycleProcesses(t.Context(), scan)
	require.Error(t, err)
	rows[33].StartTime = 3
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = m.lifecycleProcesses(ctx, scan)
	require.ErrorIs(t, err, context.Canceled)
	_, err = m.lifecycleProcesses(t.Context(), func(context.Context) (*procutil.ProcessTable, error) {
		return procutil.NewProcessTable(rows), context.DeadlineExceeded
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	_, err = m.lifecycleProcesses(t.Context(), func(ctx context.Context) (*procutil.ProcessTable, error) {
		m.mu.Lock()
		m.current["test"] = &terminalRegistration{shellID: "two", terminal: &Terminal{shellPID: pid}}
		m.mu.Unlock()
		return scan(ctx)
	})
	require.ErrorIs(t, err, ErrTerminalShellChanged)
}

func TestLifecycleProcessesWithoutJobControl(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process groups")
	}
	ctx := testutil.WallClockContext(t)
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `set +m; exec 3<&0; cat <&3 & echo "$!"; wait`)
	input, err := cmd.StdinPipe()
	require.NoError(t, err)
	output, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	defer func() {
		require.NoError(t, input.Close())
		require.NoError(t, cmd.Wait())
	}()
	var child int
	_, err = fmt.Fscanln(output, &child)
	require.NoError(t, err)
	m := NewManager()
	m.current["test"] = &terminalRegistration{shellID: "one", terminal: &Terminal{shellPID: cmd.Process.Pid}}
	got, err := m.LifecycleProcesses(ctx)
	require.NoError(t, err)
	require.Len(t, got["test"].Processes, 1)
	require.Equal(t, child, got["test"].Processes[0].PID)
}
