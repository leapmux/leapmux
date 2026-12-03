package developertools

import (
	"os"
	"sync"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

// Darwin exposes extended ACLs through libSystem. A missing symbol leaves
// system-wide command installation unavailable.
var readFileAttributes = sync.OnceValue(func() func(string, *unix.Attrlist, unsafe.Pointer, uintptr, uint32) int32 {
	address, err := purego.Dlsym(purego.RTLD_DEFAULT, "getattrlist")
	if err != nil {
		return nil
	}
	var get func(string, *unix.Attrlist, unsafe.Pointer, uintptr, uint32) int32
	purego.RegisterFunc(&get, address)
	return get
})

func systemObjectTrusted(path string, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || info.Mode().Perm()&0o022 != 0 {
		return false
	}
	// Darwin ACLs can grant writes that the POSIX mode does not reflect.
	// getattrlist returns the ACL as a variable-length attribute. An empty
	// attribute has no security descriptor. Refuse unfamiliar descriptors.
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}
	get := readFileAttributes()
	if get == nil {
		return false
	}
	var record struct {
		Size   uint32
		Offset int32
		Length uint32
	}
	return get(path, &attrs, unsafe.Pointer(&record), unsafe.Sizeof(record), unix.FSOPT_NOFOLLOW) == 0 &&
		record.Size == uint32(unsafe.Sizeof(record)) && record.Length == 0
}
