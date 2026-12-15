package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

// TestEventToJSON_ClassifiesEveryWatchUserEventKind pins that `layout watch`
// renders a real snake_case label for every WatchUserEvent oneof branch.
func TestEventToJSON_ClassifiesEveryWatchUserEventKind(t *testing.T) {
	cases := []struct {
		name string
		evt  *leapmuxv1.WatchUserEvent
		want string
	}{
		{"Bootstrap", &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Bootstrap{Bootstrap: &leapmuxv1.UserSyncBootstrap{Rev: 1}}}, "bootstrap"},
		{"Delta", &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{Delta: &leapmuxv1.UserSyncDelta{Rev: 2}}}, "delta"},
		{"Presence", &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Presence{Presence: &leapmuxv1.PresenceUpdate{}}}, "presence"},
		{"AccountStateChanged", &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_AccountStateChanged{AccountStateChanged: &leapmuxv1.AccountStateChanged{Domain: leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_PROFILE}}}, "account_state_changed"},
		{"LayoutEvents", &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_LayoutEvents{LayoutEvents: &leapmuxv1.ReadLayoutEventsResponse{}}}, "layout_events"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := eventToJSON(tc.evt)
			assert.Equal(t, tc.want, got["kind"])
			assert.NotEqual(t, "unknown", got["kind"], "every oneof branch must render a real label")
		})
	}
}

func TestSnapshotWorkspaceIDs_SortsTheIds(t *testing.T) {
	t.Parallel()
	snap := &leapmuxv1.LayoutStateSnapshot{
		Workspaces: []*leapmuxv1.WorkspaceLayoutSummary{
			{WorkspaceId: "ws-delta"},
			{WorkspaceId: "ws-alpha"},
			{WorkspaceId: "ws-charlie"},
			{WorkspaceId: "ws-bravo"},
			{WorkspaceId: "ws-echo"},
		},
	}
	want := []string{"ws-alpha", "ws-bravo", "ws-charlie", "ws-delta", "ws-echo"}
	assert.Equal(t, want, snapshotWorkspaceIDs(snap))

	got := eventToJSON(&leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Bootstrap{
		Bootstrap: &leapmuxv1.UserSyncBootstrap{Rev: 3, Layout: snap},
	}})
	assert.Equal(t, "bootstrap", got["kind"])
	assert.Equal(t, want, got["workspaces"])
}

func TestLayoutWatchEvent_TextLineAndTSV(t *testing.T) {
	cases := []struct {
		name string
		evt  *leapmuxv1.WatchUserEvent
		want string
	}{
		{
			"bootstrap",
			&leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Bootstrap{Bootstrap: &leapmuxv1.UserSyncBootstrap{
				Rev: 4,
				Layout: &leapmuxv1.LayoutStateSnapshot{
					Workspaces: []*leapmuxv1.WorkspaceLayoutSummary{{WorkspaceId: "ws-1"}, {WorkspaceId: "ws-2"}},
				},
			}}},
			"bootstrap workspaces=2 rev=4",
		},
		{
			"delta with domains",
			&leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{Delta: &leapmuxv1.UserSyncDelta{
				Rev:        9,
				Layout:     &leapmuxv1.LayoutStateSnapshot{Workspaces: []*leapmuxv1.WorkspaceLayoutSummary{{WorkspaceId: "ws-1"}}},
				Workspaces: &leapmuxv1.WorkspacesDelta{},
			}}},
			"delta rev=9 (layout, workspaces)",
		},
		{
			"delta empty",
			&leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{Delta: &leapmuxv1.UserSyncDelta{Rev: 5}}},
			"delta rev=5",
		},
		{
			"presence",
			&leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Presence{Presence: &leapmuxv1.PresenceUpdate{WorkspaceId: "ws-1234567890", ActiveClientId: "client-999999"}}},
			"presence workspace=ws-12345 client=client-9",
		},
		{
			"account state changed",
			&leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_AccountStateChanged{AccountStateChanged: &leapmuxv1.AccountStateChanged{Domain: leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_PROFILE}}},
			"account_state_changed domain=profile",
		},
		{
			"layout events",
			&leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_LayoutEvents{LayoutEvents: &leapmuxv1.ReadLayoutEventsResponse{
				Records: []*leapmuxv1.LayoutEventRecord{{Sequence: 1}},
			}}},
			"layout_events count=1",
		},
		{
			"nil event never prints <nil>",
			nil,
			"unknown",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := layoutWatchEvent{event: tc.evt}
			line := ev.TextLine()
			assert.Equal(t, tc.want, line)
			assert.NotContains(t, line, "<nil>")

			var tsvBuf bytes.Buffer
			p := &cli.Printer{Out: &tsvBuf, Err: &bytes.Buffer{}, Format: cli.FormatTSV}
			require.NoError(t, p.Event(ev))
			assert.Equal(t, tc.want+"\n", tsvBuf.String(), "TSV must render readable text rather than dashes for nested fields")

			raw, err := json.Marshal(ev)
			require.NoError(t, err)
			wantJSON, err := json.Marshal(eventToJSON(tc.evt))
			require.NoError(t, err)
			assert.JSONEq(t, string(wantJSON), string(raw))
		})
	}
}

func TestLayoutWatch_ExplicitMissingWorkspaceFailsBeforeSubscribing(t *testing.T) {
	userEvents := newFakeUserEvents()
	hub := &recordingHub{}
	startSpawnIPC(t, hub, newEventsWorker(), func(r *controlipc.Router) {
		r.HubStreams = userEvents
	})
	o := runControl(t, "layout", "watch", "id:missing", "--json")
	require.NotEqual(t, cli.ExitOK, o.Code)
	select {
	case ids := <-userEvents.workspaceIDs:
		t.Fatalf("layout watch subscribed to WatchUser with %v before verifying the workspace", ids)
	default:
	}

	notFoundHub := &getWorkspaceErrorHub{err: connect.NewError(connect.CodeNotFound, "workspace not found")}
	startSpawnIPC(t, &recordingHub{}, newEventsWorker(), func(r *controlipc.Router) {
		r.Hub = notFoundHub
		r.HubStreams = userEvents
	})
	o2 := runControl(t, "layout", "watch", "id:missing", "--json")
	o2.requireFailure(t, cli.CodeNotFound)
	select {
	case ids := <-userEvents.workspaceIDs:
		t.Fatalf("layout watch subscribed to WatchUser with %v after GetWorkspace failed", ids)
	default:
	}
}

type getWorkspaceErrorHub struct {
	recordingHub
	err error
}

func (h *getWorkspaceErrorHub) CallInner(ctx context.Context, userID userid.UserID, procedure string, payload []byte) ([]byte, error) {
	if procedure == leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure {
		return nil, h.err
	}
	return h.recordingHub.CallInner(ctx, userID, procedure, payload)
}
