package dirac

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const diracTestSession = "session-1"

// newDiracAgent builds a Dirac agent over a fake peer that answers each
// request with `{}`, with Dirac's own hooks.
func newDiracAgent(t *testing.T) (*Agent, func() []agenttest.RecordedRequest) {
	t.Helper()
	a, requests := acptest.NewAgentForRPC(t,
		func() *Agent { return &Agent{} },
		func(a *Agent) *acp.Base { return &a.Base },
	)
	*a.HooksForTest() = a.configure(nil)
	a.SetSessionIDForTest(diracTestSession)
	return a, requests
}

// syncPeer returns once the peer recorded every line the agent wrote before
// the call, so a test that asserts a line is PRESENT sees it and a test that
// asserts it is ABSENT does not pass only because the peer did not read it yet.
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

func TestDiracAdvertisedSteerMethodReadsTheWhisperFlag(t *testing.T) {
	t.Parallel()
	advertised := `{"agentCapabilities":{"_meta":{"dev.dirac/whisper":true,"dev.dirac/seq":true}}}`
	assert.Equal(t, diracSteerMethod, diracAdvertisedSteerMethod([]byte(advertised)))

	absent := `{"agentCapabilities":{"_meta":{"dev.dirac/seq":true}}}`
	assert.Empty(t, diracAdvertisedSteerMethod([]byte(absent)))

	disabled := `{"agentCapabilities":{"_meta":{"dev.dirac/whisper":false}}}`
	assert.Empty(t, diracAdvertisedSteerMethod([]byte(disabled)))

	assert.Empty(t, diracAdvertisedSteerMethod([]byte("{")))
}

func TestDiracSteerInputSendsAWhisper(t *testing.T) {
	t.Parallel()
	a, requests := newDiracAgent(t)
	a.SetPromptActiveForTest(true)

	require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "also mention bananas"}))
	syncPeer(t, a)

	whispers := requestsFor(requests(), diracSteerMethod)
	require.Len(t, whispers, 1, "the steer goes out as a dev.dirac/whisper")
	assert.Equal(t, diracTestSession, whispers[0].Params["sessionId"])
	assert.Equal(t, "also mention bananas", whispers[0].Params["text"])
}

// The whisper carries text alone, so an image goes to a file under
// .leapmux/uploads/steer-images, and the whisper states its path after the text. An image alone
// still makes a whisper.
func TestDiracSteerInputSavesAnImageToAFile(t *testing.T) {
	t.Parallel()
	for _, content := range []string{"look", ""} {
		t.Run("content "+strconv.Quote(content), func(t *testing.T) {
			t.Parallel()
			a, requests := newDiracAgent(t)
			workingDir := t.TempDir()
			a.SetWorkingDirForTest(workingDir)
			a.SetPromptActiveForTest(true)

			require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: content, Attachments: []*leapmuxv1.Attachment{
				{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}},
			}}))
			syncPeer(t, a)

			whispers := requestsFor(requests(), diracSteerMethod)
			require.Len(t, whispers, 1)
			text, ok := whispers[0].Params["text"].(string)
			require.True(t, ok)
			prefix := "Attached image, saved as a file. Read the file to see the image:\n- "
			if content != "" {
				prefix = content + "\n\n" + prefix
			}
			path, ok := strings.CutPrefix(text, prefix)
			require.True(t, ok, "the whisper states the text, then the path: %q", text)
			assert.True(t, strings.HasPrefix(path, filepath.Join(workingDir, ".leapmux", "uploads", "steer-images")+string(filepath.Separator)), path)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, []byte{0x89, 'P', 'N', 'G'}, data)
		})
	}
}

// A text attachment keeps the input for the next turn. The steer saves none
// of its images in this case.
func TestDiracSteerInputDefersTextFiles(t *testing.T) {
	t.Parallel()
	a, requests := newDiracAgent(t)
	workingDir := t.TempDir()
	a.SetWorkingDirForTest(workingDir)
	a.SetPromptActiveForTest(true)

	err := agenttest.SteerInput(a, agent.SteerRequest{Content: "read", Attachments: []*leapmuxv1.Attachment{
		{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}},
		{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("the notes")},
	}})
	require.ErrorIs(t, err, agent.ErrSteeringUnsupported)
	assert.Contains(t, err.Error(), "notes.txt")
	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), diracSteerMethod))
	assert.NoDirExists(t, filepath.Join(workingDir, ".leapmux"))
}

// The session's working directory holds the image files, and it is empty
// until the session starts. A steer with an image then sends the input,
// image and all, in the next turn, and no whisper reaches Dirac.
func TestDiracSteerInputRefusesAnImageWithoutAWorkingDirectory(t *testing.T) {
	t.Parallel()
	a, requests := newDiracAgent(t)
	a.SetPromptActiveForTest(true)
	require.Empty(t, a.WorkingDir(), "precondition: no session gave the agent a working directory")

	err := agenttest.SteerInput(a, agent.SteerRequest{Content: "look", Attachments: []*leapmuxv1.Attachment{
		{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}},
	}})
	require.ErrorIs(t, err, agent.ErrSteeringUnsupported)
	assert.Contains(t, err.Error(), `"shot.png"`)
	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), diracSteerMethod))
}

func TestDiracSteerInputRefusesWhenNoTurnRuns(t *testing.T) {
	t.Parallel()
	a, requests := newDiracAgent(t)
	assert.ErrorIs(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "late"}), agent.ErrNoActiveTurn)

	// An image makes no difference: the queue keeps the input for the next
	// turn, as it keeps a text-only one.
	a.SetWorkingDirForTest(t.TempDir())
	assert.ErrorIs(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "late", Attachments: []*leapmuxv1.Attachment{
		{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}},
	}}), agent.ErrNoActiveTurn)
	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), diracSteerMethod), "no whisper reaches a session with no turn")
}

func TestPDFPathDelivery(t *testing.T) {
	t.Parallel()
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprint(mixed), func(t *testing.T) {
			t.Parallel()
			a, _ := newDiracAgent(t)
			dir := t.TempDir()
			a.SetWorkingDirForTest(dir)
			a.SetPromptActiveForTest(true)
			out := &agenttest.Stdin{}
			a.SetStdinForTest(&diracHookWriter{w: out, onLine: func(line []byte) {
				var whisper struct {
					Method string `json:"method"`
					Params struct {
						SessionID string `json:"sessionId"`
						Text      string `json:"text"`
					} `json:"params"`
				}
				if !assert.NoError(t, json.Unmarshal(line, &whisper)) {
					return
				}
				assert.Equal(t, diracSteerMethod, whisper.Method)
				assert.Equal(t, diracTestSession, whisper.Params.SessionID)
				assert.NoError(t, agenttest.CheckPDFPrompt(dir, whisper.Params.Text))
				if mixed {
					assert.True(t, strings.HasPrefix(whisper.Params.Text, "Look.\n\n"))
					_, path, found := strings.Cut(whisper.Params.Text, "\n- ")
					assert.True(t, found)
					data, err := os.ReadFile(path)
					assert.NoError(t, err)
					assert.Equal(t, []byte{1}, data)
				}
			}})
			steer := func(text string, files ...*leapmuxv1.Attachment) error {
				t.Helper()
				receipt, err := a.SteerInput(agent.SteerRequest{
					InputID: "queue-steer", AttemptID: "attempt-steer", Content: text, Attachments: files,
				})
				assert.Empty(t, receipt, "Dirac reports admission through its native status notification")
				if err != nil {
					assert.Empty(t, out.String())
					a.steers.mu.Lock()
					defer a.steers.mu.Unlock()
					assert.Empty(t, a.steers.unassigned)
					assert.Empty(t, a.steers.byMessageID)
				}
				return err
			}
			pdf := agenttest.PDFAttachment()
			require.ErrorContains(t, steer("", pdf, agenttest.BinaryAttachment()), "archive.bin")
			require.ErrorContains(t, steer("", &leapmuxv1.Attachment{Filename: "empty.pdf"}), "empty.pdf")
			require.ErrorIs(t, steer("", pdf, &leapmuxv1.Attachment{Filename: "notes.txt", Data: []byte("note")}), agent.ErrSteeringUnsupported)
			root := filepath.Join(dir, ".leapmux")
			require.NoDirExists(t, root)
			require.NoError(t, os.WriteFile(root, nil, 0o600))
			require.ErrorContains(t, steer("", pdf), "save PDF attachments")
			require.NoError(t, os.Remove(root))

			if mixed {
				require.NoError(t, steer("Look.", pdf, &leapmuxv1.Attachment{Filename: "shot.png", Data: []byte{1}}))
			} else {
				require.NoError(t, steer("", pdf))
			}
			assert.Equal(t, 1, strings.Count(out.String(), "\n"))
			a.steers.mu.Lock()
			defer a.steers.mu.Unlock()
			require.Len(t, a.steers.unassigned, 1)
			assert.Equal(t, "queue-steer", a.steers.unassigned[0].resolution.InputID)
			assert.Equal(t, "attempt-steer", a.steers.unassigned[0].resolution.AttemptID)
		})
	}
}

func TestDiracSteerSkipsWhisperWhenPromptChangesDuringUpload(t *testing.T) {
	t.Parallel()
	pdf := agenttest.PDFAttachment()
	image := &leapmuxv1.Attachment{Filename: "shot.png", Data: []byte{1}}
	for _, scenario := range []struct {
		attachment  *leapmuxv1.Attachment
		replacement bool
	}{
		{pdf, false},
		{pdf, true},
		{image, false},
		{image, true},
	} {
		t.Run(fmt.Sprintf("%s/replacement=%t", scenario.attachment.GetFilename(), scenario.replacement), func(t *testing.T) {
			t.Parallel()
			finishPrompt := make(chan struct{})
			finishReplacement := make(chan struct{})
			releaseReplacement := sync.OnceFunc(func() { close(finishReplacement) })
			defer releaseReplacement()
			prompts := 0
			a, requests := acptest.NewAgentForRPCWithResponder(t,
				func() *Agent { return &Agent{} },
				func(a *Agent) *acp.Base { return &a.Base },
				func(method string) agenttest.RPCReply {
					if method == acp.MethodSessionPrompt {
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
					}
					return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
				},
			)
			*a.HooksForTest() = a.configure(nil)
			a.SetSinkForTest(agent.NewProviderServices(&agenttest.Sink{}))
			dir := testutil.NewGitRepo(t)
			a.SetWorkingDirForTest(dir)
			require.NoError(t, agenttest.SendInput(a, "Start a turn.", nil))
			require.True(t, a.PromptActive())

			uploadObserved := false
			t.Cleanup(providerkit.BeforeUploadReturnsForTest(dir, func() {
				uploadObserved = true
				close(finishPrompt)
				acptest.WaitPromptIdle(t, a)
				if scenario.replacement {
					testutil.RequireEventually(t, a.SessionMuForTest().TryLock,
						"the upload cannot wait for a prompt while holding the session lock")
					a.SessionMuForTest().Unlock()
					require.NoError(t, agenttest.SendInput(a, "Start a replacement turn.", nil))
					require.True(t, a.PromptActive())
				}
			}))

			receipt, err := a.SteerInput(agent.SteerRequest{
				InputID: "queue-steer", AttemptID: "attempt-steer", Attachments: []*leapmuxv1.Attachment{scenario.attachment},
			})
			require.True(t, uploadObserved, "the prompt must end before the upload returns")
			require.ErrorIs(t, err, agent.ErrNoActiveTurn)
			assert.Empty(t, receipt)
			releaseReplacement()
			syncPeer(t, a)
			assert.Empty(t, requestsFor(requests(), diracSteerMethod))
			a.steers.mu.Lock()
			defer a.steers.mu.Unlock()
			assert.Empty(t, a.steers.unassigned)
			assert.Empty(t, a.steers.byMessageID)
		})
	}
}
