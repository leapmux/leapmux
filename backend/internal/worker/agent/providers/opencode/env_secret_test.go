package opencode

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/controlprompt"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// envSecretValue stands for the secret that the user types. No test may find it
// in an error, a stored answer or a reason that reaches OpenCode's form.
const envSecretValue = "sk-test-value-that-must-stay-in-memory"

// envSecretForm is the native form of OpenCode's `request_secret` tool, as
// OpenCode 2.5.1 asks it. projectID replaces the project of the metadata, and ""
// leaves the member out.
func envSecretForm(projectID string) string {
	project := ""
	if projectID != "" {
		project = fmt.Sprintf(`,"projectID":%q`, projectID)
	}
	return `{"id":"frm_1","sessionID":"ses_1","title":"Provide PROBE_API_KEY",
		"metadata":{"kind":"env-secret","message":"Add PROBE_API_KEY in OpenCode Secrets. Don't paste the value here.",
			"name":"PROBE_API_KEY","reason":"The probe service needs a key.","defaultScope":"project"` + project + `,
			"tool":{"messageID":"msg_1","id":"call_1"}},
		"fields":[
			{"key":"status","title":"Status","type":"string","required":true,"custom":false,
				"options":[{"value":"saved","label":"Done, it is added"},{"value":"skipped","label":"Not now"}]},
			{"key":"scope","title":"Scope","type":"string","required":false,"custom":false,"default":"project",
				"options":[{"value":"project","label":"Project"},{"value":"global","label":"Global"}]}]}`
}

// storedEnvSecretForm is envSecretForm as the native control registry stores it.
func storedEnvSecretForm(projectID string) string {
	return `{"type":"form.created","data":{"form":` + envSecretForm(projectID) + `},"request":{"tool_name":"env-secret"}}`
}

var storedProjectSecretForm = storedEnvSecretForm("prj_1")

func secretFormDecision(content string) *leapmuxv1.ControlDecision {
	return agenttest.ElicitationDecision(leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, content)
}

func TestWithOpenCodeEnvSecretsAddsTheFlagAfterTheListedFlags(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		env  []string
		want string
	}{
		"no list":                {nil, "env_secrets"},
		"an empty list":          {[]string{"OPENCODE_FLAGS="}, "env_secrets"},
		"a list of other flags":  {[]string{"OPENCODE_FLAGS=artifacts,-media_blob"}, "artifacts,-media_blob,env_secrets"},
		"the wildcard":           {[]string{"OPENCODE_FLAGS=all"}, "all,env_secrets"},
		"the flag on":            {[]string{"OPENCODE_FLAGS=env_secrets"}, "env_secrets"},
		"the flag off":           {[]string{"OPENCODE_FLAGS=artifacts,-env_secrets"}, "artifacts,-env_secrets"},
		"the flag off in spaces": {[]string{"OPENCODE_FLAGS= -env_secrets , artifacts"}, " -env_secrets , artifacts"},
		"a layered list":         {[]string{"OPENCODE_FLAGS=-env_secrets", "OPENCODE_FLAGS=artifacts"}, "artifacts,env_secrets"},
	} {
		env := withOpenCodeEnvSecrets(append([]string{"PATH=/bin"}, tc.env...))
		assert.Equal(t, []string{tc.want}, envutil.ValuesFor(env, openCodeFlagsEnv), name)
		assert.Equal(t, []string{"/bin"}, envutil.ValuesFor(env, "PATH"), name)
	}
}

func TestReadControlRequest_ASecretRequestIsAFormWithASecretValueAndAScope(t *testing.T) {
	t.Parallel()
	prompt := agent.ReadControlPrompt(opencodeProvider{}, agent.NewControlRequestInput([]byte(storedProjectSecretForm)))
	require.True(t, controlprompt.AsksSecret(prompt))
	form := prompt.GetElicitation()
	require.NotNil(t, form)
	assert.Equal(t, contracts.MCPElicitationModeForm, form.GetMode())
	assert.Equal(t, "Provide PROBE_API_KEY", form.GetTitle())
	assert.Equal(t, "The probe service needs a key.\n\nOpenCode stores the value as PROBE_API_KEY and sets it in the environment of each shell command. It hides the value from tool output on a best-effort basis.", form.GetMessage())
	assert.Empty(t, form.GetServer())
	assert.JSONEq(t, `{"type":"object","properties":{
		"value":{"type":"string","title":"PROBE_API_KEY","format":"password","minLength":1},
		"scope":{"type":"string","title":"Scope","description":"Project keeps the secret for the project of this session. Global offers it in every project.",
			"enum":["project","global"],"enumNames":["Project","Global"],"default":"project"}},
		"required":["value","scope"]}`, form.GetSchemaJson())
	require.Len(t, form.GetFieldRules(), 1)
	assert.Equal(t, "value", form.GetFieldRules()[0].GetKey())
	assert.True(t, form.GetFieldRules()[0].GetSecret())
}

// OpenCode keeps a project secret by its project, so a request without one
// offers only the global scope, whatever the model suggests.
func TestReadControlRequest_ASecretRequestWithoutAProjectOffersTheGlobalScopeOnly(t *testing.T) {
	t.Parallel()
	form := agenttest.ControlPromptOf(opencodeProvider{}, []byte(storedEnvSecretForm(""))).GetElicitation()
	require.NotNil(t, form)
	var schema struct {
		Properties map[string]struct {
			Enum    []string `json:"enum"`
			Default string   `json:"default"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal([]byte(form.GetSchemaJson()), &schema))
	assert.Equal(t, []string{"global"}, schema.Properties["scope"].Enum)
	assert.Equal(t, "global", schema.Properties["scope"].Default)
}

// A form of the kind env-secret that states no name or no valid scope is no
// request that LeapMux can store. It stays the native form, which offers the
// choices of a client without a store, and asks for no secret.
func TestReadControlRequest_AnUnreadableSecretRequestStaysTheNativeForm(t *testing.T) {
	t.Parallel()
	for name, replace := range map[string][2]string{
		"no name":       {`"name":"PROBE_API_KEY",`, ``},
		"an empty name": {`"name":"PROBE_API_KEY"`, `"name":""`},
		"a bad scope":   {`"defaultScope":"project"`, `"defaultScope":"team"`},
		"no scope":      {`"defaultScope":"project",`, ``},
	} {
		payload := strings.Replace(storedProjectSecretForm, replace[0], replace[1], 1)
		require.NotEqual(t, storedProjectSecretForm, payload, name)
		prompt := agent.ReadControlPrompt(opencodeProvider{}, agent.NewControlRequestInput([]byte(payload)))
		assert.False(t, controlprompt.AsksSecret(prompt), name)
		assert.Contains(t, prompt.GetElicitation().GetSchemaJson(), `"status"`, name)
	}
}

func TestAnswerControlRequest_ASecretResolvesToTheSecretThatTheWorkerStores(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		content, scope string
	}{
		"the suggested scope":  {`{"value":"` + envSecretValue + `","scope":"project"}`, "project"},
		"the global scope":     {`{"value":"` + envSecretValue + `","scope":"global"}`, "global"},
		"the default scope":    {`{"value":"` + envSecretValue + `"}`, "project"},
		"a value with spaces":  {`{"value":" ` + envSecretValue + ` ","scope":"global"}`, "global"},
		"a value of one rune":  {`{"value":"é","scope":"global"}`, "global"},
		"a value with a quote": {`{"value":"a\"b","scope":"global"}`, "global"},
	} {
		got, err := agenttest.AnswerControl(opencodeProvider{}, []byte(storedProjectSecretForm), nativeFormRequestID, secretFormDecision(tc.content))
		require.NoError(t, err, name)
		assert.Empty(t, got.FollowUp, name)
		var content map[string]string
		require.NoError(t, json.Unmarshal([]byte(tc.content), &content), name)
		resolved := nativeResolved(t, storedProjectSecretForm, nativeFormRequestID, got)
		want, err := json.Marshal(map[string]any{"request_id": nativeFormRequestID, "secret": map[string]string{"value": content["value"], "scope": tc.scope}})
		require.NoError(t, err)
		assert.JSONEq(t, string(want), resolved, name)
	}
}

func TestAnswerControlRequest_ADeclineOrACancelCancelsTheSecretRequest(t *testing.T) {
	t.Parallel()
	for _, action := range []leapmuxv1.ElicitationAction{leapmuxv1.ElicitationAction_ELICITATION_ACTION_DECLINE, leapmuxv1.ElicitationAction_ELICITATION_ACTION_CANCEL} {
		got, err := agenttest.AnswerControl(opencodeProvider{}, []byte(storedProjectSecretForm), nativeFormRequestID, agenttest.ElicitationDecision(action, ""))
		require.NoError(t, err, action)
		assert.JSONEq(t, `{"request_id":"`+nativeFormRequestID+`","cancel":true}`, nativeResolved(t, storedProjectSecretForm, nativeFormRequestID, got), action)
	}
}

// OpenCode refuses an empty secret, as its own clients do before they send it,
// so LeapMux refuses the answer and keeps the request open. No refusal states
// the value.
func TestAnswerControlRequest_RefusesASecretThatOpenCodeCannotStore(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		payload, content string
	}{
		"an empty value":                {storedProjectSecretForm, `{"value":"","scope":"project"}`},
		"no value":                      {storedProjectSecretForm, `{"scope":"project"}`},
		"a value of a number":           {storedProjectSecretForm, `{"value":7,"scope":"project"}`},
		"a field of the native form":    {storedProjectSecretForm, `{"value":"` + envSecretValue + `","status":"saved"}`},
		"an unknown scope":              {storedProjectSecretForm, `{"value":"` + envSecretValue + `","scope":"team"}`},
		"a scope of a number":           {storedProjectSecretForm, `{"value":"` + envSecretValue + `","scope":1}`},
		"a project scope of no project": {storedEnvSecretForm(""), `{"value":"` + envSecretValue + `","scope":"project"}`},
		"no content":                    {storedProjectSecretForm, ``},
		"content of no object":          {storedProjectSecretForm, `[]`},
	} {
		_, err := agenttest.AnswerControl(opencodeProvider{}, []byte(tc.payload), nativeFormRequestID, secretFormDecision(tc.content))
		require.ErrorIs(t, err, agent.ErrInvalidControlDecision, name)
		assert.NotContains(t, err.Error(), envSecretValue, name)
	}
	_, err := agenttest.AnswerControl(opencodeProvider{}, []byte(storedProjectSecretForm), nativeFormRequestID, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, envSecretValue))
	assert.ErrorIs(t, err, agent.ErrInvalidControlDecision, "a secret request takes the decision of its form")
}

// The Worker stores the answer that the redacted decision builds, so that answer
// and its resolution hold the placeholder and nothing of the secret.
func TestAnswerControlRequest_TheRedactedSecretHoldsThePlaceholder(t *testing.T) {
	t.Parallel()
	input := agent.NewControlRequestInput([]byte(storedProjectSecretForm))
	prompt := agent.ReadControlPrompt(opencodeProvider{}, input)
	redacted, err := agent.RedactControlDecision(prompt, secretFormDecision(`{"value":"`+envSecretValue+`","scope":"global"}`))
	require.NoError(t, err)
	answer, err := opencodeProvider{}.AnswerControlRequest(agent.ControlAnswerInput{Request: input, RequestID: nativeFormRequestID, Prompt: prompt, Decision: redacted})
	require.NoError(t, err)
	assert.NotContains(t, string(answer.Content), envSecretValue)
	assert.JSONEq(t, `{"request_id":"`+nativeFormRequestID+`","secret":{"value":"`+agent.SecretPlaceholder+`","scope":"global"}}`, nativeResolved(t, storedProjectSecretForm, nativeFormRequestID, answer))
}

func TestResolveControlResponse_RefusesAnAnswerOfAnotherShapeToASecretRequest(t *testing.T) {
	t.Parallel()
	for name, response := range map[string]string{
		"the native status":          `{"id":"%s","result":{"answer":{"status":"saved"}}}`,
		"an allow":                   `{"response":{"request_id":"%s","response":{"behavior":"allow"}}}`,
		"an unknown action":          `{"response":{"request_id":"%s","response":{"action":"unknown"}}}`,
		"a decline with its content": `{"response":{"request_id":"%s","response":{"action":"decline","content":{"value":"x"}}}}`,
		"an accept of no object":     `{"response":{"request_id":"%s","response":{"action":"accept","content":0}}}`,
		"an accept of an empty form": `{"response":{"request_id":"%s","response":{"action":"accept","content":{}}}}`,
	} {
		result := agenttest.ResolveAnswer(opencodeProvider{}, []byte(storedProjectSecretForm), nativeFormRequestID, agent.ControlAnswer{Content: []byte(fmt.Sprintf(response, nativeFormRequestID))})
		assert.True(t, result.Withhold, name)
	}
}

func TestReadOpenCodeControlAnswer_OnlyASecretRequestTakesASecret(t *testing.T) {
	t.Parallel()
	secret := `"secret":{"value":"` + envSecretValue + `","scope":"global"}`
	for name, tc := range map[string]struct {
		kind, raw string
		valid     bool
	}{
		"a secret":                          {openCodeEnvSecretKind, `{"request_id":"r",` + secret + `}`, true},
		"a cancel":                          {openCodeEnvSecretKind, `{"request_id":"r","cancel":true}`, true},
		"neither":                           {openCodeEnvSecretKind, `{"request_id":"r"}`, false},
		"both":                              {openCodeEnvSecretKind, `{"request_id":"r","cancel":true,` + secret + `}`, false},
		"the native answer":                 {openCodeEnvSecretKind, `{"request_id":"r","answer":{"status":"saved"}}`, false},
		"a decision":                        {openCodeEnvSecretKind, `{"request_id":"r","decision":"once",` + secret + `}`, false},
		"an empty value":                    {openCodeEnvSecretKind, `{"request_id":"r","secret":{"value":"","scope":"global"}}`, false},
		"an unknown scope":                  {openCodeEnvSecretKind, `{"request_id":"r","secret":{"value":"v","scope":"team"}}`, false},
		"another request":                   {openCodeEnvSecretKind, `{"request_id":"q",` + secret + `}`, false},
		"a secret to another form":          {"form", `{"request_id":"r","answer":{},` + secret + `}`, false},
		"a secret to a permission":          {"permission", `{"request_id":"r","decision":"once",` + secret + `}`, false},
		"a secret alone to another form":    {"form", `{"request_id":"r",` + secret + `}`, false},
		"a secret alone to a permission":    {"permission", `{"request_id":"r",` + secret + `}`, false},
		"the native answer to another form": {"form", `{"request_id":"r","answer":{"status":"saved"}}`, true},
	} {
		_, err := readOpenCodeControlAnswer([]byte(tc.raw), "r", tc.kind)
		if tc.valid {
			assert.NoError(t, err, name)
			continue
		}
		require.Error(t, err, name)
		assert.NotContains(t, err.Error(), envSecretValue, name)
	}
}

// envSecretCall is one request that the test server of OpenCode received.
type envSecretCall struct {
	method, path string
	query        map[string][]string
	body         map[string]any
}

// envSecretServer stands for OpenCode: reply answers each request, and the
// server records each request in order.
type envSecretServer struct {
	mu    sync.Mutex
	calls []envSecretCall
}

func (s *envSecretServer) recorded() []envSecretCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]envSecretCall(nil), s.calls...)
}

func newEnvSecretControls(t *testing.T, reply func(w http.ResponseWriter, r *http.Request)) (*openCodeControls, *agenttest.ControlSink, *envSecretServer, *atomic.Int32) {
	t.Helper()
	server := &envSecretServer{}
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
		call := envSecretCall{method: r.Method, path: r.URL.Path, query: r.URL.Query()}
		if raw, err := io.ReadAll(r.Body); assert.NoError(t, err) && len(raw) > 0 {
			assert.NoError(t, json.Unmarshal(raw, &call.body))
		}
		server.mu.Lock()
		server.calls = append(server.calls, call)
		server.mu.Unlock()
		reply(w, r)
	})
	var recoveries atomic.Int32
	controls, err := newOpenCodeControls(t.Context(), rpc, func() { recoveries.Add(1) })
	require.NoError(t, err)
	t.Cleanup(controls.close)
	sink := &agenttest.ControlSink{}
	require.NoError(t, controls.publishForm(testControlOwner(sink), json.RawMessage(envSecretForm("prj_1"))))
	return controls, sink, server, &recoveries
}

// answerEnvSecret delivers the answer that the Worker resolves for content.
func answerEnvSecret(t *testing.T, controls *openCodeControls, sink *agenttest.ControlSink, content string) error {
	t.Helper()
	published := sink.LastPublishedControl()
	answer, err := agenttest.AnswerControl(opencodeProvider{}, published.Payload, published.RequestID, secretFormDecision(content))
	require.NoError(t, err)
	resolved := agenttest.ResolveAnswer(opencodeProvider{}, published.Payload, published.RequestID, answer)
	require.False(t, resolved.Withhold, "the resolver refuses the answer: %v", resolved.Refusal())
	return controls.answer(sink.Answer(published.RequestID, resolved.Content))
}

func noContent(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }

func TestOpenCodeControlsStoreTheSecretThenAnswerTheFormSaved(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		scope string
		store map[string]any
	}{
		"a project secret": {"project", map[string]any{"name": "PROBE_API_KEY", "value": envSecretValue, "scope": "project", "projectID": "prj_1"}},
		"a global secret":  {"global", map[string]any{"name": "PROBE_API_KEY", "value": envSecretValue, "scope": "global"}},
	} {
		controls, sink, server, recoveries := newEnvSecretControls(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				_, _ = w.Write([]byte(`{"data":{"id":"sec_1","name":"PROBE_API_KEY","scope":"` + tc.scope + `","timeCreated":1,"timeUpdated":1}}`))
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
		requestID := sink.LastPublishedControl().RequestID
		require.NoError(t, answerEnvSecret(t, controls, sink, `{"value":"`+envSecretValue+`","scope":"`+tc.scope+`"}`), name)
		assert.Equal(t, []envSecretCall{
			{method: http.MethodPut, path: "/api/experimental/secret", query: map[string][]string{}, body: tc.store},
			{method: http.MethodPost, path: "/api/session/ses_1/form/frm_1/reply", query: map[string][]string{}, body: map[string]any{"answer": map[string]any{"status": "saved", "scope": tc.scope}}},
		}, server.recorded(), name)
		assert.Equal(t, []string{requestID}, sink.CanceledControls(), name)
		assert.Zero(t, recoveries.Load(), name)
		assert.ErrorIs(t, controls.answer(sink.Answer(requestID, []byte(`{"request_id":"`+requestID+`","cancel":true}`))), agent.ErrControlRequestNotPending, name)
	}
}

func TestOpenCodeAcknowledgesAnAlreadySavedSecret(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, scope                  string
		status                       int
		withdrawn, cancel, failAgain bool
	}{
		{name: "global instead of the project default", scope: "global", status: 503},
		{name: "refused reply", scope: "project", status: 400},
		{name: "another unconfirmed reply", scope: "project", status: 503, failAgain: true},
		{name: "form gone", scope: "global", status: 503, withdrawn: true},
		{name: "user cancels acknowledgement", scope: "global", status: 503, cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var posts atomic.Int32
			controls, sink, server, recoveries := newEnvSecretControls(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodGet:
					if tc.withdrawn {
						_, _ = fmt.Fprint(w, `{"data":[]}`)
					} else {
						_, _ = fmt.Fprintf(w, `{"data":[%s]}`, envSecretForm("prj_1"))
					}
					return
				case http.MethodPost:
					if n := posts.Add(1); n == 1 || tc.failAgain && n == 2 {
						w.WriteHeader(tc.status)
						_, _ = io.WriteString(w, envSecretValue)
						return
					}
				}
				w.WriteHeader(http.StatusNoContent)
			})
			first := sink.LastPublishedControl()
			input := fmt.Sprintf(`{"value":%q,"scope":%q}`, envSecretValue, tc.scope)
			err := answerEnvSecret(t, controls, sink, input)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "saved PROBE_API_KEY")
			assert.Contains(t, err.Error(), tc.scope)
			assert.NotContains(t, err.Error(), envSecretValue)
			require.EqualValues(t, 1, recoveries.Load())
			for n := 1; ; n++ {
				require.NoError(t, controls.reconcilePending("form", "ses_1"))
				assert.EqualValues(t, n, posts.Load(), "a snapshot must not acknowledge the form automatically")
				if tc.withdrawn {
					assert.Len(t, sink.PublishedControls(), 1)
					assert.Equal(t, []string{first.RequestID}, sink.CanceledControls())
					return
				}
				req := sink.LastPublishedControl()
				require.NotEqual(t, first.InstanceID, req.InstanceID)
				assert.NotContains(t, string(req.Payload), envSecretValue)
				prompt := agenttest.ControlPromptOf(opencodeProvider{}, req.Payload)
				require.False(t, controlprompt.AsksSecret(prompt))
				form := prompt.GetElicitation()
				require.NotNil(t, form)
				assert.Contains(t, form.Message, "PROBE_API_KEY")
				assert.Contains(t, form.Message, tc.scope)
				assert.JSONEq(t, `{"type":"object","properties":{},"additionalProperties":false}`, form.SchemaJson)
				_, err = agenttest.AnswerControl(opencodeProvider{}, req.Payload, req.RequestID, secretFormDecision(input))
				require.Error(t, err, "a confirmation cannot supply another secret")
				old := agent.RawInput{ControlInstanceID: first.InstanceID, Data: []byte(fmt.Sprintf(`{"request_id":%q,"cancel":true}`, req.RequestID))}
				require.ErrorIs(t, controls.answer(old), agent.ErrControlInstanceReplaced)
				if tc.cancel {
					require.NoError(t, controls.answer(sink.Answer(req.RequestID, old.Data)))
					break
				}
				err = answerEnvSecret(t, controls, sink, "{}")
				if tc.failAgain && n == 1 {
					require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
					assert.NotContains(t, err.Error(), envSecretValue)
					continue
				}
				require.NoError(t, err)
				break
			}
			var puts int
			for _, call := range server.recorded() {
				switch call.method {
				case http.MethodPut:
					puts++
				case http.MethodPost:
					assert.Equal(t, map[string]any{"answer": map[string]any{"status": "saved", "scope": tc.scope}}, call.body)
				case http.MethodDelete:
					assert.True(t, tc.cancel)
				}
			}
			assert.Equal(t, 1, puts)
			want := int32(2)
			if tc.cancel {
				want = 1
			} else if tc.failAgain {
				want = 3
			}
			assert.Equal(t, want, posts.Load())
		})
	}
}

func TestOpenCodeControlsCancelTheSecretRequestWithoutAStore(t *testing.T) {
	t.Parallel()
	controls, sink, server, _ := newEnvSecretControls(t, noContent)
	requestID := sink.LastPublishedControl().RequestID
	require.NoError(t, controls.answer(sink.Answer(requestID, []byte(`{"request_id":"`+requestID+`","cancel":true}`))))
	assert.Equal(t, []envSecretCall{
		{method: http.MethodDelete, path: "/api/session/ses_1/form/frm_1", query: map[string][]string{}},
	}, server.recorded())
	assert.Equal(t, []string{requestID}, sink.CanceledControls())
}

// A store that fails cancels the form with the reason, so the tool fails and the
// model reads why. The form never reads `saved`, and neither the reason nor the
// error states the value, although OpenCode's reply repeats it.
func TestOpenCodeControlsCancelTheSecretRequestWhenTheStoreFails(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		store  func(w http.ResponseWriter)
		reason string
	}{
		"a refusal": {
			func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"name":"InvalidRequestError","data":{"message":"Expected a valid value, got \"` + envSecretValue + `\"","field":"value"}}`))
			},
			"OpenCode refused to store PROBE_API_KEY (HTTP 400)",
		},
		"a server failure": {
			func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(envSecretValue))
			},
			"OpenCode did not confirm that it stored PROBE_API_KEY (HTTP 503)",
		},
		"a lost connection": {
			func(http.ResponseWriter) { panic(http.ErrAbortHandler) },
			"OpenCode did not confirm that it stored PROBE_API_KEY",
		},
	} {
		controls, sink, server, recoveries := newEnvSecretControls(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				tc.store(w)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
		requestID := sink.LastPublishedControl().RequestID
		err := answerEnvSecret(t, controls, sink, `{"value":"`+envSecretValue+`","scope":"project"}`)
		require.Error(t, err, name)
		assert.Equal(t, tc.reason, err.Error(), name)
		assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain, name)
		calls := server.recorded()
		require.Len(t, calls, 2, name)
		assert.Equal(t, http.MethodPut, calls[0].method, name)
		assert.Equal(t, envSecretCall{method: http.MethodDelete, path: "/api/session/ses_1/form/frm_1", query: map[string][]string{"message": {tc.reason}}}, calls[1], name)
		assert.Equal(t, []string{requestID}, sink.CanceledControls(), "the cancel settles the request: %s", name)
		assert.Zero(t, recoveries.Load(), name)
	}
}

// A cancel that OpenCode does not confirm after a failed store leaves the form's
// state unknown, so the Worker records an uncertain delivery and recovers the
// pending forms, as for every reply. The error still states no value.
func TestOpenCodeControlsRecoverWhenTheCancelOfAFailedStoreIsUncertain(t *testing.T) {
	t.Parallel()
	controls, sink, _, recoveries := newEnvSecretControls(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(envSecretValue))
			return
		}
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("the upstream failed"))
	})
	err := answerEnvSecret(t, controls, sink, `{"value":"`+envSecretValue+`","scope":"project"}`)
	require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
	assert.Contains(t, err.Error(), "OpenCode refused to store PROBE_API_KEY (HTTP 400)")
	assert.NotContains(t, err.Error(), envSecretValue, "the reply of the store never reaches the error")
	assert.Equal(t, int32(1), recoveries.Load())
	assert.Empty(t, sink.CanceledControls(), "the request stays until the recovery reads OpenCode's forms")
}

// The secret of a stored answer that names no secret request, and the native
// answer of a secret request, reach OpenCode never: the registry refuses each
// before it sends a request.
func TestOpenCodeControlsRefuseASecretAnswerOfTheWrongShape(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	controls, err := newOpenCodeControls(t.Context(), rpc, func() {})
	require.NoError(t, err)
	t.Cleanup(controls.close)
	sink := &agenttest.ControlSink{}
	owner := testControlOwner(sink)
	require.NoError(t, controls.publishForm(owner, testNativeForm()))
	form := sink.LastPublishedControl().RequestID
	secret := `"secret":{"value":"` + envSecretValue + `","scope":"global"}`
	assert.Error(t, controls.answer(sink.Answer(form, []byte(`{"request_id":"`+form+`",`+secret+`}`))), "a form of another kind takes no secret")

	// The secret request reuses the ID of the form, so the form leaves first.
	controls.retire("form", owner.nativeSessionID, "frm_1")
	require.NoError(t, controls.publishForm(owner, json.RawMessage(envSecretForm(""))))
	request := sink.LastPublishedControl().RequestID
	assert.Error(t, controls.answer(sink.Answer(request, []byte(`{"request_id":"`+request+`","answer":{"status":"saved","scope":"global"}}`))), "a secret request takes no native answer")
	assert.Error(t, controls.answer(sink.Answer(request, []byte(`{"request_id":"`+request+`","secret":{"value":"`+envSecretValue+`","scope":"project"}}`))), "the scope of a project needs a project")
	assert.Zero(t, calls.Load())
}
