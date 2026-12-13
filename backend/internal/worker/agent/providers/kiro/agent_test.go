package kiro

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// kiroTestSession is the session id that the test peer attaches.
const kiroTestSession = "session-1"

// newKiroAgent builds a Kiro agent over a fake peer that answers each request
// through respond, with Kiro's own hooks and a recording sink.
func newKiroAgent(t *testing.T, opts agent.Options, respond func(agenttest.RecordedRequest) agenttest.RPCReply) (*Agent, *agenttest.ControlSink, func() []agenttest.RecordedRequest) {
	t.Helper()
	if respond == nil {
		respond = func(agenttest.RecordedRequest) agenttest.RPCReply {
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		}
	}
	a, requests := acptest.NewAgentForRPCWithRequestResponder(t,
		func() *Agent { return &Agent{} },
		func(a *Agent) *acp.Base { return &a.Base },
		respond,
	)
	sink := &agenttest.ControlSink{}
	a.SetSinkForTest(agent.NewProviderServices(sink))
	a.WireTurnActiveForTest()
	*a.HooksForTest() = a.configure(opts)
	return a, sink, requests
}

// frame encodes one JSON-RPC message that the agent reads.
func frame(t *testing.T, message map[string]any) []byte {
	t.Helper()
	message["jsonrpc"] = "2.0"
	data, err := json.Marshal(message)
	require.NoError(t, err)
	return data
}

// sessionUpdate encodes one standard ACP session update.
func sessionUpdate(t *testing.T, sessionID string, update map[string]any) []byte {
	t.Helper()
	return frame(t, map[string]any{
		"method": "session/update",
		"params": map[string]any{"sessionId": sessionID, "update": update},
	})
}

// infoUpdate encodes one session_info_update of the main session, with its
// `_meta.kiro` fields.
func infoUpdate(t *testing.T, kiro map[string]any) []byte {
	t.Helper()
	return sessionUpdate(t, kiroTestSession, infoUpdateObject(kiro))
}

// infoUpdateObject is the update object of one session_info_update.
func infoUpdateObject(kiro map[string]any) map[string]any {
	return map[string]any{
		"sessionUpdate": "session_info_update",
		"_meta":         map[string]any{"kiro": kiro},
	}
}

// messageChunk encodes one agent_message_chunk of the main session.
func messageChunk(t *testing.T, text string, kiro map[string]any) []byte {
	t.Helper()
	update := map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": text},
	}
	if kiro != nil {
		update["_meta"] = map[string]any{"kiro": kiro}
	}
	return sessionUpdate(t, kiroTestSession, update)
}

// syncPeer returns once the peer recorded every line that the agent wrote
// before the call. The peer reads the lines in order and answers this request
// only after it recorded each line before it, so a test that asserts that a
// line is ABSENT does not pass only because the peer did not read it yet.
func syncPeer(t *testing.T, a *Agent) {
	t.Helper()
	_, err := a.SendRequest("test/sync", nil, 30*time.Second)
	require.NoError(t, err)
}

// requestsFor returns the recorded requests of one method.
func requestsFor(requests []agenttest.RecordedRequest, method string) []agenttest.RecordedRequest {
	var out []agenttest.RecordedRequest
	for _, request := range requests {
		if request.Method == method {
			out = append(out, request)
		}
	}
	return out
}

// statusTexts returns the text of every agent status notification.
func statusTexts(sink *agenttest.ControlSink) []string {
	var out []string
	for _, notification := range sink.Notifications() {
		if notification[contracts.NotificationFieldType] == contracts.NotificationTypeAgentStatus {
			text, _ := notification[contracts.NotificationFieldText].(string)
			out = append(out, text)
		}
	}
	return out
}

// countNotifications counts the notifications of one type.

func kiroTestSteer(content string) agent.SteerRequest {
	return agent.SteerRequest{InputID: "queued-input", AttemptID: "dispatch", Content: content}
}

func TestKiroSteerInputSendsASessionSteer(t *testing.T) {
	t.Parallel()
	a, _, requests := newKiroAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == kiroSteerMethod {
			return agenttest.RPCReply{Result: json.RawMessage(`{"queued":true,"messageId":"steer-1"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.SetPromptActiveForTest(true)

	require.NoError(t, agenttest.SteerInput(a, kiroTestSteer("also mention bananas")))

	sent := requestsFor(requests(), kiroSteerMethod)
	require.Len(t, sent, 1)
	assert.Equal(t, kiroTestSession, sent[0].Params["sessionId"])
	assert.Equal(t, "also mention bananas", sent[0].Params["message"])
}

func TestKiroSteerInputRefusesAnIdleSession(t *testing.T) {
	t.Parallel()
	a, _, requests := newKiroAgent(t, agent.Options{}, nil)

	err := agenttest.SteerInput(a, agent.SteerRequest{Content: "late"})

	assert.ErrorIs(t, err, agent.ErrNoActiveTurn)

	// An image makes no difference: the queue keeps the input for the next
	// turn, as it keeps a text-only one.
	a.SetWorkingDirForTest(t.TempDir())
	request := kiroTestSteer("late")
	request.Attachments = []*leapmuxv1.Attachment{{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}}
	assert.ErrorIs(t, agenttest.SteerInput(a, request), agent.ErrNoActiveTurn)

	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), kiroSteerMethod), "no steer reaches Kiro with no turn to read it")
	assert.NoDirExists(t, filepath.Join(a.WorkingDir(), ".leapmux"), "an idle steer writes no image file")

	// Missing InputID on an active turn must also fail before writing any image.
	a.SetPromptActiveForTest(true)
	missingID := agent.SteerRequest{
		Content:     "missing id",
		Attachments: request.Attachments,
	}
	err = agenttest.SteerInput(a, missingID)
	require.ErrorContains(t, err, "input ID")
	assert.NoDirExists(t, filepath.Join(a.WorkingDir(), ".leapmux"), "a steer without an input ID writes no image file")
}

func TestKiroSteerInputRejectsTurnEndAndReplacementDuringImageUpload(t *testing.T) {
	t.Parallel()
	for _, replacement := range []bool{false, true} {
		name := "ended"
		if replacement {
			name = "replaced"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			finishPrompt := make(chan struct{})
			finishReplacement := make(chan struct{})
			releaseReplacement := sync.OnceFunc(func() { close(finishReplacement) })
			defer releaseReplacement()
			prompts := 0
			a, _, requests := newKiroAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
				switch req.Method {
				case acp.MethodSessionPrompt:
					prompts++
					finish := finishPrompt
					if prompts > 1 {
						finish = finishReplacement
					}
					select {
					case <-finish:
					case <-t.Context().Done():
					}
					return agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"end_turn"}`)}
				case kiroSteerMethod:
					return agenttest.RPCReply{Result: json.RawMessage(`{"queued":true,"messageId":"steer-1"}`)}
				default:
					return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
				}
			})
			dir := t.TempDir()
			a.SetWorkingDirForTest(dir)
			require.NoError(t, agenttest.SendInput(a, "Start a turn.", nil))
			require.True(t, a.PromptActive())

			uploadObserved := false
			t.Cleanup(providerkit.BeforeUploadReturnsForTest(dir, func() {
				uploadObserved = true
				close(finishPrompt)
				acptest.WaitPromptIdle(t, a)
				if replacement {
					testutil.RequireEventually(t, a.SessionMuForTest().TryLock,
						"the upload cannot wait for a prompt while holding the session lock")
					a.SessionMuForTest().Unlock()
					require.NoError(t, agenttest.SendInput(a, "Start a replacement turn.", nil))
					require.True(t, a.PromptActive())
				}
			}))

			request := kiroTestSteer("late")
			request.Attachments = []*leapmuxv1.Attachment{{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}}
			err := agenttest.SteerInput(a, request)
			require.True(t, uploadObserved, "the prompt must end before the upload returns")
			require.ErrorIs(t, err, agent.ErrNoActiveTurn)
			releaseReplacement()
			syncPeer(t, a)
			assert.Empty(t, requestsFor(requests(), kiroSteerMethod))
		})
	}
}

// The steer route takes text alone. A text file or a PDF sends the input in the
// next turn, and the steer writes none of its images then.
func TestKiroSteerInputRefusesAnAttachmentOtherThanAnImageAsUnsupported(t *testing.T) {
	t.Parallel()
	for _, attachment := range []*leapmuxv1.Attachment{
		{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("the notes")},
		{Filename: "spec.pdf", MimeType: "application/pdf", Data: []byte("%PDF-1.7")},
	} {
		t.Run(attachment.GetFilename(), func(t *testing.T) {
			t.Parallel()
			a, _, requests := newKiroAgent(t, agent.Options{}, nil)
			a.SetWorkingDirForTest(t.TempDir())
			a.SetPromptActiveForTest(true)

			err := agenttest.SteerInput(a, agent.SteerRequest{Content: "look", Attachments: []*leapmuxv1.Attachment{
				{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}},
				attachment,
			}})

			assert.ErrorIs(t, err, agent.ErrSteeringUnsupported, "the worker then keeps the message, attachments and all, for the next turn")
			assert.Contains(t, err.Error(), attachment.GetFilename())
			syncPeer(t, a)
			assert.Empty(t, requestsFor(requests(), kiroSteerMethod))
			assert.NoDirExists(t, filepath.Join(a.WorkingDir(), ".leapmux"), "a refused steer writes no image file")
		})
	}
}

// An image goes to a file under .leapmux/uploads/steer-images, and the steer's message states
// its path after the text.
func TestKiroSteerInputSavesAnImageToAFile(t *testing.T) {
	t.Parallel()
	a, _, requests := newKiroAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == kiroSteerMethod {
			return agenttest.RPCReply{Result: json.RawMessage(`{"queued":true,"messageId":"steer-1"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	workingDir := t.TempDir()
	a.SetWorkingDirForTest(workingDir)
	a.SetPromptActiveForTest(true)

	request := kiroTestSteer("look")
	request.Attachments = []*leapmuxv1.Attachment{{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}}
	require.NoError(t, agenttest.SteerInput(a, request))

	sent := requestsFor(requests(), kiroSteerMethod)
	require.Len(t, sent, 1)
	message, ok := sent[0].Params["message"].(string)
	require.True(t, ok)
	path, ok := strings.CutPrefix(message, "look\n\nAttached image, saved as a file. Read the file to see the image:\n- ")
	require.True(t, ok, "the message states the text, then the path: %q", message)
	assert.True(t, strings.HasPrefix(path, filepath.Join(workingDir, ".leapmux", "uploads", "steer-images")+string(filepath.Separator)), path)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, []byte{0x89, 'P', 'N', 'G'}, data)
}

// The session's working directory holds the image files, and it is empty
// until the session starts. A steer with an image then sends the input,
// image and all, in the next turn, and no steer reaches Kiro.
func TestKiroSteerInputRefusesAnImageWithoutAWorkingDirectory(t *testing.T) {
	t.Parallel()
	a, _, requests := newKiroAgent(t, agent.Options{}, nil)
	a.SetPromptActiveForTest(true)
	require.Empty(t, a.WorkingDir(), "precondition: no session gave the agent a working directory")

	request := kiroTestSteer("look")
	request.Attachments = []*leapmuxv1.Attachment{{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}}
	err := agenttest.SteerInput(a, request)

	require.ErrorIs(t, err, agent.ErrSteeringUnsupported)
	assert.Contains(t, err.Error(), `"shot.png"`)
	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), kiroSteerMethod))
}

func TestKiroSteerInputReadsADroppedSteerAsAnEndedTurn(t *testing.T) {
	t.Parallel()
	a, _, _ := newKiroAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == kiroSteerMethod {
			return agenttest.RPCReply{Result: json.RawMessage(`{"queued":false,"messageId":"steer-1","dropped":"epoch_changed"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.SetPromptActiveForTest(true)

	err := agenttest.SteerInput(a, kiroTestSteer("too late"))

	assert.ErrorIs(t, err, agent.ErrNoActiveTurn)
	assert.Contains(t, err.Error(), "epoch_changed")
}

func TestKiroSteerInputReportsAnUnreadableReply(t *testing.T) {
	t.Parallel()
	a, _, _ := newKiroAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == kiroSteerMethod {
			return agenttest.RPCReply{Result: json.RawMessage(`"queued"`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.SetPromptActiveForTest(true)

	err := agenttest.SteerInput(a, kiroTestSteer("hello"))

	require.ErrorContains(t, err, "read the Kiro steer reply")
	assert.NotErrorIs(t, err, agent.ErrNoActiveTurn, "a reply that LeapMux cannot read is not a turn that ended")
}

func TestKiroSteerInputKeepsAnUnprovedAdmissionUncertain(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{
		"missing decision": `{"messageId":"steer-1"}`,
		"null decision":    `{"queued":null,"messageId":"steer-1"}`,
		"missing ID":       `{"queued":true}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newKiroAgent(t, agent.Options{}, func(request agenttest.RecordedRequest) agenttest.RPCReply {
				if request.Method == kiroSteerMethod {
					return agenttest.RPCReply{Result: json.RawMessage(raw)}
				}
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			})
			a.SetPromptActiveForTest(true)
			err := agenttest.SteerInput(a, kiroTestSteer("hello"))
			assert.ErrorIs(t, err, agent.ErrDeliveryUncertain)
			assert.NotErrorIs(t, err, agent.ErrNoActiveTurn, "the Worker must not automatically requeue an unproved admission")
			assert.Empty(t, sink.SteerResolutions())
		})
	}
}

// An empty attachment list carries no attachment, so the steer goes out as text.
func TestKiroSteerInputWithAnEmptyAttachmentListSteers(t *testing.T) {
	t.Parallel()
	a, _, requests := newKiroAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == kiroSteerMethod {
			return agenttest.RPCReply{Result: json.RawMessage(`{"queued":true,"messageId":"steer-1"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.SetPromptActiveForTest(true)

	request := kiroTestSteer("text only")
	request.Attachments = []*leapmuxv1.Attachment{}
	require.NoError(t, agenttest.SteerInput(a, request))

	require.Len(t, requestsFor(requests(), kiroSteerMethod), 1)
}

// Kiro steers through a method that its initialize response does not
// advertise, so the provider states the route itself. The published turn
// reads the same answer, and the queue steers a message into it rather than
// holding it back.
func TestKiroTurnIsSteerable(t *testing.T) {
	t.Parallel()
	a, _, _ := newKiroAgent(t, agent.Options{}, nil)
	a.SetPromptActiveForTest(true)

	assert.True(t, a.SupportsSteering())
	state := a.PublishTurnActive()
	assert.True(t, state.Active)
	assert.True(t, state.Steerable)
}

func TestKiroSteerInputReportsAFailedRequest(t *testing.T) {
	t.Parallel()
	a, _, _ := newKiroAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == kiroSteerMethod {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"Internal error"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.SetPromptActiveForTest(true)

	err := agenttest.SteerInput(a, kiroTestSteer("hello"))

	require.Error(t, err)
	assert.False(t, errors.Is(err, agent.ErrNoActiveTurn), "a failed request is not a turn that ended")
}

// compactResponder answers the compaction with reply, after it pushes the
// updates of summarize to the agent, as Kiro does before its answer.
func compactResponder(a **Agent, t *testing.T, reply string, summarize bool) func(agenttest.RecordedRequest) agenttest.RPCReply {
	return func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method != kiroCompactMethod {
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		}
		if summarize {
			(*a).HandleOutput(infoUpdate(t, map[string]any{
				"kind":          contracts.KiroKindSummarizationCompleted,
				"summarization": map[string]any{"status": "success", "summary": map[string]any{"conversationSummary": "short", "truncated": false}},
			}))
		}
		return agenttest.RPCReply{Result: json.RawMessage(reply)}
	}
}

// waitForIdle waits until the compaction released its turn.
func waitForIdle(t *testing.T, a *Agent) {
	t.Helper()
	require.Eventually(t, func() bool { return !a.PromptActive() }, 30*time.Second, time.Millisecond)
}

func TestKiroCompactContextHoldsATurnUntilTheAnswer(t *testing.T) {
	t.Parallel()
	var a *Agent
	var sink *agenttest.ControlSink
	var requests func() []agenttest.RecordedRequest
	a, sink, requests = newKiroAgent(t, agent.Options{}, compactResponder(&a, t, `{"success":true}`, true))

	require.NoError(t, a.CompactContext())
	waitForIdle(t, a)

	sent := requestsFor(requests(), kiroCompactMethod)
	require.Len(t, sent, 1)
	assert.Equal(t, kiroTestSession, sent[0].Params["sessionId"])
	// The manual start is live state with its trigger, and Kiro's own report
	// states the result: the answer adds no row of its own.
	values := sink.SessionInfoValues(contracts.SessionInfoKeyCompaction)
	require.Len(t, values, 3)
	assert.Equal(t, map[string]interface{}{contracts.CompactionFieldTrigger: "manual"}, values[0])
	assert.Nil(t, values[2], "the answer ends the live state")
	assert.Empty(t, sink.Notifications(), "Kiro's own report states the result, and the answer adds nothing")
	actives := sink.TurnActives()
	require.NotEmpty(t, actives)
	assert.Contains(t, actives, true, "the queue sees the compaction as a turn")
	assert.False(t, actives[len(actives)-1], "the answer ends that turn")
	for _, message := range sink.Messages() {
		assert.False(t, message.TurnEnd, "a compaction is no conversation turn, so it draws no divider")
	}
}

func TestKiroCompactContextStatesAnEmptyConversation(t *testing.T) {
	t.Parallel()
	var a *Agent
	var sink *agenttest.ControlSink
	a, sink, _ = newKiroAgent(t, agent.Options{}, compactResponder(&a, t, `{"success":true}`, false))

	require.NoError(t, a.CompactContext())
	waitForIdle(t, a)

	assert.Equal(t, []string{"The conversation had nothing to compact"}, statusTexts(sink))
}

func TestKiroCompactContextStatesARefusal(t *testing.T) {
	t.Parallel()
	var a *Agent
	var sink *agenttest.ControlSink
	a, sink, _ = newKiroAgent(t, agent.Options{}, compactResponder(&a, t, `{"success":false}`, false))

	require.NoError(t, a.CompactContext())
	waitForIdle(t, a)

	assert.Equal(t, []string{"Kiro did not compact the context"}, statusTexts(sink))
}

func TestKiroCompactContextStatesAFailedRequest(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == kiroCompactMethod {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"Session 'x' not found"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})

	require.NoError(t, a.CompactContext())
	waitForIdle(t, a)

	errs := agenttest.AgentErrorTexts(sink.Notifications())
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0], "Kiro could not compact the context")
	assert.Contains(t, errs[0], "not found")
}

// heldCompaction answers the compaction only when release closes, after the
// test returns at the latest, as a Kiro whose summary call hangs does. Every
// other request takes an empty result, and session/new opens "session-2".
func heldCompaction(t *testing.T, release <-chan struct{}, reply string) func(agenttest.RecordedRequest) agenttest.RPCReply {
	t.Helper()
	return func(req agenttest.RecordedRequest) agenttest.RPCReply {
		switch req.Method {
		case kiroCompactMethod:
			<-release
			return agenttest.RPCReply{Result: json.RawMessage(reply)}
		case acp.MethodSessionNew:
			return agenttest.RPCReply{Result: json.RawMessage(`{"sessionId":"session-2"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	}
}

// releaseOnce closes release when the test ends, unless the test closed it.
func releaseOnce(t *testing.T) (release chan struct{}, closeRelease func()) {
	t.Helper()
	release = make(chan struct{})
	var once sync.Once
	closeRelease = func() { once.Do(func() { close(release) }) }
	t.Cleanup(closeRelease)
	return release, closeRelease
}

// The reader can stop a compaction that Kiro never answers: the turn that it
// held ends, with no divider, and the late answer changes nothing.
func TestKiroInterruptEndsAPendingCompaction(t *testing.T) {
	t.Parallel()
	release, closeRelease := releaseOnce(t)
	a, sink, requests := newKiroAgent(t, agent.Options{}, heldCompaction(t, release, `{"success":false}`))
	require.NoError(t, a.CompactContext())
	require.True(t, a.PromptActive())

	require.NoError(t, a.Interrupt(agent.StopContext{}))

	assert.False(t, a.PromptActive(), "the stop releases the turn that the compaction held")
	assert.Equal(t, []string{"Stopped waiting for the context compaction"}, statusTexts(sink))
	for _, message := range sink.Messages() {
		assert.False(t, message.TurnEnd, "a compaction draws no divider")
	}

	// Kiro starts a turn of its own, and then answers the compaction.
	require.True(t, a.BeginAgentTurn())
	closeRelease()
	require.Eventually(t, func() bool { return len(requestsFor(requests(), kiroCompactMethod)) == 1 }, 30*time.Second, time.Millisecond)
	syncPeer(t, a)
	assert.True(t, a.AgentTurnActive(), "the late answer ends no later turn")
	assert.Equal(t, []string{"Stopped waiting for the context compaction"}, statusTexts(sink), "the late answer states nothing")
}

// A context clear opens a new session, and the compaction of the old one
// belongs to no turn of it. A new compaction can start at once.
func TestKiroClearContextDropsAPendingCompaction(t *testing.T) {
	t.Parallel()
	release, closeRelease := releaseOnce(t)
	a, sink, _ := newKiroAgent(t, agent.Options{}, heldCompaction(t, release, `{"success":false}`))
	require.NoError(t, a.CompactContext())

	a.stateMu.Lock()
	started := a.compaction.id
	a.stateMu.Unlock()
	require.NotZero(t, started)
	a.clearProviderState()

	a.stateMu.Lock()
	assert.Zero(t, a.compaction.id, "the clear drops the compaction of the old session")
	a.stateMu.Unlock()
	a.finishCompaction(started, json.RawMessage(`{"success":false}`), nil)
	assert.Empty(t, statusTexts(sink), "the answer of a dropped compaction states nothing")
	closeRelease()
}

// The ids of the compactions never repeat. So the late answer of a compaction
// that a stop dropped finds the next compaction under another id, and it
// neither ends that compaction's turn nor states its result.
func TestKiroLateAnswerOfAStoppedCompactionLeavesTheNextOneAlone(t *testing.T) {
	t.Parallel()
	release, closeRelease := releaseOnce(t)
	var compactions atomic.Int32
	a, sink, _ := newKiroAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method != kiroCompactMethod {
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		}
		if compactions.Add(1) == 1 {
			// The first compaction hangs until the test releases it, and Kiro then
			// refuses it.
			<-release
			return agenttest.RPCReply{Result: json.RawMessage(`{"success":false}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{"success":true}`)}
	})
	require.NoError(t, a.CompactContext())
	require.NoError(t, a.Interrupt(agent.StopContext{}))
	require.NoError(t, a.CompactContext(), "the stop released the turn, so a new compaction starts")

	closeRelease()
	waitForIdle(t, a)

	assert.Equal(t, []string{
		"Stopped waiting for the context compaction",
		"The conversation had nothing to compact",
	}, statusTexts(sink), "each answer reaches its own compaction only")
}

// A context clear opens a new session, and everything that the ids of the old
// session keyed goes with it. The compaction counter stays, so an id never
// repeats across the clear.
func TestKiroClearProviderStateForgetsWhatTheOldSessionKeyed(t *testing.T) {
	t.Parallel()
	a, _, _ := newKiroAgent(t, agent.Options{}, nil)
	a.HandleOutput(turnStart(t))
	a.HandleOutput(spawnFrame(t, "tool_call", "pending", nil))
	a.HandleOutput(userInputRequest(t, 3, "t_q"))
	a.HandleOutput(toolCall(t, "run_command_t_sh", "in_progress"))
	a.HandleOutput(contentChunk(t, kiroTestSession, "run_command_t_sh", "out"))
	a.stateMu.Lock()
	require.True(t, a.turns.agentTurn)
	require.NotEmpty(t, a.children.rowBySubtask)
	require.NotEmpty(t, a.controls.byToolCall)
	require.NotEmpty(t, a.output.running)
	a.compaction.lastID = 7
	a.stateMu.Unlock()

	a.clearProviderState()

	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	assert.Equal(t, turnState{}, a.turns)
	assert.Equal(t, childState{}, a.children)
	assert.Equal(t, controlIndex{}, a.controls)
	assert.Equal(t, toolOutputState{}, a.output)
	assert.Equal(t, compactionState{lastID: 7}, a.compaction, "the counter survives the clear")
}

// While Kiro compacts, the compaction holds the turn, so a second one is
// refused as busy and sends nothing.
func TestKiroCompactContextRefusesASecondCompaction(t *testing.T) {
	t.Parallel()
	release, _ := releaseOnce(t)
	a, _, requests := newKiroAgent(t, agent.Options{}, heldCompaction(t, release, `{"success":true}`))
	require.NoError(t, a.CompactContext())

	assert.ErrorIs(t, a.CompactContext(), agent.ErrAgentBusy)
	require.Eventually(t, func() bool { return len(requestsFor(requests(), kiroCompactMethod)) == 1 }, 30*time.Second, time.Millisecond)
}

// Two callers can pass the busy check before either one records its
// compaction. The record is one step under the lock, so exactly one
// compaction starts and exactly one request reaches Kiro.
func TestKiroCompactContextStartsOneCompactionForConcurrentCalls(t *testing.T) {
	t.Parallel()
	release, closeRelease := releaseOnce(t)
	a, _, requests := newKiroAgent(t, agent.Options{}, heldCompaction(t, release, `{"success":true}`))
	const callers = 8
	errs := make([]error, callers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = a.CompactContext()
		}()
	}
	close(start)
	wg.Wait()

	started := 0
	for _, err := range errs {
		if err == nil {
			started++
			continue
		}
		// A caller that lost the race finds the turn of the winner, or the
		// compaction that the winner recorded.
		assert.True(t, errors.Is(err, agent.ErrAgentBusy) || strings.Contains(err.Error(), "already pending"), "unexpected refusal: %v", err)
	}
	assert.Equal(t, 1, started, "exactly one compaction starts")

	closeRelease()
	waitForIdle(t, a)
	syncPeer(t, a)
	assert.Len(t, requestsFor(requests(), kiroCompactMethod), 1, "exactly one request reaches Kiro")
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	assert.Zero(t, a.compaction.id, "the answer ends the one compaction")
}

// A compaction whose request cannot reach Kiro waits for no answer: the turn
// that it opened ends at once, with no divider, and no compaction stays
// recorded to refuse the next one.
func TestKiroCompactContextThatCannotBeSentReleasesItsTurn(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, nil)
	a.SetStdinForTest(agenttest.FailingStdin{})

	require.Error(t, a.CompactContext())

	assert.False(t, a.PromptActive(), "the turn that the compaction opened ends")
	actives := sink.TurnActives()
	require.NotEmpty(t, actives)
	assert.False(t, actives[len(actives)-1], "the queue sees the turn end")
	assert.Empty(t, turnEnds(sink.Messages()), "a compaction draws no divider")
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	assert.Zero(t, a.compaction.id, "no compaction waits for an answer that cannot come")
}

// A stop with no compaction pending leaves a turn that Kiro started to its own
// end marker, and states nothing of a compaction.
func TestKiroInterruptWithoutACompactionLeavesKirosTurnToItsMarker(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, nil)
	a.HandleOutput(turnStart(t))
	require.True(t, a.AgentTurnActive())

	require.NoError(t, a.Interrupt(agent.StopContext{}))

	assert.True(t, a.AgentTurnActive(), "the stop ends no turn by itself")
	assert.Empty(t, statusTexts(sink), "no compaction waited, so the stop states nothing of one")
	a.HandleOutput(turnEnd(t, "cancelled"))
	assert.False(t, a.PromptActive())
	assert.Len(t, turnEnds(sink.Messages()), 1, "Kiro's marker ends its turn with a divider")
}

// A compaction holds the turn of the queue. Kiro can start a turn of its own
// while it compacts, and the end marker of that turn must not release the turn
// that the compaction holds: the queue would then send a prompt into a
// compaction that runs.
func TestKiroTurnOfKirosOwnDuringACompactionKeepsTheCompactionTurn(t *testing.T) {
	t.Parallel()
	release, closeRelease := releaseOnce(t)
	a, _, _ := newKiroAgent(t, agent.Options{}, heldCompaction(t, release, `{"success":false}`))
	require.NoError(t, a.CompactContext())

	a.HandleOutput(turnStart(t))
	a.HandleOutput(messageChunk(t, "A workflow finished.", agentInitiated))
	a.HandleOutput(turnEnd(t, "end_turn"))

	assert.True(t, a.PromptActive(), "only the answer of the compaction ends the turn that it holds")
	closeRelease()
	waitForIdle(t, a)
}

func TestKiroCompactContextStatesAnUnreadableReply(t *testing.T) {
	t.Parallel()
	var a *Agent
	var sink *agenttest.ControlSink
	a, sink, _ = newKiroAgent(t, agent.Options{}, compactResponder(&a, t, `"done"`, false))

	require.NoError(t, a.CompactContext())
	waitForIdle(t, a)

	errs := agenttest.AgentErrorTexts(sink.Notifications())
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0], "Kiro answered the compaction with an unreadable reply")
}

func TestKiroCompactContextRefusesARunningTurn(t *testing.T) {
	t.Parallel()
	a, sink, requests := newKiroAgent(t, agent.Options{}, nil)
	a.SetPromptActiveForTest(true)

	assert.ErrorIs(t, a.CompactContext(), agent.ErrAgentBusy)

	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), kiroCompactMethod))
	assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyCompaction), "a refused compaction publishes no live state")
}

// kiroSteerChunk builds one agent_message_chunk of the main session.
func kiroSteerChunk(t *testing.T, text string) []byte {
	t.Helper()
	return frame(t, map[string]any{
		"method": "session/update",
		"params": map[string]any{
			"sessionId": kiroTestSession,
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": text},
				"_meta":         map[string]any{"kiro": map[string]any{"replayId": "probe-say"}},
			},
		},
	})
}

// kiroSteerInfo builds one session_info_update of the main session with the
// supplied kiro metadata kind and fields.
func kiroSteerInfo(t *testing.T, kind string, fields map[string]any) []byte {
	t.Helper()
	meta := map[string]any{"kiro": map[string]any{"kind": kind}}
	for key, value := range fields {
		meta["kiro"].(map[string]any)[key] = value
	}
	return frame(t, map[string]any{
		"method": "session/update",
		"params": map[string]any{
			"sessionId": kiroTestSession,
			"update":    map[string]any{"sessionUpdate": "session_info_update", "_meta": meta},
		},
	})
}

// kiroSteerReplyOf makes the peer answer the steer with the supplied id.
func kiroSteerReplyOf(id string) func(agenttest.RecordedRequest) agenttest.RPCReply {
	return func(request agenttest.RecordedRequest) agenttest.RPCReply {
		if request.Method == kiroSteerMethod {
			return agenttest.RPCReply{Result: json.RawMessage(`{"queued":true,"messageId":"` + id + `"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	}
}

// steer-continue: the echo report lands after the text the model wrote before
// the steer, and the cleared list settles nothing that the injection already
// echoed.
func TestKiroSteerEchoAtSteeringInjected(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, kiroSteerReplyOf("steer-1"))
	a.SetPromptActiveForTest(true)
	require.NoError(t, agenttest.SteerInput(a, kiroTestSteer("probe handled")))
	a.HandleOutput(kiroSteerChunk(t, "Done before the steer."))
	a.HandleOutput(kiroSteerInfo(t, "steering_injected", map[string]any{"messageId": "steer-1"}))
	a.HandleOutput(kiroSteerChunk(t, "The rest of the answer."))
	a.HandleOutput(kiroSteerInfo(t, "steering_cleared", map[string]any{"messageIds": []any{"steer-1"}}))
	a.FinishPromptRequestForTest(kiroTestSession, json.RawMessage(`{"stopReason":"end_turn"}`), nil)

	texts := kiroAssembledTexts(t, sink)
	require.Len(t, texts, 2, "the flush split the text at the steer")
	assert.Equal(t, "Done before the steer.", texts[0])
	reports := sink.SteerResolutions()
	require.Len(t, reports, 1, "one echo report")
	assert.Equal(t, agent.SteerOutcomeEchoed, reports[0].Outcome)
	assert.Equal(t, "queued-input", reports[0].InputID)
	assert.Equal(t, "dispatch", reports[0].AttemptID)
}

// steer-fail: the turn failed and Kiro cleared the steer without injecting
// it. The drop report reaches the queue.
func TestKiroSteerDroppedAtSteeringCleared(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, kiroSteerReplyOf("steer-1"))
	a.SetPromptActiveForTest(true)
	require.NoError(t, agenttest.SteerInput(a, kiroTestSteer("probe handled")))
	a.HandleOutput(kiroSteerInfo(t, "steering_cleared", map[string]any{"messageIds": []any{"steer-1"}}))

	reports := sink.SteerResolutions()
	require.Len(t, reports, 1, "one dropped steer")
	assert.Equal(t, agent.SteerOutcomeDropped, reports[0].Outcome)
}

// steer-late: the injection arrives at the NEXT prompt, so the steer stays
// pending across the turn end and echoes there.
func TestKiroLateSteerSurvivesIntoTheNextPrompt(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, kiroSteerReplyOf("steer-1"))
	a.SetPromptActiveForTest(true)
	require.NoError(t, agenttest.SteerInput(a, kiroTestSteer("probe handled")))
	a.FinishPromptRequestForTest(kiroTestSession, json.RawMessage(`{"stopReason":"end_turn"}`), nil)
	assert.Empty(t, sink.SteerResolutions(), "the steer survives the turn end")

	a.SetPromptActiveForTest(true)
	a.HandleOutput(kiroSteerInfo(t, "steering_injected", map[string]any{"messageId": "steer-1"}))
	reports := sink.SteerResolutions()
	require.Len(t, reports, 1, "the late injection echoes at the next prompt")
	assert.Equal(t, agent.SteerOutcomeEchoed, reports[0].Outcome)
}

// The injection can arrive before the steer reply carries its id: the early
// echo waits, and the id that the reply then states completes it.
func TestKiroSteerInjectedBeforeTheReplyStillEchoes(t *testing.T) {
	t.Parallel()
	var a *Agent
	var sink *agenttest.ControlSink
	a, sink, _ = newKiroAgent(t, agent.Options{}, func(request agenttest.RecordedRequest) agenttest.RPCReply {
		if request.Method == kiroSteerMethod {
			a.HandleOutput(kiroSteerInfo(t, "steering_injected", map[string]any{"messageId": "stale-id"}))
			a.HandleOutput(kiroSteerInfo(t, "steering_injected", map[string]any{"messageId": "steer-1"}))
			assert.Empty(t, sink.SteerResolutions(), "the early echo waits for its ID")
		}
		return kiroSteerReplyOf("steer-1")(request)
	})
	a.SetPromptActiveForTest(true)
	require.NoError(t, agenttest.SteerInput(a, kiroTestSteer("probe handled")))
	require.Len(t, sink.SteerResolutions(), 1)
	assert.Equal(t, agent.SteerResolution{
		InputID: "queued-input", AttemptID: "dispatch", Outcome: agent.SteerOutcomeEchoed,
	}, sink.SteerResolutions()[0])
}

func TestKiroSteerClearedBeforeTheReplyStillDrops(t *testing.T) {
	t.Parallel()
	var a *Agent
	a, sink, _ := newKiroAgent(t, agent.Options{}, func(request agenttest.RecordedRequest) agenttest.RPCReply {
		if request.Method == kiroSteerMethod {
			a.HandleOutput(kiroSteerInfo(t, "steering_cleared", map[string]any{"messageIds": []any{"steer-1"}}))
		}
		return kiroSteerReplyOf("steer-1")(request)
	})
	a.SetPromptActiveForTest(true)
	require.NoError(t, agenttest.SteerInput(a, kiroTestSteer("probe handled")))
	assert.Equal(t, []agent.SteerResolution{{
		InputID: "queued-input", AttemptID: "dispatch", Outcome: agent.SteerOutcomeDropped,
	}}, sink.SteerResolutions())
}

func TestKiroControlReplyEchoCannotResolveAnotherSteer(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, func(request agenttest.RecordedRequest) agenttest.RPCReply {
		id := "queued-guidance"
		if request.Params["message"] == "answer text" {
			id = "control-reply"
		}
		return kiroSteerReplyOf(id)(request)
	})
	a.SetPromptActiveForTest(true)
	require.NoError(t, agenttest.SteerInput(a, kiroTestSteer("probe handled")))
	require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{InputID: "answer-input", Content: "answer text"}))
	a.HandleOutput(kiroSteerInfo(t, "steering_injected", map[string]any{"messageId": "control-reply"}))
	assert.Empty(t, sink.SteerResolutions())
	a.HandleOutput(kiroSteerInfo(t, "steering_injected", map[string]any{"messageId": "queued-guidance"}))
	assert.Equal(t, []agent.SteerResolution{{
		InputID: "queued-input", AttemptID: "dispatch", Outcome: agent.SteerOutcomeEchoed,
	}}, sink.SteerResolutions())
}

// A steer call that fails reports nothing.
func TestKiroSteerFailedCallReportsNothing(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, func(request agenttest.RecordedRequest) agenttest.RPCReply {
		if request.Method == kiroSteerMethod {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32600,"message":"no active turn"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.SetPromptActiveForTest(true)
	require.Error(t, agenttest.SteerInput(a, kiroTestSteer("probe handled")))
	assert.Empty(t, sink.SteerResolutions())
}

// A context clear drops every pending steer.
func TestKiroClearContextDropsPendingSteers(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, kiroSteerReplyOf("steer-1"))
	a.SetPromptActiveForTest(true)
	require.NoError(t, agenttest.SteerInput(a, kiroTestSteer("probe handled")))
	a.clearProviderState()
	reports := sink.SteerResolutions()
	require.Len(t, reports, 1)
	assert.Equal(t, agent.SteerOutcomeDropped, reports[0].Outcome)
}

func TestKiroFailedEarlySteerDoesNotStripLeadNativeInputID(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	readPipe, writePipe := io.Pipe()
	a := &Agent{}
	sink := &agenttest.ControlSink{}
	a.SetSinkForTest(agent.NewProviderServices(sink))
	a.AttachPeerForTest(ctx, cancel, writePipe, "test-agent", kiroTestSession)
	*a.HooksForTest() = a.configure(agent.Options{})

	promptIDCh := make(chan int64, 1)
	var wg sync.WaitGroup
	wg.Go(func() {
		scanner := bufio.NewScanner(readPipe)
		for scanner.Scan() {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(scanner.Bytes(), &req) != nil || len(req.ID) == 0 {
				continue
			}
			var id int64
			if json.Unmarshal(req.ID, &id) != nil {
				continue
			}
			switch req.Method {
			case acp.MethodSessionPrompt:
				promptIDCh <- id
			case kiroSteerMethod:
				// Emit an unrelated early steering_injected while the steer RPC is in flight, then reject the RPC.
				a.HandleOutput(kiroSteerInfo(t, "steering_injected", map[string]any{"messageId": "unrelated-steer"}))
				a.Deliver(id, agenttest.JSONRPCResponse(id, agenttest.RPCReply{
					Result: json.RawMessage(`{"queued":false,"dropped":"no_active_turn"}`),
				}))
			}
		}
	})
	t.Cleanup(func() {
		cancel()
		_ = writePipe.Close()
		_ = readPipe.Close()
		wg.Wait()
	})

	lead, err := a.SendInput("Lead prompt.", nil)
	require.NoError(t, err)
	promptID := <-promptIDCh
	_, err = a.SteerInput(kiroTestSteer("rejected steer"))
	require.ErrorIs(t, err, agent.ErrNoActiveTurn)

	a.HandleOutput(messageChunk(t, "Exclusive Kiro reply.", map[string]any{"replayId": "reply-1"}))
	a.Deliver(promptID, agenttest.JSONRPCResponse(promptID, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"end_turn"}`)}))
	waitForIdle(t, a)

	var foundText, foundEnd bool
	for _, msg := range sink.Messages() {
		if msg.TurnEnd {
			foundEnd = true
			assert.Equal(t, lead.InputID, msg.NativeInputID, "rejected early steer must not strip NativeInputID from lead TurnEnd")
		} else if msg.NativeTurnID == lead.TurnID {
			foundText = true
			assert.Equal(t, lead.InputID, msg.NativeInputID, "rejected early steer must not strip NativeInputID from lead text")
		}
	}
	assert.True(t, foundText)
	assert.True(t, foundEnd)
}

// kiroAssembledTexts returns the assembled assistant text rows.
func kiroAssembledTexts(t *testing.T, sink *agenttest.ControlSink) []string {
	t.Helper()
	var texts []string
	for _, message := range sink.Messages() {
		if kind, text, _, ok := agenttest.DecodeAssembledMessage(message.Content); ok && kind == agent.AssembledMessageKindText {
			texts = append(texts, text)
		}
	}
	return texts
}
