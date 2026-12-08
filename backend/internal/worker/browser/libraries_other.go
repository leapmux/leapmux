//go:build !linux

package browser

import "context"

// MissingLibraries reports nothing outside Linux: macOS and Windows ship the
// libraries that the browser links against.
func MissingLibraries(context.Context, string) []string { return nil }

// CanResolveDebianPackages reports false outside Linux.
func CanResolveDebianPackages() bool { return false }

// DebianPackages reports no packages outside Linux.
func DebianPackages(context.Context, string) (packages, unresolved []string, ok bool) {
	return nil, nil, false
}

func checkLibraries(context.Context, string, bool) error { return nil }
