package opencodetest

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FakeDaemon answers the two routes the question bridge reads, and lets a
// test push events onto the stream the way the daemon does. HandleFunc adds a
// route that one test reads beside them.
type FakeDaemon struct {
	Server *httptest.Server
	mux    *http.ServeMux

	Mu       sync.Mutex
	events   chan string
	pending  []string
	replies  []FakeAnswer
	FailNext int
}

type FakeAnswer struct {
	QuestionID string
	Action     string
	Body       string
}

// NewFakeDaemon starts a daemon that serves eventRoute and questionRoot,
// the two routes of the family's question bridge.
func NewFakeDaemon(t *testing.T, eventRoute, questionRoot string) *FakeDaemon {
	t.Helper()
	daemon := &FakeDaemon{events: make(chan string, 8)}
	mux := http.NewServeMux()
	mux.HandleFunc(eventRoute, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		require.True(t, ok, "the test server streams")
		flusher.Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case event := <-daemon.events:
				_, _ = fmt.Fprint(w, event)
				flusher.Flush()
			}
		}
	})
	mux.HandleFunc(questionRoot, func(w http.ResponseWriter, _ *http.Request) {
		daemon.Mu.Lock()
		pending := "[" + strings.Join(daemon.pending, ",") + "]"
		daemon.Mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, pending)
	})
	mux.HandleFunc(questionRoot+"/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, questionRoot), "/"), "/")
		require.Len(t, parts, 2, "the route is /question/{id}/{action}")
		body, _ := io.ReadAll(r.Body)
		daemon.Mu.Lock()
		fail := daemon.FailNext > 0
		if fail {
			daemon.FailNext--
		} else {
			daemon.replies = append(daemon.replies, FakeAnswer{QuestionID: parts[0], Action: parts[1], Body: string(body)})
		}
		daemon.Mu.Unlock()
		if fail {
			http.Error(w, "the question is gone", http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprint(w, `true`)
	})
	daemon.mux = mux
	daemon.Server = httptest.NewServer(mux)
	t.Cleanup(daemon.Server.Close)
	return daemon
}

// HandleFunc serves one more route of the daemon, such as a route that one
// member of the family serves alone.
func (d *FakeDaemon) HandleFunc(pattern string, handler http.HandlerFunc) {
	d.mux.HandleFunc(pattern, handler)
}

func (d *FakeDaemon) Send(event string) { d.events <- event }

func (d *FakeDaemon) Answers() []FakeAnswer {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	return append([]FakeAnswer(nil), d.replies...)
}

func (d *FakeDaemon) SetPending(questions ...string) {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	d.pending = questions
}

const FakeQuestionSessionID = "ses_9"
const FakeQuestion = `{"id":"que_1","sessionID":"` + FakeQuestionSessionID + `","questions":[{"question":"Which one?","header":"Task","options":[{"label":"Inspect","description":"Look only"}]}]}`

func AskedEvent(properties string) string {
	return "data: {\"id\":\"evt_1\",\"type\":\"" + contracts.OpenCodeEventQuestionAsked + "\",\"properties\":" + properties + "}\n\n"
}

// AssertRcMarkerNeverReachesTheDaemon states what a family daemon's `*_CLIENT`
// marker is, and what it is NOT.
//
// It is the rc-file signal, and it is the daemon's own client-identity config key at
// the same time -- so the wrapper UNSETS it in the inner command, right before the
// exec. The login shell sources the user's rc files with the marker set, which is the
// whole point of it, and the daemon then starts without it and falls back to its own
// default.
//
// So the marker is not "overridden" by `<cli> acp` assigning its own client name: it
// never reaches that process at all. It neither opens nor closes the question gate,
// which is why the pinned flag beside it is a separate mechanism and not a
// replacement for it.
func AssertRcMarkerNeverReachesTheDaemon(t *testing.T, binary, marker, flag string, baseArgs []string) {
	t.Helper()
	shell := testutil.TestShell()
	script := fmt.Sprintf("#!/bin/sh\nif [ \"${%s+x}\" ]; then exit 13; fi\nprintf '%%s\\n' \"$%s\"\n", marker, flag)
	if runtime.GOOS == "windows" {
		var err error
		shell, err = exec.LookPath("powershell.exe")
		require.NoError(t, err)
		binary += ".cmd"
		script = fmt.Sprintf("@echo off\r\nif defined %s exit /b 13\r\necho %%%s%%\r\n", marker, flag)
	}
	program := filepath.Join(t.TempDir(), binary)
	testutil.WriteExecutable(t, program, script)
	prepared, err := launch.Wrap(testutil.WallClockContext(t), shellwrap.WrapSpec{
		Shell:        shell,
		Launch:       shellwrap.Spec{Program: program},
		StripEnvKeys: []string{marker},
		BaseArgs:     baseArgs,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, prepared.Close()) })
	cmd := prepared.Cmd
	cmd.Env = append(cmd.Environ(), marker+"=present", flag+"=enabled")
	output, err := cmd.Output()
	require.NoError(t, err, "the marker must be removed before the daemon starts")
	payload, ready := providerkit.AfterPreamble(output, prepared.Delimiter)
	require.True(t, ready)
	assert.Equal(t, "enabled\n", strings.ReplaceAll(string(payload), "\r\n", "\n"))
}

// AssertAnswersAQuestionThroughTheBridge pins that agent answers a question
// through the bridge, not through the stdio stream. begin starts the agent's
// bridge under ctx against the daemon at baseURL, with sink as its services.
//
// OpenCode and Kilo embed the family base, which embeds the ACP base, and BOTH
// define SendRawInput. The shallower one wins, so the family base's interception
// is what a caller reaches. An embedding that put the ACP base first would
// reverse that in silence: the answer would be written to stdin as a response to
// a request the daemon never made, and the question would block for the whole
// turn.
func AssertAnswersAQuestionThroughTheBridge(t *testing.T, ag agent.Agent, eventRoute, questionRoot string,
	begin func(ctx context.Context, sink agent.ControlServices, baseURL string),
) {
	t.Helper()
	daemon := NewFakeDaemon(t, eventRoute, questionRoot)
	sink := &agenttest.ControlSink{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	begin(ctx, agent.NewProviderServices(sink), daemon.Server.URL)
	daemon.Send(AskedEvent(FakeQuestion))
	var published []agenttest.ControlRequestRecord
	require.Eventually(t, func() bool {
		published = sink.PublishedControls()
		return len(published) == 1
	}, 3*time.Second, 5*time.Millisecond, "the question reaches the reader")

	// Through the interface, which is how the worker service calls it. The stdin
	// writer is nil, so a frame that fell through to the stream fails rather than
	// passing unnoticed.
	require.NoError(t, ag.SendRawInput(agent.RawInput{
		Data:              []byte(`{"jsonrpc":"2.0","id":"opencode-question:que_1","result":{"answers":[["Inspect"]]}}`),
		ControlInstanceID: published[0].InstanceID,
	}))
	answers := daemon.Answers()
	require.Len(t, answers, 1)
	assert.Equal(t, "reply", answers[0].Action)
	assert.JSONEq(t, `{"answers":[["Inspect"]]}`, answers[0].Body)
}
