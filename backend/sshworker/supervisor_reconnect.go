package sshworker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/sshworker/mux"
)

type liveBridge struct {
	proc       *BridgeProcess
	sess       *mux.Session
	proxy      *BridgeProxy
	proxyDone  chan struct{}
	controlCh  chan BridgeControlEvent
	ephemeral  bool
	nextSeq    uint64
	usedKeyIDs []string
	onClose    func(usedKeyIDs []string)
	clock      quartz.Clock // optional; nil uses real wall-clock time

	closeOnce sync.Once
}

func (b *liveBridge) close(timeout time.Duration) {
	b.closeOnce.Do(func() {
		clk := b.clock
		if clk == nil {
			clk = quartz.NewReal()
		}
		deadline := clk.Now().Add(timeout)

		if b.sess != nil {
			_ = b.sess.Close()
		}
		// Close stdin so remote `_ssh-bridge` observes EOF and runs clean
		// teardown (such as stopping an ephemeral Worker and deleting its temp
		// directory). Wait for mux.Session (reading proc.StdoutPipe) to finish
		// BEFORE calling proc.Wait() / Cmd.Wait() so os/exec never closes
		// StdoutPipe/StderrPipe while readers are still draining.
		if b.proc != nil && b.proc.Stdin != nil {
			_ = b.proc.Stdin.Close()
		}
		if b.proxy != nil {
			_ = b.proxy.Close()
		}
		if b.proxyDone != nil {
			<-b.proxyDone
		}
		if b.sess != nil {
			sessDone := make(chan struct{})
			go func() {
				defer close(sessDone)
				b.sess.Wait()
			}()
			rem := time.Duration(0)
			if timeout > 0 {
				rem = max(deadline.Sub(clk.Now()), 0)
			}
			if b.proc != nil && rem > 0 {
				timer := clk.NewTimer(rem, bridgeCloseSessWaitTimerTag)
				select {
				case <-sessDone:
					timer.Stop()
				case <-timer.C:
					_ = b.proc.Close()
					<-sessDone
				}
			} else {
				if b.proc != nil {
					_ = b.proc.Close()
				}
				<-sessDone
			}
		}
		if b.proc != nil {
			rem := time.Duration(0)
			if timeout > 0 {
				rem = max(deadline.Sub(clk.Now()), 0)
			}
			_ = b.proc.gracefulCloseWithClock(rem, clk)
		}
		if b.onClose != nil && len(b.usedKeyIDs) > 0 {
			b.onClose(b.usedKeyIDs)
		}
	})
}

// watchBridgeAndReconnect monitors a live bridge session for control events or
// unexpected SSH drops and auto-reconnects with exponential backoff when
// appropriate. handoff is a per-invocation flag allocated fresh by the caller;
// when Connect sets *handoff = true before canceling ctx, this loop returns
// without closing current or mutating h so the replacement attempt owns it.
func (s *Supervisor) watchBridgeAndReconnect(
	ctx context.Context,
	h *managedHost,
	spec HostSpec,
	gen uint64,
	bridge *liveBridge,
	handoff *bool,
) {
	current := bridge
	attempt := int32(0)
	bo := s.newReconnectBackoff()

	for {
		// Monitor the currently active bridge until a control event stops it,
		// the bridge drops, or the loop context is canceled.
		workerDeletedMsg, exited, droppedErr := s.monitorLiveBridge(ctx, current)

		// Check handoff under s.mu IMMEDIATELY before closing current or
		// mutating h; when not handed off, clear h.live under s.mu BEFORE
		// closing current outside s.mu so a concurrent Connect cannot hand off
		// a dying bridge.
		s.mu.Lock()
		if handoff != nil && *handoff {
			s.mu.Unlock()
			return
		}
		reservation := h.lifecycle
		if h.live == current {
			h.live = nil
			if h.stagedRefresh != nil {
				h.stagedRefresh.cancel()
			}
		}
		s.mu.Unlock()

		current.close(s.closeTimeoutFor(current.ephemeral))
		if reservation != nil {
			select {
			case <-ctx.Done():
				return
			case <-reservation.done:
				if reservation.noReconnect {
					return
				}
			}
		}

		if exited {
			return
		}

		// Handle worker_deleted cleanly without auto-reconnecting.
		if workerDeletedMsg != "" {
			s.mu.Lock()
			if h.generation != gen || h.explicitDisconnect {
				s.mu.Unlock()
				return
			}
			h.live = nil
			h.workerDeleted = true
			h.spec.WorkerID = ""
			st := cloneStatus(h.status)
			st.State = leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED
			st.Stage = leapmuxv1.SshHostStage_SSH_HOST_STAGE_WORKER_DELETED
			st.StageDetail = workerDeletedMsg
			st.ProgressPercent = -1
			st.ErrorCode = leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED
			st.ErrorMessage = workerDeletedMsg
			st.ReconnectAttempt = 0
			st.NextRetryAtMs = 0
			st.Generation = h.generation
			h.status = st
			notifySt := snapshotStatusLocked(h)
			lastMs := h.lastConnectedAtMs
			s.mu.Unlock()
			s.notifyStatus(spec.OwnerUserID, spec.ID, "", notifySt, lastMs)
			return
		}

		// Check whether auto-reconnect should run.
		s.mu.Lock()
		stopReconnect := h.generation != gen || h.explicitDisconnect || h.restartUnconfirmed || h.workerDeleted || s.draining || s.shutdown || spec.EphemeralRunID != ""
		if stopReconnect {
			if h.generation == gen && !h.explicitDisconnect && !s.draining && !s.shutdown {
				st := cloneStatus(h.status)
				st.State = leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED
				st.Stage = leapmuxv1.SshHostStage_SSH_HOST_STAGE_UNSPECIFIED
				st.ProgressPercent = -1
				if droppedErr != nil {
					st.ErrorCode = leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BRIDGE_DISCONNECTED
					st.ErrorMessage = droppedErr.Error()
				}
				st.Generation = h.generation
				h.status = st
				notifySt := snapshotStatusLocked(h)
				wID := h.spec.WorkerID
				lastMs := h.lastConnectedAtMs
				s.mu.Unlock()
				s.notifyStatus(spec.OwnerUserID, spec.ID, wID, notifySt, lastMs)
				return
			}
			s.mu.Unlock()
			return
		}
		latestSpec := cloneHostSpec(h.spec)
		s.mu.Unlock()

		// Exponential backoff reconnect loop: 1s -> 60s with +-20% jitter.
		var reconnected *liveBridge
		for {
			attempt++
			delay := bo.Next()
			nextRetryMs := s.clock.Now().Add(delay).UnixMilli()

			errMsg := "SSH bridge disconnected"
			if droppedErr != nil {
				errMsg = droppedErr.Error()
			}
			s.mu.Lock()
			if h.generation != gen || h.explicitDisconnect || s.draining || s.shutdown {
				s.mu.Unlock()
				return
			}
			st := cloneStatus(h.status)
			st.State = leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING
			st.Stage = leapmuxv1.SshHostStage_SSH_HOST_STAGE_RECONNECTING
			st.StageDetail = fmt.Sprintf("Reconnect attempt %d", attempt)
			st.ProgressPercent = -1
			st.ErrorCode = leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BRIDGE_DISCONNECTED
			st.ErrorMessage = errMsg
			st.ReconnectAttempt = attempt
			st.NextRetryAtMs = nextRetryMs
			st.Generation = h.generation
			h.status = st
			notifySt := snapshotStatusLocked(h)
			wID := h.spec.WorkerID
			lastMs := h.lastConnectedAtMs
			s.mu.Unlock()
			s.notifyStatus(latestSpec.OwnerUserID, latestSpec.ID, wID, notifySt, lastMs)

			timer := s.clock.NewTimer(delay, ReconnectBackoffTimerTag)
			select {
			case <-timer.C:
			case <-s.drainCh:
				timer.Stop()
				return
			case <-ctx.Done():
				timer.Stop()
				return
			}

			s.mu.Lock()
			if h.generation != gen || h.explicitDisconnect || s.draining || s.shutdown {
				s.mu.Unlock()
				return
			}
			latestSpec = cloneHostSpec(h.spec)
			s.mu.Unlock()

			// Reconnect never trusts an unknown or changed host key automatically,
			// supplies no registration key so remote state.json is reused, and
			// allows silent vault/keyring credential reuse with zero UI modal.
			newWorkerID, newBridge, newAwaiting, recErr := s.runConnectAttempt(ctx, latestSpec, gen, ConnectOptions{
				Automatic:             true,
				WaitOnline:            true,
				AllowSilentVaultReuse: true,
			}, nil)
			if newAwaiting != nil {
				newAwaiting.close(s)
			}
			if recErr == nil && newBridge != nil {
				s.mu.Lock()
				if h.generation != gen || h.explicitDisconnect || s.shutdown {
					s.mu.Unlock()
					newBridge.close(s.closeTimeoutFor(newBridge.ephemeral))
					return
				}
				if newWorkerID != "" {
					h.spec.WorkerID = newWorkerID
				}
				nowMs := s.clock.Now().UnixMilli()
				h.lastConnectedAtMs = nowMs
				h.live = newBridge
				applyConnectedStatusLocked(h)
				notifySt := snapshotStatusLocked(h)
				wID := h.spec.WorkerID
				s.mu.Unlock()
				s.notifyStatus(latestSpec.OwnerUserID, latestSpec.ID, wID, notifySt, nowMs)
				reconnected = newBridge
				attempt = 0
				bo.Reset()
				break
			}

			if newBridge != nil {
				newBridge.close(s.closeTimeoutFor(newBridge.ephemeral))
			}

			// Stop auto-reconnecting on permanent security/auth errors so the
			// user sees the actionable error immediately.
			code := ErrorCodeOf(recErr)
			if errors.Is(recErr, ErrWorkerPaused) || isPermanentReconnectError(code) {
				s.mu.Lock()
				if h.generation == gen && !h.explicitDisconnect {
					applyErrorStatusLocked(h, recErr)
					notifySt := snapshotStatusLocked(h)
					wID := h.spec.WorkerID
					lastMs := h.lastConnectedAtMs
					s.mu.Unlock()
					s.notifyStatus(latestSpec.OwnerUserID, latestSpec.ID, wID, notifySt, lastMs)
					return
				}
				s.mu.Unlock()
				return
			}
			droppedErr = recErr
		}
		current = reconnected
	}
}

func applyConnectedStatusLocked(h *managedHost) *leapmuxv1.SshHostStatus {
	st := cloneStatus(h.status)
	st.State = leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED
	st.Stage = leapmuxv1.SshHostStage_SSH_HOST_STAGE_READY
	st.StageDetail = ""
	st.ProgressPercent = -1
	st.ErrorCode = leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED
	st.ErrorMessage = ""
	st.HostKey = nil
	st.ReconnectAttempt = 0
	st.NextRetryAtMs = 0
	st.Generation = h.generation
	h.status = st
	return st
}

func applyErrorStatusLocked(h *managedHost, err error) *leapmuxv1.SshHostStatus {
	st := cloneStatus(h.status)
	st.State = leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR
	if errors.Is(err, ErrWorkerPaused) {
		st.State = leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED
		st.ReconnectAttempt = 0
	}
	st.Stage = leapmuxv1.SshHostStage_SSH_HOST_STAGE_UNSPECIFIED
	st.StageDetail = ""
	st.ProgressPercent = -1
	st.ErrorCode = ErrorCodeOf(err)
	if st.ErrorCode == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_REQUIRED {
		st.Stage = leapmuxv1.SshHostStage_SSH_HOST_STAGE_AWAITING_AUTH
	}
	st.ErrorMessage = err.Error()
	st.HostKey = nil
	st.NextRetryAtMs = 0
	st.Generation = h.generation
	if sshErr, ok := errors.AsType[*SshError](err); ok {
		st.HostKey = sshHostKeyInfo(sshErr.HostKeyType, sshErr.HostKeyFingerprint, sshErr.HostKeyKnownHostsEntry)
	}
	h.status = st
	return st
}

func handleMonitoredControlEvent(ev BridgeControlEvent) (handled bool, workerDeletedMsg string, droppedErr error) {
	switch ev.Event {
	case BridgeEventWorkerExited:
		if ev.Reason == BridgeExitReasonWorkerDeleted {
			return true, cmp.Or(ev.Message, "remote Worker was deregistered"), nil
		}
		return true, "", errors.New(cmp.Or(ev.Message, "remote Worker exited"))
	case BridgeEventError:
		return true, "", controlEventError(ev)
	case BridgeEventRegistered, BridgeEventWorkerStarted:
		return false, "", nil
	}
	return false, "", nil
}

func (s *Supervisor) monitorLiveBridge(ctx context.Context, live *liveBridge) (workerDeletedMsg string, ctxCanceled bool, droppedErr error) {
	minSeq := live.nextSeq
	for {
		select {
		case ev := <-live.controlCh:
			if ev.Event == BridgeEventWorkerExited && ev.Seq < minSeq {
				continue
			}
			if handled, delMsg, err := handleMonitoredControlEvent(ev); handled {
				return delMsg, false, err
			}
		case <-live.sess.Done():
			for {
				select {
				case ev := <-live.controlCh:
					if ev.Event == BridgeEventWorkerExited && ev.Seq < minSeq {
						continue
					}
					if handled, delMsg, err := handleMonitoredControlEvent(ev); handled {
						return delMsg, false, err
					}
				default:
					return "", false, cmp.Or(live.sess.Err(), errors.New("SSH bridge closed"))
				}
			}
		case <-ctx.Done():
			return "", true, nil
		}
	}
}

func (s *Supervisor) updateHostStage(
	spec HostSpec,
	gen uint64,
	stage leapmuxv1.SshHostStage,
	detail string,
	percent int32,
	mutate func(*leapmuxv1.SshHostStatus),
) {
	s.mu.Lock()
	h, ok := s.hosts[spec.ID]
	if !ok || h.generation != gen {
		s.mu.Unlock()
		return
	}
	prevState := h.status.GetState()
	prevStage := h.status.GetStage()
	st := cloneStatus(h.status)
	if st.State != leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING {
		st.State = leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING
	}
	st.Stage = stage
	st.StageDetail = detail
	st.ProgressPercent = percent
	if mutate != nil {
		mutate(st)
	}
	st.Generation = h.generation
	h.status = st
	wID := h.spec.WorkerID
	lastMs := h.lastConnectedAtMs

	// Throttle intermediate 1% upload/download progress ticks so status
	// broadcasts do not flood Worker DB reads or private-event streams.
	now := s.clock.Now()
	isProgressOnly := mutate == nil && st.State == prevState && stage == prevStage && percent > 0 && percent < 100
	shouldNotify := true
	if isProgressOnly && h.lastProgressStage == stage {
		delta := percent - h.lastProgressPercent
		if delta < 0 {
			delta = -delta
		}
		if delta < 5 && now.Sub(h.lastProgressNotify) < 250*time.Millisecond {
			shouldNotify = false
		}
	}
	var notifySt *leapmuxv1.SshHostStatus
	if shouldNotify {
		h.lastProgressNotify = now
		h.lastProgressPercent = percent
		h.lastProgressStage = stage
		notifySt = snapshotStatusLocked(h)
	}
	s.mu.Unlock()

	if shouldNotify {
		s.notifyStatus(spec.OwnerUserID, spec.ID, wID, notifySt, lastMs)
	}
}

func isPermanentReconnectError(code leapmuxv1.SshErrorCode) bool {
	switch code {
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_REQUIRED,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSUPPORTED_PLATFORM,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REMOTE_NOEXEC,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED:
		return true
	default:
		return false
	}
}
