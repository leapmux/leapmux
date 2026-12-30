package cmd

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
)

func TestAutomationWebhookPayloadIsReadAsRawBytes(t *testing.T) {
	t.Parallel()
	data := append([]byte{0, 255, '\r', '\n'}, bytes.Repeat([]byte("A"), seal.AutomationWebhookMaxBody-4)...)
	body, err := readWebhookInput(bytes.NewReader(data), seal.AutomationWebhookMaxBody)
	require.NoError(t, err)
	require.Equal(t, data, body)
	_, err = readWebhookInput(bytes.NewReader(append(data, 'x')), seal.AutomationWebhookMaxBody)
	require.Error(t, err)
}

func TestAutomationWebhookSelectsOnlyEventsOfTheRequestedMode(t *testing.T) {
	t.Parallel()
	doorbell := &v1.AutomationWebhook{Mode: v1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_DOORBELL}
	mailbox := &v1.AutomationWebhook{Mode: v1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_MAILBOX}
	event := func(id string, config *v1.AutomationWebhook) *v1.AutomationEventState {
		return &v1.AutomationEventState{EventId: id, Kind: &v1.AutomationEventState_Webhook{Webhook: &v1.AutomationWebhookState{Webhook: config}}}
	}
	events := []*v1.AutomationEventState{event("first", mailbox), event("second", mailbox), event("third", doorbell)}
	selected, err := selectWebhookEvent(events, "", doorbell.GetMode())
	require.NoError(t, err)
	require.Equal(t, "third", selected)
	_, err = selectWebhookEvent(events, "", mailbox.GetMode())
	require.Error(t, err)
	selected, err = selectWebhookEvent(events, "second", mailbox.GetMode())
	require.NoError(t, err)
	require.Equal(t, "second", selected)
	_, err = selectWebhookEvent(events, "second", doorbell.GetMode())
	require.Error(t, err)
}
