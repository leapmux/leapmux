package opencode

import (
	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// TurnEndText reads the error of a failed execution. After a lost event stream, the turn end is the stored record of the
// execution, which holds the error itself.
func (opencodeProvider) TurnEndText(message agent.MessageContent) string {
	record := providerkit.RawFields(message.Original)
	switch providerkit.ObjectString(record, "type") {
	case contracts.OpenCodeNativeEventExecutionFailed:
		record = providerkit.RawFields(record["data"])
	case contracts.OpenCodeNativeMessageTypeIdle:
	default:
		return ""
	}
	return providerkit.ObjectString(providerkit.RawFields(record["error"]), "message")
}
