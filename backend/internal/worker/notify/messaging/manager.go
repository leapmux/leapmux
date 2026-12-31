package messaging

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

type Hub interface {
	RenewMessagingListener(context.Context, *v1.RenewMessagingListenerRequest) (*v1.RenewMessagingListenerResponse, error)
	ReleaseMessagingListener(context.Context, *v1.ReleaseMessagingListenerRequest) error
	GetMessagingListener(context.Context, string) (*v1.GetMessagingListenerResponse, error)
}

type ChannelVersion struct {
	Config   *v1.MessagingChannelConfig
	Revision uint64
	ChangeID string
}

type Resolver func(context.Context, string, *v1.ResolveMessagingActionRequest) (*v1.ResolveMessagingActionResponse, error)

type Options struct {
	Hub          Hub
	Clock        quartz.Clock
	Queries      *db.Queries
	Dispatcher   *notify.Dispatcher
	WorkerID     string
	WorkerName   func() string
	HubURL       func(context.Context) string
	Owner        func() userid.UserID
	ReadChannels func(context.Context) (userid.UserID, []ChannelVersion, error)
	Resolve      Resolver
	Changed      func(userid.UserID)
}

type botIdentityKey struct {
	kind      v1.MessagingChannelKind
	tokenHash [32]byte
}

type Manager struct {
	options      Options
	transport    transport
	mu           sync.Mutex
	assignment   *v1.MessagingListenerAssignment
	status       map[string]ListenerStatus
	identities   map[botIdentityKey]string
	activeLeases int
	wake         chan struct{}
	done         chan struct{}
}

type ListenerStatus struct {
	State       v1.MessagingChannelStatus
	Error       string
	ConnectedAt time.Time
}

type managedChannel struct {
	version    ChannelVersion
	owner      userid.UserID
	adapter    adapter
	unregister func()
	stop       func()
	done       <-chan struct{}
	assignment *v1.MessagingListenerAssignment
}

func New(options Options) *Manager {
	return &Manager{
		options: options, transport: newTransport(), status: make(map[string]ListenerStatus),
		identities: make(map[botIdentityKey]string), wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
}

// HasActiveListener reports whether this Worker currently holds at least one
// active Hub messaging listener lease.
func (m *Manager) HasActiveListener() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeLeases > 0
}

func (m *Manager) Done() <-chan struct{} { return m.done }

func (m *Manager) Wake() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) Assignment(value *v1.MessagingListenerAssignment) {
	m.mu.Lock()
	m.assignment = proto.CloneOf(value)
	m.mu.Unlock()
	m.Wake()
}

func (m *Manager) assignmentSnapshot() *v1.MessagingListenerAssignment {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.assignment
}

func (m *Manager) Status(channelID string) ListenerStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status[channelID]
}

// ActiveListener returns the Hub-verified active listener Worker ID (if any) and this Worker's local listener status.
func (m *Manager) ActiveListener(ctx context.Context, channelID string, revision uint64) (string, ListenerStatus) {
	status := m.Status(channelID)
	if m.options.Hub != nil {
		lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		reply, err := m.options.Hub.GetMessagingListener(lookupCtx, channelID)
		cancel()
		if err == nil && reply.GetWorkerId() != "" && (revision == 0 || reply.GetConfigRevision() == revision) {
			if status.State == v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_UNSPECIFIED {
				if reply.GetWorkerId() == m.options.WorkerID {
					status.State = v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_CONNECTED
				} else {
					status.State = v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_STANDBY
				}
			}
			return reply.GetWorkerId(), status
		}
	}
	if status.State == v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_CONNECTED {
		return m.options.WorkerID, status
	}
	if status.State == v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_UNSPECIFIED {
		status.State = v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_STANDBY
	}
	return "", status
}

// Test sends a single outbound test notification through the channel's REST adapter.
func (m *Manager) Test(ctx context.Context, config *v1.MessagingChannelConfig) error {
	driver := m.adapter(config)
	if driver == nil {
		return errors.New("unsupported messaging channel platform")
	}
	out := outputChannel{
		config:     config,
		driver:     driver,
		workerName: m.options.WorkerName,
		hubURL:     m.options.HubURL,
	}
	name := strings.TrimSpace(config.GetDisplayName())
	body := "This messaging channel is connected to LeapMux."
	if name != "" {
		body = "Messaging channel " + name + " is connected to LeapMux."
	}
	_, err := out.Send(ctx, notify.Event{
		Kind:  notify.Command,
		Title: "LeapMux test notification",
		Body:  body,
	}, nil)
	return err
}

func (m *Manager) setStatus(owner userid.UserID, channelID string, status ListenerStatus) {
	m.mu.Lock()
	previous := m.status[channelID]
	m.status[channelID] = status
	m.mu.Unlock()
	if previous != status && m.options.Changed != nil {
		m.options.Changed(owner)
	}
}

func (m *Manager) adapter(config *v1.MessagingChannelConfig) adapter {
	switch config.GetKind() {
	case v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_SLACK:
		return slackAdapter{transport: m.transport, config: config}
	case v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_DISCORD:
		return &discordAdapter{transport: m.transport, config: config}
	case v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM:
		return telegramAdapter{transport: m.transport, config: config}
	default:
		return nil
	}
}

func (m *Manager) Run(ctx context.Context) {
	defer close(m.done)
	channels := make(map[string]*managedChannel)
	defer func() {
		for _, item := range channels {
			item.cancelListener()
		}
		for _, item := range channels {
			item.close()
		}
	}()
	for ctx.Err() == nil {
		retry := m.reconcile(ctx, channels)
		if retry && m.options.Clock != nil {
			timer := m.options.Clock.NewTimer(renewEvery, "messaging", "reconcile-retry")
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-m.wake:
				timer.Stop()
			case <-timer.C:
				timer.Stop()
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-m.wake:
		}
	}
}

func (m *Manager) reconcile(ctx context.Context, current map[string]*managedChannel) bool {
	owner, versions, err := m.options.ReadChannels(ctx)
	if err != nil {
		return true
	}
	assignment := m.assignmentSnapshot()
	desired := make(map[string]ChannelVersion, len(versions))
	for _, version := range versions {
		if version.Config.GetEnabled() {
			desired[version.Config.GetId()] = version
		}
	}
	for id, item := range current {
		next, present := desired[id]
		if !present || !item.owner.MatchesUser(owner) || item.version.ChangeID != next.ChangeID || item.version.Revision != next.Revision {
			item.cancelListener()
			item.close()
			delete(current, id)
			m.mu.Lock()
			delete(m.status, id)
			m.mu.Unlock()
		} else if item.done != nil && (!m.isCandidate(next.Config, assignment) || item.assignment.GetConnectionId() != assignment.GetConnectionId()) {
			item.cancelListener()
			item.joinListener()
			item.assignment = nil
		} else if item.done != nil {
			item.assignment = assignment
		}
	}
	for id, version := range desired {
		item := current[id]
		if item == nil {
			driver := m.adapter(version.Config)
			if driver == nil {
				continue
			}
			item = &managedChannel{owner: owner, version: version, adapter: driver}
			item.unregister = m.options.Dispatcher.Register(outputChannel{config: version.Config, driver: driver,
				workerName: m.options.WorkerName, hubURL: m.options.HubURL})
			current[id] = item
		}
		if item.done == nil && m.isCandidate(version.Config, assignment) {
			listenerCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			item.stop, item.done, item.assignment = cancel, done, assignment
			go func() {
				defer close(done)
				m.serveListener(listenerCtx, item, assignment)
			}()
		}
	}
	return false
}

func (m *Manager) isCandidate(config *v1.MessagingChannelConfig, assignment *v1.MessagingListenerAssignment) bool {
	if assignment.GetConnectionId() == "" {
		return false
	}
	candidate := assignment.GetActiveWorkerId()
	if preferred := config.GetPreferredWorkerId(); preferred != "" && slices.Contains(assignment.GetOnlineWorkerIds(), preferred) {
		candidate = preferred
	}
	return candidate == m.options.WorkerID
}

func (item *managedChannel) cancelListener() {
	if item.stop != nil {
		item.stop()
	}
}

func (item *managedChannel) joinListener() {
	if item.done != nil {
		<-item.done
	}
	item.stop, item.done = nil, nil
}

func (item *managedChannel) close() {
	item.cancelListener()
	item.joinListener()
	item.unregister()
}

func (m *Manager) cachedBotIdentity(ctx context.Context, cfg *v1.MessagingChannelConfig, driver adapter) (string, error) {
	key := botIdentityKey{kind: cfg.GetKind(), tokenHash: sha256.Sum256([]byte(cfg.GetBotToken()))}
	m.mu.Lock()
	cached, ok := m.identities[key]
	m.mu.Unlock()
	if ok {
		return cached, nil
	}
	bot, err := driver.identity(ctx)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	m.identities[key] = bot
	m.mu.Unlock()
	return bot, nil
}

func (m *Manager) uniqueBot(ctx context.Context, item *managedChannel) error {
	bot, err := m.cachedBotIdentity(ctx, item.version.Config, item.adapter)
	if err != nil {
		return err
	}
	_, channels, err := m.options.ReadChannels(ctx)
	if err != nil {
		return err
	}
	for _, version := range channels {
		c := version.Config
		if c.GetId() == item.version.Config.GetId() || !c.GetEnabled() || c.GetKind() != item.version.Config.GetKind() {
			continue
		}
		if c.GetBotToken() == item.version.Config.GetBotToken() {
			return errors.New("another channel uses the same bot")
		}
		driver := m.adapter(c)
		if driver == nil {
			continue
		}
		other, err := m.cachedBotIdentity(ctx, c, driver)
		if err == nil && other == bot {
			return errors.New("another channel uses the same bot")
		}
	}
	return nil
}

const (
	renewEvery       = 5 * time.Second
	localLeaseWindow = 15 * time.Second
)

func (m *Manager) serveListener(ctx context.Context, item *managedChannel, assignment *v1.MessagingListenerAssignment) {
	config := item.version.Config
	channelID := config.GetId()
	defer m.setStatus(item.owner, channelID, ListenerStatus{State: v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_STANDBY})
	for ctx.Err() == nil {
		m.setStatus(item.owner, channelID, ListenerStatus{State: v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_CONNECTING})
		connectCtx, cancelConnect := context.WithTimeout(ctx, renewEvery)
		err := m.uniqueBot(connectCtx, item)
		cancelConnect()
		if err == nil {
			err = m.withListenerLease(ctx, item, assignment)
		}
		if err != nil && ctx.Err() == nil {
			m.setStatus(item.owner, channelID, ListenerStatus{State: v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_ERROR, Error: err.Error()})
		}
		timer := m.options.Clock.NewTimer(renewEvery, "messaging", "retry")
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (m *Manager) withListenerLease(ctx context.Context, item *managedChannel, assignment *v1.MessagingListenerAssignment) error {
	config := item.version.Config
	channelID := config.GetId()
	connID := assignment.GetConnectionId()
	req := &v1.RenewMessagingListenerRequest{ChannelId: config.GetId(), ConfigRevision: item.version.Revision,
		MembershipGeneration: assignment.GetGeneration(), ConnectionId: connID}
	renew := func() (time.Time, error) {
		if current := m.assignmentSnapshot(); current != nil && current.GetConnectionId() == connID && current.GetGeneration() != 0 {
			req.MembershipGeneration = current.GetGeneration()
		}
		deadline := m.options.Clock.Now().Add(localLeaseWindow)
		renewCtx, cancel := context.WithTimeout(ctx, renewEvery)
		defer cancel()
		reply, err := m.options.Hub.RenewMessagingListener(renewCtx, req)
		if err != nil {
			return deadline, errors.New("the Hub could not grant the listener lease")
		}
		leaseID := reply.GetLeaseId()
		if leaseID == "" || req.LeaseId != "" && req.LeaseId != leaseID {
			return deadline, errors.New("the Hub returned a different listener lease")
		}
		req.LeaseId = leaseID
		if !m.options.Clock.Now().Before(deadline) {
			return deadline, errors.New("the listener lease expired during renewal")
		}
		return deadline, nil
	}
	expiry, err := renew()
	if req.LeaseId != "" {
		m.mu.Lock()
		m.activeLeases++
		m.mu.Unlock()
		defer func() {
			m.mu.Lock()
			m.activeLeases--
			m.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), renewEvery)
			defer cancel()
			_ = m.options.Hub.ReleaseMessagingListener(ctx, &v1.ReleaseMessagingListenerRequest{
				ChannelId: req.ChannelId, ConnectionId: req.ConnectionId, LeaseId: req.LeaseId,
			})
		}()
	}
	if err != nil {
		return err
	}
	leaseID := req.LeaseId
	listenerCtx, cancel := context.WithCancel(ctx)
	var cutoff sync.Mutex
	check := func(checkCtx context.Context) error {
		live := func() bool {
			cutoff.Lock()
			defer cutoff.Unlock()
			current := m.assignmentSnapshot()
			return m.options.Clock.Now().Before(expiry) && listenerCtx.Err() == nil &&
				current != nil && current.GetConnectionId() == connID && m.isCandidate(config, current)
		}
		if !live() {
			return errors.New("the messaging listener lost authority")
		}
		reply, err := m.options.Hub.GetMessagingListener(checkCtx, config.GetId())
		if err != nil || reply.GetWorkerId() != m.options.WorkerID || reply.GetConfigRevision() != item.version.Revision || reply.GetLeaseId() != leaseID || !live() {
			return errors.New("the messaging listener lost authority")
		}
		return nil
	}
	handler := listener{
		connected: func() {
			m.setStatus(item.owner, channelID, ListenerStatus{State: v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_CONNECTED, ConnectedAt: m.options.Clock.Now()})
		},
		check: check,
		resolve: func(ctx context.Context, callback Callback) Disposition {
			current := m.assignmentSnapshot()
			if current == nil {
				current = assignment
			}
			return m.resolve(ctx, item, current, leaseID, callback)
		},
	}
	done := make(chan error, 1)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		if err := check(listenerCtx); err != nil {
			done <- err
			return
		}
		done <- item.adapter.listen(listenerCtx, handler)
	}()
	defer func() {
		cancel()
		<-stopped
	}()
	for {
		timer := m.options.Clock.NewTimer(renewEvery, "messaging", "renew")
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case err := <-done:
			timer.Stop()
			return err
		case <-timer.C:
			timer.Stop()
		}
		next, err := renew()
		if err != nil {
			return err
		}
		cutoff.Lock()
		expiry = next
		cutoff.Unlock()
	}
}

func (m *Manager) resolve(ctx context.Context, item *managedChannel, assignment *v1.MessagingListenerAssignment, leaseID string, callback Callback) Disposition {
	config := item.version.Config
	if !slices.Contains(config.GetAllowedUserIds(), callback.UserID) || config.GetTargetChannelId() != callback.DestinationID {
		return Disposition{Message: "This user or destination cannot answer in this channel.", Final: true}
	}
	tag, _, ok := strings.Cut(strings.TrimPrefix(callback.Token, "act_"), "_")
	if !ok || len(tag) != 8 || !strings.HasPrefix(callback.Token, "act_") {
		return Disposition{Message: "This action is invalid.", Final: true}
	}
	var workerID string
	for _, worker := range assignment.GetOnlineWorkerIds() {
		if notify.WorkerTag(worker) == tag {
			if workerID != "" {
				return Disposition{Message: "Open LeapMux to answer this request.", Final: true}
			}
			workerID = worker
		}
	}
	if workerID == "" {
		return Disposition{Message: "The Worker that owns this request is offline.", Final: true}
	}
	if m.options.Resolve == nil {
		return Disposition{Message: "The Worker cannot resolve this action.", Final: true}
	}
	reply, err := m.options.Resolve(ctx, workerID, &v1.ResolveMessagingActionRequest{
		Token: callback.Token, ChannelId: config.GetId(), ExternalUserId: callback.UserID, ExternalDestinationId: callback.DestinationID,
		ConfigRevision: item.version.Revision, LeaseId: leaseID,
	})
	if err != nil {
		if IsRefusal(err) {
			return Disposition{Message: "LeapMux refused this action. Open the request to review it.", Final: true}
		}
		return Disposition{Message: "Waiting for confirmation in LeapMux."}
	}
	state := reply.GetState()
	message := strings.TrimSpace(reply.GetResolvedSummary())
	if message == "" {
		if reply.GetAnsweredBefore() && (state == v1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED || state == v1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED) {
			message = "This request was already answered."
		} else {
			message = DispositionText(state)
		}
	}
	return Disposition{State: state, Message: message, Final: state >= v1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN}
}

type outputChannel struct {
	config     *v1.MessagingChannelConfig
	driver     adapter
	workerName func() string
	hubURL     func(context.Context) string
}

func (c outputChannel) ID() string          { return c.config.GetId() }
func (c outputChannel) AllowsActions() bool { return len(c.config.GetAllowedUserIds()) != 0 }
func (c outputChannel) Accepts(event notify.Event) bool {
	routing := c.config.GetRouting()
	switch event.Kind {
	case notify.Prompt, notify.Settlement:
		return routing.GetAgentPrompts()
	case notify.TurnError:
		return routing.GetTurnErrors()
	case notify.AutomationFailure:
		return routing.GetAutomationFailures()
	case notify.Command:
		return routing.GetNotifyCommands()
	default:
		return false
	}
}

func (c outputChannel) Send(ctx context.Context, event notify.Event, buttons []notify.ActionButton) (notify.Card, error) {
	if c.workerName != nil {
		if name := c.workerName(); name != "" {
			event.Title += " · " + name
		}
	}
	if c.hubURL != nil {
		base, err := url.Parse(c.hubURL(ctx))
		if err == nil && (base.Scheme == "https" || base.Scheme == "http") && base.Host != "" {
			relative, err := url.Parse(event.URL)
			if err == nil && !relative.IsAbs() && relative.Host == "" {
				event.URL = base.ResolveReference(relative).String()
			}
		}
	}
	return c.driver.send(ctx, event, buttons)
}

func (c outputChannel) Settle(ctx context.Context, card notify.Card, state v1.ControlResponseState) error {
	return c.driver.settle(ctx, card, state)
}

type Refusal struct{}

func (Refusal) Error() string { return "the messaging action was refused before admission" }

func IsRefusal(err error) bool {
	var refusal Refusal
	return errors.As(err, &refusal)
}
