package browser

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/browser/cdp"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// TestMain lets the test binary stand in for a browser: the manager tests
// start it as the browser executable, and Chromium's launch arguments mark
// that run. The binary itself, not a shell script, so the fake runs on every
// platform and reads its pipes the way Chromium does.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		// Locate asks an explicit executable for its version.
		fmt.Println("FakeChrome 158.0.0.1")
		os.Exit(0)
	}
	for _, arg := range os.Args[1:] {
		if arg == "--remote-debugging-pipe" {
			os.Exit(runFakeBrowserProcess(os.Args[1:]))
		}
	}
	// Parallel tests share the default HTTP client.
	testutil.ProtectDefaultHTTPPool()
	os.Exit(m.Run())
}

// fakeBehavior is what a fake browser process does, read from
// <DataDir>/browser/fake-browser.json beside its run directory.
type fakeBehavior struct {
	// Mode is "" (behave), "ignore-close" (answer Browser.close and keep
	// running), "exit-at-start" (print Stderr and exit before answering),
	// or "exit-when-windowed" (as exit-at-start without --headless, as a
	// browser does whose display does not work; behave with it).
	Mode   string `json:"mode"`
	Stderr string `json:"stderr"`
	// Record, when set, receives one line per start and the arguments and the
	// environment of the run.
	Record string `json:"record"`
}

func fakeBehaviorPath(dataDir string) string {
	return filepath.Join(filepath.Dir(RunDir(dataDir)), "fake-browser.json")
}

func writeFakeBehavior(t *testing.T, dataDir string, b fakeBehavior) {
	t.Helper()
	path := fakeBehaviorPath(dataDir)
	require.NoError(t, atomicfile.MkdirAllPrivate(filepath.Dir(path)))
	data, err := json.Marshal(b)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))
}

// fakeRun is what one fake browser process recorded.
type fakeRun struct {
	Args []string `json:"args"`
	Env  []string `json:"env"`
	PID  int      `json:"pid"`
}

func readFakeRuns(t *testing.T, path string) []fakeRun {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	var runs []fakeRun
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var run fakeRun
		require.NoError(t, json.Unmarshal([]byte(line), &run))
		runs = append(runs, run)
	}
	return runs
}

func runFakeBrowserProcess(args []string) int {
	var userDataDir string
	for _, arg := range args {
		if v, ok := strings.CutPrefix(arg, "--user-data-dir="); ok {
			userDataDir = v
		}
	}
	var behavior fakeBehavior
	base := filepath.Dir(filepath.Dir(userDataDir))
	behaviorPath := filepath.Join(base, "fake-browser.json")
	if filepath.Base(base) == "browser" && filepath.Base(filepath.Dir(userDataDir)) == "profiles" {
		behaviorPath = fakeBehaviorPath(filepath.Dir(base))
	}
	if data, err := os.ReadFile(behaviorPath); err == nil {
		_ = json.Unmarshal(data, &behavior)
	}
	if behavior.Record != "" {
		line, _ := json.Marshal(fakeRun{Args: args, Env: os.Environ(), PID: os.Getpid()})
		if f, err := os.OpenFile(behavior.Record, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.Write(append(line, '\n'))
			_ = f.Close()
		}
	}
	if behavior.Mode == "exit-at-start" || (behavior.Mode == "exit-when-windowed" && !slices.Contains(args, "--headless")) {
		_, _ = fmt.Fprintln(os.Stderr, behavior.Stderr)
		return 1
	}
	in, out, err := fakeBrowserPipes(args)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 2
	}
	server := newFakeCDPServer()
	server.ignoreClose = behavior.Mode == "ignore-close"
	if behavior.Mode == "reject-version" {
		server.hook("Browser.getVersion", func(json.RawMessage) (any, error) {
			return nil, errors.New("version query refused")
		})
	}
	server.exit = func(code int) { os.Exit(code) }
	server.serve(in, out)
	return 0
}

// fakeCDPServer answers the CDP methods that a session sends, with the
// answers that Chromium gives, and records them. A test overrides a method
// with hooks.
type fakeCDPServer struct {
	mu      sync.Mutex
	out     io.Writer
	writeMu sync.Mutex
	nextID  int
	calls   []string
	// log holds each call with its session and its params, in the order of
	// arrival.
	log         []fakeCall
	hooks       map[string]func(params json.RawMessage) (any, error)
	observers   map[string]func(params json.RawMessage)
	contexts    map[string]bool
	ignoreClose bool
	exit        func(code int)
	// commitGate, when set, holds each commit of a default navigation until
	// it closes, as a slow server holds Chromium's commit after its answer to
	// Page.navigate (holdCommits).
	commitGate chan struct{}
	// noLoad makes a default navigation commit without reaching load, as a
	// page that never finishes loading does.
	noLoad bool
	// windows maps a target to its window, and bounds holds each window's
	// bounds, as a windowed browser keeps them.
	windows map[string]int64
	bounds  map[int64]map[string]any
	// frames are the frames that each session reported through
	// Page.frameNavigated and has not detached, by frame id. Page.getFrameTree
	// answers from them, as Chromium answers with the documents that it
	// committed.
	frames map[string]map[string]map[string]any
}

// fakeCall is one call that the fake received.
type fakeCall struct {
	method    string
	sessionID string
	params    json.RawMessage
}

func newFakeCDPServer() *fakeCDPServer {
	return &fakeCDPServer{
		hooks:     map[string]func(json.RawMessage) (any, error){},
		observers: map[string]func(json.RawMessage){},
		contexts:  map[string]bool{},
		frames:    map[string]map[string]map[string]any{},
		exit:      func(int) {},
		windows:   map[string]int64{},
		bounds:    map[int64]map[string]any{},
	}
}

// callLog returns the calls of the methods given, in their order; every call
// when none is given.
func (f *fakeCDPServer) callLog(methods ...string) []fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeCall
	for _, c := range f.log {
		if len(methods) == 0 || slices.Contains(methods, c.method) {
			out = append(out, c)
		}
	}
	return out
}

// setWindowBoundsAs sets a window's bounds, as a person who moves the window
// does.
func (f *fakeCDPServer) setWindowBoundsAs(windowID int64, bounds map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	maps.Copy(f.boundsLocked(windowID), bounds)
}

// windowOfLocked is a target's window: a new one for a target that the fake
// has not seen. The caller holds mu.
func (f *fakeCDPServer) windowOfLocked(targetID string) int64 {
	if id, ok := f.windows[targetID]; ok {
		return id
	}
	id := int64(1000 + len(f.windows))
	f.windows[targetID] = id
	return id
}

// boundsLocked is a window's bounds, which start where a new window opens.
// The caller holds mu.
func (f *fakeCDPServer) boundsLocked(windowID int64) map[string]any {
	b, ok := f.bounds[windowID]
	if !ok {
		b = map[string]any{"left": float64(10), "top": float64(20), "width": float64(800), "height": float64(600), "windowState": "normal"}
		f.bounds[windowID] = b
	}
	return b
}

// observe runs fn with the params of each call of method, before the call's
// answer. Unlike hook, it keeps the default answer and what follows it, such
// as the commit of a navigation.
func (f *fakeCDPServer) observe(method string, fn func(params json.RawMessage)) {
	f.mu.Lock()
	f.observers[method] = fn
	f.mu.Unlock()
}

// hook replaces the answer of one method.
func (f *fakeCDPServer) hook(method string, fn func(params json.RawMessage) (any, error)) {
	f.mu.Lock()
	f.hooks[method] = fn
	f.mu.Unlock()
}

func (f *fakeCDPServer) called(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == method {
			n++
		}
	}
	return n
}

func (f *fakeCDPServer) liveContexts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.contexts)
}

func (f *fakeCDPServer) send(msg any) {
	data, _ := json.Marshal(msg)
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	_, _ = f.out.Write(append(data, 0))
}

// emit sends an event, on a session or on the browser. A frame's commit or
// detach also changes the frame tree that the session answers with.
func (f *fakeCDPServer) emit(sessionID, method string, params any) {
	f.recordFrame(sessionID, method, params)
	msg := map[string]any{"method": method, "params": params}
	if sessionID != "" {
		msg["sessionId"] = sessionID
	}
	f.send(msg)
}

// recordFrame keeps the frame tree of a session in step with the frame
// events that the fake sends on it.
func (f *fakeCDPServer) recordFrame(sessionID, method string, params any) {
	event, _ := params.(map[string]any)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case "Page.frameNavigated":
		frame, _ := event["frame"].(map[string]any)
		id, _ := frame["id"].(string)
		if id == "" {
			return
		}
		if f.frames[sessionID] == nil {
			f.frames[sessionID] = map[string]map[string]any{}
		}
		f.frames[sessionID][id] = frame
	case "Page.frameDetached":
		id, _ := event["frameId"].(string)
		delete(f.frames[sessionID], id)
	}
}

// frameTree answers Page.getFrameTree on a session from the frames that it
// reported: the root is the frame whose parent the session does not hold,
// such as the main frame or an out-of-process iframe's frame, and each other
// frame nests under its parent. A session that reported no frame holds
// about:blank.
func (f *fakeCDPServer) frameTree(sessionID string) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	frames := f.frames[sessionID]
	var build func(frame map[string]any) map[string]any
	build = func(frame map[string]any) map[string]any {
		node := map[string]any{"frame": frame}
		var ids []string
		for id, child := range frames {
			if parent, _ := child["parentId"].(string); parent != "" && parent == frame["id"] {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		var children []any
		for _, id := range ids {
			children = append(children, build(frames[id]))
		}
		if len(children) > 0 {
			node["childFrames"] = children
		}
		return node
	}
	for _, frame := range frames {
		if parent, _ := frame["parentId"].(string); frames[parent] == nil {
			return map[string]any{"frameTree": build(frame)}
		}
	}
	return map[string]any{"frameTree": map[string]any{"frame": map[string]any{
		"id": "frame-1", "loaderId": "loader-1", "url": "about:blank", "securityOrigin": "", "mimeType": "text/html",
	}}}
}

func (f *fakeCDPServer) serve(in io.Reader, out io.Writer) {
	f.out = out
	reader := bufio.NewReader(in)
	for {
		raw, err := reader.ReadBytes(0)
		if err != nil {
			return
		}
		var msg struct {
			ID        int             `json:"id"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			SessionID string          `json:"sessionId"`
		}
		if json.Unmarshal(raw[:len(raw)-1], &msg) != nil {
			continue
		}
		// The log keeps the order of arrival, as Chromium handles one
		// session's calls; the answers run concurrently.
		f.mu.Lock()
		f.log = append(f.log, fakeCall{method: msg.Method, sessionID: msg.SessionID, params: msg.Params})
		f.mu.Unlock()
		go f.answer(msg.ID, msg.Method, msg.SessionID, msg.Params)
	}
}

func (f *fakeCDPServer) answer(id int, method, sessionID string, params json.RawMessage) {
	f.mu.Lock()
	f.calls = append(f.calls, method)
	hook := f.hooks[method]
	observer := f.observers[method]
	f.mu.Unlock()
	if observer != nil {
		observer(params)
	}
	var result any
	var err error
	switch {
	case hook != nil:
		result, err = hook(params)
	case method == "Page.getFrameTree":
		result = f.frameTree(sessionID)
	default:
		result, err = f.defaultAnswer(method, params)
	}
	reply := map[string]any{"id": id}
	if sessionID != "" {
		reply["sessionId"] = sessionID
	}
	if err != nil {
		reply["error"] = map[string]any{"code": -32000, "message": err.Error()}
	} else {
		if result == nil {
			result = map[string]any{}
		}
		reply["result"] = result
	}
	f.send(reply)
	if method == "Page.navigate" && hook == nil && err == nil {
		f.commitNavigation(sessionID, params, result)
	}
	if method == "Browser.close" && !f.ignoreClose {
		f.exit(0)
	}
	if method == "Fake.crash" {
		f.exit(3)
	}
	if method == "Fake.garbage" {
		f.writeMu.Lock()
		_, _ = f.out.Write([]byte("not json\x00"))
		f.writeMu.Unlock()
	}
}

func (f *fakeCDPServer) defaultAnswer(method string, params json.RawMessage) (any, error) {
	f.mu.Lock()
	f.nextID++
	n := f.nextID
	f.mu.Unlock()
	switch method {
	case "Browser.getVersion":
		return map[string]any{"product": "FakeChrome/1.0", "protocolVersion": "1.3"}, nil
	case "Target.createBrowserContext":
		id := "ctx-" + strconv.Itoa(n)
		f.mu.Lock()
		f.contexts[id] = true
		f.mu.Unlock()
		return map[string]any{"browserContextId": id}, nil
	case "Target.disposeBrowserContext":
		var p struct {
			BrowserContextID string `json:"browserContextId"`
		}
		_ = json.Unmarshal(params, &p)
		f.mu.Lock()
		delete(f.contexts, p.BrowserContextID)
		f.mu.Unlock()
		return nil, nil
	case "Target.createTarget":
		return map[string]any{"targetId": "target-" + strconv.Itoa(n)}, nil
	case "Target.attachToTarget":
		return map[string]any{"sessionId": "session-" + strconv.Itoa(n)}, nil
	case "Target.closeTarget":
		return map[string]any{"success": true}, nil
	case "Page.createIsolatedWorld":
		return map[string]any{"executionContextId": 100 + n}, nil
	case "Page.getNavigationHistory":
		return map[string]any{"currentIndex": 0, "entries": []any{map[string]any{"id": 1, "url": "about:blank", "title": "", "userTypedURL": "about:blank", "transitionType": "typed"}}}, nil
	case "Page.navigate":
		return map[string]any{"frameId": "frame-1", "loaderId": "loader-" + strconv.Itoa(n)}, nil
	case "Browser.getWindowForTarget":
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		f.mu.Lock()
		defer f.mu.Unlock()
		id := f.windowOfLocked(p.TargetID)
		return map[string]any{"windowId": id, "bounds": f.boundsLocked(id)}, nil
	case "Browser.getWindowBounds":
		var p struct {
			WindowID int64 `json:"windowId"`
		}
		_ = json.Unmarshal(params, &p)
		f.mu.Lock()
		defer f.mu.Unlock()
		bounds := map[string]any{}
		maps.Copy(bounds, f.boundsLocked(p.WindowID))
		return map[string]any{"bounds": bounds}, nil
	case "Browser.setWindowBounds":
		var p struct {
			WindowID int64          `json:"windowId"`
			Bounds   map[string]any `json:"bounds"`
		}
		_ = json.Unmarshal(params, &p)
		f.mu.Lock()
		defer f.mu.Unlock()
		bounds := f.boundsLocked(p.WindowID)
		maps.Copy(bounds, p.Bounds)
		return nil, nil
	case "Emulation.getScreenInfos":
		return map[string]any{"screenInfos": []any{
			map[string]any{"left": 1920, "top": 0, "width": 1280, "height": 1024, "availLeft": 1920, "availTop": 0, "availWidth": 1280, "availHeight": 1024, "isPrimary": false, "id": "2"},
			map[string]any{"left": 0, "top": 0, "width": 1920, "height": 1080, "availLeft": 0, "availTop": 25, "availWidth": 1920, "availHeight": 1055, "isPrimary": true, "id": "1"},
		}}, nil
	default:
		return nil, nil
	}
}

// holdCommits makes each default navigation commit only after release
// runs, while Page.navigate still answers at once.
func (f *fakeCDPServer) holdCommits() (release func()) {
	gate := make(chan struct{})
	f.mu.Lock()
	f.commitGate = gate
	f.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { close(gate) }) }
}

// commitNavigation reports a navigation that the default answer started,
// as Chromium does after its answer: the main frame commits the new
// document, which reaches DOMContentLoaded and load. While holdCommits holds
// them, the commit waits for its release.
func (f *fakeCDPServer) commitNavigation(sessionID string, params json.RawMessage, result any) {
	f.mu.Lock()
	gate := f.commitGate
	f.mu.Unlock()
	if gate != nil {
		go func() {
			<-gate
			f.emitCommit(sessionID, params, result)
		}()
		return
	}
	f.emitCommit(sessionID, params, result)
}

func (f *fakeCDPServer) emitCommit(sessionID string, params json.RawMessage, result any) {
	var p struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(params, &p)
	loader, _ := result.(map[string]any)["loaderId"].(string)
	f.emit(sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "frame-1", "loaderId": loader, "url": p.URL, "securityOrigin": "", "mimeType": "text/html",
	}})
	f.mu.Lock()
	noLoad := f.noLoad
	f.mu.Unlock()
	if noLoad {
		return
	}
	for _, stage := range []string{"DOMContentLoaded", "load"} {
		f.emit(sessionID, "Page.lifecycleEvent", map[string]any{"frameId": "frame-1", "loaderId": loader, "name": stage, "timestamp": 1})
	}
}

// holdLoads makes each default navigation commit without reaching load,
// until release runs.
func (f *fakeCDPServer) holdLoads() (release func()) {
	f.mu.Lock()
	f.noLoad = true
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		f.noLoad = false
		f.mu.Unlock()
	}
}

// inProcessBrowser starts a fake browser in this process and returns a
// browserProcess that talks to it, for a manager whose startFn returns it.
func inProcessBrowser(t *testing.T, server *fakeCDPServer, clock quartz.Clock) *browserProcess {
	t.Helper()
	connReads, fakeWrites := io.Pipe()
	fakeReads, connWrites := io.Pipe()
	// The in-process fake "exits" by closing its end, as a process's exit
	// closes its pipes: Browser.close and Fake.crash end the connection.
	server.exit = func(int) { _ = fakeWrites.Close() }
	go func() {
		server.serve(fakeReads, fakeWrites)
		_ = fakeWrites.Close()
	}()
	refuse, err := newRefusingListener()
	require.NoError(t, err)
	exited := make(chan struct{})
	conn := cdp.NewConn(connReads, connWrites)
	go func() {
		<-conn.Done()
		_ = fakeReads.Close()
		close(exited)
	}()
	if clock == nil {
		clock = quartz.NewReal()
	}
	return &browserProcess{conn: conn, refuse: refuse, stderr: newTailBuffer(1024), clock: clock, exited: exited}
}

// requirePortRefuses asserts that nothing serves a loopback address any more,
// such as a proxy's "socks5://127.0.0.1:<port>" or a page's "127.0.0.1:<port>":
// a dial fails, or the connection that it opens ends without a byte.
//
// A dial can still connect for a moment after the server closes its
// listener. A child process that another goroutine of the test forked holds
// a copy of the listening socket until it runs exec, and the kernel accepts
// the connection on that copy. The exec closes the copy, which resets the
// connection. A server that still serves instead holds the connection open
// and waits for the client to speak, so the read times out.
func requirePortRefuses(t *testing.T, address string) {
	t.Helper()
	addr := strings.TrimPrefix(address, "socks5://")
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	n, readErr := conn.Read(make([]byte, 1))
	require.Error(t, readErr, "%s still serves", addr)
	var netErr net.Error
	require.False(t, errors.As(readErr, &netErr) && netErr.Timeout(), "%s still serves: it held the connection open", addr)
	require.Zero(t, n)
}
