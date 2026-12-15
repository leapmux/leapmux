package semanticevents

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestTerminalFactCopiesOnlySemanticFields(t *testing.T) {
	t.Parallel()
	status := &TerminalStatusFact{
		Status:       leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED,
		StartupError: "could not start",
	}
	fact := TerminalFact(TerminalFactInput{Status: status})
	require.NotNil(t, fact)
	assert.True(t, proto.Equal(&leapmuxv1.SemanticTerminalStatus{
		Status:       leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED,
		StartupError: "could not start",
	}, fact.GetTerminalStatus()))
	assert.Empty(t, fact.ProtoReflect().GetUnknown())
	status.StartupError = "changed after capture"
	assert.Equal(t, "could not start", fact.GetTerminalStatus().GetStartupError())

	closed := func(code *int32) *leapmuxv1.TerminalClosed {
		return TerminalFact(TerminalFactInput{
			Exit: &leapmuxv1.TerminalClosed{ExitCode: code},
		}).GetTerminalExit()
	}
	assert.Nil(t, closed(nil).ExitCode)
	var success int32
	recorded := closed(&success)
	success = 9
	require.NotNil(t, recorded.ExitCode)
	assert.Zero(t, *recorded.ExitCode)
	assert.NotNil(t, TerminalFact(TerminalFactInput{
		Title: &leapmuxv1.TerminalTitleChanged{},
	}).GetTerminalTitle())
	assert.NotNil(t, TerminalFact(TerminalFactInput{Bell: true}).GetTerminalBell())
	assert.Equal(t, "hi", TerminalFact(TerminalFactInput{
		Notification: &leapmuxv1.TerminalNotification{Title: "hi", Body: "there"},
	}).GetTerminalNotification().GetTitle())
	assert.Equal(t, int32(50), TerminalFact(TerminalFactInput{
		Progress: &leapmuxv1.TerminalProgress{State: leapmuxv1.TerminalProgress_STATE_NORMAL, Percent: 50},
	}).GetTerminalProgress().GetPercent())
}

func TestTerminalFactIgnoresEmptyInputs(t *testing.T) {
	t.Parallel()
	for _, input := range []TerminalFactInput{
		{},
		{Status: &TerminalStatusFact{}},
	} {
		assert.Nil(t, TerminalFact(input))
	}
}
