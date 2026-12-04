// Package shelldiscovery identifies installed shells without running their startup files.
package shelldiscovery

import (
	"bufio"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

var knownShells = []string{"sh", "bash", "zsh", "fish", "nu", "elvish", "pwsh", "powershell"}

// BaseName returns the canonical kind-name of a shell path: lowercased,
// `.exe`-stripped, splitting on both "/" and "\" regardless of host OS so
// Windows paths compare correctly on Unix builds (where filepath.Base would
// leave `C:\...\pwsh.exe` intact).
func BaseName(p string) string {
	base := p
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		base = p[i+1:]
	}
	name := strings.TrimSuffix(strings.ToLower(base), ".exe")
	switch name {
	case "bsd-csh":
		return "csh"
	case "nushell":
		return "nu"
	default:
		return name
	}
}

// TerminalChoices returns the configured default followed by the first executable
// for each other shell on PATH. A terminal can retain a manually configured path.
func TerminalChoices() (shells []string, defaultShell string) {
	defaultShell = resolveDefaultShellOnce()
	// Place the default shell first so it appears at the top of
	// the UI dropdown.
	if defaultShell != "" {
		shells = append(shells, defaultShell)
	}

	defaultBase := BaseName(defaultShell)
	for _, name := range knownShells {
		if name == defaultBase {
			continue
		}
		path, err := exec.LookPath(name)
		if err != nil && name == "nu" {
			path, err = exec.LookPath("nushell")
		}
		if err != nil {
			continue
		}
		shells = append(shells, path)
	}

	slog.Info("available shells resolved", "shells", shells, "default", defaultShell)
	return shells, defaultShell
}

// PlatformDefault returns the OS login shell hint without consulting user shell settings.
func PlatformDefault() string { return detectDefaultShell() }

func resolveDefaultShellOnce() string {
	if shell := resolveShellEnv("LEAPMUX_DEFAULT_SHELL"); shell != "" {
		slog.Debug("default shell from LEAPMUX_DEFAULT_SHELL", "shell", shell)
		return shell
	}
	if shell := os.Getenv("SHELL"); shell != "" {
		slog.Debug("default shell from $SHELL", "shell", shell)
		return shell
	}
	shell := detectDefaultShell()
	slog.Debug("default shell from platform detection", "shell", shell)
	return shell
}

// resolveShellEnv reads the named environment variable and, if it contains a
// bare command name (no path separator), resolves it to an absolute path via
// exec.LookPath.  Returns "" when the variable is unset/empty or lookup fails.
func resolveShellEnv(name string) string {
	val := os.Getenv(name)
	if val == "" {
		return ""
	}
	if filepath.IsAbs(val) {
		return val
	}
	// Bare command name – resolve via PATH.
	abs, err := exec.LookPath(val)
	if err != nil {
		slog.Info("failed to resolve shell env via LookPath", "env", name, "value", val, "error", err)
		return ""
	}
	return abs
}

// Inventory contains only executable files the account can find. Default is
// empty if the configured login shell is absent.
type Inventory struct {
	Paths   []string
	Default string
}

// Discover inspects the account's current PATH and the platform's shell locations.
// It keeps separate invocation modes such as sh and bash for the same binary.
func Discover() Inventory {
	return DiscoverAccount(os.Getenv, filepath.SplitList(os.Getenv("PATH")), "")
}

// DiscoverAccount uses the destination's search directories and settings.
// It does not run any shell initialization.
func DiscoverAccount(getenv func(string) string, directories []string, preferred string) Inventory {
	var candidates []string
	if runtime.GOOS == "windows" {
		if programs := getenv("ProgramFiles"); filepath.IsAbs(programs) {
			for _, edition := range []string{"7", "7-preview"} {
				candidates = append(candidates, filepath.Join(programs, "PowerShell", edition, "pwsh.exe"))
			}
		}
		if windows := getenv("SystemRoot"); filepath.IsAbs(windows) {
			candidates = append(candidates, filepath.Join(windows, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"))
		}
	} else if f, err := os.Open("/etc/shells"); err == nil {
		defer func() { _ = f.Close() }()
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			name, _, _ := strings.Cut(scanner.Text(), "#")
			if path := strings.TrimSpace(name); filepath.IsAbs(path) {
				candidates = append(candidates, path)
			}
		}
	}
	directories = append([]string(nil), directories...)
	if runtime.GOOS != "windows" {
		directories = append(directories, "/bin", "/usr/bin", "/usr/local/bin", "/opt/microsoft/powershell/7")
		if runtime.GOOS == "darwin" {
			directories = append(directories, "/opt/homebrew/bin", "/usr/local/microsoft/powershell/7")
		} else {
			directories = append(directories, "/snap/bin")
		}
	}
	if preferred == "" {
		preferred = detectDefaultShell()
	}
	hints := []string{getenv("LEAPMUX_DEFAULT_SHELL"), getenv("SHELL"), preferred}
	return discover(hints, directories, candidates)
}

func discover(hints, directories, candidates []string) Inventory {
	var result Inventory
	seen := make(map[string]bool)
	add := func(path string) string {
		if !filepath.IsAbs(path) {
			return ""
		}
		if runtime.GOOS == "windows" && filepath.Ext(path) == "" {
			path += ".exe"
		}
		path, err := exec.LookPath(path)
		if err != nil {
			return ""
		}
		// Keep the invocation name when following a link. The same file can
		// implement different shells depending on argv[0].
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return ""
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return ""
		}
		key := BaseName(path) + "\x00" + resolved
		if runtime.GOOS == "windows" {
			if !strings.EqualFold(filepath.Ext(path), ".exe") {
				return ""
			}
			key = strings.ToLower(key)
		}
		if !seen[key] {
			seen[key] = true
			result.Paths = append(result.Paths, path)
		}
		return path
	}
	for _, hint := range hints {
		if filepath.IsAbs(hint) {
			result.Default = add(hint)
		} else if hint != "" && filepath.Base(hint) == hint {
			for _, dir := range directories {
				if result.Default = add(filepath.Join(dir, hint)); result.Default != "" {
					break
				}
			}
		}
		if result.Default != "" {
			break
		}
	}
	for _, dir := range directories {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, name := range knownShells {
			add(filepath.Join(dir, name))
		}
		for _, name := range []string{"nushell", "pwsh-preview", "powershell-preview"} {
			add(filepath.Join(dir, name))
		}
	}
	for _, path := range candidates {
		add(path)
	}
	return result
}
