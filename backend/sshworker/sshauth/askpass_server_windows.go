//go:build windows

package sshauth

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"

	"github.com/leapmux/leapmux/locallisten"
)

func listenAskpassEndpoint() (net.Listener, string, func(), error) {
	return listenPrivateWindowsPipe("leapmux-ap")
}

// listenPrivateWindowsPipe opens a private Windows named pipe via
// locallisten.Listen, which applies useronly.PipeSDDL() to restrict access to
// the current user's SID and caps Close() wait time.
func listenPrivateWindowsPipe(prefix string) (net.Listener, string, func(), error) {
	randBytes := make([]byte, 8)
	if _, err := rand.Read(randBytes); err != nil {
		return nil, "", nil, fmt.Errorf("generate pipe suffix: %w", err)
	}
	pipeName := fmt.Sprintf("%s-%s", prefix, hex.EncodeToString(randBytes))
	endpoint := "npipe:" + pipeName

	ln, err := locallisten.Listen(endpoint)
	if err != nil {
		return nil, "", nil, fmt.Errorf("listen private named pipe %s: %w", pipeName, err)
	}
	cleanup := func() {
		locallisten.CloseAccepted(ln)
	}
	return ln, endpoint, cleanup, nil
}
