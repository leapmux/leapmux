package control

import "time"

// A test expects a live socket to answer, also on a loaded machine. A dead
// socket refuses at once, so this limit makes no test slower.
func init() { localHubProbeTimeout = 30 * time.Second }

// SetPinsForTest injects a test PinStore into c without exposing the pins field
// on the production API.
func SetPinsForTest(c *HubClient, pins *PinStore) {
	c.pins = pins
}
