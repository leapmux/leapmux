//go:build !darwin

package hermes

type controlPeer struct {
	pid int
	uid uint32
}
