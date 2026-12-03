package developertools

import (
	"encoding/binary"
	"errors"
	"os"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

var darwinMetadata = sync.OnceValues(func() (func(int, *unix.Attrlist, unsafe.Pointer, uintptr, uint32) int32, func(int, int, uintptr, uint32) int32) {
	get, ge := purego.Dlsym(purego.RTLD_DEFAULT, "fgetattrlist")
	cp, ce := purego.Dlsym(purego.RTLD_DEFAULT, "fcopyfile")
	if ge != nil || ce != nil {
		return nil, nil
	}
	var read func(int, *unix.Attrlist, unsafe.Pointer, uintptr, uint32) int32
	var copyFile func(int, int, uintptr, uint32) int32
	purego.RegisterFunc(&read, get)
	purego.RegisterFunc(&copyFile, cp)
	return read, copyFile
})

func nativeACL(file *os.File) ([]byte, error) {
	read, _ := darwinMetadata()
	if read == nil {
		return nil, errors.New("the operating system cannot inspect the file ACL")
	}
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}
	buf := make([]byte, 64<<10)
	if read(int(file.Fd()), &attrs, unsafe.Pointer(&buf[0]), uintptr(len(buf)), 0) != 0 {
		return nil, errors.New("cannot read the file ACL")
	}
	offset := 4 + int(int32(binary.NativeEndian.Uint32(buf[4:])))
	length := int(binary.NativeEndian.Uint32(buf[8:]))
	if offset < 12 || offset > len(buf) || length > len(buf)-offset {
		return nil, errors.New("invalid file ACL size")
	}
	return buf[offset : offset+length], nil
}
func copyNativeACL(source, target *os.File) error {
	_, copyFile := darwinMetadata()
	const copyfileACL = 1
	if copyFile == nil || copyFile(int(source.Fd()), int(target.Fd()), 0, copyfileACL) != 0 {
		return errors.New("cannot preserve the existing file ACL")
	}
	return nil
}

// Darwin returns kauth_filesec followed by its fixed-width ACL entries. A
// deny-only ACL is common on home directories and grants no additional writer.
func safeProfileACL(acl []byte) bool {
	if len(acl) == 0 {
		return true
	}
	const header = 44
	const entry = 24
	if len(acl) < header || binary.NativeEndian.Uint32(acl) != 0x012cc16d {
		return false
	}
	n := binary.NativeEndian.Uint32(acl[36:])
	if n == 0xffffffff {
		return true
	}
	if n > 128 || len(acl) < header+int(n)*entry {
		return false
	}
	for i := range int(n) {
		off := header + i*entry
		kind := binary.NativeEndian.Uint32(acl[off+16:]) & 15
		if kind != 2 {
			return false
		}
	}
	return true
}
