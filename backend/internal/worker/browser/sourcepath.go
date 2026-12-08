package browser

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
)

const (
	// maxIndexedSourceFiles stops the walk of a working directory; past it, a
	// relative path finds no source.
	maxIndexedSourceFiles = 200_000
	// sourceIndexRebuildCooldown spaces repeated full walks on lookup misses
	// so newly created files are discovered without re-walking on every miss.
	sourceIndexRebuildCooldown = 5 * time.Second
)

// errIndexFull stops the walk at maxIndexedSourceFiles.
var errIndexFull = errors.New("the working directory holds too many files to index")

// sourceIndex indexes the files of a session's working directory by file
// name, outside node_modules and .git, so a dev-server path such as
// /src/App.jsx resolves by its suffix.
type sourceIndex struct {
	root  string
	clock quartz.Clock

	mu          sync.Mutex
	built       bool
	lastRebuild time.Time
	full        bool
	builds      int
	byName      map[string][]string
}

func newSourceIndex(root string) *sourceIndex {
	return newSourceIndexWithClock(root, nil)
}

func newSourceIndexWithClock(root string, clock quartz.Clock) *sourceIndex {
	if clock == nil {
		clock = quartz.NewReal()
	}
	return &sourceIndex{root: root, clock: clock}
}

// lookup returns the files whose path relative to the root ends with suffix.
// It indexes the directory on first use, and indexes it again on a miss after
// sourceIndexRebuildCooldown has passed, for files that appeared since.
func (x *sourceIndex) lookup(suffix string) []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	justBuilt := !x.built
	if justBuilt {
		x.build()
	}
	matches := x.match(suffix)
	if len(matches) == 0 && !justBuilt && !x.full {
		now := x.clock.Now()
		if x.lastRebuild.IsZero() || now.Sub(x.lastRebuild) >= sourceIndexRebuildCooldown {
			x.lastRebuild = now
			x.build()
			matches = x.match(suffix)
		}
	}
	return matches
}

func (x *sourceIndex) match(suffix string) []string {
	if x.full {
		return nil
	}
	suffix = filepath.ToSlash(suffix)
	var out []string
	for _, rel := range x.byName[filepath.Base(suffix)] {
		if slashed := filepath.ToSlash(rel); slashed == suffix || strings.HasSuffix(slashed, "/"+suffix) {
			out = append(out, rel)
		}
	}
	return out
}

// build walks the root, skipping node_modules and .git, and following no
// symbolic link to a directory inside the root.
func (x *sourceIndex) build() {
	x.built = true
	x.builds++
	x.full = false
	x.byName = map[string][]string{}
	realRoot, err := filepath.EvalSymlinks(x.root)
	if err != nil {
		return
	}
	count := 0
	err = filepath.WalkDir(realRoot, func(entryPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if entryPath != realRoot && excludedSourceDirectory(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		count++
		if count > maxIndexedSourceFiles {
			return errIndexFull
		}
		rel, relErr := filepath.Rel(realRoot, entryPath)
		if relErr != nil {
			return nil
		}
		x.byName[d.Name()] = append(x.byName[d.Name()], rel)
		return nil
	})
	if errors.Is(err, errIndexFull) {
		x.full = true
		x.byName = nil
	}
}

// sourceFile holds the verified open file and its path relative to the
// working directory. The caller closes the file.
type sourceFile struct {
	file *os.File
	rel  string
}

// sourceCandidate holds the regular file identity from the rooted lookup.
type sourceCandidate struct {
	rel  string
	info fs.FileInfo
}

func (c sourceCandidate) open(root *os.Root) (sourceFile, bool) {
	file, err := root.OpenFile(c.rel, sourceReadFlags, 0)
	if err != nil {
		return sourceFile{}, false
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(c.info, info) {
		_ = file.Close()
		return sourceFile{}, false
	}
	return sourceFile{file: file, rel: filepath.ToSlash(c.rel)}, true
}

// resolveSourcePath turns the path that a page reported into an open file
// inside the working directory:
//   - An absolute path that exists is used as it is, and /@fs/<path> is that
//     absolute path.
//   - A dev-server URL path or a relative path resolves by suffix among the
//     indexed files. Under projectPath (Solid's $sdt_projectPath), a relative
//     path is tried there first. Several matches resolve to the one that
//     confirm accepts.
func resolveSourcePath(rootPath string, index *sourceIndex, given, projectPath string, confirm func(sourceFile) bool) (sourceFile, bool) {
	given = normalizeSourceSpecifier(given)
	if rootPath == "" || given == "" {
		return sourceFile{}, false
	}
	realRoot, err := filepath.EvalSymlinks(rootPath)
	if err != nil {
		return sourceFile{}, false
	}
	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return sourceFile{}, false
	}
	defer func() { _ = root.Close() }()
	if rest, ok := strings.CutPrefix(given, "/@fs/"); ok {
		return openSourcePath(root, filepath.FromSlash(viteSourcePath(rest)))
	}
	if filepath.IsAbs(given) {
		if _, err := os.Lstat(given); err == nil {
			return openSourcePath(root, given)
		}
	}
	slashed := filepath.ToSlash(given)
	if strings.Contains("/"+slashed+"/", "/../") {
		return sourceFile{}, false
	}
	relative := strings.TrimPrefix(path.Clean("/"+slashed), "/")
	if relative == "" {
		return sourceFile{}, false
	}
	if projectPath != "" && !strings.HasPrefix(given, "/") {
		if file, ok := openSourcePath(root, filepath.Join(projectPath, filepath.FromSlash(relative))); ok {
			return file, true
		}
	}
	var candidates []sourceCandidate
	for _, rel := range index.lookup(relative) {
		if candidate, ok := checkSourcePath(root, filepath.Join(realRoot, rel)); ok {
			candidates = append(candidates, candidate)
		}
	}
	if len(candidates) == 1 {
		return candidates[0].open(root)
	}
	if confirm == nil {
		return sourceFile{}, false
	}
	var confirmed sourceFile
	for _, candidate := range candidates {
		file, ok := candidate.open(root)
		if !ok {
			continue
		}
		if !confirm(file) {
			_ = file.file.Close()
			continue
		}
		if confirmed.file != nil {
			_ = file.file.Close()
			_ = confirmed.file.Close()
			return sourceFile{}, false
		}
		confirmed = file
	}
	return confirmed, confirmed.file != nil
}

func openSourcePath(root *os.Root, path string) (sourceFile, bool) {
	candidate, ok := checkSourcePath(root, path)
	if !ok {
		return sourceFile{}, false
	}
	return candidate.open(root)
}

// checkSourcePath resolves links and checks that the target is a regular
// file within the open root, outside node_modules and .git.
func checkSourcePath(root *os.Root, path string) (sourceCandidate, bool) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return sourceCandidate{}, false
	}
	rel, err := filepath.Rel(root.Name(), real)
	if err != nil || !filepath.IsLocal(rel) {
		return sourceCandidate{}, false
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if excludedSourceDirectory(part) {
			return sourceCandidate{}, false
		}
	}
	info, err := root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() {
		return sourceCandidate{}, false
	}
	return sourceCandidate{rel: rel, info: info}, true
}

func excludedSourceDirectory(part string) bool {
	return strings.EqualFold(part, "node_modules") || strings.EqualFold(part, ".git")
}

// viteSourcePath restores the leading slash of a POSIX path from a Vite
// /@fs/ URL. Drive and UNC paths already carry their volumes.
func viteSourcePath(path string) string {
	if strings.HasPrefix(path, "/") ||
		(len(path) >= 2 && path[1] == ':' &&
			(('A' <= path[0] && path[0] <= 'Z') || ('a' <= path[0] && path[0] <= 'z'))) {
		return path
	}
	return "/" + path
}
