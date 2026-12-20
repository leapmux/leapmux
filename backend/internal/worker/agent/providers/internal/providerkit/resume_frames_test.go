package providerkit

import (
	"fmt"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func frameProof() *agent.ResumeOutput {
	var proof *agent.ResumeOutput
	proof = agent.NewResumeOutput("id", "id", func(agent.ResumeProof) error {
		return proof.CommitIfPending(func() error { return nil })
	}, nil)
	return proof
}

func TestResumeFrames(t *testing.T) {
	t.Parallel()
	for _, size := range []int{0, 1, 256, 257, contracts.MaxMessageSize, contracts.MaxMessageSize + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			t.Parallel()
			decision := frameProof()
			frames := NewResumeFrames(decision)
			count, bytes := size, 1
			if size > 257 {
				count, bytes = 1, size
			}
			seen := 0
			for i := range count {
				data := make([]byte, bytes)
				data[0] = byte(i)
				require.True(t, frames.Hold(data, func(raw []byte) { assert.Equal(t, byte(seen), raw[0]); seen++ }))
				data[0]++
			}
			assert.Zero(t, seen)
			if count <= 256 && bytes <= contracts.MaxMessageSize {
				require.NoError(t, decision.Confirm(agent.ResumeProof{ExpectedID: "id", ObservedID: "id"}))
			}
			frames.Release()
			if count > 256 || bytes > contracts.MaxMessageSize {
				assert.Zero(t, seen)
				_, _, err := decision.Decision()
				assert.Error(t, err)
			} else {
				assert.Equal(t, count, seen)
			}
		})
	}
	decision := frameProof()
	frames := NewResumeFrames(decision)
	var got []string
	deliver := func(data []byte) { got = append(got, string(data)) }
	frames.Hold([]byte("first"), func(raw []byte) { deliver(raw); frames.Hold([]byte("last"), deliver) })
	frames.Hold([]byte("second"), deliver)
	require.NoError(t, decision.Confirm(agent.ResumeProof{ExpectedID: "id", ObservedID: "id"}))
	frames.Release()
	assert.Equal(t, []string{"first", "second", "last"}, got)
	assert.False(t, frames.Hold(nil, deliver))
}

func TestResumeFramesRejectsLateRelease(t *testing.T) {
	t.Parallel()
	decision := agent.NewResumeOutput("id", "id", nil, nil)
	frames := NewResumeFrames(decision)
	calls := 0
	deliver := func([]byte) { calls++ }
	frames.Hold([]byte("first"), deliver)
	decision.Reject(assert.AnError)
	frames.Release()
	assert.True(t, frames.Hold([]byte("late"), deliver))
	assert.Zero(t, calls)
}

func TestResumeFramesConcurrentDrain(t *testing.T) {
	t.Parallel()
	for _, discard := range []bool{false, true} {
		t.Run(fmt.Sprintf("discard=%v", discard), func(t *testing.T) {
			t.Parallel()
			proof := frameProof()
			frames := NewResumeFrames(proof)
			started, resume, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			var got []string
			record := func(raw []byte) { got = append(got, string(raw)) }
			require.True(t, frames.Hold([]byte("first"), func(raw []byte) {
				close(started)
				<-resume
				record(raw)
			}))
			require.True(t, frames.Hold([]byte("second"), record))
			require.NoError(t, proof.Confirm(agent.ResumeProof{ExpectedID: "id", ObservedID: "id"}))
			go func() {
				defer close(finished)
				frames.Release()
			}()
			testutil.Receive(t, started, "the first buffered frame")
			// A second release must not bypass the callback already in progress.
			frames.Release()
			require.True(t, frames.Hold([]byte("concurrent"), record))
			if discard {
				frames.Discard()
			}
			release()
			testutil.Receive(t, finished, "resume frame drain")
			if discard {
				assert.Equal(t, []string{"first"}, got)
			} else {
				assert.Equal(t, []string{"first", "second", "concurrent"}, got)
			}
			assert.Equal(t, discard, frames.Hold([]byte("live"), record))
		})
	}
}
