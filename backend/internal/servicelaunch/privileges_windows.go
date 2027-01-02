//go:build windows

package servicelaunch

import (
	"slices"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The Worker and its children need directory traversal. Without this list
// the service also receives the Windows service group's privileges.
func servicePrivileges() []uint16 {
	return utf16.Encode([]rune("SeChangeNotifyPrivilege\x00\x00"))
}

func restrictServicePrivileges(service windows.Handle) error {
	// SERVICE_REQUIRED_PRIVILEGES_INFOW contains one pointer to a MULTI_SZ.
	privileges := servicePrivileges()
	first := &privileges[0]
	return windows.ChangeServiceConfig2(service, windows.SERVICE_CONFIG_REQUIRED_PRIVILEGES_INFO, (*byte)(unsafe.Pointer(&first)))
}

func servicePrivilegesMatch(service windows.Handle) (bool, error) {
	// QueryServiceConfig2 returns the pointer and its strings in a single
	// buffer of at most 8 KiB. An unset list grants the default privileges.
	var buffer [8192]byte
	var needed uint32
	if err := windows.QueryServiceConfig2(service, windows.SERVICE_CONFIG_REQUIRED_PRIVILEGES_INFO, &buffer[0], uint32(len(buffer)), &needed); err != nil {
		return false, err
	}
	first := *(**uint16)(unsafe.Pointer(&buffer[0]))
	if first == nil {
		return false, nil
	}
	expected := servicePrivileges()
	offset := uintptr(unsafe.Pointer(first)) - uintptr(unsafe.Pointer(&buffer[0]))
	if offset > uintptr(len(buffer)-2*len(expected)) || offset%2 != 0 {
		return false, windows.ERROR_INVALID_DATA
	}
	return slices.Equal(unsafe.Slice(first, len(expected)), expected), nil
}
