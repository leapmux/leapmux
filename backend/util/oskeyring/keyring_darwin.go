//go:build darwin

package oskeyring

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	darwinErrSecSuccess      int32  = 0
	darwinErrSecItemNotFound int32  = -25300
	darwinSecUnlockStateBit  uint32 = 0x1
	darwinCFStringUTF8       uint32 = 0x08000100
	darwinMaxCFBytes         int64  = 1 << 16
)

type darwinSecurityFramework struct {
	err error

	secKeychainSetUserInteractionAllowed func(state uint8) int32
	secKeychainFindGenericPassword       func(
		keychainOrArray uintptr,
		serviceNameLength uint32, serviceName *byte,
		accountNameLength uint32, accountName *byte,
		passwordLength *uint32, passwordData *uintptr,
		itemRef *uintptr,
	) int32
	secKeychainItemCopyKeychain   func(itemRef uintptr, keychainRef *uintptr) int32
	secKeychainGetStatus          func(keychain uintptr, keychainStatus *uint32) int32
	secKeychainItemCopyAccess     func(itemRef uintptr, access *uintptr) int32
	secAccessCopyACLList          func(access uintptr, aclList *uintptr) int32
	secACLCopyAuthorizations      func(acl uintptr) uintptr
	secACLCopyContents            func(acl uintptr, applicationList *uintptr, description *uintptr, promptSelector *uint16) int32
	secTrustedApplicationCopyData func(appRef uintptr, data *uintptr) int32

	cfRelease                         func(cf uintptr)
	cfArrayGetCount                   func(theArray uintptr) int64
	cfArrayGetValueAtIndex            func(theArray uintptr, idx int64) uintptr
	cfDataGetLength                   func(theData uintptr) int64
	cfDataGetBytePtr                  func(theData uintptr) *byte
	cfStringGetLength                 func(theString uintptr) int64
	cfStringGetMaximumSizeForEncoding func(length int64, encoding uint32) int64
	cfStringGetCString                func(theString uintptr, buffer *byte, bufferSize int64, encoding uint32) uint8
}

var (
	darwinSecFrameworkOnce sync.Once
	darwinSecFramework     darwinSecurityFramework
)

func loadDarwinSecurityFramework() *darwinSecurityFramework {
	darwinSecFrameworkOnce.Do(func() {
		secHandle, err := purego.Dlopen("/System/Library/Frameworks/Security.framework/Security", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			darwinSecFramework.err = err
			return
		}
		cfHandle, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			darwinSecFramework.err = err
			return
		}
		bindings := []struct {
			fnPtr  any
			handle uintptr
			name   string
		}{
			{&darwinSecFramework.secKeychainSetUserInteractionAllowed, secHandle, "SecKeychainSetUserInteractionAllowed"},
			{&darwinSecFramework.secKeychainFindGenericPassword, secHandle, "SecKeychainFindGenericPassword"},
			{&darwinSecFramework.secKeychainItemCopyKeychain, secHandle, "SecKeychainItemCopyKeychain"},
			{&darwinSecFramework.secKeychainGetStatus, secHandle, "SecKeychainGetStatus"},
			{&darwinSecFramework.secKeychainItemCopyAccess, secHandle, "SecKeychainItemCopyAccess"},
			{&darwinSecFramework.secAccessCopyACLList, secHandle, "SecAccessCopyACLList"},
			{&darwinSecFramework.secACLCopyAuthorizations, secHandle, "SecACLCopyAuthorizations"},
			{&darwinSecFramework.secACLCopyContents, secHandle, "SecACLCopyContents"},
			{&darwinSecFramework.secTrustedApplicationCopyData, secHandle, "SecTrustedApplicationCopyData"},
			{&darwinSecFramework.cfRelease, cfHandle, "CFRelease"},
			{&darwinSecFramework.cfArrayGetCount, cfHandle, "CFArrayGetCount"},
			{&darwinSecFramework.cfArrayGetValueAtIndex, cfHandle, "CFArrayGetValueAtIndex"},
			{&darwinSecFramework.cfDataGetLength, cfHandle, "CFDataGetLength"},
			{&darwinSecFramework.cfDataGetBytePtr, cfHandle, "CFDataGetBytePtr"},
			{&darwinSecFramework.cfStringGetLength, cfHandle, "CFStringGetLength"},
			{&darwinSecFramework.cfStringGetMaximumSizeForEncoding, cfHandle, "CFStringGetMaximumSizeForEncoding"},
			{&darwinSecFramework.cfStringGetCString, cfHandle, "CFStringGetCString"},
		}
		for _, b := range bindings {
			sym, err := purego.Dlsym(b.handle, b.name)
			if err != nil {
				darwinSecFramework.err = err
				return
			}
			purego.RegisterFunc(b.fnPtr, sym)
		}
		// Disable in-process Security.framework UI prompts permanently for this
		// process. Interactive Keychain operations run out-of-process via
		// /usr/bin/security, and nothing else in LeapMux calls Security.framework.
		if status := darwinSecFramework.secKeychainSetUserInteractionAllowed(0); status != darwinErrSecSuccess {
			darwinSecFramework.err = fmt.Errorf("SecKeychainSetUserInteractionAllowed failed (%d)", status)
			return
		}
	})
	return &darwinSecFramework
}

func (f *darwinSecurityFramework) release(ref uintptr) {
	if ref != 0 {
		f.cfRelease(ref)
	}
}

func (f *darwinSecurityFramework) cfString(ref uintptr) (string, bool) {
	if ref == 0 {
		return "", false
	}
	n := f.cfStringGetLength(ref)
	if n < 0 {
		return "", false
	}
	maxSize := f.cfStringGetMaximumSizeForEncoding(n, darwinCFStringUTF8) + 1
	if maxSize <= 0 || maxSize > darwinMaxCFBytes {
		return "", false
	}
	buf := make([]byte, maxSize)
	if f.cfStringGetCString(ref, &buf[0], maxSize, darwinCFStringUTF8) == 0 {
		return "", false
	}
	return parseDarwinTrustedAppPath(buf), true
}

func (f *darwinSecurityFramework) readACL(aclRef uintptr) (darwinACLInfo, bool) {
	var info darwinACLInfo
	if aclRef == 0 {
		return info, false
	}
	authsRef := f.secACLCopyAuthorizations(aclRef)
	defer f.release(authsRef)
	if authsRef != 0 {
		count := f.cfArrayGetCount(authsRef)
		for i := int64(0); i < count; i++ {
			if auth, ok := f.cfString(f.cfArrayGetValueAtIndex(authsRef, i)); ok {
				info.authorizations = append(info.authorizations, auth)
			}
		}
	}
	// Skip SecACLCopyContents for non-decrypt auxiliary ACLs (such as
	// PartitionID or Integrity), which may be non-simple and return
	// errSecACLNotSimple without affecting decryption access.
	if !hasDarwinDecryptAuthorization(info.authorizations) {
		return info, true
	}

	var appListRef, descRef uintptr
	var promptSelector uint16
	if status := f.secACLCopyContents(aclRef, &appListRef, &descRef, &promptSelector); status != darwinErrSecSuccess {
		return info, false
	}
	defer f.release(appListRef)
	defer f.release(descRef)

	info.promptSelector = promptSelector
	if appListRef == 0 {
		info.allowAllApps = true
		return info, true
	}
	appCount := f.cfArrayGetCount(appListRef)
	for i := int64(0); i < appCount; i++ {
		appRef := f.cfArrayGetValueAtIndex(appListRef, i)
		if appRef == 0 {
			continue
		}
		var dataRef uintptr
		if status := f.secTrustedApplicationCopyData(appRef, &dataRef); status != darwinErrSecSuccess || dataRef == 0 {
			f.release(dataRef)
			continue
		}
		length := f.cfDataGetLength(dataRef)
		if length > 0 && length <= darwinMaxCFBytes {
			if ptr := f.cfDataGetBytePtr(dataRef); ptr != nil {
				path := parseDarwinTrustedAppPath(unsafe.Slice(ptr, int(length)))
				if path != "" {
					info.trustedAppPaths = append(info.trustedAppPaths, path)
				}
			}
		}
		f.release(dataRef)
	}
	return info, true
}

func platformProbeAccess(key Key) AccessState {
	f := loadDarwinSecurityFramework()
	if f.err != nil {
		return AccessMayPrompt
	}

	svcBytes := []byte(key.Service)
	acctBytes := []byte(key.Account)
	var itemRef uintptr
	status := f.secKeychainFindGenericPassword(
		0,
		uint32(len(svcBytes)), &svcBytes[0],
		uint32(len(acctBytes)), &acctBytes[0],
		nil, nil,
		&itemRef,
	)
	runtime.KeepAlive(svcBytes)
	runtime.KeepAlive(acctBytes)
	defer f.release(itemRef)
	if status == darwinErrSecItemNotFound {
		return AccessNotFound
	}
	if status != darwinErrSecSuccess || itemRef == 0 {
		return AccessMayPrompt
	}

	var keychainRef uintptr
	if status := f.secKeychainItemCopyKeychain(itemRef, &keychainRef); status != darwinErrSecSuccess || keychainRef == 0 {
		f.release(keychainRef)
		return AccessMayPrompt
	}
	defer f.release(keychainRef)

	var kcStatus uint32
	if status := f.secKeychainGetStatus(keychainRef, &kcStatus); status != darwinErrSecSuccess {
		return AccessMayPrompt
	}
	// Check unlock state BEFORE calling SecKeychainItemCopyAccess, because
	// copying the ACL of an item in a locked keychain tries to unlock it.
	if kcStatus&darwinSecUnlockStateBit == 0 {
		return AccessMayPrompt
	}

	var accessRef uintptr
	if status := f.secKeychainItemCopyAccess(itemRef, &accessRef); status != darwinErrSecSuccess || accessRef == 0 {
		f.release(accessRef)
		return AccessMayPrompt
	}
	defer f.release(accessRef)

	var aclListRef uintptr
	if status := f.secAccessCopyACLList(accessRef, &aclListRef); status != darwinErrSecSuccess || aclListRef == 0 {
		f.release(aclListRef)
		return AccessMayPrompt
	}
	defer f.release(aclListRef)

	count := f.cfArrayGetCount(aclListRef)
	acls := make([]darwinACLInfo, 0, count)
	for i := int64(0); i < count; i++ {
		acl, ok := f.readACL(f.cfArrayGetValueAtIndex(aclListRef, i))
		if !ok {
			return AccessMayPrompt
		}
		acls = append(acls, acl)
	}
	return evaluateDarwinKeychainACL(true, acls)
}

func platformGet(ctx context.Context, key Key) ([]byte, bool, error) {
	return darwinGetWithBinary(ctx, darwinSecurityBinaryPath, key)
}

func platformSet(ctx context.Context, key Key, secret []byte) error {
	return darwinSetWithBinary(ctx, darwinSecurityBinaryPath, key, secret)
}

func platformDelete(ctx context.Context, key Key) error {
	return darwinDeleteWithBinary(ctx, darwinSecurityBinaryPath, key)
}

func platformCheckAvailability(context.Context) Status {
	const label = "macOS Keychain"
	info, err := os.Stat(darwinSecurityBinaryPath)
	if err != nil || info.IsDir() {
		return Status{
			Available:         false,
			Label:             label,
			UnavailableReason: "/usr/bin/security is unavailable",
		}
	}
	return Status{Available: true, Label: label}
}
