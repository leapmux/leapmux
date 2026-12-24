package transfer

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

const captureFlags = 0

type fileRenameInformation struct {
	replaceIfExists uint32
	rootDirectory   windows.Handle
	fileNameLength  uint32
	fileName        [1]uint16
}

func publishNew(parent *os.Root, from, to string) error {
	dir, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	dirHandle := windows.Handle(dir.Fd())

	source, err := windows.NewNTUnicodeString(from)
	if err != nil {
		return err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: dirHandle, ObjectName: source}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var staged windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&staged, windows.SYNCHRONIZE|windows.DELETE, &attrs, &status, nil, 0,
		windows.FILE_SHARE_DELETE|windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return windowsRenameError(err)
	}
	defer func() { _ = windows.CloseHandle(staged) }()

	destination, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	destination = destination[:len(destination)-1]
	var layout fileRenameInformation
	nameBytes := len(destination) * 2
	size := int(unsafe.Offsetof(layout.fileName)) + nameBytes
	buf := make([]byte, max(size, int(unsafe.Sizeof(layout))))
	info := (*fileRenameInformation)(unsafe.Pointer(&buf[0]))
	info.rootDirectory = dirHandle
	info.fileNameLength = uint32(nameBytes)
	copy(unsafe.Slice(&info.fileName[0], len(destination)), destination)
	return windowsRenameError(windows.NtSetInformationFile(staged, &status, &buf[0], uint32(size), windows.FileRenameInformation))
}

func windowsRenameError(err error) error {
	if status, ok := errors.AsType[windows.NTStatus](err); ok {
		return status.Errno()
	}
	return err
}
