package cdp

import (
	"bufio"
	"context"
	"encoding/json"
	"os/exec"
	"regexp"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// The browser's ends of the pipes carry what the Worker's connection writes
// and reads: the test stands in for the browser on them.
func TestPipesConnTalksToTheBrowsersEnds(t *testing.T) {
	t.Parallel()
	pipes, err := NewPipes()
	require.NoError(t, err)
	conn := pipes.Conn()
	t.Cleanup(func() {
		_ = conn.Close()
		pipes.CloseChildEnds()
	})

	done := make(chan error, 1)
	var got struct {
		Product string `json:"product"`
	}
	go func() { done <- conn.Call(t.Context(), "", "Browser.getVersion", nil, &got) }()
	raw, err := bufio.NewReader(pipes.childReader).ReadBytes(0)
	require.NoError(t, err)
	var cmd struct {
		ID     int64  `json:"id"`
		Method string `json:"method"`
	}
	require.NoError(t, json.Unmarshal(raw[:len(raw)-1], &cmd))
	assert.Equal(t, "Browser.getVersion", cmd.Method)
	answer, err := json.Marshal(map[string]any{"id": cmd.ID, "result": map[string]string{"product": "Chrome/1"}})
	require.NoError(t, err)
	_, err = pipes.childWriter.Write(append(answer, 0))
	require.NoError(t, err)
	require.NoError(t, <-done)
	assert.Equal(t, "Chrome/1", got.Product)
}

// Close closes all four ends: the Worker's ends fail a later read or write.
func TestPipesCloseClosesEveryEnd(t *testing.T) {
	t.Parallel()
	pipes, err := NewPipes()
	require.NoError(t, err)
	pipes.Close()
	for name, end := range map[string]interface{ Write([]byte) (int, error) }{
		"the Worker's writer":  pipes.parentWriter,
		"the browser's writer": pipes.childWriter,
	} {
		_, err := end.Write([]byte("x"))
		assert.Error(t, err, name)
	}
	for name, end := range map[string]interface{ Read([]byte) (int, error) }{
		"the Worker's reader":  pipes.parentReader,
		"the browser's reader": pipes.childReader,
	} {
		_, err := end.Read(make([]byte, 1))
		assert.Error(t, err, name)
	}
}

func TestPipesConfigureHandsTheBrowserItsEnds(t *testing.T) {
	t.Parallel()
	pipes, err := NewPipes()
	require.NoError(t, err)
	t.Cleanup(pipes.Close)
	cmd := exec.Command("browser")
	args, err := pipes.Configure(cmd)
	require.NoError(t, err)
	require.NotEmpty(t, args)
	assert.Equal(t, "--remote-debugging-pipe", args[0])
	if runtime.GOOS == "windows" {
		require.Len(t, args, 2)
		// Chromium takes decimal handle values only.
		assert.Regexp(t, regexp.MustCompile(`^--remote-debugging-io-pipes=[0-9]+,[0-9]+$`), args[1])
		return
	}
	assert.Equal(t, []string{"--remote-debugging-pipe"}, args)
	// Descriptors 3 and 4: the browser reads the first and writes the second.
	assert.Same(t, pipes.childReader, cmd.ExtraFiles[0])
	assert.Same(t, pipes.childWriter, cmd.ExtraFiles[1])
	assert.Len(t, cmd.ExtraFiles, 2)

	// The pipes must be descriptors 3 and 4, so a command that already passes a
	// file is refused.
	_, err = pipes.Configure(cmd)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "descriptors 3 and 4")
}

// A child process that echoes descriptor 3 to descriptor 4 answers every
// call with the call itself, so the call returns only when the message went
// through the child. After CloseChildEnds, the end of the child ends the
// connection.
func TestPipesCarryACallThroughAChildProcess(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the child is a shell that reads descriptor 3")
	}
	pipes, err := NewPipes()
	require.NoError(t, err)
	cmd := exec.Command("sh", "-c", "exec cat <&3 >&4")
	args, err := pipes.Configure(cmd)
	require.NoError(t, err)
	assert.Equal(t, []string{"--remote-debugging-pipe"}, args)
	if err := cmd.Start(); err != nil {
		pipes.Close()
		t.Fatalf("start the child: %v", err)
	}
	pipes.CloseChildEnds()
	conn := pipes.Conn()
	t.Cleanup(func() {
		_ = conn.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	require.NoError(t, conn.Call(ctx, "", "Echo.call", map[string]string{"a": "b"}, nil), "the echo is the call's response")

	require.NoError(t, cmd.Process.Kill())
	_ = cmd.Wait()
	select {
	case <-conn.Done():
	case <-ctx.Done():
		t.Fatal("the end of the child did not end the connection")
	}
	assert.ErrorIs(t, conn.Err(), ErrClosed, "the reader saw the end of the pipe")
}

// Closing Conn while the browser's response pipe stays open must return
// promptly without waiting for the peer. On Windows, synchronous os.Pipe
// handles raced FD.Read against FD.Close's single CancelIoEx and deadlocked.
func TestPipesConnCloseUnblocksActiveReadWhilePeerStaysOpen(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	for range 32 {
		pipes, err := NewPipes()
		require.NoError(t, err)
		conn := pipes.Conn()
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			_ = conn.Close()
		}()
		select {
		case <-closed:
		case <-ctx.Done():
			pipes.Close()
			t.Fatal("Conn.Close blocked while the peer response pipe stayed open")
		}
		pipes.Close()
	}
}
