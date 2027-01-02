package channelwire

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"connectrpc.com/connect/v2"
	"github.com/coder/websocket"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// The Hub sizes the memory for the video after the constant of Go, and the companion applies
// its own one.
func TestMaxStillPictureBytesIsTheLimitOfTheCompanion(t *testing.T) {
	t.Parallel()
	source, err := os.ReadFile(testutil.RepoPath(t, "computer/rust/src/session.rs"))
	require.NoError(t, err)
	limit := regexp.MustCompile(`const MAX_STILL_PATCH_BYTES: usize = (\d+) \* 1024 \* 1024;`).FindSubmatch(source)
	require.NotNil(t, limit, "the constant has another form or another file")
	assert.Equal(t, strconv.Itoa(MaxStillPictureBytes>>20), string(limit[1]))
}

// TestCloseReasonsFitTheCloseFrame guards an RFC 6455 constraint the wire
// format itself imposes: a close reason longer than 123 bytes cannot be sent
// (coder/websocket rejects it on send), so a token that outgrew it would not
// be a worse message -- it would be no close frame at all. The values come
// from contracts/wire.json via the generator; this test is the wire-format
// backstop, not a cross-language pin (none is needed: both sides are
// generated from the same file).
func TestCloseReasonsFitTheCloseFrame(t *testing.T) {
	for _, reason := range []string{
		contracts.CloseReasonTooManyConnections, contracts.CloseReasonSnapshotTooLarge,
		contracts.CloseReasonForbidden, contracts.CloseReasonControlFlood,
	} {
		assert.LessOrEqual(t, len(reason), 123,
			"a close reason longer than 123 bytes cannot be sent: %q", reason)
	}
}

// SendChannelFrames is the one place the two Go senders (the worker's
// sendEncrypted and the tunnel's sendInnerContext) frame a chunked message, so
// its split boundaries, MORE flags, and error propagation pin the wire contract
// for both. The empty-payload case is the landmine the boundary math used to
// carry as a standalone helper: it must emit exactly one terminating zero-byte
// frame rather than spin forever.
func TestSendChannelFrames(t *testing.T) {
	run := func(t *testing.T, plaintext []byte) []struct {
		chunk []byte
		flags leapmuxv1.ChannelMessageFlags
	} {
		var frames []struct {
			chunk []byte
			flags leapmuxv1.ChannelMessageFlags
		}
		err := SendChannelFrames(plaintext, func(chunk []byte, flags leapmuxv1.ChannelMessageFlags) error {
			cp := append([]byte(nil), chunk...)
			frames = append(frames, struct {
				chunk []byte
				flags leapmuxv1.ChannelMessageFlags
			}{cp, flags})
			return nil
		})
		require.NoError(t, err)
		return frames
	}

	chunkFlags := func(i, n int) leapmuxv1.ChannelMessageFlags {
		if i < n-1 {
			return leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE
		}
		return leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_LAST
	}

	t.Run("empty payload emits one terminating zero-byte frame", func(t *testing.T) {
		frames := run(t, nil)
		require.Len(t, frames, 1)
		assert.Equal(t, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, frames[0].flags,
			"the sole frame of an empty payload must NOT set MORE")
		assert.Empty(t, frames[0].chunk)
	})

	t.Run("a sub-max payload is one frame without MORE", func(t *testing.T) {
		frames := run(t, []byte("abc"))
		require.Len(t, frames, 1)
		assert.Equal(t, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, frames[0].flags)
		assert.Equal(t, []byte("abc"), frames[0].chunk)
	})

	t.Run("a multi-chunk payload splits at contracts.MaxPlaintextPerChunk with MORE on all but the last, which has LAST", func(t *testing.T) {
		// Two full chunks plus a ragged tail.
		plaintext := make([]byte, 2*contracts.MaxPlaintextPerChunk+contracts.MaxPlaintextPerChunk/2)
		for i := range plaintext {
			plaintext[i] = byte(i % 251)
		}
		frames := run(t, plaintext)
		require.Len(t, frames, 3)
		for i, f := range frames {
			assert.Equal(t, chunkFlags(i, 3), f.flags, "flags of frame %d", i)
		}
		reassembled := make([]byte, 0, len(plaintext))
		for _, f := range frames {
			reassembled = append(reassembled, f.chunk...)
		}
		assert.Equal(t, plaintext, reassembled)
	})

	t.Run("an exact-multiple payload has no empty trailing frame", func(t *testing.T) {
		plaintext := make([]byte, 2*contracts.MaxPlaintextPerChunk)
		frames := run(t, plaintext)
		require.Len(t, frames, 2, "an exact two-chunk payload is exactly two frames")
		assert.Equal(t, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE, frames[0].flags)
		assert.Equal(t, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_LAST, frames[1].flags)
	})

	t.Run("a sendChunk error aborts and surfaces the caller's error", func(t *testing.T) {
		boom := errors.New("encrypt or write failed")
		var calls int
		err := SendChannelFrames([]byte("abc"), func([]byte, leapmuxv1.ChannelMessageFlags) error {
			calls++
			return boom
		})
		require.ErrorIs(t, err, boom)
		assert.Equal(t, 1, calls, "sendChunk is invoked once before the error aborts")
	})

	t.Run("a mid-message sendChunk error leaves earlier chunks emitted", func(t *testing.T) {
		boom := errors.New("write ws")
		plaintext := make([]byte, contracts.MaxPlaintextPerChunk+1)
		var calls int
		err := SendChannelFrames(plaintext, func([]byte, leapmuxv1.ChannelMessageFlags) error {
			calls++
			if calls == 2 {
				return boom
			}
			return nil
		})
		require.ErrorIs(t, err, boom)
		assert.Equal(t, 2, calls)
	})
}

func TestNewErrorResponse(t *testing.T) {
	resp := NewErrorResponse(5, "not found")
	require.IsType(t, &leapmuxv1.InnerRpcResponse_Error{}, resp.GetResult(), "the error case is what marks the response a failure")
	assert.Equal(t, int32(5), resp.GetError().GetCode())
	assert.Equal(t, "not found", resp.GetError().GetMessage())
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, resp.GetError().GetDomain())
	assert.Empty(t, resp.GetPayload())

	domainResp := NewDomainErrorResponse(9, "browser paused", leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER)
	assert.Equal(t, int32(9), domainResp.GetError().GetCode())
	assert.Equal(t, "browser paused", domainResp.GetError().GetMessage())
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, domainResp.GetError().GetDomain())

	streamErr := NewStreamDomainError(9, "artifact busy", leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT)
	assert.True(t, streamErr.GetEnd())
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, streamErr.GetError().GetDomain())
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, streamErr.GetError().GetReason())

	detailedResp := NewErrorResponseWithDetails(5, "no default browser", leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_NO_DEFAULT_BROWSER)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, detailedResp.GetError().GetDomain())
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_NO_DEFAULT_BROWSER, detailedResp.GetError().GetReason())

	detailedStream := NewStreamErrorWithDetails(9, "archived", leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_BROWSER_ARCHIVED)
	assert.True(t, detailedStream.GetEnd())
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, detailedStream.GetError().GetDomain())
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_BROWSER_ARCHIVED, detailedStream.GetError().GetReason())
}

// A success selects the payload case even when the payload is empty, as the
// response of a method whose response message has no field set is. The case
// survives the wire, so a reader that switches on it sees a success.
func TestNewPayloadResponse(t *testing.T) {
	for name, payload := range map[string][]byte{"a payload": []byte("ok"), "an empty payload": nil} {
		t.Run(name, func(t *testing.T) {
			encoded, err := proto.Marshal(NewPayloadResponse(payload))
			require.NoError(t, err)
			var decoded leapmuxv1.InnerRpcResponse
			require.NoError(t, proto.Unmarshal(encoded, &decoded))
			require.IsType(t, &leapmuxv1.InnerRpcResponse_Payload{}, decoded.GetResult())
			assert.Len(t, decoded.GetPayload(), len(payload))
			assert.Nil(t, decoded.GetError())
		})
	}
}

// ErrorOf returns an untyped nil for a nil RpcError, so a caller that returns
// its result as an error returns no error, and the typed error otherwise.
func TestErrorOf(t *testing.T) {
	require.NoError(t, ErrorOf(nil))
	assert.True(t, ErrorOf(nil) == nil, "the result must be an untyped nil, not a nil *RPCError in an interface")

	err := ErrorOf(&leapmuxv1.RpcError{
		Code:    5,
		Message: "agent not found",
		Domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT,
		Reason:  leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_NO_DEFAULT_BROWSER,
	})
	var rpcErr *RPCError
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, &RPCError{
		Code:    5,
		Message: "agent not found",
		Domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT,
		Reason:  leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_NO_DEFAULT_BROWSER,
	}, rpcErr)
	assert.EqualError(t, err, "rpc error (code 5): agent not found")

	assert.EqualError(t, ErrorOf(&leapmuxv1.RpcError{}), "rpc error (code 0): ", "an empty error is still an error")
}

// ConnectError keeps the in-band code as the Connect code of the same number.
// Both number every code from Canceled (1) to Unauthenticated (16) alike; any
// other value, OK (0) included, becomes Unknown.
func TestRPCError_ConnectError(t *testing.T) {
	cases := []struct {
		code int32
		want connect.Code
	}{
		{0, connect.CodeUnknown},
		{1, connect.CodeCanceled},
		{2, connect.CodeUnknown},
		{3, connect.CodeInvalidArgument},
		{4, connect.CodeDeadlineExceeded},
		{5, connect.CodeNotFound},
		{6, connect.CodeAlreadyExists},
		{7, connect.CodePermissionDenied},
		{8, connect.CodeResourceExhausted},
		{9, connect.CodeFailedPrecondition},
		{10, connect.CodeAborted},
		{11, connect.CodeOutOfRange},
		{12, connect.CodeUnimplemented},
		{13, connect.CodeInternal},
		{14, connect.CodeUnavailable},
		{15, connect.CodeDataLoss},
		{16, connect.CodeUnauthenticated},
		{17, connect.CodeUnknown},
		{99, connect.CodeUnknown},
		{-1, connect.CodeUnknown},
	}
	for _, tc := range cases {
		t.Run(strconv.Itoa(int(tc.code)), func(t *testing.T) {
			rpcErr := &RPCError{Code: tc.code, Message: "worker said no"}
			got := rpcErr.ConnectError()
			assert.Equal(t, tc.want, got.Code())
			assert.Equal(t, "worker said no", got.Message())
			assert.ErrorIs(t, got, rpcErr, "the in-band error stays the cause")
		})
	}
}

func TestNewStreamError(t *testing.T) {
	msg := NewStreamError(13, "internal error")
	require.NotNil(t, msg.GetError(), "a present error is what marks the frame a failure")
	assert.Equal(t, int32(13), msg.GetError().GetCode())
	assert.Equal(t, "internal error", msg.GetError().GetMessage())
	assert.True(t, msg.GetEnd(), "the frame ends the stream, so a reader that checks only End stops too")
	assert.Empty(t, msg.GetPayload())
}

// A reader decides failure by the presence of the error, not by its code. A
// zero code and an empty message are still a failure, and that presence must
// survive the wire, where every field of the error has its default value.
func TestErrorConstructorsKeepAZeroErrorPresentOnTheWire(t *testing.T) {
	t.Run("a response", func(t *testing.T) {
		encoded, err := proto.Marshal(&leapmuxv1.InnerMessage{
			Kind: &leapmuxv1.InnerMessage_Response{Response: NewErrorResponse(0, "")},
		})
		require.NoError(t, err)
		var decoded leapmuxv1.InnerMessage
		require.NoError(t, proto.Unmarshal(encoded, &decoded))

		require.NotNil(t, decoded.GetResponse())
		require.NotNil(t, decoded.GetResponse().GetError(), "an empty error still marks the response a failure")
		assert.Zero(t, decoded.GetResponse().GetError().GetCode())
		assert.Empty(t, decoded.GetResponse().GetError().GetMessage())
	})

	t.Run("a stream frame", func(t *testing.T) {
		encoded, err := proto.Marshal(&leapmuxv1.InnerMessage{
			Kind: &leapmuxv1.InnerMessage_Stream{Stream: NewStreamError(0, "")},
		})
		require.NoError(t, err)
		var decoded leapmuxv1.InnerMessage
		require.NoError(t, proto.Unmarshal(encoded, &decoded))

		require.NotNil(t, decoded.GetStream())
		require.NotNil(t, decoded.GetStream().GetError(), "an empty error still marks the frame a failure")
		assert.True(t, decoded.GetStream().GetEnd(), "the frame still ends the stream")
	})
}

func TestFrameAssociatedData(t *testing.T) {
	for _, tc := range []struct {
		name      string
		channelID string
		flags     leapmuxv1.ChannelMessageFlags
		wantHex   string
	}{
		{name: "channel and MORE", channelID: "abc", flags: leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE, wantHex: "00000001616263"},
		{name: "channel and LAST", channelID: "abc", flags: leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_LAST, wantHex: "00000002616263"},
		{name: "out-of-spec flags", flags: leapmuxv1.ChannelMessageFlags(9), wantHex: "00000009"},
		{name: "empty channel id", wantHex: "00000000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantHex, hex.EncodeToString(FrameAssociatedData(tc.channelID, tc.flags)))
		})
	}
}

// identityCipher leaves the plaintext readable, so a test sees what a frame seals.
type identityCipher struct{}

func (identityCipher) Encrypt(dst, _, plaintext []byte) ([]byte, error) {
	return append(dst, plaintext...), nil
}
func (identityCipher) Decrypt(_, ciphertext []byte) ([]byte, error) { return ciphertext, nil }

// recordingSealer keeps the arguments of its last Encrypt, so a test sees the
// memory that SealChannelMessage gives to the cipher.
type recordingSealer struct {
	identityCipher
	dst, plaintext []byte
}

func (r *recordingSealer) Encrypt(dst, ad, plaintext []byte) ([]byte, error) {
	r.dst, r.plaintext = dst, plaintext
	return r.identityCipher.Encrypt(dst, ad, plaintext)
}

func TestSealChannelMessageSealsInOneBuffer(t *testing.T) {
	t.Parallel()
	for _, size := range []int{0, 1, contracts.MaxFramePlaintext - contracts.CorrelationIDBytes} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			t.Parallel()
			// The spare capacity holds the next chunk of the same message, as it
			// does in SendChannelFrames.
			message := bytes.Repeat([]byte{0xAB}, size+contracts.NoiseAEADAuthTagSize)
			want := bytes.Clone(message)

			var sealer recordingSealer
			_, err := SealChannelMessage(&sealer, "ch", 5, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, message[:size])
			require.NoError(t, err)

			assert.Empty(t, sealer.dst)
			require.GreaterOrEqual(t, cap(sealer.dst), len(sealer.plaintext)+contracts.NoiseAEADAuthTagSize,
				"the cipher must not grow the buffer for the tag")
			assert.Same(t, &sealer.plaintext[0], &sealer.dst[:1][0], "the cipher must write over the plaintext")
			assert.Equal(t, want, message, "the message of the caller must not change")
		})
	}
}

func TestChannelMessagePlaintextStartsWithTheCorrelationID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		id      uint64
		chunk   string
		wantHex string
	}{
		{id: 5, chunk: "\x01\x02", wantHex: "00000000000000050102"},
		{id: ^uint64(0), wantHex: "ffffffffffffffff"},
	} {
		frame, err := SealChannelMessage(identityCipher{}, "ch", tc.id, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, []byte(tc.chunk))
		require.NoError(t, err)
		assert.Equal(t, tc.wantHex, hex.EncodeToString(frame.GetCiphertext()))
		id, chunk, err := OpenChannelMessage(identityCipher{}, frame)
		require.NoError(t, err)
		assert.Equal(t, tc.id, id)
		assert.Equal(t, tc.chunk, string(chunk))
	}
	_, _, err := OpenChannelMessage(identityCipher{}, &leapmuxv1.ChannelMessage{Ciphertext: make([]byte, 7)})
	assert.ErrorContains(t, err, "no complete correlation ID")
}

func TestFrameAssociatedDataCoversEveryEnvelopeField(t *testing.T) {
	fields := (&leapmuxv1.ChannelMessage{}).ProtoReflect().Descriptor().Fields()
	var names []string
	for i := 0; i < fields.Len(); i++ {
		names = append(names, string(fields.Get(i).Name()))
	}
	assert.Equal(t, []string{"channel_id", "flags", "ciphertext"}, names,
		"the Hub reads every envelope field; add a new one to FrameAssociatedData, frameAssociatedData in channelFraming.ts, and the handshake vector frames")
}

func TestSealAndOpenChannelMessage(t *testing.T) {
	worker, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	slhdsaPub, err := worker.SlhdsaPublicKeyBytes()
	require.NoError(t, err)
	hs, message1, err := noiseutil.InitiatorHandshake1("worker-1", leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, worker.P521PublicKeyBytes(), worker.MlkemPublicKeyBytes(), slhdsaPub)
	require.NoError(t, err)
	message2, responder, err := noiseutil.ResponderHandshake(worker, "worker-1", leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, message1)
	require.NoError(t, err)
	initiator, err := hs.Finish(message2)
	require.NoError(t, err)
	defer initiator.Zero()
	defer responder.Zero()

	plaintext := []byte("payload")
	frame, err := SealChannelMessage(initiator, "ch-1", 7, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE, plaintext)
	require.NoError(t, err)
	assert.Equal(t, "ch-1", frame.GetChannelId())
	assert.Len(t, frame.GetCiphertext(), contracts.CorrelationIDBytes+len(plaintext)+contracts.NoiseAEADAuthTagSize)
	assert.Equal(t, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE, frame.GetFlags())

	for _, tc := range []struct {
		name   string
		change func(*leapmuxv1.ChannelMessage)
	}{
		{name: "flags", change: func(msg *leapmuxv1.ChannelMessage) {
			msg.Flags = leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED
		}},
		{name: "channel id", change: func(msg *leapmuxv1.ChannelMessage) { msg.ChannelId = "other" }},
		{name: "ciphertext", change: func(msg *leapmuxv1.ChannelMessage) { msg.Ciphertext[0] ^= 0xFF }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := proto.Clone(frame).(*leapmuxv1.ChannelMessage)
			tc.change(changed)
			_, _, err := OpenChannelMessage(responder, changed)
			require.Error(t, err)
		})
	}

	correlationID, opened, err := OpenChannelMessage(responder, frame)
	require.NoError(t, err)
	assert.Equal(t, uint64(7), correlationID)
	assert.Equal(t, plaintext, opened)
}

// The close notification is the channel id and the CLOSE flag, and nothing else.
func TestCloseNotification(t *testing.T) {
	got := CloseNotification("ch1")
	want := &leapmuxv1.ChannelMessage{
		ChannelId: "ch1",
		Flags:     leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_CLOSE,
	}
	assert.True(t, proto.Equal(want, got), "got %v", got)
	assert.True(t, IsCloseNotification(got))
	assert.False(t, IsCloseNotification(nil))
	assert.False(t, IsCloseNotification(&leapmuxv1.ChannelMessage{Flags: got.GetFlags(), Ciphertext: []byte{1}}))
	assert.NotSame(t, got, CloseNotification("ch1"), "each call builds its own message")
}

// lengthPrefixed frames payload as /ws/channel does: a 4-byte big-endian
// length, then the payload.
func lengthPrefixed(payload []byte) []byte {
	frame := binary.BigEndian.AppendUint32(nil, uint32(len(payload)))
	return append(frame, payload...)
}

// marshaledFrame is msg as /ws/channel frames it.
func marshaledFrame(t *testing.T, msg *leapmuxv1.ChannelMessage) []byte {
	t.Helper()
	payload, err := proto.Marshal(msg)
	require.NoError(t, err)
	return lengthPrefixed(payload)
}

// PeekChannelID is what the desktop sidecar reads a relayed frame's channel
// with, so the shell can tell channels apart. Every frame it cannot read must
// come back as "no channel", never as a wrong channel, and never as a panic.
func TestPeekChannelID(t *testing.T) {
	t.Parallel()

	ciphertext := make([]byte, 1000)
	reversed := protowire.AppendTag(nil, 3, protowire.BytesType)
	reversed = protowire.AppendBytes(reversed, ciphertext)
	reversed = protowire.AppendTag(reversed, 2, protowire.VarintType)
	reversed = protowire.AppendVarint(reversed, uint64(leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE))
	reversed = protowire.AppendTag(reversed, 1, protowire.BytesType)
	reversed = protowire.AppendString(reversed, "ch-reversed")

	repeated := protowire.AppendTag(nil, 1, protowire.BytesType)
	repeated = protowire.AppendString(repeated, "ch-first")
	repeated = protowire.AppendTag(repeated, 1, protowire.BytesType)
	repeated = protowire.AppendString(repeated, "ch-last")

	invalidUTF8 := protowire.AppendTag(nil, 1, protowire.BytesType)
	invalidUTF8 = protowire.AppendBytes(invalidUTF8, []byte{0xff, 0xfe})

	wrongWireType := protowire.AppendTag(nil, 1, protowire.VarintType)
	wrongWireType = protowire.AppendVarint(wrongWireType, 5)

	emptyID := protowire.AppendTag(nil, 1, protowire.BytesType)
	emptyID = protowire.AppendString(emptyID, "")

	// A later empty id wins as in a full decode, which leaves the frame with no
	// channel.
	clearedID := protowire.AppendTag(nil, 1, protowire.BytesType)
	clearedID = protowire.AppendString(clearedID, "ch-1")
	clearedID = protowire.AppendTag(clearedID, 1, protowire.BytesType)
	clearedID = protowire.AppendString(clearedID, "")

	// A full decode refuses the whole frame, so the id read before the bad
	// field must not come back.
	idThenTruncatedField := protowire.AppendTag(nil, 1, protowire.BytesType)
	idThenTruncatedField = protowire.AppendString(idThenTruncatedField, "ch-1")
	idThenTruncatedField = append(idThenTruncatedField, 0x22, 0x05, 'x')

	idThenLargestField := protowire.AppendTag(nil, 1, protowire.BytesType)
	idThenLargestField = protowire.AppendString(idThenLargestField, "ch-1")
	idThenOversizedField := protowire.AppendTag(append([]byte(nil), idThenLargestField...), protowire.MaxValidNumber+1, protowire.VarintType)
	idThenOversizedField = protowire.AppendVarint(idThenOversizedField, 1)
	idThenLargestField = protowire.AppendTag(idThenLargestField, protowire.MaxValidNumber, protowire.VarintType)
	idThenLargestField = protowire.AppendVarint(idThenLargestField, 1)

	// A field that this build does not know, of each wire type, is skipped.
	unknownFields := protowire.AppendTag(nil, 99, protowire.VarintType)
	unknownFields = protowire.AppendVarint(unknownFields, 1<<40)
	unknownFields = protowire.AppendTag(unknownFields, 100, protowire.Fixed32Type)
	unknownFields = protowire.AppendFixed32(unknownFields, 7)
	unknownFields = protowire.AppendTag(unknownFields, 101, protowire.Fixed64Type)
	unknownFields = protowire.AppendFixed64(unknownFields, 7)
	unknownFields = protowire.AppendTag(unknownFields, 102, protowire.StartGroupType)
	unknownFields = protowire.AppendTag(unknownFields, 102, protowire.EndGroupType)
	unknownFields = protowire.AppendTag(unknownFields, 1, protowire.BytesType)
	unknownFields = protowire.AppendString(unknownFields, "ch-unknown")

	normal := marshaledFrame(t, &leapmuxv1.ChannelMessage{ChannelId: "ch-1", Ciphertext: ciphertext})
	mismatched := append([]byte(nil), normal...)
	binary.BigEndian.PutUint32(mismatched, uint32(len(normal)-contracts.LengthPrefixBytes+1))

	tests := []struct {
		name   string
		frame  []byte
		wantID string
		wantOK bool
	}{
		{name: "a normal frame", frame: normal, wantID: "ch-1", wantOK: true},
		{name: "a close sentinel", frame: marshaledFrame(t, CloseNotification("ch-2")), wantID: "ch-2", wantOK: true},
		{name: "fields in reverse order", frame: lengthPrefixed(reversed), wantID: "ch-reversed", wantOK: true},
		{name: "a repeated id, whose last value wins as in a full decode", frame: lengthPrefixed(repeated), wantID: "ch-last", wantOK: true},
		{name: "a missing id", frame: marshaledFrame(t, &leapmuxv1.ChannelMessage{Ciphertext: ciphertext})},
		{name: "an empty payload", frame: lengthPrefixed(nil)},
		{name: "fewer than 4 bytes", frame: []byte{0, 0, 1}},
		{name: "no bytes", frame: nil},
		{name: "a length prefix that does not match", frame: mismatched},
		{name: "a truncated tag varint", frame: lengthPrefixed([]byte{0x80})},
		{name: "a truncated field varint", frame: lengthPrefixed([]byte{0x10, 0x80})},
		{name: "a truncated id", frame: lengthPrefixed([]byte{0x0a, 0x05, 'c', 'h'})},
		{name: "an id that is not UTF-8", frame: lengthPrefixed(invalidUTF8)},
		{name: "an id with the wrong wire type", frame: lengthPrefixed(wrongWireType)},
		{name: "an empty id", frame: lengthPrefixed(emptyID)},
		{name: "an id that a later empty id clears", frame: lengthPrefixed(clearedID)},
		{name: "an id followed by a truncated field", frame: lengthPrefixed(idThenTruncatedField)},
		{name: "an id followed by the largest valid field number", frame: lengthPrefixed(idThenLargestField), wantID: "ch-1", wantOK: true},
		{name: "an id followed by a field number above the limit", frame: lengthPrefixed(idThenOversizedField)},
		{name: "an id after unknown fields of every wire type", frame: lengthPrefixed(unknownFields), wantID: "ch-unknown", wantOK: true},
		{name: "a field number of zero", frame: lengthPrefixed([]byte{0x02, 0x00})},
		{name: "a length prefix longer than the payload", frame: append(binary.BigEndian.AppendUint32(nil, 1<<31), normal[contracts.LengthPrefixBytes:]...)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			id, ok := PeekChannelID(tt.frame)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.wantID, id)

			// The peek must agree with a full decode of every frame whose
			// length prefix holds: the same id, and no id where the decode
			// fails.
			if len(tt.frame) < contracts.LengthPrefixBytes ||
				int(binary.BigEndian.Uint32(tt.frame)) != len(tt.frame)-contracts.LengthPrefixBytes {
				return
			}
			var decoded leapmuxv1.ChannelMessage
			if err := proto.Unmarshal(tt.frame[contracts.LengthPrefixBytes:], &decoded); err != nil {
				assert.False(t, ok, "a frame that a full decode refuses has no channel: %v", err)
				return
			}
			assert.Equal(t, decoded.GetChannelId(), id, "the peek reads the id that a full decode reads")
			assert.Equal(t, decoded.GetChannelId() != "", ok)
		})
	}
}

func TestChunkContinuation(t *testing.T) {
	cases := []struct {
		name  string
		flags leapmuxv1.ChannelMessageFlags
		more  bool
		valid bool
	}{
		{"unspecified is a complete message", leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, false, true},
		{"more is a valid non-final chunk", leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE, true, true},
		{"last is a valid final chunk", leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_LAST, false, true},
		{"close is not a data flag", leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_CLOSE, false, false},
		// proto3 enums are open: a hostile peer can put any integer on the
		// wire. An unknown value must NOT be read as "final chunk" -- that
		// delivers a truncated assembly -- so it is invalid, full stop.
		{"an unknown high value is invalid", leapmuxv1.ChannelMessageFlags(255), false, false},
		{"a negative value is invalid", leapmuxv1.ChannelMessageFlags(-1), false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			more, valid := ChunkContinuation(tc.flags)
			assert.Equal(t, tc.more, more)
			assert.Equal(t, tc.valid, valid)
		})
	}
}

func TestIsUserEventsCloseErrorClassifiesRecoverableCloses(t *testing.T) {
	// Recoverable: a clean shutdown, an endpoint going away, or a transient
	// intermediary signal (load balancer / server restart) the caller reconnects
	// from rather than treating as a fatal stream error.
	for _, code := range []websocket.StatusCode{
		websocket.StatusNormalClosure,
		websocket.StatusGoingAway,
		websocket.StatusServiceRestart,
		websocket.StatusTryAgainLater,
		// A close frame with no status code. The Hub cannot emit it (the library
		// refuses 1005 on send), so it always means an intermediary ended an idle
		// stream with a bare close frame -- routine on a long-lived stream, and
		// nothing the consumer should surface as a hard error.
		websocket.StatusNoStatusRcvd,
	} {
		require.True(t, IsUserEventsCloseError(websocket.CloseError{Code: code}),
			"code %d should be recoverable", code)
	}
	// Terminal protocol/policy failures must not collapse to a clean close.
	for _, code := range []websocket.StatusCode{
		websocket.StatusProtocolError,
		websocket.StatusPolicyViolation,
		websocket.StatusInternalError,
		websocket.StatusAbnormalClosure,
	} {
		require.False(t, IsUserEventsCloseError(websocket.CloseError{Code: code}),
			"code %d should be terminal", code)
	}
}

func TestWebSocketCloseDetailsUsesRecoverableClassifier(t *testing.T) {
	// wasClean tracks the same recoverable classification as IsUserEventsCloseError
	// so the desktop relay and the CLI/worker consumers agree on which closes are
	// reconnect signals.
	for _, code := range []websocket.StatusCode{
		websocket.StatusNormalClosure,
		websocket.StatusGoingAway,
		websocket.StatusServiceRestart,
		websocket.StatusTryAgainLater,
	} {
		_, _, wasClean := WebSocketCloseDetails(websocket.CloseError{Code: code})
		require.True(t, wasClean, "code %d should be clean/recoverable", code)
	}
	for _, code := range []websocket.StatusCode{
		websocket.StatusProtocolError,
		websocket.StatusInternalError,
	} {
		_, _, wasClean := WebSocketCloseDetails(websocket.CloseError{Code: code})
		require.False(t, wasClean, "code %d should not be clean", code)
	}

	// A non-close transport failure surfaces as an abnormal-closure (never clean),
	// so callers never mistake a hard transport error for a recoverable close.
	code, _, wasClean := WebSocketCloseDetails(assertError("transport reset"))
	require.Equal(t, uint32(websocket.StatusAbnormalClosure), code)
	require.False(t, wasClean)
}

type assertError string

func (e assertError) Error() string { return string(e) }

// TestWidestEnvelopeFitsUnderHeadroom pins that a max-sized application
// payload wrapped in the real WatchEvents fan-out
// (AgentChatMessage -> AgentEvent -> WatchEventsResponse -> InnerStreamMessage
// -> InnerMessage) still fits under MaxReassembledMessageSize(contracts.MaxMessageSize),
// and that the overhead stays under half of contracts.InnerEnvelopeHeadroom so CI
// reddens long before a mid-stream drop. A tautological
// contracts.DefaultMaxReassembledMessageSize > contracts.MaxMessageSize assert would prove nothing.
func TestWidestEnvelopeFitsUnderHeadroom(t *testing.T) {
	encoded := widestWatchEventsEnvelope(t, contracts.MaxMessageSize)
	ceiling := MaxReassembledMessageSize(contracts.MaxMessageSize)
	assert.LessOrEqual(t, len(encoded), ceiling,
		"a max-sized payload in the widest WatchEvents fan-out must fit under the reassembled ceiling; "+
			"while payload and ceiling were equal it did not, and the drop had no recovery path")
	overhead := len(encoded) - contracts.MaxMessageSize
	assert.Positive(t, overhead, "the envelope must actually cost something, or this proves nothing")
	assert.Less(t, overhead, contracts.InnerEnvelopeHeadroom/2,
		"envelope overhead has grown into over half the headroom (%d of %d bytes); "+
			"raise contracts.InnerEnvelopeHeadroom rather than letting it converge", overhead, contracts.InnerEnvelopeHeadroom)
}

// TestInnerRpcEnvelopeFitsUnderHeadroom is the file-read / unary-RPC twin of
// TestWidestEnvelopeFitsUnderHeadroom: a non-WatchEvents producer must not
// silently be the wider case.
func TestInnerRpcEnvelopeFitsUnderHeadroom(t *testing.T) {
	encoded := widestInnerRpcEnvelope(t, contracts.MaxMessageSize)
	ceiling := MaxReassembledMessageSize(contracts.MaxMessageSize)
	assert.LessOrEqual(t, len(encoded), ceiling)
	overhead := len(encoded) - contracts.MaxMessageSize
	assert.Positive(t, overhead)
	assert.Less(t, overhead, contracts.InnerEnvelopeHeadroom/2,
		"InnerRpc envelope overhead has grown into over half the headroom (%d of %d bytes); "+
			"raise contracts.InnerEnvelopeHeadroom rather than letting it converge", overhead, contracts.InnerEnvelopeHeadroom)
}

// TestHeadroomCoversConfiguredMaxMessageSize pins that headroom is enough at
// non-default payload sizes too -- not only at the 16 MiB default -- so a
// varint-length growth or nesting change cannot leave larger configs short.
func TestHeadroomCoversConfiguredMaxMessageSize(t *testing.T) {
	for _, size := range []int{1024 * 1024, 4 * 1024 * 1024, contracts.MaxConfigurableMessageSize} {
		t.Run(fmt.Sprintf("%d", size), func(t *testing.T) {
			encoded := widestWatchEventsEnvelope(t, size)
			assert.LessOrEqual(t, len(encoded), MaxReassembledMessageSize(size),
				"widest fan-out at payload %d must fit under MaxReassembledMessageSize", size)
			overhead := len(encoded) - size
			assert.Less(t, overhead, contracts.InnerEnvelopeHeadroom/2,
				"overhead at payload %d (%d) ate half of headroom %d", size, overhead, contracts.InnerEnvelopeHeadroom)
		})
	}
}

func TestResolveAndValidateMaxMessageSize(t *testing.T) {
	assert.Equal(t, contracts.MaxMessageSize, ResolveMaxMessageSize(0))
	assert.Equal(t, contracts.MaxMessageSize, ResolveMaxMessageSize(-1))
	assert.Equal(t, 32*1024*1024, ResolveMaxMessageSize(32*1024*1024))
	assert.Equal(t, contracts.MaxMessageSize+contracts.InnerEnvelopeHeadroom, MaxReassembledMessageSize(contracts.MaxMessageSize))

	require.NoError(t, ValidateMaxMessageSize(contracts.MaxMessageSize))
	require.NoError(t, ValidateMaxMessageSize(contracts.MaxPlaintextPerChunk))
	require.NoError(t, ValidateMaxMessageSize(contracts.MaxConfigurableMessageSize))
	assert.Error(t, ValidateMaxMessageSize(contracts.MaxPlaintextPerChunk-1))
	assert.Error(t, ValidateMaxMessageSize(contracts.MaxConfigurableMessageSize+1))

	require.NoError(t, ValidateConfiguredMaxMessageSize(0))
	require.NoError(t, ValidateConfiguredMaxMessageSize(-1))
	require.NoError(t, ValidateConfiguredMaxMessageSize(contracts.MaxMessageSize))
	assert.Error(t, ValidateConfiguredMaxMessageSize(1))

	got, err := IntFromUint64(uint64(contracts.MaxMessageSize))
	require.NoError(t, err)
	assert.Equal(t, contracts.MaxMessageSize, got)
	_, err = IntFromUint64(^uint64(0))
	require.Error(t, err)

	assert.Equal(t, 8*1024*1024, NegotiatePayloadBudget(16*1024*1024, 8*1024*1024))
	assert.Equal(t, 8*1024*1024, NegotiatePayloadBudget(8*1024*1024, 16*1024*1024))
	assert.Equal(t, contracts.MaxMessageSize, NegotiatePayloadBudget(contracts.MaxMessageSize, contracts.MaxMessageSize))

	adopted, err := AdoptWireMaxMessageSize(uint64(contracts.MaxMessageSize))
	require.NoError(t, err)
	assert.Equal(t, contracts.MaxMessageSize, adopted)
	_, err = AdoptWireMaxMessageSize(0)
	require.ErrorContains(t, err, "no max_message_size")
	_, err = AdoptWireMaxMessageSize(uint64(contracts.MaxPlaintextPerChunk - 1))
	require.Error(t, err)
	_, err = AdoptWireMaxMessageSize(uint64(contracts.MaxConfigurableMessageSize + 1))
	require.Error(t, err)
	_, err = AdoptWireMaxMessageSize(^uint64(0))
	require.Error(t, err)
}

func widestWatchEventsEnvelope(t *testing.T, payloadSize int) []byte {
	t.Helper()
	agentMsg := &leapmuxv1.AgentChatMessage{
		Id:                 strings.Repeat("m", 128),
		Source:             leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		Content:            make([]byte, payloadSize),
		Seq:                int64(^uint64(0) >> 1),
		CreatedAt:          "2026-07-25T00:00:00.000000000Z",
		ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		AgentProvider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Depth:              5,
		ParentSpanId:       strings.Repeat("p", 128),
		SpanId:             strings.Repeat("s", 128),
		SpanType:           "commandExecution" + strings.Repeat("x", 100),
		SpanColor:          7,
		SpanLines:          "[" + strings.Repeat(`"abcdefgh",`, 199) + `"abcdefgh"]`,
		PreviousSeq:        int64(^uint64(0) >> 1),
		LandmarkKind:       leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED,
	}
	watch := &leapmuxv1.WatchEventsResponse{
		Event: &leapmuxv1.WatchEventsResponse_AgentEvent{
			AgentEvent: &leapmuxv1.AgentEvent{
				AgentId: strings.Repeat("a", 128),
				Event:   &leapmuxv1.AgentEvent_AgentMessage{AgentMessage: agentMsg},
			},
		},
	}
	watchBytes, err := proto.Marshal(watch)
	require.NoError(t, err)
	envelope := &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_Stream{
			Stream: &leapmuxv1.InnerStreamMessage{
				Payload: watchBytes,
				End:     true,
				Error:   &leapmuxv1.RpcError{Code: int32(^uint32(0) >> 1), Message: strings.Repeat("e", 4096)},
			},
		},
	}
	encoded, err := proto.Marshal(envelope)
	require.NoError(t, err)
	return encoded
}

// widestInnerRpcEnvelope wraps a payloadSize payload in a unary response. A
// response carries its payload or its error, never both, so the widest one is
// the largest payload.
func widestInnerRpcEnvelope(t *testing.T, payloadSize int) []byte {
	t.Helper()
	envelope := &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_Response{
			Response: NewPayloadResponse(make([]byte, payloadSize)),
		},
	}
	encoded, err := proto.Marshal(envelope)
	require.NoError(t, err)
	return encoded
}

// TestUserEventsURL_RoundTripsThroughTheHubReader proves the client's writer
// and the hub's reader agree on the query vocabulary: both spell the param
// names through contracts.WSParam*.
func TestUserEventsURL_RoundTripsThroughTheHubReader(t *testing.T) {
	raw, err := UserEventsURL("https://hub", UserEventsOptions{
		WorkspaceIDs: []string{"w1", "w2"},
		ClientID:     "tab-inst-1", LayoutSync: "full",
	})
	require.NoError(t, err)
	u, err := url.Parse(raw)
	require.NoError(t, err)
	assert.Equal(t, "full", u.Query().Get(contracts.WSParamLayoutSync))
	assert.Equal(t, "w1,w2", u.Query().Get(contracts.WSParamWorkspaceIDs))
	clientID, err := ParseUserEventsClientIDFromQuery(u.Query())
	require.NoError(t, err)
	assert.Equal(t, "tab-inst-1", clientID)
}

func TestValidateUserEventsClientID(t *testing.T) {
	t.Parallel()
	require.NoError(t, ValidateUserEventsClientID(""))
	require.NoError(t, ValidateUserEventsClientID("tab-123"))
	require.NoError(t, ValidateUserEventsClientID(strings.Repeat("a", MaxUserEventsClientIDBytes)))
	require.Error(t, ValidateUserEventsClientID(strings.Repeat("a", MaxUserEventsClientIDBytes+1)))
	require.Error(t, ValidateUserEventsClientID("bad:lane"))
	require.Error(t, ValidateUserEventsClientID("bad\x00nul"))
	require.Error(t, ValidateUserEventsClientID(string([]byte{0xff, 0xfe})))
}

func TestUserEventsURLAndParsers(t *testing.T) {
	t.Run("round trips topics, layout workspace, and binary layout cursor", func(t *testing.T) {
		rawCursor := []byte{0x00, 0xff, 0x10, 0x20, 0xab, 0xcd, 0xef}
		got, err := UserEventsURL("https://hub.example", UserEventsOptions{
			WorkspaceIDs: []string{"w1", "w2"},
			Topics: []leapmuxv1.UserEventTopic{
				leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS,
				leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_LAYOUT_JOURNAL,
				leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS, // duplicate deduped
			},
			LayoutWorkspaceID: "ws-layout",
			LayoutAfterCursor: rawCursor,
		})
		require.NoError(t, err)
		u, err := url.Parse(got)
		require.NoError(t, err)
		assert.Equal(t, "wss", u.Scheme)
		assert.Equal(t, contracts.WSRouteUserEvents, u.Path)

		topics, err := ParseUserEventsTopicsFromQuery(u.Query())
		require.NoError(t, err)
		assert.Equal(t, []leapmuxv1.UserEventTopic{
			leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS,
			leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_LAYOUT_JOURNAL,
		}, topics)
		assert.Equal(t, "ws-layout", ParseLayoutWorkspaceIDFromQuery(u.Query()))

		decodedCursor, err := ParseLayoutCursorFromQuery(u.Query())
		require.NoError(t, err)
		assert.Equal(t, rawCursor, decodedCursor)
	})

	t.Run("rejects unspecified and unknown topics with ErrInvalidUserEventTopic", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			topics []leapmuxv1.UserEventTopic
		}{
			{name: "unspecified", topics: []leapmuxv1.UserEventTopic{leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_UNSPECIFIED}},
			{name: "unknown positive ordinal", topics: []leapmuxv1.UserEventTopic{leapmuxv1.UserEventTopic(99)}},
			{name: "unknown negative ordinal", topics: []leapmuxv1.UserEventTopic{leapmuxv1.UserEventTopic(-1)}},
			{name: "valid followed by unspecified", topics: []leapmuxv1.UserEventTopic{
				leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS,
				leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_UNSPECIFIED,
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := UserEventsURL("https://hub.example", UserEventsOptions{Topics: tc.topics})
				require.Error(t, err)
				assert.Empty(t, got)
				assert.ErrorIs(t, err, ErrInvalidUserEventTopic)
			})
		}
	})

	t.Run("absent topics and layout cursor return nil", func(t *testing.T) {
		topics, err := ParseUserEventsTopicsFromQuery(url.Values{})
		require.NoError(t, err)
		assert.Nil(t, topics)

		cursor, err := ParseLayoutCursorFromQuery(url.Values{})
		require.NoError(t, err)
		assert.Nil(t, cursor)
	})

	t.Run("rejects unknown or empty topic names", func(t *testing.T) {
		for _, raw := range []string{"unknown", "workers,bogus", "workers,", ",state", "crdt"} {
			_, err := ParseUserEventsTopicsFromQuery(url.Values{wsParamTopics: {raw}})
			require.Error(t, err, "topics=%q must fail", raw)
		}
	})

	t.Run("rejects invalid base64 layout cursor", func(t *testing.T) {
		_, err := ParseLayoutCursorFromQuery(url.Values{wsParamLayoutAfterCursor: {"***not-base64***"}})
		require.Error(t, err)
	})

	t.Run("round trips state topic", func(t *testing.T) {
		got, err := UserEventsURL("https://hub.example", UserEventsOptions{
			Topics: []leapmuxv1.UserEventTopic{
				leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_STATE,
				leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_STATE,
			},
		})
		require.NoError(t, err)
		u, err := url.Parse(got)
		require.NoError(t, err)
		assert.Equal(t, "state", u.Query().Get(wsParamTopics))

		topics, err := ParseUserEventsTopicsFromQuery(u.Query())
		require.NoError(t, err)
		assert.Equal(t, []leapmuxv1.UserEventTopic{
			leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_STATE,
		}, topics)
	})

	t.Run("deduplicates and trims whitespace in topics query", func(t *testing.T) {
		topics, err := ParseUserEventsTopicsFromQuery(url.Values{wsParamTopics: {" state , workers , state "}})
		require.NoError(t, err)
		assert.Equal(t, []leapmuxv1.UserEventTopic{
			leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_STATE,
			leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS,
		}, topics)

		blankTopics, err := ParseUserEventsTopicsFromQuery(url.Values{wsParamTopics: {"   "}})
		require.NoError(t, err)
		assert.Nil(t, blankTopics)
	})
}

func TestTruncateCloseReason(t *testing.T) {
	t.Run("keeps empty and within-limit strings unchanged", func(t *testing.T) {
		assert.Equal(t, "", TruncateCloseReason(""))
		exact := strings.Repeat("a", maxCloseReasonBytes)
		assert.Equal(t, exact, TruncateCloseReason(exact))
	})

	t.Run("truncates ASCII at 123 bytes", func(t *testing.T) {
		got := TruncateCloseReason(strings.Repeat("a", 200))
		assert.Len(t, got, maxCloseReasonBytes)
		assert.True(t, utf8.ValidString(got))
	})

	t.Run("does not split a 3-byte rune straddling byte 123", func(t *testing.T) {
		// 121 ASCII bytes + 3-byte rune ('한' = 3 bytes, occupies 121..123) + trailing ASCII.
		in := strings.Repeat("a", 121) + "한" + "tail"
		got := TruncateCloseReason(in)
		assert.Equal(t, strings.Repeat("a", 121), got)
		assert.LessOrEqual(t, len(got), maxCloseReasonBytes)
		assert.True(t, utf8.ValidString(got))
	})

	t.Run("keeps a 3-byte rune ending exactly at byte 123", func(t *testing.T) {
		in := strings.Repeat("a", 120) + "한" + "tail"
		got := TruncateCloseReason(in)
		assert.Equal(t, strings.Repeat("a", 120)+"한", got)
		assert.Len(t, got, maxCloseReasonBytes)
		assert.True(t, utf8.ValidString(got))
	})

	t.Run("does not split a 4-byte rune straddling byte 123", func(t *testing.T) {
		// 121 ASCII bytes + 4-byte rune (occupies 121..124).
		in := strings.Repeat("a", 121) + "🚀" + "tail"
		got := TruncateCloseReason(in)
		assert.Equal(t, strings.Repeat("a", 121), got)
		assert.LessOrEqual(t, len(got), maxCloseReasonBytes)
		assert.True(t, utf8.ValidString(got))
	})
}

func TestUserEventsPolicyCloseReasonFormatAndParse(t *testing.T) {
	for _, code := range []string{"not_found", "failed_precondition", "invalid_argument", "permission_denied"} {
		t.Run("round trips "+code, func(t *testing.T) {
			formatted := FormatUserEventsPolicyCloseReason(code, "workspace missing")
			assert.Equal(t, code+": workspace missing", formatted)
			gotCode, gotMsg, ok := ParseUserEventsPolicyCloseReason(formatted)
			require.True(t, ok)
			assert.Equal(t, code, gotCode)
			assert.Equal(t, "workspace missing", gotMsg)
		})

		t.Run("round trips "+code+" with empty message", func(t *testing.T) {
			formatted := FormatUserEventsPolicyCloseReason(code, "")
			assert.Equal(t, code, formatted)
			gotCode, gotMsg, ok := ParseUserEventsPolicyCloseReason(formatted)
			require.True(t, ok)
			assert.Equal(t, code, gotCode)
			assert.Equal(t, "", gotMsg)
		})
	}

	t.Run("truncates overlong multi-byte message to valid UTF-8 <= 123 bytes", func(t *testing.T) {
		longMsg := strings.Repeat("가", 60)
		formatted := FormatUserEventsPolicyCloseReason("not_found", longMsg)
		assert.LessOrEqual(t, len(formatted), maxCloseReasonBytes)
		assert.True(t, utf8.ValidString(formatted))
		gotCode, gotMsg, ok := ParseUserEventsPolicyCloseReason(formatted)
		require.True(t, ok)
		assert.Equal(t, "not_found", gotCode)
		assert.NotEmpty(t, gotMsg)
		assert.True(t, utf8.ValidString(gotMsg))
	})

	t.Run("empty or whitespace code returns truncated message without leading separator", func(t *testing.T) {
		assert.Equal(t, "workspace missing", FormatUserEventsPolicyCloseReason("", "workspace missing"))
		assert.Equal(t, "workspace missing", FormatUserEventsPolicyCloseReason("   \t ", "  workspace missing  "))
		assert.Equal(t, "", FormatUserEventsPolicyCloseReason("   ", "   "))

		overlong := strings.Repeat("가", 60)
		got := FormatUserEventsPolicyCloseReason(" ", overlong)
		assert.LessOrEqual(t, len(got), maxCloseReasonBytes)
		assert.True(t, utf8.ValidString(got))
		assert.False(t, strings.HasPrefix(got, ": "))
		assert.NotEmpty(t, got)
	})

	t.Run("rejects unrecognized or non-structured reasons", func(t *testing.T) {
		for _, reason := range []string{
			"",
			contracts.CloseReasonTooManyConnections,
			contracts.CloseReasonForbidden,
			"internal: unexpected failure",
			"not_found_extra: nope",
			"plain error message",
		} {
			code, msg, ok := ParseUserEventsPolicyCloseReason(reason)
			assert.False(t, ok, "reason=%q must not match", reason)
			assert.Empty(t, code)
			assert.Empty(t, msg)
		}
	})
}

func TestOpenUserEventsWS_AuthorizationHeader(t *testing.T) {
	for _, tc := range []struct {
		name        string
		bearerToken string
		wantPresent bool
		wantValue   string
	}{
		{
			name:        "empty bearerToken omits Authorization header",
			bearerToken: "",
			wantPresent: false,
		},
		{
			name:        "non-empty bearerToken sets Authorization Bearer header",
			bearerToken: "secret-token",
			wantPresent: true,
			wantValue:   "Bearer secret-token",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			headersCh := make(chan http.Header, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				headersCh <- r.Header.Clone()
				conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
					Subprotocols: []string{contracts.WSSubprotocolUserEventsRelay},
				})
				if err != nil {
					return
				}
				_ = conn.Close(websocket.StatusNormalClosure, "")
			}))
			t.Cleanup(srv.Close)

			ws, err := OpenUserEventsWS(t.Context(), srv.Client(), srv.URL, tc.bearerToken, UserEventsOptions{})
			require.NoError(t, err)
			t.Cleanup(func() { _ = ws.Close(websocket.StatusNormalClosure, "") })

			hdr := <-headersCh
			values, present := hdr["Authorization"]
			assert.Equal(t, tc.wantPresent, present)
			if tc.wantPresent {
				assert.Equal(t, []string{tc.wantValue}, values)
			}
		})
	}
}

func TestOpenUserEventsWS_TransportDialFailureIsNotHandshakeError(t *testing.T) {
	_, err := OpenUserEventsWS(t.Context(), nil, "http://"+testutil.RefusedAddr, "token", UserEventsOptions{})
	require.Error(t, err)
	var hsErr *HandshakeError
	assert.NotErrorAs(t, err, &hsErr, "transport dial failure with no HTTP response must not return *HandshakeError")
	assert.ErrorContains(t, err, "dial /ws/userevents:")
}

func TestOpenUserEventsWS_CapsHandshakeErrorBodyAt1024Bytes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(strings.Repeat("a", 1024) + strings.Repeat("b", 512)))
	}))
	t.Cleanup(srv.Close)

	_, err := OpenUserEventsWS(t.Context(), srv.Client(), srv.URL, "token", UserEventsOptions{})
	require.Error(t, err)
	var hsErr *HandshakeError
	require.ErrorAs(t, err, &hsErr)
	assert.Equal(t, http.StatusForbidden, hsErr.StatusCode)
	assert.Len(t, hsErr.Body, 1024)
	assert.Equal(t, strings.Repeat("a", 1024), hsErr.Body)
}

func TestOpenUserEventsWS_SurfacesHTTPHandshakeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "scope forbidden", http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)

	_, err := OpenUserEventsWS(t.Context(), srv.Client(), srv.URL, "token", UserEventsOptions{})
	require.Error(t, err)
	var hsErr *HandshakeError
	require.ErrorAs(t, err, &hsErr)
	assert.Equal(t, http.StatusForbidden, hsErr.StatusCode)
	assert.Equal(t, "scope forbidden", hsErr.Body)
	assert.Contains(t, err.Error(), "HTTP 403")
}

func TestOpenUserEventsWS_RejectsInvalidTopicBeforeDialing(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.Error(w, "should not be dialed", http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)

	for _, topic := range []leapmuxv1.UserEventTopic{
		leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_UNSPECIFIED,
		leapmuxv1.UserEventTopic(99),
	} {
		_, err := OpenUserEventsWS(t.Context(), srv.Client(), srv.URL, "token", UserEventsOptions{
			Topics: []leapmuxv1.UserEventTopic{topic},
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrInvalidUserEventTopic)
	}
	assert.Zero(t, hits.Load(), "invalid topic must fail before dialing the server")
}

func TestIsTooManyConnectionsError(t *testing.T) {
	assert.False(t, IsTooManyConnectionsError(nil))
	assert.False(t, IsTooManyConnectionsError(errors.New("plain error")))
	assert.False(t, IsTooManyConnectionsError(websocket.CloseError{
		Code:   websocket.StatusPolicyViolation,
		Reason: contracts.CloseReasonForbidden,
	}))
	assert.True(t, IsTooManyConnectionsError(websocket.CloseError{
		Code:   websocket.StatusPolicyViolation,
		Reason: contracts.CloseReasonTooManyConnections,
	}))
	assert.True(t, IsTooManyConnectionsError(fmt.Errorf("dial relay: %w", websocket.CloseError{
		Code:   websocket.StatusPolicyViolation,
		Reason: contracts.CloseReasonTooManyConnections,
	})))
}

func TestConnectErrorFromWebSocket(t *testing.T) {
	t.Run("nil and unclassified errors return false", func(t *testing.T) {
		for _, err := range []error{
			nil,
			errors.New("network reset"),
			websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: contracts.CloseReasonSnapshotTooLarge},
			&HandshakeError{StatusCode: http.StatusInternalServerError, Body: "boom", Err: errors.New("500")},
		} {
			got, ok := ConnectErrorFromWebSocket(err)
			assert.False(t, ok, "err=%v must not match", err)
			assert.Nil(t, got)
		}
	})

	t.Run("ErrInvalidUserEventTopic maps to CodeInvalidArgument", func(t *testing.T) {
		raw := fmt.Errorf("%w: %v", ErrInvalidUserEventTopic, leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_UNSPECIFIED)
		got, ok := ConnectErrorFromWebSocket(raw)
		require.True(t, ok)
		assert.Equal(t, connect.CodeInvalidArgument, got.Code())
		assert.Equal(t, raw.Error(), got.Message())
		assert.ErrorIs(t, got, ErrInvalidUserEventTopic)
	})

	t.Run("WebSocket close errors map to Connect codes and preserve cause", func(t *testing.T) {
		cases := []struct {
			name     string
			closeErr websocket.CloseError
			wantCode connect.Code
			wantMsg  string
		}{
			{
				name:     "too_many_connections",
				closeErr: websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: contracts.CloseReasonTooManyConnections},
				wantCode: connect.CodeUnavailable,
				wantMsg:  "the Hub rejected the connection: too many open connections",
			},
			{
				name:     "try_again_later with reason",
				closeErr: websocket.CloseError{Code: websocket.StatusTryAgainLater, Reason: "restarting"},
				wantCode: connect.CodeUnavailable,
				wantMsg:  "restarting",
			},
			{
				name:     "try_again_later with empty reason",
				closeErr: websocket.CloseError{Code: websocket.StatusTryAgainLater},
				wantCode: connect.CodeUnavailable,
				wantMsg:  "the Hub is temporarily unavailable",
			},
			{
				name:     "forbidden token",
				closeErr: websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: contracts.CloseReasonForbidden},
				wantCode: connect.CodePermissionDenied,
				wantMsg:  "the Hub rejected the connection: permission denied",
			},
			{
				name:     "policy not_found",
				closeErr: websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: FormatUserEventsPolicyCloseReason("not_found", "workspace missing")},
				wantCode: connect.CodeNotFound,
				wantMsg:  "workspace missing",
			},
			{
				name:     "policy failed_precondition",
				closeErr: websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: FormatUserEventsPolicyCloseReason("failed_precondition", "cursor stale")},
				wantCode: connect.CodeFailedPrecondition,
				wantMsg:  "cursor stale",
			},
			{
				name:     "policy invalid_argument",
				closeErr: websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: FormatUserEventsPolicyCloseReason("invalid_argument", "bad cursor")},
				wantCode: connect.CodeInvalidArgument,
				wantMsg:  "bad cursor",
			},
			{
				name:     "policy permission_denied with empty message",
				closeErr: websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: FormatUserEventsPolicyCloseReason("permission_denied", "")},
				wantCode: connect.CodePermissionDenied,
				wantMsg:  "permission_denied",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				wrapped := fmt.Errorf("read: %w", tc.closeErr)
				got, ok := ConnectErrorFromWebSocket(wrapped)
				require.True(t, ok)
				assert.Equal(t, tc.wantCode, got.Code())
				assert.Equal(t, tc.wantMsg, got.Message())
				var gotClose websocket.CloseError
				require.ErrorAs(t, got, &gotClose)
				assert.Equal(t, tc.closeErr, gotClose)
			})
		}
	})

	t.Run("HandshakeError statuses map to Connect codes and preserve cause", func(t *testing.T) {
		cases := []struct {
			name     string
			status   int
			body     string
			wantCode connect.Code
			wantMsg  string
		}{
			{name: "400", status: http.StatusBadRequest, body: "unknown topic", wantCode: connect.CodeInvalidArgument, wantMsg: "unknown topic"},
			{name: "401", status: http.StatusUnauthorized, body: "expired token", wantCode: connect.CodeUnauthenticated, wantMsg: "expired token"},
			{name: "403", status: http.StatusForbidden, body: "missing scope", wantCode: connect.CodePermissionDenied, wantMsg: "missing scope"},
			{name: "404", status: http.StatusNotFound, body: "not found", wantCode: connect.CodeNotFound, wantMsg: "not found"},
			{name: "429", status: http.StatusTooManyRequests, body: "too many requests", wantCode: connect.CodeUnavailable, wantMsg: "too many requests"},
			{name: "503 empty body falls back to Error", status: http.StatusServiceUnavailable, body: "", wantCode: connect.CodeUnavailable, wantMsg: "dial /ws/userevents: HTTP 503: boom"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				hsErr := &HandshakeError{StatusCode: tc.status, Body: tc.body, Err: errors.New("boom")}
				got, ok := ConnectErrorFromWebSocket(hsErr)
				require.True(t, ok)
				assert.Equal(t, tc.wantCode, got.Code())
				assert.Equal(t, tc.wantMsg, got.Message())
				var unwrapped *HandshakeError
				require.ErrorAs(t, got, &unwrapped)
				assert.Same(t, hsErr, unwrapped)
			})
		}
	})
}

// It lives here rather than in the hub service suite because the function
// moved to sit beside UserEventsURL, which writes the very keys it reads.
