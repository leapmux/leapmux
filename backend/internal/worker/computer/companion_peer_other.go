//go:build !darwin

package computer

import "net"

// peerProcessID returns 0, because the launched process is the companion itself on
// this system.
func peerProcessID(net.Conn) int { return 0 }
