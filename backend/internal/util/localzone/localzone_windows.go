package localzone

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows has names of its own, such as "Korea Standard Time". Its copy of ICU, which each Windows since version 1903 has,
// knows the IANA name for them and for the region of the user.
var defaultZone = windows.NewLazySystemDLL("icu.dll").NewProc("ucal_getDefaultTimeZone")

func name() (string, error) {
	if defaultZone.Find() != nil {
		return "", errUnknown
	}
	var text [128]uint16
	var status int32 // A UErrorCode. A failure is above 0.
	length, _, _ := defaultZone.Call(uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)), uintptr(unsafe.Pointer(&status)))
	zone := windows.UTF16ToString(text[:])
	if status > 0 || int32(length) <= 0 || zone == "" {
		return "", errUnknown
	}
	return zone, nil
}
