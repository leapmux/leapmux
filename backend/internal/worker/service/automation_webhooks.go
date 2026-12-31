package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/automation"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/notify"
	"github.com/leapmux/leapmux/util/validate"
)

const (
	doorbellMode              = v1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_DOORBELL
	mailboxMode               = v1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_MAILBOX
	webhookStarted            = v1.AutomationWebhookDeliveryStatus_AUTOMATION_WEBHOOK_DELIVERY_STATUS_STARTED
	webhookDuplicate          = v1.AutomationWebhookDeliveryStatus_AUTOMATION_WEBHOOK_DELIVERY_STATUS_DEDUPLICATED
	webhookRateLimited        = v1.AutomationWebhookDeliveryStatus_AUTOMATION_WEBHOOK_DELIVERY_STATUS_RATE_LIMITED
	webhookBadSignature       = v1.AutomationWebhookDeliveryStatus_AUTOMATION_WEBHOOK_DELIVERY_STATUS_BAD_SIGNATURE
	webhookInvalid            = v1.AutomationWebhookDeliveryStatus_AUTOMATION_WEBHOOK_DELIVERY_STATUS_INVALID_PAYLOAD
	webhookPaused             = v1.AutomationWebhookDeliveryStatus_AUTOMATION_WEBHOOK_DELIVERY_STATUS_PAUSED
	webhookSkipped            = v1.AutomationWebhookDeliveryStatus_AUTOMATION_WEBHOOK_DELIVERY_STATUS_SKIPPED
	webhookRetryDelay         = 5 * time.Second
	webhookDefaultRunsPerHour = 12
	webhookContextBytes       = 4096
)

var errWebhookUnavailable = &rpcStatusError{code: codes.FailedPrecondition, message: "this event does not verify mailbox signatures"}

type automationWebhookTransport interface {
	ClaimMailboxEvents(context.Context, uint32) ([]*v1.SealedAutomationEvent, error)
	AckMailboxEvents(context.Context, []string) error
}

// webhookInbox has a separate mutex so a Hub nudge never waits for the automation database.
type webhookInbox struct {
	mu           sync.Mutex
	transport    automationWebhookTransport
	keys         *noise.CompositeKeypair
	doorbells    []*v1.AutomationNudge
	checkMailbox bool
	running      bool
	retryAt      time.Time
}

func (svc *Service) ConfigureAutomationWebhooks(transport automationWebhookTransport, keys *noise.CompositeKeypair) {
	inbox := &svc.automations.webhooks
	inbox.mu.Lock()
	inbox.transport = transport
	inbox.keys = keys
	inbox.mu.Unlock()
}

// NoteAutomationNudge passes a Doorbell or a mailbox wake from the Hub to the run loop.
func (svc *Service) NoteAutomationNudge(nudge *v1.AutomationNudge) {
	e := svc.automations
	inbox := &e.webhooks
	inbox.mu.Lock()
	if inbox.transport == nil {
		inbox.mu.Unlock()
		return
	}
	switch {
	case nudge == nil || nudge.GetMailboxPending():
		inbox.checkMailbox = true
	case len(inbox.doorbells) < seal.AutomationMailboxMaxEvents:
		inbox.doorbells = append(inbox.doorbells, nudge)
	}
	inbox.mu.Unlock()
	signal(e.deadlineMoved)
}

func (e *AutomationEngine) webhookDeadline() time.Time {
	e.webhooks.mu.Lock()
	defer e.webhooks.mu.Unlock()
	if e.webhooks.running {
		return time.Time{}
	}
	return e.webhooks.retryAt
}

func (e *AutomationEngine) startDueWebhooks() {
	inbox := &e.webhooks
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	if !e.svc.hubConnected() {
		inbox.retryAt = time.Time{}
		return
	}
	mailboxDue := inbox.checkMailbox && inbox.transport != nil && !inbox.retryAt.After(e.svc.Clock.Now())
	if !inbox.running && (len(inbox.doorbells) != 0 || mailboxDue) {
		inbox.running = e.start(e.drainWebhooks)
	}
}

func (e *AutomationEngine) drainWebhooks() {
	inbox := &e.webhooks
	defer func() {
		inbox.mu.Lock()
		inbox.running = false
		signal(e.deadlineMoved)
		inbox.mu.Unlock()
	}()
	for e.ctx.Err() == nil && e.svc.hubConnected() {
		inbox.mu.Lock()
		doorbells := inbox.doorbells
		inbox.doorbells = nil
		mailboxDue := inbox.checkMailbox && inbox.transport != nil && !inbox.retryAt.After(e.svc.Clock.Now())
		if mailboxDue {
			inbox.checkMailbox = false
			inbox.retryAt = time.Time{}
		}
		inbox.mu.Unlock()
		if len(doorbells) == 0 && !mailboxDue {
			return
		}
		for _, nudge := range doorbells {
			if err := e.processWebhook(webhookDelivery{
				automationID: nudge.GetAutomationId(), eventID: nudge.GetEventId(), mode: doorbellMode,
				event: seal.AutomationWebhookEvent{DeliveryID: nudge.GetTriggerId()},
			}); err != nil && e.ctx.Err() == nil {
				slog.Warn("process an Automation Doorbell event", "error", err)
			}
		}
		if !mailboxDue {
			continue
		}
		more, err := e.drainWebhookMailboxBatch()
		inbox.mu.Lock()
		if err != nil {
			inbox.checkMailbox = true
			inbox.retryAt = e.svc.Clock.Now().Add(webhookRetryDelay)
		} else if more {
			inbox.checkMailbox = true
		}
		inbox.mu.Unlock()
		if err != nil && e.ctx.Err() == nil {
			slog.Warn("drain the sealed automation mailbox", "error", err)
		}
	}
}

func (e *AutomationEngine) drainWebhookMailboxBatch() (bool, error) {
	inbox := &e.webhooks
	inbox.mu.Lock()
	transport := inbox.transport
	keys := inbox.keys
	inbox.mu.Unlock()
	if transport == nil {
		return false, nil
	}
	events, err := transport.ClaimMailboxEvents(e.ctx, seal.AutomationMailboxBatch)
	if err != nil {
		return false, err
	}
	ack := make([]string, 0, len(events))
	var failed error
	for _, row := range events {
		event, openErr := seal.OpenAutomationWebhookEvent(keys, e.svc.WorkerID, row.GetAutomationId(), row.GetEventId(), row.GetSealedPayload())
		delivery := webhookDelivery{
			automationID: row.GetAutomationId(), eventID: row.GetEventId(), mailboxID: row.GetId(),
			expiresAt: row.GetExpiresAt().AsTime(), mode: mailboxMode, event: event, unreadable: openErr != nil,
		}
		if err := e.processWebhook(delivery); err != nil {
			failed = err
			break
		}
		ack = append(ack, row.GetId())
	}
	if len(ack) != 0 {
		failed = errors.Join(failed, transport.AckMailboxEvents(e.ctx, ack))
	}
	if failed != nil {
		return false, failed
	}
	_, err = e.svc.Queries.DeleteExpiredAutomationMailboxReceipts(e.ctx, sqltime.NewSQLiteTime(e.svc.Clock.Now()))
	return len(events) == seal.AutomationMailboxBatch, err
}

type webhookDelivery struct {
	automationID, eventID, mailboxID string
	expiresAt                        time.Time
	mode                             v1.AutomationWebhookMode
	event                            seal.AutomationWebhookEvent
	unreadable                       bool
}

type webhookCondition struct {
	spec    []byte
	launch  *v1.AgentLaunch
	command *v1.AutomationCondition
	answer  *v1.AutomationCommandOutcome
}

func (e *AutomationEngine) processWebhook(delivery webhookDelivery) error {
	ctx := e.ctx
	_, initial, err := e.svc.automationOf(ctx, delivery.automationID)
	if err != nil && !errors.Is(err, errAutomationGone) {
		return err
	}
	condition := &webhookCondition{}
	for {
		var outcome webhookCommitOutcome
		err := e.underLock(func() ([]func(), error) {
			steps, err := e.storeDecision(ctx, delivery.automationID, delivery.eventID, initial.GetLaunch(), func(q *db.Queries, open []db.AutomationRun) error {
				var err error
				outcome, err = e.commitWebhook(ctx, q, delivery, open, condition)
				return err
			})
			if err == nil && outcome.runID != "" {
				steps = append(steps, e.beginRun(delivery.automationID, outcome.runID), func() { e.publishRuns(delivery.automationID) })
			}
			return steps, err
		})
		if !errors.Is(err, errAsksCondition) {
			if err == nil && outcome.audited {
				e.publish(delivery.automationID)
			}
			if err == nil && outcome.notice != noNotice {
				e.notice(outcome.notice, delivery.automationID, delivery.eventID, "")
				owner := outcome.owner
				if owner.IsZero() {
					owner = e.svc.RegisteredBy()
				}
				e.svc.Notifications.Publish(notify.Event{
					Kind:  notify.AutomationFailure,
					Owner: owner,
					Title: "An Automation condition failed",
					Body:  outcome.failure,
					URL:   notificationTabLink(""),
					Tag:   delivery.automationID + ":condition:" + delivery.eventID,
				})
			}
			return err
		}
		condition.answer, err = e.askCondition(ctx, condition.command, condition.launch)
		if err != nil {
			return err
		}
		if condition.answer == nil {
			return errors.New("the webhook condition returned no result")
		}
	}
}

type webhookCommitOutcome struct {
	runID   string
	audited bool
	notice  v1.AutomationNoticeKind
	failure string
	owner   userid.UserID
}

func (e *AutomationEngine) commitWebhook(ctx context.Context, q *db.Queries, delivery webhookDelivery, open []db.AutomationRun, condition *webhookCondition) (webhookCommitOutcome, error) {
	now := e.svc.Clock.Now()
	if delivery.mailboxID != "" {
		inserted, err := q.InsertAutomationMailboxReceipt(ctx, db.InsertAutomationMailboxReceiptParams{
			MailboxID: delivery.mailboxID, ExpiresAt: sqltime.NewSQLiteTime(delivery.expiresAt),
		})
		if err != nil || inserted == 0 {
			return webhookCommitOutcome{}, err
		}
	}
	row, err := e.svc.shownAutomation(ctx, q, delivery.automationID)
	if errors.Is(err, errAutomationGone) {
		return webhookCommitOutcome{}, nil
	}
	if err != nil {
		return webhookCommitOutcome{}, err
	}
	if !e.svc.hubConnected() {
		return webhookCommitOutcome{}, errAutomationsOffline
	}
	spec, err := decodeAutomationSpec(row)
	if err != nil {
		return webhookCommitOutcome{}, err
	}
	event := eventOf(spec, delivery.eventID)
	config := event.GetWebhook()
	status, detail, err := webhookAdmission(ctx, q, delivery, row, config, now)
	if err != nil {
		return webhookCommitOutcome{}, err
	}
	var outcome webhookCommitOutcome
	outcome.owner, _ = userid.New(row.OwnerUserID)
	if status == webhookStarted {
		sharesFolder := runsShareFolder(spec.GetLaunch())
		switch {
		case runInTheWay(open, delivery.eventID, sharesFolder) != nil:
			status, detail = webhookSkipped, "a run is already in progress"
		case condition.answer != nil && !bytes.Equal(condition.spec, row.Spec):
			status, detail = webhookSkipped, "the Automation changed while the condition ran"
		case spec.GetOnlyIf() != nil && condition.answer == nil:
			condition.spec, condition.launch, condition.command = row.Spec, spec.GetLaunch(), spec.GetOnlyIf()
			return webhookCommitOutcome{}, errAsksCondition
		case condition.answer != nil && condition.answer.GetAnswer() == answerOfNobody:
			failure := automation.FailureText(condition.answer)
			isNew := !row.ConditionFailingSince.Valid
			if err := q.SetConditionFailure(ctx, db.SetConditionFailureParams{
				ID: delivery.automationID, At: sqltime.SQLiteNullTimeOf(now), Failure: failure, IsNew: isNew,
			}); err != nil {
				return webhookCommitOutcome{}, err
			}
			if isNew {
				outcome.notice = v1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CONDITION_FAILED
				outcome.failure = failure
			}
			status, detail = webhookSkipped, failure
		case condition.answer != nil && condition.answer.GetAnswer() != answerRun:
			if err := clearConditionFailure(ctx, q, delivery.automationID); err != nil {
				return webhookCommitOutcome{}, err
			}
			status, detail = webhookSkipped, "the condition did not allow a run"
		default:
			if condition.answer != nil {
				if err := clearConditionFailure(ctx, q, delivery.automationID); err != nil {
					return webhookCommitOutcome{}, err
				}
			}
			if older := endedRuns(open, delivery.eventID, sharesFolder); len(older) != 0 {
				return webhookCommitOutcome{}, closesFirst{older}
			}
			outcome.runID = id.Generate()
			cause := runCause{eventID: delivery.eventID, title: automation.EventTitle(event), text: webhookContext(delivery)}
			if err := e.insertRun(ctx, q, delivery.automationID, outcome.runID, spec, cause, now); err != nil {
				return webhookCommitOutcome{}, err
			}
		}
	}
	err = q.InsertAutomationWebhookDelivery(ctx, db.InsertAutomationWebhookDeliveryParams{
		ID: id.Generate(), AutomationID: delivery.automationID, EventID: delivery.eventID, DeliveryKey: delivery.event.DeliveryID,
		Mode: delivery.mode, Status: status, Detail: detail, RunID: outcome.runID, ReceivedAt: sqltime.NewSQLiteTime(now),
	})
	outcome.audited = err == nil
	return outcome, err
}

func signedWebhook(config *v1.AutomationWebhook) bool {
	return config.GetMode() == mailboxMode && config.GetSignatureHeader() != ""
}

func webhookAdmission(ctx context.Context, q *db.Queries, delivery webhookDelivery, row db.Automation, config *v1.AutomationWebhook, now time.Time) (v1.AutomationWebhookDeliveryStatus, string, error) {
	switch {
	case config.GetMode() != delivery.mode:
		return webhookInvalid, "the event does not accept this webhook mode", nil
	case delivery.unreadable || !delivery.expiresAt.IsZero() && delivery.mailboxID != "" && !now.Before(delivery.expiresAt):
		return webhookInvalid, "the sealed webhook is unreadable or expired", nil
	case row.WorkspaceState != workspaceReady || row.PauseReason != nil:
		return webhookPaused, "the Automation cannot start a run now", nil
	}
	if signedWebhook(config) {
		secret, err := q.GetAutomationWebhookSecret(ctx, db.GetAutomationWebhookSecretParams{AutomationID: delivery.automationID, EventID: delivery.eventID})
		if errors.Is(err, sql.ErrNoRows) {
			return webhookBadSignature, "the event has no signing secret", nil
		}
		if err != nil {
			return webhookInvalid, "", err
		}
		if !validWebhookSignature(secret, delivery.event.RawBody, delivery.event.SignatureHeaderValue) {
			return webhookBadSignature, "the signature did not match", nil
		}
	}
	if key := delivery.event.DeliveryID; key != "" {
		window := time.Duration(config.GetDedupWindowSeconds()) * time.Second
		if window == 0 {
			window = seal.AutomationMailboxTTL
		}
		seen, err := q.HasAutomationWebhookDeliveryKey(ctx, db.HasAutomationWebhookDeliveryKeyParams{
			AutomationID: delivery.automationID, EventID: delivery.eventID, DeliveryKey: key,
			Since: sqltime.NewSQLiteTime(now.Add(-window)), Started: webhookStarted,
		})
		if err != nil {
			return webhookInvalid, "", err
		}
		if seen {
			return webhookDuplicate, "this delivery already started a run", nil
		}
	}
	count, err := q.CountAutomationWebhookDeliveriesByStatus(ctx, db.CountAutomationWebhookDeliveriesByStatusParams{
		AutomationID: delivery.automationID, EventID: delivery.eventID, Status: webhookStarted, Since: sqltime.NewSQLiteTime(now.Add(-time.Hour)),
	})
	limit := int64(config.GetMaxRunsPerHour())
	if limit == 0 {
		limit = webhookDefaultRunsPerHour
	}
	if err == nil && count >= limit {
		return webhookRateLimited, "the event reached its hourly run limit", nil
	}
	return webhookStarted, "", err
}

func validWebhookSignature(secret, body []byte, signature string) bool {
	decoded, err := hex.DecodeString(strings.TrimPrefix(signature, "sha256="))
	if err != nil || len(decoded) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(body)
	return hmac.Equal(decoded, mac.Sum(nil))
}

func webhookContext(delivery webhookDelivery) string {
	if delivery.mode != mailboxMode {
		return ""
	}
	raw := delivery.event.RawBody[:min(len(delivery.event.RawBody), webhookContextBytes)]
	content := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(string(raw), "�"))
	return validate.TruncateToBytes(content, webhookContextBytes)
}

func (e *AutomationEngine) webhookEventState(ctx context.Context, automationID, eventID string, config *v1.AutomationWebhook) (*v1.AutomationWebhookState, error) {
	q := e.svc.Queries
	state := &v1.AutomationWebhookState{Webhook: config}
	_, err := q.GetAutomationWebhookSecret(ctx, db.GetAutomationWebhookSecretParams{AutomationID: automationID, EventID: eventID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	state.HasSecret = err == nil
	last, err := q.LatestAutomationWebhookDelivery(ctx, db.LatestAutomationWebhookDeliveryParams{AutomationID: automationID, EventID: eventID})
	if err == nil {
		state.LastReceivedAt = timestamppb.New(last.Time)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rejected, err := q.CountRejectedAutomationWebhookDeliveries(ctx, db.CountRejectedAutomationWebhookDeliveriesParams{
		AutomationID: automationID, EventID: eventID, BadSignature: webhookBadSignature, InvalidPayload: webhookInvalid,
		Since: sqltime.NewSQLiteTime(e.svc.Clock.Now().Add(-seal.AutomationMailboxTTL)),
	})
	state.RejectedCount_24H = uint32(min(rejected, int64(^uint32(0))))
	return state, err
}

func registerAutomationWebhookHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, dispatchTracked, "changing a webhook secret requires a live direct account caller", svc.handleSetAutomationWebhookSecret)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAutomationServiceListAutomationWebhookDeliveriesProcedure, dispatchPlain, svc.handleListAutomationWebhookDeliveries)
}

func (svc *Service) handleSetAutomationWebhookSecret(ctx context.Context, caller channel.Caller, req *v1.SetAutomationWebhookSecretRequest, sender channel.ResponseWriter) {
	var secret string
	reply := &v1.SetAutomationWebhookSecretResponse{}
	switch op := req.GetOperation().(type) {
	case *v1.SetAutomationWebhookSecretRequest_Generate:
		if op.Generate {
			var random [32]byte
			if _, err := rand.Read(random[:]); err != nil {
				sendInternalError(sender, "could not generate the webhook secret")
				return
			}
			secret = hex.EncodeToString(random[:])
			reply.GeneratedSecret = secret
		}
	case *v1.SetAutomationWebhookSecretRequest_Secret:
		secret = op.Secret
	case *v1.SetAutomationWebhookSecretRequest_Clear:
		if !op.Clear {
			sendInvalidArgument(sender, "choose a webhook secret operation")
			return
		}
	default:
		sendInvalidArgument(sender, "choose a webhook secret operation")
		return
	}
	if !req.GetClear() && (len(secret) < 16 || len(secret) > 4096) {
		sendInvalidArgument(sender, "the secret must have 16 to 4096 bytes")
		return
	}
	err := svc.inTransaction(ctx, func(tx *sql.Tx) error {
		q := svc.Queries.WithTx(tx)
		row, err := svc.shownAutomation(ctx, q, req.GetAutomationId())
		if err != nil {
			return err
		}
		spec, err := decodeAutomationSpec(row)
		if err != nil {
			return err
		}
		if row.WorkspaceState == workspaceDeleting || row.WorkspaceState == workspaceDeleted || !signedWebhook(eventOf(spec, req.GetEventId()).GetWebhook()) {
			return errWebhookUnavailable
		}
		if req.GetClear() {
			return q.DeleteAutomationWebhookSecret(ctx, db.DeleteAutomationWebhookSecretParams{AutomationID: row.ID, EventID: req.GetEventId()})
		}
		return q.UpsertAutomationWebhookSecret(ctx, db.UpsertAutomationWebhookSecretParams{AutomationID: row.ID, EventID: req.GetEventId(), SecretBytes: []byte(secret)})
	})
	if err != nil {
		sendAutomationError(sender, "save the webhook secret", err)
		return
	}
	reply.HasSecret = !req.GetClear()
	svc.automations.publish(req.GetAutomationId())
	sendProtoResponse(sender, reply)
}

func (svc *Service) handleListAutomationWebhookDeliveries(ctx context.Context, _ channel.Caller, req *v1.ListAutomationWebhookDeliveriesRequest, sender channel.ResponseWriter) {
	row, err := svc.shownAutomation(ctx, svc.Queries, req.GetAutomationId())
	if err != nil {
		sendAutomationError(sender, "read the Automation", err)
		return
	}
	limit := req.GetLimit()
	if limit == 0 {
		limit = 50
	}
	rows, err := svc.Queries.ListAutomationWebhookDeliveries(ctx, db.ListAutomationWebhookDeliveriesParams{AutomationID: row.ID, Limit: int64(min(limit, 256))})
	if err != nil {
		sendAutomationError(sender, "read the webhook deliveries", err)
		return
	}
	reply := &v1.ListAutomationWebhookDeliveriesResponse{Deliveries: make([]*v1.AutomationWebhookDelivery, 0, len(rows))}
	for _, row := range rows {
		reply.Deliveries = append(reply.Deliveries, &v1.AutomationWebhookDelivery{
			Id: row.ID, EventId: row.EventID, DeliveryKey: row.DeliveryKey, Mode: row.Mode, Status: row.Status,
			Detail: row.Detail, RunId: row.RunID, ReceivedAt: timestamppb.New(row.ReceivedAt.Time),
		})
	}
	sendProtoResponse(sender, reply)
}
