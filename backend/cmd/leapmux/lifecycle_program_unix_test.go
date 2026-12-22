//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// A service follows its link at each start, so a link that another account can
// change must not become the program of the service.
func TestServiceProgramPathRefusesALinkOfAnotherAccount(t *testing.T) {
	t.Parallel()
	root := mustCanonicalDir(t, t.TempDir())
	program := filepath.Join(root, "leapmux-1.0")
	testutil.WriteExecutable(t, program, "#!/bin/sh\n")
	direct := func(name string) (string, error) { return name, nil }
	for _, test := range []struct {
		name string
		mode os.FileMode
		want bool
	}{
		{"private", 0o700, true},
		{"shared with a group, as Homebrew does", 0o775, true},
		{"writable for everybody", 0o777, false},
		{"writable for everybody, but each file has its owner", os.ModeSticky | 0o777, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := filepath.Join(mustCanonicalDir(t, t.TempDir()), "shared", "bin")
			require.NoError(t, os.MkdirAll(directory, 0o755))
			link := filepath.Join(directory, "leapmux")
			require.NoError(t, os.Symlink(program, link))
			shared := filepath.Dir(directory)
			require.NoError(t, os.Chmod(shared, test.mode))
			t.Cleanup(func() { _ = os.Chmod(shared, 0o700) })
			assert.Equal(t, test.want, onlyAccountChanges(link))
			want := program
			if test.want {
				want = link
			}
			assert.Equal(t, want, serviceProgramPath(program, link, direct))
			assert.Equal(t, want, serviceProgramPath(link, link, direct), "macOS reports the link itself")
		})
	}
	assert.False(t, onlyAccountChanges(filepath.Join(root, "absent")))
}
