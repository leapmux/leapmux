package cmd

import "strings"

// A path of a Worker follows the system of the Worker, which can differ from the system of this
// command. So path/filepath does not apply to it.

// isWindowsWorkerPath reports whether p is an absolute path of a Worker on Windows.
func isWindowsWorkerPath(p string) bool {
	return strings.HasPrefix(p, `\\`) || len(p) > 1 && p[1] == ':' && (p[0] >= 'A' && p[0] <= 'Z' || p[0] >= 'a' && p[0] <= 'z')
}

// isAbsoluteWorkerPath reports whether p is an absolute path, or starts at the home directory of
// the Worker's user.
func isAbsoluteWorkerPath(p string) bool {
	return strings.HasPrefix(p, "/") || p == "~" || strings.HasPrefix(p, "~/") || isWindowsWorkerPath(p)
}

// slashWorkerPath returns the absolute path p with the separator that Git uses on every system.
func slashWorkerPath(p string) string {
	if isWindowsWorkerPath(p) {
		return strings.ReplaceAll(p, `\`, "/")
	}
	return p
}

// relativeWorkerPath returns the path of p from root, which is "" for root itself. inside is
// false when root does not hold p. Both paths are absolute and use slashes.
func relativeWorkerPath(root, p string) (relative string, inside bool) {
	root = strings.TrimSuffix(root, "/")
	if len(p) < len(root) {
		return "", false
	}
	same := p[:len(root)] == root
	if isWindowsWorkerPath(root) {
		same = strings.EqualFold(p[:len(root)], root)
	}
	rest := p[len(root):]
	if !same || rest != "" && rest[0] != '/' {
		return "", false
	}
	return strings.TrimPrefix(rest, "/"), true
}
