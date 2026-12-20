//go:build !darwin && !linux

package hermes

import (
	"context"
	"net"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

func dialGatewayControl(context.Context, string) (net.Conn, controlPeer, error) {
	return nil, controlPeer{}, agent.ErrGatewayUnsupported
}
func readServiceBinding(context.Context, string, controlPeer) (serviceBinding, error) {
	return serviceBinding{}, agent.ErrGatewayUnsupported
}
func openGatewayTarget(controlPeer) (signalTarget, error) { return nil, agent.ErrGatewayUnsupported }
