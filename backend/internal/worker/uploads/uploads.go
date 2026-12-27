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
// function when the test finishes. A second call of the cleanup function does
// nothing. Safe for parallel tests using distinct dirs.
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
	return sync.OnceFunc(func() {
		uploadReturnHooksMu.Lock()
		if hadPrevious {
			uploadReturnHooks[key] = previous
		} else {
			delete(uploadReturnHooks, key)
			uploadReturnHooksCount.Add(-1)
		}
		uploadReturnHooksMu.Unlock()
	})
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
// and owns no open handles until Write or Remove runs. Only PlanBatch makes a
// batch that is not empty.
type Batch struct {
	root     string
	rootInfo os.FileInfo
	// segments is the path of the batch directory below root, one directory for
	// each element.
	segments []string
	files    []File
}

// Dir returns the planned batch directory path, or "" for a zero-value Batch.
func (b Batch) Dir() string { return filepath.Join(b.root, filepath.Join(b.segments...)) }

// Paths returns the planned destination path for each file in order.
func (b Batch) Paths() []string {
	dir := b.Dir()
	paths := make([]string, len(b.files))
	for i, file := range b.files {
		paths[i] = filepath.Join(dir, file.Leaf)
	}
	return paths
}

// Write creates the planned batch directory and files under the verified
// workspace root, rolling back the batch directory on any failure. A successful
// Write releases the file contents, so call it only once.
func (b Batch) Write() (err error) {
	if len(b.files) == 0 {
		return nil
	}
	root, err := b.openRoot()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	parent, err := b.openParent(root, true)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, parent.Close()) }()
	batchLeaf := b.leaf()
	if err := parent.Mkdir(batchLeaf, 0o700); err != nil {
		return fmt.Errorf("create upload directory %q: %w", batchLeaf, err)
	}
	batchHandle, err := openRealDirectory(parent, batchLeaf)
	defer func() {
		if err != nil {
			err = errors.Join(err, rollbackUpload(parent, &batchHandle, batchLeaf))
			return
		}
		err = batchHandle.Close()
	}()
	if err != nil {
		return err
	}
	for _, file := range b.files {
		if writeErr := writeNewFile(batchHandle, file); writeErr != nil {
			return fmt.Errorf("write upload %q: %w", file.Leaf, writeErr)
		}
	}
	if err := verifyUploadRoot(b.root, b.rootInfo); err != nil {
		return err
	}
	dir := b.Dir()
	if err := repopaths.EnsureExcludedIfInside(dir); err != nil {
		slog.Warn("The Worker could not add the .leapmux directories to the Git exclude file.", "dir", dir, "error", err)
	}
	runBeforeUploadReturnHook(b.root)
	// Waiting for the Git lock can leave time for a checkout move.
	if err := verifyUploadRoot(b.root, b.rootInfo); err != nil {
		return err
	}
	// Every copy of b shares files, so this releases the contents for each copy.
	for i := range b.files {
		b.files[i].Data = nil
	}
	return nil
}

// Remove deletes the planned batch directory under the verified workspace root.
// It returns nil for a zero-value Batch or an already-absent batch directory,
// and refuses to delete if the root identity changed or any path segment is not
// a real directory.
func (b Batch) Remove() (err error) {
	if len(b.segments) == 0 {
		return nil
	}
	root, err := b.openRoot()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	parent, err := b.openParent(root, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, parent.Close()) }()
	err = requireRealDirectory(parent, b.leaf())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return parent.RemoveAll(b.leaf())
}

func (b Batch) leaf() string { return b.segments[len(b.segments)-1] }

// openRoot opens the workspace root, and refuses a directory that replaced the
// one that PlanBatch saw.
func (b Batch) openRoot() (*os.Root, error) {
	root, err := os.OpenRoot(b.root)
	if err != nil {
		return nil, err
	}
	current, err := root.Stat(".")
	if err == nil && !os.SameFile(b.rootInfo, current) {
		err = fmt.Errorf("upload root identity changed for %q", b.root)
	}
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return root, nil
}

// openParent opens the directory that holds the batch directory. When create is
// true, it makes each directory that is absent. It refuses a path segment that
// is not a real directory.
func (b Batch) openParent(root *os.Root, create bool) (*os.Root, error) {
	parent := root
	for _, segment := range b.segments[:len(b.segments)-1] {
		var err error
		if create {
			err = parent.Mkdir(segment, 0o700)
		}
		var child *os.Root
		if err == nil || errors.Is(err, os.ErrExist) {
			child, err = openRealDirectory(parent, segment)
		}
		if parent != root {
			err = errors.Join(err, parent.Close())
		}
		if err != nil {
			return nil, fmt.Errorf("open upload directory %q: %w", segment, err)
		}
		parent = child
	}
	return parent, nil
}

func openRealDirectory(parent *os.Root, leaf string) (*os.Root, error) {
	if err := requireRealDirectory(parent, leaf); err != nil {
		return nil, err
	}
	return parent.OpenRoot(leaf)
}

// requireRealDirectory refuses a leaf that is a symbolic link or not a
// directory, because os.Root follows a link that stays inside the root.
func requireRealDirectory(parent *os.Root, leaf string) error {
	info, err := parent.Lstat(leaf)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("upload directory %q must be a directory without a symbolic link", leaf)
	}
	return nil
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
		segments: []string{filepath.Base(base), repopaths.CategoryUploads, id.Short()},
		// Write clears the contents, and it must not change the slice of the caller.
		files: slices.Clone(files),
	}, nil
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

// AppendPathList returns content followed by a list of paths for an agent to
// read: the heading one for one path, or many for several, and then one line
// for each path. It returns content unchanged when paths is empty. It drops
// content of white space alone, and otherwise keeps content byte for byte before
// the list, so a slash command at the start stays at the start.
func AppendPathList(content, one, many string, paths []string) string {
	if len(paths) == 0 {
		return content
	}
	var b strings.Builder
	if strings.TrimSpace(content) != "" {
		b.WriteString(content)
		b.WriteString("\n\n")
	}
	if len(paths) == 1 {
		b.WriteString(one)
	} else {
		b.WriteString(many)
	}
	for _, path := range paths {
		b.WriteString("\n- ")
		b.WriteString(path)
	}
	return b.String()
}
