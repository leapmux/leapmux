package opencode

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// OpenCode holds back the end of the output of a running command when the page
// could end inside a secret that it must scrub (the `env_secrets` flag), or inside
// a character of several bytes. The page then states no output, the cursor of the
// read, and a larger size. The held bytes reach a later page, so the reader waits
// for the next poll and reads from the same cursor again.
func TestNativeShellOutputWaitsForTheBytesThatOpenCodeHoldsBack(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	poll := clock.Trap().NewTimer(openCodeShellPollTimerTag)
	defer poll.Close()
	var reads atomic.Int32
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/shell/sh_1" {
			_, _ = w.Write([]byte(`{"data":{"id":"sh_1","metadata":{"sessionID":"ses_1"}}}`))
			return
		}
		if reads.Add(1) == 1 {
			assert.Equal(t, "0", r.URL.Query().Get("cursor"))
			_, _ = w.Write([]byte(`{"data":{"output":"","cursor":0,"size":12,"truncated":false}}`))
			return
		}
		assert.Equal(t, "0", r.URL.Query().Get("cursor"), "the reader reads the held bytes again")
		_, _ = w.Write([]byte(`{"data":{"output":"key=[REDACTED:API_KEY]\n","cursor":40,"size":40,"truncated":false}}`))
	})
	a, _ := assemblyAgent(t, rpc)
	a.Process = providerkit.NewProcessFrom(providerkit.ProcessConfig{Ctx: a.Context(), Cancel: a.nativeCancel, Clock: clock})
	updates := beginNativeShellTestTool(t, a)
	ctx := testutil.DeadlineContext(t)
	readerRuns, readerStopped := context.WithCancel(ctx)
	defer readerStopped()
	go func() {
		a.shellWorkers.Wait()
		readerStopped()
	}()
	wait, err := poll.Wait(readerRuns)
	require.NoError(t, err, "the reader stopped at the page that held its bytes back")
	assert.Equal(t, openCodeShellPollInterval, wait.Duration, "the reader waits for the next poll instead of reading again at once")
	wait.MustRelease(ctx)
	clock.Advance(openCodeShellPollInterval).MustWait(ctx)
	for {
		select {
		case update := <-updates:
			if update.Operation == agent.ProgressOutputTail {
				assert.Equal(t, "key=[REDACTED:API_KEY]\n", update.Text)
				assert.EqualValues(t, 2, reads.Load())
				return
			}
		case <-ctx.Done():
			t.Fatal("the native shell output never showed the bytes that OpenCode held back")
		}
	}
}

// A page that states output must move the cursor past it. Otherwise the next read
// returns the same bytes again, and the reader stops.
func TestNativeShellOutputStopsAtOutputThatDoesNotMoveTheCursor(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/shell/sh_1" {
			_, _ = w.Write([]byte(`{"data":{"id":"sh_1","metadata":{"sessionID":"ses_1"}}}`))
			return
		}
		reads.Add(1)
		_, _ = w.Write([]byte(`{"data":{"output":"again","cursor":0,"size":5,"truncated":false}}`))
	})
	a, sink := assemblyAgent(t, rpc)
	beginNativeShellTestTool(t, a)
	waitNativeShellReaders(t, a)
	assert.EqualValues(t, 1, reads.Load())
	for _, update := range sink.ProgressUpdates() {
		assert.NotEqual(t, agent.ProgressOutputTail, update.Operation)
	}
}
