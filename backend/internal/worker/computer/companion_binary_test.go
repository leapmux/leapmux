package computer

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
)

// requireCompanionEnv makes the test of the real companion fail, and not skip, when its
// binary is absent or old. CI sets it after it built the companion.
const requireCompanionEnv = "LEAPMUX_TEST_REQUIRE_COMPUTER"

const buildCompanionHint = "run `cargo build --locked` in computer/rust"

// companionBinaryProblem returns why a test cannot use the binary, or "". A binary that
// is older than one of its inputs speaks another version of the protocol.
//
// Cargo writes the inputs of a build into the file `<binary>.d`. Another list would be wrong:
// a source file of another system never makes cargo build the binary again, so the binary
// would stay too old after each build.
func companionBinaryProblem(binary string) string {
	built, err := os.Stat(binary)
	if err != nil {
		return fmt.Sprintf("the debug build of LeapMux Computer Use is absent (%v): %s", err, buildCompanionHint)
	}
	inputs, err := buildInputs(strings.TrimSuffix(binary, ".exe") + ".d")
	if err != nil {
		return fmt.Sprintf("cannot read the inputs of LeapMux Computer Use (%v): %s", err, buildCompanionHint)
	}
	for _, path := range inputs {
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Sprintf("an input of LeapMux Computer Use is gone (%v): %s", err, buildCompanionHint)
		}
		if !info.IsDir() && info.ModTime().After(built.ModTime()) {
			return fmt.Sprintf("the debug build of LeapMux Computer Use is older than %s: %s", path, buildCompanionHint)
		}
	}
	return ""
}

// buildInputs reads a file of cargo with one line, "<binary>: <input> <input> …". A space in
// a path has a backslash before it.
func buildInputs(path string) ([]string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// The colon of a drive in a Windows path has no space after it.
	_, list, found := strings.Cut(strings.TrimSpace(string(content)), ": ")
	if !found {
		return nil, fmt.Errorf("%s lists no input", path)
	}
	const space = "\x00"
	inputs := strings.Fields(strings.ReplaceAll(list, `\ `, space))
	for i, input := range inputs {
		inputs[i] = strings.ReplaceAll(input, space, " ")
	}
	return inputs, nil
}

func realCompanionBinary(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	require.NoError(t, err)
	rust := filepath.Join(root, "computer", "rust")
	binary := filepath.Join(rust, "target", "debug", DefaultCompanionBinaryName())
	problem := companionBinaryProblem(binary)
	if problem == "" {
		return binary
	}
	if os.Getenv(requireCompanionEnv) == "1" {
		t.Fatalf("%s=1 requires the test of the real companion, but %s", requireCompanionEnv, problem)
	}
	t.Skipf("no test of the real companion: %s", problem)
	return ""
}

func TestCompanionBinaryIsUsableOnlyWhenItIsNewerThanItsInputs(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "a folder")
	require.NoError(t, os.Mkdir(dir, 0o755))
	input, other := filepath.Join(dir, "action.rs"), filepath.Join(dir, "windows.rs")
	built := time.Now().Add(-time.Hour)
	writeAt := func(path, content string, at time.Time) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		require.NoError(t, os.Chtimes(path, at, at))
	}
	writeAt(input, "x", built.Add(-time.Minute))
	// A source that this system does not compile.
	writeAt(other, "x", built.Add(time.Minute))

	for _, name := range []string{"leapmux-computer-use", "leapmux-computer-use.exe"} {
		t.Run(name, func(t *testing.T) {
			binary := filepath.Join(dir, name)
			list := filepath.Join(dir, "leapmux-computer-use.d")
			require.NoError(t, os.RemoveAll(list))
			writeAt(input, "x", built.Add(-time.Minute))
			assert.Contains(t, companionBinaryProblem(binary), "is absent")
			writeAt(binary, "x", built)
			assert.Contains(t, companionBinaryProblem(binary), "cannot read the inputs")
			writeAt(list, "no list", built)
			assert.Contains(t, companionBinaryProblem(binary), "lists no input")

			escape := func(path string) string { return strings.ReplaceAll(path, " ", `\ `) }
			// Cargo lists a directory also, such as the one of the models.
			writeAt(list, escape(binary)+": "+escape(dir)+" "+escape(input)+"\n", built)
			assert.Empty(t, companionBinaryProblem(binary))

			writeAt(input, "x", built.Add(time.Minute))
			problem := companionBinaryProblem(binary)
			assert.Contains(t, problem, "older than "+input)
			assert.Contains(t, problem, buildCompanionHint)
			require.NoError(t, os.Remove(input))
			assert.Contains(t, companionBinaryProblem(binary), "is gone")
		})
	}
}

// connectFakeCompanionBinary returns a Manager that permits control, with the Rust
// companion. The companion runs with --fake, so it reads and changes nothing on this
// desktop. sendCommand gives it a command for the tab "tab".
func connectFakeCompanionBinary(t *testing.T) (m *Manager, sendCommand func(command string)) {
	t.Helper()
	binary := realCompanionBinary(t)
	address := locallistentest.UniqueListenURL(t, "comp-real-fake")
	endpoint, err := CompanionSocketEndpoint(address)
	require.NoError(t, err)
	m, err = startManager(ManagerConfig{DataDir: t.TempDir(), SocketURL: address, Queries: openTestQueries(t)})
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(m) })

	control := filepath.Join(t.TempDir(), "control")
	companion := exec.CommandContext(t.Context(), binary, "--fake", "--socket", endpoint, "--fake-control-file", control)
	companion.Stdout, companion.Stderr = os.Stdout, os.Stderr
	require.NoError(t, companion.Start())
	t.Cleanup(func() { _ = companion.Process.Kill(); _ = companion.Wait() })
	require.Eventually(t, func() bool { return m.Availability(t.Context()).GetCompanionConnected() }, 20*time.Second, 50*time.Millisecond)
	require.NoError(t, setLocalPolicy(t, m, policyControl))
	return m, func(command string) {
		t.Helper()
		file, err := os.OpenFile(control, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		require.NoError(t, err)
		_, err = file.WriteString(command + " tab\n")
		require.NoError(t, errors.Join(err, file.Close()))
	}
}

// The tests with this binary are the only ones of the protocol between the Go Worker and
// the Rust companion.
func TestRealFakeCompanionBinaryEndToEnd(t *testing.T) {
	t.Parallel()
	m, sendCommand := connectFakeCompanionBinary(t)
	state := openTestSession(t, m, "tab", "agent")
	require.Greater(t, len(state.GetDisplays()), 1)
	assert.True(t, m.CompanionDecoder().Available(), "the companion reports its decoder in the availability")

	picked, err := m.HitTest(t.Context(), &leapmuxv1.HitTestComputerElementRequest{TabId: "tab", X: 100, Y: 100})
	require.NoError(t, err)
	block := FormatPickBlock("tab", picked.GetPick())
	assert.Contains(t, block, "```leapmux-computer-pick")
	assert.Contains(t, block, "untrusted app data")

	// The companion recognizes a real picture, in a second process of the same executable.
	imageBytes, err := os.ReadFile(testutil.RepoPath(t, "computer", "rust", "testdata", "recognition", "label.png"))
	require.NoError(t, err)
	region := &leapmuxv1.ComputerRegionPick{Bounds: &leapmuxv1.ComputerRect{Width: 150, Height: 40}, Png: imageBytes}
	pickRequest := &leapmuxv1.HitTestComputerElementRequest{TabId: "tab", DisplayId: "main", ExpectedSessionGeneration: state.GetSessionGeneration(), Region: region}
	selected, err := m.HitTest(t.Context(), pickRequest)
	require.NoError(t, err)
	require.True(t, selected.GetPick().GetRegionPick())
	assert.Empty(t, selected.GetPick().GetRefId())
	assert.Contains(t, selected.GetPick().GetBlock(), "Accessibility")
	assert.NotContains(t, selected.GetPick().GetBlock(), "Run Tests")
	region.Png = []byte("bad image")
	_, err = m.HitTest(t.Context(), pickRequest)
	require.Error(t, err)
	query := inspectQuery("tab", "ocr")
	query.GetOcr().Text = "run tests"
	recognized, err := m.Inspect(t.Context(), query, "")
	require.NoError(t, err)
	assert.False(t, recognized.GetOcr().GetTruncated())
	lines := recognized.GetOcr().GetBlocks()
	require.Len(t, lines, 1)
	assert.Equal(t, "Run Tests", lines[0].GetText())

	watch := openTestWatch(t, m, "tab", "viewer", &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 720, MaxFps: 30, SeparateCursor: true})
	other := state.GetDisplays()[1].GetDisplayId()
	require.Nil(t, watch.ApplyFeedback(t.Context(), other, nil, nil))
	assert.Equal(t, other, m.SessionState("tab").GetActiveDisplayId(), "the companion confirms the display")
	require.Nil(t, watch.ApplyFeedback(t.Context(), "no-such-display", nil, nil))
	assert.Equal(t, other, m.SessionState("tab").GetActiveDisplayId())
	assert.Equal(t, statusActive, m.SessionState("tab").GetStatus())

	recording, err := startTestRecording(m, "tab", true, "")
	require.NoError(t, err, "the companion confirms that it records")
	assert.Equal(t, recording, m.SessionState("tab").GetActiveRecordingId())

	generation := grantControl(t, m, "tab", controllerAgent, "").GetSessionGeneration()
	_, err = act(t, m, actorAgent, "agent", generation, testPress("Enter"))
	require.NoError(t, err)
	elsewhere := testPress("Enter")
	elsewhere.ExpectApp = "no such application"
	_, err = act(t, m, actorAgent, "agent", generation, elsewhere)
	requireReason(t, err, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_EXPECTATION_MISMATCH)

	frame, err := m.BrowserFrameTranscoder().EncodeLive(t.Context(), "browser", []byte{0xFF, 0xD8, 0xFF, 0xD9}, leapmuxv1.MediaCodec_MEDIA_CODEC_H264, true)
	require.NoError(t, err)
	assert.NotEmpty(t, frame.Data)

	// Somebody presses the stop shortcut during the handback. The companion sends the event of
	// the new session before the reply of its start.
	awaitAuthority := func(available bool) {
		t.Helper()
		require.Eventually(t, func() bool {
			m.mu.Lock()
			defer m.mu.Unlock()
			return m.sessions["tab"].authorityAvailable == available
		}, testWait, time.Millisecond)
	}
	sendCommand("stop_shortcut")
	awaitAuthority(false)
	sendCommand("stop_next_start")
	sendCommand("recover")
	awaitAuthority(true)
	_, err = handBack(t, m, "tab", controllerLocal, "")
	require.Error(t, err)
	assert.Equal(t, statusAwaitingHandback, m.SessionState("tab").GetStatus())
	awaitAuthority(false)
	sendCommand("recover")
	awaitAuthority(true)
	resumed, err := handBack(t, m, "tab", controllerLocal, "")
	require.NoError(t, err)
	assert.Equal(t, statusActive, resumed.GetStatus())

	require.NoError(t, m.CloseSession(t.Context(), "tab", Actor{}), "the companion confirms the stop")
}

func TestRealFakeCompanionContinuesAfterAnInterruption(t *testing.T) {
	t.Parallel()
	m, sendCommand := connectFakeCompanionBinary(t)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	openTestWatch(t, m, "tab", "viewer", &leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 720, MaxFps: 30})
	grantControl(t, m, "tab", controllerAgent, "")
	recordingID, err := startTestRecording(m, "tab", false, "agent")
	require.NoError(t, err)
	press := testPress("Enter")
	_, err = act(t, m, actorAgent, "agent", generation, press)
	require.NoError(t, err)

	sendCommand("interrupt")
	require.Eventually(t, func() bool { return m.SessionState("tab").GetInterruption() != "" }, testWait, time.Millisecond)
	assert.Contains(t, m.SessionState("tab").GetInterruption(), "LeapMux has no picture of it")
	waitForRecordingWrites(t, m, "tab")
	frames := int(m.recorder.List(mediarecord.ComputerKind, "tab")[0].FrameCount)
	_, err = act(t, m, actorAgent, "agent", generation, press)
	requireReason(t, err, reasonInterrupted)
	_, err = m.Inspect(t.Context(), inspectQuery("tab", "screenshot"), "agent")
	requireReason(t, err, reasonInterrupted)
	during := m.SessionState("tab")
	assert.Equal(t, statusActive, during.GetStatus())
	assert.Equal(t, controllerAgent, during.GetController())
	assert.Equal(t, recordingID, during.GetActiveRecordingId())

	sendCommand("end_interruption")
	require.Eventually(t, func() bool { return m.SessionState("tab").GetInterruption() == "" }, testWait, time.Millisecond)
	_, err = act(t, m, actorAgent, "agent", generation, press)
	require.NoError(t, err, "the same agent continues in the same session")
	require.NoError(t, setRecording(t, m, actorAgent, "agent", generation, false))
	assert.Equal(t, generation, m.SessionState("tab").GetSessionGeneration())
	recordings := m.recorder.List(mediarecord.ComputerKind, "tab")
	require.Len(t, recordings, 1)
	assert.Equal(t, recordingID, recordings[0].GetRecordingId())
	assert.NotZero(t, recordings[0].EndUnixMs)
	assert.Greater(t, int(recordings[0].FrameCount), frames, "the recording continues after the interruption")
}

// The pictures of a page have two sizes, and the file holds one.
func TestRealFakeCompanionKeepsTheSizeOfABrowserRecording(t *testing.T) {
	t.Parallel()
	m, _ := connectFakeCompanionBinary(t)
	rec, err := m.recorder.Start(mediarecord.StartOptions{
		Kind: mediarecord.BrowserKind, TabID: "browser", ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4,
	})
	require.NoError(t, err)
	encoder, err := m.BrowserFrameTranscoder().StartRecordingEncoder()
	require.NoError(t, err)
	var first [2]int
	for i, size := range []image.Point{{X: 64, Y: 48}, {X: 48, Y: 64}, {X: 128, Y: 80}} {
		var picture bytes.Buffer
		require.NoError(t, jpeg.Encode(&picture, image.NewRGBA(image.Rectangle{Max: size}), nil))
		sample, _, err := encoder.Encode(picture.Bytes(), int64(i)*100, true)
		require.NoError(t, err, "picture %d", i)
		encoded := [2]int{sample.EncodedWidth, sample.EncodedHeight}
		if i == 0 {
			first = encoded
		}
		assert.Equal(t, first, encoded, "picture %d", i)
		assert.NotZero(t, encoded[0])
		assert.True(t, m.recorder.AppendFMP4Sample(rec, sample), "picture %d", i)
	}
	require.NoError(t, encoder.Close())
	assert.True(t, m.recorder.IsRunning(rec))
	m.recorder.Stop(rec, "")
}
