//go:build unix

package sshauth

import (
	"context"
	"net"
	"strings"
)

func listenAgentProxyEndpoint() (net.Listener, string, func(), error) {
	ln, endpoint, cleanup, err := listenPrivateUnixSocket("ag")
	if err != nil {
		return nil, "", nil, err
	}
	return ln, strings.TrimPrefix(endpoint, "unix:"), cleanup, nil
}

func dialUpstreamAgent(ctx context.Context, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", addr)
}

func defaultAgentPipeExists(string) bool {
	return false
}
