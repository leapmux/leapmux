// Package accountpaths gives the directories where LeapMux keeps the files of
// an account, following the XDG Base Directory specification:
//
//   - Config  (XDG_CONFIG_HOME,  default ~/.config/leapmux)      -- user-editable configuration
//   - Data    (XDG_DATA_HOME,    default ~/.local/share/leapmux) -- durable application data
//   - State   (XDG_STATE_HOME,   default ~/.local/state/leapmux) -- machine-local persistent state and logs
//   - Cache   (XDG_CACHE_HOME,   default ~/.cache/leapmux)       -- regenerable/redownloadable caches
//   - Runtime (XDG_RUNTIME_DIR,  fallback private temp dir)      -- ephemeral live sockets, locks, and run dirs
//
// As the specification requires, an XDG variable that does not hold an absolute
// path is ignored. On Windows, when an XDG variable is unset or relative,
// configuration falls back to %APPDATA%\leapmux and data, state, and cache fall
// back to %LOCALAPPDATA%\leapmux\{data,state,cache} (or the home-relative XDG
// defaults when those Windows variables are absent).
package accountpaths

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/leapmux/leapmux/internal/util/canonicalpath"
	"github.com/leapmux/leapmux/util/pathutil"
)

// The default roots, before ~ expansion, which apply on Unix (and on Windows
// when neither XDG_* nor APPDATA/LOCALAPPDATA gives an absolute root).
const (
	DefaultConfigRoot = "~/.config/leapmux"
	DefaultDataRoot   = "~/.local/share/leapmux"
	DefaultStateRoot  = "~/.local/state/leapmux"
	DefaultCacheRoot  = "~/.cache/leapmux"
)

// RuntimeDirEnv overrides RuntimeRoot with an explicit directory. Used when an
// operator or test needs a shorter or isolated socket root.
const RuntimeDirEnv = "LEAPMUX_RUNTIME_DIR"

// ConfigRoot returns the configuration root that getenv selects. The default
// starts with ~ on Unix, so that help text can print it without embedding the
// machine's home directory.
func ConfigRoot(getenv func(string) string) string {
	return configRootFor(runtime.GOOS, getenv)
}

// DataRoot returns the data root that getenv selects.
func DataRoot(getenv func(string) string) string {
	return dataRootFor(runtime.GOOS, getenv)
}

// StateRoot returns the state root that getenv selects.
//
// state_root in desktop/rust/src/desktop_log.rs repeats this rule for the log
// file of LeapMux Desktop. The shell must also log a sidecar that does not
// start, so it cannot ask the Go code. Change both together.
func StateRoot(getenv func(string) string) string {
	return stateRootFor(runtime.GOOS, getenv)
}

// CacheRoot returns the cache root that getenv selects.
func CacheRoot(getenv func(string) string) string {
	return cacheRootFor(runtime.GOOS, getenv)
}

// RuntimeRoot returns the absolute runtime root that getenv selects:
// LEAPMUX_RUNTIME_DIR when absolute, else <XDG_RUNTIME_DIR>/leapmux when
// absolute, else a per-account private directory under the system temporary
// directory.
func RuntimeRoot(getenv func(string) string) string {
	if getenv != nil {
		if dir := getenv(RuntimeDirEnv); isAbsPath(dir) {
			return filepath.Clean(dir)
		}
		if base := getenv("XDG_RUNTIME_DIR"); isAbsPath(base) {
			return filepath.Join(base, "leapmux")
		}
	}
	return defaultRuntimeRoot()
}

// ShortRuntimeRoot returns the shortest per-account private runtime directory
// on this platform (for Unix domain sockets whose path exceeds the kernel
// sockaddr_un limit under RuntimeRoot).
func ShortRuntimeRoot() string {
	return shortRuntimeRoot()
}

// ConfigFile returns the default configuration file of mode:
// <config root>/<mode>/<mode>.yaml.
func ConfigFile(getenv func(string) string, mode string) string {
	return join(ConfigRoot(getenv), mode, mode+".yaml")
}

// DataDir returns the default data directory of mode: <data root>/<mode>.
func DataDir(getenv func(string) string, mode string) string {
	return join(DataRoot(getenv), mode)
}

// StateDir returns the default state directory of mode: <state root>/<mode>.
func StateDir(getenv func(string) string, mode string) string {
	return join(StateRoot(getenv), mode)
}

// CacheDir returns a subdirectory under the cache root: <cache root>/<elem...>.
func CacheDir(getenv func(string) string, elem ...string) string {
	return join(CacheRoot(getenv), elem...)
}

// ConfigRootIn returns the configuration root with ~ expanded against home,
// which must be absolute.
func ConfigRootIn(getenv func(string) string, home string) string {
	return pathutil.ExpandHome(ConfigRoot(getenv), home)
}

// DataRootIn returns the data root with ~ expanded against home, which must be
// absolute.
func DataRootIn(getenv func(string) string, home string) string {
	return pathutil.ExpandHome(DataRoot(getenv), home)
}

// StateRootIn returns the state root with ~ expanded against home, which must
// be absolute.
func StateRootIn(getenv func(string) string, home string) string {
	return pathutil.ExpandHome(StateRoot(getenv), home)
}

// CacheRootIn returns the cache root with ~ expanded against home, which must
// be absolute.
func CacheRootIn(getenv func(string) string, home string) string {
	return pathutil.ExpandHome(CacheRoot(getenv), home)
}

// InstanceHash derives a stable 16-hex-character key for a canonical data
// directory. It identifies the instance's runtime directory and, for data
// directories outside DataRoot, its state directory.
func InstanceHash(canonicalDataDir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(canonicalDataDir)))
	return fmt.Sprintf("%x", sum[:8])
}

// StateDirFor returns the state directory corresponding to canonicalDataDir.
//
// When canonicalDataDir sits inside DataRoot (e.g. ~/.local/share/leapmux/hub
// or ~/.local/share/leapmux/solo/worker), StateDirFor mirrors that relative
// path under StateRoot (e.g. ~/.local/state/leapmux/hub or
// ~/.local/state/leapmux/solo/worker). When canonicalDataDir is outside
// DataRoot (e.g. a custom --data-dir or test TempDir), StateDirFor isolates it
// under <StateRoot>/instances/<InstanceHash>.
func StateDirFor(getenv func(string) string, home, canonicalDataDir string) string {
	stateRoot := StateRootIn(getenv, home)
	dataRoot := DataRootIn(getenv, home)
	if resolved, err := canonicalpath.Directory(dataRoot); err == nil {
		dataRoot = resolved
	}
	if resolved, err := canonicalpath.Directory(canonicalDataDir); err == nil {
		canonicalDataDir = resolved
	} else {
		canonicalDataDir = filepath.Clean(canonicalDataDir)
	}
	if rel, ok := strictRelativeSubpath(dataRoot, canonicalDataDir); ok {
		return filepath.Join(stateRoot, rel)
	}
	return filepath.Join(stateRoot, "instances", InstanceHash(canonicalDataDir))
}

// StateDirVariables returns the names of the variables that a user can set to
// change the result of StateDirFor. A process that starts LeapMux in another
// environment must pass them on, so that both processes use one directory.
func StateDirVariables() []string {
	return []string{"XDG_STATE_HOME", "XDG_DATA_HOME"}
}

// StateDirForDataDir resolves the state directory for dataDir using the
// current process environment and home directory.
func StateDirForDataDir(dataDir string) (string, error) {
	if dataDir == "" {
		return "", fmt.Errorf("accountpaths: data directory is required")
	}
	refuseAccountStateInTest()
	canonical, err := canonicalpath.Directory(dataDir)
	if err != nil {
		canonical = filepath.Clean(dataDir)
	}
	// If StateRoot is already absolute (e.g. XDG_STATE_HOME or Windows
	// LOCALAPPDATA), home is only needed to check whether dataDir is inside
	// DataRoot.
	home, homeErr := os.UserHomeDir()
	if homeErr != nil {
		if root := StateRoot(os.Getenv); isAbsPath(root) {
			return filepath.Join(root, "instances", InstanceHash(canonical)), nil
		}
		return "", fmt.Errorf("accountpaths: resolve home directory: %w", homeErr)
	}
	return StateDirFor(os.Getenv, home, canonical), nil
}

// RuntimeDirFor returns the short runtime directory for canonicalDataDir under
// RuntimeRoot(getenv): <RuntimeRoot>/<InstanceHash>.
func RuntimeDirFor(getenv func(string) string, canonicalDataDir string) string {
	return filepath.Join(RuntimeRoot(getenv), InstanceHash(canonicalDataDir))
}

// RuntimeDirForDataDir canonicalizes dataDir and returns its runtime directory
// under RuntimeRoot(os.Getenv).
func RuntimeDirForDataDir(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	canonical, err := canonicalpath.Directory(dataDir)
	if err != nil {
		canonical = filepath.Clean(dataDir)
	}
	return RuntimeDirFor(os.Getenv, canonical)
}

func configRootFor(goos string, getenv func(string) string) string {
	if base := envValue(getenv, "XDG_CONFIG_HOME"); isAbsForOS(goos, base) {
		return joinForOS(goos, base, "leapmux")
	}
	if goos == "windows" {
		if base := envValue(getenv, "APPDATA"); isAbsForOS(goos, base) {
			return joinForOS(goos, base, "leapmux")
		}
	}
	return DefaultConfigRoot
}

func dataRootFor(goos string, getenv func(string) string) string {
	if base := envValue(getenv, "XDG_DATA_HOME"); isAbsForOS(goos, base) {
		return joinForOS(goos, base, "leapmux")
	}
	if goos == "windows" {
		if base := envValue(getenv, "LOCALAPPDATA"); isAbsForOS(goos, base) {
			return joinForOS(goos, base, "leapmux", "data")
		}
	}
	return DefaultDataRoot
}

func stateRootFor(goos string, getenv func(string) string) string {
	if base := envValue(getenv, "XDG_STATE_HOME"); isAbsForOS(goos, base) {
		return joinForOS(goos, base, "leapmux")
	}
	if goos == "windows" {
		if base := envValue(getenv, "LOCALAPPDATA"); isAbsForOS(goos, base) {
			return joinForOS(goos, base, "leapmux", "state")
		}
	}
	return DefaultStateRoot
}

func cacheRootFor(goos string, getenv func(string) string) string {
	if base := envValue(getenv, "XDG_CACHE_HOME"); isAbsForOS(goos, base) {
		return joinForOS(goos, base, "leapmux")
	}
	if goos == "windows" {
		if base := envValue(getenv, "LOCALAPPDATA"); isAbsForOS(goos, base) {
			return joinForOS(goos, base, "leapmux", "cache")
		}
	}
	return DefaultCacheRoot
}

func envValue(getenv func(string) string, name string) string {
	if getenv == nil {
		return ""
	}
	return getenv(name)
}

func isAbsPath(p string) bool {
	return isAbsForOS(runtime.GOOS, p)
}

func isAbsForOS(goos, p string) bool {
	if p == "" {
		return false
	}
	if goos == "windows" {
		// Accept drive-rooted paths (C:\... or C:/...) and UNC paths (\\...)
		// so Windows behavior is unit-testable on Unix hosts as well.
		if len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
			return true
		}
		if strings.HasPrefix(p, `\\`) {
			return true
		}
		return false
	}
	return filepath.IsAbs(p)
}

func joinForOS(goos, base string, elem ...string) string {
	if goos == "windows" && runtime.GOOS != "windows" {
		base = strings.TrimRight(base, `\/`)
		for _, e := range elem {
			base += `\` + e
		}
		return base
	}
	return filepath.Join(append([]string{base}, elem...)...)
}

// join joins the elements to a root. A root that starts with ~ keeps the
// slashes of its default, so that help text and pathutil.ExpandHome read it
// the same way on every platform.
func join(root string, elem ...string) string {
	if filepath.IsAbs(root) {
		return filepath.Join(append([]string{root}, elem...)...)
	}
	for _, e := range elem {
		root += "/" + e
	}
	return root
}

// strictRelativeSubpath reports whether target is strictly nested inside base
// (not equal to base and not escaping via ..), returning the relative path.
func strictRelativeSubpath(base, target string) (string, bool) {
	if base == "" || target == "" {
		return "", false
	}
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "" || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}
