package development

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestIntegrationConcurrentReserve(t *testing.T) {
	t.Parallel()
	m, caller, snapshot := verificationFixture(t)
	req := verificationRequest(snapshot)
	start := make(chan struct{})
	type response struct {
		receipt *pb.VerifyIntegrationResponse
		err     error
	}
	out := make(chan response, 8)
	var ready sync.WaitGroup
	ready.Add(cap(out))
	for range cap(out) {
		go func() {
			ready.Done()
			<-start
			receipt, err := m.VerifyIntegration(t.Context(), caller, req, verificationBudget)
			out <- response{receipt, err}
		}()
	}
	ready.Wait()
	close(start)
	var id string
	reservations := 0
	for range cap(out) {
		result := <-out
		require.NoError(t, result.err)
		if id == "" {
			id = result.receipt.Run.Id
		}
		require.Equal(t, id, result.receipt.Run.Id)
		if result.receipt.State == "reserved" {
			reservations++
		}
	}
	require.Equal(t, 1, reservations)
}

func TestIntegrationProcessFixture(t *testing.T) {
	switch os.Getenv("LM_VERIFY_FIXTURE") {
	case "log":
		if _, err := os.Stdout.Write(bytes.Repeat([]byte{0, 255, 15}, 400000)); err != nil {
			os.Exit(22)
		}
		os.Exit(7)
	case "block":
		conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp4", os.Getenv("LM_VERIFY_READY"))
		if err != nil {
			os.Exit(23)
		}
		_, _ = io.Copy(io.Discard, conn)
		_ = conn.Close()
		os.Exit(0)
	case "marker":
		f, err := os.OpenFile(os.Getenv("LM_VERIFY_MARKER"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			os.Exit(24)
		}
		if _, err = f.WriteString("started\n"); err != nil {
			os.Exit(25)
		}
		if err = f.Close(); err != nil {
			os.Exit(26)
		}
		os.Exit(0)
	}
}

func TestIntegrationCommandLifecycle(t *testing.T) {
	t.Parallel()
	m, caller, snapshot := verificationFixture(t)
	export, err := m.InspectIntegration(t.Context(), caller, &pb.InspectIntegrationRequest{Id: snapshot.Id, ExportPack: true}, verificationBudget)
	require.NoError(t, err)
	require.True(t, export.Eof)
	exe, err := os.Executable()
	require.NoError(t, err)
	for _, state := range []string{"failed", "cancelled", "timed_out", "passed"} {
		t.Run(state, func(t *testing.T) {
			cmd := &pb.ProcessSpec{Argv: []string{exe, "-test.run=^TestIntegrationProcessFixture$"}}
			var listener net.Listener
			marker := filepath.Join(t.TempDir(), "external-marker")
			switch state {
			case "failed":
				cmd.Env = []string{"LM_VERIFY_FIXTURE=log"}
			case "passed":
				cmd.Env = []string{"LM_VERIFY_FIXTURE=marker", "LM_VERIFY_MARKER=" + marker}
			default:
				lc := net.ListenConfig{}
				listener, err = lc.Listen(t.Context(), "tcp4", "127.0.0.1:0")
				require.NoError(t, err)
				t.Cleanup(func() { _ = listener.Close() })
				cmd.Env = []string{"LM_VERIFY_FIXTURE=block", "LM_VERIFY_READY=" + listener.Addr().String()}
				if state == "timed_out" {
					cmd.TimeoutMs = 2000
				}
			}
			req := verificationRequest(snapshot)
			req.Run.RequestId = state
			req.Run.Command = cmd
			reserved, err := m.VerifyIntegration(t.Context(), caller, req, verificationBudget)
			require.NoError(t, err)
			run := reserved.Run
			target := New(t.TempDir(), t.TempDir(), quartz.NewReal())
			t.Cleanup(target.Close)
			call := func(action string, offset int64, chunk []byte) *pb.VerifyIntegrationResponse {
				t.Helper()
				r, err := target.VerifyIntegration(t.Context(), caller, &pb.VerifyIntegrationRequest{Action: action, Id: run.Id, Run: run, Offset: offset, Chunk: chunk}, verificationBudget)
				require.NoError(t, err)
				return r
			}
			call("prepare", 0, nil)
			call("append", 0, export.Chunk)
			ready := call("ready", 0, nil)
			require.Equal(t, "ready", ready.State)
			require.Equal(t, "running", call("start", 0, nil).State)
			if listener != nil {
				tcp, ok := listener.(*net.TCPListener)
				require.True(t, ok)
				require.NoError(t, tcp.SetDeadline(time.Now().Add(10*time.Second)))
				conn, err := listener.Accept()
				require.NoError(t, err)
				t.Cleanup(func() { _ = conn.Close() })
			}
			if state == "cancelled" {
				require.Equal(t, "running", call("cancel", 0, nil).State)
			}
			target.jobs.Wait()
			result := call("status", -1, nil)
			require.Equal(t, state, result.State, result.Detail)
			require.Equal(t, "complete", result.Cleanup)
			require.NoDirExists(t, ready.Directory)
			require.NoFileExists(t, filepath.Join(filepath.Dir(ready.Directory), packName))
			require.Empty(t, result.Logs)
			require.Equal(t, state, call("start", 0, nil).State)
			if state == "passed" {
				data, err := os.ReadFile(marker)
				require.NoError(t, err)
				require.Equal(t, "started\n", string(data))
			}
			if state != "failed" {
				return
			}
			require.True(t, result.Truncated)
			require.NotNil(t, result.ExitCode)
			require.EqualValues(t, 7, *result.ExitCode)
			var data []byte
			for {
				page := call("status", int64(len(data)), nil)
				data = append(data, page.Logs...)
				if page.Eof {
					break
				}
				require.NotEmpty(t, page.Logs)
			}
			expected := bytes.Repeat([]byte{0, 255, 15}, 400000)
			require.Equal(t, expected[:1<<20], data)
			tail, err := target.VerifyIntegration(t.Context(), caller, &pb.VerifyIntegrationRequest{Action: "status", Id: run.Id, LogTail: true}, verificationBudget)
			require.NoError(t, err)
			require.True(t, tail.Truncated)
			require.True(t, tail.Eof)
			require.Equal(t, data[len(data)-2048:], tail.Logs)
		})
	}
}

func TestIntegrationPackPagesAndBadSecondTarget(t *testing.T) {
	t.Parallel()
	m, caller, snapshot := verificationFixture(t)
	root := snapshot.Inputs.Dir
	var packed bytes.Buffer
	for i := range 4000 {
		fmt.Fprintf(&packed, "fixture-%05d\n", i)
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "large"), packed.Bytes(), 0600))
	gitTest(t, root, "add", "large")
	gitTest(t, root, "commit", "-m", "larger candidate")
	newSnapshot, err := m.PreviewIntegration(t.Context(), caller, &pb.PreviewIntegrationRequest{Inputs: snapshot.Inputs}, verificationBudget)
	require.NoError(t, err)
	const pageBudget = 1024
	var pack []byte
	for {
		part, err := m.InspectIntegration(t.Context(), caller, &pb.InspectIntegrationRequest{Id: newSnapshot.Id, ExportPack: true, Offset: int64(len(pack))}, pageBudget)
		require.NoError(t, err)
		require.LessOrEqual(t, proto.Size(part), pageBudget)
		pack = append(pack, part.Chunk...)
		if part.Eof {
			break
		}
		require.NotEmpty(t, part.Chunk)
	}
	require.EqualValues(t, newSnapshot.Size, len(pack))
	require.Greater(t, len(pack), pageBudget)
	req := verificationRequest(newSnapshot)
	req.Run.Targets = []string{"first", "second"}
	req.AllowTransfer = true
	outside := filepath.Join(t.TempDir(), "external-marker")
	exe, err := os.Executable()
	require.NoError(t, err)
	req.Run.Command = &pb.ProcessSpec{
		Argv: []string{exe, "-test.run=^TestIntegrationProcessFixture$"},
		Env:  []string{"LM_VERIFY_FIXTURE=marker", "LM_VERIFY_MARKER=" + outside},
	}
	reserved, err := m.VerifyIntegration(t.Context(), caller, req, verificationBudget)
	require.NoError(t, err)
	run := reserved.Run
	for _, name := range []string{"good", "incomplete", "corrupt"} {
		t.Run(name, func(t *testing.T) {
			target := New(t.TempDir(), root, quartz.NewReal())
			t.Cleanup(target.Close)
			call := func(action string, chunk []byte) (*pb.VerifyIntegrationResponse, error) {
				t.Helper()
				return target.VerifyIntegration(t.Context(), caller, &pb.VerifyIntegrationRequest{Action: action, Id: run.Id, Run: run, Chunk: chunk, Offset: 0}, verificationBudget)
			}
			_, err := call("prepare", nil)
			require.NoError(t, err)
			part := bytes.Clone(pack)
			switch name {
			case "incomplete":
				part = part[:len(part)-1]
			case "corrupt":
				part[len(part)-1] ^= 1
			}
			require.LessOrEqual(t, len(part), 16000)
			_, err = call("append", part)
			require.NoError(t, err)
			res, err := call("ready", nil)
			if name == "good" {
				require.NoError(t, err)
				require.Equal(t, "ready", res.State)
				contents, err := os.ReadFile(filepath.Join(res.Directory, "large"))
				require.NoError(t, err)
				require.Equal(t, packed.Bytes(), contents)
			} else {
				require.Error(t, err)
				res, err = call("status", nil)
				require.NoError(t, err)
				require.Equal(t, "failed", res.State)
				require.Equal(t, "complete", res.Cleanup)
			}
			require.NoFileExists(t, outside)
		})
	}
	_, err = m.InspectIntegration(t.Context(), caller, &pb.InspectIntegrationRequest{Id: snapshot.Id, Forget: true}, verificationBudget)
	require.NoError(t, err)
	sibling, err := m.InspectIntegration(t.Context(), caller, &pb.InspectIntegrationRequest{Id: newSnapshot.Id}, verificationBudget)
	require.NoError(t, err)
	require.Equal(t, newSnapshot.Candidate, sibling.Snapshot.Candidate)
}

func TestIntegrationTargetClockSkew(t *testing.T) {
	t.Parallel()
	m, caller, snapshot := verificationFixture(t)
	ctx := testutil.WallClockContext(t)
	export, err := m.InspectIntegration(ctx, caller, &pb.InspectIntegrationRequest{Id: snapshot.Id, ExportPack: true}, verificationBudget)
	require.NoError(t, err)
	require.True(t, export.Eof)
	req := verificationRequest(snapshot)
	reserved, err := m.VerifyIntegration(ctx, caller, req, verificationBudget)
	require.NoError(t, err)
	run := reserved.Run
	launchAt := time.Unix(run.Expires, 0).Add(-launchWindow)
	for _, delta := range []time.Duration{-skew - time.Second, -skew, skew} {
		t.Run(delta.String(), func(t *testing.T) {
			ctx := testutil.WallClockContext(t)
			clock := testutil.NewQuartzMock(t)
			clock.Set(launchAt.Add(delta)).MustWait(ctx)
			target := New(t.TempDir(), t.TempDir(), clock)
			t.Cleanup(target.Close)
			call := func(action string, data []byte) (*pb.VerifyIntegrationResponse, error) {
				t.Helper()
				return target.VerifyIntegration(ctx, caller, &pb.VerifyIntegrationRequest{Action: action, Id: run.Id, Run: run, Chunk: data}, verificationBudget)
			}
			_, err := call("prepare", nil)
			if delta < -skew {
				require.ErrorContains(t, err, "clocks differ")
				return
			}
			require.NoError(t, err)
			_, err = call("append", export.Chunk)
			require.NoError(t, err)
			_, err = call("ready", nil)
			require.NoError(t, err)
			_, err = call("start", nil)
			require.NoError(t, err)
			target.jobs.Wait()
			afterDeadline := time.Unix(run.Expires, 0).Add(time.Second)
			if afterDeadline.Sub(clock.Now()) > launchWindow {
				clock.Advance(launchWindow).MustWait(ctx)
			}
			clock.Advance(afterDeadline.Sub(clock.Now())).MustWait(ctx)
			got, err := call("start", nil)
			require.NoError(t, err)
			require.Equal(t, "passed", got.State)
			fresh := proto.CloneOf(run)
			fresh.Id = "r_" + strings.Repeat("v", 26)
			_, err = target.VerifyIntegration(ctx, caller, &pb.VerifyIntegrationRequest{Action: "prepare", Id: fresh.Id, Run: fresh}, verificationBudget)
			require.ErrorContains(t, err, "expired")
		})
	}
}

func TestIntegrationUnobservedOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows jobs own the process tree")
	}
	t.Parallel()
	root := t.TempDir()
	clock := testutil.NewQuartzMock(t)
	m := New(root, root, clock)
	defer m.Close()
	job := &pb.VerifyIntegrationResponse{Directory: filepath.Join(root, "checkout"), Run: isolatedVerificationRun("a", clock.Now())}
	require.NoError(t, os.Mkdir(job.Directory, 0700))
	job.Run.Command = &pb.ProcessSpec{Argv: []string{os.Args[0], "-test.run=^TestProcessLifetimeFixture$"}, Env: []string{"LM_EXEC_LIFETIME=parent-with-writer"}}
	_, err := m.launch(root, job, verificationBudget)
	require.NoError(t, err)
	m.jobs.Wait()
	output, err := os.ReadFile(filepath.Join(root, "output"))
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(output)))
	require.NoError(t, err)
	if child, ok := procutil.IdentifyProcess(pid); ok {
		defer func() { _, _ = child.Kill() }()
	}
	require.Contains(t, job.Detail, "process output did not drain")
	require.Nil(t, job.ExitCode)
}

func TestIntegrationDetachedChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows Job Objects keep ownership of descendants")
	}
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	root := t.TempDir()
	m := New(root, root, clock)
	defer m.Close()
	job := &pb.VerifyIntegrationResponse{Directory: filepath.Join(root, "checkout"), Run: isolatedVerificationRun("a", clock.Now()), Cleanup: "pending"}
	require.NoError(t, os.Mkdir(job.Directory, 0700))
	job.Run.Command = &pb.ProcessSpec{Argv: []string{os.Args[0], "-test.run=^TestProcessLifetimeFixture$"}, Env: []string{"LM_EXEC_LIFETIME=parent-detached"}}
	_, err := m.launch(root, job, verificationBudget)
	require.NoError(t, err)
	// No clock tick or EOF handoff lets the Worker observe this descendant.
	m.jobs.Wait()
	output, err := os.ReadFile(filepath.Join(root, "output"))
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(output)))
	require.NoError(t, err)
	child, ok := procutil.IdentifyProcess(pid)
	require.True(t, ok)
	defer func() { _, _ = child.Kill() }()
	require.True(t, child.Runs())
	var saved pb.VerifyIntegrationResponse
	require.NoError(t, load(root, &saved))
	require.Equal(t, "passed", saved.State)
	require.NotNil(t, saved.ExitCode)
	require.Zero(t, *saved.ExitCode)
	require.NoDirExists(t, job.Directory)
	require.Equal(t, "complete", saved.Cleanup)
	require.Contains(t, saved.Detail, "observed descendants")
}
