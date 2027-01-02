package computer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// openH264Install is the library that a Linux companion without a hardware encoder
// uses. Manager.mu guards it.
type openH264Install struct {
	// path is the verified library, or empty.
	path string
	// problem tells the user why there is none, or it is empty.
	problem string
	// running is true while a goroutine installs the library, and repeat tells it to look
	// again, because the companion or the policy changed.
	running, repeat bool
}

func (m *Manager) setOpenH264Problem(problem string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.openH264.problem = problem
}

// ensureOpenH264 gives the OpenH264 library to the connected companion when it needs
// it. It returns at once, because the download can take minutes, and the policy and the
// first message of a companion must not wait for it.
func (m *Manager) ensureOpenH264() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.shutdown {
		return
	}
	if m.openH264.running {
		m.openH264.repeat = true
		return
	}
	m.openH264.running = true
	m.goLocked(func() {
		for {
			m.installOpenH264(m.ctx)
			m.mu.Lock()
			if !m.openH264.repeat || m.ctx.Err() != nil {
				m.openH264.running = false
				m.mu.Unlock()
				return
			}
			m.openH264.repeat = false
			m.mu.Unlock()
		}
	})
}

// needsOpenH264Locked reports whether comp encodes H.264 only with the library. Only a
// connected companion knows the hardware encoders.
func (m *Manager) needsOpenH264Locked(comp *companionConn) bool {
	if comp == nil || comp.openH264Configured || m.shutdown || m.policy.effective() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		return false
	}
	return m.openH264TargetOS(comp.availability) == "linux" &&
		len(comp.availability.GetHwEncoders()) == 0 && !comp.availability.GetOpenh264Available()
}

func (m *Manager) openH264TargetOS(available *leapmuxv1.ComputerAvailability) string {
	target := strings.TrimSpace(available.GetOs())
	if target == "" {
		target = m.cfg.OpenH264TargetOS
	}
	return strings.ToLower(strings.TrimSpace(target))
}

// openH264Location returns the pinned library for this host and its directory. Each pin
// has its own directory, so a file there needs no second verification.
func (m *Manager) openH264Location() (BinaryPin, string, error) {
	if m.cfg.OpenH264InstallDir == "" {
		return BinaryPin{}, "", errors.New("this account has no home directory for the OpenH264 library")
	}
	dir, err := filepath.Abs(m.cfg.OpenH264InstallDir)
	if err != nil {
		return BinaryPin{}, "", err
	}
	if m.cfg.OpenH264Pin != nil {
		return *m.cfg.OpenH264Pin, filepath.Join(dir, m.cfg.OpenH264Pin.dirName()), nil
	}
	pin, ok := LinuxOpenH264Pin(runtime.GOARCH)
	if !ok {
		return BinaryPin{}, "", fmt.Errorf("no pinned Cisco OpenH264 binary for linux/%s", runtime.GOARCH)
	}
	return pin, filepath.Join(dir, pin.dirName()), nil
}

// isInstalledLibraryFile reports whether path is an existing non-empty regular file.
// Shared libraries such as libopenh264.so are checked without platform executable-extension rules.
func isInstalledLibraryFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// installedOpenH264 returns the library that an earlier process of the Worker installed,
// so the companion starts with it. It downloads nothing.
func (m *Manager) installedOpenH264() string {
	m.mu.Lock()
	path, allowed := m.openH264.path, m.policy.allowOpenH264Download
	m.mu.Unlock()
	if path != "" || !allowed || m.openH264TargetOS(nil) != "linux" {
		return path
	}
	pin, dir, err := m.openH264Location()
	if err != nil {
		return ""
	}
	path = filepath.Join(dir, pin.Name)
	if !isInstalledLibraryFile(path) {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.openH264.path = path
	return path
}

// installOpenH264 downloads the library only when the companion needs it and the policy
// permits the download. The companion then gets the path without a restart, so its
// sessions continue.
func (m *Manager) installOpenH264(ctx context.Context) {
	m.mu.Lock()
	comp, needed, allowed := m.companion, m.needsOpenH264Locked(m.companion), m.policy.allowOpenH264Download
	m.mu.Unlock()
	switch {
	case !needed:
		return
	case !allowed:
		m.setOpenH264Problem("no Linux hardware H.264 encoder detected and allow_openh264_download is disabled")
		return
	}
	pin, dir, err := m.openH264Location()
	if err != nil {
		m.setOpenH264Problem(err.Error())
		return
	}
	path := filepath.Join(dir, pin.Name)
	if !isInstalledLibraryFile(path) {
		if _, err := InstallBinary(ctx, InstallOptions{Dir: dir, Pin: pin, HTTPClient: m.cfg.OpenH264HTTPClient}); err != nil {
			m.setOpenH264Problem(err.Error())
			slog.Warn("computer: on-demand OpenH264 download failed", "error", err)
			return
		}
		m.recordAudit(ctx, auditEntry{
			actor:  Actor{Kind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_SYSTEM, ID: "worker"},
			event:  leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_POLICY_CHANGE,
			detail: "Installed the OpenH264 video encoder of Cisco",
		})
	}
	if err := m.configureOpenH264(ctx, comp, path); err != nil {
		m.setOpenH264Problem(err.Error())
		slog.Warn("computer: the companion did not accept the OpenH264 library", "error", err)
	}
}

func (m *Manager) configureOpenH264(ctx context.Context, comp *companionConn, path string) error {
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	m.mu.Lock()
	policy := m.policy
	// The consent, the policy and the companion can change during the download.
	current := comp == m.companion && m.needsOpenH264Locked(comp) && policy.allowOpenH264Download
	m.mu.Unlock()
	if !current {
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, m.nativeCallTimeout)
	defer cancel()
	if err := comp.sendPolicy(callCtx, policy.panicHotkey, path); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	comp.openH264Configured = true
	m.openH264.path = path
	m.openH264.problem = ""
	return nil
}

// sendPolicy returns after the companion applied the policy. An empty openH264Path
// keeps the present library.
func (c *companionConn) sendPolicy(ctx context.Context, hotkey, openH264Path string) error {
	reply, err := c.call(ctx, policyRequest(hotkey, openH264Path))
	if err == nil && reply.GetUpdatePolicyResp() == nil {
		err = errors.New("the companion did not confirm the Computer Use policy")
	}
	return err
}
