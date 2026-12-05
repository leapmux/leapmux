//go:build !windows

package main

import "testing"

func prepareNativeWindowsAccountPath(t *testing.T, _ string) {
	t.Helper()
	t.Fatal("this account PATH fixture requires Windows")
}
