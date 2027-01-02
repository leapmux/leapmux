//go:build linux

package servicelaunch

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/lifecycle"
)

// systemdManager maintains one systemd definition: a USER service
// integrated with the graphical-session lifecycle for login startup, or
// a system service with User= and Group= for boot startup.
type systemdManager struct {
	sessions     SessionMonitor
	sudo         sudoRunner
	runSystemctl func(ctx context.Context, args []string, user bool, escalated bool) ([]byte, error)
	readFile     func(path string) ([]byte, error)
	writeFile    func(context.Context, LaunchSpec, string, []byte) error
	remove       func(context.Context, LaunchSpec, string) error
	groupOf      func(accountName string) string
}

func newSystemdManager() *systemdManager {
	return &systemdManager{
		sessions:     newLinuxSessionMonitor(),
		sudo:         runSudo,
		runSystemctl: runSystemctlCommand,
		readFile:     os.ReadFile,
		writeFile:    publishNativeDefinition,
		remove:       removeNativeDefinition,
		groupOf:      primaryGroupOf,
	}
}

// runSystemctlCommand executes systemctl directly -- user-scoped for a
// login service, escalated for a system one. No shell string is built.
func runSystemctlCommand(ctx context.Context, args []string, user, escalated bool) ([]byte, error) {
	path := "/usr/bin/systemctl"
	if escalated {
		path = "/usr/bin/sudo"
		args = append([]string{"/usr/bin/systemctl"}, args...)
	}
	full := append(slices.Clone(args), "--no-ask-password")
	if user {
		full = append(full, "--user")
	}
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, path, full...)
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return out.Bytes(), systemctlFailure(args, user, out.String(), err)
	}
	return out.Bytes(), nil
}

// systemctlFailure describes a failed systemctl command. A shell that sudo or
// su opened has no login session of its own, so systemctl --user cannot reach
// the service manager of the account. The output of systemctl names only the
// bus, so the hint says what the person can do.
func systemctlFailure(args []string, user bool, output string, cause error) error {
	err := fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), cause, strings.TrimSpace(output))
	if user && strings.Contains(output, "Failed to connect to") && strings.Contains(output, "bus") {
		return withHints(err, "log in to the account directly, for example with ssh, because a shell from sudo or su cannot reach the login services of the account")
	}
	return err
}

// primaryGroupOf states the account's primary group for the system
// unit's Group=, using the operating system account database.
func primaryGroupOf(accountName string) string {
	account, err := user.Lookup(accountName)
	if err != nil {
		return ""
	}
	return account.Gid
}

// unitName derives the unit's name from the instance identity.
func systemdUnitName(spec LaunchSpec) string {
	return fmt.Sprintf("leapmux-%s-%s", spec.Mode, spec.InstanceID)
}

// definitionPath identifies the unit file: ~/.config/systemd/user for a
// login service, /etc/systemd/system for a boot one.
func (m *systemdManager) definitionPath(spec LaunchSpec) (string, error) {
	name := systemdUnitName(spec) + ".service"
	switch spec.Startup {
	case lifecycle.StartupLogin:
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("servicelaunch: the account's home directory: %w", err)
		}
		return filepath.Join(home, ".config", "systemd", "user", name), nil
	case lifecycle.StartupBoot:
		return filepath.Join("/etc", "systemd", "system", name), nil
	default:
		return "", fmt.Errorf("servicelaunch: unknown startup kind %s", spec.Startup)
	}
}

// definitionUnit renders the unit. Enable uses `systemctl enable`
// WITHOUT --now, so nothing starts during configuration; the unit
// itself integrates with graphical-session.target for login mode.
func (m *systemdManager) definitionUnit(spec LaunchSpec) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "[Unit]\n")
	fmt.Fprintf(&b, "Description=LeapMux %s (%s startup)\n", spec.Mode, spec.Startup)
	if spec.Startup == lifecycle.StartupLogin {
		// The login service's lifetime follows the graphical session:
		// it starts when the desktop does and ends with the last one.
		fmt.Fprintf(&b, "After=graphical-session.target\n")
	}
	fmt.Fprintf(&b, "\n[Service]\n")
	fmt.Fprintf(&b, "Type=simple\n")
	fmt.Fprintf(&b, "WorkingDirectory=%s\n", quoteSystemdValue(spec.WorkingDirectory))
	if spec.Startup == lifecycle.StartupBoot {
		fmt.Fprintf(&b, "User=%s\n", quoteSystemdValue(spec.AccountName))
		fmt.Fprintf(&b, "Group=%s\n", quoteSystemdValue(m.groupOf(spec.AccountName)))
	}
	args := append([]string{spec.Executable}, spec.RunArguments()...)
	fmt.Fprintf(&b, "ExecStart=%s\n", quoteSystemdCommand(args))
	// No Restart: a local process failure stays visible through status
	// until the user restarts it, and nothing fights `stop`.
	fmt.Fprintf(&b, "Restart=no\n")
	// Only the process of LeapMux gets SIGTERM, and it stops its agents and
	// terminals in order. By default, systemd sends SIGTERM to them at the same
	// moment, and an agent that ends by itself in its work looks like a crash.
	// When LeapMux ended, systemd kills what is still there at once. Otherwise
	// one program that ignores SIGTERM holds up the stop until TimeoutStopSec.
	fmt.Fprintf(&b, "KillMode=mixed\n")
	// systemd sends SIGKILL when a service outlives TimeoutStopSec after
	// SIGTERM, so a shutdown that hangs cannot stall a stop, a logout, or a
	// system shutdown. A unit-less value is in seconds (`man systemd.service`).
	fmt.Fprintf(&b, "TimeoutStopSec=%d\n", int(lifecycle.ShutdownTimeout/time.Second))
	fmt.Fprintf(&b, "\n[Install]\n")
	if spec.Startup == lifecycle.StartupLogin {
		fmt.Fprintf(&b, "WantedBy=graphical-session.target\n")
	} else {
		fmt.Fprintf(&b, "WantedBy=multi-user.target\n")
	}
	return b.Bytes()
}

// quoteSystemdCommand renders the ExecStart argv: the executable plus
// each argument, quoted when it holds spaces or metacharacters.
func quoteSystemdCommand(args []string) string {
	out := make([]string, 0, len(args))
	for _, arg := range args {
		out = append(out, quoteSystemdValue(strings.ReplaceAll(arg, "$", "$$")))
	}
	return strings.Join(out, " ")
}

// quoteSystemdValue quotes one value the unit file cannot hold bare.
func quoteSystemdValue(value string) string {
	value = strings.NewReplacer("%", "%%", "\n", `\n`, "\r", `\r`, "\t", `\t`, `\`, `\\`, `"`, `\"`).Replace(value)
	if value == "" || strings.ContainsAny(value, " \t\"'\\$%") {
		return `"` + value + `"`
	}
	return value
}

func (m *systemdManager) Inspect(ctx context.Context, spec LaunchSpec) (NativeStatus, error) {
	path, err := m.definitionPath(spec)
	if err != nil {
		return NativeStatus{}, err
	}
	data, readErr := m.readFile(path)
	if readErr != nil && !os.IsNotExist(readErr) {
		return NativeStatus{}, readErr
	}
	status := NativeStatus{
		Installed:         readErr == nil,
		DefinitionMatches: readErr == nil && bytes.Equal(data, m.definitionUnit(spec)),
		State:             "installed",
	}
	user := spec.Startup == lifecycle.StartupLogin
	out, runErr := m.runSystemctl(ctx, []string{"show", systemdUnitName(spec) + ".service", "--no-pager", "--property=LoadState", "--property=ActiveState", "--property=UnitFileState", "--property=MainPID", "--property=FragmentPath", "--property=NeedDaemonReload", "--property=Result", "--property=ExecMainCode", "--property=ExecMainStatus"}, user, false)
	if runErr != nil {
		return NativeStatus{}, runErr
	}
	properties := nativeProperties(out)
	// After a failed start, systemd keeps the failure even after the unit
	// file is removed. It then reports no UnitFileState.
	if properties["LoadState"] == "not-found" && (properties["ActiveState"] == "inactive" || properties["ActiveState"] == "failed") {
		status.State, status.DefinitionMatches = "not installed", false
		return status, nil
	}
	if properties["LoadState"] == "" || properties["ActiveState"] == "" || properties["UnitFileState"] == "" {
		return NativeStatus{}, fmt.Errorf("systemd did not return the unit's complete state")
	}
	status.State = properties["ActiveState"]
	status.Running = status.State == "active" || status.State == "activating" || status.State == "deactivating"
	status.DefinitionMatches = status.DefinitionMatches && properties["LoadState"] == "loaded" && properties["UnitFileState"] == "enabled" && properties["NeedDaemonReload"] == "no" && properties["FragmentPath"] == path
	if result := properties["Result"]; result != "" && result != "success" {
		status.Failure = fmt.Sprintf("- systemd result: %s\n- process code: %s\n- process status: %s", result, properties["ExecMainCode"], properties["ExecMainStatus"])
		if spec.Startup == lifecycle.StartupBoot && result == "exit-code" && properties["ExecMainStatus"] == "203" {
			status.Failure += "\nsystemd could not execute the program (203/EXEC). Check the path and execute permissions."
			if spec.Executable != "/usr/local/bin/leapmux" {
				status.Failure += "\n" + bootInstallHint(spec.Executable)
			}
		}
	}
	if pid := properties["MainPID"]; pid != "" {
		status.PID, err = strconv.Atoi(pid)
		if err != nil {
			return NativeStatus{}, fmt.Errorf("systemd returned an invalid process identifier")
		}
	}
	return status, nil
}

// A system service can be unable to execute even a Homebrew symlink in a home directory.
func bootInstallHint(program string) string {
	const destination = "/usr/local/bin/leapmux"
	const why = "SELinux can block a boot service in a home directory. If the audit log confirms this, install LeapMux outside it. "
	const next = "\nRun enable again with " + destination + " and the same options."
	if strings.Contains(program, "/.linuxbrew/") || strings.Contains(program, "/Homebrew/") {
		command := shellquote.POSIX.Command("sudo", "install", "-o", "root", "-g", "root", "-m", "0755", program, destination)
		return why + "This replaces " + destination + ". Repeat the copy after each Homebrew upgrade.\n" + command + next
	}
	return why + "This replaces " + destination + " and lmx. Use the same commands for updates.\n" +
		"curl -fsSL https://leapmux.dev/install.sh | sudo env LEAPMUX_INSTALL_DIR=/usr/local/bin sh" + next
}

func (m *systemdManager) Install(ctx context.Context, spec LaunchSpec) error {
	if err := ValidateLaunchSpec(spec); err != nil {
		return err
	}
	path, err := m.definitionPath(spec)
	if err != nil {
		return err
	}
	if _, err := spec.LoadEnvironment(); err != nil {
		return err
	}
	if err := m.checkPrerequisites(ctx, spec); err != nil {
		return err
	}
	if err := m.writeFile(ctx, spec, path, m.definitionUnit(spec)); err != nil {
		return fmt.Errorf("servicelaunch: write the definition: %w", err)
	}
	// enable WITHOUT --now: configuration never starts the service.
	// Reload after publication so the manager sees the complete definition.
	user := spec.Startup == lifecycle.StartupLogin
	if _, err := m.runSystemctl(ctx, commandsForSystemd(spec).reload, user, !user); err != nil {
		return err
	}
	_, err = m.runSystemctl(ctx, commandsForSystemd(spec).enable, user, !user)
	return err
}

func (m *systemdManager) Start(ctx context.Context, spec LaunchSpec) error {
	if err := ValidateLaunchSpec(spec); err != nil {
		return err
	}
	if _, err := spec.LoadEnvironment(); err != nil {
		return err
	}
	user := spec.Startup == lifecycle.StartupLogin
	if _, err := m.runSystemctl(ctx, commandsForSystemd(spec).reload, user, !user); err != nil {
		return err
	}
	_, err := m.runSystemctl(ctx, commandsForSystemd(spec).start, user, !user)
	return err
}

func (m *systemdManager) Stop(ctx context.Context, spec LaunchSpec) error {
	user := spec.Startup == lifecycle.StartupLogin
	// The service stays ENABLED: the definition answers the next login
	// or boot, only the running instance ends.
	_, err := m.runSystemctl(ctx, []string{"stop", systemdUnitName(spec)}, user, !user)
	return err
}

func (m *systemdManager) Remove(ctx context.Context, spec LaunchSpec) error {
	user := spec.Startup == lifecycle.StartupLogin
	if _, err := m.runSystemctl(ctx, commandsForSystemd(spec).disable, user, !user); err != nil {
		return err
	}
	path, err := m.definitionPath(spec)
	if err != nil {
		return err
	}
	if err := m.remove(ctx, spec, path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("servicelaunch: remove the definition: %w", err)
	}
	_, err = m.runSystemctl(ctx, commandsForSystemd(spec).reload, user, !user)
	return err
}

func (m *systemdManager) Diagnose(ctx context.Context, spec LaunchSpec) ([]string, error) {
	user := spec.Startup == lifecycle.StartupLogin
	notes := []string{systemdUnitName(spec) + ".service"}
	if out, err := m.runSystemctl(ctx, []string{"status", systemdUnitName(spec), "--no-pager", "-l"}, user, false); err == nil {
		notes = append(notes, systemdFirstLines(string(out), 12)...)
	} else {
		notes = append(notes, "systemctl status failed: "+err.Error())
	}
	return notes, nil
}

// systemdFirstLines limits a diagnostic excerpt.
func systemdFirstLines(text string, n int) []string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return lines
}

var _ StartPreparer = (*systemdManager)(nil)

type systemdCommands struct {
	disable, reload, enable, start []string
}

func commandsForSystemd(spec LaunchSpec) systemdCommands {
	unit := systemdUnitName(spec)
	return systemdCommands{disable: []string{"disable", unit}, reload: []string{"daemon-reload"}, enable: []string{"enable", unit}, start: []string{"start", unit}}
}

func (m *systemdManager) PrepareStart(ctx context.Context, p StartPreparation) (PreparedStart, error) {
	if !p.Configure && p.Desired.Startup == lifecycle.StartupLogin {
		// A manual start of an installed unit needs a graphical login.
		// Only installation depends on the desktop activating the target.
		sessions, err := m.sessions.Sessions(ctx, AccountRef{ID: p.Desired.AccountID, Name: p.Desired.AccountName})
		if err != nil {
			return nil, err
		}
		if stop, _ := LastSessionRule(sessions, nil); stop {
			return nil, withHints(ErrLoginStartupUnavailable, bootStartupHint)
		}
	} else if err := m.checkPrerequisites(ctx, p.Desired); err != nil {
		return nil, err
	}
	var commands [][]string
	if p.Configure && p.Previous != nil && p.Previous.Startup == lifecycle.StartupBoot && p.Desired.Startup != p.Previous.Startup {
		old := *p.Previous
		path, err := m.definitionPath(old)
		if err != nil {
			return nil, err
		}
		def, err := commandsForDefinition(old, path)
		if err != nil {
			return nil, err
		}
		c := commandsForSystemd(old)
		commands = append(commands, systemctlBoot(c.disable), def.remove, systemctlBoot(c.reload))
	}
	if p.Desired.Startup == lifecycle.StartupBoot {
		c := commandsForSystemd(p.Desired)
		if p.Configure {
			path, err := m.definitionPath(p.Desired)
			if err != nil {
				return nil, err
			}
			def, err := commandsForDefinition(p.Desired, path)
			if err != nil {
				return nil, err
			}
			commands = append(commands, def.install, def.rename, systemctlBoot(c.reload), systemctlBoot(c.enable))
		}
		commands = append(commands, systemctlBoot(c.reload), systemctlBoot(c.start))
	}
	prepared := *m
	u, err := prepareUnixStart(ctx, p, &prepared, commands, m.sudo)
	if err != nil {
		return nil, err
	}
	prepared.runSystemctl = func(ctx context.Context, args []string, user, elevated bool) ([]byte, error) {
		if !elevated {
			return m.runSystemctl(ctx, args, user, false)
		}
		out, err := u.execute(ctx, systemctlBoot(args))
		if err != nil {
			return out, fmt.Errorf("systemctl %s: %w: %s", args[0], err, out)
		}
		return out, nil
	}
	prepared.writeFile = func(ctx context.Context, spec LaunchSpec, path string, data []byte) error {
		if spec.Startup == lifecycle.StartupLogin {
			return m.writeFile(ctx, spec, path, data)
		}
		return u.publish(ctx, spec, path, data)
	}
	prepared.remove = func(ctx context.Context, spec LaunchSpec, path string) error {
		if spec.Startup == lifecycle.StartupLogin {
			return m.remove(ctx, spec, path)
		}
		return u.remove(ctx, spec, path)
	}
	return u, nil
}

func systemctlBoot(args []string) []string {
	return append(append([]string{"/usr/bin/systemctl"}, args...), "--no-ask-password")
}

// bootStartupHint is the next step when login startup is not available.
const bootStartupHint = "start LeapMux when the computer starts instead: add --startup=boot"

// CheckLoginStartup requires an active graphical session, because the unit of
// a login service starts and stops with graphical-session.target.
func (m *systemdManager) CheckLoginStartup(ctx context.Context) error {
	out, err := m.runSystemctl(ctx, []string{"show", "graphical-session.target", "--property=LoadState", "--property=ActiveState"}, true, false)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return withHints(fmt.Errorf("%w, and LeapMux cannot verify graphical-session.target; choose boot startup for headless use: %w", ErrLoginStartupUnavailable, err), bootStartupHint)
	}
	properties := nativeProperties(out)
	if properties["LoadState"] != "loaded" || properties["ActiveState"] != "active" {
		return withHints(fmt.Errorf("%w, and graphical-session.target is not active; choose boot startup for headless use", ErrLoginStartupUnavailable), bootStartupHint)
	}
	return nil
}

func (m *systemdManager) checkPrerequisites(ctx context.Context, spec LaunchSpec) error {
	if spec.Startup == lifecycle.StartupLogin {
		return m.CheckLoginStartup(ctx)
	}
	if spec.Startup == lifecycle.StartupBoot && m.groupOf(spec.AccountName) == "" {
		return fmt.Errorf("cannot resolve the selected account's primary group")
	}
	return nil
}
