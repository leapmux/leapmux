package devtools

import (
	"iter"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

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

func sameCommandEntry(first, second string) bool {
	if first == "" || second == "" {
		return false
	}
	return samePath(first, filepath.Join(filepath.Dir(first), filepath.Base(second))) &&
		sameDirectory(filepath.Dir(first), filepath.Dir(second))
}

// commandSearchPath omits relative directories and the private PATH entry a
// Worker supplies to its tabs. Neither represents a persistent installation.
func commandSearchPath(getenv func(string) string, runtimeDir string) []string {
	return searchPathEntries(filepath.SplitList(getenv("PATH")), runtimeDir)
}

func searchPathEntries(entries []string, runtimeDir string) []string {
	var dirs []string
	for _, dir := range entries {
		if filepath.IsAbs(dir) && commandPathInScope(dir) && !sameDirectory(dir, runtimeDir) {
			if !slices.Contains(dirs, dir) {
				dirs = append(dirs, dir)
			}
		}
	}
	return dirs
}

func commandFilename(spelling string) string {
	if runtime.GOOS == "windows" {
		return spelling + ".exe"
	}
	return spelling
}

func commandPathExtensions(value string) []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	if value == "" {
		value = ".COM;.EXE;.BAT;.CMD"
	}
	extensions := []string{}
	for _, ext := range strings.Split(strings.ToLower(value), ";") {
		ext = strings.TrimSpace(ext)
		if len(ext) > 1 && ext[0] == '.' && !strings.ContainsAny(ext, `/\:*?"<>|`) && !slices.Contains(extensions, ext) {
			extensions = append(extensions, ext)
		}
	}
	return extensions
}

func (s accountSearchPath) commandCandidates(spelling string, directories []string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for _, dir := range directories {
			base := filepath.Join(dir, spelling)
			if s.extensions == nil {
				if !yield(base) {
					return
				}
				continue
			}
			for _, ext := range s.extensions {
				if !yield(base + ext) {
					return
				}
			}
		}
	}
}

func (s accountSearchPath) winningCommand(spelling string, directories []string, projected func(string) bool) string {
	for path := range s.commandCandidates(spelling, directories) {
		switch {
		case projected != nil && projected(path):
			return path
		case s.extensions == nil:
			if executable, err := exec.LookPath(path); err == nil && regularCommand(executable) {
				return executable
			}
		case regularCommand(path):
			return path
		}
	}
	return ""
}

func regularCommand(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// StableSetupCLI rejects temporary/cache executable paths that disappear after
// a transient session ends.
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
	if strings.Contains(path, "/.cache/") || strings.Contains(path, "/Library/Caches/") {
		return ""
	}
	temp, err := filepath.Abs(os.TempDir())
	if err != nil {
		return ""
	}
	temp, err = filepath.EvalSymlinks(temp)
	if err != nil {
		return ""
	}
	if rel, err := filepath.Rel(temp, resolved); err == nil && filepath.IsLocal(rel) {
		return ""
	}
	return resolved
}

// StableWorkerCLI separates an SSH bridge's versioned cache from an executable
// installed by the OS account.
func StableWorkerCLI(program, dataDir string) string {
	source := StableSetupCLI(program)
	if source == "" || dataDir == "" {
		return source
	}
	cleanData := filepath.Clean(dataDir)
	if resolvedData, err := filepath.EvalSymlinks(cleanData); err == nil {
		cleanData = resolvedData
	}
	parent := filepath.Dir(cleanData)
	if filepath.Base(parent) == "hubs" || filepath.Base(parent) == "ephemeral" {
		cache := filepath.Join(filepath.Dir(parent), "bin")
		if resolvedCache, err := filepath.EvalSymlinks(cache); err == nil {
			cache = resolvedCache
		}
		if rel, err := filepath.Rel(cache, source); err == nil && filepath.IsLocal(rel) {
			return ""
		}
	}
	return source
}
