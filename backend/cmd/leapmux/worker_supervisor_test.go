package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/sshworker"
)

func TestWorkerChildProtocol(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"", "null", "{}", `{"event":"wrong"}`, `{"event":"run","event":"run"}`,
		`{"event":"run","unknown":false}`, `{"event":"run","operation_id":""}`, `{"event":"run"}{}`,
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
	for _, scenario := range []string{"restart twice", "stop", "abort", "crash", "drain failure", "unrequested exit", "wrong finish", "duplicate commit", "unavailable", "wrong identity", "startup failure", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			cfg := writeRegisteredStateAgainst(t, "http://127.0.0.1:1")
			dir := mustCanonicalDir(t, cfg.DataDir)
			program, err := os.Executable()
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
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
					cmd.Env = append(os.Environ(), "LEAPMUX_SUPERVISOR_SCENARIO="+scenario, "LEAPMUX_SUPERVISOR_CHILD="+strconv.Itoa(calls))
					return cmd
				},
				onReady: func() {
					ready++
					if scenario == "unrequested exit" {
						active, err := lifecycle.Reconnect(ctx, lifecycle.RoleWorker, dir)
						assert.NoError(t, err)
						assert.True(t, active)
					}
					if scenario == "cancel" {
						cancel()
					}
				},
			}
			err = s.run(ctx)
			switch scenario {
			case "restart twice":
				require.NoError(t, err)
				assert.Equal(t, 3, calls)
			case "abort", "unavailable":
				require.NoError(t, err)
				assert.Equal(t, 2, calls)
			case "stop", "unrequested exit":
				require.NoError(t, err)
				assert.Equal(t, 1, calls)
			case "cancel":
				assert.ErrorIs(t, err, context.Canceled)
			default:
				require.Error(t, err)
				assert.LessOrEqual(t, calls, 2)
			}
			if scenario != "startup failure" && scenario != "wrong identity" {
				assert.Equal(t, 1, ready)
			}
			held, err := lifecycle.ProbeRuntimeLock(lifecycle.PathsOf(dir))
			require.NoError(t, err)
			assert.False(t, held)
			unlock, err := lifecycle.OperationLock(dir)
			require.NoError(t, err)
			unlock()
			if scenario == "restart twice" {
				var previous string
				for i := 1; i <= 3; i++ {
					data, err := os.ReadFile(filepath.Join(dir, fmt.Sprint(i)))
					require.NoError(t, err)
					fields := strings.Fields(string(data))
					require.Len(t, fields, 3)
					assert.NotEqual(t, previous, fields[0])
					previous = fields[0]
					assert.Equal(t, "worker-1", fields[1])
					assert.NotEqual(t, strconv.Itoa(os.Getpid()), fields[2])
				}
			}
		})
	}
}

func TestWorkerSupervisorFixture(t *testing.T) {
	scenario := os.Getenv("LEAPMUX_SUPERVISOR_SCENARIO")
	if scenario == "" {
		return
	}
	index := os.Getenv("LEAPMUX_SUPERVISOR_CHILD")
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
	send(workerEvent{Event: "prepared"})
	if read().Event == "stop" {
		return
	}
	if scenario == "startup failure" {
		return
	}
	live, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: lifecycle.RoleWorker, DataDir: launch.DataDir, Execution: lifecycle.ExecutionForeground})
	require.NoError(t, err)
	defer func() { require.NoError(t, live.Finish(nil)) }()
	live.SetRegistration(lifecycle.RegistrationStatus{State: lifecycle.RegistrationRegistered, WorkerID: &launch.WorkerID})
	live.SetReadiness(lifecycle.ReadinessReady)
	id := live.Record().AttemptID
	require.NoError(t, os.WriteFile(filepath.Join(launch.DataDir, index), []byte(fmt.Sprintf("%s %s %d", id, launch.WorkerID, os.Getpid())), 0o600))
	if scenario == "wrong identity" {
		id = strings.Repeat("0", 32)
	}
	send(workerEvent{Event: "ready", WorkerID: launch.WorkerID, AttemptID: id})
	if scenario == "wrong identity" || scenario == "cancel" {
		require.Equal(t, "stop", read().Event)
		return
	}
	if scenario == "unrequested exit" {
		select {
		case <-live.ReconnectSignal():
		case <-testutil.WallClockContext(t).Done():
			t.Fatal("missing readiness acknowledgment")
		}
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
	if scenario == "abort" {
		send(workerEvent{Event: "abort", OperationID: op})
		return
	}
	send(workerEvent{Event: "commit", OperationID: op})
	switch scenario {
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
