package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
)

func TestAgentLaunchStatus_PopulatesPublicationAttentionMode(t *testing.T) {
	cases := []struct {
		name        string
		status      leapmuxv1.AgentLaunchStatus
		parentTabID string
		protoMode   leapmuxv1.TabAttentionMode
		wantMode    string
	}{
		{
			name:        "ready delegated child",
			status:      leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_READY,
			parentTabID: fullTestID("ls-parent"),
			protoMode:   leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED,
			wantMode:    "delegated",
		},
		{
			name:      "ready muted tab",
			status:    leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_READY,
			protoMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED,
			wantMode:  "muted",
		},
		{
			name:      "retired unspecified defaults to normal",
			status:    leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_RETIRED,
			protoMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED,
			wantMode:  "normal",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			attemptID := fullTestID("ls-attempt")
			hub := &recordingHub{workers: workerRows("worker-A")}
			startSpawnIPC(t, hub, &codedWorkerDispatcher{fn: func(method string, body []byte) (proto.Message, error) {
				require.Equal(t, leapmuxv1connect.WorkerTabServiceGetAgentLaunchStatusProcedure, method)
				var req leapmuxv1.GetAgentLaunchStatusRequest
				require.NoError(t, proto.Unmarshal(body, &req))
				require.Equal(t, attemptID, req.GetAttemptedAgentId())
				return &leapmuxv1.GetAgentLaunchStatusResponse{
					Status: tc.status,
					Publication: &leapmuxv1.PublishedTab{
						Tab:           &leapmuxv1.TabIdent{TabId: attemptID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
						WorkspaceId:   "ws-1",
						TileId:        "root-1",
						Position:      "m",
						ParentTabId:   tc.parentTabID,
						AttentionMode: tc.protoMode,
					},
				}, nil
			}})

			data := runControl(t, "agent", "launch-status", "id:"+attemptID, "--worker", "id:worker-A").Data(t)
			pub, ok := data["publication"].(map[string]any)
			require.True(t, ok, "publication must be present in JSON output")
			assert.Equal(t, attemptID, pub["id"])
			assert.Equal(t, tc.parentTabID, pub["parent_tab_id"])
			assert.Equal(t, tc.wantMode, pub["attention_mode"])
		})
	}
}
