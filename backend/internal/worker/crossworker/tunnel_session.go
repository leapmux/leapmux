package crossworker

import (
	"context"

	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/tunnel"
)

// TunnelSession is one dedicated E2EE channel to a sibling worker that carries
// the tunnel connections of one tunnel session of a tab.
//
// It never shares the pooled channel of CallInner. A large transfer on the
// pooled channel would delay the control RPCs of every tab to that sibling, and
// a session must end with its own command: closing its channel closes every
// connection of the session at the sibling, and nothing else.
type TunnelSession struct {
	ch *tunnel.Channel
}

// OpenTunnelSession opens a tunnel session to targetWorkerID as userID.
//
// The caller must Close the session. The channel has the lifetime of the
// Client, not of ctx, so a session that nobody closes stays open until the
// worker stops. ctx limits only the open.
func (c *Client) OpenTunnelSession(ctx context.Context, targetWorkerID string, userID userid.UserID) (*TunnelSession, error) {
	ch, err := c.dedicatedChannel(ctx, targetWorkerID, userID)
	if err != nil {
		return nil, err
	}
	return &TunnelSession{ch: ch}, nil
}

// Dial opens one tunnel connection from the sibling's network to
// targetAddr:targetPort. A refusal of the sibling unwraps to a
// *channelwire.RPCError with the sibling's code and message.
func (s *TunnelSession) Dial(ctx context.Context, targetAddr string, targetPort uint32) (*tunnel.Conn, error) {
	return s.DialWithOptions(ctx, targetAddr, targetPort, tunnel.DialOptions{})
}

// DialWithOptions is Dial with opts. A routed browser session dials with
// tunnel.DialOptions.BrowserEgress, so the sibling applies the browser egress
// policy and states the class of the address that it reached.
func (s *TunnelSession) DialWithOptions(ctx context.Context, targetAddr string, targetPort uint32, opts tunnel.DialOptions) (*tunnel.Conn, error) {
	return tunnel.DialTunnelContextWithOptions(ctx, s.ch, targetAddr, targetPort, opts)
}

// Done ends when the channel of the session closes: after Close, when the
// Client closes, and when the hub or the sibling closes the channel. It is the
// Done of the channel's own context, so it starts no goroutine.
func (s *TunnelSession) Done() <-chan struct{} {
	return s.ch.Context().Done()
}

// Close closes the channel of the session, which closes every connection of
// the session at the sibling. It is idempotent and safe from any goroutine.
func (s *TunnelSession) Close() {
	s.ch.Close()
}
