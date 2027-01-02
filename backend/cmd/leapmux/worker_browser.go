package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/internal/cli"
	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

// The browser commands work on local files and processes alone, as the pin
// store commands do: no Worker process needs to run. The Worker, CI, and the
// -browser images share their install path, browser.Install.

const (
	// browserCheckTimeout limits `check`: the start of the browser, and with
	// --stray-traffic the load of the page and the idle window.
	browserCheckTimeout = 2 * time.Minute
	// browserCheckStopBudget limits the stop of the browser after `check`.
	browserCheckStopBudget = 10 * time.Second
)

// newWorkerBrowserCommand builds `leapmux daemon worker browser`.
func newWorkerBrowserCommand(deps modeDependencies) *cobra.Command {
	group := cli.Group("browser", "Install and check the browser that this Worker runs for browser tabs")
	group.Long = `Install and check the browser that this Worker runs for browser tabs.

The Worker runs the browser that --browser-executable gives, or else the
pinned Chrome for Testing, which it downloads into the LeapMux cache directory
at the first browser tab. These commands install that browser ahead of time,
list the system packages that it needs on Debian and Ubuntu, and start it as
the Worker does, to check that it runs.`
	group.AddCommand(
		newWorkerBrowserInstallCommand(deps),
		newWorkerBrowserDepsCommand(),
		newWorkerBrowserCheckCommand(deps),
		newWorkerBrowserSetupCommand(deps),
	)
	return group
}

// newWorkerBrowserLeaf builds one browser command: the instance selection
// flags of the Worker, the command's own flags, and run on the loaded
// configuration of the Worker.
func newWorkerBrowserLeaf(leaf cli.Leaf, own func(*pflag.FlagSet), run func(*cli.Invocation, *config.Config) (any, error)) *cobra.Command {
	var flags *config.Flags
	leaf.Flags = func(fs *pflag.FlagSet) {
		// The configuration selects the data directory and the Worker's
		// browser settings, so the command takes the flags that select it,
		// as every other command of an instance does.
		flags = config.NewFlags(config.LoadOptions{CLIFlags: instanceSelectionFlags})
		flags.Register(fs)
		own(fs)
	}
	leaf.Run = func(inv *cli.Invocation) (any, error) {
		cfg, err := flags.Load(inv.Command.Flags())
		if err != nil {
			return nil, err
		}
		return run(inv, cfg)
	}
	return cli.NewLeaf(leaf)
}

// absolutePath expands a leading ~ of a path flag and makes it absolute, so a
// path never reaches exec's search of PATH and a link never points at a
// relative target.
func absolutePath(raw string) (string, error) {
	path, err := filepath.Abs(internalconfig.ExpandHome(raw))
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", raw, err)
	}
	return path, nil
}

func newWorkerBrowserInstallCommand(deps modeDependencies) *cobra.Command {
	var dir, link string
	return newWorkerBrowserLeaf(cli.Leaf{
		Use:   "install",
		Short: "Download and verify the pinned Chrome for Testing",
		Long: `Download the pinned Chrome for Testing of this platform, verify its SHA-256,
and print the path of its executable. An install that is already there
downloads nothing.

Without --dir, the browser goes into the LeapMux cache directory
(~/.cache/leapmux/browser/chrome, or $XDG_CACHE_HOME/leapmux/browser/chrome),
where every local Worker finds it, and the install removes each older version
that no process runs. With --dir, it goes into that directory, and nothing else
there is removed; pass the printed path to --browser-executable.

Chrome for Testing has no build for Alpine Linux; install Alpine's chromium
package there instead.`,
		Mutates: true,
		Examples: []cli.Example{
			{Command: "leapmux daemon worker browser install"},
			{
				Comment: "Install into a directory of your choice, and link the executable onto PATH.",
				Command: "leapmux daemon worker browser install --dir /opt/leapmux/browser --link /usr/local/bin/leapmux-browser",
			},
		},
	}, func(fs *pflag.FlagSet) {
		fs.StringVar(&dir, "dir", "", "the directory to install into, instead of the LeapMux cache directory; nothing else in it is removed")
		fs.StringVar(&link, "link", "", "a path to make a symbolic link to the installed executable; an existing link there moves to it")
	}, func(inv *cli.Invocation, cfg *config.Config) (any, error) {
		opts := browser.InstallOptions{
			Dir:        browser.DefaultChromeDir(),
			Pin:        deps.browserInstallPin,
			HTTPClient: deps.browserHTTPClient,
			Prune:      browser.PruneUnused,
		}
		if dir != "" {
			target, err := absolutePath(dir)
			if err != nil {
				return nil, err
			}
			// A directory that the user chose may hold other versions on
			// purpose.
			opts.Dir, opts.Prune = target, browser.PruneNone
		}
		var linkPath string
		if link != "" {
			var err error
			if linkPath, err = absolutePath(link); err != nil {
				return nil, err
			}
		}
		spinner := cli.StartSpinner(inv.Printer, "Installing Chrome for Testing")
		opts.OnProgress = func(percent int32) {
			spinner.Update(fmt.Sprintf("Downloading Chrome for Testing: %d%%", percent))
		}
		exe, err := browser.Install(inv.Context, opts)
		spinner.Stop()
		if err != nil {
			// A platform that has no Chrome for Testing, such as Alpine, is
			// unavailable as it is to a browser tab.
			return nil, browserUnavailable(err)
		}
		if linkPath != "" {
			if err := linkExecutable(exe.Path, linkPath); err != nil {
				return nil, err
			}
		}
		return browserInstallResult{Executable: exe.Path, Version: exe.Version, Link: linkPath}, nil
	})
}

// browserInstallResult is an installed browser, as `install` prints it.
type browserInstallResult struct {
	Executable string `json:"executable"`
	Version    string `json:"version"`
	// Link is the symbolic link that --link made; empty without it.
	Link string `json:"link,omitempty"`
}

// QuietLines prints the executable alone, for a script that captures it.
func (r browserInstallResult) QuietLines() []string { return []string{r.Executable} }

// linkExecutable makes path a symbolic link to target. It replaces a link
// that is already there, so a later install moves the link to its version, and
// refuses any other kind of file.
func linkExecutable(target, path string) error {
	info, err := os.Lstat(path)
	switch {
	case err == nil && info.Mode()&fs.ModeSymlink == 0:
		return cli.Newf(cli.CodeConflict, "%s exists and is not a symbolic link", path).
			WithHint("remove it, or pass another path to --link")
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("inspect %s: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create the directory of %s: %w", path, err)
	}
	// Make the link under a new name beside path, then rename it over path,
	// so a reader of path never finds it missing.
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	staged := path + ".leapmux-" + hex.EncodeToString(suffix[:])
	if err := os.Symlink(target, staged); err != nil {
		return fmt.Errorf("link %s to %s: %w", path, target, err)
	}
	if err := os.Rename(staged, path); err != nil {
		_ = os.Remove(staged)
		return fmt.Errorf("link %s to %s: %w", path, target, err)
	}
	return nil
}

func newWorkerBrowserSetupCommand(deps modeDependencies) *cobra.Command {
	var dir string
	return newWorkerBrowserLeaf(cli.Leaf{
		Use:   "setup",
		Short: "Install Chrome for Testing, prepare its sandbox and check that it starts",
		Long: `Prepare the browser on the Worker machine. On Debian and Ubuntu, review the
system packages and AppArmor profile before sudo runs. Without a terminal or
if you decline, the command prints the steps. A profile also lets other programs
placed at its matching browser paths create user namespaces.

Use --dir for an installation made with browser install --dir. An explicit
browser executable in the Worker settings is checked without changing it.`,
		Mutates:  true,
		Examples: []cli.Example{{Command: browser.SetupCommand}},
	}, func(fs *pflag.FlagSet) {
		fs.StringVar(&dir, "dir", "", "the directory used with browser install --dir")
	}, func(inv *cli.Invocation, cfg *config.Config) (any, error) {
		if dir == "" && cfg.BrowserExecutable != "" {
			return checkSetupBrowser(inv.Context, cfg.BrowserExecutable)
		}
		opts := browser.InstallOptions{Dir: browser.DefaultChromeDir(), HTTPClient: deps.browserHTTPClient, Pin: deps.browserInstallPin, Prune: browser.PruneUnused}
		if dir != "" {
			target, err := absolutePath(dir)
			if err != nil {
				return nil, err
			}
			opts.Dir, opts.Prune = target, browser.PruneNone
		}
		exe, err := browser.Install(inv.Context, opts)
		if err != nil {
			return nil, browserUnavailable(err)
		}
		return prepareBrowser(inv, opts.Dir, exe)
	})
}

func checkSetupBrowser(ctx context.Context, exe string) (any, error) {
	check, cancel := context.WithTimeout(ctx, browserCheckTimeout)
	defer cancel()
	// Setup never disables the sandbox, even when the Worker has opted out.
	return checkBrowser(check, exe, false, false, 0, nil)
}

func newWorkerBrowserDepsCommand() *cobra.Command {
	var exe string
	return newWorkerBrowserLeaf(cli.Leaf{
		Use:   "deps",
		Short: "Print the Debian or Ubuntu packages that Chrome for Testing needs",
		Long: `Print, one per line, the packages of this system that provide the libraries
that Chrome for Testing needs: each entry of the deb.deps file beside its
executable, under its own name or, as Ubuntu 24.04 and later name it, with a
t64 suffix, whichever apt-cache knows. An entry that no package provides goes
to standard error.

Without --exe, it reads the pinned Chrome for Testing in the LeapMux cache
directory. It prints nothing outside Linux, without apt-cache, or for an
executable that has no deb.deps file, such as a distribution's Chromium.`,
		Examples: []cli.Example{
			{Command: "leapmux daemon worker browser deps"},
			{
				Comment: "Install the packages that a browser of install --dir needs.",
				Command: "sudo apt-get install --no-install-recommends $(leapmux daemon worker browser deps --exe /usr/local/bin/leapmux-browser)",
			},
		},
	}, func(fs *pflag.FlagSet) {
		fs.StringVar(&exe, "exe", "", "the executable of Chrome for Testing (default: the one in the LeapMux cache directory)")
	}, func(inv *cli.Invocation, cfg *config.Config) (any, error) {
		if !browser.CanResolveDebianPackages() {
			return browserDepsResult{Packages: []string{}}, nil
		}
		path, err := depsExecutable(exe)
		if err != nil {
			return nil, err
		}
		packages, unresolved, ok := browser.DebianPackages(inv.Context, path)
		if !ok {
			return browserDepsResult{Packages: []string{}}, nil
		}
		if len(unresolved) > 0 {
			// The rest still installs; the browser then lacks the libraries of
			// these entries, which `check` reports.
			_ = inv.Printer.Notice("warning: no package of this system provides: %s", strings.Join(unresolved, ", "))
		}
		if packages == nil {
			packages = []string{}
		}
		return browserDepsResult{Packages: packages}, nil
	})
}

// depsExecutable resolves the executable whose deb.deps `deps` reads: --exe,
// or else the pinned Chrome for Testing in the LeapMux cache directory. A
// symbolic link resolves to its target, beside which deb.deps lies.
func depsExecutable(raw string) (string, error) {
	path := raw
	if path == "" {
		installed, ok := browser.Installed("")
		if !ok {
			return "", cli.Newf(cli.CodeNotFound, "no Chrome for Testing is installed in %s", browser.DefaultChromeDir()).
				WithHint(`run "leapmux daemon worker browser install" first, or pass --exe`)
		}
		path = installed.Path
	} else {
		var err error
		if path, err = absolutePath(path); err != nil {
			return "", err
		}
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", cli.Newf(cli.CodeNotFound, "the executable %s does not exist", path).WithCause(err)
	}
	return resolved, nil
}

// browserDepsResult is the package list of `deps`. Its text form is one
// package per line, which apt-get takes as arguments.
type browserDepsResult struct {
	Packages []string `json:"packages"`
}

func (r browserDepsResult) QuietLines() []string { return r.Packages }

func newWorkerBrowserCheckCommand(deps modeDependencies) *cobra.Command {
	var exe string
	var strayTraffic bool
	return newWorkerBrowserLeaf(cli.Leaf{
		Use:   "check",
		Short: "Start the Worker's browser and report its version",
		Long: `Start the browser headless over the pipe, as the Worker does for a browser
tab, and print the version that it reports. A browser that cannot start fails
the command with the message that a browser tab would show.

Without --exe, it starts the browser that the Worker runs: browser_executable
of the config file or LEAPMUX_WORKER_BROWSER_EXECUTABLE, or else the
pinned Chrome for Testing in the LeapMux cache directory. It downloads
nothing. browser_no_sandbox of the config file or
LEAPMUX_WORKER_BROWSER_NO_SANDBOX applies as it does to the Worker.

With --stray-traffic, it also loads a loopback page through the egress proxy
of a browser tab and waits 10 seconds, and fails when the browser connects
anywhere else by itself.`,
		Examples: []cli.Example{
			{Command: "leapmux daemon worker browser check"},
			{
				Comment: "Check a browser, and that it sends no traffic of its own.",
				Command: "leapmux daemon worker browser check --exe /usr/local/bin/leapmux-browser --stray-traffic",
			},
		},
	}, func(fs *pflag.FlagSet) {
		fs.StringVar(&exe, "exe", "", "the browser executable to start (default: the browser that the Worker runs)")
		fs.BoolVar(&strayTraffic, "stray-traffic", false, "also fail when the browser connects anywhere but a loopback page by itself")
	}, func(inv *cli.Invocation, cfg *config.Config) (any, error) {
		explicit := cfg.BrowserExecutable
		if exe != "" {
			var err error
			if explicit, err = absolutePath(exe); err != nil {
				return nil, err
			}
		}
		availability := browser.Probe(inv.Context, browser.LocateConfig{ExplicitPath: explicit, DataDir: cfg.DataDir, AllowDownload: cfg.BrowserDownload})
		if !availability.Available {
			failure := &browser.UnavailableError{Reason: availability.Reason, InstallCommand: availability.InstallCommand}
			return nil, cli.Newf(cli.CodeUnavailable, "%s", failure)
		}
		if availability.Executable == "" {
			hint := `run "leapmux daemon worker browser install" to install it now, then check again`
			if runtime.GOOS == "linux" {
				hint = "run " + browser.SetupCommand + " to install and check the browser"
			}
			return nil, cli.Newf(cli.CodeNotFound, "no browser is installed yet: the Worker downloads Chrome for Testing %s at the first browser tab", availability.Version).WithHint("%s", hint)
		}
		ctx, cancel := context.WithTimeout(inv.Context, browserCheckTimeout)
		defer cancel()
		spinner := cli.StartSpinner(inv.Printer, "Starting the browser")
		defer spinner.Stop()
		return checkBrowser(ctx, availability.Executable, cfg.BrowserNoSandbox, strayTraffic, deps.checkStrayTrafficWindow(), spinner)
	})
}

// browserCheckResult is a browser that started, as `check` prints it.
type browserCheckResult struct {
	Executable string `json:"executable"`
	// Version is the product and the version that the running browser
	// reports, such as "Chrome/158.0.8127.107".
	Version string `json:"version"`
	// StrayTraffic is the result of --stray-traffic; nil without it.
	StrayTraffic *browserStrayTraffic `json:"stray_traffic,omitempty"`
}

// browserStrayTraffic is a stray-traffic check that passed: the egress proxy
// saw only the connections of the loopback page.
type browserStrayTraffic struct {
	Page        string `json:"page"`
	Connections int    `json:"connections"`
}

func (r browserCheckResult) QuietLines() []string { return []string{r.Version} }

// checkBrowser starts exe as the Worker does, and runs the stray-traffic
// check when strayTraffic is set.
func checkBrowser(ctx context.Context, exe string, noSandbox, strayTraffic bool, strayTrafficWindow time.Duration, spinner *cli.Spinner) (any, error) {
	// The browser's run directory goes into a directory of its own, never
	// into the Worker's data directory: a manager removes every run directory
	// of its data directory when it starts, which would remove the profile of
	// a running Worker's browser.
	dataDir, err := os.MkdirTemp("", "leapmux-browser-check-")
	if err != nil {
		return nil, fmt.Errorf("create a directory for the browser: %w", err)
	}
	defer func() { _ = os.RemoveAll(dataDir) }()
	m, err := browser.NewManager(browser.ManagerConfig{
		Locate:    browser.LocateConfig{ExplicitPath: exe, DataDir: dataDir},
		NoSandbox: noSandbox,
		// The check records nothing.
		Recorder: mediarecord.NewRecorder(mediarecord.Config{}),
	})
	if err != nil {
		return nil, err
	}
	defer m.Shutdown(browserCheckStopBudget)
	version, err := m.Start(ctx)
	if err != nil {
		return nil, browserUnavailable(err)
	}
	result := browserCheckResult{Executable: exe, Version: version}
	if !strayTraffic {
		return result, nil
	}
	spinner.Update(fmt.Sprintf("Watching the browser's connections for %s", strayTrafficWindow))
	report, err := m.CheckStrayTraffic(ctx, strayTrafficWindow)
	if err != nil {
		return nil, browserUnavailable(err)
	}
	if err := report.Err(); err != nil {
		return nil, cli.Wrap(cli.CodeInternal, err, "the stray-traffic check failed")
	}
	result.StrayTraffic = &browserStrayTraffic{Page: report.Page, Connections: len(report.Seen)}
	return result, nil
}

// browserUnavailable reports a browser that cannot run with the message of
// a browser tab.
func browserUnavailable(err error) error {
	if unavailable, ok := errors.AsType[*browser.UnavailableError](err); ok {
		return cli.Newf(cli.CodeUnavailable, "%s", unavailable.Reason).WithCause(err)
	}
	return err
}
