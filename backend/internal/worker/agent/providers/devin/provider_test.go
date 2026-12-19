package devin

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestDevinResumeHandleIsAToken(t *testing.T) {
	t.Parallel()
	agenttest.AssertTokenResumeRule(t, devinProvider{})
	assert.NoError(t, agenttest.ResumeHandleErr(devinProvider{}, "suave-muskox", ""), "Devin identifies a session by two words")
	assert.True(t, Registration().Fork.StoredSource)
}

func TestDevinClassify(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		line string
		want agent.NotificationClassification
	}{
		"retry":               {`{"method":"_cognition.ai/connection_retry","params":{"attempt":1}}`, agent.APIRetryNotification()},
		"compaction":          {`{"method":"_cognition.ai/compaction","params":{"status":"completed"}}`, agent.CompactionBoundaryNotification()},
		"failed compaction":   {`{"method":"_cognition.ai/compaction","params":{"status":"failed"}}`, agent.IncompleteCompactionBoundaryNotification()},
		"start of compaction": {`{"method":"_cognition.ai/compaction","params":{"status":"started"}}`, agent.NotificationClassification{}},
		"notice":              {`{"method":"_cognition.ai/agentNotification","params":{"title":"x"}}`, agent.NotificationClassification{}},
		"not JSON":            {`text`, agent.NotificationClassification{}},
	} {
		assert.Equal(t, tc.want, devinProvider{}.Classify(json.RawMessage(tc.line)), name)
	}
}

// A PDF file reaches Devin as the path of a saved copy. Devin turns any other binary file into a placeholder.
func TestDevinPDFPolicy(t *testing.T) {
	t.Parallel()
	agenttest.CheckPDFPolicy(t, devinProvider{}.ValidateAttachment)
}
