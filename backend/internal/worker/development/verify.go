package development

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/transfer"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/procutil"
	"google.golang.org/protobuf/proto"
)

var runID = regexp.MustCompile(`^r_[a-zA-Z0-9]{26}$`)
var commitID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

func sameLaunch(a, b *pb.VerificationRun) bool {
	return a != nil && b != nil && a.SnapshotId == b.SnapshotId && a.Source == b.Source && a.RequestId == b.RequestId && a.RequireCurrent == b.RequireCurrent && slices.Equal(a.Targets, b.Targets) && proto.Equal(a.Command, b.Command)
}

func (m *Manager) reserve(ctx context.Context, dir string, req *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, error) {
	run := proto.CloneOf(req.Run)
	if run == nil || run.RequestId == "" || len(run.RequestId) > 512 || len(run.Targets) == 0 || run.Source == "" || run.Command == nil {
		return nil, errors.New("incomplete verification request")
	}
	if _, err := command(ctx, run.Command, dir); err != nil {
		return nil, err
	}
	path, err := resolveRecord(dir, run.SnapshotId)
	if err != nil {
		return nil, err
	}
	if filepath.Base(path)[:2] != "s_" {
		return nil, errors.New("expected a snapshot ID")
	}
	run.SnapshotId = filepath.Base(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !runID.MatchString(entry.Name()) {
			continue
		}
		old := &pb.VerificationRun{}
		if err = load(filepath.Join(dir, entry.Name()), old); err != nil {
			return nil, err
		}
		if old.RequestId != run.RequestId {
			continue
		}
		if !sameLaunch(old, run) {
			return nil, fmt.Errorf("%w: request ID has different inputs", ErrRefused)
		}
		return &pb.VerifyIntegrationResponse{Run: old, State: "existing"}, nil
	}
	var snapshot pb.PreviewIntegrationResponse
	if err = load(path, &snapshot); err != nil {
		return nil, err
	}
	if snapshot.Expires <= m.clock.Now().Unix() {
		return nil, errors.New("snapshot expired")
	}
	if run.RequireCurrent && freshness(ctx, &snapshot) != "current" {
		return nil, fmt.Errorf("%w: snapshot is no longer current", ErrRefused)
	}
	run.Id = "r_" + rand.Text()
	run.Candidate = snapshot.Candidate
	run.ObjectFormat = snapshot.ObjectFormat
	run.Size = snapshot.Size
	run.Expires = m.clock.Now().Add(launchWindow).Unix()
	run.Dispatch = map[string]*pb.TargetResult{}
	for _, target := range run.Targets {
		if target == "" || run.Dispatch[target] != nil {
			return nil, errors.New("empty or duplicate target")
		}
		if target != run.Source && !req.AllowTransfer {
			return nil, fmt.Errorf("%w: remote verification requires --allow-transfer", ErrRefused)
		}
		run.Dispatch[target] = &pb.TargetResult{State: "pending"}
	}
	path = filepath.Join(dir, run.Id)
	if err = os.Mkdir(path, 0700); err != nil {
		return nil, err
	}
	if err = save(path, run); err != nil {
		_ = os.RemoveAll(path)
		return nil, err
	}
	return &pb.VerifyIntegrationResponse{Run: run, State: "reserved"}, nil
}

func recordObservation(dir string, req *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, error) {
	run := &pb.VerificationRun{}
	if err := load(dir, run); err != nil {
		return nil, err
	}
	old, next := run.Dispatch[req.Target], req.Observation
	if old == nil || next == nil {
		return nil, errors.New("missing target or observation")
	}
	if !finished(old.State) || old.State == next.State && old.Cleanup != "complete" && next.Cleanup == "complete" {
		run.Dispatch[req.Target] = next
		if err := save(dir, run); err != nil {
			return nil, err
		}
	}
	return &pb.VerifyIntegrationResponse{Run: run}, nil
}

func (m *Manager) VerifyIntegration(ctx context.Context, c channel.Caller, r *pb.VerifyIntegrationRequest, budget int64) (*pb.VerifyIntegrationResponse, error) {
	if chunkLimit(budget) == 0 || len(r.Chunk) > int(chunkLimit(budget)) {
		return nil, errors.New("invalid message size")
	}
	dir, err := m.storage(c)
	if err != nil {
		return nil, err
	}
	m.records.Lock()
	defer m.records.Unlock()
	if m.ctx.Err() != nil {
		return nil, context.Canceled
	}
	switch r.Action {
	case "preflight":
		return &pb.VerifyIntegrationResponse{ChunkLimit: chunkLimit(budget), Platform: runtime.GOOS + "/" + runtime.GOARCH}, nil
	case "reserve":
		return m.reserve(ctx, dir, r)
	}
	if !runID.MatchString(r.Id) {
		return nil, errors.New("expected a full run ID")
	}
	if r.Action == "record" {
		return recordObservation(filepath.Join(dir, r.Id), r)
	}
	path := filepath.Join(dir, "job_"+r.Id)
	job := &pb.VerifyIntegrationResponse{}
	err = load(path, job)
	if errors.Is(err, fs.ErrNotExist) && (r.Action == "prepare" || r.Action == "cancel") {
		run := r.Run
		if run == nil || r.Id != run.Id || !commitID.MatchString(run.Candidate) || run.Size <= 0 || run.Size > transfer.MaxBytes || len(run.GetCommand().GetArgv()) == 0 || run.Command.Dir != "" || run.Command.Stdin {
			return nil, errors.New("invalid candidate or launch parameters")
		}
		if _, err = command(ctx, run.Command, path); err != nil {
			return nil, err
		}
		if run.Expires > m.clock.Now().Add(launchWindow+skew).Unix() || run.Expires <= m.clock.Now().Unix() {
			return nil, errors.New("launch deadline expired or Worker clocks differ")
		}
		if err = os.Mkdir(path, 0700); err != nil {
			return nil, err
		}
		job = &pb.VerifyIntegrationResponse{Run: proto.CloneOf(run), State: "preparing", Platform: runtime.GOOS + "/" + runtime.GOARCH, Cleanup: "pending", Directory: filepath.Join(path, "checkout")}
		if r.Action == "cancel" {
			job.State = "cancelled"
			job.Cleanup = "complete"
		}
		if err = save(path, job); err != nil {
			_ = os.RemoveAll(path)
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if job.Run == nil || r.Run != nil && (!sameLaunch(job.Run, r.Run) || job.Run.Candidate != r.Run.Candidate) {
		return nil, errors.New("run identity mismatch")
	}
	if job.State == "running" && m.running[path] == nil {
		job.State = "interrupted"
		job.Detail = "Worker restarted with an unconfirmed outcome"
		if err = save(path, job); err != nil {
			return nil, err
		}
	}
	if r.Action == "status" {
		if r.Offset >= 0 {
			job.Logs, job.Eof, err = page(filepath.Join(path, "output"), r.Offset, chunkLimit(budget))
			if errors.Is(err, fs.ErrNotExist) {
				job.Eof = true
				err = nil
			}
		}
		return job, err
	}
	if r.Action == "forget" {
		if !finished(job.State) {
			return nil, ErrRefused
		}
		return job, os.RemoveAll(path)
	}
	if r.Action == "cancel" {
		if cancel := m.running[path]; cancel != nil {
			cancel()
			return job, nil
		}
		if !finished(job.State) {
			job.State = "cancelled"
			return job, finishJob(path, job)
		}
		return job, nil
	}
	if r.Action == "start" && (job.State == "running" || finished(job.State) || job.State == "interrupted") {
		return job, nil
	}
	if job.Run.Expires <= m.clock.Now().Unix() {
		return nil, errors.New("launch deadline expired")
	}
	if r.Action == "start" && job.State == "ready" {
		return m.launch(path, job)
	}
	if job.State != "preparing" {
		return nil, fmt.Errorf("%w: target is %s", ErrRefused, job.State)
	}
	switch r.Action {
	case "prepare":
		job.ChunkLimit = chunkLimit(budget)
		return job, nil
	case "append":
		file, err := os.OpenFile(filepath.Join(path, packName), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
		if err != nil {
			return nil, err
		}
		defer func() { _ = file.Close() }()
		stat, err := file.Stat()
		if err != nil {
			return nil, err
		}
		if r.Offset != stat.Size() || int64(len(r.Chunk)) > job.Run.Size-r.Offset {
			return nil, errors.New("invalid candidate offset")
		}
		_, err = file.Write(r.Chunk)
		return &pb.VerifyIntegrationResponse{}, err
	case "ready":
		if err = materialize(ctx, path, job.Run); err != nil {
			job.State = "failed"
			job.Detail = err.Error()
			return nil, errors.Join(err, finishJob(path, job))
		}
		job.State = "ready"
		return job, save(path, job)
	default:
		return nil, errors.New("invalid verification transition")
	}
}

func finishJob(path string, job *pb.VerifyIntegrationResponse) error {
	if err := os.RemoveAll(filepath.Join(path, "checkout")); err == nil {
		if err = os.Remove(filepath.Join(path, packName)); err == nil || errors.Is(err, fs.ErrNotExist) {
			job.Cleanup = "complete"
		}
	}
	return save(path, job)
}

type logWriter struct {
	f         *os.File
	remaining int
	truncated bool
}

func (w *logWriter) Write(p []byte) (int, error) {
	n := min(len(p), w.remaining)
	if n < len(p) {
		w.truncated = true
	}
	written, err := w.f.Write(p[:n])
	w.remaining -= written
	if err != nil {
		return written, err
	}
	return len(p), nil
}

func (m *Manager) launch(path string, job *pb.VerifyIntegrationResponse) (*pb.VerifyIntegrationResponse, error) {
	ctx, cancel := context.WithCancel(m.ctx)
	duration := time.Duration(job.Run.Command.TimeoutMs) * time.Millisecond
	if duration == 0 {
		duration = retention
	}
	ctx, stop := context.WithTimeout(ctx, duration)
	cmd, err := command(ctx, job.Run.Command, job.Directory)
	if err != nil {
		cancel()
		stop()
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(path, "output"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		cancel()
		stop()
		return nil, err
	}
	log := &logWriter{f: file, remaining: 1 << 20}
	cmd.Stdout = log
	cmd.Stderr = log
	job.State = "running"
	if err = save(path, job); err != nil {
		_ = file.Close()
		cancel()
		stop()
		return nil, err
	}
	owner := procutil.PrepareProcess(cmd)
	if err = owner.Start(); err != nil {
		cancel()
		stop()
		_ = file.Close()
		job.State = "failed"
		job.Detail = err.Error()
		return job, finishJob(path, job)
	}
	m.running[path] = cancel
	m.jobs.Add(1)
	reply := proto.CloneOf(job)
	go func() {
		defer m.jobs.Done()
		defer stop()
		defer cancel()
		result := waitCommand(ctx, owner)
		closeErr := file.Close()
		m.records.Lock()
		defer m.records.Unlock()
		delete(m.running, path)
		job.ExitCode = result.ExitCode
		job.Detail = result.Failure
		job.Truncated = log.truncated
		switch {
		case result.TimedOut:
			job.State = "timed_out"
		case ctx.Err() != nil:
			job.State = "cancelled"
		case closeErr != nil:
			job.State = "failed"
			job.Detail = closeErr.Error()
		case result.ExitCode != nil && *result.ExitCode == 0:
			job.State = "passed"
		default:
			job.State = "failed"
		}
		_ = finishJob(path, job)
	}()
	return reply, nil
}
