package cmd

import (
	"context"
	"fmt"
	"io"
	"strings"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

// errPrivateStreamFellBehind is reported when a private event consumer stalls
// behind incoming frames on a shared Worker channel.
var errPrivateStreamFellBehind = cli.Newf(cli.CodeUnavailable, "the private event stream fell behind")

// workerPrivateSource streams WatchWorkerPrivateEvents for one Worker until
// ctx ends, calling onEvent for each received event. Used by closeOutcomeWatch
// and direct stream helpers.
type workerPrivateSource func(ctx context.Context, onEvent func(*leapmuxv1.WorkerPrivateEvent)) error

// privateEventDecoder decodes each frame of a WatchWorkerPrivateEvents stream
// and hands its event to onEvent.
func privateEventDecoder(onEvent func(*leapmuxv1.WorkerPrivateEvent)) func([]byte) error {
	return func(raw []byte) error {
		if len(raw) == 0 {
			return nil
		}
		var evt leapmuxv1.WorkerPrivateEvent
		if err := proto.Unmarshal(raw, &evt); err != nil {
			return cli.Wrap(cli.CodeInternal, err, "the Worker sent an invalid private event frame")
		}
		if evt.GetPayload() != nil {
			onEvent(&evt)
		}
		return nil
	}
}

func workerPrivateSourceOf(c control.Peer, workerID string, channels *sharedWorkerChannels) workerPrivateSource {
	return func(ctx context.Context, onEvent func(*leapmuxv1.WorkerPrivateEvent)) error {
		payload, err := proto.Marshal(&leapmuxv1.WatchWorkerPrivateEventsRequest{})
		if err != nil {
			return err
		}
		decode := privateEventDecoder(onEvent)
		if channels != nil {
			ch, release, err := channels.acquire(ctx, workerID)
			if err != nil {
				return err
			}
			defer release()
			return readPrivateEventsOnChannel(ctx, ch, payload, decode)
		}
		return streamWorkerInner(ctx, c, workerID,
			leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure,
			payload,
			decode,
		)
	}
}

func readPrivateEventsOnChannel(ctx context.Context, ch semanticWatchChannel, payload []byte, decode func([]byte) error) error {
	return readEncryptedStream(ctx, ch,
		leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure,
		payload,
		errPrivateStreamFellBehind,
		func(raw []byte, rpcError *leapmuxv1.RpcError, end bool) error {
			if err := semanticFrameError(rpcError); err != nil {
				return err
			}
			if len(raw) != 0 {
				if err := decode(raw); err != nil {
					return err
				}
			}
			if end {
				return io.EOF
			}
			return nil
		},
	)
}

// tabStatusState holds the last seen status of one tab so unchanged replays
// do not emit duplicate tab.status events.
type tabStatusState struct {
	cleared         bool
	text            string
	tone            leapmuxv1.TabStatusTone
	hasProgress     bool
	progressPercent uint32
}

func tabStatusStateOf(st *leapmuxv1.TabStatus) tabStatusState {
	if st == nil {
		return tabStatusState{cleared: true}
	}
	return tabStatusState{
		text:            strings.TrimSpace(st.GetText()),
		tone:            st.GetTone(),
		hasProgress:     st.ProgressPercent != nil,
		progressPercent: st.GetProgressPercent(),
	}
}

func tabPayloadTitle(payload *leapmuxv1.TabPayload) (string, bool) {
	if payload == nil {
		return "", false
	}
	switch k := payload.GetKind().(type) {
	case *leapmuxv1.TabPayload_Browser:
		return k.Browser.GetTitle(), true
	case *leapmuxv1.TabPayload_Image:
		return k.Image.GetTitle(), true
	default:
		return "", false
	}
}

// applyNotificationDestination copies dest onto ev and reports whether the
// notification belongs to the stream's scope. A notification without a
// destination is excluded when --workspace or --tab narrows the stream.
func (s *eventStream) applyNotificationDestination(ev *streamEvent, dest *leapmuxv1.NotificationDestination) bool {
	if dest == nil || dest.GetTarget() == nil {
		return s.workspace == "" && s.tabID == ""
	}
	switch d := dest.GetTarget().(type) {
	case *leapmuxv1.NotificationDestination_WorkspaceId:
		if s.tabID != "" || !s.inScope(d.WorkspaceId) {
			return false
		}
		ev.WorkspaceID = d.WorkspaceId
		return true
	case *leapmuxv1.NotificationDestination_Tab:
		tabID := d.Tab.GetTabId()
		if tab, ok := s.tabs[tabID]; ok {
			ev.WorkspaceID = tab.WorkspaceID
			ev.TabID = tab.ID
			ev.TabType = resolve.TabTypeWireName(tab.Type)
			return true
		}
		if s.workspace != "" || s.tabID != "" {
			return false
		}
		ev.TabID = tabID
		return true
	default:
		return s.workspace == "" && s.tabID == ""
	}
}

func (s *eventStream) onTabStatusChanged(fs *feedState, changed *leapmuxv1.TabStatusChanged, bootstrap bool) error {
	if changed == nil {
		return nil
	}
	tabID := changed.GetTabId()
	if tabID == "" {
		return nil
	}
	tab, ok := s.tabs[tabID]
	if !ok {
		if fs != nil {
			if fs.unscopedTabStatuses == nil {
				fs.unscopedTabStatuses = map[string]*leapmuxv1.TabStatusChanged{}
			}
			fs.unscopedTabStatuses[tabID] = changed
		}
		return nil
	}
	if fs != nil && tab.WorkerID != fs.workerID {
		return nil
	}
	st := changed.GetStatus()
	next := tabStatusStateOf(st)
	if bootstrap {
		s.tabStatuses[tab.ID] = next
		return nil
	}
	if prev, known := s.tabStatuses[tab.ID]; known && prev == next {
		return nil
	}
	s.tabStatuses[tab.ID] = next
	ev := tabStreamEvent(kindTabStatus, tab)
	if st == nil {
		ev.TabStatus = &tabStatusReport{Cleared: true}
		ev.Summary = "status cleared"
	} else {
		report := &tabStatusReport{
			Text: next.text,
			Tone: enumToken(next.tone),
		}
		if st.ProgressPercent != nil {
			pct := st.GetProgressPercent()
			report.ProgressPercent = &pct
		}
		ev.TabStatus = report
		ev.Summary = next.text
		if st.ProgressPercent != nil {
			if ev.Summary == "" {
				ev.Summary = fmt.Sprintf("(%d%%)", st.GetProgressPercent())
			} else {
				ev.Summary = fmt.Sprintf("%s (%d%%)", ev.Summary, st.GetProgressPercent())
			}
		}
	}
	return s.emit(ev)
}

func (s *eventStream) onTabPayloadRegistered(fs *feedState, reg *leapmuxv1.TabPayloadRegistered, bootstrap bool) error {
	if reg == nil {
		return nil
	}
	tabID := reg.GetTabId()
	if tabID == "" {
		return nil
	}
	tab, ok := s.tabs[tabID]
	if !ok {
		if fs != nil {
			if fs.unscopedPayloads == nil {
				fs.unscopedPayloads = map[string]*leapmuxv1.TabPayloadRegistered{}
			}
			fs.unscopedPayloads[tabID] = reg
		}
		return nil
	}
	if fs != nil && tab.WorkerID != fs.workerID {
		return nil
	}
	title, hasTitle := tabPayloadTitle(reg.GetPayload())
	if !hasTitle {
		return nil
	}
	if bootstrap {
		s.tabTitles[tab.ID] = title
		return nil
	}
	prev, known := s.tabTitles[tab.ID]
	s.tabTitles[tab.ID] = title
	if !known || prev == title {
		return nil
	}
	ev := tabStreamEvent(kindTabRenamed, tab)
	ev.Title = title
	ev.Summary = fmt.Sprintf("renamed to %q", title)
	return s.emit(ev)
}

func (s *eventStream) onTabPayloadRevoked(fs *feedState, rev *leapmuxv1.TabPayloadRevoked) {
	if rev == nil {
		return
	}
	tabID := rev.GetTabId()
	delete(s.tabTitles, tabID)
	if fs != nil {
		delete(fs.unscopedPayloads, tabID)
	}
}

func (s *eventStream) onUserNotification(workerID string, n *leapmuxv1.UserNotification) error {
	if n == nil {
		return nil
	}
	ev := streamEvent{
		Kind:           kindNotificationCreated,
		WorkerID:       workerID,
		NotificationID: n.GetId(),
		Title:          n.GetTitle(),
		Body:           n.GetBody(),
	}
	if !s.applyNotificationDestination(&ev, n.GetDestination()) {
		return nil
	}
	switch {
	case n.GetTitle() != "" && n.GetBody() != "":
		ev.Summary = fmt.Sprintf("%s: %s", n.GetTitle(), n.GetBody())
	case n.GetTitle() != "":
		ev.Summary = n.GetTitle()
	default:
		ev.Summary = n.GetBody()
	}
	return s.emit(ev)
}

func (s *eventStream) onUserNotificationCleared(workerID string, c *leapmuxv1.UserNotificationCleared) error {
	if c == nil {
		return nil
	}
	ev := streamEvent{
		Kind:           kindNotificationCleared,
		WorkerID:       workerID,
		NotificationID: c.GetId(),
		Summary:        fmt.Sprintf("notification %s cleared", cli.ShortID(c.GetId())),
	}
	if !s.applyNotificationDestination(&ev, c.GetDestination()) {
		return nil
	}
	return s.emit(ev)
}
