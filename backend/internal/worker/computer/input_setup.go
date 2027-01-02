package computer

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/accountpaths"
)

// A local enable can ask before the companion connects. A one-shot check
// then runs in the Worker session, which can differ from the CLI's SSH session.
func (m *Manager) localAvailability() *v1.ComputerAvailability {
	a := m.Availability(m.ctx)
	if !a.CompanionConnected && a.CompanionInstalled && a.EffectivePolicy != v1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF && m.cfg.BaseAvailability == nil && LinuxKeyboardUnreadable(m.ctx) {
		a.LinuxInputSetup = &v1.LinuxInputSetup{}
	}
	return a
}

// LinuxKeyboardUnreadable uses the same keyboard and local X11 checks as
// the native session. The helper never starts a session in diagnostics mode.
func LinuxKeyboardUnreadable(ctx context.Context) bool {
	if runtime.GOOS != "linux" || accountpaths.InTestBinary() || os.Getenv("DISPLAY") == "" || os.Getenv("WAYLAND_DISPLAY") != "" || strings.EqualFold(os.Getenv("XDG_SESSION_TYPE"), "wayland") {
		return false
	}
	helper := LocateCompanionBinary()
	if !CanStartCompanion(helper) {
		return false
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probe, helper, "--diagnostics").Output()
	var answer struct {
		Missing bool `json:"linux_keyboard_unreadable"`
	}
	return err == nil && json.Unmarshal(output, &answer) == nil && answer.Missing
}
