package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/lifecycle"
)

// A service definition stores the full path of the program that it runs, so an
// upgrade that puts the program into another directory leaves the service on a
// path that is gone, or on the old version.
//
//   - A start repairs a path that is gone: the service cannot run without it.
//   - A start keeps a path that still exists, also when the person ran another
//     program. Otherwise, one start of a test build would take over the service.
//   - enable stores the program that the person ran, so it is the way to switch.

// currentExecutable is the path of the running LeapMux program, as a service
// definition records it.
func currentExecutable() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := exec.LookPath(executable); err == nil {
		executable = resolved
	}
	return serviceProgramPath(executable, os.Args[0], exec.LookPath), nil
}

// serviceProgramPath picks the path of the running program that survives an
// upgrade. Homebrew keeps each version in a directory of its own, and points a
// link in its bin directory at the current one. The operating system reports
// the file behind the link on Linux, and the link on macOS.
//
//   - executable is the path that the operating system reports.
//   - invoked is the name or the path that the person typed. It counts only
//     when it leads to the same file, because a caller can pass any name.
//
// The result is the path that the person typed, or `leapmux` beside it: `lmx`
// is a second name of the same program. A link that another account can change
// is no such path, because the service would then run whatever that account
// puts there. The result is then the file behind the link.
func serviceProgramPath(executable, invoked string, lookPath func(string) (string, error)) string {
	path := executable
	if found, err := lookPath(invoked); err == nil {
		if absolute, err := filepath.Abs(found); err == nil && sameProgram(absolute, executable) {
			path = absolute
		}
	}
	if longName := filepath.Join(filepath.Dir(path), "leapmux"+filepath.Ext(path)); sameProgram(longName, executable) {
		path = longName
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved == path || onlyAccountChanges(path) {
		return path
	}
	return resolved
}

// sameProgram reports whether two paths lead to one file. It compares the
// files behind links, so `leapmux`, `lmx`, and a link of a package manager are
// the same program. A copy of a program is another program.
func sameProgram(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// serviceProgramState compares the saved program of a service with the program
// that the person ran.
type serviceProgramState int

const (
	// serviceProgramCurrent: the service runs the program that the person ran.
	serviceProgramCurrent serviceProgramState = iota
	// serviceProgramMissing: the saved program does not exist any more.
	serviceProgramMissing
	// serviceProgramDiffers: the saved program exists, and is another file.
	serviceProgramDiffers
)

// serviceProgram is the program that a start of a saved service uses.
type serviceProgram struct {
	path  string
	state serviceProgramState
}

// reviewServiceProgram decides which program a start of a saved service uses:
// saved, or current when saved does not exist any more. A saved path that
// cannot be examined for another reason stays, and the check of the launch
// reports the reason.
func reviewServiceProgram(saved, current string) serviceProgram {
	if _, err := os.Stat(saved); errors.Is(err, os.ErrNotExist) {
		return serviceProgram{path: current, state: serviceProgramMissing}
	}
	if _, err := os.Stat(current); err == nil && !sameProgram(saved, current) {
		return serviceProgram{path: saved, state: serviceProgramDiffers}
	}
	return serviceProgram{path: saved}
}

// serviceProgramNotice is the line that tells the person about a program that
// is gone or that differs from the one they ran, current. It is empty when the
// service runs the same program. saved is the specification before the start.
func serviceProgramNotice(program serviceProgram, saved lifecycle.ServiceSpec, current string) string {
	switch program.state {
	case serviceProgramMissing:
		return fmt.Sprintf("The program of the service, %s, does not exist any more. The service will run %s.\n", saved.Executable, program.path)
	case serviceProgramDiffers:
		selection := serviceSelection(saved)
		selection.executable = current
		return fmt.Sprintf("The service runs %s, not %s. To switch, stop the service and run: %s\n", saved.Executable, current,
			instanceCommand(selection, shellquote.ForOS(runtime.GOOS), exec.LookPath, "enable"))
	default:
		return ""
	}
}
