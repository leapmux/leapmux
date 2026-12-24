package zcode

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// zcodeBuiltinZAIAccountConfig holds the Z.ai account rules of an installed release, with
// the model lists that the release ships.
const zcodeBuiltinZAIAccountConfig = `{
  "revision":30,
  "config":{"providerConfigRules":{"providerRules":[
    {"providerId":"account:zai-individual-coding-plan","config":{"access":{"type":"zhipu-account","accountType":"zai","mode":"individual-coding-plan"},"builtinModelIds":["GLM-5.3","GLM-5.3-Flash"]}},
    {"providerId":"account:zai-team-coding-plan","config":{"access":{"type":"zhipu-account","accountType":"zai","mode":"team-coding-plan"},"builtinModelIds":["GLM-5.3","GLM-5.3-Flash"]}},
    {"providerId":"account:zai-start-plan","config":{"access":{"type":"zhipu-account","accountType":"zai","mode":"start-plan"},"builtinModelIds":["GLM-5.3-Flash","GLM-5.2","GLM-5-Turbo"]}}
  ]}}
}`

// zcodeBuiltinConfigAtRevision returns zcodeBuiltinZAIAccountConfig with its
// revision field replaced by revision.
func zcodeBuiltinConfigAtRevision(revision int64) string {
	return strings.Replace(zcodeBuiltinZAIAccountConfig, `"revision":30`, `"revision":`+strconv.FormatInt(revision, 10), 1)
}

// zcodeTestRelease writes content as an installed zcode-builtin.json and loads it,
// so a test states exactly the account rules it needs.
func zcodeTestRelease(t *testing.T, content string) (zcodeBuiltinProviderFile, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "zcode-builtin.json")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	release, basedOn, err := loadZCodeBuiltinProviderFile(path)
	require.NoError(t, err)
	return release, basedOn
}

// zcodeTestBindings binds the account plans of catalog against the release in content
// and the credential store in credentials.
func zcodeTestBindings(t *testing.T, catalog zcodeCatalog, content string, credentials zcodeCredentials) []zcodeAccountBinding {
	t.Helper()
	release, _ := zcodeTestRelease(t, content)
	bindings, err := catalog.accountProviderBindings(release.Config.ProviderConfigRules.ProviderRules, credentials, nil)
	require.NoError(t, err)
	return bindings
}

// zcodeTestAccountPayload builds the account snapshot of catalog against the release in
// content, with no credential store and the Start Plan entitlements in startPlans.
func zcodeTestAccountPayload(t *testing.T, catalog zcodeCatalog, content string, startPlans map[string]zcodeAccountEntitlement) zcodeAccountProviderPayload {
	t.Helper()
	release, basedOn := zcodeTestRelease(t, content)
	bindings, err := catalog.accountProviderBindings(release.Config.ProviderConfigRules.ProviderRules, zcodeCredentials{}, nil)
	require.NoError(t, err)
	return newZCodeAccountProviderPayload(bindings, basedOn, "leapmux-agent", startPlans)
}

// zcodeTestAccountBridge records the account bridge of catalog against the release in
// content, as an accepted account snapshot does.
func zcodeTestAccountBridge(t *testing.T, catalog *zcodeCatalog, content string) {
	t.Helper()
	catalog.recordAccountBridge(zcodeTestBindings(t, *catalog, content, zcodeCredentials{}))
}

// zcodeTestCredentialSecret is the secret of every test credential store.
const zcodeTestCredentialSecret = "leapmux-test-secret"

// zcodeTestCredentialGetenv supplies the test secret as ZCODE_CREDENTIAL_SECRET.
func zcodeTestCredentialGetenv(name string) string {
	if name == zcodeCredentialSecretEnv {
		return zcodeTestCredentialSecret
	}
	return ""
}

// zcodeTestEncryptCredential encrypts plain as ZCode's legacy v1 credential cipher does.
func zcodeTestEncryptCredential(t *testing.T, key [sha256.Size]byte, plain string) string {
	t.Helper()
	return zcodeCredentialCipherPrefix + zcodeTestSealAESGCM(t, key, plain)
}

// zcodeTestEncryptV2Credential encrypts plain as ZCode 3.18+'s v2 credential cipher does.
func zcodeTestEncryptV2Credential(t *testing.T, key [sha256.Size]byte, source, plain string) string {
	t.Helper()
	return zcodeCredentialV2Prefix + source + ":" + zcodeKeyFingerprint(key) + ":" + zcodeTestSealAESGCM(t, key, plain)
}

func zcodeTestSealAESGCM(t *testing.T, key [sha256.Size]byte, plain string) string {
	t.Helper()
	iv := make([]byte, zcodeCredentialIVBytes)
	_, err := rand.Read(iv)
	require.NoError(t, err)
	block, err := aes.NewCipher(key[:])
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)
	sealed := gcm.Seal(nil, iv, []byte(plain), nil)
	ciphertext, tag := sealed[:len(sealed)-zcodeCredentialTagBytes], sealed[len(sealed)-zcodeCredentialTagBytes:]
	encode := base64.RawURLEncoding.EncodeToString
	return encode(iv) + "." + encode(tag) + "." + encode(ciphertext)
}

// zcodeTestCredentialStore writes values, encrypted, into a credential store under a
// new home directory, and opens it with the test secret.
func zcodeTestCredentialStore(t *testing.T, values map[string]string) zcodeCredentialStore {
	t.Helper()
	store := newZCodeCredentialStore(t.TempDir(), zcodeTestCredentialGetenv)
	key := sha256.Sum256([]byte(zcodeTestCredentialSecret))
	encrypted := map[string]string{}
	for k, value := range values {
		encrypted[k] = zcodeTestEncryptCredential(t, key, value)
	}
	data, err := json.Marshal(encrypted)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(store.path), 0o700))
	require.NoError(t, os.WriteFile(store.path, data, 0o600))
	return store
}

// zcodeTestReadCredentials reads a test credential store.
func zcodeTestReadCredentials(t *testing.T, store zcodeCredentialStore) zcodeCredentials {
	t.Helper()
	credentials, err := store.readContext(t.Context())
	require.NoError(t, err)
	return credentials
}

// zcodeTestUserInfo is the stored profile of a signed-in Z.ai account: the raw
// profile of the Z.ai user API, which the desktop stores for Z.ai.
func zcodeTestUserInfo(id string) string {
	return `{"email":"u@example.com","name":"User","user_id":"` + id + `"}`
}

// zcodeOfflineTransport fails the test on any request, so a test agent can never reach
// ZCode's billing API.
type zcodeOfflineTransport struct{ t *testing.T }

func (o zcodeOfflineTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	o.t.Errorf("a test agent sent a request to %s", req.URL.Redacted())
	return nil, errors.New("the test agent is offline")
}

// zcodeTestStartPlanServer is a billing/balance endpoint over TLS. It returns the
// server and the client that trusts it, with the redirect policy of production.
func zcodeTestStartPlanServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *http.Client) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	return server, newZCodeStartPlanHTTPClient(server.Client().Transport)
}

// seedZCodeAccountStateForTests binds the agent's catalog against the Z.ai release and
// the agent's credential store, and records the result as an accepted account
// snapshot, as pushAccountProviderConfig does.
func seedZCodeAccountStateForTests(t *testing.T, a *Agent) {
	t.Helper()
	credentials, err := a.credentials.readContext(t.Context())
	require.NoError(t, err)
	bindings := zcodeTestBindings(t, a.catalog, zcodeBuiltinZAIAccountConfig, credentials)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	a.catalog.recordAccountBridge(bindings)
	entitlements := map[string]zcodeAccountEntitlement{}
	for _, binding := range bindings {
		if binding.rule.isStartPlan() {
			require.NotEmpty(t, binding.rule.Config.BuiltinModelIDs)
			entitlements[binding.legacyID] = zcodeAvailable(binding.rule.Config.BuiltinModelIDs...)
		}
	}
	a.account = newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: bindings}, entitlements, a.Clock().Now())
}

// zcodeRecordedStdin is the stdin a test agent writes its requests to.
//
// A real pipe is not needed and a nil one would panic: an event handler can start an
// RPC of its own (a finished turn re-reads the session's usage), so the frames have
// to land somewhere. They are kept, so a test can assert on what was SENT.
type zcodeRecordedStdin struct {
	mu     sync.Mutex
	frames [][]byte
}

func (w *zcodeRecordedStdin) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.frames = append(w.frames, append([]byte(nil), p...))
	return len(p), nil
}

func (w *zcodeRecordedStdin) Close() error { return nil }

// zcodeRespondToRequestsForTest answers selected requests before their writes return.
// A nil response leaves the request for cancellation during test cleanup.
func zcodeRespondToRequestsForTest(t *testing.T, a *Agent, respond func(zcodeSentRequest) json.RawMessage) {
	t.Helper()
	a.SetStdinForTest(agenttest.NopStdin(agenttest.WriterFunc(func(raw []byte) (int, error) {
		var request zcodeSentRequest
		if err := json.Unmarshal(raw, &request); err != nil {
			return 0, err
		}
		if response := respond(request); response != nil {
			a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, request), response))
		}
		return len(raw), nil
	})))
}

// Frames returns every line written to stdin, in order.
func (w *zcodeRecordedStdin) Frames() [][]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([][]byte(nil), w.frames...)
}

// Requests decodes the frames as request envelopes, so a test can assert which
// method was called with which params.
func (w *zcodeRecordedStdin) Requests(t *testing.T) []zcodeSentRequest {
	t.Helper()
	out := []zcodeSentRequest{}
	for _, frame := range w.Frames() {
		var req zcodeSentRequest
		if json.Unmarshal(frame, &req) != nil {
			continue
		}
		out = append(out, req)
	}
	return out
}

// RequestsFor returns the requests for one method. It takes no *testing.T, so a
// responder goroutine can read it while the test runs.
func (w *zcodeRecordedStdin) RequestsFor(method string) []zcodeSentRequest {
	out := []zcodeSentRequest{}
	for _, frame := range w.Frames() {
		var req zcodeSentRequest
		if json.Unmarshal(frame, &req) != nil {
			continue
		}
		if req.Method == method {
			out = append(out, req)
		}
	}
	return out
}

// zcodeAwaitReplies waits until stdin holds n frames and returns them decoded. A
// reply that the agent sends from a goroutine of its own needs it.
func zcodeAwaitReplies(t *testing.T, stdin *zcodeRecordedStdin, n int) []zcodeSentRequest {
	t.Helper()
	require.Eventually(t, func() bool { return len(stdin.Frames()) >= n }, 30*time.Second, time.Millisecond)
	requests := stdin.Requests(t)
	require.Len(t, requests, n)
	return requests
}

// zcodeSentRequest is a frame LeapMux wrote, in either direction: a request of our
// own (method + params) or a reply to a server request (id + result).
type zcodeSentRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *zcodeError     `json:"error"`
}

// newZCodeTestAgent builds a Agent with no process behind it.
//
// Every handler under test is fed through HandleOutput or called directly, so no
// child process is needed -- and none is started, which keeps the suite free of the
// ZCode installation the launch resolver looks for. The context is live so a code
// path that consults a.ctx does not read a nil channel.
func newZCodeTestAgent(t *testing.T, sink agent.ProviderServices) *Agent {
	t.Helper()
	return newZCodeTestAgentWithStdin(t, sink, &zcodeRecordedStdin{})
}

func newZCodeTestAgentWithStdin(t *testing.T, sink agent.ProviderServices, stdin *zcodeRecordedStdin) *Agent {
	t.Helper()
	return newZCodeTestAgentWithClock(t, sink, stdin, nil)
}

// newZCodeTestAgentWithClock builds a test agent whose timers run on clock. A nil
// clock selects the real one.
func newZCodeTestAgentWithClock(t *testing.T, sink agent.ProviderServices, stdin *zcodeRecordedStdin, clock quartz.Clock) *Agent {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	// A handler may start an RPC whose reply never comes (nothing answers this
	// stdin). Cancelling at cleanup unblocks that goroutine instead of leaving it
	// parked on the API timeout for the rest of the run.
	t.Cleanup(cancel)
	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
			AgentID:     "test-agent",
			Ctx:         ctx,
			Cancel:      cancel,
			ProcessDone: make(chan struct{}),
			Stdin:       stdin,
			Clock:       clock,
		}),
		sink:          sink,
		workingDir:    "/tmp/zcode-workspace",
		workspace:     zcodeWorkspaceFor("/tmp/zcode-workspace"),
		sessionID:     "sess-1",
		mode:          contracts.ZCodeDefaultMode,
		identity:      zcodeClientIdentity{appVersion: zcodeUnknownAppVersion, deviceMid: "00000000-0000-4000-8000-000000000000"},
		startPlanHTTP: newZCodeStartPlanHTTPClient(zcodeOfflineTransport{t: t}),
		projectTokens: newZCodeProjectTokenClient(newZCodeStartPlanHTTPClient(zcodeOfflineTransport{t: t}),
			zcodeProductionAccountEndpoints, quartz.NewReal(), func() float64 { return 0 }),
		toolInvocations: map[string]*zcodeToolInvocation{},
		pendingControls: map[string]*pendingControl{},
	}
	a.sink = agent.DecorateProviderServices(agent.NewModelProgressResetSink(a.sink), func(direct agent.ProviderServices) agent.ProviderServices {
		return zcodeProgressSink{ProviderServices: direct}
	})
	// Suppress automatic replay scheduling: tests that need replay call
	// replayZCodeEvents directly.
	a.replayScheduler = func(func()) {}
	a.sink.UpdateSessionID(a.sessionID)
	return a
}

// zcodeEventLine renders one session/event notification exactly as the app-server
// sends it: the envelope flat inside `params`, with no wrapper object.
func zcodeEventLine(t *testing.T, seq int64, eventType string, payload string) []byte {
	t.Helper()
	body := map[string]any{
		"eventId":   "evt",
		"sessionId": "sess-1",
		"seq":       seq,
		"type":      eventType,
	}
	if payload != "" {
		body["payload"] = json.RawMessage(payload)
	}
	params, err := json.Marshal(body)
	assert.NoError(t, err)
	line, err := json.Marshal(map[string]any{
		"method": NotifySessionEvent,
		"params": json.RawMessage(params),
	})
	assert.NoError(t, err)
	return line
}

// zcodeTurnEventLine renders one session/event notification that identifies its turn,
// as the app-server does for every event the turn owns. An empty turnID renders
// an event that identifies no turn.
func zcodeTurnEventLine(t *testing.T, seq int64, turnID, eventType, payload string) []byte {
	return zcodeTurnEventLineForSession(t, "sess-1", seq, turnID, eventType, payload)
}

func zcodeTurnEventLineForSession(t *testing.T, sessionID string, seq int64, turnID, eventType, payload string) []byte {
	t.Helper()
	body := map[string]any{
		"eventId":   "evt",
		"sessionId": sessionID,
		"seq":       seq,
		"type":      eventType,
	}
	if turnID != "" {
		body["turnId"] = turnID
	}
	if payload != "" {
		body["payload"] = json.RawMessage(payload)
	}
	params, err := json.Marshal(body)
	assert.NoError(t, err)
	line, err := json.Marshal(map[string]any{
		"method": NotifySessionEvent,
		"params": json.RawMessage(params),
	})
	assert.NoError(t, err)
	return line
}

// zcodeStartTestTurn feeds a turn.started for a test that drives turn-scoped
// events without building the line itself. Sequence 0 keeps the line out of the
// test's own sequence.
func zcodeStartTestTurn(t *testing.T, a *Agent, payload string) {
	t.Helper()
	a.HandleOutput(zcodeEventLine(t, 0, contracts.ZCodeEventTurnStarted, payload))
}

// zcodeOwnTestTool attributes a hand-seeded tool call to the agent's sole turn
// owner, as a tool event would.
func zcodeOwnTestTool(t *testing.T, a *Agent, toolCallID string) {
	t.Helper()
	a.Mu.Lock()
	defer a.Mu.Unlock()
	zcodeOwnTestToolLocked(t, a, toolCallID)
}

func zcodeOwnTestToolLocked(t *testing.T, a *Agent, toolCallID string) {
	t.Helper()
	var sole *zcodeTurnState
	for _, turn := range a.turns {
		if turn.settled {
			continue
		}
		require.Nil(t, sole, "the test must hold exactly one unsettled turn")
		sole = turn
	}
	require.NotNil(t, sole, "zcodeStartTestTurn first")
	invocation := a.toolInvocations[toolCallID]
	require.NotNil(t, invocation)
	invocation.spanID, invocation.nativeCallID, invocation.owner = toolCallID, toolCallID, sole
	if sole.invocationsByNativeID == nil {
		sole.invocationsByNativeID = make(map[string]map[string]*zcodeToolInvocation)
	}
	sole.invocationsByNativeID[toolCallID] = map[string]*zcodeToolInvocation{"": invocation}
	sole.toolInvocationIDs[toolCallID] = struct{}{}
}

// zcodeSeedTestTurn records a turn owner directly, with none of the
// publications a turn.started event makes. A test that asserts exactly which
// frames publish needs its owner seeded this way.
func zcodeSeedTestTurn(t *testing.T, a *Agent, background bool) {
	t.Helper()
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if a.turns == nil {
		a.turns = make(map[string]*zcodeTurnState)
	}
	a.turnGeneration++
	turn := &zcodeTurnState{
		id:                fmt.Sprintf("#turn-%d", a.turnGeneration),
		generation:        a.turnGeneration,
		background:        background,
		contentByScope:    map[string]*zcodeScopeContent{},
		toolInvocationIDs: map[string]struct{}{},
	}
	if !background {
		a.foregroundTurnID = turn.id
	}
	a.turns[turn.id] = turn
	a.refreshTurnActiveLocked()
}

// zcodeFetchedEvent renders one event as a session/events response carries it:
// the bare envelope, with no notification wrapper.
func zcodeFetchedEvent(t *testing.T, seq int64, eventType, payload string) json.RawMessage {
	t.Helper()
	body := map[string]any{
		"eventId":   "evt",
		"sessionId": "sess-1",
		"seq":       seq,
		"type":      eventType,
	}
	if payload != "" {
		body["payload"] = json.RawMessage(payload)
	}
	raw, err := json.Marshal(body)
	assert.NoError(t, err)
	return raw
}

// zcodeEventsReply renders one session/events response: the events a fetch
// returns beside the sequence its range covers.
func zcodeEventsReply(t *testing.T, eventSeq int64, events ...json.RawMessage) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"eventSeq": eventSeq, "events": events})
	assert.NoError(t, err)
	return raw
}

// zcodeStateLine renders one top-level state.updated notification.
func zcodeStateLine(t *testing.T, scope, reason, patch string) []byte {
	t.Helper()
	line, err := json.Marshal(map[string]any{
		"method": contracts.ZCodeMethodStateUpdated,
		"params": map[string]any{
			"scope":     scope,
			"sessionId": "sess-1",
			"revision":  7,
			"reason":    reason,
			"patch":     json.RawMessage(patch),
		},
	})
	require.NoError(t, err)
	return line
}

// zcodeReplyLine is one app-server response, keyed by the request id LeapMux minted.
func zcodeReplyLine(t *testing.T, id int64, result json.RawMessage) []byte {
	t.Helper()
	if len(result) == 0 {
		result = json.RawMessage(`{}`)
	}
	line, err := json.Marshal(map[string]any{"id": id, "result": result})
	assert.NoError(t, err)
	return line
}

// zcodeErrorReplyLine is one app-server error response, keyed by the request id
// LeapMux minted.
func zcodeErrorReplyLine(t *testing.T, id int64, code int, message string) []byte {
	t.Helper()
	line, err := json.Marshal(map[string]any{
		"id":    id,
		"error": map[string]any{"code": code, "message": message},
	})
	assert.NoError(t, err)
	return line
}

// zcodeTestRPCTimeout limits an RPC that the test EXPECTS an answer for. It is a
// backstop only: a reply that never arrives fails the test in seconds, instead of
// parking the run until the package timeout.
const zcodeTestRPCTimeout = 5 * time.Second

// zcodeCancelPromptness limits the waits that assert a cancellation ENDED
// credential work or a shared call. It must stay well below
// zcodeProjectTokenTimeout: the work's own timeout would otherwise satisfy the
// wait and hide a cancellation that never happened.
const zcodeCancelPromptness = 5 * time.Second

// answerZCodeRequest replies to the next request for method with result.
//
// The reply goes out from a separate goroutine, because the RPC blocks the test
// goroutine until the reply lands. Each call waits for its OWN method, so a test
// prepares every answer of a multi-step exchange before it starts the exchange.
func answerZCodeRequest(t *testing.T, a *Agent, stdin *zcodeRecordedStdin, method, result string) {
	t.Helper()
	go func() {
		req := waitZCodeRequest(t, stdin, method)
		a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, req), json.RawMessage(result)))
	}()
}

// refuseZCodeRequest answers the next request for method with an app-server error.
func refuseZCodeRequest(t *testing.T, a *Agent, stdin *zcodeRecordedStdin, method string, code int, message string) {
	t.Helper()
	go func() {
		req := waitZCodeRequest(t, stdin, method)
		a.HandleOutput(zcodeErrorReplyLine(t, zcodeSentRequestID(t, req), code, message))
	}()
}

// waitZCodeRequest waits until stdin holds a request for method (or any request
// when method is empty). The setters block until a reply arrives, so the test
// answers on this goroutine after this returns.
func waitZCodeRequest(t *testing.T, stdin *zcodeRecordedStdin, method string) zcodeSentRequest {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, req := range stdin.Requests(t) {
			if method == "" || req.Method == method {
				return req
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for a %s request", method)
	return zcodeSentRequest{}
}

func zcodeSentRequestID(t *testing.T, req zcodeSentRequest) int64 {
	t.Helper()
	var id int64
	assert.NoError(t, json.Unmarshal(req.ID, &id))
	return id
}

// zcodeTestCatalog builds a catalog from an inline configuration, so a test states
// exactly the providers and models it needs.
func zcodeTestCatalog(t *testing.T, configJSON string) zcodeCatalog {
	t.Helper()
	var cfg zcodeConfigFile
	require.NoError(t, json.Unmarshal([]byte(configJSON), &cfg))
	catalog, _ := buildZCodeCatalog(cfg)
	return catalog
}

// zcodeTwoProviderConfig is the configuration most tests use: one enabled provider
// with a reasoning-capable text model and a model that reads images and PDFs, and
// one disabled provider that still holds a key.
const zcodeTwoProviderConfig = `{
  "provider": {
    "builtin:zai": {
      "name": "Z.ai",
      "kind": "openai-compatible",
      "source": "builtin",
      "enabled": true,
      "options": {"apiKey": "zai-key", "baseURL": "https://api.z.ai/v1"},
      "models": {
        "GLM-5.3": {
          "name": "GLM-5.3",
          "reasoning": {"enabled": true, "variants": ["low", "high", "max"], "defaultVariant": "high"},
          "limit": {"context": 200000, "output": 32000},
          "modalities": {"input": ["text"], "output": ["text"]}
        },
        "GLM-5.3-Flash": {
          "name": "GLM-5.3 Flash",
          "limit": {"context": 128000, "output": 16000},
          "modalities": {"input": ["text", "image", "pdf"], "output": ["text"]}
        }
      }
    },
    "acme": {
      "name": "Acme",
      "kind": "anthropic",
      "source": "custom",
      "options": {"apiKey": "acme-key"},
      "models": {"acme-1": {"name": "Acme One"}}
    }
  }
}`

// zcodeTestInvocationLocked selects an unambiguous native call for assertions.
// The caller holds a.Mu.
func zcodeTestInvocationLocked(a *Agent, nativeID string) *zcodeToolInvocation {
	var found *zcodeToolInvocation
	for _, invocation := range a.toolInvocations {
		if invocation.nativeCallID == nativeID {
			if found != nil {
				panic("test call ID is ambiguous")
			}
			found = invocation
		}
	}
	return found
}

func zcodeTestSpanID(t *testing.T, sink interface {
	Messages() []agenttest.Message
	ChildAgentIDs() []string
	Child(string) *agenttest.Sink
}, nativeID string) string {
	t.Helper()
	messages := sink.Messages()
	for _, child := range sink.ChildAgentIDs() {
		messages = append(messages, sink.Child(child).Messages()...)
	}
	found := ""
	for _, row := range messages {
		ref, valid := zcodeToolReferenceFrom(row.Content)
		if !valid || ref.ToolCallID != nativeID || row.SpanID == "" {
			continue
		}
		if found != "" {
			require.Equal(t, found, row.SpanID, "the native test ID must be unambiguous")
		}
		found = row.SpanID
	}
	require.NotEmpty(t, found, "the tool must publish a row before its span is inspected")
	return found
}

func zcodeTestSubagentKey(t *testing.T, a *Agent, nativeID string) string {
	t.Helper()
	spanID := a.zcodeSpanForNativeCall(nativeID)
	require.NotEmpty(t, spanID)
	return a.zcodeSubagentRegistryKey(spanID)
}

func zcodeSettingsRequestIdentityForTest(a *Agent) zcodeSettingsRequestIdentity {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.captureZCodeSettingsRequestLocked()
}

// zcodeRecordRequestRepliesWithoutState keeps wire assertions independent of cancellation.
func zcodeRecordRequestRepliesWithoutState(t *testing.T, a *Agent, stdin *zcodeRecordedStdin) {
	t.Helper()
	zcodeRespondToRequestsForTest(t, a, func(request zcodeSentRequest) json.RawMessage {
		raw, err := json.Marshal(request)
		require.NoError(t, err)
		_, err = stdin.Write(raw)
		require.NoError(t, err)
		a.HandleOutput(zcodeErrorReplyLine(t, zcodeSentRequestID(t, request), -32603, "native refusal"))
		return nil
	})
}

func zcodeRememberControlForTest(t *testing.T, a *Agent, requestID string) {
	t.Helper()
	params, err := json.Marshal(map[string]string{"requestId": requestID, "toolName": "Bash"})
	require.NoError(t, err)
	a.handlePermissionRequest(json.RawMessage(`"native-wire"`), params)
}

func (a *Agent) handlePermissionRequest(id, params json.RawMessage) {
	a.zcodePermissionHandler(id, params)()
}

func zcodeTestReceive[T any](t *testing.T, channel <-chan T) T {
	t.Helper()
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	select {
	case value := <-channel:
		return value
	case <-ctx.Done():
		t.Fatal("the expected test operation did not finish")
		var zero T
		return zero
	}
}

func (a *Agent) pendingZCodeControlPayload(requestID string) json.RawMessage {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if record := a.pendingControls[requestID]; record != nil {
		return append(json.RawMessage(nil), record.payload...)
	}
	return nil
}
