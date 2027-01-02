//go:build windows

package servicelaunch

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/lifecycle"
)

func TestPreparedNativeOperation(t *testing.T) {
	t.Parallel()
	for _, op := range []nativeOperation{nativePreparedInstallTask, nativePreparedInstallService, nativeInstallTask, nativeGrantServiceRight} {
		t.Run(string(op), func(t *testing.T) {
			t.Parallel()
			startup := lifecycle.StartupLogin
			if op == nativePreparedInstallService || op == nativeGrantServiceRight {
				startup = lifecycle.StartupBoot
			}
			spec := windowsSpec(t, startup)
			req := nativeOperationRequest{Operation: op, Spec: spec}
			if op == nativePreparedInstallService {
				req.Password = []byte("private")
			}
			require.NoError(t, validateNativeOperation(req, spec.AccountID))
			require.Error(t, validateNativeOperation(req, "other"))
			if startup == lifecycle.StartupBoot {
				req.Spec.Startup = lifecycle.StartupLogin
			} else {
				req.Spec.Startup = lifecycle.StartupBoot
			}
			require.Error(t, validateNativeOperation(req, spec.AccountID))
			req.Spec = spec
			if op == nativePreparedInstallService {
				req.Password = nil
			} else {
				req.Password = []byte("private")
			}
			require.Error(t, validateNativeOperation(req, spec.AccountID))
			require.False(t, sameWindowsExecutable(spec.ConfigFile))
		})
	}
	_, err := nativeParentAccount(uint32(os.Getpid()), 1)
	require.Error(t, err)
	for _, input := range []string{"", "{", "{\"commit\":1}\n", "{\"commit\":true}\n{\"commit\":true}\n", "{\"unexpected\":true}\n", strings.Repeat(" ", 65536) + "{}\n"} {
		var decision nativeDecision
		require.Error(t, readNativeMessage(bufio.NewReaderSize(strings.NewReader(input), 65536), &decision))
	}
	for _, cancelled := range []bool{true, false} {
		client, helper := net.Pipe()
		p := &preparedNativeOperation{connection: client, reader: bufio.NewReader(client)}
		result := make(chan error, 1)
		go func() {
			defer func() { _ = helper.Close() }()
			var request nativeOperationRequest
			if err := json.NewDecoder(helper).Decode(&request); err != nil {
				result <- err
				return
			}
			if cancelled {
				result <- nil
				return
			}
			if err := json.NewEncoder(helper).Encode(nativeOperationReply{}); err != nil {
				result <- err
				return
			}
			var decision nativeDecision
			err := json.NewDecoder(helper).Decode(&decision)
			assert.False(t, decision.Commit)
			result <- err
		}()
		err := p.exchange(t.Context(), nativeOperationRequest{Operation: nativeRemoveTask})
		if cancelled {
			require.Error(t, err)
			_ = p.Close()
		} else {
			require.NoError(t, err)
			require.NoError(t, p.Close())
		}
		require.NoError(t, <-result)
	}
	var mutations int
	op := &preparedNativeOperation{local: func(context.Context) error { mutations++; return nil }}
	require.NoError(t, op.Commit(t.Context()))
	require.Error(t, op.Commit(t.Context()))
	require.NoError(t, op.Close())
	assert.Equal(t, 1, mutations)
}

// An elevated process compares the executable that an installation registers
// with the helper by file identity. The check applies only to an installation.
func TestElevatedPreparationComparesTheRegisteredExecutable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	helper := filepath.Join(dir, "leapmux.exe")
	testutil.WriteExecutable(t, helper, "")
	respelled := filepath.Join(strings.ToUpper(dir), "LEAPMUX.EXE")
	missing := filepath.Join(dir, "missing.exe")
	testBinary, err := os.Executable()
	require.NoError(t, err)

	assert.True(t, sameWindowsFile(helper, respelled), "another spelling identifies the same file")
	assert.False(t, sameWindowsFile(helper, testBinary))
	assert.False(t, sameWindowsFile(helper, missing))
	assert.False(t, sameWindowsFile(missing, helper))
	assert.True(t, sameWindowsExecutable(strings.ToUpper(testBinary)))
	assert.False(t, sameWindowsExecutable(helper))

	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("only an elevated process runs an operation in-process")
	}
	for _, tc := range []struct {
		startup         lifecycle.StartupKind
		install, remove nativeOperation
	}{
		{lifecycle.StartupLogin, nativeInstallTask, nativeRemoveTask},
		{lifecycle.StartupBoot, nativeInstallService, nativeRemoveService},
		{lifecycle.StartupBoot, nativePreparedInstallService, nativeRemoveService},
	} {
		t.Run(string(tc.install), func(t *testing.T) {
			t.Parallel()
			spec := windowsSpec(t, tc.startup)
			spec.Executable = helper
			install := nativeOperationRequest{Operation: tc.install, Spec: spec}

			if tc.startup == lifecycle.StartupBoot {
				install.Password = []byte("private")
			}
			op, err := prepareNativeOperation(t.Context(), respelled, install)
			require.NoError(t, err)
			require.NotNil(t, op.local, "an elevated process prepares the operation in-process")
			require.NoError(t, op.Close())

			_, err = prepareNativeOperation(t.Context(), missing, install)
			require.ErrorContains(t, err, "must run this LeapMux executable")

			op, err = prepareNativeOperation(t.Context(), missing, nativeOperationRequest{Operation: tc.remove, Spec: spec})
			require.NoError(t, err, "a removal registers no executable")
			require.NotNil(t, op.local)
			require.NoError(t, op.Close())
		})
	}
}

func TestNativeHelperPreparedExchange(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"decline", "EOF", "wrong PID", "wrong start time", "wrong account", "wrong pipe owner", "wrong executable", "different directory", "invalid state file", "missing handle", "batched extra", "separate extra", "two commits", "task registration refusal", "service logon refusal"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			boot := windowsSpec(t, lifecycle.StartupBoot)
			login := windowsSpec(t, lifecycle.StartupLogin)
			parentPID := uint32(os.Getpid())
			parentStart, err := windowsProcessCreation(windows.CurrentProcess())
			require.NoError(t, err)
			checks := nativeHelperChecks{
				owner: func(net.Conn) (string, error) {
					if scenario == "wrong pipe owner" {
						return "other", nil
					}
					return login.AccountID, nil
				},
				peer: func(net.Conn) (uint32, error) {
					if scenario == "wrong PID" {
						return parentPID + 1, nil
					}
					return parentPID, nil
				},
				account: func(peer uint32, started uint64) (string, error) {
					if peer != parentPID || started != parentStart || scenario == "wrong start time" {
						return "", errors.New("the invoking process creation time differs")
					}
					if scenario == "wrong account" {
						return "different", nil
					}
					return login.AccountID, nil
				},
				executable: func(path string) bool {
					return scenario != "wrong executable" && path == login.Executable
				},
			}
			var grants, installs, terminations atomic.Int32
			entered := make(chan struct{})
			logonRefused := syscall.Errno(1385)
			install := func(_ context.Context, _ LaunchSpec, _ []byte) error {
				installs.Add(1)
				return nil
			}
			actions := nativeOperationActions{
				logon: func(_ LaunchSpec, _ []byte, kind uint32) error {
					assert.Equal(t, uint32(5), kind)
					if scenario == "service logon refusal" {
						return logonRefused
					}
					return nil
				},
				grant: func(LaunchSpec, string) error { grants.Add(1); return nil },
				installService: func(ctx context.Context, spec LaunchSpec, password []byte, _ string) error {
					return install(ctx, spec, password)
				},
				installTask: func(ctx context.Context, spec LaunchSpec, _ string) error {
					if scenario == "task registration refusal" {
						return logonRefused
					}
					return install(ctx, spec, nil)
				},
			}
			execute := func(ctx context.Context, request nativeOperationRequest) error {
				if scenario == "separate extra" {
					close(entered)
					<-ctx.Done()
					return ctx.Err()
				}
				return actions.execute(ctx, request)
			}
			open := func() (net.Conn, <-chan error) {
				t.Helper()
				client, helper := net.Pipe()
				deadline, _ := ctx.Deadline()
				require.NoError(t, client.SetDeadline(deadline))
				t.Cleanup(func() { _ = client.Close() })
				done := make(chan error, 1)
				go func() {
					defer func() { _ = helper.Close() }()
					done <- serveNativeHelper(ctx, helper, parentPID, parentStart, checks, execute, func() { terminations.Add(1) })
				}()
				return client, done
			}
			task := nativeOperationRequest{Operation: nativePreparedInstallTask, Spec: login}
			service := nativeOperationRequest{Operation: nativePreparedInstallService, Spec: boot, Password: []byte("fixture-secret")}
			for _, req := range []*nativeOperationRequest{&task, &service} {
				dir, err := holdDataDirectory(req.Spec.DataDirectory)
				require.NoError(t, err)
				t.Cleanup(func() { _ = dir.Close() })
				req.Directory = windows.Handle(dir.Fd())
				req.setSpecification()
			}
			exchange := func(conn net.Conn, request nativeOperationRequest) nativeOperationReply {
				t.Helper()
				require.NoError(t, json.NewEncoder(conn).Encode(request))
				var reply nativeOperationReply
				require.NoError(t, readNativeMessage(bufio.NewReader(conn), &reply))
				return reply
			}
			commit := func(conn net.Conn) nativeOperationReply {
				t.Helper()
				require.NoError(t, json.NewEncoder(conn).Encode(nativeDecision{Commit: true}))
				var reply nativeOperationReply
				require.NoError(t, readNativeMessage(bufio.NewReader(conn), &reply))
				return reply
			}
			client, done := open()
			switch scenario {
			case "wrong PID", "wrong start time":
				require.Error(t, <-done)
			case "wrong account", "wrong pipe owner":
				reply := exchange(client, task)
				require.Equal(t, "the native pipe owner does not match the requesting account", reply.Error)
				require.NoError(t, <-done)
			case "wrong executable":
				require.NoError(t, json.NewEncoder(client).Encode(task))
				require.Error(t, <-done)
			case "missing handle", "different directory", "invalid state file":
				want := errOpenData
				switch scenario {
				case "missing handle":
					service.Directory = 0
				case "different directory":
					service.Directory = task.Directory
					want = errChangedData
				case "invalid state file":
					service.Specification = filepath.Join(t.TempDir(), "unexpected.yaml")
					want = errStateLocation
				}
				reply := exchange(client, service)
				require.Equal(t, want.Error(), reply.Error)
				require.NoError(t, <-done)
			case "decline":
				require.Equal(t, nativeOperationReply{}, exchange(client, task))
				require.NoError(t, json.NewEncoder(client).Encode(nativeDecision{}))
				require.NoError(t, <-done)
			case "EOF":
				require.Equal(t, nativeOperationReply{}, exchange(client, task))
				require.NoError(t, client.Close())
				require.Error(t, <-done)
			case "batched extra":
				require.Equal(t, nativeOperationReply{}, exchange(client, task))
				_, err := client.Write([]byte("{\"commit\":true}\n{\"commit\":true}\n"))
				require.NoError(t, err)
				require.ErrorContains(t, <-done, "invalid native helper decision")
			case "separate extra":
				require.Equal(t, nativeOperationReply{}, exchange(client, task))
				require.NoError(t, json.NewEncoder(client).Encode(nativeDecision{Commit: true}))
				select {
				case <-ctx.Done():
					t.Fatal("the helper did not begin the committed operation")
				case <-entered:
				}
				require.NoError(t, json.NewEncoder(client).Encode(nativeDecision{Commit: true}))
				require.Error(t, <-done)
				assert.EqualValues(t, 1, terminations.Load())
			case "two commits":
				require.Equal(t, nativeOperationReply{}, exchange(client, task))
				second, secondDone := open()
				require.Equal(t, nativeOperationReply{}, exchange(second, service))
				require.Zero(t, installs.Load())
				require.Equal(t, nativeOperationReply{}, commit(client))
				require.NoError(t, <-done)
				require.EqualValues(t, 1, installs.Load())
				require.Equal(t, nativeOperationReply{}, commit(second))
				require.NoError(t, <-secondDone)
				require.EqualValues(t, 2, installs.Load())
			case "task registration refusal", "service logon refusal":
				request := task
				if scenario == "service logon refusal" {
					request = service
				}
				require.Equal(t, nativeOperationReply{}, exchange(client, request))
				reply := commit(client)
				require.EqualValues(t, logonRefused, reply.Code)
				require.NotContains(t, reply.Error, "fixture-secret")
				require.NoError(t, <-done)
			}
			if scenario != "two commits" {
				require.Zero(t, installs.Load())
			}
			require.Zero(t, grants.Load())
		})
	}
}

// An elevated process runs an installation in-process instead of starting the
// helper, and it still registers the helper. The helper here is not the test
// binary, as in the native lifecycle acceptance test.
func TestElevatedInstallationRegistersTheHelper(t *testing.T) {
	t.Parallel()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("only an elevated process runs an installation in-process")
	}
	helper := filepath.Join(t.TempDir(), "leapmux.exe")
	testutil.WriteExecutable(t, helper, "")
	spec := windowsSpec(t, lifecycle.StartupLogin)
	testBinary := spec.Executable
	spec.Executable = helper
	req := nativeOperationRequest{Operation: nativePreparedInstallTask, Spec: spec}

	op, err := prepareNativeOperation(t.Context(), helper, req)
	require.NoError(t, err)
	require.NotNil(t, op.local, "an elevated process prepares the operation in-process")
	require.NoError(t, op.Close())

	req.Spec.Executable = testBinary
	_, err = prepareNativeOperation(t.Context(), helper, req)
	require.ErrorContains(t, err, "must run this LeapMux executable")
}

// Cancellation and errors must release the pipe even if no directory was opened.
func TestFailedRemovalReleasesHelper(t *testing.T) {
	t.Parallel()
	client, helper := net.Pipe()
	defer func() { _ = helper.Close() }()
	ctx := testutil.WallClockContext(t)
	deadline, _ := ctx.Deadline()
	require.NoError(t, helper.SetReadDeadline(deadline))
	op := &preparedNativeOperation{connection: client}
	done := make(chan error, 1)
	go func() {
		var result error
		func() {
			defer op.closeOnFailure(&result)
			result = context.Canceled
		}()
		done <- result
	}()
	var decision nativeDecision
	require.NoError(t, json.NewDecoder(helper).Decode(&decision))
	require.False(t, decision.Commit)
	require.ErrorIs(t, <-done, context.Canceled)
	require.Nil(t, op.connection)
	require.True(t, op.finished)
}
