//go:build windows

package oskeyring

import (
	"context"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	windowsCredTypeGeneric         = 1
	windowsCredPersistLocalMachine = 2
	windowsCredBlobMaxSizeBytes    = 4096
)

type windowsCredential struct {
	Flags, Type             uint32
	TargetName, Comment     *uint16
	LastWritten             windows.Filetime
	BlobSize                uint32
	Blob                    *byte
	Persist, AttributeCount uint32
	Attributes              uintptr
	TargetAlias, Username   *uint16
}

var (
	advapi32DLL = windows.NewLazySystemDLL("advapi32.dll")
	credReadW   = advapi32DLL.NewProc("CredReadW")
	credWriteW  = advapi32DLL.NewProc("CredWriteW")
	credDeleteW = advapi32DLL.NewProc("CredDeleteW")
	credFree    = advapi32DLL.NewProc("CredFree")
)

func (k Key) windowsTargetName() string {
	if k.WindowsTargetName != "" {
		return k.WindowsTargetName
	}
	return k.Service + ":" + k.Account
}

func platformGet(ctx context.Context, key Key) ([]byte, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	target, err := windows.UTF16PtrFromString(key.windowsTargetName())
	if err != nil {
		return nil, false, fmt.Errorf("encode Windows credential target name: %w", err)
	}
	var cred *windowsCredential
	ok, _, nativeErr := credReadW.Call(
		uintptr(unsafe.Pointer(target)),
		windowsCredTypeGeneric,
		0,
		uintptr(unsafe.Pointer(&cred)),
	)
	runtime.KeepAlive(target)
	if ok == 0 {
		if nativeErr == windows.ERROR_NOT_FOUND {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read Windows Credential Manager item: %w", nativeErr)
	}
	if cred == nil {
		return nil, false, nil
	}
	defer func() {
		_, _, _ = credFree.Call(uintptr(unsafe.Pointer(cred)))
	}()

	if cred.BlobSize == 0 || cred.Blob == nil {
		return nil, false, nil
	}
	if cred.BlobSize > windowsCredBlobMaxSizeBytes {
		return nil, false, fmt.Errorf("Windows credential blob exceeds %d bytes", windowsCredBlobMaxSizeBytes)
	}
	raw := make([]byte, cred.BlobSize)
	copy(raw, unsafe.Slice(cred.Blob, cred.BlobSize))
	return raw, true, nil
}

func platformSet(ctx context.Context, key Key, secret []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(secret) > windowsCredBlobMaxSizeBytes {
		return fmt.Errorf("Windows credential blob exceeds %d bytes", windowsCredBlobMaxSizeBytes)
	}
	target, err := windows.UTF16PtrFromString(key.windowsTargetName())
	if err != nil {
		return fmt.Errorf("encode Windows credential target name: %w", err)
	}
	username, err := windows.UTF16PtrFromString(key.Account)
	if err != nil {
		return fmt.Errorf("encode Windows credential account name: %w", err)
	}
	var comment *uint16
	if key.Label != "" {
		comment, err = windows.UTF16PtrFromString(key.Label)
		if err != nil {
			return fmt.Errorf("encode Windows credential label: %w", err)
		}
	}
	buf := make([]byte, len(secret))
	copy(buf, secret)
	defer clear(buf)

	var blobPtr *byte
	if len(buf) > 0 {
		blobPtr = &buf[0]
	}
	cred := windowsCredential{
		Type:       windowsCredTypeGeneric,
		TargetName: target,
		Comment:    comment,
		BlobSize:   uint32(len(buf)),
		Blob:       blobPtr,
		Persist:    windowsCredPersistLocalMachine,
		Username:   username,
	}
	ok, _, nativeErr := credWriteW.Call(uintptr(unsafe.Pointer(&cred)), 0)
	runtime.KeepAlive(target)
	runtime.KeepAlive(username)
	runtime.KeepAlive(comment)
	runtime.KeepAlive(buf)
	if ok == 0 {
		return fmt.Errorf("write Windows Credential Manager item: %w", nativeErr)
	}
	return nil
}

func platformDelete(ctx context.Context, key Key) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(key.windowsTargetName())
	if err != nil {
		return fmt.Errorf("encode Windows credential target name: %w", err)
	}
	ok, _, nativeErr := credDeleteW.Call(
		uintptr(unsafe.Pointer(target)),
		windowsCredTypeGeneric,
		0,
	)
	runtime.KeepAlive(target)
	if ok == 0 {
		if nativeErr == windows.ERROR_NOT_FOUND {
			return nil
		}
		return fmt.Errorf("delete Windows Credential Manager item: %w", nativeErr)
	}
	return nil
}

func platformProbeAccess(Key) AccessState {
	return AccessSilent
}

func platformCheckAvailability(context.Context) Status {
	const label = "Windows Credential Manager"
	for _, proc := range []*windows.LazyProc{credReadW, credWriteW, credDeleteW, credFree} {
		if err := proc.Find(); err != nil {
			return Status{
				Available:         false,
				Label:             label,
				UnavailableReason: fmt.Sprintf("Windows Credential Manager API unavailable: %v", err),
			}
		}
	}
	return Status{Available: true, Label: label}
}
