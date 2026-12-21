package sshworker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/strictjson"
)

// ReviewChannel ties the operation to the exact encrypted gateway session.
type ReviewChannel struct {
	Owner, Hub string
	Lifetime   interface{ Context() context.Context }
	Live       func() bool
}

func (c ReviewChannel) valid() bool {
	return c.Owner != "" && c.Hub != "" && c.Lifetime != nil && c.Lifetime.Context().Err() == nil && c.Live != nil && c.Live()
}

type refreshScope struct {
	owner, hub, host string
	lifetime         interface{ Context() context.Context }
}

func (c ReviewChannel) scope(host string) refreshScope {
	return refreshScope{c.Owner, c.Hub, host, c.Lifetime}
}

type refreshSequence struct {
	last    uint64
	results map[string]*refreshResult
}

type refreshResult struct {
	err error
}

type stagedRefresh struct {
	ctx        context.Context
	ready      bool
	id         string
	scope      refreshScope
	target     *v1.SshWorkerLifecycleTarget
	session    *SingleSession
	path       string
	build      *v1.BuildInfo
	done       chan struct{}
	cancel     context.CancelFunc
	handoff    bool
	cleanupErr error
}

type lifecycleReservation struct {
	done        chan struct{}
	noReconnect bool
}

func (s *Supervisor) matchesReviewedLocked(h *managedHost, spec HostSpec, c ReviewChannel, t *v1.SshWorkerLifecycleTarget) bool {
	if h == nil || s.shutdown || s.draining || h.activeAttempt != nil || h.pendingSuperseder != nil || h.awaitingReg != nil || h.explicitDisconnect ||
		!c.valid() || spec.ID == "" || spec.OwnerUserID != c.Owner || spec.HubScope != c.Hub || spec.EphemeralRunID != "" ||
		h.spec.OwnerUserID != c.Owner || h.spec.HubScope != c.Hub || h.spec.EphemeralRunID != "" || h.spec.ID != spec.ID ||
		spec.WorkerID == "" || spec.WorkerID == s.gatewayWorkerID || h.spec.WorkerID != spec.WorkerID || t.GetWorkerId() != spec.WorkerID || t.HostId != spec.ID ||
		t.RuntimeId == "" || t.RuntimeId != h.runtimeID || t.Generation == 0 || t.Generation != h.generation || !isValidHexKey(t.AttemptId, 32) ||
		t.Config == nil || !proto.Equal(spec.Config, t.Config) || !proto.Equal(h.spec.Config, t.Config) || h.status.GetState() != v1.SshHostState_SSH_HOST_STATE_CONNECTED {
		return false
	}
	mode, err := resolveTransportMode(spec.Config.GetTransportMode(), spec.DirectHubURL)
	if err != nil {
		return false
	}
	if mode == BridgeTransportDirect {
		return h.live == nil && h.spec.DirectHubURL == spec.DirectHubURL
	}
	return h.live != nil && h.live.sess != nil && h.live.sess.Err() == nil
}

func stageSequence(id string) (uint64, error) {
	if !isValidHexKey(id, 32) {
		return 0, ErrHostChanged
	}
	n, err := strconv.ParseUint(id[:16], 16, 64)
	if err != nil || n == 0 {
		return 0, ErrHostChanged
	}
	return n, nil
}

func (s *Supervisor) sequenceLocked(key refreshScope) *refreshSequence {
	if s.refreshSequences == nil {
		s.refreshSequences = make(map[refreshScope]*refreshSequence)
	}
	if seq := s.refreshSequences[key]; seq != nil {
		return seq
	}
	seq := &refreshSequence{results: make(map[string]*refreshResult)}
	s.refreshSequences[key] = seq
	context.AfterFunc(key.lifetime.Context(), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.refreshSequences, key)
		if h := s.hosts[key.host]; h != nil && h.stagedRefresh != nil && h.stagedRefresh.scope == key {
			h.stagedRefresh.cancel()
		}
	})
	return seq
}

var errCleanupUnconfirmed = errors.New("temporary SSH file removal could not be confirmed")

func (s *Supervisor) DiscardSshWorkerRefresh(ctx context.Context, c ReviewChannel, host, id string) error {
	n, err := stageSequence(id)
	if err != nil {
		return err
	}
	key := c.scope(host)
	s.mu.Lock()
	h := s.hosts[host]
	if !c.valid() || host == "" {
		s.mu.Unlock()
		return errCleanupUnconfirmed
	}
	seq := s.refreshSequences[key]
	if seq != nil && seq.results[id] != nil {
		outcome := seq.results[id]
		delete(seq.results, id)
		s.mu.Unlock()
		return outcome.err
	}
	if h == nil || h.spec.OwnerUserID != c.Owner || h.spec.HubScope != c.Hub {
		s.mu.Unlock()
		return errCleanupUnconfirmed
	}
	seq = s.sequenceLocked(key)
	if n > seq.last {
		// A Discard can arrive before its Stage handler has acquired the host.
		seq.last = n
		s.mu.Unlock()
		return nil
	}
	stage := h.stagedRefresh
	if stage == nil || stage.scope != key || stage.id != id || stage.handoff {
		s.mu.Unlock()
		return errCleanupUnconfirmed
	}
	stage.cancel()
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-stage.done:
		s.mu.Lock()
		delete(seq.results, id)
		s.mu.Unlock()
		return stage.cleanupErr
	}
}

func (s *Supervisor) finishStage(h *managedHost, stage *stagedRefresh) {
	defer s.wg.Done()
	stage.cancel()
	if stage.session != nil {
		stage.cleanupErr = stage.session.finishRefresh()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if h.stagedRefresh == stage {
		h.stagedRefresh = nil
	}
	if seq := s.refreshSequences[stage.scope]; seq != nil {
		result := &refreshResult{err: stage.cleanupErr}
		seq.results[stage.id] = result
		key, id := stage.scope, stage.id
		s.clock.AfterFunc(15*time.Minute, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if q := s.refreshSequences[key]; q != nil && q.results[id] == result {
				delete(q.results, id)
			}
		}, "ssh refresh cleanup retention")
	}
	close(stage.done)
}

func (s *Supervisor) StageSshWorkerRefresh(ctx context.Context, spec HostSpec, c ReviewChannel, target *v1.SshWorkerLifecycleTarget, id string) (*v1.BuildInfo, error) {
	n, err := stageSequence(id)
	if err != nil || spec.Config.GetBinarySource() == v1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING {
		return nil, ErrHostChanged
	}
	s.mu.Lock()
	h := s.hosts[spec.ID]
	if !s.matchesReviewedLocked(h, spec, c, target) || h.lifecycle != nil || h.stagedRefresh != nil {
		s.mu.Unlock()
		return nil, ErrHostChanged
	}
	key := c.scope(spec.ID)
	seq := s.sequenceLocked(key)
	if n <= seq.last {
		s.mu.Unlock()
		return nil, ErrHostChanged
	}
	for _, other := range s.hosts {
		if other.stagedRefresh != nil && other.stagedRefresh.id == id {
			s.mu.Unlock()
			return nil, ErrHostChanged
		}
	}
	seq.last = n
	lifetime, cancel := context.WithCancel(s.baseCtx)
	stage := &stagedRefresh{ctx: lifetime, id: id, scope: key, target: proto.CloneOf(target), done: make(chan struct{}), cancel: cancel}
	h.stagedRefresh = stage
	s.wg.Add(1)
	s.mu.Unlock()
	transfer, end := context.WithCancel(lifetime)
	timer := s.clock.AfterFunc(10*time.Minute, end, "ssh refresh transfer")
	stop := context.AfterFunc(ctx, end)
	defer func() { stop(); timer.Stop("ssh refresh transfer"); end() }()
	err = s.transferStage(transfer, spec, stage)
	s.mu.Lock()
	if err == nil && (transfer.Err() != nil || ctx.Err() != nil || !s.matchesReviewedLocked(h, spec, c, target) || h.stagedRefresh != stage) {
		err = ErrHostChanged
	}
	if err != nil {
		s.mu.Unlock()
		s.finishStage(h, stage)
		return nil, err
	}
	build := proto.CloneOf(stage.build)
	expiry := s.clock.AfterFunc(2*time.Minute, cancel, "ssh refresh review")
	stage.ready = true
	s.mu.Unlock()
	go func() {
		<-lifetime.Done()
		expiry.Stop("ssh refresh review")
		s.mu.Lock()
		handed := stage.handoff
		s.mu.Unlock()
		if handed {
			s.wg.Done()
			return
		}
		s.finishStage(h, stage)
	}()
	return build, nil
}

func (s *Supervisor) reviewedExec(ctx context.Context, cfg *v1.SshHostConfig) (*AttemptExecConfig, func()) {
	silent, cleanup := s.prepareSilentAgentExec(ctx, cfg)
	var execCfg AttemptExecConfig
	if silent != nil {
		execCfg = *silent
	}
	execCfg.StrictHostKeyCheckingYes = true
	execCfg.UpdateHostKeysNo = true
	execCfg.AddKeysToAgentNo = true
	execCfg.Interactive = false
	execCfg.AskpassEnv = nil
	return &execCfg, cleanup
}

func (s *Supervisor) transferStage(ctx context.Context, spec HostSpec, stage *stagedRefresh) error {
	execCfg, cleanup := s.reviewedExec(ctx, spec.Config)
	defer cleanup()
	session, err := OpenSingleSession(ctx, s.runner, spec.Config, execCfg)
	if err != nil {
		return err
	}
	stage.session = session
	detach := session.AttachContext(ctx)
	cache, fallback := s.cacheVersions()
	probe, err := session.Probe(ctx, cache, fallback)
	detach()
	if err != nil {
		return err
	}
	if !probe.HasSha256 || ctx.Err() != nil {
		return errors.New("SSH refresh requires digest verification")
	}
	stop := attachDetachableCancel(ctx, session.cancelRefresh)
	defer stop()
	if err := session.BeginRefresh(stage.id); err != nil {
		return err
	}
	opts := BootstrapOptions{ExpectedVersion: s.version, ExpectedCommit: s.commit, OverrideBinaryPath: spec.OverrideBinaryPath, BinaryProvider: s.binaryProvider, ForceRefresh: true}
	if probe.OS == runtime.GOOS && probe.Arch == runtime.GOARCH {
		opts.LocalBinaryPath = s.localBinaryPath
	}
	stage.path, err = ensureRemoteBinaryOnSession(ctx, session, spec.Config, probe, opts, nil)
	if err != nil {
		return err
	}
	stage.build, err = session.InspectRefresh(stage.path)
	return err
}

func (s *Supervisor) ApplyReviewedLifecycle(ctx context.Context, spec HostSpec, c ReviewChannel, req *v1.ApplySshWorkerLifecycleRequest) *v1.ApplySshWorkerLifecycleResponse {
	reply := &v1.ApplySshWorkerLifecycleResponse{Outcome: v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_UNAVAILABLE}
	action := actionString(req.Action)
	refresh := action == "refresh_and_restart"
	if action == "" || !isValidHexKey(req.ReviewId, 32) || refresh != (req.StageId != "") || refresh != (req.RefreshBuild != nil) {
		return reply
	}
	s.mu.Lock()
	h := s.hosts[spec.ID]
	if !s.matchesReviewedLocked(h, spec, c, req.Target) || h.lifecycle != nil {
		s.mu.Unlock()
		return reply
	}
	stage := h.stagedRefresh
	if refresh {
		if stage == nil || !stage.ready || stage.scope != c.scope(spec.ID) || stage.id != req.StageId || !proto.Equal(stage.target, req.Target) || !proto.Equal(stage.build, req.RefreshBuild) || stage.ctx.Err() != nil {
			s.mu.Unlock()
			return reply
		}
		stage.handoff = true
		h.stagedRefresh = nil
		stage.cancel()
	} else if stage != nil {
		s.mu.Unlock()
		return reply
	}
	reservation := &lifecycleReservation{done: make(chan struct{})}
	h.lifecycle = reservation
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()
	defer func() {
		s.mu.Lock()
		reservation.noReconnect = reply.Outcome == v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_UNCONFIRMED || reply.Outcome == v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_STOPPED || reply.Outcome == v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_START_FAILED
		h.lifecycle = nil
		close(reservation.done)
		s.mu.Unlock()
		if reservation.noReconnect {
			_ = s.Disconnect(context.Background(), spec.ID, false)
		}
	}()
	request := ReviewedLifecycleRequest{TransportMode: BridgeTransportLifecycle, HubKey: HubKey(spec.OwnerUserID, spec.ID), RemoteDataDir: spec.Config.RemoteDataDir, WorkerID: spec.WorkerID, AttemptID: req.Target.AttemptId, ReviewID: req.ReviewId, Action: action, StageID: req.StageId, WorkerName: workerDisplayName(spec.Config), EncryptionMode: s.encryptionMode, Build: reviewedBuildOf(req.RefreshBuild)}
	sendCtx, cancel := context.WithTimeout(s.baseCtx, 4*time.Minute)
	defer cancel()
	var proc *BridgeProcess
	var reader *bufio.Reader
	var err error
	if stage != nil {
		if !c.valid() || ctx.Err() != nil {
			_ = stage.session.finishRefresh()
			return reply
		}
		proc, reader, err = stage.session.ExecBridge(stage.path)
	} else {
		cfg, cleanup := s.reviewedExec(sendCtx, spec.Config)
		defer cleanup()
		cmd := s.installedBridgeCommand(spec)
		proc, err = s.runner.StartBridgeWithConfig(sendCtx, spec.Config, cmd, cfg)
		if err == nil {
			reader = bufio.NewReaderSize(proc.Stdout, 64<<10)
		}
	}
	if err != nil {
		reply.SshError = ErrorCodeOf(err)
		return reply
	}
	defer func() { _ = proc.Close(); _ = proc.Wait() }()
	stop := context.AfterFunc(sendCtx, func() { _ = proc.Close() })
	defer stop()
	s.mu.Lock()
	valid := ctx.Err() == nil && s.matchesReviewedLocked(h, spec, c, req.Target)
	s.mu.Unlock()
	if !valid {
		return reply
	}
	result, err := sendReviewedLifecycle(proc, reader, request)
	if err != nil {
		code := ErrorCodeOf(err)
		if code != 0 {
			reply.SshError = code
		} else if !errors.Is(err, errMissingHelper) {
			reply.Outcome = v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_UNCONFIRMED
		}
		return reply
	}
	reply.Outcome = result.outcome()
	reply.ReplacementAttemptId = result.ReplacementAttemptID
	return reply
}

var errMissingHelper = errors.New("the remote helper is unavailable")

func sendReviewedLifecycle(proc *BridgeProcess, reader *bufio.Reader, request ReviewedLifecycleRequest) (ReviewedLifecycleReply, error) {
	var reply ReviewedLifecycleReply
	data, err := json.Marshal(request)
	if err != nil || len(data) >= 64<<10 {
		return reply, errMissingHelper
	}
	_, writeErr := proc.Stdin.Write(append(data, '\n'))
	_ = proc.Stdin.Close()
	line, err := readSessionLineLimit(reader, 64<<10, true)
	if line == "LMX_NO_BINARY" {
		return reply, errMissingHelper
	}
	if err != nil || writeErr != nil {
		classified := ClassifyStderr(proc.Stderr(), errors.Join(err, writeErr))
		if code := classified.Code; code == v1.SshErrorCode_SSH_ERROR_CODE_AUTH_REQUIRED || code == v1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED ||
			code == v1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN || code == v1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
			return reply, classified
		}
		return reply, errors.New("lost SSH Worker reply")
	}
	if err := strictjson.Decode([]byte(line), &reply); err != nil || reply.outcome() == 0 {
		return reply, errors.New("invalid SSH Worker reply")
	}
	replaced := reply.Outcome == "accepted" && request.Action != "stop"
	if replaced && !isValidHexKey(reply.ReplacementAttemptID, 32) || !replaced && reply.ReplacementAttemptID != "" || reply.Outcome == "stopped" && request.Action != "stop" {
		return reply, errors.New("incorrect SSH Worker outcome")
	}
	return reply, nil
}
