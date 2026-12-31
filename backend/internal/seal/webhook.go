package seal

import (
	"encoding/json"
	"errors"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/noise"
)

const (
	AutomationWebhookMaxEnvelope   = 256 << 10
	AutomationWebhookMaxBody       = 180 << 10
	AutomationWebhookMaxSignature  = 4096
	AutomationWebhookMaxDeliveryID = 256
	AutomationMailboxMaxEvents     = 256
	AutomationMailboxMaxBytes      = 16 << 20
	AutomationMailboxBatch         = 64
	AutomationMailboxTTL           = 24 * time.Hour
)

// AutomationWebhookEvent carries the producer bytes and the signature value inside the sealed payload.
type AutomationWebhookEvent struct {
	RawBody              []byte    `json:"raw_body"`
	SignatureHeaderValue string    `json:"signature_header_value,omitempty"`
	DeliveryID           string    `json:"delivery_id,omitempty"`
	ReceivedAt           time.Time `json:"received_at"`
}

func (e AutomationWebhookEvent) validate() error {
	if len(e.RawBody) > AutomationWebhookMaxBody || len(e.SignatureHeaderValue) > AutomationWebhookMaxSignature ||
		len(e.DeliveryID) > AutomationWebhookMaxDeliveryID {
		return errors.New("the webhook body or its metadata exceeds the size limit")
	}
	return nil
}

func ValidateAutomationWebhookEnvelope(payload []byte) error {
	if len(payload) < hybridMinEnvelope || len(payload) > AutomationWebhookMaxEnvelope {
		return errors.New("the sealed webhook has an invalid length")
	}
	return validateHybridHeader(payload)
}

func SealAutomationWebhookEvent(keys *leapmuxv1.WorkerPublicKeys, workerID, automationID, eventID string, event AutomationWebhookEvent) ([]byte, error) {
	if err := event.validate(); err != nil {
		return nil, err
	}
	body, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	if len(body)+hybridMinEnvelope > AutomationWebhookMaxEnvelope {
		return nil, errors.New("the sealed webhook would exceed the size limit")
	}
	return sealHybrid(systemHybridEntropy, keys, body, workerID, "automation-webhook", automationID, eventID)
}

func OpenAutomationWebhookEvent(keys *noise.CompositeKeypair, workerID, automationID, eventID string, envelope []byte) (AutomationWebhookEvent, error) {
	if err := ValidateAutomationWebhookEnvelope(envelope); err != nil {
		return AutomationWebhookEvent{}, err
	}
	body, err := openHybrid(keys, envelope, workerID, "automation-webhook", automationID, eventID)
	if err != nil {
		return AutomationWebhookEvent{}, err
	}
	var event AutomationWebhookEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return AutomationWebhookEvent{}, errors.New("the sealed payload is not a webhook event")
	}
	return event, event.validate()
}
