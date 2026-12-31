package service_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/workermgr/workermgrtest"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestAutomationMailboxIngressAndWorkerIsolation(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	worker := newAccountWorker(t, env)
	otherWorker := newAccountWorker(t, env)
	owner := userid.MustNew(env.adminID(t))
	outsider := userid.MustNew(storetest.SeedUser(t, env.store, "mailbox-outsider").ID)
	validator, err := auth.NewTokenValidator(env.store, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	mint := func(user userid.UserID, scope string) string {
		t.Helper()
		tokenID, secret, expiry := id.Generate(), auth.MintAccessSecret(), time.Now().Add(time.Hour)
		require.NoError(t, env.store.APITokens().Create(t.Context(), store.CreateAPITokenParams{
			ID: tokenID, UserID: user, ClientID: oauthapp.ControlCLIClientID, Issuance: store.APITokenIssuanceAuthorizationCode,
			InstallationName: "webhook fixture", SecretHash: validator.HashSecret(secret), GrantedScopes: scope, ExpiresAt: &expiry,
		}))
		return "Bearer " + auth.FormatBearer(auth.BearerKindAPI, tokenID, secret)
	}
	nudger := service.NewReconcileNudger(env.wMgr, nil)
	mux := http.NewServeMux()
	mux.Handle(service.AutomationDoorbellRoute, env.connector.AutomationWebhookHandler(validator, nudger, false))
	mux.Handle(service.AutomationMailboxRoute, env.connector.AutomationWebhookHandler(validator, nudger, true))
	path := strings.NewReplacer("{worker_id}", worker.id, "{automation_id}", "automation", "{event_id}", "event")
	fire := mint(owner, "automation:fire")
	deposit := mint(owner, "automation:deposit")
	session := env.login(t, "admin", "admin123")
	post := func(route, bearer string, body []byte, cookie bool) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path.Replace(route), bytes.NewReader(body))
		req.Header.Set("Authorization", bearer)
		if cookie {
			req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: session})
		}
		reply := httptest.NewRecorder()
		mux.ServeHTTP(reply, req)
		return reply.Code
	}
	assert.Equal(t, http.StatusUnauthorized, post(contracts.AutomationDoorbellPath, "", nil, false))
	assert.Equal(t, http.StatusUnauthorized, post(contracts.AutomationMailboxPath, "", nil, false))
	assert.Equal(t, http.StatusUnauthorized, post(contracts.AutomationDoorbellPath, "", nil, true))
	assert.Equal(t, http.StatusUnauthorized, post(contracts.AutomationMailboxPath, "", nil, true))
	assert.Equal(t, http.StatusForbidden, post(contracts.AutomationDoorbellPath, deposit, nil, false))
	assert.Equal(t, http.StatusForbidden, post(contracts.AutomationMailboxPath, fire, nil, false))
	assert.Equal(t, http.StatusNotFound, post(contracts.AutomationDoorbellPath, mint(outsider, "automation:fire"), nil, false))
	assert.Equal(t, http.StatusBadRequest, post(contracts.AutomationDoorbellPath, fire, []byte("unexpected"), false))
	assert.Equal(t, http.StatusServiceUnavailable, post(contracts.AutomationDoorbellPath, fire, nil, false))
	assert.Equal(t, http.StatusBadRequest, post(contracts.AutomationMailboxPath, deposit, make([]byte, seal.AutomationWebhookMaxEnvelope+1), false))
	assert.Equal(t, http.StatusBadRequest, post(contracts.AutomationMailboxPath, deposit, []byte("invalid-envelope"), false))

	record, err := env.store.Workers().GetByID(t.Context(), worker.id)
	require.NoError(t, err)
	plaintext := []byte("the webhook body stays sealed")
	event := seal.AutomationWebhookEvent{RawBody: plaintext}
	envelope, err := seal.SealAutomationWebhookEvent(record.PublicKeys.Proto(), worker.id, "automation", "event", event)
	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, post(contracts.AutomationMailboxPath, deposit, envelope, false))
	events, err := env.connectorClient.ClaimSealedAutomationEvents(worker.ctx(t), &v1.ClaimSealedAutomationEventsRequest{})
	require.NoError(t, err)
	require.Len(t, events.GetEvents(), 1)
	assert.Equal(t, envelope, events.GetEvents()[0].GetSealedPayload())
	assert.NotContains(t, string(events.GetEvents()[0].GetSealedPayload()), string(plaintext))

	other, err := env.connectorClient.ClaimSealedAutomationEvents(otherWorker.ctx(t), &v1.ClaimSealedAutomationEventsRequest{})
	require.NoError(t, err)
	assert.Empty(t, other.GetEvents())
	ack := &v1.AckSealedAutomationEventsRequest{EventIds: []string{events.GetEvents()[0].GetId()}}
	wrong, err := env.connectorClient.AckSealedAutomationEvents(otherWorker.ctx(t), ack)
	require.NoError(t, err)
	assert.Zero(t, wrong.GetAckedCount())
	correct, err := env.connectorClient.AckSealedAutomationEvents(worker.ctx(t), ack)
	require.NoError(t, err)
	assert.EqualValues(t, 1, correct.GetAckedCount())

	ctx, info := connect.NewClientContext(t.Context())
	info.RequestHeader().Set("Cookie", auth.CookieName+"="+session)
	keys, err := env.mgmtClient.GetWorkerPublicKeys(ctx, &v1.GetWorkerPublicKeysRequest{WorkerId: worker.id})
	require.NoError(t, err)
	assert.True(t, proto.Equal(record.PublicKeys.Proto(), keys.GetKeys()))
	stop := worker.open(t)
	defer stop()
	assert.Equal(t, http.StatusAccepted, post(contracts.AutomationDoorbellPath, fire, nil, false))
}

func TestAutomationMailboxQuotaCapAndOnlineNudge(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	worker := newAccountWorker(t, env)
	otherWorker := newAccountWorker(t, env)
	owner := userid.MustNew(env.adminID(t))
	validator, err := auth.NewTokenValidator(env.store, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	mint := func(scope string) string {
		t.Helper()
		tokenID, secret, expiry := id.Generate(), auth.MintAccessSecret(), time.Now().Add(time.Hour)
		require.NoError(t, env.store.APITokens().Create(t.Context(), store.CreateAPITokenParams{
			ID: tokenID, UserID: owner, ClientID: oauthapp.ControlCLIClientID, Issuance: store.APITokenIssuanceAuthorizationCode,
			InstallationName: "webhook quota fixture", SecretHash: validator.HashSecret(secret), GrantedScopes: scope, ExpiresAt: &expiry,
		}))
		return "Bearer " + auth.FormatBearer(auth.BearerKindAPI, tokenID, secret)
	}
	nudger := service.NewReconcileNudger(env.wMgr, nil)
	mux := http.NewServeMux()
	mux.Handle(service.AutomationDoorbellRoute, env.connector.AutomationWebhookHandler(validator, nudger, false))
	mux.Handle(service.AutomationMailboxRoute, env.connector.AutomationWebhookHandler(validator, nudger, true))

	depositBearer := mint("automation:deposit")
	fireBearer := mint("automation:fire")
	postTo := func(workerID, route, bearer string, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		target := strings.NewReplacer("{worker_id}", workerID, "{automation_id}", "automation", "{event_id}", "event").Replace(route)
		req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
		req.Header.Set("Authorization", bearer)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	record, err := env.store.Workers().GetByID(t.Context(), worker.id)
	require.NoError(t, err)
	envelope, err := seal.SealAutomationWebhookEvent(record.PublicKeys.Proto(), worker.id, "automation", "event", seal.AutomationWebhookEvent{
		RawBody: []byte("online-and-quota"),
	})
	require.NoError(t, err)

	// Connect the Worker stream and capture every AutomationNudge delivered on it.
	nudges := make(chan *v1.AutomationNudge, 8)
	conn := workermgrtest.NewConnWithWrite(t, worker.id, func(msg *v1.ConnectResponse) error {
		if nudge := msg.GetAutomationNudge(); nudge != nil {
			nudges <- nudge
		}
		return nil
	})
	_, err = env.wMgr.Register(conn)
	require.NoError(t, err)
	defer env.wMgr.Unregister(worker.id, conn)

	// Online Mailbox deposit returns 202 and sends AutomationNudge{mailbox_pending: true}.
	rec := postTo(worker.id, contracts.AutomationMailboxPath, depositBearer, envelope)
	require.Equal(t, http.StatusAccepted, rec.Code)
	mailboxNudge := testutil.Receive(t, nudges, "online mailbox deposit nudge")
	assert.True(t, mailboxNudge.GetMailboxPending())
	assert.Equal(t, "automation", mailboxNudge.GetAutomationId())
	assert.Equal(t, "event", mailboxNudge.GetEventId())
	assert.NotEmpty(t, mailboxNudge.GetTriggerId())

	// Online Doorbell returns 202 and sends AutomationNudge{mailbox_pending: false}.
	rec = postTo(worker.id, contracts.AutomationDoorbellPath, fireBearer, nil)
	require.Equal(t, http.StatusAccepted, rec.Code)
	doorbellNudge := testutil.Receive(t, nudges, "online doorbell nudge")
	assert.False(t, doorbellNudge.GetMailboxPending())
	assert.Equal(t, "automation", doorbellNudge.GetAutomationId())
	assert.Equal(t, "event", doorbellNudge.GetEventId())
	assert.NotEmpty(t, doorbellNudge.GetTriggerId())

	// Fill the remaining per-Worker event quota (1 already deposited above).
	now := time.Now().UTC()
	for i := 1; i < seal.AutomationMailboxMaxEvents-1; i++ {
		require.NoError(t, store.DepositAutomationEvent(t.Context(), env.store, store.SealedAutomationEvent{
			ID: id.Generate(), Owner: owner, WorkerID: worker.id, AutomationID: "automation", EventID: "event",
			Payload: envelope, CreatedAt: now,
		}))
	}
	// The 256th event fits.
	rec = postTo(worker.id, contracts.AutomationMailboxPath, depositBearer, envelope)
	require.Equal(t, http.StatusAccepted, rec.Code)
	_ = testutil.Receive(t, nudges, "256th mailbox nudge")

	// The 257th event exceeds the per-Worker quota and returns 429 with Retry-After.
	rec = postTo(worker.id, contracts.AutomationMailboxPath, depositBearer, envelope)
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.NotEmpty(t, rec.Header().Get("Retry-After"))
	select {
	case unexpected := <-nudges:
		t.Fatalf("unexpected nudge after 429 quota rejection: %+v", unexpected)
	default:
	}

	// Another Worker of the same owner retains its own independent quota.
	otherRecord, err := env.store.Workers().GetByID(t.Context(), otherWorker.id)
	require.NoError(t, err)
	otherEnvelope, err := seal.SealAutomationWebhookEvent(otherRecord.PublicKeys.Proto(), otherWorker.id, "automation", "event", seal.AutomationWebhookEvent{
		RawBody: []byte("other-worker"),
	})
	require.NoError(t, err)
	rec = postTo(otherWorker.id, contracts.AutomationMailboxPath, depositBearer, otherEnvelope)
	require.Equal(t, http.StatusAccepted, rec.Code)
}
