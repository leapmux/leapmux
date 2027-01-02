package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

type setupStep struct {
	args  []string
	input string
}

func (step setupStep) command() string {
	line := shellquote.POSIX.Command("sudo", step.args...)
	if step.input != "" {
		return "printf %s " + shellquote.POSIX.Quote(step.input) + " | " + line
	}
	return line
}

// Package names come from a file in the user's browser cache. Do not
// accept apt options, package paths or operations such as removal.
var packageName = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]*[a-z0-9]$`)

func installLibraries(ctx context.Context, exe string) (setupStep, error) {
	packages, unresolved, ok := browser.DebianPackages(ctx, exe)
	if !ok || len(packages) == 0 || len(unresolved) > 0 {
		return setupStep{}, fmt.Errorf("cannot resolve all browser packages (%s). Install the dependencies of your distribution's Chromium package and run %s again", strings.Join(unresolved, ", "), browser.SetupCommand)
	}
	for _, pkg := range packages {
		if !packageName.MatchString(pkg) {
			return setupStep{}, fmt.Errorf("invalid Debian package name %q", pkg)
		}
	}
	args := []string{"/usr/bin/apt-get", "install", "--no-install-recommends", "--no-remove", "--no-upgrade", "-y", "--"}
	return setupStep{args: append(args, packages...)}, nil
}

// Match the same first line as the Debian package. A previous profile
// can still start Chrome but lack changes from the current package.
func outdatedProfile(profile browser.BrowserProfile, current []byte) bool {
	marker, _, _ := strings.Cut(profile.Policy, "\n")
	first, _, _ := strings.Cut(string(current), "\n")
	return marker != "" && marker == first && string(current) != profile.Policy
}

func profileSteps(profile browser.BrowserProfile, current []byte) ([]setupStep, error) {
	load := setupStep{args: []string{"/usr/sbin/apparmor_parser", "-r", "-K", profile.Path}}
	if current != nil && !outdatedProfile(profile, current) {
		if string(current) != profile.Policy {
			return nil, fmt.Errorf("an existing AppArmor profile differs at %s. Ask its administrator to review it", profile.Path)
		}
		return []setupStep{load}, nil
	}
	// Ubuntu 26.04's uutils install cannot replace an existing destination
	// when /dev/stdin is a pipe. Its GNU version handles both operations.
	install := "/usr/bin/install"
	if gnu, err := exec.LookPath("/usr/bin/gnuinstall"); err == nil {
		install = gnu
	}
	write := setupStep{args: []string{install, "-m", "0644", "/dev/stdin", profile.Path}, input: profile.Policy}
	return []setupStep{write, load}, nil
}

func prepareBrowser(inv *cli.Invocation, dir string, exe browser.Executable) (any, error) {
	ctx := inv.Context
	var steps []setupStep
	if len(browser.MissingLibraries(ctx, exe.Path)) > 0 {
		install, err := installLibraries(ctx, exe.Path)
		if err != nil {
			return nil, err
		}
		steps = append(steps, install)
	}
	profile, err := browser.RequiredProfile(ctx, dir, exe)
	if err != nil {
		return nil, err
	}
	if profile.Path != "" {
		// As in the package hook, leave links and special files alone.
		if info, err := os.Lstat(profile.Path); err == nil && !info.Mode().IsRegular() {
			return nil, fmt.Errorf("the AppArmor profile at %s is not a regular file. Ask its administrator to review it", profile.Path)
		}
		current, err := os.ReadFile(profile.Path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if len(steps) == 0 && !outdatedProfile(profile, current) {
			// A package or administrator can already have loaded a profile.
			// The kernel's list of profiles is private, so ask Chrome itself.
			checked, startErr := checkSetupBrowser(ctx, exe.Path)
			if startErr == nil {
				return checked, nil
			}
			if failure, ok := errors.AsType[*browser.UnavailableError](startErr); !ok || failure.InstallCommand == "" {
				return nil, startErr
			}
		}
		policy, err := profileSteps(profile, current)
		if err != nil {
			return nil, err
		}
		steps = append(steps, policy...)
	}
	if len(steps) > 0 {
		if err := runBrowserSteps(inv, steps, profile.Path); err != nil {
			return nil, err
		}
	}
	return checkSetupBrowser(ctx, exe.Path)
}

func runBrowserSteps(inv *cli.Invocation, steps []setupStep, profilePath string) error {
	var preview strings.Builder
	if profilePath != "" {
		fmt.Fprintf(&preview, "AppArmor will allow the LeapMux browser and any program placed at the same matching paths to create user namespaces. The profile is %s.\n", profilePath)
	}
	for _, step := range steps {
		fmt.Fprintln(&preview, step.command())
	}
	if !cli.Interactive(inv) {
		return cli.Newf(cli.CodeUnavailable, "Run these commands on the Worker machine and run %s again.\n%s", browser.SetupCommand, preview.String())
	}
	out := inv.Printer.Err
	if _, err := io.WriteString(out, preview.String()+"Run these commands now? [Y/n] "); err != nil {
		return err
	}
	answer, err := readTrimmedLine(inv.Context, inv.Stdin)
	if err != nil || (answer != "" && !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes")) {
		return cli.Newf(cli.CodeUnavailable, "Skipped system changes. Run the commands above and run %s again.", browser.SetupCommand)
	}
	for _, step := range steps {
		cmd := exec.CommandContext(inv.Context, "/usr/bin/sudo", step.args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = inv.Stdin, out, out
		if step.input != "" {
			cmd.Stdin = strings.NewReader(step.input)
		}
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("prepare the Worker browser with %s: %w", step.args[0], err)
		}
	}
	return nil
}
