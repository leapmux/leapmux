package cmd

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// watchedTerminalWorker is a fake Worker for `terminal wait` over the local IPC
// socket. It answers each read of the terminal from records, acknowledges
// each watch and keeps its stream open, so a test can push the events of
// the terminal. mu guards every field.
type watchedTerminalWorker struct {
	mu sync.Mutex
	// records answers the reads of the terminal in order. The last one
	// answers every read after it.
	records []*leapmuxv1.TerminalInfo
	reads   int
	// inputOffset is the screen offset that SendInput returns. When it is nil,
	// SendInput returns the offset of the last read, as a Worker does whose
	// terminal printed nothing in between.
	inputOffset *int64
	// watches holds the request of each watch, in order.
	watches []*leapmuxv1.WatchEventsRequest
	// streams holds the frames that each open watch still has to send.
	streams []chan *leapmuxv1.WatchEventsResponse
	// privateStreams holds the frames each open private watch still has to send.
	privateStreams []chan *leapmuxv1.WorkerPrivateEvent
	// privateErrCode fails WatchWorkerPrivateEvents upfront when non-OK.
	privateErrCode codes.Code
	privateErrMsg  string
	// privateOmitTerminalInBootstrap skips the bootstrap TerminalStateLevel so
	// tests can verify absent-at-BootstrapComplete handling.
	privateOmitTerminalInBootstrap bool
	methods                        []string
	// watched receives the request of each watch that the Worker
	// acknowledged.
	watched chan *leapmuxv1.WatchEventsRequest
	// privateWatched receives each private watch request after bootstrap is sent.
	privateWatched chan *leapmuxv1.WatchWorkerPrivateEventsRequest
}

func newWatchedTerminalWorker(records ...*leapmuxv1.TerminalInfo) *watchedTerminalWorker {
	return &watchedTerminalWorker{
		records:        records,
		watched:        make(chan *leapmuxv1.WatchEventsRequest, 8),
		privateWatched: make(chan *leapmuxv1.WatchWorkerPrivateEventsRequest, 8),
	}
}

func (w *watchedTerminalWorker) DispatchWith(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	w.mu.Lock()
	w.methods = append(w.methods, req.GetMethod())
	w.mu.Unlock()
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure:
		w.mu.Lock()
		record := w.records[min(w.reads, len(w.records)-1)]
		w.reads++
		w.mu.Unlock()
		writeProtoResponse(rw, &leapmuxv1.ListTerminalsResponse{Terminals: []*leapmuxv1.TerminalInfo{record}})
	case leapmuxv1connect.WorkerTerminalServiceSendInputProcedure:
		w.mu.Lock()
		offset := w.records[min(max(w.reads-1, 0), len(w.records)-1)].GetScreenEndOffset()
		if w.inputOffset != nil {
			offset = *w.inputOffset
		}
		w.mu.Unlock()
		writeProtoResponse(rw, &leapmuxv1.SendInputResponse{ScreenOffset: offset})
	case leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure:
		var in leapmuxv1.WatchEventsRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		frames := make(chan *leapmuxv1.WatchEventsResponse, 16)
		w.mu.Lock()
		w.watches = append(w.watches, &in)
		w.streams = append(w.streams, frames)
		w.mu.Unlock()
		sendWatchFrame(rw, &leapmuxv1.WatchEventsResponse{Event: &leapmuxv1.WatchEventsResponse_UpdateAck{
			UpdateAck: &leapmuxv1.WatchUpdateAck{UpdateId: in.GetUpdateId()},
		}})
		for _, entry := range in.GetTerminals() {
			if entry.GetScreenGeometry() {
				sendWatchFrame(rw, terminalFrame(entry.GetTerminalId(), replayDataEvent("", entry.GetAfterOffset(), false)))
			}
		}
		w.watched <- &in
		for {
			select {
			case frame := <-frames:
				sendWatchFrame(rw, frame)
			case <-ctx.Done():
				return
			}
		}
	case leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure:
		var in leapmuxv1.WatchWorkerPrivateEventsRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		frames := make(chan *leapmuxv1.WorkerPrivateEvent, 16)
		w.mu.Lock()
		errCode, errMsg := w.privateErrCode, w.privateErrMsg
		omitBootstrap := w.privateOmitTerminalInBootstrap
		var record *leapmuxv1.TerminalInfo
		if len(w.records) > 0 {
			record = w.records[min(w.reads, len(w.records)-1)]
			w.reads++
		}
		w.privateStreams = append(w.privateStreams, frames)
		w.mu.Unlock()
		if errCode != codes.OK {
			_ = rw.SendError(int32(errCode), errMsg)
			return
		}
		if record != nil && !omitBootstrap {
			level := &leapmuxv1.TerminalStateLevel{
				TerminalId:   record.GetTerminalId(),
				Status:       record.GetStatus(),
				StartupError: record.GetStartupError(),
				ExitCode:     exitCodeOf(record),
			}
			sendTerminalWaitPrivateFrame(rw, terminalStatePrivateEvent(level))
		}
		sendTerminalWaitPrivateFrame(rw, bootstrapCompletePrivateEvent("boot-1"))
		w.privateWatched <- &in
		for {
			select {
			case frame := <-frames:
				sendTerminalWaitPrivateFrame(rw, frame)
			case <-ctx.Done():
				return
			}
		}
	default:
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}

func sendTerminalWaitPrivateFrame(rw channel.ResponseWriter, evt *leapmuxv1.WorkerPrivateEvent) {
	payload, err := proto.Marshal(evt)
	if err != nil {
		panic(err)
	}
	_ = rw.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{Payload: payload})
}

// pushPrivate sends evt on every open WatchWorkerPrivateEvents stream.
func (w *watchedTerminalWorker) pushPrivate(evt *leapmuxv1.WorkerPrivateEvent) {
	w.mu.Lock()
	streams := slices.Clone(w.privateStreams)
	w.mu.Unlock()
	for _, frames := range streams {
		frames <- evt
	}
}

// push sends te, an event of the terminal id, on every open watch.
func (w *watchedTerminalWorker) push(id string, te *leapmuxv1.TerminalEvent) {
	w.mu.Lock()
	streams := slices.Clone(w.streams)
	w.mu.Unlock()
	for _, frames := range streams {
		frames <- terminalFrame(id, te)
	}
}

func (w *watchedTerminalWorker) called() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.methods)
}

// startWatchedTerminalWorker serves w as the Worker of the terminal terminalID,
// which the hub places on it.
func startWatchedTerminalWorker(t *testing.T, w *watchedTerminalWorker, terminalID string) {
	t.Helper()
	startSpawnIPC(t, &recordingHub{
		workers: workerRows("worker-A"),
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: terminalID},
			TileId:      "root-1",
			WorkerId:    "worker-A",
			WorkspaceId: "ws-1",
		},
	}, w)
}

// terminalRecord is the record of the terminal id: a shell in status, at 80
// by 24, whose retained bytes are screen.
func terminalRecord(id string, status leapmuxv1.TerminalStatus, screen string) *leapmuxv1.TerminalInfo {
	return &leapmuxv1.TerminalInfo{
		TerminalId: id, Cols: 80, Rows: 24, Screen: []byte(screen),
		ScreenEndOffset: int64(len(screen)), Status: status,
	}
}

// onWatched waits for w to acknowledge a watch on a tracked goroutine and runs
// fn with the watch request. The returned function joins the goroutine and
// returns the acknowledged request so all test assertions run on the test
// goroutine.
func onWatched(t *testing.T, w *watchedTerminalWorker, fn func(*leapmuxv1.WatchEventsRequest)) func() *leapmuxv1.WatchEventsRequest {
	t.Helper()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	var (
		wg  sync.WaitGroup
		req *leapmuxv1.WatchEventsRequest
		err error
	)
	wg.Go(func() {
		select {
		case req = <-w.watched:
			if fn != nil {
				fn(req)
			}
		case <-ctx.Done():
			err = ctx.Err()
		}
	})
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	return func() *leapmuxv1.WatchEventsRequest {
		t.Helper()
		wg.Wait()
		require.NoError(t, err, "timed out waiting for watch request")
		require.NotNil(t, req)
		return req
	}
}

// onPrivateWatched waits for w to bootstrap a WatchWorkerPrivateEvents stream
// on a tracked goroutine and runs fn with the request.
func onPrivateWatched(t *testing.T, w *watchedTerminalWorker, fn func(*leapmuxv1.WatchWorkerPrivateEventsRequest)) func() *leapmuxv1.WatchWorkerPrivateEventsRequest {
	t.Helper()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	var (
		wg  sync.WaitGroup
		req *leapmuxv1.WatchWorkerPrivateEventsRequest
		err error
	)
	wg.Go(func() {
		select {
		case req = <-w.privateWatched:
			if fn != nil {
				fn(req)
			}
		case <-ctx.Done():
			err = ctx.Err()
		}
	})
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	return func() *leapmuxv1.WatchWorkerPrivateEventsRequest {
		t.Helper()
		wg.Wait()
		require.NoError(t, err, "timed out waiting for private watch request")
		require.NotNil(t, req)
		return req
	}
}

func TestTerminalWaitExitOverIPC_PrintsTheExitCode(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, "$ "))
	startWatchedTerminalWorker(t, w, id)
	waitWatch := onPrivateWatched(t, w, func(_ *leapmuxv1.WatchWorkerPrivateEventsRequest) {
		w.pushPrivate(terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{
			TerminalId: id,
			Status:     terminalExited,
			ExitCode:   int32Ptr(3),
		}))
	})

	o := runControlText(t, "terminal", "wait", id, "--exit")
	req := waitWatch()
	assert.Equal(t, []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS}, req.GetDomains())
	assert.Equal(t, []string{id}, req.GetTerminalIds())
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, "a wait for exit reads no terminal bytes")
	assert.Equal(t, 1, countOf(w.called(), leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure), "live TerminalStateLevel exit needs no second ListTerminals")
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, "3\n", o.Stdout, "the text form prints the exit code alone")
}

func TestTerminalWaitExitOverIPC_PrintsTheResultAsJSON(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, "$ "))
	startWatchedTerminalWorker(t, w, id)
	waitWatch := onPrivateWatched(t, w, func(_ *leapmuxv1.WatchWorkerPrivateEventsRequest) {
		w.pushPrivate(terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{
			TerminalId: id,
			Status:     terminalExited,
			ExitCode:   int32Ptr(0),
		}))
	})

	data := runControl(t, "terminal", "wait", id, "--exit").Data(t)
	waitWatch()
	assert.Equal(t, map[string]any{"id": id, "status": "exited", "reached": true, "exit_code": float64(0)}, data)
	assert.Equal(t, 1, countOf(w.called(), leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure))
}

// exitedRecord is the record of the terminal id whose shell ended with code,
// as a Worker that reports TerminalInfo.exit_code states it.
func exitedRecord(id string, code int32) *leapmuxv1.TerminalInfo {
	record := terminalRecord(id, terminalExited, "$ exit\r\n")
	record.ExitCode = &code
	return record
}

// A shell that ended before the wait began ends the wait at once, with the
// exit code that the Worker kept. The wait watches nothing.
func TestTerminalWaitExitOverIPC_PrintsTheCodeOfAShellThatAlreadyEnded(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(exitedRecord(id, 3))
	startWatchedTerminalWorker(t, w, id)

	o := runControlText(t, "terminal", "wait", id, "--exit")
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, "3\n", o.Stdout)
	assert.Empty(t, o.Stderr, "a known exit code needs no notice")
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure)
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure)

	data := runControl(t, "terminal", "wait", id, "--exit").Data(t)
	assert.Equal(t, map[string]any{"id": id, "status": "exited", "reached": true, "exit_code": float64(3)}, data)
}

// A Worker that holds no record of the exit, because it was killed while the
// shell ran, reports no exit code. The wait still ends at once and exits 0,
// prints no exit code, and says why on stderr.
func TestTerminalWaitExitOverIPC_ReportsNoExitCodeWithoutARecord(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalExited, "$ exit\r\n"))
	startWatchedTerminalWorker(t, w, id)

	o := runControlText(t, "terminal", "wait", id, "--exit")
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	assert.Empty(t, o.Stdout, "the record states no exit code")
	assert.Contains(t, o.Stderr, "holds no record of the exit code")
	assert.NotContains(t, o.Stderr, "newer", "the reason is the missing record, not a version")
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure)
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure)
}

// The shell ends after the first read and before WatchWorkerPrivateEvents
// subscribes. The bootstrap TerminalStateLevel carries the exit code directly
// without an extra ListTerminals call.
func TestTerminalWaitExitOverIPC_SeesAnExitBeforeTheWatch(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, "$ "), exitedRecord(id, 7))
	startWatchedTerminalWorker(t, w, id)

	data := runControl(t, "terminal", "wait", id, "--exit").Data(t)
	assert.Equal(t, map[string]any{"id": id, "status": "exited", "reached": true, "exit_code": float64(7)}, data)
	assert.Equal(t, 1, countOf(w.called(), leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure))
}

func TestTerminalWaitExitOverIPC_BootstrapStartupFailedExitsSix(t *testing.T) {
	id := fullTestID("term-1")
	failed := terminalRecord(id, terminalStartupFailed, "")
	failed.StartupError = "no such shell: /bin/nope"
	w := newWatchedTerminalWorker(terminalRecord(id, terminalStarting, ""), failed)
	startWatchedTerminalWorker(t, w, id)

	o := runControl(t, "terminal", "wait", id, "--exit")
	assert.Equal(t, cli.ExitWaitEnded, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, map[string]any{
		"id":            id,
		"status":        "startup_failed",
		"reached":       false,
		"startup_error": "no such shell: /bin/nope",
	}, o.envelope(t).Data)
	assert.Contains(t, o.Stderr, "failed to start: no such shell: /bin/nope")
	assert.Equal(t, 1, countOf(w.called(), leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure))
}

func TestTerminalWaitExitOverIPC_TerminalRemovedExitsSix(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, "$ "))
	startWatchedTerminalWorker(t, w, id)
	waitWatch := onPrivateWatched(t, w, func(_ *leapmuxv1.WatchWorkerPrivateEventsRequest) {
		w.pushPrivate(terminalRemovedPrivateEvent(id))
	})

	o := runControl(t, "terminal", "wait", id, "--exit")
	waitWatch()
	f := o.Failure(t)
	assert.Equal(t, cli.CodeNotFound, f.Code)
	assert.Equal(t, cli.ExitWaitEnded, o.Code)
	assert.Contains(t, f.Message, "closed during the wait")
}

func TestTerminalWaitExitOverIPC_AbsentAtBootstrapCompleteExitsSix(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, "$ "))
	w.privateOmitTerminalInBootstrap = true
	startWatchedTerminalWorker(t, w, id)

	o := runControl(t, "terminal", "wait", id, "--exit")
	f := o.Failure(t)
	assert.Equal(t, cli.CodeNotFound, f.Code)
	assert.Equal(t, cli.ExitWaitEnded, o.Code)
	assert.Contains(t, f.Message, "closed during the wait")
}

func TestTerminalWaitExitOverIPC_UpfrontPermissionDeniedFailsImmediately(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, "$ "))
	w.privateErrCode = codes.PermissionDenied
	w.privateErrMsg = "watch private events forbidden"
	startWatchedTerminalWorker(t, w, id)

	f := runControl(t, "terminal", "wait", id, "--exit").requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, f.Message, "watch private events forbidden")
	assert.Equal(t, 1, countOf(w.called(), leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure))
}

func TestTerminalWaitExitOverIPC_TimesOutWithExitSix(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, "$ "))
	startWatchedTerminalWorker(t, w, id)

	o := runControl(t, "terminal", "wait", id, "--exit", "--timeout", "100ms")
	assert.Equal(t, cli.ExitWaitEnded, o.Code, "stderr: %s", o.Stderr)
	env := o.envelope(t)
	assert.Equal(t, map[string]any{"id": id, "status": "ready", "reached": false}, env.Data, "the result prints whether the condition held or not")
	assert.Contains(t, o.Stderr, "the wait ended after 100ms, before the shell of terminal")
}

func TestTerminalWaitExitOverIPC_RefusesTheCallingTerminal(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, "$ "))
	startWatchedTerminalWorker(t, w, id)
	t.Setenv("LEAPMUX_CONTROL_TERMINAL_ID", id)

	for _, target := range []string{id, "self"} {
		f := runControl(t, "terminal", "wait", target, "--exit").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "calling terminal")
	}
	assert.Empty(t, w.called(), "a refused wait reads and watches nothing")
}

// Only a wait for exit refuses the calling terminal. A wait for text in the
// calling terminal can end, because another process in it can print the text.
func TestTerminalWaitTextOverIPC_WaitsInTheCallingTerminal(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, "build ok\r\n$ "))
	startWatchedTerminalWorker(t, w, id)
	t.Setenv("LEAPMUX_CONTROL_TERMINAL_ID", id)

	for _, target := range []string{id, "self"} {
		o := runControlText(t, "terminal", "wait", target, "--text", "build ok")
		require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
		assert.Equal(t, "build ok\n", o.Stdout, target)
	}
}

func TestTerminalWaitTextOverIPC_EndsAtOnceWhenTheScreenShowsTheText(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, "Listening on :8080\r\n$ "))
	startWatchedTerminalWorker(t, w, id)

	o := runControlText(t, "terminal", "wait", id, "--text", "Listening on")
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, "Listening on :8080\n", o.Stdout, "the text form prints the line that matched")
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure)
}

func TestTerminalWaitTextOverIPC_CanSearchExistingScrollback(t *testing.T) {
	id := fullTestID("term-1")
	const marker = "build completed in the earlier screen"
	info := terminalRecord(id, leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED, marker+"\r\nclosing\r\nfinished\r\n")
	info.Rows = 2
	w := newWatchedTerminalWorker(info)
	startWatchedTerminalWorker(t, w, id)

	defaultWait := runControl(t, "terminal", "wait", id, "--text", marker)
	assert.Equal(t, cli.ExitWaitEnded, defaultWait.Code)
	assert.Contains(t, defaultWait.Stdout, `"reached":false`)

	withHistory := runControlText(t, "terminal", "wait", id, "--scrollback", "--text", marker)
	require.Equal(t, cli.ExitOK, withHistory.Code, withHistory.Stderr)
	assert.Equal(t, marker+"\n", withHistory.Stdout)
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure)

	calls := w.called()
	failure := runControl(t, "terminal", "wait", id, "--exit", "--scrollback").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, failure.Message, "--scrollback needs --text or --regex")
	assert.Equal(t, calls, w.called(), "invalid flags make no new Worker requests")
}

func TestTerminalWaitTextOverIPC_ReportsTheStatusOfAnInitialMatch(t *testing.T) {
	id := fullTestID("term-1")
	info := terminalRecord(id, leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED, "DONE\r\n")
	info.ExitCode = int32Ptr(0)
	w := newWatchedTerminalWorker(info)
	startWatchedTerminalWorker(t, w, id)
	data := runControl(t, "terminal", "wait", id, "--text", "DONE").Data(t)
	assert.Equal(t, "DONE", data["line"])
	assert.Equal(t, true, data["reached"])
	assert.Equal(t, "exited", data["status"])
	assert.Equal(t, float64(0), data["exit_code"])
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure)
}

func TestTerminalWaitTextOverIPC_MatchesOutputThatArrivesInParts(t *testing.T) {
	id := fullTestID("term-1")
	screen := "$ make test\r\n"
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, screen))
	startWatchedTerminalWorker(t, w, id)
	waitWatch := onWatched(t, w, func(_ *leapmuxv1.WatchEventsRequest) {
		w.push(id, statusEvent(terminalReady, ""))
		w.push(id, dataEvent("ok  \x1b[32mPA", 30, false))
		w.push(id, dataEvent("SS\x1b[0m pkg\r\n", 45, false))
	})

	data := runControl(t, "terminal", "wait", id, "--text", "PASS").Data(t)
	req := waitWatch()
	require.Len(t, req.GetTerminals(), 1)
	entry := req.GetTerminals()[0]
	assert.True(t, entry.GetScreenGeometry(), "a wait for text watches the screen bytes and geometry")
	assert.Equal(t, int64(len(screen)), entry.GetAfterOffset(), "the watch resumes where the record ended")
	assert.Equal(t, map[string]any{"id": id, "status": "ready", "reached": true, "line": "ok  PASS pkg"}, data)
}

func TestTerminalWaitTextOverIPCUsesResizeWhileWatching(t *testing.T) {
	id := fullTestID("term-1")
	record := terminalRecord(id, terminalReady, "")
	record.Cols, record.Rows = 6, 2
	w := newWatchedTerminalWorker(record)
	startWatchedTerminalWorker(t, w, id)
	waitWatch := onWatched(t, w, func(_ *leapmuxv1.WatchEventsRequest) {
		for index, cols := range []uint32{6, 12} {
			w.push(id, &leapmuxv1.TerminalEvent{Event: &leapmuxv1.TerminalEvent_ScreenGeometry{
				ScreenGeometry: &leapmuxv1.TerminalScreenGeometry{Epoch: "screen", Revision: uint64(index + 1), Cols: cols, Rows: 2},
			}})
		}
		const output = "\x1b[1;8HREADY\x1b[2;1HNOPE"
		data := dataEvent(output, int64(len(output)), false)
		data.GetData().ScreenEpoch, data.GetData().GeometryRevision = "screen", 2
		w.push(id, data)
		w.push(id, closedEvent(17))
	})
	result := runControl(t, "terminal", "wait", id, "--text", "READY").Data(t)
	request := waitWatch()
	require.Len(t, request.GetTerminals(), 1)
	assert.True(t, request.GetTerminals()[0].GetScreenGeometry())
	assert.Equal(t, true, result["reached"])
	assert.Contains(t, result["line"], "READY")
}

func TestTerminalWaitRegexOverIPC_SkipsTheEchoedCommandLine(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, "$ "))
	startWatchedTerminalWorker(t, w, id)
	waitWatch := onWatched(t, w, func(_ *leapmuxv1.WatchEventsRequest) {
		w.push(id, dataEvent("make; echo DONE\r\n", 20, false))
		w.push(id, dataEvent("DONE\r\n$ ", 28, false))
	})

	o := runControlText(t, "terminal", "wait", id, "--regex", "^DONE$")
	waitWatch()
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, "DONE\n", o.Stdout)
}

func TestTerminalWaitTextOverIPC_ExitsSixWhenTheShellExitsFirst(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, "$ "))
	startWatchedTerminalWorker(t, w, id)
	waitWatch := onWatched(t, w, func(_ *leapmuxv1.WatchEventsRequest) {
		w.push(id, dataEvent("exit\r\n", 8, false))
		w.push(id, closedEvent(130))
	})

	o := runControl(t, "terminal", "wait", id, "--text", "PASS")
	waitWatch()
	assert.Equal(t, cli.ExitWaitEnded, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, map[string]any{"id": id, "status": "exited", "reached": false, "exit_code": float64(130)}, o.envelope(t).Data)
	assert.Contains(t, o.Stderr, `exited with code 130 before the terminal showed the text "PASS"`)
}

func TestTerminalWaitTextOverIPC_ExitsSixForAShellThatAlreadyEnded(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(exitedRecord(id, 2))
	startWatchedTerminalWorker(t, w, id)

	o := runControl(t, "terminal", "wait", id, "--text", "PASS")
	assert.Equal(t, cli.ExitWaitEnded, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, map[string]any{"id": id, "status": "exited", "reached": false, "exit_code": float64(2)}, o.envelope(t).Data)
	assert.Contains(t, o.Stderr, `exited with code 2 before the terminal showed the text "PASS"`)
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure)
}

// An older Worker states no exit code, and the notice says only that the
// shell ended.
func TestTerminalWaitTextOverIPC_AnOlderWorkerStatesNoCodeForAShellThatAlreadyEnded(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalExited, "$ exit\r\n"))
	startWatchedTerminalWorker(t, w, id)

	o := runControl(t, "terminal", "wait", id, "--text", "PASS")
	assert.Equal(t, cli.ExitWaitEnded, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, map[string]any{"id": id, "status": "exited", "reached": false}, o.envelope(t).Data)
	assert.Contains(t, o.Stderr, `the shell of terminal `+id+` ended before the terminal showed the text "PASS"`)
}

func TestTerminalWaitTextOverIPC_ExitsSixWhenTheTerminalCloses(t *testing.T) {
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, "$ "))
	startWatchedTerminalWorker(t, w, id)
	waitWatch := onWatched(t, w, func(req *leapmuxv1.WatchEventsRequest) {
		w.mu.Lock()
		frames := w.streams[0]
		w.mu.Unlock()
		frames <- &leapmuxv1.WatchEventsResponse{Event: &leapmuxv1.WatchEventsResponse_UpdateAck{UpdateAck: &leapmuxv1.WatchUpdateAck{
			UpdateId:          req.GetUpdateId(),
			RejectedTerminals: []*leapmuxv1.WatchRejection{{EntityId: id, Reason: leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_NOT_FOUND}},
		}}}
	})

	o := runControl(t, "terminal", "wait", id, "--text", "PASS")
	waitWatch()
	f := o.Failure(t)
	assert.Equal(t, cli.CodeNotFound, f.Code)
	assert.Equal(t, cli.ExitWaitEnded, o.Code)
	assert.Contains(t, f.Message, "closed during the wait")
}
