package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/macbundle"
	"github.com/leapmux/leapmux/internal/worker/computer"
	"github.com/leapmux/leapmux/internal/worker/config"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/permissions"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/termsanitize"
)

const serviceApp = "LeapMux Service.app"
const checkAccessFlag = "--service-check-full-disk-access"

func serviceAppPath(program string) string {
	resolved, err := filepath.EvalSymlinks(program)
	if err != nil {
		return program
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(resolved)))
	if filepath.Base(app) == serviceApp && resolved == filepath.Join(app, "Contents", "MacOS", "leapmux") {
		return app
	}
	return resolved
}

// Desktop embeds this app. macOS attributes files to the outermost bundle,
// so a service started by the Desktop CLI runs from its private copy.
// Keep the stable package-manager link for a separately installed CLI.
func selectServiceExecutable(root, program string) (string, func() error) {
	app := serviceAppPath(program)
	if filepath.Base(app) != serviceApp || filepath.Ext(filepath.Dir(filepath.Dir(filepath.Dir(app)))) != ".app" {
		return program, nil
	}
	dir := lifecycle.PathsOf(root).Dir
	dest := filepath.Join(dir, serviceApp)
	return filepath.Join(dest, "Contents", "MacOS", "leapmux"), func() error {
		if !onlyAccountChanges(dir) {
			return errors.New("another account can change the service directory")
		}
		return macbundle.Publish(app, dest)
	}
}

func runFileAccessProbe() bool {
	if len(os.Args) != 2 || os.Args[1] != checkAccessFlag {
		return false
	}
	if permissions.FullDiskAccess() {
		_, _ = os.Stdout.WriteString("1")
	} else {
		_, _ = os.Stdout.WriteString("0")
	}
	return true
}

// launchd starts a fresh instance of the saved program. A child process of
// the setup terminal would inherit the terminal's file access instead.
func probeServiceFiles(ctx context.Context, program string) (bool, error) {
	if accountpaths.InTestBinary() {
		return false, errors.New("native probe disabled in tests")
	}
	dir, err := os.MkdirTemp("", "leapmux-access-*")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "result")
	if err := unix.Mkfifo(path, 0600); err != nil {
		return false, err
	}
	pipe, err := os.OpenFile(path, os.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		return false, err
	}
	defer func() { _ = pipe.Close() }()
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	deadline, _ := probe.Deadline()
	label := "dev.leapmux." + filepath.Base(dir)
	const manager = "/bin/launchctl"
	if err := exec.CommandContext(probe, manager, "submit", "-l", label, "-o", path, "--", program, checkAccessFlag).Run(); err != nil {
		return false, err
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), time.Second)
		defer done()
		_ = exec.CommandContext(cleanup, manager, "remove", label).Run()
	}()
	// Go cannot set a read deadline on a Darwin FIFO. Poll the descriptor
	// before reading the byte so a failed launch cannot hang the command.
	fds := []unix.PollFd{{Fd: int32(pipe.Fd()), Events: unix.POLLIN}}
	for {
		if probe.Err() != nil {
			return false, probe.Err()
		}
		n, err := unix.Poll(fds, int(min(250, max(1, time.Until(deadline).Milliseconds()))))
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return false, err
		}
		if n != 0 {
			break
		}
	}
	var response [1]byte
	if _, err := io.ReadFull(pipe, response[:]); err != nil {
		return false, err
	}
	return response[0] == '1', nil
}

var errHelperStarting = errors.New("waiting for LeapMux Computer Use")

type permissionGuide struct {
	out    io.Writer
	in     io.Reader
	open   func(context.Context, permissions.Pane) error
	files  func(context.Context) (bool, error)
	helper func(context.Context, bool) (permissions.Grants, error)
	change func(context.Context, bool) (bool, error)
	verify func(context.Context) error
	poll   func(context.Context) string
}

func guideFor(selection instanceSelection, in io.Reader, out io.Writer) permissionGuide {
	root := selection.dataDirectory
	role := lifecycle.Role(selection.mode)
	dir := permissions.WorkerDir(role, root)
	return permissionGuide{
		out: out, in: in, open: permissions.Open,
		files: func(ctx context.Context) (bool, error) { return probeServiceFiles(ctx, selection.executable) },
		helper: func(ctx context.Context, ask bool) (permissions.Grants, error) {
			lease, err := lifecycle.AcquireDirectory(lifecycle.NewDirectoryOwner(role, root), lifecycle.RoleWorker, dir)
			if errors.Is(err, lifecycle.ErrDirectoryInUse) {
				state, err := requestComputerAvailability(ctx, dir)
				if err != nil {
					return permissions.Grants{}, err
				}
				if !state.GetCompanionConnected() {
					return permissions.Grants{}, errHelperStarting
				}
				return permissions.Grants{Screen: state.GetScreenRecordingGranted(), Control: state.GetAccessibilityGranted()}, nil
			}
			if err != nil {
				return permissions.Grants{}, err
			}
			defer func() { _ = lease.Close() }()
			return permissions.InspectHelper(ctx, dir, computer.MacOSCompanionForProgram(selection.executable), ask)
		},
		change: func(ctx context.Context, enabled bool) (bool, error) {
			if !enabled {
				return false, workerdb.DeclineComputerUse(ctx, (&config.Config{DataDir: dir}).DBPath(), time.Now())
			}
			result, err := applyLocalComputerPolicy(ctx, &config.Config{DataDir: dir}, savedComputerMode, nil)
			return result.Reloaded, err
		},
		verify: func(ctx context.Context) error {
			return permissions.VerifyDirectAccess(ctx, dir, computer.MacOSCompanionForProgram(selection.executable))
		},
		poll: func(ctx context.Context) string {
			// Poll the input descriptor instead of leaving a goroutine that could
			// consume the answer to the next question after an automatic grant.
			file, ok := in.(*os.File)
			if !ok {
				return "skip"
			}
			n, err := unix.Poll([]unix.PollFd{{Fd: int32(file.Fd()), Events: unix.POLLIN}}, 1000)
			if err != nil && !errors.Is(err, unix.EINTR) {
				return "skip"
			}
			if n > 0 {
				action, err := readTrimmedLine(ctx, in)
				if err == nil && strings.EqualFold(action, "o") {
					return "open"
				}
				return "skip"
			}
			return "check"
		},
	}
}

func (g permissionGuide) yes(ctx context.Context, question string, defaultYes bool) (bool, error) {
	options := " [y/N] "
	if defaultYes {
		options = " [Y/n] "
	}
	if err := writeSetupText(g.out, question+options); err != nil {
		return false, err
	}
	answer, err := readTrimmedLine(ctx, g.in)
	return (answer == "" && defaultYes) || strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes"), err
}

func (g permissionGuide) step(ctx context.Context, pane permissions.Pane, title, path string, dialog bool, check func(context.Context) (bool, error)) bool {
	_, _ = fmt.Fprintln(g.out, "\n"+title)
	if pane == permissions.Files {
		_, _ = fmt.Fprintln(g.out, "  Your agents run in the background. Without this permission, macOS can block files or ask for access repeatedly.")
	}
	for i, line := range pane.Steps(true) {
		_, _ = fmt.Fprintf(g.out, "  %d. %s\n", i+1, strings.ReplaceAll(line, "*", ""))
		if i == 1 && path != "" {
			_, _ = fmt.Fprintln(g.out, "     "+termsanitize.SingleLine(path))
		}
	}
	switch pane {
	case permissions.Files:
		_, _ = fmt.Fprintln(g.out, "  "+permissions.FilePassword)
	case permissions.Control, permissions.Recording:
		_, _ = fmt.Fprintln(g.out, "  "+permissions.Password)
	}
	// macOS does not report whether it showed the one-time request. Let
	// the user press o for the settings page if no dialog appeared.
	if !dialog {
		if ok, err := g.yes(ctx, "  Open System Settings now?", true); err != nil || !ok {
			return false
		}
		if err := g.open(ctx, pane); err != nil {
			_, _ = fmt.Fprintln(g.out, "  Could not open System Settings.")
			return false
		}
	} else {
		_, _ = fmt.Fprintln(g.out, "  No dialog? Type o and press Enter to open System Settings.")
	}
	_, _ = fmt.Fprintln(g.out, "  Waiting for permission. Press Enter to skip.")
	for ctx.Err() == nil {
		action := g.poll(ctx)
		if action == "skip" {
			return false
		}
		if action == "open" && dialog {
			if err := g.open(ctx, pane); err != nil {
				_, _ = fmt.Fprintln(g.out, "  Could not open System Settings.")
				return false
			}
		}
		granted, err := check(ctx)
		if err != nil {
			_, _ = fmt.Fprintln(g.out, "  Could not check the permission.")
			return false
		}
		if granted {
			if pane == permissions.Files {
				_, _ = fmt.Fprintln(g.out, "  ✓ "+title+" is on.")
			}
			return true
		}
	}
	return false
}

func (g permissionGuide) run(ctx context.Context, program string, policy permissions.Policy, interactive bool) (missing []string) {
	granted, err := g.files(ctx)
	if !interactive {
		if err != nil || !granted {
			_, _ = fmt.Fprintln(g.out, "Check macOS permissions with the status command for this service.")
		} else if policy.Enabled {
			if grants, err := g.helper(ctx, false); err != nil || !grants.Screen || !grants.Control {
				_, _ = fmt.Fprintln(g.out, "Check macOS permissions with the status command for this service.")
			}
		}
		return nil
	}
	if err != nil || !granted {
		if !g.step(ctx, permissions.Files, "Full Disk Access", serviceAppPath(program), false, g.files) {
			missing = append(missing, "Full Disk Access")
		}
	}
	if policy.Chosen && !policy.Enabled {
		return missing
	}
	ask, dialog := false, false
	if !policy.Chosen {
		ok, err := g.yes(ctx, "\nComputer Use (optional)\n  Let your agents see this screen and use this Mac’s mouse and keyboard, including in password prompts?", false)
		if err != nil {
			return missing
		}
		reloaded, err := g.change(ctx, ok)
		if err != nil {
			return append(missing, "Computer Use settings")
		}
		if !ok {
			return missing
		}
		ask, dialog = !reloaded, true
	}
	grants, err := g.helper(ctx, ask)
	if errors.Is(err, errHelperStarting) {
		_, _ = fmt.Fprintln(g.out, "  Waiting for LeapMux Computer Use. Press Enter to skip.")
		wait, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		for errors.Is(err, errHelperStarting) && wait.Err() == nil && g.poll(wait) != "skip" {
			grants, err = g.helper(wait, false)
		}
	}
	if err != nil {
		return append(missing, "Computer Use permissions")
	}
	for _, item := range []struct {
		pane    permissions.Pane
		title   string
		granted func(permissions.Grants) bool
	}{
		{permissions.Recording, "Screen Recording", func(s permissions.Grants) bool { return s.Screen }},
		{permissions.Control, "System & App Protection Override", func(s permissions.Grants) bool { return s.Control }},
	} {
		if item.granted(grants) && (!dialog || item.pane != permissions.Recording) {
			continue
		}
		ok := item.granted(grants) || g.step(ctx, item.pane, item.title, "", dialog && item.pane == permissions.Recording, func(ctx context.Context) (bool, error) {
			next, err := g.helper(ctx, false)
			grants = next
			return item.granted(grants), err
		})
		if ok && item.pane == permissions.Recording {
			_, _ = fmt.Fprintln(g.out, "  "+permissions.DirectAccess)
			if err := g.verify(ctx); err != nil {
				_, _ = fmt.Fprintln(g.out, "  Could not verify direct access. Try again in a Computer tab.")
				missing = append(missing, "direct screen access")
				continue
			}
		}
		if ok {
			_, _ = fmt.Fprintln(g.out, "  ✓ "+item.title+" is on.")
		} else {
			missing = append(missing, item.title)
		}
	}
	return missing
}

func localServiceSetup(ctx context.Context, printer *cli.Printer, in io.Reader, line lifecycleCommandLine, deps modeDependencies, res *lifecycleActionResult) {
	if accountpaths.InTestBinary() || line.mode() == "hub" || line.verb() == "restart" || res.nextSelection == nil {
		return
	}
	selection := *res.nextSelection
	dir := permissions.WorkerDir(lifecycle.Role(line.mode()), selection.dataDirectory)
	policy, err := permissions.PolicyAt(ctx, dir)
	if err != nil {
		policy.Chosen = true
	}
	interactive := !line.flags.options.yes && (printer == nil || printer.Format == cli.FormatText) && requireInteractiveInput(deps.interactive) == nil && os.Getenv("SSH_CONNECTION") == "" && os.Getenv("SSH_TTY") == "" && os.Getenv("SSH_CLIENT") == "" && cli.IsTerminalFD(os.Stderr.Fd()) && cli.IsTerminalFD(os.Stdout.Fd())
	g := guideFor(selection, in, lifecycleErrOut(printer))
	if interactive && !policy.Chosen {
		_, _ = fmt.Fprintln(g.out, "The service is installed.")
	}
	missing := g.run(ctx, selection.executable, policy, interactive)
	if err != nil {
		missing = append(missing, "Computer Use policy")
	}
	if len(missing) > 0 {
		res.permissionNotice = "To finish setting up " + strings.Join(missing, ", ") + ", run the status command below."
	}
}

func addServicePermissions(ctx context.Context, status *lifecycle.Status, configuration *lifecycleConfiguration, deps modeDependencies) {
	if accountpaths.InTestBinary() || configuration.role == lifecycle.RoleHub || status.Startup == nil {
		return
	}
	controller, err := deps.controller(configuration.role.String(), configuration.dataDirectory)
	if err != nil {
		return
	}
	spec, err := controller.ReadSpec()
	if err != nil {
		return
	}
	dir := permissions.WorkerDir(spec.Mode, spec.DataDirectory)
	guide := guideFor(serviceSelection(spec), nil, nil)
	var lines []string
	if granted, err := guide.files(ctx); err != nil {
		lines = append(lines, "Could not check Full Disk Access for the service.")
	} else if !granted {
		lines = append(lines, "Full Disk Access is missing for "+termsanitize.SingleLine(serviceAppPath(spec.Executable))+".")
	}
	policy, err := permissions.PolicyAt(ctx, dir)
	switch {
	case err != nil:
		lines = append(lines, "Cannot read the Computer Use policy.")
	case policy.Enabled:
		grants, err := guide.helper(ctx, false)
		if err != nil {
			lines = append(lines, "Cannot check LeapMux Computer Use permissions.")
			break
		}
		if !grants.Screen {
			lines = append(lines, "Screen Recording is missing for LeapMux Computer Use.")
		}
		if !grants.Control {
			lines = append(lines, "System & App Protection Override is missing for LeapMux Computer Use.")
		}
	}
	if len(lines) > 0 {
		status.Diagnostics = append(status.Diagnostics, lifecycle.Diagnostic{Kind: "permissions", Title: "macOS permissions", Body: strings.Join(lines, "\n")})
	}
}
