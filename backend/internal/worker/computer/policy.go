package computer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

type policySnapshot struct {
	localCeiling          leapmuxv1.ComputerPolicyMode
	remoteMode            leapmuxv1.ComputerPolicyMode
	panicHotkey           string
	allowOpenH264Download bool
	waylandRestoreToken   string
}

func (p policySnapshot) effective() leapmuxv1.ComputerPolicyMode {
	return EffectivePolicy(p.localCeiling, p.remoteMode)
}

func (p policySnapshot) withModes(localCeiling, remoteMode leapmuxv1.ComputerPolicyMode) policySnapshot {
	p.localCeiling, p.remoteMode = localCeiling, remoteMode
	return p
}

// defaultPolicy is the policy of a Worker that was never enabled.
func defaultPolicy() policySnapshot {
	return policySnapshot{
		localCeiling: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF,
		remoteMode:   leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF,
		panicHotkey:  DefaultPanicHotkey,
	}
}

// readPolicy reads the stored policy. A stored policy that it cannot read can be a
// revocation, so the result is then OFF, beside the error.
func (m *Manager) readPolicy(ctx context.Context) (policySnapshot, error) {
	current := m.currentPolicy()
	if m.cfg.Queries == nil {
		return current, nil
	}
	row, err := m.cfg.Queries.GetComputerPolicy(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultPolicy(), nil
	}
	if err != nil {
		off := leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF
		return current.withModes(off, off), fmt.Errorf("read the Computer Use policy, which is now off: %w", err)
	}
	hotkey := row.PanicHotkey
	if hotkey == "" {
		hotkey = DefaultPanicHotkey
	}
	return policySnapshot{
		localCeiling:          normalizePolicyMode(row.LocalOptInCeiling),
		remoteMode:            normalizePolicyMode(row.PolicyMode),
		panicHotkey:           hotkey,
		allowOpenH264Download: row.AllowOpenh264Download,
		waylandRestoreToken:   row.WaylandRestoreToken,
	}, nil
}

// EffectivePolicy returns the current min(local_opt_in_ceiling, policy_mode).
func (m *Manager) EffectivePolicy() leapmuxv1.ComputerPolicyMode {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.policy.effective()
}

// LocalOptInCeiling returns the highest policy that the local user permits.
func (m *Manager) LocalOptInCeiling() leapmuxv1.ComputerPolicyMode {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.policy.localCeiling
}

// policyUpdate is one change of the policy. It has two steps, because an operation
// that waits for the companion can hold policyMu for a long time:
//
//  1. publishReduction needs only m.mu. It publishes a lower policy, and it ends at
//     once what that policy no longer permits.
//  2. applyPolicy runs with policyMu held. It publishes the complete policy, and it
//     finishes the first step in the companion.
type policyUpdate struct {
	actor Actor
	// message tells a viewer why its session paused or lost control.
	message string
	// previous is the effective policy before the update.
	previous    leapmuxv1.ComputerPolicyMode
	paused      []pausedComputerSession
	revocations []controlRevocation
	// ended counts the sessions that paused or lost control.
	ended uint32
}

func (m *Manager) newPolicyUpdate(actor Actor, message string) *policyUpdate {
	return &policyUpdate{actor: actor, message: message, previous: m.EffectivePolicy()}
}

// publishReduction changes nothing when next does not lower the effective policy.
func (m *Manager) publishReduction(next policySnapshot, update *policyUpdate) {
	m.mu.Lock()
	defer m.mu.Unlock()
	effective := next.effective()
	if effective >= m.policy.effective() {
		return
	}
	m.policy = m.policy.withModes(next.localCeiling, next.remoteMode)
	if effective == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		m.requestRecordingOnConnect = false
	}
	for _, s := range m.sessions {
		switch {
		case effective == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF:
			update.paused = append(update.paused, m.pauseSessionLocked(s, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_POLICY_DISABLED, update.message))
		case s.privateEntry:
			// Only a new capture can show the desktop to the other viewers again, and that
			// needs policyMu. applyPolicy ends Private Entry. Its input is refused already.
			continue
		case s.controlledLocked():
			update.revocations = append(update.revocations, m.revokeControlLocked(s))
			m.broadcastStateLocked(s)
		default:
			continue
		}
		update.ended++
	}
}

// lockPolicyForStop takes policyMu to stop every session. The operation that holds
// policyMu can wait for a companion that does not answer. After
// CompanionShutdownTimeout, the connection closes: each companion call then returns,
// and the companion stops every session and releases every input.
func (m *Manager) lockPolicyForStop() {
	defer m.limitCompanionCalls(m.cfg.CompanionShutdownTimeout).Stop()
	m.policyMu.Lock()
}

// limitCompanionCalls closes the present connection after limit, unless the caller
// stops the returned timer before.
func (m *Manager) limitCompanionCalls(limit time.Duration) *time.Timer {
	m.mu.Lock()
	comp := m.companion
	m.mu.Unlock()
	return time.AfterFunc(limit, func() {
		if comp != nil {
			comp.close()
		}
	})
}

// lockPolicyFor takes policyMu for a change to next.
func (m *Manager) lockPolicyFor(next policySnapshot) {
	if next.effective() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		m.lockPolicyForStop()
		return
	}
	m.policyMu.Lock()
}

// applyPolicy publishes next with policyMu held. Each change of the policy goes
// through it. It reports an error when the companion did not confirm the change, and
// the policy applies in the Worker in that case also.
func (m *Manager) applyPolicy(ctx context.Context, next policySnapshot, update *policyUpdate) error {
	m.publishReduction(next, update)
	m.mu.Lock()
	hotkeyChanged := next.panicHotkey != m.policy.panicHotkey
	// Only the companion changes this token, and it can do so during an update.
	next.waylandRestoreToken = m.policy.waylandRestoreToken
	m.policy = next
	effective := next.effective()
	var private []controlRevocation
	if effective != leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL {
		for _, s := range m.sessions {
			if s.privateEntry {
				private = append(private, controlRevocation{tabID: s.tabID, generation: s.generation})
			}
		}
	}
	m.mu.Unlock()

	for _, s := range update.paused {
		m.finishSessionPause(s)
	}
	var err error
	for _, revocation := range update.revocations {
		err = errors.Join(err, m.finishControlRevocation(ctx, revocation, workerActor(update.message),
			leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_LEASE_CHANGE, update.message))
	}
	for _, session := range private {
		update.ended++
		err = errors.Join(err, m.endPrivateEntry(ctx, session.tabID, session.generation, update.message))
	}
	err = errors.Join(err, m.stopDisabledSessions(effective))

	m.mu.Lock()
	comp := m.companion
	m.mu.Unlock()
	if comp != nil && hotkeyChanged {
		// The policy is stored, so it must reach the companion although the request ends.
		updateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.nativeCallTimeout)
		err = errors.Join(err, comp.updatePolicy(updateCtx, next.panicHotkey))
		cancel()
	}
	m.mu.Lock()
	m.refreshPolicyAuthorityLocked()
	for _, s := range m.sessions {
		m.broadcastStateLocked(s)
	}
	m.mu.Unlock()
	m.ensureOpenH264()
	m.startCompanionNow()
	return err
}

// stopDisabledSessions stops the native part of each session that a disable paused.
// An external companion stays connected only when it confirms each stop. The Worker
// ends its own companion.
func (m *Manager) stopDisabledSessions(effective leapmuxv1.ComputerPolicyMode) error {
	m.mu.Lock()
	comp := m.companion
	type nativeSession struct {
		session    *computerSession
		generation uint64
	}
	var disabled []nativeSession
	for _, s := range m.sessions {
		if s.nativeGeneration != 0 && s.blockedReason == leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_POLICY_DISABLED {
			disabled = append(disabled, nativeSession{s, s.nativeGeneration})
		}
	}
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), m.cfg.CompanionShutdownTimeout)
	defer cancel()
	var err error
	for _, native := range disabled {
		if comp != nil && err == nil {
			err = m.stopNativeSession(ctx, comp, native.session.tabID, native.generation)
		}
	}
	if effective == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		m.stopManagedCompanionGracefully(false, m.cfg.CompanionShutdownTimeout)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, native := range disabled {
		native.session.nativeGeneration = 0
	}
	return err
}

func (m *Manager) currentPolicy() policySnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.policy
}

// keepReduction finishes a published reduction whose update failed with cause. The
// Worker keeps the lower policy until the next update, because it already ended what
// that policy does not permit.
func (m *Manager) keepReduction(ctx context.Context, update *policyUpdate, cause error) error {
	return errors.Join(cause, m.applyPolicy(ctx, m.currentPolicy(), update))
}

func (m *Manager) newLocalPolicyUpdate(mode leapmuxv1.ComputerPolicyMode) *policyUpdate {
	message := "The local user disabled Computer Use on this Worker."
	if mode != leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		message = "The local user permits only viewing on this Worker."
	}
	actor := Actor{Kind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_LOCAL, ID: "host-cli"}
	return m.newPolicyUpdate(actor, message)
}

// applyLocalPolicy also records the change, when there is one.
func (m *Manager) applyLocalPolicy(ctx context.Context, next policySnapshot, update *policyUpdate) error {
	err := m.applyPolicy(ctx, next, update)
	if effective := next.effective(); effective != update.previous {
		m.recordAudit(ctx, auditEntry{
			actor: update.actor, event: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_POLICY_CHANGE,
			detail: fmt.Sprintf("Changed from %s to %s on the machine", policyWord(update.previous), policyWord(effective)),
		})
	}
	return err
}

// ReloadPolicy reads computer_policy from the database again and applies it. It
// returns the effective policy and the number of sessions that paused or lost
// control. When it cannot read the policy, it turns Computer Use off and returns the
// error.
func (m *Manager) ReloadPolicy(ctx context.Context) (leapmuxv1.ComputerPolicyMode, uint32, error) {
	stored, readErr := m.readPolicy(ctx)
	update := m.newLocalPolicyUpdate(stored.effective())
	if readErr != nil {
		update.message = "This Worker cannot read its Computer Use policy, so Computer Use is off."
	}
	m.publishReduction(stored, update)
	m.lockPolicyFor(stored)
	defer m.policyMu.Unlock()
	// Another update can store a policy before this one gets policyMu.
	stored, readErr = m.readPolicy(ctx)
	err := errors.Join(readErr, m.applyLocalPolicy(ctx, stored, update))
	return stored.effective(), update.ended, err
}

// refreshPolicyAuthorityLocked permits the handback of each session that a disable
// stopped. The caller broadcasts the state.
func (m *Manager) refreshPolicyAuthorityLocked() {
	if m.policy.effective() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF || m.companion == nil {
		return
	}
	for _, s := range m.sessions {
		if s.blockedReason == leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_POLICY_DISABLED && s.nativeGeneration == 0 {
			s.authorityAvailable = true
		}
	}
}

// SetRemotePolicy updates policy_mode (clamped/refused above local_opt_in_ceiling),
// stop shortcut, and allow_openh264_download.
func (m *Manager) SetRemotePolicy(ctx context.Context, actorID string, req *leapmuxv1.SetComputerPolicyRequest) (*leapmuxv1.ComputerAvailability, error) {
	if req == nil {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "policy request is empty")
	}
	applied, err := m.applyRemotePolicy(ctx, actorID, req)
	if !applied {
		return nil, err
	}
	return m.Availability(ctx), err
}

// nextRemotePolicy returns the present policy with the change of req.
func (m *Manager) nextRemotePolicy(req *leapmuxv1.SetComputerPolicyRequest) (policySnapshot, error) {
	next := m.currentPolicy()
	if req.GetPolicyMode() != leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_UNSPECIFIED {
		requested := normalizePolicyMode(req.GetPolicyMode())
		if requested > next.localCeiling {
			return policySnapshot{}, newDomainError(
				codes.FailedPrecondition,
				leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_POLICY_DISABLED,
				fmt.Sprintf("cannot raise policy_mode to %s above local_opt_in_ceiling %s; run `leapmux daemon worker computer enable` on the host", requested, next.localCeiling),
			)
		}
		next.remoteMode = requested
	}
	if hotkey := strings.TrimSpace(req.GetPanicHotkey()); hotkey != "" {
		next.panicHotkey = hotkey
	}
	switch next.panicHotkey {
	case DefaultPanicHotkey, "Ctrl+Shift+Escape", "Ctrl+Alt+Shift+Escape":
	default:
		return policySnapshot{}, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "choose Ctrl+Alt+Escape, Ctrl+Shift+Escape or Ctrl+Alt+Shift+Escape as the stop shortcut")
	}
	if req.AllowOpenh264Download != nil {
		next.allowOpenH264Download = req.GetAllowOpenh264Download()
	}
	return next, nil
}

func (m *Manager) applyRemotePolicy(ctx context.Context, actorID string, req *leapmuxv1.SetComputerPolicyRequest) (bool, error) {
	next, err := m.nextRemotePolicy(req)
	if err != nil {
		return false, err
	}
	message := "A user disabled Computer Use on this Worker."
	if next.effective() != leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		message = "A user permits only viewing on this Worker."
	}
	update := m.newPolicyUpdate(Actor{Kind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_VIEWER, ID: actorID}, message)
	m.publishReduction(next, update)
	m.lockPolicyFor(next)
	defer m.policyMu.Unlock()
	// Another update can change the policy before this one gets policyMu.
	if next, err = m.nextRemotePolicy(req); err != nil {
		return false, m.keepReduction(ctx, update, err)
	}
	if m.cfg.Queries != nil {
		if err := m.cfg.Queries.UpsertComputerRemotePolicy(ctx, db.UpsertComputerRemotePolicyParams{
			PolicyMode:            next.remoteMode,
			PanicHotkey:           next.panicHotkey,
			AllowOpenh264Download: next.allowOpenH264Download,
			UpdatedAt:             sqltime.NewSQLiteTime(m.clock.Now()),
		}); err != nil {
			return false, m.keepReduction(ctx, update, err)
		}
	}
	err = m.applyPolicy(ctx, next, update)
	m.recordAudit(ctx, auditEntry{
		actor: update.actor, event: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_POLICY_CHANGE,
		detail: "Set to " + policyWord(next.effective()),
	})
	return true, err
}

// EffectivePolicy returns min(localCeiling, remoteMode), treating UNSPECIFIED as OFF.
func EffectivePolicy(localCeiling, remoteMode leapmuxv1.ComputerPolicyMode) leapmuxv1.ComputerPolicyMode {
	lc := normalizePolicyMode(localCeiling)
	rm := normalizePolicyMode(remoteMode)
	if lc < rm {
		return lc
	}
	return rm
}

func normalizePolicyMode(m leapmuxv1.ComputerPolicyMode) leapmuxv1.ComputerPolicyMode {
	switch m {
	case leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE,
		leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL:
		return m
	default:
		return leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF
	}
}
