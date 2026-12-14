package letta

import (
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// Letta Code's App Server WebSocket vocabulary (protocol_v2) that only the
// worker reads.
//
// The words both sides spell -- command kinds, message kinds, delta kinds, tool
// names, loop statuses -- live in contracts/letta-protocol.json. What is here
// is the transport: the ready-line pattern, the envelope fields the worker
// writes, and the launch arguments. No browser code reads any of them.

// These deltas repeat a tool/control row or carry protocol state only.
const (
	lettaDeltaApprovalRequestMessage    = "approval_request_message"
	lettaDeltaApprovalClassificationEnd = "approval_classification_end"
	lettaDeltaErrorMessage              = "error_message"
)

// lettaBinaryName is the program the provider launches.
var lettaBinaryName = contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_LETTA][0]

// lettaExecuteCommand addresses a native slash command instead of the model.
const lettaExecuteCommand = "execute_command"

const (
	lettaChatGPTUsageRead     = "chatgpt_usage_read"
	lettaListConnectProviders = "list_connect_providers"
)

type lettaRequest interface {
	requestEnvelope() lettaCommand
}

func (command lettaCommand) requestEnvelope() lettaCommand { return command }

type lettaReplyHeader struct {
	Type    string `json:"type"`
	Success *bool  `json:"success"`
}

type lettaReply interface {
	replyEnvelope() lettaReplyHeader
}

func (reply *lettaReplyHeader) replyEnvelope() lettaReplyHeader { return *reply }

// lettaServerArgs start the App Server.
//
//   - `--listen ws://127.0.0.1:0` binds a free loopback port and prints two
//     lines; the second states the WebSocket endpoint.
var lettaServerArgs = []string{"server", "--listen", "ws://127.0.0.1:0"}

// lettaWebSocketLine matches the ready line that states the WebSocket endpoint:
// `WebSocket: ws://127.0.0.1:60886/ws`.
var lettaWebSocketLine = regexp.MustCompile(`^\s*WebSocket:\s*(ws://\S+)\s*$`)

// runtimeScope is the ConversationRuntimeScope every envelope carries.
type runtimeScope struct {
	AgentID        string `json:"agent_id"`
	ConversationID string `json:"conversation_id"`
}

// lettaCommand is the base of every client->server command. The discriminator
// is `type`, not `kind`, and every command carries the three correlation fields
// the RuntimeEnvelope requires.
type lettaCommand struct {
	Type           string        `json:"type"`
	Runtime        *runtimeScope `json:"runtime,omitempty"`
	EventSeq       int           `json:"event_seq"`
	EmittedAt      string        `json:"emitted_at"`
	IdempotencyKey string        `json:"idempotency_key"`
	RequestID      string        `json:"request_id,omitempty"`
	Payload        any           `json:"payload,omitempty"`
	// runtime_start puts its fields at the top level, not under payload.
	// A resume identifies an existing agent and conversation. It omits both create_* fields.
	// The create path supplies create_* fields and omits the existing IDs.
	AgentID            string         `json:"agent_id,omitempty"`
	ConversationID     string         `json:"conversation_id,omitempty"`
	CreateAgent        map[string]any `json:"create_agent,omitempty"`
	CreateConversation map[string]any `json:"create_conversation,omitempty"`
	Mode               string         `json:"mode,omitempty"`
	CommandID          string         `json:"command_id,omitempty"`
	Args               string         `json:"args,omitempty"`
	Force              bool           `json:"force,omitempty"`
}

// newLettaCommand builds a command with the correlation fields the envelope
// requires. A command without them is ignored by the server.
func newLettaCommand(typ string, requestID string) lettaCommand {
	seq := lettaNextSeq()
	return lettaCommand{
		Type:           typ,
		EventSeq:       seq,
		EmittedAt:      lettaNow(),
		IdempotencyKey: typ + "-" + requestID + "-" + itoa(seq),
		RequestID:      requestID,
	}
}

// Session and store layout. A conversation is a directory under
// $LETTA_LOCAL_BACKEND_DIR/conversations/. The reader opens them read-only.
const (
	lettaBackendDirEnv    = "LETTA_LOCAL_BACKEND_DIR"
	lettaConversationsDir = "conversations"
)

// lettaClientToolset is the `client_toolset` of every `create_message` input.
//
// Since Letta Code 0.34 no built-in toolset holds AskUserQuestion. A client that
// answers questions lists the tool in `include` on each input, and the server
// answers "Tool not found: AskUserQuestion" to a call that no input offered. A
// function returns the map, so no caller shares or changes one copy.
func lettaClientToolset() map[string]any {
	return map[string]any{"include": []string{contracts.LettaToolAskUserQuestion}}
}

// The identity of a message that the worker sends.
//
// Letta Code queues a message that arrives while it is busy, and the first
// message after an interrupt. It echoes a queued message as a `user_message`
// when the message starts, and it states the `client_message_id` of the message
// as the `otid` of the echo: letta.js `emitDequeuedUserMessage` sets
// `payload.otid ??= payload.client_message_id`. The clients of Letta Code match
// an echo to their own copy of the message by this id. The worker does the same,
// because it stored the message when the reader sent it.
//
// Each id is a fresh UUID. The App Server accepts an id once: a repeat of an
// accepted id gets the first disposition back and starts nothing
// (`getAcceptedInputDisposition`). A counter that restarts with the worker, or a
// hash of the text, could repeat an id.
const (
	// lettaClientMessageIDField is the field of one message of a `create_message`
	// input that states the id of the message.
	lettaClientMessageIDField = "client_message_id"
	// lettaClientMessageIDPrefix starts each id that the worker gives a message.
	// No id of Letta Code starts with it.
	lettaClientMessageIDPrefix = "leapmux-message-"
)

// newLettaClientMessageID returns the id for one message that the worker sends.
func newLettaClientMessageID() string {
	return lettaClientMessageIDPrefix + uuid.NewString()
}

// isLeapMuxClientMessageID reports whether id is one that newLettaClientMessageID
// returned. An id of Letta Code's own, an empty id and a text that only starts
// with the prefix are not. The UUID must have the canonical form, because
// uuid.Parse also reads braces, a URN and a bare hexadecimal string.
func isLeapMuxClientMessageID(id string) bool {
	suffix, found := strings.CutPrefix(id, lettaClientMessageIDPrefix)
	if !found {
		return false
	}
	parsed, err := uuid.Parse(suffix)
	return err == nil && parsed.String() == suffix
}

// lettaSeq is the event_seq counter every command carries. The server requires
// a strictly increasing sequence per connection.
var lettaSeq atomic.Int64

func lettaNextSeq() int {
	return int(lettaSeq.Add(1))
}

// lettaNow is the emitted_at stamp the envelope requires.
func lettaNow() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

// itoa is a tiny helper so the envelope key needs no fmt import churn.
func itoa(v int) string {
	return strconv.Itoa(v)
}
