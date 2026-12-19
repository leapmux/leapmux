package agenttest

import (
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// HeldWrites decorates services so that each write that Hold selects lands at
// once, and then reports what an ordered sink reports for a write that its
// output queue still holds: a PendingOutputError. The queue finishes such a
// write later, so a provider must let it go on as a write that lands. A child
// sink takes the same decoration.
type HeldWrites struct {
	agent.ProviderServices
	// Hold selects the writes that report a held write, by the name of their
	// method, such as "PersistMessage".
	Hold func(write string) bool
}

// HoldWrites decorates services so that each write that hold selects reports
// a held write (HeldWrites).
func HoldWrites(services agent.ProviderServices, hold ...string) HeldWrites {
	return HeldWrites{ProviderServices: services, Hold: func(write string) bool {
		for _, held := range hold {
			if held == write {
				return true
			}
		}
		return false
	}}
}

// held is the result of a write that landed with err: a held write when Hold
// selects it, else err.
func (services HeldWrites) held(write string, err error) error {
	if err == nil && services.Hold(write) {
		return &agent.PendingOutputError{Err: agent.ErrOutputInFlight}
	}
	return err
}

func (services HeldWrites) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	return services.held("PersistMessage", services.ProviderServices.PersistMessage(source, content, span))
}

func (services HeldWrites) PersistNotification(source leapmuxv1.MessageSource, content agent.MessageContent) (bool, error) {
	broadcast, err := services.ProviderServices.PersistNotification(source, content)
	return broadcast, services.held("PersistNotification", err)
}

func (services HeldWrites) PersistWorkerNotification(content agent.MessageContent) (bool, error) {
	broadcast, err := services.ProviderServices.PersistWorkerNotification(content)
	return broadcast, services.held("PersistWorkerNotification", err)
}

func (services HeldWrites) PersistTurnEnd(content agent.MessageContent, span agent.SpanInfo) error {
	return services.held("PersistTurnEnd", services.ProviderServices.PersistTurnEnd(content, span))
}

func (services HeldWrites) PersistChildPrompt(childAgentID, prompt string) error {
	return services.held("PersistChildPrompt", services.ProviderServices.PersistChildPrompt(childAgentID, prompt))
}

func (services HeldWrites) PersistChildUserMessage(childAgentID, text string) error {
	return services.held("PersistChildUserMessage", services.ProviderServices.PersistChildUserMessage(childAgentID, text))
}

func (services HeldWrites) PersistChildMessage(childAgentID string, source leapmuxv1.MessageSource, content []byte, span agent.SpanInfo) error {
	return services.held("PersistChildMessage", services.ProviderServices.PersistChildMessage(childAgentID, source, content, span))
}

func (services HeldWrites) PublishNativeReplyTurn(turn agent.NativeReplyTurn) error {
	return services.held("PublishNativeReplyTurn", services.ProviderServices.PublishNativeReplyTurn(turn))
}

func (services HeldWrites) ChildSink(childAgentID string) agent.ProviderServices {
	child := services.ProviderServices.ChildSink(childAgentID)
	if child == nil {
		return nil
	}
	return HeldWrites{ProviderServices: child, Hold: services.Hold}
}
