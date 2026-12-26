package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/sshworker"
)

func TestWorkerChildProtocol(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"", "null", "{}", `{"event":"wrong"}`, `{"event":"run","event":"run"}`,
		`{"event":"run","unknown":false}`, `{"event":"run","operation_id":""}`, `{"event":"run"}{}`,
		`{"event":"committed"}`, `{"event":"committed","operation_id":"wrong"}`, `{"event":"refused","operation_id":"wrong"}`,
		`{"event":"commit","operation_id":"wrong"}`, `{"event":"launch","argv":["daemon"],"data_dir":"/data","operation_id":"","worker_id":""}`,
		`{"event":"prepare","action":"reload","operation_id":"11112222333344445555666677778888"}`,
		`{"event":"ready","worker_id":"","attempt_id":"11112222333344445555666677778888"}`,
		strings.Repeat("x", workerFrameLimit),
	} {
		_, err := readWorkerEvent(bufio.NewReaderSize(strings.NewReader(raw+"\n"), workerFrameLimit))
		require.Error(t, err)
	}
	_, err := readWorkerEvent(bufio.NewReader(strings.NewReader(`{"event":"run"}`)))
	require.Error(t, err)
	c := &workerChildSession{run: make(chan struct{}), phase: "prepared"}
	assert.False(t, c.receive(workerEvent{Event: "commit"}))
	assert.True(t, c.receive(workerEvent{Event: "run"}))
	assert.False(t, c.receive(workerEvent{Event: "run"}))
	assert.False(t, c.receive(workerEvent{Event: "reserved"}))
}

func TestWorkerControlFrames(t *testing.T) {
	t.Parallel()
	id := strings.Repeat("a", 32)
	dir := filepath.ToSlash(t.TempDir())
	launch := fmt.Sprintf(`{"event":"launch","argv":["daemon"],"data_dir":%q,"worker_id":"","operation_id":"","container":false}`, dir)
	for _, tc := range []struct {
		event workerEvent
		wire  string
	}{
		{workerEvent{Event: "launch", Argv: []string{"daemon"}, DataDir: dir}, launch},
		{workerEvent{Event: "refused"}, `{"event":"refused"}`},
		{workerEvent{Event: "refused", OperationID: id}, `{"event":"refused","operation_id":"` + id + `"}`},
		{workerEvent{Event: "committed", OperationID: id}, `{"event":"committed","operation_id":"` + id + `"}`},
	} {
		data, err := tc.event.encode()
		require.NoError(t, err)
		require.JSONEq(t, tc.wire, string(data))
		got, err := readWorkerEvent(bufio.NewReader(strings.NewReader(tc.wire + "\n")))
		require.NoError(t, err)
		require.Equal(t, tc.event, got)
	}
	for _, raw := range []string{
		strings.Replace(launch, `["daemon"]`, "[null]", 1),
		strings.Replace(launch, "false", "null", 1),
		`{"event":"refused","operation_id":null}`,
		`{"event":"refused","operation_id":""}`,
	} {
		_, err := readWorkerEvent(bufio.NewReader(strings.NewReader(raw + "\n")))
		require.ErrorIs(t, err, errWorkerProtocol)
	}
}

func TestWorkerLaunchMarkers(t *testing.T) {
	id, err := lifecycle.NewAttemptID()
	require.NoError(t, err)
	for _, tc := range []workerLaunch{{SSH: true, Ephemeral: true}, {SSH: true, RestartOperationID: id}, {Container: true}, {}} {
		t.Setenv(sshworker.SshManagedEnv, "")
		t.Setenv(sshworker.EphemeralSetupEnv, "")
		t.Setenv("LEAPMUX_CONTAINER_WORKER", "")
		if tc.SSH {
			t.Setenv(sshworker.SshManagedEnv, "1")
		}
		if tc.Ephemeral || !tc.SSH {
			t.Setenv(sshworker.EphemeralSetupEnv, "1")
		}
		if tc.Container {
			t.Setenv("LEAPMUX_CONTAINER_WORKER", "1")
		}
		t.Setenv("LEAPMUX_SSH_RESTART_OPERATION_ID", id)
		require.Equal(t, tc, takeWorkerLaunch())
		require.Empty(t, takeWorkerLaunch())
	}
}

func TestWorkerSupervisor(t *testing.T) {
	t.Parallel()
	if privilegedWorker() {
		t.Skip("the supervisor refuses reviewed operations under a privileged account")
	}
	for _, scenario := range []string{"restart twice", "replacement binary", "stop", "abort", "abort failed candidate", "candidate exits while reserved", "candidate loses its pipe", "broken commit reply", "wrong canonical instance", "crash", "drain failure", "unrequested exit", "wrong finish", "duplicate commit", "unavailable", "wrong identity", "startup failure", "cancel", "cancel before readiness", "cancel reserved restart", "cancel committed restart", "cancel after finish"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			if scenario == "replacement binary" && runtime.GOOS == "windows" {
				t.Skip("replacement fixture uses a POSIX launch script")
			}
			cfg := writeRegisteredStateAgainst(t, "http://127.0.0.1:1")
			dir := mustCanonicalDir(t, cfg.DataDir)
			program, err := os.Executable()
			require.NoError(t, err)
			testBinary := program
			cwd := mustCanonicalDir(t, t.TempDir())
			var update string
			if scenario == "replacement binary" {
				program, update = filepath.Join(dir, "leapmux"), filepath.Join(dir, "update")
				for n, path := range []string{program, update} {
					testutil.WriteExecutable(t, path, fmt.Sprintf("#!/bin/sh\nexport LEAPMUX_SUPERVISOR_BUILD=%d\nexec \"$LEAPMUX_SUPERVISOR_TEST_BINARY\" \"$@\"\n", n+1))
				}
			}
			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			var readyGate string
			if scenario == "cancel before readiness" {
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				require.NoError(t, err)
				readyGate = listener.Addr().String()
				notice := make(chan error, 1)
				go func() {
					connection, err := listener.Accept()
					if err == nil {
						cancel()
						err = connection.Close()
					}
					notice <- err
				}()
				defer func() {
					_ = listener.Close()
					assert.NoError(t, <-notice)
				}()
			}
			var cancellationGate string
			switch scenario {
			case "cancel reserved restart", "cancel committed restart":
				cancellationGate = workerCancellationGate(t, dir, cancel)
			case "cancel after finish":
				cancellationGate = workerCancellationGate(t, dir, nil)
			}
			var reconnectHold *workerReconnectHold
			if scenario == "unrequested exit" {
				reconnectHold = newWorkerReconnectHold(t)
			}
			calls, ready := 0, 0
			args := []string{"daemon", "worker", "run", "--data-dir", dir, "--name", "one", "--name", "two words"}
			s := workerSupervisor{executable: program, execution: lifecycle.ExecutionForeground,
				launch: workerEvent{Event: "launch", Argv: args, DataDir: dir},
				command: func(path string) *exec.Cmd {
					calls++
					if scenario == "unavailable" && calls == 2 {
						path = filepath.Join(dir, "missing")
					}
					cmd := exec.Command(path, "-test.run=^TestWorkerSupervisorFixture$", "--")
					cmd.Dir = cwd
					cmd.Env = append(os.Environ(), "LEAPMUX_SUPERVISOR_SCENARIO="+scenario, "LEAPMUX_SUPERVISOR_CHILD="+strconv.Itoa(calls),
						"LEAPMUX_SUPERVISOR_CWD="+cwd, "LEAPMUX_SUPERVISOR_INHERITED=two words=with punctuation", "LEAPMUX_SUPERVISOR_TEST_BINARY="+testBinary,
						"LEAPMUX_SUPERVISOR_BUILD=direct", "LEAPMUX_SUPERVISOR_READY_GATE="+readyGate,
						"LEAPMUX_SUPERVISOR_CANCELLATION_GATE="+cancellationGate,
						"LEAPMUX_SUPERVISOR_RECONNECT_HOLD="+reconnectHold.addr())
					return cmd
				},
				onReady: func() {
					ready++
					if scenario == "replacement binary" {
						require.NoError(t, os.Rename(update, program))
					}
					if scenario == "unrequested exit" {
						active, err := lifecycle.Reconnect(ctx, lifecycle.RoleWorker, dir)
						assert.NoError(t, err)
						assert.True(t, active)
						// The fixture exits only after Reconnect has the
						// control response. Releasing it earlier lets Finish
						// close the endpoint while Reconnect is still reading.
						reconnectHold.release()
					}
					if scenario == "cancel" || scenario == "wrong canonical instance" {
						cancel()
					}
				},
			}
			if scenario == "cancel after finish" {
				s.onJoin = cancel
			}
			err = s.run(ctx)
			switch scenario {
			case "restart twice", "replacement binary":
				require.NoError(t, err)
				assert.Equal(t, 3, calls)
			case "abort", "abort failed candidate", "candidate exits while reserved", "candidate loses its pipe", "unavailable":
				require.NoError(t, err)
				assert.Equal(t, 2, calls)
			case "stop", "unrequested exit":
				require.NoError(t, err)
				assert.Equal(t, 1, calls)
			case "broken commit reply":
				var failedWrite *os.PathError
				require.ErrorAs(t, err, &failedWrite)
				assert.Equal(t, "write", failedWrite.Op)
				assert.Equal(t, 2, calls)
			case "cancel", "cancel before readiness", "cancel reserved restart", "cancel committed restart", "cancel after finish":
				assert.ErrorIs(t, err, context.Canceled)
				if cancellationGate != "" {
					assert.NoError(t, foregroundResult(ctx, err), "a joined cancellation must exit cleanly")
					assert.Equal(t, 2, calls, "cancellation must not start another child")
					assert.NoFileExists(t, filepath.Join(dir, "2"), "the parked child must not start")
				}
			case "wrong canonical instance":
				assert.ErrorContains(t, err, "readiness response does not match")
				assert.Zero(t, ready)
			default:
				require.Error(t, err)
				assert.LessOrEqual(t, calls, 2)
			}
			switch scenario {
			case "startup failure", "wrong identity", "wrong canonical instance", "cancel before readiness":
				assert.Zero(t, ready)
			default:
				assert.Equal(t, 1, ready)
			}
			held, err := lifecycle.ProbeRuntimeLock(lifecycle.PathsOf(dir))
			require.NoError(t, err)
			assert.False(t, held)
			unlock, err := lifecycle.OperationLock(dir)
			require.NoError(t, err)
			unlock()
			if scenario == "restart twice" || scenario == "replacement binary" {
				var previousAttempt, previousPID string
				for i := 1; i <= 3; i++ {
					data, err := os.ReadFile(filepath.Join(dir, fmt.Sprint(i)))
					require.NoError(t, err)
					fields := strings.Fields(string(data))
					require.Len(t, fields, 4)
					assert.NotEqual(t, previousAttempt, fields[0])
					assert.NotEqual(t, previousPID, fields[2])
					previousAttempt, previousPID = fields[0], fields[2]
					assert.Equal(t, "worker-1", fields[1])
					assert.NotEqual(t, strconv.Itoa(os.Getpid()), fields[2])
					if scenario == "replacement binary" {
						build := "2"
						if i == 1 {
							build = "1"
						}
						assert.Equal(t, build, fields[3])
					}
				}
			}
		})
	}
}

// workerReconnectHold keeps the unrequested-exit fixture alive until the
// supervisor has finished lifecycle.Reconnect. The child dials after it
// observes ReconnectSignal; release closes that connection so the child can
// exit.
type workerReconnectHold struct {
	t        *testing.T
	listener *net.TCPListener
	accepted chan net.Conn
	once     sync.Once
}

func newWorkerReconnectHold(t *testing.T) *workerReconnectHold {
	t.Helper()
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	hold := &workerReconnectHold{t: t, listener: listener, accepted: make(chan net.Conn, 1)}
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			hold.accepted <- nil
			return
		}
		hold.accepted <- conn
	}()
	t.Cleanup(hold.release)
	return hold
}

func (h *workerReconnectHold) addr() string {
	if h == nil {
		return ""
	}
	return h.listener.Addr().String()
}

func (h *workerReconnectHold) release() {
	if h == nil {
		return
	}
	h.once.Do(func() {
		// Wait for the child to dial before closing anything. Closing the
		// listener first would refuse that dial and strand the fixture.
		var conn net.Conn
		select {
		case conn = <-h.accepted:
		case <-testutil.WallClockContext(h.t).Done():
			_ = h.listener.Close()
			return
		}
		if conn != nil {
			_ = conn.Close()
		}
		_ = h.listener.Close()
	})
}

// workerCancellationGate holds the active child until the parked child receives
// Stop. A nil cancel lets the supervisor test cancel at the process join.
func workerCancellationGate(t *testing.T, dir string, cancel context.CancelFunc) string {
	t.Helper()
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	startupDeadline, _ := testutil.WallClockContext(t).Deadline()
	require.NoError(t, listener.SetDeadline(startupDeadline))
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { assert.NoError(t, listener.Close()) }()
		active, err := listener.Accept()
		if !assert.NoError(t, err, "the active fixture must reach the cancellation point") {
			return
		}
		defer func() { assert.NoError(t, active.Close()) }()
		stopDeadline, _ := testutil.DeadlineContext(t).Deadline()
		if !assert.NoError(t, listener.SetDeadline(stopDeadline)) {
			return
		}
		if cancel != nil {
			cancel()
		}
		parked, err := listener.Accept()
		if assert.NoError(t, err, "the parked Worker must receive Stop before the active Worker can finish") {
			assert.NoError(t, parked.Close())
		}
		unlock, err := lifecycle.OperationLock(dir)
		assert.ErrorIs(t, err, lifecycle.ErrOperationInUse, "the operation lock must cover cleanup of both children")
		if unlock != nil {
			unlock()
		}
	}()
	t.Cleanup(func() { <-done })
	return listener.Addr().String()
}

func TestWorkerSupervisorFixture(t *testing.T) {
	scenario := os.Getenv("LEAPMUX_SUPERVISOR_SCENARIO")
	if scenario == "" {
		return
	}
	index := os.Getenv("LEAPMUX_SUPERVISOR_CHILD")
	cwd, err := os.Getwd()
	require.NoError(t, err)
	require.Equal(t, os.Getenv("LEAPMUX_SUPERVISOR_CWD"), mustCanonicalDir(t, cwd))
	require.Equal(t, "two words=with punctuation", os.Getenv("LEAPMUX_SUPERVISOR_INHERITED"))
	args := os.Args[len(os.Args)-3:]
	require.Equal(t, workerChildFlag, args[0])
	r, err := strconv.ParseUint(args[1], 10, 64)
	require.NoError(t, err)
	w, err := strconv.ParseUint(args[2], 10, 64)
	require.NoError(t, err)
	in, out, err := openWorkerChildPipes(uintptr(r), uintptr(w))
	require.NoError(t, err)
	defer func() { assert.NoError(t, in.Close()); assert.NoError(t, out.Close()) }()
	reader := bufio.NewReaderSize(in, workerFrameLimit)
	read := func() workerEvent { e, err := readWorkerEvent(reader); require.NoError(t, err); return e }
	pipe := workerPipe{output: out}
	send := func(e workerEvent) { require.NoError(t, pipe.send(e)) }
	launch := read()
	require.Equal(t, []string{"daemon", "worker", "run", "--data-dir", launch.DataDir, "--name", "one", "--name", "two words"}, launch.Argv)
	require.Equal(t, "worker-1", launch.WorkerID)
	require.Equal(t, index != "1", launch.OperationID != "")
	losesCandidate := scenario == "candidate exits while reserved" || scenario == "candidate loses its pipe"
	if losesCandidate && index == "2" {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		address := filepath.Join(launch.DataDir, "exit-candidate")
		require.NoError(t, os.WriteFile(address, []byte(listener.Addr().String()), 0o600))
		send(workerEvent{Event: "prepared"})
		connection, err := listener.Accept()
		require.NoError(t, err)
		if scenario == "candidate loses its pipe" {
			// The candidate must remain alive until the parent closes its
			// writer or sends stop in response to the broken control pipe.
			require.NoError(t, out.Close())
			_, err = readWorkerEvent(reader)
			if err != nil {
				require.ErrorIs(t, err, io.EOF)
			}
			require.NoError(t, connection.Close())
			os.Exit(0)
		}
		// Abrupt exit closes both the private pipe and the synchronization
		// socket through which the active fixture observes it.
		os.Exit(3)
	}
	send(workerEvent{Event: "prepared"})
	cancellationGate := os.Getenv("LEAPMUX_SUPERVISOR_CANCELLATION_GATE")
	connectCancellationGate := func() net.Conn {
		dialer := net.Dialer{}
		conn, err := dialer.DialContext(testutil.WallClockContext(t), "tcp", cancellationGate)
		require.NoError(t, err)
		return conn
	}
	if cancellationGate != "" && index == "2" {
		require.Equal(t, "stop", read().Event)
		conn := connectCancellationGate()
		require.NoError(t, conn.Close())
		return
	}
	if read().Event == "stop" {
		if scenario == "abort failed candidate" && index == "2" {
			os.Exit(3)
		}
		return
	}
	if scenario == "startup failure" {
		return
	}
	if scenario == "cancel before readiness" {
		dialer := net.Dialer{}
		connection, err := dialer.DialContext(testutil.WallClockContext(t), "tcp", os.Getenv("LEAPMUX_SUPERVISOR_READY_GATE"))
		require.NoError(t, err)
		defer func() { assert.NoError(t, connection.Close()) }()
		require.Equal(t, "stop", read().Event)
		return
	}
	live, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: lifecycle.RoleWorker, DataDir: launch.DataDir, Execution: lifecycle.ExecutionForeground})
	require.NoError(t, err)
	defer func() { require.NoError(t, live.Finish(nil)) }()
	live.SetRegistration(lifecycle.RegistrationStatus{State: lifecycle.RegistrationRegistered, WorkerID: &launch.WorkerID})
	live.SetReadiness(lifecycle.ReadinessReady)
	id := live.Record().AttemptID
	if scenario == "wrong canonical instance" {
		foreignDir := mustCanonicalDir(t, t.TempDir())
		foreign, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: lifecycle.RoleWorker, DataDir: foreignDir, Execution: lifecycle.ExecutionForeground})
		require.NoError(t, err)
		defer func() { require.NoError(t, foreign.Finish(nil)) }()
		foreign.SetRegistration(live.Status().Registration)
		foreign.SetReadiness(lifecycle.ReadinessReady)
		record := foreign.Record()
		record.DataDir = launch.DataDir
		id = record.AttemptID
		selected := lifecycle.PathsOf(launch.DataDir)
		require.NoError(t, lifecycle.WriteRuntimeRecord(selected.RuntimeRecord, record))
		token, err := lifecycle.ReadControlToken(lifecycle.PathsOf(foreignDir).ControlToken)
		require.NoError(t, err)
		require.NoError(t, lifecycle.WriteControlToken(selected.ControlToken, token))
		status, err := lifecycle.Observe(t.Context(), launch.DataDir)
		require.NoError(t, err)
		require.Equal(t, record.InstanceID, *status.InstanceID)
	}
	require.NoError(t, os.WriteFile(filepath.Join(launch.DataDir, index), []byte(fmt.Sprintf("%s %s %d %s", id, launch.WorkerID, os.Getpid(), os.Getenv("LEAPMUX_SUPERVISOR_BUILD"))), 0o600))
	if scenario == "wrong identity" {
		id = strings.Repeat("0", 32)
	}
	send(workerEvent{Event: "ready", WorkerID: launch.WorkerID, AttemptID: id})
	if scenario == "wrong identity" || scenario == "wrong canonical instance" || scenario == "cancel" {
		require.Equal(t, "stop", read().Event)
		return
	}
	if scenario == "hang" {
		require.Equal(t, "stop", read().Event)
		<-testutil.WallClockContext(t).Done()
		t.Fatal("the supervisor did not kill a hung child")
	}
	if scenario == "unrequested exit" {
		select {
		case <-live.ReconnectSignal():
		case <-testutil.WallClockContext(t).Done():
			t.Fatal("missing readiness acknowledgment")
		}
		// Stay alive until the supervisor finishes Reconnect. The control
		// handler signals this channel before it writes the HTTP response,
		// and Finish closes that endpoint.
		hold := os.Getenv("LEAPMUX_SUPERVISOR_RECONNECT_HOLD")
		require.NotEmpty(t, hold)
		dialer := net.Dialer{}
		conn, err := dialer.DialContext(testutil.WallClockContext(t), "tcp", hold)
		require.NoError(t, err)
		defer func() { assert.NoError(t, conn.Close()) }()
		deadline, _ := testutil.WallClockContext(t).Deadline()
		require.NoError(t, conn.SetReadDeadline(deadline))
		_, err = conn.Read(make([]byte, 1))
		require.ErrorIs(t, err, io.EOF)
		return
	}
	action := "restart"
	if scenario == "stop" || index == "3" {
		action = "stop"
	}
	op, err := lifecycle.NewAttemptID()
	require.NoError(t, err)
	send(workerEvent{Event: "prepare", Action: action, OperationID: op})
	response := read()
	if scenario == "unavailable" {
		require.Equal(t, "refused", response.Event)
		return
	}
	require.Equal(t, "reserved", response.Event)
	waitForCancellation := func() {
		conn := connectCancellationGate()
		defer func() { assert.NoError(t, conn.Close()) }()
		if scenario == "cancel after finish" {
			// The supervisor cancels only once it has received finished. Hold
			// this process open until the parked child reports Stop.
			require.NoError(t, live.Finish(nil))
			send(workerEvent{Event: "finished", OperationID: op})
		} else {
			require.Equal(t, "stop", read().Event)
		}
		deadline, _ := testutil.WallClockContext(t).Deadline()
		require.NoError(t, conn.SetReadDeadline(deadline))
		_, err := conn.Read(make([]byte, 1))
		require.ErrorIs(t, err, io.EOF)
	}
	if scenario == "cancel reserved restart" {
		waitForCancellation()
		return
	}
	if losesCandidate {
		address, err := os.ReadFile(filepath.Join(launch.DataDir, "exit-candidate"))
		require.NoError(t, err)
		dialer := net.Dialer{}
		connection, err := dialer.DialContext(testutil.WallClockContext(t), "tcp", string(address))
		require.NoError(t, err)
		_, err = connection.Read(make([]byte, 1))
		require.ErrorIs(t, err, io.EOF)
		require.NoError(t, connection.Close())
		require.Eventually(t, func() bool {
			release, err := lifecycle.OperationLock(launch.DataDir)
			if err != nil {
				return false
			}
			release()
			return true
		}, 10*time.Second, 10*time.Millisecond, "the supervisor must discard the candidate and release the operation lock")
		send(workerEvent{Event: "commit", OperationID: op})
		require.Equal(t, workerEvent{Event: "refused", OperationID: op}, read(), "a dead replacement cannot be committed")
		require.False(t, live.StopRequested())
		op, err = lifecycle.NewAttemptID()
		require.NoError(t, err)
		send(workerEvent{Event: "prepare", Action: "stop", OperationID: op})
		require.Equal(t, "reserved", read().Event, "the active Worker can still reserve a reviewed stop")
	}
	if scenario == "abort" || scenario == "abort failed candidate" {
		send(workerEvent{Event: "abort", OperationID: op})
		if scenario == "abort" {
			return
		}
		next, err := lifecycle.NewAttemptID()
		require.NoError(t, err)
		send(workerEvent{Event: "prepare", Action: "stop", OperationID: next})
		require.Equal(t, "reserved", read().Event, "the active Worker can still reserve a reviewed stop")
		op = next
	}
	if scenario == "broken commit reply" {
		// The decision can reach the parent, but no acknowledgment can reach
		// this child. No parked process may be released.
		require.NoError(t, in.Close())
		send(workerEvent{Event: "commit", OperationID: op})
		require.NoError(t, live.Finish(nil))
		os.Exit(0)
	}
	send(workerEvent{Event: "commit", OperationID: op})
	require.Equal(t, workerEvent{Event: "committed", OperationID: op}, read())
	switch scenario {
	case "cancel committed restart", "cancel after finish":
		waitForCancellation()
		return
	case "crash":
		os.Exit(3)
	case "drain failure":
		return
	case "duplicate commit":
		send(workerEvent{Event: "commit", OperationID: op})
		return
	case "wrong finish":
		op = id
	}
	require.NoError(t, live.Finish(nil))
	send(workerEvent{Event: "finished", OperationID: op})
}

func TestWorkerChildExitsWhenParentPipeCloses(t *testing.T) {
	t.Parallel()
	for _, run := range []bool{false, true} {
		t.Run(fmt.Sprint(run), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			cfg := writeRegisteredStateAgainst(t, "http://127.0.0.1:1")
			dir := mustCanonicalDir(t, cfg.DataDir)
			program, err := os.Executable()
			require.NoError(t, err)
			cmd := exec.CommandContext(ctx, program)
			cmd.Env = append(os.Environ(), runMainEnv+"=1")
			in, parentWriter, err := os.Pipe()
			require.NoError(t, err)
			defer func() { _ = parentWriter.Close() }()
			parentReader, out, err := os.Pipe()
			require.NoError(t, err)
			defer func() { _ = parentReader.Close() }()
			require.NoError(t, workerChildPipes(cmd, in, out))
			require.NoError(t, cmd.Start())
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			defer func() {
				if done != nil {
					_ = cmd.Process.Kill()
					if err := <-done; err != nil {
						t.Logf("Worker fixture stopped during cleanup: %v", err)
					}
				}
			}()
			require.NoError(t, in.Close())
			require.NoError(t, out.Close())
			events := make(chan workerEvent, 2)
			go func() {
				defer close(events)
				reader := bufio.NewReaderSize(parentReader, workerFrameLimit)
				for {
					e, err := readWorkerEvent(reader)
					if err != nil {
						return
					}
					events <- e
				}
			}()
			wait := func(event string) {
				t.Helper()
				select {
				case e := <-events:
					require.Equal(t, event, e.Event)
				case <-ctx.Done():
					t.Fatalf("timed out waiting for the Worker to report %s", event)
				}
			}
			writer := workerPipe{output: parentWriter}
			require.NoError(t, writer.send(workerEvent{Event: "launch", WorkerID: "worker-1", Argv: []string{"daemon", "worker", "run", "--data-dir", dir}, DataDir: dir}))
			wait("prepared")
			if run {
				require.NoError(t, writer.send(workerEvent{Event: "run"}))
				wait("ready")
				held, err := lifecycle.ProbeRuntimeLock(lifecycle.PathsOf(dir))
				require.NoError(t, err)
				require.True(t, held)
			}
			// The parent is the pipe's only writer. Process exit closes the same
			// handle, so this exercises the EOF the child receives on parent death.
			require.NoError(t, parentWriter.Close())
			select {
			case err := <-done:
				done = nil
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal("the Worker did not exit after losing its parent")
			}
			select {
			case _, open := <-events:
				require.False(t, open, "the Worker sent an extra event")
			case <-ctx.Done():
				t.Fatal("the Worker's control pipe remained open")
			}
			held, err := lifecycle.ProbeRuntimeLock(lifecycle.PathsOf(dir))
			require.NoError(t, err)
			require.False(t, held)
		})
	}
}

func TestWorkerSupervisorReapsChildAfterShutdownTimeout(t *testing.T) {
	t.Parallel()
	cfg := writeRegisteredStateAgainst(t, "http://127.0.0.1:1")
	dir := mustCanonicalDir(t, cfg.DataDir)
	program, err := os.Executable()
	require.NoError(t, err)
	cwd := mustCanonicalDir(t, t.TempDir())
	s := workerSupervisor{
		executable: program,
		execution:  lifecycle.ExecutionForeground,
		launch:     workerEvent{Event: "launch", DataDir: dir, Argv: []string{"daemon", "worker", "run", "--data-dir", dir, "--name", "one", "--name", "two words"}},
		command: func(path string) *exec.Cmd {
			cmd := exec.Command(path, "-test.run=^TestWorkerSupervisorFixture$", "--")
			cmd.Dir = cwd
			cmd.Env = append(os.Environ(), "LEAPMUX_SUPERVISOR_SCENARIO=hang", "LEAPMUX_SUPERVISOR_CHILD=1",
				"LEAPMUX_SUPERVISOR_CWD="+cwd, "LEAPMUX_SUPERVISOR_INHERITED=two words=with punctuation",
				"LEAPMUX_SUPERVISOR_BUILD=direct")
			return cmd
		},
	}
	ctx := testutil.WallClockContext(t)
	process, err := s.park(ctx, "")
	require.NoError(t, err)
	joined := false
	t.Cleanup(func() {
		if !joined {
			_ = process.join(true, 0)
		}
	})
	require.NoError(t, s.start(ctx, process))
	// A full pipe can delay the stop write. Keep the writer occupied until
	// the shutdown deadline has forced the child to exit.
	process.mu.Lock()
	result := make(chan error, 1)
	go func() { result <- process.join(true, 0) }()
	select {
	case <-process.done:
	case <-time.After(5 * time.Second):
		t.Error("the shutdown deadline did not interrupt the blocked stop")
	}
	process.mu.Unlock()
	err = <-result
	joined = true
	require.ErrorContains(t, err, "Worker shutdown timed out")
	require.NotNil(t, process.cmd.ProcessState, "the parent must reap the child")
	held, err := lifecycle.ProbeRuntimeLock(lifecycle.PathsOf(dir))
	require.NoError(t, err)
	require.False(t, held)
}

func TestManagedAndEmbeddedLaunchIgnoreStrayWorkerMarkers(t *testing.T) {
	for _, role := range []lifecycle.Role{lifecycle.RoleWorker, lifecycle.RoleSolo} {
		t.Run(role.String(), func(t *testing.T) {
			spec := managedModeTestSpec(t, role)
			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			id, err := lifecycle.NewAttemptID()
			require.NoError(t, err)
			markers := []string{sshworker.SshManagedEnv, sshworker.EphemeralSetupEnv, "LEAPMUX_CONTAINER_WORKER", sshworker.RestartOperationEnv}
			for _, marker := range markers {
				t.Setenv(marker, "1")
			}
			t.Setenv(sshworker.RestartOperationEnv, id)
			runners := testCLIRunners(t)
			runners.modes.foreground = runInvocation{Context: ctx, WorkerLaunch: takeWorkerLaunch()}
			if role == lifecycle.RoleSolo {
				home := t.TempDir()
				t.Setenv("HOME", home)
				t.Setenv("USERPROFILE", home)
			}
			if role == lifecycle.RoleWorker {
				// Check the environment of the managed command after it applies
				// its configured overrides, including a second set of markers.
				for _, marker := range markers {
					t.Setenv(marker, "1")
				}
			}
			executable, err := os.Executable()
			require.NoError(t, err)
			runners.modes.printBanner = func(mode string) {
				assert.Equal(t, role.String(), mode)
				probe := exec.CommandContext(ctx, executable, "-test.run=^TestWorkerLaunchDescendantFixture$")
				probe.Env = append(os.Environ(), "LEAPMUX_TEST_LAUNCH_DESCENDANT=1")
				output, err := probe.CombinedOutput()
				assert.NoError(t, err, string(output))
			}
			args := []string{"daemon", role.String(), "run"}
			if role == lifecycle.RoleWorker {
				path := saveManagedTestSpec(t, spec)
				args = append(args, "--service-spec", path)
			} else {
				args = append(args, "--data-dir", spec.DataDirectory, "--listen", "127.0.0.1:0", "--listen", locallistentest.UniqueListenURL(t, "marker-fixture"))
			}
			ready := make(chan struct{})
			runners.modes.foreground.OnReady = func() {
				defer cancel()
				defer close(ready)
				status, err := lifecycle.Observe(ctx, spec.DataDirectory)
				if !assert.NoError(t, err) || !assert.NotNil(t, status.Execution) {
					return
				}
				if role == lifecycle.RoleWorker {
					assert.Equal(t, lifecycle.ExecutionService, *status.Execution)
					record, err := lifecycle.ReadRuntimeRecord(lifecycle.PathsOf(spec.DataDirectory).RuntimeRecord)
					if assert.NoError(t, err) {
						_, err = lifecycle.RequestWorkerLifecycle(ctx, record, lifecycle.WorkerLifecycleRequest{
							InstanceID: record.InstanceID, AttemptID: record.AttemptID,
							WorkerID: "worker-1", ReviewID: id, Action: "restart", Probe: true,
						})
						assert.ErrorIs(t, err, lifecycle.ErrReviewRefused)
					}
				} else {
					assert.Equal(t, lifecycle.ExecutionForeground, *status.Execution)
					if assert.NotNil(t, status.Mode) {
						assert.Equal(t, "solo", *status.Mode)
					}
				}
			}
			require.NoError(t, runLeapmux(ctx, runners, args...))
			select {
			case <-ready:
			default:
				t.Fatal("the isolated launch never reached local readiness")
			}
		})
	}
}

func TestWorkerLaunchDescendantFixture(t *testing.T) {
	if os.Getenv("LEAPMUX_TEST_LAUNCH_DESCENDANT") != "1" {
		return
	}
	for _, marker := range []string{sshworker.SshManagedEnv, sshworker.EphemeralSetupEnv, "LEAPMUX_CONTAINER_WORKER", sshworker.RestartOperationEnv} {
		_, present := os.LookupEnv(marker)
		require.False(t, present, marker)
	}
}

func TestWorkerChildCommitAcknowledgment(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"accept", "refuse", "break reply", "abort"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			rd, wr, err := os.Pipe()
			require.NoError(t, err)
			// Close the write end first, so that the pending Read of the goroutine
			// below returns EOF. On Windows, a Close of the read end waits for that
			// Read, and the Read never returns while the write end is open.
			defer func() { _ = wr.Close(); _ = rd.Close() }()
			events := make(chan workerEvent, 3)
			go func() {
				defer close(events)
				r := bufio.NewReaderSize(rd, workerFrameLimit)
				for {
					event, err := readWorkerEvent(r)
					if err != nil {
						return
					}
					events <- event
				}
			}()
			expect := func(event workerEvent) {
				t.Helper()
				select {
				case got := <-events:
					require.Equal(t, event, got)
				case <-ctx.Done():
					t.Fatal("missing Worker decision or completion")
				}
			}
			child := &workerChildSession{
				lifetime: ctx, output: wr, replies: make(chan string, 1), phase: "ready",
			}
			type preparation struct {
				reservation *lifecycle.WorkerReservation
				err         error
			}
			prepared := make(chan preparation, 1)
			prepare := func(id string) *lifecycle.WorkerReservation {
				t.Helper()
				go func() {
					r, err := child.prepare(ctx, v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_RESTART, id)
					prepared <- preparation{r, err}
				}()
				expect(workerEvent{Event: "prepare", Action: "restart", OperationID: id})
				require.True(t, child.receive(workerEvent{Event: "reserved"}))
				select {
				case result := <-prepared:
					require.NoError(t, result.err)
					return result.reservation
				case <-ctx.Done():
					t.Fatal("the reservation did not arrive")
					return nil
				}
			}
			id, err := lifecycle.NewAttemptID()
			require.NoError(t, err)
			wrongID, err := lifecycle.NewAttemptID()
			require.NoError(t, err)
			reservation := prepare(id)
			if scenario == "abort" {
				require.NoError(t, reservation.Abort())
				expect(workerEvent{Event: "abort", OperationID: id})
				require.Error(t, reservation.Commit())
				require.False(t, child.receive(workerEvent{Event: "committed", OperationID: id}))
				return
			}
			committed := make(chan error, 1)
			go func() { committed <- reservation.Commit() }()
			expect(workerEvent{Event: "commit", OperationID: id})
			require.False(t, child.receive(workerEvent{Event: "committed", OperationID: wrongID}))
			require.False(t, child.receive(workerEvent{Event: "refused"}))
			require.NoError(t, child.finish(), "the child cannot report finished before acknowledgment")
			select {
			case result := <-committed:
				t.Fatalf("Commit returned without an acknowledgment: %v", result)
			default:
			}
			if scenario == "break reply" {
				cancel()
				err := <-committed
				require.ErrorIs(t, err, context.Canceled)
				require.NotErrorIs(t, err, lifecycle.ErrWorkerCommitRefused)
				return
			}
			if scenario == "refuse" {
				reply := workerEvent{Event: "refused", OperationID: id}
				require.True(t, child.receive(reply))
				require.False(t, child.receive(reply))
				require.ErrorIs(t, <-committed, lifecycle.ErrWorkerCommitRefused)
				fresh := prepare(wrongID)
				require.NoError(t, fresh.Abort())
				expect(workerEvent{Event: "abort", OperationID: wrongID})
				return
			}
			reply := workerEvent{Event: "committed", OperationID: id}
			require.True(t, child.receive(reply))
			require.False(t, child.receive(reply))
			require.NoError(t, <-committed)
			require.Error(t, reservation.Commit())
			require.Error(t, reservation.Abort())
			require.NoError(t, child.finish())
			expect(workerEvent{Event: "finished", OperationID: id})
			require.NoError(t, wr.Close())
			select {
			case _, open := <-events:
				require.False(t, open, "the child reported more than one completion")
			case <-ctx.Done():
				t.Fatal("the child decision pipe did not close")
			}
		})
	}
}
