// Package channelwire provides shared wire-format helpers and constants for
// the E2EE channel relay protocol used between Frontend/Desktop and Hub.
package channelwire

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect/v2"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"

	"github.com/leapmux/leapmux/generated/contracts"
)

// The wire-protocol limits both ends must agree on are owned by
// contracts/wire.json and generated into
// github.com/leapmux/leapmux/generated/contracts (and into
// frontend/src/generated/contracts for the browser); consumers import that
// package directly -- one Go spelling per contract constant. The
// derivations (contracts.MaxPlaintextPerChunk, contracts.DefaultMaxReassembledMessageSize,
// contracts.SessionKeyHardCeiling) are computed by the generator, so neither language
// re-derives them. Go-only limits (WSReadLimit, UserEventsReadLimit) stay
// hand-written here, but WSReadLimit reads the contract's chunk cap so the
// two cannot drift apart.
const (
	// WSReadLimit is the WebSocket per-message read limit for channel relays.
	// It must exceed contracts.MaxCiphertextForChunk to accommodate the
	// 4-byte length prefix and protobuf framing of a ChannelMessage; the
	// 4096 slack covers that framing.
	WSReadLimit = contracts.MaxCiphertextForChunk + 4096
)

// ResolveMaxMessageSize maps a configured max_message_size to the effective
// payload budget. Non-positive values mean "use the protocol default".
func ResolveMaxMessageSize(n int) int {
	if n <= 0 {
		return contracts.MaxMessageSize
	}
	return n
}

// MaxReassembledMessageSize returns the receive/send-gate ceiling for a
// (resolved) payload budget: the budget plus contracts.InnerEnvelopeHeadroom.
func MaxReassembledMessageSize(maxMessageSize int) int {
	return maxMessageSize + contracts.InnerEnvelopeHeadroom
}

// ValidateMaxMessageSize checks a configured (or negotiated) payload budget.
// Zero/negative are allowed at config load time (ResolveMaxMessageSize maps
// them to the default); call this only for strictly positive values, or after
// resolving. Open-path negotiation always validates the absolute resolved size.
func ValidateMaxMessageSize(n int) error {
	if n < contracts.MaxPlaintextPerChunk {
		return fmt.Errorf("max_message_size %d is below the floor of %d (contracts.MaxPlaintextPerChunk)", n, contracts.MaxPlaintextPerChunk)
	}
	if n > contracts.MaxConfigurableMessageSize {
		return fmt.Errorf("max_message_size %d exceeds the ceiling of %d (contracts.MaxConfigurableMessageSize)", n, contracts.MaxConfigurableMessageSize)
	}
	return nil
}

// ValidateConfiguredMaxMessageSize validates an operator-facing config value.
// Non-positive means "use the protocol default" and is accepted without
// bounds checks; positive values must pass ValidateMaxMessageSize.
func ValidateConfiguredMaxMessageSize(n int) error {
	if n <= 0 {
		return nil
	}
	return ValidateMaxMessageSize(n)
}

// IntFromUint64 converts a negotiated wire size to int, rejecting values that
// cannot be represented on this architecture (mirrors the tunnel client's
// open-path overflow guard).
func IntFromUint64(n uint64) (int, error) {
	maxInt := uint64(^uint(0) >> 1)
	if n > maxInt {
		return 0, fmt.Errorf("max_message_size %d overflows int", n)
	}
	return int(n), nil
}

// NegotiatePayloadBudget returns min(hub, worker) for two already-validated
// (or already-resolved) positive payload budgets. Hub↔Worker open always
// agrees this value; keep the rule in one place so session and any future
// verifier cannot drift.
func NegotiatePayloadBudget(hub, worker int) int {
	if worker < hub {
		return worker
	}
	return hub
}

// AdoptWireMaxMessageSize parses a ChannelOpen / OpenChannelResponse
// max_message_size wire field: reject zero (missing / version skew), overflow,
// and out-of-bounds values. Callers that need peer-specific ceilings (e.g. hub
// max) apply those after this returns.
func AdoptWireMaxMessageSize(wire uint64) (int, error) {
	if wire == 0 {
		return 0, fmt.Errorf("no max_message_size")
	}
	n, err := IntFromUint64(wire)
	if err != nil {
		return 0, err
	}
	if err := ValidateMaxMessageSize(n); err != nil {
		return 0, err
	}
	return n, nil
}

// NewErrorResponse is the single constructor for an error InnerRpcResponse, the
// envelope that every Go sender of one emits when an inner RPC fails:
//
//   - the tunnel client's Channel.deliverRPCError
//   - the worker session's channelSender.sendError
//   - the worker control-IPC Router, in CallInner, dispatchLocal and
//     responseCollector.toResponse
//
// Routing every sender through one constructor keeps the error shape in one
// place, alongside the chunk/message ceilings both ends of the channel must
// also agree on -- so a future field (a retryable bit, a category) lands once
// instead of in several packages whose tests would only notice the day they
// disagree.
func NewErrorResponse(code int32, message string) *leapmuxv1.InnerRpcResponse {
	return NewDomainErrorResponse(code, message, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED)
}

// NewDomainErrorResponse constructs an error InnerRpcResponse annotated with
// the originating subsystem domain.
func NewDomainErrorResponse(code int32, message string, domain leapmuxv1.RpcErrorDomain) *leapmuxv1.InnerRpcResponse {
	return NewErrorResponseWithDetails(code, message, domain, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
}

// NewErrorResponseWithDetails constructs an error InnerRpcResponse annotated
// with the originating subsystem domain and machine-readable reason.
func NewErrorResponseWithDetails(code int32, message string, domain leapmuxv1.RpcErrorDomain, reason leapmuxv1.RpcErrorReason) *leapmuxv1.InnerRpcResponse {
	return &leapmuxv1.InnerRpcResponse{Result: &leapmuxv1.InnerRpcResponse_Error{
		Error: &leapmuxv1.RpcError{Code: code, Message: message, Domain: domain, Reason: reason},
	}}
}

// NewPayloadResponse is the constructor for a successful InnerRpcResponse that
// carries payload, the serialized response message. It selects the payload
// case even for an empty payload, so a reader that switches on the result
// case sees a success.
func NewPayloadResponse(payload []byte) *leapmuxv1.InnerRpcResponse {
	return &leapmuxv1.InnerRpcResponse{Result: &leapmuxv1.InnerRpcResponse_Payload{Payload: payload}}
}

// RPCError is the Go error for an RpcError, the error that an inner RPC
// answered in-band: in InnerRpcResponse.error or InnerStreamMessage.error.
// Code is a google.rpc.Code value, which gRPC and Connect number alike.
//
// Every Go reader of an in-band error builds this one type through ErrorOf, so
// each path keeps the code and states the error in one wording, and a caller
// reads the code with errors.As instead of parsing a message. A tunnel channel
// reports a frame that it rejects with this type too, as ResourceExhausted, so
// CallRPC returns one shape whether the worker or the channel failed the call.
type RPCError struct {
	Code    int32
	Message string
	Domain  leapmuxv1.RpcErrorDomain
	Reason  leapmuxv1.RpcErrorReason
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("rpc error (code %d): %s", e.Code, e.Message)
}

// ConnectError returns e as a Connect error with the same code and message,
// and with e as its cause. Connect numbers its codes as google.rpc.Code does,
// from Canceled (1) to Unauthenticated (16). Any other value, OK (0) included,
// becomes Unknown: an in-band error is a failure even when its code states
// none, and Unknown is the code that no caller reads as a specific failure.
func (e *RPCError) ConnectError() *connect.Error {
	code := connect.CodeUnknown
	if e.Code >= int32(connect.CodeCanceled) && e.Code <= int32(connect.CodeUnauthenticated) {
		code = connect.Code(e.Code)
	}
	return connect.NewError(code, e.Message).WithCause(e)
}

// ErrorOf returns the error that rpcErr carries, as an *RPCError, or nil when
// rpcErr is nil. It returns the error interface, not the pointer, so that a
// caller that returns its result directly can never return a non-nil error
// that holds a nil pointer.
func ErrorOf(rpcErr *leapmuxv1.RpcError) error {
	if rpcErr == nil {
		return nil
	}
	return &RPCError{
		Code:    rpcErr.GetCode(),
		Message: rpcErr.GetMessage(),
		Domain:  rpcErr.GetDomain(),
		Reason:  rpcErr.GetReason(),
	}
}

// NewStreamError is the single constructor for the InnerStreamMessage that
// fails a stream. It sets End as well as Error, because the frame ends the
// stream, and a reader that checks only End must stop too.
func NewStreamError(code int32, message string) *leapmuxv1.InnerStreamMessage {
	return NewStreamDomainError(code, message, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED)
}

// NewStreamDomainError constructs a stream-ending error annotated with the
// originating subsystem domain.
func NewStreamDomainError(code int32, message string, domain leapmuxv1.RpcErrorDomain) *leapmuxv1.InnerStreamMessage {
	return NewStreamErrorWithDetails(code, message, domain, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
}

// NewStreamErrorWithDetails constructs a stream-ending error annotated with
// the originating subsystem domain and machine-readable reason.
func NewStreamErrorWithDetails(code int32, message string, domain leapmuxv1.RpcErrorDomain, reason leapmuxv1.RpcErrorReason) *leapmuxv1.InnerStreamMessage {
	return &leapmuxv1.InnerStreamMessage{End: true, Error: &leapmuxv1.RpcError{Code: code, Message: message, Domain: domain, Reason: reason}}
}

// FrameSealer and FrameOpener are the halves of a Noise session that a frame needs.
type FrameSealer interface {
	Encrypt(ad, plaintext []byte) ([]byte, error)
}

type FrameOpener interface {
	Decrypt(ad, ciphertext []byte) ([]byte, error)
}

// FrameAssociatedData binds every ChannelMessage field except the ciphertext
// to the frame's AEAD tag.
func FrameAssociatedData(channelID string, correlationID uint64, flags leapmuxv1.ChannelMessageFlags) []byte {
	ad := make([]byte, 12+len(channelID))
	binary.BigEndian.PutUint64(ad[:8], correlationID)
	binary.BigEndian.PutUint32(ad[8:12], uint32(flags))
	copy(ad[12:], channelID)
	return ad
}

// SealChannelMessage encrypts one chunk and builds its envelope from the same
// values that form the associated data.
func SealChannelMessage(session FrameSealer, channelID string, correlationID uint64, flags leapmuxv1.ChannelMessageFlags, plaintext []byte) (*leapmuxv1.ChannelMessage, error) {
	ciphertext, err := session.Encrypt(FrameAssociatedData(channelID, correlationID, flags), plaintext)
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.ChannelMessage{
		ChannelId:     channelID,
		CorrelationId: correlationID,
		Flags:         flags,
		Ciphertext:    ciphertext,
	}, nil
}

// OpenChannelMessage authenticates and decrypts one received frame.
func OpenChannelMessage(session FrameOpener, msg *leapmuxv1.ChannelMessage) ([]byte, error) {
	ad := FrameAssociatedData(msg.GetChannelId(), msg.GetCorrelationId(), msg.GetFlags())
	return session.Decrypt(ad, msg.GetCiphertext())
}

// IsCloseNotification reports whether a frame has the complete close sentinel shape.
func IsCloseNotification(msg *leapmuxv1.ChannelMessage) bool {
	return msg.GetFlags() == leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_CLOSE &&
		msg.GetCorrelationId() == 0 && len(msg.GetCiphertext()) == 0
}

// CloseNotification builds the unauthenticated close sentinel. It carries no
// ciphertext and never enters the Noise cipher.
func CloseNotification(channelID string) *leapmuxv1.ChannelMessage {
	return &leapmuxv1.ChannelMessage{
		ChannelId: channelID,
		Flags:     leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_CLOSE,
	}
}

// HTTPToWS converts an http(s) URL to the corresponding ws(s) URL.
func HTTPToWS(rawURL string) string {
	if strings.HasPrefix(rawURL, "https://") {
		return "wss://" + rawURL[8:]
	}
	if strings.HasPrefix(rawURL, "http://") {
		return "ws://" + rawURL[7:]
	}
	return rawURL
}

// Go-only query parameters for /ws/userevents topic selection and layout
// journal streaming. Browser clients consume the default CRDT+workers feed
// without these parameters, so they stay Go-owned here rather than in a
// cross-language contract.
const (
	wsParamTopics            = "topics"
	wsParamLayoutWorkspaceID = "layout_workspace_id"
	wsParamLayoutAfterCursor = "layout_after_cursor"
)

// UserEventsOptions configures a /ws/userevents WebSocket subscription.
type UserEventsOptions struct {
	WorkspaceIDs      []string
	Topics            []leapmuxv1.UserEventTopic
	LayoutWorkspaceID string
	LayoutAfterCursor []byte
	ResumeCursor      *leapmuxv1.HLC
	ResumeEpoch       int64
}

type userEventTopicWire struct {
	topic leapmuxv1.UserEventTopic
	name  string
}

var userEventTopicTable = []userEventTopicWire{
	{topic: leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_CRDT, name: "crdt"},
	{topic: leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS, name: "workers"},
	{topic: leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_LAYOUT_JOURNAL, name: "layout_journal"},
}

// ErrInvalidUserEventTopic reports an unspecified or unrecognized UserEventTopic
// passed to UserEventsURL or OpenUserEventsWS.
var ErrInvalidUserEventTopic = errors.New("invalid user event topic")

func encodeUserEventTopic(topic leapmuxv1.UserEventTopic) (string, error) {
	for _, entry := range userEventTopicTable {
		if entry.topic == topic {
			return entry.name, nil
		}
	}
	return "", fmt.Errorf("%w: %v", ErrInvalidUserEventTopic, topic)
}

func parseUserEventTopic(name string) (leapmuxv1.UserEventTopic, bool) {
	for _, entry := range userEventTopicTable {
		if entry.name == name {
			return entry.topic, true
		}
	}
	return leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_UNSPECIFIED, false
}

// UserEventsURL builds the per-user WebSocket URL the hub serves at
// /ws/userevents with optional workspace filters, topic selection, layout
// journal cursor, and CRDT resume cursor. baseURL is an http(s) URL; it is
// rewritten to ws(s) via HTTPToWS. The authenticated session implies the user;
// no user_id query parameter is required.
//
// opts.ResumeCursor is the client's last-applied canonical HLC (nil on a first
// connect, which makes the hub send a full snapshot); opts.ResumeEpoch is the
// current_epoch it saw it under (0 when there is no cursor). The hub falls back
// to a full snapshot when the cursor is nil/zero or at/below the op-retention
// watermark. Returns ErrInvalidUserEventTopic when opts.Topics contains an
// unspecified or unknown topic.
func UserEventsURL(baseURL string, opts UserEventsOptions) (string, error) {
	q := url.Values{}
	if len(opts.WorkspaceIDs) > 0 {
		q.Set(contracts.WSParamWorkspaceIDs, strings.Join(opts.WorkspaceIDs, ","))
	}
	if len(opts.Topics) > 0 {
		names := make([]string, 0, len(opts.Topics))
		seen := make(map[string]bool, len(opts.Topics))
		for _, topic := range opts.Topics {
			name, err := encodeUserEventTopic(topic)
			if err != nil {
				return "", err
			}
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
		q.Set(wsParamTopics, strings.Join(names, ","))
	}
	if opts.LayoutWorkspaceID != "" {
		q.Set(wsParamLayoutWorkspaceID, opts.LayoutWorkspaceID)
	}
	if len(opts.LayoutAfterCursor) > 0 {
		q.Set(wsParamLayoutAfterCursor, base64.RawURLEncoding.EncodeToString(opts.LayoutAfterCursor))
	}
	// Gate on the DECODER's own accept rule, not the weaker all-zero test.
	// hlcIsZero only rejects {0,0,""}, but DecodeResumeHLC rejects any
	// physical <= 0 (the shared corpus pins `{"raw": "0.4.c", "ok": false}`), so
	// a cursor like {Physical: 0, Logical: 7, ClientId: "c"} used to be written
	// onto the URL and then 400'd by the hub -- an error where the intent was to
	// omit the cursor and degrade to a full snapshot. Asking the decoder keeps
	// the encode and decode sides one rule instead of two that must agree.
	if resumeCursorEncodable(opts.ResumeCursor) {
		q.Set(contracts.WSParamResumeAfterHLC, EncodeResumeHLC(opts.ResumeCursor))
		q.Set(contracts.WSParamResumeEpoch, strconv.FormatInt(opts.ResumeEpoch, 10))
	}
	qs := q.Encode()
	if qs == "" {
		return HTTPToWS(baseURL) + contracts.WSRouteUserEvents, nil
	}
	return HTTPToWS(baseURL) + contracts.WSRouteUserEvents + "?" + qs, nil
}

// ParseUserEventsTopicsFromQuery parses the optional comma-separated `topics`
// query parameter. Absent or empty returns (nil, nil), signalling the default
// subscription set. Unknown or blank topic tokens return an error.
func ParseUserEventsTopicsFromQuery(q url.Values) ([]leapmuxv1.UserEventTopic, error) {
	raw := strings.TrimSpace(q.Get(wsParamTopics))
	if raw == "" {
		return nil, nil
	}
	var topics []leapmuxv1.UserEventTopic
	seen := make(map[leapmuxv1.UserEventTopic]bool)
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			return nil, fmt.Errorf("empty topic in %s", wsParamTopics)
		}
		topic, ok := parseUserEventTopic(name)
		if !ok {
			return nil, fmt.Errorf("unknown user event topic %q", name)
		}
		if !seen[topic] {
			seen[topic] = true
			topics = append(topics, topic)
		}
	}
	return topics, nil
}

// ParseLayoutWorkspaceIDFromQuery returns the optional layout journal workspace
// scope parameter from a /ws/userevents URL query.
func ParseLayoutWorkspaceIDFromQuery(q url.Values) string {
	return strings.TrimSpace(q.Get(wsParamLayoutWorkspaceID))
}

// ParseLayoutCursorFromQuery decodes the optional base64 RawURLEncoding
// `layout_after_cursor` query parameter. Absent or empty returns (nil, nil).
func ParseLayoutCursorFromQuery(q url.Values) ([]byte, error) {
	raw := q.Get(wsParamLayoutAfterCursor)
	if raw == "" {
		return nil, nil
	}
	cursor, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("malformed %s: %w", wsParamLayoutAfterCursor, err)
	}
	return cursor, nil
}

// EncodeResumeHLC renders an HLC as the "<physical>.<logical>.<client_id>"
// triple carried in the resume_after_hlc query param. Inverse of
// DecodeResumeHLC.
func EncodeResumeHLC(h *leapmuxv1.HLC) string {
	return strconv.FormatInt(h.GetPhysical(), 10) + "." +
		strconv.FormatInt(h.GetLogical(), 10) + "." +
		h.GetClientId()
}

// DecodeResumeHLC parses the resume_after_hlc query param back into an HLC,
// returning nil for malformed input (non-numeric physical/logical, a
// `+`-signed number, missing client_id, or a client_id longer than 128 bytes
// as a sanity limit). Inverse of EncodeResumeHLC.
//
// The client_id limit counts UTF-8 BYTES, because `len` counts bytes: 128 bytes
// holds 128 ASCII characters but only about 42 CJK ones. The TypeScript decoder
// measures the same bytes (hlc.ts parseHlcWire), and the corpus pins both edges
// of the limit in each language.
//
// nil is NOT a silent degrade: the only caller, ParseResumeCursor, turns it
// into an error that the hub answers with HTTP 400 and the desktop sidecar
// answers with a rejected relay-open RPC. A malformed cursor is a client bug,
// and failing loudly beats limping along on full snapshots forever.
//
// plusSigned is rejected even though strconv.ParseInt accepts it, because the
// TS decoder (frontend/src/lib/crdt/hlc.ts parseHlcWire) does not — and neither
// encoder ever emits it. Silently accepting on one side only would mean a
// cursor the hub honours but the client considers corrupt (or vice versa).
// testdata/hlc_wire_corpus.json pins the agreed grammar from both languages.
func DecodeResumeHLC(raw string) *leapmuxv1.HLC {
	dot1 := strings.IndexByte(raw, '.')
	if dot1 <= 0 {
		return nil
	}
	dot2 := strings.IndexByte(raw[dot1+1:], '.')
	if dot2 <= 0 {
		return nil
	}
	dot2 += dot1 + 1
	physicalRaw, logicalRaw := raw[:dot1], raw[dot1+1:dot2]
	if plusSigned(physicalRaw) || plusSigned(logicalRaw) {
		return nil
	}
	physical, err := strconv.ParseInt(physicalRaw, 10, 64)
	if err != nil || physical <= 0 {
		return nil
	}
	logical, err := strconv.ParseInt(logicalRaw, 10, 64)
	if err != nil || logical < 0 {
		return nil
	}
	clientID := raw[dot2+1:]
	if clientID == "" || len(clientID) > 128 {
		return nil
	}
	return &leapmuxv1.HLC{Physical: physical, Logical: logical, ClientId: clientID}
}

// ParseResumeCursor validates a (resume_after_hlc, resume_epoch) pair from its
// raw wire strings into a cursor HLC + epoch. The single authority for "what
// counts as a well-formed cursor" so the hub (URL query params) and the desktop
// sidecar (proto fields) cannot drift: both decode the same two strings and
// apply the same strictness (a malformed cursor is a client bug, not a legacy
// client — callers surface the error rather than silently degrading).
//
// Both empty → (nil, 0, nil): a first connect. resume_epoch without a matching
// resume_after_hlc, or either field present-but-malformed, returns an error.
//
// The epoch is domain-checked, not merely parsed. `UserCrdtState.current_epoch`
// starts at 1 (`crdt.NewState`) and only increases, so zero and negative are
// not values the hub can hold — accepting them would let a client
// bug (a serializer that emits 0 for "unset") sail past this gate and fail
// silently downstream instead, where `decideResume`'s epoch equality just
// misses and degrades that client to a full snapshot on every single connect,
// forever, with nothing logged. That is precisely the "limping along on full
// snapshots" outcome this function exists to turn into a loud 400.
func ParseResumeCursor(hlcRaw, epochRaw string) (cursor *leapmuxv1.HLC, epoch int64, err error) {
	if hlcRaw == "" {
		if epochRaw != "" {
			return nil, 0, fmt.Errorf("resume_epoch requires resume_after_hlc")
		}
		return nil, 0, nil
	}
	cursor = DecodeResumeHLC(hlcRaw)
	if cursor == nil {
		return nil, 0, fmt.Errorf("malformed resume_after_hlc %q", hlcRaw)
	}
	if epochRaw == "" {
		// resume_after_hlc is present, so resume_epoch is required. A bare
		// ParseInt("") would report "malformed" for an absent value, misdirecting
		// debugging.
		return nil, 0, fmt.Errorf("resume_epoch required with resume_after_hlc")
	}
	// plusSigned for the same reason DecodeResumeHLC rejects it: ParseInt accepts
	// "+7" but neither producer emits it (both stringify a bigint), so allowing
	// it here would make this decoder laxer than the TS one it must match.
	if plusSigned(epochRaw) {
		return nil, 0, fmt.Errorf("malformed resume_epoch %q", epochRaw)
	}
	e, perr := strconv.ParseInt(epochRaw, 10, 64)
	if perr != nil {
		return nil, 0, fmt.Errorf("malformed resume_epoch %q", epochRaw)
	}
	if e <= 0 {
		return nil, 0, fmt.Errorf("out-of-range resume_epoch %q: epochs start at 1", epochRaw)
	}
	return cursor, e, nil
}

// ParseResumeCursorFromQuery extracts the resume params from a URL query and
// validates them via ParseResumeCursor.
//
// It lives HERE, next to UserEventsURL, because UserEventsURL is what WRITES
// these two keys -- so the reader and the writer of the query-param names are
// one file, and a rename cannot land on one side only. It previously sat in the
// hub's service package under the name `ParseResumeCursor`, shadowing the
// function it delegated to and putting the key literals two packages away from
// their producer.
func ParseResumeCursorFromQuery(q url.Values) (*leapmuxv1.HLC, int64, error) {
	return ParseResumeCursor(q.Get(contracts.WSParamResumeAfterHLC), q.Get(contracts.WSParamResumeEpoch))
}

// plusSigned reports whether s carries an explicit leading `+`.
// strconv.ParseInt accepts that form; the TS decoder's `^-?\d+$` does not, and
// no encoder emits it. Rejecting here keeps one grammar across both languages.
func plusSigned(s string) bool {
	return len(s) > 0 && s[0] == '+'
}

// resumeCursorEncodable reports whether `cursor` would survive the round trip
// through DecodeResumeHLC -- i.e. whether putting it on the wire produces a
// cursor the hub will accept rather than a 400.
//
// Defined SOLELY in terms of the decoder so the two can never diverge: any rule
// DecodeResumeHLC gains is automatically honoured here. That is also why there is
// no separate nil/zero pre-test -- EncodeResumeHLC is nil-safe (it reads the
// cursor through generated getters) and DecodeResumeHLC already rejects
// physical <= 0 and an empty client id, so the ordinary "first connect" nil/zero
// cursor falls out as false without a second, hand-maintained predicate to keep
// in sync.
func resumeCursorEncodable(cursor *leapmuxv1.HLC) bool {
	return DecodeResumeHLC(EncodeResumeHLC(cursor)) != nil
}

// ErrMalformedFrame identifies invalid framing or an undecodable protobuf.
var ErrMalformedFrame = errors.New("malformed frame")

// WriteFramedBytes writes a length-prefixed binary frame to a
// WebSocket. Wire format: [4 bytes big-endian length][payload].
// The shared wire format used by /ws/channel (ChannelMessage) and
// /ws/userevents (MarshaledEvent / WatchUserEvent); routing both
// writers through one helper keeps the framing spec in one place.
func WriteFramedBytes(ctx context.Context, ws *websocket.Conn, payload []byte) error {
	buf := make([]byte, contracts.LengthPrefixBytes+len(payload))
	binary.BigEndian.PutUint32(buf[:contracts.LengthPrefixBytes], uint32(len(payload)))
	copy(buf[contracts.LengthPrefixBytes:], payload)
	return ws.Write(ctx, websocket.MessageBinary, buf)
}

// ReadFramedBytes reads one length-prefixed binary frame from a
// WebSocket and returns the unwrapped payload (without the length
// prefix). Companion to WriteFramedBytes.
func ReadFramedBytes(ctx context.Context, ws *websocket.Conn) ([]byte, error) {
	_, data, err := ws.Read(ctx)
	if err != nil {
		return nil, err
	}
	if len(data) < contracts.LengthPrefixBytes {
		return nil, fmt.Errorf("%w: message too short (%d bytes)", ErrMalformedFrame, len(data))
	}
	length := binary.BigEndian.Uint32(data[:contracts.LengthPrefixBytes])
	if int(length) != len(data)-contracts.LengthPrefixBytes {
		return nil, fmt.Errorf("%w: length mismatch (header=%d, actual=%d)", ErrMalformedFrame, length, len(data)-contracts.LengthPrefixBytes)
	}
	return data[contracts.LengthPrefixBytes:], nil
}

// WriteProtoFrame writes a protobuf with a four-byte big-endian length prefix.
func WriteProtoFrame(ctx context.Context, ws *websocket.Conn, msg proto.Message) error {
	buf := make([]byte, contracts.LengthPrefixBytes, contracts.LengthPrefixBytes+proto.Size(msg))
	// Use the cache filled by Size. The message must remain unchanged until marshaling finishes.
	buf, err := (proto.MarshalOptions{UseCachedSize: true}).MarshalAppend(buf, msg)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	binary.BigEndian.PutUint32(buf[:contracts.LengthPrefixBytes], uint32(len(buf)-contracts.LengthPrefixBytes))
	return ws.Write(ctx, websocket.MessageBinary, buf)
}

// ReadProtoFrame reads one framed protobuf. Transport errors retain their type.
func ReadProtoFrame(ctx context.Context, ws *websocket.Conn, msg proto.Message) error {
	payload, err := ReadFramedBytes(ctx, ws)
	if err != nil {
		return err
	}
	if err := proto.Unmarshal(payload, msg); err != nil {
		return fmt.Errorf("%w: unmarshal: %w", ErrMalformedFrame, err)
	}
	return nil
}

// ChunkContinuation classifies flags on an encrypted data frame. MORE starts
// or continues a chunked message. UNSPECIFIED finishes it. Callers handle the
// separate close sentinel before classifying data flags.
func ChunkContinuation(flags leapmuxv1.ChannelMessageFlags) (more, valid bool) {
	switch flags {
	case leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE:
		return true, true
	case leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED:
		return false, true
	default:
		return false, false
	}
}

// WriteChannelMessage writes a length-prefixed ChannelMessage to a WebSocket.
// Wire format: [4 bytes big-endian length][protobuf-encoded ChannelMessage]
func WriteChannelMessage(ctx context.Context, ws *websocket.Conn, msg *leapmuxv1.ChannelMessage) error {
	return WriteProtoFrame(ctx, ws, msg)
}

// SendChannelFrames splits plaintext into contracts.MaxPlaintextPerChunk-sized chunks and
// hands each to sendChunk in order, with the MORE flag set on every chunk but
// the last.
//
// sendChunk owns the per-chunk encrypt + ChannelMessage build + write as ONE
// step. That pairing is not a convenience: noiseutil.CipherState.Encrypt uses an
// implicit counter nonce (backend/internal/noise/noise.go) and the peer decrypts
// in strict arrival order, so ciphertext order must equal wire order. Owning
// both inside the callback is what lets a sender serialize exactly one chunk at
// a time (see SendGate) instead of a whole message.
//
// Returns sendChunk's first error unchanged; on a mid-message failure earlier
// chunks are already on the wire, so the caller owns the recovery (the tunnel
// cancels its channel; the worker returns the error to its single sender).
// Empty plaintext emits exactly one zero-byte frame and terminates -- both
// callers marshal an InnerMessage with a set oneof (always >= 1 byte), but
// handling empty here forecloses the infinite-loop landmine the boundary math
// once carried as a standalone helper.
func SendChannelFrames(plaintext []byte, sendChunk func(chunk []byte, flags leapmuxv1.ChannelMessageFlags) error) error {
	for offset := 0; ; {
		end := offset + contracts.MaxPlaintextPerChunk
		more := true
		if end >= len(plaintext) {
			end, more = len(plaintext), false
		}
		flags := leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED
		if more {
			flags = leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE
		}
		if err := sendChunk(plaintext[offset:end], flags); err != nil {
			return err
		}
		offset = end
		if !more {
			return nil
		}
	}
}

// ReadChannelMessage reads a length-prefixed ChannelMessage from a WebSocket.
func ReadChannelMessage(ctx context.Context, ws *websocket.Conn) (*leapmuxv1.ChannelMessage, error) {
	msg := &leapmuxv1.ChannelMessage{}
	if err := ReadProtoFrame(ctx, ws, msg); err != nil {
		return nil, err
	}
	return msg, nil
}

// channelMessageChannelIDField is the field number of ChannelMessage.channel_id,
// read from the generated descriptor, so renumbering channel.proto cannot leave
// PeekChannelID reading another field.
var channelMessageChannelIDField = (&leapmuxv1.ChannelMessage{}).ProtoReflect().
	Descriptor().Fields().ByName("channel_id").Number()

// PeekChannelID reads the channel id of a ChannelMessage frame as /ws/channel
// carries it -- a 4-byte big-endian length, then the protobuf -- without
// decoding the rest: the ciphertext is skipped, not copied. It reports false
// for a frame with no channel id, and for a frame that a full decode would
// refuse up to that point: a short frame, a length prefix that does not match,
// a malformed field, or an id that is not UTF-8. A repeated id yields its last
// value, as a full decode does.
func PeekChannelID(frame []byte) (string, bool) {
	if len(frame) < contracts.LengthPrefixBytes {
		return "", false
	}
	payload := frame[contracts.LengthPrefixBytes:]
	if uint64(binary.BigEndian.Uint32(frame[:contracts.LengthPrefixBytes])) != uint64(len(payload)) {
		return "", false
	}
	var id string
	for len(payload) > 0 {
		num, typ, n := protowire.ConsumeTag(payload)
		if n < 0 || !num.IsValid() {
			return "", false
		}
		payload = payload[n:]
		if num == channelMessageChannelIDField {
			if typ != protowire.BytesType {
				return "", false
			}
			value, n := protowire.ConsumeString(payload)
			if n < 0 || !utf8.ValidString(value) {
				return "", false
			}
			id, payload = value, payload[n:]
			continue
		}
		n = protowire.ConsumeFieldValue(num, typ, payload)
		if n < 0 {
			return "", false
		}
		payload = payload[n:]
	}
	return id, id != ""
}

// UserEventsReadLimit is the per-message read budget for /ws/userevents
// subscribers (large initial-bootstrap snapshots can hit several MB on
// busy accounts).
//
// Independent of contracts.DefaultMaxReassembledMessageSize: user events are
// plaintext CRDT frames on their own socket, not chunked encrypted channel
// messages, so the two limits answer different questions and are free to
// diverge.
const UserEventsReadLimit = 16 * 1024 * 1024

// The WebSocket close-reason TOKENS the Hub sends alongside a
// policy-violation status live in contracts/wire.json (contracts.CloseReason*
// here, CLOSE_REASON_* in the browser), each with the user-facing advice it
// branches on documented beside its value in the JSON. They are stable
// tokens rather than prose because a client has to branch on them, and short
// on purpose: RFC 6455 caps a close reason at 123 bytes and coder/websocket
// enforces that on the send side, so a descriptive sentence would fail to
// send at all.

// maxCloseReasonBytes is the RFC 6455 byte limit for a WebSocket close reason
// (125-byte control frame payload minus the 2-byte status code).
const maxCloseReasonBytes = 123

// TruncateCloseReason truncates reason to at most 123 UTF-8 bytes without
// splitting a multi-byte rune (RFC 6455 control frame limit is 125 bytes
// minus the 2-byte status code).
func TruncateCloseReason(reason string) string {
	if len(reason) <= maxCloseReasonBytes {
		return reason
	}
	cut := 0
	for i := range reason {
		if i > maxCloseReasonBytes {
			break
		}
		cut = i
	}
	return reason[:cut]
}

// FormatUserEventsPolicyCloseReason formats a structured "<code>: <message>"
// policy-violation close reason truncated to valid UTF-8 <= 123 bytes.
func FormatUserEventsPolicyCloseReason(code, message string) string {
	code = strings.TrimSpace(code)
	message = strings.TrimSpace(message)
	if code == "" {
		return TruncateCloseReason(message)
	}
	if message == "" {
		return TruncateCloseReason(code)
	}
	return TruncateCloseReason(code + ": " + message)
}

var userEventsPolicyCloseCodes = map[string]connect.Code{
	"not_found":           connect.CodeNotFound,
	"failed_precondition": connect.CodeFailedPrecondition,
	"invalid_argument":    connect.CodeInvalidArgument,
	"permission_denied":   connect.CodePermissionDenied,
}

// ParseUserEventsPolicyCloseReason splits a structured "<code>: <message>"
// close reason written by FormatUserEventsPolicyCloseReason. Recognizes
// "not_found", "failed_precondition", "invalid_argument", "permission_denied".
func ParseUserEventsPolicyCloseReason(reason string) (code, message string, ok bool) {
	candidate, rest, hasColon := strings.Cut(reason, ":")
	if _, recognized := userEventsPolicyCloseCodes[candidate]; !recognized {
		return "", "", false
	}
	if !hasColon {
		return candidate, "", true
	}
	return candidate, strings.TrimSpace(rest), true
}

// HandshakeError reports an HTTP handshake refusal from a WebSocket dial,
// preserving the HTTP status code and response text alongside the dial error.
type HandshakeError struct {
	StatusCode int
	Body       string
	Err        error
}

func (e *HandshakeError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("dial /ws/userevents: HTTP %d: %s", e.StatusCode, e.Body)
	}
	return fmt.Sprintf("dial /ws/userevents: HTTP %d: %v", e.StatusCode, e.Err)
}

func (e *HandshakeError) Unwrap() error { return e.Err }

// OpenUserEventsWS dials /ws/userevents on `hubURL` with the supplied bearer
// token and subscription options. Used by the worker's WatchUser relay, the
// CLI's hub-bound client, and the desktop relay so the URL validation, dial,
// subprotocol, and read-limit configuration live in one place. Caller owns the
// returned WebSocket and must close it.
//
// `bearerToken`, when non-empty, is sent as "Authorization: Bearer <token>".
// Callers whose authentication lives in a cookie jar (such as the desktop
// relay) pass an empty bearerToken and an `httpClient` carrying that jar.
// `httpClient` may be nil; pass one when the caller's transport requires
// unix/npipe dialers or dedicated HTTP/1.1 settings.
func OpenUserEventsWS(ctx context.Context, httpClient *http.Client, hubURL, bearerToken string, opts UserEventsOptions) (*websocket.Conn, error) {
	wsURL, err := UserEventsURL(hubURL, opts)
	if err != nil {
		return nil, err
	}
	dialOpts := &websocket.DialOptions{
		Subprotocols: []string{contracts.WSSubprotocolUserEventsRelay},
	}
	if bearerToken != "" {
		dialOpts.HTTPHeader = http.Header{"Authorization": {"Bearer " + bearerToken}}
	}
	if httpClient != nil {
		dialOpts.HTTPClient = httpClient
	}
	ws, resp, err := websocket.Dial(ctx, wsURL, dialOpts)
	if err != nil {
		if resp != nil && resp.StatusCode != 0 {
			var body string
			if resp.Body != nil {
				b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
				_ = resp.Body.Close()
				body = strings.TrimSpace(string(b))
			}
			return nil, &HandshakeError{
				StatusCode: resp.StatusCode,
				Body:       body,
				Err:        err,
			}
		}
		return nil, fmt.Errorf("dial /ws/userevents: %w", err)
	}
	ws.SetReadLimit(UserEventsReadLimit)
	return ws, nil
}

// IsUserEventsCloseError reports whether `err` from ReadFramedBytes
// represents a recoverable stream termination the caller can reconnect from:
// context cancellation, EOF, or a WebSocket close with a recoverable code
// (see isRecoverableCloseCode). Lets callers map those to a clean
// `(nil, io.EOF)` / `nil` return without repeating the type-assertion dance.
func IsUserEventsCloseError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) {
		return true
	}
	var closeErr websocket.CloseError
	if !errors.As(err, &closeErr) {
		return false
	}
	return isRecoverableCloseCode(closeErr.Code)
}

// IsTooManyConnectionsError reports whether err wraps a WebSocket close frame
// whose reason is contracts.CloseReasonTooManyConnections.
func IsTooManyConnectionsError(err error) bool {
	var closeErr websocket.CloseError
	return errors.As(err, &closeErr) && closeErr.Reason == contracts.CloseReasonTooManyConnections
}

// ConnectErrorFromWebSocket maps a classified /ws/userevents dial, validation,
// or close error to a typed *connect.Error that preserves err as its cause.
// Returns (nil, false) for nil or unclassified errors.
func ConnectErrorFromWebSocket(err error) (*connect.Error, bool) {
	if err == nil {
		return nil, false
	}
	if errors.Is(err, ErrInvalidUserEventTopic) {
		return connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err), true
	}
	var closeErr websocket.CloseError
	if errors.As(err, &closeErr) {
		if IsTooManyConnectionsError(err) {
			return connect.NewError(connect.CodeUnavailable, "the Hub rejected the connection: too many open connections").WithCause(err), true
		}
		if closeErr.Code == websocket.StatusTryAgainLater {
			msg := closeErr.Reason
			if msg == "" {
				msg = "the Hub is temporarily unavailable"
			}
			return connect.NewError(connect.CodeUnavailable, msg).WithCause(err), true
		}
		if closeErr.Reason == contracts.CloseReasonForbidden {
			return connect.NewError(connect.CodePermissionDenied, "the Hub rejected the connection: permission denied").WithCause(err), true
		}
		if closeErr.Code == websocket.StatusPolicyViolation {
			if code, msg, ok := ParseUserEventsPolicyCloseReason(closeErr.Reason); ok {
				if connectCode, mapped := userEventsPolicyCloseCodes[code]; mapped {
					if msg == "" {
						msg = code
					}
					return connect.NewError(connectCode, msg).WithCause(err), true
				}
			}
		}
	}
	var hsErr *HandshakeError
	if errors.As(err, &hsErr) {
		if code, ok := httpStatusToConnectCode(hsErr.StatusCode); ok {
			msg := hsErr.Body
			if msg == "" {
				msg = hsErr.Error()
			}
			return connect.NewError(code, msg).WithCause(err), true
		}
	}
	return nil, false
}

func httpStatusToConnectCode(status int) (connect.Code, bool) {
	switch status {
	case http.StatusBadRequest:
		return connect.CodeInvalidArgument, true
	case http.StatusUnauthorized:
		return connect.CodeUnauthenticated, true
	case http.StatusForbidden:
		return connect.CodePermissionDenied, true
	case http.StatusNotFound:
		return connect.CodeNotFound, true
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return connect.CodeUnavailable, true
	default:
		return 0, false
	}
}

// isRecoverableCloseCode is the single source of truth for the "should the
// consumer reconnect" decision. It classifies a WebSocket close status as
// recoverable -- a clean shutdown (NormalClosure), an endpoint going away
// (GoingAway), or a transient intermediary signal an HTTP server/load balancer
// in front of the Hub emits during a restart (ServiceRestart / TryAgainLater)
// -- versus a terminal protocol/policy failure (ProtocolError, PolicyViolation,
// InternalError, ...). Both IsUserEventsCloseError (the CLI/worker
// collapse-to-clean path) and WebSocketCloseDetails (the desktop relay's
// wasClean flag) route through it, so a future recoverable code is a one-line
// change that applies everywhere instead of an allowlist that must be updated
// at each consumer.
func isRecoverableCloseCode(code websocket.StatusCode) bool {
	switch code {
	case websocket.StatusNormalClosure,
		websocket.StatusGoingAway,
		websocket.StatusServiceRestart,
		websocket.StatusTryAgainLater,
		// A close frame carrying NO status code, which coder/websocket surfaces as
		// StatusNoStatusRcvd. The Hub never sends it (the library rejects 1005 on the
		// send side), so it means an intermediary -- an nginx proxy_pass on the WS
		// upgrade, an ALB/ingress, a corporate proxy -- ended an idle /ws/userevents
		// with a bare close frame. That is a routine event on a long-lived stream and
		// says nothing terminal about the Hub, so it must not surface to the CLI as a
		// hard error where the same proxy dropping TCP outright (io.EOF, handled
		// above) reconnects cleanly.
		websocket.StatusNoStatusRcvd:
		return true
	default:
		return false
	}
}

// WebSocketCloseDetails converts a WebSocket read result into the close
// metadata exposed by the desktop relay. Non-close transport failures use the
// RFC 6455 abnormal-closure code so callers never mistake them for clean EOF.
func WebSocketCloseDetails(err error) (code uint32, reason string, wasClean bool) {
	if err == nil {
		return uint32(websocket.StatusNormalClosure), "", true
	}
	var closeErr websocket.CloseError
	if errors.As(err, &closeErr) {
		return uint32(closeErr.Code), closeErr.Reason, isRecoverableCloseCode(closeErr.Code)
	}
	return uint32(websocket.StatusAbnormalClosure), err.Error(), false
}

// RunUserEventsReadLoop reads frames from `ws` and feeds each one to
// `onFrame` until the connection closes or onFrame returns an error.
// Whether to strip the 4-byte length prefix is the caller's call:
// pass `stripPrefix=true` (typical worker path: downstream consumers
// expect raw protos) or `false` (desktop relay path: frontend's
// length-prefix parser handles the framing).
//
// Returns nil on clean close (IsUserEventsCloseError). Other read /
// frame errors bubble up.
func RunUserEventsReadLoop(ctx context.Context, ws *websocket.Conn, stripPrefix bool, onFrame func(payload []byte) error) error {
	err := ReadUserEventsFrames(ctx, ws, stripPrefix, onFrame)
	if IsUserEventsCloseError(err) {
		return nil
	}
	return err
}

// ReadUserEventsFrames has the same framing behavior as
// RunUserEventsReadLoop, but preserves the terminal WebSocket close error. Relay
// adapters use it when they must forward the peer's exact close code and
// reason rather than collapsing a clean close to nil.
//
// It NEVER returns nil. The loop ends only at a read error or an onFrame
// error, so a caller that guards its error handling with `if err != nil`
// writes a condition that is always true. Use RunUserEventsReadLoop when a
// clean close should read as success.
func ReadUserEventsFrames(ctx context.Context, ws *websocket.Conn, stripPrefix bool, onFrame func(payload []byte) error) error {
	for {
		var payload []byte
		var err error
		if stripPrefix {
			payload, err = ReadFramedBytes(ctx, ws)
		} else {
			_, payload, err = ws.Read(ctx)
		}
		if err != nil {
			return err
		}
		if err := onFrame(payload); err != nil {
			return err
		}
	}
}
