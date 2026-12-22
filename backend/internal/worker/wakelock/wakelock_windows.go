//go:build windows

package wakelock

import (
	"errors"
	"fmt"
	"log/slog"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32               = windows.NewLazySystemDLL("kernel32.dll")
	procPowerCreateRequest = kernel32.NewProc("PowerCreateRequest")
	procPowerSetRequest    = kernel32.NewProc("PowerSetRequest")
	procPowerClearRequest  = kernel32.NewProc("PowerClearRequest")
)

const (
	// powerRequestContextVersion and powerRequestContextSimpleString are the
	// values of REASON_CONTEXT.Version and REASON_CONTEXT.Flags.
	powerRequestContextVersion      = 0
	powerRequestContextSimpleString = 1
	// powerRequestSystemRequired is a POWER_REQUEST_TYPE: the computer does not
	// sleep after a period without input, and the display can still turn off.
	powerRequestSystemRequired = 1
)

// reasonContext is REASON_CONTEXT with the SimpleReasonString member of its
// union. The other fields only give the struct the size of the larger Detailed
// member.
type reasonContext struct {
	version            uint32
	flags              uint32
	simpleReasonString *uint16
	_                  uint32
	_                  uint32
	_                  uintptr
}

// windowsWakeLock holds a power request. The request is a kernel object behind a
// handle, so any thread can release it, and it ends with this process.
//
// SetThreadExecutionState is impossible here: its state belongs to the calling
// OS thread, and a goroutine changes its thread.
type windowsWakeLock struct {
	reason string
	// request is 0 while the lock is not held.
	request windows.Handle
}

func newPlatformWakeLock(reason string) WakeLock {
	return &windowsWakeLock{reason: reason}
}

func (w *windowsWakeLock) Acquire() error {
	if w.request != 0 {
		return nil
	}
	reason, err := windows.UTF16PtrFromString(w.reason)
	if err != nil {
		return fmt.Errorf("encode the reason of the power request: %w", err)
	}
	reasons := reasonContext{
		version:            powerRequestContextVersion,
		flags:              powerRequestContextSimpleString,
		simpleReasonString: reason,
	}
	created, _, callErr := procPowerCreateRequest.Call(uintptr(unsafe.Pointer(&reasons)))
	request := windows.Handle(created)
	if request == windows.InvalidHandle {
		return fmt.Errorf("PowerCreateRequest: %w", callErr)
	}
	if ok, _, callErr := procPowerSetRequest.Call(uintptr(request), powerRequestSystemRequired); ok == 0 {
		return errors.Join(fmt.Errorf("PowerSetRequest: %w", callErr), closePowerRequest(request))
	}
	w.request = request
	slog.Debug("sleep lock acquired", "helper", "PowerSetRequest")
	return nil
}

func (w *windowsWakeLock) Release() error {
	if w.request == 0 {
		return nil
	}
	request := w.request
	w.request = 0
	var clearErr error
	if ok, _, callErr := procPowerClearRequest.Call(uintptr(request), powerRequestSystemRequired); ok == 0 {
		clearErr = fmt.Errorf("PowerClearRequest: %w", callErr)
	}
	// The close destroys the request, also when the clear failed.
	if err := errors.Join(clearErr, closePowerRequest(request)); err != nil {
		return err
	}
	slog.Debug("sleep lock released", "helper", "PowerClearRequest")
	return nil
}

func closePowerRequest(request windows.Handle) error {
	if err := windows.CloseHandle(request); err != nil {
		return fmt.Errorf("close the power request: %w", err)
	}
	return nil
}
