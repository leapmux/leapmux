package agenttest

import (
	"fmt"
	"strings"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TurnEndOutcome is one way that a turn of a provider ends.
type TurnEndOutcome struct {
	// Name is the subtest name. A package gives each required name once, and
	// may add outcomes under other names.
	Name string
	// Run drives a fresh agent through one turn that ends this way, and returns
	// the sink that recorded it.
	Run func(t *testing.T) *Sink
	// Want is the completion of the one turn-end message of the root transcript.
	// Empty means that the provider writes no turn-end message for this outcome.
	Want agent.MessageCompletion
	// WantAgentError requires one agent error or more. False requires none.
	WantAgentError bool
	// Check, when set, runs after the shared assertions, with the same sink.
	Check func(t *testing.T, sink *Sink)
}

// RequiredTurnEndOutcomes lists the names that every package gives.
var RequiredTurnEndOutcomes = []string{"completed", "interrupted", "failed"}

// AssertTurnEndCompletion runs each outcome as a subtest. It fails when a
// required name is missing or a name occurs twice.
func AssertTurnEndCompletion(t *testing.T, outcomes []TurnEndOutcome) {
	t.Helper()
	seen := make(map[string]bool, len(outcomes))
	for _, outcome := range outcomes {
		require.NotEmpty(t, outcome.Name, "every turn-end outcome must have a name")
		require.Falsef(t, seen[outcome.Name], "turn-end outcome %q occurs more than once", outcome.Name)
		seen[outcome.Name] = true
	}
	for _, name := range RequiredTurnEndOutcomes {
		require.Truef(t, seen[name], "missing required turn-end outcome %q", name)
	}

	for _, outcome := range outcomes {
		t.Run(outcome.Name, func(t *testing.T) {
			t.Parallel()
			sink := outcome.Run(t)
			require.NotNilf(t, sink, "outcome %q: Run returned a nil sink", outcome.Name)

			msgs := sink.Messages()
			var turnEnds []Message
			lastTurnEndIdx := -1
			for i, msg := range msgs {
				if msg.TurnEnd {
					turnEnds = append(turnEnds, msg)
					lastTurnEndIdx = i
				}
			}

			refused := sink.RefusedTurnEnds()
			refusedNote := ""
			if len(refused) > 0 {
				parts := make([]string, len(refused))
				for i, err := range refused {
					parts[i] = err.Error()
				}
				refusedNote = fmt.Sprintf(" (refused turn ends: %s)", strings.Join(parts, "; "))
			}

			if outcome.Want == "" {
				if len(turnEnds) != 0 {
					var got []string
					for _, te := range turnEnds {
						got = append(got, fmt.Sprintf("%q", te.Completion))
					}
					t.Errorf("outcome %q: expected no turn-end message, got %d (%s)%s", outcome.Name, len(turnEnds), strings.Join(got, ", "), refusedNote)
				}
			} else {
				switch len(turnEnds) {
				case 0:
					t.Errorf("outcome %q: expected completion %q, got no turn-end message%s", outcome.Name, outcome.Want, refusedNote)
				case 1:
					if turnEnds[0].Completion != outcome.Want {
						t.Errorf("outcome %q: expected completion %q, got %q%s", outcome.Name, outcome.Want, turnEnds[0].Completion, refusedNote)
					}
					if strings.HasPrefix(outcome.Name, "process-") && lastTurnEndIdx != len(msgs)-1 {
						t.Errorf("outcome %q: expected the turn-end message to be the last message (index %d of %d)%s", outcome.Name, lastTurnEndIdx, len(msgs), refusedNote)
					}
				default:
					t.Errorf("outcome %q: expected 1 turn-end message with completion %q, got %d turn-end messages%s", outcome.Name, outcome.Want, len(turnEnds), refusedNote)
				}
			}
			if len(refused) > 0 {
				t.Errorf("outcome %q: unexpected refused turn ends%s", outcome.Name, refusedNote)
			}

			hasAgentError := sinkHasAgentError(sink)
			assert.Equalf(t, outcome.WantAgentError, hasAgentError,
				"outcome %q: agent error presence mismatch (want=%v, got=%v)", outcome.Name, outcome.WantAgentError, hasAgentError)

			if outcome.Check != nil {
				outcome.Check(t, sink)
			}
		})
	}
}

func sinkHasAgentError(sink *Sink) bool {
	if len(AgentErrorTexts(sink.LeapMuxNotifications())) > 0 {
		return true
	}
	for _, msg := range sink.Messages() {
		if msg.LandmarkKind == leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR {
			return true
		}
	}
	for _, notif := range sink.PersistedNotifications() {
		if notif.LandmarkKind == leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR {
			return true
		}
	}
	return false
}
