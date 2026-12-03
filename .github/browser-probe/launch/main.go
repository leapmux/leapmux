// Command launch probes one browser executable for the browser-use plan
// (Item 1): CDP over --remote-debugging-pipe, a per-context SOCKS5 proxy with
// <-loopback>, and the screencast. It prints one JSON object.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

type result struct {
	Executable     string   `json:"executable"`
	Args           []string `json:"args"`
	Started        bool     `json:"started"`
	StartError     string   `json:"startError,omitempty"`
	Version        string   `json:"version,omitempty"`
	ProxyPageText  string   `json:"proxyPageText,omitempty"`
	SocksConnects  []string `json:"socksConnects"`
	ProxyOK        bool     `json:"proxyOK"`
	ProxyError     string   `json:"proxyError,omitempty"`
	Frames         int      `json:"screencastFrames"`
	FramesPerSec   float64  `json:"screencastFPS"`
	FirstFrameSize int      `json:"firstFrameBytes"`
	ScreencastErr  string   `json:"screencastError,omitempty"`
	Stderr         string   `json:"stderrTail,omitempty"`
}

type cdpMsg struct {
	ID        int64                     `json:"id,omitempty"`
	Method    string                    `json:"method,omitempty"`
	Params    json.RawMessage           `json:"params,omitempty"`
	Result    json.RawMessage           `json:"result,omitempty"`
	Error     *struct{ Message string } `json:"error,omitempty"`
	SessionID string                    `json:"sessionId,omitempty"`
}

type conn struct {
	w       io.Writer
	wmu     sync.Mutex
	mu      sync.Mutex
	next    int64
	pending map[int64]chan cdpMsg
	events  chan cdpMsg
	done    chan struct{}
}

func newConn(r io.Reader, w io.Writer) *conn {
	c := &conn{w: w, pending: map[int64]chan cdpMsg{}, events: make(chan cdpMsg, 4096), done: make(chan struct{})}
	go func() {
		defer close(c.done)
		br := bufio.NewReaderSize(r, 1<<20)
		for {
			raw, err := br.ReadBytes(0)
			if err != nil {
				return
			}
			var m cdpMsg
			if json.Unmarshal(raw[:len(raw)-1], &m) != nil {
				continue
			}
			if m.ID != 0 {
				c.mu.Lock()
				ch := c.pending[m.ID]
				delete(c.pending, m.ID)
				c.mu.Unlock()
				if ch != nil {
					ch <- m
				}
				continue
			}
			select {
			case c.events <- m:
			default:
			}
		}
	}()
	return c
}

func (c *conn) call(ctx context.Context, session, method string, params any, out any) error {
	c.mu.Lock()
	c.next++
	id := c.next
	ch := make(chan cdpMsg, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	p, _ := json.Marshal(params)
	if params == nil {
		p = []byte("{}")
	}
	msg := map[string]any{"id": id, "method": method, "params": json.RawMessage(p)}
	if session != "" {
		msg["sessionId"] = session
	}
	b, _ := json.Marshal(msg)
	c.wmu.Lock()
	_, err := c.w.Write(append(b, 0))
	c.wmu.Unlock()
	if err != nil {
		return err
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return errors.New(method + ": " + m.Error.Message)
		}
		if out != nil {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	case <-c.done:
		return errors.New(method + ": connection closed")
	case <-ctx.Done():
		return fmt.Errorf("%s: %w", method, ctx.Err())
	}
}

// socks5 is a minimal no-auth SOCKS5 server that records each CONNECT target.
type socks5 struct {
	mu       sync.Mutex
	connects []string
}

func (s *socks5) serve(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go s.handle(c)
	}
}

func (s *socks5) handle(c net.Conn) {
	defer c.Close()
	buf := make([]byte, 262)
	if _, err := io.ReadFull(c, buf[:2]); err != nil {
		return
	}
	if _, err := io.ReadFull(c, buf[:int(buf[1])]); err != nil {
		return
	}
	c.Write([]byte{5, 0})
	if _, err := io.ReadFull(c, buf[:4]); err != nil {
		return
	}
	var host string
	switch buf[3] {
	case 1:
		io.ReadFull(c, buf[:4])
		host = net.IP(buf[:4]).String()
	case 3:
		io.ReadFull(c, buf[:1])
		n := int(buf[0])
		io.ReadFull(c, buf[:n])
		host = string(buf[:n])
	case 4:
		io.ReadFull(c, buf[:16])
		host = net.IP(buf[:16]).String()
	}
	io.ReadFull(c, buf[:2])
	port := binary.BigEndian.Uint16(buf[:2])
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))
	s.mu.Lock()
	s.connects = append(s.connects, target)
	s.mu.Unlock()
	up, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		c.Write([]byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer up.Close()
	c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	go io.Copy(up, c)
	io.Copy(c, up)
}

type tailBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf.Write(p)
	if t.buf.Len() > 8192 {
		b := t.buf.Bytes()[t.buf.Len()-8192:]
		nb := append([]byte(nil), b...)
		t.buf.Reset()
		t.buf.Write(nb)
	}
	return len(p), nil
}

func main() {
	exe := flag.String("chrome", "", "browser executable")
	headless := flag.Bool("headless", true, "run headless")
	noSandbox := flag.Bool("no-sandbox", false, "pass --no-sandbox")
	userDataDir := flag.String("user-data-dir", "", "user data dir (default: a new temp dir under the cwd)")
	flag.Parse()
	res := result{Executable: *exe, SocksConnects: []string{}}
	defer func() {
		out, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(out))
	}()

	dir := *userDataDir
	if dir == "" {
		cwd, _ := os.Getwd()
		d, err := os.MkdirTemp(cwd, "profile-")
		if err != nil {
			res.StartError = err.Error()
			return
		}
		dir = d
		defer os.RemoveAll(d)
	}
	args := []string{"--user-data-dir=" + dir, "--no-first-run", "--no-default-browser-check",
		"--disable-quic", "--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--password-store=basic", "--use-mock-keychain"}
	if os.Getenv("PROBE_PLAN_FLAGS") == "1" {
		args = append(args, "--disable-background-networking", "--disable-component-update", "--disable-sync")
	}
	if extra := os.Getenv("PROBE_EXTRA_FLAGS"); extra != "" {
		args = append(args, strings.Fields(extra)...)
	}
	if *headless {
		args = append(args, "--headless")
	}
	if *noSandbox {
		args = append(args, "--no-sandbox")
	}

	toChromeR, toChromeW, _ := os.Pipe()
	fromChromeR, fromChromeW, _ := os.Pipe()
	cmd := exec.Command(*exe)
	pipeArgs := configurePipes(cmd, toChromeR, fromChromeW)
	cmd.Args = append(cmd.Args, append(args, append(pipeArgs, "about:blank")...)...)
	res.Args = cmd.Args[1:]
	stderr := &tailBuffer{}
	cmd.Stderr = stderr
	cmd.Stdout = stderr
	if err := cmd.Start(); err != nil {
		res.StartError = err.Error()
		return
	}
	toChromeR.Close()
	fromChromeW.Close()
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
		res.Stderr = stderr.buf.String()
		if len(res.Stderr) > 1500 {
			res.Stderr = res.Stderr[len(res.Stderr)-1500:]
		}
	}()

	c := newConn(fromChromeR, toChromeW)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var ver struct{ Product string }
	if err := c.call(ctx, "", "Browser.getVersion", nil, &ver); err != nil {
		res.StartError = err.Error()
		return
	}
	res.Started = true
	res.Version = ver.Product

	// An HTTP server and a SOCKS5 proxy, both on loopback.
	httpLn, _ := net.Listen("tcp", "127.0.0.1:0")
	go http.Serve(httpLn, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, `<html><body style="background:#3a7">hello through the proxy<script>let n=0;setInterval(()=>{document.body.style.background='hsl('+(n++%360)+',60%,50%)'},16)</script></body></html>`)
	}))
	httpPort := httpLn.Addr().(*net.TCPAddr).Port
	sx := &socks5{}
	socksLn, _ := net.Listen("tcp", "127.0.0.1:0")
	go sx.serve(socksLn)

	var bc struct {
		BrowserContextID string `json:"browserContextId"`
	}
	if err := c.call(ctx, "", "Target.createBrowserContext", map[string]any{
		"proxyServer":     "socks5://" + socksLn.Addr().String(),
		"proxyBypassList": "<-loopback>",
		"disposeOnDetach": true,
	}, &bc); err != nil {
		res.ProxyError = err.Error()
		return
	}
	var tgt struct {
		TargetID string `json:"targetId"`
	}
	if err := c.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank", "browserContextId": bc.BrowserContextID}, &tgt); err != nil {
		res.ProxyError = err.Error()
		return
	}
	var att struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": tgt.TargetID, "flatten": true}, &att); err != nil {
		res.ProxyError = err.Error()
		return
	}
	s := att.SessionID
	c.call(ctx, s, "Page.enable", nil, nil)
	c.call(ctx, s, "Emulation.setDeviceMetricsOverride", map[string]any{"width": 1280, "height": 800, "deviceScaleFactor": 1, "mobile": false}, nil)
	url := "http://localhost:" + strconv.Itoa(httpPort) + "/"
	if err := c.call(ctx, s, "Page.navigate", map[string]any{"url": url}, nil); err != nil {
		res.ProxyError = err.Error()
	}
	for i := 0; i < 50; i++ {
		var ev struct {
			Result struct{ Value string } `json:"result"`
		}
		c.call(ctx, s, "Runtime.evaluate", map[string]any{"expression": "document.body ? document.body.innerText : ''", "returnByValue": true}, &ev)
		if ev.Result.Value != "" {
			res.ProxyPageText = ev.Result.Value
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	sx.mu.Lock()
	res.SocksConnects = append(res.SocksConnects, sx.connects...)
	sx.mu.Unlock()
	for _, t := range res.SocksConnects {
		if strings.HasPrefix(t, "localhost:") {
			res.ProxyOK = res.ProxyPageText != ""
		}
	}

	// Screencast for 3 seconds, acknowledging each frame at once.
	if err := c.call(ctx, s, "Page.startScreencast", map[string]any{"format": "jpeg", "quality": 70, "maxWidth": 1280, "maxHeight": 800}, nil); err != nil {
		res.ScreencastErr = err.Error()
		return
	}
	deadline := time.After(3 * time.Second)
	start := time.Now()
loop:
	for {
		select {
		case m := <-c.events:
			if m.Method == "Page.screencastFrame" && m.SessionID == s {
				var f struct {
					Data      string `json:"data"`
					SessionID int64  `json:"sessionId"`
				}
				json.Unmarshal(m.Params, &f)
				if res.Frames == 0 {
					b, _ := base64.StdEncoding.DecodeString(f.Data)
					res.FirstFrameSize = len(b)
				}
				res.Frames++
				go c.call(ctx, s, "Page.screencastFrameAck", map[string]any{"sessionId": f.SessionID}, nil)
			}
		case <-deadline:
			break loop
		}
	}
	res.FramesPerSec = float64(res.Frames) / time.Since(start).Seconds()
	c.call(ctx, s, "Page.stopScreencast", nil, nil)
	c.call(ctx, "", "Browser.close", nil, nil)
}
