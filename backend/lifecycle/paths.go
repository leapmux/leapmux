package lifecycle

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/util/accountpaths"
)

// lifecycleDirName is the private area under each data directory that
// holds the ownership record and the storage data lock.
const lifecycleDirName = "lifecycle"

// accountRuntimePath separates private scratch resources beneath a shared parent.
func accountRuntimePath(parent, account string) string {
	return filepath.Join(parent, "leapmux-"+hashID(account))
}

// File names for lifecycle resources. The locks are directory-scoped on
// purpose: neither name includes the mode or the instance identity, so a
// second mode resolving to the same directory contends for the very same file
// and cannot proceed by spelling its identity differently.
const (
	ownershipRecordName = "directory.yaml"
	dataLockName        = "data.lock"
	serviceSpecName     = "service.yaml"
	runtimeRecordName   = "runtime.yaml"
	controlTokenName    = "control.token"
	operationLockName   = "operation.lock"
	runtimeLockName     = "runtime.lock"
	logsDirName         = "logs"
)

// Paths identifies every lifecycle resource of one data directory, split across
// the XDG roots:
//   - Dir (<DataDir>/lifecycle): OwnershipRecord, DataLock, RuntimeRecord,
//     ControlToken, OperationLock, and RuntimeLock (co-located with storage so
//     two processes targeting the same canonical directory always contend on
//     the same locks and observe the same runtime record regardless of
//     XDG_STATE_HOME or XDG_RUNTIME_DIR, including Linux systemd boot services
//     that run outside a user login session).
//   - StateDir (XDG_STATE_HOME): ServiceSpec and attempt Logs.
//   - RuntimeDir (XDG_RUNTIME_DIR): Ephemeral sockets and helper runtime files.
type Paths struct {
	// DataDir is the canonical data directory the resources belong to.
	DataDir string
	// Dir is the private storage-co-located lifecycle directory (<DataDir>/lifecycle).
	Dir string
	// StateDir is the persistent machine-local state directory for this instance.
	StateDir string
	// RuntimeDir is the ephemeral runtime directory for this instance.
	RuntimeDir string

	OwnershipRecord string
	DataLock        string
	ServiceSpec     string
	RuntimeRecord   string
	ControlToken    string
	OperationLock   string
	RuntimeLock     string
	Logs            string
}

// PathsFor resolves dataDirectory to its canonical form and returns the
// lifecycle resource paths for it.
func PathsFor(dataDirectory string) (Paths, error) {
	canonical, err := CanonicalDir(dataDirectory)
	if err != nil {
		return Paths{}, err
	}
	return pathsFor(canonical), nil
}

// pathsFor identifies the lifecycle resources of one canonical data
// directory.
func pathsFor(canonicalDataDir string) Paths {
	dir := filepath.Join(canonicalDataDir, lifecycleDirName)
	stateDir, err := accountpaths.StateDirForDataDir(canonicalDataDir)
	if err != nil {
		stateDir = dir
	}
	runtimeDir := accountpaths.RuntimeDirFor(os.Getenv, canonicalDataDir)
	return Paths{
		DataDir:         canonicalDataDir,
		Dir:             dir,
		StateDir:        stateDir,
		RuntimeDir:      runtimeDir,
		OwnershipRecord: filepath.Join(dir, ownershipRecordName),
		DataLock:        filepath.Join(dir, dataLockName),
		ServiceSpec:     filepath.Join(stateDir, serviceSpecName),
		RuntimeRecord:   filepath.Join(dir, runtimeRecordName),
		ControlToken:    filepath.Join(dir, controlTokenName),
		OperationLock:   filepath.Join(dir, operationLockName),
		RuntimeLock:     filepath.Join(dir, runtimeLockName),
		Logs:            filepath.Join(stateDir, logsDirName),
	}
}

// AttemptLogPath identifies one process attempt's log file.
func (p Paths) AttemptLogPath(attemptID string) string {
	return filepath.Join(p.Logs, attemptID+".log")
}

// ControlURL returns the local transport URL the instance's control
// interface answers on: a Unix socket under the short account-owned
// runtime directory, or a named pipe on Windows. The name derives from
// the instance identity, never from the data directory, so a long data
// path cannot exceed the socket path limit and two instances never
// share an endpoint.
func ControlURL(id InstanceID) string {
	return controlURLFor(id)
}

// controlSocketPathError guards the Unix socket path length: the bind
// fails at a limit the kernel states, and the error identifies the path so an
// operator can move the runtime directory rather than guess.
func controlSocketPathError(path string) error {
	return fmt.Errorf("lifecycle: the control socket path %s is too long for the kernel; set XDG_RUNTIME_DIR or LEAPMUX_RUNTIME_DIR to a shorter directory", path)
}

// ServiceSpecPathIn returns the path of the service specification of one
// canonical data directory, for a process with the environment getenv and the
// home directory home. PathsOf gives the path for this process.
func ServiceSpecPathIn(getenv func(string) string, home, canonical string) string {
	return filepath.Join(accountpaths.StateDirFor(getenv, home, canonical), serviceSpecName)
}

// PathsOf identifies the lifecycle resources of one canonical data
// directory, for callers that already canonicalized it.
func PathsOf(canonical string) Paths { return pathsFor(canonical) }

// ProbeRuntimeLock reports whether any process holds the runtime lock
// of the named paths.
func ProbeRuntimeLock(paths Paths) (bool, error) {
	return probeExclusiveLock(paths.RuntimeLock)
}

// ProbeLockAt reports whether any process holds the lock file at the
// exact path. Callers that resolved the path themselves use this; the
// Paths-based probe composes the lifecycle layout they may not want.
func ProbeLockAt(path string) (bool, error) {
	return probeExclusiveLock(path)
}
