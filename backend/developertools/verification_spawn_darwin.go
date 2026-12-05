package developertools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"

	"github.com/ebitengine/purego"
	"github.com/leapmux/leapmux/util/procutil"
	"golang.org/x/sys/unix"
)

type darwinVerificationSpawn struct {
	initAttrs   func(*uintptr) int32
	freeAttrs   func(*uintptr) int32
	flags       func(*uintptr, int16) int32
	initActions func(*uintptr) int32
	freeActions func(*uintptr) int32
	dup         func(*uintptr, int32, int32) int32
	chdir       func(*uintptr, string) int32
	spawn       func(*int32, string, *uintptr, *uintptr, []*byte, []*byte) int32
}

var loadDarwinVerificationSpawn = sync.OnceValues(func() (darwinVerificationSpawn, error) {
	var api darwinVerificationSpawn
	for _, binding := range []struct {
		name   string
		target any
	}{
		{"posix_spawnattr_init", &api.initAttrs},
		{"posix_spawnattr_destroy", &api.freeAttrs},
		{"posix_spawnattr_setflags", &api.flags},
		{"posix_spawn_file_actions_init", &api.initActions},
		{"posix_spawn_file_actions_destroy", &api.freeActions},
		{"posix_spawn_file_actions_adddup2", &api.dup},
		{"posix_spawn_file_actions_addchdir_np", &api.chdir},
		{"posix_spawn", &api.spawn},
	} {
		symbol, err := purego.Dlsym(purego.RTLD_DEFAULT, binding.name)
		if err != nil {
			return api, err
		}
		purego.RegisterFunc(binding.target, symbol)
	}
	return api, nil
})

type darwinVerificationProcess struct {
	owner *procutil.ProcessOwner
	stop  func() bool
	wait  func() error
}

func (p *darwinVerificationProcess) Wait() error { return p.wait() }

func (p *darwinVerificationProcess) Close() error {
	p.stop()
	return p.owner.Close()
}

func (image darwinVerificationImage) start(ctx context.Context, expected *os.File, path, dir string, argv, env []string, descriptors []*os.File, sessionLeader bool) (*darwinVerificationProcess, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := image.checkFile(expected); err != nil {
		return nil, err
	}
	api, err := loadDarwinVerificationSpawn()
	if err != nil {
		return nil, errors.Join(errVerificationImageUnprovable, err)
	}
	pid, err := api.startSuspended(path, dir, argv, env, descriptors, sessionLeader)
	if err != nil {
		// A disappeared path will also fail the final executable recheck.
		return nil, fmt.Errorf("macOS could not open the reviewed executable: %w", err)
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		_ = unix.Kill(pid, unix.SIGKILL)
		_, _ = unix.Wait4(pid, nil, 0, nil)
		return nil, err
	}
	launched := false
	defer func() {
		if !launched {
			_ = process.Kill()
			_, _ = process.Wait()
		}
	}()
	// Read the process state without consuming an exit notification, so
	// os.Process still owns the eventual wait for this child.
	const stopped = 4 // SSTOP on Darwin
	state, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || state.Proc.P_stat != stopped {
		return nil, errors.Join(errVerificationImageUnprovable, err)
	}
	if err := image.checkProcess(pid); err != nil {
		// Use the pathname only to distinguish a changed review from an
		// image that macOS could not identify. Both cases kill the child.
		var current unix.Stat_t
		statErr := unix.Stat(path, &current)
		if statErr != nil || current.Dev != image.stat.Dev || current.Ino != image.stat.Ino {
			return nil, errors.Join(ErrReviewChanged, statErr, err)
		}
		return nil, errors.Join(image.checkFile(expected), err)
	}
	if err := image.checkFile(expected); err != nil {
		return nil, err
	}
	identity, ok := procutil.IdentifyProcess(pid)
	if !ok {
		return nil, errVerificationImageUnprovable
	}
	owner, err := procutil.OwnStartedProcess(identity)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = owner.Close() })
	if err := owner.SignalGroup(unix.SIGCONT); err != nil {
		stop()
		_ = owner.Close()
		return nil, err
	}
	launched = true
	return &darwinVerificationProcess{
		owner: owner,
		stop:  stop,
		wait: sync.OnceValue(func() error {
			state, err := process.Wait()
			if err != nil {
				return err
			}
			if !state.Success() {
				return &exec.ExitError{ProcessState: state}
			}
			return nil
		}),
	}, nil
}

func (api darwinVerificationSpawn) startSuspended(path, dir string, argv, env []string, descriptors []*os.File, sessionLeader bool) (int, error) {
	const (
		startSuspended = 0x0080 // POSIX_SPAWN_START_SUSPENDED
		setsid         = 0x0400 // POSIX_SPAWN_SETSID
		closeByDefault = 0x4000 // POSIX_SPAWN_CLOEXEC_DEFAULT
	)
	if len(argv) == 0 {
		return 0, errors.New("the verification executable has no invocation name")
	}
	args, err := syscall.SlicePtrFromStrings(argv)
	if err != nil {
		return 0, err
	}
	environment, err := syscall.SlicePtrFromStrings(env)
	if err != nil {
		return 0, err
	}
	var attributes, actions uintptr
	if status := api.initAttrs(&attributes); status != 0 {
		return 0, unix.Errno(status)
	}
	defer api.freeAttrs(&attributes)
	flags := int16(startSuspended | closeByDefault)
	if sessionLeader {
		flags |= setsid
	}
	if status := api.flags(&attributes, flags); status != 0 {
		return 0, unix.Errno(status)
	}
	if status := api.initActions(&actions); status != 0 {
		return 0, unix.Errno(status)
	}
	defer api.freeActions(&actions)
	if dir != "" {
		if status := api.chdir(&actions, dir); status != 0 {
			return 0, unix.Errno(status)
		}
	}
	// Allocate every source above all child positions so one dup cannot
	// replace a later source during the spawn file actions.
	for child, file := range descriptors {
		source, err := unix.FcntlInt(file.Fd(), unix.F_DUPFD_CLOEXEC, len(descriptors))
		if err != nil {
			return 0, err
		}
		defer func() { _ = unix.Close(source) }()
		if status := api.dup(&actions, int32(source), int32(child)); status != 0 {
			return 0, unix.Errno(status)
		}
	}
	var pid int32
	status := api.spawn(&pid, path, &actions, &attributes, args, environment)
	runtime.KeepAlive(args)
	runtime.KeepAlive(environment)
	runtime.KeepAlive(descriptors)
	if status != 0 {
		return 0, unix.Errno(status)
	}
	return int(pid), nil
}
