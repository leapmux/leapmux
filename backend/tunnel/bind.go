package tunnel

import (
	"fmt"
	"net"
)

// RequireLoopbackBindAddr refuses a bind address for a tunnel listener that is
// not a loopback IP address.
//
// A tunnel forwards INTO a worker's network, and its listener authenticates
// nobody: it accepts every client that reaches it. A listener on "0.0.0.0"
// therefore turns the machine into an open gateway that any host on its network
// can use to reach the worker's private network. The rule keeps the listener
// reachable from its own machine only.
//
// The desktop sidecar applies the rule to every tunnel, and the CLI applies it
// to a tunnel that a process inside a LeapMux tab opens. For the CLI the rule
// protects against an accidental exposure. It is not a security boundary: a
// process that wants to expose the tunnel can open its own listener and pipe it
// into `leapmux tunnel connect`.
//
// The address must be an IP literal. A hostname such as "localhost" is refused,
// because its resolution can change after the check. The two messages differ so
// that a caller can state which rule refused the address.
func RequireLoopbackBindAddr(bindAddr string) error {
	ip := net.ParseIP(bindAddr)
	if ip == nil {
		return fmt.Errorf("bind address must be an IP address, got %q", bindAddr)
	}
	if !ip.IsLoopback() {
		return fmt.Errorf("bind address must be a loopback address (the tunnel listener is unauthenticated), got %q", bindAddr)
	}
	return nil
}
