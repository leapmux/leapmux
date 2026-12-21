package commandcode

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const (
	methodInitialize      = "initialize"
	methodTurnStart       = "turn/start"
	methodTurnSteer       = "turn/steer"
	methodTurnInterrupt   = "turn/interrupt"
	methodSetModel        = "session/set_model"
	methodSetEffort       = "session/set_effort"
	methodSessionState    = "session/state"
	bridgeFrameType       = "leapmux_commandcode_bridge"
	bridgeSecretEnv       = "LEAPMUX_COMMANDCODE_BRIDGE_SECRET"
	protocolVersion       = 1
	methodHello           = "hello"
	methodTurnStarted     = "turn/started"
	methodSteersDelivered = "turn/steers_delivered"
	methodProtocolError   = "protocol_error"
)

// These event values have only worker readers.
const (
	eventTextDelta            = "text_delta"
	eventThinkingDelta        = "thinking_delta"
	eventThinkingStart        = "thinking_start"
	eventMessageStart         = "message_start"
	eventMessageUpdate        = "message_update"
	eventTurnStart            = "turn_start"
	eventTurnEnd              = "turn_end"
	eventModelRequestStart    = "model_request_start"
	eventToolRunning          = "tool_running"
	eventInterrupted          = "interrupted"
	eventSessionTitled        = "session_titled"
	eventModelTrace           = "model_trace"
	eventToolInputCoerced     = "tool_input_coerced"
	eventToolInputRepaired    = "tool_input_repaired"
	eventSubagentBackgrounded = "subagent_backgrounded"
)

type sessionView struct {
	ID             string  `json:"id"`
	Model          string  `json:"model"`
	Effort         *string `json:"effort"`
	PermissionMode string  `json:"permissionMode"`
}

type stateResponse struct {
	ProtocolVersion int         `json:"protocolVersion"`
	Session         sessionView `json:"session"`
}

type nativeEvent struct {
	Type         string          `json:"type"`
	ID           string          `json:"id"`
	EntryID      string          `json:"entryId"`
	RequestID    string          `json:"requestId"`
	ToolCallID   string          `json:"toolCallId"`
	ToolName     string          `json:"toolName"`
	Input        json.RawMessage `json:"input"`
	Content      json.RawMessage `json:"content"`
	Result       json.RawMessage `json:"result"`
	Partial      json.RawMessage `json:"partial"`
	Text         string          `json:"text"`
	Delta        string          `json:"delta"`
	Message      string          `json:"message"`
	HookOutput   string          `json:"hookOutput"`
	Error        json.RawMessage `json:"error"`
	Model        string          `json:"model"`
	Effort       string          `json:"effort"`
	Mode         string          `json:"mode"`
	Usage        *nativeUsage    `json:"usage"`
	TokensUsed   json.RawMessage `json:"tokensUsed"`
	DurationMS   int64           `json:"durationMs"`
	Timestamp    json.RawMessage `json:"timestamp"`
	Background   bool            `json:"background"`
	SubagentType string          `json:"subagentType"`
	Description  string          `json:"description"`
	Status       string          `json:"status"`
	Trigger      string          `json:"trigger"`
	Outcome      string          `json:"outcome"`
}

type nativeUsage struct {
	Input           int64  `json:"inputTokens"`
	Output          int64  `json:"outputTokens"`
	CacheRead       int64  `json:"cacheReadTokens"`
	CacheWrite      int64  `json:"cacheWriteTokens"`
	ReasoningTokens int64  `json:"reasoningTokens"`
	Model           string `json:"model"`
	Effort          string `json:"effort"`
}

type contentBlock struct {
	Type   string       `json:"type"`
	Text   *string      `json:"text,omitempty"`
	Source *imageSource `json:"source,omitempty"`
}

type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

func nativeText(raw json.RawMessage) string {
	blocks, ok := providerkit.RawArray(raw)
	if !ok {
		return ""
	}
	return strings.Join(providerkit.ReadAnthropicContent(blocks).Texts, "")
}

func eventFromFrame(raw []byte) (*nativeEvent, error) {
	var frame struct {
		Type  string      `json:"type"`
		Event nativeEvent `json:"event"`
	}
	if err := json.Unmarshal(raw, &frame); err != nil {
		return nil, err
	}
	if frame.Type != contracts.CommandCodeFrameKindEvent {
		return nil, fmt.Errorf("the Command Code frame is not an event")
	}
	return &frame.Event, nil
}

func nativeErrorText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var data struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &data) == nil {
		return data.Message
	}
	return ""
}
