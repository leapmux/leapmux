package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/hub/captcha"
	"github.com/leapmux/leapmux/internal/hub/ratelimit"
	"github.com/leapmux/leapmux/internal/hub/service"
)

// fakeAdminHub answers the admin RPCs one `control admin ...` verb makes,
// and records what the verb sent.
//
// Several rules the CLI holds are observable only ACROSS the dial: a verb
// that refuses a write before sending it, one that collapses N calls into
// one, and one that reads a value out of a reply instead of asking for it
// again. A flag-level test cannot tell any of those apart from a verb that
// simply failed to connect, so those tests run against this hub.
type fakeAdminHub struct {
	leapmuxv1connect.UnimplementedAdminSettingsServiceHandler
	leapmuxv1connect.UnimplementedAdminUserServiceHandler
	leapmuxv1connect.UnimplementedAdminIdPServiceHandler
	leapmuxv1connect.UnimplementedAdminWorkerServiceHandler

	mu sync.Mutex
	// versionHandler serves the public build endpoint when a test needs it.
	versionHandler http.HandlerFunc

	// values and descriptors answer ListSettings.
	values      []*leapmuxv1.SettingValue
	descriptors []*leapmuxv1.SettingDescriptor
	// restart makes UpdateSettings and ResetSettings report every written
	// key as restart-class.
	restart bool
	// restartKeys, when non-nil, replaces restart: UpdateSettings and
	// ResetSettings report exactly these keys as restart-class, whatever the
	// request wrote.
	restartKeys []string
	// rewriteValues, when set, rewrites the values that UpdateSettings and
	// ResetSettings answer, so a test can send a reply of the wrong length.
	rewriteValues func([]*leapmuxv1.SettingValue) []*leapmuxv1.SettingValue
	// listPage is the page that every listing RPC answers with. nil sends
	// no page at all.
	listPage *leapmuxv1.PageResponse
	// onDeregisterWorker answers DeregisterWorker of the admin service.
	onDeregisterWorker func(*leapmuxv1.AdminWorkerServiceDeregisterWorkerRequest) error
	// resetErr, when set, refuses ResetSettings.
	resetErr error
	// resetPasswordErr, when set, refuses ResetPassword.
	resetPasswordErr error
	// lockedOutUsers is what RemoveOAuthProvider reports: how many
	// accounts lost their last login method with the provider.
	lockedOutUsers int64

	listCalls        int
	updatedMany      []*leapmuxv1.UpdateSettingsRequest
	updatedUsers     []*leapmuxv1.UpdateUserRequest
	resetKeys        [][]string
	setAdmin         []*leapmuxv1.SetUserAdminRequest
	resetPasswords   []*leapmuxv1.ResetPasswordRequest
	issuedTokens     []*leapmuxv1.IssueAPITokenRequest
	removedProviders []*leapmuxv1.RemoveOAuthProviderRequest
	listRequests     []proto.Message
}

func (h *fakeAdminHub) ListSettings(
	context.Context, *leapmuxv1.ListSettingsRequest,
) (*leapmuxv1.ListSettingsResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.listCalls++
	return &leapmuxv1.ListSettingsResponse{
		Descriptors: h.descriptors,
		Values:      h.values,
	}, nil
}

func (h *fakeAdminHub) UpdateSettings(
	_ context.Context, req *leapmuxv1.UpdateSettingsRequest,
) (*leapmuxv1.UpdateSettingsResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.updatedMany = append(h.updatedMany, req)
	resp := &leapmuxv1.UpdateSettingsResponse{}
	for _, w := range req.GetWrites() {
		resp.Values = append(resp.Values, &leapmuxv1.SettingValue{Key: w.GetKey(), EffectiveJson: w.GetPartialJson()})
		if h.restart {
			resp.RestartKeys = append(resp.RestartKeys, w.GetKey())
		}
	}
	if h.restartKeys != nil {
		resp.RestartKeys = h.restartKeys
	}
	if h.rewriteValues != nil {
		resp.Values = h.rewriteValues(resp.Values)
	}
	return resp, nil
}

func (h *fakeAdminHub) ResetSettings(
	_ context.Context, req *leapmuxv1.ResetSettingsRequest,
) (*leapmuxv1.ResetSettingsResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.resetKeys = append(h.resetKeys, req.GetKeys())
	if h.resetErr != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, h.resetErr.Error()).WithCause(h.resetErr)
	}
	resp := &leapmuxv1.ResetSettingsResponse{}
	for _, key := range req.GetKeys() {
		resp.Values = append(resp.Values, &leapmuxv1.SettingValue{Key: key})
		if h.restart {
			resp.RestartKeys = append(resp.RestartKeys, key)
		}
	}
	if h.restartKeys != nil {
		resp.RestartKeys = h.restartKeys
	}
	if h.rewriteValues != nil {
		resp.Values = h.rewriteValues(resp.Values)
	}
	return resp, nil
}

// The four listing handlers below record the request and answer with one row
// and listPage. A test reads the page and the owner filter that the verb sent,
// and the next cursor that the verb printed.
func (h *fakeAdminHub) ListUsers(
	_ context.Context, req *leapmuxv1.ListUsersRequest,
) (*leapmuxv1.ListUsersResponse, error) {
	h.recordList(req)
	users := []*leapmuxv1.AdminUser{{Id: "u-1", Username: "amy"}}
	if prefix := req.GetIdPrefix(); prefix != "" && !strings.HasPrefix(users[0].GetId(), prefix) {
		users = nil
	}
	return &leapmuxv1.ListUsersResponse{
		Users: users,
		Page:  h.listPage,
	}, nil
}

func (h *fakeAdminHub) ListAPITokens(
	_ context.Context, req *leapmuxv1.ListAPITokensRequest,
) (*leapmuxv1.ListAPITokensResponse, error) {
	h.recordList(req)
	tokens := []*leapmuxv1.AdminAPIToken{{Id: "t-1", UserId: "u-1"}}
	if prefix := req.GetIdPrefix(); prefix != "" && !strings.HasPrefix(tokens[0].GetId(), prefix) {
		tokens = nil
	}
	return &leapmuxv1.ListAPITokensResponse{
		Tokens: tokens,
		Page:   h.listPage,
	}, nil
}

func (h *fakeAdminHub) ListDelegationTokens(
	_ context.Context, req *leapmuxv1.ListDelegationTokensRequest,
) (*leapmuxv1.ListDelegationTokensResponse, error) {
	h.recordList(req)
	tokens := []*leapmuxv1.AdminDelegationToken{{Id: "d-1", UserId: "u-1"}}
	if prefix := req.GetIdPrefix(); prefix != "" && !strings.HasPrefix(tokens[0].GetId(), prefix) {
		tokens = nil
	}
	return &leapmuxv1.ListDelegationTokensResponse{
		Tokens: tokens,
		Page:   h.listPage,
	}, nil
}

func (h *fakeAdminHub) ListWorkers(
	_ context.Context, req *leapmuxv1.AdminWorkerServiceListWorkersRequest,
) (*leapmuxv1.AdminWorkerServiceListWorkersResponse, error) {
	h.recordList(req)
	workers := []*leapmuxv1.AdminWorker{{Id: "w-1", RegisteredBy: "u-1"}}
	if prefix := req.GetIdPrefix(); prefix != "" && !strings.HasPrefix(workers[0].GetId(), prefix) {
		workers = nil
	}
	return &leapmuxv1.AdminWorkerServiceListWorkersResponse{
		Workers: workers,
		Page:    h.listPage,
	}, nil
}

func (h *fakeAdminHub) ListOAuthProviders(
	_ context.Context, req *leapmuxv1.ListOAuthProvidersRequest,
) (*leapmuxv1.ListOAuthProvidersResponse, error) {
	h.recordList(req)
	providers := []*leapmuxv1.AdminOAuthProvider{{Id: "prov-1", ProviderType: "github", Enabled: true}}
	if prefix := req.GetIdPrefix(); prefix != "" && !strings.HasPrefix(providers[0].GetId(), prefix) {
		providers = nil
	}
	return &leapmuxv1.ListOAuthProvidersResponse{
		Providers: providers,
	}, nil
}

func (h *fakeAdminHub) recordList(req proto.Message) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.listRequests = append(h.listRequests, req)
}

func (h *fakeAdminHub) UpdateUser(
	_ context.Context, req *leapmuxv1.UpdateUserRequest,
) (*leapmuxv1.UpdateUserResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.updatedUsers = append(h.updatedUsers, req)
	return &leapmuxv1.UpdateUserResponse{User: &leapmuxv1.AdminUser{Id: "u-7", Username: "amy"}}, nil
}

func (h *fakeAdminHub) SetUserAdmin(
	_ context.Context, req *leapmuxv1.SetUserAdminRequest,
) (*leapmuxv1.SetUserAdminResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.setAdmin = append(h.setAdmin, req)
	return &leapmuxv1.SetUserAdminResponse{
		User: &leapmuxv1.AdminUser{Id: "u-1", Username: req.GetUser().GetUsername(), IsAdmin: req.GetIsAdmin()},
	}, nil
}

// ResetPassword answers with the SUBJECT, in the shape the hub does: it
// fills the handle the caller did not send and leaves the one it did.
//
// The unsent handle is the point. A caller that resets by username holds no
// user id and a caller that resets by id holds no username, so the verb can
// print both only by reading them out of this reply. A verb that echoed its
// own request would print an empty string for one of them, and this stub is
// what makes that visible.
func (h *fakeAdminHub) ResetPassword(
	_ context.Context, req *leapmuxv1.ResetPasswordRequest,
) (*leapmuxv1.ResetPasswordResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.resetPasswords = append(h.resetPasswords, req)
	if h.resetPasswordErr != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, h.resetPasswordErr.Error()).WithCause(h.resetPasswordErr)
	}
	userID, username := req.GetUser().GetId(), req.GetUser().GetUsername()
	if userID == "" {
		userID = "u-7"
	}
	if username == "" {
		username = "amy"
	}
	// The two counts differ, so a verb that prints one under the other
	// key fails instead of matching by luck.
	return &leapmuxv1.ResetPasswordResponse{
		UserId: userID, Username: username,
		ApiTokensRevoked: 4, DelegationTokensRevoked: 2,
	}, nil
}

func (h *fakeAdminHub) IssueAPIToken(
	_ context.Context, req *leapmuxv1.IssueAPITokenRequest,
) (*leapmuxv1.IssueAPITokenResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.issuedTokens = append(h.issuedTokens, req)
	return &leapmuxv1.IssueAPITokenResponse{
		TokenId: "t-1", AccessToken: "lmx_a_x", RefreshToken: "lmx_r_x",
	}, nil
}

func (h *fakeAdminHub) RemoveOAuthProvider(
	_ context.Context, req *leapmuxv1.RemoveOAuthProviderRequest,
) (*leapmuxv1.RemoveOAuthProviderResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.removedProviders = append(h.removedProviders, req)
	return &leapmuxv1.RemoveOAuthProviderResponse{
		LockedOutUsers: h.lockedOutUsers,
	}, nil
}

// The takers below read a recording and clear it, so a test that runs two
// verbs reads each one's calls without holding the lock itself.
func (h *fakeAdminHub) takeUpdatesMany() []*leapmuxv1.UpdateSettingsRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.updatedMany
	h.updatedMany = nil
	return out
}

func (h *fakeAdminHub) takeResets() [][]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.resetKeys
	h.resetKeys = nil
	return out
}

func (h *fakeAdminHub) takeUpdatedUsers() []*leapmuxv1.UpdateUserRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.updatedUsers
	h.updatedUsers = nil
	return out
}

func (h *fakeAdminHub) takeSetAdmin() []*leapmuxv1.SetUserAdminRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.setAdmin
	h.setAdmin = nil
	return out
}

func (h *fakeAdminHub) takeResetPasswords() []*leapmuxv1.ResetPasswordRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.resetPasswords
	h.resetPasswords = nil
	return out
}

func (h *fakeAdminHub) takeIssuedTokens() []*leapmuxv1.IssueAPITokenRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.issuedTokens
	h.issuedTokens = nil
	return out
}

func (h *fakeAdminHub) takeRemovedProviders() []*leapmuxv1.RemoveOAuthProviderRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.removedProviders
	h.removedProviders = nil
	return out
}

func (h *fakeAdminHub) takeListRequests() []proto.Message {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.listRequests
	h.listRequests = nil
	return out
}

func (h *fakeAdminHub) listCallCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.listCalls
}

func (h *fakeAdminHub) DeregisterWorker(_ context.Context, req *leapmuxv1.AdminWorkerServiceDeregisterWorkerRequest) (*leapmuxv1.AdminWorkerServiceDeregisterWorkerResponse, error) {
	if err := h.onDeregisterWorker(req); err != nil {
		return nil, err
	}
	return &leapmuxv1.AdminWorkerServiceDeregisterWorkerResponse{}, nil
}

// startAdminHub serves hub over httptest and returns its --hub value.
//
// The credential directory points at an empty temporary one, so the lookup
// finds no credential and the verb runs anonymously — which is what
// requireAdminClient does against a solo hub.
func startAdminHub(t *testing.T, hub *fakeAdminHub) string {
	t.Helper()
	isolateCLIEnv(t)
	t.Setenv("LEAPMUX_CONTROL_SOCK", "")

	mux := http.NewServeMux()
	if hub.versionHandler != nil {
		mux.HandleFunc("/version", hub.versionHandler)
	}
	server := connect.NewServer()
	leapmuxv1connect.RegisterAdminSettingsServiceHandler(server, hub)
	leapmuxv1connect.RegisterAdminUserServiceHandler(server, hub)
	leapmuxv1connect.RegisterAdminIdPServiceHandler(server, hub)
	leapmuxv1connect.RegisterAdminWorkerServiceHandler(server, hub)
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(0))

	srv := hubtransporttest.NewServer(t, mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// settingValue builds one ListSettings row.
func settingValue(key, effectiveJSON string, secretSet map[string]bool) *leapmuxv1.SettingValue {
	return &leapmuxv1.SettingValue{Key: key, EffectiveJson: effectiveJSON, SecretSet: secretSet}
}

// captchaHubValues builds a whole captcha configuration: the selection, the
// enable switch, and one empty row for each provider.
//
// A row in `rows` replaces the empty one for the same key, so a test states
// only the provider it configures and inherits the rest. Turnstile used to
// be a required parameter and recaptcha_v3 a hardcoded empty row, which
// left the second provider unreachable to a test that needed it configured.
func captchaHubValues(selected, altchaJSON string, rows ...*leapmuxv1.SettingValue) []*leapmuxv1.SettingValue {
	values := []*leapmuxv1.SettingValue{
		settingValue(captcha.CaptchaEnabledKey.Name(), "true", nil),
		settingValue(captcha.CaptchaSelectedKey.Name(), `"`+selected+`"`, nil),
		settingValue(captcha.AltchaKey.Name(), altchaJSON, map[string]bool{"hmac_key": true}),
		settingValue(captcha.RecaptchaV3Key.Name(), "{}", nil),
		settingValue(captcha.TurnstileKey.Name(), "{}", nil),
	}
	for _, row := range rows {
		replaced := false
		for i, v := range values {
			if v.GetKey() == row.GetKey() {
				values[i], replaced = row, true
				break
			}
		}
		// A row for a key the base set does not hold still reaches the hub,
		// so a caller that adds one is not silently ignored.
		if !replaced {
			values = append(values, row)
		}
	}
	return values
}

// captchaSetDoc runs `captcha set` with args and returns the partial
// document that the ONE UpdateSettings write carries for key.
//
// The single-request check is part of the contract, not scaffolding: every
// key a `captcha set` invocation touches travels together, so the hub runs
// the cross-key rules once over the whole result.
func captchaSetDoc(t *testing.T, hub *fakeAdminHub, url, key string, args ...string) map[string]any {
	t.Helper()
	runControl(t, append([]string{"admin", "captcha", "set", "--hub", url}, args...)...).ok(t)
	writes := hub.takeUpdatesMany()
	require.Len(t, writes, 1, "every key travels in ONE UpdateSettings")
	return writeFor(t, writes[0], key)
}

// envelopeData decodes the `data` half of a JSON envelope.
func envelopeData(t *testing.T, out []byte) map[string]any {
	t.Helper()
	var env struct {
		Data  map[string]any `json:"data"`
		Error map[string]any `json:"error"`
	}
	require.NoError(t, json.Unmarshal(out, &env), "stdout: %s", out)
	require.Empty(t, env.Error, "the verb reported an error")
	return env.Data
}

// envelopeError decodes the `error` half of a JSON envelope. The sibling of
// envelopeData: a refused verb states a stable CODE that an operator's
// script branches on, so a test reads that field rather than searching the
// whole envelope for the text.
func envelopeError(t *testing.T, out []byte) map[string]any {
	t.Helper()
	var env struct {
		Error map[string]any `json:"error"`
	}
	// Decoding the WHOLE buffer also pins that the verb wrote exactly one
	// envelope: a second concatenated object fails here.
	require.NoError(t, json.Unmarshal(out, &env), "stdout: %s", out)
	require.NotEmpty(t, env.Error, "the verb reported no error")
	return env.Error
}

// writeFor returns the partial document that req carries for key.
func writeFor(t *testing.T, req *leapmuxv1.UpdateSettingsRequest, key string) map[string]any {
	t.Helper()
	for _, w := range req.GetWrites() {
		if w.GetKey() != key {
			continue
		}
		var doc map[string]any
		require.NoError(t, json.Unmarshal([]byte(w.GetPartialJson()), &doc))
		return doc
	}
	t.Fatalf("no write for %q", key)
	return nil
}

// The write's own reply states the propagation class, so `settings set`
// must not ask for it again. Reading it back through a second ListSettings
// serialized every registered key to learn one boolean.
func TestAdminSettingsSet_ReportsThePropagationWithoutASecondRead(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "settings", "set", "--hub", url, "theme", `"dark"`).ok(t)

	data := envelopeData(t, out)
	assert.Equal(t, "hot", data["propagation"])
	require.Contains(t, data, "note_hot", "a hot key must say when the running hub applies the value")
	assert.NotContains(t, data, "note_restart")
	assert.Contains(t, data["note_hot"], "at once")
	assert.Contains(t, data["note_hot"], "30-second",
		"an out-of-band write to the shared database lags by the snapshot TTL")

	updates := hub.takeUpdatesMany()
	require.Len(t, updates, 1)
	assert.Equal(t, []*leapmuxv1.SettingWrite{{Key: "theme", PartialJson: `"dark"`}}, updates[0].GetWrites(),
		"one write that carries the value in the public half")
	assert.Zero(t, hub.listCallCount(), "the propagation class rides the write's reply, so no listing is needed")
}

func TestAdminSettingsSet_ReportsARestartClassKey(t *testing.T) {
	hub := &fakeAdminHub{restart: true}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "settings", "set", "--hub", url, "listen_addr", `":8080"`).ok(t)

	data := envelopeData(t, out)
	assert.Equal(t, "restart", data["propagation"])
	assert.Contains(t, data, "note_restart")
	assert.NotContains(t, data, "note_hot", "a restart-class key must not claim the value is already live")
}

// The restart class belongs to the key that the verb wrote. A reply that
// lists a different key as restart-class says nothing about this one, so the
// verb reports this key as hot. A verb that tested "any restart key at all"
// would tell the operator to restart for nothing.
func TestAdminSettingsSet_IgnoresTheRestartClassOfAnotherKey(t *testing.T) {
	hub := &fakeAdminHub{restartKeys: []string{"listen_addr"}}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "settings", "set", "--hub", url, "theme", `"dark"`).ok(t)

	data := envelopeData(t, out)
	assert.Equal(t, "hot", data["propagation"], "only the written key's own class counts")
	assert.Contains(t, data, "note_hot")
	assert.NotContains(t, data, "note_restart")
}

// `settings set-secret` sends its document in the SECRET half of one write,
// and leaves the public half empty. Only the secret half makes the hub
// require at least one secret field, which is the rule that keeps this verb
// from rewriting a public field such as the SMTP host.
func TestAdminSettingsSetSecret_SendsTheDocumentInTheSecretHalf(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "settings", "set-secret", "--hub", url, "smtp", `{"password":"hunter2"}`).ok(t)

	updates := hub.takeUpdatesMany()
	require.Len(t, updates, 1)
	assert.Equal(t, []*leapmuxv1.SettingWrite{{Key: "smtp", SecretPartialJson: `{"password":"hunter2"}`}},
		updates[0].GetWrites(), "one write that carries the document in the secret half only")

	data := envelopeData(t, out)
	assert.Equal(t, "smtp", data["key"], "the verb prints the value that the hub answers")
	assert.NotContains(t, string(out), "hunter2", "the verb prints the hub's reply, never its own request")
	assert.Equal(t, "hot", data["propagation"], "a write states when the running hub applies it")
	assert.Contains(t, data, "note_hot")
}

// `settings reset KEY` resets that one key in one ResetSettings call, and
// prints the value that the hub answers for it.
func TestAdminSettingsReset_ResetsTheOneKey(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "settings", "reset", "--hub", url, "theme").ok(t)

	assert.Equal(t, [][]string{{"theme"}}, hub.takeResets())
	data := envelopeData(t, out)
	assert.Equal(t, "theme", data["key"])
	assert.Equal(t, "hot", data["propagation"])
	assert.Contains(t, data, "note_hot")
	assert.NotContains(t, data, "note_restart")
}

// A reset of a restart-class key is stored at once, but the running hub keeps
// its previous value until it restarts, so the reply must say so, exactly as
// `settings set` does.
func TestAdminSettingsReset_ReportsARestartClassKey(t *testing.T) {
	hub := &fakeAdminHub{restart: true}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "settings", "reset", "--hub", url, "queue_budget").ok(t)

	data := envelopeData(t, out)
	assert.Equal(t, "restart", data["propagation"])
	assert.Contains(t, data, "note_restart")
	assert.NotContains(t, data, "note_hot", "a restart-class key must not claim the reset is already live")
}

// The restart class belongs to the key that the verb reset. A reply that lists
// a different key as restart-class says nothing about this one.
func TestAdminSettingsReset_IgnoresTheRestartClassOfAnotherKey(t *testing.T) {
	hub := &fakeAdminHub{restartKeys: []string{"queue_budget"}}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "settings", "reset", "--hub", url, "theme").ok(t)

	data := envelopeData(t, out)
	assert.Equal(t, "hot", data["propagation"], "only the reset key's own class counts")
	assert.NotContains(t, data, "note_restart")
}

// `rate-limit reset <operation>` resets the settings key of that operation
// alone, and prints the value that the hub answers for it.
func TestAdminRateLimitReset_ResetsTheKeyOfTheOperation(t *testing.T) {
	key, err := rateLimitOperation("elevation")
	require.NoError(t, err)
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "rate-limit", "reset", "elevation", "--hub", url).ok(t)

	assert.Equal(t, [][]string{{key}}, hub.takeResets())
	assert.Equal(t, key, envelopeData(t, out)["key"])
}

// The hub answers one value for each key that a request lists, so a reply
// with any other count is a hub fault. Every verb that writes or resets ONE
// key must report that fault as an internal failure. It must not print a
// value for the wrong key, and it must not panic on an empty reply.
func TestAdminSingleKeyVerbs_RefuseAReplyWithTheWrongValueCount(t *testing.T) {
	verbs := []struct {
		name string
		args []string
	}{
		{"settings set", []string{"admin", "settings", "set", "theme", `"dark"`}},
		{"settings set-secret", []string{"admin", "settings", "set-secret", "smtp", `{"password":"x"}`}},
		{"settings reset", []string{"admin", "settings", "reset", "theme"}},
		{"rate-limit set", []string{"admin", "rate-limit", "set", "elevation", "--window", "120"}},
		{"rate-limit reset", []string{"admin", "rate-limit", "reset", "elevation"}},
	}
	replies := []struct {
		name    string
		rewrite func([]*leapmuxv1.SettingValue) []*leapmuxv1.SettingValue
		count   int
	}{
		{"no value", func([]*leapmuxv1.SettingValue) []*leapmuxv1.SettingValue { return nil }, 0},
		{"two values", func(values []*leapmuxv1.SettingValue) []*leapmuxv1.SettingValue {
			return append(values, &leapmuxv1.SettingValue{Key: "another_key"})
		}, 2},
	}
	for _, verb := range verbs {
		for _, reply := range replies {
			t.Run(verb.name+"/"+reply.name, func(t *testing.T) {
				hub := &fakeAdminHub{rewriteValues: reply.rewrite}
				url := startAdminHub(t, hub)

				out := runControl(t, append(verb.args, "--hub", url)...).failed(t)

				envErr := envelopeError(t, out)
				assert.Equal(t, "internal", envErr["code"])
				assert.Contains(t, envErr["message"],
					fmt.Sprintf("the Hub answered %d setting values for one key", reply.count))
				assert.NotContains(t, string(out), "another_key", "a value for another key must never print")
			})
		}
	}
}

// A listing verb sends --limit and --cursor in the page of its request, and
// prints the next cursor from the page of the reply. The cursor lives in a
// nested message, so a verb that read it from anywhere else printed an empty
// cursor, and an operator could never reach the second page.
func TestAdminUserList_SendsThePageAndPrintsTheNextCursor(t *testing.T) {
	hub := &fakeAdminHub{listPage: &leapmuxv1.PageResponse{NextCursor: "c2"}}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "user", "list", "--hub", url, "--limit", "7", "--cursor", "c1", "--query", "am").ok(t)

	data := envelopeData(t, out)
	assert.Equal(t, "c2", data["next_cursor"])
	users, ok := data["users"].([]any)
	require.True(t, ok, "users must print as a list: %v", data["users"])
	assert.Len(t, users, 1)

	requests := hub.takeListRequests()
	require.Len(t, requests, 1)
	req, ok := requests[0].(*leapmuxv1.ListUsersRequest)
	require.True(t, ok, "unexpected request type %T", requests[0])
	assert.EqualValues(t, 7, req.GetPage().GetLimit())
	assert.Equal(t, "c1", req.GetPage().GetCursor())
	assert.Equal(t, "am", req.GetQuery())
}

// A reply with no page message reads as the last page. The verb still prints
// the next_cursor field, empty, which tells a script that the listing ended.
// Without flags the verb sends the default limit and no cursor.
func TestAdminUserList_PrintsAnEmptyCursorAfterTheLastPage(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "user", "list", "--hub", url).ok(t)

	data := envelopeData(t, out)
	require.Contains(t, data, "next_cursor", "an absent key reads as a verb that does not page")
	assert.Equal(t, "", data["next_cursor"])

	requests := hub.takeListRequests()
	require.Len(t, requests, 1)
	req, ok := requests[0].(*leapmuxv1.ListUsersRequest)
	require.True(t, ok, "unexpected request type %T", requests[0])
	assert.EqualValues(t, contracts.DefaultPageLimit, req.GetPage().GetLimit())
	assert.Empty(t, req.GetPage().GetCursor())
}

// Each listing that takes the optional owner filter sends it as the hub's
// user selector. Neither flag sends no selector, which lists every owner.
// Either flag sends a selector over that one handle. An empty selector would
// differ from an absent one on the wire, so the test tells them apart.
func TestAdminOwnerFilteredLists_SendTheOwnerSelector(t *testing.T) {
	type ownerFilteredRequest interface {
		GetUser() *leapmuxv1.UserSelector
		GetPage() *leapmuxv1.PageRequest
	}
	verbs := []struct {
		name string
		path []string
	}{
		{"api-token list", []string{"admin", "api-token", "list"}},
		{"delegation-token list", []string{"admin", "delegation-token", "list"}},
		{"worker list", []string{"admin", "worker", "list"}},
	}
	filters := []struct {
		name     string
		args     []string
		id       string
		username string
	}{
		{"neither flag", nil, "", ""},
		{"user id", []string{"--user", "id:usr_1"}, "usr_1", ""},
		{"username", []string{"--user", "amy"}, "", "amy"},
	}
	for _, verb := range verbs {
		for _, filter := range filters {
			t.Run(verb.name+"/"+filter.name, func(t *testing.T) {
				hub := &fakeAdminHub{listPage: &leapmuxv1.PageResponse{NextCursor: "next"}}
				url := startAdminHub(t, hub)

				args := append(append(slices.Clip(verb.path), "--hub", url), filter.args...)
				out := runControl(t, args...).ok(t)
				assert.Equal(t, "next", envelopeData(t, out)["next_cursor"])

				requests := hub.takeListRequests()
				require.Len(t, requests, 1)
				req, ok := requests[0].(ownerFilteredRequest)
				require.True(t, ok, "unexpected request type %T", requests[0])
				assert.EqualValues(t, contracts.DefaultPageLimit, req.GetPage().GetLimit())
				if filter.id == "" && filter.username == "" {
					assert.Nil(t, req.GetUser(), "neither flag must send no selector, which lists every owner")
					return
				}
				require.NotNil(t, req.GetUser())
				assert.Equal(t, filter.id, req.GetUser().GetId())
				assert.Equal(t, filter.username, req.GetUser().GetUsername())
			})
		}
	}
}

// `settings list` and `settings get` must point at the verb that can
// actually write a key the cross-key rules tie to another key. Printing the
// hub's summary verbatim sent an operator to `settings set captcha.selected`,
// which the hub refuses until the provider's row is complete -- and only
// `captcha set` writes both halves in one transaction.
func TestAdminSettingsList_DescribesAKeyWithItsDomainVerb(t *testing.T) {
	hub := &fakeAdminHub{
		values: []*leapmuxv1.SettingValue{
			settingValue(captcha.CaptchaSelectedKey.Name(), `"altcha"`, nil),
			settingValue("public_url", `"https://hub.example"`, nil),
		},
		descriptors: []*leapmuxv1.SettingDescriptor{
			{Key: captcha.CaptchaSelectedKey.Name(), Summary: "the active captcha provider alias"},
			{Key: "public_url", Summary: "the public origin"},
		},
	}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "settings", "list", "--hub", url).ok(t)

	var env struct {
		Data struct {
			Settings []map[string]any `json:"settings"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(out, &env))
	require.Len(t, env.Data.Settings, 2)
	assert.Equal(t, "the active captcha provider alias (prefer `leapmux admin captcha ...`)",
		env.Data.Settings[0]["description"])
	assert.Equal(t, "the public origin", env.Data.Settings[1]["description"],
		"a key with no domain verb keeps the hub's own summary")
}

// `captcha set` must refuse a provider whose stored row lacks a half that
// this invocation does not supply. The hub refuses the same state through
// its cross-key rule, but it answers with the settings KEY rather than with
// the flags to add, and only after the write travelled.
func TestAdminCaptchaSet_RefusesAProviderWithNoStoredCredentials(t *testing.T) {
	hub := &fakeAdminHub{values: captchaHubValues("altcha", `{"algorithm":"PBKDF2/SHA-256"}`,
		settingValue(captcha.TurnstileKey.Name(), "{}", nil))}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "captcha", "set", "--hub", url, "--provider", "turnstile").failed(t)

	assert.Contains(t, string(out), "turnstile has no stored site key and secret")
	assert.Contains(t, string(out), "--site-key and --secret")
	assert.Empty(t, hub.takeUpdatesMany(), "the refusal must come before the write, not from the hub")
}

// The refusal states only the half that is MISSING: a stored site key beside
// a passed secret is a complete row.
func TestAdminCaptchaSet_NamesOnlyTheMissingHalf(t *testing.T) {
	hub := &fakeAdminHub{values: captchaHubValues("altcha", "{}",
		settingValue(captcha.TurnstileKey.Name(), `{"site_key":"stored"}`, nil))}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "captcha", "set", "--hub", url, "--provider", "turnstile").failed(t)
	assert.Contains(t, string(out), "turnstile has no stored secret; pass --secret")
	assert.NotContains(t, string(out), "site key", "the stored half must not appear in the refusal")
}

// The other half of the rule: a provider whose row is complete activates,
// so an operator can select an already-configured provider with no flags.
func TestAdminCaptchaSet_ActivatesAProviderWhoseRowIsComplete(t *testing.T) {
	hub := &fakeAdminHub{values: captchaHubValues("altcha", "{}",
		settingValue(captcha.TurnstileKey.Name(), `{"site_key":"stored"}`, map[string]bool{"secret_key": true}))}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "captcha", "set", "--hub", url, "--provider", "turnstile").ok(t)

	data := envelopeData(t, out)
	assert.Equal(t, "turnstile", data["provider"])
	assert.Equal(t, true, data["activated"])
	require.Len(t, hub.takeUpdatesMany(), 1, "every key travels in ONE UpdateSettings")
}

// readCaptchaState must ask whether ANY secret field is stored, because
// each provider uses its own: ALTCHA signs with `hmac_key` and the
// external providers verify with `secret_key`. Reading one hardcoded name
// reported ALTCHA as unconfigured whatever it held.
func TestReadCaptchaState_ReportsEachProvidersOwnSecretField(t *testing.T) {
	hub := &fakeAdminHub{values: captchaHubValues("altcha", `{"algorithm":"SCRYPT"}`,
		settingValue(captcha.TurnstileKey.Name(), `{"site_key":"k"}`, map[string]bool{"secret_key": true}))}
	url := startAdminHub(t, hub)

	c, err := control.NewClientOrAnonymous(url)
	require.NoError(t, err)
	state, err := readCaptchaState(t.Context(), c)
	require.NoError(t, err)

	assert.True(t, state.secretSet[captcha.AltchaKey.Name()], "ALTCHA stores its signing key as hmac_key")
	assert.True(t, state.secretSet[captcha.TurnstileKey.Name()], "Turnstile stores its API secret as secret_key")
	assert.False(t, state.secretSet[captcha.RecaptchaV3Key.Name()], "an empty row holds no secret")
	assert.True(t, state.siteKeySet[captcha.TurnstileKey.Name()])
	assert.Equal(t, "SCRYPT", state.altchaAlgorithm, "the stored family decides what a passed 0 restores")
	assert.Equal(t, captcha.ProviderAltcha, state.selected)
}

// A tuning flag passed as 0 restores the default of the family in place,
// not the literal 0 — which the key's own range check refuses with a
// message about the value rather than about the flag.
func TestAdminCaptchaSet_SubstitutesTheFamilyDefaultForAPassedZero(t *testing.T) {
	hub := &fakeAdminHub{values: captchaHubValues("altcha", `{"algorithm":"SCRYPT"}`)}
	url := startAdminHub(t, hub)

	doc := captchaSetDoc(t, hub, url, captcha.AltchaKey.Name(), "--cost", "0", "--parallelism", "0")

	family, err := captcha.DefaultAltchaSettingsFor("SCRYPT")
	require.NoError(t, err)
	assert.EqualValues(t, family.Cost, doc["cost"], "SCRYPT's own default cost, not 0")
	assert.EqualValues(t, family.Parallelism, doc["parallelism"])
}

// The family comes from --algorithm when the same invocation passes it, so
// `--algorithm ARGON2ID --memory-cost 0` restores ARGON2ID's memory cost
// and not the stored family's.
func TestAdminCaptchaSet_TakesTheFamilyFromThePassedAlgorithm(t *testing.T) {
	hub := &fakeAdminHub{values: captchaHubValues("altcha", `{"algorithm":"SCRYPT"}`)}
	url := startAdminHub(t, hub)

	doc := captchaSetDoc(t, hub, url, captcha.AltchaKey.Name(), "--algorithm", "ARGON2ID", "--memory-cost", "0")

	family, err := captcha.DefaultAltchaSettingsFor("ARGON2ID")
	require.NoError(t, err)
	assert.EqualValues(t, family.MemoryCost, doc["memory_cost"])
}

// The CLI stores a non-zero value verbatim, or the substitution would
// overwrite every tuning an operator makes.
func TestAdminCaptchaSet_KeepsANonZeroTuningValue(t *testing.T) {
	hub := &fakeAdminHub{values: captchaHubValues("altcha", `{"algorithm":"SCRYPT"}`)}
	url := startAdminHub(t, hub)

	doc := captchaSetDoc(t, hub, url, captcha.AltchaKey.Name(), "--cost", "4096")
	assert.EqualValues(t, 4096, doc["cost"])
}

// --expires differs from its ALTCHA siblings: it restores a FIXED default
// (DefaultAltchaSettings) rather than the default of the family the
// invocation leaves in place. That is only correct while no family sets an
// expiry of its own, so the loop states that condition. A family that ever
// does makes the fixed lookup in newAdminCaptchaSet wrong, and this fails
// then rather than storing another family's expiry in silence.
//
// The substitution itself is not decoration: the key refuses anything
// outside 60..86400 seconds, so a stored 0 comes back as a complaint about
// the value rather than about the flag.
func TestAdminCaptchaSet_ExpiresPassedAsZeroRestoresTheFixedDefault(t *testing.T) {
	fixed := captcha.DefaultAltchaSettings().ChallengeExpirySeconds
	for _, algorithm := range captcha.SupportedAltchaAlgorithms() {
		family, err := captcha.DefaultAltchaSettingsFor(algorithm)
		require.NoError(t, err)
		require.Equalf(t, fixed, family.ChallengeExpirySeconds,
			"%s carries its own challenge expiry, so --expires 0 must take the FAMILY default", algorithm)
	}

	hub := &fakeAdminHub{values: captchaHubValues("altcha", `{"algorithm":"SCRYPT"}`)}
	url := startAdminHub(t, hub)

	doc := captchaSetDoc(t, hub, url, captcha.AltchaKey.Name(), "--expires", "0")
	assert.EqualValues(t, fixed, doc["challenge_expiry_seconds"], "0 restores the default; it is never stored")
}

// The other half: the CLI stores a non-zero expiry verbatim, or the
// substitution would overwrite every expiry an operator sets.
func TestAdminCaptchaSet_KeepsANonZeroExpires(t *testing.T) {
	require.NotEqualValues(t, 3600, captcha.DefaultAltchaSettings().ChallengeExpirySeconds,
		"the value under test must differ from the default, or a substitution would pass unseen")

	hub := &fakeAdminHub{values: captchaHubValues("altcha", `{"algorithm":"SCRYPT"}`)}
	url := startAdminHub(t, hub)

	doc := captchaSetDoc(t, hub, url, captcha.AltchaKey.Name(), "--expires", "3600")
	assert.EqualValues(t, 3600, doc["challenge_expiry_seconds"])
}

// --min-score is the recaptcha_v3 twin of --expires: a passed 0 restores
// the FIXED default, because recaptcha_v3 has no families to take one
// from. The key refuses a score outside (0, 1], so a stored 0 refuses the
// write with a complaint about the value.
//
// The stored row holds both credentials, so this invocation tunes the
// score alone and the completeness check has nothing to refuse.
func TestAdminCaptchaSet_MinScorePassedAsZeroRestoresTheFixedDefault(t *testing.T) {
	hub := &fakeAdminHub{values: captchaHubValues("altcha", "{}",
		settingValue(captcha.RecaptchaV3Key.Name(), `{"site_key":"stored"}`, map[string]bool{"secret_key": true}))}
	url := startAdminHub(t, hub)

	doc := captchaSetDoc(t, hub, url, captcha.RecaptchaV3Key.Name(),
		"--provider", "recaptcha_v3", "--min-score", "0")
	assert.EqualValues(t, captcha.DefaultRecaptchaV3Settings().MinScore, doc["min_score"],
		"0 restores Google's documented default; it is never stored")
}

// A non-zero score is stored verbatim. 0.7 is the threshold an operator
// raises to under attack, and a substitution here would silently return
// the site to the default.
func TestAdminCaptchaSet_KeepsANonZeroMinScore(t *testing.T) {
	require.NotEqual(t, 0.7, captcha.DefaultRecaptchaV3Settings().MinScore,
		"the value under test must differ from the default, or a substitution would pass unseen")

	hub := &fakeAdminHub{values: captchaHubValues("altcha", "{}",
		settingValue(captcha.RecaptchaV3Key.Name(), `{"site_key":"stored"}`, map[string]bool{"secret_key": true}))}
	url := startAdminHub(t, hub)

	doc := captchaSetDoc(t, hub, url, captcha.RecaptchaV3Key.Name(),
		"--provider", "recaptcha_v3", "--min-score", "0.7")
	assert.EqualValues(t, 0.7, doc["min_score"])
}

// The provider-foreign refusal covers the HUB-RESOLVED target too, not only
// an explicit --provider. Enforcing it in one of two mutually exclusive
// branches left the rule with no single statement.
func TestAdminCaptchaSet_RefusesAForeignFlagAgainstTheResolvedTarget(t *testing.T) {
	hub := &fakeAdminHub{values: captchaHubValues("turnstile", "{}",
		settingValue(captcha.TurnstileKey.Name(), `{"site_key":"k"}`, map[string]bool{"secret_key": true}))}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "captcha", "set", "--hub", url, "--cost", "5").failed(t)

	assert.Contains(t, string(out), "--cost applies only to altcha")
	assert.Contains(t, string(out), "the target provider is turnstile")
	assert.Empty(t, hub.takeUpdatesMany(), "a foreign flag must reach no key at all")
}

// `captcha reset` clears every key in ONE transaction. The loop it replaced
// destroyed the selection and two provider rows before a refusal on the
// next key answered that it had reset nothing.
func TestAdminCaptchaReset_ClearsEveryKeyInOneCall(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "captcha", "reset", "--hub", url).ok(t)

	data := envelopeData(t, out)
	assert.ElementsMatch(t, captchaSettingKeys(), data["reset"])

	resets := hub.takeResets()
	require.Len(t, resets, 1, "one request, so no key order can leave an illegal intermediate state")
	assert.ElementsMatch(t, captchaSettingKeys(), resets[0])
	assert.Zero(t, hub.listCallCount(), "resetting every key needs no pre-read")
}

// Resetting the SELECTED external provider's row alone would leave a
// selection whose row holds no keys, so the selection joins the same
// request. A provider that is not selected takes its row alone.
func TestAdminCaptchaReset_OneProviderCarriesTheSelectionWhenItIsSelected(t *testing.T) {
	hub := &fakeAdminHub{values: captchaHubValues("turnstile", "{}",
		settingValue(captcha.TurnstileKey.Name(), `{"site_key":"k"}`, map[string]bool{"secret_key": true}))}
	url := startAdminHub(t, hub)

	runControl(t, "admin", "captcha", "reset", "--hub", url, "--provider", "turnstile").ok(t)
	resets := hub.takeResets()
	require.Len(t, resets, 1)
	assert.ElementsMatch(t,
		[]string{captcha.CaptchaSelectedKey.Name(), captcha.TurnstileKey.Name()}, resets[0])

	runControl(t, "admin", "captcha", "reset", "--hub", url, "--provider", "recaptcha_v3").ok(t)
	resets = hub.takeResets()
	require.Len(t, resets, 1)
	assert.Equal(t, []string{captcha.RecaptchaV3Key.Name()}, resets[0],
		"an unselected provider's row cannot make the selection illegal")
}

// A refused reset must leave nothing behind. One request means the hub
// either clears the whole set or none of it, and the CLI must not fall back
// to clearing the keys one at a time.
func TestAdminCaptchaReset_ARefusalClearsNothing(t *testing.T) {
	hub := &fakeAdminHub{resetErr: errors.New("cross rule refused")}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "captcha", "reset", "--hub", url).failed(t)

	envErr := envelopeError(t, out)
	assert.Equal(t, "invalid_argument", envErr["code"], "the hub's own code reaches the operator")
	assert.Contains(t, envErr["message"], "cross rule refused")
	assert.Len(t, hub.takeResets(), 1, "a refusal must not fall back to a per-key sequence")
}

// A field passed as 0 restores the operation's catalogue default, the same
// escape every captcha tuning flag gives.
func TestAdminRateLimitSet_SubstitutesTheCatalogueDefaultForAPassedZero(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	runControl(t, "admin", "rate-limit", "set", "elevation", "--hub", url, "--max-attempts", "0", "--window", "0").ok(t)

	def, ok := ratelimit.DefaultLimits(ratelimit.OpElevation)
	require.True(t, ok)
	updates := hub.takeUpdatesMany()
	require.Len(t, updates, 1)
	require.Len(t, updates[0].GetWrites(), 1)
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(updates[0].GetWrites()[0].GetPartialJson()), &doc))
	assert.EqualValues(t, def.MaxAttempts, doc["max_attempts"])
	assert.EqualValues(t, def.WindowSeconds, doc["window_seconds"])
	assert.NotContains(t, doc, "enabled", "`rate-limit enable|disable` owns the switch")
}

// Removing your OWN administrator access needs --force, and the hub can
// enforce that only when the flag reaches the request.
func TestAdminUserSetAdmin_CarriesForceToTheHub(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	runControl(t, "admin", "user", "revoke-admin", "amy", "--hub", url, "--force").ok(t)
	runControl(t, "admin", "user", "revoke-admin", "amy", "--hub", url).ok(t)

	calls := hub.takeSetAdmin()
	require.Len(t, calls, 2)
	assert.True(t, calls[0].GetForce())
	assert.False(t, calls[1].GetForce(), "the flag is not set by default")
}

// `user update` reads its <user> argument LAST, after it builds the request,
// so the selector must still reach that request. A verb that read the
// selector before the check would send none, and the hub would refuse every
// update.
func TestAdminUserUpdate_CarriesTheSelectorToTheHub(t *testing.T) {
	for _, tc := range []struct {
		name string
		user string
		want *leapmuxv1.UserSelector
	}{
		{"by id", "id:u-7", service.SelectUserByID("u-7")},
		{"by username", "amy", service.SelectUserByUsername("amy")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub := &fakeAdminHub{}
			url := startAdminHub(t, hub)

			runControl(t, "admin", "user", "update", tc.user, "--hub", url, "--display-name", "Amy").ok(t)

			calls := hub.takeUpdatedUsers()
			require.Len(t, calls, 1)
			assert.True(t, proto.Equal(tc.want, calls[0].GetUser()), "got %v", calls[0].GetUser())
			assert.Equal(t, "Amy", calls[0].GetDisplayName())
		})
	}
}

// `user reset-password` prints four fields, and the reply is the ONLY
// source for three of them. The CLI holds just the handle the operator
// typed, so the other handle comes back from the hub; and the two revoked
// counts exist nowhere on this side at all. A reset fences every bearer
// token the account holds, so an operator who cannot see those counts has
// no stated cause for the integrations that stop working afterwards.
func TestAdminUserResetPassword_ReportsTheSubjectAndTheRevokedCounts(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "user", "reset-password", "id:u-7", "--hub", url, "--password", "s3cr3t").ok(t)

	data := envelopeData(t, out)
	assert.Equal(t, "u-7", data["user_id"])
	assert.Equal(t, "amy", data["username"],
		"the username comes back from the hub; a caller that addressed the user by id never had it")
	assert.EqualValues(t, 4, data["api_tokens_revoked"])
	assert.EqualValues(t, 2, data["delegation_tokens_revoked"])

	// The request half: the selector and the new password must travel, or
	// the hub resets nothing and the counts above describe no work.
	calls := hub.takeResetPasswords()
	require.Len(t, calls, 1)
	assert.Equal(t, "u-7", calls[0].GetUser().GetId())
	assert.Empty(t, calls[0].GetUser().GetUsername(), "the operator addressed the user by id")
	assert.Equal(t, "s3cr3t", calls[0].GetPassword())
}

// The mirror case over the other handle. Addressing the user by name is
// what an operator does at a support desk, and the user id in the reply is
// the handle every following verb takes.
func TestAdminUserResetPassword_ReportsTheUserIDWhenAddressedByUsername(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "user", "reset-password", "amy", "--hub", url, "--password", "s3cr3t").ok(t)

	data := envelopeData(t, out)
	assert.Equal(t, "u-7", data["user_id"],
		"the user id comes back from the hub; a caller that addressed the user by name never had it")
	assert.Equal(t, "amy", data["username"])

	calls := hub.takeResetPasswords()
	require.Len(t, calls, 1)
	assert.Equal(t, "amy", calls[0].GetUser().GetUsername())
	assert.Empty(t, calls[0].GetUser().GetId())
}

// A hub that refuses the reset must reach the operator with the hub's own
// code and reason. invalid_argument says that the call landed and the hub
// refused the value; unavailable would say that the call never landed. The
// two demand different next steps.
func TestAdminUserResetPassword_ARefusalCarriesTheHubsCode(t *testing.T) {
	hub := &fakeAdminHub{resetPasswordErr: errors.New("password does not meet the policy")}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "user", "reset-password", "id:u-7", "--hub", url, "--password", "short").failed(t)

	envErr := envelopeError(t, out)
	assert.Equal(t, "invalid_argument", envErr["code"])
	assert.Contains(t, envErr["message"], "password does not meet the policy",
		"the hub's reason is the actionable half; the CLI only frames it")
	require.Len(t, hub.takeResetPasswords(), 1, "the refusal came from the hub, so the call travelled")
}

// The pre-dial half of this verb -- the <user> check that must answer
// before the password prompt -- is pinned by
// TestAdminUserResetPassword_RefusesAnEmptyUserBeforeItPrompts, which needs
// no hub because the <user> check runs before requireAdminClient.

// Removing a provider that is the last login method of an account needs
// --force, and the hub can enforce that only when the flag reaches the
// request. Without the flag the operator has no way past the refusal
// except the offline `leapmux recover`.
func TestAdminOAuthProviderRemove_CarriesForceToTheHub(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	runControl(t, "admin", "idp", "remove", "prov-1", "--hub", url, "--force").ok(t)
	runControl(t, "admin", "idp", "remove", "prov-1", "--hub", url).ok(t)

	calls := hub.takeRemovedProviders()
	require.Len(t, calls, 2)
	assert.Equal(t, "prov-1", calls[0].GetId())
	assert.True(t, calls[0].GetForce())
	assert.False(t, calls[1].GetForce(), "the flag is not set by default")
}

// A forced removal locks accounts out, and the reply's count is the only
// report of how many. The verb must print it.
func TestAdminOAuthProviderRemove_ReportsTheLockedOutCount(t *testing.T) {
	hub := &fakeAdminHub{lockedOutUsers: 3}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "idp", "remove", "prov-1", "--hub", url, "--force").ok(t)

	data := envelopeData(t, out)
	assert.Equal(t, "prov-1", data["removed"])
	assert.EqualValues(t, 3, data["locked_out_users"])
	require.Len(t, hub.takeRemovedProviders(), 1)
}

// A provider that nobody depends on reports zero, and the field must
// still be there: an absent key reads as "this verb does not report it",
// which is what sends an operator looking for the count somewhere else.
func TestAdminOAuthProviderRemove_ReportsZeroWhenNobodyIsLockedOut(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "idp", "remove", "prov-1", "--hub", url).ok(t)

	data := envelopeData(t, out)
	require.Contains(t, data, "locked_out_users")
	assert.EqualValues(t, 0, data["locked_out_users"])
}

// `api-token issue` takes the SAME <user> argument as every other
// user-addressing verb, so the one verb that MINTS a credential lets an
// operator give the owner the way the rest of the surface does.
func TestAdminAPITokenIssue_AddressesTheOwnerByEitherHandle(t *testing.T) {
	for _, tc := range []struct {
		user string
		want *leapmuxv1.UserSelector
	}{
		{"amy", service.SelectUserByUsername("amy")},
		{"id:u-7", service.SelectUserByID("u-7")},
	} {
		t.Run(tc.user, func(t *testing.T) {
			hub := &fakeAdminHub{}
			url := startAdminHub(t, hub)

			out := runControl(t, "admin", "api-token", "issue", tc.user, "--hub", url, "--installation-name", "ci-bot").ok(t)

			data := envelopeData(t, out)
			assert.Equal(t, []any{}, data["granted_scopes"], "empty granted_scopes must marshal as [], not null")

			issued := hub.takeIssuedTokens()
			require.Len(t, issued, 1)
			assert.True(t, proto.Equal(tc.want, issued[0].GetUser()), "got %v", issued[0].GetUser())
			assert.Equal(t, "ci-bot", issued[0].GetInstallationName())
		})
	}
}

// --installation-name is required, and an empty value is refused before the
// dial: the hub would store a token that no operator can tell apart.
func TestAdminAPITokenIssue_RequiresAnInstallationName(t *testing.T) {
	isolateCLIEnv(t)
	f := runControl(t, "admin", "api-token", "issue", "amy", "--hub", unreachableHub).requireFailure(t, cli.CodeUsage)
	assert.Equal(t, "missing required flag --installation-name", f.Message)

	f = runControl(t, "admin", "api-token", "issue", "amy", "--hub", unreachableHub, "--installation-name", " ").requireFailure(t, cli.CodeUsage)
	assert.Equal(t, "--installation-name is empty", f.Message)
}

// An admin verb never touches a TOFU pin, so a pins.json that cannot be
// parsed must not refuse one. Opening the store in the constructor made a
// corrupt file break every verb, and report it under the not_logged_in
// code, which states neither the file nor the cause.
func TestAdminVerb_RunsWithACorruptPinsFile(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	dir, err := control.ConfigDir()
	require.NoError(t, err)
	host, err := control.HubHost(url)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, host), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, host, "pins.json"), []byte("{ not json"), 0o644))

	runControl(t, "admin", "settings", "list", "--hub", url).ok(t)
	assert.Equal(t, 1, hub.listCallCount(), "the verb reached the hub")
}

// Every admin list prints under its plural noun, as every other list of the
// CLI does: a script reads `.data.<noun>[]` everywhere.
func TestAdminLists_PrintUnderTheirPluralNoun(t *testing.T) {
	key, err := rateLimitOperation("elevation")
	require.NoError(t, err)
	hub := &fakeAdminHub{values: []*leapmuxv1.SettingValue{
		settingValue(key, `{"max_attempts":5}`, nil),
		settingValue("theme", `"dark"`, nil),
	}}
	url := startAdminHub(t, hub)

	data := envelopeData(t, runControl(t, "admin", "rate-limit", "list", "--hub", url).ok(t))
	limits, ok := data["rate_limits"].([]any)
	require.True(t, ok, "rate limits print under rate_limits: %v", data)
	require.Len(t, limits, 1, "only the rate_limit.* keys print")
	assert.Equal(t, key, limits[0].(map[string]any)["key"])

	data = envelopeData(t, runControl(t, "admin", "idp", "list", "--hub", url).ok(t))
	providers, ok := data["providers"].([]any)
	require.True(t, ok, "providers print under providers: %v", data)
	require.Len(t, providers, 1)
	assert.Equal(t, "prov-1", providers[0].(map[string]any)["id"])
}

// `user grant-admin` removes no access, so it takes no --force; only
// `user revoke-admin` does, for the removal of your own access.
func TestAdminUserGrantAdmin_TakesNoForce(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	f := runControl(t, "admin", "user", "grant-admin", "amy", "--hub", url, "--force").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "unknown flag: --force")
	assert.Empty(t, hub.takeSetAdmin(), "a refused command line sends nothing")

	runControl(t, "admin", "user", "grant-admin", "amy", "--hub", url).ok(t)
	calls := hub.takeSetAdmin()
	require.Len(t, calls, 1)
	assert.True(t, calls[0].GetIsAdmin())
	assert.False(t, calls[0].GetForce())
}

// Passing --provider for the already-active provider with no tuning flags is
// an idempotent no-op rather than a bogus "nothing to set" error.
func TestAdminCaptchaSet_CurrentProviderWithoutTuningFlagsIsIdempotent(t *testing.T) {
	hub := &fakeAdminHub{values: captchaHubValues("altcha", `{"algorithm":"SCRYPT"}`)}
	url := startAdminHub(t, hub)

	out := runControl(t, "admin", "captcha", "set", "--hub", url, "--provider", "altcha").ok(t)
	data := envelopeData(t, out)
	assert.Equal(t, false, data["updated"])
	assert.Equal(t, "altcha", data["provider"])
	assert.Equal(t, false, data["activated"])
	assert.Empty(t, hub.takeUpdatesMany(), "an idempotent no-op writes nothing")
}

// Resetting ALTCHA alone never needs to inspect which provider is selected,
// so it must skip ListSettings completely.
func TestAdminCaptchaReset_AltchaSkipsStateRead(t *testing.T) {
	hub := &fakeAdminHub{}
	url := startAdminHub(t, hub)

	runControl(t, "admin", "captcha", "reset", "--hub", url, "--provider", "altcha").ok(t)
	assert.Equal(t, [][]string{{captcha.AltchaKey.Name()}}, hub.takeResets())
	assert.Zero(t, hub.listCallCount(), "resetting altcha needs no ListSettings read")
}

type adminPrefixQuery struct {
	idPrefix string
	limit    int32
}

type adminPrefixTestHub struct {
	leapmuxv1connect.UnimplementedAdminUserServiceHandler
	leapmuxv1connect.UnimplementedAdminWorkerServiceHandler
	leapmuxv1connect.UnimplementedAppServiceHandler
	leapmuxv1connect.UnimplementedAdminIdPServiceHandler

	mu                 sync.Mutex
	usersPages         map[string]*leapmuxv1.ListUsersResponse
	listUsersErr       error
	listUsersLimits    []int32
	listUsersQueries   []adminPrefixQuery
	getUserErr         error
	sessions           []*leapmuxv1.AdminSession
	sessionQueries     []adminPrefixQuery
	revokedSession     string
	workers            []*leapmuxv1.AdminWorker
	workerQueries      []adminPrefixQuery
	getWorkerCalls     int
	apiTokensLive      []*leapmuxv1.AdminAPIToken
	apiTokensAll       []*leapmuxv1.AdminAPIToken
	apiTokenListReqs   []bool
	apiTokenQueries    []adminPrefixQuery
	delegationLive     []*leapmuxv1.AdminDelegationToken
	delegationAll      []*leapmuxv1.AdminDelegationToken
	delegationListReqs []bool
	delegationQueries  []adminPrefixQuery
	regKeysLive        []*leapmuxv1.AdminRegistrationKey
	regKeysAll         []*leapmuxv1.AdminRegistrationKey
	regKeyListReqs     []bool
	regKeyQueries      []adminPrefixQuery
	apps               []*leapmuxv1.App
	appQueries         []adminPrefixQuery
	revokedApp         string
	providers          []*leapmuxv1.AdminOAuthProvider
	providerQueries    []string
	removedProvider    string
	nextCursorOnLists  string
	revokedAPIToken    string
	revokedDelegation  string
	revokedRegKey      string
}

func (h *adminPrefixTestHub) GetUser(_ context.Context, req *leapmuxv1.GetUserRequest) (*leapmuxv1.GetUserResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.getUserErr != nil {
		return nil, h.getUserErr
	}
	for _, page := range h.usersPages {
		for _, u := range page.GetUsers() {
			if u.GetId() == req.GetUser().GetId() || u.GetUsername() == req.GetUser().GetUsername() {
				return &leapmuxv1.GetUserResponse{User: u}, nil
			}
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, "user not found")
}

func (h *adminPrefixTestHub) ListUsers(_ context.Context, req *leapmuxv1.ListUsersRequest) (*leapmuxv1.ListUsersResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.listUsersLimits = append(h.listUsersLimits, req.GetPage().GetLimit())
	h.listUsersQueries = append(h.listUsersQueries, adminPrefixQuery{idPrefix: req.GetIdPrefix(), limit: req.GetPage().GetLimit()})
	if h.listUsersErr != nil {
		return nil, h.listUsersErr
	}
	if resp, ok := h.usersPages[req.GetPage().GetCursor()]; ok {
		if prefix := req.GetIdPrefix(); prefix != "" {
			var filtered []*leapmuxv1.AdminUser
			for _, u := range resp.GetUsers() {
				if strings.HasPrefix(u.GetId(), prefix) {
					filtered = append(filtered, u)
				}
			}
			return &leapmuxv1.ListUsersResponse{Users: filtered, Page: resp.GetPage()}, nil
		}
		return resp, nil
	}
	return &leapmuxv1.ListUsersResponse{}, nil
}

func (h *adminPrefixTestHub) ListSessions(_ context.Context, req *leapmuxv1.ListSessionsRequest) (*leapmuxv1.ListSessionsResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sessionQueries = append(h.sessionQueries, adminPrefixQuery{idPrefix: req.GetIdPrefix(), limit: req.GetPage().GetLimit()})
	out := filterByPrefix(h.sessions, req.GetIdPrefix(), (*leapmuxv1.AdminSession).GetId)
	return &leapmuxv1.ListSessionsResponse{Sessions: out, Page: &leapmuxv1.PageResponse{NextCursor: h.nextCursorOnLists}}, nil
}

func (h *adminPrefixTestHub) RevokeSession(_ context.Context, req *leapmuxv1.RevokeSessionRequest) (*leapmuxv1.RevokeSessionResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revokedSession = req.GetId()
	return &leapmuxv1.RevokeSessionResponse{}, nil
}

func (h *adminPrefixTestHub) ListWorkers(_ context.Context, req *leapmuxv1.AdminWorkerServiceListWorkersRequest) (*leapmuxv1.AdminWorkerServiceListWorkersResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.workerQueries = append(h.workerQueries, adminPrefixQuery{idPrefix: req.GetIdPrefix(), limit: req.GetPage().GetLimit()})
	out := filterByPrefix(h.workers, req.GetIdPrefix(), (*leapmuxv1.AdminWorker).GetId)
	return &leapmuxv1.AdminWorkerServiceListWorkersResponse{Workers: out, Page: &leapmuxv1.PageResponse{NextCursor: h.nextCursorOnLists}}, nil
}

func (h *adminPrefixTestHub) GetWorker(_ context.Context, req *leapmuxv1.AdminWorkerServiceGetWorkerRequest) (*leapmuxv1.AdminWorkerServiceGetWorkerResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.getWorkerCalls++
	for _, w := range h.workers {
		if w.GetId() == req.GetId() {
			return &leapmuxv1.AdminWorkerServiceGetWorkerResponse{Worker: w}, nil
		}
	}
	return nil, connect.NewError(connect.CodeInternal, "unexpected GetWorker RPC after prefix listing")
}

func (h *adminPrefixTestHub) ListAPITokens(_ context.Context, req *leapmuxv1.ListAPITokensRequest) (*leapmuxv1.ListAPITokensResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.apiTokenListReqs = append(h.apiTokenListReqs, req.GetIncludeRevoked())
	h.apiTokenQueries = append(h.apiTokenQueries, adminPrefixQuery{idPrefix: req.GetIdPrefix(), limit: req.GetPage().GetLimit()})
	src := h.apiTokensLive
	if req.GetIncludeRevoked() {
		src = h.apiTokensAll
	}
	out := filterByPrefix(src, req.GetIdPrefix(), (*leapmuxv1.AdminAPIToken).GetId)
	return &leapmuxv1.ListAPITokensResponse{Tokens: out, Page: &leapmuxv1.PageResponse{NextCursor: h.nextCursorOnLists}}, nil
}

func (h *adminPrefixTestHub) RevokeAPIToken(_ context.Context, req *leapmuxv1.RevokeAPITokenRequest) (*leapmuxv1.RevokeAPITokenResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revokedAPIToken = req.GetId()
	return &leapmuxv1.RevokeAPITokenResponse{}, nil
}

func (h *adminPrefixTestHub) ListDelegationTokens(_ context.Context, req *leapmuxv1.ListDelegationTokensRequest) (*leapmuxv1.ListDelegationTokensResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.delegationListReqs = append(h.delegationListReqs, req.GetIncludeRevoked())
	h.delegationQueries = append(h.delegationQueries, adminPrefixQuery{idPrefix: req.GetIdPrefix(), limit: req.GetPage().GetLimit()})
	src := h.delegationLive
	if req.GetIncludeRevoked() {
		src = h.delegationAll
	}
	out := filterByPrefix(src, req.GetIdPrefix(), (*leapmuxv1.AdminDelegationToken).GetId)
	return &leapmuxv1.ListDelegationTokensResponse{Tokens: out, Page: &leapmuxv1.PageResponse{NextCursor: h.nextCursorOnLists}}, nil
}

func (h *adminPrefixTestHub) RevokeDelegationToken(_ context.Context, req *leapmuxv1.AdminUserServiceRevokeDelegationTokenRequest) (*leapmuxv1.AdminUserServiceRevokeDelegationTokenResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revokedDelegation = req.GetId()
	return &leapmuxv1.AdminUserServiceRevokeDelegationTokenResponse{}, nil
}

func (h *adminPrefixTestHub) ListRegistrationKeys(_ context.Context, req *leapmuxv1.ListRegistrationKeysRequest) (*leapmuxv1.ListRegistrationKeysResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.regKeyListReqs = append(h.regKeyListReqs, req.GetIncludeExpired())
	h.regKeyQueries = append(h.regKeyQueries, adminPrefixQuery{idPrefix: req.GetIdPrefix(), limit: req.GetPage().GetLimit()})
	src := h.regKeysLive
	if req.GetIncludeExpired() {
		src = h.regKeysAll
	}
	out := filterByPrefix(src, req.GetIdPrefix(), (*leapmuxv1.AdminRegistrationKey).GetId)
	return &leapmuxv1.ListRegistrationKeysResponse{Keys: out, Page: &leapmuxv1.PageResponse{NextCursor: h.nextCursorOnLists}}, nil
}

func (h *adminPrefixTestHub) RevokeRegistrationKey(_ context.Context, req *leapmuxv1.AdminWorkerServiceRevokeRegistrationKeyRequest) (*leapmuxv1.AdminWorkerServiceRevokeRegistrationKeyResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revokedRegKey = req.GetId()
	return &leapmuxv1.AdminWorkerServiceRevokeRegistrationKeyResponse{}, nil
}

func (h *adminPrefixTestHub) ListApps(_ context.Context, req *leapmuxv1.ListAppsRequest) (*leapmuxv1.ListAppsResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.appQueries = append(h.appQueries, adminPrefixQuery{idPrefix: req.GetIdPrefix(), limit: req.GetPage().GetLimit()})
	out := filterByPrefix(h.apps, req.GetIdPrefix(), (*leapmuxv1.App).GetClientId)
	return &leapmuxv1.ListAppsResponse{Apps: out, Page: &leapmuxv1.PageResponse{NextCursor: h.nextCursorOnLists}}, nil
}

func (h *adminPrefixTestHub) RevokeApp(_ context.Context, req *leapmuxv1.RevokeAppRequest) (*leapmuxv1.RevokeAppResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revokedApp = req.GetClientId()
	return &leapmuxv1.RevokeAppResponse{}, nil
}

func (h *adminPrefixTestHub) ListOAuthProviders(_ context.Context, req *leapmuxv1.ListOAuthProvidersRequest) (*leapmuxv1.ListOAuthProvidersResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.providerQueries = append(h.providerQueries, req.GetIdPrefix())
	out := filterByPrefix(h.providers, req.GetIdPrefix(), (*leapmuxv1.AdminOAuthProvider).GetId)
	return &leapmuxv1.ListOAuthProvidersResponse{Providers: out}, nil
}

func (h *adminPrefixTestHub) RemoveOAuthProvider(_ context.Context, req *leapmuxv1.RemoveOAuthProviderRequest) (*leapmuxv1.RemoveOAuthProviderResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.removedProvider = req.GetId()
	return &leapmuxv1.RemoveOAuthProviderResponse{}, nil
}

func filterByPrefix[T any](items []T, prefix string, idOf func(T) string) []T {
	if prefix == "" {
		return items
	}
	var out []T
	for _, item := range items {
		if strings.HasPrefix(idOf(item), prefix) {
			out = append(out, item)
		}
	}
	return out
}

func startAdminPrefixTestHub(t *testing.T, hub *adminPrefixTestHub) string {
	t.Helper()
	isolateCLIEnv(t)
	mux := http.NewServeMux()
	server := connect.NewServer()
	leapmuxv1connect.RegisterAdminUserServiceHandler(server, hub)
	leapmuxv1connect.RegisterAdminWorkerServiceHandler(server, hub)
	leapmuxv1connect.RegisterAppServiceHandler(server, hub)
	leapmuxv1connect.RegisterAdminIdPServiceHandler(server, hub)
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(0))
	srv := hubtransporttest.NewServer(t, mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestAdminWorkerGet_PrefixSkipsRedundantGetWorkerRPC(t *testing.T) {
	workerID := fullTestID("wrk-pref")
	hub := &adminPrefixTestHub{
		workers: []*leapmuxv1.AdminWorker{
			{Id: workerID, OwnerUsername: "alice", Status: leapmuxv1.WorkerStatus_WORKER_STATUS_ACTIVE},
		},
	}
	url := startAdminPrefixTestHub(t, hub)

	data := envelopeData(t, runControl(t, "admin", "worker", "get", workerID[:8], "--hub", url).ok(t))
	assert.Equal(t, workerID, data["id"])
	assert.Equal(t, "alice", data["username"])
	assert.Zero(t, hub.getWorkerCalls, "prefix resolution already fetched the worker row")
}

func TestAdminRevokeResolvers_QueryLiveFirstThenFallBackToHistorical(t *testing.T) {
	liveAPI := fullTestID("apilive1")
	deadAPI := fullTestID("apilive2")
	onlyDeadAPI := fullTestID("apidead1")

	liveDel := fullTestID("dellive1")
	deadDel := fullTestID("dellive2")

	liveKey := fullTestID("keylive1")
	deadKey := fullTestID("keylive2")

	hub := &adminPrefixTestHub{
		apiTokensLive:  []*leapmuxv1.AdminAPIToken{{Id: liveAPI, InstallationName: "ci"}},
		apiTokensAll:   []*leapmuxv1.AdminAPIToken{{Id: liveAPI, InstallationName: "ci"}, {Id: deadAPI}, {Id: onlyDeadAPI, InstallationName: "retired-runner"}},
		delegationLive: []*leapmuxv1.AdminDelegationToken{{Id: liveDel, Username: "alice"}},
		delegationAll:  []*leapmuxv1.AdminDelegationToken{{Id: liveDel, Username: "alice"}, {Id: deadDel, Username: "alice"}},
		regKeysLive:    []*leapmuxv1.AdminRegistrationKey{{Id: liveKey, CreatorUsername: "alice"}},
		regKeysAll:     []*leapmuxv1.AdminRegistrationKey{{Id: liveKey, CreatorUsername: "alice"}, {Id: deadKey, CreatorUsername: "alice"}},
	}
	url := startAdminPrefixTestHub(t, hub)

	// Live API token matches on first pass without colliding with deadAPI.
	runControl(t, "admin", "api-token", "revoke", liveAPI[:7], "--hub", url).ok(t)
	assert.Equal(t, liveAPI, hub.revokedAPIToken)
	assert.Equal(t, []bool{false}, hub.apiTokenListReqs)

	// Historical-only API token falls back to IncludeRevoked=true.
	hub.apiTokenListReqs = nil
	runControl(t, "admin", "api-token", "revoke", onlyDeadAPI[:7], "--hub", url).ok(t)
	assert.Equal(t, onlyDeadAPI, hub.revokedAPIToken)
	assert.Equal(t, []bool{false, true}, hub.apiTokenListReqs)

	// name: and title: selectors miss pass 1 without failing, fall back to
	// pass 2, and revoke the historical-only token.
	for _, selector := range []string{"name:retired-runner", "title:retired-runner"} {
		hub.apiTokenListReqs = nil
		hub.revokedAPIToken = ""
		runControl(t, "admin", "api-token", "revoke", selector, "--hub", url).ok(t)
		assert.Equal(t, onlyDeadAPI, hub.revokedAPIToken, "selector %q must revoke the historical token", selector)
		assert.Equal(t, []bool{false, true}, hub.apiTokenListReqs, "selector %q must query live then historical", selector)
	}

	// Nonexistent name: and title: selectors run both passes and return
	// not_found without calling RevokeAPIToken.
	for _, selector := range []string{"name:nonexistent", "title:nonexistent"} {
		hub.apiTokenListReqs = nil
		hub.revokedAPIToken = ""
		runControl(t, "admin", "api-token", "revoke", selector, "--hub", url).requireFailure(t, cli.CodeNotFound)
		assert.Equal(t, []bool{false, true}, hub.apiTokenListReqs, "selector %q must query live then historical", selector)
		assert.Empty(t, hub.revokedAPIToken, "selector %q must not call RevokeAPIToken", selector)
	}

	// Delegation token and registration key query live first too.
	runControl(t, "admin", "delegation-token", "revoke", liveDel[:7], "--hub", url).ok(t)
	assert.Equal(t, liveDel, hub.revokedDelegation)
	assert.Equal(t, []bool{false}, hub.delegationListReqs)

	runControl(t, "admin", "worker", "reg-key", "revoke", liveKey[:7], "--hub", url).ok(t)
	assert.Equal(t, liveKey, hub.revokedRegKey)
	assert.Equal(t, []bool{false}, hub.regKeyListReqs)
}

func TestMatchAdminUserIDPrefix_UsesServerSideIDPrefixSinglePageAndPropagatesErrors(t *testing.T) {
	userID := fullTestID("usr-dup1")
	t.Run("queries a single page with id_prefix and prefixResolutionLimit", func(t *testing.T) {
		hub := &adminPrefixTestHub{
			usersPages: map[string]*leapmuxv1.ListUsersResponse{
				"": {
					Users: []*leapmuxv1.AdminUser{{Id: userID, Username: "alice"}},
					Page:  &leapmuxv1.PageResponse{NextCursor: "p2"},
				},
				"p2": {
					Users: []*leapmuxv1.AdminUser{{Id: fullTestID("usr-other"), Username: "bob"}},
				},
			},
		}
		url := startAdminPrefixTestHub(t, hub)

		data := envelopeData(t, runControl(t, "admin", "user", "get", userID[:8], "--hub", url).ok(t))
		assert.Equal(t, userID, data["id"])
		require.Equal(t, []adminPrefixQuery{{idPrefix: userID[:8], limit: prefixResolutionLimit}}, hub.listUsersQueries,
			"prefix lookup must send one server-side id_prefix page with prefixResolutionLimit")
	})

	t.Run("propagates ListUsers errors instead of swallowing as not found", func(t *testing.T) {
		hub := &adminPrefixTestHub{
			listUsersErr: connect.NewError(connect.CodePermissionDenied, "missing admin:read"),
		}
		url := startAdminPrefixTestHub(t, hub)

		f := runControl(t, "admin", "user", "get", "usr-pref", "--hub", url).requireFailure(t, cli.CodePermissionDenied)
		assert.Contains(t, f.Message, "missing admin:read")
	})
}

func TestAdminResolvers_SendServerSideIDPrefixInOnePage(t *testing.T) {
	userID := fullTestID("usr-one1")
	sessID := fullTestID("ses-one1")
	apiID := fullTestID("api-one1")
	delID := fullTestID("del-one1")
	wrkID := fullTestID("wrk-one1")
	keyID := fullTestID("key-one1")
	appID := fullTestID("app-one1")
	idpID := fullTestID("idp-one1")

	hub := &adminPrefixTestHub{
		usersPages: map[string]*leapmuxv1.ListUsersResponse{
			"": {
				Users: []*leapmuxv1.AdminUser{{Id: userID, Username: "alice"}},
				Page:  &leapmuxv1.PageResponse{NextCursor: "p2"},
			},
		},
		sessions:          []*leapmuxv1.AdminSession{{Id: sessID, Username: "alice"}},
		apiTokensLive:     []*leapmuxv1.AdminAPIToken{{Id: apiID, InstallationName: "CI Runner"}},
		apiTokensAll:      []*leapmuxv1.AdminAPIToken{{Id: apiID, InstallationName: "CI Runner"}},
		delegationLive:    []*leapmuxv1.AdminDelegationToken{{Id: delID, Username: "alice"}},
		delegationAll:     []*leapmuxv1.AdminDelegationToken{{Id: delID, Username: "alice"}},
		workers:           []*leapmuxv1.AdminWorker{{Id: wrkID, OwnerUsername: "alice", Status: leapmuxv1.WorkerStatus_WORKER_STATUS_ACTIVE}},
		regKeysLive:       []*leapmuxv1.AdminRegistrationKey{{Id: keyID, CreatorUsername: "alice"}},
		regKeysAll:        []*leapmuxv1.AdminRegistrationKey{{Id: keyID, CreatorUsername: "alice"}},
		apps:              []*leapmuxv1.App{{ClientId: appID, ClientName: "Deploy Bot"}},
		providers:         []*leapmuxv1.AdminOAuthProvider{{Id: idpID, ProviderType: "github", Name: "GitHub SSO"}},
		nextCursorOnLists: "page-2-must-not-be-fetched",
	}
	url := startAdminPrefixTestHub(t, hub)

	// Prefix resolution sends IdPrefix + Limit=prefixResolutionLimit in 1 RPC per resource.
	runControl(t, "admin", "user", "get", userID[:8], "--hub", url).ok(t)
	assert.Equal(t, []adminPrefixQuery{{idPrefix: userID[:8], limit: prefixResolutionLimit}}, hub.listUsersQueries)

	runControl(t, "admin", "session", "revoke", sessID[:8], "--hub", url).ok(t)
	assert.Equal(t, sessID, hub.revokedSession)
	assert.Equal(t, []adminPrefixQuery{{idPrefix: sessID[:8], limit: prefixResolutionLimit}}, hub.sessionQueries)

	runControl(t, "admin", "api-token", "revoke", apiID[:8], "--hub", url).ok(t)
	assert.Equal(t, apiID, hub.revokedAPIToken)
	assert.Equal(t, []adminPrefixQuery{{idPrefix: apiID[:8], limit: prefixResolutionLimit}}, hub.apiTokenQueries)

	runControl(t, "admin", "delegation-token", "revoke", delID[:8], "--hub", url).ok(t)
	assert.Equal(t, delID, hub.revokedDelegation)
	assert.Equal(t, []adminPrefixQuery{{idPrefix: delID[:8], limit: prefixResolutionLimit}}, hub.delegationQueries)

	runControl(t, "admin", "worker", "get", wrkID[:8], "--hub", url).ok(t)
	assert.Equal(t, []adminPrefixQuery{{idPrefix: wrkID[:8], limit: prefixResolutionLimit}}, hub.workerQueries)

	runControl(t, "admin", "worker", "reg-key", "revoke", keyID[:8], "--hub", url).ok(t)
	assert.Equal(t, keyID, hub.revokedRegKey)
	assert.Equal(t, []adminPrefixQuery{{idPrefix: keyID[:8], limit: prefixResolutionLimit}}, hub.regKeyQueries)

	runControl(t, "admin", "app", "revoke", appID[:8], "--hub", url).ok(t)
	assert.Equal(t, appID, hub.revokedApp)
	assert.Equal(t, []adminPrefixQuery{{idPrefix: appID[:8], limit: prefixResolutionLimit}}, hub.appQueries)

	runControl(t, "admin", "idp", "remove", idpID[:8], "--hub", url).ok(t)
	assert.Equal(t, idpID, hub.removedProvider)
	assert.Equal(t, []string{idpID[:8]}, hub.providerQueries)

	// Full 48-char generated IDs skip listing completely.
	hub.listUsersQueries = nil
	hub.sessionQueries = nil
	hub.apiTokenQueries = nil
	hub.delegationQueries = nil
	hub.workerQueries = nil
	hub.regKeyQueries = nil
	hub.appQueries = nil
	hub.providerQueries = nil

	runControl(t, "admin", "user", "get", userID, "--hub", url).ok(t)
	runControl(t, "admin", "session", "revoke", sessID, "--hub", url).ok(t)
	runControl(t, "admin", "api-token", "revoke", apiID, "--hub", url).ok(t)
	runControl(t, "admin", "delegation-token", "revoke", delID, "--hub", url).ok(t)
	runControl(t, "admin", "worker", "get", wrkID, "--hub", url).ok(t)
	runControl(t, "admin", "worker", "reg-key", "revoke", keyID, "--hub", url).ok(t)
	runControl(t, "admin", "app", "revoke", appID, "--hub", url).ok(t)
	runControl(t, "admin", "idp", "remove", idpID, "--hub", url).ok(t)

	assert.Empty(t, hub.listUsersQueries)
	assert.Empty(t, hub.sessionQueries)
	assert.Empty(t, hub.apiTokenQueries)
	assert.Empty(t, hub.delegationQueries)
	assert.Empty(t, hub.workerQueries)
	assert.Empty(t, hub.regKeyQueries)
	assert.Empty(t, hub.appQueries)
	assert.Empty(t, hub.providerQueries)
	assert.Equal(t, 1, hub.getWorkerCalls, "full worker ID calls GetWorker directly")

	// Bare title fallback still works cleanly when id_prefix returns 0 rows.
	hub.nextCursorOnLists = ""
	hub.appQueries = nil
	hub.revokedApp = ""
	runControl(t, "admin", "app", "revoke", "Deploy Bot", "--hub", url).ok(t)
	assert.Equal(t, appID, hub.revokedApp)
	assert.Equal(t, []adminPrefixQuery{{idPrefix: "", limit: listPageSize}}, hub.appQueries,
		"multi-word bare title skips id_prefix query and goes straight to full listing")

	hub.providerQueries = nil
	hub.removedProvider = ""
	runControl(t, "admin", "idp", "remove", "GitHub SSO", "--hub", url).ok(t)
	assert.Equal(t, idpID, hub.removedProvider)
	assert.Equal(t, []string{""}, hub.providerQueries)
}
