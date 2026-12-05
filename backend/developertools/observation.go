package developertools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/internal/skills"
)

const maxSetupText = 1 << 20

var errSetupTextTooLarge = fmt.Errorf("the file exceeds the %d-byte setup preview limit", maxSetupText)

type fileIdentity struct {
	object string
	links  uint64
}

func inspectIdentity(file *os.File) (fileIdentity, error) {
	identity, err := setupfs.InspectIdentity(file)
	return fileIdentity{object: identity.Object, links: identity.Links}, err
}

type observedFile struct {
	link       string
	access     string
	protection string
	ancestor   string
	missing    string
	identity   fileIdentity
	digest     string
	content    []byte
	mode       os.FileMode
}

// inspectedParent holds the nearest existing directory. remaining starts with
// the first missing component, or just the leaf when its parent exists.
type inspectedParent struct {
	dir       *os.File
	ancestry  string
	objectID  string
	remaining []string
}

func inspectParent(path string) (*inspectedParent, error) {
	return inspectParentChecked(path, nil, nil)
}

// Check the saved skill root within the same no-follow traversal that opens
// the file's parent. A separate root check cannot bind that observation.
func inspectParentChecked(path string, pin *skills.PinnedRoot, check func(*os.File) error) (*inspectedParent, error) {
	pinDepth := 0
	if pin != nil {
		child, err := filepath.Rel(pin.Path, path)
		if err != nil || !filepath.IsLocal(child) || child == "." {
			return nil, ErrReviewChanged
		}
		pinDepth = len(strings.Split(child, string(filepath.Separator)))
	}
	var ancestry, objectID string
	parent, err := walkSetupParent(path, func(dir *os.File, remaining int) error {
		if check != nil {
			if err := check(dir); err != nil {
				return err
			}
		}
		id, err := inspectIdentity(dir)
		if err != nil {
			return err
		}
		if remaining == pinDepth {
			if pin.DirectoryID != id.object || pin.ParentID != ancestry || pin.Volume != filesystemVolume(id.object) {
				return ErrReviewChanged
			}
			if err := checkSkillDirectory(dir); err != nil {
				return errors.Join(ErrReviewChanged, err)
			}
			pinDepth = 0
		}
		objectID = id.object
		ancestry = digestParts(ancestry, objectID)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if pinDepth != 0 {
		parent.close()
		return nil, ErrReviewChanged
	}
	parent.ancestry, parent.objectID = ancestry, objectID
	return parent, nil
}

// walkSetupParent opens each path component without following links. The
// caller supplies the evidence to collect from the opened directories.
func walkSetupParent(path string, inspect func(*os.File, int) error) (*inspectedParent, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("setup requires a clean absolute path")
	}
	volume := filepath.VolumeName(path)
	root := volume + string(filepath.Separator)
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return nil, errors.New("setup requires a file below the volume root")
	}
	parts := strings.Split(rel, string(filepath.Separator))
	dir, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	for len(parts) > 0 {
		if err := inspect(dir, len(parts)); err != nil {
			_ = dir.Close()
			return nil, err
		}
		if len(parts) == 1 {
			break
		}
		next, err := setupfs.OpenEntry(dir, parts[0], true)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
		parts = parts[1:]
	}
	return &inspectedParent{dir: dir, remaining: parts}, nil
}

func (p *inspectedParent) close() { _ = p.dir.Close() }

func (f observedFile) revision() string {
	return digestParts("observed-file-v1", f.ancestor, f.missing, f.identity.object, strconv.FormatUint(f.identity.links, 10), f.mode.String(), f.digest, f.access)
}

// Windows adds a link to the source when a manual system hardlink is
// installed. Every spelling shares its contents, access metadata and file ID.
func (f observedFile) commandSourceRevision() string {
	if runtime.GOOS == "windows" {
		f.identity.links = 0
	}
	return f.revision()
}

func observeRegular(ctx context.Context, path string, keepBytes bool) (observedFile, error) {
	return observeRegularWithSkillPin(ctx, path, keepBytes, nil)
}

func observeRegularWithSkillPin(ctx context.Context, path string, keepBytes bool, pin *skills.PinnedRoot) (observedFile, error) {
	parent, err := inspectParentChecked(path, pin, nil)
	if err != nil {
		return observedFile{}, err
	}
	defer parent.close()
	observation, err := readEntry(ctx, parent, keepBytes)
	if err != nil {
		return observedFile{}, err
	}
	current, err := inspectParentChecked(path, pin, nil)
	if err != nil {
		return observedFile{}, err
	}
	defer current.close()
	if current.ancestry != parent.ancestry || len(parent.remaining) != len(current.remaining) {
		return observedFile{}, ErrReviewChanged
	}
	if len(current.remaining) == 1 {
		file, err := setupfs.OpenEntry(current.dir, current.remaining[0], false)
		if errors.Is(err, os.ErrNotExist) && observation.missing != "" {
			return observation, nil
		}
		if err != nil {
			return observedFile{}, err
		}
		defer func() { _ = file.Close() }()
		id, err := inspectIdentity(file)
		if err != nil {
			return observedFile{}, err
		}
		if id != observation.identity {
			return observedFile{}, ErrReviewChanged
		}
	}
	return observation, nil
}

func readEntry(ctx context.Context, parent *inspectedParent, keepBytes bool) (observedFile, error) {
	out := observedFile{ancestor: parent.ancestry}
	if err := ctx.Err(); err != nil {
		return observedFile{}, err
	}
	if len(parent.remaining) > 1 {
		out.missing = filepath.Join(parent.remaining...)
		return out, nil
	}
	name := parent.remaining[0]
	file, err := setupfs.OpenEntry(parent.dir, name, false)
	if errors.Is(err, os.ErrNotExist) {
		out.missing = name
		return out, nil
	}
	if err != nil {
		return observedFile{}, err
	}
	defer func() { _ = file.Close() }()
	return readEntryFile(ctx, file, out, keepBytes)
}

func readEntryFile(ctx context.Context, file *os.File, out observedFile, keepBytes bool) (observedFile, error) {
	before, err := file.Stat()
	if err != nil {
		return observedFile{}, err
	}
	if !before.Mode().IsRegular() {
		return observedFile{}, errors.New("the setup destination is not a regular file")
	}
	out.identity, err = inspectIdentity(file)
	if err != nil {
		return observedFile{}, err
	}
	metadata, err := readMetadata(file)
	if err != nil {
		return observedFile{}, err
	}
	out.access, err = metadataFingerprint(metadata)
	if err != nil {
		return observedFile{}, err
	}
	if runtime.GOOS == "windows" {
		out.protection, err = fileAccessFingerprint(metadata)
		if err != nil {
			return observedFile{}, err
		}
	}
	out.mode = before.Mode()
	hash := sha256.New()
	if keepBytes {
		out.content, err = readSetupText(file, before.Size())
		if err != nil {
			return observedFile{}, err
		}
		_, _ = hash.Write(out.content)
	} else {
		buf := make([]byte, 64<<10)
		for {
			if err := ctx.Err(); err != nil {
				return observedFile{}, err
			}
			n, err := file.Read(buf)
			_, _ = hash.Write(buf[:n])
			if err == io.EOF {
				break
			}
			if err != nil {
				return observedFile{}, err
			}
		}
	}
	after, err := file.Stat()
	if err != nil {
		return observedFile{}, err
	}
	if before.Size() != after.Size() || before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		return observedFile{}, ErrReviewChanged
	}
	out.digest = hex.EncodeToString(hash.Sum(nil))
	return out, nil
}

func readSetupText(file *os.File, size int64) ([]byte, error) {
	if size > maxSetupText {
		return nil, errSetupTextTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, maxSetupText+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSetupText {
		return nil, errSetupTextTooLarge
	}
	return data, nil
}

func childDirectoryIdentity(parent *os.File, name string) (string, error) {
	return childDirectoryIdentityChecked(parent, name, nil)
}

func childDirectoryIdentityChecked(parent *os.File, name string, check func(*os.File) error) (string, error) {
	child, err := setupfs.OpenEntry(parent, name, true)
	if err != nil {
		return "", err
	}
	defer func() { _ = child.Close() }()
	if check != nil {
		if err := check(child); err != nil {
			return "", err
		}
	}
	id, err := inspectIdentity(child)
	return id.object, err
}

func observedEntry(ctx context.Context, dir *os.File, name, ancestor string) (observedFile, error) {
	link, ok, err := readLinkAt(dir, name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return observedFile{}, err
	}
	if ok {
		link.ancestor = ancestor
		return link, nil
	}
	return readEntry(ctx, &inspectedParent{dir: dir, remaining: []string{name}, ancestry: ancestor}, false)
}
