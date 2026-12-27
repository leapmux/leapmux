package launch

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/leapmux/leapmux/internal/util/shellenv"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

// Environment holds the shell, PATH entries, PATHEXT, and requested variable
// values captured from a fresh launch shell. Values may contain secrets; callers
// must only check presence or pass them to a redactor.
type Environment struct {
	Shell      string
	LoginShell bool
	Path       []string
	PathExt    string
	Values     map[string]string
	Result     ProbeResult
}

// ReadEnvironment reads PATH, PATHEXT, and the requested variables from the
// configured shell.
func ReadEnvironment(ctx context.Context, shellPath string, loginShell bool, variables []string) Environment {
	shell := shellPath
	if shell == "" {
		shell = terminal.ResolveDefaultShell()
	}
	requested := make([]string, 0, len(variables)+2)
	seen := make(map[string]struct{}, len(variables)+2)
	addVar := func(name string) {
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		requested = append(requested, name)
	}
	addVar("PATH")
	addVar("PATHEXT")
	for _, v := range variables {
		addVar(v)
	}

	snapshot, result := ShellEnv(ctx, shellenv.Options{
		Shell:      shell,
		LoginShell: loginShell,
		Variables:  requested,
	})
	if !result.Settled() {
		return Environment{
			Shell:      shell,
			LoginShell: loginShell,
			Result:     result,
		}
	}

	values := make(map[string]string, len(variables))
	for _, v := range variables {
		if val := snapshot.Values[v]; val != "" {
			values[v] = val
		}
	}

	return Environment{
		Shell:      shell,
		LoginShell: loginShell,
		Path:       splitPathEntries(snapshot.Values["PATH"]),
		PathExt:    snapshot.Values["PATHEXT"],
		Values:     values,
		Result:     result,
	}
}

func splitPathEntries(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := filepath.SplitList(raw)
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		out = append(out, part)
	}
	return out
}

// FindExecutables walks path directories in order and returns each matching
// executable file once. Empty, relative, repeated, and absent directories are
// skipped. On Windows, pathExt determines executable extensions.
func FindExecutables(path []string, pathExt string, names []string) []string {
	return findExecutables(path, pathExt, names, runtime.GOOS == "windows")
}

func findExecutables(path []string, pathExt string, names []string, isWindows bool) []string {
	if len(path) == 0 || len(names) == 0 {
		return nil
	}
	validNames := make([]string, 0, len(names))
	for _, name := range names {
		if validNativeProgramName(name) {
			validNames = append(validNames, name)
		}
	}
	if len(validNames) == 0 {
		return nil
	}

	var winCandidates []string
	if isWindows {
		exts := parsePathExt(pathExt)
		for _, name := range validNames {
			for _, target := range windowsCandidateFilenames(name, exts) {
				winCandidates = append(winCandidates, strings.ToLower(target))
			}
		}
	}

	seenDirs := make(map[string]struct{}, len(path))
	seenFiles := make(map[string]struct{})
	var found []string

	for _, rawDir := range path {
		if rawDir == "" || !filepath.IsAbs(rawDir) {
			continue
		}
		cleanDir := filepath.Clean(rawDir)
		dirKey := cleanDir
		if isWindows {
			dirKey = strings.ToLower(cleanDir)
		}
		if _, dup := seenDirs[dirKey]; dup {
			continue
		}
		seenDirs[dirKey] = struct{}{}

		info, err := os.Stat(cleanDir)
		if err != nil || !info.IsDir() {
			continue
		}

		found = appendExecutablesInDir(found, cleanDir, validNames, winCandidates, isWindows, seenFiles)
	}

	return found
}

func appendExecutablesInDir(
	found []string,
	cleanDir string,
	validNames []string,
	winCandidates []string,
	isWindows bool,
	seenFiles map[string]struct{},
) []string {
	if isWindows {
		entries, err := os.ReadDir(cleanDir)
		if err != nil {
			return found
		}
		byLowerName := make(map[string][]string, len(entries))
		for _, entry := range entries {
			lower := strings.ToLower(entry.Name())
			byLowerName[lower] = append(byLowerName[lower], entry.Name())
		}
		for _, lowerTarget := range winCandidates {
			for _, actualName := range byLowerName[lowerTarget] {
				candidate := filepath.Join(cleanDir, actualName)
				fi, err := os.Stat(candidate)
				if err != nil || fi.IsDir() {
					continue
				}
				fileKey := strings.ToLower(candidate)
				if _, dup := seenFiles[fileKey]; dup {
					continue
				}
				seenFiles[fileKey] = struct{}{}
				found = append(found, candidate)
			}
		}
		return found
	}

	for _, name := range validNames {
		candidate := filepath.Join(cleanDir, name)
		fi, err := os.Stat(candidate)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
			continue
		}
		if _, dup := seenFiles[candidate]; dup {
			continue
		}
		seenFiles[candidate] = struct{}{}
		found = append(found, candidate)
	}
	return found
}

func parsePathExt(raw string) []string {
	var exts []string
	seen := make(map[string]struct{})
	for part := range strings.SplitSeq(raw, ";") {
		ext := strings.TrimSpace(part)
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		lower := strings.ToLower(ext)
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		exts = append(exts, lower)
	}
	if len(exts) == 0 {
		return []string{".com", ".exe", ".bat", ".cmd"}
	}
	return exts
}

func windowsCandidateFilenames(name string, exts []string) []string {
	lowerName := strings.ToLower(name)
	for _, ext := range exts {
		if strings.HasSuffix(lowerName, ext) {
			return []string{name}
		}
	}
	candidates := make([]string, 0, len(exts))
	for _, ext := range exts {
		candidates = append(candidates, name+ext)
	}
	return candidates
}
