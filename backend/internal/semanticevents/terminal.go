package semanticevents

import leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"

// TerminalStatusFact describes one terminal lifecycle status transition for the
// semantic event journal.
type TerminalStatusFact struct {
	Status       leapmuxv1.TerminalStatus
	StartupError string
}

// TerminalFactInput carries one domain-level terminal transition decoupled from
// WatchEvents proto envelopes. Exactly one field should be populated.
type TerminalFactInput struct {
	Status       *TerminalStatusFact
	Exit         *leapmuxv1.TerminalClosed
	Bell         bool
	Notification *leapmuxv1.TerminalNotification
	Title        *leapmuxv1.TerminalTitleChanged
	Progress     *leapmuxv1.TerminalProgress
}

// TerminalFact projects one domain-level terminal input into a SemanticTabFact
// for the event journal. Screen output, geometry, and Git metadata do not enter
// the event journal.
func TerminalFact(input TerminalFactInput) *leapmuxv1.SemanticTabFact {
	fact := &leapmuxv1.SemanticTabFact{}
	switch {
	case input.Status != nil:
		if input.Status.Status == leapmuxv1.TerminalStatus_TERMINAL_STATUS_UNSPECIFIED {
			return nil
		}
		fact.Event = &leapmuxv1.SemanticTabFact_TerminalStatus{TerminalStatus: &leapmuxv1.SemanticTerminalStatus{
			Status:       input.Status.Status,
			StartupError: input.Status.StartupError,
		}}
	case input.Exit != nil:
		closed := &leapmuxv1.TerminalClosed{}
		if input.Exit.ExitCode != nil {
			code := input.Exit.GetExitCode()
			closed.ExitCode = &code
		}
		fact.Event = &leapmuxv1.SemanticTabFact_TerminalExit{TerminalExit: closed}
	case input.Bell:
		fact.Event = &leapmuxv1.SemanticTabFact_TerminalBell{TerminalBell: &leapmuxv1.TerminalBell{}}
	case input.Notification != nil:
		fact.Event = &leapmuxv1.SemanticTabFact_TerminalNotification{TerminalNotification: &leapmuxv1.TerminalNotification{
			Title: input.Notification.GetTitle(),
			Body:  input.Notification.GetBody(),
		}}
	case input.Title != nil:
		fact.Event = &leapmuxv1.SemanticTabFact_TerminalTitle{TerminalTitle: &leapmuxv1.TerminalTitleChanged{
			Title: input.Title.GetTitle(),
		}}
	case input.Progress != nil:
		fact.Event = &leapmuxv1.SemanticTabFact_TerminalProgress{TerminalProgress: &leapmuxv1.TerminalProgress{
			State:   input.Progress.GetState(),
			Percent: input.Progress.GetPercent(),
		}}
	default:
		return nil
	}
	return fact
}
