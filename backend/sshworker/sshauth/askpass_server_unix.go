//go:build unix

package sshauth

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"

	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
)

var privateSockDirMu sync.Mutex

func listenAskpassEndpoint() (net.Listener, string, func(), error) {
	return listenPrivateUnixSocket("ap")
}

// listenPrivateUnixSocket creates a short, account-private 0700 directory and
// opens a 0600 Unix domain socket via locallisten.Listen (which enforces
// SO_PEERCRED / getpeereid same-UID verification on every Accept).
func listenPrivateUnixSocket(prefix string) (net.Listener, string, func(), error) {
	randBytes := make([]byte, 6)
	if _, err := rand.Read(randBytes); err != nil {
		return nil, "", nil, fmt.Errorf("generate socket suffix: %w", err)
	}
	fileName := fmt.Sprintf("%s-%s.sock", prefix, hex.EncodeToString(randBytes))
	subDir := fmt.Sprintf("lmx-s-%d", os.Getuid())

	dir := filepath.Join(accountpaths.RuntimeRoot(os.Getenv), "sshauth")
	sockPath := filepath.Join(dir, fileName)
	if len(sockPath) > locallisten.MaxUnixSocketPathBytes() {
		dir = filepath.Join("/tmp", subDir)
		sockPath = filepath.Join(dir, fileName)
	}
	privateSockDirMu.Lock()
	mkErr := atomicfile.MkdirAllPrivate(dir)
	privateSockDirMu.Unlock()
	if mkErr != nil {
		return nil, "", nil, fmt.Errorf("create private sshauth socket dir %s: %w", dir, mkErr)
	}

	endpoint := "unix:" + sockPath
	ln, err := locallisten.Listen(endpoint)
	if err != nil {
		return nil, "", nil, err
	}
	cleanup := func() {
		_ = os.Remove(sockPath)
	}
	return ln, endpoint, cleanup, nil
}
