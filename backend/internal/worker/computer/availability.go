package computer

import (
	"context"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/pathutil"
)

// availabilityTimeout limits the wait for the present availability. The companion serves
// one request at a time, and the start of a capture takes longer than this.
const availabilityTimeout = time.Second

// Availability returns the Worker's Computer Use capability and policy snapshot. It asks
// the companion each time, because a user changes a permission while the companion
// runs. Without an answer, the last known value applies.
func (m *Manager) Availability(ctx context.Context) *leapmuxv1.ComputerAvailability {
	m.mu.Lock()
	comp := m.companion
	m.mu.Unlock()
	if comp != nil {
		m.refreshAvailability(ctx, comp)
	}

	m.mu.Lock()
	pol := m.policy
	comp = m.companion
	openH264, problem := m.openH264, ""
	var reported *leapmuxv1.ComputerAvailability
	if comp != nil {
		reported = comp.availability
		if !comp.openH264Configured {
			openH264.path = "" // The companion reports the library that it started with.
		}
	} else if pol.effective() != leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		problem = m.companionProblemLocked()
		if m.supervision.blocked {
			// The user can have installed the companion, or changed the host.
			m.supervision.blocked = false
			m.wakeSupervisor()
		}
	}
	m.mu.Unlock()

	host := m.cfg.BaseAvailability
	if host == nil {
		host = hostAvailabilityBase()
	} else {
		host = proto.CloneOf(host)
	}
	avail := host
	if reported != nil {
		avail = proto.CloneOf(reported)
		avail.CompanionConnected = true
		avail.CompanionInstalled = true
	} else {
		avail.CompanionConnected = false
	}
	if problem != "" && problem != avail.GetPhysicalUnavailableReason() && avail.GetCompanionInstalled() && !slices.Contains(avail.Diagnostics, problem) {
		avail.Diagnostics = append(avail.Diagnostics, problem)
	}
	if openH264.path != "" && isInstalledLibraryFile(openH264.path) {
		avail.Openh264Available = true
	}
	if openH264.problem != "" && !avail.Openh264Available && len(avail.HwEncoders) == 0 {
		avail.Diagnostics = append(avail.Diagnostics, openH264.problem)
	}
	avail.WorkerHasMacosTccWarning = host.GetWorkerHasMacosTccWarning()
	avail.EffectivePolicy = pol.effective()
	avail.LocalOptInCeiling = pol.localCeiling
	avail.Openh264DownloadAllowed = pol.allowOpenH264Download
	if avail.GetLinuxInputSetup() != nil && m.cfg.LinuxInputSetup != nil {
		avail.LinuxInputSetup = m.cfg.LinuxInputSetup(m.cfg.DataDir)
	}
	avail.EnableCommand = enableCommand(m.cfg.DataDir)
	return avail
}

// enableCommand returns the command that changes the policy of the Worker in dataDir,
// without the options that a client appends.
// Without the directory, the command can change another Worker of the account.
func enableCommand(dataDir string) string {
	args := []string{"daemon", "worker", "computer", "enable"}
	if dataDir != "" {
		own := pathutil.CanonicalizeAbsent(dataDir)
		standard := internalconfig.ExpandHome(accountpaths.DataDir(os.Getenv, lifecycle.RoleWorker.String()))
		if !pathutil.SamePath(own, pathutil.CanonicalizeAbsent(standard)) {
			args = append(args, "--data-dir", dataDir)
		}
	}
	return shellquote.ForOS(runtime.GOOS).Command("leapmux", args...)
}

func (m *Manager) refreshAvailability(ctx context.Context, comp *companionConn) {
	callCtx, cancel := context.WithTimeout(ctx, availabilityTimeout)
	defer cancel()
	reply, err := comp.call(callCtx, &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_GetAvailability{
		GetAvailability: &computeripcv1.GetAvailabilityRequest{},
	}})
	available := reply.GetGetAvailabilityResp().GetAvailability()
	if err != nil || available == nil {
		slog.Debug("computer: keep the last availability of the companion", "error", err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	comp.availability = available
}
