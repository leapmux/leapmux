package developertools

import (
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/setupfs"
	"golang.org/x/sys/windows"
)

// The standard Windows consoles derive CurrentUserAllHosts from the account's
// Documents Known Folder. A no-follow read checks the documented installation
// entry without launching another executable.
func standardPowerShellProfile(account Account, executable string) string {
	systemDirectory, err := windows.GetSystemDirectory()
	if err != nil {
		systemDirectory = ""
	}
	edition := standardPowerShellProfileDirectory(executable, account.ProgramFiles, systemDirectory)
	if edition == "" || !filepath.IsAbs(account.Documents) {
		return ""
	}
	parent, err := inspectParent(executable)
	if err != nil {
		return ""
	}
	defer parent.close()
	if len(parent.remaining) != 1 {
		return ""
	}
	file, err := setupfs.OpenEntry(parent.dir, parent.remaining[0], false)
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	// PowerShell's default Personal Known Folder query verifies the directory.
	documents, err := os.Stat(account.Documents)
	if err != nil || !documents.IsDir() {
		return ""
	}
	return filepath.Join(account.Documents, edition, "profile.ps1")
}

func standardPowerShellProfileDirectory(executable, programFiles, systemDirectory string) string {
	if filepath.IsAbs(programFiles) &&
		(samePath(executable, filepath.Join(programFiles, "PowerShell", "7", "pwsh.exe")) ||
			samePath(executable, filepath.Join(programFiles, "PowerShell", "7-preview", "pwsh.exe"))) {
		return "PowerShell"
	}
	if filepath.IsAbs(systemDirectory) &&
		samePath(executable, filepath.Join(systemDirectory, "WindowsPowerShell", "v1.0", "powershell.exe")) {
		return "WindowsPowerShell"
	}
	return ""
}
