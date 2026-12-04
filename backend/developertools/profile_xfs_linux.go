package developertools

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// xfsGeometryV1 follows struct xfs_fsop_geom_v1 from the XFS geometry API.
type xfsGeometryV1 struct {
	_     [8]uint32
	_     [4]uint64
	_     [16]byte
	_     [3]uint32
	flags uint32
	_     [3]uint32
}

func (g xfsGeometryV1) entryNameRule() entryNameRule {
	const asciiNames = 1 << 12 // XFS_FSOP_GEOM_FLAGS_DIRV2CI
	if g.flags&asciiNames != 0 {
		return entryNamesASCIIFolded
	}
	return entryNamesExact
}

func xfsStartupEntryNameRule(fd int) entryNameRule {
	// XFS geometry reports the volume-wide ASCII mode even when the
	// kernel omits it from FS_IOC_GETFLAGS. Both ioctls use _IOC_READ.
	const readDirection = unix.FS_IOC_GETFLAGS & 0xe0000000
	const xfsReadGeometry = readDirection | unsafe.Sizeof(xfsGeometryV1{})<<16 | 'X'<<8 | 100
	var geometry xfsGeometryV1
	_, _, err := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), xfsReadGeometry, uintptr(unsafe.Pointer(&geometry)))
	if err != 0 {
		return entryNamesASCIIUnverified
	}
	return geometry.entryNameRule()
}
