package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/execfile"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/worker/computer"
	"github.com/leapmux/leapmux/internal/worker/config"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// newWorkerComputerCommand builds `leapmux daemon worker computer`.
func newWorkerComputerCommand(deps modeDependencies) *cobra.Command {
	group := cli.Group("computer", "Install, check, and opt in or out of Computer Use on this Worker")
	group.Long = `Install, check, and opt in or out of Computer Use on this Worker.

Computer Use is disabled by default (OFF), for the physical desktop and for a
virtual one. Only local host commands can raise the local opt-in ceiling
("enable --mode observe|control") or lower it back to OFF ("disable"). When the
Worker runs, enable and disable send a live policy reload over the Worker's
host-only local IPC socket.

Without --data-dir, a command acts on the Worker that runs on this machine, and
prints its data directory. This can be the Worker of "leapmux up", of LeapMux
Desktop, or of "leapmux daemon worker", or one that runs from another data
directory. When more than one Worker runs, "enable" and "check" stop and list
them, and "disable" turns Computer Use off in each one.`
	group.AddCommand(
		newWorkerComputerInstallCommand(deps),
		newWorkerComputerCheckCommand(),
		newWorkerComputerEnableCommand(),
		newWorkerComputerDisableCommand(),
	)
	return group
}

func newWorkerComputerLeaf(leaf cli.Leaf, own func(*pflag.FlagSet), run func(*cli.Invocation, workerDirectory) (any, error)) *cobra.Command {
	var flags *config.Flags
	leaf.Flags = func(fs *pflag.FlagSet) {
		flags = config.NewFlags(config.LoadOptions{CLIFlags: instanceSelectionFlags})
		flags.Register(fs)
		if own != nil {
			own(fs)
		}
	}
	leaf.Run = func(inv *cli.Invocation) (any, error) {
		cfg, err := flags.Load(inv.Command.Flags())
		if err != nil {
			return nil, err
		}
		return run(inv, workerDirectoryOf(inv.Command.Flags(), cfg))
	}
	return cli.NewLeaf(leaf)
}

// companionEnvironment is the variable that gives the Worker the path of the companion.
const companionEnvironment = "LEAPMUX_COMPUTER_BIN"

// companionIn returns the companion that an install put into dir, or "" when dir holds
// none that this system can start.
func companionIn(dir string) string {
	path := filepath.Join(dir, computer.DefaultCompanionBinaryName())
	if runtime.GOOS == "darwin" {
		path = filepath.Join(dir, computer.MacOSCompanionBundleName, "Contents", "MacOS", computer.DefaultCompanionBinaryName())
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || !computer.CanStartCompanion(path) {
		return ""
	}
	return path
}

// bareCompanionHint returns the command that makes a companion of an executable
// that the Worker does not start.
func bareCompanionHint(path string) string {
	return fmt.Sprintf("the Worker does not start %s, because it is not in LeapMux Computer Use.app; build the app with `leapmux daemon worker computer install --source %s`",
		path, shellquote.ForOS(runtime.GOOS).Quote(path))
}

type workerComputerInstallResult struct {
	Executable string `json:"executable"`
	Source     string `json:"source,omitempty"`
	// WorkerEnvironment is the variable that the Worker needs to find an executable
	// outside the default directory.
	WorkerEnvironment string `json:"worker_environment,omitempty"`
	LaunchAgentPath   string `json:"launch_agent_path,omitempty"`
	UserUnitPath      string `json:"user_unit_path,omitempty"`
	// NotifiedDataDirs lists the running Workers that look for the companion again.
	NotifiedDataDirs []string `json:"notified_data_dirs,omitempty"`
	Diagnostics      []string `json:"diagnostics,omitempty"`
}

func (r workerComputerInstallResult) QuietLines() []string { return []string{r.Executable} }

func (r workerComputerInstallResult) RenderText(w io.Writer) error {
	lines := []string{"Installed leapmux-computer-use at " + r.Executable}
	if r.WorkerEnvironment != "" {
		lines = append(lines, "The Worker does not look in this directory. Set "+r.WorkerEnvironment+" in the environment of the Worker, and restart it.")
	}
	if r.UserUnitPath != "" {
		lines = append(lines, "Wrote "+r.UserUnitPath+". This command does not start or enable the unit.")
	}
	if r.LaunchAgentPath != "" {
		lines = append(lines, "Wrote "+r.LaunchAgentPath+". This command does not load the agent. Load it with: "+
			shellquote.ForOS(runtime.GOOS).Command("launchctl", "bootstrap", fmt.Sprintf("gui/%d", os.Getuid()), r.LaunchAgentPath))
	}
	for _, dataDir := range r.NotifiedDataDirs {
		lines = append(lines, "The running Worker in "+dataDir+" looked for the companion again. It starts this one if Computer Use is on and no companion runs. A companion that already runs keeps its version until you restart the Worker.")
	}
	for _, d := range r.Diagnostics {
		lines = append(lines, "note: "+d)
	}
	return writeSafeLines(w, lines...)
}

// writeSafeLines prints lines without the control characters that a path can hold.
func writeSafeLines(w io.Writer, lines ...string) error {
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, termsanitize.SingleLine(line)); err != nil {
			return err
		}
	}
	return nil
}

// workerComputerInstallFlags holds the flags of `install`.
type workerComputerInstallFlags struct {
	dir, source, url, sha256, launchAgentDir string
	bzip2, launchAgent, userUnit             bool
}

func (f *workerComputerInstallFlags) register(fs *pflag.FlagSet) {
	fs.StringVar(&f.dir, "dir", "", "target directory for leapmux-computer-use (default: LeapMux cache directory, where each Worker looks)")
	fs.StringVar(&f.source, "source", "", "copy an existing local leapmux-computer-use executable into the target directory")
	fs.StringVar(&f.url, "url", "", "optional verified download URL for a pinned leapmux-computer-use binary (requires --sha256)")
	fs.StringVar(&f.sha256, "sha256", "", "expected SHA-256 hex digest for --url")
	fs.BoolVar(&f.bzip2, "bzip2", false, "decompress --url payload as bzip2")
	fs.BoolVar(&f.userUnit, "systemd-user-unit", false, "on Linux, write the per-user graphical session unit without starting or enabling it")
	fs.BoolVar(&f.launchAgent, "launch-agent", false, "on macOS, write a per-user Aqua LaunchAgent plist for the staged companion app")
	fs.StringVar(&f.launchAgentDir, "launch-agent-dir", "", "override LaunchAgents directory for --launch-agent (default: ~/Library/LaunchAgents)")
}

// validate refuses each flag that the install would ignore, before it writes anything.
func (f *workerComputerInstallFlags) validate(inv *cli.Invocation) error {
	for _, name := range []string{"dir", "source", "url", "sha256", "launch-agent-dir"} {
		if inv.Changed(name) && strings.TrimSpace(inv.Command.Flags().Lookup(name).Value.String()) == "" {
			return cli.Usagef("--%s is empty", name)
		}
	}
	switch {
	case f.userUnit && runtime.GOOS != "linux":
		return cli.Usagef("--systemd-user-unit requires Linux")
	case f.launchAgent && runtime.GOOS != "darwin":
		return cli.Usagef("--launch-agent requires macOS")
	case f.launchAgentDir != "" && !f.launchAgent:
		return cli.Usagef("--launch-agent-dir requires --launch-agent")
	case f.source != "" && f.url != "":
		return cli.Usagef("--source and --url exclude each other")
	case f.url != "" && f.sha256 == "":
		return cli.Usagef("--url requires --sha256")
	case f.url == "" && (f.sha256 != "" || f.bzip2):
		return cli.Usagef("--sha256 and --bzip2 require --url")
	}
	return nil
}

func newWorkerComputerInstallCommand(deps modeDependencies) *cobra.Command {
	var flags workerComputerInstallFlags
	return newWorkerComputerLeaf(cli.Leaf{
		Use:     "install",
		Short:   "Install or verify the leapmux-computer-use companion binary",
		Mutates: true,
		Examples: []cli.Example{
			{Command: "leapmux daemon worker computer install"},
			{Command: "leapmux daemon worker computer install --source ./target/release/leapmux-computer-use"},
		},
	}, flags.register, func(inv *cli.Invocation, directory workerDirectory) (any, error) {
		if err := flags.validate(inv); err != nil {
			return nil, err
		}
		result, err := installWorkerComputerCompanion(inv.Context, &flags, deps.browserHTTPClient)
		if err != nil {
			return nil, err
		}
		if err := flags.writeSessionService(&result, directory); err != nil {
			return nil, err
		}
		if result.WorkerEnvironment == "" {
			notifyWorkersOfCompanion(inv.Context, directory, &result)
		}
		return result, nil
	})
}

// notifyWorkersOfCompanion makes each running Worker look for the companion again, or only
// the one of a chosen directory. A Worker that could not start one waits for that. The
// companion is installed already, so a Worker that the command cannot find, or that does
// not answer, gives a note and not an error.
func notifyWorkersOfCompanion(ctx context.Context, directory workerDirectory, result *workerComputerInstallResult) {
	workers, err := localWorkers(directory.path)
	if directory.chosen {
		workers = workers[:1]
	} else if err != nil {
		result.Diagnostics = append(result.Diagnostics, fmt.Sprintf("cannot find each Worker on this machine: %v; restart each running Worker that this command does not list", err))
	}
	for _, worker := range workers {
		if worker.probeErr == nil && !worker.running {
			continue
		}
		err := worker.probeErr
		if err == nil {
			_, err = reloadComputerPolicy(ctx, worker.dataDir, false)
		}
		if err != nil {
			result.Diagnostics = append(result.Diagnostics, fmt.Sprintf("the Worker in %s does not know of the new companion: %v; restart that Worker if it runs", worker.dataDir, err))
			continue
		}
		result.NotifiedDataDirs = append(result.NotifiedDataDirs, worker.dataDir)
	}
}

// installWorkerComputerCompanion puts the companion into the target directory. With
// neither --source nor --url, it finds an installed one.
func installWorkerComputerCompanion(ctx context.Context, flags *workerComputerInstallFlags, httpClient *http.Client) (workerComputerInstallResult, error) {
	var result workerComputerInstallResult
	targetDir := computer.DefaultCompanionInstallDir()
	if targetDir == "" && flags.dir == "" {
		return result, cli.Usagef("this account has no home directory, so give the target directory with --dir")
	}
	if flags.dir != "" {
		dir, err := absolutePath(flags.dir)
		if err != nil {
			return result, err
		}
		targetDir = dir
	}
	binName := computer.DefaultCompanionBinaryName()
	switch {
	case flags.source != "":
		source, err := absolutePath(flags.source)
		if err != nil {
			return result, err
		}
		data, err := os.ReadFile(source)
		if err != nil {
			return result, cli.Wrap(cli.CodeNotFound, err, "read companion binary")
		}
		if len(data) == 0 {
			return result, cli.Usagef("source binary %s is empty", source)
		}
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			return result, err
		}
		result.Executable, result.Source = filepath.Join(targetDir, binName), source
		if err := execfile.Replace(result.Executable, 0o755, func(program io.Writer) error {
			_, err := program.Write(data)
			return err
		}); err != nil {
			return result, err
		}
	case flags.url != "":
		installed, err := computer.InstallBinary(ctx, computer.InstallOptions{
			Dir: targetDir,
			Pin: computer.BinaryPin{
				Name:   binName,
				URL:    strings.TrimSpace(flags.url),
				SHA256: strings.TrimSpace(flags.sha256),
				Bzip2:  flags.bzip2,
			},
			HTTPClient: httpClient,
		})
		if err != nil {
			return result, cli.Wrap(cli.CodeUnavailable, err, "install companion binary")
		}
		result.Executable, result.Source = installed, strings.TrimSpace(flags.url)
	default:
		result.Executable, result.Source = companionIn(targetDir), "existing"
		if flags.dir == "" {
			result.Executable = computer.LocateCompanionBinary()
		}
		if !computer.CanStartCompanion(result.Executable) {
			failure := cli.Newf(cli.CodeNotFound, "leapmux-computer-use binary was not found on this host")
			if result.Executable != "" {
				return result, failure.WithHint("%s", bareCompanionHint(result.Executable))
			}
			return result, failure.WithHint(`%s You can also give a program that you built with "--source <path>", or a download with "--url <url> --sha256 <hex>".`, computer.MissingCompanionHelp(runtime.GOOS))
		}
	}
	if runtime.GOOS == "darwin" && result.Source != "existing" {
		bundled, err := computer.StageMacOSCompanionAppBundle(targetDir, result.Executable)
		if err != nil {
			return result, err
		}
		result.Executable = bundled
	}
	if flags.dir != "" && !samePath(targetDir, computer.DefaultCompanionInstallDir()) {
		result.WorkerEnvironment = companionEnvironment + "=" + result.Executable
	}
	return result, nil
}

// writeSessionService writes the unit or the agent that starts the companion of
// result in the graphical session, when a flag asks for one. The companion connects
// to the socket of the selected Worker.
func (f *workerComputerInstallFlags) writeSessionService(result *workerComputerInstallResult, directory workerDirectory) error {
	if !f.userUnit && !f.launchAgent {
		return nil
	}
	worker, err := selectLocalWorker(directory)
	if err != nil {
		return err
	}
	sockURL, err := computer.SocketURLForDataDir(worker.dataDir)
	if err != nil {
		return err
	}
	endpoint, err := computer.CompanionSocketEndpoint(sockURL)
	if err != nil {
		return err
	}
	if f.userUnit {
		configDir, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		result.UserUnitPath, err = computer.WriteLinuxUserUnit(configDir, result.Executable, endpoint)
		return err
	}
	targetDir := "~/Library/LaunchAgents"
	if f.launchAgentDir != "" {
		targetDir = f.launchAgentDir
	}
	if targetDir, err = absolutePath(targetDir); err != nil {
		return err
	}
	result.LaunchAgentPath, err = computer.WritePerUserMacOSLaunchAgent(targetDir, result.Executable, endpoint)
	return err
}

type workerComputerCheckResult struct {
	OS      string `json:"os"`
	DataDir string `json:"data_dir"`
	// WorkerRunning is null when the check cannot tell.
	WorkerRunning *bool `json:"worker_running"`
	// AnsweredByWorker reports that the running Worker stated its companion, its modes
	// and its policy. Otherwise the command reads the saved policy, and it looks for the
	// companion and the modes in its own shell.
	AnsweredByWorker bool   `json:"answered_by_worker"`
	CompanionPath    string `json:"companion_path,omitempty"`
	CompanionFound   bool   `json:"companion_found"`
	// CompanionConnected is null without an answer of the Worker.
	CompanionConnected *bool `json:"companion_connected"`
	// PhysicalMode is "available", "unavailable" or "unknown". Only the companion of a
	// running Worker knows it.
	PhysicalMode              string   `json:"physical_mode"`
	PhysicalUnavailableReason string   `json:"physical_unavailable_reason,omitempty"`
	VirtualBackend            string   `json:"virtual_backend,omitempty"`
	LocalOptInCeiling         string   `json:"local_opt_in_ceiling"`
	PolicyMode                string   `json:"policy_mode"`
	EffectivePolicy           string   `json:"effective_policy"`
	AllowOpenH264Download     bool     `json:"allow_openh264_download"`
	Diagnostics               []string `json:"diagnostics,omitempty"`
}

func (r workerComputerCheckResult) RenderText(w io.Writer) error {
	running := "unknown"
	if r.WorkerRunning != nil {
		running = strconv.FormatBool(*r.WorkerRunning)
	}
	companion := fmt.Sprintf("Companion: found=%v path=%s", r.CompanionFound, r.CompanionPath)
	if r.CompanionConnected != nil {
		companion = fmt.Sprintf("Companion: found=%v connected=%v", r.CompanionFound, *r.CompanionConnected)
	}
	physical := "Physical mode: " + r.PhysicalMode
	if r.PhysicalUnavailableReason != "" {
		physical += " (" + r.PhysicalUnavailableReason + ")"
	}
	lines := []string{
		fmt.Sprintf("OS: %s  worker_running=%s", r.OS, running),
		"Worker data directory: " + r.DataDir,
		companion,
		fmt.Sprintf("Policy: effective=%s (ceiling=%s, mode=%s, allow_openh264_download=%v)", r.EffectivePolicy, r.LocalOptInCeiling, r.PolicyMode, r.AllowOpenH264Download),
		physical,
	}
	if r.VirtualBackend != "" {
		lines = append(lines, "Virtual backend: "+r.VirtualBackend)
	}
	for _, d := range r.Diagnostics {
		lines = append(lines, "note: "+d)
	}
	return writeSafeLines(w, lines...)
}

func (r *workerComputerCheckResult) note(format string, args ...any) {
	r.Diagnostics = append(r.Diagnostics, fmt.Sprintf(format, args...))
}

// readSavedPolicy reads the policy in the database of worker.
func (r *workerComputerCheckResult) readSavedPolicy(ctx context.Context, worker selectedWorker) {
	if !worker.used {
		return
	}
	dbPath := (&config.Config{DataDir: worker.dataDir}).DBPath()
	row, err := workerdb.ReadComputerPolicy(ctx, dbPath)
	switch {
	case err == nil:
		r.LocalOptInCeiling = policyModeToken(row.LocalOptInCeiling)
		r.PolicyMode = policyModeToken(row.PolicyMode)
		r.EffectivePolicy = policyModeToken(computer.EffectivePolicy(row.LocalOptInCeiling, row.PolicyMode))
		r.AllowOpenH264Download = row.AllowOpenh264Download
	case !errors.Is(err, sql.ErrNoRows):
		r.LocalOptInCeiling, r.PolicyMode, r.EffectivePolicy = "unknown", "unknown", "unknown"
		r.note("could not read computer_policy from %s: %v", dbPath, err)
	}
}

// useAnswer takes what the running Worker reports. `leapmux doctor --computer` shows the
// same report. The Worker knows its own session, environment and program, and this
// command does not.
func (r *workerComputerCheckResult) useAnswer(available *leapmuxv1.ComputerAvailability) {
	connected := available.GetCompanionConnected()
	r.AnsweredByWorker = true
	r.CompanionFound, r.CompanionConnected = available.GetCompanionInstalled(), &connected
	r.LocalOptInCeiling = policyModeToken(available.GetLocalOptInCeiling())
	r.EffectivePolicy = policyModeToken(available.GetEffectivePolicy())
	r.AllowOpenH264Download = available.GetOpenh264DownloadAllowed()
	r.PhysicalUnavailableReason = available.GetPhysicalUnavailableReason()
	switch {
	case !connected && r.PhysicalUnavailableReason == "":
		r.note("no companion is connected to the Worker, so the Worker cannot tell whether the physical mode is available; the Worker runs a companion only while Computer Use is on")
	case r.PhysicalUnavailableReason != "" || !available.GetScreenRecordingGranted() || !available.GetAccessibilityGranted():
		r.PhysicalMode = "unavailable"
	default:
		r.PhysicalMode = "available"
	}
	switch {
	case available.GetVirtualModeAvailable():
		r.VirtualBackend = available.GetVirtualBackend()
	case available.GetOs() == "linux":
		r.VirtualBackend = "none"
	}
	r.Diagnostics = append(r.Diagnostics, available.GetDiagnostics()...)
	for _, help := range []string{available.GetScreenRecordingHelp(), available.GetAccessibilityHelp()} {
		if help != "" {
			r.note("%s", help)
		}
	}
	if !r.CompanionFound {
		r.note("the Worker found no leapmux-computer-use companion that it can start. %s", computer.MissingCompanionHelp(available.GetOs()))
	}
}

// inspectShell looks for the companion and the modes in the environment of this command.
func (r *workerComputerCheckResult) inspectShell(ctx context.Context, workerRuns bool) {
	switch path := computer.LocateCompanionBinary(); {
	case computer.CanStartCompanion(path):
		r.CompanionFound = true
		r.CompanionPath = path
		if runtime.GOOS == "darwin" {
			r.CompanionPath = computer.MacOSCompanionPath(r.DataDir, path)
		}
	case path != "":
		r.note("%s", bareCompanionHint(path))
	case workerRuns:
		// The Worker looks with its own environment and beside its own program.
		r.note("this command found no leapmux-computer-use companion binary, but the Worker can find one through its own %s or beside its own program. If the Worker found none: %s", companionEnvironment, computer.MissingCompanionHelp(runtime.GOOS))
	default:
		r.note("found no leapmux-computer-use companion binary in the usual directories or through the %s of this command. %s", companionEnvironment, computer.MissingCompanionHelp(runtime.GOOS))
	}
	// The Worker that runs has a session of its own, so the one of this shell tells nothing.
	if runtime.GOOS != "linux" || workerRuns {
		return
	}
	r.Diagnostics = append(r.Diagnostics, linuxSessionDiagnostics(ctx, os.Getenv)...)
	r.VirtualBackend = computer.LinuxVirtualBackend()
	if r.VirtualBackend == "" {
		r.VirtualBackend = "none"
		r.note("this shell finds neither sway nor Xvfb on its PATH, and the virtual mode needs one of them")
	}
}

func newWorkerComputerCheckCommand() *cobra.Command {
	return newWorkerComputerLeaf(cli.Leaf{
		Use:   "check",
		Short: "Check local leapmux-computer-use availability, opt-in policy, and host prerequisites",
		Examples: []cli.Example{
			{Command: "leapmux daemon worker computer check"},
		},
	}, inputFlags, func(inv *cli.Invocation, directory workerDirectory) (any, error) {
		worker, err := selectLocalWorker(directory)
		if err != nil {
			return nil, err
		}
		res := workerComputerCheckResult{
			OS:                    runtime.GOOS,
			DataDir:               worker.dataDir,
			PhysicalMode:          "unknown",
			LocalOptInCeiling:     "off",
			PolicyMode:            "off",
			EffectivePolicy:       "off",
			AllowOpenH264Download: true,
		}
		if worker.probeErr != nil {
			res.note("cannot tell whether the Worker runs: %v", worker.probeErr)
		} else {
			res.WorkerRunning = &worker.running
		}
		res.readSavedPolicy(inv.Context, worker)
		if worker.running {
			if available, err := requestComputerAvailability(inv.Context, worker.dataDir); err != nil {
				res.note("the running Worker did not answer, so its companion and its modes are unknown: %v; run `leapmux doctor --computer` to ask the Worker through the Hub", err)
			} else {
				res.useAnswer(available)
				if runtime.GOOS == "linux" && available.GetLinuxInputSetup() != nil {
					res.Diagnostics = append(res.Diagnostics, guideInput(inv, worker.dataDir)...)
				}
			}
		}
		if !res.AnsweredByWorker {
			res.inspectShell(inv.Context, worker.running)
			if !worker.running && computer.LinuxKeyboardUnreadable(inv.Context) {
				res.Diagnostics = append(res.Diagnostics, guideInput(inv, worker.dataDir)...)
			}
		}
		if res.EffectivePolicy == "off" {
			enable := "leapmux daemon worker computer enable --mode control"
			if directory.chosen {
				enable += " " + dataDirOption(worker.dataDir)
			}
			res.note("Computer Use is currently OFF; run `%s` to opt in", enable)
		}
		for _, dataDir := range worker.others {
			res.note("another Worker on this machine has its own policy; check it with %s", dataDirOption(dataDir))
		}
		if worker.othersErr != nil {
			res.note("cannot find each other Worker on this machine: %v", worker.othersErr)
		}
		return res, nil
	})
}

// Check the caller's graphical session only. A Worker that starts in another session
// can have another result, so each note is about a Worker that starts from this shell.
func linuxSessionDiagnostics(ctx context.Context, getenv func(string) string) []string {
	if getenv("WAYLAND_DISPLAY") == "" && !strings.EqualFold(getenv("XDG_SESSION_TYPE"), "wayland") {
		if getenv("DISPLAY") == "" {
			return []string{"This shell has no graphical session. A Worker that starts from this shell has only the virtual mode."}
		}
		return nil
	}
	notes := []string{"This shell runs in a Wayland session, and the physical mode does not support Wayland. A Worker that starts from this shell has only the virtual mode."}
	if getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		return append(notes, "The desktop session has no D-Bus address.")
	}
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	// Ask the bus itself so that checking availability never starts a portal.
	cmd := exec.CommandContext(probe, "busctl", "--user", "call", "org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus", "NameHasOwner", "s", "org.freedesktop.portal.Desktop")
	out, err := cmd.Output()
	if err != nil {
		return append(notes, "Cannot check the desktop portal with busctl.")
	}
	if strings.TrimSpace(string(out)) != "b true" {
		notes = append(notes, "The desktop portal is not running in this session.")
	}
	return notes
}

type workerComputerPolicyResult struct {
	DataDir               string `json:"data_dir"`
	LocalOptInCeiling     string `json:"local_opt_in_ceiling"`
	PolicyMode            string `json:"policy_mode"`
	EffectivePolicy       string `json:"effective_policy"`
	AllowOpenH264Download bool   `json:"allow_openh264_download"`
	WorkerRunning         bool   `json:"worker_running"`
	Reloaded              bool   `json:"reloaded"`
	TornDownSessions      uint32 `json:"torn_down_sessions,omitempty"`
	// OtherDataDirs lists the other Workers on this machine, whose policy the command
	// did not change.
	OtherDataDirs []string `json:"other_data_dirs,omitempty"`
	Diagnostics   []string `json:"diagnostics,omitempty"`
}

func (r workerComputerPolicyResult) RenderText(w io.Writer) error {
	msg := fmt.Sprintf("Computer Use policy updated: effective=%s (ceiling=%s, mode=%s, allow_openh264_download=%v)", r.EffectivePolicy, r.LocalOptInCeiling, r.PolicyMode, r.AllowOpenH264Download)
	if r.Reloaded {
		msg += fmt.Sprintf(" [reloaded live Worker; torn_down=%d]", r.TornDownSessions)
	} else {
		msg += " [no running Worker; takes effect on next Worker start]"
	}
	lines := []string{msg, "Worker data directory: " + r.DataDir}
	for _, dataDir := range r.OtherDataDirs {
		lines = append(lines, "note: another Worker on this machine keeps its own policy; change it with "+dataDirOption(dataDir))
	}
	for _, d := range r.Diagnostics {
		lines = append(lines, "note: "+d)
	}
	return writeSafeLines(w, lines...)
}

// computerControlNotice tells the owner of the machine what `enable` permits with control.
const computerControlNotice = "an agent with control can answer password and administrator prompts, and it can unlock the screen when it knows the password"

func newWorkerComputerEnableCommand() *cobra.Command {
	var modeRaw string
	var allowOpenH264 bool
	return newWorkerComputerLeaf(cli.Leaf{
		Use:   "enable",
		Short: "Opt this host Worker in to Computer Use (observe or control)",
		Long: `Opt this host Worker in to Computer Use.

With "observe", an agent can see the desktop and read its text. With "control",
an agent can also use the mouse and the keyboard. This has no exception for a
prompt of the system: an agent with control can answer password and
administrator prompts, and it can unlock the screen when it knows the password.`,
		Mutates: true,
		Examples: []cli.Example{
			{Command: "leapmux daemon worker computer enable --mode control"},
			{Command: "leapmux daemon worker computer enable --mode observe"},
			{Command: "leapmux daemon worker computer enable --mode control --allow-openh264-download=false"},
		},
	}, func(fs *pflag.FlagSet) {
		inputFlags(fs)
		fs.StringVar(&modeRaw, "mode", "", "local opt-in mode: observe or control (default: the saved mode, or control when Computer Use is off)")
		cli.SetEnum(fs, "mode", "observe", "control")
		fs.BoolVar(&allowOpenH264, "allow-openh264-download", true, "allow on-demand download of Cisco's pinned OpenH264 library on Linux when no hardware encoder is available (pass --allow-openh264-download=false to disable and stay on JPEG fallback)")
	}, func(inv *cli.Invocation, directory workerDirectory) (any, error) {
		mode := savedComputerMode
		if inv.Changed("mode") {
			switch strings.ToLower(strings.TrimSpace(modeRaw)) {
			case "observe":
				mode = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE
			case "control":
				mode = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL
			default:
				return nil, cli.Usagef("--mode must be observe or control; got %q", modeRaw)
			}
		}
		var allowOpt *bool
		if inv.Changed("allow-openh264-download") {
			allowOpt = &allowOpenH264
		}
		return enableComputer(inv, directory, mode, allowOpt)
	})
}

// savedComputerMode keeps what the saved policy permits, or permits control when it
// permits nothing.
const savedComputerMode = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_UNSPECIFIED

// enableComputer changes what the Worker that directory selects permits.
func enableComputer(inv *cli.Invocation, directory workerDirectory, mode leapmuxv1.ComputerPolicyMode, allowOpenH264 *bool) (any, error) {
	worker, err := selectLocalWorker(directory)
	if err != nil {
		return nil, err
	}
	res, err := applyLocalComputerPolicy(inv.Context, &config.Config{DataDir: worker.dataDir}, mode, allowOpenH264)
	if err != nil {
		return nil, err
	}
	res.OtherDataDirs = worker.others
	if worker.othersErr != nil {
		res.Diagnostics = append(res.Diagnostics, fmt.Sprintf("cannot find each other Worker on this machine: %v", worker.othersErr))
	}
	if res.EffectivePolicy == policyModeToken(leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL) {
		res.Diagnostics = append(res.Diagnostics, computerControlNotice)
	}
	if runtime.GOOS == "linux" {
		var missing bool
		if res.Reloaded {
			available, _ := requestComputerAvailability(inv.Context, worker.dataDir)
			missing = available.GetLinuxInputSetup() != nil
		} else {
			missing = computer.LinuxKeyboardUnreadable(inv.Context)
		}
		if missing {
			res.Diagnostics = append(res.Diagnostics, guideInput(inv, worker.dataDir)...)
		}
	}
	return res, nil
}

// computerReloadTimeout limits the live reload. A Worker that disables Computer Use
// first waits for its companion to stop.
const computerReloadTimeout = 30 * time.Second

// applyLocalComputerPolicy saves the policy in the database of the Worker in
// cfg.DataDir. A Worker that runs then reloads it over its host-only local socket.
// It fails when that Worker does not confirm the reload, or still permits what a
// disable forbids.
func applyLocalComputerPolicy(ctx context.Context, cfg *config.Config, mode leapmuxv1.ComputerPolicyMode, allowOpenH264 *bool) (workerComputerPolicyResult, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return workerComputerPolicyResult{}, fmt.Errorf("create Worker data directory %s: %w", cfg.DataDir, err)
	}
	row, err := workerdb.SaveComputerLocalOptIn(ctx, cfg.DBPath(), mode, allowOpenH264, time.Now())
	if err != nil {
		return workerComputerPolicyResult{}, err
	}
	paths, err := lifecycle.PathsFor(cfg.DataDir)
	if err != nil {
		return workerComputerPolicyResult{}, fmt.Errorf("resolve Worker lifecycle paths: %w", err)
	}
	held, err := lifecycle.ProbeLockAt(paths.DataLock)
	if err != nil {
		return workerComputerPolicyResult{}, fmt.Errorf("probe Worker lock %s: %w", paths.DataLock, err)
	}
	res := workerComputerPolicyResult{
		DataDir:               cfg.DataDir,
		LocalOptInCeiling:     policyModeToken(row.LocalOptInCeiling),
		PolicyMode:            policyModeToken(row.PolicyMode),
		EffectivePolicy:       policyModeToken(computer.EffectivePolicy(row.LocalOptInCeiling, row.PolicyMode)),
		AllowOpenH264Download: row.AllowOpenh264Download,
		WorkerRunning:         held,
	}
	if !held {
		return res, nil
	}

	notReloaded := func(err error) error {
		return cli.Wrap(cli.CodeUnavailable, err, fmt.Sprintf("the policy was saved, but reloading the running Worker in %s failed", cfg.DataDir)).
			WithHint("restart this Worker, so that the new Computer Use policy takes effect")
	}
	ask := runtime.GOOS == "darwin" && mode != leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF
	reloadResp, err := reloadComputerPolicy(ctx, cfg.DataDir, ask)
	if err != nil {
		return workerComputerPolicyResult{}, notReloaded(err)
	}
	effective := reloadResp.GetEffectivePolicy()
	if mode == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF && effective != mode {
		return workerComputerPolicyResult{}, notReloaded(fmt.Errorf("the Worker still permits %s", policyModeToken(effective)))
	}
	res.Reloaded = true
	res.EffectivePolicy = policyModeToken(effective)
	res.TornDownSessions = reloadResp.GetTornDownSessions()
	// Only the Worker knows whether it runs in Session 0. The policy change
	// succeeded even if the Worker stops before answering this second request.
	if runtime.GOOS == "windows" && mode != leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		available, err := requestComputerAvailability(ctx, cfg.DataDir)
		if err != nil {
			res.Diagnostics = append(res.Diagnostics, fmt.Sprintf("Could not check desktop access. Run leapmux daemon worker computer check %s. %v", dataDirOption(cfg.DataDir), err))
		} else if reason := available.GetPhysicalUnavailableReason(); reason != "" {
			res.Diagnostics = append(res.Diagnostics, reason)
		}
	}
	return res, nil
}

// reloadComputerPolicy makes the running Worker in dataDir read its policy again. The
// Worker then also starts its companion, when the policy permits one and none runs.
func reloadComputerPolicy(ctx context.Context, dataDir string, requestScreenRecording bool) (*computeripcv1.ReloadPolicyResponse, error) {
	socketURL, err := computer.RunningWorkerSocket(dataDir)
	if err != nil {
		return nil, err
	}
	reloadCtx, cancel := context.WithTimeout(ctx, computerReloadTimeout)
	defer cancel()
	return computer.SendReloadPolicy(reloadCtx, socketURL, requestScreenRecording)
}

// computerAnswerTimeout limits the wait for the availability. The Worker itself waits for
// its companion for one second.
const computerAnswerTimeout = 5 * time.Second

// requestComputerAvailability asks the running Worker in dataDir for its companion, its
// modes and its policy.
func requestComputerAvailability(ctx context.Context, dataDir string) (*leapmuxv1.ComputerAvailability, error) {
	socketURL, err := computer.RunningWorkerSocket(dataDir)
	if err != nil {
		return nil, err
	}
	answerCtx, cancel := context.WithTimeout(ctx, computerAnswerTimeout)
	defer cancel()
	return computer.RequestAvailability(answerCtx, socketURL)
}

func policyModeToken(m leapmuxv1.ComputerPolicyMode) string {
	switch m {
	case leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE:
		return "observe"
	case leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL:
		return "control"
	default:
		return "off"
	}
}
