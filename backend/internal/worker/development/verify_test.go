package development

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/quartz"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestIntegration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root, a, b := worktrees(t)
	who := channel.LocalAgentCaller(userid.MustNew("user"))
	src := New(t.TempDir(), root, quartz.NewReal())
	defer src.Close()
	dest := New(t.TempDir(), root, quartz.NewReal())
	defer dest.Close()
	for file, content := range map[string]string{"shared": "raw\r\n", ".env": "secret", "test.txt": "addition", ".gitattributes": "shared text eol=lf\n"} {
		require.NoError(t, os.WriteFile(filepath.Join(a, file), []byte(content), 0600))
	}
	gitTest(t, a, "add", ".gitattributes")
	refs := gitTest(t, root, "show-ref")
	indexPath := strings.TrimSpace(gitTest(t, a, "rev-parse", "--path-format=absolute", "--git-path", "index"))
	indexBefore, err := os.ReadFile(indexPath)
	require.NoError(t, err)
	before := gitTest(t, a, "status", "--porcelain")
	in := &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{"branch:a", "branch:b"}}
	preview := func() *pb.PreviewIntegrationResponse {
		res, err := src.PreviewIntegration(ctx, who, &pb.PreviewIntegrationRequest{Inputs: in}, 1<<20)
		require.NoError(t, err)
		return res
	}
	require.NotEmpty(t, preview().Refusal)
	in.Working = true
	in.IncludeUntracked = []string{"test.txt"}
	s := preview()
	require.NotEmpty(t, s.Id)
	require.Equal(t, refs, gitTest(t, root, "show-ref"))
	indexAfter, err := os.ReadFile(indexPath)
	require.NoError(t, err)
	require.Equal(t, indexBefore, indexAfter)
	require.Equal(t, before, gitTest(t, a, "status", "--porcelain"))
	inspectSnap := func(r *pb.InspectIntegrationRequest) *pb.InspectIntegrationResponse {
		res, err := src.InspectIntegration(ctx, who, r, 16384)
		require.NoError(t, err)
		return res
	}
	require.Equal(t, "current", inspectSnap(&pb.InspectIntegrationRequest{Id: s.Id}).Freshness)
	require.Len(t, inspectSnap(&pb.InspectIntegrationRequest{Id: s.Id, Files: true}).Files, 3)
	require.NoError(t, os.WriteFile(filepath.Join(b, "shared"), []byte("other"), 0600))
	require.Equal(t, "stale", inspectSnap(&pb.InspectIntegrationRequest{Id: s.Id}).Freshness)
	require.Empty(t, preview().Id)
	req := &pb.VerifyIntegrationRequest{Action: "reserve", Run: &pb.VerificationRun{SnapshotId: s.Id, SnapshotSelector: s.Id, Source: "source", Targets: []string{"dest"}, RequestId: "req", Command: &pb.ProcessSpec{Argv: []string{"git", "rev-parse", "HEAD"}}}}
	verify := func(m *Manager, r *pb.VerifyIntegrationRequest) *pb.VerifyIntegrationResponse {
		t.Helper()
		res, err := m.VerifyIntegration(ctx, who, r, 16384)
		require.NoError(t, err)
		return res
	}
	_, err = src.VerifyIntegration(ctx, who, req, 16384)
	require.ErrorIs(t, err, ErrRefused)
	req.AllowTransfer = true
	run := verify(src, req).Run
	require.Equal(t, run.Id, verify(src, req).Run.Id)
	_, err = src.InspectIntegration(ctx, who, &pb.InspectIntegrationRequest{Id: s.Id, Forget: true}, 16384)
	require.ErrorIs(t, err, ErrRefused)
	action := func(op string) *pb.VerifyIntegrationRequest {
		return &pb.VerifyIntegrationRequest{Id: run.Id, Run: run, Action: op, AllowTransfer: true}
	}
	require.Equal(t, "preparing", verify(dest, action("prepare")).State)
	for offset := int64(0); ; {
		part := inspectSnap(&pb.InspectIntegrationRequest{Id: s.Id, ExportPack: true, Offset: offset})
		appendReq := action("append")
		appendReq.Offset = offset
		appendReq.Chunk = part.Chunk
		verify(dest, appendReq)
		offset += int64(len(part.Chunk))
		if part.Eof {
			break
		}
	}
	ready := verify(dest, action("ready"))
	require.Equal(t, "ready", ready.State)
	require.NoFileExists(t, filepath.Join(ready.Directory, ".env"))
	content, err := os.ReadFile(filepath.Join(ready.Directory, "shared"))
	require.NoError(t, err)
	require.Equal(t, "raw\r\n", string(content))
	require.Equal(t, run.Candidate, strings.TrimSpace(gitTest(t, ready.Directory, "rev-parse", "HEAD")))
	require.Equal(t, run.Candidate, strings.TrimSpace(gitTest(t, ready.Directory, "rev-list", "--all")))
	require.Equal(t, 1, strings.Count(gitTest(t, ready.Directory, "ls-files"), "test.txt"))
	verify(dest, action("start"))
	dest.jobs.Wait()
	result := verify(dest, action("status"))
	require.Equal(t, "passed", result.State, result.Detail)
	require.Equal(t, run.Candidate, strings.TrimSpace(string(result.Logs)))
	require.NoDirExists(t, ready.Directory)
	require.Equal(t, "passed", verify(dest, action("start")).State)
	record := action("record")
	record.Target = "dest"
	record.Observation = &pb.TargetResult{State: "passed", ExitCode: result.ExitCode, Cleanup: "complete"}
	verify(src, record)
	record.Observation.Cleanup = "pending"
	verify(src, record)
	require.Equal(t, "complete", inspectSnap(&pb.InspectIntegrationRequest{Id: run.Id}).Run.Dispatch["dest"].Cleanup)
	verify(dest, action("forget"))
	_, err = dest.VerifyIntegration(ctx, who, action("status"), 16384)
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = dest.VerifyIntegration(ctx, who, action("start"), 16384)
	require.ErrorIs(t, err, ErrRefused)
	cancelRun := proto.CloneOf(req)
	cancelRun.Run.RequestId = "cancel"
	run = verify(src, cancelRun).Run
	require.Equal(t, "cancelled", verify(dest, action("cancel")).State)
	_, err = dest.VerifyIntegration(ctx, who, action("prepare"), 16384)
	require.ErrorIs(t, err, ErrRefused)
	require.Equal(t, "cancelled", verify(dest, action("start")).State)
	verify(dest, action("forget"))
	require.FileExists(t, filepath.Join(a, "test.txt"))
}

func TestIntegrationLogs(t *testing.T) {
	t.Parallel()
	f, err := os.CreateTemp(t.TempDir(), "log")
	require.NoError(t, err)
	w := logWriter{f: f, remaining: 5}
	n, err := w.Write(bytes.Repeat([]byte("x"), 10))
	require.NoError(t, err)
	require.Equal(t, 10, n)
	require.True(t, w.truncated)
	require.NoError(t, f.Close())
	b, end, err := page(f.Name(), 2, 3)
	require.NoError(t, err)
	require.True(t, end)
	require.Equal(t, "xxx", string(b))
}

func TestIntegrationExpiry(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	clock := testutil.NewQuartzMock(t)
	m := New(t.TempDir(), t.TempDir(), clock)
	defer m.Close()
	c := channel.LocalAgentCaller(userid.MustNew("user"))
	id := "r_" + strings.Repeat("a", 26)
	r := &pb.VerifyIntegrationRequest{Id: id, Action: "prepare", Run: &pb.VerificationRun{Id: id, Command: &pb.ProcessSpec{Argv: []string{"git"}}, ObjectFormat: "sha1", Size: 1, Candidate: strings.Repeat("a", 40), Expires: clock.Now().Add(time.Minute).Unix()}}
	_, err := m.VerifyIntegration(ctx, c, r, 16384)
	require.NoError(t, err)
	clock.Advance(time.Minute).MustWait(ctx)
	r.Action = "start"
	_, err = m.VerifyIntegration(ctx, c, r, 16384)
	require.ErrorContains(t, err, "expired")
}

func TestIntegrationInterruptedPreparation(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := t.Context()
	root := t.TempDir()
	m := New(root, root, clock)
	defer m.Close()
	c := channel.LocalIPCCaller(userid.MustNew("user"))
	id := "r_" + strings.Repeat("x", 26)
	run := &pb.VerificationRun{Id: id, Command: &pb.ProcessSpec{Argv: []string{"git", "version"}}, ObjectFormat: "sha1", Size: 1, Candidate: strings.Repeat("a", 40), Expires: clock.Now().Add(time.Minute).Unix()}
	op := func(action string) (*pb.VerifyIntegrationResponse, error) {
		return m.VerifyIntegration(ctx, c, &pb.VerifyIntegrationRequest{Id: id, Run: run, Action: action, Offset: -1}, 16384)
	}
	_, err := op("prepare")
	require.NoError(t, err)
	clock.Advance(15 * time.Minute).MustWait(ctx)
	res, err := op("status")
	require.NoError(t, err)
	require.Equal(t, "skipped", res.State)
	require.Equal(t, "complete", res.Cleanup)
}

func TestIntegrationUncommittedChanges(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root, a, b := worktrees(t)
	c := channel.LocalAgentCaller(userid.MustNew("user"))
	clock := testutil.NewQuartzMock(t)
	m := New(t.TempDir(), root, clock)
	defer m.Close()
	require.NoError(t, os.WriteFile(filepath.Join(a, "shared"), []byte("changed"), 0600))
	in := &pb.WorktreeInputs{Dir: root, Selectors: []string{a, b}, Base: "main", Working: true}
	s, err := m.PreviewIntegration(ctx, c, &pb.PreviewIntegrationRequest{Inputs: in}, 1<<20)
	require.NoError(t, err)
	require.NotEmpty(t, s.Id)
	require.NoError(t, os.WriteFile(filepath.Join(a, "shared"), []byte("newer"), 0600))
	req := &pb.VerifyIntegrationRequest{Action: "reserve", Run: &pb.VerificationRun{SnapshotId: s.Id, SnapshotSelector: s.Id, Source: "source", Targets: []string{"source"}, RequestId: "one", RequireCurrent: true, Command: &pb.ProcessSpec{Argv: []string{"git", "version"}}}}
	_, err = m.VerifyIntegration(ctx, c, req, 16384)
	require.ErrorIs(t, err, ErrRefused)
	req.Run.RequireCurrent = false
	reserved, err := m.VerifyIntegration(ctx, c, req, 16384)
	require.NoError(t, err)
	req.Run.Command.Argv = []string{"git", "status"}
	_, err = m.VerifyIntegration(ctx, c, req, 16384)
	require.ErrorIs(t, err, ErrRefused)
	_, err = m.InspectIntegration(ctx, c, &pb.InspectIntegrationRequest{Id: reserved.Run.Id, Forget: true}, 16384)
	require.ErrorIs(t, err, ErrRefused)
}

func TestIntegrationReplayAfterRestart(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := t.Context()
	root := t.TempDir()
	m := New(root, root, clock)
	c := channel.LocalAgentCaller(userid.MustNew("user"))
	id := "r_" + strings.Repeat("b", 26)
	run := &pb.VerificationRun{Id: id, Command: &pb.ProcessSpec{Argv: []string{"git", "version"}}, ObjectFormat: "sha1", Size: 1, Candidate: strings.Repeat("a", 40), Expires: clock.Now().Add(launchWindow).Unix()}
	first, err := m.VerifyIntegration(ctx, c, &pb.VerifyIntegrationRequest{Action: "prepare", Run: run, Id: id}, 16384)
	require.NoError(t, err)
	// Model a worker restart just after persisting its running state.
	path := filepath.Dir(first.Directory)
	first.State = "running"
	require.NoError(t, save(path, first))
	m.Close()
	clock.Advance(launchWindow + time.Minute).MustWait(ctx)
	restarted := New(root, root, clock)
	defer restarted.Close()
	retry := &pb.VerifyIntegrationRequest{Action: "start", Run: run, Id: id}
	result, err := restarted.VerifyIntegration(ctx, c, retry, 16384)
	require.NoError(t, err)
	require.Equal(t, "interrupted", result.State)
	require.NoFileExists(t, filepath.Join(path, "output"))
}

func TestIntegrationManifestPages(t *testing.T) {
	t.Parallel()
	root := testutil.NewGitRepo(t)
	for i := range 513 {
		require.NoError(t, os.WriteFile(filepath.Join(root, fmt.Sprintf("file-%03d", i)), []byte("hello"), 0600))
	}
	gitTest(t, root, "add", ".")
	gitTest(t, root, "commit", "-m", "many files")
	m := New(t.TempDir(), root, quartz.NewReal())
	defer m.Close()
	c := channel.LocalAgentCaller(userid.MustNew("user"))
	r, err := m.PreviewIntegration(t.Context(), c, &pb.PreviewIntegrationRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{root}}}, 16384)
	require.NoError(t, err)
	var names []string
	pages := 0
	for {
		view, err := m.InspectIntegration(t.Context(), c, &pb.InspectIntegrationRequest{Id: r.Id, Files: true, Offset: int64(len(names))}, 1024)
		require.NoError(t, err)
		require.LessOrEqual(t, proto.Size(view), 1024)
		require.NotEmpty(t, view.Files)
		for _, file := range view.Files {
			require.Equal(t, fmt.Sprintf("file-%03d", len(names)), file.Path)
			require.EqualValues(t, 5, file.Size)
			names = append(names, file.Path)
		}
		pages++
		if view.Eof {
			break
		}
	}
	require.Len(t, names, 513)
	require.Greater(t, pages, 1)
	_, err = m.InspectIntegration(t.Context(), c, &pb.InspectIntegrationRequest{Id: r.Id, Forget: true}, 16384)
	require.NoError(t, err)
	_, err = m.InspectIntegration(t.Context(), c, &pb.InspectIntegrationRequest{Id: r.Id}, 16384)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.FileExists(t, filepath.Join(root, names[0]))
}

func TestIntegrationRejectsShellSpec(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	clock := testutil.NewQuartzMock(t)
	root := testutil.NewGitRepo(t)
	m := New(t.TempDir(), root, clock)
	defer m.Close()
	c := channel.LocalAgentCaller(userid.MustNew("user"))

	snap, err := m.PreviewIntegration(ctx, c, &pb.PreviewIntegrationRequest{
		Inputs: &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{root}},
	}, 65536)
	require.NoError(t, err)
	require.NotEmpty(t, snap.Id)

	shellSpecs := []*pb.ProcessSpec{
		{Argv: []string{"echo hi"}, UseShell: true},
		{Argv: []string{"git"}, Shell: "sh"},
	}
	for i, spec := range shellSpecs {
		_, err := m.VerifyIntegration(ctx, c, &pb.VerifyIntegrationRequest{
			Action: "reserve",
			Run: &pb.VerificationRun{
				Source:           "source",
				Targets:          []string{"source"},
				SnapshotId:       snap.Id,
				SnapshotSelector: snap.Id,
				RequestId:        fmt.Sprintf("reject-shell-%d", i),
				Command:          spec,
			},
		}, 65536)
		require.Error(t, err, "reserve must reject shell spec %+v", spec)

		runID := fmt.Sprintf("r_%026d", i)
		_, err = m.VerifyIntegration(ctx, c, &pb.VerifyIntegrationRequest{
			Action: "prepare",
			Id:     runID,
			Run: &pb.VerificationRun{
				Id:           runID,
				Command:      spec,
				ObjectFormat: "sha1",
				Size:         1,
				Candidate:    strings.Repeat("a", 40),
				Expires:      clock.Now().Add(launchWindow).Unix(),
			},
		}, 65536)
		require.Error(t, err, "prepare must reject shell spec %+v", spec)
	}
}
