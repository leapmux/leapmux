//go:build windows

package sshauth

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

var (
	modKernel32                     = windows.NewLazySystemDLL("kernel32.dll")
	procGetNamedPipeClientProcessId = modKernel32.NewProc("GetNamedPipeClientProcessId")
)

const windowsOwnerOnlyPipeSDDL = "D:P(A;;GA;;;OW)"

func listenAskpassEndpoint() (net.Listener, string, func(), error) {
	return listenPrivateWindowsPipe("leapmux-ap")
}

func listenPrivateWindowsPipe(prefix string) (net.Listener, string, func(), error) {
	randBytes := make([]byte, 8)
	if _, err := rand.Read(randBytes); err != nil {
		return nil, "", nil, fmt.Errorf("generate pipe suffix: %w", err)
	}
	pipeName := fmt.Sprintf("%s-%s", prefix, hex.EncodeToString(randBytes))
	pipePath := `\\.\pipe\` + pipeName

	rawLn, err := winio.ListenPipe(pipePath, &winio.PipeConfig{
		SecurityDescriptor: windowsOwnerOnlyPipeSDDL,
		InputBufferSize:    65536,
		OutputBufferSize:   65536,
	})
	if err != nil {
		return nil, "", nil, fmt.Errorf("listen private named pipe %s: %w", pipePath, err)
	}
	return &sameUserPipeListener{Listener: rawLn}, "npipe:" + pipeName, func() {}, nil
}

type sameUserPipeListener struct {
	net.Listener
}

func (l *sameUserPipeListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if err := verifyWindowsPipeClientSameUser(conn); err != nil {
			_ = conn.Close()
			continue
		}
		return conn, nil
	}
}

func verifyWindowsPipeClientSameUser(conn net.Conn) error {
	fder, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return errors.New("named pipe connection does not expose native handle")
	}
	var clientPID uint32
	r1, _, callErr := procGetNamedPipeClientProcessId.Call(
		fder.Fd(),
		uintptr(unsafe.Pointer(&clientPID)),
	)
	if r1 == 0 {
		return fmt.Errorf("GetNamedPipeClientProcessId failed: %w", callErr)
	}
	hProc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, clientPID)
	if err != nil {
		return fmt.Errorf("open pipe client process %d: %w", clientPID, err)
	}
	defer func() { _ = windows.CloseHandle(hProc) }()

	var clientTok windows.Token
	if err := windows.OpenProcessToken(hProc, windows.TOKEN_QUERY, &clientTok); err != nil {
		return fmt.Errorf("open pipe client token: %w", err)
	}
	defer func() { _ = clientTok.Close() }()

	clientUser, err := clientTok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("read pipe client SID: %w", err)
	}
	selfUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("read current user SID: %w", err)
	}
	if !clientUser.User.Sid.Equals(selfUser.User.Sid) {
		return errors.New("named pipe client user SID does not match current user")
	}
	return nil
}
