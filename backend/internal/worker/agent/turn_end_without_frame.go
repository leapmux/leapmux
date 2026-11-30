package agent

import "github.com/leapmux/leapmux/generated/contracts"

var turnEndWithoutFramePayload = []byte(`{"type":"` + contracts.TurnEndWithoutFrameType + `"}`)

// TurnEndWithoutFrame returns the content of a turn-end row for a turn that
// ended with no frame of the provider: a stop that the agent never answered, a
// failed stream, or the end of the process. The payload carries the Worker's
// neutral discriminator so the browser classifies it before provider plugins,
// and draws the outcome from the completion.
func TurnEndWithoutFrame(completion MessageCompletion) MessageContent {
	return MessageContent{
		Original:   turnEndWithoutFramePayload,
		Completion: completion,
	}
}
