package mux

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

type pipeCloser struct {
	closers []io.Closer
}

func (p pipeCloser) Close() error {
	for _, c := range p.closers {
		_ = c.Close()
	}
	return nil
}

func newPipePair(t *testing.T, clientCfg, serverCfg Config) (client, server *Session) {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	clientCfg.IsServer = false
	clientCfg.Closer = pipeCloser{closers: []io.Closer{s2cR, c2sW}}
	serverCfg.IsServer = true
	serverCfg.Closer = pipeCloser{closers: []io.Closer{c2sR, s2cW}}

	client = New(s2cR, c2sW, clientCfg)
	server = New(c2sR, s2cW, serverCfg)
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
		client.Wait()
		server.Wait()
	})
	return client, server
}

func TestMuxRoundTripAndConcurrency(t *testing.T) {
	t.Parallel()
	client, server := newPipePair(t,
		Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
		Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
	)

	// Echo server handling 32 concurrent streams.
	go func() {
		for {
			conn, err := server.Accept()
			if err != nil {
				return
			}
			go func(c io.ReadWriteCloser) {
				defer func() { _ = c.Close() }()
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()

	const numStreams = 32
	const payloadSize = 8192
	var wg sync.WaitGroup
	for range numStreams {
		wg.Add(1)
		go func() {
			defer wg.Done()
			payload := make([]byte, payloadSize)
			_, err := rand.Read(payload)
			assert.NoError(t, err)

			ctx := testutil.DeadlineContext(t)
			conn, err := client.Open(ctx)
			if !assert.NoError(t, err) {
				return
			}
			defer func() { _ = conn.Close() }()

			writeErr := make(chan error, 1)
			go func() {
				_, err := conn.Write(payload)
				if err == nil {
					err = conn.(*Stream).HalfClose()
				}
				writeErr <- err
			}()

			got, err := io.ReadAll(conn)
			assert.NoError(t, err)
			assert.NoError(t, <-writeErr)
			assert.Equal(t, payload, got)
		}()
	}
	wg.Wait()
}

func TestMuxFlowControlBackpressure(t *testing.T) {
	t.Parallel()
	client, server := newPipePair(t,
		Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
		Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
	)

	const totalSize = 1024 * 1024 // 1 MiB across a 256 KiB window.
	payload := make([]byte, totalSize)
	_, err := rand.Read(payload)
	require.NoError(t, err)

	accepted := make(chan *Stream, 1)
	go func() {
		c, err := server.Accept()
		if err == nil {
			accepted <- c.(*Stream)
		}
	}()

	ctx := testutil.DeadlineContext(t)
	cConn, err := client.Open(ctx)
	require.NoError(t, err)
	cStream := cConn.(*Stream)
	sStream := <-accepted

	// Start writing 1 MiB before the receiver reads anything.
	writeDone := make(chan error, 1)
	go func() {
		_, err := cStream.Write(payload)
		if err == nil {
			err = cStream.HalfClose()
		}
		writeDone <- err
	}()

	// Wait until the sender exhausts the initial 256 KiB window.
	require.Eventually(t, func() bool {
		cStream.mu.Lock()
		defer cStream.mu.Unlock()
		return cStream.sendWindow == 0
	}, 5*time.Second, 5*time.Millisecond)

	// Sender must still be blocked waiting for FrameWindowUpdate.
	select {
	case err := <-writeDone:
		t.Fatalf("writer finished before receiver drained window (err=%v)", err)
	default:
	}

	// Drain on the receiver side and verify full lossless delivery.
	got, err := io.ReadAll(sStream)
	require.NoError(t, err)
	require.NoError(t, <-writeDone)
	assert.Equal(t, payload, got)
}

func TestMuxHalfClose(t *testing.T) {
	t.Parallel()
	client, server := newPipePair(t,
		Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
		Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
	)

	serverDone := make(chan error, 1)
	go func() {
		conn, err := server.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer func() { _ = conn.Close() }()
		req, err := io.ReadAll(conn)
		if err != nil {
			serverDone <- err
			return
		}
		// Client closed its write side; server can still send its full response.
		_, err = conn.Write(append([]byte("reply:"), req...))
		if err == nil {
			err = conn.(*Stream).HalfClose()
		}
		serverDone <- err
	}()

	ctx := testutil.DeadlineContext(t)
	conn, err := client.Open(ctx)
	require.NoError(t, err)
	st := conn.(*Stream)

	_, err = st.Write([]byte("hello"))
	require.NoError(t, err)
	require.NoError(t, st.HalfClose())

	// Subsequent local writes fail after HalfClose.
	_, err = st.Write([]byte("more"))
	assert.ErrorIs(t, err, ErrStreamClosed)

	resp, err := io.ReadAll(st)
	require.NoError(t, err)
	assert.Equal(t, "reply:hello", string(resp))
	require.NoError(t, <-serverDone)
}

func TestMuxFrameControl(t *testing.T) {
	t.Parallel()
	gotCh := make(chan string, 4)
	client, server := newPipePair(t,
		Config{
			KeepaliveInterval: -1,
			KeepaliveTimeout:  -1,
			OnControl: func(payload []byte) {
				gotCh <- string(payload)
			},
		},
		Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
	)

	want := []string{
		`{"event":"registered","worker_id":"wrk_1","reused_state":false}`,
		`{"event":"worker_started","worker_id":"wrk_1"}`,
	}
	for _, msg := range want {
		require.NoError(t, server.SendControl([]byte(msg)))
	}
	for _, msg := range want {
		select {
		case got := <-gotCh:
			assert.Equal(t, msg, got)
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for FrameControl payload")
		}
	}

	// Oversized control payload is rejected locally.
	err := server.SendControl(make([]byte, MaxPayloadLen+1))
	assert.ErrorIs(t, err, ErrPayloadTooLarge)

	_ = client.Close()
}

func TestMuxSendControlDeliveredBeforePeerDoneOnImmediateEOF(t *testing.T) {
	t.Parallel()
	for i := range 25 {
		c2sR, c2sW := io.Pipe()
		s2cR, s2cW := io.Pipe()

		gotCh := make(chan string, 1)
		client := New(s2cR, c2sW, Config{
			KeepaliveInterval: -1,
			KeepaliveTimeout:  -1,
			Closer:            pipeCloser{closers: []io.Closer{c2sW, s2cR}},
			OnControl: func(payload []byte) {
				gotCh <- string(payload)
			},
		})
		server := New(c2sR, s2cW, Config{
			IsServer:          true,
			KeepaliveInterval: -1,
			KeepaliveTimeout:  -1,
			Closer:            pipeCloser{closers: []io.Closer{s2cW, c2sR}},
		})

		want := fmt.Sprintf(`{"event":"error","error_code":"registration_required","i":%d}`, i)
		require.NoError(t, server.SendControl([]byte(want)))
		require.NoError(t, server.Close())

		<-client.Done()
		select {
		case got := <-gotCh:
			assert.Equal(t, want, got)
		default:
			t.Fatalf("iteration %d: client.Done() closed before OnControl delivered final FrameControl", i)
		}
		_ = client.Close()
		client.Wait()
		server.Wait()
	}
}

func TestMuxDeadlines(t *testing.T) {
	t.Parallel()
	clk := testutil.NewQuartzMock(t)
	client, server := newPipePair(t,
		Config{Clock: clk, KeepaliveInterval: -1, KeepaliveTimeout: -1},
		Config{Clock: clk, KeepaliveInterval: -1, KeepaliveTimeout: -1},
	)

	accepted := make(chan *Stream, 1)
	go func() {
		c, err := server.Accept()
		if err == nil {
			accepted <- c.(*Stream)
		}
	}()

	ctx := testutil.DeadlineContext(t)
	cConn, err := client.Open(ctx)
	require.NoError(t, err)
	cStream := cConn.(*Stream)
	sStream := <-accepted

	// Read deadline expiry returns os.ErrDeadlineExceeded.
	readNewTrap := clk.Trap().NewTimer(StreamReadDeadlineTimerTag)
	defer readNewTrap.Close()
	require.NoError(t, cStream.SetReadDeadline(clk.Now().Add(10*time.Millisecond)))
	readErrCh := make(chan error, 1)
	go func() {
		buf := make([]byte, 16)
		_, err := cStream.Read(buf)
		readErrCh <- err
	}()
	assert.Equal(t, 10*time.Millisecond, testutil.WaitForTimer(t, ctx, readNewTrap))
	clk.Advance(10 * time.Millisecond).MustWait(ctx)
	require.ErrorIs(t, <-readErrCh, os.ErrDeadlineExceeded)

	// Clearing the read deadline allows subsequent reads to succeed.
	require.NoError(t, cStream.SetReadDeadline(time.Time{}))
	_, err = sStream.Write([]byte("ok"))
	require.NoError(t, err)
	buf := make([]byte, 2)
	_, err = io.ReadFull(cStream, buf)
	require.NoError(t, err)
	assert.Equal(t, "ok", string(buf))

	// Write deadline expiry when peer window is full returns os.ErrDeadlineExceeded.
	fill := make([]byte, InitialWindow)
	_, err = cStream.Write(fill)
	require.NoError(t, err)
	writeNewTrap := clk.Trap().NewTimer(StreamWriteDeadlineTimerTag)
	defer writeNewTrap.Close()
	require.NoError(t, cStream.SetWriteDeadline(clk.Now().Add(15*time.Millisecond)))
	writeErrCh := make(chan error, 1)
	go func() {
		_, err := cStream.Write([]byte("blocked"))
		writeErrCh <- err
	}()
	assert.Equal(t, 15*time.Millisecond, testutil.WaitForTimer(t, ctx, writeNewTrap))
	clk.Advance(15 * time.Millisecond).MustWait(ctx)
	require.ErrorIs(t, <-writeErrCh, os.ErrDeadlineExceeded)
}

func TestMuxSkipPreamble(t *testing.T) {
	t.Parallel()
	const sentinel = "__LEAPMUX_SSH_MUX_V1__ "

	t.Run("discards 4 KiB MOTD before sentinel and preserves binary tail", func(t *testing.T) {
		motd := strings.Repeat("Welcome to remote devbox\n", 170) // > 4 KiB
		tail := []byte{0x01, 0x07, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
		var buf bytes.Buffer
		buf.WriteString(motd)
		buf.WriteString(sentinel + `{"protocol":1}` + "\r\n")
		buf.Write(tail)

		meta, rest, err := SkipPreamble(&buf, sentinel, DefaultMaxPreambleBytes)
		require.NoError(t, err)
		assert.Equal(t, `{"protocol":1}`, string(meta))
		gotTail, err := io.ReadAll(rest)
		require.NoError(t, err)
		assert.Equal(t, tail, gotTail)
	})

	t.Run("rejects preamble exceeding 64 KiB cap", func(t *testing.T) {
		huge := bytes.NewReader([]byte(strings.Repeat("x", DefaultMaxPreambleBytes+10)))
		_, _, err := SkipPreamble(huge, sentinel, DefaultMaxPreambleBytes)
		require.ErrorIs(t, err, ErrPreambleExceeded)
	})

	t.Run("rejects EOF before sentinel", func(t *testing.T) {
		_, _, err := SkipPreamble(strings.NewReader("just a banner\n"), sentinel, DefaultMaxPreambleBytes)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	})
}

func TestMuxKeepaliveTimeout(t *testing.T) {
	t.Parallel()
	clk := testutil.NewQuartzMock(t)
	r, rW := io.Pipe()
	wR, w := io.Pipe()
	// Drain writes from client so FramePing writes never block.
	go func() { _, _ = io.Copy(io.Discard, wR) }()

	ctx := testutil.DeadlineContext(t)
	pingTrap := clk.Trap().NewTicker(KeepalivePingTimerTag)
	timeoutTrap := clk.Trap().NewTimer(KeepaliveTimeoutTimerTag)
	defer pingTrap.Close()
	defer timeoutTrap.Close()

	sess := New(r, w, Config{
		Clock:             clk,
		KeepaliveInterval: DefaultKeepaliveInterval,
		KeepaliveTimeout:  DefaultKeepaliveTimeout,
		Closer:            pipeCloser{closers: []io.Closer{r, rW, wR, w}},
	})
	t.Cleanup(func() {
		_ = sess.Close()
		sess.Wait()
	})

	// Wait until both keepalive ticker and timeout timer are armed.
	pingTrap.MustWait(ctx).MustRelease(ctx)
	assert.Equal(t, DefaultKeepaliveTimeout, testutil.WaitForTimer(t, ctx, timeoutTrap))

	// Advance 30s (two pings, below 45s timeout): session remains open.
	clk.Advance(15 * time.Second).MustWait(ctx)
	clk.Advance(15 * time.Second).MustWait(ctx)
	select {
	case <-sess.Done():
		t.Fatal("session closed before KeepaliveTimeout elapsed")
	default:
	}

	// Advance final 15s (total 45s): keepalive closes session.
	clk.Advance(15 * time.Second).MustWait(ctx)
	select {
	case <-sess.Done():
		assert.ErrorIs(t, sess.Err(), ErrKeepaliveTimeout)
	case <-time.After(5 * time.Second):
		t.Fatal("session did not close on KeepaliveTimeout")
	}
}

func TestMuxProtocolErrors(t *testing.T) {
	t.Parallel()

	t.Run("rejects payload larger than 65536 bytes", func(t *testing.T) {
		var wire bytes.Buffer
		var hdr [HeaderSize]byte
		hdr[0] = ProtocolVersion
		hdr[1] = FrameData
		binary.BigEndian.PutUint32(hdr[3:7], 1)
		binary.BigEndian.PutUint32(hdr[7:11], MaxPayloadLen+1)
		wire.Write(hdr[:])

		sess := New(&wire, io.Discard, Config{KeepaliveInterval: -1, KeepaliveTimeout: -1})
		defer sess.Wait()
		<-sess.Done()
		assert.ErrorIs(t, sess.Err(), ErrPayloadTooLarge)
	})

	t.Run("rejects unknown frame type 0xFF", func(t *testing.T) {
		var wire bytes.Buffer
		var hdr [HeaderSize]byte
		hdr[0] = ProtocolVersion
		hdr[1] = 0xFF
		wire.Write(hdr[:])

		sess := New(&wire, io.Discard, Config{KeepaliveInterval: -1, KeepaliveTimeout: -1})
		defer sess.Wait()
		<-sess.Done()
		assert.ErrorIs(t, sess.Err(), ErrProtocol)
	})

	t.Run("propagates FrameOpenAck rejection error string", func(t *testing.T) {
		c2sR, c2sW := io.Pipe()
		s2cR, s2cW := io.Pipe()
		client := New(s2cR, c2sW, Config{
			KeepaliveInterval: -1,
			KeepaliveTimeout:  -1,
			Closer:            pipeCloser{closers: []io.Closer{s2cR, c2sW}},
		})
		t.Cleanup(func() {
			_ = client.Close()
			_ = s2cW.Close()
			_ = c2sR.Close()
			client.Wait()
		})

		go func() {
			var openHdr [HeaderSize]byte
			if _, err := io.ReadFull(c2sR, openHdr[:]); err != nil {
				return
			}
			streamID := binary.BigEndian.Uint32(openHdr[3:7])
			msg := []byte("bridge shutting down")
			var ackHdr [HeaderSize]byte
			ackHdr[0] = ProtocolVersion
			ackHdr[1] = FrameOpenAck
			ackHdr[2] = FlagReject
			binary.BigEndian.PutUint32(ackHdr[3:7], streamID)
			binary.BigEndian.PutUint32(ackHdr[7:11], uint32(len(msg)))
			_, _ = s2cW.Write(ackHdr[:])
			_, _ = s2cW.Write(msg)
		}()

		ctx := testutil.DeadlineContext(t)
		_, err := client.Open(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bridge shutting down")
	})

	t.Run("returns session error on abnormal teardown instead of clean EOF", func(t *testing.T) {
		client, server := newPipePair(t,
			Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
			Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
		)
		ctx := testutil.DeadlineContext(t)
		acceptCh := make(chan net.Conn, 1)
		go func() {
			c, _ := server.Accept()
			acceptCh <- c
		}()
		cStream, err := client.Open(ctx)
		require.NoError(t, err)
		sConn := <-acceptCh
		require.NotNil(t, sConn)
		defer func() { _ = sConn.Close() }()

		client.closeWithError(ErrKeepaliveTimeout)
		buf := make([]byte, 16)
		_, readErr := cStream.Read(buf)
		assert.ErrorIs(t, readErr, ErrKeepaliveTimeout)
	})

	t.Run("enforces expired read deadline even when bytes are buffered", func(t *testing.T) {
		client, server := newPipePair(t,
			Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
			Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
		)
		ctx := testutil.DeadlineContext(t)
		acceptCh := make(chan net.Conn, 1)
		go func() {
			c, _ := server.Accept()
			acceptCh <- c
		}()
		cStream, err := client.Open(ctx)
		require.NoError(t, err)
		st := cStream.(*Stream)
		sConn := <-acceptCh
		require.NotNil(t, sConn)
		defer func() { _ = cStream.Close(); _ = sConn.Close() }()

		_, err = sConn.Write([]byte("buffered-bytes"))
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			st.mu.Lock()
			defer st.mu.Unlock()
			return st.readBuf.Len() == len("buffered-bytes")
		}, 5*time.Second, 5*time.Millisecond)

		require.NoError(t, cStream.SetReadDeadline(time.Unix(1, 0)))
		buf := make([]byte, 32)
		n, err := cStream.Read(buf)
		assert.Zero(t, n)
		assert.ErrorIs(t, err, os.ErrDeadlineExceeded)
	})

	t.Run("rejects oversized FrameWindowUpdate delta with ErrProtocol", func(t *testing.T) {
		var wire bytes.Buffer
		// Open client-initiated stream 2, then send a 0x80000000 window update.
		var openHdr [HeaderSize]byte
		openHdr[0] = ProtocolVersion
		openHdr[1] = FrameOpen
		binary.BigEndian.PutUint32(openHdr[3:7], 2)
		wire.Write(openHdr[:])

		var wuHdr [HeaderSize]byte
		wuHdr[0] = ProtocolVersion
		wuHdr[1] = FrameWindowUpdate
		binary.BigEndian.PutUint32(wuHdr[3:7], 2)
		binary.BigEndian.PutUint32(wuHdr[7:11], 4)
		wire.Write(wuHdr[:])
		var delta [4]byte
		binary.BigEndian.PutUint32(delta[:], 0x80000000)
		wire.Write(delta[:])

		sess := New(&wire, io.Discard, Config{IsServer: true, KeepaliveInterval: -1, KeepaliveTimeout: -1})
		defer sess.Wait()
		<-sess.Done()
		assert.ErrorIs(t, sess.Err(), ErrProtocol)
	})

	t.Run("serializes concurrent Stream.Write and HalfClose without ErrProtocol", func(t *testing.T) {
		client, server := newPipePair(t,
			Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
			Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
		)
		ctx := testutil.DeadlineContext(t)
		const iterations = 40
		for range iterations {
			acceptCh := make(chan net.Conn, 1)
			go func() {
				c, _ := server.Accept()
				acceptCh <- c
			}()
			cStream, err := client.Open(ctx)
			require.NoError(t, err)
			sConn := <-acceptCh
			require.NotNil(t, sConn)

			st := cStream.(*Stream)
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, _ = st.Write([]byte("concurrent-write-payload"))
			}()
			go func() {
				defer wg.Done()
				_ = st.HalfClose()
			}()
			wg.Wait()

			_, _ = io.ReadAll(sConn)
			_ = sConn.Close()
			_ = cStream.Close()
		}
		assert.NoError(t, server.Err(), "concurrent Write and HalfClose must never cause FrameData after FrameHalfClose")
	})

	t.Run("rejects FrameOpen when accept queue is full without stalling readLoop", func(t *testing.T) {
		ctrlDelivered := make(chan string, 1)
		client, server := newPipePair(t,
			Config{KeepaliveInterval: -1, KeepaliveTimeout: -1},
			Config{
				KeepaliveInterval: -1,
				KeepaliveTimeout:  -1,
				OnControl: func(payload []byte) {
					ctrlDelivered <- string(payload)
				},
			},
		)

		ctx := testutil.DeadlineContext(t)
		opened := make([]net.Conn, 0, cap(server.acceptCh))
		for range cap(server.acceptCh) {
			c, err := client.Open(ctx)
			require.NoError(t, err)
			opened = append(opened, c)
		}
		defer func() {
			for _, c := range opened {
				_ = c.Close()
			}
		}()

		// The next Open exceeds acceptCh capacity and must be rejected cleanly
		// without wedging server.readLoop.
		c65, err := client.Open(ctx)
		if c65 != nil {
			_ = c65.Close()
		}
		require.Error(t, err, "Open beyond accept queue capacity must be rejected")
		assert.Contains(t, err.Error(), "accept queue full")

		// Server readLoop must remain responsive for FrameControl frames.
		require.NoError(t, client.SendControl([]byte("still-alive")))
		select {
		case got := <-ctrlDelivered:
			assert.Equal(t, "still-alive", got)
		case <-ctx.Done():
			t.Fatal("server readLoop stalled after accept queue filled")
		}
	})
}

func TestMuxOutboundQueueCompactionAndIdleShrink(t *testing.T) {
	t.Parallel()

	var q frameQueue
	// Maintain a steady non-empty backlog while pushing and popping thousands
	// of frames; compaction must keep backing array capacity capped.
	for i := range 20 {
		q.push(frame{streamID: uint32(i + 1)})
	}
	for i := range 5000 {
		q.push(frame{streamID: uint32(i + 21)})
		f, ok := q.pop()
		require.True(t, ok)
		assert.Equal(t, uint32(i+1), f.streamID)
	}
	assert.LessOrEqual(t, cap(q.items), 256, "sustained traffic must compact frameQueue instead of growing without limit")

	// Grow past maxIdleFrameQueueCap, then drain completely: oversized backing
	// array must be released.
	for i := range maxIdleFrameQueueCap * 3 {
		q.push(frame{streamID: uint32(i + 10000)})
	}
	require.Greater(t, cap(q.items), maxIdleFrameQueueCap)
	for {
		if _, ok := q.pop(); !ok {
			break
		}
	}
	assert.Nil(t, q.items, "draining an oversized frameQueue must release its backing array")
	assert.Zero(t, q.head)
}

func TestMuxPooledPayloadBufferReuse(t *testing.T) {
	t.Parallel()

	for _, size := range []int{128, 4 * 1024, 16 * 1024, 32 * 1024, MaxPayloadLen} {
		bp, slice := borrowPayloadBuf(size)
		require.NotNil(t, bp)
		assert.Len(t, slice, size)
		assert.GreaterOrEqual(t, cap(*bp), size)
		releasePayloadBuf(bp)
	}
}
