package computer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"google.golang.org/grpc/codes"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/backoffutil"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/accountpaths"
)

// The local socket of the Worker. The companion keeps its connection to it, and the commands
// of `leapmux daemon worker computer` send one request each.

// SocketURLForDataDir returns the short host-only local IPC URL under
// lifecycle.PathsFor(dataDir).RuntimeDir (mode-0600 Unix socket on Unix;
// owner-only SDDL Named Pipe on Windows).
func SocketURLForDataDir(dataDir string) (string, error) {
	if strings.TrimSpace(dataDir) == "" {
		return "", errors.New("computer: data directory is required for local IPC socket")
	}
	paths, err := lifecycle.PathsFor(dataDir)
	if err != nil {
		return "", fmt.Errorf("computer: resolve lifecycle paths: %w", err)
	}
	if runtime.GOOS == "windows" {
		sum := sha256.Sum256([]byte(paths.DataDir))
		return "npipe:leapmux-computer-" + hex.EncodeToString(sum[:8]), nil
	}
	if err := os.MkdirAll(paths.RuntimeDir, 0o700); err != nil {
		return "", fmt.Errorf("computer: create runtime dir %s: %w", paths.RuntimeDir, err)
	}
	return "unix:" + filepath.Join(paths.RuntimeDir, computerSocketFileName), nil
}

// RunningWorkerSocket uses the runtime directory of the Worker. A Linux
// boot service and a CLI in a login session can have different XDG_RUNTIME_DIR
// values. A combined service publishes its control URL under the owner root.
func RunningWorkerSocket(dataDir string) (string, error) {
	if runtime.GOOS == "linux" {
		dir, err := lifecycle.CanonicalDir(dataDir)
		if err != nil {
			return "", err
		}
		if root := workerRuntimeRoot(dir); root != "" {
			return "unix:" + filepath.Join(root, accountpaths.InstanceHash(dir), computerSocketFileName), nil
		}
	}
	return SocketURLForDataDir(dataDir)
}

func workerRuntimeRoot(dir string) string {
	owner, err := lifecycle.VerifyOwnership(dir)
	if err != nil || owner.Mode != lifecycle.RoleWorker || owner.AccountID != lifecycle.CurrentAccountID() || owner.DataDirectory != dir {
		return ""
	}
	root := owner.OwnerDataDir
	expected := root
	if owner.OwnerMode.Combined() {
		expected = filepath.Join(root, lifecycle.RoleWorker.String())
	}
	if expected != dir {
		return ""
	}
	rec, err := lifecycle.ReadRuntimeRecord(lifecycle.PathsOf(root).RuntimeRecord)
	if err != nil || rec.Mode != owner.OwnerMode || rec.DataDir != root {
		return ""
	}
	id := lifecycle.NewInstanceID(owner.AccountID, owner.OwnerMode, root)
	path, ok := strings.CutPrefix(rec.ControlURL, "unix:")
	if !ok || !filepath.IsAbs(path) || rec.InstanceID != id.String() || filepath.Base(path) != id.String()+".sock" {
		return ""
	}
	return filepath.Dir(path)
}

// SendReloadPolicy makes a running Worker read its policy again.
func SendReloadPolicy(ctx context.Context, socketURL string, requestScreenRecording bool) (*computeripcv1.ReloadPolicyResponse, error) {
	reply, err := callWorker(ctx, socketURL, &computeripcv1.IpcEnvelope{
		RequestId: 1,
		Body:      &computeripcv1.IpcEnvelope_ReloadPolicy{ReloadPolicy: &computeripcv1.ReloadPolicyRequest{RequestScreenRecording: requestScreenRecording}},
	})
	if err != nil {
		return nil, fmt.Errorf("computer reload: %w", err)
	}
	out := reply.GetReloadPolicyResp()
	if out == nil {
		return nil, errors.New("computer reload: unexpected empty response")
	}
	return out, nil
}

// RequestAvailability asks a running Worker for the snapshot that Availability returns.
func RequestAvailability(ctx context.Context, socketURL string) (*leapmuxv1.ComputerAvailability, error) {
	reply, err := callWorker(ctx, socketURL, &computeripcv1.IpcEnvelope{
		RequestId: 1,
		Body:      &computeripcv1.IpcEnvelope_GetAvailability{GetAvailability: &computeripcv1.GetAvailabilityRequest{}},
	})
	if err != nil {
		return nil, fmt.Errorf("computer availability: %w", err)
	}
	available := reply.GetGetAvailabilityResp().GetAvailability()
	if available == nil {
		return nil, errors.New("computer availability: unexpected empty response")
	}
	return available, nil
}

// callWorker sends one request to the host-only computer IPC socket of a running Worker,
// and returns the reply. Its connection ends after that, and the companion keeps its own.
func callWorker(ctx context.Context, socketURL string, request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, error) {
	dial, err := locallisten.Dialer(socketURL)
	if err != nil {
		return nil, fmt.Errorf("parse socket %q: %w", socketURL, err)
	}
	conn, err := dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect %q: %w", socketURL, err)
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	}
	if err := writeIPCEnvelope(conn, request); err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	reply, err := readIPCEnvelope(conn)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if failure := reply.GetErrorResp(); failure != nil {
		return nil, newDomainError(codes.Code(failure.GetCode()), failure.GetReason(), failure.GetMessage())
	}
	return reply, nil
}

const (
	minAcceptDelay = 5 * time.Millisecond
	maxAcceptDelay = time.Second
)

// acceptLoop ends only with the listener. An error of one connection, or a host that has
// no free file descriptor, must not keep every later companion away.
func (m *Manager) acceptLoop(ln net.Listener) {
	defer m.wg.Done()
	delay := backoffutil.NewBackoff(minAcceptDelay, maxAcceptDelay, 0)
	for {
		conn, err := ln.Accept()
		if err == nil {
			delay.Reset()
			m.wg.Add(1)
			go m.handleAcceptedConn(conn)
			continue
		}
		if errors.Is(err, net.ErrClosed) || m.ctx.Err() != nil {
			return
		}
		wait := delay.Next()
		slog.Warn("computer: accept a companion connection", "error", err, "retry_in", wait)
		timer := m.clock.NewTimer(wait)
		select {
		case <-m.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (m *Manager) handleAcceptedConn(conn net.Conn) {
	defer m.wg.Done()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	first, err := readIPCEnvelope(conn)
	if err != nil {
		_ = conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	switch body := first.GetBody().(type) {
	case *computeripcv1.IpcEnvelope_ReloadPolicy:
		// Short-lived local admin reload connection — NEVER evicts the active companion!
		eff, tornDown, err := m.ReloadPolicy(m.ctx)
		if err != nil {
			_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
				RequestId: first.GetRequestId(),
				Body: &computeripcv1.IpcEnvelope_ErrorResp{
					ErrorResp: &computeripcv1.IpcErrorResponse{Code: int32(codes.Unavailable), Message: err.Error()},
				},
			})
			_ = conn.Close()
			return
		}
		if body.ReloadPolicy.GetRequestScreenRecording() {
			m.requestScreenRecording()
		}
		_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
			RequestId: first.GetRequestId(),
			Body: &computeripcv1.IpcEnvelope_ReloadPolicyResp{
				ReloadPolicyResp: &computeripcv1.ReloadPolicyResponse{
					EffectivePolicy:  eff,
					TornDownSessions: tornDown,
				},
			},
		})
		_ = conn.Close()

	case *computeripcv1.IpcEnvelope_GetAvailability:
		// `leapmux daemon worker computer check` asks for what this Worker knows.
		_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
			RequestId: first.GetRequestId(),
			Body: &computeripcv1.IpcEnvelope_GetAvailabilityResp{
				GetAvailabilityResp: &computeripcv1.GetAvailabilityResponse{Availability: m.localAvailability()},
			},
		})
		_ = conn.Close()

	case *computeripcv1.IpcEnvelope_CompanionHello:
		m.runCompanionStream(conn, first.GetRequestId(), body.CompanionHello)

	default:
		_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
			RequestId: first.GetRequestId(),
			Body: &computeripcv1.IpcEnvelope_ErrorResp{
				ErrorResp: &computeripcv1.IpcErrorResponse{
					Code:    int32(codes.InvalidArgument),
					Message: "expected CompanionHello, ReloadPolicyRequest or GetAvailabilityRequest as initial IPC envelope",
				},
			},
		})
		_ = conn.Close()
	}
}

// An enable command can arrive before the companion connects. Keep the request
// only in this Worker, until the first connection or a disable.
func (m *Manager) requestScreenRecording() {
	m.mu.Lock()
	comp := m.companion
	enabled := !m.shutdown && m.policy.effective() != leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF
	if enabled && comp == nil {
		m.requestRecordingOnConnect = true
	}
	m.mu.Unlock()
	if enabled && comp != nil {
		m.sendScreenRecordingRequest(comp)
	}
}

func (m *Manager) sendScreenRecordingRequest(c *companionConn) {
	// The user answers in System Settings. The command never waits for that answer.
	ctx, cancel := context.WithTimeout(m.ctx, availabilityTimeout)
	defer cancel()
	req := &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_GetAvailability{
		GetAvailability: &computeripcv1.GetAvailabilityRequest{RequestScreenRecording: true},
	}}
	// A disable or a replacement can win the write slot.
	err := c.sendContext(ctx, req, func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.shutdown || m.companion != c || m.policy.effective() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
			return context.Canceled
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Warn("computer: could not request Screen Recording", "error", err)
	}
}

// Serialize the first policy snapshot with updates. No caller may write
// to this companion or restore authority until its hello succeeds.
func (m *Manager) acceptCompanion(cc *companionConn, helloReqID uint64) ([]pausedComputerSession, bool) {
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	m.mu.Lock()
	pol, shutdown := m.policy, m.shutdown
	m.mu.Unlock()
	if shutdown {
		return nil, false
	}
	ack := &computeripcv1.IpcEnvelope{
		RequestId: helloReqID,
		Body: &computeripcv1.IpcEnvelope_WorkerHelloAck{
			WorkerHelloAck: &computeripcv1.WorkerHelloAck{
				PanicHotkey:         pol.panicHotkey,
				WaylandRestoreToken: pol.waylandRestoreToken,
			},
		},
	}
	if err := cc.send(ack); err != nil {
		return nil, false
	}

	m.mu.Lock()
	if m.shutdown {
		m.mu.Unlock()
		return nil, false
	}
	var paused []pausedComputerSession
	if oldComp := m.companion; oldComp != nil {
		oldComp.close()
		paused = m.pauseDisconnectedSessionsLocked()
	}
	m.companion = cc
	ask := m.requestRecordingOnConnect
	m.requestRecordingOnConnect = false
	m.companionConnectedLocked(cc)
	var proc CompanionProcess
	if cc.managed {
		proc = m.managedProc
	}
	// The replacement makes explicit handback possible but carries no old lease.
	m.refreshPolicyAuthorityLocked()
	for _, s := range m.sessions {
		if s.blockedReason == leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED && m.policy.effective() != leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
			s.authorityAvailable = true
		}
		m.broadcastStateLocked(s)
	}
	m.mu.Unlock()
	if ask {
		m.sendScreenRecordingRequest(cc)
	}
	if proc != nil {
		proc.Attach(peerProcessID(cc.conn))
	}

	return paused, true
}

func (m *Manager) runCompanionStream(conn net.Conn, helloReqID uint64, hello *computeripcv1.CompanionHello) {
	cc := &companionConn{
		conn:         conn,
		availability: hello.GetAvailability(),
		pending:      make(map[uint64]chan *computeripcv1.IpcEnvelope),
		closed:       make(chan struct{}),
	}
	if cc.availability == nil {
		cc.availability = &leapmuxv1.ComputerAvailability{}
	}

	paused, accepted := m.acceptCompanion(cc, helloReqID)
	if !accepted {
		cc.close()
		return
	}
	defer m.detachCompanion(cc)
	// The companion can come from another installation than the Worker.
	slog.Info("computer: a companion connected", "version", hello.GetVersion())

	m.finishCompanionDisconnect(paused)
	m.ensureOpenH264()

	for {
		env, err := readIPCEnvelope(conn)
		if err != nil {
			return
		}
		if reqID := env.GetRequestId(); reqID != 0 {
			// Check if it is a companion-initiated request (e.g. PersistWaylandRestoreToken).
			if tokReq := env.GetPersistWaylandRestoreToken(); tokReq != nil {
				m.mu.Lock()
				m.policy.waylandRestoreToken = tokReq.GetRestoreToken()
				// This goroutine must not wait for the database.
				m.goLocked(func() {
					_ = cc.send(&computeripcv1.IpcEnvelope{
						RequestId: reqID,
						Body: &computeripcv1.IpcEnvelope_PersistWaylandRestoreTokenResp{
							PersistWaylandRestoreTokenResp: &computeripcv1.PersistWaylandRestoreTokenResponse{Saved: m.storeWaylandRestoreToken(m.ctx)},
						},
					})
				})
				m.mu.Unlock()
				continue
			}
			cc.pendingMu.Lock()
			ch, ok := cc.pending[reqID]
			if ok {
				delete(cc.pending, reqID)
			}
			cc.pendingMu.Unlock()
			if ok {
				ch <- env
				close(ch)
			}
			continue
		}

		// Unsolicited companion-to-worker event (request_id == 0).
		m.handleCompanionEvent(cc, env)
	}
}

// storeWaylandRestoreToken stores the newest token. Two requests can run at the same time, and
// the older one must not replace the newer one.
func (m *Manager) storeWaylandRestoreToken(ctx context.Context) bool {
	m.restoreTokenMu.Lock()
	defer m.restoreTokenMu.Unlock()
	m.mu.Lock()
	token := m.policy.waylandRestoreToken
	m.mu.Unlock()
	if m.cfg.Queries == nil {
		return true
	}
	if err := m.cfg.Queries.UpsertComputerWaylandRestoreToken(ctx, db.UpsertComputerWaylandRestoreTokenParams{
		WaylandRestoreToken: token,
		UpdatedAt:           sqltime.NewSQLiteTime(m.clock.Now()),
	}); err != nil {
		slog.Warn("computer: persist wayland_restore_token failed", "error", err)
		return false
	}
	return true
}

func (m *Manager) handleCompanionEvent(source *companionConn, env *computeripcv1.IpcEnvelope) {
	switch body := env.GetBody().(type) {
	case *computeripcv1.IpcEnvelope_MediaPacket:
		mp := body.MediaPacket
		if mp == nil || mp.GetPacket() == nil {
			return
		}
		m.mu.Lock()
		s, ok := m.sessions[mp.GetTabId()]
		if !ok || m.companion != source || m.policy.effective() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF || s.status != leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE {
			m.mu.Unlock()
			return
		}
		if mp.GetSessionGeneration() != s.generation {
			m.mu.Unlock()
			return
		}
		packet := mp.GetPacket()
		isAudio := packet.GetAudio() != nil
		isCursor := packet.GetCursor() != nil
		if s.privateEntry && (mp.GetLowTier() || packet.GetVideo() == nil) {
			m.mu.Unlock()
			return
		}
		if isCursor {
			s.pointer.keep(s.generation, packet.GetCursor())
		}
		for _, w := range s.watchers {
			if w.disconnected || w.streamConfig == nil || s.hiddenFromLocked(w) {
				continue
			}
			if isCursor {
				if w.streamConfig.GetSeparateCursor() {
					w.sendPointer(&s.pointer, packet.GetCursor())
				}
				continue
			}
			if isAudio && !w.streamConfig.GetEnableAudio() {
				continue
			}
			delivery := packet
			if !isAudio {
				if mp.GetLowTier() != w.lowTier {
					continue
				}
				delivery = w.mediaForViewer(s.generation, packet, m.clock.Now())
				if delivery == nil {
					continue
				}
			}
			w.tryEnqueue(&leapmuxv1.ComputerEvent{Event: &leapmuxv1.ComputerEvent_Media{Media: delivery}})
		}
		m.mu.Unlock()

	case *computeripcv1.IpcEnvelope_RecordingMediaChunk:
		rc := body.RecordingMediaChunk
		if rc == nil {
			return
		}
		m.mu.Lock()
		s, ok := m.sessions[rc.GetTabId()]
		if !ok || m.companion != source || m.policy.effective() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF || s.privateEntry || s.recording == nil || s.recording.ID() != rc.GetRecordingId() {
			m.mu.Unlock()
			return
		}
		if rc.GetSessionGeneration() != 0 && rc.GetSessionGeneration() != s.generation {
			m.mu.Unlock()
			return
		}
		rec := s.recording
		m.mu.Unlock()
		rec.take(m.recorder, rc)

	case *computeripcv1.IpcEnvelope_SessionInterruptionEvent:
		m.takeInterruption(source, body.SessionInterruptionEvent)

	case *computeripcv1.IpcEnvelope_SessionAuthorityEvent:
		ev := body.SessionAuthorityEvent
		if ev == nil {
			return
		}
		gen := ev.GetSessionGeneration()
		if gen == 0 {
			return
		}
		m.mu.Lock()
		if m.companion != source || m.policy.effective() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
			m.mu.Unlock()
			return
		}
		var blockedTabs []string
		for _, session := range m.sessions {
			tabMatches := ev.GetTabId() == session.tabID ||
				(ev.GetTabId() == "" && session.mode == leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL)
			if !tabMatches || gen != session.nativeGeneration {
				continue
			}
			if !ev.GetAuthorityAvailable() {
				blockedTabs = append(blockedTabs, session.tabID)
			} else if session.status == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK {
				// Recovery reports the still-blocked native session's generation.
				// Only explicit handback can start the newer Worker generation.
				session.authorityAvailable = true
				m.broadcastStateLocked(session)
			}
		}
		m.mu.Unlock()
		for _, id := range blockedTabs {
			m.atomicTeardownSession(id, ev.GetReason(), ev.GetMessage(), source, gen)
		}
	}
}
