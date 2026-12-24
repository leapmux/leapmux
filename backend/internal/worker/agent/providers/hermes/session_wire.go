package hermes

import (
	"encoding/json"
	"strings"
	"time"
)

// The wire types of a session. Hermes publishes the complete types in
// apps/shared/src/gateway-contract.generated.ts.

// sessionSnapshot is the result of session.create and session.resume.
type sessionSnapshot struct {
	SessionID      string             `json:"session_id"`
	SubscriptionID string             `json:"subscription_id"`
	ReplayEpoch    string             `json:"replay_epoch"`
	LastSequence   int64              `json:"last_sequence"`
	Revision       int64              `json:"revision"`
	Generation     int64              `json:"execution_generation"`
	Running        bool               `json:"running"`
	MessageCount   int64              `json:"message_count"`
	Messages       []historyMessage   `json:"messages"`
	Pending        []pendingAdmission `json:"pending"`
	// Prompts holds the approvals and the single questions that wait for an answer.
	Prompts []json.RawMessage `json:"prompts"`
	// OpenRequests holds the requests of the gateway that wait for an answer.
	OpenRequests []openRequest   `json:"open_requests"`
	TodoState    json.RawMessage `json:"todo_state"`
	Info         sessionInfo     `json:"info"`
}

// openRequest is one request of the gateway that an earlier connection left open.
type openRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// pendingAdmission is one submitted prompt that did not finish.
type pendingAdmission struct {
	AdmissionID string `json:"admission_id"`
	Status      string `json:"status"`
	Generation  int64  `json:"execution_generation"`
	// InputID is the submission id of the client that sent the prompt.
	InputID string `json:"input_id"`
	Text    string `json:"text"`
	// Automation states that Hermes itself submitted the prompt.
	Automation bool `json:"automation"`
}

// sessionInfo is the payload of session.info. The gateway sends two shapes: one
// with the queue and the counters, and one with the settings. A field that a
// shape omits stays nil, so each shape changes its own fields only.
type sessionInfo struct {
	Pending         *[]pendingAdmission `json:"pending"`
	Running         *bool               `json:"running"`
	Generation      *int64              `json:"execution_generation"`
	Revision        *int64              `json:"revision"`
	Model           *string             `json:"model"`
	Provider        *string             `json:"provider"`
	ReasoningEffort *string             `json:"reasoning_effort"`
	ReasoningWire   *string             `json:"reasoning_effort_wire"`
	ServiceTier     *string             `json:"service_tier"`
	Yolo            *bool               `json:"yolo"`
	ContextLength   *int64              `json:"context_length"`
	Usage           *usageCounts        `json:"usage"`
}

// usageCounts is the usage of a session. The token counters and CostUSD are
// cumulative totals of the session. ContextUsed is the current size of the context.
type usageCounts struct {
	ContextUsed      *int64   `json:"context_used"`
	ContextMax       *int64   `json:"context_max"`
	CostUSD          *float64 `json:"cost_usd"`
	Input            *int64   `json:"input"`
	Output           *int64   `json:"output"`
	CacheRead        *int64   `json:"cache_read"`
	CacheWrite       *int64   `json:"cache_write"`
	Reasoning        *int64   `json:"reasoning"`
	InputTokens      *int64   `json:"input_tokens"`
	OutputTokens     *int64   `json:"output_tokens"`
	CacheReadTokens  *int64   `json:"cache_read_tokens"`
	CacheWriteTokens *int64   `json:"cache_write_tokens"`
	ReasoningTokens  *int64   `json:"reasoning_tokens"`
}

func firstNonNegativeInt64(values ...*int64) (int64, bool) {
	for _, v := range values {
		if v != nil && *v >= 0 {
			return *v, true
		}
	}
	return 0, false
}

func (u usageCounts) inputTokens() (int64, bool) {
	return firstNonNegativeInt64(u.Input, u.InputTokens)
}

func (u usageCounts) outputTokens() (int64, bool) {
	return firstNonNegativeInt64(u.Output, u.OutputTokens)
}

func (u usageCounts) cacheReadTokens() (int64, bool) {
	return firstNonNegativeInt64(u.CacheRead, u.CacheReadTokens)
}

func (u usageCounts) cacheWriteTokens() (int64, bool) {
	return firstNonNegativeInt64(u.CacheWrite, u.CacheWriteTokens)
}

func (u usageCounts) reasoningTokens() (int64, bool) {
	return firstNonNegativeInt64(u.Reasoning, u.ReasoningTokens)
}

func (u usageCounts) hasCumulativeMetrics() bool {
	if _, ok := u.inputTokens(); ok {
		return true
	}
	if _, ok := u.outputTokens(); ok {
		return true
	}
	if _, ok := u.cacheReadTokens(); ok {
		return true
	}
	if _, ok := u.cacheWriteTokens(); ok {
		return true
	}
	if _, ok := u.reasoningTokens(); ok {
		return true
	}
	return validNonNegativeCost(u.CostUSD)
}

// historyMessage is one stored message. Raw is the object as the gateway sent
// it, which the Worker stores for a row of a subagent.
type historyMessage struct {
	RowID            int64             `json:"row_id"`
	Role             string            `json:"role"`
	Content          json.RawMessage   `json:"content"`
	Reasoning        string            `json:"reasoning"`
	ReasoningContent string            `json:"reasoning_content"`
	ToolCalls        []historyToolCall `json:"tool_calls"`
	ToolCallID       string            `json:"tool_call_id"`
	ToolName         string            `json:"tool_name"`
	DisplayKind      string            `json:"display_kind"`
	Timestamp        float64           `json:"timestamp"`
	// UID identifies the message. A copy under another row keeps it.
	UID string          `json:"message_uid"`
	Raw json.RawMessage `json:"-"`
}

// storedBy reports whether Hermes wrote the message at that time or before it. A
// copy of a message keeps the time of the original.
func (m *historyMessage) storedBy(limit time.Time) bool {
	return m.Timestamp > 0 && int64(m.Timestamp*1e6) <= limit.UnixMicro()
}

// compactionHandoff reports whether the message is the summary that a compaction
// wrote for the model (SUMMARY_PREFIX in agent/context_compressor.py).
func (m *historyMessage) compactionHandoff() bool {
	return strings.HasPrefix(strings.TrimSpace(m.text()), "[CONTEXT COMPACTION")
}

func (m *historyMessage) UnmarshalJSON(raw []byte) error {
	type plain historyMessage
	if err := json.Unmarshal(raw, (*plain)(m)); err != nil {
		return err
	}
	m.Raw = append(json.RawMessage(nil), raw...)
	return nil
}

// historyToolCall is one tool call of a stored assistant message.
type historyToolCall struct {
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// text returns the text of the message. Hermes stores a string, or a list of
// parts for a message with images.
func (m historyMessage) text() string {
	var text string
	if json.Unmarshal(m.Content, &text) == nil {
		return text
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(m.Content, &parts) != nil {
		return ""
	}
	var joined strings.Builder
	for _, part := range parts {
		if part.Type == "text" {
			joined.WriteString(part.Text)
		}
	}
	return joined.String()
}

// reasoningText returns the reasoning of the message. Hermes stores the same
// text under one or both names.
func (m historyMessage) reasoningText() string {
	if m.Reasoning != "" {
		return m.Reasoning
	}
	return m.ReasoningContent
}

// admissionReceipt is the result of prompt.submit.
type admissionReceipt struct {
	AdmissionID string `json:"admission_id"`
	Status      string `json:"status"`
}

// dispatchResult is the result of slash.exec. A send or a skill result holds the
// prompt that the client must submit. Any other result holds text to show.
type dispatchResult struct {
	Type    string `json:"type"`
	Output  string `json:"output"`
	Message string `json:"message"`
	Notice  string `json:"notice"`
	Display string `json:"display"`
}

// turnCompletion is the payload of message.complete.
type turnCompletion struct {
	// Text is the text of the last segment only, or the failure of a failed turn.
	Text          string `json:"text"`
	AdmissionID   string `json:"admission_id"`
	Outcome       string `json:"outcome"`
	Reasoning     string `json:"reasoning"`
	FailureReason string `json:"failure_reason"`
	// Transformed states that Text replaces the streamed text.
	Transformed   bool `json:"response_transformed"`
	PersistedTurn *struct {
		RowIDs       []int64 `json:"row_ids"`
		UserRowIDs   []int64 `json:"user_row_ids"`
		SubmissionID string  `json:"submission_id"`
	} `json:"persisted_turn"`
	ErrorSurface *errorSurface `json:"error_surface"`
	Usage        *usageCounts  `json:"usage"`
}

// errorSurface states why a turn failed.
type errorSurface struct {
	Code      string `json:"code"`
	Retryable bool   `json:"retryable"`
	// ResetsAt is the reset time of a usage limit, in seconds since the epoch.
	ResetsAt *float64 `json:"resets_at"`
}
