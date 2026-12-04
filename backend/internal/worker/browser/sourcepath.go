package browser

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// maxIndexedSourceFiles stops the walk of a working directory; past it, a
// relative path finds no source.
const maxIndexedSourceFiles = 200_000

// errIndexFull stops the walk at maxIndexedSourceFiles.
var errIndexFull = errors.New("the working directory holds too many files to index")

// sourceIndex indexes the files of a session's working directory by file
// name, outside node_modules and .git, so a dev-server path such as
// /src/App.jsx resolves by its suffix.
type sourceIndex struct {
	root string

	mu      sync.Mutex
	built   bool
	rebuilt bool
	full    bool
	byName  map[string][]string
}

func newSourceIndex(root string) *sourceIndex {
	return &sourceIndex{root: root}
}

// lookup returns the files whose path relative to the root ends with suffix.
// It indexes the directory on first use, and indexes it again once when a
// lookup finds nothing, for a file that appeared since.
func (x *sourceIndex) lookup(suffix string) []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.built {
		x.build()
	}
	matches := x.match(suffix)
	if len(matches) == 0 && !x.rebuilt {
		x.rebuilt = true
		x.build()
		matches = x.match(suffix)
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
// symbolic link to a directory.
func (x *sourceIndex) build() {
	x.built = true
	x.full = false
	x.byName = map[string][]string{}
	count := 0
	err := filepath.WalkDir(x.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != x.root && (d.Name() == "node_modules" || d.Name() == ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		count++
		if count > maxIndexedSourceFiles {
			return errIndexFull
		}
		rel, relErr := filepath.Rel(x.root, path)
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

// sourceFile is a resolved source file: its path on disk and its path
// relative to the working directory.
type sourceFile struct {
	abs string
	rel string
}

// resolveSourcePath turns the path that a page reported into a file on disk
// inside root:
//   - An absolute path that exists is used as it is, and /@fs/<path> is that
//     absolute path.
//   - A dev-server URL path or a relative path resolves by suffix among the
//     indexed files. Under projectPath (Solid's $sdt_projectPath), a relative
//     path is tried there first. Several matches resolve to the one that
//     confirm accepts; none or several confirmed is no source.
//
// The result, after filepath.EvalSymlinks, must be a regular file inside
// root and outside node_modules and .git, so a link to /dev/zero or to a FIFO
// never reaches a read.
func resolveSourcePath(root string, index *sourceIndex, given, projectPath string, confirm func(abs string) bool) (sourceFile, bool) {
	given = strings.TrimSpace(given)
	if root == "" || given == "" {
		return sourceFile{}, false
	}
	if rest, ok := strings.CutPrefix(given, "/@fs/"); ok {
		return checkSourceFile(root, "/"+strings.TrimPrefix(rest, "/"))
	}
	if filepath.IsAbs(given) {
		if _, err := os.Lstat(given); err == nil {
			return checkSourceFile(root, given)
		}
	}
	relative := strings.TrimPrefix(strings.TrimPrefix(filepath.ToSlash(given), "./"), "/")
	if relative == "" || strings.Contains("/"+relative+"/", "/../") {
		return sourceFile{}, false
	}
	if projectPath != "" && !strings.HasPrefix(given, "/") {
		if file, ok := checkSourceFile(root, filepath.Join(projectPath, filepath.FromSlash(relative))); ok {
			return file, true
		}
	}
	var found []sourceFile
	for _, rel := range index.lookup(relative) {
		if file, ok := checkSourceFile(root, filepath.Join(root, rel)); ok {
			found = append(found, file)
		}
	}
	switch len(found) {
	case 0:
		return sourceFile{}, false
	case 1:
		return found[0], true
	}
	var confirmed []sourceFile
	for _, file := range found {
		if confirm != nil && confirm(file.abs) {
			confirmed = append(confirmed, file)
		}
	}
	if len(confirmed) != 1 {
		return sourceFile{}, false
	}
	return confirmed[0], true
}

// checkSourceFile resolves path's links and checks that it is a regular file
// inside root and outside node_modules and .git.
func checkSourceFile(root, path string) (sourceFile, bool) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return sourceFile{}, false
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return sourceFile{}, false
	}
	rel, err := filepath.Rel(realRoot, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return sourceFile{}, false
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "node_modules" || part == ".git" {
			return sourceFile{}, false
		}
	}
	info, err := os.Lstat(real)
	if err != nil || !info.Mode().IsRegular() {
		return sourceFile{}, false
	}
	return sourceFile{abs: real, rel: filepath.ToSlash(rel)}, true
}
