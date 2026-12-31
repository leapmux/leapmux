package qoder

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func customCatalogQoderAgent(t *testing.T, raw string) *Agent {
	t.Helper()
	a := newOfflineAgent(t, &agenttest.Sink{})
	models, err := qoderCustomModels(json.RawMessage(raw))
	require.NoError(t, err)
	a.customModels = models
	return a
}

func TestPlanModeChangedReportsNativeWorkingState(t *testing.T) {
	t.Parallel()
	a := newOfflineAgent(t, &agenttest.Sink{})
	a.permissionMode = contracts.QoderModeAcceptEdits
	mode := func() string { return a.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDPermissionMode] }

	assert.Equal(t, contracts.QoderModeAcceptEdits, mode())
	a.HandleOutput([]byte(`{"type":"system","subtype":"plan_mode_changed","plan_mode":{"active":true}}`))
	assert.Equal(t, contracts.QoderModePlan, mode())
	a.HandleOutput([]byte(`{"type":"system","subtype":"plan_mode_changed","plan_mode":{}}`))
	assert.Equal(t, contracts.QoderModePlan, mode(), "a missing active value must not end Plan")
	a.HandleOutput([]byte(`{"type":"system","subtype":"plan_mode_changed","plan_mode":{"active":"false"}}`))
	assert.Equal(t, contracts.QoderModePlan, mode(), "an invalid active value must not end Plan")
	a.HandleOutput([]byte(`{"type":"system","subtype":"plan_mode_changed","plan_mode":{"active":false}}`))
	assert.Equal(t, contracts.QoderModeAcceptEdits, mode())
}

// The stored mode follows what Qoder runs. An approved plan whose chosen mode Qoder refuses must
// not leave the stored mode in Plan.
func TestPlanModeChangedPublishesTheModeThatRuns(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.permissionMode = contracts.QoderModeAuto
	frame := func(active bool) []byte {
		return fmt.Appendf(nil, `{"type":"system","subtype":"plan_mode_changed","plan_mode":{"active":%t}}`, active)
	}
	for _, active := range []bool{false, true, true, false} {
		a.HandleOutput(frame(active))
	}
	assert.Equal(t, []string{contracts.QoderModePlan, contracts.QoderModeAuto}, sink.PermissionModes(), "a repeated state publishes nothing")

	// A session that Plan opened has no other mode, so it runs the default one after the plan.
	a.permissionMode = contracts.QoderModePlan
	a.HandleOutput(frame(false))
	assert.Equal(t, contracts.QoderModeDefault, sink.PermissionMode())
}

// qoderExitPlanRequest is a request to use tool that states planPath as the plan file.
func qoderExitPlanRequest(t *testing.T, requestID, tool, agentID, planPath string) []byte {
	t.Helper()
	return agenttest.MustJSON(t, map[string]any{"type": "control_request", "request_id": requestID, "request": map[string]any{
		"subtype": "can_use_tool", "tool_name": tool, "tool_use_id": "exit-plan", "agent_id": agentID, "input": map[string]any{},
		"details": map[string]any{"type": tool, "planPath": planPath},
	}})
}

// Qoder states the path of its plan file in the request to leave plan mode, and no plan. An
// approval with Clear Context runs the plan of the request, so LeapMux reads the file before the
// user can answer.
func TestExitPlanModeRequestStatesThePlanFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "nimble-stream-bream.md")
	const plan = "# Ship it\n\n1. Build.\n"
	agenttest.WriteFixtureFile(t, path, plan)
	for name, tc := range map[string]struct {
		tool, agentID string
		want          string
	}{
		"the plan of the agent":   {"ExitPlanMode", "", plan},
		"the plan of a subagent":  {"ExitPlanMode", "child-native", ""},
		"a request for something": {"Bash", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newOfflineAgent(t, &sink.Sink)
			a.sink = agent.NewProviderServices(sink)
			a.HandleOutput(qoderExitPlanRequest(t, "exit-1", tc.tool, tc.agentID, path))
			require.Equal(t, 1, sink.PublishedControlCount(), "the user can answer in each case")
			assert.Equal(t, tc.want, agenttest.RequestedPlanOf(qoderProvider{}, sink.LastPublishedControl()))
			if tc.want == "" {
				assert.Zero(t, sink.PlanUpdateCount())
			} else {
				assert.Equal(t, "Ship it", sink.LastPlanUpdate().Title)
			}
		})
	}
}

// A plan file that LeapMux cannot read must not pass for the plan of an earlier request.
func TestExitPlanModeRequestWithoutAReadablePlanStatesNone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	good, blank, long := filepath.Join(dir, "good.md"), filepath.Join(dir, "blank.md"), filepath.Join(dir, "long.md")
	agenttest.WriteFixtureFile(t, good, "# Older plan")
	agenttest.WriteFixtureFile(t, blank, " \n")
	agenttest.WriteFixtureFile(t, long, strings.Repeat("a", providerkit.PlanReadLimit+1))
	for name, path := range map[string]string{
		"a missing file": filepath.Join(dir, "gone.md"), "an unreadable file": dir, "a file that is too long": long,
		"a blank file": blank, "no path": "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newOfflineAgent(t, &sink.Sink)
			a.sink = agent.NewProviderServices(sink)
			for index, step := range []struct{ path, want string }{{good, "# Older plan"}, {path, ""}, {good, "# Older plan"}} {
				a.HandleOutput(qoderExitPlanRequest(t, fmt.Sprintf("exit-%d", index), "ExitPlanMode", "", step.path))
				require.Equal(t, index+1, sink.PublishedControlCount())
				assert.Equal(t, step.want, strings.TrimSpace(agenttest.RequestedPlanOf(qoderProvider{}, sink.LastPublishedControl())))
			}
		})
	}
}

func TestAvailableModelsUpdateOffersTheModelGroup(t *testing.T) {
	t.Parallel()
	a := newOfflineAgent(t, &agenttest.Sink{})
	a.HandleOutput([]byte(`{"type":"system","subtype":"available_models_update","models":[{"value":"model-a","displayName":"Model A","isEnabled":true},{"value":"model-b","displayName":"Model B","isEnabled":true}],"currentModel":"model-a"}`))

	var model *leapmuxv1.AvailableOptionGroup
	for _, group := range a.OptionGroups() {
		if group.GetId() == agent.OptionIDModel {
			model = group
		}
	}
	require.NotNil(t, model)
	assert.Equal(t, "model-a", model.GetCurrentValue())
	require.Len(t, model.GetOptions(), 2)
	assert.Equal(t, []string{"model-a", "model-b"}, []string{model.GetOptions()[0].GetId(), model.GetOptions()[1].GetId()})
}

func TestCustomCatalogRemainsWhenNativeCatalogIsEmpty(t *testing.T) {
	t.Parallel()
	a := customCatalogQoderAgent(t, `{"configs":[{"providerId":"mockprov","models":[{"id":"first","displayName":"First Model"},{"id":"second","displayName":"Second Model"}]}]}`)
	a.model = "mockprov/first"
	a.HandleOutput([]byte(`{"type":"system","subtype":"available_models_update","models":[],"currentModel":"mockprov/first"}`))
	assert.Equal(t, []string{"mockprov/first", "mockprov/second"}, qoderModelIDs(a))
	for _, group := range a.OptionGroups() {
		if group.Id == agent.OptionIDModel {
			assert.Equal(t, "mockprov/first", group.CurrentValue)
			assert.Equal(t, "First Model", group.Options[0].Name)
			assert.Equal(t, "Second Model", group.Options[1].Name)
		}
	}
}

func TestCustomCatalogComplementsNativeModels(t *testing.T) {
	t.Parallel()
	a := customCatalogQoderAgent(t, `{"configs":[{"providerId":"mockprov","models":[{"id":"first"},{"id":"second"}]}]}`)
	a.HandleOutput([]byte(`{"type":"system","subtype":"available_models_update","models":[{"value":"native-one","displayName":"Native One","isEnabled":true},{"value":"native-two","displayName":"Native Two","isEnabled":true}],"currentModel":"native-one"}`))
	assert.Equal(t, []string{"native-one", "native-two", "mockprov/first", "mockprov/second"}, qoderModelIDs(a))
}

func TestCustomModelsDeduplicateAndSortProviders(t *testing.T) {
	t.Parallel()
	models, err := qoderCustomModels(json.RawMessage(`{"configs":[{"providerId":"zeta","models":[{"id":"m","displayName":"Zeta"},{"id":"m","displayName":"Duplicate"}]},{"providerId":"alpha","models":[{"id":"first","displayName":"First"},{"id":"implicit"}]}]}`))
	require.NoError(t, err)
	require.Len(t, models, 3)
	assert.Equal(t, []string{"alpha/first", "alpha/implicit", "zeta/m"}, []string{models[0].id, models[1].id, models[2].id})
	assert.Equal(t, "Zeta", models[2].displayName)
	assert.Equal(t, "implicit", models[1].displayName)
}

func TestCustomCatalogRejectsMalformedReplies(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`{`, `null`, `{}`, `{"configs":null}`, `{"configs":{}}`, `{"configs":[{"providerId":1}]}`, `{"configs":[{"providerId":"p","models":[{"id":false}]}]}`} {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			_, err := qoderCustomModels(json.RawMessage(raw))
			require.Error(t, err)
		})
	}
	empty, err := qoderCustomModels(json.RawMessage(`{"configs":[]}`))
	require.NoError(t, err)
	assert.Empty(t, empty)
	ignored, err := qoderCustomModels(json.RawMessage(`{"configs":[{"providerId":"","models":[{"id":"m"}]},{"providerId":"p","models":[{"id":""},{"id":"  "}]}]}`))
	require.NoError(t, err)
	assert.Empty(t, ignored)
}

func TestUpdateSettingsSetsTheModelOnTheRunningSession(t *testing.T) {
	t.Parallel()
	a := newOfflineAgent(t, &agenttest.Sink{})
	a.HandleOutput([]byte(`{"type":"system","subtype":"available_models_update","models":[{"value":"model-a","displayName":"Model A","isEnabled":true},{"value":"model-b","displayName":"Model B","isEnabled":true}],"currentModel":"model-a"}`))
	stdin := &controlLogStdin{agent: a}
	a.SetStdinForTest(stdin)

	result := a.UpdateSettings(map[string]string{agent.OptionIDModel: "model-b"})
	setModel := stdin.logged(contracts.QoderControlRequestSubtypeSetModel)
	require.Len(t, setModel, 1, "a model choice must reach Qoder's control channel")
	assert.Equal(t, "model-b", setModel[0]["model"])
	assert.Equal(t, "model-b", result.SurfacedOptions[agent.OptionIDModel])
	assert.True(t, result.AppliedLive)
}

// sentUserFrame returns the one stream-json line that the agent wrote.
func sentUserFrame(t *testing.T, stdin *agenttest.Stdin) string {
	t.Helper()
	written := stdin.String()
	require.True(t, strings.HasSuffix(written, "\n"), "a stream-json frame must end its line")
	lines := strings.Split(strings.TrimSuffix(written, "\n"), "\n")
	require.Len(t, lines, 1, "one prompt must write exactly one stream-json line")
	return lines[0]
}

func testPNGAttachment() *leapmuxv1.Attachment {
	return &leapmuxv1.Attachment{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G', 0x00}}
}

func testPDFAttachment() *leapmuxv1.Attachment {
	return agenttest.PDFAttachment()
}

// userContentOrderCase is one prompt and the exact stream-json user frame
// that Qoder must receive for it.
type userContentOrderCase struct {
	name        string
	text        string
	attachments []*leapmuxv1.Attachment
	want        string
}

// userContentOrderCases pins the content order that qoderUserContent states:
// every attachment first, in the order that the user attached it, and the
// prompt text last, also when the prompt text is empty.
func userContentOrderCases() []userContentOrderCase {
	gif := &leapmuxv1.Attachment{Filename: "chart.gif", MimeType: "image/gif", Data: []byte("GIF89a")}
	note := &leapmuxv1.Attachment{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("unique-note-42")}
	const pngBlock = `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORwA="}}`
	const gifBlock = `{"type":"image","source":{"type":"base64","media_type":"image/gif","data":"R0lGODlh"}}`
	const noteBlock = `{"type":"text","text":"<attached-file name=\"notes.txt\" mime-type=\"text/plain\">\nunique-note-42\n</attached-file>"}`
	frame := func(content string) string {
		return `{"type":"user","session_id":"session-1","message":{"role":"user","content":` + content + `}}`
	}
	return []userContentOrderCase{
		{
			name: "text only stays a plain string",
			text: "Describe this.",
			want: frame(`"Describe this."`),
		},
		{
			name:        "nil attachments leave a plain string",
			text:        "Describe this.",
			attachments: []*leapmuxv1.Attachment{nil, nil},
			want:        frame(`"Describe this."`),
		},
		{
			name:        "an image precedes the text",
			text:        "Describe this.",
			attachments: []*leapmuxv1.Attachment{testPNGAttachment()},
			want:        frame(`[` + pngBlock + `,{"type":"text","text":"Describe this."}]`),
		},
		{
			name:        "a text attachment precedes the text",
			text:        "Read the note.",
			attachments: []*leapmuxv1.Attachment{note},
			want:        frame(`[` + noteBlock + `,{"type":"text","text":"Read the note."}]`),
		},
		{
			name:        "mixed attachments keep their order before the text",
			text:        "Compare them.",
			attachments: []*leapmuxv1.Attachment{testPNGAttachment(), nil, note, gif},
			want:        frame(`[` + pngBlock + `,` + noteBlock + `,` + gifBlock + `,{"type":"text","text":"Compare them."}]`),
		},
		{
			name:        "images without text still end with the text block",
			text:        "",
			attachments: []*leapmuxv1.Attachment{testPNGAttachment(), gif},
			want:        frame(`[` + pngBlock + `,` + gifBlock + `,{"type":"text","text":""}]`),
		},
	}
}

func TestSendInputPutsThePromptTextLast(t *testing.T) {
	t.Parallel()
	for _, tc := range userContentOrderCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := newOfflineAgent(t, &agenttest.Sink{})
			stdin := &agenttest.Stdin{}
			a.SetStdinForTest(stdin)

			delivery, err := a.SendInput(agent.Input{Text: tc.text, Attachments: tc.attachments})
			require.NoError(t, err)
			require.NotEmpty(t, delivery.Receipt.InputID)
			var want map[string]any
			require.NoError(t, json.Unmarshal([]byte(tc.want), &want))
			want["uuid"] = delivery.Receipt.InputID
			wantRaw, err := json.Marshal(want)
			require.NoError(t, err)
			assert.JSONEq(t, string(wantRaw), sentUserFrame(t, stdin))
		})
	}
}

// TestSteerInputPutsThePromptTextLast requires the steering frame to carry the
// same content as a new prompt. Qoder queues a user frame that arrives during a
// turn with its content unchanged, and reads that content again when the queued
// prompt starts a turn of its own.
func TestSteerInputPutsThePromptTextLast(t *testing.T) {
	t.Parallel()
	for _, tc := range userContentOrderCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := newOfflineAgent(t, &agenttest.Sink{})
			stdin := &agenttest.Stdin{}
			a.SetStdinForTest(stdin)
			a.mu.Lock()
			a.active = true
			a.mu.Unlock()

			require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: tc.text, Attachments: tc.attachments}))
			assert.JSONEq(t, tc.want, sentUserFrame(t, stdin))
		})
	}
}

func TestSendInputRejectsAnUnsupportedAttachmentBeforeTheTurnStarts(t *testing.T) {
	t.Parallel()
	a := newOfflineAgent(t, &agenttest.Sink{})
	stdin := &agenttest.Stdin{}
	a.SetStdinForTest(stdin)

	err := agenttest.SendInput(a, "Read both.", []*leapmuxv1.Attachment{testPNGAttachment(), agenttest.BinaryAttachment()})
	require.ErrorContains(t, err, "archive.bin")
	assert.Empty(t, stdin.String(), "a rejected prompt must write no partial frame")
	a.mu.Lock()
	active := a.active
	a.mu.Unlock()
	assert.False(t, active, "a rejected prompt must not start a turn")

	delivery, err := a.SendInput(agent.Input{Text: "Describe this."})
	require.NoError(t, err, "the next prompt must not see a busy agent")
	assert.JSONEq(t, fmt.Sprintf(`{"type":"user","uuid":%q,"session_id":"session-1","message":{"role":"user","content":"Describe this."}}`, delivery.Receipt.InputID), sentUserFrame(t, stdin))
}

func TestSteerInputRejectsAnUnsupportedAttachment(t *testing.T) {
	t.Parallel()
	a := newOfflineAgent(t, &agenttest.Sink{})
	stdin := &agenttest.Stdin{}
	a.SetStdinForTest(stdin)
	a.mu.Lock()
	a.active = true
	a.mu.Unlock()

	err := agenttest.SteerInput(a, agent.SteerRequest{Content: "Read both.", Attachments: []*leapmuxv1.Attachment{testPNGAttachment(), agenttest.BinaryAttachment()}})
	require.ErrorContains(t, err, "archive.bin", "a steer must not drop an attachment that Qoder cannot read")
	assert.Empty(t, stdin.String(), "a rejected steer must write no partial frame")
	a.mu.Lock()
	active := a.active
	a.mu.Unlock()
	assert.True(t, active, "a rejected steer must leave the running turn alone")
}

func TestSteerInputWithoutATurnWritesNothing(t *testing.T) {
	t.Parallel()
	a := newOfflineAgent(t, &agenttest.Sink{})
	stdin := &agenttest.Stdin{}
	a.SetStdinForTest(stdin)

	err := agenttest.SteerInput(a, agent.SteerRequest{Content: "Look at this too.", Attachments: []*leapmuxv1.Attachment{testPNGAttachment()}})
	require.ErrorIs(t, err, agent.ErrNoActiveTurn)
	assert.Empty(t, stdin.String())
}

func TestPDFFilePolicy(t *testing.T) {
	t.Parallel()
	agenttest.CheckPDFPolicy(t, qoderProvider{}.ValidateAttachment)
	for _, kind := range []contracts.AttachmentMediaKind{contracts.AttachmentMediaKindPdf, contracts.AttachmentMediaKindBinary} {
		err := qoderProvider{}.ValidateAttachment(agent.ClassifiedAttachment{Filename: "file", Kind: kind})
		require.Error(t, err, "Qoder's stream user frame cannot carry %s bytes", kind)
	}
}

type qoderPDFStdin struct {
	*agenttest.Stdin
	dir      string
	observed chan error
}

func (s *qoderPDFStdin) Write(data []byte) (int, error) {
	select {
	case s.observed <- checkQoderPDFFrame(s.dir, data):
	default:
		// sentUserFrame checks the complete write count after delivery.
	}
	return s.Stdin.Write(data)
}

func checkQoderPDFFrame(dir string, data []byte) error {
	var frame UserInputMessage
	if err := json.Unmarshal(data, &frame); err != nil {
		return err
	}
	switch content := frame.Message.Content.(type) {
	case string:
		return agenttest.CheckPDFPrompt(dir, content)
	case []any:
		if len(content) != 0 {
			block, _ := content[len(content)-1].(map[string]any)
			text, _ := block["text"].(string)
			return agenttest.CheckPDFPrompt(dir, text)
		}
	}
	return fmt.Errorf("Qoder received no prompt text")
}

func TestPDFPathDelivery(t *testing.T) {
	t.Parallel()
	for _, steer := range []bool{false, true} {
		for _, mixed := range []bool{false, true} {
			t.Run(fmt.Sprintf("steer=%t/mixed=%t", steer, mixed), func(t *testing.T) {
				t.Parallel()
				a, sink, stdin := newGoalAgent(t)
				a.opts.WorkingDir = t.TempDir()
				observed := make(chan error, 1)
				a.SetStdinForTest(&qoderPDFStdin{Stdin: stdin, dir: a.opts.WorkingDir, observed: observed})
				a.setTurnActive(steer)
				before := sink.TurnStates()
				checkRefusal := func(receipt agent.NativeInputReceipt) {
					t.Helper()
					require.Empty(t, receipt)
					require.Empty(t, stdin.String())
					require.Empty(t, observed)
					require.Nil(t, a.inputReply)
					require.Empty(t, a.queuedSteers)
					require.Equal(t, steer, a.active)
					require.Equal(t, before, sink.TurnStates())
					require.Empty(t, sink.NativeReplyRetirements())
					require.Empty(t, sink.SteerResolutions())
				}
				delivery, err := a.SendInputForSession("old", agent.Input{Text: "", Attachments: []*leapmuxv1.Attachment{testPDFAttachment()}})
				require.ErrorIs(t, err, agent.ErrInputSessionChanged)
				checkRefusal(delivery.Receipt)
				agenttest.PDFDispatch(t, a.opts.WorkingDir, mixed, func(text string, files []*leapmuxv1.Attachment) error {
					if text != "" {
						files = append(files, testPNGAttachment())
					}
					var receipt agent.InputDelivery
					var err error
					if steer {
						receipt, err = a.SteerInput(agent.SteerRequest{Content: text, Attachments: files, InputID: "input", AttemptID: "attempt"})
					} else {
						receipt, err = a.SendInputForSession(a.nativeSessionID(), agent.Input{Text: text, Attachments: files})
					}
					if err != nil {
						checkRefusal(receipt.Receipt)
					}
					return err
				})
				var frame UserInputMessage
				require.NoError(t, json.Unmarshal([]byte(sentUserFrame(t, stdin)), &frame))
				require.Len(t, observed, 1)
				require.NoError(t, <-observed)
				require.NotEmpty(t, frame.UUID)
				if steer {
					require.Len(t, a.queuedSteers, 1)
					require.Contains(t, a.queuedSteers, frame.UUID)
				}
				if mixed {
					blocks := frame.Message.Content.([]any)
					require.Len(t, blocks, 3)
					assert.Contains(t, blocks[0].(map[string]any)["text"], "KEEP_TEXT")
					assert.Equal(t, "image", blocks[1].(map[string]any)["type"])
					assert.Equal(t, "text", blocks[2].(map[string]any)["type"])
				} else {
					assert.IsType(t, "", frame.Message.Content)
				}
			})
		}
	}
}
