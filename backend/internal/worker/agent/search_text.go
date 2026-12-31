package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// Canonical searchable part fields extracted from a transcript row.
const (
	SearchFieldPrompt       = "prompt"
	SearchFieldReply        = "reply"
	SearchFieldThinking     = "thinking"
	SearchFieldPlan         = "plan"
	SearchFieldToolCall     = "tool_call"
	SearchFieldToolOutput   = "tool_output"
	SearchFieldError        = "error"
	SearchFieldNotification = "notification"
)

// SearchPart is one typed searchable text fragment extracted from a stored
// transcript row.
type SearchPart struct {
	PartID    string
	Field     string
	Text      string
	ToolKind  string
	SpanID    string
	Truncated bool
}

var (
	dataURIBase64Pattern = regexp.MustCompile(`data:[a-zA-Z0-9.+_-]+/[a-zA-Z0-9.+_-]+(?:;[a-zA-Z0-9.=_-]+)*;base64,[A-Za-z0-9+/=\r\n]+`)
	rawBase64RunPattern  = regexp.MustCompile(`[A-Za-z0-9+/=]{256,}`)
)

// DecodeMessageForSearch projects Worker-private notification state out of the
// stored supplement before decoding, matching messageToProtoWithSupplement so
// private Worker storage is never indexed or leaked to search.
func DecodeMessageForSearch(rawContent, rawSupplemental []byte, sessionID string, completion *leapmuxv1.MessageCompletion) (MessageContent, error) {
	var projected []byte
	if len(rawSupplemental) > 0 {
		parsed, err := ParseStoredMessageSupplement(rawSupplemental)
		if err != nil {
			return MessageContent{}, err
		}
		messageCount := 0
		if parsed.HasNotificationReduction() {
			var wrapper struct {
				Type     string            `json:"type"`
				Messages []json.RawMessage `json:"messages"`
			}
			if err := json.Unmarshal(rawContent, &wrapper); err != nil || wrapper.Type != contracts.NotificationThreadWrapperType {
				return MessageContent{}, fmt.Errorf("stored notification reduction has no matching thread")
			}
			messageCount = len(wrapper.Messages)
		}
		projected, err = parsed.Project(messageCount)
		if err != nil {
			return MessageContent{}, err
		}
	}
	content, err := DecodeMessageSupplement(rawContent, projected)
	if err != nil {
		return MessageContent{}, err
	}
	content.AgentSessionID = sessionID
	if completion != nil && *completion != leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_UNSPECIFIED {
		content.Completion = MessageCompletionFromProto(*completion)
	}
	return content, nil
}

// SearchText extracts typed searchable parts from one stored transcript row.
// Shared LeapMux envelopes (assembled_message, neutral user prompts +
// attachments, notification_thread, artifact publications) are extracted once
// here; provider-native frames delegate to provider.SearchText.
func SearchText(provider Provider, content MessageContent, source leapmuxv1.MessageSource) []SearchPart {
	if source == leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX {
		if parts := extractArtifactPublicationSearchParts(content.Original); len(parts) > 0 {
			return normalizeSearchParts(parts)
		}
	}

	origFields, origOK := decodeAssembledEnvelopeFields(content.Original)
	if origOK && origFields.envelopeType() == contracts.AssembledMessageType {
		if part, valid := assembledSearchPart(origFields); valid {
			return normalizeSearchParts([]SearchPart{part})
		}
	}

	frame := ResolveMessageContent(provider, content)
	var (
		envelope assembledEnvelopeFields
		ok       bool
	)
	if len(frame) == len(content.Original) && (len(frame) == 0 || &frame[0] == &content.Original[0]) {
		envelope, ok = origFields, origOK
	} else {
		envelope, ok = decodeAssembledEnvelopeFields(frame)
	}
	if !ok {
		return nil
	}

	envType := envelope.envelopeType()
	switch envType {
	case contracts.NotificationThreadWrapperType:
		return normalizeSearchParts(extractNotificationThreadSearchParts(provider, frame, content))
	case contracts.AssembledMessageType:
		if part, valid := assembledSearchPart(envelope); valid {
			return normalizeSearchParts([]SearchPart{part})
		}
	case contracts.TurnEndWithoutFrameType:
		return nil
	}

	if source == leapmuxv1.MessageSource_MESSAGE_SOURCE_USER && envType == "" {
		if part, handled := extractNeutralUserSearchPart(frame); handled {
			if part.Text == "" {
				return nil
			}
			return normalizeSearchParts([]SearchPart{part})
		}
	}

	if provider == nil {
		return nil
	}
	parts := provider.SearchText(MessageContent{
		Original:       frame,
		Supplemental:   content.Supplemental,
		Metadata:       content.Metadata,
		AgentSessionID: content.AgentSessionID,
		Completion:     content.Completion,
	})
	return normalizeSearchParts(parts)
}

func assembledSearchPart(envelope assembledEnvelopeFields) (SearchPart, bool) {
	var kind, completion string
	if json.Unmarshal(envelope.Kind, &kind) != nil ||
		json.Unmarshal(envelope.Completion, &completion) != nil {
		return SearchPart{}, false
	}
	if AssembledMessageKindFromToken(kind) == 0 || messageCompletionFromToken(completion) == 0 {
		return SearchPart{}, false
	}
	var text string
	_ = json.Unmarshal(envelope.Text, &text)
	var field string
	switch AssembledMessageKind(kind) {
	case AssembledMessageKindText:
		field = SearchFieldReply
	case AssembledMessageKindReasoning:
		field = SearchFieldThinking
	case AssembledMessageKindPlan:
		field = SearchFieldPlan
	default:
		return SearchPart{}, false
	}
	return SearchPart{Field: field, Text: text}, true
}

func extractNeutralUserSearchPart(frame []byte) (SearchPart, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(frame, &obj) != nil || obj == nil {
		return SearchPart{}, false
	}
	if _, hasType := obj["type"]; hasType {
		return SearchPart{}, false
	}
	rawContent, hasContent := obj["content"]
	if !hasContent {
		return SearchPart{}, false
	}
	var text string
	if json.Unmarshal(rawContent, &text) != nil {
		return SearchPart{}, false
	}
	var planExec bool
	if rawPlan, ok := obj["planExecution"]; ok {
		_ = json.Unmarshal(rawPlan, &planExec)
	}
	if planExec {
		return SearchPart{Field: SearchFieldPlan, Text: text}, true
	}

	var fragments []string
	if trimmed := TrimJavaScriptSpace(text); trimmed != "" {
		fragments = append(fragments, trimmed)
	}
	if rawAtts, ok := obj["attachments"]; ok {
		var atts []struct {
			Filename string `json:"filename"`
		}
		if json.Unmarshal(rawAtts, &atts) == nil {
			for _, att := range atts {
				if name := TrimJavaScriptSpace(att.Filename); name != "" {
					fragments = append(fragments, name)
				}
			}
		}
	}
	return SearchPart{
		Field: SearchFieldPrompt,
		Text:  strings.Join(fragments, "\n"),
	}, true
}

func extractArtifactPublicationSearchParts(raw []byte) []SearchPart {
	var env struct {
		ArtifactPublication *struct {
			Title    string `json:"title"`
			Summary  string `json:"summary"`
			FileName string `json:"fileName"`
		} `json:"artifactPublication"`
		ArtifactGroupPublication *struct {
			Title   string `json:"title"`
			Summary string `json:"summary"`
		} `json:"artifactGroupPublication"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return nil
	}
	if pub := env.ArtifactPublication; pub != nil {
		text := joinNonEmpty("\n", pub.Title, pub.Summary, pub.FileName)
		if text != "" {
			return []SearchPart{{Field: SearchFieldNotification, Text: text}}
		}
	}
	if grp := env.ArtifactGroupPublication; grp != nil {
		text := joinNonEmpty("\n", grp.Title, grp.Summary)
		if text != "" {
			return []SearchPart{{Field: SearchFieldNotification, Text: text}}
		}
	}
	return nil
}

func extractNotificationThreadSearchParts(provider Provider, frame []byte, content MessageContent) []SearchPart {
	var wrapper struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(frame, &wrapper) != nil || len(wrapper.Messages) == 0 {
		return nil
	}
	var parts []SearchPart
	for _, msg := range wrapper.Messages {
		if part, ok := extractNotificationEntryPart(msg); ok {
			parts = append(parts, part)
			continue
		}
		if provider != nil {
			parts = append(parts, provider.SearchText(MessageContent{
				Original:       msg,
				AgentSessionID: content.AgentSessionID,
				Completion:     content.Completion,
			})...)
		}
	}
	return parts
}

func extractNotificationEntryPart(raw json.RawMessage) (SearchPart, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return SearchPart{}, false
	}
	var kind, subtype, msgText, errText, detail, reason, status, title string
	_ = json.Unmarshal(obj["type"], &kind)
	_ = json.Unmarshal(obj["subtype"], &subtype)
	_ = json.Unmarshal(obj["message"], &msgText)
	_ = json.Unmarshal(obj["error"], &errText)
	_ = json.Unmarshal(obj["detail"], &detail)
	_ = json.Unmarshal(obj["reason"], &reason)
	_ = json.Unmarshal(obj["status"], &status)
	_ = json.Unmarshal(obj["title"], &title)
	if msgText == "" {
		_ = json.Unmarshal(obj["text"], &msgText)
	}
	// Nested error object (e.g. {"error": {"message": "..."}}).
	if errText == "" && len(obj["error"]) > 0 && bytes.HasPrefix(bytes.TrimSpace(obj["error"]), []byte("{")) {
		var nested struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(obj["error"], &nested) == nil {
			errText = nested.Message
		}
	}
	// Nested params (e.g. Codex error/warning notifications).
	if paramsRaw, ok := obj["params"]; ok && bytes.HasPrefix(bytes.TrimSpace(paramsRaw), []byte("{")) {
		var p struct {
			Message string `json:"message"`
			Error   struct {
				Message string `json:"message"`
			} `json:"error"`
			Text   string `json:"text"`
			Detail string `json:"detail"`
			Event  struct {
				Type string `json:"type"`
				Data struct {
					Message string `json:"message"`
					Error   string `json:"error"`
				} `json:"data"`
			} `json:"event"`
		}
		if json.Unmarshal(paramsRaw, &p) == nil {
			if msgText == "" {
				msgText = firstNonEmpty(p.Message, p.Text, p.Event.Data.Message)
			}
			if errText == "" {
				errText = firstNonEmpty(p.Error.Message, p.Event.Data.Error)
			}
			if detail == "" {
				detail = p.Detail
			}
			if kind == "" && p.Event.Type != "" {
				kind = p.Event.Type
			}
		}
	}
	var method string
	_ = json.Unmarshal(obj["method"], &method)

	isError := strings.Contains(strings.ToLower(kind), "error") ||
		strings.Contains(strings.ToLower(subtype), "error") ||
		strings.Contains(strings.ToLower(method), "error") ||
		errText != ""

	text := joinNonEmpty("\n", title, errText, msgText, detail, reason)
	if text == "" && status != "" && kind != "" {
		text = status
	}
	if text == "" {
		return SearchPart{}, false
	}
	field := SearchFieldNotification
	if isError {
		field = SearchFieldError
	}
	return SearchPart{Field: field, Text: text}, true
}

func normalizeSearchParts(raw []SearchPart) []SearchPart {
	if len(raw) == 0 {
		return nil
	}
	out := make([]SearchPart, 0, len(raw))
	for _, p := range raw {
		text := StripBase64AndDataURIs(p.Text)
		text = TrimJavaScriptSpace(text)
		if text == "" {
			continue
		}
		truncated := p.Truncated
		if p.Field == SearchFieldToolOutput || p.Field == SearchFieldError {
			var capped bool
			text, capped = CapToolOutput(text)
			if capped {
				truncated = true
			}
		}
		partID := p.PartID
		if partID == "" {
			partID = fmt.Sprintf("%s:%d", p.Field, len(out))
		}
		out = append(out, SearchPart{
			PartID:    partID,
			Field:     p.Field,
			Text:      text,
			ToolKind:  p.ToolKind,
			SpanID:    p.SpanID,
			Truncated: truncated,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// StripBase64AndDataURIs removes inline data-URI base64 payloads and long
// uninterrupted base64 runs so binary attachments do not pollute search indexes.
func StripBase64AndDataURIs(text string) string {
	if text == "" {
		return ""
	}
	if strings.Contains(text, ";base64,") {
		text = dataURIBase64Pattern.ReplaceAllString(text, "")
	}
	if len(text) >= 256 {
		text = rawBase64RunPattern.ReplaceAllStringFunc(text, func(match string) string {
			if looksLikeBase64Payload(match) {
				return ""
			}
			return match
		})
	}
	return text
}

func looksLikeBase64Payload(s string) bool {
	var hasUpper, hasLower, hasDigit bool
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z':
			hasUpper = true
		case c >= 'a' && c <= 'z':
			hasLower = true
		case c >= '0' && c <= '9':
			hasDigit = true
		}
		if hasUpper && hasLower && hasDigit {
			return true
		}
	}
	return false
}

// CapToolOutput caps giant tool outputs to SearchToolOutputHeadBytes head +
// SearchToolOutputTailBytes tail on valid UTF-8 rune boundaries.
func CapToolOutput(text string) (string, bool) {
	if len(text) <= contracts.SearchMaxToolOutputIndexBytes {
		return text, false
	}
	headLimit := contracts.SearchToolOutputHeadBytes
	tailLimit := contracts.SearchToolOutputTailBytes
	if headLimit+tailLimit > len(text) {
		return text, false
	}
	headEnd := headLimit
	for headEnd > 0 && !utf8.RuneStart(text[headEnd]) {
		headEnd--
	}
	tailStart := len(text) - tailLimit
	for tailStart < len(text) && !utf8.RuneStart(text[tailStart]) {
		tailStart++
	}
	if headEnd >= tailStart {
		return text, false
	}
	return text[:headEnd] + "\n…\n" + text[tailStart:], true
}

func joinNonEmpty(sep string, values ...string) string {
	var out []string
	for _, v := range values {
		if t := TrimJavaScriptSpace(v); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, sep)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if t := TrimJavaScriptSpace(v); t != "" {
			return t
		}
	}
	return ""
}
