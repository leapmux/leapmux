package uploads

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/util/repopaths"
)

var (
	uploadReturnHooksMu    sync.RWMutex
	uploadReturnHooks      map[string]func()
	uploadReturnHooksCount atomic.Int32
)

// BeforeUploadReturnsForTest registers change to run once an upload targeting
// dir has written its files and before Write returns. Call the returned cleanup
// function when the test finishes. Safe for parallel tests using distinct dirs.
func BeforeUploadReturnsForTest(dir string, change func()) func() {
	key := uploadHookKey(dir)
	uploadReturnHooksMu.Lock()
	if uploadReturnHooks == nil {
		uploadReturnHooks = make(map[string]func())
	}
	previous, hadPrevious := uploadReturnHooks[key]
	uploadReturnHooks[key] = change
	if !hadPrevious {
		uploadReturnHooksCount.Add(1)
	}
	uploadReturnHooksMu.Unlock()
	return func() {
		uploadReturnHooksMu.Lock()
		if hadPrevious {
			uploadReturnHooks[key] = previous
		} else {
			delete(uploadReturnHooks, key)
			uploadReturnHooksCount.Add(-1)
		}
		uploadReturnHooksMu.Unlock()
	}
}

func uploadHookKey(dir string) string {
	target := dir
	if base, ok := repopaths.Dir(dir); ok {
		target = filepath.Dir(base)
	}
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}
	return filepath.Clean(target)
}

func runBeforeUploadReturnHook(root string) {
	if uploadReturnHooksCount.Load() == 0 {
		return
	}
	key := uploadHookKey(root)
	uploadReturnHooksMu.RLock()
	fn := uploadReturnHooks[key]
	uploadReturnHooksMu.RUnlock()
	if fn != nil {
		fn()
	}
}

// File describes one file to save inside a Batch.
type File struct {
	Leaf string
	Data []byte
}

// Batch chooses paths under .leapmux/uploads before native input preparation
// and owns no open handles until Write or Remove runs.
type Batch struct {
	root     string
	rootInfo os.FileInfo
	dir      string
	files    []File
}

// Dir returns the planned batch directory path.
func (b Batch) Dir() string { return b.dir }

// Paths returns the planned destination path for each file in order.
func (b Batch) Paths() []string {
	paths := make([]string, len(b.files))
	for i, file := range b.files {
		paths[i] = filepath.Join(b.dir, file.Leaf)
	}
	return paths
}

// Write creates the planned batch directory and files under the verified
// workspace root, rolling back the batch directory on any failure.
func (b Batch) Write() error { return b.writeUploadFiles() }

// Remove deletes the planned batch directory under the verified workspace root.
// It returns nil for a zero-value Batch or an already-absent batch directory,
// and refuses to delete if the root identity changed or any path segment is not
// a real directory.
func (b Batch) Remove() (err error) {
	if len(b.files) == 0 && (b.dir == "" || b.root == "") {
		return nil
	}
	if b.dir == "" || b.root == "" || filepath.Clean(b.dir) != b.dir {
		return fmt.Errorf("invalid upload directory %q under %q", b.dir, b.root)
	}
	relative, err := filepath.Rel(b.root, b.dir)
	if err != nil || !filepath.IsLocal(relative) || relative == "." {
		return fmt.Errorf("invalid upload directory %q under %q", b.dir, b.root)
	}
	parts := strings.Split(relative, string(filepath.Separator))
	if len(parts) < 3 || parts[len(parts)-2] != repopaths.CategoryUploads {
		return fmt.Errorf("invalid upload directory %q under %q", b.dir, b.root)
	}
	for _, part := range parts {
		if !validUploadSegment(part) {
			return fmt.Errorf("invalid upload directory %q under %q", b.dir, b.root)
		}
	}
	if b.rootInfo == nil {
		return fmt.Errorf("upload root identity missing for %q", b.root)
	}
	root, err := os.OpenRoot(b.root)
	if err != nil {
		return err
	}
	var handles []*os.Root
	defer func() {
		for _, handle := range slices.Backward(handles) {
			if handle != nil {
				err = errors.Join(err, handle.Close())
			}
		}
		err = errors.Join(err, root.Close())
	}()
	current, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(b.rootInfo, current) {
		return fmt.Errorf("upload root identity changed for %q", b.root)
	}
	parent := root
	for _, part := range parts[:len(parts)-1] {
		checked, statErr := parent.Lstat(part)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("stat upload directory %q: %w", part, statErr)
		}
		if !checked.IsDir() || checked.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("upload directory %q must be a directory without a symbolic link", part)
		}
		child, openErr := parent.OpenRoot(part)
		if openErr != nil {
			if errors.Is(openErr, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("open upload directory %q: %w", part, openErr)
		}
		handles = append(handles, child)
		parent = child
	}
	batchLeaf := parts[len(parts)-1]
	checked, statErr := parent.Lstat(batchLeaf)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat upload directory %q: %w", batchLeaf, statErr)
	}
	if !checked.IsDir() || checked.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("upload directory %q must be a directory without a symbolic link", batchLeaf)
	}
	return parent.RemoveAll(batchLeaf)
}

func validUploadSegment(segment string) bool {
	return segment != "" && segment != "." && filepath.IsLocal(segment) && filepath.Base(segment) == segment
}

// PlanBatch plans a private upload batch under
// <repopaths.Dir(workingDir)>/uploads/<batch>, where <batch> is a new random
// short ID.
func PlanBatch(workingDir string, files []File) (Batch, error) {
	if !filepath.IsAbs(workingDir) {
		return Batch{}, errors.New("uploads require an absolute working directory")
	}
	base, ok := repopaths.Dir(workingDir)
	if !ok {
		return Batch{}, fmt.Errorf("the upload working directory %q is unavailable", workingDir)
	}
	root := filepath.Dir(base)
	handle, err := os.OpenRoot(root)
	if err != nil {
		return Batch{}, err
	}
	// On Windows a pathname stat can defer the file ID lookup until after the checkout moves.
	info, err := handle.Stat(".")
	if err = errors.Join(err, handle.Close()); err != nil {
		return Batch{}, err
	}
	return Batch{
		root:     root,
		rootInfo: info,
		dir:      filepath.Join(base, repopaths.CategoryUploads, id.Short()),
		files:    files,
	}, nil
}

func createUploadDirectory(parent *os.Root, leaf string, exclusive bool) (*os.Root, error) {
	err := parent.Mkdir(leaf, 0o700)
	if err != nil && (exclusive || !errors.Is(err, os.ErrExist)) {
		return nil, err
	}
	checked, err := parent.Lstat(leaf)
	if err != nil {
		return nil, err
	}
	if !checked.IsDir() || checked.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("upload directory %q must be a directory without a symbolic link", leaf)
	}
	return parent.OpenRoot(leaf)
}

func (b Batch) writeUploadFiles() (err error) {
	if len(b.files) == 0 {
		return nil
	}
	relative, err := filepath.Rel(b.root, b.dir)
	if err != nil || !filepath.IsLocal(relative) || relative == "." {
		return fmt.Errorf("invalid upload directory %q under %q", b.dir, b.root)
	}
	root, err := os.OpenRoot(b.root)
	if err != nil {
		return err
	}
	var handles []*os.Root
	defer func() {
		for _, handle := range slices.Backward(handles) {
			if handle != nil {
				err = errors.Join(err, handle.Close())
			}
		}
		err = errors.Join(err, root.Close())
	}()
	current, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(b.rootInfo, current) {
		return fmt.Errorf("upload root identity changed for %q", b.root)
	}
	parts := strings.Split(relative, string(filepath.Separator))
	parent := root
	for i, part := range parts {
		child, openErr := createUploadDirectory(parent, part, i == len(parts)-1)
		if openErr != nil {
			return fmt.Errorf("open upload directory %q: %w", part, openErr)
		}
		handles = append(handles, child)
		if i < len(parts)-1 {
			parent = child
		}
	}
	batchLeaf := parts[len(parts)-1]
	batchHandle := &handles[len(handles)-1]
	defer func() {
		if err != nil {
			err = errors.Join(err, rollbackUpload(parent, batchHandle, batchLeaf))
		}
	}()
	for _, file := range b.files {
		if writeErr := writeNewFile(*batchHandle, file); writeErr != nil {
			return fmt.Errorf("write upload %q: %w", file.Leaf, writeErr)
		}
	}
	if err := verifyUploadRoot(b.root, b.rootInfo); err != nil {
		return err
	}
	if err := repopaths.EnsureExcludedIfInside(b.dir); err != nil {
		slog.Warn("The Worker could not add the .leapmux directories to the Git exclude file.", "dir", b.dir, "error", err)
	}
	runBeforeUploadReturnHook(b.root)
	// Waiting for the Git lock can leave time for a checkout move.
	return verifyUploadRoot(b.root, b.rootInfo)
}

func writeNewFile(dir *os.Root, file File) error {
	if !validUploadSegment(file.Leaf) {
		return fmt.Errorf("invalid upload filename %q", file.Leaf)
	}
	f, err := dir.OpenFile(file.Leaf, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(file.Data)
	return errors.Join(err, f.Close())
}

func verifyUploadRoot(root string, expected os.FileInfo) error {
	current, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !os.SameFile(current, expected) {
		return fmt.Errorf("upload root identity changed for %q", root)
	}
	return nil
}

func rollbackUpload(parent *os.Root, batchHandle **os.Root, batchLeaf string) error {
	var err error
	if batchHandle != nil && *batchHandle != nil {
		err = errors.Join(err, (*batchHandle).Close())
		*batchHandle = nil
	}
	return errors.Join(err, parent.RemoveAll(batchLeaf))
}
