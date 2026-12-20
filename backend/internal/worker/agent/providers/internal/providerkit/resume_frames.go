package providerkit

import (
	"bytes"
	"errors"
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
	return &ResumeFrames{decision: decision}
}

// Hold returns false when normal dispatch owns this record.
func (f *ResumeFrames) Hold(raw []byte, deliver func([]byte)) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	if f.released || f.discarded {
		discard := f.discarded
		f.mu.Unlock()
		return discard
	}
	if len(f.pending) >= MaxResumeFrames || len(raw) > contracts.MaxMessageSize-f.bytes {
		f.pending = nil
		f.discarded = true
		f.mu.Unlock()
		f.decision.Reject(errors.New("the provider sent too much output before session verification"))
		return true
	}
	f.pending = append(f.pending, resumeFrame{bytes.Clone(raw), deliver})
	f.bytes += len(raw)
	f.mu.Unlock()
	return true
}

func (f *ResumeFrames) Release() {
	if f == nil {
		return
	}
	f.mu.Lock()
	if !f.decision.SettingsReady() {
		f.pending = nil
		f.discarded = true
		f.mu.Unlock()
		return
	}
	if f.draining || f.released || f.discarded {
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
	f.released = !f.discarded
	f.mu.Unlock()
}

func (f *ResumeFrames) Discard() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.pending = nil
	f.discarded = true
	f.mu.Unlock()
}
