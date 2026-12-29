package gitutil

import (
	"errors"
	"os"
	"runtime"
	"sync"

	"golang.org/x/sys/unix"
)

// After rmdir, F_GETPATH can still report the old path and st_nlink can
// stay nonzero. A replacement then passes both path checks. Use kqueue
// to observe deletion or revocation of the original open directory.
// Sharing one queue costs one extra descriptor across both review stores.
var directoryRemovals struct {
	sync.Mutex
	queue   int
	watches map[uint64]*directoryRemovalWatch
}

type directoryRemovalWatch struct {
	fd      uint64
	removed bool
}

// Signals can interrupt even a nonblocking kevent call. An interruption
// gives no information about whether the directory is still present.
func directoryEventCall(call func() (int, error)) (int, error) {
	for {
		n, err := call()
		if !errors.Is(err, unix.EINTR) {
			return n, err
		}
	}
}

func (w *directoryRemovalWatch) start(dir *os.File) error {
	q := &directoryRemovals
	q.Lock()
	defer q.Unlock()
	if len(q.watches) == 0 {
		fd, err := directoryEventCall(unix.Kqueue)
		if err != nil {
			return err
		}
		unix.CloseOnExec(fd)
		q.queue = fd
		q.watches = make(map[uint64]*directoryRemovalWatch)
	}
	var change unix.Kevent_t
	unix.SetKevent(&change, int(dir.Fd()), unix.EVFILT_VNODE, unix.EV_ADD|unix.EV_ONESHOT)
	change.Fflags = unix.NOTE_DELETE | unix.NOTE_REVOKE
	_, err := directoryEventCall(func() (int, error) {
		return unix.Kevent(q.queue, []unix.Kevent_t{change}, nil, nil)
	})
	runtime.KeepAlive(dir)
	if err != nil {
		if len(q.watches) == 0 {
			return errors.Join(err, unix.Close(q.queue))
		}
		return err
	}
	w.fd = change.Ident
	q.watches[w.fd] = w
	return nil
}

func (w *directoryRemovalWatch) verify() error {
	q := &directoryRemovals
	q.Lock()
	defer q.Unlock()
	if q.watches[w.fd] != w {
		return os.ErrClosed
	}
	// Reading consumes each event. Remember every affected handle even
	// when the caller is checking a different directory.
	var events [16]unix.Kevent_t
	for !w.removed {
		n, err := directoryEventCall(func() (int, error) {
			return unix.Kevent(q.queue, nil, events[:], &unix.Timespec{})
		})
		if err != nil {
			return err
		}
		for _, event := range events[:n] {
			if watch := q.watches[event.Ident]; watch != nil {
				watch.removed = true
			}
		}
		if n < len(events) {
			break
		}
	}
	if w.removed {
		return errors.New("the open directory was removed or revoked")
	}
	return nil
}

// Closing the watched file drops its kernel registration before the
// descriptor can be reused. A closed handle cannot remove a later watch.
func (w *directoryRemovalWatch) close() error {
	q := &directoryRemovals
	q.Lock()
	defer q.Unlock()
	if q.watches[w.fd] != w {
		return os.ErrClosed
	}
	delete(q.watches, w.fd)
	if len(q.watches) == 0 {
		return unix.Close(q.queue)
	}
	return nil
}
