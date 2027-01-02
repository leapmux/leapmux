package service

import (
	"errors"
	"hash/fnv"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"unsafe"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/procutil"
	"golang.org/x/sys/windows"
)

const (
	markerSharing   = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
	directoryAccess = windows.FILE_LIST_DIRECTORY | windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE
)

// A write-through move can expose the destination before Windows closes
// its handle with DELETE access. A concurrent open without FILE_SHARE_DELETE
// then fails with a sharing violation. Keep that restriction: the Worker must
// prevent a rename while it uses the directory. Serialize only the move and
// the open of the same entry. Hash collisions only make other entries wait.
var markerEntryLocks [64]sync.RWMutex

func markerEntryLock(path string) *sync.RWMutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(path))
	return &markerEntryLocks[h.Sum32()%uint32(len(markerEntryLocks))]
}

func openMarkerRoot(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(gitutil.ExtendedDirectoryPath(path))
	if err != nil {
		return nil, err
	}
	lock := markerEntryLock(path)
	lock.RLock()
	defer lock.RUnlock()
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
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(d.handle.File().Fd()), ObjectName: component, Attributes: windows.OBJ_DONT_REPARSE}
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
	runtime.KeepAlive(d.handle.File())
	if err != nil {
		if nt, ok := errors.AsType[windows.NTStatus](err); ok {
			err = nt.Errno()
		}
		return nil, err
	}
	return checkedMarkerHandle(h, filepath.Join(d.path, name), directory)
}

func (d *markerDirectory) openEntry(name string, directory bool) (*os.File, error) {
	lock := markerEntryLock(filepath.Join(d.path, name))
	lock.RLock()
	defer lock.RUnlock()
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
	lock := markerEntryLock(dest)
	lock.Lock()
	err = move(gitutil.ExtendedDirectoryPath(file.Name()), gitutil.ExtendedDirectoryPath(dest))
	lock.Unlock()
	if err != nil {
		cleanupErr := d.deleteEntry(stage, true, "", file)
		if cleanupErr != nil {
			return nil, errors.Join(err, cleanupErr)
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

func (d *markerDirectory) publish(name, token string, _ markerPublication) error {
	if err := d.before("publish", name); err != nil {
		return err
	}
	if err := d.verify(); err != nil {
		return err
	}
	dest := filepath.Join(d.path, name)
	lock := markerEntryLock(dest)
	lock.Lock()
	defer lock.Unlock()
	return atomicfile.CreateFileDurable(gitutil.ExtendedDirectoryPath(dest), []byte(token), 0600)
}

// ReOpenFile can deny access to a directory opened through NtCreateFile.
// A fresh os.File starts enumeration with a restart query on the same handle.
func readDirectoryNames(file *os.File) ([]string, error) {
	reader, err := procutil.DuplicateFile(file)
	if err != nil {
		return nil, err
	}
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
