//go:build !windows

package devtools

import "testing"

func testRetiredCLIEntry(_ *testing.T, path string) ManagedCLIEntry {
	return ManagedCLIEntry{Path: path, Retired: true}
}
