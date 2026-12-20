package providerkit

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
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

func TestResumeFramesKeepsAdmittedBurst(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		count, size int
	}{
		{"record limit", MaxResumeFrames + 1, 1},
		{"byte limit", 2, contracts.MaxMessageSize/2 + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			proof := frameProof()
			frames := NewResumeFrames(proof)
			entered, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(resume) })
			defer unblock()
			var got []byte
			record := func(raw []byte) { got = append(got, raw[0]) }
			require.True(t, frames.Hold([]byte{99}, func(raw []byte) {
				close(entered)
				<-resume
				record(raw)
			}))
			require.NoError(t, proof.Confirm(agent.ResumeProof{ExpectedID: "id", ObservedID: "id"}))
			go func() { defer close(done); frames.Release() }()
			testutil.Receive(t, entered, "first admitted frame")
			want := []byte{99}
			payload := make([]byte, tc.size)
			for i := range tc.count {
				payload[0] = byte(i)
				require.True(t, frames.Hold(payload, record))
				want = append(want, byte(i))
			}
			unblock()
			testutil.Receive(t, done, "ordered drain")
			assert.Equal(t, want, got)
			assert.False(t, frames.Hold(payload, record))
		})
	}
}

func TestResumeFramesReaderKeepsMatchedReplyLive(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"admit", "admit before EOF", "mismatch", "cancel", "EOF"} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			proof := frameProof()
			frames := NewResumeFrames(proof)
			stdout, peer := io.Pipe()
			defer func() { _ = peer.Close() }()
			pipe := NewProcessFrom(ProcessConfig{Cmd: &exec.Cmd{}, Ctx: ctx, Cancel: cancel})
			reply, exited := make(chan struct{}), make(chan struct{})
			var got []string
			go func() {
				defer close(exited)
				pipe.ReadOutputWithEOF(bufio.NewScanner(stdout), func(line *ParsedLine) bool {
					if !line.HasID() {
						return false
					}
					close(reply)
					return true
				}, func(line *ParsedLine) {
					if !frames.Hold(line.Raw, func(raw []byte) { got = append(got, ParseLine(raw).Method) }) {
						got = append(got, line.Method)
					}
				}, frames.ReaderExited)
			}()
			write := func(fragment string) {
				t.Helper()
				_, err := io.WriteString(peer, fragment)
				require.NoError(t, err)
			}
			write(`{"met`)
			write(`hod":"first"}` + "\n")
			write(`{"method":"second"}` + "\n")
			write(`{"id":1,"result":{}}` + "\n")
			testutil.Receive(t, reply, "matching reply behind the split record")
			assert.Empty(t, got)
			switch outcome {
			case "admit", "admit before EOF":
				require.NoError(t, proof.Confirm(agent.ResumeProof{ExpectedID: "id", ObservedID: "id"}))
				if outcome == "admit" {
					frames.Release()
				}
			case "mismatch":
				require.Error(t, proof.Confirm(agent.ResumeProof{ExpectedID: "id", ObservedID: "foreign"}))
			case "cancel":
				cancel()
				proof.Reject(ctx.Err())
			}
			require.NoError(t, peer.Close())
			testutil.Receive(t, exited, "reader teardown")
			if outcome == "admit before EOF" {
				assert.Empty(t, got)
				frames.Release()
			}
			if outcome == "admit" || outcome == "admit before EOF" {
				assert.Equal(t, []string{"first", "second"}, got)
			} else {
				assert.Empty(t, got)
				assert.False(t, proof.OutputAdmitted())
			}
			testutil.Receive(t, frames.Done(), "settled output FIFO")
		})
	}
}

func TestResumeRequestUsesCommittedVerdict(t *testing.T) {
	t.Parallel()
	for _, proofFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("proof first=%v", proofFirst), func(t *testing.T) {
			t.Parallel()
			verifying, commit := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(commit) })
			defer unblock()
			var decision *agent.ResumeOutput
			decision = agent.NewResumeOutput("id", "id", func(agent.ResumeProof) error {
				close(verifying)
				<-commit
				return decision.CommitIfPending(func() error { return nil })
			}, nil)
			frames := NewResumeFrames(decision)
			var got []string
			dispatch := func(raw []byte) { got = append(got, string(raw)) }
			handle := func(raw string) {
				if !frames.Hold([]byte(raw), dispatch) {
					dispatch([]byte(raw))
				}
			}
			handle("prefix")
			proven := make(chan error, 1)
			go func() {
				proven <- decision.Confirm(agent.ResumeProof{ExpectedID: "id", ObservedID: "id"})
			}()
			testutil.Receive(t, verifying, "native proof waiting to commit")
			require.False(t, decision.OutputAdmitted(), "the request arrived before proof committed")
			if proofFirst {
				unblock()
				require.NoError(t, testutil.Receive(t, proven, "native proof"))
			}
			// The request has passed the reader's pending check in either ordering.
			rejected := frames.RejectIfUnadmitted(agent.ErrResumeUnverified)
			if !rejected {
				handle("request")
			}
			if !proofFirst {
				unblock()
				assert.ErrorIs(t, testutil.Receive(t, proven, "refused proof"), agent.ErrResumeUnverified)
			}
			handle("suffix")
			frames.Release()
			handle("live")
			if proofFirst {
				assert.False(t, rejected)
				assert.Equal(t, []string{"prefix", "request", "suffix", "live"}, got)
			} else {
				assert.True(t, rejected)
				assert.Empty(t, got)
			}
		})
	}
}
