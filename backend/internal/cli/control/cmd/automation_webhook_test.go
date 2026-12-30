package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

type recordedWebhookDeposit struct {
	workerID     string
	automationID string
	eventID      string
	authHeader   string
	body         []byte
}

type offlineWebhookHub struct {
	leapmuxv1connect.UnimplementedWorkerManagementServiceHandler

	url string

	mu       sync.Mutex
	keys     map[string]*v1.WorkerPublicKeys
	deposits []recordedWebhookDeposit
}

func (h *offlineWebhookHub) GetWorkerPublicKeys(_ context.Context, req *v1.GetWorkerPublicKeysRequest) (*v1.GetWorkerPublicKeysResponse, error) {
	h.mu.Lock()
	keys := h.keys[req.GetWorkerId()]
	h.mu.Unlock()
	if keys == nil {
		return nil, connect.NewError(connect.CodeNotFound, "worker not found")
	}
	return &v1.GetWorkerPublicKeysResponse{
		WorkerId:    req.GetWorkerId(),
		Keys:        keys,
		Fingerprint: workerkeys.Fingerprint(keys),
	}, nil
}

func (h *offlineWebhookHub) setKeys(workerID string, keys *v1.WorkerPublicKeys) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.keys[workerID] = keys
}

func (h *offlineWebhookHub) recordedDeposits() []recordedWebhookDeposit {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]recordedWebhookDeposit, len(h.deposits))
	copy(out, h.deposits)
	return out
}

func startOfflineWebhookHub(t *testing.T, workerID string, keys *v1.WorkerPublicKeys) *offlineWebhookHub {
	t.Helper()
	clearRemoteEnv(t)
	t.Setenv("LEAPMUX_CONTROL_SOCK", "")
	t.Setenv("LEAPMUX_CONTROL_TOKEN", "")
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
	t.Setenv("LEAPMUX_CONTROL_STATE_DIR", t.TempDir())

	h := &offlineWebhookHub{
		keys: map[string]*v1.WorkerPublicKeys{workerID: keys},
	}
	connectServer := connect.NewServer()
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(connectServer, h)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
	mux.HandleFunc("POST "+contracts.AutomationMailboxPath, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read failed", http.StatusBadRequest)
			return
		}
		h.mu.Lock()
		h.deposits = append(h.deposits, recordedWebhookDeposit{
			workerID:     r.PathValue("worker_id"),
			automationID: r.PathValue("automation_id"),
			eventID:      r.PathValue("event_id"),
			authHeader:   r.Header.Get("Authorization"),
			body:         body,
		})
		h.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	})
	h.url = hubtransporttest.NewServer(t, mux).URL
	require.NoError(t, control.SaveCredentials(h.url, control.CredentialFile{
		HubURL: h.url, AccessToken: "lmx_test_webhook_secret", UserID: hubChannelUser,
	}))
	t.Setenv("LEAPMUX_HUB", h.url)
	return h
}

func pinWorkerKeys(t *testing.T, hubURL, workerID string, keys *v1.WorkerPublicKeys) *control.PinStore {
	t.Helper()
	pins, err := control.NewPinStore(hubURL)
	require.NoError(t, err)
	commit, err := pins.Resolve(t.Context(), workerID, keys)
	require.NoError(t, err)
	require.NoError(t, commit(t.Context()))
	return pins
}

type failOnReadReader struct {
	read bool
}

func (r *failOnReadReader) Read([]byte) (int, error) {
	r.read = true
	return 0, errors.New("payload reader must not be read on pin mismatch")
}

func TestAutomationWebhookPayloadIsReadAsRawBytes(t *testing.T) {
	t.Parallel()
	data := append([]byte{0, 255, '\r', '\n'}, bytes.Repeat([]byte("A"), seal.AutomationWebhookMaxBody-4)...)
	body, err := readWebhookInput(bytes.NewReader(data), seal.AutomationWebhookMaxBody)
	require.NoError(t, err)
	require.Equal(t, data, body)
	_, err = readWebhookInput(bytes.NewReader(append(data, 'x')), seal.AutomationWebhookMaxBody)
	require.Error(t, err)
}

func TestAutomationWebhookSelectsOnlyEventsOfTheRequestedMode(t *testing.T) {
	t.Parallel()
	doorbell := &v1.AutomationWebhook{Mode: v1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_DOORBELL}
	mailbox := &v1.AutomationWebhook{Mode: v1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_MAILBOX}
	event := func(id string, config *v1.AutomationWebhook) *v1.AutomationEventState {
		return &v1.AutomationEventState{EventId: id, Kind: &v1.AutomationEventState_Webhook{Webhook: &v1.AutomationWebhookState{Webhook: config}}}
	}
	events := []*v1.AutomationEventState{event("first", mailbox), event("second", mailbox), event("third", doorbell)}
	selected, err := selectWebhookEvent(events, "", doorbell.GetMode())
	require.NoError(t, err)
	require.Equal(t, "third", selected)
	_, err = selectWebhookEvent(events, "", mailbox.GetMode())
	require.Error(t, err)
	selected, err = selectWebhookEvent(events, "second", mailbox.GetMode())
	require.NoError(t, err)
	require.Equal(t, "second", selected)
	_, err = selectWebhookEvent(events, "second", doorbell.GetMode())
	require.Error(t, err)
}

func TestAutomationWebhookFireSealPinEnforcementAndDelivery(t *testing.T) {
	const (
		workerID     = "worker-offline-1"
		automationID = "auto-offline-1"
		eventID      = "event-mailbox-1"
	)
	keypair, keys := sharedHarnessCompositeKeypair(t)
	hub := startOfflineWebhookHub(t, workerID, keys)

	rawPayload := []byte{0x00, 0x01, '\r', '\n', '{', '"', 'k', '"', ':', '1', '}'}
	payloadPath := filepath.Join(t.TempDir(), "payload.bin")
	require.NoError(t, os.WriteFile(payloadPath, rawPayload, 0o600))

	// 1. Offline fire --seal refuses when no pin exists for the Worker.
	out := runControl(t, "automation", "fire", automationID,
		"--worker", workerID, "--event", eventID, "--seal", "--payload", payloadPath)
	require.NotZero(t, out.Code, "absent pin must be refused")
	assert.Empty(t, hub.recordedDeposits())

	// 2. Establish matching pin -> offline fire --seal succeeds against the fixture Hub.
	pins := pinWorkerKeys(t, hub.url, workerID, keys)
	data := runControl(t, "automation", "fire", automationID,
		"--worker", workerID, "--event", eventID, "--seal",
		"--payload", payloadPath,
		"--signature", "sha256=deadbeef",
		"--delivery-id", "del-001",
	).Data(t)
	assert.Equal(t, true, data["accepted"])
	assert.Equal(t, eventID, data["event_id"])

	deposits := hub.recordedDeposits()
	require.Len(t, deposits, 1)
	assert.Equal(t, workerID, deposits[0].workerID)
	assert.Equal(t, automationID, deposits[0].automationID)
	assert.Equal(t, eventID, deposits[0].eventID)
	assert.Equal(t, "Bearer lmx_test_webhook_secret", deposits[0].authHeader)

	opened, err := seal.OpenAutomationWebhookEvent(keypair, workerID, automationID, eventID, deposits[0].body)
	require.NoError(t, err)
	assert.Equal(t, rawPayload, opened.RawBody)
	assert.Equal(t, "sha256=deadbeef", opened.SignatureHeaderValue)
	assert.Equal(t, "del-001", opened.DeliveryID)

	// 3. Removed pin -> offline fire --seal refuses again.
	require.NoError(t, pins.Remove(t.Context(), workerID))
	out = runControl(t, "automation", "fire", automationID,
		"--worker", workerID, "--event", eventID, "--seal", "--payload", payloadPath)
	require.NotZero(t, out.Code, "removed pin must be refused")
	assert.Len(t, hub.recordedDeposits(), 1)

	// 4. Key mismatch -> refuses BEFORE reading the payload stdin or file.
	pinWorkerKeys(t, hub.url, workerID, keys)
	otherKeypair, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	otherKeys, err := workerkeys.Of(otherKeypair)
	require.NoError(t, err)
	hub.setKeys(workerID, otherKeys)

	sentinelReader := &failOnReadReader{}
	var stdout, stderr bytes.Buffer
	code := cli.Execute(t.Context(), leapmuxRoot(NewCommand()), []string{
		"automation", "fire", automationID,
		"--worker", workerID, "--event", eventID, "--seal",
		"--payload", "-", "--json",
	}, sentinelReader, &stdout, &stderr)
	require.NotZero(t, code, "key mismatch must be refused")
	assert.False(t, sentinelReader.read, "key mismatch must refuse before reading stdin payload")
	assert.Len(t, hub.recordedDeposits(), 1)

	// Also confirm a missing payload file path does not mask the pin mismatch error.
	mismatchOut := runControl(t, "automation", "fire", automationID,
		"--worker", workerID, "--event", eventID, "--seal",
		"--payload", filepath.Join(t.TempDir(), "does-not-exist.json"))
	require.NotZero(t, mismatchOut.Code)
	assert.NotContains(t, mismatchOut.Failure(t).Message, "no such file", "pin mismatch must fail before opening the payload file")
	assert.Len(t, hub.recordedDeposits(), 1)
}

func TestAutomationWebhookRelayOfflineTwoEventsDistinctHeaders(t *testing.T) {
	const (
		workerID     = "worker-relay-1"
		automationID = "auto-relay-1"
		githubEvent  = "event-github"
		linearEvent  = "event-linear"
	)
	keypair, keys := sharedHarnessCompositeKeypair(t)
	hub := startOfflineWebhookHub(t, workerID, keys)
	pinWorkerKeys(t, hub.url, workerID, keys)

	startRelay := func(eventID, sigHeader, deliveryHeader string) (string, context.CancelFunc, <-chan int) {
		t.Helper()
		out := newLineSink()
		errOut := newLineSink()
		cancel, exit := executeLive(t, strings.NewReader(""), out, errOut,
			"automation", "relay",
			"--worker", workerID,
			"--automation", automationID,
			"--event", eventID,
			"--listen", "127.0.0.1:0",
			"--signature-header", sigHeader,
			"--delivery-id-header", deliveryHeader,
		)
		line := receive(t, testutil.DeadlineContext(t), out.lines)
		addr, ok := strings.CutPrefix(line, "Webhook relay listening on ")
		require.True(t, ok, "unexpected relay startup line: %q", line)
		return strings.TrimSpace(addr), cancel, exit
	}

	githubAddr, cancelGH, exitGH := startRelay(githubEvent, "X-Hub-Signature-256", "X-GitHub-Delivery")
	linearAddr, cancelLin, exitLin := startRelay(linearEvent, "Linear-Signature", "Linear-Delivery")

	postIngress := func(addr string, body []byte, headers map[string]string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/", bytes.NewReader(body))
		require.NoError(t, err)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}

	ghBody := []byte(`{"provider":"github","action":"opened"}`)
	linBody := []byte(`{"provider":"linear","type":"Issue"}`)

	require.Equal(t, http.StatusAccepted, postIngress(githubAddr, ghBody, map[string]string{
		"X-Hub-Signature-256": "sha256=aaaa",
		"X-GitHub-Delivery":   "gh-delivery-1",
	}))
	require.Equal(t, http.StatusAccepted, postIngress(linearAddr, linBody, map[string]string{
		"Linear-Signature": "sha256=bbbb",
		"Linear-Delivery":  "lin-delivery-2",
	}))
	// Sending Linear's signature header to the GitHub relay does not populate GitHub's signature field.
	require.Equal(t, http.StatusAccepted, postIngress(githubAddr, []byte(`{"mismatch":true}`), map[string]string{
		"Linear-Signature":  "sha256=ignored",
		"X-GitHub-Delivery": "gh-delivery-3",
	}))

	cancelGH()
	cancelLin()
	assert.Zero(t, testutil.Receive(t, exitGH, "github relay exited cleanly"))
	assert.Zero(t, testutil.Receive(t, exitLin, "linear relay exited cleanly"))

	deposits := hub.recordedDeposits()
	require.Len(t, deposits, 3)

	assert.Equal(t, githubEvent, deposits[0].eventID)
	ev0, err := seal.OpenAutomationWebhookEvent(keypair, workerID, automationID, githubEvent, deposits[0].body)
	require.NoError(t, err)
	assert.Equal(t, ghBody, ev0.RawBody)
	assert.Equal(t, "sha256=aaaa", ev0.SignatureHeaderValue)
	assert.Equal(t, "gh-delivery-1", ev0.DeliveryID)

	assert.Equal(t, linearEvent, deposits[1].eventID)
	ev1, err := seal.OpenAutomationWebhookEvent(keypair, workerID, automationID, linearEvent, deposits[1].body)
	require.NoError(t, err)
	assert.Equal(t, linBody, ev1.RawBody)
	assert.Equal(t, "sha256=bbbb", ev1.SignatureHeaderValue)
	assert.Equal(t, "lin-delivery-2", ev1.DeliveryID)

	assert.Equal(t, githubEvent, deposits[2].eventID)
	ev2, err := seal.OpenAutomationWebhookEvent(keypair, workerID, automationID, githubEvent, deposits[2].body)
	require.NoError(t, err)
	assert.Empty(t, ev2.SignatureHeaderValue, "relay must read only its configured --signature-header")
	assert.Equal(t, "gh-delivery-3", ev2.DeliveryID)
}

func TestAutomationWebhookLocalTestSkipsWebhookEvents(t *testing.T) {
	startOneMachine(t)
	path := writeAutomationFile(t, `name: WebhookOnly
machine: mac-mini
agent:
  scratch: true
events:
  - title: Deploy
    webhook:
      mode: mailbox
      signature_header: X-Hub-Signature-256
  - title: Ping
    webhook:
      mode: doorbell
instruction: Inspect the event.
`)
	textOut := string(runControlText(t, "automation", "test", "--file", path).ok(t))
	assert.Contains(t, textOut, "webhook event (skipped by local test)")

	tests := rowsOf(t, runControl(t, "automation", "test", "--file", path).Data(t), "tests")
	require.Len(t, tests, 2)
	for _, entry := range tests {
		assert.Equal(t, "skipped", entry["answer"])
		assert.Equal(t, "webhook event (skipped by local test)", entry["failure"])
	}
}

func TestAutomationRelayRequiresBearerPrefix(t *testing.T) {
	const (
		workerID     = "worker-relay-auth"
		automationID = "auto-relay-auth"
		eventID      = "event-relay-auth"
		secretToken  = "relay-ingress-secret"
	)
	_, keys := sharedHarnessCompositeKeypair(t)
	hub := startOfflineWebhookHub(t, workerID, keys)
	pinWorkerKeys(t, hub.url, workerID, keys)

	t.Setenv("LEAPMUX_TEST_RELAY_TOKEN", secretToken)
	out := newLineSink()
	errOut := newLineSink()
	cancel, exit := executeLive(t, strings.NewReader(""), out, errOut,
		"automation", "relay",
		"--worker", workerID,
		"--automation", automationID,
		"--event", eventID,
		"--listen", "127.0.0.1:0",
		"--ingress-token-env", "LEAPMUX_TEST_RELAY_TOKEN",
	)
	defer func() {
		cancel()
		assert.Zero(t, testutil.Receive(t, exit, "relay exited cleanly"))
	}()
	line := receive(t, testutil.DeadlineContext(t), out.lines)
	addr, ok := strings.CutPrefix(line, "Webhook relay listening on ")
	require.True(t, ok, "unexpected relay startup line: %q", line)
	addr = strings.TrimSpace(addr)

	postWithAuth := func(authHeader string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/", bytes.NewReader([]byte(`{"ok":true}`)))
		require.NoError(t, err)
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}

	assert.Equal(t, http.StatusUnauthorized, postWithAuth(secretToken), "raw token without Bearer prefix must be rejected")
	assert.Equal(t, http.StatusAccepted, postWithAuth("Bearer "+secretToken))
}

func TestAutomationEventsJSON_ExplicitHasSecretOnlyForWebhook(t *testing.T) {
	t.Parallel()
	spec := &v1.AutomationSpec{
		Events: []*v1.AutomationEvent{
			{
				EventId: "ev-hook",
				Title:   "Hook",
				Kind: &v1.AutomationEvent_Webhook{
					Webhook: &v1.AutomationWebhook{Mode: v1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_MAILBOX},
				},
			},
			{
				EventId: "ev-time",
				Title:   "Cron",
				Kind: &v1.AutomationEvent_Time{
					Time: &v1.AutomationSchedule{Expression: "0 * * * *", TimeZone: "UTC"},
				},
			},
		},
	}
	level := &v1.Automation{
		Events: []*v1.AutomationEventState{
			{
				EventId: "ev-hook",
				Kind: &v1.AutomationEventState_Webhook{
					Webhook: &v1.AutomationWebhookState{HasSecret: false},
				},
			},
			{EventId: "ev-time"},
		},
	}
	events := automationEventsOf(level, spec)
	require.Len(t, events, 2)

	hookRaw, err := json.Marshal(events[0])
	require.NoError(t, err)
	var hookObj map[string]any
	require.NoError(t, json.Unmarshal(hookRaw, &hookObj))
	val, present := hookObj["has_secret"]
	assert.True(t, present, "webhook event must serialize has_secret even when false")
	assert.Equal(t, false, val)

	timeRaw, err := json.Marshal(events[1])
	require.NoError(t, err)
	var timeObj map[string]any
	require.NoError(t, json.Unmarshal(timeRaw, &timeObj))
	_, present = timeObj["has_secret"]
	assert.False(t, present, "non-webhook event must omit has_secret")
}
