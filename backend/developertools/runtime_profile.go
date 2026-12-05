package developertools

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

type shelldiscoveryProfileProbe struct {
	executable string
	args       []string
	env        []string
}

func (h *Host) discoverRuntimeProfile(ctx context.Context, account Account, p *shellProfile) {
	inst := p.installation
	family := inst.GetShell()
	probe := shelldiscoveryProfileProbe{executable: inst.Executable, env: []string{"HOME=" + account.Home, "USERPROFILE=" + account.Home}}
	switch family {
	case pb.SetupShell_SETUP_SHELL_NUSHELL:
		probe.args = []string{"--no-config-file", "--commands", "print $nu.config-path"}
	case pb.SetupShell_SETUP_SHELL_POWERSHELL:
		probe.args = []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", "[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false); [Console]::WriteLine($PROFILE.CurrentUserAllHosts)"}
	default:
		return
	}
	for _, key := range []string{"SystemRoot", "WINDIR", "XDG_CONFIG_HOME", "LOCALAPPDATA", "APPDATA"} {
		if value := h.config.Getenv(key); filepath.IsAbs(value) {
			probe.env = append(probe.env, key+"="+value)
		}
	}
	probeProfile := h.probeProfile
	if probeProfile == nil {
		probeProfile = trustedProfileProbe
	}
	path := probeProfile(ctx, account, &probe)
	if path == "" && family == pb.SetupShell_SETUP_SHELL_POWERSHELL {
		path = standardPowerShellProfile(account, inst.Executable)
	}
	if !utf8.ValidString(path) || !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\r\n\x00") {
		return
	}
	if family == pb.SetupShell_SETUP_SHELL_NUSHELL {
		p.scriptDir = filepath.Dir(path)
		p.loader = "use " + quoteNuPath(filepath.Join(p.scriptDir, "leapmux-completion.nu")) + " *"
		// A default probe does not establish what a custom --config invocation loads.
		// The OS login shell runs the registered executable without such arguments.
		if !samePath(account.LoginShell, inst.Executable) {
			return
		}
	}
	inst.InteractiveProfile = path
	inst.ProfileResolved = true
	p.reason = ""
}

func trustedProfileProbe(ctx context.Context, account Account, probe *shelldiscoveryProfileProbe) string {
	path, err := filepath.EvalSymlinks(probe.executable)
	if err != nil || !systemSourceTrusted(path) {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, probe.args...)
	cmd.Dir = account.Home
	cmd.Env = probe.env
	cmd.WaitDelay = time.Second
	var stdout scriptOutput
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return ""
	}
	return strings.TrimRight(stdout.buffer.String(), "\r\n")
}

// Nushell accepts Unicode directly. Its escape syntax is different from Go's.
func quoteNuPath(path string) string {
	return `"` + strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		"\n", `\n`,
		"\r", `\r`,
		"\t", `\t`,
	).Replace(path) + `"`
}
