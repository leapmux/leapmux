package agent

import (
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/stretchr/testify/assert"
)

func TestTurnEndWithoutFrame(t *testing.T) {
	t.Parallel()

	wantPayload := []byte(`{"type":"` + contracts.TurnEndWithoutFrameType + `"}`)
	for _, completion := range []MessageCompletion{
		MessageCompletionComplete,
		MessageCompletionInterrupted,
		MessageCompletionError,
		MessageCompletionFinished,
	} {
		content := TurnEndWithoutFrame(completion)
		assert.Equal(t, wantPayload, content.Original)
		assert.Equal(t, completion, content.Completion)
	}
}
