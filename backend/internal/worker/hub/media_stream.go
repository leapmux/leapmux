package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/coder/websocket"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const (
	hubMediaReconnectTimeTag  = "hub-media-reconnect-time"
	hubMediaReconnectTimerTag = "hub-media-reconnect"
	hubMediaSilenceTimerTag   = "hub-media-silence"
)

// hubMediaStream is the stream seam for /ws/worker-media, enabling
// deterministic tests of media-only disconnects and reconnects.
type hubMediaStream interface {
	hubStream
	SendHello(context.Context, *leapmuxv1.WorkerMediaHello) error
}

// WorkerMediaStream carries media-class E2EE channel frames over
// /ws/worker-media.
type WorkerMediaStream struct {
	*WorkerStream
}

var _ hubMediaStream = (*WorkerMediaStream)(nil)

// DialWorkerMediaStream opens the worker's dedicated media WebSocket stream.
func DialWorkerMediaStream(ctx context.Context, httpClient *http.Client, baseURL, authToken string) (*WorkerMediaStream, error) {
	stream, err := dialHubStream(ctx, httpClient, channelwire.WorkerMediaStreamURL(baseURL), channelwire.WSSubprotocolWorkerMediaStream, authToken, workerStreamHandshakeTimeout)
	if err != nil {
		return nil, err
	}
	return &WorkerMediaStream{WorkerStream: stream}, nil
}

// SendHello writes the first message of a media stream.
func (s *WorkerMediaStream) SendHello(ctx context.Context, msg *leapmuxv1.WorkerMediaHello) error {
	return channelwire.WriteProtoFrame(ctx, s.conn, msg)
}

func (c *Client) currentMediaWriter() *sendq.Writer[*leapmuxv1.ConnectRequest] {
	c.mediaMu.Lock()
	w := c.mediaWriter
	c.mediaMu.Unlock()
	return w
}

func (c *Client) cancelMediaConn(cause error) {
	c.mediaMu.Lock()
	cancel := c.mediaConnCancel
	c.mediaMu.Unlock()
	if cancel != nil {
		cancel(cause)
	}
}

// SendMedia enqueues a CHANNEL_CLASS_MEDIA frame onto the isolated media
// stream writer. It never contends with the control stream writer.
func (c *Client) SendMedia(msg *leapmuxv1.ConnectRequest) error {
	w := c.currentMediaWriter()
	if w == nil {
		return channel.ErrTransportGone
	}
	if err := w.EnqueueWait(context.Background(), msg); err != nil {
		if errors.Is(err, sendq.ErrClosed) {
			return fmt.Errorf("%w: %w", channel.ErrTransportGone, err)
		}
		return err
	}
	return nil
}

// TrySendMediaOrReset enqueues a must-deliver media close frame onto the
// isolated media stream's control reserve.
func (c *Client) TrySendMediaOrReset(msg *leapmuxv1.ConnectRequest) bool {
	return c.trySendControlOn(hubMediaStreamLabel, c.currentMediaWriter(), c.cancelMediaConn, msg) == controlQueued
}

// MediaConnected reports whether /ws/worker-media is currently open.
func (c *Client) MediaConnected() bool {
	w := c.currentMediaWriter()
	return w != nil && !w.IsClosed()
}

// runMediaStreamLoop keeps a media stream open until ctx ends, which is when the
// control connection ends. workerStopping reports whether the whole Worker stops.
func (c *Client) runMediaStreamLoop(ctx context.Context, workerStopping func() bool, authToken string, workerConnID uint64) {
	bo := newDefaultBackoff()
	for ctx.Err() == nil {
		start := c.clock.Now(hubMediaReconnectTimeTag)
		err := c.connectMediaOnce(ctx, workerStopping, authToken, workerConnID)
		if ctx.Err() != nil {
			return
		}
		if isPermanentMediaClose(err) {
			slog.Debug("stopping worker media stream loop after non-retryable close",
				"worker_conn_id", workerConnID, "error", err)
			return
		}
		if c.clock.Now(hubMediaReconnectTimeTag).Sub(start) >= resetThreshold {
			bo.Reset()
		}
		interval := bo.Next()
		slog.Warn("worker media stream disconnected, reconnecting independently...",
			"worker_conn_id", workerConnID, "backoff", interval, "error", err)
		ok, _ := waitOrWake(ctx, c.clock, interval, hubMediaReconnectTimerTag, nil)
		if !ok {
			return
		}
	}
}

// isPermanentMediaClose reports whether err carries a PolicyViolation close
// reason for which reconnecting /ws/worker-media cannot recover (control
// connection replaced, worker deleted, or pinned keys rejected).
func isPermanentMediaClose(err error) bool {
	var closed websocket.CloseError
	if !errors.As(err, &closed) || closed.Code != websocket.StatusPolicyViolation {
		return false
	}
	switch closed.Reason {
	case channelwire.WorkerCloseReasonMediaConnMismatch,
		channelwire.WorkerCloseReasonDeleted,
		channelwire.WorkerCloseReasonKeysDiffer:
		return true
	default:
		return false
	}
}

func (c *Client) connectMediaOnce(ctx context.Context, workerStopping func() bool, authToken string, workerConnID uint64) error {
	mediaCtx, cancelCause := context.WithCancelCause(ctx)
	defer cancelCause(nil)

	stream, err := c.dialMediaStream(mediaCtx, authToken)
	if err != nil {
		return err
	}
	defer func() { _ = stream.CloseNow() }()

	if c.enrolledHubAuthority != "" {
		verified, ok := stream.(*WorkerMediaStream)
		if !ok || verified.hubAuthority != c.enrolledHubAuthority {
			return errors.New("the authenticated media stream did not identify the enrolled Hub")
		}
	}

	// Only a stop of the Worker uses the close handshake. ctx also ends when the
	// control connection is lost. The Hub can then be unreachable, and Connect
	// waits for this loop, so a handshake would delay the reconnect.
	stop := context.AfterFunc(mediaCtx, func() {
		if workerStopping() {
			_ = stream.Close()
		} else {
			_ = stream.CloseNow()
		}
	})
	defer stop()

	if err := stream.SendHello(context.Background(), &leapmuxv1.WorkerMediaHello{
		WorkerConnId: workerConnID,
	}); err != nil {
		for {
			if _, readErr := stream.Receive(context.Background()); readErr != nil {
				return fmt.Errorf("media hello: %w", receiveEndError(readErr, ctx, mediaCtx))
			}
		}
	}

	silenceTimer := c.clock.NewTimer(hubSilenceTimeout, hubMediaSilenceTimerTag)
	go watchHubSilence(mediaCtx, silenceTimer, hubMediaSilenceTimerTag, stream.PingReceived(), cancelCause)

	writer := c.newStreamWriter(mediaCtx, stream, hubMediaStreamLabel, cancelCause)

	// Clear any stale media sessions before marking the replacement media
	// stream active so no old media channel can survive across sockets.
	if c.channelMgr != nil {
		c.channelMgr.CloseByClass(leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA)
	}
	c.mediaMu.Lock()
	c.mediaWriter = writer
	c.mediaConnCancel = cancelCause
	c.mediaMu.Unlock()
	if c.channelMgr != nil {
		c.channelMgr.SetMediaConnected(true)
	}

	defer func() {
		if c.channelMgr != nil {
			c.channelMgr.SetMediaConnected(false)
		}
		c.mediaMu.Lock()
		if c.mediaWriter == writer {
			c.mediaWriter = nil
			c.mediaConnCancel = nil
		}
		c.mediaMu.Unlock()
		writer.Close()
		// Close ONLY media channels on media-only disconnect; control channels
		// remain open and unaffected.
		if c.channelMgr != nil {
			c.channelMgr.CloseByClass(leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA)
		}
	}()

	slog.Info("connected worker media stream to hub", "worker_conn_id", workerConnID)

	for {
		msg, err := stream.Receive(context.Background())
		if err != nil {
			return fmt.Errorf("media receive: %w", receiveEndError(err, ctx, mediaCtx))
		}
		chMsg := msg.GetChannelMessage()
		if chMsg == nil {
			slog.Warn("ignoring non-channel message on worker media stream",
				"payload_type", fmt.Sprintf("%T", msg.GetPayload()))
			continue
		}
		if c.channelMgr != nil {
			c.channelMgr.HandleMessageForClass(chMsg, leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA)
		}
	}
}
