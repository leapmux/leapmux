//go:build windows

package cdp

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/leapmux/leapmux/util/useronly"
)

const pipeBufferBytes = 64 << 10

// newPipePair creates a private single-instance named pipe whose Worker end is
// overlapped and whose browser end is synchronous.
//
// os.Pipe cannot be used for the Worker's ends on Windows: CreatePipe produces
// synchronous handles that Go cannot register with IOCP. In Go's poll.FD.Close,
// CancelIoEx runs once before waiting on the close semaphore; if Close runs
// between FD.Read taking readLock and entering syscall.ReadFile, CancelIoEx
// misses the read and Close deadlocks until the peer closes its write end.
// Opening the Worker's end with FILE_FLAG_OVERLAPPED lets os.NewFile bind it to
// Go's runtime poller so Close evicts reads without a race, while keeping the
// browser's inherited end synchronous for Chromium's _open_osfhandle reads and
// writes.
func newPipePair(parentReads bool) (parent, child *os.File, err error) {
	sddl, err := useronly.PipeSDDL()
	if err != nil {
		return nil, nil, err
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, nil, fmt.Errorf("build pipe security descriptor: %w", err)
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}

	// Use PIPE_ACCESS_DUPLEX on the Worker handle so both ends carry
	// FILE_READ_ATTRIBUTES: PIPE_ACCESS_OUTBOUND omits FILE_READ_ATTRIBUTES,
	// which makes Go's os.NewFile NtQueryInformationFile(FileModeInformation)
	// check fail with ACCESS_DENIED and leave parentWriter off the IOCP
	// poller. The browser end below still requests unidirectional access.
	openMode := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED | windows.FILE_FLAG_FIRST_PIPE_INSTANCE)
	clientAccess := uint32(windows.GENERIC_READ)
	if parentReads {
		clientAccess = uint32(windows.GENERIC_WRITE)
	}

	name := fmt.Sprintf(`\\.\pipe\leapmux-cdp-%d-%s`, os.Getpid(), rand.Text())
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, nil, err
	}
	server, err := windows.CreateNamedPipe(
		namePtr,
		openMode,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		1,
		pipeBufferBytes,
		pipeBufferBytes,
		0,
		sa,
	)
	if err != nil {
		return nil, nil, err
	}

	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(server)
		return nil, nil, err
	}
	defer func() { _ = windows.CloseHandle(event) }()

	ov := &windows.Overlapped{HEvent: event}
	connectErr := windows.ConnectNamedPipe(server, ov)
	if connectErr != nil && !errors.Is(connectErr, windows.ERROR_IO_PENDING) && !errors.Is(connectErr, windows.ERROR_PIPE_CONNECTED) {
		_ = windows.CloseHandle(server)
		return nil, nil, connectErr
	}

	client, err := windows.CreateFile(namePtr, clientAccess, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		if errors.Is(connectErr, windows.ERROR_IO_PENDING) {
			_ = windows.CancelIoEx(server, ov)
			var transferred uint32
			_ = windows.GetOverlappedResult(server, ov, &transferred, true)
		}
		_ = windows.CloseHandle(server)
		return nil, nil, err
	}

	if errors.Is(connectErr, windows.ERROR_IO_PENDING) {
		var transferred uint32
		if err := windows.GetOverlappedResult(server, ov, &transferred, true); err != nil {
			_ = windows.CloseHandle(client)
			_ = windows.CloseHandle(server)
			return nil, nil, err
		}
	}

	return os.NewFile(uintptr(server), name), os.NewFile(uintptr(client), name), nil
}

// Configure hands the browser its ends as two inherited handles, which
// --remote-debugging-io-pipes=<read>,<write> specifies, and returns the arguments
// that the browser needs. Windows has no descriptors 3 and 4 to inherit.
//
// The handle values must be decimal: Chromium refuses hexadecimal (measured on
// Chrome for Testing 158).
func (p *Pipes) Configure(cmd *exec.Cmd) ([]string, error) {
	read := syscall.Handle(p.childReader.Fd())
	write := syscall.Handle(p.childWriter.Fd())
	for _, handle := range []syscall.Handle{read, write} {
		// AdditionalInheritedHandles requires handles that are already
		// inheritable.
		if err := syscall.SetHandleInformation(handle, syscall.HANDLE_FLAG_INHERIT, syscall.HANDLE_FLAG_INHERIT); err != nil {
			return nil, fmt.Errorf("cdp: make a pipe handle inheritable: %w", err)
		}
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.AdditionalInheritedHandles = append(cmd.SysProcAttr.AdditionalInheritedHandles, read, write)
	return []string{
		"--remote-debugging-pipe",
		"--remote-debugging-io-pipes=" + strconv.FormatUint(uint64(read), 10) + "," + strconv.FormatUint(uint64(write), 10),
	}, nil
}

// windowsErrorNoData is Windows ERROR_NO_DATA (232), which WriteFile returns
// when the peer closed its end of the pipe.
const windowsErrorNoData = syscall.Errno(232)

func isPeerPipeClosed(err error) bool {
	return errors.Is(err, syscall.ERROR_BROKEN_PIPE) || errors.Is(err, windowsErrorNoData)
}
