package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

// runLayoutWatch subscribes to /ws/userevents and prints each event as one
// stream event. The first event is UserSyncBootstrap; subsequent events are
// UserSyncDelta, PresenceUpdate, AccountStateChanged, or LayoutEvents.
func runLayoutWatch(inv *cli.Invocation) (any, error) {
	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var workspaceIDs []string
	if inv.HasArg("workspace") {
		callSession := s.timed()
		ws, err := callSession.resolveOne(resolve.KindWorkspace, inv.Arg("workspace"))
		if err == nil {
			var resp leapmuxv1.GetWorkspaceResponse
			err = hubCallUnary(callSession.ctx, callSession.c, leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure,
				&leapmuxv1.GetWorkspaceRequest{WorkspaceId: ws.ID}, &resp)
		}
		callSession.Close()
		if err != nil {
			return nil, err
		}
		workspaceIDs = []string{ws.ID}
	}
	session := hubUserEvents(s.c, workspaceIDs)
	err = session(s.ctx, func(evt *leapmuxv1.WatchUserEvent) error {
		return inv.Printer.Event(layoutWatchEvent{event: evt})
	})
	if err != nil && !errors.Is(err, context.Canceled) && s.ctx.Err() == nil {
		return nil, err
	}
	return nil, nil
}

type layoutWatchEvent struct {
	event *leapmuxv1.WatchUserEvent
	data  map[string]any
}

func (e layoutWatchEvent) MarshalJSON() ([]byte, error) {
	if e.event == nil && e.data != nil {
		return json.Marshal(e.data)
	}
	return json.Marshal(eventToJSON(e.event))
}

func (e layoutWatchEvent) TextValue() string {
	return e.TextLine()
}

func (e layoutWatchEvent) TextLine() string {
	if e.event == nil && e.data != nil {
		return layoutWatchTextFromMap(e.data)
	}
	switch ev := e.event.GetEvent().(type) {
	case *leapmuxv1.WatchUserEvent_Bootstrap:
		wsCount := len(ev.Bootstrap.GetLayout().GetWorkspaces())
		if wsCount == 0 {
			wsCount = len(ev.Bootstrap.GetWorkspaces().GetWorkspaces())
		}
		return fmt.Sprintf("bootstrap workspaces=%d rev=%d", wsCount, ev.Bootstrap.GetRev())
	case *leapmuxv1.WatchUserEvent_Delta:
		domains := deltaDomainNames(ev.Delta)
		if len(domains) == 0 {
			return fmt.Sprintf("delta rev=%d", ev.Delta.GetRev())
		}
		return fmt.Sprintf("delta rev=%d (%s)", ev.Delta.GetRev(), strings.Join(domains, ", "))
	case *leapmuxv1.WatchUserEvent_Presence:
		return fmt.Sprintf("presence workspace=%s client=%s", cli.ShortID(ev.Presence.GetWorkspaceId()), cli.ShortID(ev.Presence.GetActiveClientId()))
	case *leapmuxv1.WatchUserEvent_AccountStateChanged:
		return fmt.Sprintf("account_state_changed domain=%s", enumToken(ev.AccountStateChanged.GetDomain()))
	case *leapmuxv1.WatchUserEvent_LayoutEvents:
		return fmt.Sprintf("layout_events count=%d", len(ev.LayoutEvents.GetRecords()))
	default:
		return "unknown"
	}
}

func mapStringField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func layoutWatchTextFromMap(data map[string]any) string {
	kind := mapStringField(data, "kind")
	switch kind {
	case "bootstrap":
		workspaces, _ := data["workspaces"].([]string)
		rev, _ := data["rev"].(uint64)
		return fmt.Sprintf("bootstrap workspaces=%d rev=%d", len(workspaces), rev)
	case "delta":
		rev, _ := data["rev"].(uint64)
		domains, _ := data["domains"].([]string)
		if len(domains) == 0 {
			return fmt.Sprintf("delta rev=%d", rev)
		}
		return fmt.Sprintf("delta rev=%d (%s)", rev, strings.Join(domains, ", "))
	case "presence":
		return fmt.Sprintf("presence workspace=%s client=%s", cli.ShortID(mapStringField(data, "workspace_id")), cli.ShortID(mapStringField(data, "active_client_id")))
	case "account_state_changed":
		return fmt.Sprintf("account_state_changed domain=%s", mapStringField(data, "domain"))
	case "layout_events":
		return "layout_events"
	case "":
		return "unknown"
	default:
		return kind
	}
}

func eventToJSON(evt *leapmuxv1.WatchUserEvent) map[string]any {
	switch e := evt.GetEvent().(type) {
	case *leapmuxv1.WatchUserEvent_Bootstrap:
		b := e.Bootstrap
		out := map[string]any{
			"kind":       "bootstrap",
			"rev":        b.GetRev(),
			"workspaces": snapshotWorkspaceIDs(b.GetLayout()),
		}
		if uid := b.GetLayout().GetUserId(); uid != "" {
			out["user_id"] = uid
		}
		if b.GetLayout() != nil {
			out["nodes"] = len(b.GetLayout().GetNodes())
			out["tabs"] = len(b.GetLayout().GetTabs())
			out["floating_windows"] = len(b.GetLayout().GetFloatingWindows())
		}
		return out
	case *leapmuxv1.WatchUserEvent_Delta:
		d := e.Delta
		out := map[string]any{
			"kind":    "delta",
			"rev":     d.GetRev(),
			"domains": deltaDomainNames(d),
		}
		if d.GetLayout() != nil {
			out["workspaces"] = snapshotWorkspaceIDs(d.GetLayout())
			out["nodes"] = len(d.GetLayout().GetNodes())
			out["tabs"] = len(d.GetLayout().GetTabs())
			out["floating_windows"] = len(d.GetLayout().GetFloatingWindows())
		}
		return out
	case *leapmuxv1.WatchUserEvent_Presence:
		return map[string]any{
			"kind":             "presence",
			"workspace_id":     e.Presence.GetWorkspaceId(),
			"active_client_id": e.Presence.GetActiveClientId(),
		}
	case *leapmuxv1.WatchUserEvent_AccountStateChanged:
		return map[string]any{
			"kind":   "account_state_changed",
			"domain": enumToken(e.AccountStateChanged.GetDomain()),
		}
	case *leapmuxv1.WatchUserEvent_LayoutEvents:
		return map[string]any{
			"kind":  "layout_events",
			"count": len(e.LayoutEvents.GetRecords()),
		}
	}
	return map[string]any{"kind": "unknown"}
}

func snapshotWorkspaceIDs(snap *leapmuxv1.LayoutStateSnapshot) []string {
	if snap == nil {
		return nil
	}
	out := make([]string, 0, len(snap.GetWorkspaces()))
	for _, ws := range snap.GetWorkspaces() {
		if ws.GetWorkspaceId() != "" {
			out = append(out, ws.GetWorkspaceId())
		}
	}
	slices.Sort(out)
	return out
}

func deltaDomainNames(d *leapmuxv1.UserSyncDelta) []string {
	if d == nil {
		return nil
	}
	var domains []string
	if d.GetLayout() != nil {
		domains = append(domains, "layout")
	}
	if d.GetWorkspaces() != nil {
		domains = append(domains, "workspaces")
	}
	if d.GetSections() != nil {
		domains = append(domains, "sections")
	}
	if d.GetWorkers() != nil {
		domains = append(domains, "workers")
	}
	if d.GetUserSettings() != nil {
		domains = append(domains, "user_settings")
	}
	return domains
}
