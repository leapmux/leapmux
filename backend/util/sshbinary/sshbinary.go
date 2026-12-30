// Package sshbinary finds the OpenSSH client of this machine.
package sshbinary

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// Resolve locates the local OpenSSH `ssh` executable. On Windows it
// honors a native Win32 OpenSSH binary on PATH first, skips Unix-emulation
// builds (Git for Windows, MSYS2, Cygwin) in favor of
// `%SystemRoot%\System32\OpenSSH\ssh.exe` when present (because those builds
// cannot speak Windows named-pipe agents), and falls back to the PATH binary
// if System32 OpenSSH is absent. Returns "" when no binary is found.
func Resolve() string {
	return resolveWith(runtime.GOOS, os.Getenv, os.Stat, exec.LookPath)
}

func isUnixEmulation(bin string) bool {
	p := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(bin), "/", `\`))
	return strings.Contains(p, `\usr\bin\`) ||
		strings.Contains(p, `\git\`) ||
		strings.Contains(p, `\msys`) ||
		strings.Contains(p, `\cygwin`) ||
		strings.Contains(p, `\mingw`)
}

func resolveWith(
	goos string,
	getenv func(string) string,
	stat func(string) (os.FileInfo, error),
	lookPath func(string) (string, error),
) string {
	pathBin, pathErr := lookPath("ssh")
	if goos != "windows" {
		if pathErr == nil {
			return pathBin
		}
		return ""
	}
	if pathErr == nil && pathBin != "" && !isUnixEmulation(pathBin) {
		return pathBin
	}
	sysRoot := strings.TrimSpace(getenv("SystemRoot"))
	if sysRoot == "" {
		sysRoot = strings.TrimSpace(getenv("WINDIR"))
	}
	if sysRoot != "" {
		candidate := strings.TrimRight(sysRoot, `\/`) + `\System32\OpenSSH\ssh.exe`
		if info, err := stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	if pathErr == nil {
		return pathBin
	}
	return ""
}
