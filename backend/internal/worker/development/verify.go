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
	"strings"
	"sync"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/transfer"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/atomicfile"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

var runID = regexp.MustCompile(`^r_[a-zA-Z0-9]{26}$`)
var commitID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

func sameRequest(a, b *pb.VerificationRun) bool {
	return a.Source == b.Source && a.RequestId == b.RequestId &&
		a.RequireCurrent == b.RequireCurrent && proto.Equal(a.Command, b.Command)
}

func sameOriginalInputs(a, b *pb.VerificationRun) bool {
	return sameRequest(a, b) && a.SnapshotSelector == b.SnapshotSelector &&
		proto.Equal(a.CaptureInputs, b.CaptureInputs) && slices.Equal(a.TargetSelectors, b.TargetSelectors)
}

func sameTargetRun(a, b *pb.VerificationRun) bool {
	return sameOriginalInputs(a, b) && a.Id == b.Id && a.SnapshotId == b.SnapshotId &&
		slices.Equal(a.Targets, b.Targets) && a.Candidate == b.Candidate && a.Size == b.Size &&
		a.ObjectFormat == b.ObjectFormat && a.Expires == b.Expires
}

// Reservation checks the resolution as well as the original input key.
// A repeated direct capture can produce a new unused snapshot ID.
func existingReservation(dir string, req *pb.VerifyIntegrationRequest, budget int64) (*pb.VerifyIntegrationResponse, error) {
	run := req.Run
	if run == nil || (run.CaptureInputs == nil) == (run.SnapshotSelector == "") {
		return nil, fmt.Errorf("%w: select either capture inputs or a saved snapshot", ErrRefused)
	}
	if run.CaptureInputs == nil && (len(run.SnapshotSelector) < 6 || !strings.HasPrefix(run.SnapshotId, run.SnapshotSelector)) {
		return nil, fmt.Errorf("%w: snapshot ID does not match the selector", ErrRefused)
	}
	reply, err := lookupRun(dir, run, budget)
	if err != nil || reply.Run == nil {
		return reply, err
	}
	if !slices.Equal(reply.Run.Targets, run.Targets) || run.CaptureInputs == nil && reply.Run.SnapshotId != run.SnapshotId {
		return nil, fmt.Errorf("%w: request ID resolved to different inputs", ErrRefused)
	}
	return reply, nil
}

func lookupRun(dir string, run *pb.VerificationRun, budget int64) (*pb.VerifyIntegrationResponse, error) {
	if run == nil || run.RequestId == "" || len(run.RequestId) > 512 || run.Source == "" {
		return nil, errors.New("incomplete verification request")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !runID.MatchString(entry.Name()) {
			continue
		}
		old := &pb.VerificationRun{}
		if err = load(filepath.Join(dir, entry.Name()), old); err != nil {
			return nil, err
		}
		if old.RequestId != run.RequestId {
			continue
		}
		same := sameOriginalInputs(old, run)
		if !same {
			return nil, fmt.Errorf("%w: request ID has different inputs", ErrRefused)
		}
		if err := fitRun(old, budget); err != nil {
			return nil, err
		}
		reply := &pb.VerifyIntegrationResponse{Run: old, State: "existing"}
		if err = checkBudget(reply, budget); err != nil {
			return nil, err
		}
		// A previous call may have published the receipt before a directory
		// sync failed. Confirm the entry before acknowledging a recovery.
		return reply, atomicfile.SyncDirectory(dir)
	}
	return &pb.VerifyIntegrationResponse{State: "missing"}, nil
}

func validateVerifyCommand(spec *pb.ProcessSpec) bool {
	return spec != nil && len(spec.Argv) > 0 && spec.Dir == "" && !spec.Stdin && !spec.UseShell && spec.Shell == ""
}

func (m *Manager) reserve(ctx context.Context, dir string, req *pb.VerifyIntegrationRequest, budget int64) (*pb.VerifyIntegrationResponse, error) {
	reply, err := existingReservation(dir, req, budget)
	if err != nil || reply.Run != nil {
		return reply, err
	}
	run := proto.CloneOf(req.Run)
	if len(run.Targets) == 0 || !validateVerifyCommand(run.Command) {
		return nil, errors.New("incomplete verification request")
	}
	if _, err = command(ctx, run.Command, dir); err != nil {
		return nil, err
	}
	path, err := resolveRecord(dir, run.SnapshotId)
	if err != nil {
		return nil, err
	}
	run.SnapshotId = filepath.Base(path)
	if !strings.HasPrefix(run.SnapshotId, "s_") {
		return nil, errors.New("expected a snapshot ID")
	}
	var snapshot pb.PreviewIntegrationResponse
	if err = load(path, &snapshot); err != nil {
		return nil, err
	}
	if snapshot.Expires <= m.clock.Now().Unix() {
		return nil, errors.New("snapshot expired")
	}
	if run.RequireCurrent {
		current := m.inspectFreshness(ctx, &snapshot)
		// A competing reservation or deletion may have won during Git I/O.
		if m.ctx.Err() != nil {
			return nil, context.Canceled
		}
		if replay, err := existingReservation(dir, req, budget); err != nil || replay.Run != nil {
			return replay, err
		}
		if current != "current" || snapshot.Expires <= m.clock.Now().Unix() {
			return nil, fmt.Errorf("%w: snapshot is no longer current", ErrRefused)
		}
		if _, err := os.Stat(filepath.Join(path, metadata)); err != nil {
			return nil, err
		}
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
	reply = &pb.VerifyIntegrationResponse{Run: run, State: "reserved"}
	if _, err = sourceObservationLimit(run, budget); err != nil {
		return nil, err
	}
	return reply, saveNew(filepath.Join(dir, run.Id), run)
}

func observationPhase(state string) int {
	switch state {
	case "pending":
		return 1
	case "preparing":
		return 2
	case "ready":
		return 3
	case "submitting":
		return 4
	case "unknown":
		return 5
	case "running":
		return 6
	case "interrupted":
		return 7
	case "passed", "failed", "cancelled", "timed_out", "skipped":
		return 8
	default:
		return 0
	}
}

func reconcileObservation(old, next *pb.TargetResult) *pb.TargetResult {
	if finished(old.State) {
		if old.State == next.State && old.Cleanup != "complete" && next.Cleanup == "complete" {
			result := proto.CloneOf(old)
			result.Cleanup = "complete"
			return result
		}
		return old
	}
	if observationPhase(next.State) < observationPhase(old.State) {
		return old
	}
	if old.Cleanup == "complete" && next.Cleanup != "complete" {
		if old.State == next.State {
			return old
		}
		result := proto.CloneOf(next)
		result.Cleanup = "complete"
		return result
	}
	return next
}

func recordObservation(dir string, req *pb.VerifyIntegrationRequest, budget int64) (*pb.VerifyIntegrationResponse, error) {
	run := &pb.VerificationRun{}
	if err := load(dir, run); err != nil {
		return nil, err
	}
	old, next := run.Dispatch[req.Target], req.Observation
	if old == nil || next == nil || observationPhase(next.State) == 0 ||
		next.Cleanup != "" && next.Cleanup != "pending" && next.Cleanup != "complete" && next.Cleanup != "unconfirmed" {
		return nil, errors.New("missing target or invalid observation")
	}
	canonical := reconcileObservation(old, next)
	run.Dispatch[req.Target] = canonical
	reply := &pb.VerifyIntegrationResponse{Run: proto.CloneOf(run)}
	if err := fitRun(reply.Run, budget); err != nil {
		return nil, err
	}
	if proto.Equal(old, canonical) {
		return reply, atomicfile.SyncDirectory(dir)
	}
	return reply, save(dir, run)
}

// Trim only the outgoing view. A subsequent reader may have a larger budget.
func fitRun(run *pb.VerificationRun, budget int64) error {
	if err := checkRunBudget(run, budget); err == nil {
		return nil
	}
	limit, err := sourceObservationLimit(run, budget)
	if err != nil {
		return err
	}
	for worker, row := range run.Dispatch {
		run.Dispatch[worker] = fitObservation(row, limit)
	}
	return checkRunBudget(run, budget)
}

// sourceObservationLimit reserves the same space for each target. Charge the
// full channel length prefix for each nested message so one target's details
// cannot consume space another needs for its result.
func sourceObservationLimit(run *pb.VerificationRun, budget int64) (int, error) {
	base := proto.CloneOf(run)
	base.Dispatch = nil
	lengthPrefix := protowire.SizeVarint(uint64(budget))
	envelope := max(
		proto.Size(&pb.VerifyIntegrationResponse{State: "reserved"}),
		proto.Size(&pb.InspectIntegrationResponse{Freshness: "current"}),
	)
	fixed := envelope + protowire.SizeTag(1) + lengthPrefix + proto.Size(base)
	for _, target := range run.Targets {
		fixed += protowire.SizeTag(12) + lengthPrefix +
			protowire.SizeTag(1) + protowire.SizeBytes(len(target)) +
			protowire.SizeTag(2) + lengthPrefix
	}
	limit := int((budget - verificationEnvelopeBytes - int64(fixed)) / int64(len(run.Targets)))
	exitCode := int32(-1)
	mandatory := &pb.TargetResult{State: "interrupted", Cleanup: "unconfirmed", ExitCode: &exitCode}
	if limit < proto.Size(mandatory) {
		return 0, errors.New("verification result metadata exceeds channel budget")
	}
	return limit, nil
}

func fitObservation(row *pb.TargetResult, limit int) *pb.TargetResult {
	if proto.Size(row) <= limit {
		return row
	}
	fitted := &pb.TargetResult{
		State: row.State, Cleanup: row.Cleanup, ExitCode: row.ExitCode,
		Platform: row.Platform, Directory: row.Directory,
	}
	if proto.Size(fitted) > limit {
		fitted.Directory = ""
	}
	if proto.Size(fitted) > limit {
		fitted.Platform = ""
	}
	available := limit - proto.Size(fitted)
	fitted.Detail = limitDetail(row.Detail, available-protowire.SizeTag(3)-protowire.SizeVarint(uint64(available)))
	return fitted
}

func checkRunBudget(run *pb.VerificationRun, budget int64) error {
	// The same run is returned by lookup and by inspect, which adds freshness.
	if err := checkBudget(&pb.VerifyIntegrationResponse{Run: run, State: "existing"}, budget); err != nil {
		return err
	}
	return checkBudget(&pb.InspectIntegrationResponse{Run: run, Freshness: "current"}, budget)
}

func (m *Manager) VerifyIntegration(ctx context.Context, c channel.Caller, r *pb.VerifyIntegrationRequest, budget int64) (*pb.VerifyIntegrationResponse, error) {
	if err := checkBudget(r, budget); err != nil {
		return nil, err
	}
	if len(r.Chunk) > MaxChunk {
		return nil, errors.New("invalid candidate chunk size")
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
		if r.LaunchBytes < 0 || r.LaunchBytes > budget {
			return nil, errors.New("target launch metadata exceeds channel budget")
		}
		// Include the target's checkout path, outcome and the nested run field.
		sample := &pb.VerifyIntegrationResponse{Directory: filepath.Join(dir, "job_r_abcdefghijklmnopqrstuvwxyz", "checkout"), Platform: runtime.GOOS + "/" + runtime.GOARCH}
		if err := checkJobBudget(sample, budget-r.LaunchBytes-int64(protowire.SizeTag(1)+protowire.SizeVarint(uint64(r.LaunchBytes)))); err != nil {
			return nil, err
		}
		limit := verificationUploadLimit(budget)
		if limit <= 0 {
			return nil, errors.New("verification chunk exceeds channel budget")
		}
		reply := &pb.VerifyIntegrationResponse{ChunkLimit: limit, Platform: runtime.GOOS + "/" + runtime.GOARCH}
		return reply, checkBudget(reply, budget)
	case "lookup":
		return lookupRun(dir, r.Run, budget)
	case "reserve":
		return m.reserve(ctx, dir, r, budget)
	}
	if !runID.MatchString(r.Id) {
		return nil, errors.New("expected a full run ID")
	}
	if r.Action == "record" {
		return recordObservation(filepath.Join(dir, r.Id), r, budget)
	}
	path := filepath.Join(dir, "job_"+r.Id)
	for m.imports[path] != nil {
		active := m.imports[path]
		if r.Action == "cancel" {
			active.cancel()
		}
		m.records.Unlock()
		select {
		case <-active.done:
		case <-ctx.Done():
		}
		m.records.Lock()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if m.ctx.Err() != nil {
			return nil, context.Canceled
		}
	}
	if pending := m.pendingResults[path]; pending != nil {
		if err := m.persistResult(path, pending); err != nil {
			return nil, fmt.Errorf("verification %s, cannot persist result: %w", pending.State, err)
		}
	}
	job := &pb.VerifyIntegrationResponse{}
	err = load(path, job)
	if errors.Is(err, fs.ErrNotExist) && (r.Action == "prepare" || r.Action == "cancel") {
		run := r.Run
		if run == nil || r.Id != run.Id || run.Size <= 0 || run.Size > transfer.MaxBytes || !validateVerifyCommand(run.GetCommand()) {
			return nil, errors.New("invalid candidate or launch parameters")
		}
		if !validCandidateID(run.Candidate, run.ObjectFormat) {
			return nil, errors.New("candidate ID does not match a supported Git object format")
		}
		if _, err = command(ctx, run.Command, path); err != nil {
			return nil, err
		}
		if run.Expires > m.clock.Now().Add(launchWindow+skew).Unix() || r.Action == "prepare" && run.Expires <= m.clock.Now().Unix() {
			return nil, errors.New("launch deadline expired or Worker clocks differ")
		}
		job = &pb.VerifyIntegrationResponse{Run: proto.CloneOf(run), State: "preparing", Platform: runtime.GOOS + "/" + runtime.GOARCH, Cleanup: "pending", Directory: filepath.Join(path, "checkout")}
		if r.Action == "cancel" {
			job.State = "cancelled"
			job.Cleanup = "complete"
		}
		job.Run.Dispatch = nil
		if err = checkJobBudget(job, budget); err != nil {
			return nil, err
		}
		if err = saveNew(path, job); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if job.State == "forgotten" {
		switch r.Action {
		case "status":
			return nil, fs.ErrNotExist
		case "forget":
			return &pb.VerifyIntegrationResponse{}, removeForgottenData(path)
		default:
			return nil, fmt.Errorf("%w: target verification was forgotten", ErrRefused)
		}
	}
	if job.Run == nil || r.Run != nil && !sameTargetRun(job.Run, r.Run) {
		return nil, errors.New("run identity mismatch")
	}
	if r.Action == "prepare" || r.Action == "start" || r.Action == "cancel" {
		if err = atomicfile.SyncDirectory(dir); err != nil {
			return nil, err
		}
	}
	if r.Action != "status" && r.Action != "forget" {
		if err = checkBudget(job, budget); err != nil {
			return nil, err
		}
	}
	restarted := job.State == "running" && m.running[path] == nil
	if restarted {
		job.State, job.Cleanup = "interrupted", "unconfirmed"
		setJobDetail(job, "Worker restarted with an unconfirmed outcome", budget)
	}
	if r.Action == "status" && job.Run.Expires <= m.clock.Now().Unix() && (job.State == "preparing" || job.State == "ready") {
		job.State = "skipped"
		delete(m.ready, path)
		setJobDetail(job, "launch deadline expired", budget)
	}
	if restarted || r.Action == "status" && job.Cleanup == "pending" && finished(job.State) {
		if err = finishJob(path, job); err != nil {
			return nil, err
		}
	}
	if r.Action == "status" {
		// Project only after any receipt update. Status and log readers need
		// no copy of the launch arguments, even on a smaller channel.
		job.Run = nil
		if job.Detail != "" {
			setJobDetail(job, job.Detail, budget)
		}
		if err = checkBudget(job, budget); err != nil {
			return nil, err
		}
		if r.Offset >= 0 {
			job.Eof = true
			logLimit := verificationChunkLimit(job, budget)
			if logLimit == 0 {
				return nil, errors.New("verification log metadata exceeds channel budget")
			}
			output := filepath.Join(path, "output")
			offset := r.Offset
			if r.LogTail {
				if info, statErr := os.Stat(output); statErr == nil {
					offset = max(0, info.Size()-min(2048, int64(logLimit)))
				}
			}
			job.Logs, job.Eof, err = page(output, offset, logLimit)
			if errors.Is(err, fs.ErrNotExist) {
				job.LogsUnavailable, job.Eof, err = true, true, nil
			}
		}
		return job, err
	}
	if r.Action == "forget" {
		if !finished(job.State) || job.Cleanup == "unconfirmed" {
			return nil, ErrRefused
		}
		receipt := &pb.VerifyIntegrationResponse{
			Run: &pb.VerificationRun{Expires: job.Run.Expires}, State: "forgotten",
		}
		if err = save(path, receipt); err != nil {
			return nil, err
		}
		return &pb.VerifyIntegrationResponse{}, removeForgottenData(path)
	}
	if r.Action == "cancel" {
		if cancel := m.running[path]; cancel != nil {
			cancel()
			return job, nil
		}
		if !finished(job.State) && job.State != "interrupted" {
			job.State = "cancelled"
			if err = checkJobBudget(job, budget); err != nil {
				return nil, err
			}
			delete(m.ready, path)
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
		if err = checkJobBudget(job, budget); err != nil {
			return nil, err
		}
		if !m.ready[path] {
			// A ready receipt can survive a crash that loses checkout writes.
			if err = m.importPack(ctx, path, job.Run); err != nil {
				return nil, failPreparation(path, job, err, budget)
			}
			m.ready[path] = true
		}
		if job.Run.Expires <= m.clock.Now().Unix() {
			return nil, errors.New("launch deadline expired")
		}
		reply, launchErr := m.launch(path, job, budget)
		if job.State != "ready" {
			delete(m.ready, path)
		}
		return reply, launchErr
	}
	if job.State != "preparing" {
		return nil, fmt.Errorf("%w: target is %s", ErrRefused, job.State)
	}
	switch r.Action {
	case "prepare":
		job.ChunkLimit = verificationUploadLimit(budget)
		if job.ChunkLimit <= 0 {
			return nil, errors.New("verification chunk exceeds channel budget")
		}
		return job, checkBudget(job, budget)
	case "append":
		if _, err := os.Stat(filepath.Join(path, packName)); err == nil {
			return nil, fmt.Errorf("%w: candidate pack is already sealed", ErrRefused)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		file, err := os.OpenFile(filepath.Join(path, incomingPackName), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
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
		if err = sealIncomingPack(path); err != nil {
			return nil, failPreparation(path, job, err, budget)
		}
		if err = m.importPack(ctx, path, job.Run); err != nil {
			return nil, failPreparation(path, job, err, budget)
		}
		job.State = "ready"
		if err = save(path, job); err != nil {
			return nil, err
		}
		m.ready[path] = true
		return job, nil
	default:
		return nil, errors.New("invalid verification transition")
	}
}

type packImport struct {
	done   chan struct{}
	cancel context.CancelFunc
}

// Callers hold records. Other jobs can progress while Git runs. The immutable
// snapshot is private to the reader. Reservations revalidate before publishing.
func (m *Manager) inspectFreshness(ctx context.Context, s *pb.PreviewIntegrationResponse) string {
	m.records.Unlock()
	defer m.records.Lock()
	return freshness(ctx, s)
}

// Keep exclusive ownership of this checkout while releasing the records lock.
// Cancellation joins this import before changing the receipt or deleting files.
func (m *Manager) importPack(ctx context.Context, path string, run *pb.VerificationRun) error {
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	active := &packImport{done: make(chan struct{}), cancel: cancel}
	m.imports[path] = active
	m.jobs.Add(1)
	defer m.jobs.Done()
	m.records.Unlock()
	err := materialize(work, path, run)
	m.records.Lock()
	delete(m.imports, path)
	close(active.done)
	return errors.Join(err, work.Err(), m.ctx.Err())
}

func validCandidateID(id, format string) bool {
	return commitID.MatchString(id) && (format == "sha1" && len(id) == 40 || format == "sha256" && len(id) == 64)
}

func verificationUploadLimit(budget int64) int32 {
	// Offsets are at most MaxBytes, and this request uses a full job ID.
	request := &pb.VerifyIntegrationRequest{
		Action: "append", Id: "r_abcdefghijklmnopqrstuvwxyz", Offset: transfer.MaxBytes,
	}
	return verificationChunkLimit(request, budget)
}

func checkJobBudget(job *pb.VerifyIntegrationResponse, budget int64) error {
	// Allow for state, cleanup, exit code, EOF and the advertised chunk limit.
	reply := proto.CloneOf(job)
	reply.State, reply.Cleanup = "interrupted", "unconfirmed"
	exitCode := int32(-1)
	reply.ExitCode = &exitCode
	reply.Eof, reply.Truncated = true, true
	reply.ChunkLimit = verificationUploadLimit(budget)
	return checkBudget(reply, budget)
}

func setJobDetail(job *pb.VerifyIntegrationResponse, detail string, budget int64) {
	// Preserve space for an EOF flag and a nonempty page after cleanup.
	job.Detail = ""
	reply := proto.CloneOf(job)
	reply.Cleanup = "complete"
	reply.Eof = true
	job.Detail = limitDetail(detail, int(verificationChunkLimit(reply, budget))-5)
}

func limitDetail(detail string, limit int) string {
	limit = max(0, limit)
	detail = strings.ToValidUTF8(detail, "?")
	if len(detail) > limit {
		return strings.ToValidUTF8(detail[:limit], "")
	}
	return detail
}

func failPreparation(path string, job *pb.VerifyIntegrationResponse, err error, budget int64) error {
	job.State = "failed"
	if errors.Is(err, context.Canceled) {
		job.State = "cancelled"
	}
	setJobDetail(job, err.Error(), budget)
	return errors.Join(err, finishJob(path, job))
}

func removeCandidate(path string) error {
	return errors.Join(
		os.RemoveAll(filepath.Join(path, "checkout")),
		os.RemoveAll(filepath.Join(path, packName)),
		os.RemoveAll(filepath.Join(path, incomingPackName)),
	)
}

func removeForgottenData(path string) error {
	if err := errors.Join(removeCandidate(path), os.RemoveAll(filepath.Join(path, "output"))); err != nil {
		return err
	}
	return atomicfile.SyncDirectory(path)
}

func (m *Manager) persistResult(path string, job *pb.VerifyIntegrationResponse) error {
	if err := finishJob(path, job); err != nil {
		return err
	}
	delete(m.pendingResults, path)
	return nil
}

func finishJob(path string, job *pb.VerifyIntegrationResponse) error {
	// A restart during removal must preserve the observed command outcome.
	if err := save(path, job); err != nil {
		return err
	}
	if job.Cleanup == "complete" {
		return nil
	}
	if err := removeCandidate(path); err != nil {
		return nil
	}
	if job.Cleanup == "unconfirmed" {
		return nil
	}
	job.Cleanup = "complete"
	return save(path, job)
}

type logWriter struct {
	mu        sync.Mutex
	f         *os.File
	remaining int
	truncated bool
}

func (w *logWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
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

func reserveJobLog(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if !errors.Is(err, fs.ErrExist) {
		return file, err
	}
	// A crash before the running receipt can leave the ready job's log
	// reservation behind. A ready job can reuse that empty file.
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() != 0 {
		return nil, errors.New("ready verification has an invalid log reservation")
	}
	return os.OpenFile(path, os.O_WRONLY, 0600)
}

func (m *Manager) launch(path string, job *pb.VerifyIntegrationResponse, budget int64) (*pb.VerifyIntegrationResponse, error) {
	ctx, cancel := context.WithCancel(m.ctx)
	duration := time.Duration(job.Run.Command.TimeoutMs) * time.Millisecond
	if duration == 0 {
		duration = retention
	}
	ctx, expire := context.WithCancelCause(ctx)
	stop := m.processDeadline(duration, expire)
	cmd, err := command(ctx, job.Run.Command, job.Directory)
	if err != nil {
		cancel()
		stop()
		return nil, err
	}
	file, err := reserveJobLog(filepath.Join(path, "output"))
	if err != nil {
		cancel()
		stop()
		return nil, err
	}
	log := &logWriter{f: file, remaining: 1 << 20}

	job.State = "running"
	if err = save(path, job); err != nil {
		_ = file.Close()
		cancel()
		stop()
		return nil, err
	}
	owned, err := startTrackedCommand(cmd, m.clock, log, log)
	if err != nil {
		cancel()
		stop()
		_ = file.Close()
		job.State = "failed"
		setJobDetail(job, err.Error(), budget)
		return job, finishJob(path, job)
	}
	m.running[path] = cancel
	m.jobs.Add(1)
	reply := proto.CloneOf(job)
	go func() {
		defer m.jobs.Done()
		defer cancel()
		result, executionCause := owned.wait(ctx, stop)
		closeErr := file.Close()
		m.records.Lock()
		defer m.records.Unlock()
		delete(m.running, path)
		job.ExitCode = result.ExitCode
		detail := result.Failure
		if owned.cleanupUnconfirmed {
			job.Cleanup = "unconfirmed"
		} else if runtime.GOOS != "windows" {
			// A detached child can leave the process tree between observations.
			detail = strings.TrimSpace(detail + " Process cleanup covers only the command and its observed descendants.")
		}
		if closeErr != nil {
			detail = strings.TrimSpace(detail + " Cannot close verification log: " + closeErr.Error())
		}
		job.Truncated = log.truncated
		switch {
		case result.TimedOut:
			job.State = "timed_out"
		case errors.Is(executionCause, context.Canceled):
			job.State = "cancelled"
		case closeErr != nil:
			job.State = "failed"
		case result.ExitCode != nil && *result.ExitCode == 0:
			job.State = "passed"
		default:
			job.State = "failed"
		}
		setJobDetail(job, detail, budget)
		// The next read or sweep retries publication before interpreting
		// a previous running receipt as an interrupted job.
		if err := m.persistResult(path, job); err != nil {
			m.pendingResults[path] = job
		}
	}()
	return reply, nil
}
