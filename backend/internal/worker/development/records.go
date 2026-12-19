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
	"google.golang.org/protobuf/proto"
)

const (
	metadata     = "record.pb"
	packName     = "candidate.pack"
	retention    = 24 * time.Hour
	launchWindow = 15 * time.Minute
	skew         = 5 * time.Minute
)

func (m *Manager) storage(c channel.Caller) (string, error) {
	if c.UserID.String() == "" || !filepath.IsAbs(m.root) {
		return "", errors.New("private Worker storage unavailable")
	}
	dir := filepath.Join(m.root, "development", hex.EncodeToString([]byte(c.UserID.String())))
	return dir, os.MkdirAll(dir, 0700)
}

func save(dir string, msg proto.Message) error {
	b, err := proto.Marshal(msg)
	if err != nil {
		return err
	}
	return atomicfile.WriteFileDurable(filepath.Join(dir, metadata), b, 0600)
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
func activeRun(run *pb.VerificationRun, now time.Time) bool {
	if !now.Before(time.Unix(run.Expires, 0).Add(2*retention + skew)) {
		return false
	}
	for _, target := range run.Targets {
		if !finished(run.Dispatch[target].GetState()) {
			return true
		}
	}
	return false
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
			if job.Run.Expires <= now.Unix() && job.Cleanup != "complete" {
				switch job.State {
				case "preparing", "ready":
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
			if activeRun(run, now) {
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
			return res, nil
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
			return res, nil
		}
		return nil, errors.New("snapshot expired")
	}
	if r.ExportPack {
		res.Chunk, res.Eof, err = page(filepath.Join(path, packName), r.Offset, chunkLimit(budget))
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
		remaining := budget - 128
		for _, f := range manifest.Files[r.Offset:] {
			remaining -= int64(proto.Size(f) + 8)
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
	return res, nil
}
