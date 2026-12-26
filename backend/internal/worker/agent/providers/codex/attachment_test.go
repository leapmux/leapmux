//go:build unix

package codex

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildCodexInputBlocks_imageAttachment(t *testing.T) {
	t.Parallel()

	data := []byte{0xFF, 0xD8, 0xFF, 0xE0}
	attachments := []*leapmuxv1.Attachment{
		{Filename: "photo.jpg", MimeType: "image/jpeg", Data: data},
	}
	blocks, err := buildCodexInputBlocks("describe this", agent.ClassifyAttachments(attachments))
	require.NoError(t, err)
	require.Len(t, blocks, 2)

	textBlock := blocks[0]
	assert.Equal(t, "text", textBlock["type"])

	imgBlock := blocks[1]
	assert.Equal(t, "image", imgBlock["type"])
	expectedURI := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data)
	assert.Equal(t, expectedURI, imgBlock["url"])
}

func TestBuildCodexInputBlocks_textAttachment(t *testing.T) {
	t.Parallel()

	attachments := []*leapmuxv1.Attachment{
		{Filename: "report.csv", MimeType: "", Data: []byte("name,value\nfoo,1\n")},
	}
	blocks, err := buildCodexInputBlocks("", agent.ClassifyAttachments(attachments))
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	assert.Equal(t, "text", blocks[0]["type"])
	assert.Contains(t, blocks[0]["text"], `<attached-file name="report.csv" mime-type="text/csv">`)
	assert.Contains(t, blocks[0]["text"], "name,value")
}

func TestBuildCodexInputBlocks_refusesPDF(t *testing.T) {
	t.Parallel()

	attachments := []*leapmuxv1.Attachment{
		{Filename: "doc.pdf", MimeType: "application/pdf", Data: []byte("%PDF")},
	}
	blocks, err := buildCodexInputBlocks("", agent.ClassifyAttachments(attachments))
	require.ErrorContains(t, err, "does not support PDF")
	require.Empty(t, blocks)
}

func TestNormalizeAttachmentsForProvider_RejectsUnsupportedBinary(t *testing.T) {
	t.Parallel()

	attachments := []*leapmuxv1.Attachment{
		{Filename: "archive.bin", MimeType: "", Data: []byte{0xff, 0xfe, 0xfd}},
	}
	_, err := agenttest.MustNewRegistry(Registration()).NormalizeAttachments(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, attachments)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "codex does not support binary attachments")
}

func TestPDFFilePolicy(t *testing.T) {
	t.Parallel()

	agenttest.CheckPDFPolicy(t, Registration().Plugin.ValidateAttachment)
	cases := map[string]struct {
		att  *leapmuxv1.Attachment
		want string
	}{
		"pdf":    {&leapmuxv1.Attachment{Filename: "spec.pdf", MimeType: "application/pdf", Data: nil}, "empty"},
		"binary": {&leapmuxv1.Attachment{Filename: "archive.bin", MimeType: "application/octet-stream", Data: []byte{0xff, 0x00}}, "codex does not support binary attachments"},
	}
	for kind, tc := range cases {
		t.Run(kind, func(t *testing.T) {
			_, err := agenttest.MustNewRegistry(Registration()).NormalizeAttachments(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, []*leapmuxv1.Attachment{tc.att})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestBuildCodexInputBlocksAudio(t *testing.T) {
	t.Parallel()
	data := []byte{0, 1, 2, 3}
	attachments := []*leapmuxv1.Attachment{{Filename: "sample.wav", MimeType: "audio/wav", Data: data}}
	blocks, err := buildCodexInputBlocks("Listen.", agent.ClassifyAttachments(attachments))
	require.NoError(t, err)
	require.Len(t, blocks, 2)
	assert.Equal(t, "text", blocks[0]["type"])
	assert.Equal(t, "audio", blocks[1]["type"])
	assert.Equal(t, "data:audio/wav;base64,"+base64.StdEncoding.EncodeToString(data), blocks[1]["url"])
	_, err = agenttest.MustNewRegistry(Registration()).NormalizeAttachments(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, attachments)
	require.NoError(t, err)
}

func TestCodexAudioValidationRejectsEmptyAndUnrelatedBinary(t *testing.T) {
	t.Parallel()
	provider := Registration().Plugin
	for _, mime := range []string{"audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave", "audio/mpeg", "audio/mp3", "audio/mp4", "audio/m4a", "audio/x-m4a", "audio/webm", "audio/ogg"} {
		attachment := agent.ClassifiedAttachment{Kind: contracts.AttachmentMediaKindAudio, MIMEType: mime, Filename: "audio", Data: []byte{0, 1}}
		require.NoError(t, provider.ValidateAttachment(attachment))
		attachment.Data = nil
		require.ErrorContains(t, provider.ValidateAttachment(attachment), "empty")
	}
	for _, mime := range []string{"audio/flac", "application/zip", "application/octet-stream", ""} {
		require.Error(t, provider.ValidateAttachment(agent.ClassifiedAttachment{Kind: contracts.AttachmentMediaKindBinary, MIMEType: mime, Data: []byte{0, 1}}))
	}
	// The failed input shows the refusal, and an input can hold several
	// files, so the refusal states the file.
	err := provider.ValidateAttachment(agent.ClassifiedAttachment{Kind: contracts.AttachmentMediaKindAudio, MIMEType: "audio/flac", Filename: "tone.flac", Data: []byte{0, 1}})
	require.ErrorContains(t, err, "tone.flac")
	require.ErrorContains(t, err, "audio/flac")
}

func TestCodexAudioModelValidation(t *testing.T) {
	t.Parallel()
	a := &Agent{availableModels: []*agent.ModelInfo{nil, {Id: "audio", SupportsAudioInput: true}, {Id: "text"}}}
	input := []map[string]any{{"type": "audio", "url": "data:audio/wav;base64,AAE="}}
	require.NoError(t, a.validateCodexAudioInputLocked(input, "audio"))
	for _, model := range []string{"text", "", "unknown"} {
		require.ErrorContains(t, a.validateCodexAudioInputLocked(input, model), "does not accept audio")
	}
	require.NoError(t, a.validateCodexAudioInputLocked(nil, "unknown"))
	require.NoError(t, a.validateCodexAudioInputLocked([]map[string]any{{"type": "text", "text": "Hello"}}, "text"))
}

func TestCodexAudioDispatchAndSteerKeepTheRunningModel(t *testing.T) {
	t.Parallel()
	var subject *Agent
	a, _, requests := newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
		if method == "turn/start" {
			subject.handleMainTurnStarted("audio-turn")
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	subject = a
	a.threadID = "audio-thread"
	a.model = "audio-model"
	a.availableModels = []*agent.ModelInfo{{Id: "audio-model", SupportsAudioInput: true}, {Id: "text-model"}}
	attachments := []*leapmuxv1.Attachment{{Filename: "sample.wav", MimeType: "audio/wav", Data: []byte{0, 1}}}
	require.NoError(t, agenttest.SendInput(a, "Listen.", attachments))
	a.Mu.Lock()
	runningModel := a.mainTurn.model
	a.model = "text-model"
	a.Mu.Unlock()
	assert.Equal(t, "audio-model", runningModel)
	require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "Listen again.", Attachments: attachments}))
	recorded := requests()
	require.Len(t, recorded, 2)
	assert.Equal(t, "turn/start", recorded[0].Method)
	assert.Equal(t, "turn/steer", recorded[1].Method)
	for _, request := range recorded {
		input, ok := request.Params["input"].([]any)
		require.True(t, ok)
		require.Len(t, input, 2)
		assert.Equal(t, map[string]any{"type": "audio", "url": "data:audio/wav;base64,AAE="}, input[1])
	}
}

func TestCodexRefusesAudioBeforeNativeDispatch(t *testing.T) {
	t.Parallel()
	for _, current := range []string{"text-model", "unknown", ""} {
		a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply { return agenttest.RPCReply{Result: json.RawMessage(`{}`)} })
		a.threadID = "audio-thread"
		a.model = current
		a.availableModels = []*agent.ModelInfo{{Id: "audio-model", SupportsAudioInput: true}, {Id: "text-model"}}
		attachments := []*leapmuxv1.Attachment{{Filename: "sample.wav", MimeType: "audio/wav", Data: []byte{0, 1}}}
		require.ErrorContains(t, agenttest.SendInput(a, "Listen.", attachments), "does not accept audio")
		assert.Nil(t, a.pendingStart)
		a.mainTurn = codexMainTurn{id: "text-turn", model: current}
		a.model = "audio-model"
		require.ErrorContains(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "Listen.", Attachments: attachments}), "does not accept audio")
		assert.Zero(t, a.mainTurn.steers)
		assert.Empty(t, a.pendingSteerCalls)
		assert.Empty(t, requests())
	}
}

func TestCodexInputEntryPointsRefuseInvalidAttachmentsBeforeNativeDispatch(t *testing.T) {
	t.Parallel()
	for _, entry := range []string{"send", "session send", "steer", "session steer"} {
		for _, attachment := range []*leapmuxv1.Attachment{
			{Filename: "unsupported.flac", MimeType: "audio/flac", Data: []byte{0, 1}},
			{Filename: "empty.wav", MimeType: "audio/wav"},
			{Filename: "document.pdf", MimeType: "application/pdf"},
			{Filename: "binary.bin", MimeType: "application/octet-stream", Data: []byte{0, 255}},
		} {
			t.Run(entry+"/"+attachment.Filename, func(t *testing.T) {
				t.Parallel()
				var subject *Agent
				a, _, requests := newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
					if method == "turn/start" {
						subject.handleMainTurnStarted("unexpected-turn")
					}
					return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
				})
				subject = a
				a.threadID, a.model = "audio-thread", "audio-model"
				a.availableModels = []*agent.ModelInfo{{Id: "audio-model", SupportsAudioInput: true}}
				originalInput := []map[string]any{{"type": "text", "text": "original"}}
				if entry == "steer" || entry == "session steer" {
					a.mainTurn = codexMainTurn{id: "audio-turn", model: "audio-model", input: originalInput}
				}
				var err error
				attachments := []*leapmuxv1.Attachment{attachment}
				switch entry {
				case "send":
					_, err = a.SendInput(agent.Input{Text: "Keep the attachment.", Attachments: attachments})
				case "session send":
					_, err = a.SendInputForSession("audio-thread", agent.Input{Text: "Keep the attachment.", Attachments: attachments})
				case "steer":
					_, err = a.SteerInput(agent.SteerRequest{Content: "Keep the attachment.", Attachments: attachments})
				case "session steer":
					_, err = a.SteerInputForSession("audio-thread", agent.SteerRequest{Content: "Keep the attachment.", Attachments: attachments})
				}
				assert.Error(t, err)
				assert.Empty(t, requests())
				assert.Nil(t, a.pendingStart)
				assert.Zero(t, a.mainTurn.steers)
				assert.Empty(t, a.pendingSteerCalls)
				if entry == "steer" || entry == "session steer" {
					assert.Equal(t, originalInput, a.mainTurn.input)
				}
			})
		}
	}
}

func TestPDFPathDelivery(t *testing.T) {
	t.Parallel()
	for _, entry := range []string{"send", "session send", "steer", "session steer"} {
		for _, mixed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/mixed=%t", entry, mixed), func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				results := make(chan error, 1)
				var subject *Agent
				a, _, requests := newCodexAgentForRPCRequests(t, func(request codexRecordedRequest) agenttest.RPCReply {
					blocks, _ := request.Params["input"].([]any)
					var text string
					if len(blocks) > 0 {
						block, _ := blocks[0].(map[string]any)
						text, _ = block["text"].(string)
					}
					results <- agenttest.CheckPDFPrompt(dir, text)
					if request.Method == "turn/start" {
						subject.handleMainTurnStarted("turn")
					}
					return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
				})
				subject = a
				a.workingDir, a.threadID, a.model = dir, "session", "audio"
				a.availableModels = []*agent.ModelInfo{{Id: "audio", SupportsAudioInput: true}, {Id: "text"}}
				steer := strings.HasSuffix(entry, "steer")
				if steer {
					a.mainTurn = codexMainTurn{id: "turn", model: "audio", input: []map[string]any{{"type": "text", "text": "original"}}}
				}
				send := func(session, content string, files ...*leapmuxv1.Attachment) error {
					var err error
					req := agent.SteerRequest{Content: content, Attachments: files}
					switch entry {
					case "send":
						_, err = a.SendInput(agent.Input{Text: content, Attachments: files})
					case "session send":
						_, err = a.SendInputForSession(session, agent.Input{Text: content, Attachments: files})
					case "steer":
						_, err = a.SteerInput(req)
					case "session steer":
						_, err = a.SteerInputForSession(session, req)
					}
					return err
				}
				pdf := agenttest.PDFAttachment()
				if strings.HasPrefix(entry, "session") {
					require.Error(t, send("old", "", pdf))
				}
				require.ErrorContains(t, send("session", "", pdf, agenttest.BinaryAttachment()), "archive.bin")
				audio := &leapmuxv1.Attachment{Filename: "sample.wav", MimeType: "audio/wav", Data: []byte{0, 1}}
				a.model, a.mainTurn.model = "text", "text"
				require.ErrorContains(t, send("session", "", pdf, audio), "does not accept audio")
				a.model, a.mainTurn.model = "audio", "audio"
				root := filepath.Join(dir, ".leapmux")
				require.NoDirExists(t, root)
				require.NoError(t, os.WriteFile(root, nil, 0o600))
				err := send("session", "", pdf)
				require.Error(t, err)
				assert.NotErrorIs(t, err, agent.ErrSteeringUnsupported)
				require.Empty(t, requests())
				require.Zero(t, a.mainTurn.steers)
				require.Nil(t, a.pendingStart)
				require.Empty(t, a.pendingSteerCalls)
				require.NoError(t, os.Remove(root))
				if mixed {
					require.NoError(t, send("session", "Read.", pdf, audio))
				} else {
					require.NoError(t, send("session", "", pdf))
				}
				require.Len(t, requests(), 1)
				require.NoError(t, <-results)
				input := requests()[0].Params["input"].([]any)
				if mixed {
					require.Len(t, input, 2)
					assert.Equal(t, "audio", input[1].(map[string]any)["type"])
					assert.True(t, strings.HasPrefix(input[0].(map[string]any)["text"].(string), "Read.\n\n"))
				} else {
					require.Len(t, input, 1)
				}
				a.Mu.Lock()
				defer a.Mu.Unlock()
				require.GreaterOrEqual(t, len(a.mainTurn.input), len(input))
				for i, block := range input {
					assert.Equal(t, block, a.mainTurn.input[len(a.mainTurn.input)-len(input)+i])
				}
			})
		}
	}
}
