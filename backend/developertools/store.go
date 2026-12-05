package developertools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/util/useronly"
	"google.golang.org/protobuf/proto"
)

func (h *Host) destination(ctx context.Context) (Account, Principal, error) {
	a, err := h.config.Account(ctx)
	if err != nil {
		return a, Principal{}, err
	}
	if !checkAccount(a) {
		return a, Principal{}, errors.New("setup cannot establish the OS account and installation")
	}
	if h.principal == nil {
		if h.config.WorkerID != "" {
			return a, Principal{}, errors.New("worker setup requires an authenticated owner")
		}
		return a, Principal{Kind: "local", AuthorityID: a.InstallationID, UserID: a.ID, CanReadFiles: true}, nil
	}
	p := *h.principal
	if p.UserID == "" || p.AuthorityID == "" || p.WorkerID != h.config.WorkerID {
		return a, p, errors.New("the setup authority does not match this destination")
	}
	switch p.Kind {
	case "desktop":
		if p.DesktopSession == "" {
			return a, p, errors.New("sign in to Desktop to configure developer tools")
		}
	case "worker":
		if p.WorkerID == "" || p.DesktopSession != "" {
			return a, p, errors.New("invalid Worker setup authority")
		}
	default:
		return a, p, errors.New("unknown setup authority")
	}
	if p.WorkerID != "" && p.UserID != p.PolicyOwnerID {
		return a, p, errors.New("worker setup requires the registered owner")
	}
	return a, p, nil
}

// privateParent opens the state directory through directory handles. It
// creates missing directories only on an explicit mutation.
func privateParent(path string, create bool) (*reviewedDirectory, error) {
	return preparePrivateParent(path, create, nil)
}
func preparePrivateParent(path string, create bool, record func(*leapmuxv1.SetupCreatedDirectory)) (*reviewedDirectory, error) {
	p, err := inspectParent(path)
	if err != nil {
		return nil, err
	}
	if len(p.remaining) > 1 {
		p.close()
		if !create {
			return nil, os.ErrNotExist
		}
		dir, ancestry := p.dir.Name(), p.ancestry
		for _, name := range p.remaining[:len(p.remaining)-1] {
			child := filepath.Join(dir, name)
			dst, err := openReviewedDirectory(child, ancestry)
			if err != nil {
				return nil, err
			}
			id, err := dst.createChild(true, nil)
			created := err == nil
			if errors.Is(err, os.ErrExist) && !errors.Is(err, ErrReviewChanged) {
				// A concurrent setup process may be creating the same store.
				id, err = openPrivateChildIdentity(dst, name)
			}
			dst.parent.close()
			if err != nil {
				return nil, err
			}
			if created && record != nil {
				record(&leapmuxv1.SetupCreatedDirectory{Path: child, ParentIdentity: ancestry, ObjectId: id})
			}
			dir, ancestry = child, digestParts(ancestry, id)
		}
		dst, err := openReviewedDirectory(path, ancestry)
		if err != nil {
			return nil, err
		}
		p = dst.parent
	}
	if err := useronly.VerifyOpen(p.dir); err != nil {
		p.close()
		return nil, err
	}
	return &reviewedDirectory{path: path, parent: p}, nil
}

func openPrivateChildIdentity(dst *reviewedDirectory, name string) (string, error) {
	child, err := setupfs.OpenEntry(dst.parent.dir, name, true)
	if err != nil {
		return "", err
	}
	defer func() { _ = child.Close() }()
	if err := useronly.VerifyOpen(child); err != nil {
		return "", err
	}
	id, err := inspectIdentity(child)
	return id.object, errors.Join(err, dst.check())
}

func readPrivateBytes(path string) ([]byte, error) {
	dst, err := privateParent(path, false)
	if err != nil {
		return nil, err
	}
	defer dst.parent.close()
	file, err := setupfs.OpenEntry(dst.parent.dir, filepath.Base(path), false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	if err := useronly.VerifyOpen(file); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(file, contracts.MaxMessageSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > contracts.MaxMessageSize {
		return nil, errors.New("the saved setup record exceeds the size limit")
	}
	if len(data) == 0 {
		return nil, errors.New("the saved setup record is empty")
	}
	if err := dst.check(); err != nil {
		return nil, err
	}
	return data, nil
}

func readPrivateRecord(path string, msg proto.Message) error {
	data, err := readPrivateBytes(path)
	if err != nil {
		return err
	}
	if err := proto.Unmarshal(data, msg); err != nil {
		return fmt.Errorf("decode saved setup record: %w", err)
	}
	return nil
}

func savePrivateRecord(path string, msg proto.Message, exclusive bool) error {
	data, err := (proto.MarshalOptions{Deterministic: true}).Marshal(msg)
	if err != nil {
		return err
	}
	return savePrivateBytes(path, data, exclusive)
}

func savePrivateBytes(path string, data []byte, exclusive bool) error {
	return savePrivateBytesTrackingParents(path, data, exclusive, nil)
}

func savePrivateBytesTrackingParents(path string, data []byte, exclusive bool, record func(*leapmuxv1.SetupCreatedDirectory)) error {
	if len(data) > contracts.MaxMessageSize {
		return errors.New("the setup record exceeds the size limit")
	}
	dst, err := preparePrivateParent(path, true, record)
	if err != nil {
		return err
	}
	defer dst.parent.close()
	temp := ".record-" + uuid.NewString()
	return dst.write(func(dir *os.File, name string) error {
		f, err := createRegularEntry(dir, temp, 0o600)
		if err != nil {
			return err
		}
		_, writeErr := f.Write(data)
		err = errors.Join(writeErr, f.Sync(), f.Close())
		if err == nil {
			if exclusive {
				err = publishExclusive(dir, temp, dir, name)
			} else {
				err = captureEntry(dir, temp, dir, name, "")
			}
		}
		if err != nil {
			return errors.Join(err, removePrivateEntry(dir, temp))
		}
		return syncDirectoryHandle(dir)
	})
}

func withAccountLock(ctx context.Context, a Account, fn func() error) error {
	return withTrackedAccountLock(ctx, a, nil, fn)
}
func withTrackedAccountLock(ctx context.Context, a Account, record func(*leapmuxv1.SetupCreatedDirectory), fn func() error) error {
	return lockAccount(ctx, a, record, true, filelock.Lock, fn)
}

func withExistingAccountLock(ctx context.Context, a Account, fn func() error) error {
	return lockAccount(ctx, a, nil, false, filelock.Lock, fn)
}

var errAccountStateMissing = errors.New("the setup state directory is missing")

var errAccountLockBusy = errors.New("the setup account lock is held")

func tryExistingAccountLock(ctx context.Context, a Account, fn func() error) error {
	return lockAccount(ctx, a, nil, false, tryAccountLock, fn)
}

func tryAccountLock(ctx context.Context, file *os.File) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ok, err := filelock.TryLock(file)
	if err != nil {
		return err
	}
	if !ok {
		return errAccountLockBusy
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, filelock.Unlock(file))
	}
	return nil
}

func lockAccount(ctx context.Context, a Account, record func(*leapmuxv1.SetupCreatedDirectory), create bool, acquire func(context.Context, *os.File) error, fn func() error) error {
	path := filepath.Join(a.stateRoot(), "account.lock")
	dst, err := preparePrivateParent(path, create, record)
	if !create && errors.Is(err, os.ErrNotExist) {
		return errors.Join(errAccountStateMissing, err)
	}
	if err != nil {
		return err
	}
	defer dst.parent.close()
	f, err := setupfs.OpenEntry(dst.parent.dir, "account.lock", false)
	if create && errors.Is(err, os.ErrNotExist) {
		err = dst.write(func(dir *os.File, name string) error {
			lock, err := createRegularEntry(dir, name, 0o600)
			if errors.Is(err, os.ErrExist) {
				return nil
			}
			if err != nil {
				return err
			}
			return errors.Join(lock.Sync(), lock.Close(), syncDirectoryHandle(dir))
		})
		if err == nil {
			f, err = setupfs.OpenEntry(dst.parent.dir, "account.lock", false)
		}
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := useronly.VerifyOpen(f); err != nil {
		return err
	}
	if err := acquire(ctx, f); err != nil {
		return err
	}
	defer func() { _ = filelock.Unlock(f) }()
	if err := dst.check(); err != nil {
		return err
	}
	active, err := setupfs.OpenEntry(dst.parent.dir, "account.lock", false)
	if err != nil {
		return err
	}
	defer func() { _ = active.Close() }()
	id, err := inspectIdentity(f)
	if err != nil {
		return err
	}
	current, err := inspectIdentity(active)
	if err != nil {
		return err
	}
	if id != current || id.links != 1 {
		return ErrReviewChanged
	}
	return errors.Join(fn(), dst.check())
}
