//go:build linux

package terminal

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	pty "github.com/aymanbagabas/go-pty"
	"golang.org/x/sys/unix"
)

// TestNewPTYMatchesSlaveUnderGCStackShrink guards against the creack/pty v1.1.24
// ioctl pointer bug (creack/pty#215): computing uintptr(unsafe.Pointer(&n))
// outside syscall.Syscall lets a GC stack shrink move n before TIOCGPTN runs,
// leaving n == 0 so Open opens /dev/pts/0 (another session's slave) and
// TIOCSCTTY fails with EPERM.
func TestNewPTYMatchesSlaveUnderGCStackShrink(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping GC stack-shrink stress in short mode")
	}
	t.Parallel()

	// Hold one PTY open so subsequent allocations receive a non-zero index;
	// a lost TIOCGPTN write then opens /dev/pts/0 instead of passing by chance.
	holder, err := pty.New()
	if err != nil {
		t.Fatalf("open holder pty: %v", err)
	}
	t.Cleanup(func() { _ = holder.Close() })

	var stop atomic.Bool
	var gcs sync.WaitGroup
	gcs.Add(1)
	go func() {
		defer gcs.Done()
		for !stop.Load() {
			runtime.GC()
		}
	}()

	var (
		mu       sync.Mutex
		failures []string
	)
	deadline := time.Now().Add(2 * time.Second)
	var workers sync.WaitGroup
	for range 8 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for time.Now().Before(deadline) && !stop.Load() {
				// Grow and unwind the stack so this goroutine is a shrink
				// candidate while pty.New runs TIOCGPTN.
				growStackForPTYTest(2000)
				if msg := checkPTYSlaveMatchesMaster(); msg != "" {
					mu.Lock()
					failures = append(failures, msg)
					mu.Unlock()
					stop.Store(true)
				}
			}
		}()
	}
	workers.Wait()
	stop.Store(true)
	gcs.Wait()

	for _, msg := range failures {
		t.Error(msg)
	}
}

func checkPTYSlaveMatchesMaster() string {
	pair, err := pty.New()
	if err != nil {
		return "pty.New: " + err.Error()
	}
	defer func() { _ = pair.Close() }()

	unixPair, ok := pair.(pty.UnixPty)
	if !ok {
		return "pty.New did not return UnixPty"
	}
	masterIdx, err := linuxPTYIndex(unixPair.Master())
	if err != nil {
		return "TIOCGPTN: " + err.Error()
	}
	info, err := unixPair.Slave().Stat()
	if err != nil {
		return "stat slave: " + err.Error()
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "stat slave did not yield *syscall.Stat_t"
	}
	slaveIdx := int(unix.Minor(st.Rdev))
	want := "/dev/pts/" + strconv.Itoa(masterIdx)
	if unixPair.Slave().Name() != want || slaveIdx != masterIdx {
		return fmt.Sprintf("master index %d, slave named %s, slave device /dev/pts/%d",
			masterIdx, unixPair.Slave().Name(), slaveIdx)
	}
	return ""
}

func linuxPTYIndex(master *os.File) (int, error) {
	conn, err := master.SyscallConn()
	if err != nil {
		return 0, err
	}
	var (
		idx   uint32
		errno syscall.Errno
	)
	if err := conn.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCGPTN, uintptr(unsafe.Pointer(&idx)))
	}); err != nil {
		return 0, err
	}
	if errno != 0 {
		return 0, errno
	}
	return int(idx), nil
}

//go:noinline
func growStackForPTYTest(depth int) byte {
	var pad [8]byte
	pad[depth&7] = byte(depth)
	if depth > 0 {
		pad[0] += growStackForPTYTest(depth - 1)
	}
	return pad[depth&7]
}
