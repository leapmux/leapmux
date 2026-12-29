package service

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/atomicfile"
	"golang.org/x/sys/windows"
)

const (
	markerSharing   = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
	directoryAccess = windows.FILE_LIST_DIRECTORY | windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE
)

func openMarkerRoot(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(gitutil.ExtendedDirectoryPath(path))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, directoryAccess, markerSharing, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	return checkedMarkerHandle(h, path, true)
}

func checkedMarkerHandle(h windows.Handle, path string, directory bool) (*os.File, error) {
	var info windows.ByHandleFileInformation
	err := windows.GetFileInformationByHandle(h, &info)
	if err == nil && (info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory) {
		err = errInvalidMarker
	}
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

// Hold the parent without delete sharing until all path-based write-through
// moves finish. Only the private staging directory must allow a rename.
func (d *markerDirectory) relativeEntry(name string, directory bool, access, sharing, disposition uint32) (*os.File, error) {
	component, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(d.file.Fd()), ObjectName: component, Attributes: windows.OBJ_DONT_REPARSE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	options := uint32(windows.FILE_OPEN_REPARSE_POINT | windows.FILE_SYNCHRONOUS_IO_NONALERT)
	if directory {
		options |= windows.FILE_DIRECTORY_FILE
		access |= directoryAccess
	} else {
		access |= windows.FILE_READ_DATA | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE
	}
	var h windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, access, &attrs, &status, nil, 0, sharing, disposition, options, 0, 0)
	runtime.KeepAlive(d.file)
	if err != nil {
		if nt, ok := errors.AsType[windows.NTStatus](err); ok {
			err = nt.Errno()
		}
		return nil, err
	}
	return checkedMarkerHandle(h, filepath.Join(d.path, name), directory)
}

func (d *markerDirectory) openEntry(name string, directory bool) (*os.File, error) {
	return d.relativeEntry(name, directory, 0, markerSharing, windows.FILE_OPEN)
}

func (d *markerDirectory) createChild(name string) (*markerDirectory, error) {
	stage := ".pending-" + id.Generate()
	file, err := d.relativeEntry(stage, true, 0, markerSharing|windows.FILE_SHARE_DELETE, windows.FILE_CREATE)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	move := atomicfile.RenameNoReplace
	if d.hooks != nil && d.hooks.Move != nil {
		move = d.hooks.Move
	}
	dest := filepath.Join(d.path, name)
	if err := move(gitutil.ExtendedDirectoryPath(file.Name()), gitutil.ExtendedDirectoryPath(dest)); err != nil {
		cleanupErr := d.deleteEntry(stage, true, "", file)
		if cleanupErr != nil {
			return nil, errors.Join(errors.New("could not publish the marker directory"), cleanupErr)
		}
		return nil, err
	}
	final, err := d.openChild(name)
	if err != nil {
		return nil, err
	}
	path, err := gitutil.DirectoryFilePath(file)
	if err != nil || path != final.path {
		final.close()
		return nil, errors.Join(errInvalidMarker, err)
	}
	return final, nil
}

func (d *markerDirectory) publish(name, token string) error {
	if err := d.before("publish", name); err != nil {
		return err
	}
	if err := d.verify(); err != nil {
		return err
	}
	return atomicfile.CreateFileDurable(gitutil.ExtendedDirectoryPath(filepath.Join(d.path, name)), []byte(token), 0600)
}

// A new cursor on the same directory starts at the beginning.
var reopenMarkerDirectory = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")

func readDirectoryNames(file *os.File) ([]string, error) {
	h, _, err := reopenMarkerDirectory.Call(file.Fd(), directoryAccess, markerSharing, windows.FILE_FLAG_BACKUP_SEMANTICS)
	runtime.KeepAlive(file)
	if windows.Handle(h) == windows.InvalidHandle {
		return nil, err
	}
	reader := os.NewFile(h, file.Name())
	defer func() { _ = reader.Close() }()
	return reader.Readdirnames(-1)
}

// The write-through move publishes both the file and its directory entry.
func syncMarkerDirectory(*os.File) error { return nil }

func (*markerDirectory) syncMarkerFile(*os.File, string) error { return nil }

func (d *markerDirectory) deleteEntry(name string, directory bool, token string, stage *os.File) (err error) {
	file, err := d.relativeEntry(name, directory, windows.DELETE, markerSharing, windows.FILE_OPEN)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if stage != nil {
		path, err := gitutil.DirectoryFilePath(stage)
		if err != nil || path != file.Name() {
			return errors.Join(errInvalidMarker, err)
		}
	}
	if !directory {
		actual, err := readMarkerToken(file)
		if err != nil {
			return err
		}
		if actual != token {
			return errInvalidMarker
		}
	}
	remove := byte(1)
	err = windows.SetFileInformationByHandle(windows.Handle(file.Fd()), windows.FileDispositionInfo, &remove, 1)
	runtime.KeepAlive(file)
	return err
}

func (d *markerDirectory) unlinkMarker(name, token string) error {
	return d.deleteEntry(name, false, token, nil)
}
func (d *markerDirectory) unlinkDirectory(name string) error {
	return d.deleteEntry(name, true, "", nil)
}
