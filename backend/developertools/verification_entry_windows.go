package developertools

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func observeVerificationEntry(ctx context.Context, path string) (observedFile, error) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return observeCommand(ctx, path)
	}
	parent, err := inspectParent(path)
	if err != nil {
		return observedFile{}, err
	}
	defer parent.close()
	if len(parent.remaining) != 1 {
		return observedFile{}, ErrReviewChanged
	}
	file, err := openNativeVerificationFile(path, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err != nil {
		return observedFile{}, err
	}
	defer func() { _ = file.Close() }()
	id, err := inspectIdentity(file)
	if err != nil {
		return observedFile{}, err
	}
	var raw [windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE]byte
	var size uint32
	if err := windows.DeviceIoControl(windows.Handle(file.Fd()), windows.FSCTL_GET_REPARSE_POINT, nil, 0, &raw[0], uint32(len(raw)), &size, nil); err != nil {
		return observedFile{}, err
	}
	if size < 8 || size > uint32(len(raw)) || binary.LittleEndian.Uint32(raw[:4]) != windows.IO_REPARSE_TAG_SYMLINK {
		return observedFile{}, errors.New("the executable path uses an unsupported reparse entry")
	}
	now, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, now) {
		return observedFile{}, ErrReviewChanged
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(now, opened) {
		return observedFile{}, ErrReviewChanged
	}
	current, err := inspectParent(path)
	if err != nil {
		return observedFile{}, err
	}
	defer current.close()
	if current.ancestry != parent.ancestry || len(current.remaining) != 1 {
		return observedFile{}, ErrReviewChanged
	}
	// The raw reparse data binds the link target. Verification separately
	// pins the resolved regular executable. Neither read enables mutation.
	return observedFile{ancestor: parent.ancestry, identity: id, digest: blockDigest(string(raw[:size])), mode: os.ModeSymlink}, nil
}

func openVerificationProgram(_ *inspectedParent, path string) (*os.File, error) {
	// Deny writes and deletion while the native executable opens.
	return openNativeVerificationFile(path, windows.FILE_EXECUTE|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ)
}

func hasCommandExecuteAccess(path string) bool {
	file, err := openNativeVerificationFile(path, windows.FILE_EXECUTE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
}

func openNativeVerificationFile(path string, access, sharing uint32) (*os.File, error) {
	path = filepath.Clean(path)
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, access, sharing, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}
