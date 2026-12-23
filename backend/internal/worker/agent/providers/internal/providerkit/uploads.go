package providerkit

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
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

// UploadFile describes one file to save inside an UploadBatch.
type UploadFile struct {
	Leaf string
	Data []byte
}

// UploadBatch chooses paths under .leapmux/uploads before native input
// preparation and owns no open handles until Write runs.
type UploadBatch struct {
	root     string
	rootInfo os.FileInfo
	dir      string
	files    []UploadFile
}

// Dir returns the planned batch directory path.
func (b UploadBatch) Dir() string { return b.dir }

// Paths returns the planned destination path for each file in order.
func (b UploadBatch) Paths() []string {
	paths := make([]string, len(b.files))
	for i, file := range b.files {
		paths[i] = filepath.Join(b.dir, file.Leaf)
	}
	return paths
}

// Write creates the planned batch directory and files under the verified
// workspace root, rolling back the batch directory on any failure.
func (b UploadBatch) Write() error { return b.writeUploadFiles() }

func validUploadSegment(segment string) bool {
	return segment != "" && segment != "." && filepath.IsLocal(segment) && filepath.Base(segment) == segment
}

// PlanUploadBatch plans a private upload batch under
// <repopaths.Dir(workingDir)>/uploads/<category>/<batchName>.
// When category is empty, the batch directory sits directly under uploads.
// When batchName is empty, a unique random short ID is generated.
func PlanUploadBatch(workingDir, category, batchName string, files []UploadFile) (UploadBatch, error) {
	if !filepath.IsAbs(workingDir) {
		return UploadBatch{}, errors.New("uploads require an absolute working directory")
	}
	if category != "" && !validUploadSegment(category) {
		return UploadBatch{}, fmt.Errorf("invalid upload category %q", category)
	}
	if batchName == "" {
		batchName = id.Short()
	} else if !validUploadSegment(batchName) {
		return UploadBatch{}, fmt.Errorf("invalid upload batch name %q", batchName)
	}
	base, ok := repopaths.Dir(workingDir)
	if !ok {
		return UploadBatch{}, fmt.Errorf("the upload working directory %q is unavailable", workingDir)
	}
	root := filepath.Dir(base)
	handle, err := os.OpenRoot(root)
	if err != nil {
		return UploadBatch{}, err
	}
	// On Windows a pathname stat can defer the file ID lookup until after the checkout moves.
	info, err := handle.Stat(".")
	if err = errors.Join(err, handle.Close()); err != nil {
		return UploadBatch{}, err
	}
	return UploadBatch{
		root:     root,
		rootInfo: info,
		dir:      filepath.Join(base, repopaths.CategoryUploads, category, batchName),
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

func (batch UploadBatch) writeUploadFiles() (err error) {
	if len(batch.files) == 0 {
		return nil
	}
	relative, err := filepath.Rel(batch.root, batch.dir)
	if err != nil || !filepath.IsLocal(relative) || relative == "." {
		return fmt.Errorf("invalid upload directory %q under %q", batch.dir, batch.root)
	}
	root, err := os.OpenRoot(batch.root)
	if err != nil {
		return err
	}
	var handles []*os.Root
	defer func() {
		for i := len(handles) - 1; i >= 0; i-- {
			if handles[i] != nil {
				err = errors.Join(err, handles[i].Close())
			}
		}
		err = errors.Join(err, root.Close())
	}()
	current, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(batch.rootInfo, current) {
		return fmt.Errorf("upload root identity changed for %q", batch.root)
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
	for _, file := range batch.files {
		if writeErr := writeNewFile(*batchHandle, file); writeErr != nil {
			return fmt.Errorf("write upload %q: %w", file.Leaf, writeErr)
		}
	}
	if err := verifyUploadRoot(batch.root, batch.rootInfo); err != nil {
		return err
	}
	if err := repopaths.EnsureExcludedIfInside(batch.dir); err != nil {
		slog.Warn("The Worker could not add the .leapmux directories to the Git exclude file.", "dir", batch.dir, "error", err)
	}
	runBeforeUploadReturnHook(batch.root)
	// Waiting for the Git lock can leave time for a checkout move.
	return verifyUploadRoot(batch.root, batch.rootInfo)
}

func writeNewFile(dir *os.Root, file UploadFile) error {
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
