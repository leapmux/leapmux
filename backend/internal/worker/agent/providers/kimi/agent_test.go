package kimi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// promptBody is the part of POST .../prompts a test reads.
type promptBody struct {
	PromptID string           `json:"prompt_id"`
	Content  []map[string]any `json:"content"`
	AgentID  string           `json:"agent_id"`
}

func decodePrompt(t *testing.T, request fakeKapRequest) promptBody {
	t.Helper()
	var body promptBody
	require.NoError(t, json.Unmarshal(request.Body, &body))
	return body
}

func TestKimiSendInput(t *testing.T) {
	t.Parallel()

	t.Run("posts the prompt to the main agent", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		receipt, err := rig.agent.SendInput("Explain the build.", nil)
		require.NoError(t, err)

		prompts := rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/prompts"))
		require.Len(t, prompts, 1)
		body := decodePrompt(t, prompts[0])
		assert.Equal(t, agent.NativeInputReceipt{SessionID: rig.sessionID(), InputID: body.PromptID}, receipt)
		assert.Empty(t, body.AgentID, "the main agent is the server's default")
		assert.Equal(t, []map[string]any{{"type": "text", "text": "Explain the build."}}, body.Content)

		rig.agent.Mu.Lock()
		active := rig.agent.turnActive
		rig.agent.Mu.Unlock()
		assert.False(t, active, "the native running header moves the turn flag; the POST reply does not")
	})

	t.Run("refuses input while a turn runs", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.startPublicMainTurn(t, "t0", 0, `{"kind":"user"}`)
		err := agenttest.SendInput(rig.agent, "Another message.", nil)
		agenttest.AssertBusyRefusalRepublishesTheTurn(t, &rig.sink.Sink, rig.agent, err)
		var busy *agent.AgentBusyError
		require.ErrorAs(t, err, &busy)
		assert.True(t, busy.ActiveTurnSteerable, "the running main turn takes steering")
		assert.Empty(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/prompts")))
	})

	t.Run("validates the session", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		agenttest.AssertRejectsMissingAndReplacedSessions(t, rig.agent)
		receipt, err := rig.agent.SendInputForSession(rig.sessionID(), "Hello.", nil)
		require.NoError(t, err)
		prompts := rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/prompts"))
		require.Len(t, prompts, 1)
		assert.Equal(t, agent.NativeInputReceipt{SessionID: rig.sessionID(), InputID: decodePrompt(t, prompts[0]).PromptID}, receipt)
	})

	t.Run("refuses input once stopped", func(t *testing.T) {
		t.Parallel()
		a := newOfflineKimiAgent(t, &agenttest.Sink{})
		a.SetStoppedForTest(true)
		require.ErrorContains(t, agenttest.SendInput(a, "Hello.", nil), "stopped")
	})

	t.Run("refuses input with no session", func(t *testing.T) {
		t.Parallel()
		a := newOfflineKimiAgent(t, &agenttest.Sink{})
		a.sessionID = ""
		require.ErrorContains(t, agenttest.SendInput(a, "Hello.", nil), "no Kimi Code session")
	})

	t.Run("reports a refusal the server states as a clear failure", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts"), fakeKapReply{Code: 40001, Msg: "model not configured"})
		err := agenttest.SendInput(rig.agent, "Hello.", nil)
		require.Error(t, err)
		assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain)
		assert.Contains(t, err.Error(), "model not configured")
	})

	t.Run("reports a lost reply as an uncertain delivery", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts"), fakeKapReply{Drop: true})
		err := agenttest.SendInput(rig.agent, "Hello.", nil)
		require.ErrorIs(t, err, agent.ErrDeliveryUncertain, "the server may have taken the prompt, so the queue must not send it again")
	})

	t.Run("refuses an attachment before it sends", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		err := agenttest.SendInput(rig.agent, "Read this.", []*leapmuxv1.Attachment{{Filename: "spec.pdf", MimeType: "application/pdf"}})
		require.ErrorContains(t, err, "PDF")
		assert.Empty(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/prompts")))
	})

	// The current model decides whether an image travels: the server would take
	// an image for a text-only model and drop it on the way to the model.
	t.Run("sends an image to a model that takes images", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		data := []byte{0x89, 0x50, 0x4e, 0x47}
		require.NoError(t, agenttest.SendInput(rig.agent, "Look.", []*leapmuxv1.Attachment{{Filename: "shot.png", MimeType: "image/png", Data: data}}))
		prompts := rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/prompts"))
		require.Len(t, prompts, 1)
		assert.Equal(t, []map[string]any{
			{"type": "text", "text": "Look."},
			{"type": "image", "source": map[string]any{"kind": "base64", "media_type": "image/png", "data": base64.StdEncoding.EncodeToString(data)}},
		}, decodePrompt(t, prompts[0]).Content)
	})

	t.Run("refuses an image for a text-only model before it sends", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDModel, "kimi-text")})
		err := agenttest.SendInput(rig.agent, "Look.", []*leapmuxv1.Attachment{{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89}}})
		require.ErrorContains(t, err, "does not take images")
		assert.Empty(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/prompts")))
	})
}

func TestKimiBlockedPromptReleasesTheTurn(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{})
	rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts"), fakeKapReply{DataFor: func(request fakeKapRequest) any {
		return map[string]any{"prompt_id": decodePrompt(t, request).PromptID, "status": "blocked"}
	}})
	before := len(rig.sink.TurnActives())
	require.NoError(t, agenttest.SendInput(rig.agent, "The hook blocks this prompt.", nil))
	assert.Equal(t, []bool{false}, rig.sink.TurnActives()[before:], "the queue must receive the inactive state before dispatch returns")
}

func TestKimiPublishTurnActiveRaisesItsToken(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineKimiAgent(t, sink)
	agenttest.AssertRisingTurnTokens(t, sink, a)
}

func TestKimiSteerSkipsSubmitWhenTurnChangesDuringUpload(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{})
	native := &kimiOutputRig{agent: rig.agent, sink: rig.sink}
	native.startPublicTurn(t, kimiMainAgentID, "t0", 0)
	native.publicOpener(t, kimiMainAgentID, "t0", `{"kind":"user"}`)
	rig.fake.setBusy(rig.sessionID(), true)
	dir := t.TempDir()
	rig.agent.workingDir = dir

	replaced := false
	t.Cleanup(providerkit.BeforeUploadReturnsForTest(dir, func() {
		replaced = true
		native.endPublicTurn(t, kimiMainAgentID, "t0", 0, "completed")
		native.startPublicTurn(t, kimiMainAgentID, "t1", 1)
		native.publicOpener(t, kimiMainAgentID, "t1", `{"kind":"goal"}`)
	}))

	receipt, err := rig.agent.SteerInput(agent.SteerRequest{Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()}})
	require.True(t, replaced)
	assert.ErrorIs(t, err, agent.ErrNoActiveTurn)
	assert.Empty(t, receipt)
	assert.Empty(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/prompts")))
	assert.Empty(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/prompts:steer")))
	rig.agent.dispatchMu.Lock()
	defer rig.agent.finishDispatch()
	assert.Empty(t, rig.agent.promptSubmissions)
}

func TestKimiUploadRevalidationRechecksStopBusySessionAndModel(t *testing.T) {
	t.Parallel()

	t.Run("steer reports stopped rather than ErrNoActiveTurn when stop clears turn during upload", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		native := &kimiOutputRig{agent: rig.agent, sink: rig.sink}
		native.startPublicTurn(t, kimiMainAgentID, "t0", 0)
		native.publicOpener(t, kimiMainAgentID, "t0", `{"kind":"user"}`)
		dir := t.TempDir()
		rig.agent.workingDir = dir

		t.Cleanup(providerkit.BeforeUploadReturnsForTest(dir, func() {
			rig.agent.SetStoppedForTest(true)
			rig.agent.Mu.Lock()
			rig.agent.runs[kimiMainAgentID].conversation.activeTurnID = ""
			rig.agent.Mu.Unlock()
		}))

		_, err := rig.agent.SteerInput(agent.SteerRequest{Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()}})
		require.ErrorContains(t, err, "stopped")
		assert.NotErrorIs(t, err, agent.ErrNoActiveTurn)
	})

	t.Run("steer rechecks model image support after upload", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		native := &kimiOutputRig{agent: rig.agent, sink: rig.sink}
		native.startPublicTurn(t, kimiMainAgentID, "t0", 0)
		native.publicOpener(t, kimiMainAgentID, "t0", `{"kind":"user"}`)
		rig.agent.Mu.Lock()
		rig.agent.settings.model = "kimi-k2"
		rig.agent.Mu.Unlock()
		dir := t.TempDir()
		rig.agent.workingDir = dir

		t.Cleanup(providerkit.BeforeUploadReturnsForTest(dir, func() {
			rig.agent.Mu.Lock()
			rig.agent.settings.model = "kimi-text"
			rig.agent.Mu.Unlock()
		}))

		_, err := rig.agent.SteerInput(agent.SteerRequest{Attachments: []*leapmuxv1.Attachment{
			agenttest.PDFAttachment(),
			{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}},
		}})
		require.ErrorContains(t, err, "does not take images")
		assert.Empty(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/prompts")))
	})

	t.Run("root send rechecks busy and session change after upload", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			mutate func(*kimiTestRig, *kimiOutputRig)
			want   error
		}{
			{
				name: "busy turn starts",
				mutate: func(_ *kimiTestRig, native *kimiOutputRig) {
					native.startPublicTurn(t, kimiMainAgentID, "t0", 0)
				},
				want: agent.ErrAgentBusy,
			},
			{
				name: "session swaps",
				mutate: func(rig *kimiTestRig, _ *kimiOutputRig) {
					rig.agent.Mu.Lock()
					rig.agent.sessionID = "session_2"
					rig.agent.Mu.Unlock()
				},
				want: agent.ErrInputSessionChanged,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				rig := newKimiTestRig(t, agent.Options{})
				native := &kimiOutputRig{agent: rig.agent, sink: rig.sink}
				dir := t.TempDir()
				rig.agent.workingDir = dir
				t.Cleanup(providerkit.BeforeUploadReturnsForTest(dir, func() { tc.mutate(rig, native) }))

				_, err := rig.agent.SendInputForSession(rig.sessionID(), "", []*leapmuxv1.Attachment{agenttest.PDFAttachment()})
				require.ErrorIs(t, err, tc.want)
				assert.Empty(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/prompts")))
			})
		}
	})

	t.Run("steer reservation flushes queued output on dispatch unlock", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		native := &kimiOutputRig{agent: rig.agent, sink: rig.sink}
		native.startPublicTurn(t, kimiMainAgentID, "t0", 0)
		native.publicOpener(t, kimiMainAgentID, "t0", `{"kind":"user"}`)
		secondary := agent.OutputQueueFor(agent.NewProviderServices(&agenttest.Sink{}))
		require.NotNil(t, secondary)
		var ran atomic.Bool
		rig.agent.dispatchMu.Lock()
		err := rig.agent.queueOutputWrite(secondary, "deferred steer flush", func() error {
			ran.Store(true)
			return nil
		})
		var pendingErr *agent.PendingOutputError
		require.ErrorAs(t, err, &pendingErr)
		rig.agent.dispatchMu.Unlock()
		assert.False(t, ran.Load())

		_, err = rig.agent.reserveSteerPromptSubmission(kimiSteerTarget{sessionID: rig.sessionID(), turnID: "t0"}, "")
		require.NoError(t, err)
		assert.True(t, ran.Load(), "reserveSteerPromptSubmission must flush queued output via finishDispatch")
	})
}

func TestKimiSteerInput(t *testing.T) {
	t.Parallel()

	startTurn := func(t *testing.T, rig *kimiTestRig) {
		t.Helper()
		rig.startPublicMainTurn(t, "t0", 0, `{"kind":"user"}`)
		rig.fake.setBusy(rig.sessionID(), true)
	}

	for _, tc := range []struct{ name, stage, raw string }{
		{"no submission code", "submit", `{"data":%s}`},
		{"null submission code", "submit", `{"code":null,"data":%s}`},
		{"unconfirmed steer", "steer", "{}"},
		{"empty withdrawal", "abort", ""},
		{"missing withdrawal code", "abort", "{}"},
		{"null withdrawal code", "abort", `{"code":null}`},
		{"unverified abort acknowledgement", "abort", `{"data":{"aborted":true}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newKimiConversationRig(t)
			rig.startPublicTurn(t, kimiMainAgentID, "t0", 0)
			rig.publicOpener(t, kimiMainAgentID, "t0", `{"kind":"user"}`)
			var submits, steers, aborts atomic.Int32
			var id atomic.Value
			rig.agent.api = newKimiTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/prompts"):
					submits.Add(1)
					var body promptBody
					if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
						return
					}
					id.Store(body.PromptID)
					reply := fmt.Sprintf(`{"status":"queued","prompt_id":%q}`, body.PromptID)
					if tc.stage == "submit" {
						_, _ = fmt.Fprintf(w, tc.raw, reply)
						return
					}
					writeFakeKapEnvelope(w, 200, 0, "", json.RawMessage(reply))
				case strings.HasSuffix(r.URL.Path, "/prompts:steer"):
					steers.Add(1)
					if tc.stage == "steer" {
						_, _ = w.Write([]byte(tc.raw))
						return
					}
					writeFakeKapEnvelope(w, 200, 50000, "refused", nil)
				case strings.HasSuffix(r.URL.Path, ":abort"):
					aborts.Add(1)
					assert.Equal(t, kimiItemPath(rig.sessionID(), "prompts", id.Load().(string), kimiActionAbort), r.URL.Path)
					if tc.stage == "abort" {
						_, _ = w.Write([]byte(tc.raw))
						return
					}
					writeFakeKapEnvelope(w, 200, 0, "", map[string]bool{"aborted": true})
				default:
					t.Errorf("unexpected route %s", r.URL.Path)
				}
			})
			_, err := rig.agent.SteerInput(agent.SteerRequest{Content: "Guide."})
			require.Error(t, err)
			assert.Equal(t, int32(1), submits.Load())
			var want int32 = 1
			if tc.stage == "submit" {
				want = 0
			}
			assert.Equal(t, want, steers.Load())
			assert.Equal(t, want, aborts.Load())
			rig.agent.dispatchMu.Lock()
			defer rig.agent.finishDispatch()
			assert.ErrorIs(t, err, agent.ErrDeliveryUncertain)
			assert.Contains(t, rig.agent.promptSubmissions, id.Load())
		})
	}
	t.Run("withdraws on its own live deadline after cancelling the steer", func(t *testing.T) {
		t.Parallel()
		rig := newKimiConversationRig(t)
		rig.startPublicTurn(t, kimiMainAgentID, "t0", 0)
		rig.publicOpener(t, kimiMainAgentID, "t0", `{"kind":"user"}`)
		fake, server := newFakeKap(t)
		session := rig.sessionID()
		fake.sessions[session] = &fakeKapSession{Busy: true}
		fake.reply("POST "+kimiSessionPath(session, "/prompts:steer"), fakeKapReply{Code: 50000, Msg: "refused"})
		var steer context.Context
		endpoint, err := providerkit.NewHTTPEndpoint(server.URL, func(r *http.Request) {
			providerkit.BearerAuth(fakeKapToken)(r)
			if strings.HasSuffix(r.URL.Path, ":steer") {
				steer = r.Context()
			}
			if strings.HasSuffix(r.URL.Path, ":abort") {
				require.NotNil(t, steer)
				assert.ErrorIs(t, steer.Err(), context.Canceled)
				_, ok := r.Context().Deadline()
				assert.True(t, ok)
				assert.NoError(t, r.Context().Err())
			}
		})
		require.NoError(t, err)
		t.Cleanup(endpoint.Close)
		rig.agent.api = &kimiClient{endpoint: endpoint}
		_, err = rig.agent.SteerInput(agent.SteerRequest{Content: "Guide."})
		require.ErrorContains(t, err, "refused")
		require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
		submits := fake.requestsTo("POST " + kimiSessionPath(session, "/prompts"))
		require.Len(t, submits, 1)
		id := decodePrompt(t, submits[0]).PromptID
		require.Len(t, fake.requestsTo("POST "+kimiItemPath(session, "prompts", id, kimiActionAbort)), 1)
	})
	t.Run("steers the queued prompt into the running turn", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		startTurn(t, rig)
		receipt, err := rig.agent.SteerInput(agent.SteerRequest{Content: "Use the other file."})
		require.NoError(t, err)
		prompts := rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/prompts"))
		require.Len(t, prompts, 1)
		promptID := decodePrompt(t, prompts[0]).PromptID
		assert.Equal(t, agent.NativeInputReceipt{SessionID: rig.sessionID(), InputID: promptID}, receipt)
		steers := rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/prompts:steer"))
		require.Len(t, steers, 1, "the queued prompt is steered by the id the POST returned")
		assert.JSONEq(t, fmt.Sprintf(`{"prompt_ids":[%q]}`, promptID), string(steers[0].Body))
		assert.Empty(t, rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "prompts", promptID, kimiActionAbort)))
	})

	for _, origin := range []string{`{"kind":"goal"}`, `{"kind":"user"}`} {
		t.Run("leaves the prompt queued after a replacement turn "+origin, func(t *testing.T) {
			t.Parallel()
			rig := newKimiTestRig(t, agent.Options{})
			startTurn(t, rig)
			native := &kimiOutputRig{agent: rig.agent, sink: rig.sink}
			path := "POST " + kimiSessionPath(rig.sessionID(), "/prompts")
			rig.fake.reply(path, fakeKapReply{
				BeforeReply: func() {
					native.endPublicTurn(t, kimiMainAgentID, "t0", 0, "completed")
					native.startPublicTurn(t, kimiMainAgentID, "t1", 1)
					native.publicOpener(t, kimiMainAgentID, "t1", origin)
				},
				DataFor: func(request fakeKapRequest) any {
					return map[string]any{"prompt_id": decodePrompt(t, request).PromptID, "status": kimiPromptQueued}
				},
			})

			receipt, err := rig.agent.SteerInput(agent.SteerRequest{Content: "Use the other file."})
			require.NoError(t, err)
			prompts := rig.fake.requestsTo(path)
			require.Len(t, prompts, 1)
			promptID := decodePrompt(t, prompts[0]).PromptID
			assert.Equal(t, agent.NativeInputReceipt{SessionID: rig.sessionID(), InputID: promptID}, receipt)
			assert.Empty(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/prompts:steer")))
			assert.Empty(t, rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "prompts", promptID, kimiActionAbort)))
		})
	}

	for _, test := range []struct {
		name string
		data any
	}{
		{"missing steer data", nil},
		{"unconfirmed steer", map[string]any{"steered": false}},
		{"missing promoted ID", map[string]any{"steered": true}},
		{"another promoted ID", map[string]any{"steered": true, "prompt_ids": []string{"other"}}},
		{"multiple promoted IDs", map[string]any{"steered": true, "prompt_ids": []string{"one", "two"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			rig := newKimiTestRig(t, agent.Options{})
			startTurn(t, rig)
			rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts:steer"), fakeKapReply{Data: test.data})
			_, err := rig.agent.SteerInput(agent.SteerRequest{Content: "Use the other file."})
			require.ErrorContains(t, err, "confirm")
			assert.ErrorIs(t, err, agent.ErrDeliveryUncertain)
			requests := rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/prompts"))
			require.Len(t, requests, 1)
			promptID := decodePrompt(t, requests[0]).PromptID
			assert.Len(t, rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "prompts", promptID, kimiActionAbort)), 1)
		})
	}

	t.Run("retains the prompt when withdrawal did not abort it", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		startTurn(t, rig)
		rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts"), fakeKapReply{DataFor: func(request fakeKapRequest) any {
			promptID := decodePrompt(t, request).PromptID
			rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts:steer"), fakeKapReply{Code: 50000})
			rig.fake.reply("POST "+kimiItemPath(rig.sessionID(), "prompts", promptID, kimiActionAbort), fakeKapReply{Data: map[string]bool{"aborted": false}})
			return map[string]any{"prompt_id": promptID, "status": kimiPromptQueued}
		}})
		_, err := rig.agent.SteerInput(agent.SteerRequest{Content: "Use the other file."})
		require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
		assert.Len(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/prompts")), 1)
		rig.agent.dispatchMu.Lock()
		assert.Len(t, rig.agent.promptSubmissions, 1)
		rig.agent.finishDispatch()
	})

	t.Run("needs a running turn", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		require.ErrorIs(t, agenttest.SteerInput(rig.agent, agent.SteerRequest{Content: "Too late."}), agent.ErrNoActiveTurn)
		assert.True(t, rig.agent.SupportsSteering())
	})

	t.Run("delivers a prompt that started a turn of its own", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.startPublicMainTurn(t, "t0", 0, `{"kind":"user"}`)
		// The server ended the turn before the prompt arrived, so the prompt ran.
		receipt, err := rig.agent.SteerInput(agent.SteerRequest{Content: "Also this."})
		require.NoError(t, err)
		requests := rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/prompts"))
		require.Len(t, requests, 1)
		assert.Equal(t, agent.NativeInputReceipt{SessionID: rig.sessionID(), InputID: decodePrompt(t, requests[0]).PromptID}, receipt)
		for _, route := range rig.fake.routes() {
			assert.NotContains(t, route, ":steer")
		}
	})

	t.Run("delivers a prompt the turn end launched", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		startTurn(t, rig)
		rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts"), fakeKapReply{DataFor: func(request fakeKapRequest) any {
			promptID := decodePrompt(t, request).PromptID
			rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts:steer"), fakeKapReply{Code: kimiCodePromptNotPending})
			return map[string]any{"prompt_id": promptID, "status": kimiPromptQueued}
		}})
		require.NoError(t, agenttest.SteerInput(rig.agent, agent.SteerRequest{Content: "Also this."}))
		assert.Empty(t, rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "prompts", decodePrompt(t, rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/prompts"))[0]).PromptID, kimiActionAbort)))
	})

	t.Run("retains the receipt when the native echo arrives before a steer error", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		startTurn(t, rig)
		native := &kimiOutputRig{agent: rig.agent, sink: rig.sink}
		rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts"), fakeKapReply{DataFor: func(request fakeKapRequest) any {
			promptID := decodePrompt(t, request).PromptID
			rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts:steer"), fakeKapReply{
				Code: 50000, Msg: "steer reply failed", BeforeReply: func() {
					native.endPublicTurn(t, kimiMainAgentID, "t0", 0, "completed")
					native.startPublicTurn(t, kimiMainAgentID, "t1", 1)
					native.conversationFrame(t, `{"type":"item.ended","turn_id":"t1","item":`+
						kimiPublicPromptItem(t, promptID, "opener", promptID)+`}`)
				},
			})
			return map[string]any{"prompt_id": promptID, "status": kimiPromptQueued}
		}})
		receipt, err := rig.agent.SteerInput(agent.SteerRequest{Content: "Also this."})
		require.NoError(t, err)
		requests := rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/prompts"))
		require.Len(t, requests, 1)
		promptID := decodePrompt(t, requests[0]).PromptID
		assert.Equal(t, agent.NativeInputReceipt{SessionID: rig.sessionID(), InputID: promptID}, receipt)
		assert.Empty(t, rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "prompts", promptID, kimiActionAbort)))
	})

	t.Run("recognizes a delayed echo after an ambiguous steer and accepted abort", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		startTurn(t, rig)
		native := &kimiOutputRig{agent: rig.agent, sink: rig.sink}
		submitPath := "POST " + kimiSessionPath(rig.sessionID(), "/prompts")
		steerPath := "POST " + kimiSessionPath(rig.sessionID(), "/prompts:steer")
		rig.fake.reply(submitPath, fakeKapReply{DataFor: func(request fakeKapRequest) any {
			promptID := decodePrompt(t, request).PromptID
			rig.fake.reply(steerPath, fakeKapReply{Data: map[string]any{"steered": true}})
			rig.fake.reply("POST "+kimiItemPath(rig.sessionID(), "prompts", promptID, kimiActionAbort),
				fakeKapReply{Data: map[string]bool{"aborted": true}})
			return map[string]any{"prompt_id": promptID, "status": kimiPromptQueued}
		}})

		receipt, err := rig.agent.SteerInput(agent.SteerRequest{Content: "Also this."})
		assert.ErrorIs(t, err, agent.ErrDeliveryUncertain)
		assert.Empty(t, receipt)
		prompts := rig.fake.requestsTo(submitPath)
		require.Len(t, prompts, 1)
		promptID := decodePrompt(t, prompts[0]).PromptID
		assert.Len(t, rig.fake.requestsTo(steerPath), 1)
		assert.Len(t, rig.fake.requestsTo("POST "+kimiItemPath(rig.sessionID(), "prompts", promptID, kimiActionAbort)), 1)
		assert.False(t, kimiPromptObserved(rig.agent, promptID))
		native.conversationFrame(t, `{"type":"item.ended","turn_id":"t0","item":`+
			kimiPublicPromptItem(t, "steered", "steer", promptID)+`}`)
		assert.True(t, kimiPromptObserved(rig.agent, promptID), "the late echo settles the retained prompt identity")
		assert.Len(t, rig.fake.requestsTo(submitPath), 1)
	})

	t.Run("reports an uncertain delivery when the withdrawal fails too", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		startTurn(t, rig)
		rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts"), fakeKapReply{DataFor: func(request fakeKapRequest) any {
			promptID := decodePrompt(t, request).PromptID
			rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts:steer"), fakeKapReply{Code: 50000, Msg: "boom"})
			rig.fake.reply("POST "+kimiItemPath(rig.sessionID(), "prompts", promptID, kimiActionAbort), fakeKapReply{Code: 50000, Msg: "boom"})
			return map[string]any{"prompt_id": promptID, "status": kimiPromptQueued}
		}})
		require.ErrorIs(t, agenttest.SteerInput(rig.agent, agent.SteerRequest{Content: "Also this."}), agent.ErrDeliveryUncertain)
	})

	t.Run("refuses a prompt id the server would not issue", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		startTurn(t, rig)
		rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts"), fakeKapReply{Data: map[string]any{"prompt_id": "../x", "status": kimiPromptQueued}})
		require.ErrorContains(t, agenttest.SteerInput(rig.agent, agent.SteerRequest{Content: "Also this."}), "prompt id")
	})

	t.Run("refuses once stopped", func(t *testing.T) {
		t.Parallel()
		a := newOfflineKimiAgent(t, &agenttest.Sink{})
		a.SetStoppedForTest(true)
		require.ErrorContains(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "Hello."}), "stopped")
	})

	t.Run("reports a prompt the server refuses and steers nothing", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		startTurn(t, rig)
		rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts"), fakeKapReply{Code: 40001, Msg: "prompt too long"})
		err := agenttest.SteerInput(rig.agent, agent.SteerRequest{Content: "Also this."})
		require.ErrorContains(t, err, "prompt too long")
		assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain, "the server stated that it took nothing")
		for _, route := range rig.fake.routes() {
			assert.NotContains(t, route, ":steer")
		}
	})

	t.Run("refuses an attachment before it posts", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		startTurn(t, rig)
		err := agenttest.SteerInput(rig.agent, agent.SteerRequest{Content: "Read this.", Attachments: []*leapmuxv1.Attachment{{Filename: "a.bin", MimeType: "application/octet-stream", Data: []byte{0xff, 0x00}}}})
		require.ErrorContains(t, err, "binary")
		assert.Empty(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/prompts")))
	})
}

// Kimi Code steers only into a turn that a tracked prompt started: the user's
// own, a skill activation, or a plugin command. loopService.steer refuses every
// other turn with PROMPT_NOT_FOUND, and the steered text would wait in the
// server's queue behind that turn.
func TestKimiTurnSteerability(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name, origin string
		steerable    bool
	}{
		{"human prompt", `{"kind":"user"}`, true},
		{"skill command", `{"kind":"skill","name":"review"}`, true},
		{"plugin command", `{"kind":"plugin_command","plugin_id":"checks","command":"review"}`, true},
		{"system prompt", `{"kind":"system"}`, false},
		{"goal continuation", `{"kind":"goal"}`, false},
		{"scheduler", `{"kind":"cron","job_id":"daily","schedule":"0 9 * * *","recurring":true,"coalesced_count":0,"stale":false}`, false},
		{"retry", `{"kind":"retry"}`, false},
		{"hook", `{"kind":"hook","hook_event":"UserPromptSubmit"}`, false},
		{"an opener has not arrived", "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			rig := newKimiTestRig(t, agent.Options{})
			rig.startPublicMainTurn(t, "t0", 0, test.origin)
			rig.fake.setBusy(rig.sessionID(), true)
			assert.Equal(t, agent.TurnState{Active: true, Steerable: test.steerable}, rig.agent.PublishTurnActive())
			var busy *agent.AgentBusyError
			require.ErrorAs(t, agenttest.SendInput(rig.agent, "More.", nil), &busy)
			assert.Equal(t, test.steerable, busy.ActiveTurnSteerable)
			if !test.steerable {
				assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_UNSPECIFIED, rig.sink.TurnKinds()[0])
				require.ErrorAs(t, agenttest.SteerInput(rig.agent, agent.SteerRequest{Content: "More."}), &busy)
				assert.False(t, busy.ActiveTurnSteerable)
			}
			assert.Empty(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/prompts")))
		})
	}

	t.Run("a turn end clears the steerability with the turn", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.startPublicMainTurn(t, "t0", 0, `{"kind":"user"}`)
		native := &kimiOutputRig{agent: rig.agent, sink: rig.sink}
		native.endPublicTurn(t, kimiMainAgentID, "t0", 0, "completed")
		rig.startPublicMainTurn(t, "t1", 1, `{"kind":"cron","job_id":"daily","schedule":"0 9 * * *","recurring":true,"coalesced_count":0,"stale":false}`)
		assert.Equal(t, agent.TurnState{Active: true, Steerable: false}, rig.agent.PublishTurnActive())
	})
}

func TestKimiSendRawInput(t *testing.T) {
	t.Parallel()

	t.Run("the raw abort frame interrupts the running turn", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.startPublicMainTurn(t, "t0", 0, `{"kind":"user"}`)
		require.NoError(t, rig.agent.SendRawInput(agent.RawInput{Data: []byte(`{"action":"abort"}`)}))
		assert.Len(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), kimiActionCancel)), 1)
	})

	t.Run("an interrupt with no turn sends nothing", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		require.NoError(t, rig.agent.Interrupt(agent.StopContext{}))
		assert.Empty(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), kimiActionCancel)))
	})

	t.Run("anything else is a control response", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		err := rig.agent.SendRawInput(agent.RawInput{Data: []byte(`{"type":"control_response","response":{"request_id":"approval_1","response":{"decision":"approved"}}}`)})
		require.ErrorIs(t, err, errKimiControlGone, "no request of that id is pending")
		require.Error(t, rig.agent.SendRawInput(agent.RawInput{Data: []byte(`not json`)}))
	})

	t.Run("refuses once stopped", func(t *testing.T) {
		t.Parallel()
		a := newOfflineKimiAgent(t, &agenttest.Sink{})
		a.SetStoppedForTest(true)
		require.ErrorContains(t, a.SendRawInput(agent.RawInput{Data: []byte(`{"action":"abort"}`)}), "stopped")
	})
}

func TestIsKimiRawAbort(t *testing.T) {
	t.Parallel()

	assert.True(t, isKimiRawAbort([]byte(`{"action":"abort"}`)))
	for _, other := range []string{``, `not json`, `{}`, `{"action":"compact"}`, `{"type":"abort"}`, `{"method":"session/stop"}`} {
		assert.False(t, isKimiRawAbort([]byte(other)), other)
	}
}

func TestKimiHandleOutputSkipsAFrameThatIsNotJSON(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineKimiAgent(t, sink)
	a.HandleOutput([]byte(`not json`))
	a.HandleOutput([]byte(`{"type":"assistant.delta","session_id":"session_1"}`))
	assert.Zero(t, sink.MessageCount())
	assert.Empty(t, sink.TurnActives())
}

// The stream's dispatcher and HandleOutput both reach the event handlers, and
// dispatchMu serializes them. Frames that arrive from many goroutines at once
// must leave every call closed and publish a repeated request once.
func TestKimiDispatchIsSafeForConcurrentFrames(t *testing.T) {
	t.Parallel()
	rig := newKimiConversationRig(t)
	rig.startPublicTurn(t, kimiMainAgentID, "t0", 0)
	const calls = 32
	approval := kimiEventFrame(t, "session_1", approvalEvent("approval_1", map[string]any{"kind": "command", "command": "ls"}))
	var wg sync.WaitGroup
	for i := range calls {
		id := fmt.Sprintf("call_%d", i)
		common := fmt.Sprintf(`"type":"tool_call","item_id":%q,"name":"Read","created_at":"2026-11-18T00:00:00Z","started_at":"2026-11-18T00:00:00Z","input":{"path":%q}`, id, id)
		open := kimiConversationTestFrame(t, rig.sessionID(), kimiMainAgentID, `{"type":"item.started","turn_id":"t0","item":{`+common+`,"status":"running","stage":"executing"}}`)
		progress := kimiConversationTestFrame(t, rig.sessionID(), kimiMainAgentID, fmt.Sprintf(`{"type":"item.delta","turn_id":"t0","item_id":%q,"field":"output","delta":"x"}`, id))
		closed := kimiConversationTestFrame(t, rig.sessionID(), kimiMainAgentID, `{"type":"item.ended","turn_id":"t0","item":{`+common+`,"status":"ended","outcome":"completed","output":"ok"}}`)
		wg.Go(func() {
			rig.agent.HandleOutput(open)
			rig.agent.HandleOutput(progress)
			rig.agent.HandleOutput(closed)
			rig.agent.HandleOutput(closed)
			rig.agent.HandleOutput(approval)
		})
	}
	wg.Wait()
	rig.endPublicTurn(t, kimiMainAgentID, "t0", 0, "completed")
	awaitKimiTestOutput(t, rig.agent.sink)
	assert.Equal(t, 1, rig.sink.PublishedControlCount(), "a request delivered concurrently publishes once")
	rows := rig.sink.Messages()
	require.Len(t, rows, 2*calls+1)
	requests := make(map[string]string, calls)
	results := make(map[string]string, calls)
	for _, row := range rows[:len(rows)-1] {
		view, err := decodeKimiConversationRecord(row.Content)
		require.NoError(t, err)
		require.NotNil(t, view.item)
		if view.record.Role == contracts.KimiConversationRecordRoleRequest {
			assert.NotContains(t, requests, view.item.ItemID)
			requests[view.item.ItemID] = row.SpanID
		} else {
			assert.Equal(t, contracts.KimiConversationRecordRoleResult, view.record.Role)
			assert.True(t, row.Closing)
			assert.NotContains(t, results, view.item.ItemID)
			results[view.item.ItemID] = row.SpanID
		}
	}
	require.Len(t, requests, calls)
	assert.Equal(t, requests, results, "each native tool closes its own span exactly once")
	require.True(t, rows[len(rows)-1].TurnEnd)
	count, present := metadataField(t, rows[len(rows)-1], contracts.MessageMetadataFieldToolUses)
	require.True(t, present)
	assert.JSONEq(t, fmt.Sprint(calls), string(count))
}

func observeKimiPDF(t *testing.T, rig *kimiTestRig) <-chan error {
	t.Helper()
	observed := make(chan error, 1)
	dir := rig.agent.workingDir
	rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/prompts"), fakeKapReply{
		DataFor: func(request fakeKapRequest) any {
			var body promptBody
			err := json.Unmarshal(request.Body, &body)
			if err == nil {
				if len(body.Content) != 1 {
					err = fmt.Errorf("Kimi received %d content blocks, want one", len(body.Content))
				} else {
					text, _ := body.Content[0]["text"].(string)
					err = agenttest.CheckPDFPrompt(dir, text)
				}
			}
			select {
			case observed <- err:
			default:
				t.Error("Kimi received an extra PDF input request")
			}
			return rig.fake.defaultReply(request)
		},
	})
	return observed
}

func checkKimiPDF(t *testing.T, rig *kimiTestRig, observed <-chan error, mixed bool, receiver string) string {
	t.Helper()
	requests := rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/prompts"))
	require.Len(t, requests, 1)
	require.Len(t, observed, 1)
	require.NoError(t, <-observed)
	body := decodePrompt(t, requests[0])
	assert.Equal(t, receiver, body.AgentID)
	require.Len(t, body.Content, 1)
	text := body.Content[0]["text"].(string)
	assert.Equal(t, mixed, strings.Contains(text, "KEEP_TEXT"))
	return body.PromptID
}

func TestPDFPathDelivery(t *testing.T) {
	t.Parallel()
	for _, steer := range []bool{false, true} {
		for _, mixed := range []bool{false, true} {
			t.Run(fmt.Sprintf("steer=%t/mixed=%t", steer, mixed), func(t *testing.T) {
				t.Parallel()
				rig := newKimiTestRig(t, agent.Options{})
				rig.agent.workingDir = t.TempDir()
				assertUnsubmitted := func(receipt agent.NativeInputReceipt) {
					t.Helper()
					assert.Empty(t, receipt)
					assert.Empty(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/prompts")))
					assert.Empty(t, rig.fake.requestsTo("POST "+kimiSessionPath(rig.sessionID(), "/prompts:steer")))
					rig.agent.dispatchMu.Lock()
					defer rig.agent.finishDispatch()
					assert.Empty(t, rig.agent.promptSubmissions)
				}
				receipt, err := rig.agent.SendInputForSession("stale", "", []*leapmuxv1.Attachment{agenttest.PDFAttachment()})
				require.ErrorIs(t, err, agent.ErrInputSessionChanged)
				assertUnsubmitted(receipt)
				if steer {
					rig.startPublicMainTurn(t, "t0", 0, `{"kind":"user"}`)
					rig.fake.setBusy(rig.sessionID(), true)
				}
				observed := observeKimiPDF(t, rig)
				agenttest.PDFDispatch(t, rig.agent.workingDir, mixed, func(text string, files []*leapmuxv1.Attachment) error {
					var receipt agent.NativeInputReceipt
					var err error
					if steer {
						receipt, err = rig.agent.SteerInput(agent.SteerRequest{Content: text, Attachments: files})
					} else {
						receipt, err = rig.agent.SendInputForSession(rig.sessionID(), text, files)
					}
					if err != nil {
						assertUnsubmitted(receipt)
					}
					return err
				})
				promptID := checkKimiPDF(t, rig, observed, mixed, "")
				if steer {
					promotions := rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/prompts:steer"))
					require.Len(t, promotions, 1)
					assert.JSONEq(t, string(agenttest.MustJSON(t, map[string][]string{"prompt_ids": {promptID}})), string(promotions[0].Body))
				}
			})
		}
	}
}
