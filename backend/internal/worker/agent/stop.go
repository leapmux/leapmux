package agent

import (
	"fmt"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
)

// InterruptUnavailableError reports that the provider cannot interrupt its current operation.
// Message supplies the reason that the user sees.
type InterruptUnavailableError struct {
	Message string
}

func (e *InterruptUnavailableError) Error() string {
	if e != nil && strings.TrimSpace(e.Message) != "" {
		return e.Message
	}
	return "the current operation cannot be interrupted"
}

// agentRegistration identifies one provider instance without comparing Agent values.
// Manager.mu guards done and exiting. The provider remains fixed.
type agentRegistration struct {
	resumeOutput  *ResumeOutput
	provider      Agent
	agentProvider leapmuxv1.AgentProvider
	// instanceID identifies this physical process registration. Output writer
	// generations can advance before a replacement stops the previous process.
	instanceID string
	done       chan struct{}
	exiting    bool
	// withoutOwnMemory says that the program started without its own memory (Options.SharedMemory).
	withoutOwnMemory bool
}

func newAgentRegistration(provider Agent, done chan struct{}) *agentRegistration {
	return &agentRegistration{provider: provider, instanceID: id.Generate(), done: done}
}

func (r *agentRegistration) providerOrNil() Agent {
	if r == nil {
		return nil
	}
	return r.provider
}

// StopTarget retains the provider instance that received one stop request.
// A replacement registration never changes this target.
type StopTarget struct {
	manager *Manager
	agentID string
	entry   *agentRegistration
}

func (m *Manager) CaptureStopTarget(agentID string) (StopTarget, error) {
	target, stopped, err := m.RestartTarget(agentID)
	if stopped {
		return StopTarget{}, fmt.Errorf("%w: %s", ErrAgentNotFound, agentID)
	}
	return target, err
}

// RestartTarget distinguishes an absent process from an unfinished exit.
func (m *Manager) RestartTarget(agentID string) (StopTarget, bool, error) {
	return m.captureRegistration(agentID, false)
}

// PermissionTarget treats a settled process in exit cleanup as stopped.
// Its next launch reads the persisted mode without a write to the dead pipe.
func (m *Manager) PermissionTarget(agentID string) (StopTarget, bool, error) {
	return m.captureRegistration(agentID, true)
}

func (m *Manager) captureRegistration(agentID string, permission bool) (StopTarget, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	entry := m.agents[agentID]
	if entry == nil || permission && entry.exiting && entry.resumeOutput.SettingsReady() {
		return StopTarget{}, true, nil
	}
	if entry.exiting {
		return StopTarget{}, false, fmt.Errorf("%w: %s", ErrAgentNotFound, agentID)
	}
	return StopTarget{manager: m, agentID: agentID, entry: entry}, false, nil
}

// InstanceID stays with the captured registration through exit and replacement.
func (t StopTarget) InstanceID() string {
	if t.entry == nil {
		return ""
	}
	return t.entry.instanceID
}

func (t StopTarget) IsCurrent() bool {
	if t.manager == nil || t.entry == nil {
		return false
	}
	t.manager.mu.RLock()
	defer t.manager.mu.RUnlock()
	return t.manager.agents[t.agentID] == t.entry && !t.entry.exiting
}

func (t StopTarget) Interrupt(stop StopContext) error {
	if t.entry == nil {
		return ErrAgentNotFound
	}
	return t.entry.provider.Interrupt(stop)
}

func (t StopTarget) InterruptChild(childKey string, stop StopContext) error {
	if t.entry == nil {
		return ErrAgentNotFound
	}
	interrupter, ok := t.entry.provider.(ChildInterrupter)
	if !ok {
		return ErrChildOperationUnsupported
	}
	return interrupter.InterruptChild(childKey, stop)
}

func (t StopTarget) SendRawInput(input RawInput) error {
	if t.entry == nil {
		return ErrAgentNotFound
	}
	return t.entry.provider.SendRawInput(input)
}

func (t StopTarget) EscalationReady() bool {
	if t.entry == nil {
		return false
	}
	provider, ok := t.entry.provider.(interface{ InterruptEscalationReady() bool })
	return ok && provider.InterruptEscalationReady()
}

// StopContext identifies one stop attempt through its ignored-stop and
// open-span-preservation callbacks. The zero value carries no user stop and
// reports nothing.
type StopContext struct {
	reportIgnored     func()
	preserveOpenSpans func()
}

func NewStopContext(reportIgnored func()) StopContext {
	return StopContext{reportIgnored: reportIgnored}
}

// WithPreserveOpenSpans returns a copy of s with the open-span preservation callback set.
func (s StopContext) WithPreserveOpenSpans(fn func()) StopContext {
	s.preserveOpenSpans = fn
	return s
}

// ReportIgnored restores only the activity that this stop attempt suppressed.
// A provider calls it only after native output proves that this stop was ignored.
func (s StopContext) ReportIgnored() {
	if s.reportIgnored != nil {
		s.reportIgnored()
	}
}

// PreserveOpenSpans tells the service layer that this delivered idle stop
// intentionally spared live root spans (such as running background shells or
// child-fallback tools) and must not reset them during idle-stop settlement.
func (s StopContext) PreserveOpenSpans() {
	if s.preserveOpenSpans != nil {
		s.preserveOpenSpans()
	}
}

func (t StopTarget) ChildRouteReady(key string) bool {
	if key == "" || !t.IsCurrent() {
		return false
	}
	reporter, ok := t.entry.provider.(ChildRouteReporter)
	return ok && reporter.ChildRouteReady(key) && t.IsCurrent()
}

func (t StopTarget) SettingsReady() bool {
	return t.entry != nil && t.entry.resumeOutput.SettingsReady()
}
