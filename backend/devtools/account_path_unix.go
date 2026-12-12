//go:build !windows

package devtools

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func platformAccountSearchPath(account Account, launcher []string, runtimeDir string) accountSearchPath {
	dirs := []string{filepath.Join(account.Home, "bin"), filepath.Join(account.Home, ".local", "bin")}
	if runtime.GOOS == "darwin" {
		// path_helper reads these system files before most interactive macOS shells.
		dirs = append(dirs, readPATHConfig("/etc/paths", false)...)
		files, _ := os.ReadDir("/etc/paths.d")
		for _, file := range files {
			if file.Type().IsRegular() {
				dirs = append(dirs, readPATHConfig(filepath.Join("/etc/paths.d", file.Name()), false)...)
			}
		}
		dirs = append(dirs, "/opt/homebrew/bin")
	} else {
		dirs = append(dirs, readPATHConfig("/etc/environment", true)...)
	}
	dirs = append(dirs, "/usr/local/bin", "/usr/bin", "/bin")
	return accountSearchPath{
		directories:     launcher,
		precedenceKnown: len(launcher) > 0,
		discovery:       searchPathEntries(append(append([]string(nil), launcher...), dirs...), runtimeDir),
	}
}

func readPATHConfig(path string, assignment bool) []string {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	var out []string
	scan := bufio.NewScanner(file)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if assignment {
			key, value, ok := strings.Cut(line, "=")
			if ok && strings.TrimSpace(key) == "PATH" {
				out = filepath.SplitList(strings.Trim(strings.TrimSpace(value), "'\""))
			}
		} else if filepath.IsAbs(line) {
			out = append(out, line)
		}
	}
	return out
}
