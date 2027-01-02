package computer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuditLogTellsWhoOpenedAndClosedASession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		actor Actor
		want  string
	}{
		{"an agent that is not bound", Actor{Kind: actorAgent, ID: "agent-2"}, "COMPUTER_AUDIT_ACTOR_KIND_AGENT agent-2 "},
		{"a viewer", Actor{Kind: actorViewer, ID: "user-1"}, "COMPUTER_AUDIT_ACTOR_KIND_VIEWER user-1 "},
		{"the Worker itself", Actor{}, "COMPUTER_AUDIT_ACTOR_KIND_SYSTEM  "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
			connectTestCompanion(t, m)
			_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: modePhysical, BoundAgentID: "agent-1", Actor: tc.actor})
			require.NoError(t, err)
			require.NoError(t, m.CloseSession(t.Context(), "tab", tc.actor))
			assert.Contains(t, auditDetails(t, m), tc.want+"Opened the physical desktop for agent-1")
			assert.Contains(t, auditDetails(t, m), tc.want+"Ended with its tab")
		})
	}
}
