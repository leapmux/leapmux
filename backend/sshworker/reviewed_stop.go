package sshworker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/strictjson"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/useronly"
)

var ErrWorkerPaused = errors.New("automatic starts are paused. Choose Connect SSH to resume this Worker")

type pausedWorker struct {
	WorkerID  string `json:"worker_id"`
	AttemptID string `json:"attempt_id"`
}

func pausePath(dir string) string {
	return filepath.Join(lifecycle.PathsOf(dir).Dir, "ssh-paused.json")
}

func readPause(dir string) (*pausedWorker, error) {
	data, err := useronly.ReadFile(pausePath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var marker pausedWorker
	if strictjson.Decode(data, &marker) != nil || marker.WorkerID == "" || !isValidHexKey(marker.AttemptID, 32) {
		return nil, ErrWorkerPaused
	}
	return &marker, nil
}

func clearPause(dir, worker, attempt string) error {
	marker, err := readPause(dir)
	if err != nil || marker == nil {
		return err
	}
	if marker.WorkerID != worker || attempt != "" && marker.AttemptID != attempt {
		return ErrWorkerPaused
	}
	path := pausePath(dir)
	if err := os.Remove(path); err != nil {
		return err
	}
	return atomicfile.SyncDirectory(filepath.Dir(path))
}

// ReviewedStopHandler runs only on the detached Worker. The authenticated
// helper retains the remote operation lock through shutdown and replacement.
func ReviewedStopHandler(rt *lifecycle.Runtime, exe string, verify lifecycle.WorkerLifecycleVerifier) func(context.Context, lifecycle.WorkerLifecycleRequest) (lifecycle.WorkerLifecycleResponse, error) {
	var mu sync.Mutex
	var probed os.FileInfo
	var review string
	return func(ctx context.Context, r lifecycle.WorkerLifecycleRequest) (lifecycle.WorkerLifecycleResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		var reply lifecycle.WorkerLifecycleResponse
		record := rt.Record()
		status := rt.Status()
		if !isValidHexKey(r.ReviewID, 32) || r.WorkerID == "" || status.Registration.WorkerID == nil || *status.Registration.WorkerID != r.WorkerID || record.AttemptID != r.AttemptID || rt.StopRequested() || !filepath.IsAbs(exe) {
			return reply, lifecycle.ErrReviewRefused
		}
		action := parseReviewedAction(r.Action)
		if action == 0 {
			return reply, lifecycle.ErrReviewRefused
		}
		if r.Action == "restart" {
			info, err := os.Stat(exe)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
				return reply, lifecycle.ErrReviewRefused
			}
			if r.Probe {
				probed, review = info, r.ReviewID
				reply.Executable = exe
				return reply, nil
			}
			if review != r.ReviewID || probed == nil || !os.SameFile(probed, info) {
				return reply, lifecycle.ErrReviewRefused
			}
		} else if r.Probe {
			return reply, lifecycle.ErrReviewRefused
		}
		if action == v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_REFRESH_AND_RESTART {
			if _, err := stageSequence(r.StageID); err != nil {
				return reply, err
			}
		}
		marker := pausedWorker{WorkerID: r.WorkerID, AttemptID: r.AttemptID}
		current, err := readPause(record.DataDir)
		if err != nil || current != nil {
			return reply, ErrWorkerPaused
		}
		data, err := json.Marshal(marker)
		if err != nil {
			return reply, err
		}
		if err := atomicfile.WriteFileDurable(pausePath(record.DataDir), data, 0600); err != nil {
			return reply, err
		}
		op, err := verify(ctx, r.ReviewID, r.StageID, action, func() error {
			if rt.StopRequested() {
				return lifecycle.ErrInstanceStopping
			}
			return ctx.Err()
		})
		if err != nil {
			return reply, errors.Join(err, clearPause(record.DataDir, r.WorkerID, r.AttemptID))
		}
		return lifecycle.WorkerLifecycleResponse{Accepted: true, AttemptID: r.AttemptID, OperationID: op, Executable: exe}, nil
	}
}
