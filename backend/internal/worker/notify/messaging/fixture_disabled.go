//go:build !setup_e2e

package messaging

func applyFixtureTransport(t transport) transport { return t }
