//go:build !linux

package browser

// MissingLibraries reports nothing outside Linux: macOS and Windows ship the
// libraries that the browser links against.
func MissingLibraries(string) []string { return nil }

// CanResolveDebianPackages reports false outside Linux.
func CanResolveDebianPackages() bool { return false }

// DebianPackages reports no packages outside Linux.
func DebianPackages(string) (packages, unresolved []string, ok bool) { return nil, nil, false }

func checkLibraries(string, bool) error { return nil }
