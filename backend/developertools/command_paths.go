package developertools

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

type commandDirectory struct {
	kind   leapmuxv1.SetupDirectory
	path   string
	onPath bool
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func sameDirectory(a, b string) bool {
	if samePath(a, b) {
		return true
	}
	if a == "" || b == "" {
		return false
	}
	first, err := os.Stat(a)
	if err != nil || !first.IsDir() {
		return false
	}
	second, err := os.Stat(b)
	return err == nil && os.SameFile(first, second)
}

// commandSearchPath omits relative directories and the private PATH entry a
// Worker supplies to its tabs. Neither represents a persistent installation.
func commandSearchPath(getenv func(string) string, runtimeDir string) []string {
	var dirs []string
	for _, dir := range filepath.SplitList(getenv("PATH")) {
		if filepath.IsAbs(dir) && commandPathInScope(dir) && !sameDirectory(dir, runtimeDir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

func commandDirectories(a Account, getenv func(string) string, dirs []string) []commandDirectory {
	user, system := joinUnder(a.Home, ".local", "bin"), systemCommandDir(a, getenv)
	if runtime.GOOS == "windows" {
		user = joinUnder(a.LocalData, "LeapMux", "bin")
	}
	result := []commandDirectory{{kind: leapmuxv1.SetupDirectory_SETUP_DIRECTORY_USER, path: user}, {kind: leapmuxv1.SetupDirectory_SETUP_DIRECTORY_SYSTEM, path: system}}
	for i := range result {
		dir := &result[i]
		for _, entry := range dirs {
			if sameDirectory(entry, dir.path) {
				dir.onPath = true
				break
			}
			if runtime.GOOS != "windows" && dir.kind == leapmuxv1.SetupDirectory_SETUP_DIRECTORY_USER && sameDirectory(entry, joinUnder(a.Home, "bin")) {
				dir.path, dir.onPath = entry, true
				break
			}
		}
	}
	return result
}

func commandFilename(spelling string) string {
	if runtime.GOOS == "windows" {
		return spelling + ".exe"
	}
	return spelling
}

func winningCommand(spelling string, dirs []string) string {
	for _, dir := range dirs {
		path, err := exec.LookPath(filepath.Join(dir, spelling))
		if err == nil {
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				return path
			}
		}
	}
	return ""
}

func commandObservation(path, winner string, managed *leapmuxv1.SetupManagedFile) (leapmuxv1.SetupState, string) {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return leapmuxv1.SetupState_SETUP_STATE_ABSENT, ""
	case err != nil:
		return leapmuxv1.SetupState_SETUP_STATE_UNAVAILABLE, err.Error()
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			return leapmuxv1.SetupState_SETUP_STATE_UNAVAILABLE, err.Error()
		}
		if managed == nil || !samePath(managed.GetPath(), path) || target != managed.GetLinkTarget() {
			return leapmuxv1.SetupState_SETUP_STATE_UNMANAGED, "This link is managed outside LeapMux setup."
		}
		if _, err := os.Stat(path); err != nil {
			return leapmuxv1.SetupState_SETUP_STATE_OWNED_BROKEN, "The recorded link no longer resolves to the CLI."
		}
	case !info.Mode().IsRegular():
		return leapmuxv1.SetupState_SETUP_STATE_UNAVAILABLE, "Another type of file occupies this path."
	default:
		return leapmuxv1.SetupState_SETUP_STATE_UNMANAGED, "A regular file already occupies this path."
	}
	if winner != "" && !samePath(path, winner) {
		return leapmuxv1.SetupState_SETUP_STATE_SHADOWED, "Another command appears earlier on PATH."
	}
	return leapmuxv1.SetupState_SETUP_STATE_CURRENT, ""
}

// A cache used to serve an SSH Worker may disappear at the end of its
// connection. It remains a completion generator for that running Worker.
func StableSetupCLI(program string) string {
	if !filepath.IsAbs(program) {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(program)
	if err != nil {
		return ""
	}
	if fixtureCommandSource(resolved) {
		return resolved
	}
	path := filepath.ToSlash(resolved)
	if strings.Contains(path, "/.cache/") || strings.Contains(path, "/Library/Caches/") || strings.HasPrefix(resolved, os.TempDir()+string(os.PathSeparator)) {
		return ""
	}
	return resolved
}

// StableWorkerCLI separates an SSH bridge's versioned cache from an executable
// installed by the OS account. Both can generate completion for a running Worker.
func StableWorkerCLI(program, dataDir string) string {
	source := StableSetupCLI(program)
	parent := filepath.Dir(dataDir)
	if source != "" && (filepath.Base(parent) == "hubs" || filepath.Base(parent) == "ephemeral") {
		cache := filepath.Join(filepath.Dir(parent), "bin")
		if rel, err := filepath.Rel(cache, source); err == nil && filepath.IsLocal(rel) {
			return ""
		}
	}
	return source
}
