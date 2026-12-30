package notify

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/quartz"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/controlprompt"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	dispatchDepth   = 32
	deliveryTimeout = 10 * time.Second
	actionTTL       = 24 * time.Hour
)

type channelSender struct {
	channel Channel
	cancel  context.CancelFunc
	events  chan Event
}

// Dispatcher sends each channel's notifications in order. Enqueueing only
// takes its local queue lock. Network and storage operations run on the channel goroutines.
type Dispatcher struct {
	ctx       context.Context
	cancel    context.CancelFunc
	db        *sql.DB
	queries   *db.Queries
	clock     quartz.Clock
	workerTag string
	owner     func() userid.UserID
	mu        sync.Mutex
	senders   map[string]*channelSender
	pending   map[Claim]v1.ControlResponseState
	wg        sync.WaitGroup
}

func NewDispatcher(ctx context.Context, database *sql.DB, clock quartz.Clock, workerID string, owner func() userid.UserID) *Dispatcher {
	ctx, cancel := context.WithCancel(ctx)
	return &Dispatcher{
		ctx: ctx, cancel: cancel, db: database, queries: db.New(database), clock: clock, workerTag: WorkerTag(workerID),
		owner: owner, senders: make(map[string]*channelSender), pending: make(map[Claim]v1.ControlResponseState),
	}
}

func WorkerTag(workerID string) string {
	digest := sha256.Sum256([]byte(workerID))
	return hex.EncodeToString(digest[:4])
}

// Register replaces the sender for a channel and returns its removal function.
func (d *Dispatcher) Register(channel Channel) func() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ctx.Err() != nil {
		return func() {}
	}
	id := channel.ID()
	if old := d.senders[id]; old != nil {
		old.cancel()
	}
	ctx, cancel := context.WithCancel(d.ctx)
	sender := &channelSender{channel: channel, cancel: cancel, events: make(chan Event, dispatchDepth)}
	d.senders[id] = sender
	d.wg.Go(func() { d.run(ctx, sender) })
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.senders[id] == sender {
			delete(d.senders, id)
			cancel()
		}
	}
}

func (d *Dispatcher) Close() {
	d.mu.Lock()
	d.cancel()
	d.mu.Unlock()
	d.wg.Wait()
}

func (d *Dispatcher) Publish(event Event) {
	if d == nil || event.Owner.IsZero() {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.publishLocked(event)
}

func (d *Dispatcher) publishLocked(event Event) {
	for _, sender := range d.senders {
		select {
		case sender.events <- event:
		default:
		}
	}
}

// ObservePrompts publishes each ready claim once and settles its exact card
// when the Worker records a response or the provider cancels the request.
func (d *Dispatcher) ObservePrompts(owner userid.UserID, agentID, title, url string, prompts []*v1.AgentControlRequest) {
	if d == nil || owner.IsZero() {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	seen := make(map[Claim]bool, len(prompts))
	for _, prompt := range prompts {
		claim := Claim{AgentID: agentID, RequestID: prompt.GetRequestId(), Token: prompt.GetClaimToken()}
		if claim.Token == "" || prompt.GetPrompt() == nil {
			continue
		}
		seen[claim] = true
		state := prompt.GetResponseState()
		before, known := d.pending[claim]
		if !known && state == v1.ControlResponseState_CONTROL_RESPONSE_STATE_READY {
			eventTitle, body := title, "An agent is waiting for your response in LeapMux."
			if controlprompt.AsksSecret(prompt.GetPrompt()) {
				eventTitle, body = "Open LeapMux to respond", ""
			}
			d.publishLocked(Event{
				Kind: Prompt, Owner: owner, Title: eventTitle, Body: body,
				URL: url, Claim: claim, Prompt: prompt.GetPrompt(),
			})
		}
		if known && before != state && state >= v1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN {
			d.publishLocked(Event{Kind: Settlement, Owner: owner, Claim: claim, State: state})
		}
		d.pending[claim] = state
	}
	for claim, state := range d.pending {
		if claim.AgentID == agentID && !seen[claim] {
			if state < v1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN {
				d.publishLocked(Event{Kind: Settlement, Owner: owner, Claim: claim, State: v1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED})
			}
			delete(d.pending, claim)
		}
	}
}

func (d *Dispatcher) run(ctx context.Context, sender *channelSender) {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case event := <-sender.events:
			if !d.owner().MatchesUser(event.Owner) || !sender.channel.Accepts(event) {
				continue
			}
			sendCtx, cancel := context.WithTimeout(ctx, deliveryTimeout)
			if err := d.deliver(sendCtx, sender.channel, event); err != nil && ctx.Err() == nil {
				slog.Debug("notification delivery failed", "channel_id", sender.channel.ID(), "kind", event.Kind)
			}
			cancel()
		}
	}
}

func (d *Dispatcher) deliver(ctx context.Context, ch Channel, event Event) error {
	claim := event.Claim
	if claim.Token != "" {
		rows, err := d.queries.ListMessagingSentCards(ctx, db.ListMessagingSentCardsParams{
			AgentID: claim.AgentID, RequestID: claim.RequestID, ClaimToken: claim.Token,
		})
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.ChannelID != ch.ID() {
				continue
			}
			if event.Kind == Settlement {
				return ch.Settle(ctx, Card{DestinationID: row.ExternalChannelID, MessageID: row.ExternalMessageID}, event.State)
			}
			return nil
		}
	}
	if event.Kind == Settlement {
		return nil
	}
	var buttons []ActionButton
	if ch.AllowsActions() && event.Kind == Prompt && claim.Token != "" && !controlprompt.AsksSecret(event.Prompt) {
		var err error
		buttons, err = d.mintButtons(ctx, ch.ID(), event)
		if err != nil {
			return err
		}
	}
	card, err := ch.Send(ctx, event, buttons)
	if err != nil {
		return err
	}
	if card.MessageID != "" && card.DestinationID != "" && claim.Token != "" {
		_, err = d.queries.InsertMessagingSentCard(ctx, db.InsertMessagingSentCardParams{
			ChannelID: ch.ID(), AgentID: claim.AgentID, RequestID: claim.RequestID, ClaimToken: claim.Token,
			ExternalChannelID: card.DestinationID, ExternalMessageID: card.MessageID,
		})
	}
	return err
}

type buttonChoice struct{ title, action, value string }

func promptChoices(prompt *v1.ControlPrompt) []buttonChoice {
	if prompt == nil || controlprompt.AsksSecret(prompt) {
		return nil
	}
	if prompt.GetPermission().GetIndependentOptions() {
		return nil
	}
	var choices []buttonChoice
	if _, err := controlprompt.ApproveDecision(prompt); err == nil {
		choices = append(choices, buttonChoice{title: "Approve", action: "approve"})
	}
	// A single-choice question can be answered by one button. Keep longer
	// and multi-question forms in LeapMux.
	if questions := prompt.GetQuestion().GetQuestions(); len(questions) == 1 && !questions[0].GetMultiSelect() && len(questions[0].GetOptions()) <= 4 {
		for _, option := range questions[0].GetOptions() {
			value := controlprompt.QuestionOptionValue(option)
			if value != "" {
				choices = append(choices, buttonChoice{title: option.GetLabel(), action: "answer", value: value})
			}
		}
	}
	if _, err := controlprompt.DenyDecision(prompt); err == nil {
		choices = append(choices, buttonChoice{title: "Decline", action: "deny"})
	}
	return choices
}

func (d *Dispatcher) mintButtons(ctx context.Context, channelID string, event Event) ([]ActionButton, error) {
	choices := promptChoices(event.Prompt)
	if len(choices) == 0 {
		return nil, nil
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := d.queries.WithTx(tx)
	_, err = q.DeleteExpiredMessagingActionTokens(ctx, sqltime.NewSQLiteTime(d.clock.Now()))
	if err != nil {
		return nil, err
	}
	expiry := sqltime.NewSQLiteTime(d.clock.Now().Add(actionTTL))
	buttons := make([]ActionButton, 0, len(choices))
	for _, choice := range choices {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, err
		}
		token := "act_" + d.workerTag + "_" + base64.RawURLEncoding.EncodeToString(raw[:])
		if err := q.InsertMessagingActionToken(ctx, db.InsertMessagingActionTokenParams{
			Token: token, ChannelID: channelID, AgentID: event.Claim.AgentID, RequestID: event.Claim.RequestID,
			ClaimToken: event.Claim.Token, Action: choice.action, OptionValue: choice.value, ExpiresAt: expiry,
		}); err != nil {
			return nil, err
		}
		buttons = append(buttons, ActionButton{Title: choice.title, Token: token})
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return buttons, nil
}

func (d *Dispatcher) Action(ctx context.Context, token, channelID string) (db.MessagingActionToken, error) {
	row, err := d.queries.GetMessagingActionToken(ctx, db.GetMessagingActionTokenParams{
		Token: token, ChannelID: channelID, ExpiresAt: sqltime.NewSQLiteTime(d.clock.Now()),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return row, errors.New("the messaging action is unavailable")
	}
	return row, err
}
