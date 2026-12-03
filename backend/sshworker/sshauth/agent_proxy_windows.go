//go:build windows

package sshauth

import (
	"context"
	"net"
	"strings"

	"github.com/leapmux/leapmux/locallisten"
)

func listenAgentProxyEndpoint() (net.Listener, string, func(), error) {
	ln, endpoint, cleanup, err := listenPrivateWindowsPipe("leapmux-ag")
	if err != nil {
		return nil, "", nil, err
	}
	pipePath := `\\.\pipe\` + strings.TrimPrefix(endpoint, "npipe:")
	return ln, pipePath, cleanup, nil
}

func dialUpstreamAgent(ctx context.Context, addr string) (net.Conn, error) {
	dial, err := locallisten.Dialer("npipe:" + addr)
	if err != nil {
		return nil, err
	}
	return dial(ctx)
}

func defaultAgentPipeExists(path string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), upstreamAgentDialTimeout)
	defer cancel()
	conn, err := dialUpstreamAgent(ctx, path)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
