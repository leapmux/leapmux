package service

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/require"
)

func TestAgentDirectories(t *testing.T) {
	t.Parallel()
	root := pathutil.Canonicalize(t.TempDir())
	file := filepath.Join(root, "file")
	require.NoError(t, os.WriteFile(file, []byte("test"), 0600))
	var dirs []string
	for i := range 33 {
		dir := filepath.Join(root, fmt.Sprintf("자료 %d", i))
		require.NoError(t, os.Mkdir(dir, 0700))
		dirs = append(dirs, dir)
	}
	got, err := validateAdditionalDirs(root, dirs[:32])
	require.NoError(t, err)
	require.Equal(t, dirs[:32], got)
	for _, bad := range [][]string{{""}, {"relative"}, {"a\x00b"}, {file}, {root}, {dirs[0], dirs[0]}, dirs, {filepath.Join(root, "absent")}, {strings.Repeat("x", 65536)}} {
		_, err := validateAdditionalDirs(root, bad)
		require.Error(t, err)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(root, "alias")
		require.NoError(t, os.Symlink(dirs[0], link))
		_, err := validateAdditionalDirs(root, []string{link, dirs[0]})
		require.Error(t, err)
	}
}

func TestStoredAgentDirectories(t *testing.T) {
	t.Parallel()
	root := pathutil.Canonicalize(t.TempDir())
	row := db.Agent{WorkingDir: root, AdditionalDirs: "[]"}
	empty, err := storedAgentDirectories(row)
	require.NoError(t, err)
	require.Equal(t, root, empty.WorkingDir)
	require.Equal(t, []string{}, empty.AdditionalDirs)

	encode := func(paths []string) string {
		t.Helper()
		raw, err := json.Marshal(paths)
		require.NoError(t, err)
		return string(raw)
	}
	paths := make([]string, 33)
	for i := range paths {
		paths[i] = filepath.Join(root, fmt.Sprintf("docs %d", i))
	}
	row.AdditionalDirs = encode(paths[:32])
	full, err := storedAgentDirectories(row)
	require.NoError(t, err)
	require.Equal(t, paths[:32], full.AdditionalDirs)

	for _, raw := range []string{
		"", "null", "[", "{}", "[null]", `["relative"]`, encode(paths),
		encode([]string{paths[0], paths[1] + string(filepath.Separator) + "."}),
		encode([]string{paths[0], paths[1] + "\x00suffix"}),
	} {
		row.AdditionalDirs = raw
		invalid, err := storedAgentDirectories(row)
		require.Error(t, err, "stored input %q", raw)
		require.Zero(t, invalid, "invalid data must not yield a partial grant")
	}
}
