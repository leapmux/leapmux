package opencode

import (
	"encoding/json"
	"errors"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// Native notification classification selects the reducer for both live and recovered records.
func (run *openCodeRun) persistNativeRecord(content agent.MessageContent) error {
	if (opencodeProvider{}).Classify(content.Original).Consolidatable() {
		_, err := run.sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content)
		return err
	}
	return run.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{})
}

// openCodeRetainedOutput records the first write that the output queue
// retains, so a sequence of writes goes on after it. The queue retries a
// retained write at a later flush, so only a real failure stops the sequence.
type openCodeRetainedOutput struct{ first error }

// failure returns err when it is a real failure. It records a retained write
// and returns nil.
func (r *openCodeRetainedOutput) failure(err error) error {
	if !agent.OutputRetained(err) {
		return err
	}
	if r.first == nil {
		r.first = err
	}
	return nil
}

// recoverOpenCodeAssistantOutput keeps native content order across text and
// tools. It returns the first retained write after it recovers every part.
func recoverOpenCodeAssistantOutput(messageID string, snapshot *openCodeAssistantSnapshot, attempt openCodeAttempt, text *openCodeTextStreams, tools *openCodeToolStreams) error {
	if snapshot == nil || snapshot.Content == nil {
		return errors.New("the recovered OpenCode assistant requires a decoded content array")
	}
	var retained openCodeRetainedOutput
	ordinals := make(map[string]int)
	for _, raw := range *snapshot.Content {
		var part openCodeRecoveredPart
		if err := json.Unmarshal(raw, &part); err != nil {
			return err
		}
		switch part.Type {
		case "text", "reasoning":
			ordinal := ordinals[part.Type]
			ordinals[part.Type]++
			_, err := text.recoverPart(messageID, ordinal, part, snapshot, attempt)
			if err := retained.failure(err); err != nil {
				return err
			}
		case "tool":
			if err := retained.failure(tools.recoverPart(messageID, raw)); err != nil {
				return err
			}
		}
	}
	return retained.first
}
