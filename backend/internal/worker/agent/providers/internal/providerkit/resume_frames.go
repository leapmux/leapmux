package providerkit

import (
	"bytes"
	"errors"
	"io"
	"sync"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

const MaxResumeFrames = 256

// ResumeFrames holds conversation frames while the reader continues
// routing replies. Only the launch that verifies identity can release them.
type ResumeFrames struct {
	mu                            sync.Mutex
	decision                      *agent.ResumeOutput
	pending                       []resumeFrame
	done                          chan struct{}
	bytes                         int
	draining, released, discarded bool
}
type resumeFrame struct {
	data    []byte
	deliver func([]byte)
}

func NewResumeFrames(decision *agent.ResumeOutput) *ResumeFrames {
	if decision == nil {
		return nil
	}
	return &ResumeFrames{decision: decision, done: make(chan struct{})}
}

// Hold returns false when normal dispatch owns this record.
func (f *ResumeFrames) Hold(raw []byte, deliver func([]byte)) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	if !f.released && !f.discarded && !f.decision.OutputAdmitted() &&
		(len(f.pending) >= MaxResumeFrames || len(raw) > contracts.MaxMessageSize-f.bytes) {
		f.mu.Unlock()
		f.RejectIfUnadmitted(errors.New("the provider sent too much output before session verification"))
		f.mu.Lock()
	}
	if f.released || f.discarded {
		discard := f.discarded
		f.mu.Unlock()
		return discard
	}
	f.pending = append(f.pending, resumeFrame{bytes.Clone(raw), deliver})
	f.bytes += len(raw)
	f.mu.Unlock()
	return true
}

// Done closes after the sole drain completes or pending output is discarded.
func (f *ResumeFrames) Done() <-chan struct{} { return f.done }

func (f *ResumeFrames) Release() {
	if f == nil {
		return
	}
	f.mu.Lock()
	if f.draining || f.released || f.discarded {
		f.mu.Unlock()
		return
	}
	if !f.decision.SettingsReady() {
		f.discardLocked()
		f.mu.Unlock()
		return
	}
	f.draining = true
	for len(f.pending) > 0 {
		frame := f.pending[0]
		f.pending[0] = resumeFrame{}
		f.pending = f.pending[1:]
		f.bytes -= len(frame.data)
		f.mu.Unlock()
		frame.deliver(frame.data)
		f.mu.Lock()
	}
	f.pending = nil
	f.draining = false
	f.released = !f.discarded
	close(f.done)
	f.mu.Unlock()
}

// RejectIfUnadmitted discards pending output if proof has yet to commit.
// It reports whether the caller must suppress the current frame.
func (f *ResumeFrames) RejectIfUnadmitted(err error) bool {
	if f == nil {
		return false
	}
	f.decision.Reject(err)
	if f.decision.OutputAdmitted() {
		return false
	}
	f.Discard()
	return true
}

// ReaderExited settles the resume decision before the process records exit.
func (f *ResumeFrames) ReaderExited() {
	f.RejectIfUnadmitted(io.ErrUnexpectedEOF)
}

// WaitForDrain keeps provider stream cleanup after the last admitted frame.
// Call it after process exit is recorded so pending startup RPCs can finish.
func (f *ResumeFrames) WaitForDrain() {
	if f != nil {
		<-f.Done()
	}
}

func (f *ResumeFrames) Discard() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.discardLocked()
	f.mu.Unlock()
}

func (f *ResumeFrames) discardLocked() {
	if f.discarded || f.released {
		return
	}
	f.pending = nil
	f.bytes = 0
	f.discarded = true
	if !f.draining {
		close(f.done)
	}
}
