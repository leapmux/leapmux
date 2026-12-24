package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os/user"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

type credential struct {
	Flags, Type             uint32
	TargetName, Comment     *uint16
	LastWritten             windows.Filetime
	BlobSize                uint32
	Blob                    *byte
	Persist, AttributeCount uint32
	Attributes              uintptr
	TargetAlias, Username   *uint16
}

type userInfo1 struct {
	Name        *uint16
	Password    *uint16
	PasswordAge uint32
	Priv        uint32
	HomeDir     *uint16
	Comment     *uint16
	Flags       uint32
	ScriptPath  *uint16
}

const ufLockout = 0x0010

var credDLL = windows.NewLazySystemDLL("advapi32.dll")
var credWrite = credDLL.NewProc("CredWriteW")
var credDelete = credDLL.NewProc("CredDeleteW")
var netSet = windows.NewLazySystemDLL("netapi32.dll").NewProc("NetUserSetInfo")

func unlockLocalUser(username *uint16) error {
	var raw *byte
	if err := windows.NetUserGetInfo(nil, username, 1, &raw); err != nil {
		return fmt.Errorf("read disposable runner account flags: %w", err)
	}
	defer func() { _ = windows.NetApiBufferFree(raw) }()
	flags := (*userInfo1)(unsafe.Pointer(raw)).Flags
	if flags&ufLockout == 0 {
		return nil
	}
	updated := struct{ Flags uint32 }{Flags: flags &^ ufLockout}
	status, _, _ := netSet.Call(0, uintptr(unsafe.Pointer(username)), 1008, uintptr(unsafe.Pointer(&updated)), 0)
	runtime.KeepAlive(updated)
	if status != 0 {
		return fmt.Errorf("unlock disposable runner account: Windows code %d", status)
	}
	return nil
}

func prepareCredential(account *user.User, reference string) (string, error) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return "", fmt.Errorf("native service CI requires an elevated hosted runner")
	}
	local := account.Username[strings.LastIndex(account.Username, "\\")+1:]
	sid, _, _, err := windows.LookupSID(".", local)
	if err != nil || sid.String() != account.Uid {
		return "", fmt.Errorf("native service CI requires the current local runner account")
	}
	password := make([]byte, 52)
	defer clear(password)
	if _, err := rand.Read(password[:48]); err != nil {
		return "", err
	}
	alphabet := "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	for i := range password[:48] {
		password[i] = alphabet[password[i]&63]
	}
	copy(password[48:], []byte("aA1!"))
	encoded := make([]uint16, len(password)+1)
	defer clear(encoded)
	blob := make([]byte, len(password)*2)
	defer clear(blob)
	for i, value := range password {
		encoded[i] = uint16(value)
		blob[i*2] = value
	}
	username, err := windows.UTF16PtrFromString(local)
	if err != nil {
		return "", err
	}
	info := struct{ Password *uint16 }{&encoded[0]}
	status, _, _ := netSet.Call(0, uintptr(unsafe.Pointer(username)), 1003, uintptr(unsafe.Pointer(&info)), 0)
	runtime.KeepAlive(encoded)
	if status != 0 {
		return "", fmt.Errorf("prepare disposable runner password: Windows code %d", status)
	}
	if err := unlockLocalUser(username); err != nil {
		return "", err
	}
	target, err := windows.UTF16PtrFromString(reference)
	if err != nil {
		return "", err
	}
	name, err := windows.UTF16PtrFromString(account.Username)
	if err != nil {
		return "", err
	}
	value := credential{Type: 1, TargetName: target, BlobSize: uint32(len(blob)), Blob: &blob[0], Persist: 1, Username: name}
	ok, _, nativeErr := credWrite.Call(uintptr(unsafe.Pointer(&value)), 0)
	runtime.KeepAlive(value)
	runtime.KeepAlive(blob)
	if ok == 0 {
		return "", fmt.Errorf("store disposable CI credential: %v", nativeErr)
	}
	return reference, nil
}
func cleanupCredential(reference string) error {
	target, err := windows.UTF16PtrFromString(reference)
	if err != nil {
		return err
	}
	ok, _, nativeErr := credDelete.Call(uintptr(unsafe.Pointer(target)), 1, 0)
	if ok == 0 && !errors.Is(nativeErr, windows.ERROR_NOT_FOUND) {
		return fmt.Errorf("remove CI credential: %v", nativeErr)
	}
	return nil
}
