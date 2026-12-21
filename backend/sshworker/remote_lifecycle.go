package sshworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/strictjson"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/util/useronly"
	"github.com/leapmux/leapmux/util/version"
)

const BridgeTransportLifecycle BridgeTransportMode = "lifecycle"
const RestartOperationEnv = "LEAPMUX_SSH_RESTART_OPERATION_ID"

type reviewedBuild struct {
	Version    string `json:"version"`
	CommitHash string `json:"commitHash"`
	CommitTime string `json:"commitTime"`
	BuildTime  string `json:"buildTime"`
	Branch     string `json:"branch"`
}

func reviewedBuildOf(b *v1.BuildInfo) *reviewedBuild {
	if b == nil {
		return nil
	}
	return &reviewedBuild{b.Version, b.CommitHash, b.CommitTime, b.BuildTime, b.Branch}
}

type workerPreflight struct {
	Lifecycle bool          `json:"lifecycle"`
	Build     reviewedBuild `json:"build"`
}

func WriteWorkerPreflight(w io.Writer) error {
	data, err := json.Marshal(workerPreflight{true, *reviewedBuildOf(version.BuildInfoProto())})
	if err != nil || len(data) >= 64<<10 {
		return errors.New("invalid Worker build information")
	}
	_, err = w.Write(append(data, '\n'))
	return err
}

func ParseWorkerPreflight(data []byte) (*v1.BuildInfo, error) {
	var report workerPreflight
	if len(data) > 64<<10 || strictjson.Decode(data, &report) != nil || !report.Lifecycle {
		return nil, errors.New("the selected binary cannot perform a reviewed Worker restart")
	}
	b := report.Build
	return &v1.BuildInfo{Version: b.Version, CommitHash: b.CommitHash, CommitTime: b.CommitTime, BuildTime: b.BuildTime, Branch: b.Branch}, nil
}

type ReviewedLifecycleRequest struct {
	TransportMode  BridgeTransportMode `json:"transport_mode"`
	HubKey         string              `json:"hub_key"`
	RemoteDataDir  string              `json:"remote_data_dir"`
	WorkerID       string              `json:"worker_id"`
	AttemptID      string              `json:"attempt_id"`
	ReviewID       string              `json:"review_id"`
	Action         string              `json:"action"`
	StageID        string              `json:"stage_id"`
	WorkerName     string              `json:"worker_name"`
	EncryptionMode string              `json:"encryption_mode"`
	Build          *reviewedBuild      `json:"build"`
}

type ReviewedLifecycleReply struct {
	Outcome              string `json:"outcome"`
	ReplacementAttemptID string `json:"replacement_attempt_id"`
}

func actionString(a v1.WorkerLifecycleAction) string {
	switch a {
	case v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_STOP:
		return "stop"
	case v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_RESTART:
		return "restart"
	case v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_REFRESH_AND_RESTART:
		return "refresh_and_restart"
	default:
		return ""
	}
}
func parseReviewedAction(s string) v1.WorkerLifecycleAction {
	for id := range v1.WorkerLifecycleAction_name {
		if actionString(v1.WorkerLifecycleAction(id)) == s {
			return v1.WorkerLifecycleAction(id)
		}
	}
	return 0
}

func (r ReviewedLifecycleReply) outcome() v1.WorkerLifecycleOutcome {
	if strings.ToLower(r.Outcome) != r.Outcome {
		return 0
	}
	return v1.WorkerLifecycleOutcome(v1.WorkerLifecycleOutcome_value["WORKER_LIFECYCLE_OUTCOME_"+strings.ToUpper(r.Outcome)])
}

func runReviewedLifecycle(ctx context.Context, line []byte, out io.Writer) error {
	var r ReviewedLifecycleRequest
	if strictjson.Decode(line, &r) != nil || r.TransportMode != BridgeTransportLifecycle || !isValidHexKey(r.HubKey, 16) || r.WorkerID == "" || !isValidHexKey(r.AttemptID, 32) || !isValidHexKey(r.ReviewID, 32) || parseReviewedAction(r.Action) == 0 {
		return ErrHostChanged
	}
	refresh := r.Action == "refresh_and_restart"
	if refresh != (r.Build != nil) || refresh != (r.StageID != "") {
		return ErrHostChanged
	}
	if refresh {
		if _, err := stageSequence(r.StageID); err != nil {
			return err
		}
	}
	mode, err := workerconfig.ParseEncryptionMode(r.EncryptionMode)
	if err != nil {
		return err
	}
	canonicalMode, err := workerconfig.EncryptionModeName(mode)
	if err != nil || canonicalMode != r.EncryptionMode {
		return ErrHostChanged
	}
	dir, err := RemoteDataDirPath(BootstrapEnvelope{HubKey: r.HubKey, RemoteDataDir: r.RemoteDataDir})
	if err != nil {
		return err
	}
	canonical, err := lifecycle.CanonicalDir(dir)
	if err != nil {
		return err
	}
	if err := useronly.VerifyDirectory(canonical); err != nil {
		return err
	}
	if err := lifecycle.ValidateDirectorySelection(lifecycle.RoleWorker, canonical); err != nil {
		return err
	}
	reply := r.apply(ctx, canonical)
	return json.NewEncoder(out).Encode(reply)
}

func (r ReviewedLifecycleRequest) apply(ctx context.Context, dir string) ReviewedLifecycleReply {
	reply := ReviewedLifecycleReply{Outcome: "stale"}
	release, err := lifecycle.OperationLock(dir)
	if err != nil {
		reply.Outcome = "busy"
		return reply
	}
	defer release()
	paths := lifecycle.PathsOf(dir)
	record, err := lifecycle.ReadRuntimeRecord(paths.RuntimeRecord)
	if err != nil || record.Mode != lifecycle.RoleWorker || record.DataDir != dir || record.AttemptID != r.AttemptID || record.InstanceID != lifecycle.NewInstanceID(lifecycle.CurrentAccountID(), record.Mode, dir).String() {
		return reply
	}
	cfg := &workerconfig.Config{DataDir: dir}
	state, err := cfg.UsableRegistration()
	if err != nil || state.WorkerID != r.WorkerID {
		return reply
	}
	status, err := lifecycle.Observe(ctx, dir)
	if err != nil || !matchesWorker(status, state, record.PID) || *status.Attempt.ID != record.AttemptID {
		return reply
	}
	req := lifecycle.WorkerLifecycleRequest{InstanceID: record.InstanceID, AttemptID: r.AttemptID, WorkerID: r.WorkerID, Action: r.Action, StageID: r.StageID, ReviewID: r.ReviewID}
	reply.Outcome = "unavailable"
	var exe string
	var selected os.FileInfo
	var settings *reviewedSettings
	if r.Action != "stop" {
		if r.Build != nil {
			exe, err = os.Executable()
			if err != nil || *r.Build != *reviewedBuildOf(version.BuildInfoProto()) || !stagedExecutable(exe, dir) {
				return reply
			}
		} else {
			req.Probe = true
			probe, err := lifecycle.RequestWorkerLifecycle(ctx, record, req)
			if err != nil {
				return reply
			}
			req.Probe = false
			exe = probe.Executable
		}
		selected, err = os.Stat(exe)
		if err != nil || !selected.Mode().IsRegular() || !filepath.IsAbs(exe) {
			return reply
		}
		settings, err = r.preflight(ctx, exe, dir)
		if err != nil || r.Build != nil && *r.Build != *reviewedBuildOf(settings.build) || !sameSelectedFile(selected, exe) {
			return reply
		}
	}
	wait, closeWatch, err := procutil.WatchProcessExit(ctx, procutil.ProcessIdentity{PID: record.PID, StartTime: record.ProcessStart})
	if err != nil {
		return reply
	}
	defer func() { _ = closeWatch() }()
	latest, err := cfg.UsableRegistration()
	if err != nil || !reflect.DeepEqual(latest, state) || settings != nil && !settings.current() || ctx.Err() != nil {
		return reply
	}
	join, cancel := context.WithTimeout(ctx, lifecycle.ShutdownTimeout)
	defer cancel()
	accepted, err := lifecycle.RequestWorkerLifecycle(join, record, req)
	if errors.Is(err, lifecycle.ErrReviewRefused) {
		reply.Outcome = "stale"
		return reply
	}
	reply.Outcome = "unconfirmed"
	if err != nil || !isValidHexKey(accepted.OperationID, 32) || lifecycle.WaitForRuntimeRelease(join, paths) != nil || wait(join) != nil {
		return reply
	}
	final, err := lifecycle.ReadRuntimeRecord(paths.RuntimeRecord)
	if err != nil || final.AttemptID != r.AttemptID || final.Status == nil || final.Status.Attempt.EndedAt == nil || final.Status.Attempt.ExitCode == nil || *final.Status.Attempt.ExitCode != 0 || final.Status.Process.State != lifecycle.ProcessStopped {
		return reply
	}
	if r.Action == "stop" {
		reply.Outcome = "stopped"
		return reply
	}
	reply.Outcome = "start_failed"
	latest, err = cfg.UsableRegistration()
	if err != nil || !reflect.DeepEqual(latest, state) || !settings.current() || !sameSelectedFile(selected, exe) || r.Build == nil && exe != accepted.Executable {
		return reply
	}
	if r.Build != nil {
		dest := promotionPath(dir, r.HubKey)
		if atomicfile.MkdirAllPrivate(filepath.Dir(dest)) != nil || os.Rename(exe, dest) != nil || !sameSelectedFile(selected, dest) {
			return reply
		}
		exe = dest
	}
	env := BootstrapEnvelope{WorkerName: r.WorkerName, EncryptionMode: r.EncryptionMode}
	newID, err := spawnDetachedWorker(ctx, env, dir, RemoteBridgeOptions{Executable: exe, StartupObserveTimeout: time.Minute}, &replacementLaunch{state: state, operation: accepted.OperationID, previous: r.AttemptID})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			reply.Outcome = "unconfirmed"
		}
		return reply
	}
	if clearPause(dir, r.WorkerID, r.AttemptID) != nil {
		reply.Outcome = "unconfirmed"
		return reply
	}
	return ReviewedLifecycleReply{Outcome: "accepted", ReplacementAttemptID: newID}
}

func matchesWorker(status lifecycle.Status, state *workerconfig.State, pid int) bool {
	return status.Process.PID != nil && *status.Process.PID == pid && status.Process.State == lifecycle.ProcessRunning && status.Attempt.ID != nil && *status.Attempt.ID != "" &&
		status.Readiness != nil && *status.Readiness == lifecycle.ReadinessReady && status.Registration.State == lifecycle.RegistrationRegistered && status.Registration.WorkerID != nil && *status.Registration.WorkerID == state.WorkerID && status.Registration.HubURL != nil && *status.Registration.HubURL == state.HubURL
}

func stagedExecutable(exe, dir string) bool {
	root := filepath.Dir(filepath.Dir(dir))
	info, err := os.Lstat(exe)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(exe))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, filepath.Join(parent, filepath.Base(exe)))
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	return len(parts) == 4 && strings.HasPrefix(parts[0], ".refresh-") && parts[1] == "bin" && parts[3] == "leapmux" && useronly.VerifyDirectory(filepath.Join(root, parts[0])) == nil
}

func sameSelectedFile(selected os.FileInfo, path string) bool {
	now, err := os.Stat(path)
	return err == nil && os.SameFile(selected, now)
}

type reviewedSettings struct {
	path     string
	contents []byte
	build    *v1.BuildInfo
}

// The operation lock excludes other lifecycle commands, but an editor can
// replace worker.yaml while the candidate runs or the old Worker exits.
func (s *reviewedSettings) current() bool {
	contents, err := useronly.ReadFile(s.path)
	return err == nil && bytes.Equal(s.contents, contents)
}

func (r ReviewedLifecycleRequest) preflight(ctx context.Context, exe, dir string) (*reviewedSettings, error) {
	stateDir, err := accountpaths.StateDirForDataDir(dir)
	if err != nil {
		return nil, err
	}
	config := filepath.Join(stateDir, "worker.yaml")
	contents, err := useronly.ReadFile(config)
	if err != nil {
		return nil, err
	}
	check, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	args := defaultRemoteWorkerArgs(dir, r.EncryptionMode, config, r.WorkerName)
	cmd := exec.CommandContext(check, exe, append([]string{"--worker-preflight"}, args...)...)
	cmd.Env = append(cmd.Environ(), SshManagedEnv+"=1", EphemeralSetupEnv+"=0")
	buf := &cappedBuffer{max: (64 << 10) + 1}
	cmd.Stdout = buf
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	line := buf.String()
	if !strings.HasSuffix(line, "\n") || strings.Count(line, "\n") != 1 {
		return nil, ErrHostChanged
	}
	build, err := ParseWorkerPreflight([]byte(line))
	if err != nil {
		return nil, err
	}
	return &reviewedSettings{path: config, contents: contents, build: build}, nil
}

type replacementLaunch struct {
	state               *workerconfig.State
	previous, operation string
}

var promotionID = regexp.MustCompile("^[0-9]+:[0-9]+$")

func promotionPath(dir, key string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(dir)), "bin", "reviewed-"+key, "leapmux")
}

func (env *BootstrapEnvelope) decodeTransport() error {
	switch env.TransportMode {
	case "automatic_bridge", "automatic_direct":
		env.automatic = true
		if env.RestartWorker || env.ResetStaleRegistration || env.ExpectedResetWorkerID != "" || env.Ephemeral || env.PromotionIdentity != "" {
			return ErrHostChanged
		}
	case "restart_bridge", "restart_direct", "refresh_bridge", "refresh_direct":
		if !env.RestartWorker || env.Ephemeral || env.PromotionIdentity != "absent" && !promotionID.MatchString(env.PromotionIdentity) {
			return ErrHostChanged
		}
		env.refresh = strings.HasPrefix(string(env.TransportMode), "refresh_")
	case BridgeTransportDirect, BridgeTransportBridge:
		if env.PromotionIdentity != "" {
			return ErrHostChanged
		}
		return nil
	default:
		return fmt.Errorf("unsupported transport_mode %q", env.TransportMode)
	}
	_, mode, _ := strings.Cut(string(env.TransportMode), "_")
	env.TransportMode = BridgeTransportMode(mode)
	return nil
}

func checkPromotionSelection(env BootstrapEnvelope, dir string) error {
	if env.automatic {
		if env.ResetStaleRegistration {
			return ErrWorkerPaused
		}
		if marker, err := readPause(dir); marker != nil || err != nil {
			return ErrWorkerPaused
		}
	}
	if env.PromotionIdentity == "" {
		return nil
	}
	path := promotionPath(dir, env.HubKey)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && env.PromotionIdentity == "absent" {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return ErrHostChanged
	}
	if err := useronly.VerifyDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	identity, err := promotionIdentity(info)
	if err != nil || identity != env.PromotionIdentity {
		return ErrHostChanged
	}
	if !env.refresh {
		exe, err := os.Executable()
		if err != nil || !sameSelectedFile(info, exe) {
			return ErrHostChanged
		}
	}
	return nil
}

func reviewedPromotion(env BootstrapEnvelope, dir string) (*os.File, error) {
	if !env.refresh || env.PromotionIdentity == "absent" {
		return nil, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	f, err := os.Open(exe)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || sameSelectedFile(info, promotionPath(dir, env.HubKey)) {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

func promoteUpdatedWorker(f *os.File, path string) error {
	err := atomicfile.WriteStream(path, 0700, func(w io.Writer) error { _, err := io.Copy(w, f); return err })
	if err != nil {
		return fmt.Errorf("the Worker started on the new build but reconnect still selects the old build: %w", err)
	}
	return nil
}
