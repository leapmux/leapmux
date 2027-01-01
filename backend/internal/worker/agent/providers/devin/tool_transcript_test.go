package devin

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/tooltranscript"
)

// devinStoreFixture is one agent whose store the test writes.
type devinStoreFixture struct {
	t          *testing.T
	db         *sql.DB
	exits      *terminalExits
	sink       *agenttest.Sink
	transcript *tooltranscript.Transcript
	nodes      int
}

func newDevinStoreFixture(t *testing.T) *devinStoreFixture {
	t.Helper()
	sink := &agenttest.Sink{}
	f := newDevinStoreFixtureOn(t, sink)
	f.sink = sink
	return f
}

// newDevinStoreFixtureOn wraps another sink. The fixture then has no sink of its own.
func newDevinStoreFixtureOn(t *testing.T, sink agent.ServiceFacets) *devinStoreFixture {
	t.Helper()
	home := t.TempDir()
	f := &devinStoreFixture{t: t, db: newDevinStore(t, home), exits: &terminalExits{}}
	store := storeReader{
		path: func() string {
			return devinStorePath(agent.StoredSessionQuery{HomeDir: home, Getenv: agenttest.FixtureEnv(nil)})
		},
		sessionID: func() string { return devinTestSession }, exits: f.exits,
	}
	f.transcript = newDevinToolTranscript(t.Context(), agent.NewProviderServices(sink), store)
	f.transcript.UpdateSessionID(devinTestSession)
	t.Cleanup(f.transcript.WaitForSupplementsForTest)
	return f
}

// storeMessage writes one message that the model reads.
func (f *devinStoreFixture) storeMessage(sessionID string, message any) {
	f.t.Helper()
	raw, isText := message.(string)
	if !isText {
		raw = string(agenttest.MustJSON(f.t, message))
	}
	f.nodes++
	_, err := f.db.Exec(`INSERT INTO message_nodes (session_id, node_id, chat_message, created_at) VALUES (?, ?, ?, 0)`, sessionID, f.nodes, raw)
	require.NoError(f.t, err)
}

func storedTool(callID, content string, images ...map[string]any) map[string]any {
	message := map[string]any{"role": "tool", "tool_call_id": callID, "content": content}
	if len(images) > 0 {
		message["images"] = images
	}
	return message
}

// closingUpdate builds the final update of one call.
func closingUpdate(t *testing.T, callID, tool, status, text string) []byte {
	t.Helper()
	update := toolUpdate(callID, status, map[string]any{contracts.DevinMetaInferenceToolName: tool})
	update["content"] = []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": text}}}
	return agenttest.MustJSON(t, update)
}

func (f *devinStoreFixture) persist(callID string, original []byte) {
	f.t.Helper()
	require.NoError(f.t, f.transcript.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: original}, agent.SpanInfo{SpanID: callID, Closing: true}))
}

// endTurn waits for the store, as the end of a turn does, and returns the supplement of the first row.
func (f *devinStoreFixture) endTurn() map[string]json.RawMessage {
	f.t.Helper()
	require.NoError(f.t, f.transcript.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"stopReason":"end_turn"}`), Completion: agent.MessageCompletionComplete}, agent.SpanInfo{}))
	f.transcript.WaitForSupplementsForTest()
	raw := f.sink.Messages()[0].SupplementalContent
	if len(raw) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	require.NoError(f.t, json.Unmarshal(raw, &fields))
	return fields
}

// The update of a read states "3 lines". The store holds the lines, and Devin writes them after the update.
func TestDevinToolTranscriptAddsTheStoredResult(t *testing.T) {
	t.Parallel()
	f := newDevinStoreFixture(t)
	original := closingUpdate(t, "call_1", "read", "completed", "64x64")
	f.persist("call_1", original)
	body := "<file-view path=\"/a.txt\" start_line=\"1\" end_line=\"1\" total_lines=\"1\">\n  1|alpha\n</file-view>"
	f.storeMessage(devinTestSession, storedTool("call_1", body, map[string]any{"base64_data": "aGk=", "mime_type": "image/png", "width": 64, "height": 64}))

	fields := f.endTurn()

	var result devinStoredResult
	require.NoError(t, json.Unmarshal(fields["rawOutput"], &result))
	assert.Equal(t, devinStoredResult{Content: body, Images: []devinStoredImage{{Data: "aGk=", MimeType: "image/png"}}}, result)
	assert.JSONEq(t, `"call_1"`, string(fields["toolCallId"]), "the supplement states the call that it belongs to")
	assert.Equal(t, string(original), string(f.sink.Messages()[0].Content), "the native line stays as it is")
}

// memorySink keeps its rows in memory, as the sink of a side chat does. It owns each message itself, and its authority
// never ends.
type memorySink struct {
	agent.NopServiceFacets
	rows []*agent.StoredMessage
	// atEnd is the supplement of the first row when the turn end arrived.
	atEnd string
}

func (s *memorySink) CaptureMessage(content agent.MessageContent, _ agent.SpanInfo) agent.MessageContent {
	content = content.Clone()
	content.AgentSessionID, content.Publication = devinTestSession, memoryPublication{}
	return content
}

func (s *memorySink) PersistMessage(_ leapmuxv1.MessageSource, content agent.MessageContent, _ agent.SpanInfo) error {
	s.rows = append(s.rows, &agent.StoredMessage{Content: content, Seq: int64(len(s.rows) + 1)})
	content.WriteReceipt.RecordStoredMessage(int64(len(s.rows)))
	content.WriteReceipt.RecordStoredWrite(true)
	return nil
}

func (s *memorySink) ReadToolResultBySeq(seq int64) (*agent.StoredMessage, error) {
	return s.rows[seq-1], nil
}

func (s *memorySink) EnrichMessage(change agent.MessageEnrichment) (bool, error) {
	row := s.rows[change.Seq-1]
	row.Content.Supplemental = change.SupplementalContent
	row.Revision++
	change.WriteReceipt.RecordStoredEnrichment(change.PreviousRevision, row.Revision, change.SupplementalContent)
	return true, nil
}

func (s *memorySink) PersistTurnEnd(content agent.MessageContent, _ agent.SpanInfo) error {
	s.atEnd = string(s.rows[0].Content.Supplemental)
	content.WriteReceipt.RecordStoredWrite(true)
	return nil
}

type memoryPublication struct{}

func (p memoryPublication) Owner() agent.TranscriptOwner         { return p }
func (memoryPublication) ReportProgress(agent.ProgressUpdate)    {}
func (memoryPublication) IsCurrent() bool                        { return true }
func (memoryPublication) IsSessionCurrent() bool                 { return true }
func (memoryPublication) PublishSessionInfo(map[string]any) bool { return false }

// A side chat stores the answer at the end of its turn, so the steps must be complete before it.
func TestDevinToolTranscriptCompletesARowInMemoryBeforeTheTurnEnd(t *testing.T) {
	t.Parallel()
	sink := &memorySink{}
	f := newDevinStoreFixtureOn(t, sink)
	f.persist("call_1", closingUpdate(t, "call_1", "read", "completed", "1 line"))
	f.storeMessage(devinTestSession, storedTool("call_1", "alpha"))
	require.NoError(t, f.transcript.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"stopReason":"end_turn"}`), Completion: agent.MessageCompletionComplete}, agent.SpanInfo{}))
	assert.Contains(t, sink.atEnd, "alpha")
}

func TestDevinToolTranscriptReadsTheStoreBehindTheRow(t *testing.T) {
	t.Parallel()
	// An interim pass has a short time budget. The clock of synctest stands still
	// while the pass reads, so a slow machine cannot use up the budget.
	synctest.Test(t, func(t *testing.T) {
		f := newDevinStoreFixture(t)
		f.storeMessage(devinTestSession, storedTool("call_1", "alpha"))
		f.persist("call_1", closingUpdate(t, "call_1", "read", "completed", "1 line"))
		f.transcript.WaitForSupplementsForTest()
		assert.Contains(t, string(f.sink.Messages()[0].SupplementalContent), "alpha")
	})
}

// No event follows a call while the model thinks, so the row must not wait for one.
func TestDevinToolTranscriptAddsALateResultWithoutAnotherEvent(t *testing.T) {
	t.Parallel()
	f := newDevinStoreFixture(t)
	source := f.transcript.SourceForTest()
	original := closingUpdate(t, "call_1", "read", "completed", "1 line")
	pending := map[string]agent.MessageContent{"call_1": {Original: original}}
	synctest.Test(t, func(t *testing.T) {
		read := startPendingRead(t, source, pending, t.Context())
		f.storeMessage(devinTestSession, storedTool("call_1", "alpha"))
		assert.Contains(t, string(read()["call_1"]), "alpha")
	})
}

// The store read must finish before cancellation or insertion of a late row.
// Inside synctest the poll timer cannot fire while this goroutine runs.
func startPendingRead(t *testing.T, source tooltranscript.Source, pending map[string]agent.MessageContent, ctx context.Context) func() map[string][]byte {
	t.Helper()
	var supplements map[string][]byte
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		supplements, err = source.ReadSupplements(ctx, source.Locate(""), pending, false)
	}()
	synctest.Wait()
	select {
	case <-done:
		t.Fatalf("interim read returned before all results arrived: %v", err)
	default:
	}
	return func() map[string][]byte {
		t.Helper()
		<-done
		require.NoError(t, err)
		return supplements
	}
}

func TestDevinToolTranscriptStopsWaitingForAMissingResult(t *testing.T) {
	t.Parallel()
	f := newDevinStoreFixture(t)
	source := f.transcript.SourceForTest()
	f.storeMessage(devinTestSession, storedTool("call_1", "alpha"))
	pending := map[string]agent.MessageContent{
		"call_1": {Original: closingUpdate(t, "call_1", "read", "completed", "1 line")},
		"call_2": {Original: closingUpdate(t, "call_2", "read", "completed", "1 line")},
	}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		read := startPendingRead(t, source, pending, ctx)
		cancel()
		supplements := read()
		assert.Contains(t, string(supplements["call_1"]), "alpha")
		assert.NotContains(t, supplements, "call_2")
	})

	supplements, err := source.ReadSupplements(t.Context(), source.Locate(""), pending, true)
	require.NoError(t, err)
	assert.Len(t, supplements, 1, "a final pass reads the store once")
}

// Devin leaves lines out of a long output. The text that the model reads states the file that holds all of it.
func TestDevinToolTranscriptAddsThePathOfACompleteOutput(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "devin-overflows-501", "shell-ad6d43-1", "content.txt")
	content := "Output from command in shell ad6d43. The full terminal output is being written live to " + path + "; read or grep it for more.\n1\n[... 26450 lines omitted ...]\n9"
	for name, tc := range map[string]struct {
		shown string
		want  bool
	}{
		"lines left out":   {"1\n[... 26450 lines omitted ...]\n9", true},
		"the whole output": {"1\n2\n3", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newDevinStoreFixture(t)
			f.storeMessage(devinTestSession, storedTool("call_1", content))
			f.persist("call_1", closingUpdate(t, "call_1", "exec", "completed", tc.shown))
			raw, found := f.endTurn()[contracts.DevinSupplementOutputFilePath]
			require.Equal(t, tc.want, found)
			if tc.want {
				assert.JSONEq(t, string(agenttest.MustJSON(t, devinOutputFilePath{SessionID: devinTestSession, ToolCallID: "call_1", Path: path})), string(raw))
			}
		})
	}
}

// An update before the closing one states the exit of a command, so the row must not wait for the store.
func TestDevinToolTranscriptStatesTheExitWithTheRow(t *testing.T) {
	t.Parallel()
	f := newDevinStoreFixture(t)
	f.exits.record("call_1", json.RawMessage(`{"terminal_id":"f9","exit_code":3,"signal":null}`))
	f.persist("call_1", closingUpdate(t, "call_1", "exec", "completed", "out"))
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(f.sink.Messages()[0].SupplementalContent, &fields))
	assert.JSONEq(t, `{"exit_code":3,"signal":null}`, string(fields[contracts.DevinSupplementTerminalExit]))
}

func TestDevinToolTranscriptLeavesOtherRowsAlone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ tool, status string }{
		"a tool whose update is complete": {"write", "completed"},
		"a failed read":                   {"read", "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newDevinStoreFixture(t)
			f.storeMessage(devinTestSession, storedTool("call_1", "stored"))
			f.persist("call_1", closingUpdate(t, "call_1", tc.tool, tc.status, "x"))
			assert.Nil(t, f.endTurn())
		})
	}
}

func TestDevinToolTranscriptReadsTheSessionOfTheMainAgentForASubagent(t *testing.T) {
	t.Parallel()
	source := &devinToolSource{store: storeReader{path: func() string { return "/store/sessions.db" }, sessionID: func() string { return devinTestSession }, exits: &terminalExits{}}}
	want := tooltranscript.Location{SessionKey: devinTestSession, Path: "/store/sessions.db", Ready: true}
	assert.Equal(t, want, source.Locate("11"))
	assert.Equal(t, want, source.NewChild("11", nil).Locate("11"))
	source.store.path = func() string { return "" }
	assert.False(t, source.Locate("11").Ready)
}

func TestStoreReaderSelectsTheNewestResultOfEachCall(t *testing.T) {
	t.Parallel()
	f := newDevinStoreFixture(t)
	source := f.transcript.SourceForTest().(*devinToolSource)
	f.storeMessage(devinTestSession, storedTool("call_1", "older"))
	f.storeMessage(devinTestSession, `not JSON`)
	f.storeMessage(devinTestSession, map[string]any{"role": "assistant", "tool_call_id": "call_2", "content": "no result"})
	f.storeMessage(devinTestSession, storedTool("call_1", "newer"))
	f.storeMessage(devinTestSession, map[string]any{"role": "tool", "content": "a result without a call"})
	f.storeMessage("session-other", storedTool("call_3", "foreign"))
	f.storeMessage(devinTestSession, map[string]any{"role": "tool", "tool_call_id": "call_4", "images": "broken"})

	results, err := source.store.readResults(context.Background(), devinTestSession, map[string]bool{"call_1": true, "call_2": true, "call_3": true, "call_4": true}, false)

	require.NoError(t, err)
	require.Len(t, results, 2, "the session holds no result of the other two calls")
	assert.Equal(t, "newer", results["call_1"].Content)
	assert.Empty(t, results["call_4"].Images, "unreadable images leave the text")
	for _, none := range []map[string]bool{nil, {}} {
		results, err = source.store.readResults(context.Background(), devinTestSession, none, false)
		require.NoError(t, err)
		assert.Empty(t, results)
	}
}

// One read examines only the newest messages, because the messages of a long session hold megabytes.
func TestStoreReaderLimitsTheMessagesOfOneRead(t *testing.T) {
	t.Parallel()
	f := newDevinStoreFixture(t)
	source := f.transcript.SourceForTest().(*devinToolSource)
	f.storeMessage(devinTestSession, storedTool("call_1", "old"))
	for range devinStoreRecentMessages - 1 {
		f.storeMessage(devinTestSession, map[string]any{"role": "assistant", "content": "x"})
	}
	results, err := source.store.readResults(context.Background(), devinTestSession, map[string]bool{"call_1": true}, false)
	require.NoError(t, err)
	assert.Len(t, results, 1)
	f.storeMessage(devinTestSession, map[string]any{"role": "assistant", "content": "x"})
	results, err = source.store.readResults(context.Background(), devinTestSession, map[string]bool{"call_1": true}, false)
	require.NoError(t, err)
	assert.Empty(t, results)
}

func TestFinalDevinReadFindsAResultOutsideThePollingWindow(t *testing.T) {
	t.Parallel()
	f := newDevinStoreFixture(t)
	f.storeMessage(devinTestSession, storedTool("old", "the missing lines"))
	for range devinStoreRecentMessages {
		f.storeMessage(devinTestSession, storedTool("unrelated", "another answer"))
	}
	f.persist("old", closingUpdate(t, "old", "read", "completed", "1 line"))
	fields := f.endTurn()
	assert.JSONEq(t, `{"content":"the missing lines"}`, string(fields["rawOutput"]))
}

func TestStoreReaderWithoutAStoreFindsNothing(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"", filepath.Join(t.TempDir(), "sessions.db")} {
		results, err := storeReader{path: func() string { return path }}.readResults(context.Background(), devinTestSession, map[string]bool{"call_1": true}, false)
		require.NoError(t, err)
		assert.Empty(t, results)
	}
}

func TestStoreReaderReportsAnotherSchema(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sessions.db")
	agenttest.NewFixtureDB(t, path, `CREATE TABLE other (id TEXT)`)
	_, err := storeReader{path: func() string { return path }}.readResults(context.Background(), devinTestSession, map[string]bool{"call_1": true}, false)
	assert.ErrorContains(t, err, "query the stored results of Devin")
}

func TestDevinOutputFile(t *testing.T) {
	t.Parallel()
	absolute := filepath.Join(t.TempDir(), "content.txt")
	prefix := "Output from command in shell a1B2. The full terminal output is being written live to "
	suffix := "; read or grep it for more."
	assert.Equal(t, absolute, devinOutputFile(prefix+absolute+suffix+"\nline"))
	for _, content := range []string{
		"", "line", absolute, prefix + "relative.txt" + suffix, prefix + filepath.Dir(absolute) + "/../x/content.txt" + suffix,
		"first line\n" + prefix + absolute + suffix, prefix + absolute, prefix + absolute + "\x00" + suffix,
	} {
		assert.Empty(t, devinOutputFile(content), content)
	}
}

func TestEncodeResultLeavesOutWhatARowCannotHold(t *testing.T) {
	original := closingUpdate(t, "call_1", "read", "completed", "1 line")
	call, final := readDevinClosingCall(original)
	require.True(t, final)
	encoded, err := encodeResult(call, original, devinTestSession, devinStoredResult{})
	require.NoError(t, err)
	assert.Nil(t, encoded, "an empty result adds nothing")
	encoded, err = encodeResult(call, original, devinTestSession, devinStoredResult{Content: strings.Repeat("a", int(agent.LiveMaxMessageSize()))})
	require.NoError(t, err)
	assert.Nil(t, encoded, "a result above the size of one message stays out")
	_, err = encodeResult(call, []byte(`not JSON`), devinTestSession, devinStoredResult{Content: "x"})
	assert.Error(t, err)
}

func TestReadDevinClosingCall(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]bool{
		`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"completed"}`:   true,
		`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"failed"}`:      true,
		`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"in_progress"}`: false,
		`{"sessionUpdate":"tool_call_update","status":"completed"}`:                    false,
		`{"sessionUpdate":"tool_call","toolCallId":"a","status":"completed"}`:          false,
		`not JSON`: false,
	} {
		_, final := readDevinClosingCall([]byte(raw))
		assert.Equal(t, want, final, raw)
	}
}
