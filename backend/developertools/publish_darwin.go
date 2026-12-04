package developertools

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

func publishExclusive(src *os.File, from string, dst *os.File, to string) error {
	return unix.RenameatxNp(int(src.Fd()), from, int(dst.Fd()), to, unix.RENAME_EXCL)
}

func publicationVolume(dir *os.File) (string, error) {
	var filesystem unix.Statfs_t
	if err := unix.Fstatfs(int(dir.Fd()), &filesystem); err != nil {
		return "", err
	}
	if filesystem.Flags&unix.MNT_LOCAL == 0 || filesystem.Flags&unix.MNT_RDONLY != 0 {
		return "", nil
	}
	read, _ := darwinMetadata()
	if read == nil {
		return "", nil
	}
	const renameExclusive = 0x00080000 // VOL_CAP_INT_RENAME_EXCL
	const interfaceCapabilities = 1    // VOL_CAPABILITIES_INTERFACES
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Volattr: unix.ATTR_VOL_INFO | unix.ATTR_VOL_CAPABILITIES}
	var record struct {
		length       uint32
		capabilities [4]uint32
		valid        [4]uint32
	}
	if read(int(dir.Fd()), &attrs, unsafe.Pointer(&record), unsafe.Sizeof(record), 0) != 0 ||
		record.length != uint32(unsafe.Sizeof(record)) ||
		record.valid[interfaceCapabilities]&record.capabilities[interfaceCapabilities]&renameExclusive == 0 {
		return "", nil
	}
	id, err := inspectIdentity(dir)
	return filesystemVolume(id.object), err
}
