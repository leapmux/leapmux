package development

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/atomicfile"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const (
	metadata         = "record.pb"
	incomingPackName = "incoming.pack"
	capturePrefix    = "capture-"
	sealingPrefix    = "sealing-"
	publishingPrefix = "publishing-"
	packName         = "candidate.pack"
	retention        = 24 * time.Hour
	launchWindow     = 15 * time.Minute
	skew             = 5 * time.Minute
)

func (m *Manager) storage(c channel.Caller) (string, error) {
	if c.UserID.String() == "" || !filepath.IsAbs(m.root) {
		return "", errors.New("private Worker storage unavailable")
	}
	dir := filepath.Join(m.root, "development", hex.EncodeToString([]byte(c.UserID.String())))
	return dir, atomicfile.MkdirAllDurable(dir)
}

func (m *Manager) previewStaging(dir, prefix string) (string, func(), error) {
	m.records.Lock()
	defer m.records.Unlock()
	path, err := os.MkdirTemp(dir, prefix)
	if err != nil {
		return "", nil, err
	}
	m.staging[path] = true
	return path, func() {
		_ = os.RemoveAll(path)
		m.records.Lock()
		delete(m.staging, path)
		m.records.Unlock()
	}, nil
}

func save(dir string, msg proto.Message) error {
	b, err := proto.Marshal(msg)
	if err != nil {
		return err
	}
	return atomicfile.WriteFileDurable(filepath.Join(dir, metadata), b, 0600)
}
func saveNew(path string, msg proto.Message) error {
	staging, err := os.MkdirTemp(filepath.Dir(path), publishingPrefix)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if err := save(staging, msg); err != nil {
		return err
	}
	return publishDirectory(staging, path)
}

func publishDirectory(staging, path string) error {
	if err := atomicfile.RenameNoReplace(staging, path); err != nil {
		return err
	}
	return atomicfile.SyncDirectory(filepath.Dir(path))
}

const verificationEnvelopeBytes = 128

func checkBudget(msg proto.Message, budget int64) error {
	if int64(proto.Size(msg))+verificationEnvelopeBytes > budget {
		return errors.New("verification metadata exceeds channel budget")
	}
	return nil
}

func verificationChunkLimit(msg proto.Message, budget int64) int32 {
	// The binary field uses one tag byte and at most three bytes for its
	// encoded length at MaxChunk.
	return int32(max(0, min(MaxChunk, budget-verificationEnvelopeBytes-int64(proto.Size(msg))-4)))
}

func load(dir string, msg proto.Message) error {
	b, err := os.ReadFile(filepath.Join(dir, metadata))
	if err != nil {
		return err
	}
	return proto.Unmarshal(b, msg)
}

func resolveRecord(dir, id string) (string, error) {
	if len(id) < 6 || !strings.HasPrefix(id, "s_") && !strings.HasPrefix(id, "r_") || strings.ContainsAny(id, "/\\:.") {
		return "", errors.New("expected a snapshot or run ID")
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	result := ""
	for _, e := range list {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), id) {
			continue
		}
		if result != "" {
			return "", errors.New("ambiguous ID prefix")
		}
		result = filepath.Join(dir, e.Name())
	}
	if result == "" {
		return "", fs.ErrNotExist
	}
	return result, nil
}

func page(path string, offset int64, limit int32) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if offset < 0 || offset > info.Size() || limit <= 0 {
		return nil, false, errors.New("invalid page offset or budget")
	}
	b := make([]byte, min(int64(limit), info.Size()-offset))
	_, err = f.ReadAt(b, offset)
	return b, offset+int64(len(b)) == info.Size(), err
}

func finished(state string) bool {
	switch state {
	case "passed", "failed", "cancelled", "timed_out", "skipped":
		return true
	}
	return false
}
func inactiveRun(run *pb.VerificationRun) bool {
	for _, target := range run.Targets {
		if !finished(run.Dispatch[target].GetState()) {
			return false
		}
	}
	return true
}

func activeRun(run *pb.VerificationRun, now time.Time) bool {
	return now.Before(time.Unix(run.Expires, 0).Add(2*retention+skew)) && !inactiveRun(run)
}

func pinned(dir, id string, now time.Time) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return true
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "r_") {
			continue
		}
		var run pb.VerificationRun
		if load(filepath.Join(dir, e.Name()), &run) != nil {
			return true
		}
		if run.SnapshotId == id && activeRun(&run, now) {
			return true
		}
	}
	return false
}

func (m *Manager) scheduleSweep() {
	if m.root == "" || m.ctx.Err() != nil {
		return
	}
	m.sweep = m.clock.AfterFunc(15*time.Minute, func() {
		m.records.Lock()
		defer m.records.Unlock()
		if m.ctx.Err() != nil {
			return
		}
		base := filepath.Join(m.root, "development")
		roots, _ := os.ReadDir(base)
		for _, root := range roots {
			if root.IsDir() {
				m.sweepOwner(filepath.Join(base, root.Name()))
			}
		}
		m.scheduleSweep()
	})
}

func (m *Manager) sweepOwner(dir string) {
	now := m.clock.Now()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if m.running[path] != nil {
			continue
		}
		var expired bool
		switch {
		case strings.HasPrefix(e.Name(), capturePrefix),
			strings.HasPrefix(e.Name(), sealingPrefix),
			strings.HasPrefix(e.Name(), publishingPrefix):
			// saveNew and the sweep hold the same lock. A preview keeps its
			// staging registered while it runs outside that lock.
			expired = !m.staging[path]
		case strings.HasPrefix(e.Name(), "s_"):
			var s pb.PreviewIntegrationResponse
			expired = load(path, &s) == nil && s.Expires <= now.Unix() && !pinned(dir, s.Id, now)
		case strings.HasPrefix(e.Name(), "r_"):
			var run pb.VerificationRun
			expired = load(path, &run) == nil && now.After(time.Unix(run.Expires, 0).Add(retention)) && !activeRun(&run, now)
		case strings.HasPrefix(e.Name(), "job_"):
			var job pb.VerifyIntegrationResponse
			if load(path, &job) != nil || job.Run == nil {
				continue
			}
			if job.State == "forgotten" {
				if job.Run.Expires <= now.Unix() {
					_ = os.RemoveAll(path)
				} else {
					_ = removeForgottenData(path)
				}
				continue
			}
			if job.Run.Expires <= now.Unix() && job.Cleanup != "complete" {
				switch job.State {
				case "preparing", "ready":
					delete(m.ready, path)
					job.State = "skipped"
					job.Detail = "launch deadline expired"
				case "running":
					job.State = "interrupted"
					job.Detail = "Worker restarted during verification"
				}
				_ = finishJob(path, &job)
			}
			expired = now.After(time.Unix(job.Run.Expires, 0).Add(2*retention + skew))
		}
		if expired {
			_ = os.RemoveAll(path)
		}
	}
}

func (m *Manager) InspectIntegration(ctx context.Context, c channel.Caller, r *pb.InspectIntegrationRequest, budget int64) (*pb.InspectIntegrationResponse, error) {
	dir, err := m.storage(c)
	if err != nil {
		return nil, err
	}
	m.records.Lock()
	defer m.records.Unlock()
	if r.CompleteId {
		if r.Forget || r.ExportPack || r.Files || r.Offset != 0 || (!strings.HasPrefix(r.Id, "s_") && !strings.HasPrefix(r.Id, "r_")) {
			return nil, errors.New("expected a snapshot or run ID prefix")
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		result := &pb.InspectIntegrationResponse{}
		for _, e := range entries {
			if !e.IsDir() || !strings.HasPrefix(e.Name(), r.Id) {
				continue
			}
			if len(result.MatchingIds) >= 100 || int64(proto.Size(result)+len(e.Name())+8) > budget {
				break
			}
			result.MatchingIds = append(result.MatchingIds, e.Name())
		}
		return result, nil
	}
	path, err := resolveRecord(dir, r.Id)
	if err != nil {
		return nil, err
	}
	now := m.clock.Now()
	res := &pb.InspectIntegrationResponse{}
	if strings.HasPrefix(r.Id, "r_") {
		run := &pb.VerificationRun{}
		if err = load(path, run); err != nil {
			return nil, err
		}
		if r.Forget {
			if !inactiveRun(run) {
				return nil, fmt.Errorf("%w: verification is active or unconfirmed", ErrRefused)
			}
			return res, os.RemoveAll(path)
		}
		res.Run = run
		path = filepath.Join(dir, run.SnapshotId)
	}
	s := &pb.PreviewIntegrationResponse{}
	if err = load(path, s); err != nil {
		if res.Run != nil {
			res.Freshness = "unknown"
			return res, checkBudget(res, budget)
		}
		return nil, err
	}
	if r.Forget {
		if pinned(dir, s.Id, now) {
			return nil, fmt.Errorf("%w: snapshot has active runs", ErrRefused)
		}
		return res, os.RemoveAll(path)
	}
	if s.Expires <= now.Unix() && !pinned(dir, s.Id, now) {
		if res.Run != nil {
			res.Freshness = "expired"
			return res, checkBudget(res, budget)
		}
		return nil, errors.New("snapshot expired")
	}
	if r.ExportPack {
		res.Eof = true
		res.Chunk, res.Eof, err = page(filepath.Join(path, packName), r.Offset, verificationChunkLimit(res, budget))
		return res, err
	}
	if r.Files {
		var manifest pb.InspectIntegrationResponse
		if err = load(filepath.Join(path, "manifest"), &manifest); err != nil {
			return nil, err
		}
		if r.Offset < 0 || r.Offset > int64(len(manifest.Files)) {
			return nil, errors.New("invalid manifest offset")
		}
		res.Eof = true
		if err := checkBudget(res, budget); err != nil {
			return nil, err
		}
		remaining := budget - verificationEnvelopeBytes - int64(proto.Size(res))
		for _, f := range manifest.Files[r.Offset:] {
			remaining -= int64(protowire.SizeTag(2) + protowire.SizeBytes(proto.Size(f)))
			if remaining < 0 {
				if len(res.Files) == 0 {
					return nil, errors.New("manifest entry exceeds channel budget")
				}
				break
			}
			res.Files = append(res.Files, f)
		}
		res.Eof = int(r.Offset)+len(res.Files) == len(manifest.Files)
		return res, nil
	}
	if res.Run == nil {
		res.Snapshot = s
	}
	res.Freshness = freshness(ctx, s)
	return res, checkBudget(res, budget)
}
