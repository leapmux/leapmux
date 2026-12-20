//go:build !setup_e2e

package hermes

import (
	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func newGatewayOperator() agent.GatewayOperator {
	return gatewayOperator{clock: quartz.NewReal(), dial: dialGatewayControl, service: readServiceBinding, open: openGatewayTarget}
}

func viewerRegistration(reg agent.Registration) agent.Registration { return reg }
