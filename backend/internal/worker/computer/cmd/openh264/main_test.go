package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A test of a success would need the download, which the CI itself does.
func TestInstallRefusesWhatItCannotInstall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, tc := range []struct {
		name, arch string
		args       []string
		want       string
	}{
		{"no directory", "amd64", nil, "usage: openh264 <directory>"},
		{"two directories", "amd64", []string{dir, dir}, "usage: openh264 <directory>"},
		{"an empty directory", "amd64", []string{""}, "target directory is required"},
		{"a processor without a pin", "riscv64", []string{dir}, "no OpenH264 library for riscv64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path, err := install(t.Context(), tc.args, tc.arch)
			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, path)
		})
	}
}
