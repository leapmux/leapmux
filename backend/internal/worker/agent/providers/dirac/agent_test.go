package dirac

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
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

// Any attachment but an image sends the input in the next turn, and the steer
// writes none of its images then.
func TestDiracSteerInputRefusesAnAttachmentOtherThanAnImage(t *testing.T) {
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

// diracUpdateFrame is a session/update frame of one session that carries the
// given update object.

// Dirac 0.5.17 replays the history of a loaded session after its session/load
// reply, while no prompt runs. In cli/src/acp/AcpAgent.ts, loadSession awaits
// replayLoadedSessionHistory, and the journal emitter flushes behind the reply.
// The Worker already stores that transcript, so an idle conversation update of
// the current session draws nothing. Before this rule, the replayed answer
// persisted beside the stored row, and the resumed chat showed the old answer
// twice.
//
// The test marks the prompt active directly. The peer can answer a prompt at
// once, and the prompt could then end before the live chunk arrives. The rule
// would consume that chunk. The running turn assembles its text in the base,
// so the text that the base holds shows which updates reached it.

// The hook consumes an idle conversation update of the session that the agent
// serves, and nothing else. A state update, an update of another session, and
// each update while a prompt runs reach the base. An update of another session
// belongs to a child, and a consumed one would vanish from the child's tab.

func TestPDFPathDelivery(t *testing.T) {
	t.Parallel()
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprint(mixed), func(t *testing.T) {
			t.Parallel()
			a, requests := newDiracAgent(t)
			dir := t.TempDir()
			a.SetWorkingDirForTest(dir)
			a.SetPromptActiveForTest(true)
			steer := func(files ...*leapmuxv1.Attachment) error {
				return agenttest.SteerInput(a, agent.SteerRequest{Attachments: files})
			}
			pdf := agenttest.PDFAttachment()
			require.ErrorContains(t, steer(pdf, agenttest.BinaryAttachment()), "archive.bin")
			require.ErrorIs(t, steer(pdf, &leapmuxv1.Attachment{Filename: "notes.txt", Data: []byte("note")}), agent.ErrSteeringUnsupported)
			root := filepath.Join(dir, ".leapmux")
			require.NoDirExists(t, root)
			require.NoError(t, os.WriteFile(root, nil, 0o600))
			err := steer(pdf)
			require.Error(t, err)
			require.NotErrorIs(t, err, agent.ErrSteeringUnsupported)
			require.NoError(t, os.Remove(root))
			if mixed {
				require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "Look.", Attachments: []*leapmuxv1.Attachment{pdf, {Filename: "shot.png", Data: []byte{1}}}}))
			} else {
				require.NoError(t, steer(pdf))
			}
			syncPeer(t, a)
			calls := requestsFor(requests(), diracSteerMethod)
			require.Len(t, calls, 1)
			text := calls[0].Params["text"].(string)
			require.NoError(t, agenttest.CheckPDFPrompt(dir, text))
			if mixed {
				_, path, found := strings.Cut(text, "\n- ")
				require.True(t, found)
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				assert.Equal(t, []byte{1}, data)
			}
		})
	}
}
