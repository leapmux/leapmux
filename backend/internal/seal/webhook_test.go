package seal

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAutomationWebhookSealBindsTheWorkerAndEvent(t *testing.T) {
	t.Parallel()
	receiver, public := patternedReceiver(t)
	event := AutomationWebhookEvent{
		RawBody: []byte{0, 1, 255, 'x'}, SignatureHeaderValue: "signature-value",
		DeliveryID: "delivery-1", ReceivedAt: time.Unix(1, 0).UTC(),
	}
	envelope, err := SealAutomationWebhookEvent(public, "worker", "automation", "event", event)
	require.NoError(t, err)
	require.NoError(t, ValidateAutomationWebhookEnvelope(envelope))
	assert.NotContains(t, string(envelope), event.SignatureHeaderValue)
	opened, err := OpenAutomationWebhookEvent(receiver, "worker", "automation", "event", envelope)
	require.NoError(t, err)
	assert.Equal(t, event, opened)
	for _, identity := range [][3]string{
		{"other-worker", "automation", "event"},
		{"worker", "other-automation", "event"},
		{"worker", "automation", "other-event"},
	} {
		_, err := OpenAutomationWebhookEvent(receiver, identity[0], identity[1], identity[2], envelope)
		require.Error(t, err)
	}
	require.Error(t, ValidateAutomationWebhookEnvelope(envelope[:hybridMinEnvelope-1]))
	require.Error(t, ValidateAutomationWebhookEnvelope(make([]byte, AutomationWebhookMaxEnvelope+1)))
	require.Error(t, ValidateAutomationWebhookEnvelope(make([]byte, hybridMinEnvelope)))

	event.RawBody = bytes.Repeat([]byte{'x'}, AutomationWebhookMaxBody)
	_, err = SealAutomationWebhookEvent(public, "worker", "automation", "event", event)
	require.NoError(t, err)
	event.RawBody = append(event.RawBody, 'x')
	_, err = SealAutomationWebhookEvent(public, "worker", "automation", "event", event)
	require.Error(t, err)
}
