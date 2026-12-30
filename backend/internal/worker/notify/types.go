package notify

import (
	"context"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type Kind string

const (
	Prompt            Kind = "prompt"
	TurnError         Kind = "turn_error"
	AutomationFailure Kind = "automation_failure"
	Command           Kind = "command"
	Settlement        Kind = "settlement"
)

type Claim struct {
	AgentID   string
	RequestID string
	Token     string
}

type Event struct {
	Kind   Kind
	Owner  userid.UserID
	Title  string
	Body   string
	URL    string
	Tag    string
	Claim  Claim
	Prompt *v1.ControlPrompt
	State  v1.ControlResponseState
}

type ActionButton struct {
	Title string
	Token string
}

type Card struct {
	DestinationID string
	MessageID     string
}

type Channel interface {
	ID() string
	Accepts(Event) bool
	AllowsActions() bool
	Send(context.Context, Event, []ActionButton) (Card, error)
	Settle(context.Context, Card, v1.ControlResponseState) error
}
