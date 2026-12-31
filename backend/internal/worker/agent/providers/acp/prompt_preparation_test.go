package acp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/uploads"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPromptPreparationRefusesBeforeWritingAndAllowsRetry(t *testing.T) {
	t.Parallel()
	out := &agenttest.Stdin{}
	b, _ := newACPTurnBase(t, out)
	failure := errors.New("this model does not accept audio")
	b.hooks.PreparePrompt = func(sessionID string, _ []agent.ClassifiedAttachment, blocks []map[string]any) error {
		assert.Equal(t, "session-1", sessionID)
		require.Len(t, blocks, 1)
		assert.Equal(t, "recording", blocks[0]["text"])
		return failure
	}
	require.ErrorIs(t, agenttest.SendInput(b, "recording", nil), failure)
	assert.False(t, b.PromptActive())
	assert.Empty(t, []byte(out.String()))
	b.hooks.PreparePrompt = nil
	require.NoError(t, agenttest.SendInput(b, "retry", nil))
	assert.NotEmpty(t, []byte(out.String()))
}

func TestPromptPreparationRunsForChildrenWithoutRootSettings(t *testing.T) {
	t.Parallel()
	out := &agenttest.Stdin{}
	b, _ := newACPTurnBase(t, out)
	b.hooks.PromptParams = func(fields map[string]any) { fields["rootSetting"] = true }
	var sessions []string
	b.hooks.PreparePrompt = func(sessionID string, _ []agent.ClassifiedAttachment, blocks []map[string]any) error {
		sessions = append(sessions, sessionID)
		require.Len(t, blocks, 1)
		blocks[0]["text"] = "prepared"
		return nil
	}
	target := ChildSessionTarget{RootSessionID: b.CurrentSessionID(), SessionID: "child", RowKey: "child-row"}
	require.True(t, b.AttachChildSession(target))
	require.NoError(t, b.SendChildPromptDetached(target, "input", nil, func(json.RawMessage, error) {}))
	var request struct {
		Params map[string]any `json:"params"`
	}
	require.NoError(t, json.Unmarshal([]byte(out.String()), &request))
	assert.Equal(t, "child", request.Params["sessionId"])
	assert.NotContains(t, request.Params, "rootSetting")
	assert.Equal(t, []string{"child"}, sessions)
	assert.Contains(t, string([]byte(out.String())), "prepared")
}

func TestDetachedPromptRefusesAReplacedSession(t *testing.T) {
	t.Parallel()
	out := &agenttest.Stdin{}
	b, _ := newACPTurnBase(t, out)
	err := b.SendPromptDetached("old-session", "input", []*leapmuxv1.Attachment{}, func(json.RawMessage, error) {})
	require.Error(t, err)
	assert.Empty(t, []byte(out.String()))
}

func TestDetachedPromptPreparesTheInputForItsSelectedTransport(t *testing.T) {
	t.Parallel()
	stdin := &agenttest.Stdin{}
	b, _ := newACPTurnBase(t, stdin)
	b.hooks.PreparePrompt = func(_ string, _ []agent.ClassifiedAttachment, blocks []map[string]any) error {
		blocks[0]["text"] = "prepared input"
		return nil
	}
	b.hooks.PromptParams = func(params map[string]any) { params["ext"] = "prepared metadata" }
	failure := errors.New("the selected transport refused submission")
	var request json.RawMessage
	send := func(prepared PreparedPrompt) error {
		params, err := prepared.MarshalParams()
		require.NoError(t, err)
		request = params
		return failure
	}
	require.Error(t, b.SendPromptDetachedUsing("old-session", agent.Input{Text: "input"}, send))
	assert.Empty(t, request)
	require.ErrorIs(t, b.SendPromptDetachedUsing("session-1", agent.Input{Text: "input"}, send), failure)
	assert.JSONEq(t, `{"sessionId":"session-1","prompt":[{"type":"text","text":"prepared input"}],"ext":"prepared metadata"}`, string(request))
	assert.Empty(t, stdin.String())
}

func TestChildPromptRefusesAnUnservedSessionBeforePreparation(t *testing.T) {
	t.Parallel()
	out := &agenttest.Stdin{}
	b, _ := newACPTurnBase(t, out)
	prepared := false
	b.hooks.PreparePrompt = func(string, []agent.ClassifiedAttachment, []map[string]any) error {
		prepared = true
		return nil
	}
	err := b.SendChildPromptDetached(ChildSessionTarget{RootSessionID: b.CurrentSessionID(), SessionID: "unserved-child", RowKey: "child-row"}, "input", nil, func(json.RawMessage, error) {})
	assert.ErrorIs(t, err, agent.ErrChildRouteNotReady)
	assert.False(t, prepared)
	assert.Empty(t, out.String())
}

func TestChildOperationsRefuseAnUninitializedProcess(t *testing.T) {
	t.Parallel()
	var b Base
	target := ChildSessionTarget{RootSessionID: "root", SessionID: "child", RowKey: "row"}
	assert.ErrorIs(t, b.SendChildPromptDetached(target, "input", nil, func(json.RawMessage, error) {}), agent.ErrChildRouteNotReady)
	_, err := b.LoadChildSession(target)
	assert.ErrorIs(t, err, agent.ErrChildRouteNotReady)
}

func TestChildPromptRejectsInvalidAndRetiredTargetsBeforePreparation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*Base, *ChildSessionTarget)
	}{
		{name: "empty root", change: func(_ *Base, target *ChildSessionTarget) { target.RootSessionID = "" }},
		{name: "empty child", change: func(_ *Base, target *ChildSessionTarget) { target.SessionID = "" }},
		{name: "empty row", change: func(_ *Base, target *ChildSessionTarget) { target.RowKey = "" }},
		{name: "root as child", change: func(_ *Base, target *ChildSessionTarget) { target.SessionID = target.RootSessionID }},
		{name: "wrong root", change: func(_ *Base, target *ChildSessionTarget) { target.RootSessionID = "another-root" }},
		{name: "replaced root", change: func(b *Base, _ *ChildSessionTarget) { b.SetSessionIDForTest("replacement-root") }},
		{name: "absent root", change: func(b *Base, _ *ChildSessionTarget) { b.SetSessionIDForTest("") }},
		{name: "stopped process", change: func(b *Base, _ *ChildSessionTarget) { b.SetStoppedForTest(true) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := &agenttest.Stdin{}
			b, _ := newACPTurnBase(t, out)
			target := ChildSessionTarget{RootSessionID: b.CurrentSessionID(), SessionID: "child", RowKey: "row"}
			require.True(t, b.AttachChildSession(target))
			tc.change(b, &target)
			prepared := false
			b.hooks.PreparePrompt = func(string, []agent.ClassifiedAttachment, []map[string]any) error {
				prepared = true
				return nil
			}
			err := b.SendChildPromptDetached(target, "input", nil, func(json.RawMessage, error) {})
			assert.ErrorIs(t, err, agent.ErrChildRouteNotReady)
			assert.False(t, prepared)
			assert.Empty(t, out.String())
			assert.False(t, b.AttachChildSession(target))
		})
	}
}

func TestPromptPreparationReceivesTheOriginalClassifiedAudio(t *testing.T) {
	t.Parallel()
	for _, child := range []bool{false, true} {
		t.Run(map[bool]string{false: "root", true: "child"}[child], func(t *testing.T) {
			t.Parallel()
			out := &agenttest.Stdin{}
			b, _ := newACPTurnBase(t, out)
			wantSession := "session-1"
			if child {
				wantSession = "child-session"
			}
			b.hooks.PreparePrompt = func(sessionID string, attachments []agent.ClassifiedAttachment, blocks []map[string]any) error {
				assert.Equal(t, wantSession, sessionID)
				require.Len(t, attachments, 1)
				assert.Equal(t, contracts.AttachmentMediaKindAudio, attachments[0].Kind)
				assert.Equal(t, "audio/wav", attachments[0].MIMEType)
				assert.Equal(t, []byte{0, 255, 1}, attachments[0].Data)
				require.Len(t, blocks, 2)
				assert.Equal(t, map[string]any{"type": "text", "text": "listen"}, blocks[0])
				assert.Equal(t, map[string]any{"type": "resource", "resource": map[string]any{"uri": "voice.wav", "mimeType": "audio/wav", "blob": "AP8B"}}, blocks[1])
				return nil
			}
			attachments := []*leapmuxv1.Attachment{{Filename: "voice.wav", MimeType: "audio/wav", Data: []byte{0, 255, 1}}}
			if child {
				target := ChildSessionTarget{RootSessionID: b.CurrentSessionID(), SessionID: wantSession, RowKey: "child-row"}
				require.True(t, b.AttachChildSession(target))
				require.NoError(t, b.SendChildPromptDetached(target, "listen", attachments, func(json.RawMessage, error) {}))
			} else {
				require.NoError(t, agenttest.SendInput(b, "listen", attachments))
			}
		})
	}
}

func TestRootPromptTransportReceivesTypedPreparedPromptLazily(t *testing.T) {
	t.Parallel()
	out := &agenttest.Stdin{}
	b, _ := newACPTurnBase(t, out)

	var seen PreparedPrompt
	b.hooks.RootPromptTransport = func(_ agent.NativeInputReceipt, prepared PreparedPrompt) (func(func(json.RawMessage, error)) error, error) {
		seen = prepared
		return nil, nil // Fall back to ACP, exercising MarshalParams.
	}

	attachments := []*leapmuxv1.Attachment{{Filename: "pic.png", MimeType: "image/png", Data: []byte{1, 2, 3}}}
	_, err := b.SendInput(agent.Input{Text: "describe", Attachments: attachments})
	require.NoError(t, err)

	assert.Equal(t, "session-1", seen.SessionID)
	assert.Nil(t, seen.params, "RootPromptTransport must receive typed blocks without eager JSON marshaling")
	require.Len(t, seen.Blocks, 2)
	assert.Equal(t, "text", seen.Blocks[0]["type"])
	assert.Equal(t, "image", seen.Blocks[1]["type"])
	assert.Contains(t, out.String(), `"method":"session/prompt"`, "returning nil sender falls back to ACP MarshalParams")
}

func TestPDFPromptPreparation(t *testing.T) {
	t.Parallel()
	for _, session := range []bool{false, true} {
		t.Run(fmt.Sprintf("session=%t", session), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			out := &pdfPromptTestStdin{onPrompt: func(blocks []map[string]any) {
				if assert.Len(t, blocks, 3) {
					text, _ := blocks[0]["text"].(string)
					assert.True(t, strings.HasPrefix(text, "Read.\n\n"))
					assert.NoError(t, agenttest.CheckPDFPrompt(dir, text))
					assert.Equal(t, "image", blocks[1]["type"])
					assert.Equal(t, "AQ==", blocks[1]["data"])
					resource, _ := blocks[2]["resource"].(map[string]any)
					assert.Equal(t, "body", resource["text"])
					assert.NotContains(t, resource, "blob")
				}
			}}
			b, _ := newACPTurnBase(t, out)
			b.SetWorkingDirForTest(dir)
			pdf := agenttest.PDFAttachment()
			send := func(files ...*leapmuxv1.Attachment) error {
				t.Helper()
				var delivery agent.InputDelivery
				var err error
				if session {
					delivery, err = b.SendInputForSession("session-1", agent.Input{Text: "Read.", Attachments: files})
				} else {
					delivery, err = b.SendInput(agent.Input{Text: "Read.", Attachments: files})
				}
				if err != nil {
					assert.Empty(t, delivery)
					assert.False(t, b.PromptActive())
					assert.Empty(t, out.String())
				} else {
					require.Equal(t, agent.InputStartedTurn, delivery.Disposition)
					assert.Equal(t, "session-1", delivery.Receipt.SessionID)
					assert.NotEmpty(t, delivery.Receipt.InputID)
				}
				return err
			}
			files := []*leapmuxv1.Attachment{pdf, {Filename: "img.png", Data: []byte{1}}, {Filename: "a.txt", Data: []byte("body")}}
			_, original, err := b.preparePromptBlocks("session-1", agent.Input{Text: "Read.", Attachments: files})
			require.NoError(t, err)
			require.Len(t, original, 4)
			assert.Equal(t, "JVBERgD/", original[1]["resource"].(map[string]any)["blob"])
			b.hooks.PDFPathPolicy = func(att agent.ClassifiedAttachment) error {
				return providerkit.ValidateTextImageAndPDFAttachment("test", att)
			}
			staleDelivery, err := b.SendInputForSession("stale", agent.Input{Text: "Read.", Attachments: files})
			require.ErrorIs(t, err, agent.ErrInputSessionChanged)
			assert.Empty(t, staleDelivery.Receipt)
			require.ErrorContains(t, send(pdf, agenttest.BinaryAttachment()), "archive.bin")
			require.ErrorContains(t, send(&leapmuxv1.Attachment{Filename: "empty.pdf"}), "empty.pdf")
			root := filepath.Join(dir, ".leapmux")
			refusal := errors.New("invalid prompt")
			b.hooks.PreparePrompt = func(_ string, input []agent.ClassifiedAttachment, blocks []map[string]any) error {
				assert.Equal(t, agent.ClassifyAttachments(files), input)
				assert.Len(t, blocks, 3)
				assert.NoDirExists(t, root)
				return refusal
			}
			require.ErrorIs(t, send(files...), refusal)
			b.hooks.PreparePrompt = nil
			require.NoError(t, os.WriteFile(root, nil, 0o600))
			require.Error(t, send(files...))
			require.False(t, b.PromptActive())
			assert.Empty(t, out.String())
			require.NoError(t, os.Remove(root))
			require.NoError(t, send(files...))
			assert.Equal(t, 1, strings.Count(out.String(), "\n"))
		})
	}
}

func TestPDFPromptDefersUploadPastParamValidationAndReleasesSessionMu(t *testing.T) {
	t.Parallel()

	t.Run("PromptParams validation failure writes no PDF files", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		out := &agenttest.Stdin{}
		b, _ := newACPTurnBase(t, out)
		b.SetWorkingDirForTest(dir)
		b.hooks.PDFPathPolicy = func(att agent.ClassifiedAttachment) error {
			return providerkit.ValidateTextImageAndPDFAttachment("test", att)
		}
		b.hooks.PromptParams = func(fields map[string]any) {
			fields["sessionId"] = "wrong-session"
		}

		_, err := b.SendInput(agent.Input{Text: "Read.", Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()}})
		require.ErrorContains(t, err, "another session")
		assert.NoDirExists(t, filepath.Join(dir, ".leapmux"))
	})

	t.Run("PDF upload runs without holding sessionMu", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		out := &agenttest.Stdin{}
		b, _ := newACPTurnBase(t, out)
		b.SetWorkingDirForTest(dir)
		b.hooks.PDFPathPolicy = func(att agent.ClassifiedAttachment) error {
			return providerkit.ValidateTextImageAndPDFAttachment("test", att)
		}
		lockedDuringUpload := true
		t.Cleanup(uploads.BeforeUploadReturnsForTest(dir, func() {
			if b.SessionMuForTest().TryLock() {
				lockedDuringUpload = false
				b.SessionMuForTest().Unlock()
			}
		}))

		_, err := b.SendInput(agent.Input{Text: "Read.", Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()}})
		require.NoError(t, err)
		assert.False(t, lockedDuringUpload, "PDF disk write must not hold sessionMu")
	})

	t.Run("WithActivePromptSession allows nil prepare", func(t *testing.T) {
		t.Parallel()
		b, _ := newACPTurnBase(t, &agenttest.Stdin{})
		b.SetPromptActiveForTest(true)
		var gotSession string
		require.NoError(t, b.WithActivePromptSession(nil, func(sessionID string) error {
			gotSession = sessionID
			return nil
		}))
		assert.Equal(t, "session-1", gotSession)
	})

	t.Run("stop during PDF upload refuses dispatch without writing prompt", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		out := &agenttest.Stdin{}
		b, _ := newACPTurnBase(t, out)
		b.SetWorkingDirForTest(dir)
		b.hooks.PDFPathPolicy = func(att agent.ClassifiedAttachment) error {
			return providerkit.ValidateTextImageAndPDFAttachment("test", att)
		}
		t.Cleanup(uploads.BeforeUploadReturnsForTest(dir, func() {
			b.SetStoppedForTest(true)
		}))

		_, err := b.SendInput(agent.Input{Text: "Read.", Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()}})
		require.ErrorContains(t, err, "agent is stopped")
		assert.Empty(t, out.String())
		assert.False(t, b.PromptActive())
	})
}

type pdfPromptTestStdin struct {
	agenttest.Stdin
	onPrompt func([]map[string]any)
}

func (s *pdfPromptTestStdin) Write(data []byte) (int, error) {
	var frame struct {
		Method string `json:"method"`
		Params struct {
			Prompt []map[string]any `json:"prompt"`
		} `json:"params"`
	}
	if err := json.Unmarshal(data, &frame); err != nil {
		return 0, err
	}
	if frame.Method != MethodSessionPrompt {
		return 0, fmt.Errorf("unexpected method %q", frame.Method)
	}
	s.onPrompt(frame.Params.Prompt)
	return s.Stdin.Write(data)
}
