package development

import (
	"bytes"
	"fmt"
	"io"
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
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const verificationBudget int64 = 16 << 10

func verificationFixture(t *testing.T) (*Manager, channel.Caller, *pb.PreviewIntegrationResponse) {
	t.Helper()
	root, _, _ := worktrees(t)
	m := New(t.TempDir(), root, quartz.NewReal())
	t.Cleanup(m.Close)
	caller := channel.LocalAgentCaller(userid.MustNew("user"))
	snapshot, err := m.PreviewIntegration(t.Context(), caller, &pb.PreviewIntegrationRequest{
		Inputs: &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{root}},
	}, verificationBudget)
	require.NoError(t, err)
	require.NotEmpty(t, snapshot.Id)
	return m, caller, snapshot
}

func verificationRequest(snapshot *pb.PreviewIntegrationResponse) *pb.VerifyIntegrationRequest {
	return &pb.VerifyIntegrationRequest{Action: "reserve", Run: &pb.VerificationRun{
		Source: "source", Targets: []string{"source"}, SnapshotId: snapshot.Id,
		SnapshotSelector: snapshot.Id, RequestId: "receipt",
		Command: &pb.VerifyCommand{Argv: []string{"git", "version"}},
	}}
}

func isolatedVerificationRun(id string, now time.Time) *pb.VerificationRun {
	return &pb.VerificationRun{
		Id: "r_" + strings.Repeat(id, 26), Candidate: strings.Repeat("a", 40), ObjectFormat: "sha1", Size: 1,
		Expires: now.Add(launchWindow).Unix(), Command: &pb.VerifyCommand{Argv: []string{"git", "version"}},
	}
}

func TestIntegrationRejectsImportedHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo := gitSpace{dir: t.TempDir(), format: "sha1"}
	require.NoError(t, repo.init(ctx))
	read := func(args ...string) string {
		t.Helper()
		data, err := repo.git(ctx, nil, args...)
		require.NoError(t, err)
		return data
	}
	tree := read("write-tree")
	head, err := repo.commit(ctx, tree)
	require.NoError(t, err)
	child, err := repo.commit(ctx, tree, head)
	require.NoError(t, err)
	detachedBlob := filepath.Join(t.TempDir(), "unrelated")
	require.NoError(t, os.WriteFile(detachedBlob, []byte("unrelated"), 0600))
	unrelated := read("hash-object", "-w", detachedBlob)
	for _, tc := range []struct {
		name, candidate, objectList, diagnostic string
	}{
		{"history", child, child + "\n", "parentless commit"},
		{"unreachable", head, head + "\n" + unrelated + "\n", "outside the candidate tree"},
		{"trailing", head, head + "\n", "git index-pack"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pack bytes.Buffer
			require.NoError(t, repo.pipe(t.Context(), strings.NewReader(tc.objectList), &pack, "pack-objects", "--revs", "--stdout"))
			if tc.name == "trailing" {
				pack.WriteString("extra bytes")
			}
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, packName), pack.Bytes(), 0600))
			run := &pb.VerificationRun{ObjectFormat: repo.format, Candidate: tc.candidate, Size: int64(pack.Len())}
			require.ErrorContains(t, materialize(t.Context(), dir, run), tc.diagnostic)
		})
	}
}

func TestIntegrationImmutableRunIdentity(t *testing.T) {
	t.Parallel()
	m := New(t.TempDir(), t.TempDir(), quartz.NewReal())
	t.Cleanup(m.Close)
	caller := channel.LocalAgentCaller(userid.MustNew("user"))
	run := isolatedVerificationRun("a", m.clock.Now())
	call := func(action string, run *pb.VerificationRun) (*pb.VerifyIntegrationResponse, error) {
		return m.VerifyIntegration(t.Context(), caller, &pb.VerifyIntegrationRequest{Action: action, Id: run.Id, Run: run}, verificationBudget)
	}
	_, err := call("prepare", run)
	require.NoError(t, err)
	for _, tc := range []struct {
		name   string
		change func(*pb.VerificationRun)
	}{
		{"size", func(v *pb.VerificationRun) { v.Size++ }},
		{"format", func(v *pb.VerificationRun) { v.ObjectFormat = "sha256" }},
		{"expires", func(v *pb.VerificationRun) { v.Expires++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := proto.CloneOf(run)
			tc.change(changed)
			_, err := call("prepare", changed)
			require.ErrorContains(t, err, "run identity mismatch")
		})
	}
	for _, format := range []string{"", "sha256"} {
		invalid := proto.CloneOf(run)
		invalid.Id = isolatedVerificationRun("b", m.clock.Now()).Id
		invalid.ObjectFormat = format
		_, err = call("prepare", invalid)
		require.ErrorContains(t, err, "object format")
	}
}

func TestIntegrationDurableOwnerDirectory(t *testing.T) {
	t.Parallel()
	m, _, _ := verificationFixture(t)
	marker := filepath.Join(m.root, "development", atomicfile.DirectoryPublicationRecordName)
	data, err := os.ReadFile(marker)
	require.NoError(t, err)
	require.Contains(t, string(data), "phase: committed")
}

func TestIntegrationDurableSourceReplay(t *testing.T) {
	t.Parallel()
	for _, direct := range []bool{false, true} {
		t.Run(fmt.Sprintf("direct=%v", direct), func(t *testing.T) {
			m, caller, snapshot := verificationFixture(t)
			req := verificationRequest(snapshot)
			if direct {
				req.Run.SnapshotSelector = ""
				req.Run.CaptureInputs = snapshot.Inputs
			}
			first, err := m.VerifyIntegration(t.Context(), caller, req, verificationBudget)
			require.NoError(t, err)
			owner, err := m.storage(caller)
			require.NoError(t, err)
			require.NoError(t, os.RemoveAll(filepath.Join(owner, snapshot.Id)))
			m.Close()
			restarted := New(m.root, m.home, quartz.NewReal())
			t.Cleanup(restarted.Close)

			lookup := proto.CloneOf(req)
			lookup.Action = "lookup"
			lookup.Run.SnapshotId = ""
			lookup.Run.Targets = nil
			got, err := restarted.VerifyIntegration(t.Context(), caller, lookup, verificationBudget)
			require.NoError(t, err)
			require.Equal(t, "existing", got.State)
			require.True(t, proto.Equal(first.Run, got.Run))

			retry := proto.CloneOf(req)
			if direct {
				retry.Run.SnapshotId = "s_" + strings.Repeat("x", 26)
			}
			got, err = restarted.VerifyIntegration(t.Context(), caller, retry, verificationBudget)
			require.NoError(t, err)
			require.True(t, proto.Equal(first.Run, got.Run))

			if !direct {
				changedSnapshot := proto.CloneOf(retry)
				changedSnapshot.Run.SnapshotId = "s_" + strings.Repeat("x", 26)
				_, err := restarted.VerifyIntegration(t.Context(), caller, changedSnapshot, verificationBudget)
				require.ErrorIs(t, err, ErrRefused)
			}
			retry.Run.Targets = []string{"different"}
			retry.AllowTransfer = true
			_, err = restarted.VerifyIntegration(t.Context(), caller, retry, verificationBudget)
			require.ErrorIs(t, err, ErrRefused)

			lookup.Run.Command.Argv = []string{"git", "status"}
			_, err = restarted.VerifyIntegration(t.Context(), caller, lookup, verificationBudget)
			require.ErrorIs(t, err, ErrRefused)
			lookup.Run.RequestId = "missing"
			got, err = restarted.VerifyIntegration(t.Context(), caller, lookup, verificationBudget)
			require.NoError(t, err)
			require.Equal(t, "missing", got.State)
		})
	}
}

func TestIntegrationMonotonicObservation(t *testing.T) {
	t.Parallel()
	m, caller, snapshot := verificationFixture(t)
	res, err := m.VerifyIntegration(t.Context(), caller, verificationRequest(snapshot), verificationBudget)
	require.NoError(t, err)
	req := &pb.VerifyIntegrationRequest{Action: "record", Id: res.Run.Id, Target: "source"}
	record := func(observation *pb.TargetResult) *pb.TargetResult {
		t.Helper()
		req.Observation = observation
		reply, err := m.VerifyIntegration(t.Context(), caller, req, verificationBudget)
		require.NoError(t, err)
		return reply.Run.Dispatch["source"]
	}
	running := &pb.TargetResult{State: "running", Cleanup: "pending", Directory: t.TempDir()}
	require.True(t, proto.Equal(running, record(running)))
	require.True(t, proto.Equal(running, record(&pb.TargetResult{State: "ready", Cleanup: "pending"})))
	interrupted := &pb.TargetResult{State: "interrupted", Cleanup: "complete", Directory: running.Directory}
	require.True(t, proto.Equal(interrupted, record(interrupted)))
	require.True(t, proto.Equal(interrupted, record(running)))
	require.True(t, proto.Equal(interrupted, record(&pb.TargetResult{State: "interrupted", Cleanup: "pending"})))
}

func TestIntegrationReconnectCleanup(t *testing.T) {
	t.Parallel()
	m := New(t.TempDir(), t.TempDir(), quartz.NewReal())
	t.Cleanup(m.Close)
	caller := channel.LocalAgentCaller(userid.MustNew("user"))
	run := isolatedVerificationRun("a", m.clock.Now())
	req := &pb.VerifyIntegrationRequest{Action: "prepare", Id: run.Id, Run: run, Offset: -1}
	res, err := m.VerifyIntegration(t.Context(), caller, req, verificationBudget)
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(res.Directory, 0700))
	path := filepath.Dir(res.Directory)
	require.NoError(t, os.WriteFile(filepath.Join(path, packName), []byte("candidate"), 0600))
	res.State = "running"
	require.NoError(t, save(path, res))
	req.Action = "status"
	got, err := m.VerifyIntegration(t.Context(), caller, req, verificationBudget)
	require.NoError(t, err)
	require.Equal(t, "interrupted", got.State)
	require.Equal(t, "unconfirmed", got.Cleanup)
	require.NoDirExists(t, res.Directory)
	require.NoFileExists(t, filepath.Join(path, packName))
	req.Action = "forget"
	_, err = m.VerifyIntegration(t.Context(), caller, req, verificationBudget)
	require.ErrorIs(t, err, ErrRefused)
}

func TestIntegrationVerificationBudget(t *testing.T) {
	t.Parallel()
	m, caller, snapshot := verificationFixture(t)
	t.Run("reserve", func(t *testing.T) {
		req := verificationRequest(snapshot)
		// The request fits. The candidate fields and initial dispatch map make
		// the accepted receipt too large.
		req.Run.Command.Argv = append(req.Run.Command.Argv, strings.Repeat("x", int(verificationBudget)-verificationEnvelopeBytes-proto.Size(req)-16))
		require.LessOrEqual(t, int64(proto.Size(req))+verificationEnvelopeBytes, verificationBudget)
		_, err := m.VerifyIntegration(t.Context(), caller, req, verificationBudget)
		require.ErrorContains(t, err, "budget")
		owner, err := m.storage(caller)
		require.NoError(t, err)
		entries, err := os.ReadDir(owner)
		require.NoError(t, err)
		for _, entry := range entries {
			require.False(t, runID.MatchString(entry.Name()))
		}
	})
	t.Run("prepare", func(t *testing.T) {
		run := isolatedVerificationRun("a", m.clock.Now())
		req := &pb.VerifyIntegrationRequest{Action: "prepare", Id: run.Id, Run: run}
		run.Command.Argv = append(run.Command.Argv, strings.Repeat("x", int(verificationBudget)-verificationEnvelopeBytes-proto.Size(req)-16))
		require.LessOrEqual(t, int64(proto.Size(req))+verificationEnvelopeBytes, verificationBudget)
		_, err := m.VerifyIntegration(t.Context(), caller, req, verificationBudget)
		require.ErrorContains(t, err, "budget")
		owner, err := m.storage(caller)
		require.NoError(t, err)
		require.NoDirExists(t, filepath.Join(owner, "job_"+run.Id))
	})
	t.Run("record", func(t *testing.T) {
		req := verificationRequest(snapshot)
		req.Run.RequestId = "record"
		req.Run.Command.Argv = append(req.Run.Command.Argv, strings.Repeat("x", 10<<10))
		res, err := m.VerifyIntegration(t.Context(), caller, req, verificationBudget)
		require.NoError(t, err)
		exitCode := int32(-1)
		detail := strings.Repeat("é", 4<<10)
		_, err = m.VerifyIntegration(t.Context(), caller, &pb.VerifyIntegrationRequest{Action: "record", Id: res.Run.Id, Target: "source",
			Observation: &pb.TargetResult{State: "failed", ExitCode: &exitCode, Cleanup: "complete", Detail: detail},
		}, verificationBudget)
		require.NoError(t, err)
		receipt, err := m.InspectIntegration(t.Context(), caller, &pb.InspectIntegrationRequest{Id: res.Run.Id}, verificationBudget)
		require.NoError(t, err)
		row := receipt.Run.Dispatch["source"]
		require.Equal(t, "failed", row.State)
		require.Equal(t, &exitCode, row.ExitCode)
		require.Equal(t, "complete", row.Cleanup)
		require.NotEmpty(t, row.Detail)
		require.Less(t, len(row.Detail), len(detail))
		require.True(t, strings.HasPrefix(detail, row.Detail))
		larger, err := m.InspectIntegration(t.Context(), caller, &pb.InspectIntegrationRequest{Id: res.Run.Id}, verificationBudget*4)
		require.NoError(t, err)
		require.Len(t, larger.Run.Dispatch["source"].Detail, len(detail))
	})
	t.Run("logs", func(t *testing.T) {
		run := isolatedVerificationRun("b", m.clock.Now())
		run.Command.Argv = append(run.Command.Argv, strings.Repeat("x", 10<<10))
		res, err := m.VerifyIntegration(t.Context(), caller, &pb.VerifyIntegrationRequest{Action: "prepare", Id: run.Id, Run: run}, verificationBudget)
		require.NoError(t, err)
		data := bytes.Repeat([]byte{0, 255}, 10<<10)
		require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(res.Directory), "output"), data, 0600))
		var read []byte
		for {
			got, err := m.VerifyIntegration(t.Context(), caller, &pb.VerifyIntegrationRequest{Action: "status", Id: run.Id, Offset: int64(len(read))}, verificationBudget)
			require.NoError(t, err)
			require.LessOrEqual(t, int64(proto.Size(got)), verificationBudget)
			read = append(read, got.Logs...)
			if got.Eof {
				break
			}
			require.NotEmpty(t, got.Logs)
		}
		require.Equal(t, data, read)
	})
}

func TestIntegrationResumesInterruptedMaterialization(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	source := gitSpace{dir: t.TempDir(), format: "sha1"}
	require.NoError(t, source.init(ctx))
	tree, err := source.git(ctx, nil, "write-tree")
	require.NoError(t, err)
	candidate, err := source.commit(ctx, tree)
	require.NoError(t, err)
	var pack bytes.Buffer
	require.NoError(t, source.pipe(ctx, strings.NewReader(candidate+"\n"), &pack, "pack-objects", "--revs", "--stdout"))
	job := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(job, packName), pack.Bytes(), 0600))

	// A Worker can stop during ready after creating the checkout but before
	// persisting the new state. A retry must import into a fresh Git repository.
	stale := gitSpace{dir: filepath.Join(job, "checkout"), format: source.format}
	require.NoError(t, stale.init(ctx))
	tree, err = stale.git(ctx, nil, "write-tree")
	require.NoError(t, err)
	head, err := stale.git(ctx, nil, "commit-tree", tree, "-m", "previous import")
	require.NoError(t, err)
	_, err = stale.git(ctx, nil, "update-ref", "refs/heads/previous", head)
	require.NoError(t, err)

	require.NoError(t, materialize(ctx, job, &pb.VerificationRun{ObjectFormat: source.format, Candidate: candidate, Size: int64(pack.Len())}))
	commits, err := stale.git(ctx, nil, "rev-list", "--all")
	require.NoError(t, err)
	require.Equal(t, candidate, commits)
}

func TestIntegrationIDCompletion(t *testing.T) {
	t.Parallel()
	m, c, s := verificationFixture(t)
	r, err := m.VerifyIntegration(t.Context(), c, verificationRequest(s), verificationBudget)
	require.NoError(t, err)
	for _, id := range []string{s.Id, r.Run.Id} {
		res, err := m.InspectIntegration(t.Context(), c, &pb.InspectIntegrationRequest{CompleteId: true, Id: id[:3]}, verificationBudget)
		require.NoError(t, err)
		require.Equal(t, []string{id}, res.MatchingIds)
		other := channel.LocalAgentCaller(userid.MustNew("another"))
		res, err = m.InspectIntegration(t.Context(), other, &pb.InspectIntegrationRequest{CompleteId: true, Id: id[:2]}, verificationBudget)
		require.NoError(t, err)
		require.Empty(t, res.MatchingIds)
	}
}

func TestIntegrationAggregateTargetObservations(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	source, caller, snapshot := verificationFixture(t)
	pack, err := source.InspectIntegration(ctx, caller, &pb.InspectIntegrationRequest{Id: snapshot.Id, ExportPack: true}, verificationBudget)
	require.NoError(t, err)
	require.True(t, pack.Eof)
	req := verificationRequest(snapshot)
	req.AllowTransfer = true
	req.Run.Targets = []string{"first", "second", "third"}
	req.Run.Command.Argv = []string{filepath.Join(t.TempDir(), strings.Repeat("missing", 715))}
	reserved, err := source.VerifyIntegration(ctx, caller, req, verificationBudget)
	require.NoError(t, err)
	run := reserved.Run
	for _, worker := range run.Targets {
		target := New(t.TempDir(), snapshot.Inputs.Dir, quartz.NewReal())
		t.Cleanup(target.Close)
		call := func(action string, chunk []byte) *pb.VerifyIntegrationResponse {
			t.Helper()
			reply, err := target.VerifyIntegration(ctx, caller, &pb.VerifyIntegrationRequest{
				Action: action, Id: run.Id, Run: run, AllowTransfer: true, Chunk: chunk, Offset: -1,
			}, verificationBudget)
			require.NoError(t, err)
			return reply
		}
		call("prepare", nil)
		_, err := target.VerifyIntegration(ctx, caller, &pb.VerifyIntegrationRequest{
			Action: "append", Id: run.Id, Run: run, AllowTransfer: true, Chunk: pack.Chunk,
		}, verificationBudget)
		require.NoError(t, err)
		call("ready", nil)
		failed := call("start", nil)
		require.Equal(t, "failed", failed.State, failed.Detail)
		require.Equal(t, "complete", failed.Cleanup)
		require.Greater(t, len(failed.Detail), 5000)
		_, err = source.VerifyIntegration(ctx, caller, &pb.VerifyIntegrationRequest{
			Action: "record", Id: run.Id, Target: worker,
			Observation: &pb.TargetResult{State: failed.State, ExitCode: failed.ExitCode, Cleanup: failed.Cleanup,
				Detail: failed.Detail, Directory: failed.Directory, Platform: failed.Platform},
		}, verificationBudget)
		require.NoError(t, err, "record observation for %s", worker)
		target.Close()
	}
	source.Close()
	restarted := New(source.root, source.home, quartz.NewReal())
	t.Cleanup(restarted.Close)
	saved, err := restarted.InspectIntegration(ctx, caller, &pb.InspectIntegrationRequest{Id: run.Id}, verificationBudget)
	require.NoError(t, err)
	for _, worker := range run.Targets {
		row := saved.Run.Dispatch[worker]
		require.Equal(t, "failed", row.State)
		require.Equal(t, "complete", row.Cleanup)
		require.NotEmpty(t, row.Detail)
		require.NotEmpty(t, row.Platform)
		require.NotEmpty(t, row.Directory)
	}
}

func TestIntegrationForgottenTargetRefusesReplay(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	root := t.TempDir()
	target := New(root, root, clock)
	t.Cleanup(target.Close)
	caller := channel.LocalAgentCaller(userid.MustNew("user"))
	run := isolatedVerificationRun("a", clock.Now())
	action := func(m *Manager, op string, r *pb.VerificationRun) (*pb.VerifyIntegrationResponse, error) {
		return m.VerifyIntegration(t.Context(), caller, &pb.VerifyIntegrationRequest{
			Action: op, Id: run.Id, Run: r, Offset: -1,
		}, verificationBudget)
	}
	cancelled, err := action(target, "cancel", run)
	require.NoError(t, err)
	require.Equal(t, "cancelled", cancelled.State)
	jobDir := filepath.Dir(cancelled.Directory)
	log := filepath.Join(jobDir, "output")
	require.NoError(t, os.WriteFile(log, []byte("private output"), 0600))
	_, err = action(target, "forget", nil)
	require.NoError(t, err)
	require.NoFileExists(t, log)
	target.Close()
	restarted := New(root, root, clock)
	t.Cleanup(restarted.Close)
	_, err = action(restarted, "status", nil)
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = action(restarted, "prepare", run)
	require.ErrorIs(t, err, ErrRefused)
	_, err = action(restarted, "start", run)
	require.ErrorIs(t, err, ErrRefused)
	clock.Advance(launchWindow).MustWait(t.Context())
	require.NoDirExists(t, jobDir)
	_, err = action(restarted, "prepare", run)
	require.ErrorContains(t, err, "expired")
}

func TestIntegrationReadyCrashRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	source, caller, snapshot := verificationFixture(t)
	pack, err := source.InspectIntegration(ctx, caller, &pb.InspectIntegrationRequest{Id: snapshot.Id, ExportPack: true}, verificationBudget)
	require.NoError(t, err)
	require.True(t, pack.Eof)
	for _, mode := range []string{"checkout", "incomplete-pack", "empty-output", "sealed-before-ready"} {
		t.Run(mode, func(t *testing.T) {
			target := New(t.TempDir(), snapshot.Inputs.Dir, quartz.NewReal())
			t.Cleanup(target.Close)
			req := verificationRequest(snapshot)
			req.Run.RequestId = mode
			req.Run.Command.Argv = []string{"git", "diff", "--exit-code", "HEAD", "--"}
			reserved, err := source.VerifyIntegration(ctx, caller, req, verificationBudget)
			require.NoError(t, err)
			run := reserved.Run
			call := func(m *Manager, action string, chunk []byte) (*pb.VerifyIntegrationResponse, error) {
				t.Helper()
				return m.VerifyIntegration(ctx, caller, &pb.VerifyIntegrationRequest{
					Action: action, Id: run.Id, Run: run, Chunk: chunk,
				}, verificationBudget)
			}
			prepared, err := call(target, "prepare", nil)
			require.NoError(t, err)
			jobDir := filepath.Dir(prepared.Directory)
			_, err = call(target, "append", pack.Chunk)
			require.NoError(t, err)
			if mode == "sealed-before-ready" {
				require.NoError(t, sealIncomingPack(jobDir))
			} else {
				_, err = call(target, "ready", nil)
				require.NoError(t, err)
			}
			require.NoFileExists(t, filepath.Join(jobDir, incomingPackName))
			require.FileExists(t, filepath.Join(jobDir, packName))
			target.Close()
			switch mode {
			case "checkout":
				require.NoError(t, os.Remove(filepath.Join(prepared.Directory, "shared")))
			case "incomplete-pack":
				require.NoError(t, os.Truncate(filepath.Join(jobDir, packName), 1))
			case "empty-output":
				require.NoError(t, os.WriteFile(filepath.Join(jobDir, "output"), nil, 0600))
			}
			restarted := New(target.root, target.home, quartz.NewReal())
			t.Cleanup(restarted.Close)
			if mode == "sealed-before-ready" {
				_, err := call(restarted, "append", []byte("different"))
				require.ErrorIs(t, err, ErrRefused)
				ready, err := call(restarted, "ready", nil)
				require.NoError(t, err)
				require.Equal(t, "ready", ready.State)
			}
			reply, err := call(restarted, "start", nil)
			if mode == "incomplete-pack" {
				require.ErrorIs(t, err, io.ErrUnexpectedEOF)
				require.NoFileExists(t, filepath.Join(jobDir, "output"))
				reply, err = call(restarted, "status", nil)
				require.NoError(t, err)
				require.Equal(t, "failed", reply.State)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "running", reply.State)
			restarted.jobs.Wait()
			reply, err = call(restarted, "status", nil)
			require.NoError(t, err)
			require.Equal(t, "passed", reply.State, string(reply.Logs))
		})
	}
}

func TestIntegrationSweepAbandonedStaging(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	root := t.TempDir()
	m := New(root, root, clock)
	t.Cleanup(m.Close)
	caller := channel.LocalAgentCaller(userid.MustNew("user"))
	dir, err := m.storage(caller)
	require.NoError(t, err)
	var abandoned []string
	for _, prefix := range []string{capturePrefix, sealingPrefix, publishingPrefix} {
		staging, err := os.MkdirTemp(dir, prefix)
		require.NoError(t, err)
		private := packName
		if prefix == publishingPrefix {
			private = metadata
		}
		require.NoError(t, os.WriteFile(filepath.Join(staging, private), []byte("private contents"), 0600))
		abandoned = append(abandoned, staging)
	}
	m.Close()
	restarted := New(root, root, clock)
	t.Cleanup(restarted.Close)
	var active []string
	for _, prefix := range []string{capturePrefix, sealingPrefix} {
		staging, remove, err := restarted.previewStaging(dir, prefix)
		require.NoError(t, err)
		defer remove()
		private := filepath.Join(staging, packName)
		require.NoError(t, os.WriteFile(private, []byte("active contents"), 0600))
		active = append(active, private)
	}
	clock.Advance(15 * time.Minute).MustWait(t.Context())
	for _, staging := range abandoned {
		require.NoDirExists(t, staging)
	}
	for _, private := range active {
		require.FileExists(t, private)
	}
}

func TestIntegrationRefusesEmulatedSymlinks(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo := gitSpace{dir: t.TempDir(), format: "sha1"}
	require.NoError(t, repo.init(ctx))
	gitTest(t, repo.dir, "config", "core.symlinks", "false")
	blob, err := repo.git(ctx, strings.NewReader("a-target"), "hash-object", "-w", "--stdin")
	require.NoError(t, err)
	gitTest(t, repo.dir, "update-index", "--add", "--cacheinfo", "120000,"+blob+",link")
	tree, err := repo.git(ctx, nil, "write-tree")
	require.NoError(t, err)
	candidate, err := repo.commit(ctx, tree)
	require.NoError(t, err)
	files, err := repo.candidateFiles(ctx, candidate)
	require.NoError(t, err)
	require.ErrorContains(t, repo.checkoutCandidate(ctx, candidate, files), "cannot represent candidate file type")
}

func TestIntegrationFinalReceipt(t *testing.T) {
	t.Parallel()
	m, c, _ := verificationFixture(t)
	dir, err := m.storage(c)
	require.NoError(t, err)
	run := isolatedVerificationRun("r", m.clock.Now())
	path := filepath.Join(dir, "job_"+run.Id)
	checkout := filepath.Join(path, "checkout")
	require.NoError(t, os.MkdirAll(checkout, 0700))
	job := &pb.VerifyIntegrationResponse{Run: run, State: "ready", Directory: checkout, Cleanup: "pending"}
	m.records.Lock()
	_, err = m.launch(path, job, verificationBudget)
	if err != nil {
		m.records.Unlock()
		t.Fatal(err)
	}
	// Block atomic replacement before the child can publish its verdict.
	record := filepath.Join(path, metadata)
	err = os.Rename(record, record+".running")
	if err == nil {
		err = os.Mkdir(record, 0700)
	}
	m.records.Unlock()
	require.NoError(t, err)
	m.jobs.Wait()
	require.DirExists(t, checkout)
	require.NoError(t, os.Remove(record))
	require.NoError(t, os.Rename(record+".running", record))
	got, err := m.VerifyIntegration(t.Context(), c, &pb.VerifyIntegrationRequest{Action: "status", Id: run.Id, Offset: -1}, verificationBudget)
	require.NoError(t, err)
	require.Equal(t, "passed", got.State)
	require.Equal(t, "complete", got.Cleanup)
	require.NoDirExists(t, checkout)
	var saved pb.VerifyIntegrationResponse
	require.NoError(t, load(path, &saved))
	require.Equal(t, "passed", saved.State)
}

func TestIntegrationPolicyFreshness(t *testing.T) {
	t.Parallel()
	m, c, s := verificationFixture(t)
	for _, change := range []string{"config", "attributes"} {
		t.Run(change, func(t *testing.T) {
			if change == "config" {
				gitTest(t, m.home, "config", "merge.renames", "false")
				defer gitTest(t, m.home, "config", "--unset", "merge.renames")
			} else {
				require.NoError(t, os.WriteFile(filepath.Join(m.home, ".git", "info", "attributes"), []byte("shared merge=binary\n"), 0600))
			}
			require.Equal(t, "stale", freshness(t.Context(), s))
			req := verificationRequest(s)
			req.Run.RequireCurrent = true
			_, err := m.VerifyIntegration(t.Context(), c, req, verificationBudget)
			require.ErrorIs(t, err, ErrRefused)
		})
	}
}
func TestWorktreeLinkedBase(t *testing.T) {
	t.Parallel()
	_, a, _ := worktrees(t)
	m := New(t.TempDir(), a, quartz.NewReal())
	defer m.Close()
	gitTest(t, a, "commit", "--allow-empty", "-m", "linked")
	r := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: a, Base: "HEAD", Selectors: []string{a}}}
	res, err := m.CompareWorktrees(t.Context(), channel.Caller{}, r, verificationBudget)
	require.NoError(t, err)
	require.Equal(t, strings.TrimSpace(gitTest(t, a, "rev-parse", "HEAD")), res.Base)
	r.PinnedBase = res.Base
	gitTest(t, a, "commit", "--allow-empty", "-m", "move")
	res, err = m.CompareWorktrees(t.Context(), channel.Caller{}, r, verificationBudget)
	require.NoError(t, err)
	require.Equal(t, r.PinnedBase, res.Base)
	require.NotEqual(t, res.Base, res.ObservedBase)
}

func TestIntegrationMissingLog(t *testing.T) {
	t.Parallel()
	m, c, _ := verificationFixture(t)
	dir, err := m.storage(c)
	require.NoError(t, err)
	run := isolatedVerificationRun("g", m.clock.Now())
	require.NoError(t, saveNew(filepath.Join(dir, "job_"+run.Id), &pb.VerifyIntegrationResponse{Run: run, State: "passed", Cleanup: "complete"}))
	got, err := m.VerifyIntegration(t.Context(), c, &pb.VerifyIntegrationRequest{Action: "status", Id: run.Id}, verificationBudget)
	require.NoError(t, err)
	require.True(t, got.LogsUnavailable)
	require.Equal(t, "passed", got.State)
}

func TestIntegrationCommitExclusions(t *testing.T) {
	t.Parallel()
	m, c, s := verificationFixture(t)
	s.Inputs.Committed = true
	require.NoError(t, os.WriteFile(filepath.Join(m.home, "shared"), []byte("excluded"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(m.home, "ignored-by-selection"), nil, 0600))
	snap, err := m.PreviewIntegration(t.Context(), c, &pb.PreviewIntegrationRequest{Inputs: s.Inputs}, verificationBudget)
	require.NoError(t, err)
	require.NotEmpty(t, snap.Id)
	require.Contains(t, snap.Checkouts[0].Unstaged, "shared")
	require.Contains(t, snap.Checkouts[0].Untracked, "ignored-by-selection")
}

func TestIntegrationExpiredVisibility(t *testing.T) {
	t.Parallel()
	m, c, s := verificationFixture(t)
	dir, err := m.storage(c)
	require.NoError(t, err)
	s.Expires = m.clock.Now().Unix() - 1
	require.NoError(t, save(filepath.Join(dir, s.Id), s))
	res, err := m.InspectIntegration(t.Context(), c, &pb.InspectIntegrationRequest{Id: "s_", CompleteId: true}, verificationBudget)
	require.NoError(t, err)
	require.Empty(t, res.MatchingIds)
}
func TestIntegrationSweepDetail(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	m := New(t.TempDir(), t.TempDir(), clock)
	defer m.Close()
	c := channel.LocalAgentCaller(userid.MustNew("test"))
	run := isolatedVerificationRun("h", clock.Now())
	res, err := m.VerifyIntegration(t.Context(), c, &pb.VerifyIntegrationRequest{Action: "prepare", Id: run.Id, Run: run}, verificationBudget)
	require.NoError(t, err)
	budget := int64(proto.Size(res) + verificationEnvelopeBytes + 24)
	require.NoError(t, checkJobBudget(res, budget))
	res.State = "running"
	res.ChunkLimit = 0
	require.NoError(t, save(filepath.Dir(res.Directory), res))
	clock.Advance(launchWindow).MustWait(t.Context())
	got, err := m.VerifyIntegration(t.Context(), c, &pb.VerifyIntegrationRequest{Action: "status", Offset: -1, Id: run.Id}, budget)
	require.NoError(t, err)
	require.Equal(t, "interrupted", got.State)
	require.Equal(t, "unconfirmed", got.Cleanup)
}

func TestIntegrationReservationIdentity(t *testing.T) {
	t.Parallel()
	m, c, a := verificationFixture(t)
	b, err := m.PreviewIntegration(t.Context(), c, &pb.PreviewIntegrationRequest{Inputs: a.Inputs}, verificationBudget)
	require.NoError(t, err)
	for _, mode := range []string{"mismatched", "omitted", "both"} {
		t.Run(mode, func(t *testing.T) {
			req := verificationRequest(a)
			switch mode {
			case "mismatched":
				req.Run.SnapshotId = b.Id
			case "omitted":
				req.Run.SnapshotSelector = ""
			case "both":
				req.Run.CaptureInputs = a.Inputs
			}
			_, err := m.VerifyIntegration(t.Context(), c, req, verificationBudget)
			require.ErrorIs(t, err, ErrRefused)
		})
	}
	req := verificationRequest(a)
	req.Run.SnapshotSelector = a.Id[:12]
	got, err := m.VerifyIntegration(t.Context(), c, req, verificationBudget)
	require.NoError(t, err)
	require.Equal(t, a.Id, got.Run.SnapshotId)
}
func TestIntegrationCancelExpired(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	m := New(t.TempDir(), t.TempDir(), clock)
	defer m.Close()
	c := channel.LocalAgentCaller(userid.MustNew("u"))
	run := isolatedVerificationRun("m", clock.Now())
	clock.Advance(launchWindow).MustWait(t.Context())
	req := &pb.VerifyIntegrationRequest{Action: "cancel", Id: run.Id, Run: run}
	got, err := m.VerifyIntegration(t.Context(), c, req, verificationBudget)
	require.NoError(t, err)
	require.Equal(t, "cancelled", got.State)
	require.Equal(t, "complete", got.Cleanup)
	req.Action = "prepare"
	_, err = m.VerifyIntegration(t.Context(), c, req, verificationBudget)
	require.Error(t, err)
}
func TestIntegrationSmallerStatus(t *testing.T) {
	t.Parallel()
	m, c, _ := verificationFixture(t)
	run := isolatedVerificationRun("m", m.clock.Now())
	run.Command.Argv = append(run.Command.Argv, strings.Repeat("x", 20000))
	req := &pb.VerifyIntegrationRequest{Action: "prepare", Id: run.Id, Run: run}
	job, err := m.VerifyIntegration(t.Context(), c, req, verificationBudget*4)
	require.NoError(t, err)
	dir := filepath.Dir(job.Directory)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "output"), []byte("test"), 0600))
	got, err := m.VerifyIntegration(t.Context(), c, &pb.VerifyIntegrationRequest{Action: "status", Id: run.Id}, verificationBudget)
	require.NoError(t, err)
	require.Nil(t, got.Run)
	require.Equal(t, "test", string(got.Logs))
	var disk pb.VerifyIntegrationResponse
	require.NoError(t, load(dir, &disk))
	require.True(t, proto.Equal(run, disk.Run))
}
func TestIntegrationForgetUnconfirmed(t *testing.T) {
	t.Parallel()
	m, c, s := verificationFixture(t)
	reply, err := m.VerifyIntegration(t.Context(), c, verificationRequest(s), verificationBudget)
	require.NoError(t, err)
	run := reply.Run
	dir, err := m.storage(c)
	require.NoError(t, err)
	req := &pb.VerifyIntegrationRequest{Action: "record", Id: run.Id, Target: "source", Observation: &pb.TargetResult{State: "failed", Cleanup: "unconfirmed"}}
	_, err = m.VerifyIntegration(t.Context(), c, req, verificationBudget)
	require.NoError(t, err)
	require.NoError(t, saveNew(filepath.Join(dir, "job_"+run.Id), &pb.VerifyIntegrationResponse{Run: run, State: "failed", Cleanup: "unconfirmed"}))
	t.Run("target", func(t *testing.T) {
		_, err := m.VerifyIntegration(t.Context(), c, &pb.VerifyIntegrationRequest{Action: "forget", Id: run.Id}, verificationBudget)
		require.ErrorIs(t, err, ErrRefused)
	})
	t.Run("source", func(t *testing.T) {
		_, err := m.InspectIntegration(t.Context(), c, &pb.InspectIntegrationRequest{Id: run.Id, Forget: true}, verificationBudget)
		require.ErrorIs(t, err, ErrRefused)
	})
}
