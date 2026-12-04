//go:build windows

package shelldiscovery

import (
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows"
)

var windowsSystemDirectory = windows.GetSystemDirectory

func detectDefaultShell() string {
	for _, name := range []string{"pwsh", "powershell"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return windowsPowerShellPath()
}

func windowsPowerShellPath() string {
	dir, err := windowsSystemDirectory()
	if err != nil || !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Join(dir, "WindowsPowerShell", "v1.0", "powershell.exe")
}
