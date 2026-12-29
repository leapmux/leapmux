package gitutil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/leapmux/leapmux/util/pathutil"
)

// HashWorkingFile returns the object ID of one file, as HashWorkingFiles does. An empty ID means
// that the file does not exist. Every other failure is an error, so a caller never takes a file
// that Git cannot read for a deleted one.
func HashWorkingFile(ctx context.Context, root, path string, write bool) (string, error) {
	name := filepath.Join(root, filepath.FromSlash(path))
	info, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode().IsRegular() {
		return hashObject(ctx, root, write, nil, "--", path)
	}
	hashes, err := HashWorkingFiles(ctx, root, []string{path}, write)
	if err != nil {
		return "", err
	}
	if hashes[path] == "" {
		return "", fmt.Errorf("%s has no content that Git can store", path)
	}
	return hashes[path], nil
}

// maxHashFailures is the number of unreadable files that HashWorkingFiles steps over before it
// gives up. Each one costs another Git process.
const maxHashFailures = 32

// HashWorkingFiles returns the object ID that Git would store for the present content of each
// path. The paths are relative to root and have slash separators. A symbolic link hashes its
// target path, as Git stores it, and a submodule gives the commit that it has checked out.
//
// A path is absent from the result when the file does not exist or cannot be read. With write,
// Git also stores each blob, so a later read finds the content until Git prunes it.
//
// Git applies the clean filters of the repository, which can run a program that the
// repository configures. A comparison with the working tree runs the same filters.
func HashWorkingFiles(ctx context.Context, root string, paths []string, write bool) (map[string]string, error) {
	hashes := make(map[string]string, len(paths))
	var regular []string
	for _, path := range paths {
		name := filepath.Join(root, filepath.FromSlash(path))
		info, err := os.Lstat(name)
		if err != nil {
			// Most often the file is gone. The caller treats every other failure the same way.
			continue
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(name)
			if err != nil {
				continue
			}
			oid, err := hashObject(ctx, root, write, strings.NewReader(filepath.ToSlash(target)), "--stdin")
			if err != nil {
				return nil, err
			}
			hashes[path] = oid
		case info.IsDir():
			if oid := submoduleHead(ctx, name); oid != "" {
				hashes[path] = oid
			}
		case !info.Mode().IsRegular():
			// A socket or a device has no content that Git stores.
		case strings.ContainsAny(path, "\n\r") || strings.HasPrefix(path, `"`):
			// --stdin-paths reads one path on each line, and a line that starts with a quotation mark
			// is a quoted path there.
			oid, err := hashObject(ctx, root, write, nil, "--", path)
			if err != nil {
				if ctx.Err() != nil {
					return nil, err
				}
				continue
			}
			hashes[path] = oid
		default:
			regular = append(regular, path)
		}
	}
	return hashes, hashRegularFiles(ctx, root, regular, write, hashes)
}

func hashObjectArgs(root string, write bool, args ...string) []string {
	full := []string{"-C", root, "hash-object"}
	if write {
		full = append(full, "-w")
	}
	return append(full, args...)
}

func hashObject(ctx context.Context, root string, write bool, stdin io.Reader, args ...string) (string, error) {
	stdout, stderr, err := captureGitCommandWithStdin(ctx, stdin, hashObjectArgs(root, write, args...)...)
	if err != nil {
		return "", wrapWithStderr(err, stderr)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// hashRegularFiles hashes the files in one Git process. Git ends at the first file that it
// cannot read, after it printed the IDs of the files before it, so the next process starts
// behind that file.
func hashRegularFiles(ctx context.Context, root string, paths []string, write bool, hashes map[string]string) error {
	for failures := 0; len(paths) > 0; failures++ {
		stdout, stderr, err := captureGitCommandWithStdin(ctx,
			strings.NewReader(strings.Join(paths, "\n")+"\n"), hashObjectArgs(root, write, "--stdin-paths")...)
		oids := ParseLines(stdout.String())
		if len(oids) > len(paths) || err == nil && len(oids) != len(paths) {
			return fmt.Errorf("git hash-object printed %d IDs for %d files", len(oids), len(paths))
		}
		for i, oid := range oids {
			hashes[paths[i]] = oid
		}
		if err == nil {
			return nil
		}
		if ctx.Err() != nil || len(oids) == len(paths) || failures == maxHashFailures {
			return wrapWithStderr(err, stderr)
		}
		paths = paths[len(oids)+1:]
	}
	return nil
}

// submoduleHead returns the commit that the repository in dir has checked out, or "" when dir
// is no repository of its own.
func submoduleHead(ctx context.Context, dir string) string {
	paths, err := QueryWorktreePathsAndHead(ctx, dir)
	if err != nil || !pathutil.SamePath(paths.TopLevel, pathutil.Canonicalize(dir)) {
		return ""
	}
	return paths.HeadSHA
}
