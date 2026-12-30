package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/sections"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/hub/usersettings"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/wskeepalive"
)

// UserEventsHandler upgrades to a WebSocket and streams unified WatchUserEvent
// frames (`UserSyncBootstrap`, `UserSyncDelta`, `PresenceUpdate`,
// `ReadLayoutEventsResponse`, and `AccountStateChanged`) scoped by `topics`,
// `workspace_ids`, and the caller's OAuth/session scopes.
type UserEventsHandler struct {
	checkpoints layoutCheckpoints
	wsAuthenticator
	broadcaster     syncbus.SyncBroadcaster
	layoutEngine    *layout.Engine
	snapshotWorkers func(context.Context, userid.UserID) ([]*leapmuxv1.Worker, error)
	queuePool       *sendq.Pool
	bootstrapGate   chan struct{}
}

// NewUserEventsHandler returns a handler ready to mount at `/ws/userevents`.
func NewUserEventsHandler(
	st store.Store,
	sessionHasher auth.SecretHasher,
	broadcaster syncbus.SyncBroadcaster,
	layoutEngine *layout.Engine,
	authContexts *auth.AuthContextRegistry,
	soloUser *auth.UserInfo,
	secureCookie func(context.Context) bool,
	queuePool *sendq.Pool,
) *UserEventsHandler {
	if queuePool == nil {
		panic("service: NewUserEventsHandler requires a queue pool")
	}
	concurrentBuilds := max(1, queuePool.Capacity()/
		(int64(channelwire.UserEventsReadLimit)*config.UserEventsResidentFactor))
	return &UserEventsHandler{
		checkpoints: layoutCheckpoints{clock: quartz.NewReal()},
		wsAuthenticator: newWSAuthenticator(st, sessionHasher, authContexts, soloUser, secureCookie,
			leapmuxv1.Scope_SCOPE_WORKSPACE_READ, leapmuxv1.Scope_SCOPE_WORKER_READ),
		broadcaster:   broadcaster,
		layoutEngine:  layoutEngine,
		queuePool:     queuePool,
		bootstrapGate: make(chan struct{}, concurrentBuilds),
	}
}

// WithTokenValidator wires Bearer-auth support.
func (h *UserEventsHandler) WithTokenValidator(v *auth.TokenValidator) *UserEventsHandler {
	h.tokenValidator = v
	return h
}

// WithWorkerSnapshotter attaches the WorkerManagementService worker-list
// projection used to build authoritative WorkersDelta snapshots.
func (h *UserEventsHandler) WithWorkerSnapshotter(fn func(context.Context, userid.UserID) ([]*leapmuxv1.Worker, error)) *UserEventsHandler {
	h.snapshotWorkers = fn
	return h
}

type userEventsRequest struct {
	layoutSync        string
	workspaceIDs      []string
	requested         map[string]bool
	clientID          string
	explicitTopics    bool
	wantState         bool
	wantWorkers       bool
	wantLayoutJournal bool
	layoutWorkspaceID string
	layoutAfterCursor []byte
}

func (r userEventsRequest) requiredScopes() []leapmuxv1.Scope {
	var scopes []leapmuxv1.Scope
	if r.wantState || r.wantLayoutJournal {
		scopes = append(scopes, leapmuxv1.Scope_SCOPE_WORKSPACE_READ)
	}
	if r.explicitTopics && r.wantWorkers {
		scopes = append(scopes, leapmuxv1.Scope_SCOPE_WORKER_READ)
	}
	return scopes
}

func parseUserEventsTopics(q url.Values) (userEventsRequest, error) {
	var req userEventsRequest
	topics, err := channelwire.ParseUserEventsTopicsFromQuery(q)
	if err != nil {
		return userEventsRequest{}, err
	}
	if len(topics) == 0 {
		req.wantState = true
		req.wantWorkers = true
		return req, nil
	}
	req.explicitTopics = true
	for _, topic := range topics {
		switch topic {
		case leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_UNSPECIFIED:
		case leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_STATE:
			req.wantState = true
		case leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_WORKERS:
			req.wantWorkers = true
		case leapmuxv1.UserEventTopic_USER_EVENT_TOPIC_LAYOUT_JOURNAL:
			req.wantLayoutJournal = true
		}
	}
	return req, nil
}

func parseUserEventsParams(q url.Values, req userEventsRequest, queryErr error) (userEventsRequest, error) {
	if queryErr != nil {
		return userEventsRequest{}, errors.New("invalid user events query")
	}
	if values, ok := q[contracts.WSParamLayoutSync]; ok {
		if !req.wantState || len(values) != 1 || (values[0] != "full" && !id.IsGenerated(values[0])) {
			return userEventsRequest{}, errors.New("invalid layout sync request")
		}
		req.layoutSync = values[0]
	}
	if raw := q.Get(contracts.WSParamWorkspaceIDs); raw != "" {
		for w := range strings.SplitSeq(raw, ",") {
			if w = strings.TrimSpace(w); w != "" {
				req.workspaceIDs = append(req.workspaceIDs, w)
			}
		}
	}
	if !req.wantState && len(req.workspaceIDs) > 0 {
		return userEventsRequest{}, errors.New("workspace_ids requires the state topic")
	}
	req.layoutWorkspaceID = channelwire.ParseLayoutWorkspaceIDFromQuery(q)
	layoutAfterCursor, err := channelwire.ParseLayoutCursorFromQuery(q)
	if err != nil {
		return userEventsRequest{}, err
	}
	req.layoutAfterCursor = layoutAfterCursor

	clientID, err := channelwire.ParseUserEventsClientIDFromQuery(q)
	if err != nil {
		return userEventsRequest{}, err
	}
	req.clientID = clientID

	if !req.wantLayoutJournal && (req.layoutWorkspaceID != "" || len(req.layoutAfterCursor) > 0) {
		return userEventsRequest{}, errors.New("layout_workspace_id and layout_after_cursor require the layout_journal topic")
	}
	if len(req.workspaceIDs) > 0 {
		req.requested = make(map[string]bool, len(req.workspaceIDs))
		for _, workspaceID := range req.workspaceIDs {
			req.requested[workspaceID] = true
		}
	}
	return req, nil
}

func parseUserEventsRequest(r *http.Request) (userEventsRequest, error) {
	q, queryErr := url.ParseQuery(r.URL.RawQuery)
	req, err := parseUserEventsTopics(q)
	if err != nil {
		return userEventsRequest{}, err
	}
	return parseUserEventsParams(q, req, queryErr)
}

func (h *UserEventsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	user, err := h.authenticate(r)
	if err != nil {
		writeHTTPAuthError(w, "user events", err)
		return
	}

	userID := user.ID.String()
	q, queryErr := url.ParseQuery(r.URL.RawQuery)
	req, err := parseUserEventsTopics(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := requireScopes(user, req.requiredScopes()...); err != nil {
		writeHTTPAuthError(w, "user events", err)
		return
	}
	// Require the topic scopes before validating the remaining parameters.
	req, err = parseUserEventsParams(q, req, queryErr)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if !req.wantState {
		h.serveLightweightWebSocket(w, r, user, req)
		return
	}

	conn, ok := openUserEventsConn(w, r, h, userID, user)
	if !ok {
		return
	}
	defer conn.close()

	presenceID := presenceClientID(user, req.clientID)
	if h.layoutEngine != nil && h.layoutEngine.Presence() != nil {
		h.layoutEngine.Presence().OnConnect(user.ID, presenceID)
		conn.addCloseHook(func() {
			h.layoutEngine.Presence().OnDisconnect(user.ID, presenceID, conn.cleanClose.Load())
		})
	}

	// Subscribe to SyncBroadcaster BEFORE snapshotting so mutations committing
	// between snapshot reads and live streaming are never missed, and AFTER
	// Presence.OnConnect so this connection receives its initial leader inside
	// UserSyncBootstrap without a duplicate PresenceUpdate echo.
	var syncCh <-chan syncbus.Notification
	releaseSync := func() {}
	if h.broadcaster != nil {
		syncCh, releaseSync = h.broadcaster.Subscribe(r.Context(), user.ID, user.IsAdmin)
		defer releaseSync()
	}
	conn.addCloseHook(releaseSync)

	// The pool of the user events never evicts a member: it refuses the frame that
	// does not fit (see config.userEventsQueueClass). sendq requires a callback.
	queue := newSubscriberQueue(h.queuePool, func(error) {
		conn.cancel()
	})
	conn.addCloseHook(queue.Close)

	select {
	case h.bootstrapGate <- struct{}{}:
	default:
		slog.Warn("userevents: too many bootstrap frames already being built, asking the client to retry",
			"user_id", user.ID, "concurrent_builds", cap(h.bootstrapGate))
		conn.closeWith(websocket.StatusTryAgainLater, "temporarily unavailable, retry")
		return
	}
	var releaseBuild sync.Once
	endBuild := func() { releaseBuild.Do(func() { <-h.bootstrapGate }) }
	defer endBuild()

	bootstrapProto, err := h.buildSyncBootstrap(conn.ctx, user, presenceID, req)
	if err != nil {
		endBuild()
		if connect.CodeOf(err) == connect.CodePermissionDenied {
			conn.closeWith(websocket.StatusPolicyViolation, contracts.CloseReasonForbidden)
		} else {
			slog.Error("userevents: bootstrap snapshot failed", "user_id", user.ID, "error", err)
			conn.closeWith(websocket.StatusTryAgainLater, "temporarily unavailable, retry")
		}
		return
	}
	var baseline *layoutBaseline
	if boot := bootstrapProto.GetBootstrap(); req.layoutSync != "" && boot.Layout != nil {
		prev := h.checkpoints.lookup(req.scope(user), req.layoutSync, boot.Layout.Rev)
		boot.LayoutSync, baseline, err = encodeLayoutSync(prev, boot.Layout)
		if err != nil {
			conn.closeWith(websocket.StatusPolicyViolation, contracts.CloseReasonSnapshotTooLarge)
			return
		}
		boot.Layout = nil
	}
	bootstrapEvt := newMarshaledUserEvent(bootstrapProto)
	if bootstrapEvt.WireSize() > contracts.MaxMessageSize {
		endBuild()
		slog.Error("userevents: opening snapshot exceeds max message size",
			"user_id", user.ID, "wire_bytes", bootstrapEvt.WireSize())
		conn.closeWith(websocket.StatusPolicyViolation, contracts.CloseReasonSnapshotTooLarge)
		return
	}

	admission := queue.AdmitBootstrap(bootstrapEvt)
	endBuild()
	switch admission {
	case bootstrapNotAdmissible:
		return
	case bootstrapUnfittable:
		slog.Error("userevents: opening snapshot exceeds the entire user-events queue budget; raise queue_budget.userevents_bytes",
			"user_id", user.ID,
			"frame_charged_bytes", bootstrapEvt.Size(),
			"frame_wire_bytes", bootstrapEvt.WireSize(),
			"pool_capacity", h.queuePool.Capacity())
		conn.closeWith(websocket.StatusPolicyViolation, contracts.CloseReasonSnapshotTooLarge)
		return
	case bootstrapPoolFull:
		slog.Warn("userevents: shared queue memory is full, asking client to retry",
			"user_id", user.ID,
			"frame_charged_bytes", bootstrapEvt.Size(),
			"pool_used", h.queuePool.Used(), "pool_capacity", h.queuePool.Capacity())
		conn.closeWith(websocket.StatusTryAgainLater, "temporarily unavailable, retry")
		return
	case bootstrapAdmitted:
		conn.baseline = baseline
		h.checkpoints.remember(req.scope(user), baseline)
	}

	writeErr := conn.writeFramed(bootstrapEvt)
	queue.BootstrapSent()
	if writeErr != nil {
		slog.Debug("userevents: write bootstrap failed", "user_id", user.ID, "error", writeErr)
		return
	}
	conn.clampRev(bootstrapProto.GetBootstrap().GetRev())

	conn.startKeepalive(h, userID)

	var layoutJournalWake chan struct{}
	if req.wantLayoutJournal {
		layoutJournalWake = make(chan struct{}, 1)
		conn.startLayoutPump(h, user, req, layoutJournalWake, nil)
	}

	if syncCh != nil {
		conn.startSyncLoop(user.ID, syncCh, layoutJournalWake, func(note syncbus.Notification) error {
			return h.handleSyncNotification(conn, user, req, note, queue)
		})
	}

	for {
		evt, ok := queue.Next(conn.ctx)
		if !ok {
			return
		}
		if err := conn.writeFramed(evt); err != nil {
			slog.Debug("userevents: write event failed", "user_id", user.ID, "error", err)
			conn.cancel()
			return
		}
	}
}

const layoutEventRecheck = 2 * time.Second

type userEventsConn struct {
	baseline     *layoutBaseline
	ws           *websocket.Conn
	cleanupLease func()
	readCtx      context.Context
	cancelReads  context.CancelFunc
	ctx          context.Context
	cancel       context.CancelFunc

	// lastSentRev is the highest sync revision emitted on this connection.
	// Written synchronously on bootstrap and then exclusively by the single
	// sync loop goroutine so emitted frames never regress rev.
	lastSentRev uint64

	writeMu    sync.Mutex
	wg         sync.WaitGroup
	closeHooks []func()
	closeOnce  sync.Once
	cleanClose atomic.Bool
}

func (c *userEventsConn) clampRev(rev uint64) uint64 {
	if rev < c.lastSentRev {
		return c.lastSentRev
	}
	c.lastSentRev = rev
	return rev
}

func openUserEventsConn(
	w http.ResponseWriter,
	r *http.Request,
	h *UserEventsHandler,
	userID string,
	user *auth.UserInfo,
) (*userEventsConn, bool) {
	wsConn, ok := acceptWebSocket(
		w, r, endpointUserEvents, contracts.WSSubprotocolUserEventsRelay,
		channelwire.UserEventsReadLimit, userSubject(userID),
	)
	if !ok {
		return nil, false
	}

	leaseCtx, cleanupLease, outcome := h.authLease.bind(r.Context(), user, wsConn)
	if outcome != auth.LeaseGranted {
		return nil, false
	}

	readCtx, cancelReads := context.WithCancel(leaseCtx)
	ctx, cancel := context.WithCancel(leaseCtx)
	return &userEventsConn{
		ws:           wsConn,
		cleanupLease: cleanupLease,
		readCtx:      readCtx,
		cancelReads:  cancelReads,
		ctx:          ctx,
		cancel:       cancel,
	}, true
}

func (c *userEventsConn) startKeepalive(h *UserEventsHandler, userID string) {
	h.keepalive.StartDrainingReads(c.readCtx, wskeepalive.Probe{
		Conn:   c.ws,
		Cancel: c.cancel,
		OnReadError: func(err error) {
			status := websocket.CloseStatus(err)
			if status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway {
				c.cleanClose.Store(true)
			}
		},
		Attrs: userSubject(userID).logAttrs(endpointUserEvents),
	})
}

func (c *userEventsConn) startSyncLoop(
	userID userid.UserID,
	syncCh <-chan syncbus.Notification,
	layoutJournalWake chan<- struct{},
	onNote func(syncbus.Notification) error,
) {
	c.wg.Go(func() {
		for {
			select {
			case <-c.ctx.Done():
				return
			case note, ok := <-syncCh:
				if !ok {
					// Broadcaster closed during Hub shutdown: exit cleanly so
					// conn.close() closes with StatusNormalClosure and zero
					// spurious frames.
					c.cancel()
					return
				}
				if layoutJournalWake != nil && note.Domains&syncbus.DomainLayoutJournal != 0 {
					select {
					case layoutJournalWake <- struct{}{}:
					default:
					}
				}
				if err := onNote(note); err != nil {
					if c.ctx.Err() == nil {
						slog.Warn("userevents: sync delta failed", "user_id", userID, "error", err)
						c.cancel()
					}
					return
				}
			}
		}
	})
}

func (c *userEventsConn) startLayoutPump(
	h *UserEventsHandler,
	user *auth.UserInfo,
	req userEventsRequest,
	wake <-chan struct{},
	onDone func(),
) {
	c.wg.Go(func() {
		if err := h.pumpLayoutJournal(c, user, req, wake); err != nil {
			c.cancel()
			closeForLayoutError(c.ws, err)
			return
		}
		if onDone != nil {
			onDone()
		}
	})
}

func (c *userEventsConn) waitPumps() {
	c.wg.Wait()
}

func (c *userEventsConn) writeFramed(evt *marshaledUserEvent) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return writeUserEvent(c.ctx, c.ws, evt)
}

func (c *userEventsConn) writeProto(evt *leapmuxv1.WatchUserEvent) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return writeProtoUserEvent(c.ctx, c.ws, evt)
}

func (c *userEventsConn) addCloseHook(fn func()) {
	if fn != nil {
		c.closeHooks = append(c.closeHooks, fn)
	}
}

func (c *userEventsConn) closeWith(code websocket.StatusCode, reason string) {
	_ = c.ws.Close(code, reason)
}

func (c *userEventsConn) close() {
	c.closeOnce.Do(func() {
		defer c.cleanupLease()
		defer c.cancelReads()
		for _, hook := range c.closeHooks {
			defer hook()
		}
		c.cancel()
		c.wg.Wait()
		_ = c.ws.Close(websocket.StatusNormalClosure, "")
	})
}

func (h *UserEventsHandler) serveLightweightWebSocket(w http.ResponseWriter, r *http.Request, user *auth.UserInfo, req userEventsRequest) {
	userID := user.ID.String()
	var syncCh <-chan syncbus.Notification
	releaseSync := func() {}
	if h.broadcaster != nil && (req.wantWorkers || req.wantLayoutJournal) {
		// Subscribe BEFORE accepting the WebSocket so a Publish firing right
		// after HTTP 101 cannot be missed.
		syncCh, releaseSync = h.broadcaster.Subscribe(r.Context(), user.ID, user.IsAdmin)
		defer releaseSync()
	}

	conn, ok := openUserEventsConn(w, r, h, userID, user)
	if !ok {
		return
	}
	defer conn.close()
	conn.addCloseHook(releaseSync)

	conn.startKeepalive(h, userID)

	var layoutJournalWake chan struct{}
	if req.wantLayoutJournal {
		layoutJournalWake = make(chan struct{}, 1)
		var onLayoutDone func()
		if !req.wantWorkers {
			// Cancel the syncCh forwarder once the layout journal reaches its
			// workspace End frame so conn.waitPumps unblocks and conn.close
			// sends StatusNormalClosure.
			onLayoutDone = conn.cancel
		}
		conn.startLayoutPump(h, user, req, layoutJournalWake, onLayoutDone)
	}

	if syncCh != nil {
		conn.startSyncLoop(user.ID, syncCh, layoutJournalWake, func(note syncbus.Notification) error {
			if !req.wantWorkers || note.Domains&syncbus.DomainWorkers == 0 {
				return nil
			}
			workersDelta, err := h.readWorkersDelta(conn.ctx, user)
			if err != nil {
				return err
			}
			rev := conn.clampRev(h.resolveWorkerOnlyRev(conn.ctx, user.ID, note.Rev))
			m := newMarshaledUserEvent(&leapmuxv1.WatchUserEvent{
				Event: &leapmuxv1.WatchUserEvent_Delta{
					Delta: &leapmuxv1.UserSyncDelta{
						Rev:     rev,
						Workers: workersDelta,
					},
				},
			})
			if m.WireSize() > contracts.MaxMessageSize {
				slog.Error("userevents: lightweight delta exceeds max message size",
					"user_id", user.ID, "wire_bytes", m.WireSize())
				return errors.New("live delta exceeds max message size")
			}
			return conn.writeFramed(m)
		})
	} else if !req.wantLayoutJournal {
		// No broadcaster configured and no layout journal requested: park until ctx closes.
		<-conn.ctx.Done()
	}

	conn.waitPumps()
}

func (h *UserEventsHandler) readUserSyncMetaFromTx(ctx context.Context, tx store.Store, userID userid.UserID, clientID string, lockHead bool) (uint64, map[string]uint64, error) {
	// Section lists and compact layouts must each represent one complete revision. Under READ COMMITTED
	// an ordinary transaction can observe a split between two layout reads.
	readRev := tx.UserSync().GetRev
	if lockHead {
		readRev = tx.UserSync().EnsureAndLockRev
	}
	rev, err := readRev(ctx, userID)
	if err != nil {
		return 0, nil, fmt.Errorf("read user sync rev: %w", err)
	}
	if clientID == "" {
		return rev, nil, nil
	}
	prefix := clientID + ":"
	acks, err := tx.UserSync().ListClientAcksByPrefix(ctx, userID, prefix, clientID+";")
	if err != nil {
		return 0, nil, fmt.Errorf("list user client acks: %w", err)
	}
	if len(acks) == 0 {
		return rev, nil, nil
	}
	acked := make(map[string]uint64, len(acks))
	for _, ack := range acks {
		lane := strings.TrimPrefix(ack.ClientID, prefix)
		if lane != "" {
			acked[lane] = ack.LastClientSeq
		}
	}
	return rev, acked, nil
}

// readWorkspacesDeltaFromTx returns the workspaces that a subscription receives: every
// active workspace, or the requested ones, active or archived. A client loads the other
// archived workspaces on demand (WorkspaceService.ListArchivedWorkspaces).
func readWorkspacesDeltaFromTx(ctx context.Context, tx store.Store, user *auth.UserInfo, requested map[string]bool) (*leapmuxv1.WorkspacesDelta, []store.Workspace, error) {
	params := store.ListAccessibleWorkspacesParams{UserID: user.ID}
	active, err := tx.Workspaces().ListActive(ctx, params)
	if err != nil {
		return nil, nil, fmt.Errorf("list workspaces: %w", err)
	}
	if len(requested) == 0 {
		return &leapmuxv1.WorkspacesDelta{Workspaces: workspacesToProto(active, false)}, active, nil
	}
	isActive := make(map[string]bool, len(active))
	for _, workspace := range active {
		isActive[workspace.ID] = true
	}
	all, err := tx.Workspaces().ListAccessible(ctx, params)
	if err != nil {
		return nil, nil, fmt.Errorf("list requested workspaces: %w", err)
	}
	delta := &leapmuxv1.WorkspacesDelta{}
	rows := make([]store.Workspace, 0, len(requested))
	for _, workspace := range all {
		if requested[workspace.ID] {
			rows = append(rows, workspace)
			delta.Workspaces = append(delta.Workspaces, workspaceToProto(&workspace, !isActive[workspace.ID]))
		}
	}
	return delta, rows, nil
}

func (h *UserEventsHandler) resolveWorkerOnlyRev(ctx context.Context, userID userid.UserID, noteRev uint64) uint64 {
	if noteRev != 0 {
		return noteRev
	}
	if dbRev, err := h.store.UserSync().GetRev(ctx, userID); err == nil {
		return dbRev
	}
	return 0
}

func readSectionsDeltaFromTx(ctx context.Context, tx store.Store, user *auth.UserInfo, requested map[string]bool, rev uint64) (*leapmuxv1.SectionsDelta, []store.WorkspaceSection, error) {
	userSections, err := tx.WorkspaceSections().ListByUserID(ctx, user.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("list sections: %w", err)
	}
	items, err := tx.WorkspaceSectionItems().ListByUser(ctx, user.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("list section items: %w", err)
	}
	protoSections := make([]*leapmuxv1.Section, len(userSections))
	for i, sec := range userSections {
		protoSections[i] = sectionToProto(sec)
	}
	protoItems := make([]*leapmuxv1.SectionItem, 0, len(items))
	for _, item := range items {
		if len(requested) > 0 && !requested[item.WorkspaceID] {
			continue
		}
		protoItems = append(protoItems, sectionItemToProto(item))
	}
	return &leapmuxv1.SectionsDelta{Rev: rev,
		Sections: protoSections,
		Items:    protoItems,
	}, userSections, nil
}

func readUserSettingsDeltaFromTx(ctx context.Context, tx store.Store, user *auth.UserInfo) (*leapmuxv1.UserSettingsDelta, error) {
	prefs, err := tx.Users().GetPrefs(ctx, user.ID.String())
	if err != nil {
		return nil, fmt.Errorf("read user prefs: %w", err)
	}
	states := usersettings.Default.States(prefs)
	descs := usersettings.Default.Descriptors()
	vals := make([]*leapmuxv1.SettingValue, 0, len(descs))
	for _, d := range descs {
		name := d.Name()
		state := states[name]
		vals = append(vals, userSettingValueToProto(name, state.Raw, state.Value, state.Customized))
	}
	return &leapmuxv1.UserSettingsDelta{
		Values: vals,
	}, nil
}

func (h *UserEventsHandler) readWorkersDelta(ctx context.Context, user *auth.UserInfo) (*leapmuxv1.WorkersDelta, error) {
	if h.snapshotWorkers != nil {
		workers, err := h.snapshotWorkers(ctx, user.ID)
		if err != nil {
			return nil, fmt.Errorf("snapshot workers: %w", err)
		}
		return &leapmuxv1.WorkersDelta{Workers: workers}, nil
	}
	var out []*leapmuxv1.Worker
	var cursor string
	for {
		page, err := h.store.Workers().ListByUserID(ctx, store.ListWorkersByUserIDParams{
			RegisteredBy: user.ID,
			Limit:        contracts.MaxPageLimit, Cursor: cursor,
		})
		if err != nil {
			return nil, fmt.Errorf("list workers: %w", err)
		}
		for i := range page.Rows {
			b := &page.Rows[i]
			out = append(out, &leapmuxv1.Worker{
				Id:             b.ID,
				Online:         false,
				CreatedAt:      timestamppb.New(b.CreatedAt),
				LastSeenAt:     optTimestamp(b.LastSeenAt),
				RegisteredBy:   b.RegisteredBy,
				AutoRegistered: b.AutoRegistered,
			})
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return &leapmuxv1.WorkersDelta{Workers: out}, nil
}

func (h *UserEventsHandler) buildSyncBootstrap(ctx context.Context, user *auth.UserInfo, presenceID string, req userEventsRequest) (*leapmuxv1.WatchUserEvent, error) {
	var bootstrap *leapmuxv1.UserSyncBootstrap
	for attempt := range 2 {
		var sectionsNeedingBackfill []store.WorkspaceSection
		err := h.store.RunInTransaction(ctx, func(tx store.Store) error {
			sectionsNeedingBackfill = nil
			rev, acked, err := h.readUserSyncMetaFromTx(ctx, tx, user.ID, req.clientID, req.layoutSync != "" || user.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_READ))
			if err != nil {
				return err
			}
			b := &leapmuxv1.UserSyncBootstrap{
				UserId:             user.ID.String(),
				SubscriberClientId: presenceID,
				Rev:                rev,
				AckedClientSeqs:    acked,
			}
			if h.layoutEngine != nil && h.layoutEngine.Presence() != nil && user.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_READ) {
				b.ActiveClientId = h.layoutEngine.Presence().Active(user.ID)
			}
			if user.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_READ) {
				wsDelta, allowedWorkspaces, err := readWorkspacesDeltaFromTx(ctx, tx, user, req.requested)
				if err != nil {
					return err
				}
				b.Workspaces = wsDelta

				secDelta, userSections, err := readSectionsDeltaFromTx(ctx, tx, user, req.requested, rev)
				if err != nil {
					return err
				}
				if attempt == 0 && sections.NeedsDefaults(userSections) {
					sectionsNeedingBackfill = userSections
					return nil
				}
				b.Sections = secDelta

				layoutSnap, err := layout.BuildSnapshotWithPreloaded(ctx, tx, user.ID, rev, allowedWorkspaces)
				if err != nil {
					return err
				}
				b.Layout = layoutSnap
			}
			if user.Scopes.Allows(leapmuxv1.Scope_SCOPE_ACCOUNT_READ) {
				settingsDelta, err := readUserSettingsDeltaFromTx(ctx, tx, user)
				if err != nil {
					return err
				}
				b.UserSettings = settingsDelta
			}
			bootstrap = b
			return nil
		})
		if err != nil {
			return nil, err
		}
		if sectionsNeedingBackfill == nil {
			break
		}
		// Backfill missing or drifted default sections outside RunInTransaction
		// so a concurrent duplicate insert (store.ErrConflict) never aborts a
		// PostgreSQL transaction (SQLSTATE 25P02), then re-read once.
		if _, err := sections.EnsureDefaults(ctx, h.store, user.ID, sectionsNeedingBackfill); err != nil {
			return nil, fmt.Errorf("ensure default sections: %w", err)
		}
	}
	if req.wantWorkers && user.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKER_READ) {
		workersDelta, err := h.readWorkersDelta(ctx, user)
		if err != nil {
			return nil, err
		}
		bootstrap.Workers = workersDelta
	}
	return &leapmuxv1.WatchUserEvent{
		Event: &leapmuxv1.WatchUserEvent_Bootstrap{
			Bootstrap: bootstrap,
		},
	}, nil
}

func (h *UserEventsHandler) enqueueUserEvent(
	conn *userEventsConn,
	user *auth.UserInfo,
	queue *subscriberQueue,
	evt *leapmuxv1.WatchUserEvent,
) error {
	m := newMarshaledUserEvent(evt)
	if m.WireSize() > contracts.MaxMessageSize {
		slog.Error("userevents: live delta exceeds max message size",
			"user_id", user.ID, "wire_bytes", m.WireSize())
		conn.cancel()
		return errors.New("live delta exceeds max message size")
	}
	err := queue.Send(conn.ctx, m)
	if refusal, ok := errors.AsType[queueRefusal](err); ok {
		slog.Warn("userevents: subscriber buffer full, dropping connection",
			"user_id", user.ID, "limit", refusal.bound.Label())
		conn.cancel()
		return err
	}
	return err
}

func (h *UserEventsHandler) handleSyncNotification(
	conn *userEventsConn,
	user *auth.UserInfo,
	req userEventsRequest,
	note syncbus.Notification,
	queue *subscriberQueue,
) error {
	ctx := conn.ctx
	dirtyState := note.Domains & (syncbus.DomainWorkspaces | syncbus.DomainSections | syncbus.DomainLayout | syncbus.DomainUserSettings | syncbus.DomainWorkers)
	if dirtyState != 0 {
		var delta leapmuxv1.UserSyncDelta
		populated := false
		wantWSRead := user.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_READ)
		wantAccountRead := user.Scopes.Allows(leapmuxv1.Scope_SCOPE_ACCOUNT_READ)
		wantWorkers := dirtyState&syncbus.DomainWorkers != 0 && req.wantWorkers && user.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKER_READ)
		var wantSQLDomains syncbus.DomainMask
		if wantWSRead {
			wantSQLDomains |= dirtyState & (syncbus.DomainWorkspaces | syncbus.DomainSections | syncbus.DomainLayout)
		}
		// Each delta with workspaces or with the layout also holds the sections. A client
		// needs the items to tell an archived workspace, which leaves the snapshot, from a
		// deleted one. The domains of the notification alone do not decide it, because
		// the read below can see an archive whose own notification arrives later.
		if wantSQLDomains&(syncbus.DomainWorkspaces|syncbus.DomainLayout) != 0 {
			wantSQLDomains |= syncbus.DomainSections
		}
		if wantAccountRead {
			wantSQLDomains |= dirtyState & syncbus.DomainUserSettings
		}

		if wantSQLDomains != 0 {
			for attempt := range 2 {
				var sectionsNeedingBackfill []store.WorkspaceSection
				err := h.store.RunInTransaction(ctx, func(tx store.Store) error {
					sectionsNeedingBackfill = nil
					rev, acked, err := h.readUserSyncMetaFromTx(ctx, tx, user.ID, req.clientID, wantSQLDomains&syncbus.DomainSections != 0 || req.layoutSync != "" && wantSQLDomains&syncbus.DomainLayout != 0)
					if err != nil {
						return err
					}
					deltaRev := max(rev, note.Rev, conn.lastSentRev)
					delta = leapmuxv1.UserSyncDelta{
						Rev:             deltaRev,
						AckedClientSeqs: acked,
					}
					populated = false

					var allowedWorkspaces []store.Workspace
					if wantSQLDomains&(syncbus.DomainWorkspaces|syncbus.DomainLayout) != 0 {
						wsDelta, rows, err := readWorkspacesDeltaFromTx(ctx, tx, user, req.requested)
						if err != nil {
							return err
						}
						allowedWorkspaces = rows
						if wantSQLDomains&syncbus.DomainWorkspaces != 0 {
							delta.Workspaces = wsDelta
							populated = true
						}
					}
					if wantSQLDomains&syncbus.DomainSections != 0 {
						secDelta, userSections, err := readSectionsDeltaFromTx(ctx, tx, user, req.requested, rev)
						if err != nil {
							return err
						}
						if attempt == 0 && sections.NeedsDefaults(userSections) {
							sectionsNeedingBackfill = userSections
							return nil
						}
						delta.Sections = secDelta
						populated = true
					}
					if wantSQLDomains&syncbus.DomainLayout != 0 {
						layoutRev := deltaRev
						if req.layoutSync != "" {
							layoutRev = rev
						}
						layoutSnap, err := layout.BuildSnapshotWithPreloaded(ctx, tx, user.ID, layoutRev, allowedWorkspaces)
						if err != nil {
							return err
						}
						if conn.baseline != nil {
							delta.TabReplacements, err = replacedLayoutTabs(ctx, tx.Layout(), user.ID, conn.baseline.snapshot, layoutSnap)
							if err != nil {
								return err
							}
						}
						delta.Layout = layoutSnap
						populated = true
					}
					if wantSQLDomains&syncbus.DomainUserSettings != 0 {
						settingsDelta, err := readUserSettingsDeltaFromTx(ctx, tx, user)
						if err != nil {
							return err
						}
						delta.UserSettings = settingsDelta
						populated = true
					}
					return nil
				})
				if err != nil {
					return err
				}
				if sectionsNeedingBackfill == nil {
					break
				}
				if _, err := sections.EnsureDefaults(ctx, h.store, user.ID, sectionsNeedingBackfill); err != nil {
					return fmt.Errorf("ensure default sections: %w", err)
				}
			}
		} else if wantWorkers {
			delta.Rev = h.resolveWorkerOnlyRev(ctx, user.ID, note.Rev)
		}

		if wantWorkers {
			workersDelta, err := h.readWorkersDelta(ctx, user)
			if err != nil {
				return err
			}
			delta.Workers = workersDelta
			populated = true
		}

		if populated {
			var baseline *layoutBaseline
			if req.layoutSync != "" && delta.Layout != nil {
				var err error
				delta.LayoutSync, baseline, err = encodeLayoutSync(conn.baseline, delta.Layout)
				if err != nil {
					return err
				}
				delta.Layout = nil
			}
			delta.Rev = conn.clampRev(delta.Rev)
			if err := h.enqueueUserEvent(conn, user, queue, &leapmuxv1.WatchUserEvent{
				Event: &leapmuxv1.WatchUserEvent_Delta{
					Delta: &delta,
				},
			}); err != nil {
				return err
			}
			if baseline != nil {
				conn.baseline = baseline
				h.checkpoints.remember(req.scope(user), baseline)
			}
		}
	}

	if note.Presence != nil && user.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_READ) {
		if err := h.enqueueUserEvent(conn, user, queue, &leapmuxv1.WatchUserEvent{
			Event: &leapmuxv1.WatchUserEvent_Presence{
				Presence: &leapmuxv1.PresenceUpdate{
					ActiveClientId: note.Presence.ActiveClientID,
					UpdatedAt:      timestamppb.New(time.UnixMilli(note.Presence.UpdatedAtUnixMilli)),
				},
			},
		}); err != nil {
			return err
		}
	}

	if note.AccountDomains != 0 {
		type domainCheck struct {
			bit     syncbus.AccountDomainMask
			domain  leapmuxv1.AccountStateDomain
			allowed bool
		}
		checks := []domainCheck{
			{
				bit:     syncbus.AccountDomainProfile,
				domain:  leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_PROFILE,
				allowed: user.Scopes.Allows(leapmuxv1.Scope_SCOPE_ACCOUNT_READ),
			},
			{
				bit:     syncbus.AccountDomainCredentials,
				domain:  leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_CREDENTIALS,
				allowed: user.Scopes.Allows(leapmuxv1.Scope_SCOPE_ACCOUNT_READ),
			},
			{
				bit:     syncbus.AccountDomainApps,
				domain:  leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_APPS,
				allowed: user.Scopes.Allows(leapmuxv1.Scope_SCOPE_ACCOUNT_READ) || user.Scopes.Allows(leapmuxv1.Scope_SCOPE_ADMIN_APPS),
			},
			{
				bit:    syncbus.AccountDomainDevtoolsInvitationDismissed,
				domain: leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_DEVTOOLS_INVITATION_DISMISSED,
				allowed: user.Scopes.Allows(leapmuxv1.Scope_SCOPE_ACCOUNT_READ) &&
					(note.DevtoolsInvitationSender == "" || note.DevtoolsInvitationSender != req.clientID),
			},
			{
				bit:     syncbus.AccountDomainAdminSettings,
				domain:  leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_ADMIN_SETTINGS,
				allowed: user.IsAdmin && user.Scopes.Allows(leapmuxv1.Scope_SCOPE_ADMIN_READ),
			},
		}
		for _, chk := range checks {
			if note.AccountDomains&chk.bit == 0 || !chk.allowed {
				continue
			}
			if err := h.enqueueUserEvent(conn, user, queue, &leapmuxv1.WatchUserEvent{
				Event: &leapmuxv1.WatchUserEvent_AccountStateChanged{
					AccountStateChanged: &leapmuxv1.AccountStateChanged{
						Domain: chk.domain,
					},
				},
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *UserEventsHandler) pumpLayoutJournal(
	conn *userEventsConn,
	user *auth.UserInfo,
	req userEventsRequest,
	wake <-chan struct{},
) error {
	layoutCursor := req.layoutAfterCursor

	var recheckC <-chan time.Time
	if h.broadcaster == nil || wake == nil {
		recheckTicker := time.NewTicker(layoutEventRecheck)
		defer recheckTicker.Stop()
		recheckC = recheckTicker.C
	}

	waitForWake := func() bool {
		select {
		case <-conn.ctx.Done():
			return false
		case <-wake:
			return true
		case <-recheckC:
			return true
		}
	}

	for {
		if conn.ctx.Err() != nil {
			return nil
		}
		if len(layoutCursor) == 0 {
			initial, err := readInitialLayoutCursor(conn.ctx, h.store, user, req.layoutWorkspaceID)
			if err != nil {
				if conn.ctx.Err() != nil {
					return nil
				}
				return err
			}
			if err := conn.writeProto(layoutEventsWatchEvent(initial)); err != nil {
				slog.Debug("userevents: write initial layout cursor failed", "user_id", user.ID, "error", err)
				conn.cancel()
				return nil
			}
			layoutCursor = initial.GetCursor()
			if !waitForWake() {
				return nil
			}
			continue
		}

		after, ok := layoutCursorPosition(layoutCursor)
		if !ok {
			return invalidLayoutCursor()
		}
		res, err := readLayoutEventPage(conn.ctx, h.store.LayoutEvents(), user.ID, req.layoutWorkspaceID, layoutCursor, after)
		if err != nil {
			if conn.ctx.Err() != nil {
				return nil
			}
			return err
		}
		page := res.response
		if page.GetEnd() != nil {
			if err := conn.writeProto(layoutEventsWatchEvent(page)); err != nil {
				slog.Debug("userevents: write layout end failed", "user_id", user.ID, "error", err)
				conn.cancel()
			}
			return nil
		}
		gap := page.GetGap() != nil
		progress := gap || page.GetScannedSequence() > after
		if progress {
			if err := conn.writeProto(layoutEventsWatchEvent(page)); err != nil {
				slog.Debug("userevents: write layout events failed", "user_id", user.ID, "error", err)
				conn.cancel()
				return nil
			}
			if gap {
				layoutCursor = page.GetGap().GetCursor()
			} else {
				layoutCursor = page.GetScannedCursor()
			}
			if !res.caughtUp(req.layoutWorkspaceID) {
				continue
			}
		}
		if !waitForWake() {
			return nil
		}
	}
}

func layoutEventsWatchEvent(page *leapmuxv1.ReadLayoutEventsResponse) *leapmuxv1.WatchUserEvent {
	return &leapmuxv1.WatchUserEvent{
		Event: &leapmuxv1.WatchUserEvent_LayoutEvents{
			LayoutEvents: page,
		},
	}
}

func closeForLayoutError(wsConn *websocket.Conn, err error) {
	code := connect.CodeOf(err)
	switch code {
	case connect.CodeNotFound, connect.CodeFailedPrecondition, connect.CodeInvalidArgument, connect.CodePermissionDenied:
		reason := err.Error()
		if ce, ok := errors.AsType[*connect.Error](err); ok {
			reason = ce.Message()
		}
		_ = wsConn.Close(websocket.StatusPolicyViolation, channelwire.FormatUserEventsPolicyCloseReason(code.String(), reason))
	default:
		_ = wsConn.Close(websocket.StatusTryAgainLater, "temporarily unavailable, retry")
	}
}

func writeProtoUserEvent(ctx context.Context, ws *websocket.Conn, evt *leapmuxv1.WatchUserEvent) error {
	writeCtx, cancel := context.WithTimeout(ctx, relayWriteTimeout)
	defer cancel()
	return channelwire.WriteProtoFrame(writeCtx, ws, evt)
}

func writeUserEvent(ctx context.Context, ws *websocket.Conn, evt *marshaledUserEvent) error {
	data, err := evt.Bytes()
	if err != nil {
		return fmt.Errorf("marshal userevent: %w", err)
	}
	writeCtx, cancel := context.WithTimeout(ctx, relayWriteTimeout)
	defer cancel()
	return channelwire.WriteFramedBytes(writeCtx, ws, data)
}
