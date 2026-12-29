package service

import (
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/leapmux/leapmux/internal/util/regularfile"
)

type mountPath struct{ root, point string }
type mountPaths map[string]mountPath

func decodeMountPath(raw string) (string, error) {
	var path strings.Builder
	for {
		part, rest, escaped := strings.Cut(raw, "\\")
		path.WriteString(part)
		if !escaped {
			break
		}
		if len(rest) < 3 {
			return "", errCheckoutBoundary
		}
		switch rest[:3] {
		case "040":
			path.WriteByte(' ')
		case "011":
			path.WriteByte('\t')
		case "012":
			path.WriteByte('\n')
		case "134":
			path.WriteByte('\\')
		default:
			return "", errCheckoutBoundary
		}
		raw = rest[3:]
	}
	value := path.String()
	if !filepath.IsAbs(value) || filepath.Clean(value) != value {
		return "", errCheckoutBoundary
	}
	return value, nil
}

func parseMountPaths(data string) (mountPaths, error) {
	paths := make(mountPaths)
	for line := range strings.SplitSeq(strings.TrimSuffix(data, "\n"), "\n") {
		prefix, post, ok := strings.Cut(line, " - ")
		fields := strings.Split(prefix, " ")
		if !ok || len(fields) < 6 || len(strings.Split(post, " ")) < 3 {
			return nil, errCheckoutBoundary
		}
		point, err := decodeMountPath(fields[4])
		if err != nil {
			return nil, err
		}
		// A namespace mount has an opaque root such as net:[4026532599].
		// Keep its mount point as a boundary without treating the root
		// as a path or blocking unrelated worktrees.
		if _, exists := paths[point]; exists || strings.HasPrefix(post, "nsfs ") {
			paths[point] = mountPath{}
			continue
		}
		root, err := decodeMountPath(fields[3])
		if err != nil {
			return nil, err
		}
		paths[point] = mountPath{root: root, point: point}
	}
	if paths["/"].root == "" {
		return nil, errCheckoutBoundary
	}
	return paths, nil
}

func (paths mountPaths) mountRelativePath(path string) (string, string, error) {
	var deepest mountPath
	for parent := path; ; parent = filepath.Dir(parent) {
		if mount, ok := paths[parent]; ok {
			// A stacked or opaque ancestor can hide even a deeper entry.
			if mount.root == "" {
				return "", "", errCheckoutBoundary
			}
			if deepest.root == "" {
				deepest = mount
			}
		}
		if filepath.Dir(parent) == parent {
			break
		}
	}
	if deepest.root == "" {
		return "", "", errCheckoutBoundary
	}
	suffix, err := filepath.Rel(deepest.point, path)
	if err != nil {
		return "", "", err
	}
	return deepest.point, filepath.Join(deepest.root, suffix), nil
}

func (paths mountPaths) observation(top string) (checkoutMounts, error) {
	if _, _, err := paths.mountRelativePath(top); err != nil {
		return checkoutMounts{}, err
	}
	return checkoutMounts{coordinate: paths.mountRelativePath, checkTree: func(root string) error {
		for point := range paths {
			if nativePathContains(root, point) {
				return errCheckoutBoundary
			}
		}
		return nil
	}, checkDirectory: func(path string, _ fs.DirEntry) error {
		if _, ok := paths[path]; ok {
			return errCheckoutBoundary
		}
		return nil
	}}, nil
}

func readCheckoutMounts(top string) (checkoutMounts, error) {
	data, err := regularfile.Read("/proc/self/mountinfo", regularfile.ConfigLimit)
	if err != nil {
		return checkoutMounts{}, err
	}
	paths, err := parseMountPaths(string(data))
	if err != nil {
		return checkoutMounts{}, err
	}
	return paths.observation(top)
}
